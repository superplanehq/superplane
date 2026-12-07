package azureprovider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v6"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/monitor/armmonitor"
	"github.com/superplanehq/superplane/pkg/fleets/provider"
)

func TestLoggingDoesNotBlockFleetOperations(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	client := &fakeCompute{associationHook: func(ctx context.Context) error {
		close(started)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	config := newTestProvider(t, client).config
	config.DataCollectionRuleID = "/subscriptions/sub/resourceGroups/logs/providers/Microsoft.Insights/dataCollectionRules/runners"
	p, err := New(client, config, nil)
	if err != nil {
		t.Fatal(err)
	}
	created := make(chan error, 1)
	var resource provider.Resource
	go func() {
		var err error
		resource, err = p.Create(context.Background(), provider.CreateRequest{
			RunnerID: "runner-1", FleetID: "fleet-a", Bootstrap: []byte("bootstrap"),
		})
		created <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("logging setup did not start")
	}
	select {
	case err := <-created:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("optional logging blocked runner creation")
	}
	checked := make(chan error, 1)
	go func() {
		_, err := p.List(context.Background(), "fleet-a")
		if err == nil {
			err = p.Delete(context.Background(), resource)
		}
		checked <- err
	}()
	select {
	case err := <-checked:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("optional logging blocked fleet checks or deletion")
	}
}

func TestLoggingRecoversDuringFleetChecks(t *testing.T) {
	for _, stage := range []string{"association", "extension"} {
		t.Run(stage, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client := &fakeCompute{}
				config := newTestProvider(t, client).config
				config.DataCollectionRuleID = "/subscriptions/sub/resourceGroups/logs/providers/Microsoft.Insights/dataCollectionRules/runners"
				p, err := New(client, config, nil)
				if err != nil {
					t.Fatal(err)
				}
				if stage == "association" {
					client.monitoringError = errors.New("Azure unavailable")
				} else {
					client.extensionError = errors.New("Azure unavailable")
				}
				resource, err := p.Create(context.Background(), provider.CreateRequest{
					RunnerID: "runner-1", FleetID: "fleet-a", Bootstrap: []byte("bootstrap"),
				})
				if err != nil {
					t.Fatal(err)
				}
				waitForLogging(t, p, resource.ID)
				listRunner := func() {
					t.Helper()
					resources, err := p.List(context.Background(), "fleet-a")
					waitForLogging(t, p, resource.ID)
					if err != nil || len(resources) != 1 || resources[0].ID != resource.ID {
						t.Fatalf("monitoring must not hide the runner: %v, %v", resources, err)
					}
				}
				attempts := len(client.monitoringCalls)
				time.Sleep(time.Minute)
				listRunner()
				if len(client.monitoringCalls) <= attempts {
					t.Fatal("fleet checks must retry logging while Azure is unavailable")
				}
				attempts = len(client.monitoringCalls)
				client.monitoringError, client.extensionError = nil, nil
				time.Sleep(2 * time.Minute)
				listRunner()
				recoveryCalls := 1
				if stage == "association" {
					recoveryCalls = 3
				}
				if len(client.monitoringCalls) != attempts+recoveryCalls {
					t.Fatal("logging must recover after Azure becomes available")
				}
				attempts = len(client.monitoringCalls)
				listRunner()
				if len(client.monitoringCalls) != attempts {
					t.Fatal("successful logging setup must not repeat on every fleet check")
				}
				p, err = New(client, config, nil)
				if err != nil {
					t.Fatal(err)
				}
				listRunner()
				if len(client.monitoringCalls) != attempts+3 {
					t.Fatal("a restarted Fleet Manager must reconcile logging for existing VMs")
				}
			})
		})
	}
}

type monitorTransport func(*http.Request) (*http.Response, error)

func (f monitorTransport) Do(request *http.Request) (*http.Response, error) { return f(request) }

type monitorCredential struct{}

func (monitorCredential) GetToken(context.Context, policy.TokenRequestOptions) (azcore.AccessToken, error) {
	return azcore.AccessToken{Token: "test-token", ExpiresOn: time.Now().Add(time.Hour)}, nil
}

func TestAzureMonitorRequestsIncludeAssociationAndManagedIdentity(t *testing.T) {
	// Exercise SDK serialization, which the provider fake does not cover.
	var paths []string
	var bodies []map[string]any
	options := &arm.ClientOptions{ClientOptions: azcore.ClientOptions{
		Transport: monitorTransport(func(request *http.Request) (*http.Response, error) {
			deadline, ok := request.Context().Deadline()
			if !ok || time.Until(deadline) > time.Minute {
				t.Fatal("optional monitoring setup must have a deadline within one minute")
			}
			if request.Method == http.MethodGet {
				return &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"ResourceNotFound"}}`)), Request: request}, nil
			}
			if request.Method != http.MethodPut {
				t.Fatalf("unexpected method: %s", request.Method)
			}
			paths = append(paths, request.URL.Path)
			var body map[string]any
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			bodies = append(bodies, body)
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{"properties":{"provisioningState":"Succeeded"}}`)), Request: request}, nil
		}),
	}}
	extensions, err := armcompute.NewVirtualMachineExtensionsClient("sub", monitorCredential{}, options)
	if err != nil {
		t.Fatal(err)
	}
	associations, err := armmonitor.NewDataCollectionRuleAssociationsClient("sub", monitorCredential{}, options)
	if err != nil {
		t.Fatal(err)
	}
	config := newTestProvider(t, &fakeCompute{}).config
	config.DataCollectionRuleID = "/subscriptions/sub/resourceGroups/logs/providers/Microsoft.Insights/dataCollectionRules/runners"
	p, err := New(&sdkCompute{extensions: extensions, associations: associations}, config, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := p.configureLogging(ctx, "sprunner-test", &loggingSetup{}); err != nil {
		t.Fatal(err)
	}
	if len(paths) != 2 || !strings.HasSuffix(paths[0], "/virtualMachines/sprunner-test/providers/Microsoft.Insights/dataCollectionRuleAssociations/superplane-runner-logs") ||
		!strings.HasSuffix(paths[1], "/virtualMachines/sprunner-test/extensions/AzureMonitorLinuxAgent") {
		t.Fatalf("unexpected monitoring requests: %v", paths)
	}
	if bodies[0]["properties"].(map[string]any)["dataCollectionRuleId"] != config.DataCollectionRuleID {
		t.Fatalf("association body: %v", bodies[0])
	}
	properties := bodies[1]["properties"].(map[string]any)
	identity := properties["settings"].(map[string]any)["authentication"].(map[string]any)["managedIdentity"].(map[string]any)
	if properties["publisher"] != "Microsoft.Azure.Monitor" || properties["type"] != "AzureMonitorLinuxAgent" || identity["identifier-value"] != config.IdentityID {
		t.Fatalf("extension body: %v", bodies[1])
	}
}

func waitForLogging(t *testing.T, p *Provider, name string) {
	t.Helper()
	p.loggingMu.Lock()
	setup := p.loggingSetups[name]
	p.loggingMu.Unlock()
	if setup == nil {
		t.Fatal("logging setup was not scheduled")
	}
	select {
	case <-setup.done:
	case <-time.After(2 * time.Second):
		t.Fatal("logging request did not finish")
	}
}

func TestAzureMonitorExtensionPreservesActiveInstall(t *testing.T) {
	for _, state := range []string{"Creating", "Updating", "Succeeded", "Failed", "Canceled"} {
		t.Run(state, func(t *testing.T) {
			writes := 0
			options := &arm.ClientOptions{ClientOptions: azcore.ClientOptions{Transport: monitorTransport(func(request *http.Request) (*http.Response, error) {
				if request.Method == http.MethodPut {
					writes++
				}
				body, _ := json.Marshal(map[string]any{"properties": map[string]any{"provisioningState": state}})
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(body))), Request: request}, nil
			})}}
			extensions, err := armcompute.NewVirtualMachineExtensionsClient("sub", monitorCredential{}, options)
			if err != nil {
				t.Fatal(err)
			}
			client := &sdkCompute{extensions: extensions}
			ready, err := client.EnsureVMExtension(context.Background(), "group", "vm", armcompute.VirtualMachineExtension{Location: to.Ptr("eastus")})
			retrying := state == "Failed" || state == "Canceled"
			if (err != nil) != retrying {
				t.Fatalf("terminal provisioning failures must be reported for backoff: %v", err)
			}
			if ready != (state == "Succeeded") {
				t.Fatalf("ready = %v for %s", ready, state)
			}
			expectedWrites := 0
			if state == "Failed" || state == "Canceled" {
				expectedWrites = 1
			}
			if writes != expectedWrites {
				t.Fatalf("extension writes = %d for %s", writes, state)
			}
		})
	}
}

func TestLoggingBacksOffPersistentFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := &fakeCompute{monitoringError: errors.New("permission denied")}
		config := newTestProvider(t, client).config
		config.DataCollectionRuleID = "/subscriptions/sub/resourceGroups/logs/providers/Microsoft.Insights/dataCollectionRules/runners"
		p, err := New(client, config, nil)
		if err != nil {
			t.Fatal(err)
		}
		resource, err := p.Create(context.Background(), provider.CreateRequest{RunnerID: "runner-1", FleetID: "fleet-a", Bootstrap: []byte("bootstrap")})
		if err != nil {
			t.Fatal(err)
		}
		waitForLogging(t, p, resource.ID)
		for _, delay := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute, 15 * time.Minute} {
			attempts := len(client.monitoringCalls)
			time.Sleep(delay - time.Second)
			if _, err := p.List(context.Background(), "fleet-a"); err != nil {
				t.Fatal(err)
			}
			waitForLogging(t, p, resource.ID)
			if len(client.monitoringCalls) != attempts {
				t.Fatalf("retried before backoff of %s", delay)
			}
			time.Sleep(time.Second)
			if _, err := p.List(context.Background(), "fleet-a"); err != nil {
				t.Fatal(err)
			}
			waitForLogging(t, p, resource.ID)
			if len(client.monitoringCalls) != attempts+2 {
				t.Fatalf("did not retry after backoff of %s", delay)
			}
		}
	})
}

func TestLoggingPollsWithoutRepeatingAssociation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := &fakeCompute{extensionPending: true}
		config := newTestProvider(t, client).config
		config.DataCollectionRuleID = "/subscriptions/sub/resourceGroups/logs/providers/Microsoft.Insights/dataCollectionRules/runners"
		p, err := New(client, config, nil)
		if err != nil {
			t.Fatal(err)
		}
		resource, err := p.Create(context.Background(), provider.CreateRequest{RunnerID: "runner-1", FleetID: "fleet-a", Bootstrap: []byte("bootstrap")})
		if err != nil {
			t.Fatal(err)
		}
		waitForLogging(t, p, resource.ID)
		for _, pending := range []bool{true, false} {
			client.extensionPending = pending
			attempts := len(client.monitoringCalls)
			time.Sleep(time.Minute)
			if _, err := p.List(context.Background(), "fleet-a"); err != nil {
				t.Fatal(err)
			}
			waitForLogging(t, p, resource.ID)
			if len(client.monitoringCalls) != attempts+1 {
				t.Fatal("polling must not rewrite a successful DCR association")
			}
		}
	})
}

func TestLoggingKeepsBackoffAcrossPendingInstall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := &fakeCompute{extensionError: errors.New("extension failed")}
		p := newTestProvider(t, client)
		p.config.DataCollectionRuleID = "/subscriptions/sub/resourceGroups/logs/providers/Microsoft.Insights/dataCollectionRules/runners"
		resource, err := p.Create(context.Background(), provider.CreateRequest{RunnerID: "runner-1", FleetID: "fleet-a", Bootstrap: []byte("bootstrap")})
		if err != nil {
			t.Fatal(err)
		}
		waitForLogging(t, p, resource.ID)
		client.extensionError, client.extensionPending = nil, true
		time.Sleep(time.Minute)
		if _, err := p.List(context.Background(), "fleet-a"); err != nil {
			t.Fatal(err)
		}
		waitForLogging(t, p, resource.ID)
		client.extensionError, client.extensionPending = errors.New("extension failed again"), false
		time.Sleep(time.Minute)
		if _, err := p.List(context.Background(), "fleet-a"); err != nil {
			t.Fatal(err)
		}
		waitForLogging(t, p, resource.ID)
		attempts := len(client.monitoringCalls)
		time.Sleep(time.Minute)
		if _, err := p.List(context.Background(), "fleet-a"); err != nil {
			t.Fatal(err)
		}
		waitForLogging(t, p, resource.ID)
		if len(client.monitoringCalls) != attempts {
			t.Fatal("a pending installation must not reset accumulated failure backoff")
		}
	})
}

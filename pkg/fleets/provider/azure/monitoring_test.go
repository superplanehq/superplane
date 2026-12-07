package azureprovider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v6"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/monitor/armmonitor"
	"github.com/superplanehq/superplane/pkg/fleets/provider"
)

func TestLoggingRecoversDuringFleetChecks(t *testing.T) {
	for _, stage := range []string{"association", "extension"} {
		t.Run(stage, func(t *testing.T) {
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
			listRunner := func() {
				t.Helper()
				resources, err := p.List(context.Background(), "fleet-a")
				if err != nil || len(resources) != 1 || resources[0].ID != resource.ID {
					t.Fatalf("monitoring must not hide the runner: %v, %v", resources, err)
				}
			}
			attempts := len(client.monitoringCalls)
			listRunner()
			if len(client.monitoringCalls) <= attempts {
				t.Fatal("fleet checks must retry logging while Azure is unavailable")
			}
			attempts = len(client.monitoringCalls)
			client.monitoringError, client.extensionError = nil, nil
			listRunner()
			if len(client.monitoringCalls) != attempts+3 {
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
	if err := p.configureLogging(context.Background(), "sprunner-test"); err != nil {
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

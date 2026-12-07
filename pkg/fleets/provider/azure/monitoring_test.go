package azureprovider

import (
	"context"
	"encoding/json"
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
)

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

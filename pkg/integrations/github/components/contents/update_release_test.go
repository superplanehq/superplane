package contents

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func TestUpdateReleasePreservesOmittedFlags(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		t.Run(map[bool]string{false: "body only", true: "publish explicitly"}[explicit], func(t *testing.T) {
			configuration := map[string]any{"repository": "app", "releaseStrategy": "specific", "tagName": "v1", "body": "Updated notes"}
			if explicit {
				configuration["draft"], configuration["prerelease"] = false, false
			}
			httpContext := &contexts.HTTPContext{Responses: []*http.Response{
				{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":1,"tag_name":"v1","draft":true,"prerelease":true}`))},
				{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":1,"tag_name":"v1","body":"Updated notes"}`))},
			}}
			integration := &contexts.IntegrationContext{NewSetupFlow: true, CurrentProperties: map[string]any{common.PropertyAuthMethod: common.AuthMethodPAT, common.PropertyOwner: "acme", common.PropertyOwnerType: "Organization"}, CurrentSecrets: map[string]core.IntegrationSecret{common.SecretPAT: {Value: []byte("test-token")}}}
			err := (&UpdateRelease{}).Execute(core.ExecutionContext{Configuration: configuration, HTTP: httpContext, Integration: integration, NodeMetadata: &contexts.MetadataContext{}, ExecutionState: &contexts.ExecutionStateContext{}})
			require.NoError(t, err)
			require.Len(t, httpContext.Requests, 2)
			request := map[string]any{}
			require.NoError(t, json.NewDecoder(httpContext.Requests[1].Body).Decode(&request))
			require.Equal(t, "Updated notes", request["body"])
			if explicit {
				require.Equal(t, false, request["draft"])
				require.Equal(t, false, request["prerelease"])
				return
			}
			require.NotContains(t, request, "draft")
			require.NotContains(t, request, "prerelease")
		})
	}
}

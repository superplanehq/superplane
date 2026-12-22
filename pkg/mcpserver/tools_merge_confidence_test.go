package mcpserver

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestRunMergeConfidenceToolAuthorization(t *testing.T) {
	for _, scenario := range []string{"Verify with read-only scope", "read-only role", "other workspace", "other task workspace", "factories disabled", "missing task", "outside Verify", "outside Verify with read-only scope", "outside Verify without read scope"} {
		t.Run(scenario, func(t *testing.T) {
			r := support.Setup(t)
			enableFactories(t, r.Organization.ID)
			db := database.DB(t.Context())
			factory, err := models.CreateFactory(db, r.Organization.ID, "Merge confidence", "", "MCP")
			require.NoError(t, err)
			order, err := factory.CreateWorkOrder(db, "Review", "", &r.User, nil, nil)
			require.NoError(t, err)
			claims := toolClaims(r, factory.ID)
			args := map[string]any{"task": order.ID.String()}
			runtime := &Runtime{Auth: r.AuthService}
			expected := "Not found"
			switch scenario {
			case "Verify with read-only scope":
				claims.Scopes = []string{scopeRead}
				app, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "implement", "start")
				line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entry}})
				require.NoError(t, err)
				require.NoError(t, order.TransitionOnDispatch(db, &r.User))
				_, _, err = line.RecordPassedStageWithoutRun(db, order, 0)
				require.NoError(t, err)
			case "read-only role":
				reader := createHumanMember(t, r.Organization.ID, "Reader", "reader-"+uuid.NewString()+"@example.com")
				roleName := "mcp-reader-" + uuid.NewString()
				require.NoError(t, r.AuthService.CreateCustomRole(r.Organization.ID.String(), &authorization.RoleDefinition{Name: roleName, DisplayName: "Reader", DomainType: models.DomainTypeOrganization, Permissions: []*authorization.Permission{{Resource: "work_orders", Action: "read", DomainType: models.DomainTypeOrganization}}}))
				require.NoError(t, r.AuthService.AssignRole(reader.ID.String(), roleName, r.Organization.ID.String(), models.DomainTypeOrganization))
				claims.UserID = reader.ID
			case "other workspace":
				args["workspace"] = uuid.NewString()
			case "other task workspace":
				other, err := models.CreateFactory(db, r.Organization.ID, "Other", "", "OTH")
				require.NoError(t, err)
				claims = toolClaims(r, other.ID)
				claims.Scopes = []string{scopeRead}
			case "factories disabled":
				require.NoError(t, models.DisableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
			case "missing task":
				claims.Scopes = []string{scopeRead}
				delete(args, "task")
				expected = "task is required"
			case "outside Verify":
				expected = "The task is not in Verify."
			case "outside Verify with read-only scope":
				claims.Scopes = []string{scopeRead}
				expected = "The task is not in Verify."
			case "outside Verify without read scope":
				claims.Scopes = []string{scopeCreate}
			}
			_, err = runtime.CallTool(t.Context(), claims, "run_merge_confidence", args)
			if scenario == "Verify with read-only scope" || scenario == "outside Verify without read scope" {
				var scopeErr *InsufficientScopeError
				require.ErrorAs(t, err, &scopeErr)
				return
			}
			require.EqualError(t, err, expected)
		})
	}
}

func TestRunMergeConfidenceDiscovery(t *testing.T) {
	response, scopeErr := HandleJSONRPC(t.Context(), &Runtime{}, &AccessClaims{}, &JSONRPCRequest{JSONRPC: "2.0", ID: 1, Method: "tools/list"})
	require.Nil(t, scopeErr)
	require.Nil(t, response.Error)
	for _, tool := range response.Result.(map[string]any)["tools"].([]Tool) {
		if tool.Name != "run_merge_confidence" {
			continue
		}
		assert.Equal(t, []string{"task"}, tool.InputSchema["required"])
		properties := tool.InputSchema["properties"].(map[string]any)
		assert.Contains(t, properties, "workspace")
		assert.Contains(t, properties, "task")
		return
	}
	t.Fatal("run_merge_confidence is not available in tool discovery")
}

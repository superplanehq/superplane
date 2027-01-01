package authorization

import (
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/licensing"
	"github.com/superplanehq/superplane/pkg/models"
)

const (
	AutomationsPath        = "/api/v2/automations"
	AutomationPath         = AutomationsPath + "/{id}"
	ValidateAutomationPath = AutomationsPath + ":validate"
)

func DefaultAuthorizationRules() map[HTTPRoute]AuthorizationRule {
	return map[HTTPRoute]AuthorizationRule{
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/configuration/source"}: {
			Resource: "factories", Action: "read", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/configuration/source/branches"}: {
			Resource: "factories", Action: "update", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "PUT", Pattern: "/api/v1/factories/{factory_id}/configuration/source"}: {
			Resource: "factories", Action: "update", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/configuration/source:disable"}: {
			Resource: "factories", Action: "update", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/configuration/source:sync"}: {
			Resource: "factories", Action: "update", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/configuration"}: {
			Resource: "factories", Action: "read", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/configuration:plan"}: {
			Resource: "factories", Action: "update", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/configuration:openPullRequest"}: {
			Resource: "factories", Action: "update", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories, features.FeatureFactoryEditor},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/configuration:apply"}: {
			Resource: "factories", Action: "update", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: AutomationsPath}: {
			Resource: "factories", Action: "read", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: AutomationPath}: {
			Resource: "factories", Action: "read", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: ValidateAutomationPath}: {
			Resource: "factories", Action: "update", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: AutomationsPath}: {
			Resource: "factories", Action: "update", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "PUT", Pattern: AutomationPath}: {
			Resource: "factories", Action: "update", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "DELETE", Pattern: AutomationPath}: {
			Resource: "factories", Action: "update", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},

		{Method: "GET", Pattern: "/api/v1/organizations/{id}/fleets/{fleet_id}/tasks"}:               {Resource: "org", Action: "read", DomainType: models.DomainTypeOrganization},
		{Method: "GET", Pattern: "/api/v1/organizations/{id}/fleets"}:                                {Resource: "org", Action: "read", DomainType: models.DomainTypeOrganization},
		{Method: "POST", Pattern: "/api/v1/organizations/{id}/fleets"}:                               {Resource: "org", Action: "update", DomainType: models.DomainTypeOrganization},
		{Method: "GET", Pattern: "/api/v1/organizations/{id}/fleets/{fleet_id}"}:                     {Resource: "org", Action: "read", DomainType: models.DomainTypeOrganization},
		{Method: "DELETE", Pattern: "/api/v1/organizations/{id}/fleets/{fleet_id}"}:                  {Resource: "org", Action: "update", DomainType: models.DomainTypeOrganization},
		{Method: "PATCH", Pattern: "/api/v1/organizations/{id}/fleets/{fleet_id}"}:                   {Resource: "org", Action: "update", DomainType: models.DomainTypeOrganization},
		{Method: "GET", Pattern: "/api/v1/organizations/{id}/fleets/{fleet_id}/capacity"}:            {Resource: "org", Action: "read", DomainType: models.DomainTypeOrganization},
		{Method: "GET", Pattern: "/api/v1/organizations/{id}/runners"}:                               {Resource: "org", Action: "read", DomainType: models.DomainTypeOrganization},
		{Method: "POST", Pattern: "/api/v1/organizations/{id}/runners"}:                              {Resource: "org", Action: "update", DomainType: models.DomainTypeOrganization},
		{Method: "GET", Pattern: "/api/v1/organizations/{id}/runners/{runner_id}"}:                   {Resource: "org", Action: "read", DomainType: models.DomainTypeOrganization},
		{Method: "DELETE", Pattern: "/api/v1/organizations/{id}/runners/{runner_id}"}:                {Resource: "org", Action: "update", DomainType: models.DomainTypeOrganization},
		{Method: "POST", Pattern: "/api/v1/organizations/{id}/runners/{runner_id}:provider-deleted"}: {Resource: "org", Action: "update", DomainType: models.DomainTypeOrganization},
		{Method: "POST", Pattern: "/api/v1/organizations/{id}/invitations"}:                          {Resource: "members", Action: "create", DomainType: models.DomainTypeOrganization},
		{Method: "GET", Pattern: "/api/v1/organizations/{id}/invitations"}:                           {Resource: "members", Action: "read", DomainType: models.DomainTypeOrganization},
		{Method: "POST", Pattern: "/api/v1/organizations/{id}/invitations/{invitation_id}/resend"}:   {Resource: "members", Action: "create", DomainType: models.DomainTypeOrganization},
		{Method: "DELETE", Pattern: "/api/v1/organizations/{id}/invitations/{invitation_id}"}:        {Resource: "members", Action: "create", DomainType: models.DomainTypeOrganization},
		{Method: "DELETE", Pattern: "/api/v1/canvases/{canvas_id}/memory/{memory_id}"}: {
			Resource:           "canvases",
			Action:             "update",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{CanvasIDPathParam},
		},
		{Method: "DELETE", Pattern: "/api/v1/canvases/{canvas_id}/nodes/{node_id}/queue/{item_id}"}: {
			Resource:           "canvases",
			Action:             "update",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{CanvasIDPathParam},
		},
		{Method: "DELETE", Pattern: "/api/v1/canvases/{canvas_id}/staging"}: {
			Resource:           "canvases",
			Action:             "update",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{CanvasIDPathParam},
			LegacyActions:      []string{"update_version"},
		},
		{Method: "DELETE", Pattern: "/api/v1/canvases/{id}"}: {
			Resource:           "canvases",
			Action:             "delete",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{IDPathParam},
		},
		{Method: "DELETE", Pattern: "/api/v1/factories/{id}"}: {
			Resource:                     "factories",
			Action:                       "delete",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "DELETE", Pattern: "/api/v1/factories/{factory_id}/labels/{label_id}"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "DELETE", Pattern: "/api/v1/factories/{factory_id}/intakes/{intake_id}"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "DELETE", Pattern: "/api/v1/factories/{factory_id}/automations/{automation_id}"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "DELETE", Pattern: "/api/v1/factories/{factory_id}/pr-feedback-handlers/{handler_id}"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "DELETE", Pattern: "/api/v1/factories/{factory_id}/agent-resources/{resource_id}"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "DELETE", Pattern: "/api/v1/factories/{factory_id}/mcp-clients/{client_id}"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories, features.FeatureSuperPlaneMCPServer},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/webhooks"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/webhooks"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "PATCH", Pattern: "/api/v1/factories/{factory_id}/webhooks/{webhook_id}"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "DELETE", Pattern: "/api/v1/factories/{factory_id}/webhooks/{webhook_id}"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/webhooks/{webhook_id}/secret"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "DELETE", Pattern: "/api/v1/groups/{group_name}"}: {
			Resource:   "groups",
			Action:     "delete",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "DELETE", Pattern: "/api/v1/organizations/{id}"}: {
			Resource:   "org",
			Action:     "delete",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "DELETE", Pattern: "/api/v1/organizations/{id}/integrations/{integration_id}"}: {
			Resource:   "integrations",
			Action:     "delete",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "DELETE", Pattern: "/api/v1/organizations/{id}/users/{user_id}"}: {
			Resource:   "members",
			Action:     "delete",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "DELETE", Pattern: "/api/v1/roles/{role_name}"}: {
			Resource:   "roles",
			Action:     "delete",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "DELETE", Pattern: "/api/v1/secrets/{id_or_name}"}: {
			Resource:   "secrets",
			Action:     "delete",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "DELETE", Pattern: "/api/v1/secrets/{id_or_name}/keys/{key_name}"}: {
			Resource:   "secrets",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "DELETE", Pattern: "/api/v1/api-keys/{id}"}: {
			Resource:   "api_keys",
			Action:     "delete",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/actions"}: {
			Resource:   "org",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/actions/{name}"}: {
			Resource:   "org",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/canvases"}: {
			Resource:   "canvases",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/canvases/{canvas_id}/events/{event_id}/executions"}: {
			Resource:           "canvases",
			Action:             "read",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{CanvasIDPathParam},
		},
		{Method: "GET", Pattern: "/api/v1/canvases/{canvas_id}/memory"}: {
			Resource:           "canvases",
			Action:             "read",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{CanvasIDPathParam},
		},
		{Method: "GET", Pattern: "/api/v1/canvases/{canvas_id}/nodes/{node_id}/events"}: {
			Resource:           "canvases",
			Action:             "read",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{CanvasIDPathParam},
		},
		{Method: "GET", Pattern: "/api/v1/canvases/{canvas_id}/nodes/{node_id}/executions"}: {
			Resource:           "canvases",
			Action:             "read",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{CanvasIDPathParam},
		},
		{Method: "GET", Pattern: "/api/v1/canvases/{canvas_id}/nodes/{node_id}/queue"}: {
			Resource:           "canvases",
			Action:             "read",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{CanvasIDPathParam},
		},
		{Method: "GET", Pattern: "/api/v1/canvases/{canvas_id}/runs"}: {
			Resource:           "canvases",
			Action:             "read",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{CanvasIDPathParam},
		},
		{Method: "GET", Pattern: "/api/v1/canvases/{canvas_id}/runs/{run_id}"}: {
			Resource:           "canvases",
			Action:             "read",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{CanvasIDPathParam},
		},
		{Method: "PATCH", Pattern: "/api/v1/canvases/{canvas_id}/runs/{run_id}/cancel"}: {
			Resource:           "canvases",
			Action:             "update",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{CanvasIDPathParam},
		},
		{Method: "GET", Pattern: "/api/v1/canvases/{canvas_id}/versions"}: {
			Resource:           "canvases",
			Action:             "read",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{CanvasIDPathParam},
		},
		{Method: "GET", Pattern: "/api/v1/canvases/{canvas_id}/staging"}: {
			Resource:           "canvases",
			Action:             "read",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{CanvasIDPathParam},
		},
		{Method: "GET", Pattern: "/api/v1/canvases/{canvas_id}/versions/{version_id}"}: {
			Resource:           "canvases",
			Action:             "read",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{CanvasIDPathParam},
		},
		{Method: "GET", Pattern: "/api/v1/canvases/{id}"}: {
			Resource:           "canvases",
			Action:             "read",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{IDPathParam},
		},
		{Method: "GET", Pattern: "/api/v1/workspace-setups/model-sources"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/model-sources"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/workspace-setups/repositories"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/workspace-templates"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/workspace-templates/resolve"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		// Model status is installation-wide. Organization settings shows
		// it, so the caller must be able to read the organization.
		{Method: "GET", Pattern: "/api/v1/me/model-status"}: {
			Resource:                     "org",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureModelStatus},
		},
		// Self-scoped: members read their own notification settings.
		// Note: /api/v1/me, /api/v1/me/token, /api/v1/me/tokens*,
		// /api/v1/me/last-location, /api/v1/me/codex-usage,
		// /api/v1/me/codex-connection, /api/v1/me/claude-connection,
		// /api/v1/me/cursor-connection and their sign-in actions,
		// the Cursor catalog refresh action, /api/v1/me/cursor-usage,
		// /api/v1/me/vcs/*, and POST /api/v1/me/feedback have no
		// entry here on purpose. They only ever act on the calling user's
		// own record, so GatewayAuthorizer.AuthorizeHTTP's no-rule-found
		// path (allow without an org permission check) is the correct
		// behavior. Authenticated handlers already require a valid session
		// or personal token before reaching them. Personal token mutation
		// handlers also reject scoped credentials and API keys. Feedback
		// rejects API keys in the HTTP handler.
		// Cursor handlers reject support sessions, scoped tokens, and nonhuman
		// identities on every operation, and recheck active account membership.
		{Method: "GET", Pattern: "/api/v1/me/notification-settings"}: {
			Resource:                     "notifications",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{id}"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/orders"}: {
			Resource:                     "work_orders",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/automations"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/custom-automations/{automation_id}"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/intakes"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/stage-runs"}: {
			Resource: "canvases", Action: "read", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/stage-runs/summary"}: {
			Resource: "canvases", Action: "read", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/stage-runs/{run_id}"}: {
			Resource: "canvases", Action: "read", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/runs/{run_id}"}: {
			Resource: "canvases", Action: "read", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/intakes/{intake_id}/runs"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/pr-feedback-handlers"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/prs/{pr_id}"}: {
			Resource:                     "work_orders",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/prs/{pr_id}/mergeability"}: {
			Resource:                     "work_orders",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories, features.FeatureFactoryPullRequestMerge},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/pull-request-imports/candidates"}: {
			Resource: "work_orders", Action: "read", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/pull-request-imports"}: {
			Resource: "work_orders", Action: "create", RequiredActions: []string{"update"}, DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},

		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/intakes/{intake_id}/items"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/dependabot-intake-setup-items"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/orders/{order_id}"}: {
			Resource:                     "work_orders",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "PATCH", Pattern: "/api/v1/factories/{factory_id}/orders/{order_id}"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/orders/{order_id}/events"}: {
			Resource:                     "work_orders",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/files"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/orders/{order_id}/files"}: {
			Resource:                     "work_orders",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/orders/{order_id}/artifacts"}: {
			Resource:                     "work_orders",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/metrics/velocity"}: {
			Resource:                     "work_orders",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/metrics/health"}: {
			Resource:                     "work_orders",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/metrics/health/failures"}: {
			Resource:                     "work_orders",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/metrics/spend"}: {
			Resource:                     "work_orders",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/velocity"}: {
			Resource:                     "work_orders",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/usage"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/usage-history"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/usage-history.csv"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/llm-models"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/agent-resources"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/agent-resources/{resource_id}/tools"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/mcp-clients"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories, features.FeatureSuperPlaneMCPServer},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/line-runner-models"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/groups"}: {
			Resource:   "groups",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/groups/{group_name}"}: {
			Resource:   "groups",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/groups/{group_name}/users"}: {
			Resource:   "groups",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/integrations"}: {
			Resource:   "org",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/organizations/{id}"}: {
			Resource:   "org",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/organizations/{id}/integrations"}: {
			Resource:   "integrations",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/organizations/{id}/integrations/{integration_id}"}: {
			Resource:   "integrations",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/organizations/{id}/integrations/{integration_id}/resources"}: {
			Resource:   "integrations",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "POST", Pattern: "/api/v1/organizations/{id}/integrations/{integration_id}/webhooks/{webhook_id}/retry"}: {
			Resource:   "integrations",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/organizations/{id}/workspace-usage"}: {
			Resource:   "org",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/organizations/{id}/spending-report"}: {
			Resource:   "org",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/organizations/{id}/fleets/available"}: {
			Resource:   "org",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/organizations/{id}/hosted-llm-models"}: {
			Resource:   "org",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/organizations/{id}/selectable-llm-models"}: {
			Resource:   "org",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/organizations/{id}/byok-models"}: {
			Resource:   "org",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/organizations/{id}/hosted-models"}: {
			Resource:   "org",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/organizations/{id}/hosted-credit-products"}: {
			Resource:   "org",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/organizations/{id}/credit-grants"}: {
			Resource:   "org",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/organizations/{id}/billing"}: {
			Resource:   "org",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/roles"}: {
			Resource:   "roles",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/roles/{role_name}"}: {
			Resource:   "roles",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/secrets"}: {
			Resource:   "secrets",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/secrets/{id_or_name}"}: {
			Resource:   "secrets",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/api-keys"}: {
			Resource:   "api_keys",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/api-keys/{id}"}: {
			Resource:   "api_keys",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/triggers"}: {
			Resource:   "org",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/triggers/{name}"}: {
			Resource:   "org",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/users"}: {
			Resource:   "members",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/labels"}: {
			Resource:                     "work_orders",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "PATCH", Pattern: "/api/v1/factories/{factory_id}/orders/{order_id}/labels"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "PATCH", Pattern: "/api/v1/factories/{factory_id}/orders/{order_id}/assignees"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/orders/{order_id}/suggest-owners"}: {
			Resource:                     "work_orders",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "PATCH", Pattern: "/api/v1/factories/{factory_id}/orders/{order_id}/dispatch"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "PATCH", Pattern: "/api/v1/factories/{factory_id}/orders/{order_id}/close"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "PATCH", Pattern: "/api/v1/factories/{factory_id}/orders/{order_id}/status"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "PATCH", Pattern: "/api/v1/factories/{factory_id}/orders/{order_id}/backlog"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "PATCH", Pattern: "/api/v1/factories/{factory_id}/lines/{line_id}"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "PATCH", Pattern: "/api/v1/factories/{factory_id}/custom-automations/{automation_id}"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "PATCH", Pattern: "/api/v1/factories/{factory_id}/intakes/{intake_id}"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "PATCH", Pattern: "/api/v1/factories/{factory_id}/pr-feedback-handlers/{handler_id}"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "PATCH", Pattern: "/api/v1/factories/{factory_id}/prs/{pr_id}"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/prs/{pr_id}/continue-fixes"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "PATCH", Pattern: "/api/v1/factories/{id}/onboarding"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{id}/onboarding/vcs-repository"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{id}/model-source"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "PATCH", Pattern: "/api/v1/factories/{id}/repository"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "PATCH", Pattern: "/api/v1/factories/{factory_id}/agent-resources/{resource_id}"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "PATCH", Pattern: "/api/v1/canvases/{canvas_id}/executions/resolve"}: {
			Resource:           "canvases",
			Action:             "update",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{CanvasIDPathParam},
		},
		{Method: "PATCH", Pattern: "/api/v1/canvases/{canvas_id}/executions/{execution_id}/cancel"}: {
			Resource:           "canvases",
			Action:             "update",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{CanvasIDPathParam},
		},
		{Method: "POST", Pattern: "/api/v1/canvases/{canvas_id}/staging/commit"}: {
			Resource:           "canvases",
			Action:             "update",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{CanvasIDPathParam},
		},
		{Method: "PUT", Pattern: "/api/v1/canvases/{canvas_id}/staging"}: {
			Resource:           "canvases",
			Action:             "update",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{CanvasIDPathParam},
			LegacyActions:      []string{"update_version"},
		},
		{Method: "PATCH", Pattern: "/api/v1/groups/{group_name}/users/remove"}: {
			Resource:   "groups",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "PATCH", Pattern: "/api/v1/organizations/{id}"}: {
			Resource:   "org",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "PATCH", Pattern: "/api/v1/organizations/{id}/integrations/{integration_id}"}: {
			Resource:   "integrations",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "PATCH", Pattern: "/api/v1/organizations/{id}/integrations/{integration_id}/next"}: {
			Resource:   "integrations",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "PATCH", Pattern: "/api/v1/organizations/{id}/integrations/{integration_id}/previous"}: {
			Resource:   "integrations",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "PATCH", Pattern: "/api/v1/organizations/{id}/users/{user_id}/owner"}: {
			Resource:   "members",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "PATCH", Pattern: "/api/v1/secrets/{id_or_name}"}: {
			Resource:   "secrets",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "PATCH", Pattern: "/api/v1/secrets/{id_or_name}/name"}: {
			Resource:   "secrets",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "PATCH", Pattern: "/api/v1/api-keys/{id}"}: {
			Resource:   "api_keys",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "POST", Pattern: "/api/v1/canvases"}: {
			Resource:   "canvases",
			Action:     "create",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "POST", Pattern: "/api/v1/canvases/{canvas_id}/executions/{execution_id}/hooks/{hook_name}"}: {
			Resource:           "canvases",
			Action:             "update",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{CanvasIDPathParam},
		},
		{Method: "POST", Pattern: "/api/v1/canvases/{canvas_id}/memory/namespaces"}: {
			Resource:           "canvases",
			Action:             "update",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{CanvasIDPathParam},
		},
		{Method: "POST", Pattern: "/api/v1/canvases/{canvas_id}/triggers/{node_id}/events/{event_id}/reemit"}: {
			Resource:           "canvases",
			Action:             "update",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{CanvasIDPathParam},
		},
		{Method: "POST", Pattern: "/api/v1/canvases/{canvas_id}/triggers/{node_id}/hooks/{hook_name}"}: {
			Resource:           "canvases",
			Action:             "update",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{CanvasIDPathParam},
		},
		{Method: "GET", Pattern: "/api/v1/workspace-setups/check"}: {
			Resource: "factories", Action: "create", RequiredActions: []string{"update"}, DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/workspace-setups:preview"}: {
			Resource: "factories", Action: "create", RequiredActions: []string{"update"}, DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/workspace-setups"}: {
			Resource: "factories", Action: "create", RequiredActions: []string{"update"}, DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories"}: {
			Resource:                     "factories",
			Action:                       "create",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/app-templates/{template_id}:materialize"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/automations/{automation_id}:defaults"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/orders"}: {
			Resource:                     "work_orders",
			Action:                       "create",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/files"}: {
			Resource:                     "work_orders",
			Action:                       "create",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/owner-eligibility"}: {
			Resource: "factories", Action: "read", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/work-orders/{order_id}:resume-handoff"}: {
			Resource: "work_orders", Action: "update", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/claude-usage"}: {
			Resource: "factories", Action: "read", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/codex-usage"}: {
			Resource: "factories", Action: "read", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/cursor-usage"}: {
			Resource: "factories", Action: "read", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/codex-connection"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/codex-connection"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/codex-connection:cancel"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "DELETE", Pattern: "/api/v1/factories/{factory_id}/codex-connection"}: {
			Resource:                     "factories",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/planning-sessions/{session_id}"}: {
			Resource:                     "work_orders",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/work-orders/{work_order_id}/planning-session"}: {
			Resource:                     "work_orders",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/planning-sessions/{session_id}/end"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/planning-sessions/{session_id}/messages"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/planning-sessions/{session_id}/survey-answer"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/work-orders/{work_order_id}/task-chat"}: {
			Resource:                     "work_orders",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/work-orders/{work_order_id}/task-chat/messages"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/work-orders/{work_order_id}/task-chat/questions/{message_id}/answer"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/work-orders/{work_order_id}/task-chat/actions/{message_id}/confirm"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/work-orders/{work_order_id}/task-chat/actions/{message_id}/reject"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/work-orders/{work_order_id}/task-chat/decisions/{message_id}/unpin"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/work-orders/{work_order_id}/task-chat/stop"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		// A sync refreshes what the velocity report reads, so it takes the same
		// permission as reading the report.
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/velocity/sync"}: {
			Resource:                     "work_orders",
			Action:                       "read",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/orders/{order_id}/comments"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/orders/{order_id}/artifacts"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/orders/{order_id}/artifacts/remove"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/orders/{order_id}/checks"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/orders/{order_id}/checks/remove"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/orders/{order_id}/files"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/automations"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/custom-automations"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/custom-automations/{automation_id}:run"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/scheduled-intake/preview"}: {
			Resource: "factories", Action: "read", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories, features.FeatureFactoryScheduledIntake},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/intakes"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/pr-feedback-handlers"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/prs"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/intakes/{intake_id}/imports"}: {
			Resource:                     "work_orders",
			Action:                       "create",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/backlog/refresh"}: {
			Resource:                     "work_orders",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/lines"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/agent-resources"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/agent-resources/{resource_id}/restore"}: {
			Resource: "factories", Action: "update", DomainType: models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories, features.FeatureWorkspaceSkills},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/agent-resources/{resource_id}/oauth:start"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/agent-resources/{resource_id}/oauth:disconnect"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "POST", Pattern: "/api/v1/groups"}: {
			Resource:                "groups",
			Action:                  "create",
			DomainType:              models.DomainTypeOrganization,
			RequiredLicenseFeatures: []licensing.Feature{licensing.FeatureGroups},
		},
		{Method: "POST", Pattern: "/api/v1/groups/{group_name}/users"}: {
			Resource:                "groups",
			Action:                  "update",
			DomainType:              models.DomainTypeOrganization,
			RequiredLicenseFeatures: []licensing.Feature{licensing.FeatureGroups},
		},
		{Method: "POST", Pattern: "/api/v1/organizations/{id}/integrations"}: {
			Resource:   "integrations",
			Action:     "create",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/organizations/{id}/hosted-credit-checkout-quote"}: {
			Resource:   "org",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "POST", Pattern: "/api/v1/organizations/{id}/hosted-credit-checkout"}: {
			Resource:   "org",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "POST", Pattern: "/api/v1/organizations/{id}/billing-portal-session"}: {
			Resource:   "org",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "POST", Pattern: "/api/v1/organizations/{id}/business-checkout"}: {
			Resource:   "org",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "POST", Pattern: "/api/v1/organizations/{id}/billing/select-plan"}: {
			Resource: "org", Action: "update", DomainType: models.DomainTypeOrganization,
		},
		{Method: "POST", Pattern: "/api/v1/organizations/{id}/billing/seats/preview"}: {
			Resource: "org", Action: "update", DomainType: models.DomainTypeOrganization,
		},
		{Method: "POST", Pattern: "/api/v1/organizations/{id}/billing/seats/purchase"}: {
			Resource: "org", Action: "update", DomainType: models.DomainTypeOrganization,
		},
		{Method: "POST", Pattern: "/api/v1/organizations/{id}/billing/payment-method-session"}: {
			Resource: "org", Action: "update", DomainType: models.DomainTypeOrganization,
		},
		{Method: "POST", Pattern: "/api/v1/organizations/{id}/billing/sync"}: {
			Resource:   "org",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "POST", Pattern: "/api/v1/organizations/{id}/billing/cancel"}: {
			Resource:   "org",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "POST", Pattern: "/api/v1/organizations/{id}/billing/resume"}: {
			Resource:   "org",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "POST", Pattern: "/api/v1/roles"}: {
			Resource:                "roles",
			Action:                  "create",
			DomainType:              models.DomainTypeOrganization,
			RequiredLicenseFeatures: []licensing.Feature{licensing.FeatureCustomRoles},
		},
		{Method: "POST", Pattern: "/api/v1/roles/{role_name}/users"}: {
			Resource:   "members",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "POST", Pattern: "/api/v1/secrets"}: {
			Resource:   "secrets",
			Action:     "create",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "POST", Pattern: "/api/v1/api-keys"}: {
			Resource:   "api_keys",
			Action:     "create",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "POST", Pattern: "/api/v1/api-keys/{id}/token"}: {
			Resource:   "api_keys",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "PUT", Pattern: "/api/v1/canvases/{canvas_id}/memory/namespaces/{namespace}"}: {
			Resource:           "canvases",
			Action:             "update",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{CanvasIDPathParam},
		},
		{Method: "PUT", Pattern: "/api/v1/canvases/{canvas_id}/preference"}: {
			Resource:           "canvases",
			Action:             "read",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{CanvasIDPathParam},
		},
		{Method: "PUT", Pattern: "/api/v1/factories/{id}"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "PUT", Pattern: "/api/v1/factories/{id}/visibility"}: {
			Resource:                     "factories",
			Action:                       "publish",
			DomainType:                   models.DomainTypeOrganization,
			ResourcePathParams:           []string{IDPathParam},
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "PUT", Pattern: "/api/v1/factories/{factory_id}/llm-models"}: {
			Resource:                     "factories",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "PUT", Pattern: "/api/v1/organizations/{id}/byok-models"}: {
			Resource:   "org",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "PUT", Pattern: "/api/v1/organizations/{id}/hosted-models"}: {
			Resource:   "org",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		// Self-scoped: members update their own notification settings.
		{Method: "PUT", Pattern: "/api/v1/me/notification-settings"}: {
			Resource:                     "notifications",
			Action:                       "update",
			DomainType:                   models.DomainTypeOrganization,
			RequiredExperimentalFeatures: []string{features.FeatureFactories},
		},
		{Method: "PUT", Pattern: "/api/v1/canvases/{id}"}: {
			Resource:           "canvases",
			Action:             "update",
			DomainType:         models.DomainTypeOrganization,
			ResourcePathParams: []string{IDPathParam},
		},
		{Method: "PUT", Pattern: "/api/v1/groups/{group_name}"}: {
			Resource:                "groups",
			Action:                  "update",
			DomainType:              models.DomainTypeOrganization,
			RequiredLicenseFeatures: []licensing.Feature{licensing.FeatureGroups},
		},
		{Method: "PUT", Pattern: "/api/v1/organizations/{id}/integrations/{integration_id}/capabilities"}: {
			Resource:   "integrations",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "PUT", Pattern: "/api/v1/organizations/{id}/integrations/{integration_id}/properties"}: {
			Resource:   "integrations",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "PUT", Pattern: "/api/v1/organizations/{id}/integrations/{integration_id}/secrets"}: {
			Resource:   "integrations",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "PUT", Pattern: "/api/v1/roles/{role_name}"}: {
			Resource:                "roles",
			Action:                  "update",
			DomainType:              models.DomainTypeOrganization,
			RequiredLicenseFeatures: []licensing.Feature{licensing.FeatureCustomRoles},
		},
		{Method: "PUT", Pattern: "/api/v1/secrets/{id_or_name}/keys/{key_name}"}: {
			Resource:   "secrets",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/sso/connection"}: {
			Resource:   "sso",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "PUT", Pattern: "/api/v1/sso/connection"}: {
			Resource:                "sso",
			Action:                  "update",
			DomainType:              models.DomainTypeOrganization,
			RequiredLicenseFeatures: []licensing.Feature{licensing.FeatureSSO},
		},
		{Method: "POST", Pattern: "/api/v1/sso/connection/activate"}: {
			Resource:                "sso",
			Action:                  "update",
			DomainType:              models.DomainTypeOrganization,
			RequiredLicenseFeatures: []licensing.Feature{licensing.FeatureSSO},
		},
		{Method: "POST", Pattern: "/api/v1/sso/connection/disable"}: {
			Resource:   "sso",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "DELETE", Pattern: "/api/v1/sso/connection"}: {
			Resource:   "sso",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/sso/domains"}: {
			Resource:   "sso",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "POST", Pattern: "/api/v1/sso/domains"}: {
			Resource:                "sso",
			Action:                  "update",
			DomainType:              models.DomainTypeOrganization,
			RequiredLicenseFeatures: []licensing.Feature{licensing.FeatureSSO},
		},
		{Method: "POST", Pattern: "/api/v1/sso/domains/{id}/verify"}: {
			Resource:                "sso",
			Action:                  "update",
			DomainType:              models.DomainTypeOrganization,
			RequiredLicenseFeatures: []licensing.Feature{licensing.FeatureSSO},
		},
		{Method: "DELETE", Pattern: "/api/v1/sso/domains/{id}"}: {
			Resource:   "sso",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "GET", Pattern: "/api/v1/sso/scim-tokens"}: {
			Resource:   "sso",
			Action:     "read",
			DomainType: models.DomainTypeOrganization,
		},
		{Method: "POST", Pattern: "/api/v1/sso/scim-tokens"}: {
			Resource:                "sso",
			Action:                  "update",
			DomainType:              models.DomainTypeOrganization,
			RequiredLicenseFeatures: []licensing.Feature{licensing.FeatureSSO},
		},
		{Method: "DELETE", Pattern: "/api/v1/sso/scim-tokens/{id}"}: {
			Resource:   "sso",
			Action:     "update",
			DomainType: models.DomainTypeOrganization,
		},
	}
}

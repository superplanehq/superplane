package authorization

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
)

func TestResourceIDsFromPathParams(t *testing.T) {
	t.Run("returns canvas id from canvas_id path param", func(t *testing.T) {
		resourceIDs := resourceIDsFromPathParams(
			map[string]string{"canvas_id": "canvas-123"},
			[]string{CanvasIDPathParam},
		)
		require.Equal(t, []string{"canvas-123"}, resourceIDs)
	})

	t.Run("returns id from id path param", func(t *testing.T) {
		resourceIDs := resourceIDsFromPathParams(
			map[string]string{"id": "canvas-123"},
			[]string{IDPathParam},
		)
		require.Equal(t, []string{"canvas-123"}, resourceIDs)
	})

	t.Run("returns nil when path param is missing", func(t *testing.T) {
		resourceIDs := resourceIDsFromPathParams(map[string]string{}, []string{CanvasIDPathParam})
		assert.Nil(t, resourceIDs)
	})
}

func TestCanvasAuthorizationRulesUseCanvasUpdateForStaging(t *testing.T) {
	rules := DefaultAuthorizationRules()

	tests := []struct {
		route         HTTPRoute
		action        string
		legacyActions []string
	}{
		{route: HTTPRoute{Method: http.MethodGet, Pattern: "/api/v1/canvases/{canvas_id}/versions"}, action: "read"},
		{route: HTTPRoute{Method: http.MethodGet, Pattern: "/api/v1/canvases/{canvas_id}/staging"}, action: "read"},
		{
			route:         HTTPRoute{Method: http.MethodPut, Pattern: "/api/v1/canvases/{canvas_id}/staging"},
			action:        "update",
			legacyActions: []string{"update_version"},
		},
		{
			route:         HTTPRoute{Method: http.MethodDelete, Pattern: "/api/v1/canvases/{canvas_id}/staging"},
			action:        "update",
			legacyActions: []string{"update_version"},
		},
		{route: HTTPRoute{Method: http.MethodPost, Pattern: "/api/v1/canvases/{canvas_id}/staging/commit"}, action: "update"},
		{route: HTTPRoute{Method: http.MethodPut, Pattern: "/api/v1/canvases/{id}"}, action: "update"},
		{route: HTTPRoute{Method: http.MethodDelete, Pattern: "/api/v1/canvases/{id}"}, action: "delete"},
	}

	for _, tt := range tests {
		t.Run(tt.route.String(), func(t *testing.T) {
			rule, ok := rules[tt.route]
			require.True(t, ok)
			assert.Equal(t, "canvases", rule.Resource)
			assert.Equal(t, tt.action, rule.Action)
			assert.Equal(t, tt.legacyActions, rule.LegacyActions)
		})
	}
}

func TestHasRequiredScopedTokenPermissionForScopes(t *testing.T) {
	ruleWithIDPathParam := AuthorizationRule{
		Resource:           "canvases",
		Action:             "read",
		DomainType:         models.DomainTypeOrganization,
		ResourcePathParams: []string{IDPathParam},
	}
	ruleWithCanvasPathParam := AuthorizationRule{
		Resource:           "canvases",
		Action:             "read",
		DomainType:         models.DomainTypeOrganization,
		ResourcePathParams: []string{CanvasIDPathParam},
	}
	stagingDraftWriteRule := AuthorizationRule{
		Resource:           "canvases",
		Action:             "update",
		DomainType:         models.DomainTypeOrganization,
		ResourcePathParams: []string{CanvasIDPathParam},
		LegacyActions:      []string{"update_version"},
	}
	liveWriteRule := AuthorizationRule{
		Resource:           "canvases",
		Action:             "update",
		DomainType:         models.DomainTypeOrganization,
		ResourcePathParams: []string{CanvasIDPathParam},
	}

	tests := []struct {
		name        string
		scopes      string
		pathParams  map[string]string
		rule        AuthorizationRule
		expectAllow bool
	}{
		{
			name:        "allows request without scoped token scopes",
			scopes:      "",
			pathParams:  map[string]string{},
			rule:        ruleWithIDPathParam,
			expectAllow: true,
		},
		{
			name:        "rejects malformed scoped token scopes metadata",
			scopes:      "not-json",
			pathParams:  map[string]string{},
			rule:        ruleWithIDPathParam,
			expectAllow: false,
		},
		{
			name:        "allows matching permission without resource scoping",
			scopes:      marshalScopes(t, []string{"canvases:read"}),
			pathParams:  map[string]string{},
			rule:        ruleWithIDPathParam,
			expectAllow: true,
		},
		{
			name:        "allows matching permission with id path param",
			scopes:      marshalScopes(t, []string{"canvases:read:canvas-123"}),
			pathParams:  map[string]string{"id": "canvas-123"},
			rule:        ruleWithIDPathParam,
			expectAllow: true,
		},
		{
			name:        "rejects resource scoped permission when path param is missing",
			scopes:      marshalScopes(t, []string{"canvases:read:canvas-123"}),
			pathParams:  map[string]string{},
			rule:        ruleWithIDPathParam,
			expectAllow: false,
		},
		{
			name:        "allows matching permission with canvas path param",
			scopes:      marshalScopes(t, []string{"canvases:read:canvas-123"}),
			pathParams:  map[string]string{"canvas_id": "canvas-123"},
			rule:        ruleWithCanvasPathParam,
			expectAllow: true,
		},
		{
			name:        "rejects non matching permission with canvas path param",
			scopes:      marshalScopes(t, []string{"canvases:read:canvas-456"}),
			pathParams:  map[string]string{"canvas_id": "canvas-123"},
			rule:        ruleWithCanvasPathParam,
			expectAllow: false,
		},
		{
			name:        "rejects permission with wrong action",
			scopes:      marshalScopes(t, []string{"canvases:update"}),
			pathParams:  map[string]string{"canvas_id": "canvas-123"},
			rule:        ruleWithCanvasPathParam,
			expectAllow: false,
		},
		{
			name:        "allows legacy draft write action for staging route",
			scopes:      marshalScopes(t, []string{"canvases:update_version:canvas-123"}),
			pathParams:  map[string]string{"canvas_id": "canvas-123"},
			rule:        stagingDraftWriteRule,
			expectAllow: true,
		},
		{
			name:        "rejects legacy draft write action for live update route",
			scopes:      marshalScopes(t, []string{"canvases:update_version:canvas-123"}),
			pathParams:  map[string]string{"canvas_id": "canvas-123"},
			rule:        liveWriteRule,
			expectAllow: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			allowed := HasRequiredScopedTokenPermissionForScopes(tt.scopes, tt.pathParams, tt.rule)
			assert.Equal(t, tt.expectAllow, allowed)
		})
	}
}

func TestGatewayAuthorizerAllowsLegacyCanvasUpdateVersionOnlyForStagingDraftWrites(t *testing.T) {
	clearOrganizationPermissionCacheForTest()
	authorizer := NewGatewayAuthorizer(actionPermissionChecker{
		"canvases:update_version": true,
	})
	r := httptestRequest(t, map[string]string{
		"x-user-id":         "22222222-2222-4222-8222-222222222222",
		"x-organization-id": "11111111-1111-4111-8111-111111111111",
	})
	pathParams := map[string]string{"canvas_id": "canvas-123"}

	tests := []struct {
		name      string
		route     HTTPRoute
		expectErr bool
	}{
		{
			name:  "allows staging edit",
			route: HTTPRoute{Method: http.MethodPut, Pattern: "/api/v1/canvases/{canvas_id}/staging"},
		},
		{
			name:  "allows staging discard",
			route: HTTPRoute{Method: http.MethodDelete, Pattern: "/api/v1/canvases/{canvas_id}/staging"},
		},
		{
			name:      "rejects staging commit",
			route:     HTTPRoute{Method: http.MethodPost, Pattern: "/api/v1/canvases/{canvas_id}/staging/commit"},
			expectErr: true,
		},
		{
			name:      "rejects live canvas update",
			route:     HTTPRoute{Method: http.MethodPut, Pattern: "/api/v1/canvases/{id}"},
			expectErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := authorizer.AuthorizeHTTP(context.Background(), r, tt.route, pathParams)
			if tt.expectErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
		})
	}
}

func TestPermissionsFromScopedTokenScopes(t *testing.T) {
	t.Run("parses scoped token scopes", func(t *testing.T) {
		permissions, err := permissionsFromScopedTokenScopes(
			marshalScopes(t, []string{"canvases:read:canvas-123"}),
		)

		require.NoError(t, err)
		require.Len(t, permissions, 1)
		assert.Equal(t, "canvases", permissions[0].ResourceType)
		assert.Equal(t, "read", permissions[0].Action)
		assert.Equal(t, []string{"canvas-123"}, permissions[0].Resources)
	})
}

func TestGatewayAuthorizerSetsOrganizationContext(t *testing.T) {
	authorizer := NewGatewayAuthorizer(allowingPermissionChecker{})
	organizationID := "11111111-1111-4111-8111-111111111111"
	r := httptestRequest(t, map[string]string{
		"x-user-id":         "22222222-2222-4222-8222-222222222222",
		"x-organization-id": organizationID,
	})

	ctx, err := authorizer.AuthorizeHTTP(
		context.Background(),
		r,
		HTTPRoute{Method: http.MethodGet, Pattern: "/api/v1/canvases/{id}"},
		map[string]string{"id": "canvas-123"},
	)
	require.NoError(t, err)
	assert.Equal(t, organizationID, ctx.Value(OrganizationContextKey))
	assert.Equal(t, models.DomainTypeOrganization, ctx.Value(DomainTypeContextKey))
	assert.Equal(t, organizationID, ctx.Value(DomainIdContextKey))
	assert.Equal(t, "canvas-123", PathParamsFromContext(ctx)["id"])
}

func TestSetFactoryVisibilityRequiresPublish(t *testing.T) {
	rules := DefaultAuthorizationRules()
	rule, ok := rules[HTTPRoute{Method: http.MethodPut, Pattern: "/api/v1/factories/{id}/visibility"}]
	require.True(t, ok)
	assert.Equal(t, "factories", rule.Resource)
	assert.Equal(t, "publish", rule.Action)
	assert.Equal(t, []string{IDPathParam}, rule.ResourcePathParams)
	assert.Equal(t, []string{features.FeatureFactories}, rule.RequiredExperimentalFeatures)
}

func TestDefaultAuthorizationRulesAreKeyedByHTTPRoute(t *testing.T) {
	rules := DefaultAuthorizationRules()

	rule, ok := rules[HTTPRoute{Method: http.MethodGet, Pattern: "/api/v1/canvases/{id}"}]
	require.True(t, ok)
	assert.Equal(t, "canvases", rule.Resource)
	assert.Equal(t, "read", rule.Action)
	assert.Equal(t, []string{IDPathParam}, rule.ResourcePathParams)
}

func TestCreateFactoryAutomationUsesTemplateSpecificFeatureGuards(t *testing.T) {
	rules := DefaultAuthorizationRules()
	rule, ok := rules[HTTPRoute{
		Method:  http.MethodPost,
		Pattern: "/api/v1/factories/{factory_id}/automations",
	}]
	require.True(t, ok)
	assert.Equal(t, []string{features.FeatureFactories}, rule.RequiredExperimentalFeatures)
}

func TestCreditPurchaseRoutesRequireOrganizationUpdate(t *testing.T) {
	rules := DefaultAuthorizationRules()
	for _, route := range []HTTPRoute{
		{Method: http.MethodGet, Pattern: "/api/v1/organizations/{id}/hosted-credit-checkout-quote"},
		{Method: http.MethodPost, Pattern: "/api/v1/organizations/{id}/hosted-credit-checkout"},
	} {
		rule, ok := rules[route]
		require.True(t, ok, route.String())
		assert.Equal(t, "org", rule.Resource)
		assert.Equal(t, "update", rule.Action)
		assert.Equal(t, models.DomainTypeOrganization, rule.DomainType)
	}
}

func TestSchedulePreviewRequiresScheduledIntakeFeature(t *testing.T) {
	rule, ok := DefaultAuthorizationRules()[HTTPRoute{Method: http.MethodPost, Pattern: "/api/v1/factories/{factory_id}/scheduled-intake/preview"}]
	require.True(t, ok)
	assert.Equal(t, "factories", rule.Resource)
	assert.Equal(t, "read", rule.Action)
	assert.Equal(t, []string{features.FeatureFactories, features.FeatureFactoryScheduledIntake}, rule.RequiredExperimentalFeatures)
}

func TestMergeabilityRouteRequiresPullRequestStatusFeature(t *testing.T) {
	rules := DefaultAuthorizationRules()
	rule, ok := rules[HTTPRoute{Method: http.MethodGet, Pattern: "/api/v1/factories/{factory_id}/prs/{pr_id}/mergeability"}]
	require.True(t, ok)
	assert.Equal(t, "work_orders", rule.Resource)
	assert.Equal(t, "read", rule.Action)
	assert.Equal(t, []string{features.FeatureFactories, features.FeatureFactoryPullRequestMerge}, rule.RequiredExperimentalFeatures)
	_, exists := rules[HTTPRoute{Method: http.MethodPost, Pattern: "/api/v1/factories/{factory_id}/prs/{pr_id}/merge"}]
	assert.False(t, exists)
}

func TestFactoryStageRunRoutesRequireCanvasRead(t *testing.T) {
	rules := DefaultAuthorizationRules()
	for _, pattern := range []string{
		"/api/v1/factories/{factory_id}/stage-runs",
		"/api/v1/factories/{factory_id}/stage-runs/summary",
		"/api/v1/factories/{factory_id}/stage-runs/{run_id}",
	} {
		rule, ok := rules[HTTPRoute{Method: http.MethodGet, Pattern: pattern}]
		require.True(t, ok, pattern)
		assert.Equal(t, "canvases", rule.Resource, pattern)
		assert.Equal(t, "read", rule.Action, pattern)
	}
}

func TestContinueFixesRouteRequiresWorkOrderUpdate(t *testing.T) {
	rule, ok := DefaultAuthorizationRules()[HTTPRoute{Method: http.MethodPost, Pattern: "/api/v1/factories/{factory_id}/prs/{pr_id}/continue-fixes"}]
	require.True(t, ok)
	assert.Equal(t, "work_orders", rule.Resource)
	assert.Equal(t, "update", rule.Action)
	assert.Equal(t, []string{features.FeatureFactories}, rule.RequiredExperimentalFeatures)
}

func TestWorkOrderCheckRoutesRequireWorkOrderUpdate(t *testing.T) {
	rules := DefaultAuthorizationRules()
	routes := []HTTPRoute{
		{Method: http.MethodPost, Pattern: "/api/v1/factories/{factory_id}/orders/{order_id}/checks"},
		{Method: http.MethodPost, Pattern: "/api/v1/factories/{factory_id}/orders/{order_id}/checks/remove"},
	}
	for _, route := range routes {
		rule, ok := rules[route]
		require.True(t, ok, route.String())
		assert.Equal(t, "work_orders", rule.Resource)
		assert.Equal(t, "update", rule.Action)
		assert.Equal(t, []string{features.FeatureFactories}, rule.RequiredExperimentalFeatures)
	}
}

func TestAgentResourceRoutesRequireFactoriesFeature(t *testing.T) {
	rules := DefaultAuthorizationRules()
	required := []string{features.FeatureFactories}
	routes := []HTTPRoute{
		{Method: http.MethodGet, Pattern: "/api/v1/factories/{factory_id}/agent-resources"},
		{Method: http.MethodPost, Pattern: "/api/v1/factories/{factory_id}/agent-resources"},
		{Method: http.MethodPatch, Pattern: "/api/v1/factories/{factory_id}/agent-resources/{resource_id}"},
		{Method: http.MethodDelete, Pattern: "/api/v1/factories/{factory_id}/agent-resources/{resource_id}"},
		{Method: http.MethodPost, Pattern: "/api/v1/factories/{factory_id}/agent-resources/{resource_id}/restore"},
	}
	for _, route := range routes {
		rule, ok := rules[route]
		require.True(t, ok, route.String())
		assert.Equal(t, "factories", rule.Resource)
		if route.Pattern == "/api/v1/factories/{factory_id}/agent-resources/{resource_id}/restore" {
			assert.Equal(t, []string{features.FeatureFactories, features.FeatureWorkspaceSkills}, rule.RequiredExperimentalFeatures)
		} else {
			assert.Equal(t, required, rule.RequiredExperimentalFeatures)
		}
		if route.Method == http.MethodGet {
			assert.Equal(t, "read", rule.Action)
			continue
		}
		assert.Equal(t, "update", rule.Action)
	}
}

func TestMCPClientRoutesRequireSuperPlaneMCPServerFeature(t *testing.T) {
	rules := DefaultAuthorizationRules()
	required := []string{features.FeatureFactories, features.FeatureSuperPlaneMCPServer}
	listRule, ok := rules[HTTPRoute{Method: http.MethodGet, Pattern: "/api/v1/factories/{factory_id}/mcp-clients"}]
	require.True(t, ok)
	assert.Equal(t, "factories", listRule.Resource)
	assert.Equal(t, "read", listRule.Action)
	assert.Equal(t, required, listRule.RequiredExperimentalFeatures)

	revokeRule, ok := rules[HTTPRoute{Method: http.MethodDelete, Pattern: "/api/v1/factories/{factory_id}/mcp-clients/{client_id}"}]
	require.True(t, ok)
	assert.Equal(t, "factories", revokeRule.Resource)
	assert.Equal(t, "update", revokeRule.Action)
	assert.Equal(t, required, revokeRule.RequiredExperimentalFeatures)
}

func TestMCPToolAndOAuthRoutesRequireFactoriesFeature(t *testing.T) {
	rules := DefaultAuthorizationRules()
	required := []string{features.FeatureFactories}
	routes := []HTTPRoute{
		{Method: http.MethodGet, Pattern: "/api/v1/factories/{factory_id}/agent-resources/{resource_id}/tools"},
		{Method: http.MethodPost, Pattern: "/api/v1/factories/{factory_id}/agent-resources/{resource_id}/oauth:start"},
		{Method: http.MethodPost, Pattern: "/api/v1/factories/{factory_id}/agent-resources/{resource_id}/oauth:disconnect"},
	}
	for _, route := range routes {
		rule, ok := rules[route]
		require.True(t, ok, route.String())
		assert.Equal(t, "factories", rule.Resource)
		assert.Equal(t, required, rule.RequiredExperimentalFeatures)
		if route.Method == http.MethodGet {
			assert.Equal(t, "read", rule.Action)
			continue
		}
		assert.Equal(t, "update", rule.Action)
	}
}

func TestRefreshBacklogUsesWorkOrderUpdate(t *testing.T) {
	rules := DefaultAuthorizationRules()
	rule, ok := rules[HTTPRoute{
		Method:  http.MethodPost,
		Pattern: "/api/v1/factories/{factory_id}/backlog/refresh",
	}]
	require.True(t, ok)
	assert.Equal(t, "work_orders", rule.Resource)
	assert.Equal(t, "update", rule.Action)
	assert.Equal(t, []string{features.FeatureFactories}, rule.RequiredExperimentalFeatures)
}

func TestPlanningSessionRoutesUseWorkOrderPermissions(t *testing.T) {
	rules := DefaultAuthorizationRules()
	requiredFeatures := []string{features.FeatureFactories}
	routes := []HTTPRoute{
		{Method: http.MethodGet, Pattern: "/api/v1/factories/{factory_id}/planning-sessions/{session_id}"},
		{Method: http.MethodGet, Pattern: "/api/v1/factories/{factory_id}/work-orders/{work_order_id}/planning-session"},
		{Method: http.MethodPost, Pattern: "/api/v1/factories/{factory_id}/planning-sessions/{session_id}/end"},
		{Method: http.MethodPost, Pattern: "/api/v1/factories/{factory_id}/planning-sessions/{session_id}/messages"},
		{Method: http.MethodPost, Pattern: "/api/v1/factories/{factory_id}/planning-sessions/{session_id}/survey-answer"},
	}

	for _, route := range routes {
		rule, ok := rules[route]
		require.True(t, ok, route.String())
		assert.Equal(t, requiredFeatures, rule.RequiredExperimentalFeatures)
	}

	describe, ok := rules[HTTPRoute{Method: http.MethodGet, Pattern: "/api/v1/factories/{factory_id}/planning-sessions/{session_id}"}]
	require.True(t, ok)
	assert.Equal(t, "read", describe.Action)
}

func TestSetUserOwnerRouteUsesMembersUpdate(t *testing.T) {
	rules := DefaultAuthorizationRules()

	rule, ok := rules[HTTPRoute{Method: http.MethodPatch, Pattern: "/api/v1/organizations/{id}/users/{user_id}/owner"}]
	require.True(t, ok)
	assert.Equal(t, "members", rule.Resource)
	assert.Equal(t, "update", rule.Action)
}

func TestListSelectableLLMModelsUsesOrgRead(t *testing.T) {
	rules := DefaultAuthorizationRules()

	rule, ok := rules[HTTPRoute{Method: http.MethodGet, Pattern: "/api/v1/organizations/{id}/selectable-llm-models"}]
	require.True(t, ok)
	assert.Equal(t, "org", rule.Resource)
	assert.Equal(t, "read", rule.Action)
}

func TestFileRoutesUseFactoryAndWorkOrderPermissions(t *testing.T) {
	rules := DefaultAuthorizationRules()

	createWorkspace, ok := rules[HTTPRoute{Method: http.MethodPost, Pattern: "/api/v1/factories/{factory_id}/files"}]
	require.True(t, ok)
	assert.Equal(t, "work_orders", createWorkspace.Resource)
	assert.Equal(t, "create", createWorkspace.Action)
	assert.Equal(t, []string{features.FeatureFactories}, createWorkspace.RequiredExperimentalFeatures)

	listWorkspace, ok := rules[HTTPRoute{Method: http.MethodGet, Pattern: "/api/v1/factories/{factory_id}/files"}]
	require.True(t, ok)
	assert.Equal(t, "factories", listWorkspace.Resource)
	assert.Equal(t, "read", listWorkspace.Action)

	createTask, ok := rules[HTTPRoute{Method: http.MethodPost, Pattern: "/api/v1/factories/{factory_id}/orders/{order_id}/files"}]
	require.True(t, ok)
	assert.Equal(t, "work_orders", createTask.Resource)
	assert.Equal(t, "update", createTask.Action)

	listTask, ok := rules[HTTPRoute{Method: http.MethodGet, Pattern: "/api/v1/factories/{factory_id}/orders/{order_id}/files"}]
	require.True(t, ok)
	assert.Equal(t, "work_orders", listTask.Resource)
	assert.Equal(t, "read", listTask.Action)
}

func TestListOrganizationCreditGrantsUsesOrgRead(t *testing.T) {
	rules := DefaultAuthorizationRules()

	rule, ok := rules[HTTPRoute{Method: http.MethodGet, Pattern: "/api/v1/organizations/{id}/credit-grants"}]
	require.True(t, ok)
	assert.Equal(t, "org", rule.Resource)
	assert.Equal(t, "read", rule.Action)
}

func TestListOrganizationRunnerFleetsUsesOrgRead(t *testing.T) {
	rules := DefaultAuthorizationRules()

	rule, ok := rules[HTTPRoute{Method: http.MethodGet, Pattern: "/api/v1/organizations/{id}/fleets/available"}]
	require.True(t, ok)
	assert.Equal(t, "org", rule.Resource)
	assert.Equal(t, "read", rule.Action)
	assert.Equal(t, models.DomainTypeOrganization, rule.DomainType)
}

func TestDescribeOrganizationBillingUsesOrgRead(t *testing.T) {
	rules := DefaultAuthorizationRules()

	rule, ok := rules[HTTPRoute{Method: http.MethodGet, Pattern: "/api/v1/organizations/{id}/billing"}]
	require.True(t, ok)
	assert.Equal(t, "org", rule.Resource)
	assert.Equal(t, "read", rule.Action)
}

func TestBillingMutationsUseOrgUpdate(t *testing.T) {
	rules := DefaultAuthorizationRules()
	for _, path := range []string{
		"/api/v1/organizations/{id}/business-checkout",
		"/api/v1/organizations/{id}/billing/select-plan",
		"/api/v1/organizations/{id}/billing/payment-method-session",
		"/api/v1/organizations/{id}/billing/seats/preview",
		"/api/v1/organizations/{id}/billing/seats/purchase",
	} {
		t.Run(path, func(t *testing.T) {
			rule, ok := rules[HTTPRoute{Method: http.MethodPost, Pattern: path}]
			require.True(t, ok)
			assert.Equal(t, "org", rule.Resource)
			assert.Equal(t, "update", rule.Action)
			assert.Equal(t, models.DomainTypeOrganization, rule.DomainType)
			assert.Empty(t, rule.RequiredExperimentalFeatures)
		})
	}
}

func TestSyncOrganizationBillingUsesOrgRead(t *testing.T) {
	rules := DefaultAuthorizationRules()

	rule, ok := rules[HTTPRoute{Method: http.MethodPost, Pattern: "/api/v1/organizations/{id}/billing/sync"}]
	require.True(t, ok)
	assert.Equal(t, "org", rule.Resource)
	assert.Equal(t, "read", rule.Action)
}

func TestCancelOrganizationSubscriptionUsesOrgUpdate(t *testing.T) {
	rules := DefaultAuthorizationRules()

	rule, ok := rules[HTTPRoute{Method: http.MethodPost, Pattern: "/api/v1/organizations/{id}/billing/cancel"}]
	require.True(t, ok)
	assert.Equal(t, "org", rule.Resource)
	assert.Equal(t, "update", rule.Action)
}

func TestResumeOrganizationSubscriptionUsesOrgUpdate(t *testing.T) {
	rules := DefaultAuthorizationRules()

	rule, ok := rules[HTTPRoute{Method: http.MethodPost, Pattern: "/api/v1/organizations/{id}/billing/resume"}]
	require.True(t, ok)
	assert.Equal(t, "org", rule.Resource)
	assert.Equal(t, "update", rule.Action)
}

func TestNotificationSettingsRoutesUseNotificationsPermission(t *testing.T) {
	rules := DefaultAuthorizationRules()

	getRule, ok := rules[HTTPRoute{Method: http.MethodGet, Pattern: "/api/v1/me/notification-settings"}]
	require.True(t, ok)
	assert.Equal(t, "notifications", getRule.Resource)
	assert.Equal(t, "read", getRule.Action)
	assert.Equal(t, []string{features.FeatureFactories}, getRule.RequiredExperimentalFeatures)

	putRule, ok := rules[HTTPRoute{Method: http.MethodPut, Pattern: "/api/v1/me/notification-settings"}]
	require.True(t, ok)
	assert.Equal(t, "notifications", putRule.Resource)
	assert.Equal(t, "update", putRule.Action)
	assert.Equal(t, []string{features.FeatureFactories}, putRule.RequiredExperimentalFeatures)
}

func httptestRequest(t *testing.T, headers map[string]string) *http.Request {
	t.Helper()

	r, err := http.NewRequest(http.MethodGet, "http://example.com", nil)
	require.NoError(t, err)

	for key, value := range headers {
		r.Header.Set(key, value)
	}

	return r
}

func marshalScopes(t *testing.T, scopes []string) string {
	t.Helper()

	payload, err := json.Marshal(scopes)
	require.NoError(t, err)
	return string(payload)
}

type actionPermissionChecker map[string]bool

func (c actionPermissionChecker) CheckOrganizationPermission(_ context.Context, _, _, resource, action string) (bool, error) {
	return c[resource+":"+action], nil
}

func TestPullRequestImportAuthorization(t *testing.T) {
	org, err := models.CreateOrganization("pr-import-"+uuid.NewString(), "")
	require.NoError(t, err)
	// Disabled cache entries fall back to the stored feature setting.
	require.NoError(t, models.DisableExperimentalFeature(org.ID, features.FeatureFactories))
	orgID := org.ID.String()
	t.Cleanup(clearOrganizationPermissionCacheForTest)
	t.Cleanup(clearOrgExperimentalFeatureCacheForTest)
	for _, scenario := range []struct {
		name, method, path        string
		permissions               actionPermissionChecker
		scopes                    []string
		factoriesEnabled, allowed bool
	}{
		{"search allows task read without import flag", "GET", "/candidates", actionPermissionChecker{"work_orders:read": true}, nil, true, true},
		{"search denies create only", "GET", "/candidates", actionPermissionChecker{"work_orders:create": true}, nil, true, false},
		{"import allows create and update without import flag", "POST", "", actionPermissionChecker{"work_orders:create": true, "work_orders:update": true}, nil, true, true},
		{"import denies create only", "POST", "", actionPermissionChecker{"work_orders:create": true}, nil, true, false},
		{"import denies update only", "POST", "", actionPermissionChecker{"work_orders:update": true}, nil, true, false},
		{"scoped search token needs read", "GET", "/candidates", actionPermissionChecker{"work_orders:read": true}, []string{"work_orders:create"}, true, false},
		{"scoped search token allows read", "GET", "/candidates", actionPermissionChecker{"work_orders:read": true}, []string{"work_orders:read"}, true, true},
		{"scoped token needs create", "POST", "", actionPermissionChecker{"work_orders:create": true, "work_orders:update": true}, []string{"work_orders:update"}, true, false},
		{"scoped token needs update", "POST", "", actionPermissionChecker{"work_orders:create": true, "work_orders:update": true}, []string{"work_orders:create"}, true, false},
		{"scoped token allows both", "POST", "", actionPermissionChecker{"work_orders:create": true, "work_orders:update": true}, []string{"work_orders:create", "work_orders:update"}, true, true},
		{"factories off denies search", "GET", "/candidates", actionPermissionChecker{"work_orders:read": true}, nil, false, false},
		{"factories off denies import", "POST", "", actionPermissionChecker{"work_orders:create": true, "work_orders:update": true}, nil, false, false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			clearOrganizationPermissionCacheForTest()
			SetOrgExperimentalFeatureCache(uuid.MustParse(orgID), features.FeatureFactories, scenario.factoriesEnabled)
			headers := map[string]string{"x-user-id": "22222222-2222-4222-8222-222222222222", "x-organization-id": orgID}
			if scenario.scopes != nil {
				headers["x-token-scopes"] = marshalScopes(t, scenario.scopes)
			}
			_, err := NewGatewayAuthorizer(scenario.permissions).AuthorizeHTTP(context.Background(), httptestRequest(t, headers), HTTPRoute{Method: scenario.method, Pattern: "/api/v1/factories/{factory_id}/pull-request-imports" + scenario.path}, nil)
			assert.Equal(t, scenario.allowed, err == nil)
		})
	}
}

func TestTaskChatRoutesUseWorkOrderPermissions(t *testing.T) {
	rules := DefaultAuthorizationRules()
	requiredFeatures := []string{features.FeatureFactories}
	read := HTTPRoute{Method: http.MethodGet, Pattern: "/api/v1/factories/{factory_id}/work-orders/{work_order_id}/task-chat"}
	updates := []HTTPRoute{
		{Method: http.MethodPost, Pattern: "/api/v1/factories/{factory_id}/work-orders/{work_order_id}/task-chat/messages"},
		{Method: http.MethodPost, Pattern: "/api/v1/factories/{factory_id}/work-orders/{work_order_id}/task-chat/questions/{message_id}/answer"},
		{Method: http.MethodPost, Pattern: "/api/v1/factories/{factory_id}/work-orders/{work_order_id}/task-chat/actions/{message_id}/confirm"},
		{Method: http.MethodPost, Pattern: "/api/v1/factories/{factory_id}/work-orders/{work_order_id}/task-chat/actions/{message_id}/reject"},
		{Method: http.MethodPost, Pattern: "/api/v1/factories/{factory_id}/work-orders/{work_order_id}/task-chat/decisions/{message_id}/unpin"},
		{Method: http.MethodPost, Pattern: "/api/v1/factories/{factory_id}/work-orders/{work_order_id}/task-chat/stop"},
	}

	rule, ok := rules[read]
	require.True(t, ok, read.String())
	assert.Equal(t, "work_orders", rule.Resource)
	assert.Equal(t, "read", rule.Action)
	assert.Equal(t, requiredFeatures, rule.RequiredExperimentalFeatures)

	for _, route := range updates {
		rule, ok := rules[route]
		require.True(t, ok, route.String())
		assert.Equal(t, "work_orders", rule.Resource)
		assert.Equal(t, "update", rule.Action)
		assert.Equal(t, requiredFeatures, rule.RequiredExperimentalFeatures)
	}
}

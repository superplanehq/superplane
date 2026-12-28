package authorization

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestOrgHasExperimentalFeature(t *testing.T) {
	t.Run("released feature short-circuits without cache or database", func(t *testing.T) {
		t.Cleanup(clearOrgExperimentalFeatureCacheForTest)

		enabled, err := orgHasExperimentalFeature(uuid.New(), features.FeatureSuperPlaneMCPServer)
		require.NoError(t, err)
		assert.True(t, enabled)
	})

	t.Run("cached enabled short-circuits without loading organization", func(t *testing.T) {
		t.Cleanup(clearOrgExperimentalFeatureCacheForTest)

		orgID := uuid.New()
		const featureID = "exp-feature"
		SetOrgExperimentalFeatureCache(orgID, featureID, true)

		enabled, err := orgHasExperimentalFeature(orgID, featureID)
		require.NoError(t, err)
		assert.True(t, enabled)
	})

	t.Run("cached enabled expires after ttl", func(t *testing.T) {
		t.Cleanup(clearOrgExperimentalFeatureCacheForTest)
		originalNow := experimentalFeatureCacheNow
		t.Cleanup(func() { experimentalFeatureCacheNow = originalNow })

		start := time.Now()
		experimentalFeatureCacheNow = func() time.Time { return start }

		orgID := uuid.New()
		const featureID = "exp-feature"
		SetOrgExperimentalFeatureCache(orgID, featureID, true)

		cached, ok := cachedOrgExperimentalFeatureEnabled(orgID, featureID)
		require.True(t, ok)
		assert.True(t, cached)

		experimentalFeatureCacheNow = func() time.Time { return start.Add(experimentalFeatureCacheTTL + time.Minute) }

		cached, ok = cachedOrgExperimentalFeatureEnabled(orgID, featureID)
		assert.False(t, ok)
		assert.False(t, cached)
	})

	t.Run("cached disabled reloads from database", func(t *testing.T) {
		require.NoError(t, database.TruncateTables())
		t.Cleanup(clearOrgExperimentalFeatureCacheForTest)

		org, err := models.CreateOrganization("auth-expfeat-cache-disabled", "")
		require.NoError(t, err)

		require.NoError(t, models.EnableExperimentalFeature(org.ID, "exp-feature"))
		SetOrgExperimentalFeatureCache(org.ID, "exp-feature", false)

		enabled, err := orgHasExperimentalFeature(org.ID, "exp-feature")
		require.NoError(t, err)
		assert.True(t, enabled)
	})

	t.Run("database result is cached after load", func(t *testing.T) {
		require.NoError(t, database.TruncateTables())
		t.Cleanup(clearOrgExperimentalFeatureCacheForTest)

		org, err := models.CreateOrganization("auth-expfeat-cache-store", "")
		require.NoError(t, err)
		require.NoError(t, models.EnableExperimentalFeature(org.ID, "exp-feature"))

		enabled, err := orgHasExperimentalFeature(org.ID, "exp-feature")
		require.NoError(t, err)
		assert.True(t, enabled)

		cached, ok := cachedOrgExperimentalFeatureEnabled(org.ID, "exp-feature")
		require.True(t, ok)
		assert.True(t, cached)
	})
}

func TestCheckRequiredExperimentalFeatures(t *testing.T) {
	t.Run("released feature passes without organization lookup", func(t *testing.T) {
		err := checkRequiredExperimentalFeatures(context.Background(), uuid.NewString(), AuthorizationRule{
			RequiredExperimentalFeatures: []string{features.FeatureSuperPlaneMCPServer},
		})
		require.NoError(t, err)
	})

	t.Run("unreleased feature denied when not enabled", func(t *testing.T) {
		const unreleasedFeature = "test_unreleased_feature"
		t.Cleanup(features.WithRegistryForTest([]features.Feature{{ID: unreleasedFeature, Label: unreleasedFeature}}))
		t.Cleanup(clearOrgExperimentalFeatureCacheForTest)
		require.NoError(t, database.TruncateTables())

		org, err := models.CreateOrganization("auth-expfeat-deny", "")
		require.NoError(t, err)

		err = checkRequiredExperimentalFeatures(context.Background(), org.ID.String(), AuthorizationRule{
			RequiredExperimentalFeatures: []string{unreleasedFeature},
		})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
	})

	t.Run("unreleased feature allowed when enabled", func(t *testing.T) {
		const unreleasedFeature = "test_unreleased_feature"
		t.Cleanup(features.WithRegistryForTest([]features.Feature{{ID: unreleasedFeature, Label: unreleasedFeature}}))
		t.Cleanup(clearOrgExperimentalFeatureCacheForTest)
		require.NoError(t, database.TruncateTables())

		org, err := models.CreateOrganization("auth-expfeat-allow", "")
		require.NoError(t, err)
		require.NoError(t, models.EnableExperimentalFeature(org.ID, unreleasedFeature))

		err = checkRequiredExperimentalFeatures(context.Background(), org.ID.String(), AuthorizationRule{
			RequiredExperimentalFeatures: []string{unreleasedFeature},
		})
		require.NoError(t, err)
	})

	t.Run("cache update after disable forces database reload", func(t *testing.T) {
		const unreleasedFeature = "test_unreleased_feature"
		t.Cleanup(features.WithRegistryForTest([]features.Feature{{ID: unreleasedFeature, Label: unreleasedFeature}}))
		t.Cleanup(clearOrgExperimentalFeatureCacheForTest)
		require.NoError(t, database.TruncateTables())

		org, err := models.CreateOrganization("auth-expfeat-disable-cache", "")
		require.NoError(t, err)
		require.NoError(t, models.EnableExperimentalFeature(org.ID, unreleasedFeature))
		SetOrgExperimentalFeatureCache(org.ID, unreleasedFeature, true)

		require.NoError(t, models.DisableExperimentalFeature(org.ID, unreleasedFeature))
		SetOrgExperimentalFeatureCache(org.ID, unreleasedFeature, false)

		err = checkRequiredExperimentalFeatures(context.Background(), org.ID.String(), AuthorizationRule{
			RequiredExperimentalFeatures: []string{unreleasedFeature},
		})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
	})
}

func TestModelSourceRouteAllowsHostedRecoveryWithoutBYOK(t *testing.T) {
	t.Cleanup(clearOrgExperimentalFeatureCacheForTest)
	org, err := models.CreateOrganization("hosted-recovery-"+uuid.NewString()[:8], "")
	require.NoError(t, err)
	require.NoError(t, models.EnableExperimentalFeature(org.ID, features.FeatureFactories))
	request := httptestRequest(t, map[string]string{"x-user-id": uuid.NewString(), "x-organization-id": org.ID.String()})
	_, err = NewGatewayAuthorizer(allowingPermissionChecker{}).AuthorizeHTTP(t.Context(), request,
		HTTPRoute{Method: "POST", Pattern: "/api/v1/factories/{id}/model-source"}, map[string]string{"id": uuid.NewString()})
	require.NoError(t, err)
}

func TestCursorUsageRequiresWorkspaceReadAccess(t *testing.T) {
	t.Cleanup(clearOrgExperimentalFeatureCacheForTest)
	t.Cleanup(clearOrganizationPermissionCacheForTest)
	org, err := models.CreateOrganization("cursor-usage-"+uuid.NewString()[:8], "")
	require.NoError(t, err)
	require.NoError(t, models.EnableExperimentalFeature(org.ID, features.FeatureFactories))
	route := HTTPRoute{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/cursor-usage"}
	authorize := func(read bool) error {
		request := httptestRequest(t, map[string]string{"x-user-id": uuid.NewString(), "x-organization-id": org.ID.String()})
		checker := actionPermissionChecker{"factories:read": read}
		_, err := NewGatewayAuthorizer(checker).AuthorizeHTTP(t.Context(), request, route, nil)
		return err
	}
	require.Equal(t, codes.NotFound, status.Code(authorize(false)))
	require.NoError(t, authorize(true))
}

func TestModelStatusRouteRequiresExperimentalFeature(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	t.Cleanup(clearOrgExperimentalFeatureCacheForTest)
	t.Cleanup(clearOrganizationPermissionCacheForTest)
	org, err := models.CreateOrganization("model-status-auth", "")
	require.NoError(t, err)
	request := httptestRequest(t, map[string]string{"x-user-id": uuid.NewString(), "x-organization-id": org.ID.String()})
	route := HTTPRoute{Method: "GET", Pattern: "/api/v1/me/model-status"}
	authorizer := NewGatewayAuthorizer(actionPermissionChecker{"org:read": true})
	_, err = authorizer.AuthorizeHTTP(t.Context(), request, route, nil)
	require.Equal(t, codes.PermissionDenied, status.Code(err))

	require.NoError(t, models.EnableExperimentalFeature(org.ID, features.FeatureModelStatus))
	_, err = authorizer.AuthorizeHTTP(t.Context(), request, route, nil)
	require.NoError(t, err)

	clearOrganizationPermissionCacheForTest()
	_, err = NewGatewayAuthorizer(actionPermissionChecker{}).AuthorizeHTTP(t.Context(), request, route, nil)
	require.Equal(t, codes.NotFound, status.Code(err))
}

func TestTeamBillingMutationsRequireBillingPermission(t *testing.T) {
	for _, pattern := range []string{
		"/api/v1/organizations/{id}/billing/select-plan",
		"/api/v1/organizations/{id}/billing/seats/preview",
		"/api/v1/organizations/{id}/billing/seats/purchase",
		"/api/v1/organizations/{id}/billing/payment-method-session",
	} {
		t.Run(pattern, func(t *testing.T) {
			t.Cleanup(clearOrgExperimentalFeatureCacheForTest)
			org, err := models.CreateOrganization("checkout-auth-"+uuid.NewString()[:8], "")
			require.NoError(t, err)
			route := HTTPRoute{Method: "POST", Pattern: pattern}
			for _, tc := range []struct {
				name       string
				permission bool
				want       codes.Code
			}{
				{"read permission only", false, codes.NotFound},
				{"billing manager", true, codes.OK},
			} {
				t.Run(tc.name, func(t *testing.T) {
					request := httptestRequest(t, map[string]string{"x-user-id": uuid.NewString(), "x-organization-id": org.ID.String()})
					checker := actionPermissionChecker{"org:read": true, "org:update": tc.permission}
					_, err := NewGatewayAuthorizer(checker).AuthorizeHTTP(t.Context(), request, route, map[string]string{"id": org.ID.String()})
					require.Equal(t, tc.want, status.Code(err))
				})
			}
		})
	}
}

func TestFactoryConfigurationAndWebhookRouteAccess(t *testing.T) {
	t.Cleanup(clearOrgExperimentalFeatureCacheForTest)
	t.Cleanup(clearOrganizationPermissionCacheForTest)
	org, err := models.CreateOrganization("configuration-auth-"+uuid.NewString()[:8], "")
	require.NoError(t, err)
	require.NoError(t, models.EnableExperimentalFeature(org.ID, features.FeatureFactories))

	type routeAccess struct {
		method string
		path   string
		action string
	}
	routes := []routeAccess{
		{"GET", "/api/v1/factories/{factory_id}/configuration", "read"},
		{"PUT", "/api/v1/factories/{factory_id}/configuration/source", "update"},
		{"GET", "/api/v1/factories/{factory_id}/configuration/source/branches", "update"},
		{"POST", "/api/v1/factories/{factory_id}/configuration:plan", "update"},
		{"POST", "/api/v1/factories/{factory_id}/configuration:apply", "update"},
		{"GET", "/api/v1/factories/{factory_id}/webhooks", "read"},
		{"POST", "/api/v1/factories/{factory_id}/webhooks", "update"},
		{"PATCH", "/api/v1/factories/{factory_id}/webhooks/{webhook_id}", "update"},
		{"DELETE", "/api/v1/factories/{factory_id}/webhooks/{webhook_id}", "update"},
		{"POST", "/api/v1/factories/{factory_id}/webhooks/{webhook_id}/secret", "update"},
	}
	for _, route := range routes {
		t.Run(route.method+route.path+" without optional features", func(t *testing.T) {
			request := httptestRequest(t, map[string]string{"x-user-id": uuid.NewString(), "x-organization-id": org.ID.String()})
			_, err := NewGatewayAuthorizer(allowingPermissionChecker{}).AuthorizeHTTP(t.Context(), request,
				HTTPRoute{Method: route.method, Pattern: route.path}, nil)
			require.NoError(t, err)
		})
	}

	pullRequestRoute := HTTPRoute{Method: "POST", Pattern: "/api/v1/factories/{factory_id}/configuration:openPullRequest"}
	request := httptestRequest(t, map[string]string{"x-user-id": uuid.NewString(), "x-organization-id": org.ID.String()})
	_, err = NewGatewayAuthorizer(allowingPermissionChecker{}).AuthorizeHTTP(t.Context(), request, pullRequestRoute, nil)
	require.Equal(t, codes.PermissionDenied, status.Code(err))

	require.NoError(t, models.EnableExperimentalFeature(org.ID, features.FeatureFactoryEditor))
	clearOrgExperimentalFeatureCacheForTest()
	routes = append(routes, routeAccess{pullRequestRoute.Method, pullRequestRoute.Pattern, "update"})

	for _, route := range routes {
		t.Run(route.method+route.path+" permissions", func(t *testing.T) {
			permission := "factories:" + route.action
			for _, scenario := range []struct {
				name        string
				permissions actionPermissionChecker
				scopes      []string
				want        codes.Code
			}{
				{"matching permission", actionPermissionChecker{permission: true}, []string{permission}, codes.OK},
				{"missing permission", actionPermissionChecker{}, []string{permission}, codes.NotFound},
				{"missing token scope", actionPermissionChecker{permission: true}, []string{"work_orders:read"}, codes.NotFound},
			} {
				t.Run(scenario.name, func(t *testing.T) {
					request := httptestRequest(t, map[string]string{
						"x-user-id":         uuid.NewString(),
						"x-organization-id": org.ID.String(),
						"x-token-scopes":    marshalScopes(t, scenario.scopes),
					})
					_, err := NewGatewayAuthorizer(scenario.permissions).AuthorizeHTTP(t.Context(), request,
						HTTPRoute{Method: route.method, Pattern: route.path}, nil)
					require.Equal(t, scenario.want, status.Code(err))
				})
			}
		})
	}

	require.NoError(t, models.DisableExperimentalFeature(org.ID, features.FeatureFactories))
	clearOrgExperimentalFeatureCacheForTest()
	for _, route := range routes {
		request := httptestRequest(t, map[string]string{"x-user-id": uuid.NewString(), "x-organization-id": org.ID.String()})
		_, err := NewGatewayAuthorizer(allowingPermissionChecker{}).AuthorizeHTTP(t.Context(), request,
			HTTPRoute{Method: route.method, Pattern: route.path}, nil)
		require.Equal(t, codes.PermissionDenied, status.Code(err))
	}
}

func TestFactoryMetricsRequireFeatureAndTaskRead(t *testing.T) {
	for _, report := range []string{"spend", "health", "health/failures", "velocity"} {
		t.Run(report, func(t *testing.T) {
			checkFactoryMetricsAccess(t, report)
		})
	}
}

func checkFactoryMetricsAccess(t *testing.T, report string) {
	t.Helper()
	t.Cleanup(clearOrgExperimentalFeatureCacheForTest)
	t.Cleanup(clearOrganizationPermissionCacheForTest)
	org, err := models.CreateOrganization("metrics-auth-"+uuid.NewString()[:8], "")
	require.NoError(t, err)
	require.NoError(t, models.EnableExperimentalFeature(org.ID, features.FeatureFactories))
	route := HTTPRoute{Method: "GET", Pattern: "/api/v1/factories/{factory_id}/metrics/" + report}
	authorize := func(permission string) codes.Code {
		request := httptestRequest(t, map[string]string{"x-user-id": uuid.NewString(), "x-organization-id": org.ID.String()})
		_, err := NewGatewayAuthorizer(actionPermissionChecker{permission: true}).AuthorizeHTTP(t.Context(), request, route, nil)
		return status.Code(err)
	}

	require.Equal(t, codes.PermissionDenied, authorize("work_orders:read"))
	require.NoError(t, models.EnableExperimentalFeature(org.ID, features.FeatureFactoryMetrics))
	clearOrgExperimentalFeatureCacheForTest()
	require.Equal(t, codes.NotFound, authorize("factories:read"))
	require.Equal(t, codes.OK, authorize("work_orders:read"))
}

func TestDeleteTaskLabelRequiresWorkspaceUpdate(t *testing.T) {
	t.Cleanup(clearOrgExperimentalFeatureCacheForTest)
	t.Cleanup(clearOrganizationPermissionCacheForTest)
	org, err := models.CreateOrganization("label-auth-"+uuid.NewString()[:8], "")
	require.NoError(t, err)
	require.NoError(t, models.EnableExperimentalFeature(org.ID, features.FeatureFactories))
	route := HTTPRoute{Method: "DELETE", Pattern: "/api/v1/factories/{factory_id}/labels/{label_id}"}
	authorize := func(permission string) codes.Code {
		request := httptestRequest(t, map[string]string{"x-user-id": uuid.NewString(), "x-organization-id": org.ID.String()})
		_, err := NewGatewayAuthorizer(actionPermissionChecker{permission: true}).AuthorizeHTTP(t.Context(), request, route, nil)
		return status.Code(err)
	}

	require.Equal(t, codes.PermissionDenied, authorize("factories:update"))
	require.NoError(t, models.EnableExperimentalFeature(org.ID, features.FeatureFactoryTaskLabels))
	clearOrgExperimentalFeatureCacheForTest()
	require.Equal(t, codes.NotFound, authorize("work_orders:update"))
	require.Equal(t, codes.OK, authorize("factories:update"))
}

func TestConfigurationSourceRecoveryKeepsPermissionsWithoutFactoryAsCode(t *testing.T) {
	t.Cleanup(clearOrgExperimentalFeatureCacheForTest)
	t.Cleanup(clearOrganizationPermissionCacheForTest)
	org, err := models.CreateOrganization("sync-recovery-auth-"+uuid.NewString()[:8], "")
	require.NoError(t, err)
	require.NoError(t, models.EnableExperimentalFeature(org.ID, features.FeatureFactories))

	for _, route := range []struct {
		method string
		path   string
		action string
	}{
		{"GET", "/api/v1/factories/{factory_id}/configuration/source", "read"},
		{"POST", "/api/v1/factories/{factory_id}/configuration/source:sync", "update"},
		{"POST", "/api/v1/factories/{factory_id}/configuration/source:disable", "update"},
	} {
		t.Run(route.path, func(t *testing.T) {
			permission := "factories:" + route.action
			for _, scenario := range []struct {
				name        string
				permissions actionPermissionChecker
				scopes      []string
				want        codes.Code
			}{
				{"matching permission", actionPermissionChecker{permission: true}, []string{permission}, codes.OK},
				{"missing permission", actionPermissionChecker{}, []string{permission}, codes.NotFound},
				{"missing token scope", actionPermissionChecker{permission: true}, []string{"work_orders:read"}, codes.NotFound},
			} {
				t.Run(scenario.name, func(t *testing.T) {
					request := httptestRequest(t, map[string]string{
						"x-user-id": uuid.NewString(), "x-organization-id": org.ID.String(),
						"x-token-scopes": marshalScopes(t, scenario.scopes),
					})
					_, err := NewGatewayAuthorizer(scenario.permissions).AuthorizeHTTP(t.Context(), request,
						HTTPRoute{Method: route.method, Pattern: route.path}, nil)
					require.Equal(t, scenario.want, status.Code(err))
				})
			}
		})
	}
}

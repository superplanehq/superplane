package authorization

import (
	"context"
	"net/http"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/licensing"
	"github.com/superplanehq/superplane/pkg/models"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type GatewayAuthorizer struct {
	auth         organizationPermissionChecker
	rules        map[HTTPRoute]AuthorizationRule
	entitlements licensing.Entitlements
}

func NewGatewayAuthorizer(auth organizationPermissionChecker) *GatewayAuthorizer {
	return &GatewayAuthorizer{
		auth:         auth,
		rules:        DefaultAuthorizationRules(),
		entitlements: licensing.Community,
	}
}

// WithEntitlements sets the license entitlements for rules with
// RequiredLicenseFeatures. Without it, those rules are always denied.
func (a *GatewayAuthorizer) WithEntitlements(entitlements licensing.Entitlements) *GatewayAuthorizer {
	if entitlements != nil {
		a.entitlements = entitlements
	}

	return a
}

func (a *GatewayAuthorizer) Rule(route HTTPRoute) (AuthorizationRule, bool) {
	rule, ok := a.rules[route]
	return rule, ok
}

// AuthorizeStageRunRetry uses the same write rule as the web action for the resolved target.
func AuthorizeStageRunRetry(ctx context.Context, auth Authorization, userID, organizationID string, tokenScopes []string, step bool, canvasID string) error {
	rule := reemitTriggerEventRule()
	if step {
		rule = dispatchWorkOrderRule()
	}
	allowed, err := checkOrganizationRulePermission(ctx, auth, userID, organizationID, rule)
	if err != nil {
		return err
	}
	if !allowed {
		return status.Error(codes.NotFound, "Not found")
	}
	for _, scopes := range tokenScopes {
		if scopes == "" || !HasRequiredScopedTokenPermissionForScopes(scopes, map[string]string{CanvasIDPathParam: canvasID}, rule) {
			return status.Error(codes.NotFound, "Not found")
		}
	}
	return checkRequiredExperimentalFeatures(ctx, organizationID, rule)
}

func (a *GatewayAuthorizer) AuthorizeHTTP(
	ctx context.Context,
	r *http.Request,
	route HTTPRoute,
	pathParams map[string]string,
) (context.Context, error) {
	rule, requiresAuth := a.rules[route]
	if !requiresAuth {
		return withAuthorizedContext(ctx, pathParams, ""), nil
	}

	userID := firstHTTPHeader(r, "x-user-id")
	if userID == "" {
		log.Errorf("User not found in request headers")
		return nil, status.Error(codes.NotFound, "Not found")
	}

	organizationID := firstHTTPHeader(r, "x-organization-id")
	orgID, licenseRequired, err := organizationForLicenseRule(userID, organizationID, rule)
	if err != nil {
		return nil, err
	}
	if organizationID == "" {
		log.Errorf("Organization not found in request headers")
		return nil, status.Error(codes.NotFound, "Not found")
	}

	if rule.ResolveTargetInHandler {
		if err := a.requireLicenseFeatures(ctx, userID, organizationID, orgID, licenseRequired, rule); err != nil {
			return nil, err
		}
		return withAuthorizedContext(ctx, pathParams, organizationID), nil
	}

	allowed, err := checkOrganizationRulePermission(ctx, a.auth, userID, organizationID, rule)
	if err != nil {
		return nil, err
	}

	if !allowed {
		log.Warnf("User %s tried to %s %s in organization %s", userID, rule.Action, rule.Resource, organizationID)
		return nil, status.Error(codes.NotFound, "Not found")
	}

	if !HasRequiredScopedTokenPermissionForScopes(firstHTTPHeader(r, "x-token-scopes"), pathParams, rule) {
		log.Warnf(
			"Scoped token for user %s is missing required permission %s:%s",
			userID,
			rule.Resource,
			rule.Action,
		)
		return nil, status.Error(codes.NotFound, "Not found")
	}

	// Some operations both create and dispatch a resource.
	for _, action := range rule.RequiredActions {
		additional := rule
		additional.Action = action
		additional.LegacyActions = nil
		allowed, err := checkOrganizationRulePermission(ctx, a.auth, userID, organizationID, additional)
		if err != nil {
			return nil, err
		}
		if !allowed || !HasRequiredScopedTokenPermissionForScopes(firstHTTPHeader(r, "x-token-scopes"), pathParams, additional) {
			return nil, status.Error(codes.NotFound, "Not found")
		}
	}

	if err := checkRequiredExperimentalFeatures(ctx, organizationID, rule); err != nil {
		log.Warnf(
			"User %s tried to access %s:%s in organization %s without required experimental feature",
			userID,
			rule.Resource,
			rule.Action,
			organizationID,
		)
		return nil, err
	}

	if err := a.requireLicenseFeatures(ctx, userID, organizationID, orgID, licenseRequired, rule); err != nil {
		return nil, err
	}

	return withAuthorizedContext(ctx, pathParams, organizationID), nil
}

func organizationForLicenseRule(userID, organizationID string, rule AuthorizationRule) (uuid.UUID, bool, error) {
	if len(rule.RequiredLicenseFeatures) == 0 {
		return uuid.Nil, false, nil
	}

	orgID, err := uuid.Parse(organizationID)
	if organizationID == "" || err != nil {
		log.Warnf(
			"User %s tried to access %s:%s without an organization for license feature %s",
			userID,
			rule.Resource,
			rule.Action,
			rule.RequiredLicenseFeatures[0],
		)
		return uuid.Nil, true, status.Error(codes.PermissionDenied, licensing.ErrNotLicensed.Error())
	}

	return orgID, true, nil
}

func (a *GatewayAuthorizer) requireLicenseFeatures(ctx context.Context, userID, organizationID string, orgID uuid.UUID, required bool, rule AuthorizationRule) error {
	if !required {
		return nil
	}

	for _, feature := range rule.RequiredLicenseFeatures {
		if err := licensing.Require(ctx, a.entitlements, orgID, feature); err != nil {
			log.Warnf(
				"User %s tried to access %s:%s in organization %s without the %s license feature",
				userID,
				rule.Resource,
				rule.Action,
				organizationID,
				feature,
			)
			return status.Error(codes.PermissionDenied, err.Error())
		}
	}

	return nil
}

func withAuthorizedContext(ctx context.Context, pathParams map[string]string, organizationID string) context.Context {
	ctx = WithPathParams(ctx, pathParams)
	if organizationID == "" {
		return ctx
	}

	ctx = context.WithValue(ctx, OrganizationContextKey, organizationID)
	ctx = context.WithValue(ctx, DomainTypeContextKey, models.DomainTypeOrganization)
	ctx = context.WithValue(ctx, DomainIdContextKey, organizationID)
	return ctx
}

func checkOrganizationRulePermission(
	ctx context.Context,
	auth organizationPermissionChecker,
	userID string,
	organizationID string,
	rule AuthorizationRule,
) (bool, error) {
	allowed, err := checkOrganizationPermission(ctx, auth, userID, organizationID, rule.Resource, rule.Action)
	if err != nil || allowed {
		return allowed, err
	}

	for _, action := range rule.LegacyActions {
		allowed, err = checkOrganizationPermission(ctx, auth, userID, organizationID, rule.Resource, action)
		if err != nil || allowed {
			return allowed, err
		}
	}

	return false, nil
}

func firstHTTPHeader(r *http.Request, key string) string {
	if r == nil {
		return ""
	}

	return r.Header.Get(key)
}

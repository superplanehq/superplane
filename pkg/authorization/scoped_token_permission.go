package authorization

import (
	"encoding/json"
	"slices"

	"github.com/superplanehq/superplane/pkg/jwt"
)

// HasRequiredScopedTokenPermissionForScopes checks the scopes against an authorization rule.
func HasRequiredScopedTokenPermissionForScopes(
	tokenScopesJSON string,
	pathParams map[string]string,
	rule AuthorizationRule,
) bool {
	if tokenScopesJSON == "" {
		return true
	}

	permissions, err := permissionsFromScopedTokenScopes(tokenScopesJSON)
	if err != nil {
		return false
	}

	return hasRequiredScopedTokenPermission(permissions, pathParams, rule)
}

// HasRequiredScopedTokenPermission checks the scopes of an authenticated scoped token.
func HasRequiredScopedTokenPermission(scopes []string, pathParams map[string]string, rule AuthorizationRule) bool {
	return hasRequiredScopedTokenPermission(jwt.PermissionsFromScopes(scopes), pathParams, rule)
}

func hasRequiredScopedTokenPermission(permissions []jwt.Permission, pathParams map[string]string, rule AuthorizationRule) bool {
	actions := rule.AllowedActions()
	for _, permission := range permissions {
		if permission.ResourceType != rule.Resource || !slices.Contains(actions, permission.Action) {
			continue
		}

		if len(permission.Resources) == 0 {
			return true
		}

		resourceIDs := resourceIDsFromPathParams(pathParams, rule.ResourcePathParams)
		if len(resourceIDs) == 0 {
			continue
		}

		for _, resourceID := range resourceIDs {
			if slices.Contains(permission.Resources, resourceID) {
				return true
			}
		}
	}

	return false
}

func permissionsFromScopedTokenScopes(tokenScopesJSON string) ([]jwt.Permission, error) {
	var scopes []string
	if err := json.Unmarshal([]byte(tokenScopesJSON), &scopes); err != nil {
		return nil, err
	}

	return jwt.PermissionsFromScopes(scopes), nil
}

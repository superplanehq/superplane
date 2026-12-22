package mcpserver

import "strings"

func ProtectedResourceMetadata(origin string) map[string]any {
	resource := ResourceURL(origin)
	return map[string]any{
		"resource":                 resource,
		"authorization_servers":    []string{origin},
		"scopes_supported":         SupportedScopes,
		"bearer_methods_supported": []string{"header"},
	}
}

func AuthorizationServerMetadata(origin string) map[string]any {
	return map[string]any{
		"issuer":                                origin,
		"authorization_endpoint":                origin + PathAuthorize,
		"token_endpoint":                        origin + PathToken,
		"registration_endpoint":                 origin + PathRegister,
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none"},
		"client_id_metadata_document_supported": true,
		"scopes_supported":                      SupportedScopes,
	}
}

func WWWAuthenticate(origin string) string {
	return bearerChallenge(origin, defaultScope)
}

func InsufficientScopeChallenge(origin string, scopes []string) string {
	return bearerChallenge(origin, strings.Join(scopes, " ")) + `, error="insufficient_scope"`
}

func bearerChallenge(origin, scope string) string {
	return `Bearer realm="mcp", resource_metadata="` + origin + PathProtectedResourceMCP + `", scope="` + scope + `"`
}

package public

import (
	"net/http"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/superplanehq/superplane/pkg/public/middleware"
)

// A revocable CLI session cannot issue credentials that outlive its session policy.
func restrictCLICredentialIssuance(next runtime.HandlerFunc) runtime.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request, params map[string]string) {
		if r.Method == http.MethodPost && middleware.IsCLISession(r.Context()) {
			pattern, _ := runtime.HTTPPattern(r.Context())
			switch pattern.String() {
			case "/api/v1/me/token", "/api/v1/me/tokens", "/api/v1/api-keys",
				"/api/v1/api-keys/{id=*}/token", "/api/v1/sso/scim-tokens":
				http.Error(w, "Sign in to SuperPlane in your browser to create access credentials.", http.StatusForbidden)
				return
			case "/api/v1/organizations/{id=*}/runners":
				http.Error(w, "Use an authorized API token to register a runner.", http.StatusForbidden)
				return
			}
		}
		next(w, r, params)
	}
}

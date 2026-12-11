package public

import (
	"cmp"
	"context"
	"net/http"

	factoryactions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/mcp"
	"github.com/superplanehq/superplane/pkg/public/middleware"
)

func (s *Server) HandleMCPOAuthCallback(w http.ResponseWriter, r *http.Request) {
	state := r.URL.Query().Get("state")
	if state == "" {
		http.Error(w, "missing state", http.StatusBadRequest)
		return
	}

	account, ok := middleware.AccountFromRequest(r, s.jwt)
	if !ok {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	_, supportSession, _ := middleware.ResolveSupportSessionAccount(s.jwt, r, account)
	if supportSession != nil {
		r = r.WithContext(context.WithValue(r.Context(), middleware.SupportSessionContextKey, supportSession))
	}
	if rejectInSupportSession(w, r) {
		return
	}

	path, status, message := factoryactions.CompleteFactoryAgentResourceOAuth(
		r.Context(),
		factoryactions.IntakeDependencies{
			Encryptor:   s.encryptor,
			Registry:    s.registry,
			AuthService: s.authService,
		},
		account.ID,
		s.mcpOAuthCallbackBaseURL(),
		r.URL.Query().Get("code"),
		state,
		r.URL.Query().Get("error"),
	)
	if status == http.StatusFound && path != "" {
		http.Redirect(w, r, path, http.StatusFound) // #nosec G710 -- path is generated from the stored internal factory agent route.
		return
	}
	if message == "" {
		message = "MCP OAuth failed"
	}
	if status == 0 {
		status = http.StatusInternalServerError
	}
	http.Error(w, message, status)
}

func (s *Server) HandleMCPOAuthClientMetadata(w http.ResponseWriter, r *http.Request) {
	respondJSON(w, mcp.ClientMetadataDocument(
		mcp.ClientMetadataURL(s.mcpOAuthBaseURL()),
		mcp.CallbackURL(s.mcpOAuthCallbackBaseURL()),
	))
}

func (s *Server) mcpOAuthCallbackBaseURL() string {
	// The browser sends its account cookie to the application host.
	return cmp.Or(s.BaseURL, s.WebhooksBaseURL)
}

func (s *Server) mcpOAuthBaseURL() string {
	return cmp.Or(s.WebhooksBaseURL, s.BaseURL)
}

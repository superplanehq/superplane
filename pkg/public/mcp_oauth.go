package public

import (
	"net/http"

	"github.com/superplanehq/superplane/pkg/grpc"
	factoryactions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/mcp"
	"github.com/superplanehq/superplane/pkg/public/middleware"
)

func (s *Server) requireMCPOAuthSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, authenticated := middleware.GetUserFromContext(r.Context())
		session, valid := middleware.RealAccountSessionFromRequest(r, s.jwt)
		if r.Header.Get("Authorization") != "" || !valid || !authenticated ||
			!user.IsHuman() || user.AccountID == nil || user.AccountID.String() != session.AccountID {
			http.Error(w, "Browser session required", http.StatusUnauthorized)
			return
		}
		ctx := grpc.WithMCPOAuthStart(r.Context(), session, mcp.CallbackURL(s.BaseURL), mcp.ClientMetadataURL(s.mcpOAuthBaseURL()))
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) HandleMCPOAuthCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	session, valid := middleware.RealAccountSessionFromRequest(r, s.jwt)
	query := r.URL.Query()
	if !valid {
		http.Error(w, "Invalid MCP authorization response", http.StatusBadRequest)
		return
	}

	path := factoryactions.CompleteFactoryAgentResourceOAuth(
		r.Context(),
		factoryactions.IntakeDependencies{
			Encryptor:   s.encryptor,
			Registry:    s.registry,
			AuthService: s.authService,
		},
		session,
		mcp.CallbackURL(s.BaseURL),
		query.Get("code"),
		query.Get("state"),
		query.Get("error"),
	)
	if path == "" {
		http.Error(w, "Invalid MCP authorization response", http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, path, http.StatusFound) // #nosec G710 -- path is generated from the stored internal factory agent route.
}

func (s *Server) HandleMCPOAuthClientMetadata(w http.ResponseWriter, r *http.Request) {
	respondJSON(w, mcp.ClientMetadataDocument(mcp.ClientMetadataURL(s.mcpOAuthBaseURL()), mcp.CallbackURL(s.BaseURL)))
}

func (s *Server) mcpOAuthBaseURL() string {
	if s.WebhooksBaseURL != "" {
		return s.WebhooksBaseURL
	}
	return s.BaseURL
}

package public

import (
	"context"
	"net/http"

	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"github.com/superplanehq/superplane/pkg/public/ws"
)

func (s *Server) handleWebhookSetupWebSocket(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetUserFromContext(r.Context())
	if !ok {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	allowed, err := s.canSubscribeToWebhookSetup(r.Context(), user)
	if err != nil {
		log.WithError(err).Error("Could not authorize webhook setup subscription")
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	if !allowed {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	client := s.wsHub.NewClient(conn, ws.WebhookSetupTopic(user.OrganizationID))
	s.waitForSession(r, conn, client, s.canSubscribeToWebhookSetup)
}

func (s *Server) canSubscribeToWebhookSetup(ctx context.Context, user *models.User) (bool, error) {
	// Scoped tokens and canvas-restricted API keys cannot read organization-wide activity.
	if _, scoped := middleware.GetScopedTokenClaimsFromContext(ctx); scoped || user.HasAPIKeyCanvasScope() {
		return false, nil
	}
	for _, resource := range []string{"integrations", "factories"} {
		allowed, err := s.authService.CheckOrganizationPermission(ctx, user.ID.String(), user.OrganizationID.String(), resource, "read")
		if err != nil || allowed {
			return allowed, err
		}
	}
	return false, nil
}

package public

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/gorilla/websocket"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"github.com/superplanehq/superplane/pkg/public/ws"
	"github.com/superplanehq/superplane/pkg/telemetry"
	"github.com/superplanehq/superplane/pkg/workers/eventdistributer"
)

func (s *Server) handleFactoryWebSocket(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetUserFromContext(r.Context())
	if !ok {
		telemetry.RecordWebSocketConnectionOutcome(
			r.Context(),
			ws.KindFactory,
			telemetry.WebSocketConnectionOutcomeAuthError,
		)
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	factoryID, err := uuid.Parse(mux.Vars(r)["factoryId"])
	if err != nil {
		telemetry.RecordWebSocketConnectionOutcome(
			r.Context(),
			ws.KindFactory,
			telemetry.WebSocketConnectionOutcomeAuthError,
		)
		http.Error(w, "invalid factory id", http.StatusBadRequest)
		return
	}

	enabled, err := models.HasExperimentalFeature(user.OrganizationID, features.FeatureFactories)
	if err != nil {
		http.Error(w, "failed to load organization", http.StatusInternalServerError)
		return
	}
	if !enabled {
		telemetry.RecordWebSocketConnectionOutcome(
			r.Context(),
			ws.KindFactory,
			telemetry.WebSocketConnectionOutcomeAuthError,
		)
		http.Error(w, "factories are not enabled", http.StatusForbidden)
		return
	}

	topic := eventdistributer.FactoryWebsocketTopic(factoryID.String())
	resources := []string{"factories", "work_orders"}
	if r.URL.Query().Get("stream") == "configuration" {
		topic = eventdistributer.FactoryConfigurationWebsocketTopic(factoryID.String())
		resources = []string{"factories"}
	}
	allowed, err := s.canSubscribeToFactory(r.Context(), user, resources)
	if err != nil || !allowed {
		telemetry.RecordWebSocketConnectionOutcome(
			r.Context(),
			ws.KindFactory,
			telemetry.WebSocketConnectionOutcomeAuthError,
		)
		if err != nil {
			middleware.SetServerError(r.Context(), err, nil)
			http.Error(w, "Authorization check failed", http.StatusInternalServerError)
			return
		}
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	if _, err := models.FindFactory(database.DB(r.Context()), user.OrganizationID, factoryID); err != nil {
		telemetry.RecordWebSocketConnectionOutcome(
			r.Context(),
			ws.KindFactory,
			telemetry.WebSocketConnectionOutcomeAuthError,
		)
		http.Error(w, "factory not found", http.StatusNotFound)
		return
	}

	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		telemetry.RecordWebSocketConnectionOutcome(
			r.Context(),
			ws.KindFactory,
			telemetry.WebSocketConnectionOutcomeUpgradeError,
		)
		if _, ok := err.(websocket.HandshakeError); !ok {
			log.WithError(err).Error("failed to upgrade factory websocket")
		}
		return
	}

	client := s.wsHub.NewClient(conn, topic)
	s.waitForSession(r, conn, client)
}

func (s *Server) canSubscribeToFactory(ctx context.Context, user *models.User, resources []string) (bool, error) {
	if user.HasAPIKeyCanvasScope() {
		return false, nil
	}

	var scopesJSON string
	if claims, ok := middleware.GetScopedTokenClaimsFromContext(ctx); ok {
		encoded, err := json.Marshal(claims.Scopes)
		if err != nil {
			return false, err
		}
		scopesJSON = string(encoded)
	}

	for _, resource := range resources {
		rule := authorization.AuthorizationRule{Resource: resource, Action: "read"}
		if !authorization.HasRequiredScopedTokenPermissionForScopes(scopesJSON, nil, rule) {
			return false, nil
		}
		allowed, err := s.authService.CheckOrganizationPermission(ctx, user.ID.String(), user.OrganizationID.String(), rule.Resource, rule.Action)
		if err != nil || !allowed {
			return false, err
		}
	}
	return true, nil
}

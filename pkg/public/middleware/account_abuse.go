package middleware

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"net/http"
	"path"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
)

type abuseKey struct{}
type abuseRequest struct {
	rules            *models.AccountAbuseRules
	accountID        uuid.UUID
	deniedAdmin      bool
	unknownRoute     bool
	unreachedGateway *runtime.ServeMux
}

// AccountAbuse surrounds authentication so that gateway failures and unknown API routes count too.
func AccountAbuse(signer *jwt.Signer, rules *models.AccountAbuseRules) mux.MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			activity := &abuseRequest{rules: rules}
			ctx, denied := core.TrackNetworkDenials(context.WithValue(r.Context(), abuseKey{}, activity))
			r = r.WithContext(ctx)
			// A missing route has no authentication middleware. Only attribute a verified credential.
			route := mux.CurrentRoute(r)
			activity.unknownRoute = route != nil && (route.GetName() == "unknown-api" || route.GetName() == "unknown-admin-api")
			if activity.unknownRoute {
				if !admitUnknownAPI(w, r, signer) {
					return
				}
			}
			writer := &loggingResponseWriter{ResponseWriter: w, statusCode: http.StatusOK}
			next.ServeHTTP(writer, r)
			if activity.accountID == uuid.Nil {
				return
			}
			observation := models.AbuseObservation{Admin: activity.deniedAdmin, Internal: denied.Load()}
			if !observation.Internal && !observation.Admin {
				// Missing resources and validation errors on known routes are normal during bulk work.
				if writer.statusCode != http.StatusNotFound ||
					!(activity.unknownRoute || isUnknownGatewayPath(activity.unreachedGateway, r)) {
					return
				}
				// Query parameters and embedded invitation credentials do not identify different endpoints.
				observation.FailedEndpoint = fmt.Sprintf("%x", sha256.Sum256([]byte(redactPathCredentials(path.Clean(r.URL.Path)))))
			}
			// A disconnect must not erase evidence of a failed request.
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			_, err := rules.Record(database.DB(ctx), activity.accountID, observation, time.Now())
			if err != nil && !errors.Is(err, models.ErrAccountBlocked) {
				log.WithError(err).Error("failed to record account abuse signal")
			}
		})
	}
}

// TrackGatewayRoutes registers the gateway behind organization authentication.
func TrackGatewayRoutes(gateway *runtime.ServeMux, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if activity, ok := r.Context().Value(abuseKey{}).(*abuseRequest); ok {
			activity.unreachedGateway = gateway
		}
		next.ServeHTTP(w, r)
	})
}

// GatewayRouteProbe must run before middleware that can invoke API code.
func GatewayRouteProbe(next runtime.HandlerFunc) runtime.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request, params map[string]string) {
		if _, probing := w.(*gatewayRouteProbeWriter); probing {
			return
		}
		if activity, ok := r.Context().Value(abuseKey{}).(*abuseRequest); ok {
			activity.unreachedGateway = nil
		}
		next(w, r, params)
	}
}

func isUnknownGatewayPath(gateway *runtime.ServeMux, r *http.Request) bool {
	if gateway == nil {
		return false
	}
	// Authentication returned 404 before routing. Probe only the path: HEAD
	// matches a registered route or returns 405 when another method matches.
	probe := &gatewayRouteProbeWriter{header: make(http.Header)}
	gateway.ServeHTTP(probe, &http.Request{Method: http.MethodHead, URL: r.URL})
	return probe.status == http.StatusNotFound
}

type gatewayRouteProbeWriter struct {
	header http.Header
	status int
}

func (w *gatewayRouteProbeWriter) Header() http.Header         { return w.header }
func (w *gatewayRouteProbeWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w *gatewayRouteProbeWriter) WriteHeader(status int)      { w.status = status }

// GatewayRoutingError distinguishes unknown paths under a registered prefix
// from a handler that returns 404 for a missing resource.
func GatewayRoutingError(ctx context.Context, gateway *runtime.ServeMux, marshaler runtime.Marshaler, w http.ResponseWriter, r *http.Request, status int) {
	if probe, ok := w.(*gatewayRouteProbeWriter); ok {
		probe.WriteHeader(status)
		return
	}
	if activity, ok := r.Context().Value(abuseKey{}).(*abuseRequest); ok {
		activity.unreachedGateway = nil
		activity.unknownRoute = status == http.StatusNotFound
	}
	runtime.DefaultRoutingErrorHandler(ctx, gateway, marshaler, w, r, status)
}

func admitUnknownAPI(w http.ResponseWriter, r *http.Request, signer *jwt.Signer) bool {
	if r.Header.Get("Authorization") == "" {
		account, ok := AccountFromRequest(r, signer)
		return !ok || AdmitAccount(w, r, account.ID)
	}
	if token, err := getBearerToken(r); err == nil && cliauth.IsCredential(token) {
		session, err := AuthenticateCLISession(r)
		return err != nil || AdmitAccount(w, r, session.Account.ID)
	}
	identity, err := authenticateUserByToken(r.Context(), r, signer)
	return err != nil || admitUser(w, r, identity.user)
}

func admitUser(w http.ResponseWriter, r *http.Request, user *models.User) bool {
	if user.AccountID != nil {
		return AdmitAccount(w, r, *user.AccountID)
	}
	// Shared organization keys do not identify the human who used them.
	return true
}

// AdmitAccount runs once, after authentication and before the protected handler.
func AdmitAccount(w http.ResponseWriter, r *http.Request, id uuid.UUID) bool {
	activity, ok := r.Context().Value(abuseKey{}).(*abuseRequest)
	if !ok || activity.accountID != uuid.Nil {
		return true
	}
	SetRequestLogAccount(r.Context(), &models.Account{ID: id})
	until, err := activity.rules.Record(database.DB(r.Context()), id, models.AbuseObservation{Request: true}, time.Now())
	if errors.Is(err, models.ErrAccountBlocked) {
		http.Error(w, models.AccountBlockedMessage, http.StatusForbidden)
		return false
	}
	if err != nil {
		log.WithError(err).Error("failed to check account activity")
		http.Error(w, "Service unavailable", http.StatusServiceUnavailable)
		return false
	}
	if delay := time.Until(until); delay > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(delay.Seconds()))))
		http.Error(w, "Too many requests", http.StatusTooManyRequests)
		return false
	}
	activity.accountID = id
	return true
}

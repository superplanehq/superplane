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
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
)

type abuseKey struct{}
type abuseRequest struct {
	rules       *models.AccountAbuseRules
	accountID   uuid.UUID
	deniedAdmin bool
	bearer      bool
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
			unknown := route != nil && (route.GetName() == "unknown-api" || route.GetName() == "unknown-admin-api")
			if unknown {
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
				// Different resource IDs on a known UI route do not indicate a scan.
				if !unknown && !activity.bearer {
					return
				}
				if writer.statusCode < 400 || writer.statusCode >= 500 || writer.statusCode == 429 {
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

func admitUnknownAPI(w http.ResponseWriter, r *http.Request, signer *jwt.Signer) bool {
	if r.Header.Get("Authorization") == "" {
		account, ok := AccountFromRequest(r, signer)
		return !ok || AdmitAccount(w, r, account.ID)
	}
	if token, err := getBearerToken(r); err == nil && cliauth.IsCredential(token) {
		session, err := AuthenticateCLISession(r)
		return err != nil || AdmitBearerAccount(w, r, session.Account.ID)
	}
	user, _, err := authenticateUserByToken(r.Context(), r, signer)
	return err != nil || admitUser(w, r, user)
}

func admitUser(w http.ResponseWriter, r *http.Request, user *models.User) bool {
	if user.AccountID != nil {
		return AdmitBearerAccount(w, r, *user.AccountID)
	}
	// Shared organization keys do not identify the human who used them.
	return true
}

// AdmitAccount runs once, after authentication and before the protected handler.
func AdmitAccount(w http.ResponseWriter, r *http.Request, id uuid.UUID) bool {
	return admitAccount(w, r, id, false)
}

// AdmitBearerAccount runs only after the caller has verified the bearer credential.
func AdmitBearerAccount(w http.ResponseWriter, r *http.Request, id uuid.UUID) bool {
	return admitAccount(w, r, id, true)
}

func admitAccount(w http.ResponseWriter, r *http.Request, id uuid.UUID, bearer bool) bool {
	activity, ok := r.Context().Value(abuseKey{}).(*abuseRequest)
	if !ok || activity.accountID != uuid.Nil {
		return true
	}
	SetRequestLogAccount(r.Context(), &models.Account{ID: id})
	activity.bearer = bearer
	observation := models.AbuseObservation{Request: true}
	if bearer {
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			token, err := getBearerToken(r)
			if err != nil || token == "" {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return false
			}
			observation.WriteKey = crypto.HashToken(token)
		}
	}
	until, err := activity.rules.Record(database.DB(r.Context()), id, observation, time.Now())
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

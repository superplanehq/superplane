package public

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/enterprise"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
)

const workspaceInitSessionPrefix = "workspace-init:"

func (s *Server) checkWorkspaceInitAccount(ctx context.Context, account *models.Account) error {
	organizations, err := models.FindOrganizationsForAccount(account.Email)
	if err != nil {
		return errors.New("could not check your organizations")
	}
	if len(organizations) == 0 {
		return nil
	}
	usePersonalToken := errors.New("use superplane connect with a personal token from your organization, then restart workspace setup")
	for _, organization := range organizations {
		if !organization.WorkspaceSetupBootstrapped || organization.CreatedByAccountID == nil || *organization.CreatedByAccountID != account.ID {
			continue
		}
		user, err := models.FindActiveHumanUserByAccountAndOrganization(database.DB(ctx), organization.ID, account.ID)
		if err != nil {
			return usePersonalToken
		}
		if s.sso != nil {
			required, err := s.sso.CheckOrganizationAccess(ctx, user, enterprise.SSOAccessSession{AccountID: account.ID})
			if err != nil || required != nil {
				return usePersonalToken
			}
		}
		return nil
	}
	return usePersonalToken
}

func workspaceInitOrganizationOrAccount(organization, account http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("x-organization-id") != "" || r.URL.Query().Get("organization_id") != "" {
			organization.ServeHTTP(w, r)
			return
		}
		account.ServeHTTP(w, r)
	})
}

func (s *Server) workspaceInitBearerGateway(gateway, organization http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, isSetup := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "+workspaceInitSessionPrefix)
		if !isSetup {
			organization.ServeHTTP(w, r)
			return
		}
		claims, err := s.jwt.ValidateAndGetClaims(token)
		if err != nil || claims["intent"] != "workspace-init" {
			http.Error(w, "Workspace setup authorization expired. Authorize the CLI again.", http.StatusUnauthorized)
			return
		}
		accountID, _ := claims["sub"].(string)
		account, err := models.FindAccountByID(accountID)
		if err != nil || account.IsBlocked() || claims["password_version"] != account.PasswordVersion() {
			http.Error(w, "Workspace setup authorization expired. Authorize the CLI again.", http.StatusUnauthorized)
			return
		}
		if err := s.checkWorkspaceInitAccount(r.Context(), account); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		request := middleware.CloneGatewayRequest(r)
		request.Header = r.Header.Clone()
		for _, header := range []string{"Authorization", "x-user-id", "x-organization-id", "x-token-scopes", "x-support-session"} {
			request.Header.Del(header)
		}
		request.Header.Set("x-account-id", account.ID.String())
		request.Header.Set(authentication.WorkspaceInitSessionMetadataKey, "true")
		w.Header().Set("Cache-Control", "no-store")
		middleware.TraceGatewayServe(r.Context(), w, gateway, request)
	})
}

func (s *Server) createWorkspaceInitSession(w http.ResponseWriter, r *http.Request) {
	account, ok := middleware.GetAccountFromContext(r.Context())
	if !ok {
		http.Error(w, "Sign in to SuperPlane first.", http.StatusUnauthorized)
		return
	}
	var request struct {
		Callback string `json:"callback"`
		State    string `json:"state"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&request); err != nil {
		http.Error(w, "Invalid workspace setup request.", http.StatusBadRequest)
		return
	}
	callback := workspaceInitCallback(request.Callback, request.State)
	if callback == nil {
		http.Error(w, "Invalid CLI callback. Restart workspace setup in the terminal.", http.StatusBadRequest)
		return
	}
	if err := s.checkWorkspaceInitAccount(r.Context(), account); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	token, err := s.jwt.GenerateWithClaims(30*time.Minute, map[string]string{
		"sub": account.ID.String(), "intent": "workspace-init", "password_version": account.PasswordVersion(),
	})
	if err != nil {
		http.Error(w, "SuperPlane could not authorize workspace setup. Try again.", http.StatusInternalServerError)
		return
	}
	callback.Fragment = url.Values{"state": {request.State}, "token": {workspaceInitSessionPrefix + token}}.Encode()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"redirect": callback.String()})
}

func workspaceInitCallback(rawURL, state string) *url.URL {
	nonce, err := base64.RawURLEncoding.DecodeString(state)
	if err != nil || len(nonce) != 32 {
		return nil
	}
	callback, err := url.Parse(rawURL)
	if err != nil || callback.Scheme != "http" || callback.Hostname() != "127.0.0.1" || callback.User != nil ||
		callback.Path != "/callback" || callback.RawQuery != "" || callback.Fragment != "" {
		return nil
	}
	port, err := strconv.ParseUint(callback.Port(), 10, 16)
	if err != nil || port == 0 {
		return nil
	}
	return &url.URL{Scheme: "http", Host: "127.0.0.1:" + strconv.FormatUint(port, 10), Path: "/callback"}
}

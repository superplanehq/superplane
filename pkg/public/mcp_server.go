package public

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/enterprise"
	factoryactions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/mcp"
	"github.com/superplanehq/superplane/pkg/mcpserver"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"golang.org/x/net/idna"
	"gorm.io/gorm"
)

const mcpProtocolVersionHeader = "MCP-Protocol-Version"

func (s *Server) mcpOrigin(r *http.Request) string {
	return mcpserver.PublicOrigin(r, s.mcpOAuthBaseURL())
}

func (s *Server) handleMCPProtectedResource(w http.ResponseWriter, r *http.Request) {
	respondJSON(w, mcpserver.ProtectedResourceMetadata(s.mcpOrigin(r)))
}

func (s *Server) handleMCPAuthorizationServer(w http.ResponseWriter, r *http.Request) {
	respondJSON(w, mcpserver.AuthorizationServerMetadata(s.mcpOrigin(r)))
}

func (s *Server) handleMCPAuthorize(w http.ResponseWriter, r *http.Request) {
	account, ok := middleware.GetEffectiveAccountFromContext(r.Context())
	if !ok {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	origin := s.mcpOrigin(r)
	resource := mcpserver.ResourceURL(origin)
	httpClient := s.mcpHTTPClient()
	db := database.DB(r.Context())

	if r.Method == http.MethodGet {
		query, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			writeOAuthError(w, &mcpserver.OAuthError{Code: "invalid_request", Description: "query is not valid", Status: http.StatusBadRequest})
			return
		}
		req, oauthErr := mcpserver.ParseAuthorizeRequest(query, resource)
		if req == nil {
			writeOAuthError(w, oauthErr)
			return
		}
		client, clientErr := mcpserver.ResolveClient(r.Context(), db, httpClient, req.ClientID, req.RedirectURI)
		if clientErr != nil {
			writeOAuthError(w, clientErr)
			return
		}
		if oauthErr != nil {
			redirectMCPAuthorization(w, r, req.RedirectURI, req.State, url.Values{
				"error": {oauthErr.Code}, "error_description": {oauthErr.Description},
			})
			return
		}
		s.writeConsentPage(w, r, account, consentClientName(client), mcpserver.ConsentClaims{
			ClientID:            req.ClientID,
			RedirectURI:         req.RedirectURI,
			State:               req.State,
			CodeChallenge:       req.CodeChallenge,
			CodeChallengeMethod: req.CodeChallengeMethod,
			Resource:            req.Resource,
			ResponseType:        req.ResponseType,
			RequestedScopes:     req.RequestedScopes,
		}, "", "", http.StatusOK)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	consent, err := mcpserver.ParseConsentToken(s.jwt, r.FormValue("consent"))
	if err != nil {
		http.Error(w, "authorization request expired", http.StatusBadRequest)
		return
	}
	client, oauthErr := mcpserver.ResolveClient(r.Context(), db, httpClient, consent.ClientID, consent.RedirectURI)
	if oauthErr != nil {
		writeOAuthError(w, oauthErr)
		return
	}
	if r.PostForm.Get("decision") == "deny" {
		redirectMCPAuthorization(w, r, consent.RedirectURI, consent.State, url.Values{"error": {"access_denied"}})
		return
	}
	organizationID := strings.TrimSpace(r.FormValue("organization_id"))
	workspacesFor := strings.TrimSpace(r.FormValue("workspaces_for"))
	writeSelectionPage := func(message string, status int) {
		s.writeConsentPage(w, r, account, consentClientName(client), *consent, organizationID, message, status)
	}
	if workspacesFor == "" || workspacesFor != organizationID || consent.ReviewedOrgID != organizationID {
		writeSelectionPage("", http.StatusOK)
		return
	}

	var checkedMember *models.User
	if s.sso != nil {
		member, _, err := mcpserver.ResolveConsentWorkspaces(db, account, organizationID, r.PostForm["factory_id"])
		if err != nil {
			writeSelectionPage(err.Error(), http.StatusBadRequest)
			return
		}
		// The SSO checker reads through its own database handle.
		if !s.checkAccountOrganizationSSO(w, r, account, member) {
			return
		}
		checkedMember = member
	}

	var code string
	staleAccount := errors.New("account credentials changed")
	staleMembership := errors.New("organization membership changed")
	staleScopes := errors.New("effective scopes changed")
	var consentErr error
	err = db.Transaction(func(tx *gorm.DB) error {
		locked, err := models.LockAccount(tx, account.ID)
		if err != nil {
			return err
		}
		if locked.IsBlocked() || locked.PasswordVersion() != account.PasswordVersion() {
			return staleAccount
		}
		orgID, err := uuid.Parse(organizationID)
		if err != nil {
			return staleMembership
		}
		if err := models.LockMCPOAuthOrganization(tx, orgID); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return staleMembership
			}
			return err
		}
		member, factoryIDs, err := mcpserver.ResolveConsentWorkspaces(tx, locked, organizationID, r.PostForm["factory_id"])
		if err != nil {
			consentErr = err
			return err
		}
		if member.ID.String() != consent.ReviewedMembershipID ||
			member.MCPCredentialsVersion != consent.ReviewedMCPCredentialsVersion ||
			(checkedMember != nil && (member.ID != checkedMember.ID || member.IsOwner != checkedMember.IsOwner)) {
			return staleMembership
		}
		scopes, err := mcpserver.EffectiveConsentScopes(r.Context(), s.authService, member, consent.RequestedScopes)
		if err != nil {
			return err
		}
		if len(scopes) == 0 || !slices.Equal(scopes, consent.ReviewedScopes) {
			return staleScopes
		}
		if client.Stored {
			if err := models.ApproveMCPOAuthClient(tx, client.ID); err != nil {
				return err
			}
		}
		code, err = mcpserver.CreateAuthorizationCode(tx, &mcpserver.AuthorizeRequest{
			ClientID:            consent.ClientID,
			RedirectURI:         consent.RedirectURI,
			State:               consent.State,
			CodeChallenge:       consent.CodeChallenge,
			CodeChallengeMethod: consent.CodeChallengeMethod,
			Resource:            consent.Resource,
			ResponseType:        consent.ResponseType,
		}, member.ID, member.OrganizationID, factoryIDs, scopes)
		return err
	})
	if errors.Is(err, staleAccount) {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	if errors.Is(err, staleMembership) {
		writeSelectionPage("Your organization membership changed. Try again.", http.StatusConflict)
		return
	}
	if errors.Is(err, staleScopes) {
		writeSelectionPage("Review the current access before you approve.", http.StatusConflict)
		return
	}
	if consentErr != nil {
		writeSelectionPage(consentErr.Error(), http.StatusBadRequest)
		return
	}
	if errors.Is(err, models.ErrMCPOAuthClientNotFound) {
		writeOAuthError(w, &mcpserver.OAuthError{Code: "invalid_client", Description: "Client registration is missing or expired.", Status: http.StatusBadRequest})
		return
	}

	if err != nil {
		http.Error(w, "failed to create authorization code", http.StatusInternalServerError)
		return
	}
	redirectMCPAuthorization(w, r, consent.RedirectURI, consent.State, url.Values{"code": {code}})
}

func redirectMCPAuthorization(w http.ResponseWriter, r *http.Request, redirectURI, state string, response url.Values) {
	redirect, err := mcpserver.AuthorizationRedirect(redirectURI, state, response)
	if err != nil {
		http.Error(w, "redirect_uri is not valid", http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, redirect, http.StatusFound) // #nosec G710 -- ResolveClient validates the registered OAuth redirect URI.
}

func (s *Server) checkAccountOrganizationSSO(w http.ResponseWriter, r *http.Request, account *models.Account, member *models.User) bool {
	session, err := authentication.AccountSessionFromRequest(r, s.jwt)
	if err != nil || session.AccountID != account.ID.String() {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return false
	}
	required, err := s.sso.CheckOrganizationAccess(r.Context(), member, enterprise.SSOAccessSession{
		AccountID: account.ID,
		SSO:       session.SSO,
	})
	if err != nil {
		log.WithError(err).Error("failed to check organization SSO")
		http.Error(w, "Could not verify organization access. Try again.", http.StatusInternalServerError)
		return false
	}
	if required != nil {
		w.Header().Set("X-SuperPlane-SSO-Start", required.StartURL)
		http.Error(w, "This organization requires SSO. Sign in through the organization and try again.", http.StatusUnauthorized)
		return false
	}
	return true
}

func consentClientName(client *mcpserver.Client) string {
	if client == nil {
		return ""
	}
	return mcp.ClientDisplayName(client.Name, client.ID, "")
}

func (s *Server) writeConsentPage(
	w http.ResponseWriter,
	r *http.Request,
	account *models.Account,
	clientName string,
	consent mcpserver.ConsentClaims,
	organizationID, errMessage string,
	status int,
) {
	view, err := mcpserver.BuildConsentView(r.Context(), account, organizationID, errMessage)
	if err != nil {
		http.Error(w, "failed to load workspaces", http.StatusInternalServerError)
		return
	}
	view.RedirectURI = consent.RedirectURI
	consent.ReviewedOrgID = view.OrganizationID
	consent.ReviewedMembershipID = ""
	consent.ReviewedScopes = nil
	consent.ReviewedMCPCredentialsVersion = 0
	if len(view.Workspaces) > 0 {
		member, err := models.FindActiveHumanUserByAccountAndOrganization(database.DB(r.Context()), uuid.MustParse(view.OrganizationID), account.ID)
		if err != nil {
			http.Error(w, "Could not verify organization access. Try again.", http.StatusInternalServerError)
			return
		}
		consent.ReviewedMembershipID = member.ID.String()
		consent.ReviewedMCPCredentialsVersion = member.MCPCredentialsVersion
		consent.ReviewedScopes, err = mcpserver.EffectiveConsentScopes(r.Context(), s.authService, member, consent.RequestedScopes)
		if err != nil {
			http.Error(w, "Could not verify organization access. Try again.", http.StatusInternalServerError)
			return
		}
		view.Capabilities = mcpserver.ConsentCapabilities(consent.ReviewedScopes, mcpserver.TaskLabelsEnabled(member.OrganizationID))
	}
	token, err := mcpserver.MintConsentToken(s.jwt, consent)
	if err != nil {
		http.Error(w, "failed to start authorization", http.StatusInternalServerError)
		return
	}
	page, err := mcpserver.RenderConsentPage(clientName, token, view)
	if err != nil {
		http.Error(w, "failed to render authorization page", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(page) // #nosec G705 -- RenderConsentPage uses html/template escaping.
}

func (s *Server) handleMCPToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, &mcpserver.OAuthError{Code: "invalid_request", Description: "form is not valid", Status: http.StatusBadRequest})
		return
	}
	resource := mcpserver.ResourceURL(s.mcpOrigin(r))
	db := database.DB(r.Context())

	var issue *mcpserver.TokenIssue
	var refresh string
	var oauthErr *mcpserver.OAuthError
	switch r.FormValue("grant_type") {
	case "authorization_code":
		txErr := db.Transaction(func(tx *gorm.DB) error {
			var inner *mcpserver.OAuthError
			issue, refresh, inner = mcpserver.ExchangeAuthorizationCode(tx, r.PostForm, resource)
			oauthErr = inner
			if inner != nil && inner.Status >= http.StatusInternalServerError {
				return inner
			}
			return nil
		})
		if txErr != nil {
			writeOAuthError(w, &mcpserver.OAuthError{Code: "server_error", Description: "failed to exchange code", Status: http.StatusInternalServerError})
			return
		}
	case "refresh_token":
		txErr := db.Transaction(func(tx *gorm.DB) error {
			var inner *mcpserver.OAuthError
			issue, refresh, inner = mcpserver.RefreshTokens(tx, r.PostForm, resource)
			oauthErr = inner
			if inner != nil && inner.Status >= http.StatusInternalServerError {
				return inner
			}
			return nil
		})
		if txErr != nil {
			writeOAuthError(w, &mcpserver.OAuthError{Code: "server_error", Description: "failed to refresh token", Status: http.StatusInternalServerError})
			return
		}
	default:
		writeOAuthError(w, &mcpserver.OAuthError{Code: "unsupported_grant_type", Description: "grant_type must be authorization_code or refresh_token", Status: http.StatusBadRequest})
		return
	}
	if oauthErr != nil {
		writeOAuthError(w, oauthErr)
		return
	}

	access, err := mcpserver.MintAccessToken(s.jwt, mcpserver.AccessClaims{
		MCPCredentialsVersion: issue.MCPCredentialsVersion,
		PasswordVersion:       issue.PasswordVersion,
		UserID:                issue.UserID,
		OrgID:                 issue.OrgID,
		FactoryID:             issue.FactoryID,
		FactoryIDs:            issue.FactoryIDs,
		ClientID:              issue.ClientID,
		Resource:              issue.Resource,
		Scopes:                issue.Scopes,
	}, mcpserver.AccessTokenTTL)
	if err != nil {
		writeOAuthError(w, &mcpserver.OAuthError{Code: "server_error", Description: "failed to mint access token", Status: http.StatusInternalServerError})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respondJSON(w, map[string]any{
		"access_token":  access,
		"token_type":    "Bearer",
		"expires_in":    int(mcpserver.AccessTokenTTL / time.Second),
		"refresh_token": refresh,
		"scope":         strings.Join(issue.Scopes, " "),
	})
}

func (s *Server) handleMCPRegister(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeOAuthError(w, &mcpserver.OAuthError{Code: "invalid_client_metadata", Description: "request body is not valid", Status: http.StatusBadRequest})
		return
	}
	client, oauthErr := mcpserver.RegisterClient(database.DB(r.Context()), body, trustedClientIP(r), s.mcpRegistrationLimit)
	if oauthErr != nil {
		switch oauthErr.Status {
		case http.StatusTooManyRequests:
			w.Header().Set("Retry-After", strconv.Itoa(int(models.MCPOAuthRegistrationWindow/time.Second)))
		case http.StatusServiceUnavailable:
			w.Header().Set("Retry-After", "1")
		}
		writeOAuthError(w, oauthErr)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"client_id":                  client.ID,
		"client_name":                client.Name,
		"redirect_uris":              client.RedirectURIs,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"token_endpoint_auth_method": "none",
	})
}

func (s *Server) registerMCPBrowserRoutes(router *mux.Router) {
	allowedOrigins := make(map[string]struct{})
	// Trust configured URLs only. The request host is not an allowlist entry.
	for _, raw := range append(getAllowedOrigins(), s.BaseURL, s.mcpOAuthBaseURL()) {
		if parsed, err := url.Parse(strings.TrimSpace(raw)); err == nil {
			if origin := canonicalMCPOrigin(parsed); origin != "" {
				allowedOrigins[origin] = struct{}{}
			}
		}
	}

	router.HandleFunc(mcpserver.PathProtectedResource, mcpDiscoveryHandler(s.handleMCPProtectedResource)).Methods(http.MethodGet, http.MethodOptions)
	router.HandleFunc(mcpserver.PathProtectedResourceMCP, mcpDiscoveryHandler(s.handleMCPProtectedResource)).Methods(http.MethodGet, http.MethodOptions)
	router.HandleFunc(mcpserver.PathAuthorizationServer, mcpDiscoveryHandler(s.handleMCPAuthorizationServer)).Methods(http.MethodGet, http.MethodOptions)
	router.HandleFunc(mcpserver.PathAuthorizationServerMCP, mcpDiscoveryHandler(s.handleMCPAuthorizationServer)).Methods(http.MethodGet, http.MethodOptions)

	registerOAuthPost := func(path string, next http.HandlerFunc) {
		router.HandleFunc(path, mcpBrowserHandler(allowedOrigins, next, []string{http.MethodPost}, "Content-Type")).Methods(http.MethodPost, http.MethodOptions)
	}
	registerOAuthPost(mcpserver.PathToken, s.handleMCPToken)
	registerOAuthPost(mcpserver.PathRegister, s.handleMCPRegister)
	router.HandleFunc(mcpserver.PathMCP, mcpBrowserHandler(allowedOrigins, s.handleMCP,
		[]string{http.MethodGet, http.MethodPost, http.MethodDelete}, "Authorization", "Content-Type", mcpProtocolVersionHeader))
}

func mcpDiscoveryHandler(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			w.Header().Add("Vary", "Origin, Access-Control-Request-Method, Access-Control-Request-Headers")
			handleMCPPreflight(w, r, "*", []string{http.MethodGet}, []string{mcpProtocolVersionHeader})
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", "*")
		next(w, r)
	}
}

func canonicalMCPOrigin(u *url.URL) string {
	host := u.Hostname()
	if (u.Scheme != "https" && u.Scheme != "http") || host == "" || u.User != nil {
		return ""
	}
	if strings.HasPrefix(u.Host, "[") {
		host = "[" + strings.ToLower(host) + "]"
	} else {
		ascii, err := idna.Lookup.ToASCII(host)
		if err != nil || ascii == "" {
			return ""
		}
		host = ascii
	}
	if port := u.Port(); port != "" && !(u.Scheme == "https" && port == "443") && !(u.Scheme == "http" && port == "80") {
		host += ":" + port
	}
	return u.Scheme + "://" + host
}

func mcpBrowserOriginAllowed(origin string, allowedOrigins map[string]struct{}) bool {
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Path != "" || strings.ContainsAny(origin, ",?#") {
		return false
	}
	_, allowed := allowedOrigins[canonicalMCPOrigin(parsed)]
	return allowed
}

func mcpBrowserHandler(allowedOrigins map[string]struct{}, next http.HandlerFunc, allowedMethods []string, allowedHeaders ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		headers := w.Header()
		headers.Add("Vary", "Origin")
		if r.Method == http.MethodOptions {
			headers.Add("Vary", "Access-Control-Request-Method")
			headers.Add("Vary", "Access-Control-Request-Headers")
		}

		origin := r.Header.Get("Origin")
		if origins := r.Header.Values("Origin"); len(origins) > 0 && (len(origins) != 1 || !mcpBrowserOriginAllowed(origin, allowedOrigins)) {
			http.Error(w, "Forbidden origin", http.StatusForbidden)
			return
		}

		// Browsers send preflight requests without the bearer token.
		if r.Method == http.MethodOptions {
			handleMCPPreflight(w, r, origin, allowedMethods, allowedHeaders)
			return
		}
		if origin != "" && slices.Contains(allowedMethods, r.Method) {
			headers.Set("Access-Control-Allow-Origin", origin)
		}
		next(w, r)
	}
}

func handleMCPPreflight(w http.ResponseWriter, r *http.Request, allowOrigin string, allowedMethods, allowedHeaders []string) {
	methods := r.Header.Values("Access-Control-Request-Method")
	if r.Header.Get("Origin") == "" || len(methods) != 1 || !slices.Contains(allowedMethods, methods[0]) {
		http.Error(w, "Invalid MCP preflight", http.StatusBadRequest)
		return
	}

	for _, value := range r.Header.Values("Access-Control-Request-Headers") {
		for name := range strings.SplitSeq(value, ",") {
			name = strings.TrimSpace(name)
			if !slices.ContainsFunc(allowedHeaders, func(allowed string) bool { return strings.EqualFold(name, allowed) }) {
				http.Error(w, "Unsupported MCP request header", http.StatusBadRequest)
				return
			}
		}
	}

	w.Header().Set("Access-Control-Allow-Origin", allowOrigin)
	w.Header().Set("Access-Control-Allow-Methods", methods[0])
	if len(allowedHeaders) > 0 {
		w.Header().Set("Access-Control-Allow-Headers", strings.Join(allowedHeaders, ", "))
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		w.Header().Set("Access-Control-Expose-Headers", "WWW-Authenticate, Allow")
	}
	origin := s.mcpOrigin(r)
	resource := mcpserver.ResourceURL(origin)
	token := bearerToken(r.Header.Get("Authorization"))
	claims, err := mcpserver.ParseAccessToken(s.jwt, token, resource)
	if err != nil {
		w.Header().Set("WWW-Authenticate", mcpserver.WWWAuthenticate(origin))
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	logging.AddRequestLogFields(r.Context(), log.Fields{
		"user_id":         claims.UserID.String(),
		"organization_id": claims.OrgID.String(),
		"object":          "mcp",
	})
	// Read the membership version and live grant in one snapshot. A restore
	// followed by fresh consent must not satisfy a check for an old token.
	var currentCredentials, activeGrant bool
	err = database.DB(r.Context()).Transaction(func(tx *gorm.DB) error {
		currentCredentials = mcpserver.AccessCredentialsAreCurrent(tx, claims)
		if currentCredentials {
			activeGrant = mcpserver.AccessGrantIsActive(tx, claims, time.Now())
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil || !currentCredentials {
		w.Header().Set("WWW-Authenticate", mcpserver.WWWAuthenticate(origin))
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	if !mcpserver.OrganizationAllowsPublicMCP(claims.OrgID) {
		http.NotFound(w, r)
		return
	}
	if !activeGrant {
		w.Header().Set("WWW-Authenticate", mcpserver.WWWAuthenticate(origin))
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	if s.abuseRules != nil {
		user, err := models.FindActiveUserByIDAnyOrg(database.DB(r.Context()), claims.UserID)
		if err != nil || user.AccountID == nil {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		if !middleware.AdmitAccount(w, r, *user.AccountID) {
			return
		}
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	message, err := mcpserver.ParseJSONRPC(r.Body)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"error":   map[string]any{"code": -32700, "message": "Parse error"},
		})
		return
	}
	runtime := &mcpserver.Runtime{
		Auth: s.authService,
		Intake: factoryactions.IntakeDependencies{
			Registry:       s.registry,
			Encryptor:      s.encryptor,
			AuthService:    s.authService,
			WebhookBaseURL: s.WebhooksBaseURL,
		},
		BaseURL: s.BaseURL,
	}
	response := mcpserver.HandleJSONRPC(r.Context(), runtime, claims, message)
	if response != nil && response.Error != nil {
		logging.AddRequestLogFields(r.Context(), log.Fields{"outcome": "failure"})
	}
	if response == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(response)
}

func (s *Server) mcpHTTPClient() mcp.HTTPDoer {
	if s.registry != nil {
		return mcp.DoerFromCore(s.registry.HTTPContext())
	}
	return mcp.DoerFromCore(nil)
}

func writeOAuthError(w http.ResponseWriter, err *mcpserver.OAuthError) {
	status := err.Status
	if status == 0 {
		status = http.StatusBadRequest
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error":             err.Code,
		"error_description": err.Description,
	})
}

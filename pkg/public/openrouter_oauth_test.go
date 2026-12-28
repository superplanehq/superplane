package public

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/openrouter"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/supportsession"
	"github.com/superplanehq/superplane/pkg/workers"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/protobuf/encoding/protojson"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestOpenRouterBrowserConsent(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	orgID := r.Organization.ID.String()
	baseURL := "http://localhost"
	const publicAPIPath = "/custom-api"
	t.Setenv("PUBLIC_API_BASE_PATH", publicAPIPath)
	t.Setenv("ACCOUNT_ABUSE_RULES", `{"failedEndpoints":2}`)
	signer := jwt.NewSigner("test-openrouter-session")
	keys := openRouterTestKeys{crypto.DataKey{ID: uuid.New(), Material: bytes.Repeat([]byte{1}, 32)}}
	encryptor := crypto.NewVersionedEncryptor(keys)
	var observeVerification func()
	integrations, err := registry.NewRegistry(encryptor, registry.HTTPOptions{
		PolicyResolver: func() (registry.HTTPPolicy, error) {
			if observeVerification != nil {
				observeVerification()
			}
			return registry.HTTPPolicy{BlockedHosts: []string{"openrouter.ai"}}, nil
		},
	})
	require.NoError(t, err)
	oidc := support.NewOIDCProvider()
	server, err := NewServer(encryptor, integrations, signer, oidc, publicAPIPath, baseURL, baseURL, "test", "/app/templates", r.AuthService, false, nil)
	require.NoError(t, err)
	registerTestGRPCGateway(t, server, r.AuthService, integrations, encryptor, oidc)
	registerUnknownAPINotFound(server.Router)

	const readerRole, creatorRole = "integration-reader", "integration-creator"
	for _, role := range []struct{ name, action string }{{readerRole, "read"}, {creatorRole, "create"}} {
		require.NoError(t, r.AuthService.CreateCustomRole(orgID, &authorization.RoleDefinition{
			Name: role.name, DomainType: models.DomainTypeOrganization,
			Permissions: []*authorization.Permission{{Resource: "integrations", Action: role.action, DomainType: models.DomainTypeOrganization}},
		}))
	}
	newMember := func(name, role string) (*models.Account, *models.User) {
		t.Helper()
		account, err := models.CreateAccountInTransaction(db, name+"@example.test", name)
		require.NoError(t, err)
		if role == "" {
			return account, nil
		}
		member, err := models.CreateUserInTransaction(db, r.Organization.ID, account.ID, account.Email, account.Name)
		require.NoError(t, err)
		require.NoError(t, r.AuthService.AssignRole(member.ID.String(), role, orgID, models.DomainTypeOrganization))
		return account, member
	}
	initiator, member := newMember("initiator", models.RoleOrgMaintainer)
	reader, _ := newMember("reader", readerRole)
	creator, _ := newMember("creator", creatorRole)
	outsider, _ := newMember("outsider", "")
	foreignOrg, err := models.CreateOrganizationInTransaction(db, "foreign-workspace", "Foreign workspace")
	require.NoError(t, err)
	foreignMember, err := models.CreateUserInTransaction(db, foreignOrg.ID, outsider.ID, outsider.Email, outsider.Name)
	require.NoError(t, err)
	require.NoError(t, r.AuthService.SetupOrganization(db, foreignOrg.ID.String(), foreignMember.ID.String()))
	token := func(account *models.Account) string {
		t.Helper()
		value, err := authentication.GenerateAccountToken(signer, account.ID.String(), time.Now().Add(-time.Minute), time.Hour)
		require.NoError(t, err)
		return value
	}
	ownerToken, readerToken, creatorToken := token(initiator), token(reader), token(creator)
	otherToken, foreignToken := token(r.Account), token(outsider)
	request := func(method, path, cookie, body string, extraCookies ...*http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Organization-ID", orgID)
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: "account_token", Value: cookie})
		}
		for _, extra := range extraCookies {
			req.AddCookie(extra)
		}
		results := httptest.NewRecorder()
		server.Router.ServeHTTP(results, req)
		return results
	}
	orgPath := "/api/v1/organizations/" + orgID + "/integrations"
	createConnection := func(name string) *pb.Integration {
		t.Helper()
		body := fmt.Sprintf(`{"integrationName":"openrouter","name":%q}`, name)
		result := request(http.MethodPost, orgPath, ownerToken, body)
		require.Equal(t, http.StatusOK, result.Code, result.Body.String())
		var created pb.CreateIntegrationResponse
		require.NoError(t, protojson.Unmarshal(result.Body.Bytes(), &created))
		return created.GetIntegration()
	}
	deniedCreate := request(http.MethodPost, orgPath, creatorToken, `{"integrationName":"openrouter","name":"create-only"}`)
	require.Equal(t, http.StatusForbidden, deniedCreate.Code)
	connection := createConnection("openrouter-test")
	id := uuid.MustParse(connection.GetMetadata().GetId())
	callbackPath := publicAPIPath + "/integrations/" + id.String() + "/callback"
	settingsPath := orgPath + "/" + id.String()
	startPath := publicAPIPath + "/integrations/" + id.String() + "/openrouter/authorize"

	described := request(http.MethodGet, settingsPath, readerToken, "")
	require.Equal(t, http.StatusOK, described.Code, described.Body.String())
	var description pb.DescribeIntegrationResponse
	require.NoError(t, protojson.Unmarshal(described.Body.Bytes(), &description))
	assert.Equal(t, baseURL+startPath, description.GetIntegration().GetStatus().GetBrowserAction().GetUrl())
	require.Empty(t, description.GetIntegration().GetStatus().GetMetadata().GetFields())
	require.Equal(t, http.StatusForbidden, request(http.MethodGet, startPath, readerToken, "").Code)
	require.Equal(t, http.StatusNotFound, request(http.MethodPut, settingsPath+"/secrets", readerToken, `{"secretName":"apiKey","value":"dummy"}`).Code)

	startConsent := func() url.Values {
		t.Helper()
		started := request(http.MethodGet, startPath, ownerToken, "")
		require.Equal(t, http.StatusSeeOther, started.Code, started.Body.String())
		location, err := url.Parse(started.Header().Get("Location"))
		require.NoError(t, err)
		require.Equal(t, "openrouter.ai", location.Host)
		require.Equal(t, baseURL+callbackPath, location.Query().Get("callback_url"))
		require.Equal(t, "S256", location.Query().Get("code_challenge_method"))
		require.NotEmpty(t, location.Query().Get("state"))
		return location.Query()
	}
	consent := startConsent()
	callback := func(state string) string {
		return callbackPath + "?" + url.Values{"state": {state}, "code": {"fixture-code"}}.Encode()
	}
	providerReturn := func(consent url.Values) string {
		t.Helper()
		// OpenRouter adds code and echoes state on the requested callback URL.
		location, err := url.Parse(consent.Get("callback_url"))
		require.NoError(t, err)
		query := location.Query()
		query.Set("code", "fixture-code")
		query.Set("state", consent.Get("state"))
		location.RawQuery = query.Encode()
		return location.RequestURI()
	}
	validReturn := providerReturn(consent)
	var exchanges atomic.Int32
	server.openRouterOAuthHTTP = &http.Client{Transport: githubAppManifestTransport(func(*http.Request) (*http.Response, error) {
		exchanges.Add(1)
		return nil, fmt.Errorf("unexpected provider exchange")
	})}
	assertPending := func() {
		t.Helper()
		stored, err := models.FindIntegrationInTransaction(db, r.Organization.ID, id)
		require.NoError(t, err)
		require.Equal(t, models.IntegrationStatePending, stored.State)
		require.NotNil(t, stored.BrowserAction)
		secrets, err := models.ListIntegrationSecretsInTransaction(db, id)
		require.NoError(t, err)
		require.Len(t, secrets, 1)
		require.Equal(t, openrouter.SecretCodeVerifier, secrets[0].Name)
		require.Zero(t, exchanges.Load())
	}
	for _, tc := range []struct {
		name, method, path, cookie string
		status                     int
	}{
		{"anonymous", "GET", validReturn, "", http.StatusUnauthorized},
		{"reader", "GET", validReturn, readerToken, http.StatusForbidden},
		{"other updater", "GET", validReturn, otherToken, http.StatusBadRequest},
		{"foreign organization", "GET", validReturn, foreignToken, http.StatusForbidden},
		{"missing state", "GET", callbackPath + "?code=fixture-code", ownerToken, http.StatusBadRequest},
		{"missing code", "GET", callbackPath + "?state=" + url.QueryEscape(consent.Get("state")), ownerToken, http.StatusBadRequest},
		{"wrong state", "GET", callback("wrong"), ownerToken, http.StatusBadRequest},
		{"alternate path", "GET", strings.Replace(validReturn, "/callback", "/alternate/callback", 1), ownerToken, http.StatusNotFound},
		{"POST", "POST", validReturn, ownerToken, http.StatusMethodNotAllowed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := request(tc.method, tc.path, tc.cookie, "")
			require.Equal(t, tc.status, result.Code, result.Body.String())
		})
		assertPending()
	}
	require.NoError(t, models.PromoteToInstallationAdmin(initiator.ID.String()))
	supportToken, err := supportsession.GenerateToken(signer, initiator.ID.String(), r.Account.ID.String())
	require.NoError(t, err)
	supportCallback := request(http.MethodGet, validReturn, ownerToken, "", &http.Cookie{Name: supportsession.CookieName, Value: supportToken})
	require.Equal(t, http.StatusUnauthorized, supportCallback.Code)
	assertPending()
	require.NoError(t, r.AuthService.RemoveRole(member.ID.String(), models.RoleOrgMaintainer, orgID, models.DomainTypeOrganization))
	require.Equal(t, http.StatusForbidden, request(http.MethodGet, validReturn, ownerToken, "").Code)
	assertPending()
	require.NoError(t, r.AuthService.AssignRole(member.ID.String(), models.RoleOrgMaintainer, orgID, models.DomainTypeOrganization))
	updated := request(http.MethodPatch, settingsPath, otherToken, `{}`)
	require.Equal(t, http.StatusOK, updated.Code, updated.Body.String())
	require.Equal(t, consent, startConsent())

	// An attempt without a bound initiator cannot be adopted by actorless sync or a callback.
	require.NoError(t, db.Model(&models.Integration{}).Where("id = ?", id).Update("metadata", datatypes.NewJSONType(map[string]any{"state": "legacy-state"})).Error)
	require.Equal(t, http.StatusBadRequest, request(http.MethodGet, callback("legacy-state"), ownerToken, "").Code)
	worker := workers.NewIntegrationRequestWorker(encryptor, integrations, oidc, baseURL, baseURL)
	backgroundSync := func() {
		t.Helper()
		stored, err := models.FindIntegrationInTransaction(db, r.Organization.ID, id)
		require.NoError(t, err)
		now := time.Now().Add(-time.Second)
		require.NoError(t, stored.CreateSyncRequest(db, &now))
		requests, err := models.ListIntegrationRequests(db, []string{openrouter.Name})
		require.NoError(t, err)
		require.Len(t, requests, 1)
		require.NoError(t, worker.LockAndProcessRequest(requests[0]))
	}
	backgroundSync()
	require.Equal(t, http.StatusBadRequest, request(http.MethodGet, startPath, ownerToken, "").Code)
	restart := func(oldState string) url.Values {
		t.Helper()
		updated := request(http.MethodPatch, settingsPath, ownerToken, `{}`)
		require.Equal(t, http.StatusOK, updated.Code, updated.Body.String())
		var response pb.UpdateIntegrationResponse
		require.NoError(t, protojson.Unmarshal(updated.Body.Bytes(), &response))
		assert.Equal(t, baseURL+startPath, response.GetIntegration().GetStatus().GetBrowserAction().GetUrl())
		fresh := startConsent()
		require.NotEqual(t, oldState, fresh.Get("state"))
		require.Equal(t, http.StatusBadRequest, request(http.MethodGet, callback(oldState), ownerToken, "").Code)
		return fresh
	}
	consent = restart(consent.Get("state"))
	assertPending()

	// A provider error consumes the attempt without writing a key.
	server.openRouterOAuthHTTP = &http.Client{Transport: githubAppManifestTransport(func(*http.Request) (*http.Response, error) {
		exchanges.Add(1)
		return &http.Response{StatusCode: http.StatusForbidden, Body: http.NoBody}, nil
	})}
	validReturn = providerReturn(consent)
	require.Equal(t, http.StatusBadGateway, request(http.MethodGet, validReturn, ownerToken, "").Code)
	backgroundSync()
	require.Equal(t, http.StatusBadRequest, request(http.MethodGet, validReturn, ownerToken, "").Code)
	secrets, err := models.ListIntegrationSecretsInTransaction(db, id)
	require.NoError(t, err)
	require.Empty(t, secrets)
	require.EqualValues(t, 1, exchanges.Load())
	consent = restart(consent.Get("state"))

	const issuedKey = "dummy-inference-key"
	redeem := func(consent url.Values, duringExchange func()) *httptest.ResponseRecorder {
		t.Helper()
		entered, release := make(chan struct{}), make(chan struct{})
		defer close(release)
		var exchanged atomic.Bool
		server.openRouterOAuthHTTP = &http.Client{Transport: githubAppManifestTransport(func(req *http.Request) (*http.Response, error) {
			exchanges.Add(1)
			if exchanged.Swap(true) {
				return nil, fmt.Errorf("unexpected concurrent exchange")
			}
			close(entered)
			<-release
			return openRouterFixtureExchange(req, consent.Get("code_challenge"), issuedKey)
		})}
		returnPath := providerReturn(consent)
		result := make(chan *httptest.ResponseRecorder, 1)
		go func() { result <- request(http.MethodGet, returnPath, ownerToken, "") }()
		select {
		case <-entered:
		case early := <-result:
			t.Fatalf("callback ended before exchange: %d %s", early.Code, early.Body)
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for the exchange")
		}
		duringExchange()
		release <- struct{}{}
		return <-result
	}
	var replacement url.Values
	stale := redeem(consent, func() { replacement = restart(consent.Get("state")) })
	require.Equal(t, http.StatusBadRequest, stale.Code, stale.Body.String())
	secrets, err = models.ListIntegrationSecretsInTransaction(db, id)
	require.NoError(t, err)
	require.Len(t, secrets, 1)
	require.Equal(t, openrouter.SecretCodeVerifier, secrets[0].Name)
	validReturn = providerReturn(replacement)
	completed := redeem(replacement, func() {
		require.Equal(t, http.StatusBadRequest, request(http.MethodGet, validReturn, ownerToken, "").Code)
	})
	require.Equal(t, http.StatusSeeOther, completed.Code, completed.Body.String())
	require.Equal(t, baseURL+"/"+orgID+"/settings/integrations/"+id.String(), completed.Header().Get("Location"))
	stored, err := models.FindIntegrationInTransaction(db, r.Organization.ID, id)
	require.NoError(t, err)
	require.Equal(t, models.IntegrationStateReady, stored.State)
	require.Nil(t, stored.BrowserAction)
	require.Empty(t, stored.Metadata.Data())
	secrets, err = models.ListIntegrationSecretsInTransaction(db, id)
	require.NoError(t, err)
	require.Len(t, secrets, 1)
	require.Equal(t, openrouter.SecretAPIKey, secrets[0].Name)
	require.NotEqual(t, []byte(issuedKey), secrets[0].Value)
	key, err := encryptor.Decrypt(t.Context(), secrets[0].Value, []byte(id.String()))
	require.NoError(t, err)
	require.Equal(t, issuedKey, string(key))
	require.Equal(t, http.StatusBadRequest, request(http.MethodGet, validReturn, ownerToken, "").Code)

	t.Run("connected edit verifies keys without an idle transaction", func(t *testing.T) {
		var checked, idleTransaction bool
		observeVerification = func() {
			checked = true
			err := db.Raw(`SELECT EXISTS (
				SELECT 1 FROM pg_stat_activity
				WHERE datname = current_database() AND state = 'idle in transaction'
			)`).Scan(&idleTransaction).Error
			require.NoError(t, err)
		}
		defer func() { observeVerification = nil }()
		updated := request(http.MethodPatch, settingsPath, otherToken, `{"name":"renamed-openrouter"}`)
		require.Equal(t, http.StatusOK, updated.Code, updated.Body.String())
		require.True(t, checked, "the edit must verify the existing key")
		require.False(t, idleTransaction, "provider verification must not hold a database transaction open")
		reloaded, err := models.FindIntegrationInTransaction(db, r.Organization.ID, id)
		require.NoError(t, err)
		require.Equal(t, "renamed-openrouter", reloaded.InstallationName)
	})

	t.Run("ready pasted-key connection can complete consent", func(t *testing.T) {
		id = uuid.New()
		key, err := encryptor.Encrypt(t.Context(), []byte("pasted-key"), []byte(id.String()))
		require.NoError(t, err)
		encryptedKey := base64.StdEncoding.EncodeToString(key)
		pastedKeyConnection := models.NewIntegration(id, r.Organization.ID, openrouter.Name, "openrouter-pasted-key", map[string]any{"apiKey": encryptedKey})
		pastedKeyConnection.State = models.IntegrationStateReady
		require.NoError(t, db.Create(pastedKeyConnection).Error)
		callbackPath = publicAPIPath + "/integrations/" + id.String() + "/callback"
		startPath = openrouter.AuthorizePath(publicAPIPath, id.String())
		updated := request(http.MethodPatch, orgPath+"/"+id.String(), ownerToken, `{}`)
		require.Equal(t, http.StatusOK, updated.Code, updated.Body.String())
		var response pb.UpdateIntegrationResponse
		require.NoError(t, protojson.Unmarshal(updated.Body.Bytes(), &response))
		require.Equal(t, baseURL+startPath, response.GetIntegration().GetStatus().GetBrowserAction().GetUrl())

		assertPastedKeyReady := func() {
			t.Helper()
			stored, err := models.FindIntegrationInTransaction(db, r.Organization.ID, id)
			require.NoError(t, err)
			require.Equal(t, models.IntegrationStateReady, stored.State)
			require.Equal(t, encryptedKey, stored.Configuration.Data()["apiKey"])
		}
		consent := startConsent()
		completed := redeem(consent, assertPastedKeyReady)
		require.Equal(t, http.StatusSeeOther, completed.Code, completed.Body.String())
		assertPastedKeyReady()
		secrets, err := server.openRouterIntegrationContext(db, pastedKeyConnection).GetSecrets()
		require.NoError(t, err)
		require.Len(t, secrets, 1)
		require.Equal(t, openrouter.SecretAPIKey, secrets[0].Name)
		require.Equal(t, issuedKey, string(secrets[0].Value))
		require.Equal(t, http.StatusBadRequest, request(http.MethodGet, providerReturn(consent), ownerToken, "").Code)
	})

	removed := createConnection("openrouter-removed-during-exchange")
	id = uuid.MustParse(removed.GetMetadata().GetId())
	callbackPath = publicAPIPath + "/integrations/" + id.String() + "/callback"
	startPath = publicAPIPath + "/integrations/" + id.String() + "/openrouter/authorize"
	deletionResult := redeem(startConsent(), func() {
		pending, err := models.FindIntegrationInTransaction(db, r.Organization.ID, id)
		require.NoError(t, err)
		require.NoError(t, pending.SoftDeleteInTransaction(db))
	})
	require.Equal(t, http.StatusBadRequest, deletionResult.Code, deletionResult.Body.String())
	deleted, err := models.FindMaybeDeletedIntegrationInTransaction(db, id)
	require.NoError(t, err)
	require.True(t, deleted.DeletedAt.Valid)
	secrets, err = models.ListIntegrationSecretsInTransaction(db, id)
	require.NoError(t, err)
	require.Empty(t, secrets)
	require.EqualValues(t, 5, exchanges.Load())

	const updaterRole = "integration-updater"
	require.NoError(t, r.AuthService.CreateCustomRole(orgID, &authorization.RoleDefinition{
		Name: updaterRole, DomainType: models.DomainTypeOrganization,
		Permissions: []*authorization.Permission{{Resource: "integrations", Action: "update", DomainType: models.DomainTypeOrganization}},
	}))
	updater, _ := newMember("updater", updaterRole)
	updaterToken := token(updater)
	for _, tc := range []struct {
		name       string
		disable    func() error
		startError int
	}{
		{"role removed", func() error {
			return r.AuthService.RemoveRole(member.ID.String(), models.RoleOrgMaintainer, orgID, models.DomainTypeOrganization)
		}, http.StatusForbidden},
		{"account blocked", func() error {
			return db.Transaction(func(tx *gorm.DB) error { return initiator.Block(tx, time.Now()) })
		}, http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, r.AuthService.AssignRole(member.ID.String(), models.RoleOrgMaintainer, orgID, models.DomainTypeOrganization))
			abandoned := createConnection("openrouter-abandoned-" + tc.name)
			id = uuid.MustParse(abandoned.GetMetadata().GetId())
			callbackPath = publicAPIPath + "/integrations/" + id.String() + "/callback"
			startPath = publicAPIPath + "/integrations/" + id.String() + "/openrouter/authorize"
			oldConsent := startConsent()
			require.NoError(t, tc.disable())
			require.Equal(t, tc.startError, request(http.MethodGet, startPath, ownerToken, "").Code)
			updated := request(http.MethodPatch, orgPath+"/"+id.String(), updaterToken, `{}`)
			require.Equal(t, http.StatusOK, updated.Code, updated.Body.String())
			started := request(http.MethodGet, startPath, updaterToken, "")
			require.Equal(t, http.StatusSeeOther, started.Code, started.Body.String())
			fresh, err := url.Parse(started.Header().Get("Location"))
			require.NoError(t, err)
			require.NotEqual(t, oldConsent.Get("code_challenge"), fresh.Query().Get("code_challenge"))
			require.Equal(t, http.StatusBadRequest, request(http.MethodGet, providerReturn(oldConsent), updaterToken, "").Code)
			require.EqualValues(t, 5, exchanges.Load())
		})
	}

	t.Run("scan restriction stops consent before exchange", func(t *testing.T) {
		result := request(http.MethodPost, orgPath, otherToken, `{"integrationName":"openrouter","name":"openrouter-restricted"}`)
		require.Equal(t, http.StatusOK, result.Code, result.Body.String())
		var created pb.CreateIntegrationResponse
		require.NoError(t, protojson.Unmarshal(result.Body.Bytes(), &created))
		path := openrouter.AuthorizePath(publicAPIPath, created.GetIntegration().GetMetadata().GetId())
		started := request(http.MethodGet, path, otherToken, "")
		require.Equal(t, http.StatusSeeOther, started.Code, started.Body.String())
		location, err := url.Parse(started.Header().Get("Location"))
		require.NoError(t, err)

		for _, missing := range []string{"/api/missing-one", "/api/missing-two"} {
			require.Equal(t, http.StatusNotFound, request(http.MethodGet, missing, otherToken, "").Code)
		}
		before := exchanges.Load()
		for _, deniedPath := range []string{path, providerReturn(location.Query())} {
			denied := request(http.MethodGet, deniedPath, otherToken, "")
			assert.Equal(t, http.StatusTooManyRequests, denied.Code, denied.Body.String())
			delay, err := strconv.Atoi(denied.Header().Get("Retry-After"))
			assert.NoError(t, err)
			assert.Positive(t, delay)
		}
		require.Equal(t, before, exchanges.Load())
	})
}

func openRouterFixtureExchange(req *http.Request, challenge, key string) (*http.Response, error) {
	var body struct {
		Code     string `json:"code"`
		Verifier string `json:"code_verifier"`
		Method   string `json:"code_challenge_method"`
	}
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(body.Verifier))
	if req.Method != http.MethodPost || req.URL.String() != openrouter.KeysURL || body.Code != "fixture-code" || body.Method != "S256" || base64.RawURLEncoding.EncodeToString(digest[:]) != challenge {
		return nil, fmt.Errorf("provider rejected the exchange")
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"key":"` + key + `"}`))}, nil
}

type openRouterTestKeys struct{ key crypto.DataKey }

func (k openRouterTestKeys) Active(context.Context) (crypto.DataKey, error) { return k.key, nil }

func (k openRouterTestKeys) Find(_ context.Context, id uuid.UUID) (crypto.DataKey, error) {
	if id != k.key.ID {
		return crypto.DataKey{}, fmt.Errorf("unknown test key")
	}
	return k.key, nil
}

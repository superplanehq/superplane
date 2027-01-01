package public

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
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
	"github.com/gorilla/mux"
	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/integrations/github"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"github.com/superplanehq/superplane/pkg/supportsession"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/protobuf/encoding/protojson"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

type allowManifestEnterpriseHost struct{}

func (allowManifestEnterpriseHost) AuthorizeHost(context.Context, uuid.UUID, string) error {
	return nil
}

func TestPrivateGitHubManifestCallback(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	signer := jwt.NewSigner("private-manifest-test")
	oidc := support.NewOIDCProvider()
	server, err := NewServer(r.Encryptor, r.Registry, signer, oidc, "/api/v1", "http://localhost", "http://localhost", "test", "/app/templates", r.AuthService, false, nil)
	require.NoError(t, err)
	registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, oidc)
	org := r.Organization.ID
	orgPath := "/api/v1/organizations/" + org.String() + "/integrations"
	other, err := models.CreateAccountInTransaction(db, "manifest-other@example.com", "Other member")
	require.NoError(t, err)
	member, err := models.CreateUserInTransaction(db, org, other.ID, other.Email, other.Name)
	require.NoError(t, err)
	assignUpdate := func() {
		require.NoError(t, r.AuthService.AssignRole(member.ID.String(), models.RoleOrgAdmin, org.String(), models.DomainTypeOrganization))
	}
	assignUpdate()
	require.NoError(t, models.PromoteToInstallationAdmin(r.Account.ID.String()))
	cookie := func(account *models.Account) string {
		token, err := authentication.GenerateAccountToken(signer, account, time.Now(), time.Hour)
		require.NoError(t, err)
		return token
	}
	initiator, newSession, otherMember := cookie(r.Account), cookie(r.Account), cookie(other)
	supportToken, err := supportsession.GenerateToken(signer, r.Account.ID.String(), other.ID.String())
	require.NoError(t, err)
	const personalToken = "private-manifest-test-personal-token"
	require.NoError(t, models.CreateUserAPIToken(db, models.NewUserAPIToken(r.User, "Manifest test", crypto.HashToken(personalToken))))
	request := func(method, path, body, session string, headers map[string]string, useSupport bool) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Organization-ID", org.String())
		if session != "" {
			req.AddCookie(&http.Cookie{Name: "account_token", Value: session})
		}
		if useSupport {
			req.AddCookie(&http.Cookie{Name: supportsession.CookieName, Value: supportToken})
		}
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		res := httptest.NewRecorder()
		server.Router.ServeHTTP(res, req)
		return res
	}
	const code = "test-manifest-conversion-code"
	callback := func(id uuid.UUID, path, state, session string, useSupport bool) *httptest.ResponseRecorder {
		return request(http.MethodGet, "/api/v1/integrations/"+id.String()+path+"?code="+code+"&state="+url.QueryEscape(state), "", session, nil, useSupport)
	}
	load := func(id uuid.UUID) *models.Integration {
		stored, err := models.FindIntegrationInTransaction(db, org, id)
		require.NoError(t, err)
		return stored
	}
	attempt := func(id uuid.UUID) *models.GitHubAppManifestAttempt {
		stored, err := models.FindGitHubAppManifestAttempt(db, id)
		require.NoError(t, err)
		return stored
	}
	secrets := func(id uuid.UUID) []models.IntegrationSecret {
		rows, err := models.ListIntegrationSecrets(id)
		require.NoError(t, err)
		return rows
	}
	const recovery = "This GitHub App setup is no longer valid. Start again from the integration page. If you created a GitHub App during this setup, delete it in GitHub.\n"
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	key := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(privateKey)})
	convertedApp := `{"id":99,"slug":"private-example","client_id":"example-client","client_secret":"example-client-secret","webhook_secret":"example-hook","pem":` + strconv.Quote(string(key)) + `}`
	var exchanges atomic.Int32
	stubConversion := func(convert func(*http.Request) (int, string)) {
		server.githubAppManifestHTTP = &http.Client{Transport: githubAppManifestTransport(func(req *http.Request) (*http.Response, error) {
			exchanges.Add(1)
			status, body := convert(req)
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
	}
	stubConversion(func(*http.Request) (int, string) { return http.StatusCreated, convertedApp })
	var logs bytes.Buffer
	logger := log.StandardLogger()
	previous := logger.Out
	logger.SetOutput(&logs)
	t.Cleanup(func() { logger.SetOutput(previous) })

	const createLegacy = `{"integrationName":"github","name":"legacy","configuration":{"privateApp":true,"organization":"testhq"}}`
	const restartLegacy = `{"restartGithubAppSetup":true}`
	statusFrom := func(res *httptest.ResponseRecorder) *pb.Integration_Status {
		t.Helper()
		require.Equal(t, http.StatusOK, res.Code, res.Body.String())
		var body struct {
			Integration  json.RawMessage
			Integrations []json.RawMessage
		}
		require.NoError(t, json.Unmarshal(res.Body.Bytes(), &body))
		if body.Integration == nil {
			require.Len(t, body.Integrations, 1)
			body.Integration = body.Integrations[0]
		}
		var integration pb.Integration
		require.NoError(t, protojson.Unmarshal(body.Integration, &integration))
		return integration.GetStatus()
	}
	requireRestart := func(res *httptest.ResponseRecorder, hiddenState string) {
		t.Helper()
		status := statusFrom(res)
		require.Nil(t, status.GetBrowserAction())
		require.True(t, status.GetGithubAppSetupRestartNeeded())
		require.NotContains(t, status.GetMetadata().GetFields(), "state")
		require.NotContains(t, res.Body.String(), hiddenState)
		require.NotContains(t, res.Body.String(), r.Account.ID.String())
	}
	spoof := map[string]string{"Authorization": "Bearer " + personalToken, "X-Browser-Account-ID": r.Account.ID.String(), "Grpc-Metadata-X-Browser-Account-ID": r.Account.ID.String()}
	res := request(http.MethodPost, orgPath, createLegacy, initiator, spoof, false)
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	legacy, err := models.FindIntegrationByName(db, org, "legacy")
	require.NoError(t, err)
	legacyPath := orgPath + "/" + legacy.ID.String()
	_, err = models.FindGitHubAppManifestAttempt(db, legacy.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Equal(t, recovery, callback(legacy.ID, "/redirect", "unissued-state", initiator, false).Body.String())
	require.Zero(t, exchanges.Load())

	res = request(http.MethodPatch, legacyPath, `{"name":"legacy"}`, initiator, nil, false)
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	first := attempt(legacy.ID)
	require.Equal(t, r.Account.ID, first.AccountID)
	legacy = load(legacy.ID)
	require.Equal(t, first.CreationState, legacy.BrowserAction.Data().FormFields["state"])
	require.Contains(t, legacy.BrowserAction.Data().FormFields["manifest"], `"checks":"write"`)
	res = request(http.MethodPatch, legacyPath, `{"name":"legacy-renamed"}`, initiator, nil, false)
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	require.Equal(t, first.CreationState, attempt(legacy.ID).CreationState)
	// Attempts issued before the callback change could store their state in metadata.
	metadata := load(legacy.ID).Metadata.Data()
	metadata["state"] = first.CreationState
	require.NoError(t, db.Model(legacy).Update("metadata", datatypes.NewJSONType(metadata)).Error)
	status := statusFrom(request(http.MethodGet, legacyPath, "", initiator, nil, false))
	require.Equal(t, first.CreationState, status.GetBrowserAction().GetFormFields()["state"])
	require.WithinDuration(t, first.ExpiresAt, status.GetBrowserAction().GetExpiresAt().AsTime(), time.Second)
	require.False(t, status.GetGithubAppSetupRestartNeeded())
	requireRestart(request(http.MethodGet, legacyPath, "", otherMember, nil, false), first.CreationState)
	requireRestart(request(http.MethodGet, orgPath, "", otherMember, nil, false), first.CreationState)
	requireRestart(request(http.MethodPatch, legacyPath, `{}`, otherMember, nil, false), first.CreationState)
	require.Equal(t, first.CreationState, attempt(legacy.ID).CreationState)

	for _, path := range []string{"/redirect", "/nested/redirect"} {
		require.Equal(t, http.StatusUnauthorized, callback(legacy.ID, path, first.CreationState, "", false).Code)
	}
	require.Equal(t, http.StatusUnauthorized, callback(legacy.ID, "/redirect", first.CreationState, initiator, true).Code)
	res = callback(legacy.ID, "/redirect", first.CreationState, otherMember, false)
	require.Equal(t, http.StatusBadRequest, res.Code)
	require.NotEqual(t, recovery, res.Body.String())
	require.NoError(t, r.AuthService.RemoveRole(member.ID.String(), models.RoleOrgAdmin, org.String(), models.DomainTypeOrganization))
	const readerRole = "manifest-integration-reader"
	require.NoError(t, r.AuthService.CreateCustomRole(org.String(), &authorization.RoleDefinition{
		Name: readerRole, DisplayName: "Integration reader", DomainType: models.DomainTypeOrganization,
		Permissions: []*authorization.Permission{{Resource: "integrations", Action: "read"}},
	}))
	require.NoError(t, r.AuthService.AssignRole(member.ID.String(), readerRole, org.String(), models.DomainTypeOrganization))
	requireRestart(request(http.MethodGet, legacyPath, "", otherMember, nil, false), first.CreationState)
	res = request(http.MethodPatch, legacyPath, restartLegacy, otherMember, nil, false)
	require.Equal(t, http.StatusForbidden, res.Code, res.Body.String())
	require.Equal(t, first.CreationState, attempt(legacy.ID).CreationState)
	res = callback(legacy.ID, "/redirect", "different-state", otherMember, false)
	require.Equal(t, http.StatusForbidden, res.Code)
	require.NotEqual(t, recovery, res.Body.String())
	assignUpdate()
	require.NoError(t, db.Model(member).Update("deleted_at", time.Now()).Error)
	require.Equal(t, http.StatusForbidden, callback(legacy.ID, "/redirect", first.CreationState, otherMember, false).Code)
	require.NoError(t, db.Unscoped().Model(member).Update("deleted_at", nil).Error)

	for _, state := range []string{"", "different-state"} {
		require.Equal(t, recovery, callback(legacy.ID, "/redirect", state, initiator, false).Body.String())
	}
	require.NoError(t, db.Model(first).Update("expires_at", time.Now().Add(-time.Minute)).Error)
	require.Equal(t, recovery, callback(legacy.ID, "/redirect", first.CreationState, initiator, false).Body.String())
	requireRestart(request(http.MethodGet, legacyPath, "", initiator, nil, false), first.CreationState)
	res = request(http.MethodPatch, legacyPath, `{}`, initiator, spoof, false)
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	require.Equal(t, first.CreationState, attempt(legacy.ID).CreationState)
	res = request(http.MethodPatch, legacyPath, `{}`, initiator, nil, false)
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	legacy = load(legacy.ID)
	previousForm := attempt(legacy.ID)
	require.NotEqual(t, first.CreationState, previousForm.CreationState)
	require.True(t, previousForm.ExpiresAt.After(time.Now()))
	res = request(http.MethodPatch, legacyPath, restartLegacy, initiator, spoof, false)
	require.NotEqual(t, http.StatusOK, res.Code)
	require.Equal(t, previousForm.CreationState, attempt(legacy.ID).CreationState)

	t.Run("restart respects hosted App eligibility", func(t *testing.T) {
		t.Setenv(common.EnvGitHubAppID, "123")
		t.Setenv(common.EnvGitHubAppSlug, "superplane")
		t.Setenv(common.EnvGitHubAppPrivateKey, string(key))
		t.Setenv(common.EnvGitHubAppWebhookSecret, "test-webhook-secret")
		require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureFactories))
		res := request(http.MethodPatch, legacyPath, `{"configuration":{"privateApp":false}}`, initiator, nil, false)
		const catalogMessage = "select a repository from the global GitHub App catalog"
		require.Contains(t, statusFrom(res).GetStateDescription(), catalogMessage)
		status := statusFrom(request(http.MethodGet, legacyPath, "", otherMember, nil, false))
		require.Nil(t, status.GetBrowserAction())
		require.False(t, status.GetGithubAppSetupRestartNeeded())
		res = request(http.MethodPatch, legacyPath, restartLegacy, initiator, nil, false)
		require.Equal(t, http.StatusBadRequest, res.Code, res.Body.String())
		require.Contains(t, res.Body.String(), catalogMessage)
		require.Equal(t, previousForm.CreationState, attempt(legacy.ID).CreationState)
	})
	res = request(http.MethodPatch, legacyPath, `{"configuration":{"privateApp":true}}`, initiator, nil, false)
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())

	res = request(http.MethodPatch, legacyPath, restartLegacy, otherMember, nil, false)
	status = statusFrom(res)
	live := attempt(legacy.ID)
	require.NotEqual(t, previousForm.CreationState, live.CreationState)
	require.Equal(t, other.ID, live.AccountID)
	require.Equal(t, live.CreationState, status.GetBrowserAction().GetFormFields()["state"])
	restarted := load(legacy.ID)
	require.Equal(t, legacy.InstallationName, restarted.InstallationName)
	require.Equal(t, legacy.Configuration.Data(), restarted.Configuration.Data())
	require.Equal(t, recovery, callback(legacy.ID, "/redirect", previousForm.CreationState, initiator, false).Body.String())
	requireRestart(request(http.MethodGet, legacyPath, "", initiator, nil, false), live.CreationState)
	otherIntegration, err := models.CreateIntegration(uuid.New(), org, "github", "other integration", nil)
	require.NoError(t, err)
	require.Equal(t, recovery, callback(otherIntegration.ID, "/redirect", live.CreationState, otherMember, false).Body.String())
	require.Zero(t, exchanges.Load())
	require.Equal(t, legacy.Metadata.Data(), load(legacy.ID).Metadata.Data())
	require.Equal(t, legacy.Properties, load(legacy.ID).Properties)
	require.Empty(t, secrets(legacy.ID))

	for _, result := range []struct {
		status int
		body   string
	}{{http.StatusBadRequest, convertedApp}, {http.StatusCreated, `{"id":99}`}} {
		stubConversion(func(*http.Request) (int, string) { return result.status, result.body })
		res := callback(legacy.ID, "/redirect", live.CreationState, otherMember, false)
		require.Equal(t, http.StatusBadGateway, res.Code, res.Body.String())
		require.NotContains(t, res.Body.String(), code)
		require.NotContains(t, res.Body.String(), live.CreationState)
		require.Nil(t, attempt(legacy.ID).ClaimToken)
		require.Equal(t, legacy.Metadata.Data(), load(legacy.ID).Metadata.Data())
		require.Equal(t, legacy.Properties, load(legacy.ID).Properties)
		require.Empty(t, secrets(legacy.ID))
	}

	entered, resume := make(chan struct{}, 1), make(chan struct{})
	loaded, releaseSnapshot := make(chan struct{}), make(chan struct{})
	provider := r.Registry.Integrations["github"]
	r.Registry.Integrations["github"] = callbackIntegrationStub{Integration: provider, handle: func(ctx core.HTTPRequestContext) {
		if strings.HasSuffix(ctx.Request.URL.Path, "/setup") {
			close(loaded)
			select {
			case <-releaseSnapshot:
			case <-ctx.Request.Context().Done():
			}
		}
		provider.HandleRequest(ctx)
	}}
	snapshotResponse := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		snapshotResponse <- request(http.MethodGet, "/api/v1/integrations/"+legacy.ID.String()+"/setup", "", "", nil, false)
	}()
	select {
	case <-loaded:
	case <-time.After(5 * time.Second):
		t.Fatal("installation callback did not load its snapshot")
	}
	stubConversion(func(req *http.Request) (int, string) {
		if req.URL.Host != "api.github.com" {
			return http.StatusBadRequest, ""
		}
		entered <- struct{}{}
		select {
		case <-resume:
		case <-req.Context().Done():
		}
		return http.StatusCreated, convertedApp
	})
	done := make(chan *httptest.ResponseRecorder, 1)
	otherSession := cookie(other)
	go func() { done <- callback(legacy.ID, "/nested/redirect", live.CreationState, otherSession, false) }()
	select {
	case <-entered:
	case response := <-done:
		t.Fatalf("conversion did not start: %d %s", response.Code, response.Body.String())
	case <-time.After(5 * time.Second):
		t.Fatal("conversion did not start")
	}
	require.Equal(t, http.StatusBadRequest, callback(legacy.ID, "/redirect", live.CreationState, otherMember, false).Code)
	restartWhileClaimed := request(http.MethodPatch, legacyPath, restartLegacy, initiator, nil, false)
	close(resume)
	res = <-done
	close(releaseSnapshot)
	snapshot := <-snapshotResponse
	require.Equal(t, http.StatusConflict, restartWhileClaimed.Code, restartWhileClaimed.Body.String())
	require.Equal(t, http.StatusSeeOther, res.Code, res.Body.String())
	require.Equal(t, http.StatusBadRequest, snapshot.Code)
	r.Registry.Integrations["github"] = provider
	require.EqualValues(t, 3, exchanges.Load())
	installURL, err := url.Parse(res.Header().Get("Location"))
	require.NoError(t, err)
	require.NotEmpty(t, installURL.Query().Get("state"))
	require.NotEqual(t, live.CreationState, installURL.Query().Get("state"))
	_, err = models.FindGitHubAppManifestAttempt(db, legacy.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	saved := load(legacy.ID)
	savedSecrets := secrets(legacy.ID)
	require.Len(t, savedSecrets, 3)
	require.Equal(t, installURL.String(), saved.BrowserAction.Data().URL)
	require.Equal(t, "GET", saved.BrowserAction.Data().Method)
	require.NotEqual(t, recovery, callback(legacy.ID, "/redirect", live.CreationState, otherMember, false).Body.String())
	res = request(http.MethodPatch, legacyPath, restartLegacy, otherMember, nil, false)
	require.NotEqual(t, http.StatusOK, res.Code)
	status = statusFrom(request(http.MethodGet, legacyPath, "", otherMember, nil, false))
	require.Equal(t, installURL.String(), status.GetBrowserAction().GetUrl())
	require.False(t, status.GetGithubAppSetupRestartNeeded())
	res = request(http.MethodPatch, legacyPath, `{"name":"legacy-installed-app"}`, newSession, nil, false)
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	require.Equal(t, saved.Metadata.Data(), load(legacy.ID).Metadata.Data())
	require.Equal(t, saved.BrowserAction.Data(), load(legacy.ID).BrowserAction.Data())
	require.ElementsMatch(t, savedSecrets, secrets(legacy.ID))
	require.NotContains(t, logs.String(), code)
	require.NotContains(t, logs.String(), first.CreationState)
	require.NotContains(t, logs.String(), live.CreationState)

	t.Run("wizard restart supersedes an in-flight callback and preserves the installed app prompt", func(t *testing.T) {
		wizard, err := models.CreateIntegration(uuid.New(), org, "github", "wizard", nil)
		require.NoError(t, err)
		wizardPath := orgPath + "/" + wizard.ID.String()
		wizard.SetupState = new(datatypes.NewJSONType(models.SetupState{
			CurrentStep: &core.SetupStep{Name: github.SetupStepSelectAuthMethod, Type: core.SetupStepTypeInputs},
		}))
		wizard.Properties = datatypes.NewJSONSlice([]core.IntegrationPropertyDefinition{
			{Name: common.PropertyOwner, Type: core.IntegrationPropertyTypeString, Value: "acme"},
			{Name: common.PropertyOwnerType, Type: core.IntegrationPropertyTypeString, Value: common.OwnerTypeOrganization},
			{Name: common.PropertyHost, Type: core.IntegrationPropertyTypeString, Value: "acme.ghe.com"},
		})
		require.NoError(t, db.Save(wizard).Error)
		const chooseApp = `{"inputs":{"authMethod":"app"}}`
		res := request(http.MethodPatch, wizardPath+"/next", chooseApp, initiator, spoof, false)
		require.NotEqual(t, http.StatusOK, res.Code, res.Body.String())
		_, err = models.FindGitHubAppManifestAttempt(db, wizard.ID)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		res = request(http.MethodPatch, wizardPath+"/next", chooseApp, initiator, nil, false)
		require.Equal(t, http.StatusOK, res.Code, res.Body.String())
		old := attempt(wizard.ID)
		before := load(wizard.ID)
		exchanges.Store(0)
		restoreLicense := github.WithGitHubEnterpriseForTest(nil)
		res = callback(wizard.ID, "/redirect", old.CreationState, initiator, false)
		restoreLicense()
		require.Equal(t, http.StatusForbidden, res.Code)
		require.Equal(t, recovery, callback(wizard.ID, "/redirect", "different-state", otherMember, false).Body.String())
		require.Equal(t, before.Properties, load(wizard.ID).Properties)
		require.Empty(t, secrets(wizard.ID))
		require.Zero(t, exchanges.Load())

		t.Cleanup(github.WithGitHubEnterpriseForTest(allowManifestEnterpriseHost{}))
		oldEntered, newEntered := make(chan struct{}), make(chan struct{})
		finishOld, finishNew := make(chan struct{}), make(chan struct{})
		var calls atomic.Int32
		stubConversion(func(req *http.Request) (int, string) {
			if req.URL.Host != "api.acme.ghe.com" {
				return http.StatusBadRequest, ""
			}
			if calls.Add(1) == 1 {
				close(oldEntered)
				select {
				case <-finishOld:
				case <-req.Context().Done():
				}
			} else {
				close(newEntered)
				select {
				case <-finishNew:
				case <-req.Context().Done():
				}
			}
			return http.StatusCreated, convertedApp
		})
		oldResponse, newResponse := make(chan *httptest.ResponseRecorder, 1), make(chan *httptest.ResponseRecorder, 1)
		waitForExchange := func(started <-chan struct{}, response <-chan *httptest.ResponseRecorder) {
			t.Helper()
			select {
			case <-started:
			case result := <-response:
				t.Fatalf("conversion did not start: %d %s", result.Code, result.Body.String())
			case <-time.After(5 * time.Second):
				t.Fatal("conversion did not start")
			}
		}
		go func() { oldResponse <- callback(wizard.ID, "/redirect", old.CreationState, initiator, false) }()
		waitForExchange(oldEntered, oldResponse)
		res = request(http.MethodPatch, wizardPath+"/previous", `{}`, otherMember, nil, false)
		require.Equal(t, http.StatusOK, res.Code, res.Body.String())
		res = request(http.MethodPatch, wizardPath+"/next", chooseApp, otherMember, nil, false)
		require.Equal(t, http.StatusOK, res.Code, res.Body.String())
		current := attempt(wizard.ID)
		go func() { newResponse <- callback(wizard.ID, "/redirect", current.CreationState, otherSession, false) }()
		waitForExchange(newEntered, newResponse)
		claim := attempt(wizard.ID).ClaimToken
		close(finishOld)
		require.Equal(t, recovery, (<-oldResponse).Body.String())
		require.NotNil(t, claim)
		require.Equal(t, claim, attempt(wizard.ID).ClaimToken)
		require.Empty(t, secrets(wizard.ID))
		close(finishNew)
		res = <-newResponse
		require.Equal(t, http.StatusSeeOther, res.Code, res.Body.String())
		location := res.Header().Get("Location")
		require.Contains(t, location, "https://acme.ghe.com/")
		require.NotContains(t, location, url.QueryEscape(current.CreationState))
		committed := load(wizard.ID)
		committedSecrets := secrets(wizard.ID)
		require.Len(t, committedSecrets, 3)
		require.Equal(t, github.SetupStepInstallApp, committed.SetupState.Data().CurrentStep.Name)
		require.Equal(t, location, committed.SetupState.Data().CurrentStep.RedirectPrompt.URL)
		for _, change := range []struct{ path, body string }{{"/previous", `{}`}, {"/next", chooseApp}} {
			res = request(http.MethodPatch, wizardPath+change.path, change.body, initiator, nil, false)
			require.Equal(t, http.StatusOK, res.Code, res.Body.String())
		}
		require.Equal(t, committed.Properties, load(wizard.ID).Properties)
		require.Equal(t, committed.SetupState.Data(), load(wizard.ID).SetupState.Data())
		require.ElementsMatch(t, committedSecrets, secrets(wizard.ID))
		_, err = models.FindGitHubAppManifestAttempt(db, wizard.ID)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		require.EqualValues(t, 2, exchanges.Load())
	})
}

type callbackIntegrationStub struct {
	core.Integration
	handle func(core.HTTPRequestContext)
}

func (s callbackIntegrationStub) HandleRequest(ctx core.HTTPRequestContext) {
	s.handle(ctx)
}

func TestIntegrationCallbackDoesNotRestoreRemovedIntegration(t *testing.T) {
	for _, tc := range []struct {
		name       string
		persist    bool
		hardDelete bool
	}{
		{name: "rejected callback after soft delete"},
		{name: "redirect after soft delete", persist: true},
		{name: "redirect after hard delete", persist: true, hardDelete: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resources := support.Setup(t)
			db := database.DB(t.Context())
			integration, err := models.CreateIntegration(uuid.New(), resources.Organization.ID, "callback-stub", "callback", nil)
			require.NoError(t, err)

			entered := make(chan struct{})
			resume := make(chan struct{})
			var persistErr error
			resources.Registry.Integrations[integration.AppName] = callbackIntegrationStub{handle: func(ctx core.HTTPRequestContext) {
				close(entered)
				<-resume
				if !tc.persist {
					http.Error(ctx.Response, "callback rejected", http.StatusUnauthorized)
					return
				}

				ctx.Integration.SetMetadata(map[string]any{"bound": true})
				persistErr = ctx.Integration.(interface{ Persist() error }).Persist()
				http.Redirect(ctx.Response, ctx.Request, "/connections", http.StatusSeeOther)
			}}

			server := &Server{registry: resources.Registry, encryptor: resources.Encryptor}
			res := httptest.NewRecorder()
			req := integrationCallbackRequest(t, integration.ID)
			done := make(chan struct{})
			go func() {
				defer close(done)
				server.HandleIntegrationRequest(res, req)
			}()
			defer func() {
				close(resume)
				<-done
			}()
			select {
			case <-entered:
			case <-done:
				t.Fatal("request ended before the provider callback")
			}

			var deleted *models.Integration
			if tc.hardDelete {
				require.NoError(t, integration.HardDelete(db))
			} else {
				require.NoError(t, integration.SoftDeleteInTransaction(db))
				deleted, err = models.FindMaybeDeletedIntegrationInTransaction(db, integration.ID)
				require.NoError(t, err)
				require.True(t, deleted.DeletedAt.Valid)
			}
			resume <- struct{}{}
			<-done

			if tc.persist {
				require.NoError(t, persistErr)
				require.Equal(t, http.StatusSeeOther, res.Code)
				require.Equal(t, "/connections", res.Header().Get("Location"))
			} else {
				require.Equal(t, http.StatusUnauthorized, res.Code)
				require.Equal(t, "callback rejected\n", res.Body.String())
			}

			stored, err := models.FindMaybeDeletedIntegrationInTransaction(db, integration.ID)
			if tc.hardDelete {
				require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			} else {
				require.NoError(t, err)
				require.Equal(t, deleted.DeletedAt, stored.DeletedAt)
			}
			_, err = models.FindIntegrationInTransaction(db, resources.Organization.ID, integration.ID)
			require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		})
	}
}

func TestIntegrationCallbackPersistsChangesToActiveIntegration(t *testing.T) {
	resources := support.Setup(t)
	db := database.DB(t.Context())
	integration, err := models.CreateIntegration(uuid.New(), resources.Organization.ID, "github", "github", nil)
	require.NoError(t, err)
	_, err = models.CreateIntegration(uuid.New(), resources.Organization.ID, "github", "github-acme", nil)
	require.NoError(t, err)
	appState := core.IntegrationPropertyDefinition{Type: core.IntegrationPropertyTypeString, Name: "appState", Value: "pending"}
	appSlug := core.IntegrationPropertyDefinition{Type: core.IntegrationPropertyTypeString, Name: "appSlug", Value: "acme-app"}
	require.NoError(t, db.Model(integration).Updates(map[string]any{
		"browser_action":    datatypes.NewJSONType(models.BrowserAction{URL: "/connect"}),
		"properties":        datatypes.NewJSONSlice([]core.IntegrationPropertyDefinition{appState}),
		"state_description": "Connecting",
	}).Error)

	updatedConfig := map[string]any{"managed": true}
	interimCapabilities := datatypes.NewJSONSlice([]models.CapabilityState{{Name: "issues", State: core.IntegrationCapabilityStateDisabled}})
	updatedMetadata := map[string]any{"owner": "acme"}
	resources.Registry.Integrations[integration.AppName] = callbackIntegrationStub{handle: func(ctx core.HTTPRequestContext) {
		// Write these fields independently after the dispatcher loads the row.
		require.NoError(t, db.Model(integration).Updates(map[string]any{
			"configuration": datatypes.NewJSONType(updatedConfig),
			"capabilities":  interimCapabilities,
		}).Error)
		ctx.Integration.SetMetadata(updatedMetadata)
		ctx.Integration.Ready()
		ctx.Integration.RemoveBrowserAction()
		ctx.Capabilities.Enable("issues")
		properties := ctx.Integration.Properties()
		require.NoError(t, properties.Create(appSlug))
		require.NoError(t, ctx.Integration.(interface{ Persist() error }).Persist())

		beforeRedirect, err := models.FindIntegrationInTransaction(db, resources.Organization.ID, integration.ID)
		require.NoError(t, err)
		require.Equal(t, updatedMetadata, beforeRedirect.Metadata.Data())
		require.Equal(t, "github-acme (1)", beforeRedirect.InstallationName)
		require.Equal(t, interimCapabilities, beforeRedirect.Capabilities)
		require.ElementsMatch(t, []core.IntegrationPropertyDefinition{appState, appSlug}, beforeRedirect.Properties)
		require.NoError(t, properties.Delete(appState.Name))
		http.Redirect(ctx.Response, ctx.Request, "/connections", http.StatusSeeOther)
	}}

	server := &Server{registry: resources.Registry, encryptor: resources.Encryptor}
	res := httptest.NewRecorder()
	server.HandleIntegrationRequest(res, integrationCallbackRequest(t, integration.ID))
	require.Equal(t, http.StatusSeeOther, res.Code)
	require.Equal(t, "/connections", res.Header().Get("Location"))

	stored, err := models.FindIntegrationInTransaction(db, resources.Organization.ID, integration.ID)
	require.NoError(t, err)
	require.Equal(t, updatedConfig, stored.Configuration.Data())
	require.Equal(t, updatedMetadata, stored.Metadata.Data())
	require.ElementsMatch(t, []core.IntegrationPropertyDefinition{appSlug}, stored.Properties)
	require.Equal(t, []models.CapabilityState{{Name: "issues", State: core.IntegrationCapabilityStateEnabled}}, []models.CapabilityState(stored.Capabilities))
	require.Equal(t, models.IntegrationStateReady, stored.State)
	require.Empty(t, stored.StateDescription)
	require.Nil(t, stored.BrowserAction)
}

func integrationCallbackRequest(t *testing.T, id uuid.UUID) *http.Request {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/integrations/"+id.String()+"/setup", nil)
	return mux.SetURLVars(req, map[string]string{"integrationID": id.String()})
}

package public

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"github.com/superplanehq/superplane/test/support"
)

func TestSetupOwnerIgnoresInstallationSettings(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	middleware.ResetOwnerSetupStateForTests()

	r := support.Setup(t)
	require.NoError(t, database.TruncateTables())

	t.Setenv("BASE_URL", "http://localhost:8000")

	server, err := NewServer(
		r.Encryptor,
		r.Registry,
		jwt.NewSigner("test-client-secret"),
		support.NewOIDCProvider(),
		"",
		"",
		"",
		"test",
		"/app/templates",
		r.AuthService, false,
		nil,
	)
	require.NoError(t, err)

	body, err := json.Marshal(map[string]any{
		"email":                        "owner@example.com",
		"first_name":                   "Owner",
		"last_name":                    "User",
		"password":                     "Password1",
		"allow_private_network_access": true,
		"smtp_enabled":                 true,
		"smtp_host":                    "smtp.example.com",
		"smtp_port":                    587,
		"smtp_username":                "smtp-user",
		"smtp_password":                "smtp-pass",
		"smtp_from_name":               "SuperPlane",
		"smtp_from_email":              "noreply@example.com",
		"smtp_use_tls":                 true,
	})
	require.NoError(t, err)

	response := execRequest(server, requestParams{
		method:      http.MethodPost,
		path:        "/api/v1/setup-owner",
		body:        body,
		contentType: "application/json",
	})

	assert.Equal(t, http.StatusOK, response.Code)

	metadata, err := models.GetInstallationMetadata(database.Conn())
	require.NoError(t, err)
	assert.False(t, metadata.AllowPrivateNetworkAccess)

	_, err = models.FindEmailSettings(models.EmailProviderSMTP)
	require.Error(t, err)

	organization, err := models.FindOrganizationByName("Demo")
	require.NoError(t, err)
	credit, err := billingmodels.DescribeOrganizationLLMCredit(database.Conn(), organization.ID)
	require.NoError(t, err)
	assert.Zero(t, credit.GrantMicros)

	owner, err := models.FindAccountByEmail(database.DB(t.Context()), "owner@example.com")
	require.NoError(t, err)
	assert.False(t, owner.HasReceivedWelcomeCredit())

	var fleets []models.RunnerFleet
	require.NoError(t, database.Conn().
		Where("scope_type = ?", models.RunnerFleetScopeInstallation).
		Find(&fleets).Error)
	require.Empty(t, fleets)
}

func setupOwnerTestServer(t *testing.T) *Server {
	middleware.ResetOwnerSetupStateForTests()

	r := support.Setup(t)
	require.NoError(t, database.TruncateTables())

	t.Setenv("BASE_URL", "http://localhost:8000")

	server, err := NewServer(
		r.Encryptor,
		r.Registry,
		jwt.NewSigner("test-client-secret"),
		support.NewOIDCProvider(),
		"",
		"",
		"",
		"test",
		"/app/templates",
		r.AuthService, false,
		nil,
	)
	require.NoError(t, err)
	return server
}

func TestSetupOwnerRequestBodyLimit(t *testing.T) {
	server := setupOwnerTestServer(t)
	post := func(body string) *httptest.ResponseRecorder {
		// Wrap the reader so httptest does not infer a content length.
		request := httptest.NewRequest(http.MethodPost, "/api/v1/setup-owner", io.NopCloser(strings.NewReader(body)))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		server.Router.ServeHTTP(response, request)
		return response
	}

	const limit = 16 * 1024
	const ownerJSON = `{"email":"owner@example.com","first_name":"Owner","last_name":"User","password":"Password1"}`
	atLimit := ownerJSON + strings.Repeat(" ", limit-len(ownerJSON))
	overLimit := atLimit + " "
	require.Equal(t, http.StatusRequestEntityTooLarge, post(overLimit).Code)

	db := database.DB(t.Context())
	var accounts, organizations int64
	require.NoError(t, db.Model(&models.Account{}).Count(&accounts).Error)
	require.NoError(t, db.Model(&models.Organization{}).Count(&organizations).Error)
	require.Zero(t, accounts)
	require.Zero(t, organizations)

	require.Equal(t, http.StatusBadRequest, post(`{"email":`).Code)
	response := post(atLimit)
	require.Equal(t, http.StatusOK, response.Code)
	require.True(t, slices.ContainsFunc(response.Result().Cookies(), func(cookie *http.Cookie) bool {
		return cookie.Name == "account_token" && cookie.Value != ""
	}), "owner session cookie was not issued")
	assert.Equal(t, http.StatusConflict, post(overLimit).Code)
}

// submitOwnerForm creates the owner account through the public endpoint and
// returns the account_token cookie issued for the new owner session.
func submitOwnerForm(t *testing.T, server *Server) string {
	body, err := json.Marshal(map[string]any{
		"email":      "owner@example.com",
		"first_name": "Owner",
		"last_name":  "User",
		"password":   "Password1",
	})
	require.NoError(t, err)

	response := execRequest(server, requestParams{
		method:      http.MethodPost,
		path:        "/api/v1/setup-owner",
		body:        body,
		contentType: "application/json",
	})
	require.Equal(t, http.StatusOK, response.Code)

	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == "account_token" {
			return cookie.Value
		}
	}

	t.Fatal("account_token cookie was not issued")
	return ""
}

func getSetupOwnerStatus(t *testing.T, server *Server, authCookie string) map[string]any {
	response := execRequest(server, requestParams{
		method:     http.MethodGet,
		path:       "/api/v1/setup-owner/status",
		authCookie: authCookie,
	})
	require.Equal(t, http.StatusOK, response.Code)

	var status map[string]any
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &status))
	return status
}

func patchSetupOwnerProgress(t *testing.T, server *Server, authCookie string, step string) *httptest.ResponseRecorder {
	body, err := json.Marshal(map[string]any{"step": step})
	require.NoError(t, err)

	return execRequest(server, requestParams{
		method:      http.MethodPatch,
		path:        "/api/v1/setup-owner/progress",
		body:        body,
		contentType: "application/json",
		authCookie:  authCookie,
	})
}

func TestSetupOwnerStatusRequired(t *testing.T) {
	t.Setenv("SUPERPLANE_BEACON_ENABLED", "no")
	server := setupOwnerTestServer(t)

	status := getSetupOwnerStatus(t, server, "")
	assert.Equal(t, setupOwnerStatusRequired, status["status"])
	assert.NotContains(t, status, "step")
	assert.NotContains(t, status, "organization_slug")
	assert.Equal(t, false, status["beacon_enabled"])
}

func TestSetupOwnerStatusReportsBeacon(t *testing.T) {
	t.Setenv("SUPERPLANE_BEACON_ENABLED", "yes")
	t.Setenv("SUPERPLANE_INSTALLATION_TYPE", "kubernetes")
	server := setupOwnerTestServer(t)

	status := getSetupOwnerStatus(t, server, "")
	assert.Equal(t, true, status["beacon_enabled"])
	assert.Equal(t, "kubernetes", status["installation_type"])
}

func TestSetupOwnerPersistsShareOwnerIdentity(t *testing.T) {
	server := setupOwnerTestServer(t)
	body, err := json.Marshal(map[string]any{
		"email":                "owner@example.com",
		"first_name":           "Owner",
		"last_name":            "User",
		"password":             "Password1",
		"share_owner_identity": true,
	})
	require.NoError(t, err)

	response := execRequest(server, requestParams{
		method:      http.MethodPost,
		path:        "/api/v1/setup-owner",
		body:        body,
		contentType: "application/json",
	})
	require.Equal(t, http.StatusOK, response.Code)

	metadata, err := models.GetInstallationMetadata(database.Conn())
	require.NoError(t, err)
	assert.True(t, metadata.ShareOwnerIdentity)
}

func TestSetupOwnerStatusInProgress(t *testing.T) {
	server := setupOwnerTestServer(t)
	authCookie := submitOwnerForm(t, server)

	status := getSetupOwnerStatus(t, server, authCookie)
	assert.Equal(t, setupOwnerStatusInProgress, status["status"])
	assert.Equal(t, models.OwnerSetupStepLicense, status["step"])
	assert.NotContains(t, status, "organization_slug")
}

func TestSetupOwnerProgressUpdate(t *testing.T) {
	server := setupOwnerTestServer(t)
	authCookie := submitOwnerForm(t, server)

	response := patchSetupOwnerProgress(t, server, authCookie, models.OwnerSetupStepSMTP)
	assert.Equal(t, http.StatusOK, response.Code)

	var progress map[string]any
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &progress))
	assert.Equal(t, setupOwnerStatusInProgress, progress["status"])
	assert.Equal(t, models.OwnerSetupStepSMTP, progress["step"])

	status := getSetupOwnerStatus(t, server, authCookie)
	assert.Equal(t, setupOwnerStatusInProgress, status["status"])
	assert.Equal(t, models.OwnerSetupStepSMTP, status["step"])
}

func TestSetupOwnerProgressAcceptsDockerStep(t *testing.T) {
	server := setupOwnerTestServer(t)
	authCookie := submitOwnerForm(t, server)

	response := patchSetupOwnerProgress(t, server, authCookie, models.OwnerSetupStepFleetDocker)
	assert.Equal(t, http.StatusOK, response.Code)

	status := getSetupOwnerStatus(t, server, authCookie)
	assert.Equal(t, models.OwnerSetupStepFleetDocker, status["step"])
}

func TestSetupOwnerProgressRejectsUnknownStep(t *testing.T) {
	server := setupOwnerTestServer(t)
	authCookie := submitOwnerForm(t, server)

	response := patchSetupOwnerProgress(t, server, authCookie, "not-a-step")
	assert.Equal(t, http.StatusBadRequest, response.Code)

	status := getSetupOwnerStatus(t, server, authCookie)
	assert.Equal(t, models.OwnerSetupStepLicense, status["step"])
}

func TestSetupOwnerStatusComplete(t *testing.T) {
	server := setupOwnerTestServer(t)
	authCookie := submitOwnerForm(t, server)

	response := patchSetupOwnerProgress(t, server, authCookie, "")
	assert.Equal(t, http.StatusOK, response.Code)

	status := getSetupOwnerStatus(t, server, authCookie)
	assert.Equal(t, setupOwnerStatusComplete, status["status"])
	assert.NotContains(t, status, "step")
}

func TestSetupOwnerProgressRejectsReopen(t *testing.T) {
	server := setupOwnerTestServer(t)
	authCookie := submitOwnerForm(t, server)

	response := patchSetupOwnerProgress(t, server, authCookie, "")
	require.Equal(t, http.StatusOK, response.Code)

	response = patchSetupOwnerProgress(t, server, authCookie, models.OwnerSetupStepSMTP)
	assert.Equal(t, http.StatusConflict, response.Code)

	response = patchSetupOwnerProgress(t, server, authCookie, "")
	assert.Equal(t, http.StatusConflict, response.Code)

	status := getSetupOwnerStatus(t, server, authCookie)
	assert.Equal(t, setupOwnerStatusComplete, status["status"])
}

func TestSetupOwnerProgressRejectsNonAdmin(t *testing.T) {
	server := setupOwnerTestServer(t)
	submitOwnerForm(t, server)

	account, err := models.CreateAccount("Regular User", "regular@example.com")
	require.NoError(t, err)

	signer := jwt.NewSigner("test-client-secret")
	token, err := authentication.GenerateAccountToken(signer, account.ID.String(), time.Now(), time.Hour)
	require.NoError(t, err)

	response := patchSetupOwnerProgress(t, server, token, models.OwnerSetupStepSMTP)
	assert.Equal(t, http.StatusForbidden, response.Code)
}

func TestSetupOwnerSkipsWelcomeCreditWhenBillingDisabled(t *testing.T) {
	t.Setenv(billingmodels.BillingEnabledEnv, "no")
	server := setupOwnerTestServer(t)
	authCookie := submitOwnerForm(t, server)

	organization, err := models.FindOrganizationByName("Demo")
	require.NoError(t, err)
	credit, err := billingmodels.DescribeOrganizationLLMCredit(database.Conn(), organization.ID)
	require.NoError(t, err)
	assert.Zero(t, credit.GrantMicros)

	plan, err := billingmodels.FindOrganizationBillingPlan(database.Conn(), organization.ID)
	require.NoError(t, err)
	assert.Nil(t, plan)

	owner, err := models.FindAccountByEmail(database.DB(t.Context()), "owner@example.com")
	require.NoError(t, err)
	assert.False(t, owner.HasReceivedWelcomeCredit())

	status := getSetupOwnerStatus(t, server, authCookie)
	assert.Equal(t, setupOwnerStatusInProgress, status["status"])
	assert.Equal(t, models.OwnerSetupStepLicense, status["step"])
}

func TestSetupOwnerSeedsDemoBillingOnlyInDevelopment(t *testing.T) {
	for _, tc := range []struct {
		name    string
		appEnv  string
		billing string
		seeded  bool
	}{
		{name: "development", appEnv: "development", billing: "yes", seeded: true},
		{name: "production", appEnv: "production", billing: "yes"},
		{name: "test", appEnv: "test", billing: "yes"},
		{name: "unset environment", billing: "yes"},
		{name: "billing disabled", appEnv: "development", billing: "no"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("APP_ENV", tc.appEnv)
			t.Setenv(billingmodels.BillingEnabledEnv, tc.billing)
			server := setupOwnerTestServer(t)
			submitOwnerForm(t, server)

			db := database.DB(t.Context())
			organization, err := models.FindOrganizationByName("Demo")
			require.NoError(t, err)
			credit, err := billingmodels.DescribeOrganizationLLMCredit(db, organization.ID)
			require.NoError(t, err)
			plan, err := billingmodels.FindOrganizationBillingPlan(db, organization.ID)
			require.NoError(t, err)
			if !tc.seeded {
				assert.Zero(t, credit.GrantMicros)
				if tc.billing == "no" {
					assert.Nil(t, plan)
					return
				}
				require.NotNil(t, plan)
				assert.Equal(t, billingmodels.BillingPlanNone, plan.Plan)
				return
			}

			require.NotNil(t, plan)
			assert.Equal(t, billingmodels.BillingPlanBusiness, plan.Plan)
			assert.Equal(t, billingmodels.BillingPlanSourceAdmin, plan.PlanSource)
			assert.True(t, plan.IsActiveBusiness())
			assert.Nil(t, plan.PolarSubscriptionID)
			assert.False(t, plan.Catalog.RequirePaymentMethod)
			assert.Equal(t, int64(1_000_000_000), credit.RemainingMicros)
			require.NoError(t, billingmodels.AssertHostedRunAllowed(db, organization.ID, nil))
			retryBody, err := json.Marshal(SetupOwnerRequest{
				Email: "owner@example.com", FirstName: "Owner", LastName: "User", Password: "Password1",
			})
			require.NoError(t, err)
			retry := execRequest(server, requestParams{
				method: http.MethodPost, path: "/api/v1/setup-owner", body: retryBody, contentType: "application/json",
			})
			assert.Equal(t, http.StatusConflict, retry.Code)
			credit, err = billingmodels.DescribeOrganizationLLMCredit(db, organization.ID)
			require.NoError(t, err)
			assert.Equal(t, int64(1_000_000_000), credit.RemainingMicros)

			other, err := models.CreateOrganization("Another organization", "")
			require.NoError(t, err)
			otherCredit, err := billingmodels.DescribeOrganizationLLMCredit(db, other.ID)
			require.NoError(t, err)
			assert.Zero(t, otherCredit.GrantMicros)
			otherPlan, err := billingmodels.FindOrganizationBillingPlan(db, other.ID)
			require.NoError(t, err)
			require.NotNil(t, otherPlan)
			assert.Equal(t, billingmodels.BillingPlanNone, otherPlan.Plan)
		})
	}
}

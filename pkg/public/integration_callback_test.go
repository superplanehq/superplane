package public

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/github"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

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
	appID := core.IntegrationPropertyDefinition{Type: core.IntegrationPropertyTypeString, Name: "appID", Value: "99"}
	require.NoError(t, db.Model(integration).Updates(map[string]any{
		"browser_action":    datatypes.NewJSONType(models.BrowserAction{URL: "/connect"}),
		"properties":        datatypes.NewJSONSlice([]core.IntegrationPropertyDefinition{appID, appState}),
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
		require.ElementsMatch(t, []core.IntegrationPropertyDefinition{appID, appState, appSlug}, beforeRedirect.Properties)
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
	require.ElementsMatch(t, []core.IntegrationPropertyDefinition{appID, appSlug}, stored.Properties)
	require.Equal(t, []models.CapabilityState{{Name: "issues", State: core.IntegrationCapabilityStateEnabled}}, []models.CapabilityState(stored.Capabilities))
	require.Equal(t, models.IntegrationStateReady, stored.State)
	require.Empty(t, stored.StateDescription)
	require.Nil(t, stored.BrowserAction)
}

func TestGitHubAppUninstallReplacesPendingPermissionUpdate(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, _ := creationTestServer(t)
	i := seedGitHubCreation(t, r.Organization.ID, false)
	db := database.DB(t.Context())
	properties := contexts.NewIntegrationPropertyStorage(i)
	require.NoError(t, properties.Delete(common.PropertyAppState))
	for name, value := range map[string]string{
		common.PropertyAppID:              "123",
		common.PropertyAppSlug:            "dummy-app",
		common.PropertyAppInstallationID:  "99",
		common.PropertyAppInstallationURL: "https://github.com/settings/installations/99",
	} {
		require.NoError(t, properties.Create(core.IntegrationPropertyDefinition{Name: name, Type: core.IntegrationPropertyTypeString, Value: value}))
	}
	setup := datatypes.NewJSONType(models.SetupState{
		CurrentStep:   &core.SetupStep{Name: github.SetupStepAcceptAppPermissionUpdate, Type: core.SetupStepTypeInputs},
		PreviousSteps: []core.SetupStep{{Name: github.SetupStepUpdateAppPermissions, Type: core.SetupStepTypeInputs}},
	})
	i.SetupState = &setup
	i.State = models.IntegrationStateReady
	i.Capabilities = datatypes.NewJSONSlice([]models.CapabilityState{
		{Name: "github.getIssue", State: core.IntegrationCapabilityStateEnabled},
		{Name: "github.createIssue", State: core.IntegrationCapabilityStateRequested},
	})
	require.NoError(t, db.Save(i).Error)
	const webhookSecret = "dummy-webhook-secret"
	secrets := contexts.NewIntegrationSecretStorage(db, server.encryptor, i)
	require.NoError(t, secrets.Create(core.IntegrationSecretDefinition{Name: common.SecretAppWebhookSecret, Value: webhookSecret}))

	body := []byte(`{"action":"deleted","installation":{"id":99}}`)
	response := execRequest(server, requestParams{
		method:      http.MethodPost,
		path:        "/api/v1/integrations/" + i.ID.String() + "/webhook",
		contentType: "application/json",
		body:        body,
		headers: map[string]string{
			"X-GitHub-Event":      "installation",
			"X-Hub-Signature-256": "sha256=" + crypto.Sign([]byte(webhookSecret), body),
		},
	})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	stored, err := models.FindIntegrationInTransaction(db, i.OrganizationID, i.ID)
	require.NoError(t, err)
	require.Equal(t, models.IntegrationStateError, stored.State)
	require.Contains(t, stored.StateDescription, "uninstalled")
	require.ElementsMatch(t, []models.CapabilityState{
		{Name: "github.getIssue", State: core.IntegrationCapabilityStateEnabled},
		{Name: "github.createIssue", State: core.IntegrationCapabilityStateAvailable},
	}, []models.CapabilityState(stored.Capabilities))
	storedProperties := contexts.NewIntegrationPropertyStorage(stored)
	_, err = storedProperties.GetString(common.PropertyAppInstallationID)
	require.Error(t, err)
	_, err = storedProperties.GetString(common.PropertyAppInstallationURL)
	require.Error(t, err)
	state, err := storedProperties.GetString(common.PropertyAppState)
	require.NoError(t, err)
	require.NotEmpty(t, state)
	require.NotNil(t, stored.SetupState)
	require.Empty(t, stored.SetupState.Data().PreviousSteps)
	step := stored.SetupState.Data().CurrentStep
	require.NotNil(t, step)
	require.Equal(t, github.SetupStepInstallApp, step.Name)
	require.NotNil(t, step.RedirectPrompt)
	require.Equal(t, http.MethodGet, step.RedirectPrompt.Method)
	require.Equal(t, "https://github.com/apps/dummy-app/installations/new?state="+url.QueryEscape(state), step.RedirectPrompt.URL)
}

func integrationCallbackRequest(t *testing.T, id uuid.UUID) *http.Request {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/integrations/"+id.String()+"/setup", nil)
	return mux.SetURLVars(req, map[string]string{"integrationID": id.String()})
}

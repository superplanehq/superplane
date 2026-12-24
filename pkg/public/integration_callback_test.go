package public

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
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

func integrationCallbackRequest(t *testing.T, id uuid.UUID) *http.Request {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/integrations/"+id.String()+"/setup", nil)
	return mux.SetURLVars(req, map[string]string{"integrationID": id.String()})
}

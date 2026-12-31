package organizations

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/jira"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	testcontexts "github.com/superplanehq/superplane/test/support/contexts"
	"github.com/superplanehq/superplane/test/support/impl"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/structpb"
	"gorm.io/gorm"
)

type jiraWithTestHTTP struct{ jira.Jira }

func (j jiraWithTestHTTP) Sync(ctx core.SyncContext) error {
	ctx.HTTP = &testcontexts.HTTPContext{Responses: []*http.Response{
		{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"accountId":"test-account"}`))},
		{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`[]`))},
	}}
	return j.Jira.Sync(ctx)
}

func Test__UpdateIntegration(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	baseURL := "http://localhost"

	t.Run("hosted GitHub rename works with one database connection", func(t *testing.T) {
		db := database.Conn()
		const installationID = 101
		require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{
			Provider: models.ProviderGitHub, InstallationID: installationID, AccountLogin: "acme", AccountType: "Organization",
		}))
		integration, err := models.FindOrCreateVCSProviderBinding(db, r.Organization.ID, models.ProviderGitHub, installationID, "acme")
		require.NoError(t, err)

		limitIntegrationTestPool(t)
		requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		name := support.RandomName("github")
		updated, err := UpdateIntegration(requestCtx, r.Registry, nil, baseURL, baseURL, r.Organization.ID.String(), integration.ID.String(), nil, name, false)
		require.NoError(t, err)
		assert.Equal(t, name, updated.GetIntegration().GetMetadata().GetName())
		assert.Equal(t, models.IntegrationStateReady, updated.GetIntegration().GetStatus().GetState())
	})

	t.Run("GitHub owner change without a browser invalidates the attempt but rename preserves it", func(t *testing.T) {
		orgID := r.Organization.ID.String()
		browser := authentication.WithBrowserAccount(ctx, r.Account.ID)
		config, err := structpb.NewStruct(map[string]any{"privateApp": true, "organization": "old-owner"})
		require.NoError(t, err)
		created, err := CreateIntegration(browser, r.Registry, nil, baseURL, baseURL, orgID, "github", support.RandomName("github"), config, r.AuthService)
		require.NoError(t, err)
		id := uuid.MustParse(created.GetIntegration().GetMetadata().GetId())
		originalAction := created.GetIntegration().GetStatus().GetBrowserAction()
		require.NotEmpty(t, originalAction.GetFormFields()["state"])

		rename, err := UpdateIntegration(ctx, r.Registry, nil, baseURL, baseURL, orgID, id.String(), nil, support.RandomName("github"), false)
		require.NoError(t, err)
		assert.Nil(t, rename.GetIntegration().GetStatus().GetBrowserAction())
		assert.True(t, rename.GetIntegration().GetStatus().GetGithubAppSetupRestartNeeded())
		attempt, err := models.FindGitHubAppManifestAttempt(database.Conn(), id)
		require.NoError(t, err)
		assert.Equal(t, originalAction.GetFormFields()["state"], attempt.CreationState)

		updated, err := UpdateIntegration(ctx, r.Registry, nil, baseURL, baseURL, orgID, id.String(), map[string]any{"organization": "new-owner"}, "", false)
		require.NoError(t, err)
		assert.Nil(t, updated.GetIntegration().GetStatus().GetBrowserAction())
		assert.Equal(t, "new-owner", updated.GetIntegration().GetSpec().GetConfiguration().GetFields()["organization"].GetStringValue())
		stored, err := models.FindIntegration(r.Organization.ID, id)
		require.NoError(t, err)
		assert.Nil(t, stored.BrowserAction)
		_, err = models.FindGitHubAppManifestAttempt(database.Conn(), id)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	})

	t.Run("connected Jira keeps its OAuth app and allows secret rotation", func(t *testing.T) {
		r.Registry.Integrations["jira"] = &jiraWithTestHTTP{}
		orgID := r.Organization.ID.String()
		config, err := structpb.NewStruct(map[string]any{"clientId": "app-a", "clientSecret": "secret-a"})
		require.NoError(t, err)
		created, err := CreateIntegration(ctx, r.Registry, nil, baseURL, baseURL, orgID, "jira", support.RandomName("jira"), config)
		require.NoError(t, err)
		id := uuid.MustParse(created.GetIntegration().GetMetadata().GetId())
		load := func() *models.Integration {
			instance, err := models.FindIntegration(r.Organization.ID, id)
			require.NoError(t, err)
			return instance
		}
		db := database.DB(ctx)
		instance := load()
		integration := contexts.NewIntegrationContext(db, nil, instance, r.Encryptor, r.Registry, nil)
		webhookID := int64(123)
		integration.SetMetadata(jira.Metadata{
			CloudID: "site-a", WebhookID: &webhookID, IssueWebhookScopesRequested: true,
			AccessTokenExpiresAt: time.Now().Add(time.Hour).Format(time.RFC3339),
		})
		require.NoError(t, integration.SetSecret(jira.SecretOAuthAccessToken, []byte("access-token-a")))
		integration.RemoveBrowserAction()
		integration.Ready()
		require.NoError(t, db.Save(instance).Error)

		_, err = UpdateIntegration(ctx, r.Registry, nil, baseURL, baseURL, orgID, id.String(), map[string]any{
			"clientId": "app-b", "clientSecret": "secret-b",
		}, "", false)
		require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
		unchanged := load()
		assert.Equal(t, instance.Configuration.Data(), unchanged.Configuration.Data())
		assert.Equal(t, models.IntegrationStateReady, unchanged.State)

		updated, err := UpdateIntegration(ctx, r.Registry, nil, baseURL, baseURL, orgID, id.String(), map[string]any{
			"clientSecret": "rotated-secret-a",
		}, "", false)
		require.NoError(t, err)
		assert.Equal(t, models.IntegrationStateReady, updated.GetIntegration().GetStatus().GetState())
		rotated := contexts.NewIntegrationContext(db, nil, load(), r.Encryptor, r.Registry, nil)
		secret, err := rotated.GetConfig("clientSecret")
		require.NoError(t, err)
		assert.Equal(t, "rotated-secret-a", string(secret))
	})

	t.Run("update configuration with successful sync -> integration updated", func(t *testing.T) {
		//
		// Register a test integration that succeeds on Sync
		//
		r.Registry.Integrations["dummy"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
			OnSync: func(ctx core.SyncContext) error {
				ctx.Integration.Ready()
				return nil
			},
		})

		integrationName := support.RandomName("integration")
		appConfig, err := structpb.NewStruct(map[string]any{"key": "value1"})
		require.NoError(t, err)

		//
		// Create integration
		//
		createResponse, err := CreateIntegration(ctx, r.Registry, nil, baseURL, baseURL, r.Organization.ID.String(), "dummy", integrationName, appConfig)
		require.NoError(t, err)
		require.NotNil(t, createResponse)
		integrationID := createResponse.Integration.Metadata.Id

		//
		// Update the integration configuration
		//
		updateResponse, err := UpdateIntegration(ctx, r.Registry, nil, baseURL, baseURL, r.Organization.ID.String(), integrationID, map[string]any{"key": "value2", "new_key": "new_value"}, "", false)
		require.NoError(t, err)
		require.NotNil(t, updateResponse)
		require.NotNil(t, updateResponse.Integration)

		//
		// Verify integration was updated
		//
		integration, err := models.FindIntegrationByName(database.Conn(), r.Organization.ID, integrationName)
		require.NoError(t, err)
		assert.Equal(t, models.IntegrationStateReady, integration.State)
		assert.Empty(t, integration.StateDescription)

		//
		// Verify configuration was updated (merged with existing config)
		//
		config := integration.Configuration.Data()
		assert.Equal(t, "value2", config["key"])
		assert.Equal(t, "new_value", config["new_key"])

		//
		// Verify the response reflects updated integration
		//
		assert.Equal(t, models.IntegrationStateReady, updateResponse.Integration.Status.State)
		assert.Empty(t, updateResponse.Integration.Status.StateDescription)
	})

	t.Run("update configuration with sync failure -> integration in error state", func(t *testing.T) {
		//
		// Register a test integration that succeeds initially but fails on update
		//
		syncCount := 0
		r.Registry.Integrations["dummy"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
			OnSync: func(ctx core.SyncContext) error {
				syncCount++
				if syncCount == 1 {
					ctx.Integration.Ready()
					return nil
				}
				return errors.New("sync failed on update")
			},
		})

		integrationName := support.RandomName("integration")
		appConfig, err := structpb.NewStruct(map[string]any{"key": "value1"})
		require.NoError(t, err)

		//
		// Create integration
		//
		createResponse, err := CreateIntegration(ctx, r.Registry, nil, baseURL, baseURL, r.Organization.ID.String(), "dummy", integrationName, appConfig)
		require.NoError(t, err)
		integrationID := createResponse.Integration.Metadata.Id

		//
		// Update the integration configuration (this should fail)
		//
		updateResponse, err := UpdateIntegration(ctx, r.Registry, nil, baseURL, baseURL, r.Organization.ID.String(), integrationID, map[string]any{"key": "value2"}, "", false)
		require.NoError(t, err)
		require.NotNil(t, updateResponse)

		//
		// Verify integration is in error state
		//
		integration, err := models.FindIntegrationByName(database.Conn(), r.Organization.ID, integrationName)
		require.NoError(t, err)
		assert.Equal(t, models.IntegrationStateError, integration.State)
		assert.Contains(t, integration.StateDescription, "sync failed on update")

		//
		// Verify the response reflects error state
		//
		assert.Equal(t, models.IntegrationStateError, updateResponse.Integration.Status.State)
		assert.Contains(t, updateResponse.Integration.Status.StateDescription, "sync failed on update")
	})

	t.Run("provider can report an error alongside a new setup action", func(t *testing.T) {
		const reason = "Add the webhook URL to finish setup."
		r.Registry.Integrations["dummy"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
			OnSync: func(ctx core.SyncContext) error {
				ctx.Integration.NewBrowserAction(core.BrowserAction{URL: "https://provider.example/setup", OpenInNewTab: true})
				if ctx.Configuration.(map[string]any)["retry"] != true {
					ctx.Integration.Error(reason)
				}
				return nil
			},
		})

		orgID := r.Organization.ID.String()
		created, err := CreateIntegration(ctx, r.Registry, nil, baseURL, baseURL, orgID, "dummy", support.RandomName("integration"), nil)
		require.NoError(t, err)
		id := created.GetIntegration().GetMetadata().GetId()
		updated, err := UpdateIntegration(ctx, r.Registry, nil, baseURL, baseURL, orgID, id, nil, "", false)
		require.NoError(t, err)
		status := updated.GetIntegration().GetStatus()
		assert.Equal(t, models.IntegrationStateError, status.GetState())
		assert.Equal(t, reason, status.GetStateDescription())
		assert.True(t, status.GetBrowserAction().GetOpenInNewTab())

		updated, err = UpdateIntegration(ctx, r.Registry, nil, baseURL, baseURL, orgID, id, map[string]any{"retry": true}, "", false)
		require.NoError(t, err)
		assert.Equal(t, models.IntegrationStatePending, updated.GetIntegration().GetStatus().GetState())
	})

	t.Run("invalid integration ID -> error", func(t *testing.T) {
		//
		// Try to update with an invalid integration ID
		//
		_, err := UpdateIntegration(ctx, r.Registry, nil, baseURL, baseURL, r.Organization.ID.String(), "invalid-uuid", map[string]any{"key": "value"}, "", false)
		require.Error(t, err)
		code, msg, ok := grpcerrors.HandlerStatus(err)
		assert.True(t, ok)
		assert.Equal(t, codes.InvalidArgument, code)
		assert.Contains(t, msg, "invalid integration ID")
	})

	t.Run("non-existent integration -> error", func(t *testing.T) {
		//
		// Try to update a non-existent integration
		//
		_, err := UpdateIntegration(ctx, r.Registry, nil, baseURL, baseURL, r.Organization.ID.String(), uuid.NewString(), map[string]any{"key": "value"}, "", false)
		require.Error(t, err)
		code, msg, ok := grpcerrors.HandlerStatus(err)
		assert.True(t, ok)
		assert.Equal(t, codes.NotFound, code)
		assert.Contains(t, msg, "integration not found")
	})

	t.Run("update preserves existing configuration keys -> success", func(t *testing.T) {
		//
		// Register a test integration that succeeds on Sync
		//
		r.Registry.Integrations["dummy"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
			OnSync: func(ctx core.SyncContext) error {
				ctx.Integration.Ready()
				return nil
			},
		})

		integrationName := support.RandomName("integration")
		appConfig, err := structpb.NewStruct(map[string]any{"key1": "value1", "key2": "value2", "key3": "value3"})
		require.NoError(t, err)

		//
		// Create integration with multiple config keys
		//
		createResponse, err := CreateIntegration(ctx, r.Registry, nil, baseURL, baseURL, r.Organization.ID.String(), "dummy", integrationName, appConfig)
		require.NoError(t, err)
		integrationID := createResponse.Integration.Metadata.Id

		//
		// Update only one key
		//
		_, err = UpdateIntegration(ctx, r.Registry, nil, baseURL, baseURL, r.Organization.ID.String(), integrationID, map[string]any{"key2": "updated_value2"}, "", false)
		require.NoError(t, err)

		//
		// Verify all keys are preserved, and only the updated key changed
		//
		integration, err := models.FindIntegrationByName(database.Conn(), r.Organization.ID, integrationName)
		require.NoError(t, err)
		config := integration.Configuration.Data()
		assert.Equal(t, "value1", config["key1"], "key1 should be preserved")
		assert.Equal(t, "updated_value2", config["key2"], "key2 should be updated")
		assert.Equal(t, "value3", config["key3"], "key3 should be preserved")
	})

	t.Run("update integration name -> integration updated", func(t *testing.T) {
		r.Registry.Integrations["dummy"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
			OnSync: func(ctx core.SyncContext) error {
				ctx.Integration.Ready()
				return nil
			},
		})

		integrationName := support.RandomName("integration")
		appConfig, err := structpb.NewStruct(map[string]any{"key": "value1"})
		require.NoError(t, err)

		createResponse, err := CreateIntegration(ctx, r.Registry, nil, baseURL, baseURL, r.Organization.ID.String(), "dummy", integrationName, appConfig)
		require.NoError(t, err)
		integrationID := createResponse.Integration.Metadata.Id

		updatedName := support.RandomName("integration")
		updateResponse, err := UpdateIntegration(ctx, r.Registry, nil, baseURL, baseURL, r.Organization.ID.String(), integrationID, nil, updatedName, false)
		require.NoError(t, err)
		require.NotNil(t, updateResponse)
		require.NotNil(t, updateResponse.Integration)

		_, err = models.FindIntegrationByName(database.Conn(), r.Organization.ID, integrationName)
		require.Error(t, err)

		integration, err := models.FindIntegrationByName(database.Conn(), r.Organization.ID, updatedName)
		require.NoError(t, err)
		assert.Equal(t, updatedName, integration.InstallationName)
		assert.Equal(t, updatedName, updateResponse.Integration.Metadata.Name)
	})

	t.Run("update integration name to existing name -> already exists", func(t *testing.T) {
		r.Registry.Integrations["dummy"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
			OnSync: func(ctx core.SyncContext) error {
				ctx.Integration.Ready()
				return nil
			},
		})

		firstName := support.RandomName("integration")
		secondName := support.RandomName("integration")
		appConfig, err := structpb.NewStruct(map[string]any{"key": "value1"})
		require.NoError(t, err)

		_, err = CreateIntegration(ctx, r.Registry, nil, baseURL, baseURL, r.Organization.ID.String(), "dummy", firstName, appConfig)
		require.NoError(t, err)

		secondIntegration, err := CreateIntegration(ctx, r.Registry, nil, baseURL, baseURL, r.Organization.ID.String(), "dummy", secondName, appConfig)
		require.NoError(t, err)

		_, err = UpdateIntegration(ctx, r.Registry, nil, baseURL, baseURL, r.Organization.ID.String(), secondIntegration.Integration.Metadata.Id, nil, firstName, false)
		require.Error(t, err)

		code, msg, ok := grpcerrors.HandlerStatus(err)
		require.True(t, ok)
		assert.Equal(t, codes.AlreadyExists, code)
		assert.Contains(t, msg, "already exists")
	})

	t.Run("empty sensitive togglable value removes the stored secret", func(t *testing.T) {
		r.Registry.Integrations["dummy"] = &secretFieldIntegration{
			DummyIntegration: impl.NewDummyIntegration(impl.DummyIntegrationOptions{
				OnSync: func(ctx core.SyncContext) error {
					ctx.Integration.Ready()
					return nil
				},
			}),
		}

		integrationName := support.RandomName("integration")
		appConfig, err := structpb.NewStruct(map[string]any{"adminKey": "admin-secret"})
		require.NoError(t, err)

		createResponse, err := CreateIntegration(ctx, r.Registry, nil, baseURL, baseURL, r.Organization.ID.String(), "dummy", integrationName, appConfig)
		require.NoError(t, err)
		require.Equal(t, "<redacted>", createResponse.Integration.Spec.Configuration.AsMap()["adminKey"])

		updateResponse, err := UpdateIntegration(
			ctx,
			r.Registry,
			nil,
			baseURL,
			baseURL,
			r.Organization.ID.String(),
			createResponse.Integration.Metadata.Id,
			map[string]any{"adminKey": ""},
			"",
			false,
		)
		require.NoError(t, err)

		integration, err := models.FindIntegrationByName(database.Conn(), r.Organization.ID, integrationName)
		require.NoError(t, err)
		_, exists := integration.Configuration.Data()["adminKey"]
		assert.False(t, exists, "stored configuration must not keep the cleared secret")

		_, exists = updateResponse.Integration.Spec.Configuration.AsMap()["adminKey"]
		assert.False(t, exists, "serialized configuration must not return a redacted cleared secret")
	})
}

func limitIntegrationTestPool(t *testing.T) {
	t.Helper()
	pool, err := database.Conn().DB()
	require.NoError(t, err)
	maxConnections := pool.Stats().MaxOpenConnections
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.SetMaxOpenConns(maxConnections) })
}

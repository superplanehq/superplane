package models_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func Test__WebhookProvisioning__PreservesUnsupportedWebhooks(t *testing.T) {
	for _, state := range []string{models.WebhookStatePending, models.WebhookStateProvisioning} {
		t.Run(state, func(t *testing.T) {
			r := support.Setup(t)
			defer r.Close()

			var eligibleIDs []uuid.UUID
			var internalID uuid.UUID
			var unsupported models.Webhook
			for _, provider := range []string{"dummy", "productive", ""} {
				var integrationID *uuid.UUID
				if provider != "" {
					integration, err := models.CreateIntegration(uuid.New(), r.Organization.ID, provider, uuid.NewString(), nil)
					require.NoError(t, err)
					integrationID = &integration.ID
				}
				updatedAt := time.Now().Add(-time.Hour)
				webhook := models.Webhook{
					ID: uuid.New(), State: state, Secret: []byte("secret"),
					AppInstallationID: integrationID, RetryCount: 2, MaxRetries: 3,
					UpdatedAt:     &updatedAt,
					Configuration: datatypes.NewJSONType[any](map[string]any{"project": "stored"}),
					Metadata:      datatypes.NewJSONType[any](map[string]any{"webhookId": "remote-id"}),
				}
				require.NoError(t, database.Conn().Create(&webhook).Error)
				if provider == "productive" {
					require.NoError(t, database.Conn().First(&unsupported, webhook.ID).Error)
					continue
				}
				eligibleIDs = append(eligibleIDs, webhook.ID)
				if provider == "" {
					internalID = webhook.ID
				}
			}

			if state == models.WebhookStateProvisioning {
				count, err := models.ResetStuckProvisioningWebhooks(database.Conn(), []string{"dummy"})
				require.NoError(t, err)
				assert.EqualValues(t, 2, count)
			}
			listed, err := models.ListPendingWebhooks(database.Conn(), []string{"dummy"})
			require.NoError(t, err)
			var listedIDs []uuid.UUID
			for _, webhook := range listed {
				listedIDs = append(listedIDs, webhook.ID)
			}
			assert.ElementsMatch(t, eligibleIDs, listedIDs)
			listed, err = models.ListPendingWebhooks(database.Conn(), nil)
			require.NoError(t, err)
			require.Len(t, listed, 1)
			assert.Equal(t, internalID, listed[0].ID)
			if state == models.WebhookStatePending {
				_, err := models.LockWebhook(database.Conn(), unsupported.ID, []string{"dummy"})
				assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
			}
			var stored models.Webhook
			require.NoError(t, database.Conn().First(&stored, unsupported.ID).Error)
			assert.Equal(t, unsupported, stored)
		})
	}
}

func TestConfigurationSyncWebhookRecoveryProtectsActiveProvisioning(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	integration, err := models.CreateIntegration(uuid.New(), r.Organization.ID, "github", "sync", nil)
	require.NoError(t, err)
	for _, retired := range []bool{false, true} {
		for _, stale := range []bool{false, true} {
			updatedAt := time.Now()
			if stale {
				updatedAt = updatedAt.Add(-3 * time.Minute)
			}
			hook := models.Webhook{
				ID: uuid.New(), State: models.WebhookStateProvisioning, Secret: []byte("encrypted"),
				OrganizationID: &r.Organization.ID, AppInstallationID: &integration.ID, UpdatedAt: &updatedAt,
				Configuration: datatypes.NewJSONType[any](models.FactoryConfigurationSyncWebhookConfiguration{Type: models.WebhookTypeFactoryConfigurationSync, InstallationID: 101, RepositoryID: 201}),
			}
			require.NoError(t, hook.Create(db))
			if retired {
				require.NoError(t, db.Delete(&hook).Error)
				_, err := models.LockDeletedWebhook(db, hook.ID)
				if stale {
					require.NoError(t, err, "a stale claim must allow cleanup after a crash")
				} else {
					require.ErrorIs(t, err, gorm.ErrRecordNotFound, "cleanup must wait for the active external call")
				}
			}
			_, err := models.ResetStuckProvisioningWebhooks(db, []string{"github"})
			require.NoError(t, err)
			var stored models.Webhook
			require.NoError(t, db.Unscoped().First(&stored, hook.ID).Error)
			expected := models.WebhookStateProvisioning
			if stale {
				expected = models.WebhookStatePending
			}
			require.Equal(t, expected, stored.State)
		}
	}
}

func Test__SoftDeleteWebhookIfUnreferenced(t *testing.T) {
	t.Run("soft-deletes when no active nodes remain", func(t *testing.T) {
		r := support.Setup(t)
		webhookID := createWebhook(t)
		canvas, node := createCanvasNodeWithWebhook(t, r, webhookID)

		require.NoError(t, database.Conn().Delete(&node).Error)
		require.NoError(t, models.SoftDeleteWebhookIfUnreferenced(database.Conn(), webhookID))

		_, err := models.FindWebhook(webhookID)
		require.Error(t, err)

		var stored models.Webhook
		require.NoError(t, database.Conn().Unscoped().First(&stored, webhookID).Error)
		assert.True(t, stored.DeletedAt.Valid)
		assert.Equal(t, canvas.ID, node.WorkflowID)
	})

	t.Run("keeps the webhook while an active node still references it", func(t *testing.T) {
		r := support.Setup(t)
		webhookID := createWebhook(t)
		_, _ = createCanvasNodeWithWebhook(t, r, webhookID)

		require.NoError(t, models.SoftDeleteWebhookIfUnreferenced(database.Conn(), webhookID))

		_, err := models.FindWebhook(webhookID)
		require.NoError(t, err)
	})

	t.Run("is a no-op when the webhook is already deleted", func(t *testing.T) {
		r := support.Setup(t)
		_ = r
		webhookID := createWebhook(t)
		require.NoError(t, database.Conn().Delete(&models.Webhook{ID: webhookID}).Error)

		require.NoError(t, models.SoftDeleteWebhookIfUnreferenced(database.Conn(), webhookID))
	})

	t.Run("ignores nodes on a soft-deleted canvas", func(t *testing.T) {
		r := support.Setup(t)
		webhookID := createWebhook(t)
		canvas, _ := createCanvasNodeWithWebhook(t, r, webhookID)
		require.NoError(t, canvas.SoftDelete())

		require.NoError(t, models.SoftDeleteWebhookIfUnreferenced(database.Conn(), webhookID))

		var stored models.Webhook
		require.NoError(t, database.Conn().Unscoped().First(&stored, webhookID).Error)
		assert.True(t, stored.DeletedAt.Valid)
	})
}

func Test__WebhookFail__SetsErrorWhenMetadataIsEmpty(t *testing.T) {
	support.Setup(t)

	webhookID := createWebhook(t)
	webhook, err := models.FindWebhook(webhookID)
	require.NoError(t, err)

	require.NoError(t, webhook.Fail(database.Conn(), "boom"))

	assert.Equal(t, map[string]any{"setupError": "boom"}, webhookMetadata(t, webhookID))
}

func Test__WebhookFail__PreservesExistingMetadata(t *testing.T) {
	support.Setup(t)

	webhookID := createWebhook(t)
	setWebhookMetadata(t, webhookID, map[string]any{"webhookId": "wh-123"})
	webhook, err := models.FindWebhook(webhookID)
	require.NoError(t, err)

	require.NoError(t, webhook.Fail(database.Conn(), "boom"))

	metadata := webhookMetadata(t, webhookID)
	assert.Equal(t, "wh-123", metadata["webhookId"])
	assert.Equal(t, "boom", metadata["setupError"])
}

func Test__WebhookFail__ReplacesPreviousSetupError(t *testing.T) {
	support.Setup(t)

	webhookID := createWebhook(t)
	setWebhookMetadata(t, webhookID, map[string]any{"webhookId": "wh-123", "setupError": "old"})
	webhook, err := models.FindWebhook(webhookID)
	require.NoError(t, err)

	require.NoError(t, webhook.Fail(database.Conn(), "new"))

	metadata := webhookMetadata(t, webhookID)
	assert.Equal(t, "wh-123", metadata["webhookId"])
	assert.Equal(t, "new", metadata["setupError"])
}

func Test__WebhookFail__EmptyReasonLeavesMetadataUnchanged(t *testing.T) {
	support.Setup(t)

	webhookID := createWebhook(t)
	setWebhookMetadata(t, webhookID, map[string]any{"webhookId": "wh-123"})
	webhook, err := models.FindWebhook(webhookID)
	require.NoError(t, err)

	require.NoError(t, webhook.Fail(database.Conn(), ""))

	assert.Equal(t, map[string]any{"webhookId": "wh-123"}, webhookMetadata(t, webhookID))
}

func setWebhookMetadata(t *testing.T, webhookID uuid.UUID, metadata map[string]any) {
	t.Helper()
	require.NoError(t, database.Conn().Model(&models.Webhook{ID: webhookID}).
		Update("metadata", datatypes.NewJSONType[any](metadata)).Error)
}

func webhookMetadata(t *testing.T, webhookID uuid.UUID) map[string]any {
	t.Helper()

	reloaded, err := models.FindWebhook(webhookID)
	require.NoError(t, err)
	assert.Equal(t, models.WebhookStateFailed, reloaded.State)
	metadata, ok := reloaded.Metadata.Data().(map[string]any)
	require.True(t, ok)
	return metadata
}

func createWebhook(t *testing.T) uuid.UUID {
	t.Helper()
	webhookID := uuid.New()
	require.NoError(t, database.Conn().Create(&models.Webhook{
		ID:     webhookID,
		State:  models.WebhookStatePending,
		Secret: []byte("secret"),
	}).Error)
	return webhookID
}

func createCanvasNodeWithWebhook(t *testing.T, r *support.ResourceRegistry, webhookID uuid.UUID) (*models.Canvas, models.CanvasNode) {
	t.Helper()
	canvas, nodes := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{
			{
				NodeID: "node-1",
				Type:   models.NodeTypeComponent,
				Ref: datatypes.NewJSONType(models.NodeRef{
					Component: &models.ComponentRef{Name: "noop"},
				}),
			},
		},
		[]models.Edge{},
	)
	require.Len(t, nodes, 1)
	require.NoError(t, database.Conn().Model(&nodes[0]).Update("webhook_id", webhookID).Error)
	nodes[0].WebhookID = &webhookID
	return canvas, nodes[0]
}

func Test__ListBitbucketForgeWebhooks(t *testing.T) {
	r := support.Setup(t)
	installationID := uuid.NewString()
	integration, err := models.CreateIntegration(uuid.New(), r.Organization.ID, "bitbucket", uuid.NewString(), nil)
	require.NoError(t, err)
	require.NoError(t, database.Conn().Model(integration).Updates(map[string]any{
		"state":    models.IntegrationStateReady,
		"metadata": datatypes.NewJSONType(map[string]any{"authType": "forgeApp", "forgeInstallationId": installationID}),
	}).Error)
	webhookID := uuid.New()
	require.NoError(t, database.Conn().Create(&models.Webhook{
		ID: webhookID, State: models.WebhookStateReady, Secret: []byte("secret"), AppInstallationID: &integration.ID,
		Configuration: datatypes.NewJSONType[any](map[string]any{"repositorySlug": "api"}),
		Metadata: datatypes.NewJSONType[any](map[string]any{
			"repositoryUUID": "{repo-api}", "repositoryFullName": "acme/api",
			"hooks": []map[string]any{
				{"repository": "acme/api", "repositoryUUID": "{repo-api}", "repositoryFullName": "acme/api"},
				{"repository": "acme/web", "repositoryUUID": "{repo-web}", "repositoryFullName": "acme/web"},
			},
		}),
	}).Error)

	for _, repositoryUUID := range []string{"repo-api", "repo-web"} {
		webhooks, err := models.ListBitbucketForgeWebhooks(database.Conn(), installationID, repositoryUUID)
		require.NoError(t, err)
		require.Len(t, webhooks, 1, repositoryUUID)
		assert.Equal(t, webhookID, webhooks[0].ID)
	}

	webhooks, err := models.ListBitbucketForgeWebhooks(database.Conn(), installationID, "repo-other")
	require.NoError(t, err)
	assert.Empty(t, webhooks)
}

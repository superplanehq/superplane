package factories

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/bitbucketapp"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/bitbucket"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func configureBitbucketSource(t *testing.T, f configurationFixture, expiredFirst ...bool) (*models.FactoryConfigurationSource, *atomic.Bool, *atomic.Bool) {
	t.Helper()
	t.Setenv(config.EnvBitbucketForgeAppID, "ari:cloud:ecosystem::app/source-test")
	t.Setenv(config.EnvBitbucketForgeInstallURL, "https://bitbucket.example/install")
	db := database.DB(t.Context())
	installation, repository := uuid.NewString(), uuid.NewString()
	workspaceID := uuid.NewString()
	now := time.Now()
	require.NoError(t, models.SaveAccountLinkedAccount(db, models.NewAccountLinkedAccount(f.r.Account.ID, models.ProviderBitbucket, uuid.NewString(), "writer", "Writer", "")))
	expiredInstallation := uuid.NewString()
	createExpired := func() {
		require.NoError(t, db.Create(&models.BitbucketForgeInstallation{InstallationID: expiredInstallation, WorkspaceSlug: "unrelated", SystemToken: []byte("expired"), TokenExpiresAt: now.Add(-time.Hour), LastDeliveryAt: now, InstalledAt: now}).Error)
	}
	if len(expiredFirst) > 0 && expiredFirst[0] {
		createExpired()
	}
	require.NoError(t, db.Create(&models.BitbucketForgeInstallation{InstallationID: installation, WorkspaceSlug: "config_team", WorkspaceUUID: workspaceID, SystemToken: []byte("encrypted"), TokenExpiresAt: now.Add(time.Hour), LastDeliveryAt: now, InstalledAt: now}).Error)
	if len(expiredFirst) > 0 && !expiredFirst[0] {
		createExpired()
	}
	if len(expiredFirst) > 0 {
		installations, err := models.ListActiveBitbucketForgeInstallations(db)
		require.NoError(t, err)
		require.Len(t, installations, 2)
		first := installation
		if expiredFirst[0] {
			first = expiredInstallation
		}
		require.Equal(t, first, installations[0].InstallationID)
	}
	bitbucketapp.SetSystemTokenSource(func(id string) (string, time.Time, error) {
		if id == expiredInstallation {
			return "", time.Time{}, bitbucketapp.ErrReconnect
		}
		require.Equal(t, installation, id)
		return "source-token", now.Add(time.Hour), nil
	})
	t.Cleanup(func() { bitbucketapp.SetSystemTokenSource(nil) })
	granted := &atomic.Bool{}
	granted.Store(true)
	unavailable := &atomic.Bool{}
	checkLocks := &atomic.Bool{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if checkLocks.Load() && !unavailable.Load() && r.URL.Path == "/repositories/config_team" {
			err := db.Transaction(func(tx *gorm.DB) error {
				return tx.Exec("SELECT id FROM factories WHERE id = ? FOR UPDATE NOWAIT", f.factory.ID).Error
			})
			if !assert.NoError(t, err, "provider calls must not hold the factory lock") {
				http.Error(w, "factory locked", http.StatusInternalServerError)
				return
			}
		}
		switch r.URL.Path {
		case "/workspaces/config_team/permissions/repositories", "/workspaces/{" + workspaceID + "}/permissions/repositories":
			if granted.Load() {
				_, _ = w.Write([]byte(`{"values":[{"permission":"write","repository":{"uuid":"{` + repository + `}","full_name":"config_team/manifests"}}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"values":[]}`))
		case "/workspaces/config_team/permissions", "/workspaces/{" + workspaceID + "}/permissions":
			_, _ = w.Write([]byte(`{"values":[]}`))
		case "/repositories/config_team/manifests":
			_, _ = w.Write([]byte(`{"uuid":"{` + repository + `}","full_name":"config_team/manifests","mainbranch":{"name":"trunk"}}`))
		case "/repositories/config_team":
			if unavailable.Load() {
				http.Error(w, "temporary failure", http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte(`{"values":[{"uuid":"{` + repository + `}","full_name":"config_team/manifests","mainbranch":{"name":"trunk"}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(bitbucket.UseDirectory(bitbucket.Directory{BaseURL: server.URL, HTTP: server.Client()}))
	response, err := ConfigureFactoryConfigurationSource(f.ctx, testIntakeDependencies(f.r), f.r.Organization.ID.String(), &pb.ConfigureFactoryConfigurationSourceRequest{FactoryId: f.factory.ID.String(), Provider: models.ProviderBitbucket, Repository: "config_team/manifests", Branch: "release/config", ManifestPath: ".superplane/team.yml"})
	require.NoError(t, err)
	require.Equal(t, models.ProviderBitbucket, response.Source.Source.Provider)
	require.Equal(t, repository, response.Source.Source.RepositoryExternalId)
	require.Equal(t, installation, response.Source.Source.InstallationExternalId)
	require.Equal(t, ".superplane/team.yml", response.Source.Source.ManifestPath)
	require.Equal(t, models.WebhookStatePending, response.Source.WebhookStatus)
	source, err := models.FindFactoryConfigurationSource(db, f.r.Organization.ID, f.factory.ID)
	require.NoError(t, err)
	require.NotEqual(t, f.factory.OnboardingConfigValue().VCSIntegrationID, source.IntegrationID.String(), "the source uses its own connection")
	checkLocks.Store(true)
	return source, granted, unavailable
}

func TestBitbucketConfigurationSourceRechecksAuthorityAndFencesOldClaims(t *testing.T) {
	for _, change := range []string{"none", "workspace known only by UUID", "revoke write access", "repository listing failure", "unlink account", "other organization", "uninstall", "replace connection", "disable", "replace source"} {
		t.Run(change, func(t *testing.T) {
			f := newConfigurationFixture(t)
			source, granted, unavailable := configureBitbucketSource(t, f)
			db := database.DB(t.Context())
			deps := testIntakeDependencies(f.r)
			bundle := f.export(t)
			plan := f.plan(t, bundle)
			claim, err := models.ClaimFactoryConfigurationSync(db, time.Now(), time.Minute)
			require.NoError(t, err)
			require.NotNil(t, claim)
			switch change {
			case "workspace known only by UUID":
				require.NoError(t, db.Model(&models.BitbucketForgeInstallation{}).Where("installation_id = ?", source.InstallationExternalID).Update("workspace_slug", "").Error)
			case "revoke write access":
				granted.Store(false)
			case "repository listing failure":
				unavailable.Store(true)
			case "unlink account":
				require.NoError(t, db.Where("account_id = ? AND provider = ?", f.r.Account.ID, models.ProviderBitbucket).Delete(&models.AccountLinkedAccount{}).Error)
			case "other organization":
				other := support.CreateOrganization(t, f.r, f.r.User)
				require.NoError(t, db.Model(&models.Integration{}).Where("id = ?", source.IntegrationID).Update("organization_id", other.ID).Error)
			case "uninstall":
				_, err = models.SaveBitbucketForgeDelivery(db, models.BitbucketForgeDelivery{InstallationID: source.InstallationExternalID, DeliveredAt: time.Now(), Uninstall: true})
				require.NoError(t, err)
			case "replace connection":
				require.NoError(t, db.Model(&models.Integration{}).Where("id = ?", source.IntegrationID).Update("metadata", datatypes.NewJSONType(map[string]any{"authType": "forgeApp", "forgeInstallationId": uuid.NewString()})).Error)
			case "disable":
				_, err = DisableFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), &pb.DisableFactoryConfigurationSourceRequest{FactoryId: f.factory.ID.String()})
				require.NoError(t, err)
			case "replace source":
				_, err = ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), &pb.ConfigureFactoryConfigurationSourceRequest{FactoryId: f.factory.ID.String(), Provider: models.ProviderBitbucket, Repository: source.Repository, Branch: "main"})
				require.NoError(t, err)
			}
			_, err = ApplyFactoryConfigurationSync(f.ctx, deps, claim, bundle, plan.BaseStateToken, "checked-commit")
			if change == "none" || change == "workspace known only by UUID" {
				require.NoError(t, err)
				current, err := models.FindFactoryConfigurationSource(db, f.r.Organization.ID, f.factory.ID)
				require.NoError(t, err)
				require.Equal(t, &claim.Attempt.ID, current.LastSuccessfulAttemptID)
				described, err := DescribeFactoryConfigurationSource(f.ctx, f.r.Organization.ID.String(), &pb.DescribeFactoryConfigurationSourceRequest{FactoryId: f.factory.ID.String()})
				require.NoError(t, err)
				require.Equal(t, models.ProviderBitbucket, described.Source.SuccessfulSource.Provider)
				return
			}
			require.Error(t, err)
			if change == "repository listing failure" {
				require.NotErrorIs(t, err, models.ErrFactoryConfigurationSourceUnavailable)
				var api *bitbucket.APIError
				require.ErrorAs(t, err, &api)
				require.Equal(t, http.StatusServiceUnavailable, api.StatusCode)
			} else if change == "disable" || change == "replace source" {
				require.ErrorIs(t, err, models.ErrFactoryConfigurationClaimExpired)
			} else {
				require.ErrorIs(t, err, models.ErrFactoryConfigurationSourceUnavailable)
			}
			current, err := models.FindFactoryConfigurationSource(db, f.r.Organization.ID, f.factory.ID)
			require.NoError(t, err)
			require.Nil(t, current.LastSuccessfulAttemptID)
		})
	}
}

func TestBitbucketConfigurationSourceRejectsAnUnauthorizedRepository(t *testing.T) {
	f := newConfigurationFixture(t)
	source, _, _ := configureBitbucketSource(t, f)
	_, err := ConfigureFactoryConfigurationSource(f.ctx, testIntakeDependencies(f.r), f.r.Organization.ID.String(), &pb.ConfigureFactoryConfigurationSourceRequest{FactoryId: f.factory.ID.String(), Provider: models.ProviderBitbucket, Repository: "other/private", Branch: "main"})
	require.Error(t, err)
	current, err := models.FindFactoryConfigurationSource(database.DB(t.Context()), f.r.Organization.ID, f.factory.ID)
	require.NoError(t, err)
	require.Equal(t, source, current)
}

func TestBitbucketConfigurationSourceIgnoresUnrelatedExpiredInstallations(t *testing.T) {
	for _, expiredFirst := range []bool{true, false} {
		name := "healthy installation first"
		if expiredFirst {
			name = "expired installation first"
		}
		t.Run(name, func(t *testing.T) {
			f := newConfigurationFixture(t)
			source, granted, _ := configureBitbucketSource(t, f, expiredFirst)
			// A missing match in an incomplete listing must remain a provider error.
			granted.Store(false)
			_, err := ConfigureFactoryConfigurationSource(f.ctx, testIntakeDependencies(f.r), f.r.Organization.ID.String(), &pb.ConfigureFactoryConfigurationSourceRequest{FactoryId: f.factory.ID.String(), Provider: models.ProviderBitbucket, Repository: source.Repository, Branch: "main"})
			require.ErrorIs(t, err, bitbucketapp.ErrReconnect)
			current, err := models.FindFactoryConfigurationSource(database.DB(t.Context()), f.r.Organization.ID, f.factory.ID)
			require.NoError(t, err)
			require.Equal(t, source, current)
		})
	}
}

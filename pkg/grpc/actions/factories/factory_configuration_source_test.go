package factories

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func configurationSourceRequest(t *testing.T, f configurationFixture) *pb.ConfigureFactoryConfigurationSourceRequest {
	t.Helper()
	saveInstallationGitHubApp(t)
	db := database.DB(t.Context())
	previous := http.DefaultTransport
	http.DefaultTransport = &configurationSourceGitHubTransport{writeAccess: true}
	t.Cleanup(func() { http.DefaultTransport = previous })
	require.NoError(t, models.SaveAccountLinkedAccount(db, models.NewAccountLinkedAccount(f.r.Account.ID, models.ProviderGitHub, "42", "writer", "Writer", "")))
	require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{Provider: models.ProviderGitHub, InstallationID: 303, AccountLogin: "config"}))
	require.NoError(t, models.ReplaceVCSProviderRepositories(db, models.ProviderGitHub, 303, []models.VCSProviderRepository{{RepositoryID: 404, FullName: "config/workspaces", DefaultBranch: "main"}}))
	require.NoError(t, models.ReplaceVCSProviderRepositoryCollaborators(db, models.ProviderGitHub, 404, []models.VCSProviderRepositoryCollaborator{{ProviderUserID: 42, ProviderLogin: "writer"}}))
	return &pb.ConfigureFactoryConfigurationSourceRequest{FactoryId: f.factory.ID.String(), RepositoryId: 404, Branch: "main"}
}

func TestFactoryConfigurationSourceControls(t *testing.T) {
	f := newConfigurationFixture(t)
	req := configurationSourceRequest(t, f)
	db := database.DB(t.Context())
	deps := testIntakeDependencies(f.r)
	before := configurationRevisionCount(t, f.canvas)
	taskConnection := f.factory.OnboardingConfigValue().VCSIntegrationID
	enabled, err := ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), req)
	require.NoError(t, err)
	require.True(t, enabled.Source.Enabled)
	require.Equal(t, "pending", enabled.Source.Status)
	require.Equal(t, models.WebhookStatePending, enabled.Source.WebhookStatus)
	require.Equal(t, f.line.ID.String(), enabled.Source.Source.LineId)
	require.Equal(t, ".superplane/main.yml", enabled.Source.Source.ManifestPath)
	require.NotEqual(t, taskConnection, enabled.Source.Source.IntegrationId)
	require.Equal(t, before, configurationRevisionCount(t, f.canvas))

	described, err := DescribeFactory(f.ctx, deps, f.r.Organization.ID.String(), f.factory.ID.String())
	require.NoError(t, err)
	require.True(t, described.Factory.ConfigurationSource.Enabled)
	require.Equal(t, models.WebhookStatePending, described.Factory.ConfigurationSource.WebhookStatus)
	listed, err := ListFactories(f.ctx, f.r.Organization.ID.String())
	require.NoError(t, err)
	require.True(t, listed.Factories[0].ConfigurationSource.Enabled)
	require.Equal(t, models.WebhookStatePending, listed.Factories[0].ConfigurationSource.WebhookStatus)

	// Broken GitHub access must not prevent an editor from retrying or disabling.
	require.NoError(t, models.DeleteVCSProviderInstallation(db, models.ProviderGitHub, 303))
	require.NoError(t, models.DisableExperimentalFeature(f.r.Organization.ID, features.FeatureFactoryAsCode))
	inspected, err := DescribeFactoryConfigurationSource(f.ctx, f.r.Organization.ID.String(), &pb.DescribeFactoryConfigurationSourceRequest{FactoryId: req.FactoryId})
	require.NoError(t, err)
	require.True(t, inspected.Source.Enabled)
	_, err = ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), req)
	require.Error(t, err, "source changes remain gated")
	retried, err := SyncFactoryConfigurationNow(f.ctx, deps, f.r.Organization.ID.String(), &pb.SyncFactoryConfigurationNowRequest{FactoryId: req.FactoryId})
	require.NoError(t, err)
	require.Equal(t, "pending", retried.Source.Status)
	disabled, err := DisableFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), &pb.DisableFactoryConfigurationSourceRequest{FactoryId: req.FactoryId})
	require.NoError(t, err)
	require.False(t, disabled.Source.Enabled)
	require.Equal(t, "disabled", disabled.Source.Status)
	require.Equal(t, "disabled", disabled.Source.WebhookStatus)
	require.Greater(t, disabled.Source.Generation, enabled.Source.Generation)
	require.Equal(t, before, configurationRevisionCount(t, f.canvas))
}

func TestFactoryConfigurationSyncNowCreatesAndRetriesOneWebhook(t *testing.T) {
	f := newConfigurationFixture(t)
	req := configurationSourceRequest(t, f)
	db := database.DB(t.Context())
	deps := testIntakeDependencies(f.r)
	_, err := ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), req)
	require.NoError(t, err)
	source, err := models.FindFactoryConfigurationSource(db, f.r.Organization.ID, f.factory.ID)
	require.NoError(t, err)
	hook, err := models.FindFactoryConfigurationSyncWebhook(db, source)
	require.NoError(t, err)
	// This pending hook has not contacted GitHub. Removing it models an existing source.
	require.NoError(t, hook.HardDelete(db))
	missing, err := DescribeFactoryConfigurationSource(f.ctx, f.r.Organization.ID.String(), &pb.DescribeFactoryConfigurationSourceRequest{FactoryId: req.FactoryId})
	require.NoError(t, err)
	require.Equal(t, "missing", missing.Source.WebhookStatus)
	for range 2 {
		response, err := SyncFactoryConfigurationNow(f.ctx, deps, f.r.Organization.ID.String(), &pb.SyncFactoryConfigurationNowRequest{FactoryId: req.FactoryId})
		require.NoError(t, err)
		require.Equal(t, models.WebhookStatePending, response.Source.WebhookStatus)
	}
	hook, err = models.FindFactoryConfigurationSyncWebhook(db, source)
	require.NoError(t, err)
	require.NoError(t, hook.Fail(db, "GitHub denied webhook access"))
	// A successful YAML result must not replace the independent setup failure.
	claim, err := models.ClaimFactoryConfigurationSync(db, time.Now(), time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claim)
	require.NoError(t, claim.Complete(db, "manual-commit", datatypes.JSON(`[]`), datatypes.JSON(`[]`), time.Now()))
	failed, err := DescribeFactoryConfigurationSource(f.ctx, f.r.Organization.ID.String(), &pb.DescribeFactoryConfigurationSourceRequest{FactoryId: req.FactoryId})
	require.NoError(t, err)
	require.Equal(t, models.FactoryConfigurationSyncStatusSuccessful, failed.Source.Status)
	require.Equal(t, models.WebhookStateFailed, failed.Source.WebhookStatus)
	for range 2 {
		retried, err := SyncFactoryConfigurationNow(f.ctx, deps, f.r.Organization.ID.String(), &pb.SyncFactoryConfigurationNowRequest{FactoryId: req.FactoryId})
		require.NoError(t, err)
		require.Equal(t, models.WebhookStatePending, retried.Source.WebhookStatus)
		require.Equal(t, "GitHub denied webhook access", retried.Source.WebhookError)
		require.Equal(t, models.FactoryConfigurationSyncStatusPending, retried.Source.Status)
	}
	var hooks []models.Webhook
	require.NoError(t, db.Where("app_installation_id = ?", source.IntegrationID).Find(&hooks).Error)
	require.Len(t, hooks, 1)
	require.Equal(t, hook.ID, hooks[0].ID)
}

func TestFactoryConfigurationSyncSharesHooksUntilLastWorkspaceRetires(t *testing.T) {
	f := newConfigurationFixture(t)
	req := configurationSourceRequest(t, f)
	db := database.DB(t.Context())
	deps := testIntakeDependencies(f.r)
	_, err := ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), req)
	require.NoError(t, err)
	source, err := models.FindFactoryConfigurationSource(db, f.r.Organization.ID, f.factory.ID)
	require.NoError(t, err)
	hook, err := models.FindFactoryConfigurationSyncWebhook(db, source)
	require.NoError(t, err)
	other, err := models.CreateFactory(db, f.r.Organization.ID, "Shared configuration", "", "SHARE")
	require.NoError(t, err)
	line, err := other.CreateLine(db, "Delivery", nil)
	require.NoError(t, err)
	shared := *source
	shared.FactoryID, shared.LineID, shared.ServiceActorID = other.ID, line.ID, uuid.Nil
	shared.Branch = "release"
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := shared.SaveConfiguration(tx, time.Now()); err != nil {
			return err
		}
		_, err := models.EnsureFactoryConfigurationSyncWebhook(t.Context(), tx, deps.Encryptor, &shared)
		return err
	}))
	sharedHook, err := models.FindFactoryConfigurationSyncWebhook(db, &shared)
	require.NoError(t, err)
	require.Equal(t, hook.ID, sharedHook.ID)
	_, err = DisableFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), &pb.DisableFactoryConfigurationSourceRequest{FactoryId: req.FactoryId})
	require.NoError(t, err)
	_, err = models.FindFactoryConfigurationSyncWebhook(db, &shared)
	require.NoError(t, err, "another branch still owns this hook")
	_, err = DeleteFactory(f.ctx, f.r.Organization.ID.String(), other.ID.String())
	require.NoError(t, err)
	_, err = models.FindFactoryConfigurationSyncWebhook(db, &shared)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	var retired models.Webhook
	require.NoError(t, db.Unscoped().First(&retired, hook.ID).Error)
	require.True(t, retired.DeletedAt.Valid)
}

func TestFactoryConfigurationSourceChangeRetiresOnlyOldRepositoryHook(t *testing.T) {
	f := newConfigurationFixture(t)
	req := configurationSourceRequest(t, f)
	db := database.DB(t.Context())
	deps := testIntakeDependencies(f.r)
	_, err := ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), req)
	require.NoError(t, err)
	source, err := models.FindFactoryConfigurationSource(db, f.r.Organization.ID, f.factory.ID)
	require.NoError(t, err)
	first, err := models.FindFactoryConfigurationSyncWebhook(db, source)
	require.NoError(t, err)
	req.Branch = "release"
	_, err = ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), req)
	require.NoError(t, err)
	branchHook, err := models.FindFactoryConfigurationSyncWebhook(db, source)
	require.NoError(t, err)
	require.Equal(t, first.ID, branchHook.ID)
	require.NoError(t, models.ReplaceVCSProviderRepositories(db, models.ProviderGitHub, 303, []models.VCSProviderRepository{{RepositoryID: 404, FullName: "config/workspaces"}, {RepositoryID: 405, FullName: "config/other"}}))
	req.RepositoryId = 405
	_, err = ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), req)
	require.NoError(t, err)
	_, err = models.FindFactoryConfigurationSyncWebhook(db, source)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	source, err = models.FindFactoryConfigurationSource(db, f.r.Organization.ID, f.factory.ID)
	require.NoError(t, err)
	current, err := models.FindFactoryConfigurationSyncWebhook(db, source)
	require.NoError(t, err)
	require.NotEqual(t, first.ID, current.ID)
	config, err := current.ConfigurationSyncConfig()
	require.NoError(t, err)
	require.EqualValues(t, 405, config.RepositoryID)
	require.Equal(t, "config/other", config.Repository)
}

func TestSwitchFactoryModelSourceReturnsConfigurationSourceSummary(t *testing.T) {
	f := newConfigurationFixture(t)
	req := configurationSourceRequest(t, f)
	deps := testIntakeDependencies(f.r)
	_, err := ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), req)
	require.NoError(t, err)
	described, err := DescribeFactory(f.ctx, deps, f.r.Organization.ID.String(), f.factory.ID.String())
	require.NoError(t, err)

	require.NoError(t, models.EnableExperimentalFeature(f.r.Organization.ID, features.FeatureOrganizationBYOK))
	stubProviderModels(f.r.Registry, "claude", []string{"claude-sonnet-4-6"})
	switched, err := SwitchFactoryModelSource(f.ctx, f.r.Registry, f.r.Organization.ID.String(), &pb.SwitchFactoryModelSourceRequest{
		Id: f.factory.ID.String(), Source: modelSourceAnthropic, ApiKey: "sk-test",
	})
	require.NoError(t, err)
	require.True(t, proto.Equal(described.Factory.ConfigurationSource, switched.Factory.ConfigurationSource),
		"switching models must return the saved GitHub sync summary")
}

func TestFactoryConfigurationSourceRequiresVerifiedWriteAccessOnSelfHost(t *testing.T) {
	f := newConfigurationFixture(t)
	req := configurationSourceRequest(t, f)
	db := database.DB(t.Context())
	// The catalog still grants write access after GitHub revokes it.
	http.DefaultTransport.(*configurationSourceGitHubTransport).writeAccess = false
	_, err := ConfigureFactoryConfigurationSource(f.ctx, testIntakeDependencies(f.r), f.r.Organization.ID.String(), req)
	require.Error(t, err)
	_, err = models.FindFactoryConfigurationSource(db, f.r.Organization.ID, f.factory.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestFactoryConfigurationSourceVerificationDoesNotHoldWorkspaceLock(t *testing.T) {
	for _, change := range []string{"none", "disable", "claim", "complete", "revoke account", "disable feature", "suspend installation", "move repository"} {
		t.Run(change, func(t *testing.T) {
			f := newConfigurationFixture(t)
			req := configurationSourceRequest(t, f)
			deps := testIntakeDependencies(f.r)
			_, err := ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), req)
			require.NoError(t, err)
			db := database.DB(t.Context())
			before, err := models.FindFactoryConfigurationSource(db, f.r.Organization.ID, f.factory.ID)
			require.NoError(t, err)
			generation := before.Generation
			var running *models.FactoryConfigurationSyncClaim
			if change == "complete" {
				running, err = models.ClaimFactoryConfigurationSync(db, time.Now(), 5*time.Minute)
				require.NoError(t, err)
				require.NotNil(t, running)
			}
			pages := 0
			http.DefaultTransport.(*configurationSourceGitHubTransport).onCollaborators = func(request *http.Request) error {
				pages++
				// A separate transaction must acquire the workspace even during later pages.
				if err := db.Transaction(func(tx *gorm.DB) error {
					return tx.Exec("SELECT id FROM factories WHERE id = ? FOR UPDATE NOWAIT", f.factory.ID).Error
				}); err != nil {
					return err
				}
				if request.URL.Query().Get("page") != "2" {
					return nil
				}
				switch change {
				case "disable":
					return before.Disable(db, time.Now())
				case "claim":
					claim, err := models.ClaimFactoryConfigurationSync(db, time.Now(), 5*time.Minute)
					require.NoError(t, err)
					require.NotNil(t, claim)
				case "complete":
					return running.Complete(db, "verified-commit", datatypes.JSON(`[]`), datatypes.JSON(`[]`), time.Now())
				case "revoke account":
					return db.Model(&models.AccountLinkedAccount{}).Where("account_id = ? AND provider = ?", f.r.Account.ID, models.ProviderGitHub).Update("provider_id", "99").Error
				case "disable feature":
					return models.DisableExperimentalFeature(f.r.Organization.ID, features.FeatureFactoryAsCode)
				case "suspend installation":
					return db.Model(&models.VCSProviderInstallation{}).Where("installation_id = ?", 303).Update("suspended_at", time.Now()).Error
				case "move repository":
					if err := models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{Provider: models.ProviderGitHub, InstallationID: 304, AccountLogin: "other"}); err != nil {
						return err
					}
					return db.Model(&models.VCSProviderRepository{}).Where("repository_id = ?", 404).Update("installation_id", 304).Error
				}
				return nil
			}
			_, err = ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), req)
			if change == "none" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				code := codes.FailedPrecondition
				if change == "revoke account" {
					code = codes.PermissionDenied
				}
				require.Equal(t, code, grpcerrors.Code(err))
			}
			require.Equal(t, 2, pages)
			current, loadErr := models.FindFactoryConfigurationSource(db, f.r.Organization.ID, f.factory.ID)
			require.NoError(t, loadErr)
			if change == "none" || change == "disable" {
				require.Equal(t, generation+1, current.Generation)
			} else {
				require.Equal(t, generation, current.Generation)
			}
			if change == "disable" {
				require.False(t, current.Enabled)
			}
			if change == "claim" {
				require.NotNil(t, current.ClaimExpiresAt)
				require.Equal(t, models.FactoryConfigurationSyncStatusSyncing, current.Status)
			}
		})
	}
}

func TestFactoryConfigurationSourceInitializesPublicIDsOnce(t *testing.T) {
	f := newConfigurationFixture(t)
	req := configurationSourceRequest(t, f)
	db := database.DB(t.Context())
	require.NoError(t, db.Where("factory_id = ?", f.factory.ID).Delete(&models.FactoryConfigurationAutomation{}).Error)
	stages := f.line.StagesValue()
	for i := range stages {
		stages[i].ConfigurationID = ""
	}
	require.NoError(t, f.line.UpdateConfiguration(db, nil, nil, nil, stages))
	before := configurationRevisionCount(t, f.canvas)
	_, err := ConfigureFactoryConfigurationSource(f.ctx, testIntakeDependencies(f.r), f.r.Organization.ID.String(), req)
	require.NoError(t, err)
	first := configurationMapping(t, f.canvas)
	_, err = ConfigureFactoryConfigurationSource(f.ctx, testIntakeDependencies(f.r), f.r.Organization.ID.String(), proto.Clone(req).(*pb.ConfigureFactoryConfigurationSourceRequest))
	require.NoError(t, err)
	require.Equal(t, first, configurationMapping(t, f.canvas))
	require.Equal(t, before, configurationRevisionCount(t, f.canvas))
}

func TestFactoryConfigurationSourceRejectsAmbiguousDestination(t *testing.T) {
	f := newConfigurationFixture(t)
	req := configurationSourceRequest(t, f)
	_, err := f.factory.CreateLine(database.DB(t.Context()), "Another line", f.line.Steps)
	require.NoError(t, err)
	_, err = ConfigureFactoryConfigurationSource(f.ctx, testIntakeDependencies(f.r), f.r.Organization.ID.String(), req)
	require.Error(t, err)
	req.LineId = f.line.ID.String()
	_, err = ConfigureFactoryConfigurationSource(f.ctx, testIntakeDependencies(f.r), f.r.Organization.ID.String(), req)
	require.NoError(t, err)
}

func TestFactoryConfigurationSourceControlsRequireWorkspaceUpdatePermission(t *testing.T) {
	f := newConfigurationFixture(t)
	req := configurationSourceRequest(t, f)
	deps := testIntakeDependencies(f.r)
	_, err := ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), req)
	require.NoError(t, err)
	member := support.CreateUser(t, f.r, f.r.Organization.ID)
	ctx := authentication.SetUserIdInMetadata(t.Context(), member.ID.String())
	for _, operation := range []func() error{
		func() error {
			_, err := ConfigureFactoryConfigurationSource(ctx, deps, f.r.Organization.ID.String(), req)
			return err
		},
		func() error {
			_, err := SyncFactoryConfigurationNow(ctx, deps, f.r.Organization.ID.String(), &pb.SyncFactoryConfigurationNowRequest{FactoryId: req.FactoryId})
			return err
		},
		func() error {
			_, err := DisableFactoryConfigurationSource(ctx, deps, f.r.Organization.ID.String(), &pb.DisableFactoryConfigurationSourceRequest{FactoryId: req.FactoryId})
			return err
		},
	} {
		code, _, ok := grpcerrors.HandlerStatus(operation())
		require.True(t, ok)
		require.Equal(t, codes.PermissionDenied, code)
	}
	source, err := models.FindFactoryConfigurationSource(database.DB(t.Context()), f.r.Organization.ID, f.factory.ID)
	require.NoError(t, err)
	require.True(t, source.Enabled)
	require.EqualValues(t, 1, source.Generation)
}

func TestFactoryConfigurationSourceKeepsManualAPIKeyApplyAvailable(t *testing.T) {
	f := newConfigurationFixture(t)
	bundle := f.export(t)
	req := configurationSourceRequest(t, f)
	deps := testIntakeDependencies(f.r)
	_, err := ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), req)
	require.NoError(t, err)
	key, err := models.CreateAPIKey(database.DB(t.Context()), f.r.Organization.ID, "Workspace editor", nil, f.r.User, nil, nil)
	require.NoError(t, err)
	require.NoError(t, f.r.AuthService.AssignRole(key.ID.String(), models.RoleOrgMaintainer, f.r.Organization.ID.String(), models.DomainTypeOrganization))
	ctx := authentication.SetUserIdInMetadata(t.Context(), key.ID.String())
	bundle.Files[0].Content = strings.ReplaceAll(bundle.Files[0].Content, "Original instructions", "Manual CLI instructions")
	plan, err := PlanFactoryConfiguration(ctx, deps, f.r.Organization.ID.String(), &pb.PlanFactoryConfigurationRequest{FactoryId: req.FactoryId, Bundle: bundle})
	require.NoError(t, err)
	require.Empty(t, plan.Diagnostics)
	result, err := ApplyFactoryConfiguration(ctx, deps, f.r.Organization.ID.String(), &pb.ApplyFactoryConfigurationRequest{FactoryId: req.FactoryId, Bundle: bundle, BaseStateToken: plan.BaseStateToken})
	require.NoError(t, err)
	require.True(t, result.Changed)
	require.Equal(t, "Manual CLI instructions", findIntakeNode(resetTestLiveVersion(t, f.canvas).Nodes, implementationAgentNodeID).Configuration["additionalInstructions"])
}

type configurationSourceGitHubTransport struct {
	writeAccess     bool
	onCollaborators func(*http.Request) error
}

func (t *configurationSourceGitHubTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	var body string
	header := http.Header{"Content-Type": []string{"application/json"}}
	status := http.StatusOK
	switch request.URL.Path {
	case "/app/installations/303/access_tokens":
		status = http.StatusCreated
		body = fmt.Sprintf(`{"token":"source-metadata-token","expires_at":%q}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	case "/repositories/404":
		body = `{"id":404,"full_name":"config/workspaces"}`
	case "/repositories/405":
		body = `{"id":405,"full_name":"config/other"}`
	case "/repos/config/workspaces/collaborators", "/repos/config/other/collaborators":
		if t.onCollaborators != nil {
			if err := t.onCollaborators(request); err != nil {
				return nil, err
			}
		}
		body = fmt.Sprintf(`[{"id":42,"login":"writer","permissions":{"push":%t}}]`, t.writeAccess)
		if t.onCollaborators != nil && request.URL.Query().Get("page") != "2" {
			body = `[]`
			header.Set("Link", `<https://api.github.com/repos/config/workspaces/collaborators?page=2>; rel="next"`)
		}
	default:
		return nil, fmt.Errorf("unexpected GitHub source request: %s", request.URL)
	}
	return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
}

func TestFactoryConfigurationSourceRetainsDiagnosticAttemptDuringRetry(t *testing.T) {
	f := newConfigurationFixture(t)
	req := configurationSourceRequest(t, f)
	db := database.DB(t.Context())
	deps := testIntakeDependencies(f.r)
	_, err := ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), req)
	require.NoError(t, err)
	now := time.Now()
	claim, err := models.ClaimFactoryConfigurationSync(db, now, time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claim)
	diagnostics := datatypes.JSON(`[{"path":"old.yml","line":9,"message":"Invalid YAML"}]`)
	require.NoError(t, claim.Fail(db, "failed-commit", diagnostics, nil, now))
	req.ManifestPath = "new.yml"
	_, err = ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), req)
	require.NoError(t, err)
	retry, err := models.ClaimFactoryConfigurationSync(db, now.Add(time.Second), time.Minute)
	require.NoError(t, err)
	require.NotNil(t, retry)
	response, err := DescribeFactoryConfigurationSource(f.ctx, f.r.Organization.ID.String(), &pb.DescribeFactoryConfigurationSourceRequest{FactoryId: req.FactoryId})
	require.NoError(t, err)
	require.Equal(t, retry.Attempt.ID.String(), response.Source.LatestAttempt.Id)
	require.Empty(t, response.Source.LatestAttempt.Commit)
	require.NotNil(t, response.Source.DiagnosticAttempt)
	require.Equal(t, claim.Attempt.ID.String(), response.Source.DiagnosticAttempt.Id)
	require.Equal(t, "failed-commit", response.Source.DiagnosticAttempt.Commit)
	require.Equal(t, "config/workspaces", response.Source.DiagnosticAttempt.Source.Repository)
	require.Equal(t, ".superplane/main.yml", response.Source.DiagnosticAttempt.Source.ManifestPath)
	require.Equal(t, response.Source.Diagnostics, response.Source.DiagnosticAttempt.Diagnostics)
	require.NoError(t, retry.Complete(db, "retry-commit", datatypes.JSON(`[]`), datatypes.JSON(`[]`), now.Add(2*time.Second)))
	response, err = DescribeFactoryConfigurationSource(f.ctx, f.r.Organization.ID.String(), &pb.DescribeFactoryConfigurationSourceRequest{FactoryId: req.FactoryId})
	require.NoError(t, err)
	require.Nil(t, response.Source.DiagnosticAttempt)
}

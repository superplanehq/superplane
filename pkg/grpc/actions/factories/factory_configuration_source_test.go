package factories

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func configurationSourceRequest(t *testing.T, f configurationFixture) *pb.ConfigureFactoryConfigurationSourceRequest {
	t.Helper()
	saveInstallationGitHubApp(t)
	db := database.DB(t.Context())
	require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{Provider: models.ProviderGitHub, InstallationID: 303, AccountLogin: "config"}))
	require.NoError(t, models.ReplaceVCSProviderRepositories(db, models.ProviderGitHub, 303, []models.VCSProviderRepository{{RepositoryID: 404, FullName: "config/workspaces", DefaultBranch: "main"}}))
	return &pb.ConfigureFactoryConfigurationSourceRequest{FactoryId: f.factory.ID.String(), RepositoryId: 404, Branch: "main"}
}

func grantCloudConfigurationSourceAccess(t *testing.T, f configurationFixture) {
	t.Helper()
	t.Setenv("GITHUB_CLIENT_ID", "cloud-client")
	t.Setenv("GITHUB_CLIENT_SECRET", "cloud-secret")
	db := database.DB(t.Context())
	require.NoError(t, models.SaveAccountLinkedAccount(db, models.NewAccountLinkedAccount(f.r.Account.ID, models.ProviderGitHub, "42", "writer", "Writer", "")))
	require.NoError(t, models.ReplaceVCSProviderRepositoryCollaborators(db, models.ProviderGitHub, 404, []models.VCSProviderRepositoryCollaborator{{ProviderUserID: 42, ProviderLogin: "writer"}}))
}

func TestFactoryConfigurationSyncPreservesPortableSubscriptionModel(t *testing.T) {
	f := newConfigurationLifecycleFixture(t)
	db := database.DB(t.Context())
	owner := &models.User{ID: uuid.New(), OrganizationID: f.r.Organization.ID, Type: models.UserTypeHuman, Name: "Subscription owner"}
	require.NoError(t, db.Create(owner).Error)
	connection, err := models.CreateCodexConnection(db, f.r.Organization.ID, owner.ID, time.Now())
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).Updates(map[string]any{
		"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("bundle"),
		"available_models": datatypes.NewJSONSlice([]models.CodexModel{{Model: "gpt-6.2-sol"}}),
	}).Error)
	_, _, err = SwitchFactoryModelSourceInTransaction(f.ctx, f.r.Registry, f.r.Organization.ID.String(), f.factory.ID.String(), modelSourceSubscription, "", "", "", owner.ID.String())
	require.NoError(t, err)
	bundle := f.export(t)
	addConfigurationLifecycleAutomation(t, bundle, "codex-audit", "Codex audit")
	file := bundle.Files[len(bundle.Files)-1]
	file.Content += "agent: {model: hosted::openrouter::openai/gpt-6.2-sol}\n"
	// Interactive editors still validate against their own subscription catalog.
	humanPlan := f.plan(t, bundle)
	require.NotEmpty(t, humanPlan.Diagnostics)
	source, claim := claimConfigurationFixture(t, f)
	_, err = models.FindCodexConnection(db, f.r.Organization.ID, source.ServiceActorID)
	require.ErrorIs(t, err, models.ErrCodexConnectionNotFound)
	actorContext := authentication.SetUserIdInMetadata(f.ctx, source.ServiceActorID.String())
	deps := testIntakeDependencies(f.r)
	for _, commit := range []string{"create-codex-automation", "update-codex-automation"} {
		plan, err := PlanFactoryConfiguration(actorContext, deps, f.r.Organization.ID.String(), &pb.PlanFactoryConfigurationRequest{
			FactoryId: f.factory.ID.String(), LineId: f.line.ID.String(), Bundle: bundle,
		})
		require.NoError(t, err)
		require.Empty(t, plan.Diagnostics)
		applied, err := ApplyFactoryConfigurationSync(f.ctx, deps, claim, bundle, plan.BaseStateToken, commit)
		require.NoError(t, err)
		require.True(t, applied.Changed)
		canvas, err := models.FindCanvasByName(db, f.r.Organization.ID, &f.factory.ID, "Codex audit")
		require.NoError(t, err)
		live := resetTestLiveVersion(t, canvas)
		require.Equal(t, &source.ServiceActorID, live.OwnerID)
		agent := selectCustomAutomationAgent(live.Nodes)
		require.NotNil(t, agent)
		require.Equal(t, "runnerCodex", agent.ComponentName())
		require.Equal(t, "gpt-6.2-sol", agent.Configuration["model"])
		require.Equal(t, "gpt-6.2-sol", agent.Configuration[models.AutomationRequestedModelKey])
		require.Equal(t, map[string]any{"source": "subscription"}, agent.Configuration["credentials"])
		if commit == "update-codex-automation" {
			continue
		}
		source, err = models.FindFactoryConfigurationSource(db, f.r.Organization.ID, f.factory.ID)
		require.NoError(t, err)
		require.NoError(t, source.Enqueue(db, models.FactoryConfigurationSyncTriggerPush, nil, time.Now()))
		claim, err = models.ClaimFactoryConfigurationSync(db, time.Now(), 5*time.Minute)
		require.NoError(t, err)
		require.NotNil(t, claim)
		file.Content = strings.ReplaceAll(file.Content, "hosted::openrouter::openai/gpt-6.2-sol", "gpt-6.2-sol")
		file.Content = strings.ReplaceAll(file.Content, "Inspect the task.", "Review the task.")
	}
}

func TestFactoryConfigurationSourceControls(t *testing.T) {
	f := newConfigurationFixture(t)
	req := configurationSourceRequest(t, f)
	grantCloudConfigurationSourceAccess(t, f)
	previous := http.DefaultTransport
	github := &configurationSourceGitHubTransport{}
	http.DefaultTransport = github
	t.Cleanup(func() { http.DefaultTransport = previous })
	db := database.DB(t.Context())
	deps := testIntakeDependencies(f.r)
	before := configurationRevisionCount(t, f.canvas)
	expectSourceUpdate := watchConfigurationSourceUpdates(t, f.factory.ID)
	taskConnection := f.factory.OnboardingConfigValue().VCSIntegrationID
	enabled, err := ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), req)
	require.NoError(t, err)
	require.Zero(t, github.requests)
	expectSourceUpdate()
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
	inspected, err := DescribeFactoryConfigurationSource(f.ctx, f.r.Organization.ID.String(), &pb.DescribeFactoryConfigurationSourceRequest{FactoryId: req.FactoryId})
	require.NoError(t, err)
	require.True(t, inspected.Source.Enabled)
	_, err = ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), req)
	require.Error(t, err, "source changes still require GitHub access")
	retried, err := SyncFactoryConfigurationNow(f.ctx, deps, f.r.Organization.ID.String(), &pb.SyncFactoryConfigurationNowRequest{FactoryId: req.FactoryId})
	require.NoError(t, err)
	expectSourceUpdate()
	require.Equal(t, "pending", retried.Source.Status)
	disabled, err := DisableFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), &pb.DisableFactoryConfigurationSourceRequest{FactoryId: req.FactoryId})
	require.NoError(t, err)
	expectSourceUpdate()
	require.False(t, disabled.Source.Enabled)
	require.Equal(t, "disabled", disabled.Source.Status)
	require.Equal(t, "disabled", disabled.Source.WebhookStatus)
	require.Greater(t, disabled.Source.Generation, enabled.Source.Generation)
	require.Equal(t, before, configurationRevisionCount(t, f.canvas))
}

func watchConfigurationSourceUpdates(t *testing.T, factoryID uuid.UUID) func() {
	t.Helper()
	amqpURL, err := config.RabbitMQURL()
	require.NoError(t, err)
	conn, err := amqp.Dial(amqpURL)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	channel, err := conn.Channel()
	require.NoError(t, err)
	require.NoError(t, channel.ExchangeDeclare(messages.CanvasExchange, "direct", true, false, false, false, nil))
	queue, err := channel.QueueDeclare("", false, true, true, false, nil)
	require.NoError(t, err)
	require.NoError(t, channel.QueueBind(queue.Name, messages.FactoryWorkOrderUpdatedRoutingKey, messages.CanvasExchange, false, nil))
	updates, err := channel.Consume(queue.Name, "", true, true, false, false, nil)
	require.NoError(t, err)
	return func() {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		for {
			select {
			case update, ok := <-updates:
				require.True(t, ok, "configuration notification consumer closed")
				var message pb.FactoryWorkOrderUpdatedMessage
				require.NoError(t, proto.Unmarshal(update.Body, &message))
				if message.FactoryId == factoryID.String() && message.Reason == "configuration_source" {
					require.Empty(t, message.OrderId)
					return
				}
			case <-ctx.Done():
				t.Fatal("no configuration source notification")
			}
		}
	}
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

func TestFactoryConfigurationSourceWithoutLinkedAccountOnSelfHost(t *testing.T) {
	f := newConfigurationFixture(t)
	req := configurationSourceRequest(t, f)
	_, err := models.FindAccountLinkedAccount(database.DB(t.Context()), f.r.Account.ID, models.ProviderGitHub)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	enabled, err := ConfigureFactoryConfigurationSource(f.ctx, testIntakeDependencies(f.r), f.r.Organization.ID.String(), req)
	require.NoError(t, err)
	require.Equal(t, "config/workspaces", enabled.Source.Source.Repository)
}

func TestFactoryConfigurationSourceRejectsInaccessibleRepository(t *testing.T) {
	for _, change := range []string{"missing access", "other linked account", "suspended installation", "forged repository ID"} {
		t.Run(change, func(t *testing.T) {
			f := newConfigurationFixture(t)
			req := configurationSourceRequest(t, f)
			grantCloudConfigurationSourceAccess(t, f)
			db := database.DB(t.Context())
			deps := testIntakeDependencies(f.r)
			_, err := ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), req)
			require.NoError(t, err)
			before, err := models.FindFactoryConfigurationSource(db, f.r.Organization.ID, f.factory.ID)
			require.NoError(t, err)

			switch change {
			case "missing access":
				require.NoError(t, models.ReplaceVCSProviderRepositoryCollaborators(db, models.ProviderGitHub, req.RepositoryId, nil))
			case "other linked account":
				require.NoError(t, models.SaveAccountLinkedAccount(db, models.NewAccountLinkedAccount(f.r.Account.ID, models.ProviderGitHub, "99", "other", "Other", "")))
			case "suspended installation":
				require.NoError(t, db.Model(&models.VCSProviderInstallation{}).Where("installation_id = ?", 303).Update("suspended_at", time.Now()).Error)
			case "forged repository ID":
				req.RepositoryId = 999
			}
			req.Branch = "release"
			_, err = ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), req)
			require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
			require.Equal(t, "Repository is not accessible.", grpcerrors.StatusMessage(err))
			after, err := models.FindFactoryConfigurationSource(db, f.r.Organization.ID, f.factory.ID)
			require.NoError(t, err)
			require.Equal(t, before, after)
		})
	}
}

func TestFactoryConfigurationSourceRechecksChangesWhileWaitingForLocks(t *testing.T) {
	for _, change := range []string{"disable", "claim", "complete", "disable feature", "switch account", "revoke access", "revoke access under repository lock", "suspend installation", "move repository", "rename repository"} {
		t.Run(change, func(t *testing.T) {
			f := newConfigurationFixture(t)
			req := configurationSourceRequest(t, f)
			grantCloudConfigurationSourceAccess(t, f)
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

			locked := db.Begin()
			require.NoError(t, locked.Error)
			defer locked.Rollback()
			if change == "revoke access under repository lock" || change == "rename repository" {
				_, err = models.FindVCSProviderRepository(locked.Clauses(clause.Locking{Strength: "UPDATE"}), models.ProviderGitHub, req.RepositoryId)
			} else {
				err = f.factory.LockForUpdate(locked)
			}
			require.NoError(t, err)
			var pid int
			require.NoError(t, locked.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
			req.Branch = "release"
			ctx, cancel := context.WithTimeout(f.ctx, 10*time.Second)
			finished := make(chan struct{})
			var saveErr error
			go func() {
				defer close(finished)
				_, saveErr = ConfigureFactoryConfigurationSource(ctx, deps, f.r.Organization.ID.String(), req)
			}()
			t.Cleanup(func() {
				cancel()
				locked.Rollback()
				<-finished
			})
			require.Eventually(t, func() bool {
				var waiting bool
				err := db.Raw("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid)))", pid).Scan(&waiting).Error
				return err == nil && waiting
			}, 2*time.Second, 10*time.Millisecond)

			code := codes.FailedPrecondition
			switch change {
			case "disable":
				require.NoError(t, before.Disable(locked, time.Now()))
			case "claim":
				claim, err := models.ClaimFactoryConfigurationSync(locked, time.Now(), 5*time.Minute)
				require.NoError(t, err)
				require.NotNil(t, claim)
			case "complete":
				require.NoError(t, running.Complete(locked, "verified-commit", datatypes.JSON(`[]`), datatypes.JSON(`[]`), time.Now()))
			case "disable feature":
				require.NoError(t, models.DisableExperimentalFeatureInTransaction(locked, f.r.Organization.ID, features.FeatureFactories))
			case "switch account":
				require.NoError(t, models.SaveAccountLinkedAccount(locked, models.NewAccountLinkedAccount(f.r.Account.ID, models.ProviderGitHub, "99", "other", "Other", "")))
				code = codes.PermissionDenied
			case "revoke access", "revoke access under repository lock":
				require.NoError(t, models.ReplaceVCSProviderRepositoryCollaborators(locked, models.ProviderGitHub, req.RepositoryId, nil))
				code = codes.PermissionDenied
			case "suspend installation":
				require.NoError(t, locked.Model(&models.VCSProviderInstallation{}).Where("installation_id = ?", 303).Update("suspended_at", time.Now()).Error)
				code = codes.PermissionDenied
			case "move repository":
				require.NoError(t, models.UpsertVCSProviderInstallation(locked, &models.VCSProviderInstallation{Provider: models.ProviderGitHub, InstallationID: 304, AccountLogin: "other"}))
				require.NoError(t, locked.Model(&models.VCSProviderRepository{}).Where("repository_id = ?", req.RepositoryId).Update("installation_id", 304).Error)
			case "rename repository":
				require.NoError(t, locked.Model(&models.VCSProviderRepository{}).Where("repository_id = ?", req.RepositoryId).Update("full_name", "config/renamed").Error)
				code = codes.OK
			}
			require.NoError(t, locked.Commit().Error)
			select {
			case <-finished:
			case <-ctx.Done():
				t.Fatal("save did not finish after the lock was released")
			}
			require.Equal(t, code, grpcerrors.Code(saveErr), "%v", saveErr)
			if code == codes.PermissionDenied {
				require.Equal(t, "Repository is not accessible.", grpcerrors.StatusMessage(saveErr))
			}
			current, err := models.FindFactoryConfigurationSource(db, f.r.Organization.ID, f.factory.ID)
			require.NoError(t, err)
			if change == "rename repository" {
				require.Equal(t, "config/renamed", current.Repository)
				require.Equal(t, "release", current.Branch)
				require.Equal(t, generation+1, current.Generation)
				return
			}
			require.Equal(t, "main", current.Branch)
			if change == "disable" {
				require.False(t, current.Enabled)
				require.Equal(t, generation+1, current.Generation)
				return
			}
			require.Equal(t, generation, current.Generation)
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

// An eligible cloud user has cached access even when the live collaborator list is empty.
type configurationSourceGitHubTransport struct {
	requests int
}

func (t *configurationSourceGitHubTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	t.requests++
	var body string
	status := http.StatusOK
	switch request.URL.Path {
	case "/app/installations/303/access_tokens":
		status = http.StatusCreated
		body = fmt.Sprintf(`{"token":"source-metadata-token","expires_at":%q}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	case "/repositories/404":
		body = `{"id":404,"full_name":"config/workspaces"}`
	case "/repos/config/workspaces/collaborators":
		body = `[]`
	default:
		return nil, fmt.Errorf("unexpected GitHub source request: %s", request.URL)
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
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

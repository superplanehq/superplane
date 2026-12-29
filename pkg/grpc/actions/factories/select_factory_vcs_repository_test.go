package factories

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"testing"
	"time"

	"github.com/google/uuid"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/githubapp"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func TestSelectFactoryVCSProviderRepositoryWithoutAccountConnection(t *testing.T) {
	r := support.Setup(t)
	saveInstallationGitHubApp(t)
	db := database.DB(t.Context())
	const installationID = int64(303)
	const repositoryID = int64(404)
	require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{
		Provider:       models.ProviderGitHub,
		InstallationID: installationID,
		AccountLogin:   "acme",
		AccountType:    "Organization",
	}))
	require.NoError(t, models.ReplaceVCSProviderRepositories(db, models.ProviderGitHub, installationID, []models.VCSProviderRepository{{
		RepositoryID:  repositoryID,
		FullName:      "acme/api",
		DefaultBranch: "main",
	}}))

	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	response, err := SelectFactoryVCSProviderRepository(ctx, IntakeDependencies{}, r.Organization.ID.String(), &pb.SelectFactoryVCSProviderRepositoryRequest{
		Id:           factory.ID.String(),
		Provider:     models.ProviderGitHub,
		RepositoryId: repositoryID,
	})
	require.NoError(t, err)
	assert.Equal(t, "acme/api", response.Factory.Onboarding.AppRepository)
	assert.Equal(t, repositoryID, response.Factory.Onboarding.AppRepositoryId)

	outsider := authentication.SetUserIdInMetadata(context.Background(), uuid.NewString())
	_, err = SelectFactoryVCSProviderRepository(outsider, IntakeDependencies{}, r.Organization.ID.String(), &pb.SelectFactoryVCSProviderRepositoryRequest{
		Id:           factory.ID.String(),
		Provider:     models.ProviderGitHub,
		RepositoryId: repositoryID,
	})
	code, _, ok := grpcerrors.HandlerStatus(err)
	assert.True(t, ok)
	assert.Equal(t, codes.PermissionDenied, code)
}

func TestSelectFactoryVCSProviderRepositoryFromPublicAppRequiresLinkedAccount(t *testing.T) {
	t.Setenv(config.EnvGitHubAppID, "123")
	t.Setenv(config.EnvGitHubAppSlug, "superplane-test")
	t.Setenv(config.EnvGitHubAppPrivateKey, "test-private-key")
	t.Setenv(config.EnvGitHubAppWebhookSecret, "test-webhook-secret")
	t.Setenv("GITHUB_CLIENT_ID", "")
	t.Setenv("GITHUB_CLIENT_SECRET", "")

	r := support.Setup(t)
	db := database.DB(t.Context())
	require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{
		Provider:       models.ProviderGitHub,
		InstallationID: 303,
		AccountLogin:   "acme",
		AccountType:    "Organization",
	}))
	require.NoError(t, models.ReplaceVCSProviderRepositories(db, models.ProviderGitHub, 303, []models.VCSProviderRepository{{
		RepositoryID:  404,
		FullName:      "acme/api",
		DefaultBranch: "main",
	}}))
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())

	_, err = SelectFactoryVCSProviderRepository(ctx, IntakeDependencies{}, r.Organization.ID.String(), &pb.SelectFactoryVCSProviderRepositoryRequest{
		Id:           factory.ID.String(),
		Provider:     models.ProviderGitHub,
		RepositoryId: 404,
	})
	code, _, ok := grpcerrors.HandlerStatus(err)
	assert.True(t, ok)
	assert.Equal(t, codes.PermissionDenied, code)
}

func saveInstallationGitHubApp(t *testing.T) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	encryptor := crypto.NewNoOpEncryptor()
	crypto.SetProcessEncryptor(encryptor)
	t.Cleanup(func() { crypto.SetProcessEncryptor(nil) })
	t.Setenv(config.EnvGitHubAppID, "")
	t.Setenv(config.EnvGitHubAppSlug, "")
	t.Setenv(config.EnvGitHubAppPrivateKey, "")
	t.Setenv(config.EnvGitHubAppWebhookSecret, "")
	t.Setenv("GITHUB_CLIENT_ID", "")
	t.Setenv("GITHUB_CLIENT_SECRET", "")
	require.NoError(t, githubapp.Save(t.Context(), database.Conn(), encryptor, config.GitHubHostedAppConfig{
		ID:            12345,
		Slug:          "superplane-test",
		PrivateKey:    string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})),
		WebhookSecret: "test-webhook-secret",
	}))
}

func TestSelectFactoryVCSProviderRepository(t *testing.T) {
	t.Setenv(config.EnvGitHubAppID, "123")
	t.Setenv(config.EnvGitHubAppSlug, "superplane-test")
	t.Setenv(config.EnvGitHubAppPrivateKey, "test-private-key")
	t.Setenv(config.EnvGitHubAppWebhookSecret, "test-webhook-secret")
	t.Setenv("GITHUB_CLIENT_ID", "Iv1.env")
	t.Setenv("GITHUB_CLIENT_SECRET", "env-secret")

	r := support.Setup(t)
	db := database.DB(t.Context())
	const githubUserID = int64(42)
	const installationID = int64(101)
	const repositoryID = int64(201)
	const secondRepositoryID = int64(202)

	require.NoError(t, models.SaveAccountLinkedAccount(db, models.NewAccountLinkedAccount(
		r.Account.ID,
		models.ProviderGitHub,
		"42",
		"octocat",
		"The Octocat",
		"https://github.com/octocat.png",
	)))
	require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{
		Provider:       models.ProviderGitHub,
		InstallationID: installationID,
		AccountLogin:   "acme",
		AccountType:    "Organization",
	}))
	require.NoError(t, models.ReplaceVCSProviderRepositories(db, models.ProviderGitHub, installationID, []models.VCSProviderRepository{
		{
			RepositoryID:  repositoryID,
			FullName:      "acme/api",
			Private:       true,
			DefaultBranch: "main",
		},
		{
			RepositoryID:  secondRepositoryID,
			FullName:      "acme/web",
			Private:       true,
			DefaultBranch: "trunk",
		},
	}))
	require.NoError(t, models.ReplaceVCSProviderRepositoryCollaborators(db, models.ProviderGitHub, repositoryID, []models.VCSProviderRepositoryCollaborator{{
		ProviderUserID: githubUserID,
		ProviderLogin:  "octocat",
	}}))
	require.NoError(t, models.ReplaceVCSProviderRepositoryCollaborators(db, models.ProviderGitHub, secondRepositoryID, []models.VCSProviderRepositoryCollaborator{{
		ProviderUserID: githubUserID,
		ProviderLogin:  "octocat",
	}}))

	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())

	t.Run("saves the global repository and reuses the organization binding", func(t *testing.T) {
		first, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
		require.NoError(t, err)
		second, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
		require.NoError(t, err)

		firstResponse, err := SelectFactoryVCSProviderRepository(ctx, IntakeDependencies{}, r.Organization.ID.String(), &pb.SelectFactoryVCSProviderRepositoryRequest{
			Id:           first.ID.String(),
			Provider:     models.ProviderGitHub,
			RepositoryId: repositoryID,
		})
		require.NoError(t, err)
		secondResponse, err := SelectFactoryVCSProviderRepository(ctx, IntakeDependencies{}, r.Organization.ID.String(), &pb.SelectFactoryVCSProviderRepositoryRequest{
			Id:           second.ID.String(),
			Provider:     models.ProviderGitHub,
			RepositoryId: repositoryID,
		})
		require.NoError(t, err)

		firstOnboarding := firstResponse.Factory.Onboarding
		secondOnboarding := secondResponse.Factory.Onboarding
		assert.Equal(t, repositoryID, firstOnboarding.AppRepositoryId)
		assert.Equal(t, repositoryID, firstOnboarding.BacklogRepositoryId)
		assert.Equal(t, "acme/api", firstOnboarding.AppRepository)
		assert.Equal(t, "acme/api", firstOnboarding.BacklogRepository)
		assert.Equal(t, "main", firstOnboarding.DefaultBranch)
		assert.Equal(t, firstOnboarding.VcsIntegrationId, secondOnboarding.VcsIntegrationId)

		bindings, err := models.ListVCSProviderIntegrationBindings(db, models.ProviderGitHub, installationID)
		require.NoError(t, err)
		require.Len(t, bindings, 1)
		assert.Equal(t, firstOnboarding.VcsIntegrationId, bindings[0].IntegrationID.String())

		granted, err := models.ListVCSProviderBindingRepositories(db, bindings[0].IntegrationID)
		require.NoError(t, err)
		require.Len(t, granted, 1)
		assert.Equal(t, repositoryID, granted[0].RepositoryID)

		_, err = SelectFactoryVCSProviderRepository(ctx, IntakeDependencies{}, r.Organization.ID.String(), &pb.SelectFactoryVCSProviderRepositoryRequest{
			Id:           first.ID.String(),
			Provider:     models.ProviderGitHub,
			RepositoryId: secondRepositoryID,
		})
		require.NoError(t, err)
		granted, err = models.ListVCSProviderBindingRepositories(db, bindings[0].IntegrationID)
		require.NoError(t, err)
		require.Len(t, granted, 2)

		_, err = SelectFactoryVCSProviderRepository(ctx, IntakeDependencies{}, r.Organization.ID.String(), &pb.SelectFactoryVCSProviderRepositoryRequest{
			Id:           second.ID.String(),
			Provider:     models.ProviderGitHub,
			RepositoryId: secondRepositoryID,
		})
		require.NoError(t, err)
		granted, err = models.ListVCSProviderBindingRepositories(db, bindings[0].IntegrationID)
		require.NoError(t, err)
		require.Len(t, granted, 1)
		assert.Equal(t, secondRepositoryID, granted[0].RepositoryID)
	})

	t.Run("rejects a repository without cached push access", func(t *testing.T) {
		factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
		require.NoError(t, err)

		_, err = SelectFactoryVCSProviderRepository(ctx, IntakeDependencies{}, r.Organization.ID.String(), &pb.SelectFactoryVCSProviderRepositoryRequest{
			Id:           factory.ID.String(),
			Provider:     models.ProviderGitHub,
			RepositoryId: 999,
		})
		code, _, ok := grpcerrors.HandlerStatus(err)
		assert.True(t, ok)
		assert.Equal(t, codes.PermissionDenied, code)
	})

	t.Run("requests one initial Velocity sync when Metrics is enabled", func(t *testing.T) {
		url, err := config.RabbitMQURL()
		require.NoError(t, err)
		broker, err := amqp.Dial(url)
		require.NoError(t, err)
		t.Cleanup(func() { _ = broker.Close() })
		channel, err := broker.Channel()
		require.NoError(t, err)
		require.NoError(t, channel.ExchangeDeclare(messages.CanvasExchange, "direct", true, false, false, false, nil))
		queue, err := channel.QueueDeclare("", false, true, true, false, nil)
		require.NoError(t, err)
		require.NoError(t, channel.QueueBind(queue.Name, messages.FactoryVelocitySyncRequestedRoutingKey, messages.CanvasExchange, false, nil))

		factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
		require.NoError(t, err)
		selectRepo := func(id int64) {
			t.Helper()
			_, err := SelectFactoryVCSProviderRepository(ctx, IntakeDependencies{}, r.Organization.ID.String(), &pb.SelectFactoryVCSProviderRepositoryRequest{
				Id: factory.ID.String(), Provider: models.ProviderGitHub, RepositoryId: id,
			})
			require.NoError(t, err)
		}
		selectRepo(repositoryID)
		require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactoryMetrics))
		selectRepo(secondRepositoryID)
		selectRepo(secondRepositoryID)

		// Use a manual request as the end marker. Ignore other workspaces on the same broker.
		require.NoError(t, messages.PublishFactoryVelocitySyncRequested(factory.ID.String()))
		var initial int
		require.Eventually(t, func() bool {
			delivery, found, err := channel.Get(queue.Name, true)
			require.NoError(t, err)
			if !found {
				return false
			}
			var request pb.FactoryVelocitySyncRequestedMessage
			require.NoError(t, proto.Unmarshal(delivery.Body, &request))
			if request.GetFactoryId() != factory.ID.String() {
				return false
			}
			if request.GetInitialOnly() {
				initial++
				return false
			}
			return true
		}, 3*time.Second, 10*time.Millisecond)
		require.Equal(t, 1, initial)
	})
}

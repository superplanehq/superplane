package factories

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
	gh "github.com/google/go-github/v84/github"
	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/encryption"
	"github.com/superplanehq/superplane/pkg/githubapp"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func DescribeFactoryConfigurationSource(ctx context.Context, organizationID string, req *pb.DescribeFactoryConfigurationSourceRequest) (*pb.DescribeFactoryConfigurationSourceResponse, error) {
	db := database.DB(ctx)
	factory, err := configurationSourceFactory(db, organizationID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to describe the configuration source.")
	}
	source, err := loadFactoryConfigurationSourceSummary(db, factory, true)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to describe the configuration source.")
	}
	return &pb.DescribeFactoryConfigurationSourceResponse{Source: source}, nil
}

func ConfigureFactoryConfigurationSource(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.ConfigureFactoryConfigurationSourceRequest) (*pb.ConfigureFactoryConfigurationSourceResponse, error) {
	if req.GetRepositoryId() <= 0 || req.GetBranch() == "" || strings.TrimSpace(req.GetBranch()) != req.GetBranch() || strings.ContainsAny(req.GetBranch(), "\x00\r\n") {
		return nil, grpcerrors.InvalidArgument(nil, "Select a repository and an exact branch name.")
	}
	manifestPath := req.GetManifestPath()
	if manifestPath == "" {
		manifestPath = workspaceconfig.ManifestPath
	}
	manifestPath, err := workspaceconfig.NormalizePath(manifestPath)
	if err != nil {
		return nil, grpcerrors.InvalidArgument(err, "Select a relative YAML manifest path inside the repository.")
	}
	db := database.DB(ctx)
	factory, err := configurationSourceFactory(db, organizationID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to configure the configuration source.")
	}
	if err := requireFactoryConfigurationAccess(db, factory.OrganizationID); err != nil {
		return nil, err
	}
	if _, err := requireFactoryConfigurationEditor(ctx, db, deps, factory); err != nil {
		return nil, err
	}
	observed, err := models.FindFactoryConfigurationSource(db, factory.OrganizationID, factory.ID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, factoryErrorToStatus(err, "Failed to configure the configuration source.")
	}
	app, err := githubapp.Resolve(ctx, db, deps.Encryptor)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to configure the configuration source.")
	}
	if !app.Enabled() {
		return nil, grpcerrors.FailedPrecondition(nil, "The GitHub App is not configured.")
	}
	// Sync always requires the user's verified write access, including self-hosted apps.
	providerUserID, err := factoryVCSProviderUserID(ctx, db, organizationID, models.ProviderGitHub)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to configure the configuration source.")
	}
	repository, err := models.FindVCSProviderRepository(db, models.ProviderGitHub, req.GetRepositoryId())
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, grpcerrors.PermissionDenied(err, "Repository write access is required.")
	}
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to configure the configuration source.")
	}
	repositoryName, err := verifyConfigurationSourceWriteAccess(ctx, app, repository, providerUserID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to configure the configuration source.")
	}
	var result *pb.FactoryConfigurationSource
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		factory, err := configurationSourceFactory(tx, organizationID, factory.ID.String())
		if err != nil {
			return err
		}
		if err := requireFactoryConfigurationAccess(tx, factory.OrganizationID); err != nil {
			return err
		}
		if err := factory.LockForUpdate(tx); err != nil {
			return err
		}
		actor, err := requireFactoryConfigurationEditor(ctx, tx, deps, factory)
		if err != nil {
			return err
		}
		currentApp, err := githubapp.Resolve(ctx, tx, deps.Encryptor)
		if err != nil {
			return err
		}
		if !currentApp.Enabled() || currentApp.ID != app.ID {
			return grpcerrors.FailedPrecondition(nil, "The GitHub App changed. Try again.")
		}
		currentProviderUserID, err := factoryVCSProviderUserID(ctx, tx, organizationID, models.ProviderGitHub)
		if err != nil {
			return err
		}
		if currentProviderUserID != providerUserID {
			return grpcerrors.PermissionDenied(nil, "The linked GitHub account changed. Try again.")
		}
		installation, err := models.FindVCSProviderInstallation(tx.Clauses(clause.Locking{Strength: "SHARE"}), models.ProviderGitHub, repository.InstallationID)
		if err != nil {
			return err
		}
		if installation.SuspendedAt != nil {
			return grpcerrors.FailedPrecondition(nil, "The GitHub installation is suspended.")
		}
		// Keep installation and repository membership stable until the source is saved.
		currentRepository, err := models.FindVCSProviderRepository(tx.Clauses(clause.Locking{Strength: "SHARE"}), models.ProviderGitHub, repository.RepositoryID)
		if err != nil {
			return err
		}
		if currentRepository.InstallationID != repository.InstallationID {
			return grpcerrors.FailedPrecondition(nil, "The GitHub repository installation changed. Try again.")
		}
		integration, err := models.FindOrCreateVCSProviderBinding(tx, factory.OrganizationID, models.ProviderGitHub, repository.InstallationID, installation.AccountLogin)
		if err != nil {
			return err
		}
		target, err := prepareFactoryConfigurationExport(tx, factory.OrganizationID, factory.ID.String(), req.GetLineId())
		if err != nil {
			return err
		}
		source, err := models.FindFactoryConfigurationSource(tx, factory.OrganizationID, factory.ID)
		previousIntegration := uuid.Nil
		if errors.Is(err, gorm.ErrRecordNotFound) {
			source = &models.FactoryConfigurationSource{OrganizationID: factory.OrganizationID, FactoryID: factory.ID}
		} else if err != nil {
			return err
		} else {
			previousIntegration = source.IntegrationID
		}
		// Do not overwrite source controls or a worker claim that changed during GitHub verification.
		if source.Generation != observed.Generation || !equalConfigurationSourceTime(source.ClaimExpiresAt, observed.ClaimExpiresAt) || !equalConfigurationSourceID(source.LatestAttemptID, observed.LatestAttemptID) {
			return grpcerrors.FailedPrecondition(nil, "The configuration source or sync attempt changed. Try again.")
		}
		source.LineID = target.line.ID
		source.IntegrationID = integration.ID
		source.InstallationID = repository.InstallationID
		source.RepositoryID = repository.RepositoryID
		source.Repository = repositoryName
		source.Branch = req.GetBranch()
		source.ManifestPath = manifestPath
		source.InitiatingUserID = &actor
		if err := source.SaveConfiguration(tx, time.Now()); err != nil {
			return err
		}
		if err := reconcileConfigurationSourceBindings(tx, previousIntegration, source.IntegrationID); err != nil {
			return err
		}
		if _, err := models.EnsureFactoryConfigurationSyncWebhook(ctx, tx, encryption.ForDB(tx, deps.Encryptor), source); err != nil {
			return err
		}
		result, err = serializeFactoryConfigurationSource(tx, source, true)
		return err
	})
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to configure the configuration source.")
	}
	return &pb.ConfigureFactoryConfigurationSourceResponse{Source: result}, nil
}

func equalConfigurationSourceID(left, right *uuid.UUID) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}

func equalConfigurationSourceTime(left, right *time.Time) bool {
	if left == nil || right == nil {
		return left == right
	}
	return left.Equal(*right)
}

func DisableFactoryConfigurationSource(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.DisableFactoryConfigurationSourceRequest) (*pb.DisableFactoryConfigurationSourceResponse, error) {
	source, err := changeFactoryConfigurationSource(ctx, deps, organizationID, req.GetFactoryId(), func(tx *gorm.DB, source *models.FactoryConfigurationSource, _ uuid.UUID) error {
		if err := source.Disable(tx, time.Now()); err != nil {
			return err
		}
		return reconcileConfigurationSourceBindings(tx, source.IntegrationID, uuid.Nil)
	})
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to disable configuration sync.")
	}
	return &pb.DisableFactoryConfigurationSourceResponse{Source: source}, nil
}

func SyncFactoryConfigurationNow(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.SyncFactoryConfigurationNowRequest) (*pb.SyncFactoryConfigurationNowResponse, error) {
	source, err := changeFactoryConfigurationSource(ctx, deps, organizationID, req.GetFactoryId(), func(tx *gorm.DB, source *models.FactoryConfigurationSource, actor uuid.UUID) error {
		if !source.Enabled {
			return grpcerrors.FailedPrecondition(nil, "Configuration sync is disabled.")
		}
		if _, err := models.EnsureFactoryConfigurationSyncWebhook(ctx, tx, encryption.ForDB(tx, deps.Encryptor), source); err != nil {
			return err
		}
		return source.Enqueue(tx, models.FactoryConfigurationSyncTriggerManual, &actor, time.Now())
	})
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to queue configuration sync.")
	}
	return &pb.SyncFactoryConfigurationNowResponse{Source: source}, nil
}

func changeFactoryConfigurationSource(ctx context.Context, deps IntakeDependencies, organizationID, factoryRef string, change func(*gorm.DB, *models.FactoryConfigurationSource, uuid.UUID) error) (*pb.FactoryConfigurationSource, error) {
	var result *pb.FactoryConfigurationSource
	err := database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		factory, err := configurationSourceFactory(tx, organizationID, factoryRef)
		if err != nil {
			return err
		}
		if err := factory.LockForUpdate(tx); err != nil {
			return err
		}
		actor, err := requireFactoryConfigurationEditor(ctx, tx, deps, factory)
		if err != nil {
			return err
		}
		source, err := models.FindFactoryConfigurationSource(tx, factory.OrganizationID, factory.ID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return grpcerrors.FailedPrecondition(nil, "A configuration source is not configured.")
		}
		if err != nil {
			return err
		}
		if err := change(tx, source, actor); err != nil {
			return err
		}
		result, err = serializeFactoryConfigurationSource(tx, source, true)
		return err
	})
	return result, err
}

func configurationSourceFactory(tx *gorm.DB, organizationID, factoryRef string) (*models.Factory, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, err
	}
	return findFactory(tx, orgID, factoryRef)
}

func verifyConfigurationSourceWriteAccess(ctx context.Context, app config.GitHubHostedAppConfig, repository *models.VCSProviderRepository, providerUserID int64) (string, error) {
	transport, err := ghinstallation.New(http.DefaultTransport, app.ID, repository.InstallationID, []byte(app.PrivateKey))
	if err != nil {
		return "", err
	}
	read := "read"
	transport.InstallationTokenOptions = &gh.InstallationTokenOptions{
		RepositoryIDs: []int64{repository.RepositoryID},
		Permissions:   &gh.InstallationPermissions{Metadata: &read},
	}
	client := gh.NewClient(&http.Client{Transport: transport, Timeout: time.Minute})
	current, _, err := client.Repositories.GetByID(ctx, repository.RepositoryID)
	if err != nil {
		return "", fmt.Errorf("verify GitHub source repository: %w", err)
	}
	owner, name, ok := strings.Cut(current.GetFullName(), "/")
	if current.GetID() != repository.RepositoryID || !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return "", grpcerrors.PermissionDenied(nil, "The GitHub repository does not match the selected source.")
	}
	options := &gh.ListCollaboratorsOptions{ListOptions: gh.ListOptions{PerPage: 100}}
	for {
		collaborators, response, err := client.Repositories.ListCollaborators(ctx, owner, name, options)
		if err != nil {
			return "", fmt.Errorf("verify GitHub repository write access: %w", err)
		}
		for _, collaborator := range collaborators {
			if collaborator.GetID() == providerUserID && collaborator.GetPermissions().GetPush() {
				return current.GetFullName(), nil
			}
		}
		if response.NextPage == 0 {
			return "", grpcerrors.PermissionDenied(nil, "Repository write access is required.")
		}
		options.Page = response.NextPage
	}
}

func requireFactoryConfigurationEditor(ctx context.Context, tx *gorm.DB, deps IntakeDependencies, factory *models.Factory) (uuid.UUID, error) {
	actor := versionOwnerID(ctx)
	if actor == uuid.Nil || deps.AuthService == nil {
		return uuid.Nil, grpcerrors.PermissionDenied(nil, "Workspace update permission is required.")
	}
	user, err := models.FindActiveUserByIDInTransaction(tx, factory.OrganizationID.String(), actor.String())
	if err != nil || user.IsManagedService() {
		return uuid.Nil, grpcerrors.PermissionDenied(err, "Workspace update permission is required.")
	}
	allowed, err := deps.AuthService.CheckOrganizationPermission(ctx, actor.String(), factory.OrganizationID.String(), "factories", "update")
	if err != nil {
		return uuid.Nil, err
	}
	if !allowed {
		return uuid.Nil, grpcerrors.PermissionDenied(nil, "Workspace update permission is required.")
	}
	return actor, nil
}

func reconcileConfigurationSourceBindings(tx *gorm.DB, previous, current uuid.UUID) error {
	ids := []uuid.UUID{}
	for _, id := range []uuid.UUID{previous, current} {
		if id == uuid.Nil || (len(ids) > 0 && ids[0] == id) {
			continue
		}
		ids = append(ids, id)
	}
	if len(ids) == 2 && ids[1].String() < ids[0].String() {
		ids[0], ids[1] = ids[1], ids[0]
	}
	for _, id := range ids {
		if err := models.RetireUnusedFactoryConfigurationSyncWebhooks(tx, id); err != nil {
			return err
		}
		if _, err := models.FindVCSProviderIntegrationBinding(tx, id); errors.Is(err, gorm.ErrRecordNotFound) {
			continue // A removed installation must not prevent disable.
		} else if err != nil {
			return err
		}
		if err := models.SyncVCSProviderBindingRepositories(tx, id, models.ProviderGitHub); err != nil {
			return err
		}
	}
	return nil
}

func loadFactoryConfigurationSourceSummary(tx *gorm.DB, factory *models.Factory, latest bool) (*pb.FactoryConfigurationSource, error) {
	source, err := models.FindFactoryConfigurationSource(tx, factory.OrganizationID, factory.ID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &pb.FactoryConfigurationSource{Status: models.FactoryConfigurationSyncStatusDisabled, WebhookStatus: "disabled"}, nil
	}
	if err != nil {
		return nil, err
	}
	return serializeFactoryConfigurationSource(tx, source, latest)
}

func loadFactoryConfigurationSourceAttempts(tx *gorm.DB, organizationID uuid.UUID, sources []models.FactoryConfigurationSource) (map[uuid.UUID]*models.FactoryConfigurationSyncAttempt, error) {
	ids := make([]uuid.UUID, 0, 3*len(sources))
	for i := range sources {
		for _, id := range []*uuid.UUID{sources[i].LatestAttemptID, sources[i].LastSuccessfulAttemptID, sources[i].DiagnosticAttemptID} {
			if id != nil {
				ids = append(ids, *id)
			}
		}
	}
	attempts, err := models.ListFactoryConfigurationSyncAttempts(tx, organizationID, ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[uuid.UUID]*models.FactoryConfigurationSyncAttempt, len(attempts))
	for i := range attempts {
		byID[attempts[i].ID] = &attempts[i]
	}
	return byID, nil
}

func serializeFactoryConfigurationSource(tx *gorm.DB, source *models.FactoryConfigurationSource, latest bool) (*pb.FactoryConfigurationSource, error) {
	attempts, err := loadFactoryConfigurationSourceAttempts(tx, source.OrganizationID, []models.FactoryConfigurationSource{*source})
	if err != nil {
		return nil, err
	}
	hooks, err := models.ListFactoryConfigurationSyncWebhooks(tx, []models.FactoryConfigurationSource{*source})
	if err != nil {
		return nil, err
	}
	return serializeFactoryConfigurationSourceWithAttempts(source, attempts, hooks[source.FactoryID], latest)
}

func serializeFactoryConfigurationSourceWithAttempts(source *models.FactoryConfigurationSource, attempts map[uuid.UUID]*models.FactoryConfigurationSyncAttempt, hook *models.Webhook, latest bool) (*pb.FactoryConfigurationSource, error) {
	result := &pb.FactoryConfigurationSource{
		Enabled: source.Enabled, Status: source.Status, Generation: source.Generation,
		Source: &pb.FactoryConfigurationSourceSnapshot{
			LineId: source.LineID.String(), IntegrationId: source.IntegrationID.String(), InstallationId: source.InstallationID,
			RepositoryId: source.RepositoryID, Repository: source.Repository, Branch: source.Branch,
			ManifestPath: source.ManifestPath, ConfiguredByUserId: serializeOptionalID(source.ConfiguredByUserID),
		},
		ServiceActorId: source.ServiceActorID.String(), LatestAttemptId: serializeOptionalID(source.LatestAttemptID),
		WebhookStatus: "disabled",
	}
	if source.Enabled {
		result.WebhookStatus = "missing"
		if hook != nil {
			result.WebhookStatus = hook.State
			result.WebhookError = hook.SetupError()
		}
	}
	attempt, err := configurationAttemptForSource(source, attempts, source.LatestAttemptID)
	if err != nil {
		return nil, err
	}
	if attempt != nil {
		result.LastAttemptAt = timestamppb.New(attempt.StartedAt)
		result.AttemptedCommit = attempt.Commit
	}
	successful, err := configurationAttemptForSource(source, attempts, source.LastSuccessfulAttemptID)
	if err != nil {
		return nil, err
	}
	if successful != nil {
		result.SuccessfulCommit = successful.Commit
		result.SuccessfulAt = configurationSourceTimestamp(successful.FinishedAt)
		if err := json.Unmarshal(successful.SourceSnapshot, &result.SuccessfulSource); err != nil {
			return nil, err
		}
	}
	diagnostic, err := configurationAttemptForSource(source, attempts, source.DiagnosticAttemptID)
	if err != nil {
		return nil, err
	}
	if diagnostic != nil {
		if err := json.Unmarshal(diagnostic.Diagnostics, &result.Diagnostics); err != nil {
			return nil, err
		}
	}
	if latest {
		result.LatestAttempt, err = serializeFactoryConfigurationSyncAttempt(attempt)
		if err != nil {
			return nil, err
		}
		result.DiagnosticAttempt, err = serializeFactoryConfigurationSyncAttempt(diagnostic)
	}
	return result, err
}

func configurationAttemptForSource(source *models.FactoryConfigurationSource, attempts map[uuid.UUID]*models.FactoryConfigurationSyncAttempt, id *uuid.UUID) (*models.FactoryConfigurationSyncAttempt, error) {
	if id == nil {
		return nil, nil
	}
	attempt := attempts[*id]
	if attempt == nil || attempt.OrganizationID != source.OrganizationID || attempt.FactoryID != source.FactoryID {
		return nil, gorm.ErrRecordNotFound
	}
	return attempt, nil
}

func serializeFactoryConfigurationSyncAttempt(attempt *models.FactoryConfigurationSyncAttempt) (*pb.FactoryConfigurationSyncAttempt, error) {
	if attempt == nil {
		return nil, nil
	}
	item := &pb.FactoryConfigurationSyncAttempt{Id: attempt.ID.String(), Generation: attempt.Generation, Trigger: attempt.Trigger, InitiatingUserId: serializeOptionalID(attempt.InitiatingUserID), Commit: attempt.Commit, Outcome: attempt.Outcome, StartedAt: timestamppb.New(attempt.StartedAt), FinishedAt: configurationSourceTimestamp(attempt.FinishedAt)}
	if err := json.Unmarshal(attempt.SourceSnapshot, &item.Source); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(attempt.Diagnostics, &item.Diagnostics); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(attempt.Changes, &item.Changes); err != nil {
		return nil, err
	}
	return item, nil
}

func configurationSourceTimestamp(value *time.Time) *timestamppb.Timestamp {
	if value == nil {
		return nil
	}
	return timestamppb.New(*value)
}

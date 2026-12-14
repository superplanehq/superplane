package workers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
	gh "github.com/google/go-github/v84/github"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/bitbucketapp"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/githubapp"
	"github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/bitbucket"
	githubcommon "github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
	"google.golang.org/grpc/codes"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const (
	factoryConfigurationSyncLease        = 5 * time.Minute
	factoryConfigurationSyncTimeout      = 4 * time.Minute
	factoryConfigurationSyncPollInterval = 2 * time.Second
	factoryConfigurationSyncConcurrency  = 8
)

type FactoryConfigurationSyncWorker struct {
	deps   factories.IntakeDependencies
	slots  chan struct{}
	jobs   sync.WaitGroup
	logger *log.Entry
}

func NewFactoryConfigurationSyncWorker(deps factories.IntakeDependencies) *FactoryConfigurationSyncWorker {
	return &FactoryConfigurationSyncWorker{deps: deps, slots: make(chan struct{}, factoryConfigurationSyncConcurrency), logger: log.WithField("worker", "FactoryConfigurationSyncWorker")}
}

func (w *FactoryConfigurationSyncWorker) Start(ctx context.Context) {
	ticker := time.NewTicker(factoryConfigurationSyncPollInterval)
	defer ticker.Stop()
	defer w.jobs.Wait()
	for {
		w.processJobs(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *FactoryConfigurationSyncWorker) processJobs(ctx context.Context) {
	for ctx.Err() == nil {
		select {
		case w.slots <- struct{}{}:
		default:
			return
		}
		claim, err := models.ClaimFactoryConfigurationSync(database.DB(ctx), time.Now(), factoryConfigurationSyncLease)
		if err != nil || claim == nil {
			<-w.slots
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				w.logger.WithError(err).Error("failed to claim workspace configuration sync")
			}
			return
		}
		w.jobs.Add(1)
		go func() {
			defer w.jobs.Done()
			defer func() { <-w.slots }()
			w.processClaim(ctx, claim)
		}()
	}
}

func (w *FactoryConfigurationSyncWorker) processClaim(parent context.Context, claim *models.FactoryConfigurationSyncClaim) {
	ctx, cancel := context.WithTimeout(parent, factoryConfigurationSyncTimeout)
	defer cancel()
	logger := w.logger.WithField("factory_id", claim.Source.FactoryID).WithField("attempt_id", claim.Attempt.ID)
	messages.PublishFactoryConfigurationSourceUpdated(claim.Source.FactoryID)
	commit, bundle, err := w.load(ctx, claim)
	if parent.Err() != nil {
		return
	}
	if commit != "" {
		if saveErr := claim.SetCommit(database.DB(parent), commit); saveErr != nil {
			if errors.Is(saveErr, models.ErrFactoryConfigurationClaimExpired) {
				return
			}
			err = saveErr
		}
	}
	var diagnostics []*pb.FactoryConfigurationDiagnostic
	if err == nil {
		diagnostics, err = w.apply(ctx, claim, bundle, commit)
	}
	if err == nil || parent.Err() != nil || errors.Is(err, models.ErrFactoryConfigurationClaimExpired) {
		return
	}
	if len(diagnostics) == 0 {
		diagnostics = []*pb.FactoryConfigurationDiagnostic{configurationSyncDiagnostic(err, claim.Source.ManifestPath, claim.Attempt.ID.String())}
	}
	encoded, encodeErr := json.Marshal(diagnostics)
	if encodeErr != nil {
		logger.WithError(encodeErr).Error("failed to encode workspace configuration diagnostics")
		return
	}
	var retryAt *time.Time
	if configurationSyncRetryable(err) {
		next := time.Now().Add(vcsProviderRetryDelay(claim.Source.RetryCount))
		retryAt = &next
	}
	recordContext, stop := context.WithTimeout(context.WithoutCancel(parent), 10*time.Second)
	defer stop()
	failErr := claim.Fail(database.DB(recordContext), commit, datatypes.JSON(encoded), retryAt, time.Now())
	if failErr == nil {
		messages.PublishFactoryConfigurationSourceUpdated(claim.Source.FactoryID)
	} else if !errors.Is(failErr, models.ErrFactoryConfigurationClaimExpired) {
		logger.WithError(failErr).Error("failed to record workspace configuration failure")
	}
	if code, _, ok := grpcerrors.HandlerStatus(err); ok && code == codes.Internal {
		logger = logger.WithField("cause", errors.Unwrap(err))
	}
	logger.WithError(err).WithField("retry_at", retryAt).Warn("workspace configuration sync failed")
}

func (w *FactoryConfigurationSyncWorker) load(ctx context.Context, claim *models.FactoryConfigurationSyncClaim) (string, *workspaceconfig.Bundle, error) {
	if claim.Source.ProviderName() == models.ProviderGitHub {
		client, repository, err := w.client(ctx, claim)
		if err != nil {
			return "", nil, err
		}
		return workspaceconfig.LoadGitHubConfiguration(ctx, client, repository, claim.Source.Branch, claim.Source.ManifestPath)
	}
	if claim.Source.ProviderName() != models.ProviderBitbucket {
		return "", nil, models.ErrFactoryConfigurationSourceUnavailable
	}
	if err := factories.ValidateConfigurationSourceAccess(ctx, database.DB(ctx), &claim.Source); err != nil {
		return "", nil, err
	}
	var repository string
	err := database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		source, err := claim.LockCurrent(tx, time.Now())
		if err != nil {
			return err
		}
		if err := source.ValidateAccess(tx); err != nil {
			return err
		}
		installation, err := models.FindBitbucketForgeInstallation(tx, source.InstallationExternalID)
		if err != nil {
			return err
		}
		repository = "{" + installation.WorkspaceUUID + "}/{" + source.RepositoryExternalID + "}"
		return nil
	})
	if err != nil {
		return "", nil, err
	}
	token, _, err := bitbucketapp.CurrentSystemToken(claim.Source.InstallationExternalID)
	if err != nil {
		return "", nil, models.ErrFactoryConfigurationSourceUnavailable
	}
	client := &bitbucket.Client{AuthType: bitbucket.AuthTypeForgeApp, Token: token, HTTP: &http.Client{Timeout: time.Minute}}
	return workspaceconfig.LoadBitbucketConfiguration(ctx, client, repository, claim.Source.Branch, claim.Source.ManifestPath)
}

func (w *FactoryConfigurationSyncWorker) client(ctx context.Context, claim *models.FactoryConfigurationSyncClaim) (*gh.Client, string, error) {
	var app config.GitHubHostedAppConfig
	err := database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		source, err := claim.LockCurrent(tx, time.Now())
		if err != nil {
			return err
		}
		if err := source.ValidateAccess(tx); err != nil {
			return err
		}
		app, err = githubapp.Resolve(ctx, tx, w.deps.Encryptor)
		return err
	})
	if err != nil {
		return nil, "", err
	}
	if !app.Enabled() {
		return nil, "", models.ErrFactoryConfigurationSourceUnavailable
	}
	transport, err := ghinstallation.New(http.DefaultTransport, app.ID, claim.Source.InstallationID, []byte(app.PrivateKey))
	if err != nil {
		return nil, "", errors.Join(models.ErrFactoryConfigurationSourceUnavailable, err)
	}
	// A source grant never authorizes another repository in the installation.
	read := "read"
	transport.InstallationTokenOptions = &gh.InstallationTokenOptions{
		RepositoryIDs: []int64{claim.Source.RepositoryID},
		Permissions:   &gh.InstallationPermissions{Contents: &read, Metadata: &read},
	}
	client := gh.NewClient(&http.Client{Transport: transport, Timeout: time.Minute})
	// Repository names can change while the verified installation and repository ID stay valid.
	repository, _, err := client.Repositories.GetByID(ctx, claim.Source.RepositoryID)
	if err != nil {
		return nil, "", err
	}
	if repository.GetID() != claim.Source.RepositoryID || repository.GetFullName() == "" {
		return nil, "", fmt.Errorf("%w: GitHub returned a different source repository", models.ErrFactoryConfigurationSourceUnavailable)
	}
	return client, repository.GetFullName(), nil
}

func (w *FactoryConfigurationSyncWorker) apply(ctx context.Context, claim *models.FactoryConfigurationSyncClaim, loaded *workspaceconfig.Bundle, commit string) ([]*pb.FactoryConfigurationDiagnostic, error) {
	bundle := &pb.FactoryConfigurationBundle{ManifestPath: loaded.ManifestPath}
	for _, file := range loaded.Files {
		bundle.Files = append(bundle.Files, &pb.FactoryConfigurationFile{Path: file.Path, Content: file.Content})
	}
	actorContext := authentication.SetUserIdInMetadata(ctx, claim.Source.ServiceActorID.String())
	for range 3 {
		plan, err := factories.PlanFactoryConfiguration(actorContext, w.deps, claim.Source.OrganizationID.String(), &pb.PlanFactoryConfigurationRequest{FactoryId: claim.Source.FactoryID.String(), LineId: claim.Source.LineID.String(), Bundle: bundle})
		if err != nil {
			return nil, err
		}
		if len(plan.Diagnostics) > 0 {
			return plan.Diagnostics, grpcerrors.InvalidArgument(nil, "The workspace configuration is invalid.")
		}
		_, err = factories.ApplyFactoryConfigurationSync(actorContext, w.deps, claim, bundle, plan.BaseStateToken, commit)
		if errors.Is(err, factories.ErrFactoryConfigurationStalePlan) {
			continue
		}
		return nil, err
	}
	return nil, factories.ErrFactoryConfigurationStalePlan
}

func configurationSyncDiagnostic(err error, manifestPath, attemptID string) *pb.FactoryConfigurationDiagnostic {
	diagnostic := &pb.FactoryConfigurationDiagnostic{Path: manifestPath, Field: "$"}
	var loadError *workspaceconfig.LoadError
	if errors.As(err, &loadError) {
		diagnostic.Path = loadError.Path
		diagnostic.Line = loadError.Line
		diagnostic.Column = loadError.Column
		diagnostic.Message = loadError.Cause.Error()
		var field *workspaceconfig.SettingsFieldError
		if errors.As(loadError, &field) {
			diagnostic.Field = field.Field
			diagnostic.Message = field.Message
		}
		return diagnostic
	}
	if errors.Is(err, models.ErrFactoryConfigurationSourceUnavailable) {
		diagnostic.Message = "The repository source is unavailable. Check its connection and repository access."
		return diagnostic
	}
	if code, message, ok := grpcerrors.HandlerStatus(err); ok && code != codes.Internal && code != codes.Unknown {
		diagnostic.Message = message
		return diagnostic
	}
	if status := configurationSyncStatusCode(err); status >= http.StatusBadRequest && status < http.StatusInternalServerError {
		diagnostic.Message = "The provider could not load the configured source. Check the repository, branch, path, and app access."
		return diagnostic
	}
	diagnostic.Message = fmt.Sprintf("SuperPlane could not sync the workspace configuration. Select Sync now to try again. "+
		"If the error continues, give support sync attempt ID %s.", attemptID)
	return diagnostic
}

func configurationSyncRetryable(err error) bool {
	if errors.Is(err, factories.ErrFactoryConfigurationStalePlan) {
		return true
	}
	if errors.Is(err, models.ErrFactoryConfigurationSourceUnavailable) || errors.Is(err, models.ErrFactoryConfigurationClaimExpired) {
		return false
	}
	var loadError *workspaceconfig.LoadError
	if errors.As(err, &loadError) {
		return false
	}
	var rateLimit *gh.RateLimitError
	var abuseLimit *gh.AbuseRateLimitError
	if errors.As(err, &rateLimit) || errors.As(err, &abuseLimit) {
		return true
	}
	if status := configurationSyncStatusCode(err); status != 0 {
		return status == http.StatusTooManyRequests || status >= http.StatusInternalServerError
	}
	switch grpcerrors.Code(err) {
	case codes.InvalidArgument, codes.FailedPrecondition, codes.PermissionDenied, codes.NotFound, codes.AlreadyExists, codes.Unauthenticated:
		return false
	default:
		return true
	}
}

func configurationSyncStatusCode(err error) int {
	var api *bitbucket.APIError
	if errors.As(err, &api) {
		return api.StatusCode
	}
	return githubcommon.StatusCode(err)
}

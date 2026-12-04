package factories

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/bitbucketapp"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/githubapp"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/bitbucket"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type configurationSourceRepositorySelection struct {
	source              models.FactoryConfigurationSource
	appID               int64
	bitbucketRepository *bitbucket.VisibleRepository
	bitbucketAccount    string
}

func selectConfigurationSourceRepository(ctx context.Context, db *gorm.DB, deps IntakeDependencies, organizationID string, req *pb.ConfigureFactoryConfigurationSourceRequest) (*configurationSourceRepositorySelection, error) {
	provider := req.GetProvider()
	if provider == "" {
		provider = models.ProviderGitHub
	}
	if provider == models.ProviderBitbucket {
		if !config.LoadBitbucketForgeAppConfig().Enabled() {
			return nil, grpcerrors.FailedPrecondition(nil, "The Bitbucket App is not configured.")
		}
		account, err := linkedBitbucketAccountID(ctx, db, organizationID)
		if err != nil {
			return nil, err
		}
		repository, err := findVisibleBitbucketRepository(ctx, db, account, req.GetRepository())
		if err != nil {
			return nil, err
		}
		if repository == nil {
			return nil, grpcerrors.PermissionDenied(nil, "Repository is not accessible.")
		}
		return &configurationSourceRepositorySelection{
			source: models.FactoryConfigurationSource{
				Provider: provider, Repository: repository.FullName,
				RepositoryExternalID: repository.UUID, InstallationExternalID: repository.InstallationID,
			},
			bitbucketRepository: repository,
			bitbucketAccount:    account,
		}, nil
	}
	if provider != models.ProviderGitHub {
		return nil, grpcerrors.InvalidArgument(nil, "Select GitHub or Bitbucket as the source provider.")
	}
	if req.GetRepositoryId() <= 0 {
		return nil, grpcerrors.InvalidArgument(nil, "Repository ID is required.")
	}
	app, err := githubapp.Resolve(ctx, db, deps.Encryptor)
	if err != nil {
		return nil, err
	}
	if !app.Enabled() {
		return nil, grpcerrors.FailedPrecondition(nil, "The GitHub App is not configured.")
	}
	repository, err := findGitHubCatalogRepository(ctx, db, organizationID, req.GetRepositoryId())
	if err != nil {
		return nil, err
	}
	return &configurationSourceRepositorySelection{source: models.FactoryConfigurationSource{Provider: provider, Repository: repository.FullName, RepositoryID: repository.RepositoryID, InstallationID: repository.InstallationID}, appID: app.ID}, nil
}

func bindConfigurationSourceRepository(ctx context.Context, tx *gorm.DB, deps IntakeDependencies, organizationID uuid.UUID, selection *configurationSourceRepositorySelection) (*models.Integration, *models.FactoryConfigurationSource, error) {
	source := selection.source
	locked := tx.Clauses(clause.Locking{Strength: "SHARE"}).Session(&gorm.Session{})
	if source.ProviderName() == models.ProviderBitbucket {
		account, err := linkedBitbucketAccountID(ctx, locked, organizationID.String())
		if err != nil {
			return nil, nil, err
		}
		repository := selection.bitbucketRepository
		if account != selection.bitbucketAccount || repository == nil || repository.UUID != source.RepositoryExternalID || repository.InstallationID != source.InstallationExternalID {
			return nil, nil, grpcerrors.PermissionDenied(nil, "Repository is not accessible.")
		}
		installation, err := models.FindBitbucketForgeInstallation(locked, source.InstallationExternalID)
		if err != nil {
			return nil, nil, configurationSourceRepositoryError(err)
		}
		if installation.Stale(time.Now()) {
			return nil, nil, grpcerrors.FailedPrecondition(nil, "Reconnect Bitbucket before configuring sync.")
		}
		integration, err := models.FindOrCreateBitbucketForgeIntegration(tx, organizationID, repository.InstallationID, repository.WorkspaceSlug)
		if err != nil {
			return nil, nil, err
		}
		if integration.State != models.IntegrationStateReady {
			return nil, nil, grpcerrors.FailedPrecondition(nil, "The Bitbucket connection is not ready.")
		}
		return integration, &source, nil
	}
	app, err := githubapp.Resolve(ctx, tx, deps.Encryptor)
	if err != nil {
		return nil, nil, err
	}
	if !app.Enabled() || app.ID != selection.appID {
		return nil, nil, grpcerrors.FailedPrecondition(nil, "The GitHub App changed. Try again.")
	}
	installation, err := models.FindVCSProviderInstallation(locked, source.ProviderName(), source.InstallationID)
	if err != nil {
		return nil, nil, configurationSourceRepositoryError(err)
	}
	repository, err := models.FindVCSProviderRepository(locked, source.ProviderName(), source.RepositoryID)
	if err != nil {
		return nil, nil, configurationSourceRepositoryError(err)
	}
	if _, err := findGitHubCatalogRepository(ctx, tx, organizationID.String(), source.RepositoryID); err != nil {
		return nil, nil, configurationSourceRepositoryError(err)
	}
	if repository.InstallationID != source.InstallationID {
		return nil, nil, grpcerrors.FailedPrecondition(nil, "The repository installation changed. Try again.")
	}
	source.Repository = repository.FullName
	integration, err := models.FindOrCreateVCSProviderBinding(tx, organizationID, source.ProviderName(), source.InstallationID, installation.AccountLogin)
	return integration, &source, err
}

// ValidateConfigurationSourceAccess rechecks the configuring account's live
// Bitbucket grant outside a transaction. Callers must recheck the current claim
// and local source access inside the write transaction.
func ValidateConfigurationSourceAccess(ctx context.Context, db *gorm.DB, source *models.FactoryConfigurationSource) error {
	if err := source.ValidateAccess(db); err != nil {
		return err
	}
	if source.ProviderName() != models.ProviderBitbucket {
		return nil
	}
	editorContext := authentication.SetUserIdInMetadata(ctx, source.ConfiguredByUserID.String())
	account, err := linkedBitbucketAccountID(editorContext, db, source.OrganizationID.String())
	if err != nil {
		return fmt.Errorf("%w: Bitbucket account access was removed", models.ErrFactoryConfigurationSourceUnavailable)
	}
	installation, err := models.FindBitbucketForgeInstallation(db, source.InstallationExternalID)
	if err != nil {
		return err
	}
	installations := []bitbucket.InstallationRef{{
		ID: installation.InstallationID, WorkspaceUUID: installation.WorkspaceUUID, WorkspaceSlug: installation.WorkspaceSlug,
	}}
	repositories, err := bitbucket.CurrentDirectory().RepositoriesVisibleTo(ctx, account, installations, func(id string) (string, error) {
		token, _, err := bitbucketapp.CurrentSystemToken(id)
		return token, err
	})
	if err != nil {
		return err
	}
	for _, repository := range repositories {
		if repository.InstallationID == source.InstallationExternalID && strings.EqualFold(repository.UUID, source.RepositoryExternalID) {
			return nil
		}
	}
	return fmt.Errorf("%w: Bitbucket repository access was removed", models.ErrFactoryConfigurationSourceUnavailable)
}

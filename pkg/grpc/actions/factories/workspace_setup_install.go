package factories

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/blob"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	github "github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func checkWorkspaceSetupBilling(tx *gorm.DB, organization *models.Organization) error {
	if !billing.Enabled() {
		return nil
	}
	err := billing.AssertOrganizationPlanAllowsRuns(tx, organization.ID)
	if err == nil {
		err = billing.AssertOrganizationPaymentMethod(tx, organization.ID)
	}
	if err == nil {
		return nil
	}
	var message string
	switch {
	case errors.Is(err, billing.ErrPaymentMethodRequired):
		message = "Add a payment method before you create a workspace."
	case errors.Is(err, billing.ErrHostedSubscriptionRequired), errors.Is(err, billing.ErrHostedPaymentPastDue), errors.Is(err, billing.ErrHostedSubscriptionPaused):
		message = models.SuperPlaneRunnerReadinessMessage(err)
	default:
		return err
	}
	billingURL := fmt.Sprintf("%s/%s/organization/billing", blob.PublicBaseURL(), organization.Slug)
	return grpcerrors.FailedPrecondition(err, fmt.Sprintf("%s Open %s", message, billingURL))
}

func configureWorkspaceSetupFactory(ctx context.Context, tx *gorm.DB, deps IntakeDependencies, caller *workspaceSetupCaller, plan *workspaceSetupPlan, draft *models.Factory) (*models.Factory, error) {
	org, repository := caller.organization.ID, plan.repository
	integration, err := repository.bind(ctx, tx, deps, org)
	if err != nil {
		return nil, err
	}
	factory, err := allocateWorkspaceSetupFactory(tx, org, plan.WorkspaceName, draft)
	if err != nil {
		return nil, err
	}
	integrationID := integration.ID.String()
	provider := integration.AppName
	repositoryID := repository.enterpriseRepositoryID
	var externalID string
	if repository.github != nil {
		repositoryID = repository.github.RepositoryID
	}
	if repository.bitbucket != nil {
		externalID = repository.bitbucket.source.RepositoryExternalID
	}
	issues := models.FactoryOnboardingIssuesSourceSkip
	awaiting := true
	settings := plan.source.settings(caller.user)
	settings.AppRepository = &plan.Repository
	settings.AppRepositoryID = &repositoryID
	settings.AppRepositoryExternalID = &externalID
	settings.BacklogRepository, settings.BacklogRepositoryID = &plan.Repository, &repositoryID
	settings.VCSIntegrationID, settings.VCSProvider, settings.DefaultBranch = &integrationID, &provider, &plan.Branch
	settings.IssuesSource, settings.AwaitingFirstApply = &issues, &awaiting
	if err := factory.UpdateOnboarding(tx, settings); err != nil {
		return nil, err
	}
	if repository.github != nil {
		if err := syncFactoryVCSProviderBindings(tx, provider, "", integration.ID); err != nil {
			return nil, err
		}
	}
	return factory, nil
}

func allocateWorkspaceSetupFactory(tx *gorm.DB, org uuid.UUID, name string, draft *models.Factory) (*models.Factory, error) {
	if draft == nil {
		return models.CreateFactory(tx, org, name, "", "")
	}
	key := draft.Key
	if key != models.GenerateFactoryKeyFromName(name) {
		var err error
		key, err = models.GenerateUniqueFactoryKey(tx, org, name)
		if err != nil {
			return nil, err
		}
	}
	if err := draft.Update(tx, &name, nil, &key); err != nil {
		return nil, err
	}
	return draft, nil
}

func (r *workspaceSetupRepository) bind(ctx context.Context, tx *gorm.DB, deps IntakeDependencies, org uuid.UUID) (*models.Integration, error) {
	if r.github != nil {
		return bindWorkspaceSetupRepository(ctx, tx, deps, org, r.github)
	}
	if r.bitbucket != nil {
		integration, _, err := bindConfigurationSourceRepository(ctx, tx, deps, org, r.bitbucket)
		return integration, err
	}
	// Lock the connection against edits and new secret rows (which reference it).
	locked := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"})
	integration, err := models.FindIntegrationInTransaction(locked, org, r.enterprise.ID)
	if err != nil {
		return nil, workspaceSetupCredentialLockError(workspaceSetupRepositoryError(err))
	}
	if !sameWorkspaceSetupEnterpriseConnection(r.enterprise, integration) {
		return nil, workspaceSetupEnterpriseConnectionChanged()
	}
	secrets, err := models.ListIntegrationSecretsInTransaction(tx.Clauses(clause.Locking{Strength: "SHARE", Options: "NOWAIT"}).Order("id"), integration.ID)
	if err != nil {
		return nil, workspaceSetupCredentialLockError(err)
	}
	if !sameWorkspaceSetupSecrets(r.enterpriseSecrets, secrets) {
		return nil, workspaceSetupEnterpriseConnectionChanged()
	}
	return integration, nil
}

func sameWorkspaceSetupSecrets(checked, current []models.IntegrationSecret) bool {
	return slices.EqualFunc(checked, current, func(a, b models.IntegrationSecret) bool {
		return a.ID == b.ID && a.Name == b.Name && bytes.Equal(a.Value, b.Value)
	})
}

func workspaceSetupCredentialLockError(err error) error {
	var lock *pgconn.PgError
	if errors.As(err, &lock) && lock.Code == "55P03" {
		return grpcerrors.Conflict(err, "The GitHub Enterprise credentials are busy. Try to create the workspace again.")
	}
	return err
}

func sameWorkspaceSetupEnterpriseConnection(checked, current *models.Integration) bool {
	return current.AppName == models.ProviderGitHub && current.State == models.IntegrationStateReady &&
		checked.IsLegacy() == current.IsLegacy() &&
		reflect.DeepEqual(checked.Properties, current.Properties) &&
		reflect.DeepEqual(checked.Configuration.Data(), current.Configuration.Data()) &&
		reflect.DeepEqual(checked.Metadata.Data(), current.Metadata.Data())
}

func workspaceSetupEnterpriseConnectionChanged() error {
	return grpcerrors.FailedPrecondition(nil, "The GitHub Enterprise connection changed. Review the workspace setup again.")
}

func (r *workspaceSetupRepository) checkBitbucketAccess(ctx context.Context, db *gorm.DB) error {
	if r.bitbucket == nil {
		return nil
	}
	source := r.bitbucket.source
	installation, err := models.FindBitbucketForgeInstallation(db, source.InstallationExternalID)
	if err != nil {
		return workspaceSetupRepositoryError(err)
	}
	repository, err := checkWorkspaceSetupBitbucketRepository(ctx, *installation, r.bitbucket.bitbucketAccount, source.Repository)
	if err != nil {
		return bitbucketSetupAccessError(err)
	}
	if repository == nil {
		return workspaceSetupRepositoryError(gorm.ErrRecordNotFound)
	}
	if repository.UUID != source.RepositoryExternalID {
		return grpcerrors.FailedPrecondition(nil, "The Bitbucket repository changed. Review the workspace setup again.")
	}
	return nil
}

func (r *workspaceSetupRepository) checkEnterpriseAccess(ctx context.Context, db *gorm.DB, deps IntakeDependencies) error {
	if r.enterprise == nil {
		return nil
	}
	// Load the client and the credentials it uses from one database snapshot.
	// End the transaction before making the network request.
	var client *github.Client
	err := db.Transaction(func(tx *gorm.DB) error {
		integration, err := models.FindIntegrationInTransaction(tx, r.enterprise.OrganizationID, r.enterprise.ID)
		if err != nil {
			return workspaceSetupRepositoryError(err)
		}
		if !sameWorkspaceSetupEnterpriseConnection(r.enterprise, integration) {
			return workspaceSetupEnterpriseConnectionChanged()
		}
		r.enterpriseSecrets, err = models.ListIntegrationSecretsInTransaction(tx.Order("id"), integration.ID)
		if err != nil {
			return err
		}
		client, err = newIntakeGitHubClient(deps, tx, integration)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return err
	}
	return r.verifyEnterpriseRepository(ctx, client)
}

func (r *workspaceSetupRepository) verifyEnterpriseRepository(ctx context.Context, client *github.Client) error {
	repository, err := client.FindRepositoryInScope(ctx, r.name)
	if err != nil {
		switch github.StatusCode(err) {
		case http.StatusNotFound, http.StatusUnauthorized, http.StatusForbidden:
			return grpcerrors.FailedPrecondition(err, "The GitHub Enterprise connection no longer has access to the repository. Review the workspace setup again.")
		}
		return err
	}
	if repository == nil {
		return grpcerrors.FailedPrecondition(nil, "The GitHub Enterprise connection no longer has access to the repository. Review the workspace setup again.")
	}
	if r.enterpriseRepositoryID == 0 || repository.GetID() != r.enterpriseRepositoryID {
		return grpcerrors.FailedPrecondition(nil, "The GitHub Enterprise repository changed. Review the workspace setup again.")
	}
	return nil
}

func bindWorkspaceSetupRepository(ctx context.Context, tx *gorm.DB, deps IntakeDependencies, org uuid.UUID, reviewed *models.GrantedVCSProviderRepository) (*models.Integration, error) {
	repository, err := findWorkspaceSetupRepository(ctx, tx, org, reviewed.RepositoryID, reviewed.FullName)
	if err != nil {
		return nil, workspaceSetupRepositoryError(err)
	}
	if repository.InstallationID != reviewed.InstallationID || !strings.EqualFold(repository.FullName, reviewed.FullName) {
		return nil, grpcerrors.FailedPrecondition(nil, "The GitHub repository installation changed. Review the workspace setup again.")
	}
	if repository.IntegrationID != uuid.Nil {
		repository, err = models.LockOrganizationTaskRepository(tx, org, repository)
		if err != nil {
			return nil, workspaceSetupRepositoryError(err)
		}
		integration, err := models.FindIntegrationInTransaction(tx, org, repository.IntegrationID)
		return integration, workspaceSetupRepositoryError(err)
	}

	selection, err := selectConfigurationSourceRepository(ctx, tx, deps, org.String(), &pb.ConfigureFactoryConfigurationSourceRequest{RepositoryId: repository.RepositoryID})
	if err != nil {
		return nil, workspaceSetupRepositoryError(err)
	}
	if selection.source.InstallationID != repository.InstallationID || selection.source.Repository != repository.FullName {
		return nil, grpcerrors.FailedPrecondition(nil, "The GitHub repository installation changed. Review the workspace setup again.")
	}
	integration, _, err := bindConfigurationSourceRepository(ctx, tx, deps, org, selection)
	return integration, err
}

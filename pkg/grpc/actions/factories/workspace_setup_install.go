package factories

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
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
	var repositoryID int64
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
	locked := tx.Clauses(clause.Locking{Strength: "SHARE"})
	integration, err := models.FindIntegrationInTransaction(locked, org, r.enterprise.ID)
	if err != nil {
		return nil, workspaceSetupRepositoryError(err)
	}
	if integration.AppName != models.ProviderGitHub || integration.State != models.IntegrationStateReady || github.HostFromModel(integration) != github.HostFromModel(r.enterprise) {
		return nil, grpcerrors.FailedPrecondition(nil, "The GitHub Enterprise connection changed. Review the workspace setup again.")
	}
	client, err := newIntakeGitHubClient(deps, tx, integration)
	if err != nil {
		return nil, err
	}
	if err := r.verifyEnterpriseRepository(ctx, client); err != nil {
		return nil, err
	}
	return integration, nil
}

func (r *workspaceSetupRepository) verifyEnterpriseRepository(ctx context.Context, client *github.Client) error {
	repository, _, err := client.GetRepository(ctx, r.name)
	if err != nil {
		switch github.StatusCode(err) {
		case http.StatusNotFound, http.StatusUnauthorized, http.StatusForbidden:
			return grpcerrors.FailedPrecondition(err, "The GitHub Enterprise connection no longer has access to the repository. Review the workspace setup again.")
		}
		return err
	}
	if r.enterpriseRepositoryID == 0 || repository.GetID() != r.enterpriseRepositoryID || !strings.EqualFold(repository.GetFullName(), r.name) {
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

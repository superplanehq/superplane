package factories

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/blob"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/gorm"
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

func createWorkspaceSetupFactory(ctx context.Context, tx *gorm.DB, deps IntakeDependencies, org uuid.UUID, repository *models.GrantedVCSProviderRepository, plan *pb.WorkspaceSetupResult) (*models.Factory, error) {
	integration, err := bindWorkspaceSetupRepository(ctx, tx, deps, org, repository)
	if err != nil {
		return nil, err
	}
	factory, err := models.CreateFactory(tx, org, plan.WorkspaceName, "", "")
	if err != nil {
		return nil, err
	}
	integrationID := integration.ID.String()
	provider := models.ProviderGitHub
	issues := models.FactoryOnboardingIssuesSourceSkip
	awaiting := true
	if err := factory.UpdateOnboarding(tx, models.FactoryOnboardingPatch{
		AppRepository: &plan.Repository, AppRepositoryID: &repository.RepositoryID,
		BacklogRepository: &plan.Repository, BacklogRepositoryID: &repository.RepositoryID,
		VCSIntegrationID: &integrationID, VCSProvider: &provider, DefaultBranch: &plan.Branch,
		IssuesSource: &issues, AwaitingFirstApply: &awaiting,
	}); err != nil {
		return nil, err
	}
	if err := syncFactoryVCSProviderBindings(tx, models.ProviderGitHub, "", integration.ID); err != nil {
		return nil, err
	}
	return factory, nil
}

func bindWorkspaceSetupRepository(ctx context.Context, tx *gorm.DB, deps IntakeDependencies, org uuid.UUID, reviewed *models.GrantedVCSProviderRepository) (*models.Integration, error) {
	repository, err := findWorkspaceSetupRepository(ctx, tx, org, reviewed.RepositoryID, reviewed.FullName)
	if err != nil {
		return nil, configurationSourceRepositoryError(err)
	}
	if repository.InstallationID != reviewed.InstallationID || !strings.EqualFold(repository.FullName, reviewed.FullName) {
		return nil, grpcerrors.FailedPrecondition(nil, "The GitHub repository installation changed. Review the workspace setup again.")
	}
	if repository.IntegrationID != uuid.Nil {
		repository, err = models.LockOrganizationTaskRepository(tx, org, repository)
		if err != nil {
			return nil, configurationSourceRepositoryError(err)
		}
		integration, err := models.FindIntegrationInTransaction(tx, org, repository.IntegrationID)
		return integration, configurationSourceRepositoryError(err)
	}

	selection, err := selectConfigurationSourceRepository(ctx, tx, deps, org.String(), &pb.ConfigureFactoryConfigurationSourceRequest{RepositoryId: repository.RepositoryID})
	if err != nil {
		return nil, configurationSourceRepositoryError(err)
	}
	if selection.source.InstallationID != repository.InstallationID || selection.source.Repository != repository.FullName {
		return nil, grpcerrors.FailedPrecondition(nil, "The GitHub repository installation changed. Review the workspace setup again.")
	}
	integration, _, err := bindConfigurationSourceRepository(ctx, tx, deps, org, selection)
	return integration, err
}

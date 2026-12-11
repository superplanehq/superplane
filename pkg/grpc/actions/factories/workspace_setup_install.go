package factories

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/encryption"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/gorm"
)

func installWorkspaceSetup(ctx context.Context, tx *gorm.DB, deps IntakeDependencies, setup *models.WorkspaceSetup, plan *pb.WorkspaceSetupResult) ([]func(), error) {
	bundle := &pb.FactoryConfigurationBundle{ManifestPath: plan.ManifestPath}
	for _, f := range plan.Files {
		bundle.Files = append(bundle.Files, &pb.FactoryConfigurationFile{Path: f.Path, Content: f.After})
	}
	manifest, diagnostic := parseFactoryConfigurationBundle(bundle)
	if diagnostic != nil {
		return nil, grpcerrors.InvalidArgument(nil, fmt.Sprintf("%s: %s", diagnostic.Path, diagnostic.Message))
	}
	if billing.Enabled() {
		if err := billing.AssertOrganizationPlanAllowsRuns(tx, setup.OrganizationID); err != nil {
			return nil, err
		}
		if err := billing.AssertOrganizationPaymentMethod(tx, setup.OrganizationID); err != nil {
			return nil, err
		}
	}
	// The model derives short workspace keys from the factory name. Serialize
	// competing template installations before taking repository binding locks.
	if err := models.LockWorkspaceSetupAllocation(tx, setup.OrganizationID.String()+"/factory-key"); err != nil {
		return nil, err
	}
	integration, source, err := bindWorkspaceSetupRepository(ctx, tx, deps, setup, plan.Repository)
	if err != nil {
		return nil, err
	}
	factory, err := models.CreateFactory(tx, setup.OrganizationID, manifest.Name, "", "")
	if err != nil {
		return nil, err
	}
	integrationID := integration.ID.String()
	harness, agentID, err := setupAgentSettings(tx, factory)
	if err != nil {
		return nil, err
	}
	issues := models.FactoryOnboardingIssuesSourceSkip
	patch := models.FactoryOnboardingPatch{
		AppRepository: &plan.Repository, AppRepositoryID: &setup.RepositoryID,
		BacklogRepository: &plan.Repository, BacklogRepositoryID: &setup.RepositoryID,
		VCSIntegrationID: &integrationID, DefaultBranch: &plan.Branch,
		AgentHarness: &harness, AgentIntegrationID: &agentID, IssuesSource: &issues,
	}
	if err := factory.UpdateOnboarding(tx, patch); err != nil {
		return nil, err
	}
	if err := syncFactoryVCSProviderBindings(tx, models.ProviderGitHub, "", integration.ID); err != nil {
		return nil, err
	}

	line, err := setupFactoryLine(ctx, tx, deps, factory, manifest, integration)
	if err != nil {
		return nil, err
	}
	lineID := line.ID.String()
	completion := models.FactoryOnboardingPatch{ProvisionedLineID: &lineID}
	if len(line.Steps) > 0 {
		appID := line.Steps[0].AppID.String()
		completion.ProvisionedAppID = &appID
	}
	if err := factory.CompleteTemplateOnboarding(tx, completion); err != nil {
		return nil, err
	}
	target, err := prepareFactoryConfigurationExport(tx, setup.OrganizationID, factory.ID.String(), lineID)
	if err != nil {
		return nil, err
	}
	application := factoryConfigurationApplication{target: target, actor: setup.UserID, bundle: bundle}
	manifest, err = application.validatedManifest(ctx, tx, deps)
	if err != nil {
		return nil, err
	}
	_, notifications, err := application.applyManifest(ctx, tx, deps, manifest)
	if err != nil {
		return nil, err
	}
	if plan.Sync {
		source.FactoryID = factory.ID
		source.OrganizationID = factory.OrganizationID
		source.LineID = line.ID
		source.IntegrationID = integration.ID
		source.Branch = plan.Branch
		source.ManifestPath = plan.ManifestPath
		source.InitiatingUserID = &setup.UserID
		if err := source.SaveConfiguration(tx, time.Now()); err != nil {
			return nil, err
		}
		if err := reconcileConfigurationSourceBindings(tx, uuid.Nil, integration.ID); err != nil {
			return nil, err
		}
		if _, err := models.EnsureFactoryConfigurationSyncWebhook(ctx, tx, encryption.ForDB(tx, deps.Encryptor), source); err != nil {
			return nil, err
		}
		plan.SyncState = source.Status
	}
	if err := ensureFactoryMergeabilityWebhook(ctx, tx, deps, factory); err != nil {
		return nil, err
	}
	plan.FactoryId = factory.ID.String()
	plan.WorkspaceKey = factory.Key
	return notifications, nil
}

func bindWorkspaceSetupRepository(ctx context.Context, tx *gorm.DB, deps IntakeDependencies, setup *models.WorkspaceSetup, name string) (*models.Integration, *models.FactoryConfigurationSource, error) {
	repository, err := findWorkspaceSetupRepository(ctx, tx, setup.OrganizationID, setup.RepositoryID, name)
	if err != nil {
		return nil, nil, configurationSourceRepositoryError(err)
	}
	if repository.IntegrationID != uuid.Nil {
		repository, err = models.LockOrganizationTaskRepository(tx, setup.OrganizationID, repository)
		if err != nil {
			return nil, nil, configurationSourceRepositoryError(err)
		}
	}
	if repository.InstallationID != setup.InstallationID || repository.FullName != name {
		return nil, nil, grpcerrors.FailedPrecondition(nil, "The GitHub repository installation changed. Preview a new setup.")
	}
	if repository.IntegrationID != uuid.Nil {
		integration, err := models.FindIntegrationInTransaction(tx, setup.OrganizationID, repository.IntegrationID)
		if err != nil {
			return nil, nil, configurationSourceRepositoryError(err)
		}
		source := &models.FactoryConfigurationSource{
			Provider: models.ProviderGitHub, Repository: repository.FullName,
			RepositoryID: repository.RepositoryID, InstallationID: repository.InstallationID,
		}
		return integration, source, nil
	}

	selection, err := selectConfigurationSourceRepository(ctx, tx, deps, setup.OrganizationID.String(), &pb.ConfigureFactoryConfigurationSourceRequest{RepositoryId: setup.RepositoryID})
	if err != nil {
		return nil, nil, configurationSourceRepositoryError(err)
	}
	if selection.source.InstallationID != setup.InstallationID || selection.source.Repository != name {
		return nil, nil, grpcerrors.FailedPrecondition(nil, "The GitHub repository installation changed. Preview a new setup.")
	}
	return bindConfigurationSourceRepository(ctx, tx, deps, setup.OrganizationID, selection)
}

// Use the normal organization connection preference when BYOK is available.
// Otherwise the hosted runner resolves the organization's model at dispatch.
func setupAgentSettings(tx *gorm.DB, factory *models.Factory) (string, string, error) {
	integrations, err := factoryAutomationIntegrations(tx, factory.OrganizationID)
	if err != nil {
		return "", "", err
	}
	selected := preferredAgentIntegration(integrations)
	if selected == nil {
		return models.FactoryOnboardingAgentHarnessSuperPlane, "", nil
	}
	provider := ""
	if selected.AppName == models.CustomLLMAppName {
		provider = models.UsageProviderCustom
	}
	allowed, err := models.OrganizationBYOKAccess(tx, factory.OrganizationID, provider)
	if err != nil {
		return "", "", err
	}
	if !allowed {
		return models.FactoryOnboardingAgentHarnessSuperPlane, "", nil
	}
	harness := models.FactoryOnboardingAgentHarnessClaudeCode
	if selected.AppName == "openai" {
		harness = models.FactoryOnboardingAgentHarnessCodex
	}
	return harness, selected.ID.String(), nil
}

// Bind declared phase runners before using the same manifest validator and
// publisher as the sync worker. Subsequent syncs preserve the public IDs.
func setupFactoryLine(ctx context.Context, tx *gorm.DB, deps IntakeDependencies, factory *models.Factory, manifest *factoryConfigurationManifest, integration *models.Integration) (*models.FactoryLine, error) {
	stages, err := reviewedTemplateStages(manifest)
	if err != nil {
		return nil, err
	}
	steps := []models.FactoryLineStep{}
	var owners []models.FactoryConfigurationAutomation
	for index, dest := range stages {
		if dest.StepIndex == nil {
			continue
		}
		stage := manifest.Stages[index]
		pos := slices.IndexFunc(stage.Automations, func(a factoryConfigurationAutomation) bool { return a.ID == stage.Run })
		runner := stage.Automations[pos]
		canvas, err := setupPhaseRunner(ctx, tx, deps, factory, integration, runner.Name)
		if err != nil {
			return nil, err
		}
		steps = append(steps, models.FactoryLineStep{Type: models.FactoryLineStepTypeRunApp, AppID: canvas, Entrypoint: "onrun-implement"})
		owners = append(owners, models.FactoryConfigurationAutomation{OrganizationID: factory.OrganizationID, FactoryID: factory.ID, CanvasID: canvas, StageKey: dest.Key, ManifestID: runner.ID})
	}
	line, err := factory.CreateLine(tx, "Delivery", steps)
	if err != nil {
		return nil, err
	}
	if err := line.UpdateConfiguration(tx, nil, nil, nil, stages); err != nil {
		return nil, err
	}
	for _, owner := range owners {
		owner.LineID = line.ID
		if err := owner.Save(tx); err != nil {
			return nil, err
		}
	}
	return line, nil
}

func setupPhaseRunner(ctx context.Context, tx *gorm.DB, deps IntakeDependencies, factory *models.Factory, integration *models.Integration, name string) (uuid.UUID, error) {
	id := uuid.New()
	template := lineImplementationTemplateID
	binding := configurationBuiltInDefaultBinding(factory, template)
	document, err := buildConfigurationBuiltInGraph(tx, factory, name, template, binding, integration, configurationBuiltInAgent(tx, factory, nil), nil, nil, nil)
	if err != nil {
		return uuid.Nil, err
	}
	nodes, err := replaceConfigurationCanvasReferences(document.Nodes(), map[string]string{factoryCanvasIDPlaceholder: id.String()})
	if err != nil {
		return uuid.Nil, err
	}
	_, err = canvases.CreateCanvasWithIDInTransaction(ctx, tx, id, deps.Registry, deps.Encryptor, deps.AuthService, deps.WebhookBaseURL, factory.OrganizationID, name, document.Metadata.Description, &factory.ID, nodes, document.Edges())
	return id, err
}

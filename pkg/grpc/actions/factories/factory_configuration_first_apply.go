package factories

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func validateFirstApplyModelSource(tx *gorm.DB, factory *models.Factory) error {
	provider := factory.SubscriptionProvider()
	if !factory.IsAwaitingFirstApply() || provider == "" {
		return nil
	}
	owner, _ := uuid.Parse(factory.OnboardingConfigValue().CodexDefaultOwnerID)
	ready, err := firstApplySubscriptionReady(tx, factory, provider, owner)
	if err != nil {
		return err
	}
	if !ready {
		return unsupportedConfigurationTarget("The saved subscription is no longer available. Reconnect it or choose another source. Open Models in workspace settings to change the source. Run plan again before apply.")
	}
	return nil
}

func firstApplySubscriptionReady(tx *gorm.DB, factory *models.Factory, provider models.SubscriptionProvider, owner uuid.UUID) (bool, error) {
	if owner == uuid.Nil {
		return false, nil
	}
	org := factory.OrganizationID
	if provider == models.SubscriptionProviderCursor {
		return workspaceCursorSubscriptionReady(tx, org, owner, factory.ID)
	}
	member, err := models.FindActiveUserByIDInTransaction(tx, org.String(), owner.String())
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil || !member.IsHuman() {
		return false, err
	}
	if provider == models.SubscriptionProviderCodex {
		connection, err := models.FindCodexConnection(tx, org, owner)
		if errors.Is(err, models.ErrCodexConnectionNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return workspaceCodexSubscriptionReady(tx, connection, factory.ID)
	}
	connection, err := models.FindClaudeConnection(tx, org, owner)
	if errors.Is(err, models.ErrClaudeConnectionNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return workspaceClaudeSubscriptionReady(tx, connection, factory.ID)
}

func loadFirstApplyConfigurationTarget(tx *gorm.DB, factory *models.Factory, lines []models.FactoryLine, lineRef string) (*factoryConfigurationTarget, error) {
	if strings.TrimSpace(lineRef) != "" {
		return nil, unsupportedConfigurationTarget("Omit the line ID for the first apply. The workspace has no delivery line yet.")
	}
	canvases, err := factory.ListCanvases(tx)
	if err != nil {
		return nil, err
	}
	if len(lines) != 0 || len(canvases) != 0 {
		return nil, unsupportedConfigurationTarget("The first apply requires an empty workspace.")
	}
	// Validate automations against the proposed stages before creating the line.
	line := &models.FactoryLine{FactoryID: factory.ID, OrganizationID: factory.OrganizationID}
	reads, err := newFactoryAutomationReadInputs(tx, factory, nil, nil, []models.FactoryLine{*line})
	if err != nil {
		return nil, err
	}
	tx = withFactoryAutomationReadInputs(tx, reads)
	config := factory.OnboardingConfigValue()
	integrationID, err := uuid.Parse(config.VCSIntegrationID)
	integration := reads.integrationsByID[integrationID]
	if err != nil || integration == nil || integration.State != models.IntegrationStateReady || integration.AppName != config.EffectiveVCSProvider() {
		return nil, unsupportedConfigurationTarget("Reconnect the workspace repository before you apply its configuration.")
	}
	// Older CLI workspaces did not record a model source at creation.
	if config.AgentHarness == "" {
		config.AgentHarness, config.AgentIntegrationID, err = initialConfigurationAgentSettings(tx, factory)
		if err != nil {
			return nil, err
		}
		factory.OnboardingConfig = datatypes.NewJSONType(config)
	}
	// The normal agent lookup falls back to other keys if the saved one is gone.
	if config.AgentIntegrationID != "" && intakeAgentFromSetup(tx, factory, config.AgentIntegrationID) == nil {
		return nil, unsupportedConfigurationTarget("The model source saved for this workspace is no longer available. A replacement key has a new ID, so select the replacement under Model source in the workspace settings, then run the plan again.")
	}
	target := &factoryConfigurationTarget{factory: factory, line: line, reads: reads}
	if err := loadFactoryConfigurationRepositories(tx, target); err != nil {
		return nil, err
	}
	vcs := configurationIntegrationSnapshot(integration)
	target.repositories.FirstApplyVCS = &vcs
	return target, nil
}

func initialConfigurationAgentSettings(tx *gorm.DB, factory *models.Factory) (string, string, error) {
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

func resolveFirstApplyConfigurationStages(target *factoryConfigurationTarget, manifest *factoryConfigurationManifest) *pb.FactoryConfigurationDiagnostic {
	stages, err := reviewedTemplateStages(manifest, target.factory.ID)
	if err != nil {
		return configurationDiagnostic("stages", grpcerrors.StatusMessage(err))
	}
	for i, stage := range stages {
		key := stage.Key
		if key == "phase-0" {
			key = "implementation"
		}
		manifest.Stages[i].Key = key
		manifest.Stages[i].resolved = &factoryConfigurationStageTarget{stage: stage, key: key}
	}
	// Resolve display stages after every stage exists, as the regular apply path does.
	for i := range manifest.Stages {
		entry := &manifest.Stages[i]
		if entry.AgentDisplayStage == nil {
			continue
		}
		field := fmt.Sprintf("stages[%d].agent_display_stage", i)
		if entry.Run == "" {
			return configurationDiagnostic(field, "Only stages with a phase runner can set its display stage.")
		}
		displayKey, ok := manifest.displayKey(*entry.AgentDisplayStage, entry.resolved.stage.Key, false)
		if !ok {
			return configurationDiagnostic(field, "Use the ID of a display stage on this line.")
		}
		entry.resolved.stage.AgentDisplayKey = displayKey
	}
	return nil
}

func writeFirstApplyLine(tx *gorm.DB, target *factoryConfigurationTarget) error {
	line, err := target.factory.CreateLine(tx, "Delivery", []models.FactoryLineStep{})
	if err != nil {
		return err
	}
	target.line = line
	target.reads.lines = []models.FactoryLine{*line}
	return nil
}

func bindFirstApplyLineStages(tx *gorm.DB, target *factoryConfigurationTarget, manifest *factoryConfigurationManifest, references map[string]string) error {
	steps := []models.FactoryLineStep{}
	for _, stage := range manifest.Stages {
		if stage.Run == "" {
			continue
		}
		id, err := uuid.Parse(references[configurationManifestReference(stage.Key, stage.Run)])
		if err != nil {
			return err
		}
		steps = append(steps, models.FactoryLineStep{Type: models.FactoryLineStepTypeRunApp, AppID: id, Entrypoint: "onrun-implement"})
	}
	return target.line.UpdateConfiguration(tx, nil, steps, nil, manifest.resolvedStages())
}

func completeFirstApplyConfiguration(ctx context.Context, tx *gorm.DB, deps IntakeDependencies, target *factoryConfigurationTarget) error {
	lineID := target.line.ID.String()
	patch := models.FactoryOnboardingPatch{ProvisionedLineID: &lineID}
	if len(target.line.Steps) > 0 {
		appID := target.line.Steps[0].AppID.String()
		patch.ProvisionedAppID = &appID
	}
	if err := target.factory.CompleteTemplateOnboarding(tx, patch); err != nil {
		return err
	}
	return ensureFactoryMergeabilityWebhook(ctx, tx, deps, target.factory)
}

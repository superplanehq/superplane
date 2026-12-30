package factories

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/automations"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/pulls"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/grpc/codes"
	yamlv3 "gopkg.in/yaml.v3"
	"gorm.io/gorm"
)

type CanvasAutomationBackend struct {
	Deps IntakeDependencies
}

var (
	_ automations.Backend        = CanvasAutomationBackend{}
	_ automations.LegacyImporter = CanvasAutomationBackend{}
)

func (b CanvasAutomationBackend) ArtifactStages(tx *gorm.DB, placement automations.Placement, artifactIDs []string) (map[string]string, error) {
	canvasIDs := make([]uuid.UUID, 0, len(artifactIDs))
	for _, artifactID := range artifactIDs {
		id, err := uuid.Parse(artifactID)
		if err != nil {
			return nil, err
		}
		canvasIDs = append(canvasIDs, id)
	}
	if len(canvasIDs) == 0 {
		return nil, nil
	}

	canvases, err := models.FindFactoryCanvasesByIDs(tx, placement.OrganizationID, placement.FactoryID, canvasIDs)
	if err != nil {
		return nil, err
	}
	stages := make(map[string]string, len(canvases))
	for _, canvas := range canvases {
		if canvas.ColumnKey != nil {
			stages[canvas.ID.String()] = *canvas.ColumnKey
		}
	}
	return stages, nil
}

func (b CanvasAutomationBackend) Check(ctx context.Context, tx *gorm.DB, placement automations.Placement, source *automationspec.Document) error {
	_, _, err := b.compile(tx, placement, source, nil, versionOwnerID(ctx), nil)
	return err
}

func (b CanvasAutomationBackend) Apply(
	ctx context.Context, tx *gorm.DB, placement automations.Placement, actor, id uuid.UUID,
	previous automations.Artifact, source *automationspec.Document,
) (automations.Artifact, func(), error) {
	return b.apply(ctx, tx, placement, actor, id, previous, source, nil)
}

// Workspace sync and the YAML editor can both enable a publisher.
// A source installed by workspace sync has a different ID from its canvas.
func checkReviewPublisher(tx *gorm.DB, source *automationspec.Document, organizationID, factoryID uuid.UUID, live *models.CanvasVersion) error {
	if !source.PublishReviewCheck {
		return nil
	}
	factory, err := models.LockAutomationFactory(tx, organizationID, factoryID)
	if err != nil {
		return err
	}
	var current uuid.UUID
	if live != nil {
		current = live.WorkflowID
	}
	exists, err := factory.HasOtherVerifyCheck(tx, current, prFeedbackCheckComponent, pulls.CodeReviewCheckName)
	if err != nil {
		return err
	}
	if exists {
		return source.Diagnostic("publish_review_check", "Another automation already publishes the code review check in this workspace.")
	}
	return nil
}

func (b CanvasAutomationBackend) apply(
	ctx context.Context, tx *gorm.DB, placement automations.Placement, actor, id uuid.UUID,
	previous automations.Artifact, source *automationspec.Document, resolvedInputs map[string]string,
) (automations.Artifact, func(), error) {
	var canvas *models.Canvas
	var live *models.CanvasVersion
	if previous.ID != "" {
		var err error
		canvas, live, err = lockCustomAutomationArtifact(tx, placement, previous)
		if err != nil {
			return automations.Artifact{}, nil, err
		}
	}

	if err := checkReviewPublisher(tx, source, placement.OrganizationID, placement.FactoryID, live); err != nil {
		return automations.Artifact{}, nil, err
	}
	nodes, edges, err := b.compile(tx, placement, source, live, actor, resolvedInputs)
	if err != nil {
		return automations.Artifact{}, nil, err
	}
	name := strings.TrimSpace(source.Name)
	if canvas == nil {
		createCtx := authentication.SetUserIdInMetadata(ctx, actor.String())
		_, err = canvases.CreateCanvasWithIDInTransaction(
			createCtx, tx, id, b.Deps.automationRegistry(), b.Deps.Encryptor, b.Deps.AuthService, b.Deps.WebhookBaseURL,
			placement.OrganizationID, name, "Run ordered prompt and Bash automation steps.", &placement.FactoryID, nodes, edges,
		)
		if err != nil {
			return automations.Artifact{}, nil, automationCanvasWriteError(source, err)
		}
		canvas, err = models.FindCanvasInTransaction(tx, placement.OrganizationID, id)
		if err != nil {
			return automations.Artifact{}, nil, err
		}
		if err := canvas.SetColumnKey(tx, placement.Stage); err != nil {
			return automations.Artifact{}, nil, err
		}
	} else {
		err := canvases.PublishGeneratedCanvasNodes(ctx, tx, canvas, actor, "Update custom automation", nodes, edges, intakePublisherOptions(b.Deps, placement.OrganizationID))
		if err != nil {
			return automations.Artifact{}, nil, automationCanvasWriteError(source, err)
		}
		if err := canvases.UpdateCanvasInTransaction(tx, canvas, &name, nil); err != nil {
			return automations.Artifact{}, nil, automationCanvasWriteError(source, err)
		}
	}

	published, err := models.FindLiveCanvasVersionInTransaction(tx, canvas.ID)
	if err != nil {
		return automations.Artifact{}, nil, err
	}
	if err := checkAutomationCanvasNodes(source, published.Nodes); err != nil {
		return automations.Artifact{}, nil, err
	}
	return automations.Artifact{ID: canvas.ID.String(), Revision: published.ID.String()}, func() {
		canvases.PublishCanvasUpdated(canvas)
	}, nil
}

func (b CanvasAutomationBackend) Remove(_ context.Context, tx *gorm.DB, placement automations.Placement, previous automations.Artifact) (func(), error) {
	canvas, _, err := lockCustomAutomationArtifact(tx, placement, previous)
	if err != nil {
		return nil, err
	}
	factory, err := models.FindFactory(tx, placement.OrganizationID, placement.FactoryID)
	if err != nil {
		return nil, err
	}
	if err := rejectReservedFactoryAutomation(tx, factory, canvas); err != nil {
		return nil, factoryErrorToStatus(err, "failed to delete factory automation")
	}
	if err := canvas.SoftDeleteInTransaction(tx); err != nil {
		return nil, err
	}
	return func() { canvases.PublishCanvasDeleted(canvas) }, nil
}

func (b CanvasAutomationBackend) compile(
	tx *gorm.DB, placement automations.Placement, source *automationspec.Document, live *models.CanvasVersion, callerID uuid.UUID, resolvedInputs map[string]string,
) ([]models.Node, []models.Edge, error) {
	bindings, bindingErr := resolveAutomationIntegrations(tx, placement.OrganizationID, source)
	if bindingErr != nil {
		return nil, nil, bindingErr
	}
	if err := validateAutomationCanvasPlacement(source, placement.Stage); err != nil {
		return nil, nil, err
	}
	if resolvedInputs == nil {
		var err error
		resolvedInputs, err = resolveInstalledAutomationInputs(tx, live, source)
		if err != nil {
			return nil, nil, err
		}
	}
	var factory *models.Factory
	var err error
	if reads := factoryAutomationReadsForOrganization(tx, placement.OrganizationID); reads != nil && reads.factory.ID == placement.FactoryID {
		factory = reads.factory
	} else {
		factory, err = models.FindFactory(tx, placement.OrganizationID, placement.FactoryID)
		if err != nil {
			return nil, nil, err
		}
	}
	if err := validateCustomAutomationFleet(tx, placement.OrganizationID, source.Fleet); err != nil {
		if grpcerrors.Code(err) == codes.InvalidArgument {
			return nil, nil, source.Diagnostic("fleet", grpcerrors.StatusMessage(err))
		}
		return nil, nil, err
	}
	if err := checkAutomationRepository(tx, factory, source); err != nil {
		return nil, nil, err
	}
	for i, trigger := range source.Triggers {
		if trigger.Uses == automationspec.PullRequestOpened && trigger.Config != nil && trigger.Config.OnlyOrgMembers != nil && *trigger.Config.OnlyOrgMembers {
			if err := validatePROpenedRepositoryAccessWorkspace(tx, factory); err != nil {
				return nil, nil, source.Diagnostic(fmt.Sprintf("triggers[%d].config.only_org_members", i), grpcerrors.StatusMessage(err))
			}
		}
		if trigger.Uses != automationspec.GitHubPullRequest {
			continue
		}
		eligible, err := factory.IsWorkspaceRepository(tx, trigger.Config.Repository)
		if err != nil {
			return nil, nil, err
		}
		if !eligible || factory.OnboardingConfigValue().EffectiveVCSProvider() != models.ProviderGitHub {
			return nil, nil, source.Diagnostic(fmt.Sprintf("triggers[%d].config.repository", i), "Select a GitHub repository from this workspace.")
		}
	}
	if err := validateCustomStageAutomation(tx, factory, placement.Stage); err != nil {
		return nil, nil, err
	}
	agent, err := resolveAutomationAgent(tx, factory, source, live, callerID)
	if err != nil {
		return nil, nil, err
	}
	settings, err := automationCanvasSettings(placement.Stage, source, agent, resolvedInputs)
	if err != nil {
		return nil, nil, err
	}
	legacy := live != nil && legacyCustomStageGraph(&models.Canvas{ColumnKey: &placement.Stage}, live)
	if live != nil && (source.MaxSimultaneousRuns == 0 || legacy) {
		if err := loadPreviousAutomationSettings(tx, factory, live.WorkflowID, settings); err != nil {
			return nil, nil, err
		}
	}
	if err := validateCustomAutomationWebhooks(tx, factory, settings.Triggers); err != nil {
		return nil, nil, source.Diagnostic("triggers", grpcerrors.StatusMessage(err))
	}
	if strings.HasPrefix(placement.Stage, "custom-") {
		if err := validateCustomStageTriggers(settings); err != nil {
			return nil, nil, source.Diagnostic("triggers", grpcerrors.StatusMessage(err))
		}
	}
	_, boardManual := settings.boardManualTrigger()
	if !settings.PublishReviewCheck && legacy && settings.hasLineTrigger() && !boardManual && !settings.hasWebhookTrigger() && !settings.hasPullRequestTrigger() && len(customStageCore(live).Nodes) > 0 {
		nodes, edges := editLegacyCustomStageGraph(customStageCore(live), settings)
		setAutomationIntegrationBindings(nodes, bindings)
		return nodes, edges, nil
	}
	graph, err := buildCustomAutomationCanvas(tx, factory, strings.TrimSpace(source.Name), settings)
	if err != nil {
		return nil, nil, err
	}
	if live != nil {
		if err := preserveCustomAutomationIdentities(live, graph); err != nil {
			return nil, nil, err
		}
		preserveCustomRunnerQueues(live, graph, settings.keepExistingRunLimits)
	}
	var nodes []models.Node
	var edges []models.Edge
	if reads := factoryAutomationReads(tx, factory); reads != nil {
		nodes, edges, err = graph.ParseInTransactionWithIntegrations(b.Deps.automationRegistry(), placement.OrganizationID.String(), tx, reads.integrationsByID)
	} else {
		nodes, edges, err = graph.ParseInTransaction(b.Deps.automationRegistry(), placement.OrganizationID.String(), tx)
	}
	if err != nil {
		return nil, nil, source.Diagnostic("$", "SuperPlane cannot build this automation. Check the triggers and steps.")
	}
	if err := checkAutomationCanvasNodes(source, nodes); err != nil {
		return nil, nil, err
	}
	for i := range nodes {
		node := &nodes[i]
		if !isFactoryAgentHarness(node.ComponentName()) {
			continue
		}
		action, err := b.Deps.automationRegistry().GetAction(node.ComponentName())
		if err != nil {
			return nil, nil, err
		}
		if validator, ok := action.(core.NodeConfigurationValidator); ok {
			if err := validator.ValidateNodeConfiguration(node.Configuration); err != nil {
				return nil, nil, source.Diagnostic("agent", "SuperPlane cannot apply this agent configuration. Check the agent and its steps.")
			}
		}
	}
	if legacy {
		nodes, edges = editCustomStageGraph(live, settings, nodes, edges)
	}
	setAutomationIntegrationBindings(nodes, bindings)
	return nodes, edges, nil
}

// Check the previous source before discarding canvas settings. Only a
// previously declared limit or reviewer input can be removed by omission.
func loadPreviousAutomationSettings(tx *gorm.DB, factory *models.Factory, canvasID uuid.UUID, settings *customAutomationSettings) error {
	settings.keepExistingRunLimits = settings.MaxSimultaneousRuns == 0
	var stored *models.AutomationSource
	if reads := factoryAutomationReads(tx, factory); reads != nil && reads.configurationMetadata != nil {
		stored = reads.configurationMetadata[canvasID].source
	} else {
		var err error
		stored, err = models.FindAutomationSourceByArtifact(tx, factory.OrganizationID, canvasID.String())
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
	}
	if stored == nil || stored.FactoryID != factory.ID {
		return nil
	}
	var previous struct {
		MaxSimultaneousRuns int `yaml:"max_simultaneous_runs"`
		Agent               struct {
			EnableReviewer bool `yaml:"enable_reviewer"`
		} `yaml:"agent"`
		Inputs map[string]yamlv3.Node `yaml:"inputs"`
	}
	if err := yamlv3.Unmarshal([]byte(stored.Source), &previous); err != nil {
		return err
	}
	settings.keepExistingRunLimits = settings.keepExistingRunLimits && previous.MaxSimultaneousRuns == 0
	if previous.Agent.EnableReviewer {
		for name := range previous.Inputs {
			settings.previousReviewInputs = append(settings.previousReviewInputs, name)
		}
	}
	return nil
}

func validateAutomationCanvasPlacement(source *automationspec.Document, stage string) error {
	if customAutomationUsesDispatch(stage) {
		return automationspec.ValidateDispatch(source)
	}
	return automationspec.ValidateStage(source, automationspec.Stage(stage))
}

func lockCustomAutomationArtifact(
	tx *gorm.DB, placement automations.Placement, artifact automations.Artifact,
) (*models.Canvas, *models.CanvasVersion, error) {
	id, err := uuid.Parse(artifact.ID)
	if err != nil {
		return nil, nil, gorm.ErrRecordNotFound
	}
	canvas, err := models.LockCanvasForUpdate(tx, placement.OrganizationID, id)
	if err != nil {
		return nil, nil, err
	}
	legacy, version, err := canvasLegacyAutomation(tx, canvas)
	if err != nil {
		return nil, nil, err
	}
	if legacy.Placement != placement {
		return nil, nil, gorm.ErrRecordNotFound
	}
	if artifact.Revision != legacy.Artifact.Revision {
		return nil, nil, grpcerrors.FailedPrecondition(nil, "The automation changed during this save. Save again to use the current version.")
	}
	return canvas, version, nil
}

func checkAutomationRepository(tx *gorm.DB, factory *models.Factory, source *automationspec.Document) error {
	setup := factory.OnboardingConfigValue()
	if strings.TrimSpace(setup.AppRepository) == "" {
		return source.Diagnostic("triggers", "Set a repository for this factory before you save the automation.")
	}
	provider := setup.EffectiveVCSProvider()
	if provider != models.ProviderGitHub && provider != models.ProviderBitbucket {
		return source.Diagnostic("triggers", "Connect a GitHub or Bitbucket repository to this factory.")
	}
	id, err := uuid.Parse(setup.VCSIntegrationID)
	if err != nil {
		return source.Diagnostic("triggers", "Connect the factory repository before you save the automation.")
	}
	integration, err := factoryAutomationIntegrationByID(tx, factory.OrganizationID, id)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if integration == nil || integration.State != models.IntegrationStateReady || integration.AppName != provider {
		return source.Diagnostic("triggers", "Reconnect the factory repository before you save the automation.")
	}
	return nil
}

func checkAutomationCanvasNodes(source *automationspec.Document, nodes []models.Node) error {
	for i := range nodes {
		node := &nodes[i]
		if node.ErrorMessage == nil {
			continue
		}
		switch {
		case node.ComponentName() == "schedule":
			template, _ := node.Metadata[models.FactoryAppTemplateMetadataKey].(map[string]any)
			return source.Diagnostic(fmt.Sprintf("triggers[%d].config.cron", configInt(template, "triggerIndex")), "SuperPlane cannot activate this schedule. Check the cron expression and UTC offset.")
		case node.Type == models.NodeTypeTrigger:
			return source.Diagnostic("triggers", "SuperPlane cannot activate this trigger. Check the factory repository connection.")
		default:
			return source.Diagnostic("agent", "SuperPlane cannot prepare the agent. Check the agent connection and step settings.")
		}
	}
	return nil
}

func automationCanvasWriteError(source *automationspec.Document, err error) error {
	if errors.Is(err, models.ErrCanvasNameAlreadyExists) || grpcerrors.Code(err) == codes.AlreadyExists {
		return source.Diagnostic("name", "Choose a name that another automation in this factory does not use.")
	}
	return err
}

func automationCanvasSettings(stage string, source *automationspec.Document, agent *intakeAgent, inputs map[string]string) (*customAutomationSettings, error) {
	input := &pb.FactoryCustomAutomation_Settings{}
	var activity *customAutomationTrigger
	var indexes []int
	for index, trigger := range source.Triggers {
		start := &pb.FactoryCustomAutomation_StartTrigger{RunContext: trigger.ResolvedRunContext()}
		switch trigger.Uses {
		case automationspec.Manual:
			start.StartMode = pb.FactoryCustomAutomation_START_MODE_MANUAL
		case automationspec.TaskEntersStage:
			start.StartMode = pb.FactoryCustomAutomation_START_MODE_AUTOMATIC
		case automationspec.PullRequestUpdated:
			start.StartMode = pb.FactoryCustomAutomation_START_MODE_PR_UPDATED
		case automationspec.PullRequestOpened:
			start.StartMode = pb.FactoryCustomAutomation_START_MODE_PR_OPENED
			if trigger.Config != nil {
				start.IncludeDrafts = trigger.Config.IncludeDrafts
				start.OnlyOrgMembers = trigger.Config.OnlyOrgMembers
			}
		case automationspec.TaskLeavesStage:
			start.StartMode = pb.FactoryCustomAutomation_START_MODE_ON_LEAVE
		case automationspec.Scheduled:
			offset, _ := strconv.ParseFloat(trigger.Config.Timezone, 64)
			start.StartMode = pb.FactoryCustomAutomation_START_MODE_SCHEDULED
			start.Schedule = &pb.FactoryCustomAutomation_Schedule{
				CronExpression: trigger.Config.Cron, UtcOffset: offset,
			}
		case automationspec.Webhook:
			start.StartMode = pb.FactoryCustomAutomation_START_MODE_WEBHOOK
			start.WebhookId = trigger.Config.WebhookID
		case automationspec.GitHubPullRequest:
			activity = &customAutomationTrigger{Index: index, Mode: pb.FactoryCustomAutomation_START_MODE_WEBHOOK, RunContext: start.RunContext, GitHubPullRequest: trigger.Config}
			continue
		}
		indexes = append(indexes, index)
		input.Triggers = append(input.Triggers, start)
	}
	var triggers []customAutomationTrigger
	var schedule *pb.FactoryCustomAutomation_Schedule
	var err error
	startMode := pb.FactoryCustomAutomation_START_MODE_WEBHOOK
	if len(indexes) > 0 {
		triggers, startMode, schedule, err = parseCustomAutomationTriggers(input)
		if err != nil {
			return nil, source.Diagnostic("triggers", "Check the trigger types and schedule settings.")
		}
		for i := range triggers {
			triggers[i].Index = indexes[i]
		}
	}
	if activity != nil {
		triggers = append(triggers, *activity)
	}
	steps := make([]runner.AgentStep, 0, len(source.Steps))
	for _, step := range source.Steps {
		translated := runner.AgentStep{Name: strings.TrimSpace(step.Name), Secrets: step.Secrets}
		if step.Bash != "" {
			translated.Type = runner.AgentStepBash
			command := automationspec.BindInputText(step.Bash, inputs, automationInputLiteral)
			translated.Command = &command
		} else if step.JavaScript != "" {
			translated.Type = runner.AgentStepJavaScript
			command := automationspec.BindInputText(step.JavaScript, inputs, automationJavaScriptInputLiteral)
			translated.Command = &command
		} else {
			translated.Type = runner.AgentStepPrompt
			prompt := automationPrompt(source, step.Prompt, inputs)
			translated.Prompt = &prompt
		}
		steps = append(steps, translated)
	}
	var skipSetup, skipCheckout *bool
	var instructions *string
	var thinking string
	if source.Agent != nil {
		skipSetup = source.Agent.SkipSetupCommands
		skipCheckout = source.Agent.SkipRepositoryCheckout
		instructions = source.Agent.AdditionalInstructions
		if instructions != nil {
			// Additional instructions do not run through the expression resolver.
			text := automationspec.BindInputText(*instructions, inputs, func(value string) string { return value })
			instructions = &text
		}
		thinking = source.Agent.ThinkingLevel
	}
	if thinking != "" {
		thinking, err = normalizeFactoryAgentThinking(agent.Component, configString(agent.Credentials, "source"), thinking)
		if err != nil {
			return nil, source.Diagnostic("agent.thinking_level", err.Error())
		}
	}
	return &customAutomationSettings{
		FleetID:                source.Fleet,
		MaxSimultaneousRuns:    source.MaxSimultaneousRuns,
		AdditionalInstructions: instructions, ThinkingLevel: thinking,
		ColumnKey: stage, StartMode: startMode, Agent: agent, Steps: steps, Icon: source.Icon,
		ExecutionTimeoutSeconds: source.TimeoutSeconds, Schedule: schedule, Triggers: triggers,
		PublishReviewCheck: source.PublishReviewCheck,
		reviewInputs:       inputs,
		EnableReviewer:     source.Agent != nil && source.Agent.EnableReviewer,
		SkipSetupCommands:  skipSetup, SkipRepositoryCheckout: skipCheckout,
	}, nil
}

func resolveInstalledAutomationInputs(tx *gorm.DB, live *models.CanvasVersion, source *automationspec.Document) (map[string]string, error) {
	var supplied map[string]any
	if live != nil {
		owner, err := models.FindFactoryConfigurationAutomationByCanvas(tx, live.WorkflowID)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		if err == nil {
			supplied = storedAutomationInputs(*owner)
		}
	}
	resolved, err := source.ResolveInputs(supplied)
	if err != nil {
		return nil, source.Diagnostic("inputs."+err.Name, err.Message)
	}
	return resolved, nil
}

func storedAutomationInputs(owner models.FactoryConfigurationAutomation) map[string]any {
	inputs := make(map[string]any, len(owner.SuppliedInputs))
	for name, value := range owner.SuppliedInputs {
		if number, ok := value.(json.Number); ok {
			// YAML must emit a number, not a quoted json.Number.
			if integer, err := number.Int64(); err == nil {
				value = integer
			} else if unsigned, err := strconv.ParseUint(number.String(), 10, 64); err == nil {
				value = unsigned
			} else if decimal, err := number.Float64(); err == nil {
				value = decimal
			}
		}
		inputs[name] = value
	}
	return inputs
}

func automationPrompt(source *automationspec.Document, prompt string, inputs map[string]string) string {
	if !source.PublishReviewCheck || source.Agent == nil || !source.Agent.EnableReviewer {
		return automationspec.BindInputText(prompt, inputs, automationInputLiteral)
	}
	// Bind declared inputs once. Code examples in review rules can contain
	// literal braces that look like canvas expressions.
	// A literal opener before an input must not consume the input delimiter.
	parts := strings.Split(prompt, "{{")
	for i := 1; i < len(parts); i++ {
		parts[i] = automationspec.BindInputText("{{"+parts[i], inputs, func(s string) string { return s })
	}
	text := strings.Join(parts, "")
	if !strings.Contains(text, "{{") {
		return text
	}
	return automationInputLiteral(text)
}

func automationInputLiteral(value string) string {
	// Hide closing braces from the template scanner. The expression evaluates
	// to a string, which the resolver does not scan a second time.
	return "{{ " + strings.ReplaceAll(strconv.Quote(value), "}", `\x7d`) + " }}"
}

func automationJavaScriptInputLiteral(value string) string {
	quoted, _ := json.Marshal(value)
	// Preserve input text inside single, double, and template string delimiters.
	escaped := strings.NewReplacer("'", `\u0027`, "`", `\u0060`, "$", `\u0024`).Replace(string(quoted[1 : len(quoted)-1]))
	return automationInputLiteral(escaped)
}

package factories

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/automationspec"
	factorycomponent "github.com/superplanehq/superplane/pkg/components/factory"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/pulls"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/yaml"
	"gorm.io/gorm"
)

const (
	customAutomationDefaultName        = "Custom automation"
	customAutomationTriggerID          = "on-pull-request"
	customAutomationPROpenedTriggerID  = "on-pr-opened"
	customAutomationPROpenedRunnerID   = "run-pr-opened"
	customAutomationPRUpdatedTriggerID = "on-pr-updated"
	customAutomationPRUpdatedRunnerID  = "run-pr-updated"
	customAutomationTaskTriggerID      = "on-task"
	customAutomationColumnStartID      = "column-start"
	customAutomationRunnerID           = "verify"
	reviewCheckNodeID                  = "code-review-check"
	reviewQueueKey                     = prFeedbackEventRepositoryExpression + "-" + prFeedbackConcurrencyKey
	customAutomationScheduleRunnerID   = "schedule-run"
	customAutomationLeaveRunnerID      = "leave-run"
	customStageRunnerID                = "stage-run"
	customStageWebhookRunnerID         = "webhook-run"
	customStageManualRunnerID          = "board-run"
	customAutomationVersion            = 1
	backlogTaskRunnerName              = "Run automation"
)

const backlogTaskOutputInstructions = `

When this run has no task and you found work to do, call the create_task tool.
Pass a short imperative title and a description of the change, the reason, and how to verify it.
When this run already has a task, or when there is no task to create, do not call create_task.`

// Other triggers share the runner, so the text appears only for webhook runs.
// The payload is inserted once. Expressions inside the payload do not run.
const webhookPayloadInstructions = `

{{ root().data?.body != nil ? "A webhook started this run. This run has no task. To find a task from the request, run superplane task get with --task, --pull-request, --number, or --commit. It shows the stage of the task and the next and previous stages. To show this run on the timeline of a task that waits in this stage, run superplane task attach --task. To move that task, run superplane task move --task with --next, --previous, or --stage (a stage name such as Done). The JSON request body is:\n\n" + toJSON(root().data.body) : "" }}`

// Saved prompts can still end with the earlier payload text.
const legacyWebhookPayloadInstructions = `

{{ root().data?.body != nil ? "A webhook started this run. The JSON request body is:\n\n" + toJSON(root().data.body) : "" }}`

const pullRequestOpenedInstructions = `

A pull request opening started this workspace run. Pull request context:

{{ toJSON(root().data.pr) }}`

// Older canvases told the agent to write /tmp/proposal.json. Strip that text
// from the editor until the next save publishes the create_task instructions.
const backlogTaskProposalInstructions = `

Do not edit repository files, commit, push, or open a pull request.
Write the task to /tmp/proposal.json as a JSON object with non-empty string fields "title" and "description".
The title is a short imperative sentence. The description explains the change, the evidence, and how to verify it.
If there is no task to create, write exactly {} to /tmp/proposal.json.
Your final chat message is not the structured result.`

func CreateFactoryCustomAutomation(
	ctx context.Context,
	deps IntakeDependencies,
	organizationID string,
	req *pb.CreateFactoryCustomAutomationRequest,
) (*pb.CreateFactoryCustomAutomationResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create custom automation")
	}

	db := database.DB(ctx)
	factory, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create custom automation")
	}

	column := strings.TrimSpace(req.GetColumnKey())
	if column == "" {
		column = models.CanvasColumnKeyVerify
	}
	if !customAutomationColumnAllowed(column) {
		return nil, factoryErrorToStatus(invalidArgument("Select a stage in this factory."), "failed to create custom automation")
	}
	if err := validateCustomStageAutomation(db, factory, column); err != nil {
		return nil, factoryErrorToStatus(err, "failed to create custom automation")
	}
	settings, err := customAutomationSettingsForSave(db, factory, req.GetSettings(), versionOwnerID(ctx))
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create custom automation")
	}
	name := strings.TrimSpace(req.GetName())
	if name == "" {
		name = customAutomationDefaultName
	}
	factoryID := factory.ID
	name, err = models.AvailableCanvasName(db, orgID, &factoryID, name)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create custom automation")
	}

	settings.ColumnKey = column
	doc, err := buildCustomAutomationCanvas(db, factory, name, settings)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create custom automation")
	}
	nodes, edges, err := doc.Parse(deps.automationRegistry(), orgID.String())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to build custom automation")
	}
	created, err := canvases.CreateCanvas(
		ctx,
		deps.automationRegistry(),
		deps.Encryptor,
		deps.AuthService,
		deps.WebhookBaseURL,
		orgID,
		name,
		doc.Metadata.Description,
		&factoryID,
		nodes,
		edges,
	)
	if err != nil {
		return nil, err
	}
	canvasID, err := uuid.Parse(created.GetCanvas().GetMetadata().GetId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create custom automation")
	}
	canvas, err := models.FindCanvasInTransaction(db, orgID, canvasID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create custom automation")
	}
	if err := canvas.SetColumnKey(db, column); err != nil {
		discardIntakeCanvas(db, orgID, canvasID)
		return nil, factoryErrorToStatus(err, "failed to create custom automation")
	}

	automation, err := serializeCustomAutomation(db, factory, canvas)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create custom automation")
	}
	return &pb.CreateFactoryCustomAutomationResponse{CustomAutomation: automation}, nil
}

func DescribeFactoryCustomAutomation(
	ctx context.Context,
	organizationID string,
	req *pb.DescribeFactoryCustomAutomationRequest,
) (*pb.DescribeFactoryCustomAutomationResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to describe custom automation")
	}
	db := database.DB(ctx)
	factory, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to describe custom automation")
	}
	canvas, err := findCustomAutomationCanvas(db, factory, req.GetAutomationId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to describe custom automation")
	}
	version, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, canvas)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to describe custom automation")
	}
	if err := checkCustomStageFormGraph(db, factory, canvas, version); err != nil {
		return nil, err
	}
	automation, err := serializeCustomAutomation(db, factory, canvas)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to describe custom automation")
	}
	if err := describePROpenedAccessWarning(db, canvas, version, automation); err != nil {
		return nil, factoryErrorToStatus(err, "failed to describe custom automation")
	}
	return &pb.DescribeFactoryCustomAutomationResponse{CustomAutomation: automation}, nil
}

func UpdateFactoryCustomAutomation(
	ctx context.Context,
	deps IntakeDependencies,
	organizationID string,
	req *pb.UpdateFactoryCustomAutomationRequest,
) (*pb.UpdateFactoryCustomAutomationResponse, error) {
	const errorMessage = "failed to update custom automation"
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, errorMessage)
	}
	userID, ok := authentication.GetUserIdFromMetadata(ctx)
	if !ok {
		return nil, grpcerrors.Unauthenticated(nil, "user not authenticated")
	}
	ownerID, err := uuid.Parse(userID)
	if err != nil {
		return nil, factoryErrorToStatus(invalidArgument("invalid user id"), errorMessage)
	}
	name := strings.TrimSpace(req.GetName())
	if name == "" {
		return nil, factoryErrorToStatus(invalidArgument("name is required"), errorMessage)
	}

	db := database.DB(ctx)
	factory, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, errorMessage)
	}
	var canvas *models.Canvas
	var automation *pb.FactoryCustomAutomation
	err = db.Transaction(func(tx *gorm.DB) error {
		factory, err := models.LockAutomationFactory(tx, orgID, factory.ID)
		if err != nil {
			return err
		}
		current, err := findCustomAutomationCanvas(tx, factory, req.GetAutomationId())
		if err != nil {
			return err
		}
		canvas, err = models.LockCanvasForUpdate(tx, orgID, current.ID)
		if err != nil {
			return err
		}
		live, err := models.FindLiveCanvasVersionByCanvasInTransaction(tx, canvas)
		if err != nil {
			return err
		}
		if expected := req.GetExpectedLiveVersionId(); expected != "" && expected != live.ID.String() {
			return grpcerrors.FailedPrecondition(nil, "The automation changed. Reopen it before you save.")
		}
		if models.FactoryAppTemplateID(live.Nodes) != models.FactoryAppTemplateCustomAutomationID && !legacyCustomStageGraph(canvas, live) {
			return invalidArgument("automation is not a custom automation")
		}
		if findReviewPublisher(live.Nodes) != nil {
			return grpcerrors.FailedPrecondition(nil, "Edit the Automation YAML to keep the GitHub code review check.")
		}
		if err := checkCustomStageFormGraph(tx, factory, canvas, live); err != nil {
			return err
		}
		authored, err := findLegacyAutomationSource(tx, canvas)
		if err != nil {
			return err
		}
		if authored != nil {
			document, _, err := automationspec.ParseStored(authored.Source)
			if err == nil && len(document.Integrations) > 0 {
				return grpcerrors.FailedPrecondition(nil, "Edit the Automation YAML to keep its integration connections.")
			}
			if err == nil && len(document.Inputs) > 0 {
				return grpcerrors.FailedPrecondition(nil, "Edit the Automation YAML to keep its input declarations and references.")
			}
			if err == nil && automationUsesGitHubPullRequestSettings(document) {
				return grpcerrors.FailedPrecondition(nil, "Use the YAML editor to change this automation's GitHub trigger or tool grants.")
			}
		}
		settings, err := customAutomationSettingsForSave(tx, factory, req.GetSettings(), ownerID)
		if err != nil {
			return err
		}
		// The legacy form cannot edit these YAML options, so keep their live values.
		if agent := selectCustomAutomationAgent(live.Nodes); agent != nil {
			// Older clients omit fleet selection. Preserve the saved fleet in that case.
			if settings.FleetID == "" {
				settings.FleetID = configString(agent.Configuration, "machineType")
			}
			if instructions, ok := agent.Configuration["additionalInstructions"].(string); ok {
				settings.AdditionalInstructions = &instructions
			}
			settings.ThinkingLevel = configString(agent.Configuration, "thinkingLevel")
			settings.EnableReviewer = runner.ReviewerEnabled(agent.Configuration)
		}
		if canvas.ColumnKey != nil {
			settings.ColumnKey = *canvas.ColumnKey
		}
		if err := validateCustomStageAutomation(tx, factory, settings.ColumnKey); err != nil {
			return err
		}
		if settings.SkipSetupCommands == nil || settings.SkipRepositoryCheckout == nil {
			previous, err := serializeCustomAutomationVersion(factory, canvas, live)
			if err != nil {
				return err
			}
			if settings.SkipSetupCommands == nil {
				settings.SkipSetupCommands = previous.GetSettings().SkipSetupCommands
			}
			if settings.SkipRepositoryCheckout == nil {
				settings.SkipRepositoryCheckout = previous.GetSettings().SkipRepositoryCheckout
			}
		}
		doc, err := buildCustomAutomationCanvas(tx, factory, name, settings)
		if err != nil {
			return err
		}
		if err := preserveCustomAutomationIdentities(live, doc); err != nil {
			return err
		}
		preserveCustomRunnerQueues(live, doc, settings.keepExistingRunLimits)
		nodes, edges, err := doc.ParseInTransaction(deps.automationRegistry(), orgID.String(), tx)
		if err != nil {
			return err
		}
		if legacyCustomStageGraph(canvas, live) {
			nodes, edges = editCustomStageGraph(live, settings, nodes, edges)
		}

		if err := canvases.PublishGeneratedCanvasNodes(
			ctx, tx, canvas, ownerID, "Update custom automation", nodes, edges, intakePublisherOptions(deps, orgID),
		); err != nil {
			return err
		}
		if err := canvases.UpdateCanvasInTransaction(tx, canvas, &name, nil); err != nil {
			return err
		}
		canvas, err = models.FindCanvasInTransaction(tx, orgID, canvas.ID)
		if err != nil {
			return err
		}
		version, err := models.FindLiveCanvasVersionByCanvasInTransaction(tx, canvas)
		if err != nil {
			return err
		}
		if err := refreshLegacyAutomationSource(tx, factory, canvas, version, authored); err != nil {
			return err
		}
		automation, err = serializeCustomAutomationVersion(factory, canvas, version)
		return err
	})
	if err != nil {
		return nil, factoryErrorToStatus(err, errorMessage)
	}
	canvases.PublishCanvasUpdated(canvas)
	return &pb.UpdateFactoryCustomAutomationResponse{CustomAutomation: automation}, nil
}

func automationUsesGitHubPullRequestSettings(document *automationspec.Document) bool {
	return len(document.GitHubPullRequestTools) > 0 || slices.ContainsFunc(document.Triggers, func(trigger automationspec.Trigger) bool {
		return trigger.Uses == automationspec.GitHubPullRequest
	})
}

type customAutomationTrigger struct {
	Index             int
	Mode              pb.FactoryCustomAutomation_StartMode
	Schedule          *pb.FactoryCustomAutomation_Schedule
	WebhookID         string
	RunContext        []string
	IncludeDrafts     *bool
	OnlyOrgMembers    *bool
	GitHubPullRequest *automationspec.TriggerConfig
}

type customAutomationSettings struct {
	keepExistingRunLimits   bool
	MaxSimultaneousRuns     int
	FleetID                 string
	AdditionalInstructions  *string
	ThinkingLevel           string
	ColumnKey               string
	StartMode               pb.FactoryCustomAutomation_StartMode
	Agent                   *intakeAgent
	Steps                   []runner.AgentStep
	Icon                    string
	ExecutionTimeoutSeconds int
	Schedule                *pb.FactoryCustomAutomation_Schedule
	Triggers                []customAutomationTrigger
	RunsOnTask              *bool
	EnableReviewer          bool
	reviewInputs            map[string]string
	previousReviewInputs    []string
	PublishReviewCheck      bool
	SkipSetupCommands       *bool
	SkipRepositoryCheckout  *bool
}

func (settings *customAutomationSettings) fleetID() string {
	if settings.FleetID != "" {
		return settings.FleetID
	}
	return runner.MachineTypeE1LargeAMD64
}

func (settings *customAutomationSettings) runsWithoutTask() bool {
	if settings != nil && len(settings.Triggers) == 1 && len(settings.Triggers[0].RunContext) > 0 {
		return !slices.Contains(settings.Triggers[0].RunContext, "task")
	}
	return settings != nil && settings.RunsOnTask != nil && !*settings.RunsOnTask
}

func (settings *customAutomationSettings) manualTriggerSupportsTask(trigger customAutomationTrigger) bool {
	if len(trigger.RunContext) > 0 {
		return slices.Contains(trigger.RunContext, "task")
	}
	return !settings.runsWithoutTask()
}

func (settings *customAutomationSettings) manualTriggerSupportsBoard(trigger customAutomationTrigger) bool {
	if len(trigger.RunContext) > 0 {
		return slices.Contains(trigger.RunContext, "workspace")
	}
	return settings.runsWithoutTask()
}

func (settings *customAutomationSettings) boardManualTrigger() (customAutomationTrigger, bool) {
	for _, trigger := range settings.Triggers {
		if trigger.Mode == pb.FactoryCustomAutomation_START_MODE_MANUAL && settings.manualTriggerSupportsBoard(trigger) {
			return trigger, true
		}
	}
	return customAutomationTrigger{}, false
}

func (settings *customAutomationSettings) hasWebhookTrigger() bool {
	return settings.hasTrigger(pb.FactoryCustomAutomation_START_MODE_WEBHOOK)
}

func (settings *customAutomationSettings) hasPullRequestTrigger() bool {
	return settings.hasTrigger(pb.FactoryCustomAutomation_START_MODE_PR_OPENED) ||
		settings.hasTrigger(pb.FactoryCustomAutomation_START_MODE_PR_UPDATED)
}

func (settings *customAutomationSettings) hasGitHubPullRequestActivity() bool {
	return slices.ContainsFunc(settings.Triggers, func(trigger customAutomationTrigger) bool { return trigger.GitHubPullRequest != nil })
}

func (settings *customAutomationSettings) isLineTrigger(trigger customAutomationTrigger) bool {
	return trigger.Mode == pb.FactoryCustomAutomation_START_MODE_AUTOMATIC ||
		(trigger.Mode == pb.FactoryCustomAutomation_START_MODE_MANUAL && settings.manualTriggerSupportsTask(trigger))
}

func (settings *customAutomationSettings) hasLineTrigger() bool {
	return slices.ContainsFunc(settings.Triggers, settings.isLineTrigger)
}

func (settings *customAutomationSettings) hasTrigger(mode pb.FactoryCustomAutomation_StartMode) bool {
	return slices.ContainsFunc(settings.Triggers, func(trigger customAutomationTrigger) bool {
		return trigger.Mode == mode
	})
}

// A custom automation can select a model for its workspace agent.
func (settings *customAutomationSettings) model() string {
	if settings.Agent != nil && settings.Agent.Model != "" {
		return settings.Agent.Model
	}
	return settings.Agent.model()
}

func customAutomationSettingsForSave(
	tx *gorm.DB,
	factory *models.Factory,
	input *pb.FactoryCustomAutomation_Settings,
	callerID uuid.UUID,
) (*customAutomationSettings, error) {
	settings, err := parseCustomAutomationSettings(tx, factory, input)
	if err != nil {
		return nil, err
	}
	if err := validateCustomAutomationFleet(tx, factory.OrganizationID, settings.FleetID); err != nil {
		return nil, err
	}

	agent := settings.Agent
	if err := agent.checkSubscriptionFeature(tx, factory); err != nil {
		return nil, err
	}
	provider := factory.SubscriptionProvider()
	if provider == "" {
		// The legacy form supports saving a Codex agent before switching the workspace to subscriptions.
		provider = models.SubscriptionProviderCodex
	}
	if agent.usesOtherSubscriptionProvider(provider) {
		return nil, invalidArgument("Configure the matching subscription in workspace settings.")
	}
	requested, err := models.PortableAutomationModelID(input.GetAgent().GetModel(), automationAgentProvider(agent))
	if err != nil {
		return nil, invalidArgument("Select an available model for this agent.")
	}
	agent.RequestedModel = &requested
	if agent.CursorVariant != "" && (agent.Component != models.CursorRunnerComponent || requested == "") {
		return nil, invalidArgument("Select a Grok Build model for this variant.")
	}
	if requested == "" || (agent.Component != models.SuperPlaneRunnerComponent && !agent.subscription()) {
		return settings, nil
	}
	if err := resolvePortableAgentModel(tx, factory, agent, requested, callerID); err != nil {
		if isAutomationModelValidationError(err) {
			return nil, invalidArgument("Select an available model for this agent.")
		}
		return nil, err
	}
	return settings, nil
}

func validateCustomAutomationFleet(tx *gorm.DB, organizationID uuid.UUID, fleetID string) error {
	if fleetID == "" {
		return nil
	}
	_, err := models.FindEnabledRunnerFleetForOrganization(tx, organizationID, fleetID)
	if errors.Is(err, models.ErrRunnerFleetNotFound) || errors.Is(err, models.ErrOrganizationRunnersDisabled) {
		return grpcerrors.InvalidArgument(err, "Select an enabled fleet available to this organization.")
	}
	return err
}

func parseCustomAutomationSettings(
	tx *gorm.DB,
	factory *models.Factory,
	input *pb.FactoryCustomAutomation_Settings,
) (*customAutomationSettings, error) {
	if input == nil {
		return nil, invalidArgument("settings are required")
	}
	triggers, startMode, scheduleSettings, err := parseCustomAutomationTriggers(input)
	if err != nil {
		return nil, err
	}
	if err := validateCustomAutomationRunContext(input.RunsOnTask, triggers); err != nil {
		return nil, err
	}
	if err := validateCustomAutomationWebhooks(tx, factory, triggers); err != nil {
		return nil, err
	}
	if err := validatePROpenedRepositoryAccess(tx, factory, triggers); err != nil {
		return nil, err
	}

	steps := make([]runner.AgentStep, 0, len(input.GetSteps()))
	for _, step := range input.GetSteps() {
		parsed := runner.AgentStep{
			Name:    strings.TrimSpace(step.GetName()),
			Secrets: step.GetSecrets(),
		}
		switch step.GetType() {
		case pb.FactoryCustomAutomation_Step_TYPE_PROMPT:
			parsed.Type = runner.AgentStepPrompt
			value := step.GetPrompt()
			parsed.Prompt = &value
		case pb.FactoryCustomAutomation_Step_TYPE_BASH:
			parsed.Type = runner.AgentStepBash
			value := step.GetCommand()
			parsed.Command = &value
		case pb.FactoryCustomAutomation_Step_TYPE_JAVASCRIPT:
			parsed.Type = runner.AgentStepJavaScript
			value := step.GetCommand()
			parsed.Command = &value
		default:
			return nil, invalidArgument("step type must be prompt, bash, or javascript")
		}
		steps = append(steps, parsed)
	}
	if err := runner.ValidateAgentSteps(steps); err != nil {
		return nil, invalidArgument(err.Error())
	}
	agent, err := customAutomationAgent(tx, factory, input.GetAgent(), steps)
	if err != nil {
		return nil, err
	}
	if agent == nil || !isFactoryAgentHarness(agent.component()) {
		return nil, invalidArgument("agent component is not supported")
	}
	if input.MaxSimultaneousRuns != nil && input.GetMaxSimultaneousRuns() < 1 {
		return nil, invalidArgument("Maximum simultaneous runs must be at least 1.")
	}
	timeout := int(input.GetExecutionTimeoutSeconds())
	if timeout <= 0 {
		timeout = prFeedbackTimeoutSeconds
	}
	return &customAutomationSettings{
		FleetID:                 strings.TrimSpace(input.GetFleetId()),
		keepExistingRunLimits:   input.MaxSimultaneousRuns == nil,
		MaxSimultaneousRuns:     int(input.GetMaxSimultaneousRuns()),
		StartMode:               startMode,
		Schedule:                scheduleSettings,
		Triggers:                triggers,
		Agent:                   agent,
		Steps:                   steps,
		Icon:                    strings.TrimSpace(input.GetIcon()),
		ExecutionTimeoutSeconds: timeout,
		RunsOnTask:              input.RunsOnTask,
		SkipSetupCommands:       input.SkipSetupCommands,
		SkipRepositoryCheckout:  input.SkipRepositoryCheckout,
	}, nil
}

func validateCustomAutomationRunContext(runsOnTask *bool, triggers []customAutomationTrigger) error {
	if runsOnTask == nil {
		return nil
	}
	for _, trigger := range triggers {
		if len(trigger.RunContext) > 0 {
			continue
		}
		if *runsOnTask && trigger.Mode == pb.FactoryCustomAutomation_START_MODE_SCHEDULED {
			return invalidArgument("A schedule runs with no task.")
		}
		if *runsOnTask && trigger.Mode == pb.FactoryCustomAutomation_START_MODE_WEBHOOK {
			return invalidArgument("A webhook runs with no task.")
		}
		if !*runsOnTask && (trigger.Mode == pb.FactoryCustomAutomation_START_MODE_AUTOMATIC ||
			trigger.Mode == pb.FactoryCustomAutomation_START_MODE_ON_LEAVE || trigger.Mode == pb.FactoryCustomAutomation_START_MODE_PR_UPDATED) {
			return invalidArgument("This trigger runs on a task.")
		}
	}
	return nil
}

func validateCustomAutomationWebhooks(tx *gorm.DB, factory *models.Factory, triggers []customAutomationTrigger) error {
	for _, trigger := range triggers {
		if trigger.Mode != pb.FactoryCustomAutomation_START_MODE_WEBHOOK || trigger.GitHubPullRequest != nil {
			continue
		}
		webhookID, err := uuid.Parse(trigger.WebhookID)
		if err != nil {
			return invalidArgument("Select a webhook from this workspace.")
		}
		_, err = models.FindFactoryWebhook(tx, factory.OrganizationID, factory.ID, webhookID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return invalidArgument("Select a webhook from this workspace.")
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func parseCustomAutomationTriggers(
	input *pb.FactoryCustomAutomation_Settings,
) ([]customAutomationTrigger, pb.FactoryCustomAutomation_StartMode, *pb.FactoryCustomAutomation_Schedule, error) {
	if len(input.GetTriggers()) == 0 {
		if input.GetStartMode() != pb.FactoryCustomAutomation_START_MODE_MANUAL &&
			input.GetStartMode() != pb.FactoryCustomAutomation_START_MODE_AUTOMATIC &&
			input.GetStartMode() != pb.FactoryCustomAutomation_START_MODE_PR_UPDATED &&
			input.GetStartMode() != pb.FactoryCustomAutomation_START_MODE_SCHEDULED &&
			input.GetStartMode() != pb.FactoryCustomAutomation_START_MODE_ON_LEAVE {
			return nil, 0, nil, invalidArgument("Choose Manual, Automatic, Schedule, or When a task leaves the column.")
		}
		var schedule *pb.FactoryCustomAutomation_Schedule
		if input.GetStartMode() == pb.FactoryCustomAutomation_START_MODE_SCHEDULED {
			parsed, err := parseCustomAutomationSchedule(input.GetSchedule())
			if err != nil {
				return nil, 0, nil, err
			}
			schedule = parsed
		}
		return []customAutomationTrigger{{
			Mode: input.GetStartMode(), Schedule: schedule,
		}}, input.GetStartMode(), schedule, nil
	}

	triggers := make([]customAutomationTrigger, 0, len(input.GetTriggers()))
	manualCount := 0
	automaticCount := 0
	openedCount := 0
	updatedCount := 0
	leaveCount := 0
	var onlySchedule *pb.FactoryCustomAutomation_Schedule
	scheduledCount := 0
	webhooks := map[string]bool{}
	hasAutomatic := false
	hasLeave := false
	hasManual := false
	for index, trigger := range input.GetTriggers() {
		mode := trigger.GetStartMode()
		var schedule *pb.FactoryCustomAutomation_Schedule
		webhookID := ""
		contexts := trigger.GetRunContext()
		switch mode {
		case pb.FactoryCustomAutomation_START_MODE_MANUAL:
			manualCount++
			hasManual = true
		case pb.FactoryCustomAutomation_START_MODE_AUTOMATIC:
			automaticCount++
			hasAutomatic = true
		case pb.FactoryCustomAutomation_START_MODE_PR_OPENED:
			openedCount++
			if len(contexts) == 0 {
				contexts = []string{"workspace"}
			}
		case pb.FactoryCustomAutomation_START_MODE_PR_UPDATED:
			updatedCount++
			if len(contexts) == 0 {
				contexts = []string{"task"}
			}
		case pb.FactoryCustomAutomation_START_MODE_ON_LEAVE:
			leaveCount++
			hasLeave = true
		case pb.FactoryCustomAutomation_START_MODE_SCHEDULED:
			parsed, err := parseCustomAutomationSchedule(trigger.GetSchedule())
			if err != nil {
				return nil, 0, nil, err
			}
			schedule = parsed
			scheduledCount++
			onlySchedule = parsed
		case pb.FactoryCustomAutomation_START_MODE_WEBHOOK:
			id, err := uuid.Parse(strings.TrimSpace(trigger.GetWebhookId()))
			if err != nil {
				return nil, 0, nil, invalidArgument("Select a webhook.")
			}
			webhookID = id.String()
			if webhooks[webhookID] {
				return nil, 0, nil, invalidArgument("Choose each webhook once.")
			}
			webhooks[webhookID] = true
		default:
			return nil, 0, nil, invalidArgument("Choose Manual, Automatic, Schedule, Webhook, or When a task leaves the column.")
		}
		if len(contexts) > 0 {
			for index, context := range contexts {
				if context != "task" && context != "workspace" {
					return nil, 0, nil, invalidArgument("Choose task or workspace as the trigger run context.")
				}
				if slices.Contains(contexts[:index], context) {
					return nil, 0, nil, invalidArgument("Choose each trigger run context once.")
				}
				if context == "task" && (mode == pb.FactoryCustomAutomation_START_MODE_SCHEDULED || mode == pb.FactoryCustomAutomation_START_MODE_WEBHOOK || mode == pb.FactoryCustomAutomation_START_MODE_PR_OPENED) {
					return nil, 0, nil, invalidArgument("This trigger runs without a task.")
				}
				if context == "workspace" && (mode == pb.FactoryCustomAutomation_START_MODE_AUTOMATIC || mode == pb.FactoryCustomAutomation_START_MODE_ON_LEAVE || mode == pb.FactoryCustomAutomation_START_MODE_PR_UPDATED) {
					return nil, 0, nil, invalidArgument("This trigger runs on a task.")
				}
			}
		}
		if trigger != nil && trigger.IncludeDrafts != nil && mode != pb.FactoryCustomAutomation_START_MODE_PR_OPENED {
			return nil, 0, nil, invalidArgument("Only On PR opened can include drafts.")
		}
		if trigger.OnlyOrgMembers != nil && mode != pb.FactoryCustomAutomation_START_MODE_PR_OPENED {
			return nil, 0, nil, invalidArgument("Only On PR opened can filter by GitHub organization membership.")
		}
		triggers = append(triggers, customAutomationTrigger{Index: index, Mode: mode, Schedule: schedule, WebhookID: webhookID, RunContext: contexts, IncludeDrafts: trigger.IncludeDrafts, OnlyOrgMembers: trigger.OnlyOrgMembers})
	}
	if manualCount > 1 || automaticCount > 1 || leaveCount > 1 || openedCount > 1 || updatedCount > 1 {
		return nil, 0, nil, invalidArgument("Choose each event trigger once.")
	}
	startMode := pb.FactoryCustomAutomation_START_MODE_MANUAL
	if hasAutomatic {
		startMode = pb.FactoryCustomAutomation_START_MODE_AUTOMATIC
	} else if updatedCount > 0 {
		startMode = pb.FactoryCustomAutomation_START_MODE_PR_UPDATED
	} else if hasLeave {
		startMode = pb.FactoryCustomAutomation_START_MODE_ON_LEAVE
	} else if scheduledCount > 0 {
		startMode = pb.FactoryCustomAutomation_START_MODE_SCHEDULED
	} else if len(webhooks) > 0 {
		startMode = pb.FactoryCustomAutomation_START_MODE_WEBHOOK
	} else if openedCount > 0 {
		startMode = pb.FactoryCustomAutomation_START_MODE_PR_OPENED
	} else if !hasManual {
		startMode = pb.FactoryCustomAutomation_START_MODE_UNSPECIFIED
	}
	if scheduledCount != 1 {
		onlySchedule = nil
	}
	return triggers, startMode, onlySchedule, nil
}

func parseCustomAutomationSchedule(
	input *pb.FactoryCustomAutomation_Schedule,
) (*pb.FactoryCustomAutomation_Schedule, error) {
	if input == nil {
		return nil, invalidArgument("Enter a cron expression and UTC offset.")
	}
	config, err := scheduledIntakeSchedule(map[string]string{
		"type": "cron", "cronExpression": input.GetCronExpression(),
		"timezone": strconv.FormatFloat(input.GetUtcOffset(), 'f', -1, 64),
	})
	if err != nil {
		return nil, err
	}
	return &pb.FactoryCustomAutomation_Schedule{
		CronExpression: *config.CronExpression, UtcOffset: input.GetUtcOffset(),
	}, nil
}

func customAutomationAgent(tx *gorm.DB, factory *models.Factory, input *pb.FactoryAppTemplateAgent, steps []runner.AgentStep) (*intakeAgent, error) {
	if input == nil || strings.TrimSpace(input.GetComponent()) == "" {
		if input.GetCursorVariant() != "" {
			return nil, invalidArgument("Select a Grok Build model for this variant.")
		}
		if !runner.HasPromptSteps(steps) {
			return &intakeAgent{Component: models.SuperPlaneRunnerComponent}, nil
		}
		return resolveIntakeAgent(tx, factory), nil
	}
	agent := &intakeAgent{
		Component:     strings.TrimSpace(input.GetComponent()),
		CursorVariant: input.GetCursorVariant(),
		Model:         strings.TrimSpace(input.GetModel()),
	}
	source := strings.TrimSpace(input.GetCredentialSource())
	integrationName := strings.TrimSpace(input.GetCredentialIntegrationName())
	if agent.Component == models.CursorRunnerComponent && (source != runner.CredentialsSourceSubscription || integrationName != "") {
		return nil, invalidArgument("Use a member subscription for Grok Build.")
	}
	switch source {
	case "", runner.CredentialsSourceSecret, runner.CredentialsSourceIntegration, runner.CredentialsSourceHosted:
	case runner.CredentialsSourceSubscription:
		if models.SubscriptionProviderForRunner(agent.Component) == "" {
			return nil, invalidArgument("A subscription uses Codex, Claude Code, or Grok Build.")
		}
	default:
		return nil, invalidArgument("agent credential source is not supported")
	}
	if source == runner.CredentialsSourceIntegration && integrationName == "" {
		return nil, invalidArgument("agent credential integration name is required")
	}
	// Run SuperPlane Agent has no credential field. A hosted source is the
	// workspace model, and storing it makes node setup fail.
	if agent.Component == models.SuperPlaneRunnerComponent {
		return agent, nil
	}
	if source == runner.CredentialsSourceIntegration && agent.Component == "runnerOpenRouter" {
		integration, err := factoryAutomationIntegrationByName(tx, factory.OrganizationID, integrationName)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, invalidArgument("Select an available agent integration.")
		}
		if err != nil {
			return nil, err
		}
		installed := intakeAgentFromIntegration(integration)
		if installed == nil || installed.Component != agent.Component {
			return nil, invalidArgument("Select an integration that supports this agent.")
		}
		agent.LLMProvider = installed.LLMProvider
	}
	if source != "" {
		agent.Credentials = map[string]any{"source": source}
		if integrationName != "" {
			agent.Credentials["integration"] = map[string]any{"name": integrationName}
		}
		return agent, nil
	}
	workspace := resolveIntakeAgent(tx, factory)
	if workspace != nil && workspace.Component == agent.Component {
		agent.Credentials = workspace.Credentials
		agent.LLMProvider = workspace.LLMProvider
		if agent.Model == "" {
			agent.Model = workspace.Model
		}
	}
	return agent, nil
}

func buildCustomAutomationCanvas(
	tx *gorm.DB,
	factory *models.Factory,
	name string,
	settings *customAutomationSettings,
) (*yaml.Canvas, error) {
	if settings.PublishReviewCheck {
		if settings.Agent != nil && settings.Agent.Component == models.CursorRunnerComponent {
			return nil, invalidArgument("Grok Build cannot run RoboRev. Select a supported model source before enabling code review.")
		}
		if len(settings.Triggers) != 2 || !slices.ContainsFunc(settings.Triggers, func(t customAutomationTrigger) bool {
			return t.Mode == pb.FactoryCustomAutomation_START_MODE_MANUAL && settings.manualTriggerSupportsTask(t) && !settings.manualTriggerSupportsBoard(t)
		}) {
			return nil, invalidArgument("Use pull_request_updated and a manual task trigger so the review can run again.")
		}
		if settings.MaxSimultaneousRuns > 1 {
			return nil, invalidArgument("Run one review at a time for each pull request.")
		}
		if !settings.EnableReviewer || settings.ColumnKey != models.CanvasColumnKeyVerify ||
			factory.OnboardingConfigValue().EffectiveVCSProvider() != models.ProviderGitHub ||
			!settings.hasTrigger(pb.FactoryCustomAutomation_START_MODE_PR_UPDATED) {
			return nil, invalidArgument("To publish a review check, enable the reviewer and use pull_request_updated in the GitHub Verify stage.")
		}
	}
	if settings.hasPullRequestTrigger() {
		if !customAutomationListensOnWorkspace(factory) || strings.TrimSpace(factory.OnboardingConfigValue().VCSIntegrationID) == "" {
			return nil, invalidArgument("Pull request triggers require a GitHub or Bitbucket workspace connection.")
		}
		// Keep the existing Verify graph and its manual-start and revision identities.
		if settings.ColumnKey == models.CanvasColumnKeyVerify && settings.hasTrigger(pb.FactoryCustomAutomation_START_MODE_PR_UPDATED) {
			if settings.hasTrigger(pb.FactoryCustomAutomation_START_MODE_AUTOMATIC) {
				return nil, invalidArgument("Choose each event trigger once.")
			}
			verifySettings := *settings
			verifySettings.Triggers = slices.Clone(settings.Triggers)
			settings = &verifySettings
			for i := range settings.Triggers {
				if settings.Triggers[i].Mode == pb.FactoryCustomAutomation_START_MODE_PR_UPDATED {
					settings.Triggers[i].Mode = pb.FactoryCustomAutomation_START_MODE_AUTOMATIC
				}
			}
			settings.StartMode = pb.FactoryCustomAutomation_START_MODE_AUTOMATIC
		}
	}
	if customAutomationUsesDispatch(settings.ColumnKey) {
		return buildDispatchCustomAutomationCanvas(tx, factory, name, settings)
	}
	manual, boardManual := settings.boardManualTrigger()
	if boardManual && len(manual.RunContext) > 0 && !automationspec.Stage(settings.ColumnKey).SupportsBoardManual() {
		return nil, invalidArgument("This stage requires a task for manual launches.")
	}
	config := factory.OnboardingConfigValue()
	provider := config.EffectiveVCSProvider()
	if strings.HasPrefix(settings.ColumnKey, "custom-") {
		return buildCustomStageAutomationCanvas(tx, factory, name, settings, provider)
	}
	repository := strings.TrimSpace(config.AppRepository)
	integrationID := strings.TrimSpace(config.VCSIntegrationID)
	if repository == "" {
		return nil, invalidArgument("workspace repository is required")
	}
	if integrationID == "" {
		return nil, invalidArgument("workspace VCS integration is required")
	}
	workspaceScope := customAutomationListensOnWorkspace(factory)
	if workspaceScope {
		repository = models.WorkspaceRepositoriesExpression
	}
	if settings.hasPullRequestTrigger() || len(settings.Triggers) > 1 || settings.hasWebhookTrigger() ||
		(boardManual && (settings.ColumnKey == models.CanvasColumnKeyImplement || settings.manualTriggerSupportsTask(manual))) {
		doc, err := buildMultiTriggerCustomAutomationCanvas(tx, factory, name, settings, repository, integrationID, provider, workspaceScope)
		if err == nil && settings.PublishReviewCheck {
			attachCodeReviewCheck(doc, integrationID)
		}
		return doc, err
	}
	mode := customAutomationStartModeName(settings.StartMode)
	metadata := models.FactoryAppTemplateMetadataFor(
		models.FactoryAppTemplateCustomAutomationID,
		customAutomationVersion,
		provider,
	)
	template := metadata[models.FactoryAppTemplateMetadataKey].(map[string]any)
	template["startMode"] = mode
	if settings.RunsOnTask != nil {
		template["runsOnTask"] = *settings.RunsOnTask
	}
	if settings.Icon != "" {
		template["icon"] = settings.Icon
	}

	triggerConfiguration := map[string]any{
		"repository":              repository,
		"actions":                 prFeedbackTriggerActions(provider),
		"onlyFactoryPullRequests": true,
	}
	if provider == models.ProviderGitHub {
		triggerConfiguration["ignoreDrafts"] = true
	}
	triggerID := customAutomationTriggerID
	triggerName := "On Pull Request"
	triggerComponent := prFeedbackTriggerComponent(provider)
	triggerIntegration := &yaml.IntegrationRef{ID: integrationID}
	if settings.StartMode == pb.FactoryCustomAutomation_START_MODE_SCHEDULED {
		// A new identity retires the old scheduling chain through canvas publication.
		// Never reuse a deleted identity: its pending requests can still exist.
		triggerID = "schedule-" + uuid.NewString()
		triggerName, triggerComponent, triggerIntegration = "Schedule", "schedule", nil
		triggerConfiguration = map[string]any{
			"type": "cron", "cronExpression": settings.Schedule.GetCronExpression(),
			"timezone": strconv.FormatFloat(settings.Schedule.GetUtcOffset(), 'f', -1, 64),
		}
	}
	manualWithoutTask := settings.runsWithoutTask() && settings.StartMode == pb.FactoryCustomAutomation_START_MODE_MANUAL
	taskTrigger := customAutomationListensForTask(settings.ColumnKey, settings.StartMode)
	var environment []any
	switch {
	case manualWithoutTask:
		environment = customAutomationCheckoutEnvironment(factory, pb.FactoryCustomAutomation_START_MODE_SCHEDULED, githubHostForFactory(tx, factory), false)
	case taskTrigger:
		environment = taskColumnCheckoutEnvironment()
	default:
		environment = customAutomationCheckoutEnvironment(factory, settings.StartMode, githubHostForFactory(tx, factory), workspaceScope)
	}
	runnerConfiguration := customAutomationRunnerConfiguration(tx, factory, settings, environment)

	doc := &yaml.Canvas{
		APIVersion: yaml.APIVersion,
		Kind:       yaml.KindCanvas,
		Metadata: &yaml.CanvasMetadata{
			Name:        name,
			Description: "Run ordered prompt and Bash automation steps.",
		},
		Spec: &yaml.CanvasSpec{
			Nodes: []yaml.Node{
				{
					ID:            triggerID,
					Name:          triggerName,
					Type:          yaml.NodeTypeTrigger,
					Component:     triggerComponent,
					Configuration: triggerConfiguration,
					Integration:   triggerIntegration,
					Metadata:      metadata,
					Position:      yaml.Position{X: 120, Y: 240},
				},
				customAutomationRunnerNode(customAutomationRunnerID, "Verify", settings, runnerConfiguration, 240),
			},
			Edges: []yaml.Edge{
				{SourceID: triggerID, TargetID: customAutomationRunnerID, Channel: "default"},
			},
		},
	}
	if manualWithoutTask {
		trigger := &doc.Spec.Nodes[0]
		trigger.ID = customAutomationColumnStartID
		trigger.Name = "Manual"
		trigger.Component = "start"
		trigger.Configuration = columnStartConfiguration()
		trigger.Integration = nil
		doc.Spec.Edges[0].SourceID = trigger.ID
		doc.Spec.Nodes[1].Name = "Run automation"
		doc.Metadata.Description = "Run prompt and Bash steps with no task."
		if settings.ColumnKey == models.CanvasColumnKeyBacklog {
			attachBacklogScheduleTask(doc, customAutomationRunnerID, provider, settings.Icon, runnerConfiguration)
		}
		return doc, nil
	}
	if settings.ColumnKey == models.CanvasColumnKeyBacklog && settings.StartMode == pb.FactoryCustomAutomation_START_MODE_SCHEDULED {
		attachBacklogScheduleTask(doc, customAutomationRunnerID, provider, settings.Icon, runnerConfiguration)
		return doc, nil
	}
	if taskTrigger {
		trigger := &doc.Spec.Nodes[0]
		trigger.ID = customAutomationTaskTriggerID
		trigger.Name = "On Task"
		trigger.Component = factorycomponent.OnWorkOrderTriggerName
		trigger.Configuration = map[string]any{}
		trigger.Integration = nil
		doc.Spec.Edges[0].SourceID = trigger.ID
		doc.Spec.Nodes[1].Name = "Run automation"
		doc.Metadata.Description = taskColumnRunDescription(settings.ColumnKey)
		if settings.StartMode == pb.FactoryCustomAutomation_START_MODE_ON_LEAVE {
			doc.Metadata.Description = "Run prompt and Bash steps when a task leaves this column."
		}
	}
	if settings.PublishReviewCheck {
		attachCodeReviewCheck(doc, integrationID)
	}
	return doc, nil
}

func attachCodeReviewCheck(doc *yaml.Canvas, integrationID string) {
	const head = "{{ root().data.pull_request.head.sha }}"
	for i := range doc.Spec.Nodes {
		node := &doc.Spec.Nodes[i]
		if node.ID == customAutomationTriggerID {
			node.Configuration["actions"] = []any{"opened", "reopened", "synchronize", "ready_for_review", "edited"}
			node.Metadata[models.FactoryAppTemplateMetadataKey].(map[string]any)["publishReviewCheck"] = true
		}
		if node.ID == customAutomationRunnerID {
			node.Concurrency = &yaml.ConcurrencySpec{Key: reviewQueueKey}
			env, _ := node.Configuration["environment"].([]any)
			node.Configuration["environment"] = append(env, checkoutEnvironmentVar("REVIEW_HEAD", head), checkoutEnvironmentVar("REVIEW_RUN_ID", "{{ run().id }}"))
		}
	}
	for i, edge := range doc.Spec.Edges {
		if edge.SourceID != customAutomationTriggerID || edge.TargetID != customAutomationRunnerID {
			continue
		}
		doc.Spec.Edges[i].TargetID = reviewCheckNodeID
		doc.Spec.Edges = append(doc.Spec.Edges, yaml.Edge{SourceID: reviewCheckNodeID, TargetID: customAutomationRunnerID, Channel: "default"})
		doc.Spec.Nodes = append(doc.Spec.Nodes, yaml.Node{
			ID: reviewCheckNodeID, Name: "Publish code review check", Type: yaml.NodeTypeAction,
			Component: prFeedbackCheckComponent, Integration: &yaml.IntegrationRef{ID: integrationID},
			Configuration: map[string]any{
				"repository": prFeedbackEventRepositoryExpression, "pullNumber": prFeedbackPRNumberExpression(),
				"assessedSha": head, "context": pulls.CodeReviewCheckName,
				"state": "pending", "reason": "SuperPlane is reviewing this commit.", "resultUrl": "{{ run().url }}",
				"followStep": customAutomationRunnerID,
			}, Position: yaml.Position{X: 320, Y: 240},
		})
		return
	}
}

func customAutomationColumnAllowed(column string) bool {
	return models.ValidCanvasColumnKey(column)
}

func customAutomationUsesDispatch(column string) bool {
	return strings.HasPrefix(column, "phase-")
}

func buildDispatchCustomAutomationCanvas(tx *gorm.DB, factory *models.Factory, name string, settings *customAutomationSettings) (*yaml.Canvas, error) {
	if len(settings.Triggers) != 1 || settings.Triggers[0].Mode != pb.FactoryCustomAutomation_START_MODE_MANUAL || settings.runsWithoutTask() {
		return nil, invalidArgument("A phase requires one manual trigger and runs on a task.")
	}
	if len(settings.Triggers[0].RunContext) > 1 {
		return nil, invalidArgument("A phase requires one manual trigger and runs on a task.")
	}
	metadata := customAutomationNodeMetadata(factory.OnboardingConfigValue().EffectiveVCSProvider(), settings.Icon, settings.RunsOnTask,
		func(template map[string]any) { template["startMode"] = "manual" })
	environment := []any{
		checkoutEnvironmentVar("REPO", "{{ task().repository }}"),
		checkoutEnvironmentVar("REPO_URL", "{{ task().repository_url }}"),
		checkoutEnvironmentVar("BASE", "{{ task().default_branch }}"),
	}
	return &yaml.Canvas{
		APIVersion: yaml.APIVersion, Kind: yaml.KindCanvas,
		Metadata: &yaml.CanvasMetadata{Name: name, Description: "Run prompt and Bash steps for a task."},
		Spec: &yaml.CanvasSpec{
			Nodes: []yaml.Node{
				{ID: "on-run", Name: "On Run", Type: yaml.NodeTypeTrigger, Component: "onRun", Configuration: map[string]any{}, Metadata: metadata},
				customAutomationRunnerNode(customAutomationRunnerID, "Run automation", settings, customAutomationRunnerConfiguration(tx, factory, settings, environment), 240),
			},
			Edges: []yaml.Edge{{SourceID: "on-run", TargetID: customAutomationRunnerID, Channel: "default"}},
		},
	}, nil
}

func customAutomationUsesTaskTrigger(column string) bool {
	return column == models.CanvasColumnKeyBacklog || column == models.CanvasColumnKeyImplement || column == models.CanvasColumnKeyDone
}

func customAutomationListensForTask(column string, mode pb.FactoryCustomAutomation_StartMode) bool {
	if mode == pb.FactoryCustomAutomation_START_MODE_SCHEDULED {
		return false
	}
	return customAutomationUsesTaskTrigger(column) || mode == pb.FactoryCustomAutomation_START_MODE_ON_LEAVE
}

func taskColumnRunDescription(column string) string {
	switch column {
	case models.CanvasColumnKeyImplement:
		return "Run prompt and Bash steps for an Implement task."
	case models.CanvasColumnKeyDone:
		return "Run prompt and Bash steps for a Done task."
	default:
		return "Run prompt and Bash steps for a Backlog task."
	}
}

func taskColumnCheckoutEnvironment() []any {
	return []any{
		checkoutEnvironmentVar("REPO", "{{ $['On Task'].data.workOrder.repository }}"),
		checkoutEnvironmentVar("REPO_URL", "{{ $['On Task'].data.workOrder.repository_url }}"),
		checkoutEnvironmentVar("BASE", "{{ $['On Task'].data.workOrder.default_branch }}"),
	}
}

func buildMultiTriggerCustomAutomationCanvas(
	tx *gorm.DB,
	factory *models.Factory,
	name string,
	settings *customAutomationSettings,
	repository, integrationID, provider string,
	workspaceScope bool,
) (*yaml.Canvas, error) {
	githubHost := githubHostForFactory(tx, factory)
	backlog := settings.ColumnKey == models.CanvasColumnKeyBacklog
	taskColumn := customAutomationUsesTaskTrigger(settings.ColumnKey)
	var taskKinds []string
	var taskIndexes []any
	var schedules []customAutomationTrigger
	var webhooks []customAutomationTrigger
	var columnManual []customAutomationTrigger
	var verifyLeaves []customAutomationTrigger
	for _, trigger := range settings.Triggers {
		switch trigger.Mode {
		case pb.FactoryCustomAutomation_START_MODE_MANUAL:
			if settings.manualTriggerSupportsBoard(trigger) {
				columnManual = append(columnManual, trigger)
			}
			if !settings.manualTriggerSupportsTask(trigger) {
				continue
			}
			taskKinds = append(taskKinds, "manual")
			taskIndexes = append(taskIndexes, trigger.Index)
		case pb.FactoryCustomAutomation_START_MODE_AUTOMATIC:
			taskKinds = append(taskKinds, "automatic")
			taskIndexes = append(taskIndexes, trigger.Index)
		case pb.FactoryCustomAutomation_START_MODE_ON_LEAVE:
			if settings.ColumnKey == models.CanvasColumnKeyVerify {
				verifyLeaves = append(verifyLeaves, trigger)
				continue
			}
			taskKinds = append(taskKinds, "leave")
			taskIndexes = append(taskIndexes, trigger.Index)
		case pb.FactoryCustomAutomation_START_MODE_WEBHOOK:
			webhooks = append(webhooks, trigger)
		case pb.FactoryCustomAutomation_START_MODE_PR_OPENED, pb.FactoryCustomAutomation_START_MODE_PR_UPDATED:
			// PR events have their own runners and subscriptions.
		default:
			schedules = append(schedules, trigger)
		}
	}
	hasTask := len(taskKinds) > 0
	noTask := len(schedules) > 0 || len(webhooks) > 0 || len(columnManual) > 0
	hasAutomatic := false
	hasManual := false
	for _, kind := range taskKinds {
		if kind == "automatic" {
			hasAutomatic = true
		}
		if kind == "manual" {
			hasManual = true
		}
	}

	nodes := make([]yaml.Node, 0, len(settings.Triggers)+4)
	edges := make([]yaml.Edge, 0, len(settings.Triggers)+3)
	if hasTask {
		taskTriggerID := customAutomationTriggerID
		taskName := "On Pull Request"
		taskComponent := prFeedbackTriggerComponent(provider)
		taskIntegration := &yaml.IntegrationRef{ID: integrationID}
		taskConfiguration := map[string]any{
			"repository":              repository,
			"actions":                 prFeedbackTriggerActions(provider),
			"onlyFactoryPullRequests": true,
		}
		if provider == models.ProviderGitHub {
			taskConfiguration["ignoreDrafts"] = true
		}
		taskEnvironment := customAutomationCheckoutEnvironment(factory, pb.FactoryCustomAutomation_START_MODE_MANUAL, githubHost, workspaceScope)
		runnerName := "Verify"
		if taskColumn {
			taskTriggerID = customAutomationTaskTriggerID
			taskName = "On Task"
			taskComponent = factorycomponent.OnWorkOrderTriggerName
			taskIntegration = nil
			taskConfiguration = map[string]any{}
			taskEnvironment = taskColumnCheckoutEnvironment()
			runnerName = "Run on task"
			if backlog && noTask {
				runnerName = backlogTaskRunnerName
				taskEnvironment = backlogSharedCheckoutEnvironment(factory, githubHost)
			}
		}
		nodes = append(nodes, yaml.Node{
			ID:            taskTriggerID,
			Name:          taskName,
			Type:          yaml.NodeTypeTrigger,
			Component:     taskComponent,
			Configuration: taskConfiguration,
			Integration:   taskIntegration,
			Metadata: customAutomationNodeMetadata(provider, settings.Icon, settings.RunsOnTask, func(template map[string]any) {
				if hasAutomatic {
					template["startMode"] = "automatic"
				} else if !hasManual && slices.Contains(taskKinds, "leave") {
					template["startMode"] = "leave"
				} else {
					template["startMode"] = "manual"
				}
				template["triggerKinds"] = stringsToAny(taskKinds)
				template["triggerIndexes"] = taskIndexes
				if hasManual && hasAutomatic {
					template["manualStart"] = true
				}
			}),
			Position: yaml.Position{X: 120, Y: 240},
		})
		edges = append(edges, yaml.Edge{SourceID: taskTriggerID, TargetID: customAutomationRunnerID, Channel: "default"})
		nodes = append(nodes, customAutomationRunnerNode(
			customAutomationRunnerID, runnerName, settings, customAutomationRunnerConfiguration(tx, factory, settings, taskEnvironment), 240,
		))
	}

	shareRunner := backlog && hasTask && noTask
	scheduleRunnerID := customAutomationRunnerID
	if hasTask && !shareRunner {
		scheduleRunnerID = customAutomationScheduleRunnerID
	}
	if noTask {
		for offset, schedule := range schedules {
			triggerID := "schedule-" + uuid.NewString()
			nodes = append(nodes, yaml.Node{
				ID:        triggerID,
				Name:      "Schedule",
				Type:      yaml.NodeTypeTrigger,
				Component: "schedule",
				Configuration: map[string]any{
					"type": "cron", "cronExpression": schedule.Schedule.GetCronExpression(),
					"timezone": strconv.FormatFloat(schedule.Schedule.GetUtcOffset(), 'f', -1, 64),
				},
				Metadata: customAutomationNodeMetadata(provider, settings.Icon, settings.RunsOnTask, func(template map[string]any) {
					template["startMode"] = "scheduled"
					template["triggerIndex"] = schedule.Index
				}),
				Position: yaml.Position{X: 120, Y: 240 + (offset+1)*180},
			})
			edges = append(edges, yaml.Edge{SourceID: triggerID, TargetID: scheduleRunnerID, Channel: "default"})
		}
		for offset, webhook := range webhooks {
			node := customAutomationWebhookNode(provider, integrationID, settings, webhook, 240+(len(schedules)+offset+1)*180)
			nodes = append(nodes, node)
			edges = append(edges, yaml.Edge{SourceID: node.ID, TargetID: scheduleRunnerID, Channel: "default"})
		}
		for _, manual := range columnManual {
			nodes = append(nodes, customAutomationBoardManualNode(provider, settings, manual, 80))
			edges = append(edges, yaml.Edge{SourceID: customAutomationColumnStartID, TargetID: scheduleRunnerID, Channel: "default"})
		}
		if !shareRunner {
			scheduleConfiguration := customAutomationRunnerConfiguration(
				tx, factory, settings,
				customAutomationCheckoutEnvironment(factory, pb.FactoryCustomAutomation_START_MODE_SCHEDULED, githubHost, false),
			)
			runnerName := "Run schedule"
			if !hasTask {
				runnerName = "Verify"
			}
			if backlog {
				runnerName = backlogTaskRunnerName
			} else if taskColumn {
				runnerName = "Run automation"
			}
			nodes = append(nodes, customAutomationRunnerNode(scheduleRunnerID, runnerName, settings, scheduleConfiguration, 480))
		}
	}
	if len(verifyLeaves) > 0 {
		leaveIndexes := make([]any, 0, len(verifyLeaves))
		for _, leave := range verifyLeaves {
			leaveIndexes = append(leaveIndexes, leave.Index)
		}
		nodes = append(nodes, yaml.Node{
			ID:            customAutomationTaskTriggerID,
			Name:          "On Task",
			Type:          yaml.NodeTypeTrigger,
			Component:     factorycomponent.OnWorkOrderTriggerName,
			Configuration: map[string]any{},
			Metadata: customAutomationNodeMetadata(provider, settings.Icon, settings.RunsOnTask, func(template map[string]any) {
				template["startMode"] = "leave"
				template["triggerKinds"] = stringsToAny([]string{"leave"})
				template["triggerIndexes"] = leaveIndexes
			}),
			Position: yaml.Position{X: 120, Y: 600},
		})
		edges = append(edges, yaml.Edge{SourceID: customAutomationTaskTriggerID, TargetID: customAutomationLeaveRunnerID, Channel: "default"})
		nodes = append(nodes, customAutomationRunnerNode(
			customAutomationLeaveRunnerID,
			"Run automation",
			settings,
			customAutomationRunnerConfiguration(tx, factory, settings, taskColumnCheckoutEnvironment()),
			600,
		))
	}
	description := "Run ordered prompt and Bash automation steps."
	if backlog && len(schedules) > 0 && hasTask {
		description = "Run prompt and Bash steps on a schedule or for a Backlog task."
	} else if backlog && len(schedules) > 0 {
		description = "Run prompt and Bash steps on a schedule. The agent creates a task."
	} else if backlog && hasTask {
		description = "Run prompt and Bash steps for a Backlog task."
	} else if taskColumn && len(schedules) > 0 && hasTask {
		description = "Run prompt and Bash steps on a schedule or for a task."
	} else if taskColumn && len(schedules) > 0 {
		description = "Run prompt and Bash steps on a schedule."
	} else if taskColumn && hasTask && len(columnManual) == 0 {
		description = taskColumnRunDescription(settings.ColumnKey)
	}
	doc := &yaml.Canvas{
		APIVersion: yaml.APIVersion,
		Kind:       yaml.KindCanvas,
		Metadata:   &yaml.CanvasMetadata{Name: name, Description: description},
		Spec:       &yaml.CanvasSpec{Nodes: nodes, Edges: edges},
	}
	if noTask {
		for i := range doc.Spec.Nodes {
			if doc.Spec.Nodes[i].ID != scheduleRunnerID {
				continue
			}
			if backlog {
				attachBacklogScheduleTask(doc, scheduleRunnerID, provider, settings.Icon, doc.Spec.Nodes[i].Configuration)
			} else {
				markNoTaskRunner(&doc.Spec.Nodes[i], provider, settings.Icon)
			}
			if len(webhooks) > 0 {
				appendCustomAutomationPromptInstructions(doc.Spec.Nodes[i].Configuration, webhookPayloadInstructions)
				doc.Metadata.Description = "Run prompt and Bash steps when a webhook receives a request."
				if backlog {
					doc.Metadata.Description += " The agent creates a task."
				}
			}
			setGitHubPullRequestPayloadEnv(doc.Spec.Nodes[i].Configuration, settings.hasGitHubPullRequestActivity())
			break
		}
	}
	appendCustomAutomationPRBranches(tx, factory, settings, doc.Spec, githubHost, integrationID, provider)
	return doc, nil
}

func setGitHubPullRequestPayloadEnv(configuration map[string]any, enabled bool) {
	environment, _ := configuration["environment"].([]any)
	if len(environment) == 0 && !enabled {
		return
	}
	environment = slices.DeleteFunc(slices.Clone(environment), func(item any) bool {
		entry, _ := item.(map[string]any)
		return entry["name"] == "GITHUB_PULL_REQUEST_EVENT"
	})
	if enabled {
		environment = append(environment, checkoutEnvironmentVar("GITHUB_PULL_REQUEST_EVENT", `{{ root().type == "github.pullRequestActivity" ? toJSON(root().data.body) : "" }}`))
	}
	configuration["environment"] = environment
}

func appendCustomAutomationPRBranches(tx *gorm.DB, factory *models.Factory, settings *customAutomationSettings, spec *yaml.CanvasSpec, githubHost, integrationID, provider string) {
	for _, event := range settings.Triggers {
		var trigger, agent yaml.Node
		switch event.Mode {
		case pb.FactoryCustomAutomation_START_MODE_PR_OPENED:
			trigger, agent = buildPullRequestOpenedBranch(tx, factory, settings, event, githubHost, integrationID, provider)
		case pb.FactoryCustomAutomation_START_MODE_PR_UPDATED:
			trigger, agent = buildPullRequestUpdatedBranch(tx, factory, settings, event, githubHost, integrationID, provider)
		default:
			continue
		}
		spec.Nodes = append(spec.Nodes, trigger, agent)
		spec.Edges = append(spec.Edges, yaml.Edge{SourceID: trigger.ID, TargetID: agent.ID, Channel: "default"})
	}
}

func buildPullRequestUpdatedBranch(tx *gorm.DB, factory *models.Factory, settings *customAutomationSettings, updated customAutomationTrigger, githubHost, integrationID, provider string) (yaml.Node, yaml.Node) {
	configuration := map[string]any{
		"repository":              models.WorkspaceRepositoriesExpression,
		"actions":                 prFeedbackTriggerActions(provider),
		"onlyFactoryPullRequests": true,
	}
	if provider == models.ProviderGitHub {
		configuration["ignoreDrafts"] = true
	}
	trigger := yaml.Node{
		ID: customAutomationPRUpdatedTriggerID, Name: "On PR updated", Type: yaml.NodeTypeTrigger,
		Component: prFeedbackTriggerComponent(provider), Configuration: configuration,
		Integration: &yaml.IntegrationRef{ID: integrationID},
		Metadata: customAutomationNodeMetadata(provider, settings.Icon, settings.RunsOnTask, func(template map[string]any) {
			template["startMode"] = models.FactoryCustomAutomationPRUpdatedMode
			template["triggerIndex"] = updated.Index
		}),
		Position: yaml.Position{X: 120, Y: 780},
	}
	environment := customAutomationCheckoutEnvironment(factory, updated.Mode, githubHost, true)
	agent := customAutomationRunnerNode(customAutomationPRUpdatedRunnerID, "Run on PR updated", settings,
		customAutomationRunnerConfiguration(tx, factory, settings, environment), 780)
	return trigger, agent
}

func buildPullRequestOpenedBranch(tx *gorm.DB, factory *models.Factory, settings *customAutomationSettings, opened customAutomationTrigger, githubHost, integrationID, provider string) (yaml.Node, yaml.Node) {
	action := "created"
	if provider == models.ProviderGitHub {
		action = "opened"
	}
	configuration := map[string]any{
		"repository":              models.WorkspaceRepositoriesExpression,
		"actions":                 []any{action},
		"onlyFactoryPullRequests": false,
	}
	if provider == models.ProviderGitHub {
		configuration["ignoreDrafts"] = opened.IncludeDrafts == nil || !*opened.IncludeDrafts
		if opened.OnlyOrgMembers != nil && *opened.OnlyOrgMembers {
			configuration["actions"] = []any{"opened", "labeled", "reopened"}
		}
	}
	y := 960
	if settings.ColumnKey == models.CanvasColumnKeyVerify {
		y = 80
	}
	trigger := yaml.Node{
		ID: customAutomationPROpenedTriggerID, Name: "On PR opened", Type: yaml.NodeTypeTrigger,
		Component: prFeedbackTriggerComponent(provider), Configuration: configuration,
		Integration: &yaml.IntegrationRef{ID: integrationID},
		Metadata: customAutomationNodeMetadata(provider, settings.Icon, settings.RunsOnTask, func(template map[string]any) {
			template["startMode"] = models.FactoryCustomAutomationPROpenedMode
			template["triggerIndex"] = opened.Index
			if opened.IncludeDrafts != nil {
				template["includeDrafts"] = *opened.IncludeDrafts
			}
			if opened.OnlyOrgMembers != nil {
				template["onlyOrgMembers"] = *opened.OnlyOrgMembers
			}
		}),
		Position: yaml.Position{X: 120, Y: y},
	}
	environment := customAutomationCheckoutEnvironment(factory, opened.Mode, githubHost, true)
	environment = append(environment, checkoutEnvironmentVar("PR_URL", "{{ root().data.pr.url }}"))
	runnerConfiguration := customAutomationRunnerConfiguration(tx, factory, settings, environment)
	appendCustomAutomationPromptInstructions(runnerConfiguration, pullRequestOpenedInstructions)
	agent := customAutomationRunnerNode(customAutomationPROpenedRunnerID, "Run on PR opened", settings, runnerConfiguration, y)
	markNoTaskRunner(&agent, provider, settings.Icon)
	return trigger, agent
}

func customAutomationRunnerNode(
	id, name string,
	settings *customAutomationSettings,
	configuration map[string]any,
	y int,
) yaml.Node {
	node := yaml.Node{
		ID:            id,
		Name:          name,
		Type:          yaml.NodeTypeAction,
		Component:     settings.Agent.component(),
		Configuration: configuration,
		Position:      yaml.Position{X: 520, Y: y},
	}
	if settings.MaxSimultaneousRuns > 0 {
		node.Concurrency = &yaml.ConcurrencySpec{Max: &settings.MaxSimultaneousRuns}
	}
	return node
}

func setCustomAutomationReviewer(configuration map[string]any, settings *customAutomationSettings) {
	if configuration[models.EnableReviewerField] != true && !settings.EnableReviewer {
		return
	}
	inputs := []struct{ key, name string }{
		{"review_instructions", "REVIEW_INSTRUCTIONS"},
		{"verification_instructions", "REVIEW_VERIFICATION_INSTRUCTIONS"},
		{"minimum_severity", "REVIEW_MIN_SEVERITY"},
	}
	// A custom stage can reuse its runner. Keep the other canvas variables.
	environment, _ := configuration["environment"].([]any)
	environment = slices.Clone(environment)
	delete(configuration, models.EnableReviewerField)
	if settings.EnableReviewer {
		configuration[models.EnableReviewerField] = true
	}
	for _, input := range inputs {
		value, declared := settings.reviewInputs[input.key]
		managed := declared && settings.EnableReviewer
		if !managed && !slices.Contains(settings.previousReviewInputs, input.key) {
			continue
		}
		environment = slices.DeleteFunc(environment, func(item any) bool {
			entry, _ := item.(map[string]any)
			return strings.TrimSpace(configString(entry, "name")) == input.name
		})
		if managed {
			environment = append(environment, checkoutEnvironmentVar(input.name, automationInputLiteral(value)))
		}
	}
	configuration["environment"] = environment
}

func customAutomationRunnerConfiguration(
	tx *gorm.DB,
	factory *models.Factory,
	settings *customAutomationSettings,
	environment []any,
) map[string]any {
	environmentFrom := []any{
		map[string]any{
			"source":      runner.CredentialsSourceIntegration,
			"integration": map[string]any{"name": resolveVCSInstallationName(tx, factory)},
		},
	}
	for _, secret := range customAutomationSecrets(settings.Steps) {
		environmentFrom = append(environmentFrom, map[string]any{
			"source": runner.EnvironmentFromSourceSecret,
			"secret": map[string]any{"secret": secret},
		})
	}
	configuration := map[string]any{
		"machineType":             settings.fleetID(),
		"executionTimeoutSeconds": settings.ExecutionTimeoutSeconds,
		"environmentFrom":         environmentFrom,
		"environment":             environment,
	}
	setCustomAutomationSteps(configuration, settings.Steps)
	if credentials := settings.Agent.credentials(); credentials != nil && settings.Agent.component() != models.SuperPlaneRunnerComponent {
		configuration["credentials"] = credentials
	}
	if model := settings.model(); model != "" {
		configuration["model"] = model
	}
	settings.Agent.applyLLMProvider(configuration)
	setCustomAutomationReviewer(configuration, settings)
	if settings.SkipSetupCommands != nil {
		configuration[runner.SkipSetupCommandsField] = *settings.SkipSetupCommands
	}
	if settings.SkipRepositoryCheckout != nil {
		configuration[runner.SkipRepositoryCheckoutField] = *settings.SkipRepositoryCheckout
	}
	if settings.AdditionalInstructions != nil {
		configuration["additionalInstructions"] = *settings.AdditionalInstructions
	}
	if settings.ThinkingLevel != "" {
		configuration["thinkingLevel"] = settings.ThinkingLevel
	}
	return configuration
}

func customAutomationNodeMetadata(provider, icon string, runsOnTask *bool, apply func(map[string]any)) map[string]any {
	metadata := models.FactoryAppTemplateMetadataFor(
		models.FactoryAppTemplateCustomAutomationID,
		customAutomationVersion,
		provider,
	)
	template := metadata[models.FactoryAppTemplateMetadataKey].(map[string]any)
	if icon != "" {
		template["icon"] = icon
	}
	apply(template)
	if runsOnTask != nil {
		template["runsOnTask"] = *runsOnTask
	}
	return metadata
}

func customAutomationWebhookNode(provider, integrationID string, settings *customAutomationSettings, webhook customAutomationTrigger, y int) yaml.Node {
	node := yaml.Node{
		ID:            "webhook-" + webhook.WebhookID,
		Name:          "Webhook",
		Type:          yaml.NodeTypeTrigger,
		Component:     factorycomponent.OnWebhookTriggerName,
		Configuration: map[string]any{"webhook": webhook.WebhookID},
		Metadata: customAutomationNodeMetadata(provider, settings.Icon, settings.RunsOnTask, func(template map[string]any) {
			template["startMode"] = "webhook"
			template["triggerIndex"] = webhook.Index
		}),
		Position: yaml.Position{X: 120, Y: y},
	}
	if pr := webhook.GitHubPullRequest; pr != nil {
		actions := pr.Actions
		if len(actions) == 0 {
			actions = []string{"opened"}
		}
		node.ID, node.Name, node.Component = "github-pr-activity", "GitHub Pull Request Activity", "github.onPullRequest"
		node.Integration = &yaml.IntegrationRef{ID: integrationID}
		node.Configuration = map[string]any{"repository": pr.Repository, "actions": stringsToAny(actions), "workspaceActivity": true}
	}
	return node
}

func columnStartConfiguration() map[string]any {
	return map[string]any{
		"templates": []any{
			map[string]any{"name": "Run", "payload": map[string]any{}},
		},
	}
}

func customAutomationBoardManualNode(provider string, settings *customAutomationSettings, trigger customAutomationTrigger, y int) yaml.Node {
	return yaml.Node{
		ID: customAutomationColumnStartID, Name: "Manual", Type: yaml.NodeTypeTrigger,
		Component: "start", Configuration: columnStartConfiguration(),
		Metadata: customAutomationNodeMetadata(provider, settings.Icon, settings.RunsOnTask, func(template map[string]any) {
			template["startMode"] = "manual"
			template["triggerIndex"] = trigger.Index
		}),
		Position: yaml.Position{X: 120, Y: y},
	}
}

func stringsToAny(values []string) []any {
	result := make([]any, len(values))
	for i, value := range values {
		result[i] = value
	}
	return result
}

func attachBacklogScheduleTask(doc *yaml.Canvas, runnerID, provider, icon string, runnerConfiguration map[string]any) {
	var runner *yaml.Node
	for i := range doc.Spec.Nodes {
		if doc.Spec.Nodes[i].ID == runnerID {
			runner = &doc.Spec.Nodes[i]
			break
		}
	}
	if runner == nil {
		return
	}
	runner.Name = backlogTaskRunnerName
	markNoTaskRunner(runner, provider, icon)
	runnerConfiguration["steps"] = backlogTaskSteps(runnerConfiguration["steps"])
	if !customAutomationDocHasNode(doc, customAutomationTaskTriggerID) {
		doc.Metadata.Description = "Run prompt and Bash steps on a schedule. The agent creates a task."
	}
}

// The runner token gives the schedule flow (list and create tasks) only to
// runners marked as scheduled.
func markNoTaskRunner(runner *yaml.Node, provider, icon string) {
	runner.Metadata = customAutomationNodeMetadata(provider, icon, nil, func(template map[string]any) {
		template["startMode"] = "scheduled"
	})
}

func backlogTaskSteps(raw any) []any {
	steps, _ := raw.([]any)
	next := make([]any, 0, len(steps)+1)
	lastPrompt := -1
	for i, item := range steps {
		step, _ := item.(map[string]any)
		if step["type"] == runner.AgentStepPrompt || step["type"] == "prompt" {
			lastPrompt = i
		}
		next = append(next, step)
	}
	if lastPrompt >= 0 {
		step := next[lastPrompt].(map[string]any)
		prompt, _ := step["prompt"].(string)
		step["prompt"] = strings.TrimSpace(stripBacklogTaskInstructions(prompt)) + backlogTaskOutputInstructions
	}
	return next
}

func backlogSharedCheckoutEnvironment(factory *models.Factory, githubHost string) []any {
	config := factory.OnboardingConfigValue()
	repository := strings.TrimSpace(config.AppRepository)
	url := runner.WorkspaceContextRepoURL(config.EffectiveVCSProvider(), repository, githubHost)
	env := []any{
		checkoutEnvironmentVar("REPO", fmt.Sprintf(`{{ root().data.workOrder?.repository ?? "%s" }}`, celString(repository))),
		checkoutEnvironmentVar("REPO_URL", fmt.Sprintf(`{{ root().data.workOrder?.repository_url ?? "%s" }}`, celString(url))),
		checkoutEnvironmentVar("SOURCE_REPO", repository),
	}
	if branch := strings.TrimSpace(config.DefaultBranch); branch != "" {
		env = append(env, checkoutEnvironmentVar("BASE", fmt.Sprintf(`{{ root().data.workOrder?.default_branch ?? "%s" }}`, celString(branch))))
	}
	return env
}

func celString(value string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value)
}

func appendCustomAutomationPromptInstructions(runnerConfiguration map[string]any, instructions string) {
	steps, _ := runnerConfiguration["steps"].([]any)
	for _, item := range steps {
		step, _ := item.(map[string]any)
		if step["type"] != runner.AgentStepPrompt && step["type"] != "prompt" {
			continue
		}
		prompt, _ := step["prompt"].(string)
		step["prompt"] = prompt + instructions
	}
}

func stripBacklogTaskInstructions(prompt string) string {
	for _, suffix := range []string{pullRequestOpenedInstructions, webhookPayloadInstructions, legacyWebhookPayloadInstructions, backlogTaskOutputInstructions, backlogTaskProposalInstructions} {
		prompt = strings.TrimSuffix(prompt, suffix)
	}
	return prompt
}

// customAutomationListensOnWorkspace reports whether a pull request
// automation listens on every workspace repository.
func customAutomationListensOnWorkspace(factory *models.Factory) bool {
	switch factory.OnboardingConfigValue().EffectiveVCSProvider() {
	case models.ProviderGitHub, models.ProviderBitbucket:
		return true
	}
	return false
}

// customAutomationCheckoutEnvironment checks out the pull request that
// started the run. A pull request automation that listens on every workspace
// repository reads the repository from the event.
func customAutomationCheckoutEnvironment(factory *models.Factory, mode pb.FactoryCustomAutomation_StartMode, githubHost string, workspaceScope bool) []any {
	config := factory.OnboardingConfigValue()
	if workspaceScope && mode != pb.FactoryCustomAutomation_START_MODE_SCHEDULED {
		return []any{
			checkoutEnvironmentVar("REPO", prFeedbackEventRepositoryExpression),
			checkoutEnvironmentVar("REPO_URL", runner.WorkspaceContextRepoURL(config.EffectiveVCSProvider(), prFeedbackEventRepositoryExpression, githubHost)),
			checkoutEnvironmentVar("SOURCE_REPO", prFeedbackEventRepositoryExpression),
			checkoutEnvironmentVar("PR_NUMBER", prFeedbackPRNumberExpression()),
			checkoutEnvironmentVar("PR_HEAD", prFeedbackPRHeadExpression()),
		}
	}
	repository := strings.TrimSpace(config.AppRepository)
	url := runner.WorkspaceContextRepoURL(config.EffectiveVCSProvider(), repository, githubHost)
	env := []any{
		checkoutEnvironmentVar("REPO", repository),
		checkoutEnvironmentVar("REPO_URL", url),
		checkoutEnvironmentVar("SOURCE_REPO", repository),
	}
	if mode != pb.FactoryCustomAutomation_START_MODE_SCHEDULED {
		env = append(env, checkoutEnvironmentVar("PR_NUMBER", prFeedbackPRNumberExpression()),
			checkoutEnvironmentVar("PR_HEAD", prFeedbackPRHeadExpression()))
	}
	if branch := strings.TrimSpace(config.DefaultBranch); branch != "" {
		env = append(env, checkoutEnvironmentVar("BASE", branch))
	}
	return env
}

func checkoutEnvironmentVar(name, value string) map[string]any {
	return map[string]any{
		"name":        name,
		"value":       value,
		"valueSource": runner.EnvironmentValueSourceLiteral,
	}
}

func setCustomAutomationSteps(configuration map[string]any, steps []runner.AgentStep) {
	values := make([]any, 0, len(steps))
	for _, step := range steps {
		value := map[string]any{
			"name": step.Name,
			"type": step.Type,
		}
		if step.Prompt != nil {
			value["prompt"] = *step.Prompt
		}
		if step.Command != nil {
			value["command"] = *step.Command
		}
		if len(step.Secrets) > 0 {
			secrets := make([]any, 0, len(step.Secrets))
			for _, secret := range step.Secrets {
				secrets = append(secrets, secret)
			}
			value["secrets"] = secrets
		}
		values = append(values, value)
	}
	// A persistent runner shell can retain a Bash step's cd. Reset it before every step.
	configuration["workingDirectory"] = "."
	configuration["steps"] = values
}

func customAutomationSecrets(steps []runner.AgentStep) []string {
	seen := map[string]struct{}{}
	var result []string
	for _, step := range steps {
		for _, secret := range step.Secrets {
			name := strings.TrimSpace(secret)
			if _, ok := seen[name]; ok {
				continue
			}
			seen[name] = struct{}{}
			result = append(result, name)
		}
	}
	return result
}

func findCustomAutomationCanvas(tx *gorm.DB, factory *models.Factory, rawID string) (*models.Canvas, error) {
	id, err := uuid.Parse(strings.TrimSpace(rawID))
	if err != nil {
		return nil, invalidArgument("automation id must be a UUID")
	}
	canvas, err := models.FindCanvasInTransaction(tx, factory.OrganizationID, id)
	if err != nil {
		return nil, err
	}
	if canvas.FactoryID == nil || *canvas.FactoryID != factory.ID {
		return nil, gorm.ErrRecordNotFound
	}
	version, err := models.FindLiveCanvasVersionByCanvasInTransaction(tx, canvas)
	if err != nil {
		return nil, err
	}
	if models.FactoryAppTemplateID(version.Nodes) != models.FactoryAppTemplateCustomAutomationID && !legacyCustomStageGraph(canvas, version) {
		return nil, invalidArgument("automation is not a custom automation")
	}
	return canvas, nil
}

// Legacy form clients can omit the limit. Preserve each runner's original
// limit on those requests. The concurrency key is always canvas-owned.
func preserveCustomRunnerQueues(live *models.CanvasVersion, doc *yaml.Canvas, keepLimits bool) {
	for i := range doc.Spec.Nodes {
		node := &doc.Spec.Nodes[i]
		if !isFactoryAgentHarness(node.Component) {
			continue
		}
		previous := findIntakeNode(live.Nodes, node.ID)
		for _, baseID := range []string{customAutomationRunnerID, customAutomationPROpenedRunnerID, customAutomationPRUpdatedRunnerID} {
			if previous == nil && strings.HasPrefix(node.ID, baseID+"-") {
				previous = customAutomationAgentForRunner(live.Nodes, baseID)
			}
		}
		if previous == nil || !isFactoryAgentHarness(previous.ComponentName()) {
			continue
		}
		if node.Concurrency != nil && node.Concurrency.Key != "" ||
			previous.Concurrency != nil && previous.Concurrency.Key == reviewQueueKey && findReviewPublisher(live.Nodes) != nil {
			// The review queue belongs to the check. Drop it when the check is disabled.
			continue
		}
		if keepLimits {
			node.Concurrency = nil
			if previous.Concurrency != nil {
				node.Concurrency = &yaml.ConcurrencySpec{Key: previous.Concurrency.Key, Max: previous.Concurrency.Max}
			}
		} else if previous.Concurrency != nil && previous.Concurrency.Key != "" {
			if node.Concurrency == nil {
				node.Concurrency = &yaml.ConcurrencySpec{}
			}
			node.Concurrency.Key = previous.Concurrency.Key
		}
	}
}

// The canvas publisher assigns a fresh ID when a removed check returns.
// Match the GitHub check that owns this context, including restored nodes.
func findReviewPublisher(nodes []models.Node) *models.Node {
	for i := range nodes {
		if nodes[i].ComponentName() == prFeedbackCheckComponent && nodes[i].Configuration["context"] == pulls.CodeReviewCheckName {
			return &nodes[i]
		}
	}
	return nil
}

func preserveCustomAutomationIdentities(version *models.CanvasVersion, doc *yaml.Canvas) error {
	for i := range version.Nodes {
		if version.Nodes[i].Type == models.NodeTypeTrigger {
			preserveCustomAutomationOnRunIdentity(&version.Nodes[i], doc)
			preserveCustomAutomationPRTriggerIdentity(&version.Nodes[i], doc)
		}
	}
	if !customAutomationHasAgent(version.Nodes) {
		return errors.New("custom automation agent is missing")
	}
	for _, baseID := range []string{customAutomationRunnerID, customAutomationPROpenedRunnerID, customAutomationPRUpdatedRunnerID} {
		preserveCustomAutomationRunnerIdentity(version.Nodes, doc, baseID)
	}
	if check := findReviewPublisher(version.Nodes); check != nil {
		renameCustomAutomationNode(doc, reviewCheckNodeID, check.ID)
	}
	return nil
}

func preserveCustomAutomationRunnerIdentity(nodes []models.Node, doc *yaml.Canvas, baseID string) {
	// The task agent and the schedule agent are different steps. Saved node
	// order is not stable, so the schedule agent must not supply the task id.
	current := customAutomationAgentForRunner(nodes, baseID)
	if current == nil {
		return
	}
	for i := range doc.Spec.Nodes {
		node := &doc.Spec.Nodes[i]
		if node.ID != baseID {
			continue
		}
		targetID := current.ID
		if current.ComponentName() != node.Component {
			targetID = baseID + "-" + strings.ToLower(strings.ReplaceAll(node.Component, ".", "-"))
		}
		renameCustomAutomationNode(doc, baseID, targetID)
		return
	}
}

func renameCustomAutomationNode(doc *yaml.Canvas, previous, current string) {
	if previous == current || customAutomationDocHasNode(doc, current) || !customAutomationDocHasNode(doc, previous) {
		return
	}
	for i := range doc.Spec.Nodes {
		node := &doc.Spec.Nodes[i]
		if node.ID == previous {
			node.ID = current
		}
		if node.Component == prFeedbackCheckComponent && node.Configuration["followStep"] == previous {
			node.Configuration["followStep"] = current
		}
	}
	for i := range doc.Spec.Edges {
		if doc.Spec.Edges[i].TargetID == previous {
			doc.Spec.Edges[i].TargetID = current
		}
		if doc.Spec.Edges[i].SourceID == previous {
			doc.Spec.Edges[i].SourceID = current
		}
	}
}

func preserveCustomAutomationOnRunIdentity(previous *models.Node, doc *yaml.Canvas) {
	if previous.ComponentName() != "onRun" {
		return
	}
	for i := range doc.Spec.Nodes {
		trigger := &doc.Spec.Nodes[i]
		if trigger.Component != "onRun" {
			continue
		}
		generatedID := trigger.ID
		trigger.ID = previous.ID
		for j := range doc.Spec.Edges {
			if doc.Spec.Edges[j].SourceID == generatedID {
				doc.Spec.Edges[j].SourceID = previous.ID
			}
		}
		return
	}
}

func customAutomationAgentForRunner(nodes []models.Node, runnerID string) *models.Node {
	var prefixed *models.Node
	prefix := runnerID + "-"
	for i := range nodes {
		node := &nodes[i]
		if !isFactoryAgentHarness(node.ComponentName()) {
			continue
		}
		if node.ID == runnerID {
			return node
		}
		if strings.HasPrefix(node.ID, prefix) {
			prefixed = node
		}
	}
	return prefixed
}

func customAutomationHasAgent(nodes []models.Node) bool {
	for i := range nodes {
		if isFactoryAgentHarness(nodes[i].ComponentName()) {
			return true
		}
	}
	return false
}

func customAutomationDocHasNode(doc *yaml.Canvas, id string) bool {
	for i := range doc.Spec.Nodes {
		if doc.Spec.Nodes[i].ID == id {
			return true
		}
	}
	return false
}

func preserveCustomAutomationPRTriggerIdentity(previous *models.Node, doc *yaml.Canvas) {
	if previous.ComponentName() != "github.onPullRequest" && previous.ComponentName() != "bitbucket.onPullRequest" {
		return
	}
	if previous.Configuration["workspaceActivity"] == true {
		return
	}
	template, _ := previous.Metadata[models.FactoryAppTemplateMetadataKey].(map[string]any)
	expectedID := customAutomationTriggerID
	switch template["startMode"] {
	case models.FactoryCustomAutomationPROpenedMode:
		expectedID = customAutomationPROpenedTriggerID
	case models.FactoryCustomAutomationPRUpdatedMode:
		expectedID = customAutomationPRUpdatedTriggerID
	}
	for i := range doc.Spec.Nodes {
		trigger := &doc.Spec.Nodes[i]
		if trigger.ID != expectedID {
			continue
		}
		trigger.ID = previous.ID
		if previous.ComponentName() != trigger.Component {
			trigger.ID = expectedID + "-" + uuid.NewString()
		}
		for j := range doc.Spec.Edges {
			if doc.Spec.Edges[j].SourceID == expectedID {
				doc.Spec.Edges[j].SourceID = trigger.ID
			}
		}
		return
	}
}

type decodedCustomAutomationTrigger struct {
	index             int
	mode              pb.FactoryCustomAutomation_StartMode
	schedule          *pb.FactoryCustomAutomation_Schedule
	webhookID         string
	RunContext        []string
	includeDrafts     *bool
	onlyOrgMembers    *bool
	githubPullRequest *automationspec.TriggerConfig
}

func decodeCustomAutomationTriggers(nodes []models.Node, edges []models.Edge) ([]decodedCustomAutomationTrigger, error) {
	decoded := make([]decodedCustomAutomationTrigger, 0, 2)
	for i := range nodes {
		node := &nodes[i]
		if node.Type != models.NodeTypeTrigger || !models.CanvasTriggerReachesAgentRunner(nodes, edges, node.ID) {
			continue
		}
		template, _ := node.Metadata[models.FactoryAppTemplateMetadataKey].(map[string]any)
		mode, _ := template["startMode"].(string)
		if mode == models.FactoryCustomAutomationPROpenedMode {
			var includeDrafts, onlyOrgMembers *bool
			if include, ok := template["includeDrafts"].(bool); ok {
				includeDrafts = &include
			}
			if only, ok := template["onlyOrgMembers"].(bool); ok {
				onlyOrgMembers = &only
			}
			decoded = append(decoded, decodedCustomAutomationTrigger{
				index: configInt(template, "triggerIndex"), mode: pb.FactoryCustomAutomation_START_MODE_PR_OPENED,
				RunContext: []string{"workspace"}, includeDrafts: includeDrafts, onlyOrgMembers: onlyOrgMembers,
			})
			continue
		}
		if node.ComponentName() == "onRun" && mode == "" {
			mode = "automatic"
		}
		if node.ComponentName() == factorycomponent.OnWebhookTriggerName {
			decoded = append(decoded, decodedCustomAutomationTrigger{
				index:      configInt(template, "triggerIndex"),
				RunContext: []string{"workspace"},
				mode:       pb.FactoryCustomAutomation_START_MODE_WEBHOOK,
				webhookID:  configString(node.Configuration, "webhook"),
			})
			continue
		}
		if node.ComponentName() == "github.onPullRequest" && node.Configuration["workspaceActivity"] == true {
			decoded = append(decoded, decodedCustomAutomationTrigger{
				index: configInt(template, "triggerIndex"), RunContext: []string{"workspace"}, mode: pb.FactoryCustomAutomation_START_MODE_WEBHOOK,
				githubPullRequest: &automationspec.TriggerConfig{Repository: configString(node.Configuration, "repository"), Actions: metadataStrings(node.Configuration, "actions")},
			})
			continue
		}
		if node.ComponentName() == "schedule" || mode == "scheduled" {
			offset, err := strconv.ParseFloat(configString(node.Configuration, "timezone"), 64)
			if err != nil {
				return nil, fmt.Errorf("decode schedule UTC offset: %w", err)
			}
			decoded = append(decoded, decodedCustomAutomationTrigger{
				index:      configInt(template, "triggerIndex"),
				RunContext: []string{"workspace"},
				mode:       pb.FactoryCustomAutomation_START_MODE_SCHEDULED,
				schedule: &pb.FactoryCustomAutomation_Schedule{
					CronExpression: configString(node.Configuration, "cronExpression"),
					UtcOffset:      offset,
				},
			})
			continue
		}
		context := "task"
		if node.ComponentName() == "start" {
			context = "workspace"
		}
		kinds := metadataStrings(template, "triggerKinds")
		indexes := metadataInts(template, "triggerIndexes")
		if len(kinds) > 0 {
			for position, kind := range kinds {
				index := position
				if position < len(indexes) {
					index = indexes[position]
				}
				decoded = append(decoded, decodedCustomAutomationTrigger{
					index: index, mode: customAutomationStartMode(kind), RunContext: []string{context},
				})
			}
			continue
		}
		decoded = append(decoded, decodedCustomAutomationTrigger{
			index: configInt(template, "triggerIndex"),
			mode:  customAutomationStartMode(mode), RunContext: []string{context},
		})
	}
	sort.SliceStable(decoded, func(i, j int) bool { return decoded[i].index < decoded[j].index })
	merged := make([]decodedCustomAutomationTrigger, 0, len(decoded))
	for _, trigger := range decoded {
		if trigger.mode == pb.FactoryCustomAutomation_START_MODE_MANUAL {
			index := slices.IndexFunc(merged, func(existing decodedCustomAutomationTrigger) bool {
				return existing.mode == trigger.mode && existing.index == trigger.index
			})
			if index >= 0 {
				for _, context := range trigger.RunContext {
					if !slices.Contains(merged[index].RunContext, context) {
						merged[index].RunContext = append(merged[index].RunContext, context)
					}
				}
				slices.Sort(merged[index].RunContext)
				continue
			}
		}
		merged = append(merged, trigger)
	}
	return merged, nil
}

func selectCustomAutomationAgent(nodes []models.Node) *models.Node {
	if agent := customAutomationAgentForRunner(nodes, customAutomationRunnerID); agent != nil {
		return agent
	}
	if agent := customAutomationAgentForRunner(nodes, customStageRunnerID); agent != nil {
		return agent
	}
	for i := range nodes {
		node := &nodes[i]
		if isFactoryAgentHarness(node.ComponentName()) && !customStageWorkspacePart(*node) {
			return node
		}
	}
	// A workspace automation can consist entirely of pull request branches.
	for _, id := range []string{customStageManualRunnerID, customStageWebhookRunnerID, customAutomationPROpenedRunnerID, customAutomationPRUpdatedRunnerID} {
		if agent := customAutomationAgentForRunner(nodes, id); agent != nil {
			return agent
		}
	}
	return nil
}

func metadataStrings(template map[string]any, key string) []string {
	switch raw := template[key].(type) {
	case []string:
		return raw
	case []any:
		values := make([]string, 0, len(raw))
		for _, item := range raw {
			value, ok := item.(string)
			if !ok {
				continue
			}
			values = append(values, value)
		}
		return values
	default:
		return nil
	}
}

func metadataInts(template map[string]any, key string) []int {
	switch raw := template[key].(type) {
	case []int:
		return raw
	case []any:
		values := make([]int, 0, len(raw))
		for _, item := range raw {
			values = append(values, configInt(map[string]any{"value": item}, "value"))
		}
		return values
	default:
		return nil
	}
}

func serializeCustomAutomation(
	tx *gorm.DB,
	factory *models.Factory,
	canvas *models.Canvas,
) (*pb.FactoryCustomAutomation, error) {
	version, err := models.FindLiveCanvasVersionByCanvasInTransaction(tx, canvas)
	if err != nil {
		return nil, err
	}
	return serializeCustomAutomationVersion(factory, canvas, version)
}

func serializeCustomAutomationVersion(
	factory *models.Factory,
	canvas *models.Canvas,
	version *models.CanvasVersion,
) (*pb.FactoryCustomAutomation, error) {
	automation, err := readCustomAutomationVersion(factory, canvas, version)
	if err != nil {
		return nil, err
	}
	for _, step := range automation.Settings.Steps {
		if step.Type == pb.FactoryCustomAutomation_Step_TYPE_PROMPT {
			step.Prompt = strings.TrimSpace(stripBacklogTaskInstructions(step.Prompt))
		}
	}
	return automation, nil
}

func readCustomAutomationVersion(
	factory *models.Factory,
	canvas *models.Canvas,
	version *models.CanvasVersion,
) (*pb.FactoryCustomAutomation, error) {
	triggers, err := decodeCustomAutomationTriggers(version.Nodes, version.Edges)
	if err != nil {
		return nil, err
	}
	agent := selectCustomAutomationAgent(version.Nodes)
	if len(triggers) == 0 || agent == nil || (models.FactoryAppTemplateID(version.Nodes) != models.FactoryAppTemplateCustomAutomationID && !legacyCustomStageGraph(canvas, version)) {
		return nil, grpcerrors.FailedPreconditionWithReason("Open the developer canvas to check the automation triggers and runner.", "UNSUPPORTED_AUTOMATION_GRAPH")
	}

	steps, err := customAutomationProtoSteps(agent.Configuration["steps"])
	if err != nil {
		return nil, err
	}
	runsOnTask := customAutomationRunsOnTaskMetadata(version.Nodes)
	icon := ""
	for i := range version.Nodes {
		if version.Nodes[i].Type != models.NodeTypeTrigger {
			continue
		}
		template, _ := version.Nodes[i].Metadata[models.FactoryAppTemplateMetadataKey].(map[string]any)
		icon = configString(template, "icon")
		if icon != "" {
			break
		}
	}
	settings := &pb.FactoryCustomAutomation_Settings{
		FleetId: configString(agent.Configuration, "machineType"),
		Agent: &pb.FactoryAppTemplateAgent{
			Component:     agent.ComponentName(),
			CursorVariant: configString(agent.Configuration, "cursorVariant"),
			Model:         configString(agent.Configuration, "model"),
		},
		Steps:                   steps,
		Icon:                    icon,
		ExecutionTimeoutSeconds: int32(configInt(agent.Configuration, "executionTimeoutSeconds")),
		RunsOnTask:              runsOnTask,
	}
	if requested, marked := agent.Configuration[models.AutomationRequestedModelKey].(string); marked && requested == "" {
		settings.Agent.Model = ""
	}
	if agent.Concurrency != nil && agent.Concurrency.Max != nil && !slices.ContainsFunc(version.Nodes, func(node models.Node) bool {
		return isFactoryAgentHarness(node.ComponentName()) && node.Concurrency.EffectiveMax() != agent.Concurrency.EffectiveMax()
	}) {
		settings.MaxSimultaneousRuns = new(int32(*agent.Concurrency.Max))
	}
	if skipSetup, ok := agent.Configuration[runner.SkipSetupCommandsField].(bool); ok {
		settings.SkipSetupCommands = &skipSetup
	}
	if skipCheckout, ok := agent.Configuration[runner.SkipRepositoryCheckoutField].(bool); ok {
		settings.SkipRepositoryCheckout = &skipCheckout
	}
	if len(triggers) == 1 && triggers[0].mode != pb.FactoryCustomAutomation_START_MODE_WEBHOOK {
		settings.StartMode = triggers[0].mode
		settings.Schedule = triggers[0].schedule
	} else {
		settings.StartMode = pb.FactoryCustomAutomation_START_MODE_MANUAL
		settings.Triggers = make([]*pb.FactoryCustomAutomation_StartTrigger, 0, len(triggers))
		scheduled := 0
		for _, trigger := range triggers {
			settings.Triggers = append(settings.Triggers, &pb.FactoryCustomAutomation_StartTrigger{
				StartMode: trigger.mode, Schedule: trigger.schedule, WebhookId: trigger.webhookID, RunContext: trigger.RunContext, IncludeDrafts: trigger.includeDrafts, OnlyOrgMembers: trigger.onlyOrgMembers,
			})
			switch trigger.mode {
			case pb.FactoryCustomAutomation_START_MODE_WEBHOOK:
				if settings.StartMode == pb.FactoryCustomAutomation_START_MODE_MANUAL {
					settings.StartMode = pb.FactoryCustomAutomation_START_MODE_WEBHOOK
				}
			case pb.FactoryCustomAutomation_START_MODE_AUTOMATIC:
				settings.StartMode = pb.FactoryCustomAutomation_START_MODE_AUTOMATIC
			case pb.FactoryCustomAutomation_START_MODE_ON_LEAVE:
				if settings.StartMode != pb.FactoryCustomAutomation_START_MODE_AUTOMATIC {
					settings.StartMode = pb.FactoryCustomAutomation_START_MODE_ON_LEAVE
				}
			case pb.FactoryCustomAutomation_START_MODE_SCHEDULED:
				scheduled++
				if settings.StartMode != pb.FactoryCustomAutomation_START_MODE_AUTOMATIC &&
					settings.StartMode != pb.FactoryCustomAutomation_START_MODE_ON_LEAVE {
					settings.StartMode = pb.FactoryCustomAutomation_START_MODE_SCHEDULED
				}
				if scheduled == 1 {
					settings.Schedule = trigger.schedule
				}
			}
		}
		if scheduled != 1 {
			settings.Schedule = nil
		}
	}
	if len(settings.Triggers) == 0 {
		settings.Triggers = []*pb.FactoryCustomAutomation_StartTrigger{{
			StartMode: triggers[0].mode, Schedule: triggers[0].schedule,
			WebhookId: triggers[0].webhookID, RunContext: triggers[0].RunContext, IncludeDrafts: triggers[0].includeDrafts, OnlyOrgMembers: triggers[0].onlyOrgMembers,
		}}
	}
	if credentials, ok := agent.Configuration["credentials"].(map[string]any); ok {
		settings.Agent.CredentialSource = configString(credentials, "source")
		if integration, ok := credentials["integration"].(map[string]any); ok {
			settings.Agent.CredentialIntegrationName = configString(integration, "name")
		}
	}
	automation := serializeFactoryAutomation(*canvas)
	automation.TemplateId = models.FactoryAppTemplateCustomAutomationID
	return &pb.FactoryCustomAutomation{
		Automation: automation,
		Settings:   settings,
		Provider:   factory.OnboardingConfigValue().EffectiveVCSProvider(),
	}, nil
}

func customAutomationRunsOnTaskMetadata(nodes []models.Node) *bool {
	for i := range nodes {
		if nodes[i].Type != models.NodeTypeTrigger {
			continue
		}
		template, _ := nodes[i].Metadata[models.FactoryAppTemplateMetadataKey].(map[string]any)
		value, ok := template["runsOnTask"].(bool)
		if !ok {
			continue
		}
		return &value
	}
	return nil
}

func customAutomationProtoSteps(raw any) ([]*pb.FactoryCustomAutomation_Step, error) {
	var steps []runner.AgentStep
	if err := mapstructure.Decode(raw, &steps); err != nil {
		return nil, fmt.Errorf("decode custom automation steps: %w", err)
	}
	result := make([]*pb.FactoryCustomAutomation_Step, 0, len(steps))
	for _, step := range steps {
		value := &pb.FactoryCustomAutomation_Step{
			Name:    step.Name,
			Secrets: step.Secrets,
		}
		switch stepType := runner.NormalizeAgentStepType(step.Type); stepType {
		case runner.AgentStepBash, runner.AgentStepJavaScript:
			value.Type = pb.FactoryCustomAutomation_Step_TYPE_BASH
			if stepType == runner.AgentStepJavaScript {
				value.Type = pb.FactoryCustomAutomation_Step_TYPE_JAVASCRIPT
			}
			if step.Command != nil {
				value.Command = *step.Command
			}
		default:
			value.Type = pb.FactoryCustomAutomation_Step_TYPE_PROMPT
			if step.Prompt != nil {
				value.Prompt = *step.Prompt
			}
		}
		result = append(result, value)
	}
	return result, nil
}

func stripCustomAutomationBacklogPrompt(steps []*pb.FactoryCustomAutomation_Step) {
	last := true
	for i := len(steps) - 1; i >= 0; i-- {
		if steps[i].Type != pb.FactoryCustomAutomation_Step_TYPE_PROMPT {
			continue
		}
		if last {
			steps[i].Prompt = stripBacklogTaskInstructions(steps[i].Prompt)
			last = false
			continue
		}
		steps[i].Prompt = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(steps[i].Prompt, webhookPayloadInstructions), legacyWebhookPayloadInstructions), pullRequestOpenedInstructions)
	}
}

func configInt(configuration map[string]any, key string) int {
	switch value := configuration[key].(type) {
	case int:
		return value
	case int32:
		return int(value)
	case int64:
		return int(value)
	case float64:
		return int(value)
	default:
		return 0
	}
}

func customAutomationStartModeName(mode pb.FactoryCustomAutomation_StartMode) string {
	switch mode {
	case pb.FactoryCustomAutomation_START_MODE_SCHEDULED:
		return "scheduled"
	case pb.FactoryCustomAutomation_START_MODE_AUTOMATIC:
		return "automatic"
	case pb.FactoryCustomAutomation_START_MODE_ON_LEAVE:
		return "leave"
	case pb.FactoryCustomAutomation_START_MODE_WEBHOOK:
		return "webhook"
	default:
		return "manual"
	}
}

func customAutomationStartMode(mode string) pb.FactoryCustomAutomation_StartMode {
	switch strings.TrimSpace(mode) {
	case "scheduled":
		return pb.FactoryCustomAutomation_START_MODE_SCHEDULED
	case "webhook":
		return pb.FactoryCustomAutomation_START_MODE_WEBHOOK
	case "automatic":
		return pb.FactoryCustomAutomation_START_MODE_AUTOMATIC
	case models.FactoryCustomAutomationPRUpdatedMode:
		return pb.FactoryCustomAutomation_START_MODE_PR_UPDATED
	case "leave":
		return pb.FactoryCustomAutomation_START_MODE_ON_LEAVE
	default:
		return pb.FactoryCustomAutomation_START_MODE_MANUAL
	}
}

package factories

import (
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/models/factory"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/gorm"
)

func serializeFactory(factory *models.Factory) *pb.Factory {
	serialized := &pb.Factory{
		Id:                 factory.ID.String(),
		Name:               factory.Name,
		Description:        factory.Description,
		Key:                factory.Key,
		UrlId:              factory.URLID,
		Onboarding:         serializeFactoryOnboarding(factory),
		AwaitingFirstApply: factory.IsAwaitingFirstApply(),
	}
	if factory.HostedSpendBudgetCents != nil {
		serialized.HostedSpendBudgetCents = factory.HostedSpendBudgetCents
	}
	serialized.Planning = serializeFactoryPlanning(factory.Planning())
	serialized.Public = factory.Public
	serialized.PublicBadgeEnabled = factory.PublicBadgeEnabled
	serialized.PublicBadgeShowCost = factory.PublicBadgeShowCost
	if factory.PublicBadgeToken != nil {
		serialized.PublicBadgeToken = *factory.PublicBadgeToken
	}
	serialized.ConfigurationSource = &pb.FactoryConfigurationSource{Status: models.FactoryConfigurationSyncStatusDisabled}
	serialized.VcsCapabilities = serializeFactoryVCSCapabilities(factory.OnboardingConfigValue().EffectiveVCSProvider())
	return serialized
}

func serializeFactoryVCSCapabilities(provider string) *pb.FactoryVCSCapabilities {
	capabilities := models.FactoryVCSCapabilitiesFor(provider)
	return &pb.FactoryVCSCapabilities{
		PrClosure:       capabilities.PRClosure,
		PrFeedback:      capabilities.PRFeedback,
		PrChecks:        capabilities.PRChecks,
		MergeConfidence: capabilities.MergeConfidence,
		Velocity:        capabilities.Velocity,
		BoardMerge:      capabilities.BoardMerge,
		BoardClose:      capabilities.BoardClose,
		VcsIssueIntake:  capabilities.VCSIssueIntake,
	}
}

func serializeFactoryPlanning(planning models.FactoryPlanning) *pb.FactoryPlanning {
	return &pb.FactoryPlanning{
		Enabled:         planning.Enabled,
		Clarity:         planning.Clarity,
		Confidence:      planning.Confidence,
		SetupCompleted:  planning.SetupCompleted,
		AutoStartLineId: serializeOptionalID(planning.AutoStartLineID),
	}
}

func factoryPlanningFromProto(planning *pb.FactoryPlanning) (models.FactoryPlanning, error) {
	if planning == nil {
		return models.DefaultFactoryPlanning(), nil
	}
	lineID, err := optionalAutoStartLineID(planning.GetAutoStartLineId())
	if err != nil {
		return models.FactoryPlanning{}, err
	}
	return models.FactoryPlanning{
		Enabled:         planning.GetEnabled(),
		Clarity:         planning.GetClarity(),
		Confidence:      planning.GetConfidence(),
		SetupCompleted:  planning.GetSetupCompleted(),
		AutoStartLineID: lineID,
	}, nil
}

func optionalAutoStartLineID(raw string) (*uuid.UUID, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	parsed, err := uuid.Parse(trimmed)
	if err != nil {
		return nil, invalidArgument("auto_start_line_id must be a UUID")
	}
	return &parsed, nil
}

func serializeOptionalID(id *uuid.UUID) string {
	if id == nil || *id == uuid.Nil {
		return ""
	}
	return id.String()
}

func serializeFactoryWithLines(
	factory *models.Factory,
	lines []models.FactoryLine,
	metricsByLine map[uuid.UUID]*pb.FactoryLineMetrics,
) *pb.Factory {
	serialized := serializeFactory(factory)
	serialized.Lines = serializeFactoryLines(lines, metricsByLine)
	return serialized
}

func serializeFactoryWithLineMetrics(
	tx *gorm.DB,
	factory *models.Factory,
	lines []models.FactoryLine,
) (*pb.Factory, error) {
	var metricsByLine map[uuid.UUID]*pb.FactoryLineMetrics
	var err error
	if len(lines) > 0 {
		metricsByLine, err = loadFactoryLineMetrics(tx, factory.ID)
		if err != nil {
			return nil, err
		}
	}
	serialized := serializeFactoryWithLines(factory, lines, metricsByLine)
	serialized.ConfigurationSource, err = loadFactoryConfigurationSourceSummary(tx, factory, false)
	return serialized, err
}

func serializeFactoryOnboarding(factory *models.Factory) *pb.FactoryOnboarding {
	config := factory.OnboardingConfigValue()
	onboarding := &pb.FactoryOnboarding{
		VcsIntegrationId:             config.VCSIntegrationID,
		AgentIntegrationId:           config.AgentIntegrationID,
		AppRepository:                config.AppRepository,
		AppRepositoryId:              config.AppRepositoryID,
		AppRepositoryExternalId:      config.AppRepositoryExternalID,
		BacklogRepository:            config.BacklogRepository,
		BacklogRepositoryId:          config.BacklogRepositoryID,
		DefaultBranch:                config.DefaultBranch,
		IssuesSource:                 serializeFactoryOnboardingIssuesSource(config.IssuesSource),
		AgentHarness:                 serializeFactoryOnboardingAgentHarness(config.AgentHarness),
		ProvisionedAppId:             config.ProvisionedAppID,
		ProvisionedLineId:            config.ProvisionedLineID,
		Initial:                      factory.IsInitialOnboarding(),
		PreserveOrganizationIdentity: config.PreserveOrganizationIdentity,
		VcsProvider:                  config.VCSProvider,
		CodexSubscription:            config.CodexSubscription,
		CodexDefaultOwnerId:          config.CodexDefaultOwnerID,
		CodexAssignmentMode:          config.CodexAssignmentMode,
		CodexAssignmentMemberIds:     config.CodexAssignmentMemberIDs,
		SubscriptionProvider:         string(config.SubscriptionProvider()),
	}

	if factory.OnboardingCompletedAt != nil {
		onboarding.CompletedAt = timestamppb.New(*factory.OnboardingCompletedAt)
	}
	return onboarding
}

func serializeFactoryOnboardingIssuesSource(source string) pb.FactoryOnboarding_IssuesSource {
	switch source {
	case models.FactoryOnboardingIssuesSourceVCS:
		return pb.FactoryOnboarding_ISSUES_SOURCE_VCS
	case models.FactoryOnboardingIssuesSourceLinear:
		return pb.FactoryOnboarding_ISSUES_SOURCE_LINEAR
	case models.FactoryOnboardingIssuesSourceJira:
		return pb.FactoryOnboarding_ISSUES_SOURCE_JIRA
	case models.FactoryOnboardingIssuesSourceSkip:
		return pb.FactoryOnboarding_ISSUES_SOURCE_SKIP
	default:
		return pb.FactoryOnboarding_ISSUES_SOURCE_UNSPECIFIED
	}
}

func serializeFactoryOnboardingAgentHarness(harness string) pb.FactoryOnboarding_AgentHarness {
	switch harness {
	case models.FactoryOnboardingAgentHarnessClaudeCode:
		return pb.FactoryOnboarding_AGENT_HARNESS_CLAUDE_CODE
	case models.FactoryOnboardingAgentHarnessCursor:
		return pb.FactoryOnboarding_AGENT_HARNESS_CURSOR
	case models.FactoryOnboardingAgentHarnessCodex:
		return pb.FactoryOnboarding_AGENT_HARNESS_CODEX
	case models.FactoryOnboardingAgentHarnessSuperPlane:
		return pb.FactoryOnboarding_AGENT_HARNESS_SUPERPLANE
	default:
		return pb.FactoryOnboarding_AGENT_HARNESS_UNSPECIFIED
	}
}

func serializeFactoryLines(lines []models.FactoryLine, metricsByLine map[uuid.UUID]*pb.FactoryLineMetrics) []*pb.FactoryLine {
	result := make([]*pb.FactoryLine, len(lines))
	for i := range lines {
		serialized := serializeFactoryLine(&lines[i])
		if metricsByLine != nil {
			serialized.Metrics = metricsByLine[lines[i].ID]
		}
		result[i] = serialized
	}
	return result
}

func serializeFactoryAutomations(canvases []models.Canvas) []*pb.Factory_Automation {
	result := make([]*pb.Factory_Automation, 0, len(canvases))
	for _, canvas := range canvases {
		result = append(result, serializeFactoryAutomation(canvas))
	}
	return result
}

func serializeFactoryAutomation(canvas models.Canvas) *pb.Factory_Automation {
	automation := &pb.Factory_Automation{
		Id:               canvas.ID.String(),
		Name:             canvas.Name,
		Description:      canvas.Description,
		DisplayColumnKey: canvas.DisplayColumnKey,
	}
	if canvas.ColumnKey != nil {
		automation.ColumnKey = *canvas.ColumnKey
	}
	if canvas.CreatedAt != nil {
		automation.CreatedAt = timestamppb.New(*canvas.CreatedAt)
	}
	if canvas.UpdatedAt != nil {
		automation.UpdatedAt = timestamppb.New(*canvas.UpdatedAt)
	}
	return automation
}

func serializeFactoryIntakes(
	tx *gorm.DB,
	intakes []models.FactoryIntake,
	specs map[uuid.UUID]models.LiveCanvasSpec,
	states map[string]string,
) []*pb.FactoryIntake {
	result := make([]*pb.FactoryIntake, len(intakes))
	for i := range intakes {
		result[i] = serializeFactoryIntake(tx, &intakes[i], specs[intakes[i].CanvasID], states)
	}
	return result
}

func serializeFactoryIntake(
	tx *gorm.DB,
	intake *models.FactoryIntake,
	spec models.LiveCanvasSpec,
	states map[string]string,
) *pb.FactoryIntake {
	graph := resolveIntakeGraph(intake.Source, spec)
	health := intakeHealth(tx, intake, graph, spec, states)
	healthMessage := ""
	webhookSetupState := ""
	if intake.Source == models.FactoryIntakeSourceGitHubIssues {
		webhook := intakeTriggerWebhook(tx, intake.CanvasID, graph.TriggerNodeID)
		if webhook != nil {
			webhookSetupState = webhook.State
			if health == pb.FactoryIntake_HEALTH_OK && webhook.HasSetupFailure() {
				health = pb.FactoryIntake_HEALTH_WEBHOOK_FAILED
				healthMessage = githubWebhookFailureMessage(webhook.SetupError())
			}
		}
	}

	serialized := &pb.FactoryIntake{
		Id:                  intake.ID.String(),
		FactoryId:           intake.FactoryID.String(),
		CanvasId:            intake.CanvasID.String(),
		Name:                intake.Name(),
		Source:              serializeFactoryIntakeSource(intake.Source),
		Settings:            serializeIntakeSettings(intake.Source, intakeSettingsFromGraph(intake.Source, graph, spec)),
		Healthy:             health == pb.FactoryIntake_HEALTH_OK,
		Health:              health,
		HealthMessage:       healthMessage,
		WebhookSetupState:   webhookSetupState,
		IntegrationId:       graph.TriggerIntegrationID(spec),
		ResourceId:          graph.TriggerResourceID(spec),
		CreatedAt:           timestamppb.New(intake.CreatedAt),
		UpdatedAt:           timestamppb.New(intake.UpdatedAt),
		InitialImportStatus: serializeFactoryIntakeInitialImportStatus(intake.InitialImportStatus),
		Paused:              intake.Paused(),
	}
	if intake.InitialImportItemCount != nil {
		itemCount := int32(*intake.InitialImportItemCount)
		serialized.InitialImportItemCount = &itemCount
	}

	if intake.Canvas != nil {
		serialized.Description = intake.Canvas.Description
	}

	return serialized
}

func intakeIntegrationStates(tx *gorm.DB, orgID uuid.UUID) (map[string]string, error) {
	states := map[string]string{}
	if tx == nil || orgID == uuid.Nil {
		return states, nil
	}

	integrations, err := models.ListIntegrations(tx, orgID)
	if err != nil {
		return nil, err
	}

	for i := range integrations {
		states[integrations[i].ID.String()] = integrations[i].State
	}
	return states, nil
}

func configurationString(value any) string {
	text, _ := value.(string)
	return strings.TrimSpace(text)
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func serializeFactoryIntakeInitialImportStatus(status string) pb.FactoryIntake_InitialImportStatus {
	switch status {
	case models.FactoryIntakeInitialImportStatusPending:
		return pb.FactoryIntake_INITIAL_IMPORT_STATUS_PENDING
	case models.FactoryIntakeInitialImportStatusCompleted:
		return pb.FactoryIntake_INITIAL_IMPORT_STATUS_COMPLETED
	case models.FactoryIntakeInitialImportStatusFailed:
		return pb.FactoryIntake_INITIAL_IMPORT_STATUS_FAILED
	case models.FactoryIntakeInitialImportStatusSkipped:
		return pb.FactoryIntake_INITIAL_IMPORT_STATUS_SKIPPED
	default:
		return pb.FactoryIntake_INITIAL_IMPORT_STATUS_UNSPECIFIED
	}
}

func serializeFactoryIntakeSource(source string) pb.FactoryIntake_Source {
	switch source {
	case models.FactoryIntakeSourceGitHubIssues:
		return pb.FactoryIntake_SOURCE_GITHUB_ISSUES
	case models.FactoryIntakeSourceSentryExceptions:
		return pb.FactoryIntake_SOURCE_SENTRY_EXCEPTIONS
	case models.FactoryIntakeSourcePagerDutyIncidents:
		return pb.FactoryIntake_SOURCE_PAGERDUTY_INCIDENTS
	case models.FactoryIntakeSourceJiraIssues:
		return pb.FactoryIntake_SOURCE_JIRA_ISSUES
	case models.FactoryIntakeSourceDependabotAlerts:
		return pb.FactoryIntake_SOURCE_DEPENDABOT_ALERTS
	case models.FactoryIntakeSourceDatadog:
		return pb.FactoryIntake_SOURCE_DATADOG
	case models.FactoryIntakeSourceLinearIssues:
		return pb.FactoryIntake_SOURCE_LINEAR_ISSUES
	case models.FactoryIntakeSourceWebhook:
		return pb.FactoryIntake_SOURCE_WEBHOOK
	case models.FactoryIntakeSourceSlackMentions:
		return pb.FactoryIntake_SOURCE_SLACK_MENTIONS
	default:
		return pb.FactoryIntake_SOURCE_UNSPECIFIED
	}
}

func parseFactoryIntakeSource(source pb.FactoryIntake_Source) (string, error) {
	switch source {
	case pb.FactoryIntake_SOURCE_GITHUB_ISSUES:
		return models.FactoryIntakeSourceGitHubIssues, nil
	case pb.FactoryIntake_SOURCE_SENTRY_EXCEPTIONS:
		return models.FactoryIntakeSourceSentryExceptions, nil
	case pb.FactoryIntake_SOURCE_PAGERDUTY_INCIDENTS:
		return models.FactoryIntakeSourcePagerDutyIncidents, nil
	case pb.FactoryIntake_SOURCE_JIRA_ISSUES:
		return models.FactoryIntakeSourceJiraIssues, nil
	case pb.FactoryIntake_SOURCE_DEPENDABOT_ALERTS:
		return models.FactoryIntakeSourceDependabotAlerts, nil
	case pb.FactoryIntake_SOURCE_DATADOG:
		return models.FactoryIntakeSourceDatadog, nil
	case pb.FactoryIntake_SOURCE_LINEAR_ISSUES:
		return models.FactoryIntakeSourceLinearIssues, nil
	case pb.FactoryIntake_SOURCE_WEBHOOK:
		return models.FactoryIntakeSourceWebhook, nil
	case pb.FactoryIntake_SOURCE_SLACK_MENTIONS:
		return models.FactoryIntakeSourceSlackMentions, nil
	default:
		return "", invalidArgument("intake source is required")
	}
}

func serializeFactoryPRFeedbackHandlers(tx *gorm.DB, orgID uuid.UUID, handlers []models.FactoryPRFeedbackHandler, specs map[uuid.UUID]models.LiveCanvasSpec) []*pb.FactoryPRFeedbackHandler {
	result := make([]*pb.FactoryPRFeedbackHandler, len(handlers))
	for i := range handlers {
		result[i] = serializeFactoryPRFeedbackHandler(tx, orgID, &handlers[i], specs[handlers[i].CanvasID])
	}
	return result
}

func serializeFactoryPRFeedbackHandler(tx *gorm.DB, orgID uuid.UUID, handler *models.FactoryPRFeedbackHandler, spec models.LiveCanvasSpec) *pb.FactoryPRFeedbackHandler {
	graph := resolvePRFeedbackGraph(spec)
	settings := prFeedbackSettingsFromGraph(graph, spec)
	if settings.Repository == "" && tx != nil {
		if factory, err := models.FindFactory(tx, orgID, handler.FactoryID); err == nil {
			saved, _ := factoryConfigurationSavedBinding(tx, &models.Canvas{ID: handler.CanvasID})
			settings = settings.withRepositoryDefaults(factory, saved)
		}
	}
	if handler.MaximumAttempts != nil {
		settings.MaximumAttempts = *handler.MaximumAttempts
	}
	if tx != nil && orgID != uuid.Nil {
		_ = resolveRunnerIntegrationIDs(tx, orgID, &settings)
	}

	serialized := &pb.FactoryPRFeedbackHandler{
		Id:        handler.ID.String(),
		FactoryId: handler.FactoryID.String(),
		CanvasId:  handler.CanvasID.String(),
		Name:      handler.Name(),
		Subject:   serializeFactoryPRFeedbackHandlerSubject(handler.Subject),
		Source:    serializeFactoryPRFeedbackHandlerSource(handler.Source),
		Settings:  serializePRFeedbackSettings(settings),
		Healthy:   graph.Healthy(spec),
		CreatedAt: timestamppb.New(handler.CreatedAt),
		UpdatedAt: timestamppb.New(handler.UpdatedAt),
	}

	if handler.Canvas != nil {
		serialized.Description = handler.Canvas.Description
	}

	return serialized
}

func serializeFactoryPRFeedbackHandlerSubject(subject string) pb.FactoryPRFeedbackHandler_Subject {
	switch subject {
	case models.FactoryPRFeedbackHandlerSubjectGitHubPullRequest:
		return pb.FactoryPRFeedbackHandler_SUBJECT_GITHUB_PULL_REQUEST
	default:
		return pb.FactoryPRFeedbackHandler_SUBJECT_UNSPECIFIED
	}
}

func serializeFactoryPRFeedbackHandlerSource(source string) pb.FactoryPRFeedbackHandler_Source {
	switch source {
	case models.FactoryPRFeedbackHandlerSourcePullRequestDiscussion:
		return pb.FactoryPRFeedbackHandler_SOURCE_PULL_REQUEST_DISCUSSION
	case models.FactoryPRFeedbackHandlerSourcePullRequestChecks:
		return pb.FactoryPRFeedbackHandler_SOURCE_PULL_REQUEST_CHECKS
	default:
		return pb.FactoryPRFeedbackHandler_SOURCE_UNSPECIFIED
	}
}

func parseFactoryPRFeedbackHandlerSubject(subject pb.FactoryPRFeedbackHandler_Subject) (string, error) {
	switch subject {
	case pb.FactoryPRFeedbackHandler_SUBJECT_UNSPECIFIED, pb.FactoryPRFeedbackHandler_SUBJECT_GITHUB_PULL_REQUEST:
		return models.FactoryPRFeedbackHandlerSubjectGitHubPullRequest, nil
	default:
		return "", invalidArgument("PR feedback handler subject is not supported")
	}
}

func parseFactoryPRFeedbackHandlerSource(source pb.FactoryPRFeedbackHandler_Source) (string, error) {
	switch source {
	case pb.FactoryPRFeedbackHandler_SOURCE_UNSPECIFIED, pb.FactoryPRFeedbackHandler_SOURCE_PULL_REQUEST_DISCUSSION:
		return models.FactoryPRFeedbackHandlerSourcePullRequestDiscussion, nil
	case pb.FactoryPRFeedbackHandler_SOURCE_PULL_REQUEST_CHECKS:
		return models.FactoryPRFeedbackHandlerSourcePullRequestChecks, nil
	default:
		return "", invalidArgument("PR feedback handler source is not supported")
	}
}

func serializeFactoryLine(line *models.FactoryLine) *pb.FactoryLine {
	steps := make([]*pb.FactoryLine_Step, len(line.Steps))
	for i, step := range line.Steps {
		steps[i] = &pb.FactoryLine_Step{
			Type: step.Type,
			App: &pb.FactoryLine_AppStep{
				App:        step.AppID.String(),
				Entrypoint: step.Entrypoint,
			},
		}
		if step.MaxParallelism != nil {
			value := int32(*step.MaxParallelism)
			steps[i].MaxParallelism = &value
		}
	}

	return &pb.FactoryLine{
		Id:           line.ID.String(),
		Name:         line.Name,
		Steps:        steps,
		CreatedAt:    timestamppb.New(line.CreatedAt),
		UpdatedAt:    timestamppb.New(line.UpdatedAt),
		ColumnColors: line.ColumnColorsValue(),
		Stages:       serializeFactoryLineStages(line.StagesValue()),
	}
}

func serializeFactoryLineStages(stages []models.FactoryLineStage) []*pb.FactoryLine_Stage {
	result := make([]*pb.FactoryLine_Stage, len(stages))
	for index, stage := range stages {
		result[index] = &pb.FactoryLine_Stage{
			Id:              stage.ID.String(),
			Key:             stage.Key,
			Name:            stage.Name,
			Kind:            serializeFactoryLineStageKind(stage.Kind),
			AgentDisplayKey: stage.AgentDisplayKey,
		}
		autoAdvance := stage.AutoAdvanceEnabled()
		result[index].AutoAdvance = &autoAdvance
		if stage.StepIndex != nil {
			stepIndex := int32(*stage.StepIndex)
			result[index].StepIndex = &stepIndex
		}
	}
	return result
}

func serializeFactoryLineStageKind(kind string) pb.FactoryLine_StageKind {
	switch kind {
	case models.FactoryLineStageBacklog:
		return pb.FactoryLine_STAGE_KIND_BACKLOG
	case models.FactoryLineStagePhase:
		return pb.FactoryLine_STAGE_KIND_PHASE
	case models.FactoryLineStageDone:
		return pb.FactoryLine_STAGE_KIND_DONE
	default:
		return pb.FactoryLine_STAGE_KIND_UNSPECIFIED
	}
}

func serializeFactories(factories []models.Factory, linesByFactory map[uuid.UUID][]models.FactoryLine) []*pb.Factory {
	result := make([]*pb.Factory, len(factories))
	for i := range factories {
		result[i] = serializeFactoryWithLines(&factories[i], linesByFactory[factories[i].ID], nil)
	}
	return result
}

type workOrderUsageView struct {
	Totals            models.UsageTotals
	ByModel           []models.UsageByModel
	ByMachineType     []models.UsageByMachineType
	ModelsByExecution map[uuid.UUID][]string
}

func serializeWorkOrder(
	f *models.Factory,
	order *models.FactoryWorkOrder,
	dispatches []models.FactoryWorkOrderLineDispatchRecord,
	createdByAutomation *factory.AutomationRef,
	usage workOrderUsageView,
) (*pb.WorkOrder, error) {
	serializedDispatches := serializeWorkOrderLineDispatches(dispatches, usage.ModelsByExecution)

	displayKey := ""
	if f != nil {
		displayKey = f.WorkOrderKey(order.Number)
	}

	statusNotes, err := serializeWorkOrderStatusNotes(order)
	if err != nil {
		return nil, err
	}

	totalCostCents := usage.Totals.CostCents()
	byModel, byMachineType := serializeWorkOrderUsageBreakdown(usage.ByModel, usage.ByMachineType, totalCostCents)

	return &pb.WorkOrder{
		Labels:               serializeTaskLabels(order.Labels),
		LabelsRevision:       order.LabelsRevision,
		Id:                   order.ID.String(),
		Title:                order.Title,
		Description:          order.Description,
		Number:               order.Number,
		Key:                  displayKey,
		State:                serializeWorkOrderState(order.State),
		Result:               serializeWorkOrderResult(order.Result),
		CreatedAt:            timestamppb.New(order.CreatedAt),
		UpdatedAt:            timestamppb.New(order.UpdatedAt),
		Assignees:            serializeWorkOrderAssignees(order.Assignees),
		LineDispatches:       serializedDispatches,
		CurrentStage:         order.CurrentStageLabel(dispatches),
		CreatedBy:            serializeWorkOrderCreator(order, createdByAutomation),
		TotalTokens:          usage.Totals.TotalTokens,
		TotalCostCents:       totalCostCents,
		TotalDurationSeconds: usage.Totals.DurationSeconds,
		UsageByModel:         byModel,
		UsageByMachineType:   byMachineType,
		StatusNotes:          statusNotes,
		Origin:               serializeWorkOrderOrigin(order),
		SourceRunId:          serializeWorkOrderSourceRunID(order),
		AutoStartLineId:      serializeOptionalID(order.AutoStartLineID),
		McpClient:            serializeWorkOrderMCPClient(order),
		RefinementModel:      refinementModelValue(order),
		PendingHandoff:       serializePendingHandOff(order),
	}, nil
}

func serializeWorkOrderSummary(
	f *models.Factory,
	order *models.FactoryWorkOrder,
	dispatches []models.FactoryWorkOrderLineDispatchRecord,
	createdByAutomation *factory.AutomationRef,
	usage workOrderUsageView,
) (*pb.WorkOrderSummary, error) {
	statusNotes, err := serializeWorkOrderStatusNotes(order)
	if err != nil {
		return nil, err
	}

	displayKey := ""
	if f != nil {
		displayKey = f.WorkOrderKey(order.Number)
	}

	return &pb.WorkOrderSummary{
		Labels:               serializeTaskLabels(order.Labels),
		LabelsRevision:       order.LabelsRevision,
		Id:                   order.ID.String(),
		Title:                order.Title,
		Description:          order.Description,
		Number:               order.Number,
		Key:                  displayKey,
		State:                serializeWorkOrderState(order.State),
		Result:               serializeWorkOrderResult(order.Result),
		CreatedAt:            timestamppb.New(order.CreatedAt),
		UpdatedAt:            timestamppb.New(order.UpdatedAt),
		Assignees:            serializeWorkOrderAssignees(order.Assignees),
		LineDispatches:       serializeWorkOrderLineDispatches(dispatches, nil),
		CurrentStage:         order.CurrentStageLabel(dispatches),
		CreatedBy:            serializeWorkOrderCreator(order, createdByAutomation),
		TotalTokens:          usage.Totals.TotalTokens,
		TotalCostCents:       usage.Totals.CostCents(),
		TotalDurationSeconds: usage.Totals.DurationSeconds,
		StatusNotes:          statusNotes,
		Origin:               serializeWorkOrderOrigin(order),
		McpClient:            serializeWorkOrderMCPClient(order),
		RefinementModel:      refinementModelValue(order),
		PendingHandoff:       serializePendingHandOff(order),
		SourceRunId:          serializeWorkOrderSourceRunID(order),
	}, nil
}

const microsPerCent = 10_000

func serializeWorkOrderUsageBreakdown(
	byModel []models.UsageByModel,
	byMachine []models.UsageByMachineType,
	totalCents int64,
) ([]*pb.UsageByModel, []*pb.UsageByMachineType) {
	micros := make([]int64, 0, len(byModel)+len(byMachine))
	for _, row := range byModel {
		micros = append(micros, row.CostMicros)
	}
	for _, row := range byMachine {
		micros = append(micros, row.CostMicros)
	}
	cents := allocateCostCents(micros, totalCents)

	modelsOut := make([]*pb.UsageByModel, 0, len(byModel))
	for i, row := range byModel {
		modelsOut = append(modelsOut, &pb.UsageByModel{
			Provider:    row.Provider,
			Model:       row.Model,
			TotalTokens: row.TotalTokens,
			CostCents:   cents[i],
		})
	}
	machinesOut := make([]*pb.UsageByMachineType, 0, len(byMachine))
	offset := len(byModel)
	for i, row := range byMachine {
		machinesOut = append(machinesOut, &pb.UsageByMachineType{
			MachineType:     row.MachineType,
			DurationSeconds: row.DurationSeconds,
			CostCents:       cents[offset+i],
		})
	}
	return modelsOut, machinesOut
}

type costRemainder struct {
	index     int
	remainder int64
}

func allocateCostCents(micros []int64, totalCents int64) []int64 {
	cents := make([]int64, len(micros))
	remainders := make([]costRemainder, 0, len(micros))
	var sum int64
	for i, value := range micros {
		if value < 0 {
			value = 0
		}
		cents[i] = value / microsPerCent
		sum += cents[i]
		remainders = append(remainders, costRemainder{index: i, remainder: value % microsPerCent})
	}
	gap := totalCents - sum
	if gap <= 0 {
		return cents
	}
	sort.SliceStable(remainders, func(i, j int) bool {
		return remainders[i].remainder > remainders[j].remainder
	})
	for i := 0; i < int(gap) && i < len(remainders); i++ {
		if remainders[i].remainder == 0 {
			break
		}
		cents[remainders[i].index]++
	}
	return cents
}

func serializeWorkOrderSourceRunID(order *models.FactoryWorkOrder) string {
	if order.SourceRunID == nil {
		return ""
	}
	return order.SourceRunID.String()
}

func serializeWorkOrderOrigin(order *models.FactoryWorkOrder) *pb.WorkOrderOrigin {
	origin := order.Origin()
	if origin == nil {
		return nil
	}

	return &pb.WorkOrderOrigin{
		Url:   origin.URL,
		Label: origin.Label,
	}
}

func serializeWorkOrderMCPClient(order *models.FactoryWorkOrder) *pb.WorkOrderMcpClient {
	client := order.MCPClient()
	if client == nil {
		return nil
	}
	return &pb.WorkOrderMcpClient{
		Id:   client.ID,
		Name: client.Name,
	}
}

func serializeWorkOrderStatusNotes(order *models.FactoryWorkOrder) ([]*pb.WorkOrderStatusNote, error) {
	notes, err := order.StatusNotes()
	if err != nil {
		return nil, err
	}
	if len(notes) == 0 {
		return nil, nil
	}

	serialized := make([]*pb.WorkOrderStatusNote, 0, len(notes))
	for i := range notes {
		serialized = append(serialized, serializeWorkOrderStatusNote(&notes[i]))
	}
	return serialized, nil
}

func serializeWorkOrderStatusNote(note *models.FactoryWorkOrderStatusNote) *pb.WorkOrderStatusNote {
	serialized := &pb.WorkOrderStatusNote{
		Key:                 note.Key,
		Kind:                note.Kind,
		Headline:            note.Headline,
		Body:                note.Body,
		CtaLabel:            note.CtaLabel,
		CtaUrl:              note.CtaURL,
		Automation:          serializeAutomationRef(note.Automation),
		UpdatedAt:           timestamppb.New(note.UpdatedAt),
		ShowOnlyWhenWaiting: note.ShowOnlyWhenWaiting,
	}
	if note.Run != nil {
		serialized.RunId = note.Run.ID.String()
	}

	return serialized
}

func serializeAutomationRef(ref *factory.AutomationRef) *pb.AutomationRef {
	if ref == nil {
		return nil
	}
	return &pb.AutomationRef{
		NodeId:     ref.NodeID,
		NodeName:   ref.NodeName,
		AppId:      ref.AppID.String(),
		AppName:    ref.AppName,
		TemplateId: ref.TemplateID,
	}
}

// The automation branch takes precedence: when a canvas automation opened the
// work order, its identity is the source of truth for authorship even if the
// underlying run was launched under a member's session.
func serializeWorkOrderCreator(
	order *models.FactoryWorkOrder,
	createdByAutomation *factory.AutomationRef,
) *pb.WorkOrderCreator {
	if createdByAutomation != nil {
		return &pb.WorkOrderCreator{
			Kind: &pb.WorkOrderCreator_Automation{Automation: serializeAutomationRef(createdByAutomation)},
		}
	}

	if order.CreatedByID == nil {
		return nil
	}

	return &pb.WorkOrderCreator{
		Kind: &pb.WorkOrderCreator_User{
			User: &pb.UserRef{
				Id:           order.CreatedByID.String(),
				Name:         loadedMemberName(order.CreatedBy),
				Deleted:      loadedMemberDeleted(order.CreatedBy),
				FormerMember: loadedMemberFormer(order.CreatedBy),
			},
		},
	}
}

func serializeWorkOrderLineDispatches(
	dispatches []models.FactoryWorkOrderLineDispatchRecord,
	modelsByExecution map[uuid.UUID][]string,
) []*pb.WorkOrderLineDispatch {
	result := make([]*pb.WorkOrderLineDispatch, 0, len(dispatches))
	for _, dispatch := range dispatches {
		result = append(result, serializeWorkOrderLineDispatch(dispatch, modelsByExecution))
	}
	return result
}

func serializeWorkOrderLineDispatch(
	dispatch models.FactoryWorkOrderLineDispatchRecord,
	modelsByExecution map[uuid.UUID][]string,
) *pb.WorkOrderLineDispatch {
	item := &pb.WorkOrderLineDispatch{
		Id: dispatch.ID.String(),
		Line: &pb.LineRef{
			Id:   dispatch.LineID.String(),
			Name: dispatch.LineName,
		},
		Steps:           serializeExecutionSteps(dispatch.Steps, dispatch.Executions),
		Stages:          serializeFactoryLineStages(dispatch.StagesValue()),
		State:           serializeLineDispatchState(dispatch.State),
		Result:          serializeLineDispatchResult(dispatch.Result),
		CreatedAt:       timestamppb.New(dispatch.CreatedAt),
		StepExecutions:  serializeWorkOrderExecutions(dispatch.Executions, dispatch.Steps, modelsByExecution),
		Model:           dispatch.Model,
		ThinkingLevel:   dispatch.ThinkingLevel,
		CurrentStageKey: dispatch.CurrentStageKey,
	}
	for _, step := range dispatch.Steps {
		if step.CursorVariantOverride != "" {
			item.CursorVariant = step.CursorVariantOverride
			break
		}
	}
	if dispatch.FinishedAt != nil {
		item.FinishedAt = timestamppb.New(*dispatch.FinishedAt)
	}
	if dispatch.QueueItem != nil {
		item.QueueItem = serializeWorkOrderQueueItem(dispatch.QueueItem, dispatch.Steps)
	}
	return item
}

func serializeWorkOrderQueueItem(
	item *models.FactoryWorkOrderQueueItemRecord,
	steps []models.FactoryLineStep,
) *pb.WorkOrderQueueItem {
	result := &pb.WorkOrderQueueItem{
		Id:        item.ID.String(),
		StepName:  item.StepName,
		StepIndex: int32(item.StepIndex),
		Position:  int32(item.Position),
		CreatedAt: timestamppb.New(item.CreatedAt),
		AppId:     item.AppID.String(),
		StageKey:  item.StageKey,
	}
	if result.StageKey == "" && item.StepIndex >= 0 && item.StepIndex < len(steps) {
		result.StageKey = steps[item.StepIndex].StageKey
	}
	return result
}

func serializeLineDispatchState(state string) pb.WorkOrderLineDispatch_State {
	switch state {
	case models.FactoryWorkOrderLineDispatchStateActive:
		return pb.WorkOrderLineDispatch_STATE_ACTIVE
	case models.FactoryWorkOrderLineDispatchStateFinished:
		return pb.WorkOrderLineDispatch_STATE_FINISHED
	default:
		return pb.WorkOrderLineDispatch_STATE_UNKNOWN
	}
}

func serializeLineDispatchResult(result string) pb.WorkOrderLineDispatch_Result {
	switch result {
	case models.CanvasRunResultPassed:
		return pb.WorkOrderLineDispatch_RESULT_PASSED
	case models.CanvasRunResultFailed:
		return pb.WorkOrderLineDispatch_RESULT_FAILED
	case models.CanvasRunResultCancelled:
		return pb.WorkOrderLineDispatch_RESULT_CANCELLED
	default:
		return pb.WorkOrderLineDispatch_RESULT_UNKNOWN
	}
}

func serializeWorkOrderExecutions(
	executions []models.FactoryWorkOrderExecutionRecord,
	steps []models.FactoryLineStep,
	modelsByExecution map[uuid.UUID][]string,
) []*pb.WorkOrderExecution {
	result := make([]*pb.WorkOrderExecution, 0, len(executions))
	for _, execution := range executions {
		item := serializeWorkOrderExecution(execution, modelsByExecution[execution.ID])
		if execution.StepIndex >= 0 && execution.StepIndex < len(steps) {
			item.StageKey = steps[execution.StepIndex].StageKey
		}
		if len(execution.CursorChoices) > 0 {
			item.Request = &pb.WorkOrderExecutionStep{Name: item.Step, StepIndex: item.StepIndex, StageKey: item.StageKey, AppId: item.Run.GetAppId()}
			setCursorRequest(item.Request, execution.CursorChoices)
		}
		result = append(result, item)
	}
	return result
}

func serializeWorkOrderExecution(execution models.FactoryWorkOrderExecutionRecord, models []string) *pb.WorkOrderExecution {
	item := &pb.WorkOrderExecution{
		Id:              execution.ID.String(),
		Step:            execution.StepName,
		StepIndex:       int32(execution.StepIndex),
		State:           serializeWorkOrderExecutionState(execution.Status, execution.RunState),
		Result:          serializeWorkOrderExecutionResult(execution.Result, execution.RunResult),
		CreatedAt:       timestamppb.New(execution.CreatedAt),
		UpdatedAt:       timestamppb.New(execution.UpdatedAt),
		TotalTokens:     execution.TotalTokens,
		CostCents:       execution.CostCents,
		DurationSeconds: execution.DurationSeconds,
		Models:          models,
		ExecutedModels:  execution.ExecutedModels,
		UsageMeasured:   execution.UsageMeasured,
		UsagePartial:    execution.UsagePartial,
	}
	if execution.RunID != nil {
		runRef := &pb.WorkOrderExecution_RunRef{
			Id:      execution.RunID.String(),
			AppName: execution.CanvasName,
		}
		if execution.CanvasID != nil {
			runRef.AppId = execution.CanvasID.String()
		}
		item.Run = runRef
	}
	if execution.FinishedAt != nil {
		item.FinishedAt = timestamppb.New(*execution.FinishedAt)
	}
	if execution.FailureReason != nil {
		item.FailureReason = *execution.FailureReason
	}
	return item
}

func serializeExecutionSteps(
	steps []models.FactoryLineStep,
	executions []models.FactoryWorkOrderExecutionRecord,
) []*pb.WorkOrderExecutionStep {
	if len(steps) == 0 {
		return nil
	}

	nameByIndex := make(map[int]string, len(executions))
	for _, execution := range executions {
		name := execution.CanvasName
		if name == "" {
			name = execution.StepName
		}
		if name != "" {
			nameByIndex[execution.StepIndex] = name
		}
	}

	result := make([]*pb.WorkOrderExecutionStep, len(steps))
	for i := range steps {
		name := nameByIndex[i]
		if name == "" {
			name = steps[i].StageName
		}
		result[i] = &pb.WorkOrderExecutionStep{
			Name:        name,
			StepIndex:   int32(i),
			StageKey:    steps[i].StageKey,
			AppId:       steps[i].AppID.String(),
			ManualStart: steps[i].ManualStart || steps[i].StartMode == "manual",
		}
		setCursorRequest(result[i], steps[i].CursorChoices)
	}
	return result
}

func setCursorRequest(step *pb.WorkOrderExecutionStep, choices map[string]models.CursorChoice) {
	for _, id := range slices.Sorted(maps.Keys(choices)) {
		choice := choices[id]
		step.Provider = models.UsageProviderCursor
		step.RequestedCursorChoices = append(step.RequestedCursorChoices, &pb.WorkOrderExecutionStep_CursorModelRequest{
			NodeId: id, Model: choice.Model, VariantId: choice.Variant, VariantName: choice.VariantName,
		})
		if !slices.Contains(step.RequestedModels, choice.Model) {
			step.RequestedModels = append(step.RequestedModels, choice.Model)
		}
		if choice.VariantName != "" && !slices.Contains(step.RequestedCursorVariants, choice.VariantName) {
			step.RequestedCursorVariants = append(step.RequestedCursorVariants, choice.VariantName)
		}
	}
}

func serializeWorkOrderExecutionState(status, runState string) pb.WorkOrderExecution_State {
	if runState == models.CanvasRunStateCancelling {
		return pb.WorkOrderExecution_STATE_CANCELLING
	}

	switch status {
	case models.FactoryWorkOrderExecutionStatusPending:
		return pb.WorkOrderExecution_STATE_PENDING
	case models.FactoryWorkOrderExecutionStatusRunning:
		return pb.WorkOrderExecution_STATE_STARTED
	case models.FactoryWorkOrderExecutionStatusFinished:
		return pb.WorkOrderExecution_STATE_FINISHED
	default:
		return pb.WorkOrderExecution_STATE_UNKNOWN
	}
}

func serializeWorkOrderExecutionResult(executionResult, runResult string) pb.WorkOrderExecution_Result {
	result := executionResult
	if result == "" {
		result = runResult
	}

	switch result {
	case models.CanvasRunResultPassed:
		return pb.WorkOrderExecution_RESULT_PASSED
	case models.CanvasRunResultFailed:
		return pb.WorkOrderExecution_RESULT_FAILED
	case models.CanvasRunResultCancelled:
		return pb.WorkOrderExecution_RESULT_CANCELLED
	default:
		return pb.WorkOrderExecution_RESULT_UNKNOWN
	}
}

func serializeWorkOrderState(state string) pb.WorkOrder_State {
	switch state {
	case models.FactoryWorkOrderStateDraft:
		return pb.WorkOrder_STATE_DRAFT
	case models.FactoryWorkOrderStateOpen:
		return pb.WorkOrder_STATE_OPEN
	case models.FactoryWorkOrderStateClosed:
		return pb.WorkOrder_STATE_CLOSED
	default:
		return pb.WorkOrder_STATE_UNSPECIFIED
	}
}

func WorkOrderStateToProto(state string) pb.WorkOrder_State {
	return serializeWorkOrderState(state)
}

func serializeWorkOrderResult(result string) pb.WorkOrder_Result {
	switch result {
	case models.FactoryWorkOrderResultCompleted:
		return pb.WorkOrder_RESULT_COMPLETED
	case models.FactoryWorkOrderResultRejected, models.FactoryWorkOrderResultManualRejected:
		return pb.WorkOrder_RESULT_REJECTED
	case models.FactoryWorkOrderResultFailed:
		return pb.WorkOrder_RESULT_FAILED
	case models.FactoryWorkOrderResultArchived:
		return pb.WorkOrder_RESULT_ARCHIVED
	case models.FactoryWorkOrderResultPRClosed:
		return pb.WorkOrder_RESULT_PR_CLOSED
	default:
		return pb.WorkOrder_RESULT_UNSPECIFIED
	}
}

func serializeWorkOrderAssignees(assignees []models.FactoryWorkOrderAssignee) []*pb.UserRef {
	result := make([]*pb.UserRef, 0, len(assignees))
	for _, assignee := range assignees {
		result = append(result, &pb.UserRef{
			Id:           assignee.UserID.String(),
			Name:         loadedMemberName(assignee.User),
			Deleted:      loadedMemberDeleted(assignee.User),
			FormerMember: loadedMemberFormer(assignee.User),
		})
	}
	return result
}

func loadedMemberName(user *models.User) string {
	if user == nil {
		return ""
	}
	return user.Name
}

func loadedMemberDeleted(user *models.User) bool {
	return user != nil && user.Account != nil && user.Account.DeletedAt.Valid
}

func loadedMemberFormer(user *models.User) bool {
	return user != nil && user.DeletedAt.Valid && !loadedMemberDeleted(user)
}

func refinementModelValue(order *models.FactoryWorkOrder) string {
	if order.RefinementModel == nil {
		return ""
	}
	return *order.RefinementModel
}

func serializePendingHandOff(order *models.FactoryWorkOrder) *pb.PendingHandOff {
	if order.PendingHandOff == nil {
		return nil
	}
	pending := order.PendingHandOff.Data()
	return &pb.PendingHandOff{
		LineId:          pending.LineID.String(),
		Column:          pending.Column,
		PullRequestUrl:  pending.PullRequestURL,
		PullRequestUrls: pending.URLs(),
	}
}

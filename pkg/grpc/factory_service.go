package grpc

import (
	"context"

	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	actions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/registry"
)

type FactoryService struct {
	pb.UnimplementedFactoriesServer

	registry *registry.Registry
	// An intake owns a canvas, so creating one needs everything canvas
	// creation needs.
	intakeDeps actions.IntakeDependencies
}

func NewFactoryService(
	reg *registry.Registry,
	encryptor crypto.Encryptor,
	authService authorization.Authorization,
	webhookBaseURL string,
) *FactoryService {
	return &FactoryService{
		registry: reg,
		intakeDeps: actions.IntakeDependencies{
			Registry:       reg,
			Encryptor:      encryptor,
			AuthService:    authService,
			WebhookBaseURL: webhookBaseURL,
		},
	}
}

func (s *FactoryService) ListFactories(ctx context.Context, req *pb.ListFactoriesRequest) (*pb.ListFactoriesResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ListFactories(ctx, organizationID)
}

func (s *FactoryService) DescribeFactoryConfigurationSource(ctx context.Context, req *pb.DescribeFactoryConfigurationSourceRequest) (*pb.DescribeFactoryConfigurationSourceResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.DescribeFactoryConfigurationSource(ctx, organizationID, req)
}

func (s *FactoryService) ListFactoryConfigurationSourceBranches(ctx context.Context, req *pb.ListFactoryConfigurationSourceBranchesRequest) (*pb.ListFactoryConfigurationSourceBranchesResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ListFactoryConfigurationSourceBranches(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) ConfigureFactoryConfigurationSource(ctx context.Context, req *pb.ConfigureFactoryConfigurationSourceRequest) (*pb.ConfigureFactoryConfigurationSourceResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ConfigureFactoryConfigurationSource(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) DisableFactoryConfigurationSource(ctx context.Context, req *pb.DisableFactoryConfigurationSourceRequest) (*pb.DisableFactoryConfigurationSourceResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.DisableFactoryConfigurationSource(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) SyncFactoryConfigurationNow(ctx context.Context, req *pb.SyncFactoryConfigurationNowRequest) (*pb.SyncFactoryConfigurationNowResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.SyncFactoryConfigurationNow(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) ExportFactoryConfiguration(ctx context.Context, req *pb.ExportFactoryConfigurationRequest) (*pb.ExportFactoryConfigurationResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ExportFactoryConfiguration(ctx, organizationID, req)
}

func (s *FactoryService) OpenFactoryConfigurationPullRequest(ctx context.Context, req *pb.OpenFactoryConfigurationPullRequestRequest) (*pb.OpenFactoryConfigurationPullRequestResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.OpenFactoryConfigurationPullRequest(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) PlanFactoryConfiguration(ctx context.Context, req *pb.PlanFactoryConfigurationRequest) (*pb.PlanFactoryConfigurationResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.PlanFactoryConfiguration(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) ApplyFactoryConfiguration(ctx context.Context, req *pb.ApplyFactoryConfigurationRequest) (*pb.ApplyFactoryConfigurationResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ApplyFactoryConfiguration(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) ListWorkspaceSetupRepositories(ctx context.Context, req *pb.ListWorkspaceSetupRepositoriesRequest) (*pb.ListWorkspaceSetupRepositoriesResponse, error) {
	organizationID, _ := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ListWorkspaceSetupRepositories(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) ListWorkspaceModelSources(ctx context.Context, _ *pb.ListWorkspaceModelSourcesRequest) (*pb.WorkspaceModelSources, error) {
	organizationID, _ := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ListWorkspaceModelSources(ctx, s.intakeDeps, organizationID)
}

func (s *FactoryService) ListModelSources(ctx context.Context, _ *pb.ListModelSourcesRequest) (*pb.ListModelSourcesResponse, error) {
	organizationID, _ := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ListModelSources(ctx, s.intakeDeps, organizationID)
}

func (s *FactoryService) CheckWorkspaceSetup(ctx context.Context, req *pb.CheckWorkspaceSetupRequest) (*pb.CheckWorkspaceSetupResponse, error) {
	organizationID, _ := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.CheckWorkspaceSetup(ctx, database.DB(ctx), s.intakeDeps, organizationID, req.GetRepository(), req.GetRepositoryHost())
}

func (s *FactoryService) PreviewWorkspaceSetup(ctx context.Context, req *pb.WorkspaceSetupRequest) (*pb.WorkspaceSetupResult, error) {
	organizationID, _ := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.PreviewWorkspaceSetup(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) CreateWorkspaceSetup(ctx context.Context, req *pb.WorkspaceSetupRequest) (*pb.WorkspaceSetupResult, error) {
	organizationID, _ := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.CreateWorkspaceSetup(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) CreateFactory(ctx context.Context, req *pb.CreateFactoryRequest) (*pb.CreateFactoryResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.CreateFactory(ctx, organizationID, req)
}

func (s *FactoryService) DescribeFactory(ctx context.Context, req *pb.DescribeFactoryRequest) (*pb.DescribeFactoryResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.DescribeFactory(ctx, s.intakeDeps, organizationID, req.GetId())
}

func (s *FactoryService) UpdateFactory(ctx context.Context, req *pb.UpdateFactoryRequest) (*pb.UpdateFactoryResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.UpdateFactory(ctx, organizationID, req)
}

func (s *FactoryService) SetFactoryVisibility(ctx context.Context, req *pb.SetFactoryVisibilityRequest) (*pb.SetFactoryVisibilityResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.SetFactoryVisibility(ctx, organizationID, req)
}

func (s *FactoryService) UpdateFactoryOnboarding(ctx context.Context, req *pb.UpdateFactoryOnboardingRequest) (*pb.UpdateFactoryOnboardingResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.UpdateFactoryOnboarding(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) SelectFactoryVCSProviderRepository(ctx context.Context, req *pb.SelectFactoryVCSProviderRepositoryRequest) (*pb.SelectFactoryVCSProviderRepositoryResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.SelectFactoryVCSProviderRepository(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) SwitchFactoryModelSource(ctx context.Context, req *pb.SwitchFactoryModelSourceRequest) (*pb.SwitchFactoryModelSourceResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.SwitchFactoryModelSource(ctx, s.registry, organizationID, req)
}

func (s *FactoryService) ListFactoryClaudeUsage(ctx context.Context, req *pb.ListFactoryClaudeUsageRequest) (*pb.ListFactoryClaudeUsageResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ListFactoryClaudeUsage(ctx, organizationID, req)
}

func (s *FactoryService) ListFactoryCodexUsage(ctx context.Context, req *pb.ListFactoryCodexUsageRequest) (*pb.ListFactoryCodexUsageResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ListFactoryCodexUsage(ctx, organizationID, req)
}

func (s *FactoryService) ListFactoryCursorUsage(ctx context.Context, req *pb.ListFactoryCursorUsageRequest) (*pb.ListFactoryCursorUsageResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ListFactoryCursorUsage(ctx, organizationID, req)
}

func (s *FactoryService) DescribeFactoryCodexConnection(ctx context.Context, req *pb.DescribeFactoryCodexConnectionRequest) (*pb.DescribeFactoryCodexConnectionResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.DescribeFactoryCodexConnection(ctx, organizationID, req)
}

func (s *FactoryService) StartFactoryCodexConnection(ctx context.Context, req *pb.StartFactoryCodexConnectionRequest) (*pb.StartFactoryCodexConnectionResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.StartFactoryCodexConnection(ctx, s.intakeDeps.Encryptor, organizationID, req)
}

func (s *FactoryService) CancelFactoryCodexConnection(ctx context.Context, req *pb.CancelFactoryCodexConnectionRequest) (*pb.CancelFactoryCodexConnectionResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.CancelFactoryCodexConnection(ctx, s.intakeDeps.Encryptor, organizationID, req)
}

func (s *FactoryService) DisconnectFactoryCodexConnection(ctx context.Context, req *pb.DisconnectFactoryCodexConnectionRequest) (*pb.DisconnectFactoryCodexConnectionResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.DisconnectFactoryCodexConnection(ctx, organizationID, req)
}

func (s *FactoryService) UpdateFactoryRepository(ctx context.Context, req *pb.UpdateFactoryRepositoryRequest) (*pb.UpdateFactoryRepositoryResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.UpdateFactoryRepository(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) DeleteFactory(ctx context.Context, req *pb.DeleteFactoryRequest) (*pb.DeleteFactoryResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.DeleteFactory(ctx, organizationID, req.GetId())
}

func (s *FactoryService) CreateFactoryLine(ctx context.Context, req *pb.CreateFactoryLineRequest) (*pb.CreateFactoryLineResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.CreateFactoryLine(ctx, organizationID, req)
}

func (s *FactoryService) UpdateFactoryLine(ctx context.Context, req *pb.UpdateFactoryLineRequest) (*pb.UpdateFactoryLineResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.UpdateFactoryLine(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) ListFactoryAutomations(ctx context.Context, req *pb.ListFactoryAutomationsRequest) (*pb.ListFactoryAutomationsResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ListFactoryAutomations(ctx, organizationID, req)
}

func (s *FactoryService) CreateFactoryAutomation(ctx context.Context, req *pb.CreateFactoryAutomationRequest) (*pb.CreateFactoryAutomationResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.CreateFactoryAutomation(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) CreateFactoryCustomAutomation(ctx context.Context, req *pb.CreateFactoryCustomAutomationRequest) (*pb.CreateFactoryCustomAutomationResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.CreateFactoryCustomAutomation(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) DescribeFactoryCustomAutomation(ctx context.Context, req *pb.DescribeFactoryCustomAutomationRequest) (*pb.DescribeFactoryCustomAutomationResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.DescribeFactoryCustomAutomation(ctx, organizationID, req)
}

func (s *FactoryService) UpdateFactoryCustomAutomation(ctx context.Context, req *pb.UpdateFactoryCustomAutomationRequest) (*pb.UpdateFactoryCustomAutomationResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.UpdateFactoryCustomAutomation(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) RunFactoryCustomAutomation(ctx context.Context, req *pb.RunFactoryCustomAutomationRequest) (*pb.RunFactoryCustomAutomationResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.RunFactoryCustomAutomation(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) PreviewFactorySchedule(ctx context.Context, req *pb.PreviewFactoryScheduleRequest) (*pb.PreviewFactoryScheduleResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.PreviewFactorySchedule(ctx, organizationID, req)
}

func (s *FactoryService) DeleteFactoryAutomation(ctx context.Context, req *pb.DeleteFactoryAutomationRequest) (*pb.DeleteFactoryAutomationResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.DeleteFactoryAutomation(ctx, organizationID, req)
}

func (s *FactoryService) MaterializeFactoryAppTemplate(ctx context.Context, req *pb.MaterializeFactoryAppTemplateRequest) (*pb.MaterializeFactoryAppTemplateResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.MaterializeFactoryAppTemplate(ctx, organizationID, req)
}

func (s *FactoryService) MaterializeFactoryAutomationDefaults(ctx context.Context, req *pb.MaterializeFactoryAutomationDefaultsRequest) (*pb.MaterializeFactoryAutomationDefaultsResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.MaterializeFactoryAutomationDefaults(ctx, organizationID, req)
}

func (s *FactoryService) ListFactoryIntakes(ctx context.Context, req *pb.ListFactoryIntakesRequest) (*pb.ListFactoryIntakesResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ListFactoryIntakes(ctx, organizationID, req)
}

func (s *FactoryService) CreateFactoryIntake(ctx context.Context, req *pb.CreateFactoryIntakeRequest) (*pb.CreateFactoryIntakeResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.CreateFactoryIntake(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) UpdateFactoryIntake(ctx context.Context, req *pb.UpdateFactoryIntakeRequest) (*pb.UpdateFactoryIntakeResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.UpdateFactoryIntake(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) DeleteFactoryIntake(ctx context.Context, req *pb.DeleteFactoryIntakeRequest) (*pb.DeleteFactoryIntakeResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.DeleteFactoryIntake(ctx, organizationID, req)
}

func (s *FactoryService) ListFactoryIntakeRuns(ctx context.Context, req *pb.ListFactoryIntakeRunsRequest) (*pb.ListFactoryIntakeRunsResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ListFactoryIntakeRuns(ctx, organizationID, req)
}

func (s *FactoryService) ListFactoryPRFeedbackHandlers(ctx context.Context, req *pb.ListFactoryPRFeedbackHandlersRequest) (*pb.ListFactoryPRFeedbackHandlersResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ListFactoryPRFeedbackHandlers(ctx, organizationID, req)
}

func (s *FactoryService) CreateFactoryPRFeedbackHandler(ctx context.Context, req *pb.CreateFactoryPRFeedbackHandlerRequest) (*pb.CreateFactoryPRFeedbackHandlerResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.CreateFactoryPRFeedbackHandler(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) UpdateFactoryPRFeedbackHandler(ctx context.Context, req *pb.UpdateFactoryPRFeedbackHandlerRequest) (*pb.UpdateFactoryPRFeedbackHandlerResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.UpdateFactoryPRFeedbackHandler(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) DeleteFactoryPRFeedbackHandler(ctx context.Context, req *pb.DeleteFactoryPRFeedbackHandlerRequest) (*pb.DeleteFactoryPRFeedbackHandlerResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.DeleteFactoryPRFeedbackHandler(ctx, organizationID, req)
}

func (s *FactoryService) DescribeFactoryPullRequest(ctx context.Context, req *pb.DescribeFactoryPullRequestRequest) (*pb.DescribeFactoryPullRequestResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.DescribeFactoryPullRequest(ctx, organizationID, req)
}

func (s *FactoryService) CreateFactoryPullRequest(ctx context.Context, req *pb.CreateFactoryPullRequestRequest) (*pb.CreateFactoryPullRequestResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.CreateFactoryPullRequest(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) UpdateFactoryPullRequest(ctx context.Context, req *pb.UpdateFactoryPullRequestRequest) (*pb.UpdateFactoryPullRequestResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.UpdateFactoryPullRequest(ctx, organizationID, req)
}

func (s *FactoryService) DescribeFactoryPullRequestMergeability(ctx context.Context, req *pb.DescribeFactoryPullRequestMergeabilityRequest) (*pb.DescribeFactoryPullRequestMergeabilityResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.DescribeFactoryPullRequestMergeability(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) ContinueFactoryPullRequestFixes(ctx context.Context, req *pb.ContinueFactoryPullRequestFixesRequest) (*pb.ContinueFactoryPullRequestFixesResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ContinueFactoryPullRequestFixes(ctx, organizationID, req)
}

func (s *FactoryService) SearchFactoryIntakeItems(ctx context.Context, req *pb.SearchFactoryIntakeItemsRequest) (*pb.SearchFactoryIntakeItemsResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.SearchFactoryIntakeItems(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) SearchDependabotIntakeSetupItems(ctx context.Context, req *pb.SearchDependabotIntakeSetupItemsRequest) (*pb.SearchFactoryIntakeItemsResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.SearchDependabotIntakeSetupItems(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) ImportFactoryIntakeItem(ctx context.Context, req *pb.ImportFactoryIntakeItemRequest) (*pb.ImportFactoryIntakeItemResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ImportFactoryIntakeItem(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) RefreshBacklog(ctx context.Context, req *pb.RefreshBacklogRequest) (*pb.RefreshBacklogResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.RefreshBacklog(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) ListWorkOrders(ctx context.Context, req *pb.ListWorkOrdersRequest) (*pb.ListWorkOrdersResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ListWorkOrders(ctx, organizationID, req)
}

func (s *FactoryService) CreateWorkOrder(ctx context.Context, req *pb.CreateWorkOrderRequest) (*pb.CreateWorkOrderResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.CreateWorkOrder(ctx, organizationID, req)
}

func (s *FactoryService) DescribeWorkOrder(ctx context.Context, req *pb.DescribeWorkOrderRequest) (*pb.DescribeWorkOrderResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.DescribeWorkOrder(ctx, organizationID, req)
}

func (s *FactoryService) ListWorkOrderEvents(ctx context.Context, req *pb.ListWorkOrderEventsRequest) (*pb.ListWorkOrderEventsResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	allowed, err := canReadOptionalFields(ctx, s.intakeDeps.AuthService, organizationID, "work_order_agent_content")
	if err != nil {
		return nil, err
	}
	return actions.ListWorkOrderEvents(ctx, organizationID, req, allowed)
}

func (s *FactoryService) ListTaskLabels(
	ctx context.Context,
	req *pb.ListTaskLabelsRequest,
) (*pb.ListTaskLabelsResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ListTaskLabels(ctx, organizationID, req)
}

func (s *FactoryService) DeleteTaskLabel(
	ctx context.Context,
	req *pb.DeleteTaskLabelRequest,
) (*pb.DeleteTaskLabelResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.DeleteTaskLabel(ctx, organizationID, req)
}

func (s *FactoryService) UpdateWorkOrderLabels(
	ctx context.Context,
	req *pb.UpdateWorkOrderLabelsRequest,
) (*pb.UpdateWorkOrderLabelsResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.UpdateWorkOrderLabels(ctx, organizationID, req)
}

func (s *FactoryService) UpdateWorkOrderAssignees(
	ctx context.Context,
	req *pb.UpdateWorkOrderAssigneesRequest,
) (*pb.UpdateWorkOrderAssigneesResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.UpdateWorkOrderAssignees(ctx, organizationID, req)
}

func (s *FactoryService) SuggestTaskOwners(
	ctx context.Context,
	req *pb.SuggestTaskOwnersRequest,
) (*pb.SuggestTaskOwnersResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.SuggestTaskOwners(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) UpdateWorkOrder(
	ctx context.Context,
	req *pb.UpdateWorkOrderRequest,
) (*pb.UpdateWorkOrderResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.UpdateWorkOrder(ctx, organizationID, req)
}

func (s *FactoryService) DispatchWorkOrder(ctx context.Context, req *pb.DispatchWorkOrderRequest) (*pb.DispatchWorkOrderResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.DispatchWorkOrder(ctx, organizationID, req)
}

func (s *FactoryService) CloseWorkOrder(ctx context.Context, req *pb.CloseWorkOrderRequest) (*pb.CloseWorkOrderResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.CloseWorkOrder(ctx, organizationID, req)
}

func (s *FactoryService) UpdateWorkOrderStatus(ctx context.Context, req *pb.UpdateWorkOrderStatusRequest) (*pb.UpdateWorkOrderStatusResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.UpdateWorkOrderStatus(ctx, organizationID, req)
}

func (s *FactoryService) SendWorkOrderToBacklog(ctx context.Context, req *pb.SendWorkOrderToBacklogRequest) (*pb.SendWorkOrderToBacklogResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.SendWorkOrderToBacklog(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) AddWorkOrderComment(ctx context.Context, req *pb.AddWorkOrderCommentRequest) (*pb.AddWorkOrderCommentResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.AddWorkOrderComment(ctx, organizationID, req)
}

func (s *FactoryService) ListWorkOrderArtifacts(ctx context.Context, req *pb.ListWorkOrderArtifactsRequest) (*pb.ListWorkOrderArtifactsResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	allowed, err := canReadOptionalFields(ctx, s.intakeDeps.AuthService, organizationID, "work_order_agent_content")
	if err != nil {
		return nil, err
	}
	return actions.ListWorkOrderArtifacts(ctx, organizationID, req, allowed)
}

func (s *FactoryService) CreateWorkOrderArtifact(ctx context.Context, req *pb.CreateWorkOrderArtifactRequest) (*pb.CreateWorkOrderArtifactResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.CreateWorkOrderArtifact(ctx, organizationID, req)
}

func (s *FactoryService) RemoveWorkOrderArtifact(ctx context.Context, req *pb.RemoveWorkOrderArtifactRequest) (*pb.RemoveWorkOrderArtifactResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	allowed, err := canReadOptionalFields(ctx, s.intakeDeps.AuthService, organizationID, "work_order_agent_content")
	if err != nil {
		return nil, err
	}
	return actions.RemoveWorkOrderArtifact(ctx, organizationID, req, allowed)
}

func (s *FactoryService) AddWorkOrderChecks(ctx context.Context, req *pb.AddWorkOrderChecksRequest) (*pb.AddWorkOrderChecksResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.AddWorkOrderChecks(ctx, organizationID, req)
}

func (s *FactoryService) RemoveWorkOrderChecks(ctx context.Context, req *pb.RemoveWorkOrderChecksRequest) (*pb.RemoveWorkOrderChecksResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.RemoveWorkOrderChecks(ctx, organizationID, req)
}

func (s *FactoryService) DescribeFactoryMetricVelocity(ctx context.Context, req *pb.DescribeFactoryMetricVelocityRequest) (*pb.DescribeFactoryMetricVelocityResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.DescribeFactoryMetricVelocity(ctx, organizationID, req)
}

func (s *FactoryService) DescribeFactoryHealth(ctx context.Context, req *pb.DescribeFactoryHealthRequest) (*pb.DescribeFactoryHealthResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	canReadRuns, err := canReadOptionalFields(ctx, s.intakeDeps.AuthService, organizationID, "canvases")
	if err != nil {
		return nil, err
	}
	report, err := actions.DescribeFactoryHealth(ctx, organizationID, req)
	if err != nil {
		return nil, err
	}
	if !canReadRuns {
		report.Current.RunDetailsHidden = true
		report.Current.RecurringFailures = nil
		for _, automation := range report.Current.Automations {
			automation.LatestSuccessRunId = ""
			automation.LatestSuccessAt = nil
			automation.LatestFailure = ""
			automation.OngoingStreak = nil
			automation.LongestRecoveredStreak = nil
		}
	}
	return report, nil
}

func (s *FactoryService) ListFactoryHealthFailures(ctx context.Context, req *pb.ListFactoryHealthFailuresRequest) (*pb.ListFactoryHealthFailuresResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	canReadRuns, err := canReadOptionalFields(ctx, s.intakeDeps.AuthService, organizationID, "canvases")
	if err != nil {
		return nil, err
	}
	if !canReadRuns {
		return nil, grpcerrors.PermissionDenied(nil, "You need read access to all canvases to view failed runs.")
	}
	return actions.ListFactoryHealthFailures(ctx, organizationID, req)
}

func (s *FactoryService) DescribeFactorySpend(ctx context.Context, req *pb.DescribeFactorySpendRequest) (*pb.DescribeFactorySpendResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.DescribeFactorySpend(ctx, organizationID, req)
}

func (s *FactoryService) DescribeFactoryVelocity(ctx context.Context, req *pb.DescribeFactoryVelocityRequest) (*pb.DescribeFactoryVelocityResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.DescribeFactoryVelocity(ctx, organizationID, req)
}

func (s *FactoryService) SyncFactoryVelocity(ctx context.Context, req *pb.SyncFactoryVelocityRequest) (*pb.SyncFactoryVelocityResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.SyncFactoryVelocity(ctx, organizationID, req)
}

func (s *FactoryService) DescribeFactoryUsage(ctx context.Context, req *pb.DescribeFactoryUsageRequest) (*pb.DescribeFactoryUsageResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.DescribeFactoryUsage(ctx, organizationID, req)
}

func (s *FactoryService) ListFactoryWorkOrderRunUsage(ctx context.Context, req *pb.ListFactoryWorkOrderRunUsageRequest) (*pb.ListFactoryWorkOrderRunUsageResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ListFactoryWorkOrderRunUsage(ctx, organizationID, req)
}

func (s *FactoryService) ExportFactoryWorkOrderRunUsage(ctx context.Context, req *pb.ExportFactoryWorkOrderRunUsageRequest) (*pb.ExportFactoryWorkOrderRunUsageResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ExportFactoryWorkOrderRunUsage(ctx, organizationID, req)
}

func (s *FactoryService) ListFactoryLLMModels(ctx context.Context, req *pb.ListFactoryLLMModelsRequest) (*pb.ListFactoryLLMModelsResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ListFactoryLLMModels(ctx, organizationID, req)
}

func (s *FactoryService) ListFactoryLineRunnerModels(ctx context.Context, req *pb.ListFactoryLineRunnerModelsRequest) (*pb.ListFactoryLineRunnerModelsResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ListFactoryLineRunnerModels(ctx, organizationID, req)
}

func (s *FactoryService) UpdateFactoryLLMModels(ctx context.Context, req *pb.UpdateFactoryLLMModelsRequest) (*pb.UpdateFactoryLLMModelsResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.UpdateFactoryLLMModels(ctx, organizationID, req)
}

func (s *FactoryService) DescribePlanningSession(ctx context.Context, req *pb.DescribePlanningSessionRequest) (*pb.DescribePlanningSessionResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.DescribePlanningSession(ctx, organizationID, req)
}

func (s *FactoryService) FindPlanningSessionByWorkOrder(ctx context.Context, req *pb.FindPlanningSessionByWorkOrderRequest) (*pb.FindPlanningSessionByWorkOrderResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.FindPlanningSessionByWorkOrder(ctx, organizationID, req)
}

func (s *FactoryService) GetTaskChat(ctx context.Context, req *pb.GetTaskChatRequest) (*pb.GetTaskChatResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.GetTaskChat(ctx, organizationID, req)
}

func (s *FactoryService) SendTaskChatMessage(ctx context.Context, req *pb.SendTaskChatMessageRequest) (*pb.SendTaskChatMessageResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.SendTaskChatMessage(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) AnswerTaskChatQuestion(ctx context.Context, req *pb.AnswerTaskChatQuestionRequest) (*pb.AnswerTaskChatQuestionResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.AnswerTaskChatQuestion(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) ConfirmTaskChatAction(ctx context.Context, req *pb.ConfirmTaskChatActionRequest) (*pb.ConfirmTaskChatActionResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ConfirmTaskChatAction(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) RejectTaskChatAction(ctx context.Context, req *pb.RejectTaskChatActionRequest) (*pb.RejectTaskChatActionResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.RejectTaskChatAction(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) StopTaskChatAssistant(ctx context.Context, req *pb.StopTaskChatAssistantRequest) (*pb.StopTaskChatAssistantResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.StopTaskChatAssistant(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) EndPlanningSession(ctx context.Context, req *pb.EndPlanningSessionRequest) (*pb.EndPlanningSessionResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.EndPlanningSession(ctx, organizationID, req)
}

func (s *FactoryService) SendPlanningSessionMessage(ctx context.Context, req *pb.SendPlanningSessionMessageRequest) (*pb.SendPlanningSessionMessageResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.SendPlanningSessionMessage(ctx, organizationID, req)
}

func (s *FactoryService) AnswerPlanningSessionSurvey(ctx context.Context, req *pb.AnswerPlanningSessionSurveyRequest) (*pb.AnswerPlanningSessionSurveyResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.AnswerPlanningSessionSurvey(ctx, organizationID, req)
}

func (s *FactoryService) ListFactoryAgentResources(ctx context.Context, req *pb.ListFactoryAgentResourcesRequest) (*pb.ListFactoryAgentResourcesResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ListFactoryAgentResources(ctx, organizationID, req)
}

func (s *FactoryService) CreateFactoryAgentResource(ctx context.Context, req *pb.CreateFactoryAgentResourceRequest) (*pb.CreateFactoryAgentResourceResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.CreateFactoryAgentResource(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) UpdateFactoryAgentResource(ctx context.Context, req *pb.UpdateFactoryAgentResourceRequest) (*pb.UpdateFactoryAgentResourceResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.UpdateFactoryAgentResource(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) RestoreFactorySystemSkill(ctx context.Context, req *pb.RestoreFactorySystemSkillRequest) (*pb.RestoreFactorySystemSkillResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.RestoreFactorySystemSkill(ctx, organizationID, req)
}

func (s *FactoryService) DeleteFactoryAgentResource(ctx context.Context, req *pb.DeleteFactoryAgentResourceRequest) (*pb.DeleteFactoryAgentResourceResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.DeleteFactoryAgentResource(ctx, s.intakeDeps, organizationID, req)
}

type mcpOAuthStartKey struct{}

// WithMCPOAuthStart binds the local gateway call to a validated browser session.
func WithMCPOAuthStart(ctx context.Context, session authentication.AccountSession, redirectURI, clientMetadataURL string) context.Context {
	return context.WithValue(ctx, mcpOAuthStartKey{}, actions.MCPOAuthStart{
		Session: session, RedirectURI: redirectURI, ClientMetadataURL: clientMetadataURL,
	})
}

func (s *FactoryService) StartFactoryAgentResourceOAuth(ctx context.Context, req *pb.StartFactoryAgentResourceOAuthRequest) (*pb.StartFactoryAgentResourceOAuthResponse, error) {
	start, ok := ctx.Value(mcpOAuthStartKey{}).(actions.MCPOAuthStart)
	if !ok {
		return nil, grpcerrors.Unauthenticated(nil, "browser session required")
	}
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.StartFactoryAgentResourceOAuth(ctx, s.intakeDeps, organizationID, req, start)
}

func (s *FactoryService) DisconnectFactoryAgentResourceOAuth(ctx context.Context, req *pb.DisconnectFactoryAgentResourceOAuthRequest) (*pb.DisconnectFactoryAgentResourceOAuthResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.DisconnectFactoryAgentResourceOAuth(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) ListFactoryAgentResourceTools(ctx context.Context, req *pb.ListFactoryAgentResourceToolsRequest) (*pb.ListFactoryAgentResourceToolsResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ListFactoryAgentResourceTools(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) ListFactoryMCPClients(ctx context.Context, req *pb.ListFactoryMCPClientsRequest) (*pb.ListFactoryMCPClientsResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ListFactoryMCPClients(ctx, organizationID, req)
}

func (s *FactoryService) RevokeFactoryMCPClient(ctx context.Context, req *pb.RevokeFactoryMCPClientRequest) (*pb.RevokeFactoryMCPClientResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.RevokeFactoryMCPClient(ctx, organizationID, req)
}

func (s *FactoryService) ListFactoryWebhooks(ctx context.Context, req *pb.ListFactoryWebhooksRequest) (*pb.ListFactoryWebhooksResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ListFactoryWebhooks(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) CreateFactoryWebhook(ctx context.Context, req *pb.CreateFactoryWebhookRequest) (*pb.CreateFactoryWebhookResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.CreateFactoryWebhook(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) UpdateFactoryWebhook(ctx context.Context, req *pb.UpdateFactoryWebhookRequest) (*pb.UpdateFactoryWebhookResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.UpdateFactoryWebhook(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) DeleteFactoryWebhook(ctx context.Context, req *pb.DeleteFactoryWebhookRequest) (*pb.DeleteFactoryWebhookResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.DeleteFactoryWebhook(ctx, organizationID, req)
}

func (s *FactoryService) RegenerateFactoryWebhookSecret(ctx context.Context, req *pb.RegenerateFactoryWebhookSecretRequest) (*pb.RegenerateFactoryWebhookSecretResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.RegenerateFactoryWebhookSecret(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) ListFactoryOwnerEligibility(ctx context.Context, req *pb.ListFactoryOwnerEligibilityRequest) (*pb.ListFactoryOwnerEligibilityResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ListFactoryOwnerEligibility(ctx, organizationID, req)
}

func (s *FactoryService) ResumeHandOffWorkOrder(ctx context.Context, req *pb.ResumeHandOffWorkOrderRequest) (*pb.ResumeHandOffWorkOrderResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ResumeHandOffWorkOrder(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) SearchFactoryPullRequestImportItems(ctx context.Context, req *pb.SearchFactoryPullRequestImportItemsRequest) (*pb.SearchFactoryPullRequestImportItemsResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.SearchFactoryPullRequestImportItems(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) ImportFactoryPullRequest(ctx context.Context, req *pb.ImportFactoryPullRequestRequest) (*pb.ImportFactoryPullRequestResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	return actions.ImportFactoryPullRequest(ctx, s.intakeDeps, organizationID, req)
}

func (s *FactoryService) ListFactoryStageRunSummaries(ctx context.Context, req *pb.ListFactoryStageRunSummariesRequest) (*pb.ListFactoryStageRunSummariesResponse, error) {
	return actions.ListFactoryStageRunSummaries(ctx, ctx.Value(authorization.OrganizationContextKey).(string), req)
}
func (s *FactoryService) ListFactoryStageRuns(ctx context.Context, req *pb.ListFactoryStageRunsRequest) (*pb.ListFactoryStageRunsResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	canReadTasks, err := canReadOptionalFields(ctx, s.intakeDeps.AuthService, organizationID, "work_orders")
	if err != nil {
		return nil, err
	}
	if !canReadTasks && req.GetWorkOrderId() != "" {
		return nil, grpcerrors.PermissionDenied(nil, "task read permission is required to filter runs by task")
	}
	response, err := actions.ListFactoryStageRuns(ctx, organizationID, req)
	if err == nil && !canReadTasks {
		for _, run := range response.Runs {
			actions.HideStageRunTasks(run)
		}
	}
	return response, err
}
func (s *FactoryService) DescribeFactoryStageRun(ctx context.Context, req *pb.DescribeFactoryStageRunRequest) (*pb.DescribeFactoryStageRunResponse, error) {
	organizationID := ctx.Value(authorization.OrganizationContextKey).(string)
	canReadTasks, err := canReadOptionalFields(ctx, s.intakeDeps.AuthService, organizationID, "work_orders")
	if err != nil {
		return nil, err
	}
	access := actions.StageRunReadAccess{Tasks: canReadTasks}
	if req.GetIncludeTrace() {
		access.Fleets, err = canReadOptionalFields(ctx, s.intakeDeps.AuthService, organizationID, "org")
		if err != nil {
			return nil, err
		}
	}
	return actions.DescribeFactoryStageRun(ctx, organizationID, req, access)
}

func (s *FactoryService) DescribeFactoryStageRunById(ctx context.Context, req *pb.DescribeFactoryStageRunByIdRequest) (*pb.DescribeFactoryStageRunResponse, error) {
	organizationID, _ := ctx.Value(authorization.OrganizationContextKey).(string)
	if organizationID == "" {
		return nil, grpcerrors.NotFound(nil, "workspace run not found")
	}
	factoryID, err := actions.ResolveStageRunFactoryID(ctx, organizationID, req.GetRunId())
	if err != nil {
		return nil, err
	}
	return s.DescribeFactoryStageRun(ctx, &pb.DescribeFactoryStageRunRequest{
		FactoryId: factoryID.String(), RunId: req.GetRunId(), IncludeQueued: true, IncludeTrace: true,
	})
}

package grpc

import (
	"context"
	"time"

	"github.com/superplanehq/superplane/pkg/authentication"

	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/githubapp"
	"github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/grpc/actions/me"
	factorypb "github.com/superplanehq/superplane/pkg/protos/factories"
	pb "github.com/superplanehq/superplane/pkg/protos/me"
	"google.golang.org/protobuf/types/known/emptypb"
)

const vcsProviderInstallationCheckInterval = 10 * time.Second

type MeService struct {
	encryptor          crypto.Encryptor
	authService        authorization.Authorization
	installationChecks *me.VCSProviderInstallationChecks
	cursorLogins       *me.CursorLogins
	cursorCatalogs     *me.CursorCatalogs
	cursorUsage        *me.CursorUsage
}

func NewMeService(authService authorization.Authorization, encryptor crypto.Encryptor) *MeService {
	return &MeService{
		encryptor:          encryptor,
		authService:        authService,
		installationChecks: me.NewVCSProviderInstallationChecks(vcsProviderInstallationCheckInterval),
		cursorLogins:       me.NewCursorLogins(),
		cursorCatalogs:     me.NewCursorCatalogs(nil, encryptor),
		cursorUsage:        me.NewCursorUsage(encryptor),
	}
}

func (s *MeService) RefreshCursorModels(ctx context.Context, req *pb.RefreshCursorModelsRequest) (*pb.RefreshCursorModelsResponse, error) {
	return s.cursorCatalogs.Refresh(ctx)
}

func (s *MeService) DescribeCursorUsage(ctx context.Context, req *pb.DescribeCursorUsageRequest) (*pb.DescribeCursorUsageResponse, error) {
	return s.cursorUsage.Describe(ctx)
}

func (s *MeService) DescribeCursorConnection(ctx context.Context, req *pb.DescribeCursorConnectionRequest) (*pb.DescribeCursorConnectionResponse, error) {
	connection, err := s.cursorLogins.Describe(ctx)
	if err != nil {
		return nil, err
	}
	return &pb.DescribeCursorConnectionResponse{Connection: connection}, nil
}

func (s *MeService) StartCursorConnection(ctx context.Context, req *pb.StartCursorConnectionRequest) (*pb.StartCursorConnectionResponse, error) {
	connection, err := s.cursorLogins.Start(ctx, s.encryptor)
	if err != nil {
		return nil, err
	}
	return &pb.StartCursorConnectionResponse{Connection: connection}, nil
}

func (s *MeService) CancelCursorConnection(ctx context.Context, req *pb.CancelCursorConnectionRequest) (*pb.CancelCursorConnectionResponse, error) {
	connection, err := s.cursorLogins.Cancel(ctx)
	if err != nil {
		return nil, err
	}
	return &pb.CancelCursorConnectionResponse{Connection: connection}, nil
}

func (s *MeService) DisconnectCursorConnection(ctx context.Context, req *pb.DisconnectCursorConnectionRequest) (*pb.DisconnectCursorConnectionResponse, error) {
	connection, err := s.cursorLogins.Disconnect(ctx)
	if err != nil {
		return nil, err
	}
	return &pb.DisconnectCursorConnectionResponse{Connection: connection}, nil
}

func (s *MeService) Me(ctx context.Context, req *pb.MeRequest) (*pb.MeResponse, error) {
	return me.GetUser(ctx, s.authService, req.GetIncludePermissions())
}

func (s *MeService) RegenerateToken(ctx context.Context, req *emptypb.Empty) (*pb.RegenerateTokenResponse, error) {
	return me.RegenerateToken(ctx)
}

func (s *MeService) ListTokens(ctx context.Context, req *pb.ListTokensRequest) (*pb.ListTokensResponse, error) {
	return me.ListTokens(ctx)
}

func (s *MeService) ListCodexUsage(ctx context.Context, req *pb.ListCodexUsageRequest) (*pb.ListCodexUsageResponse, error) {
	return me.ListCodexUsage(ctx)
}

func (s *MeService) ListModelStatus(ctx context.Context, req *pb.ListModelStatusRequest) (*pb.ListModelStatusResponse, error) {
	return me.ListModelStatus(ctx, req)
}

func (s *MeService) CreateToken(ctx context.Context, req *pb.CreateTokenRequest) (*pb.CreateTokenResponse, error) {
	return me.CreateToken(ctx, req)
}

func (s *MeService) RevokeToken(ctx context.Context, req *pb.RevokeTokenRequest) (*pb.RevokeTokenResponse, error) {
	return me.RevokeToken(ctx, req)
}

func (s *MeService) DescribeNotificationSettings(ctx context.Context, req *pb.DescribeNotificationSettingsRequest) (*pb.DescribeNotificationSettingsResponse, error) {
	return me.DescribeNotificationSettings(ctx)
}

func (s *MeService) UpdateNotificationSettings(ctx context.Context, req *pb.UpdateNotificationSettingsRequest) (*pb.UpdateNotificationSettingsResponse, error) {
	return me.UpdateNotificationSettings(ctx, req)
}

func (s *MeService) DescribeLastLocation(ctx context.Context, req *pb.DescribeLastLocationRequest) (*pb.DescribeLastLocationResponse, error) {
	return me.DescribeLastLocation(ctx)
}

func (s *MeService) SaveLastLocation(ctx context.Context, req *pb.SaveLastLocationRequest) (*pb.SaveLastLocationResponse, error) {
	return me.SaveLastLocation(ctx, req)
}

func (s *MeService) DescribeVCSProviderOnboarding(ctx context.Context, req *pb.DescribeVCSProviderOnboardingRequest) (*pb.DescribeVCSProviderOnboardingResponse, error) {
	return me.DescribeVCSProviderOnboarding(ctx, req.GetProvider())
}

func (s *MeService) SelectVCSProviderOnboardingIdentity(ctx context.Context, req *pb.SelectVCSProviderOnboardingIdentityRequest) (*pb.SelectVCSProviderOnboardingIdentityResponse, error) {
	return me.SelectVCSProviderOnboardingIdentity(ctx, req.GetProvider(), req.GetUserId(), req.GetProviderUserId())
}

func (s *MeService) StartVCSProviderInstallation(ctx context.Context, req *pb.StartVCSProviderInstallationRequest) (*pb.StartVCSProviderInstallationResponse, error) {
	return me.StartVCSProviderInstallation(ctx, req.GetProvider())
}

func (s *MeService) ConfigureVCSProviderInstallation(ctx context.Context, req *pb.ConfigureVCSProviderInstallationRequest) (*pb.ConfigureVCSProviderInstallationResponse, error) {
	return me.ConfigureVCSProviderInstallation(ctx, req.GetProvider(), req.GetInstallationId())
}

func (s *MeService) RefreshVCSProviderOnboarding(ctx context.Context, req *pb.RefreshVCSProviderOnboardingRequest) (*pb.RefreshVCSProviderOnboardingResponse, error) {
	return me.RefreshVCSProviderOnboarding(ctx, req.GetProvider(), req.RepositoryId)
}

func (s *MeService) VerifyVCSProviderInstallations(ctx context.Context, req *pb.VerifyVCSProviderInstallationsRequest) (*pb.VerifyVCSProviderInstallationsResponse, error) {
	return me.VerifyVCSProviderInstallations(ctx, req.GetProvider(), s.installationChecks, githubInstallationVerifier{})
}

type githubInstallationVerifier struct{}

func (githubInstallationVerifier) VerifyInstallation(ctx context.Context, installationID int64) error {
	cfg, err := githubapp.ResolveProcess(ctx)
	if err != nil {
		return err
	}
	catalog, err := githubapp.NewCatalog(database.DB(ctx), cfg)
	if err != nil {
		return err
	}
	return catalog.VerifyInstallation(ctx, installationID)
}

func (s *MeService) DescribeCodexConnection(ctx context.Context, req *pb.DescribeCodexConnectionRequest) (*pb.DescribeCodexConnectionResponse, error) {
	organizationID, _ := authentication.GetOrganizationIdFromMetadata(ctx)
	result, err := factories.DescribeFactoryCodexConnection(ctx, organizationID, &factorypb.DescribeFactoryCodexConnectionRequest{})
	if err != nil {
		return nil, err
	}
	return &pb.DescribeCodexConnectionResponse{Connection: result.Connection}, nil
}

func (s *MeService) StartCodexConnection(ctx context.Context, req *pb.StartCodexConnectionRequest) (*pb.StartCodexConnectionResponse, error) {
	organizationID, _ := authentication.GetOrganizationIdFromMetadata(ctx)
	result, err := factories.StartFactoryCodexConnection(ctx, s.encryptor, organizationID, &factorypb.StartFactoryCodexConnectionRequest{RefreshCatalog: req.GetRefreshCatalog()})
	if err != nil {
		return nil, err
	}
	return &pb.StartCodexConnectionResponse{Connection: result.Connection}, nil
}

func (s *MeService) CancelCodexConnection(ctx context.Context, req *pb.CancelCodexConnectionRequest) (*pb.CancelCodexConnectionResponse, error) {
	organizationID, _ := authentication.GetOrganizationIdFromMetadata(ctx)
	result, err := factories.CancelFactoryCodexConnection(ctx, s.encryptor, organizationID, &factorypb.CancelFactoryCodexConnectionRequest{})
	if err != nil {
		return nil, err
	}
	return &pb.CancelCodexConnectionResponse{Connection: result.Connection}, nil
}

func (s *MeService) DisconnectCodexConnection(ctx context.Context, req *pb.DisconnectCodexConnectionRequest) (*pb.DisconnectCodexConnectionResponse, error) {
	organizationID, _ := authentication.GetOrganizationIdFromMetadata(ctx)
	result, err := factories.DisconnectFactoryCodexConnection(ctx, organizationID, &factorypb.DisconnectFactoryCodexConnectionRequest{})
	if err != nil {
		return nil, err
	}
	return &pb.DisconnectCodexConnectionResponse{Connection: result.Connection}, nil
}

func (s *MeService) DescribeClaudeConnection(ctx context.Context, req *pb.DescribeClaudeConnectionRequest) (*pb.DescribeClaudeConnectionResponse, error) {
	return me.DescribeClaudeConnection(ctx, s.encryptor)
}

func (s *MeService) StartClaudeConnection(ctx context.Context, req *pb.StartClaudeConnectionRequest) (*pb.StartClaudeConnectionResponse, error) {
	return me.StartClaudeConnection(ctx, s.encryptor, req.GetRefreshCatalog())
}

func (s *MeService) SubmitClaudeConnectionCode(ctx context.Context, req *pb.SubmitClaudeConnectionCodeRequest) (*pb.SubmitClaudeConnectionCodeResponse, error) {
	return me.SubmitClaudeConnectionCode(ctx, s.encryptor, req.GetCode())
}

func (s *MeService) CancelClaudeConnection(ctx context.Context, req *pb.CancelClaudeConnectionRequest) (*pb.CancelClaudeConnectionResponse, error) {
	return me.CancelClaudeConnection(ctx, s.encryptor)
}

func (s *MeService) DisconnectClaudeConnection(ctx context.Context, req *pb.DisconnectClaudeConnectionRequest) (*pb.DisconnectClaudeConnectionResponse, error) {
	return me.DisconnectClaudeConnection(ctx, s.encryptor)
}

package grpc

import (
	"context"

	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/enterprise"
	organizationactions "github.com/superplanehq/superplane/pkg/grpc/actions/admin/organizations"
	pb "github.com/superplanehq/superplane/pkg/protos/admin/organizations"
)

type AdminOrganizationsService struct {
	enterprise.AdminSponsorships
	authService authorization.Authorization
}

func NewAdminOrganizationsService(authService authorization.Authorization, sponsorships enterprise.AdminSponsorships) *AdminOrganizationsService {
	return &AdminOrganizationsService{authService: authService, AdminSponsorships: sponsorships}
}

func (s *AdminOrganizationsService) DeleteOrganization(ctx context.Context, req *pb.DeleteOrganizationRequest) (*pb.DeleteOrganizationResponse, error) {
	return organizationactions.DeleteOrganization(ctx, s.authService, req)
}

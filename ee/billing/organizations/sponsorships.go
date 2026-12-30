package organizations

import (
	"context"
	"errors"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/grpc/organizationref"
	"github.com/superplanehq/superplane/pkg/models"
	admin "github.com/superplanehq/superplane/pkg/protos/admin/organizations"
	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"gorm.io/gorm"
)

func sponsorshipAccount(ctx context.Context) (uuid.UUID, error) {
	if !billingmodels.BillingEnabled() {
		return uuid.Nil, grpcerrors.FailedPrecondition(nil, "Billing is disabled.")
	}
	id, _ := authentication.GetAccountIDFromMetadata(ctx)
	accountID, err := uuid.Parse(id)
	if err != nil || accountID == uuid.Nil {
		return uuid.Nil, grpcerrors.Unauthenticated(err, "Sign in to manage sponsorships.")
	}
	return accountID, nil
}

func sponsorshipAdmin(ctx context.Context) (uuid.UUID, error) {
	id, err := sponsorshipAccount(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	account, err := models.FindActiveAccount(database.DB(ctx), id)
	if err != nil || !account.IsInstallationAdmin() {
		return uuid.Nil, grpcerrors.PermissionDenied(err, "Installation admin access is required.")
	}
	return id, nil
}

func (*Service) ListSponsorships(ctx context.Context, _ *admin.ListSponsorshipsRequest) (*admin.ListSponsorshipsResponse, error) {
	if _, err := sponsorshipAdmin(ctx); err != nil {
		return nil, err
	}
	rows, err := billingmodels.ListSponsorships(database.DB(ctx))
	if err != nil {
		return nil, sponsorshipError(err)
	}
	response := &admin.ListSponsorshipsResponse{}
	for i := range rows {
		response.Sponsorships = append(response.Sponsorships, serializeSponsorship(&rows[i]))
	}
	return response, nil
}

func (*Service) CreateSponsorship(ctx context.Context, req *admin.CreateSponsorshipRequest) (*admin.CreateSponsorshipResponse, error) {
	actor, err := sponsorshipAdmin(ctx)
	if err != nil {
		return nil, err
	}
	planID, err := uuid.Parse(req.GetPlanId())
	if err != nil {
		return nil, grpcerrors.InvalidArgument(err, "Select a valid billing plan.")
	}
	if utf8.RuneCountInString(req.GetProject()) > 200 {
		return nil, grpcerrors.InvalidArgument(nil, "Use 200 characters or fewer for the project name.")
	}
	if req.Months != nil && req.GetMonths() == 0 {
		return nil, grpcerrors.InvalidArgument(nil, "Enter a duration of at least one month.")
	}
	s, token, err := billingmodels.CreateSponsorship(database.DB(ctx), req.GetProject(), planID, int(req.GetMonths()), actor)
	if err != nil {
		return nil, sponsorshipError(err)
	}
	return &admin.CreateSponsorshipResponse{Sponsorship: serializeSponsorship(s), Token: token}, nil
}

func (*Service) RevokeSponsorship(ctx context.Context, req *admin.RevokeSponsorshipRequest) (*admin.SponsorshipResponse, error) {
	return changeSponsorship(ctx, req.GetId(), billingmodels.RevokeSponsorship)
}

func (*Service) EndSponsorship(ctx context.Context, req *admin.EndSponsorshipRequest) (*admin.SponsorshipResponse, error) {
	return changeSponsorship(ctx, req.GetId(), billingmodels.EndSponsorship)
}

func (*Service) ExtendSponsorship(ctx context.Context, req *admin.ExtendSponsorshipRequest) (*admin.SponsorshipResponse, error) {
	return changeSponsorship(ctx, req.GetId(), func(db *gorm.DB, id uuid.UUID) (*billingmodels.Sponsorship, error) {
		return billingmodels.ExtendSponsorship(db, id, int(req.GetMonths()))
	})
}

func changeSponsorship(ctx context.Context, ref string, change func(*gorm.DB, uuid.UUID) (*billingmodels.Sponsorship, error)) (*admin.SponsorshipResponse, error) {
	if _, err := sponsorshipAdmin(ctx); err != nil {
		return nil, err
	}
	id, err := uuid.Parse(ref)
	if err != nil {
		return nil, grpcerrors.InvalidArgument(err, "Invalid sponsorship ID.")
	}
	s, err := change(database.DB(ctx), id)
	if err != nil {
		return nil, sponsorshipError(err)
	}
	return &admin.SponsorshipResponse{Sponsorship: serializeSponsorship(s)}, nil
}

func serializeSponsorship(s *billingmodels.Sponsorship) *admin.Sponsorship {
	item := &admin.Sponsorship{
		Id: s.ID.String(), Project: s.Project, PlanId: s.PlanID.String(), PlanName: s.Plan.Name,
		CreditAmountCents: s.Plan.CreditAmountCents, Months: int32(s.Months), Status: s.Status(time.Now()),
		CreatedAt: protoTimestamp(&s.CreatedAt), RedeemedAt: protoTimestamp(s.RedeemedAt), EndsAt: protoTimestamp(s.EndsAt),
		RedeemedByEmail: s.RedeemedByEmail, OrganizationName: s.OrganizationName,
	}
	if s.OrganizationID != nil {
		item.OrganizationId = s.OrganizationID.String()
	}
	return item
}

func (*Service) PreviewSponsorship(ctx context.Context, auth authorization.UserAccessQuery, req *pb.PreviewSponsorshipRequest) (*pb.PreviewSponsorshipResponse, error) {
	accountID, err := sponsorshipAccount(ctx)
	if err != nil {
		return nil, err
	}
	db := database.DB(ctx)
	s, err := billingmodels.PreviewSponsorship(db, req.GetToken())
	if err != nil {
		return nil, sponsorshipError(err)
	}
	orgs, err := sponsorshipOrganizations(ctx, auth, accountID)
	if err != nil {
		return nil, grpcerrors.Internal(err, "Could not load eligible organizations.")
	}
	return &pb.PreviewSponsorshipResponse{
		PlanName: s.Plan.Name, CreditAmountCents: s.Plan.CreditAmountCents, Months: int32(s.Months), Organizations: orgs,
	}, nil
}

func sponsorshipOrganizations(ctx context.Context, auth authorization.UserAccessQuery, accountID uuid.UUID) ([]*pb.SponsorshipOrganization, error) {
	db := database.DB(ctx)
	users, err := models.ListActiveHumanUsersForAccount(db, accountID)
	if err != nil {
		return nil, err
	}
	var ids []uuid.UUID
	for _, user := range users {
		allowed, err := isSponsorshipAdmin(ctx, auth, user)
		if err != nil {
			return nil, err
		}
		if allowed {
			ids = append(ids, user.OrganizationID)
		}
	}
	eligible, err := billingmodels.EligibleSponsorshipOrganizations(db, ids)
	if err != nil || len(eligible) == 0 {
		return nil, err
	}
	refs := make([]string, len(eligible))
	for i, id := range eligible {
		refs[i] = id.String()
	}
	orgs, err := models.ListOrganizationsByIDs(refs)
	if err != nil {
		return nil, err
	}
	result := make([]*pb.SponsorshipOrganization, 0, len(orgs))
	for _, org := range orgs {
		result = append(result, &pb.SponsorshipOrganization{Id: org.ID.String(), Name: org.Name, Slug: org.Slug})
	}
	return result, nil
}

func isSponsorshipAdmin(ctx context.Context, auth authorization.UserAccessQuery, user models.User) (bool, error) {
	roles, err := auth.GetUserRolesForOrg(ctx, user.ID.String(), user.OrganizationID.String())
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(roles, func(role *authorization.RoleDefinition) bool { return role.Name == models.RoleOrgAdmin }), nil
}

func (*Service) RedeemSponsorship(ctx context.Context, auth authorization.UserAccessQuery, authorizedOrg string, req *pb.RedeemSponsorshipRequest) (*pb.RedeemSponsorshipResponse, error) {
	accountID, err := sponsorshipAccount(ctx)
	if err != nil {
		return nil, err
	}
	orgID, err := organizationref.Resolve(ctx, req.GetId())
	if err != nil {
		return nil, err
	}
	if orgID.String() != authorizedOrg || authentication.IsSupportSessionFromMetadata(ctx) {
		return nil, grpcerrors.PermissionDenied(nil, "Sign in as an admin of the selected organization.")
	}
	db := database.DB(ctx)
	user, err := models.FindActiveHumanUserByAccountAndOrganization(db, orgID, accountID)
	if err != nil {
		return nil, grpcerrors.PermissionDenied(err, "Organization admin access is required.")
	}
	allowed, err := isSponsorshipAdmin(ctx, auth, *user)
	if err != nil {
		return nil, grpcerrors.Internal(err, "Could not verify organization access.")
	}
	if !allowed {
		return nil, grpcerrors.PermissionDenied(nil, "Organization admin access is required.")
	}
	if _, err := billingmodels.RedeemSponsorship(db, req.GetToken(), orgID, accountID); err != nil {
		return nil, sponsorshipError(err)
	}
	return &pb.RedeemSponsorshipResponse{}, nil
}

func sponsorshipError(err error) error {
	switch {
	case errors.Is(err, billingmodels.ErrInvalidSponsorship):
		return grpcerrors.InvalidArgument(err, "Select an eligible plan and enter a duration from 1 to 120 months.")
	case errors.Is(err, billingmodels.ErrSponsorshipOrganizationIneligible):
		return grpcerrors.FailedPrecondition(err, "This organization is not eligible. Choose another organization.")
	case errors.Is(err, billingmodels.ErrSponsorshipUnavailable):
		return grpcerrors.FailedPrecondition(err, "This sponsorship is no longer available.")
	case errors.Is(err, gorm.ErrRecordNotFound):
		return grpcerrors.NotFound(err, "Sponsorship not found.")
	default:
		return grpcerrors.Internal(err, "Could not process the sponsorship.")
	}
}

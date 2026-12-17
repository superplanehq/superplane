package public

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/grpc/actions/me"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"gorm.io/gorm"
)

const onboardingLifetime = 30 * time.Minute

type browserSetup struct {
	InstallURL string `json:"install_url,omitempty"`
	cliauth.Onboarding
	RepositoryAccessRequired bool                      `json:"repository_access_required"`
	BillingRequired          bool                      `json:"billing_required"`
	ModelSources             *pb.WorkspaceModelSources `json:"model_sources,omitempty"`
}

type setupDecision struct {
	ContinueInTerminal bool   `json:"continue_in_terminal"`
	Install            bool   `json:"install"`
	Repository         string `json:"repository"`
	RepositoryHost     string `json:"repository_host"`
	Cancel             bool   `json:"cancel"`
}

func (s *Server) handleCLIWorkspaceSetup(w http.ResponseWriter, r *http.Request) {
	session, err := middleware.AuthenticateCLISession(r)
	if middleware.IsCLISessionRejection(err) {
		writeCLIError(w, cliError(http.StatusUnauthorized, "sign_in_required"))
		return
	}
	if err != nil {
		writeCLIError(w, err)
		return
	}
	db := database.DB(r.Context())
	if r.Method == http.MethodPost {
		var input cliauth.Onboarding
		if !readCLIJSON(w, r, &input) {
			return
		}
		grant, err := s.startWorkspaceOnboarding(r.Context(), db, session, input)
		if err != nil {
			writeCLIError(w, err)
			return
		}
		writeCLIJSON(w, http.StatusOK, grant)
		return
	}
	if mux.Vars(r)["id"] == "" {
		organizations, err := models.ListCLIOrganizations(db, session.Account.ID)
		if err != nil {
			writeCLIError(w, err)
			return
		}
		list := make([]cliauth.Organization, 0, len(organizations))
		for _, org := range organizations {
			list = append(list, cliauth.Organization{ID: org.ID.String(), Name: org.Name, Slug: org.Slug})
		}
		writeCLIJSON(w, http.StatusOK, list)
		return
	}
	id, _ := uuid.Parse(mux.Vars(r)["id"])
	req, err := models.FindCLIWorkspaceOnboarding(db, id, session.Account.ID)
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && req.SessionID != session.Session.ID) {
		writeCLIError(w, cliError(http.StatusNotFound, "request_unavailable"))
		return
	}
	if err != nil {
		writeCLIError(w, err)
		return
	}
	if r.Method == http.MethodDelete {
		req.Status = "cancelled"
		if err := req.Save(db); err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			writeCLIError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeCLIJSON(w, http.StatusOK, onboardingStatus(req))
}

func onboardingStatus(req *models.CLIWorkspaceOnboarding) cliauth.Onboarding {
	result := cliauth.Onboarding{RequestID: req.ID, Status: req.Status}
	if !time.Now().Before(req.ExpiresAt) {
		result.Status = "expired"
		return result
	}
	if req.OrganizationID != nil {
		result.OrganizationID = req.OrganizationID.String()
	}
	result.Repository = req.Repository
	result.RepositoryHost = req.RepositoryHost
	return result
}

func (s *Server) startWorkspaceOnboarding(ctx context.Context, db *gorm.DB, session *middleware.CLIAccountSession, input cliauth.Onboarding) (cliauth.Onboarding, error) {
	req := &models.CLIWorkspaceOnboarding{
		ID: uuid.New(), AccountID: session.Account.ID, SessionID: session.Session.ID,
		Repository: input.Repository, RepositoryHost: input.RepositoryHost, Status: "pending", ExpiresAt: time.Now().Add(onboardingLifetime),
	}
	host, valid := workspaceconfig.WorkspaceRepositoryHost(req.RepositoryHost)
	if !valid {
		return cliauth.Onboarding{}, cliError(http.StatusBadRequest, "invalid_repository_host")
	}
	if req.RepositoryHost != "" {
		req.RepositoryHost = host
	}
	if req.Repository != "" && !workspaceconfig.ValidWorkspaceRepository(host, req.Repository) {
		return cliauth.Onboarding{}, cliError(http.StatusBadRequest, "invalid_repository")
	}
	if input.OrganizationID != "" {
		member, err := middleware.ResolveCLIMembership(ctx, db, session.Account, session.Session, input.OrganizationID, s.sso)
		if err != nil {
			return cliauth.Onboarding{}, cliMembershipError(err)
		}
		req.OrganizationID = &member.Organization.ID
	}
	if err := db.Create(req).Error; err != nil {
		return cliauth.Onboarding{}, err
	}
	result := onboardingStatus(req)
	result.Interval = cliPollInterval
	result.ExpiresIn = int(onboardingLifetime.Seconds())
	return result, nil
}

func (s *Server) browserWorkspaceSetup(w http.ResponseWriter, r *http.Request) {
	account, ok := middleware.GetAccountFromContext(r.Context())
	if !ok || middleware.IsSupportSessionActive(r) {
		writeCLIError(w, cliError(http.StatusForbidden, "sign_in_required"))
		return
	}
	var decision setupDecision
	if r.Method == http.MethodPost && !readCLIJSON(w, r, &decision) {
		return
	}
	id, _ := uuid.Parse(mux.Vars(r)["id"])
	view, err := s.advanceWorkspaceSetup(r.Context(), account, id, r.Method, decision)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = cliError(http.StatusNotFound, "request_unavailable")
	}
	if err != nil {
		writeCLIError(w, err)
		return
	}
	writeCLIJSON(w, http.StatusOK, view)
}

// Keep the device session locked through each change so revocation and
// completion have an unambiguous order.
func browserSetupRequest(tx *gorm.DB, account *models.Account, id uuid.UUID) (*models.CLIWorkspaceOnboarding, *models.CLIDeviceSession, error) {
	req, err := models.LockCLIWorkspaceOnboarding(tx, id, account.ID)
	if err != nil {
		return nil, nil, err
	}
	session, err := models.LockCLIDeviceSession(tx, req.SessionID)
	if err != nil {
		return nil, nil, err
	}
	if !middleware.LiveCLISession(session, time.Now()) || session.AccountID == nil || *session.AccountID != account.ID || session.PasswordVersion != account.PasswordVersion() || account.IsBlocked() {
		return nil, nil, cliError(http.StatusUnauthorized, "sign_in_required")
	}
	if !time.Now().Before(req.ExpiresAt) {
		return nil, nil, cliError(http.StatusGone, "expired")
	}
	if req.Status == "cancelled" {
		return nil, nil, cliError(http.StatusConflict, "cancelled")
	}
	return req, session, nil
}

func (s *Server) advanceWorkspaceSetup(ctx context.Context, account *models.Account, id uuid.UUID, method string, input setupDecision) (browserSetup, error) {
	var view browserSetup
	db := database.DB(ctx)
	if method == http.MethodPost && !input.Cancel {
		req, err := models.FindCLIWorkspaceOnboarding(db, id, account.ID)
		if err != nil {
			return view, err
		}
		if req.OrganizationID == nil {
			if err := s.prepareCLIOrganization(ctx, account, id); err != nil {
				return view, err
			}
		}
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		req, session, err := browserSetupRequest(tx, account, id)
		if err != nil {
			return err
		}
		view.Onboarding = onboardingStatus(req)
		if method == http.MethodGet || req.Status == "ready" {
			return nil
		}
		if input.Cancel {
			req.Status = "cancelled"
		} else if err := s.checkBrowserSetup(ctx, tx, account, session, req, input, &view); err != nil {
			return err
		}
		view.Onboarding = onboardingStatus(req)
		return req.Save(tx)
	})
	return view, err
}

func (s *Server) checkBrowserSetup(ctx context.Context, tx *gorm.DB, account *models.Account, session *models.CLIDeviceSession, req *models.CLIWorkspaceOnboarding, input setupDecision, view *browserSetup) error {
	member, err := middleware.ResolveCLIMembership(ctx, tx, account, session, req.OrganizationID.String(), s.sso)
	if err != nil {
		return cliMembershipError(err)
	}
	repository := input.Repository
	if repository == "" {
		repository = req.Repository
	}
	if req.Repository != "" && !strings.EqualFold(req.Repository, repository) {
		return cliError(http.StatusBadRequest, "invalid_repository")
	}
	host, _ := workspaceconfig.WorkspaceRepositoryHost(req.RepositoryHost)
	if input.RepositoryHost != "" {
		selectedHost, valid := workspaceconfig.WorkspaceRepositoryHost(input.RepositoryHost)
		if !valid || (req.Repository != "" && selectedHost != host) {
			return cliError(http.StatusBadRequest, "invalid_repository_host")
		}
		host, req.RepositoryHost = selectedHost, selectedHost
	}
	if repository != "" && !workspaceconfig.ValidWorkspaceRepository(host, repository) {
		return cliError(http.StatusBadRequest, "invalid_repository")
	}
	// The first visit can choose a provider before checking a provider's access.
	if req.RepositoryHost == "" && repository == "" && !input.ContinueInTerminal && !input.Install {
		view.RepositoryAccessRequired = true
		return nil
	}
	ctx = metadata.NewIncomingContext(ctx, metadata.Pairs("x-user-id", member.User.ID.String(), "x-organization-id", member.Organization.ID.String()))
	deps := factories.IntakeDependencies{AuthService: s.authService, Registry: s.registry, Encryptor: s.encryptor}
	check, err := factories.CheckWorkspaceSetup(ctx, tx, deps, req.OrganizationID.String(), repository, host)
	if err != nil {
		switch grpcerrors.Code(err) {
		case codes.PermissionDenied:
			return cliError(http.StatusForbidden, "permission_denied")
		case codes.FailedPrecondition:
			if member.Organization.IsSuspended() {
				return cliError(http.StatusForbidden, "organization_suspended")
			}
			return cliError(http.StatusConflict, "setup_unavailable")
		}
		return err
	}
	view.RepositoryAccessRequired = check.RepositoryAccessRequired
	// Repository access can return a list to the terminal. Billing and agent
	// setup start only after the user has selected a repository.
	view.BillingRequired = check.Repository != "" && check.BillingRequired
	view.ModelSources = check.ModelSources
	if input.Install && host == workspaceconfig.GitHubRepositoryHost && check.Repository == "" {
		install, err := me.StartGitHubInstallation(ctx, req.ID)
		if err != nil {
			return cliError(http.StatusConflict, "installation_unavailable")
		}
		view.InstallURL = install.Url
	}
	if check.Repository == "" {
		// A repository-free request hands the verified list back to the terminal.
		if input.ContinueInTerminal && !input.Install && repository == "" && !check.RepositoryAccessRequired {
			req.Status = "ready"
		}
		return nil
	}
	req.Repository = check.Repository
	owner, _, _ := strings.Cut(check.Repository, "/")
	if err := member.Organization.NameFromCLIRepository(tx, account.ID, owner); err != nil {
		return err
	}
	if !check.BillingRequired && !check.ModelSources.BrowserSetupRequired {
		req.Status = "ready"
	}
	return nil
}

// Publish the owner roles before the permission check reads them. A retry
// after this commit finds the organization through the active membership.
func (s *Server) prepareCLIOrganization(ctx context.Context, account *models.Account, id uuid.UUID) error {
	tx, err := acquireOrganizationCreationLock(ctx, account.ID)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	req, _, err := browserSetupRequest(tx, account, id)
	if err != nil || req.OrganizationID != nil {
		return err
	}
	orgs, err := models.ListCLIOrganizations(tx, account.ID)
	if err != nil {
		return err
	}
	var created *models.Organization
	switch {
	case len(orgs) == 0:
		limits, err := s.describeOrganizationCreationStatus(tx, account.ID.String())
		if err != nil {
			return err
		}
		if !limits.Allowed {
			return cliError(http.StatusTooManyRequests, "organization_limit")
		}
		name := initialOrganizationName(account, "")
		if name == "" {
			return cliError(http.StatusBadRequest, "account_name_required")
		}
		created, err = s.createInitialOrganization(tx, account, name)
		if err != nil {
			return err
		}
		if err := tx.Model(created).Update("cli_name_pending", true).Error; err != nil {
			return err
		}
		req.OrganizationID = &created.ID
	case len(orgs) == 1 && orgs[0].CLINamePending && orgs[0].CreatedByAccountID != nil && *orgs[0].CreatedByAccountID == account.ID:
		req.OrganizationID = &orgs[0].ID
	default:
		return cliError(http.StatusConflict, "select_organization")
	}
	if err := req.Save(tx); err != nil {
		return err
	}
	if err := tx.Commit().Error; err != nil {
		return err
	}
	if created != nil {
		recordOrganizationCreated(created, account, "cli_onboarding")
	}
	return nil
}

package public

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/enterprise"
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

// cliOnboardingPolls throttles status polling per session and request.
var cliOnboardingPolls = &cliPollLimiter{entries: map[string]*cliPollEntry{}}

func (s *Server) handleCLIWorkspaceSetup(w http.ResponseWriter, r *http.Request) {
	rawID := mux.Vars(r)["id"]
	var id uuid.UUID
	if rawID != "" {
		var err error
		id, err = uuid.Parse(rawID)
		if err != nil {
			writeCLIError(w, cliError(http.StatusNotFound, "request_unavailable"))
			return
		}
	}
	// Reject excess status polls before any database access. Cancellation and
	// other methods are not throttled.
	pollKey := ""
	if r.Method == http.MethodGet && rawID != "" {
		if hash, err := middleware.BearerCLISessionHash(r); err == nil {
			pollKey = hash + ":" + id.String()
			if cliOnboardingPolls.throttle(pollKey, time.Now()) {
				writeCLIError(w, cliError(http.StatusTooManyRequests, cliauth.SlowDown))
				return
			}
		}
	}
	session, err := middleware.AuthenticateCLISession(r)
	if err == nil && !middleware.AdmitBearerAccount(w, r, session.Account.ID) {
		return
	}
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
	if rawID == "" {
		organizations, err := models.ListCLIOrganizations(db, session.Account.ID)
		if err != nil {
			writeCLIError(w, err)
			return
		}
		list := make([]cliauth.Organization, 0, len(organizations))
		for _, org := range organizations {
			list = append(list, cliauth.Organization{
				ID: org.ID.String(), Name: org.Name, Slug: org.Slug,
				PendingWorkspaceSetup: org.IsPendingCLIWorkspaceOnboarding(session.Account.ID),
			})
		}
		writeCLIJSON(w, http.StatusOK, list)
		return
	}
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
	if pollKey != "" {
		cliOnboardingPolls.pending(pollKey, time.Now())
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
	browser, err := authentication.AccountSessionFromRequest(r, s.jwt)
	if err != nil || browser.AccountID != account.ID.String() {
		writeCLIError(w, cliError(http.StatusUnauthorized, "sign_in_required"))
		return
	}
	var decision setupDecision
	if r.Method == http.MethodPost && !readCLIJSON(w, r, &decision) {
		return
	}
	id, _ := uuid.Parse(mux.Vars(r)["id"])
	session := enterprise.SSOAccessSession{AccountID: account.ID, SSO: browser.SSO}
	view, err := s.advanceWorkspaceSetup(r.Context(), account, session, id, r.Method, decision)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = cliError(http.StatusNotFound, "request_unavailable")
	}
	if err != nil {
		writeCLIError(w, err)
		return
	}
	writeCLIJSON(w, http.StatusOK, view)
}

type browserSetupState struct {
	account *models.Account
	request *models.CLIWorkspaceOnboarding
}

// Keep the account and device session locked through each change so revocation and
// completion have an unambiguous order.
func lockBrowserSetup(tx *gorm.DB, account *models.Account, id uuid.UUID) (*browserSetupState, error) {
	current, err := lockCurrentCLIAccount(tx, account)
	if err != nil {
		return nil, err
	}
	req, err := models.FindCLIWorkspaceOnboarding(tx, id, current.ID)
	if err != nil {
		return nil, err
	}
	session, err := models.LockCLIDeviceSession(tx, req.SessionID)
	if err != nil {
		return nil, err
	}
	// Session cleanup locks the parent before the cascading delete of the request.
	req, err = models.LockCLIWorkspaceOnboarding(tx, id, current.ID)
	if err != nil {
		return nil, err
	}
	if req.SessionID != session.ID {
		return nil, gorm.ErrRecordNotFound
	}
	if !middleware.LiveCLISession(session, time.Now()) || session.AccountID == nil || *session.AccountID != current.ID || session.PasswordVersion != current.PasswordVersion() {
		return nil, cliError(http.StatusUnauthorized, "sign_in_required")
	}
	if !time.Now().Before(req.ExpiresAt) {
		return nil, cliError(http.StatusGone, "expired")
	}
	if req.Status == "cancelled" {
		return nil, cliError(http.StatusConflict, "cancelled")
	}
	return &browserSetupState{account: current, request: req}, nil
}

// providerCheckTimeout bounds repository provider calls, which run outside
// database locks so cancellation and session revocation are never blocked.
const providerCheckTimeout = 20 * time.Second

// setupPlan is the provider check made before the locked update. The update
// uses it only if the request still matches what was checked.
type setupPlan struct {
	organizationID string
	repository     string
	host           string
	revision       string
	check          *pb.CheckWorkspaceSetupResponse
	err            error
	checked        bool
}

func (s *Server) advanceWorkspaceSetup(ctx context.Context, account *models.Account, session enterprise.SSOAccessSession, id uuid.UUID, method string, input setupDecision) (browserSetup, error) {
	var view browserSetup
	db := database.DB(ctx)
	var plan *setupPlan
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
		plan, err = s.planBrowserSetup(ctx, db, account, session, id, input)
		if err != nil {
			return view, err
		}
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		state, err := lockBrowserSetup(tx, account, id)
		if err != nil {
			return err
		}
		req := state.request
		view.Onboarding = onboardingStatus(req)
		if method == http.MethodGet || req.Status == "ready" {
			return nil
		}
		if input.Cancel {
			req.Status = "cancelled"
		} else if err := s.checkBrowserSetup(ctx, tx, session, state, input, plan, &view); err != nil {
			return err
		}
		view.Onboarding = onboardingStatus(req)
		return req.Save(tx)
	})
	return view, err
}

type setupSelection struct {
	repository string
	host       string
	// selectedHost is set when the input chose a provider.
	selectedHost string
}

func resolveSetupSelection(req *models.CLIWorkspaceOnboarding, input setupDecision) (setupSelection, error) {
	repository := input.Repository
	if repository == "" {
		repository = req.Repository
	}
	if req.Repository != "" && !strings.EqualFold(req.Repository, repository) {
		return setupSelection{}, cliError(http.StatusBadRequest, "invalid_repository")
	}
	host, _ := workspaceconfig.WorkspaceRepositoryHost(req.RepositoryHost)
	selected := ""
	if input.RepositoryHost != "" {
		selectedHost, valid := workspaceconfig.WorkspaceRepositoryHost(input.RepositoryHost)
		if !valid || (req.Repository != "" && selectedHost != host) {
			return setupSelection{}, cliError(http.StatusBadRequest, "invalid_repository_host")
		}
		host, selected = selectedHost, selectedHost
	}
	if repository != "" && !workspaceconfig.ValidWorkspaceRepository(host, repository) {
		return setupSelection{}, cliError(http.StatusBadRequest, "invalid_repository")
	}
	return setupSelection{repository: repository, host: host, selectedHost: selected}, nil
}

func (sel setupSelection) chooseProviderFirst(req *models.CLIWorkspaceOnboarding, input setupDecision) bool {
	repoHost := req.RepositoryHost
	if sel.selectedHost != "" {
		repoHost = sel.selectedHost
	}
	// The first visit can choose a provider before checking a provider's access.
	return repoHost == "" && sel.repository == "" && !input.ContinueInTerminal && !input.Install
}

func setupCheckContext(ctx context.Context, member *middleware.CLIMembership) context.Context {
	return metadata.NewIncomingContext(ctx, metadata.Pairs("x-user-id", member.User.ID.String(), "x-organization-id", member.Organization.ID.String()))
}

// planBrowserSetup reads the request in a short transaction, then calls the
// repository provider with no locks held.
func (s *Server) planBrowserSetup(ctx context.Context, db *gorm.DB, account *models.Account, session enterprise.SSOAccessSession, id uuid.UUID, input setupDecision) (*setupPlan, error) {
	plan := &setupPlan{}
	var member *middleware.CLIMembership
	var sel setupSelection
	err := db.Transaction(func(tx *gorm.DB) error {
		state, err := lockBrowserSetup(tx, account, id)
		if err != nil || state.request.Status == "ready" {
			return err
		}
		req := state.request
		m, err := middleware.ResolveAccountMembership(ctx, tx, session, req.OrganizationID.String(), s.sso)
		if err != nil {
			return cliMembershipError(err)
		}
		sel, err = resolveSetupSelection(req, input)
		if err != nil || sel.chooseProviderFirst(req, input) {
			return err
		}
		member = m
		plan.organizationID, plan.repository, plan.host = req.OrganizationID.String(), sel.repository, sel.host
		plan.revision, err = req.ReserveDecision(tx)
		return err
	})
	if err != nil || member == nil {
		return plan, err
	}
	checkCtx, cancel := context.WithTimeout(setupCheckContext(ctx, member), providerCheckTimeout)
	defer cancel()
	deps := factories.IntakeDependencies{AuthService: s.authService, Registry: s.registry, Encryptor: s.encryptor}
	plan.check, plan.err = factories.CheckWorkspaceSetup(checkCtx, db, deps, plan.organizationID, sel.repository, sel.host)
	plan.checked = true
	return plan, nil
}

func (s *Server) checkBrowserSetup(ctx context.Context, tx *gorm.DB, session enterprise.SSOAccessSession, state *browserSetupState, input setupDecision, plan *setupPlan, view *browserSetup) error {
	req := state.request
	member, err := middleware.ResolveAccountMembership(ctx, tx, session, req.OrganizationID.String(), s.sso)
	if err != nil {
		return cliMembershipError(err)
	}
	if plan != nil && plan.checked {
		revision, err := req.DecisionRevision(tx)
		if err != nil {
			return err
		}
		if revision != plan.revision {
			return cliError(http.StatusConflict, "request_changed")
		}
	}
	sel, err := resolveSetupSelection(req, input)
	if err != nil {
		return err
	}
	repository, host := sel.repository, sel.host
	if sel.selectedHost != "" {
		req.RepositoryHost = sel.selectedHost
	}
	if sel.chooseProviderFirst(req, input) {
		view.RepositoryAccessRequired = true
		return nil
	}
	// The provider answer is valid only for the selection it checked.
	if plan == nil || !plan.checked || plan.organizationID != req.OrganizationID.String() || plan.repository != repository || plan.host != host {
		return cliError(http.StatusConflict, "request_changed")
	}
	ctx = setupCheckContext(ctx, member)
	deps := factories.IntakeDependencies{AuthService: s.authService, Registry: s.registry, Encryptor: s.encryptor}
	err = plan.err
	if err == nil {
		err = factories.RecheckWorkspaceSetupPermissions(ctx, tx, deps, req.OrganizationID.String(), host)
	}
	check := plan.check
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
	if !check.BillingRequired && !check.GetModelSources().GetBrowserSetupRequired() {
		req.Status = "ready"
	}
	return nil
}

// Publish the owner roles before the permission check reads them. A retry
// after this commit finds the organization through the active membership.
func (s *Server) prepareCLIOrganization(ctx context.Context, account *models.Account, id uuid.UUID) error {
	tx, err := acquireOrganizationCreationLock(ctx, account.ID)
	if errors.Is(err, models.ErrAccountBlocked) {
		return cliError(http.StatusUnauthorized, "sign_in_required")
	}
	if err != nil {
		return err
	}
	defer tx.Rollback()
	state, err := lockBrowserSetup(tx, account, id)
	if err != nil || state.request.OrganizationID != nil {
		return err
	}
	req, current := state.request, state.account
	orgs, err := models.ListCLIOrganizations(tx, current.ID)
	if err != nil {
		return err
	}
	var created *models.Organization
	switch {
	case len(orgs) == 0:
		limits, err := s.describeOrganizationCreationStatus(tx, current.ID.String())
		if err != nil {
			return err
		}
		if !limits.Allowed {
			return cliError(http.StatusTooManyRequests, "organization_limit")
		}
		name := initialOrganizationName(current, "")
		if name == "" {
			return cliError(http.StatusBadRequest, "account_name_required")
		}
		created, err = s.createInitialOrganization(tx, current, name)
		if err != nil {
			return err
		}
		if err := created.SetCLIWorkspaceOnboarding(tx, id); err != nil {
			return err
		}
		req.OrganizationID = &created.ID
	case len(orgs) == 1:
		org := &orgs[0]
		if !org.IsPendingCLIWorkspaceOnboarding(current.ID) {
			// Existing web and CLI drafts can still resume through the original path.
			draft, err := models.FindInitialWorkspaceDraft(tx, org, &current.ID)
			if err != nil {
				return err
			}
			if draft == nil {
				return cliError(http.StatusConflict, "select_organization")
			}
		}
		req.OrganizationID = &org.ID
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
		recordOrganizationCreated(created, current, "cli_onboarding")
	}
	return nil
}

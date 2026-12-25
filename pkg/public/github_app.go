package public

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	gh "github.com/google/go-github/v84/github"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/superplanehq/superplane/pkg/database"
	appcatalog "github.com/superplanehq/superplane/pkg/githubapp"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"gorm.io/gorm"
)

const (
	githubInstallApprovedPath         = "/github/approved"
	githubInstallRequestRefreshWindow = 2 * time.Minute
	githubInstallApprovalWindow       = 10 * time.Minute
	githubInstallApprovalWait         = 3 * time.Second
	githubInstallApprovalPoll         = 250 * time.Millisecond
)

var requestGitHubAppInstallRequestRefresh = func(ctx context.Context, until time.Time) error {
	return models.RequestVCSProviderInstallRequestRefresh(database.DB(ctx), models.ProviderGitHub, until)
}

func waitForGitHubInstallApproval(ctx context.Context, installationID int64) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, githubInstallApprovalWait)
	defer cancel()
	ticker := time.NewTicker(githubInstallApprovalPoll)
	defer ticker.Stop()
	for {
		installation, err := models.FindVCSProviderInstallation(database.DB(ctx), models.ProviderGitHub, installationID)
		if err == nil {
			return installation.RequestApprovedUntil != nil && time.Now().Before(*installation.RequestApprovedUntil), nil
		}
		if ctx.Err() != nil {
			return false, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return false, fmt.Errorf("find GitHub App installation %d: %w", installationID, err)
		}
		select {
		case <-ctx.Done():
			return false, nil
		case <-ticker.C:
		}
	}
}

// HandleGitHubAppSetup handles GitHub's setup redirect. State can select a
// destination but does not prove which installation GitHub changed.
func (s *Server) HandleGitHubAppSetup(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	action := query.Get("setup_action")
	if action == "request" {
		s.handleGitHubAppInstallRequest(w, r)
		return
	}
	installationID, err := strconv.ParseInt(strings.TrimSpace(query.Get("installation_id")), 10, 64)
	if err != nil || installationID <= 0 {
		http.Error(w, "missing installation id", http.StatusBadRequest)
		return
	}
	switch action {
	case "install", "update":
		state := strings.TrimSpace(query.Get("state"))
		redirectPath := s.githubAppSetupRedirect(r, state)
		if action == "install" && state == "" {
			// The browser can return before the webhook stores the installation.
			requested, requestErr := waitForGitHubInstallApproval(r.Context(), installationID)
			if requestErr != nil {
				log.WithError(requestErr).WithField("installation_id", installationID).Warn(
					"failed to identify GitHub App installation request",
				)
			} else if requested {
				redirectPath = githubInstallApprovedPath
			}
		}
		http.Redirect(w, r, redirectPath, http.StatusFound) // #nosec G710 -- redirectPath is an internal workspace setup route built by the server.
	default:
		http.Error(w, "invalid setup action", http.StatusBadRequest)
	}
}

// githubAppSetupRedirect opens the workspace in the signed state. Older state
// and signed-in sessions without state require an unambiguous unfinished workspace.
func (s *Server) githubAppSetupRedirect(r *http.Request, state string) string {
	if state != "" {
		target := githubAppSetupTarget(r.Context(), state)
		if path := cliInstallReturn(target); path != "" {
			return path
		}
		path, err := incompleteOrganizationSetupPath(r.Context(), target)
		if err != nil {
			log.WithError(err).WithField("organization_id", target.OrganizationID).Warn(
				"failed to resolve GitHub App setup return",
			)
			return "/"
		}
		if path == "/" || target.AttemptID == uuid.Nil {
			return path
		}
		// Resume the browser's pending attempt without identifying an installation.
		return path + "&githubInstallReturned=" + target.AttemptID.String()
	}

	account, ok := middleware.AccountFromRequest(r, s.jwt)
	if !ok {
		return "/"
	}
	path, err := singleIncompleteSessionSetupPath(r.Context(), account)
	if err != nil {
		log.WithError(err).WithField("account_id", account.ID).Warn(
			"failed to resolve GitHub App setup return",
		)
		return "/"
	}
	return path
}

func incompleteOrganizationSetupPath(ctx context.Context, target common.HostedAppInstallTarget) (string, error) {
	if target.OrganizationID == uuid.Nil {
		return "/", nil
	}
	db := database.DB(ctx)
	factory, err := incompleteSetupFactory(db, target)
	if err != nil {
		return "", err
	}
	if factory == nil {
		return "/", nil
	}
	organization, err := models.FindOrganizationByIDInTransaction(db, target.OrganizationID.String())
	if err != nil {
		return "", err
	}
	return workspaceSetupRepoPath(organization.Slug, factory.RouteSegment()), nil
}

func incompleteSetupFactory(db *gorm.DB, target common.HostedAppInstallTarget) (*models.Factory, error) {
	if target.FactoryID == uuid.Nil {
		factories, err := models.ListFactories(db, target.OrganizationID)
		if err != nil {
			return nil, err
		}
		return onlyIncompleteFactory(factories), nil
	}
	factory, err := models.FindFactory(db, target.OrganizationID, target.FactoryID)
	if errors.Is(err, models.ErrFactoryNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if factory.IsOnboardingComplete() || factory.IsAwaitingFirstApply() {
		return nil, nil
	}
	return factory, nil
}

func singleIncompleteSessionSetupPath(ctx context.Context, account *models.Account) (string, error) {
	if account == nil {
		return "/", nil
	}
	organizations, err := models.FindOrganizationsForAccount(account.Email)
	if err != nil {
		return "", err
	}
	db := database.DB(ctx)
	var path string
	for _, organization := range organizations {
		factories, err := models.ListFactories(db, organization.ID)
		if err != nil {
			return "", err
		}
		for _, factory := range factories {
			if factory.IsOnboardingComplete() || factory.IsAwaitingFirstApply() {
				continue
			}
			if path != "" {
				return "/", nil
			}
			path = workspaceSetupRepoPath(organization.Slug, factory.RouteSegment())
		}
	}
	if path == "" {
		return "/", nil
	}
	return path, nil
}

func onlyIncompleteFactory(factories []models.Factory) *models.Factory {
	var incomplete *models.Factory
	for index := range factories {
		if factories[index].IsOnboardingComplete() || factories[index].IsAwaitingFirstApply() {
			continue
		}
		if incomplete != nil {
			return nil
		}
		incomplete = &factories[index]
	}
	return incomplete
}

func workspaceSetupRepoPath(slug, segment string) string {
	slug = strings.TrimSpace(slug)
	segment = strings.TrimSpace(segment)
	if slug == "" || segment == "" || strings.ContainsAny(slug, "/?#") || strings.ContainsAny(segment, "/?#") {
		return "/"
	}
	target := url.URL{Path: "/" + slug + "/workspaces/" + segment + "/setup"}
	query := url.Values{}
	query.Set("step", "repo")
	target.RawQuery = query.Encode()
	return target.String()
}

// Anyone can open this redirect, so it must not call GitHub. It only asks the
// catalog worker to read the request list often for a short time.
func (s *Server) handleGitHubAppInstallRequest(w http.ResponseWriter, r *http.Request) {
	until := time.Now().Add(githubInstallRequestRefreshWindow)
	if err := requestGitHubAppInstallRequestRefresh(r.Context(), until); err != nil {
		http.Error(w, "failed to queue GitHub App request refresh", http.StatusInternalServerError)
		return
	}
	path := cliInstallReturn(githubAppSetupTarget(r.Context(), r.URL.Query().Get("state")))
	if path == "" {
		path = "/"
	}
	http.Redirect(w, r, path, http.StatusFound) // #nosec G710 -- fixed route with a signed UUID.
}

func cliInstallReturn(target common.HostedAppInstallTarget) string {
	if target.OnboardingID == uuid.Nil {
		return ""
	}
	return cliauth.OnboardingPage + target.OnboardingID.String()
}

func githubAppSetupTarget(ctx context.Context, state string) common.HostedAppInstallTarget {
	if strings.TrimSpace(state) == "" {
		return common.HostedAppInstallTarget{}
	}
	cfg, err := appcatalog.ResolveProcess(ctx)
	if err != nil || !cfg.Enabled() {
		return common.HostedAppInstallTarget{}
	}
	target, err := common.VerifyHostedAppInstallState(cfg.WebhookSecret, state)
	if err != nil {
		return common.HostedAppInstallTarget{}
	}
	return target
}

// HandleGitHubAppWebhook validates the public App signature and updates the
// global catalog. Configuration sync uses dedicated repository hooks.
// Repository node events use their own provisioned hooks.
func (s *Server) HandleGitHubAppWebhook(w http.ResponseWriter, r *http.Request) {
	s.handleGitHubAppWebhook(w, r, common.MaxAppWebhookBodyBytes)
}

func (s *Server) handleGitHubAppWebhook(w http.ResponseWriter, r *http.Request, maxBodyBytes int64) {
	app, ok := common.ResolveHostedApp(r.Context())
	if !ok {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	payload, err := common.ValidateAppWebhookPayload(w, r, app.WebhookSecret, maxBodyBytes)
	if err != nil {
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			http.Error(w, "webhook body is too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid webhook payload", http.StatusBadRequest)
		return
	}

	event, err := gh.ParseWebHook(gh.WebHookType(r), payload)
	if err != nil {
		http.Error(w, "invalid webhook payload", http.StatusBadRequest)
		return
	}

	installationID, ok := githubInstallationID(payload)
	if !ok {
		w.WriteHeader(http.StatusOK)
		return
	}

	if err := applyGitHubCatalogWebhook(database.DB(r.Context()), event, installationID); err != nil {
		log.WithError(err).Error("failed to update the GitHub App catalog")
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusOK)
}

func applyGitHubCatalogWebhook(tx *gorm.DB, event any, installationID int64) error {
	if !githubCatalogWebhookWrites(event) {
		return nil
	}
	err := tx.Transaction(func(tx *gorm.DB) error {
		return applyGitHubCatalogWebhookInTransaction(tx, event, installationID)
	})
	// A rename or deletion can arrive after a new repository claims the name.
	// Reconcile by GitHub ID after rollback. Never move access by name.
	var conflict *pgconn.PgError
	if errors.As(err, &conflict) && conflict.Code == "23505" && conflict.ConstraintName == "vcs_provider_repositories_full_name_idx" {
		return models.EnqueueVCSProviderReconciliation(tx, models.ProviderGitHub, time.Now())
	}
	return err
}

// githubCatalogWebhookWrites reports whether this event can change the catalog.
// Ignored event types return before a database transaction starts.
func githubCatalogWebhookWrites(event any) bool {
	switch event := event.(type) {
	case *gh.InstallationEvent, *gh.InstallationRepositoriesEvent, *gh.MemberEvent,
		*gh.TeamAddEvent, *gh.MembershipEvent:
		return true
	case *gh.TeamEvent:
		return event.GetRepo().GetID() > 0 || event.GetAction() == "deleted"
	case *gh.OrganizationEvent:
		action := event.GetAction()
		return action == "member_added" || action == "member_removed"
	case *gh.RepositoryEvent:
		action := event.GetAction()
		return action == "edited" || action == "renamed"
	case *gh.CreateEvent:
		return event.GetRefType() == "branch"
	default:
		return false
	}
}

func applyGitHubCatalogWebhookInTransaction(tx *gorm.DB, event any, installationID int64) error {
	switch event := event.(type) {
	case *gh.InstallationEvent:
		if event.GetAction() == "deleted" {
			return models.DeleteVCSProviderInstallation(tx, models.ProviderGitHub, installationID)
		}
		if event.GetInstallation() == nil {
			return nil
		}
		installation := githubInstallationModel(event.GetInstallation())
		if err := models.UpsertVCSProviderInstallation(tx, &installation); err != nil {
			return err
		}
		if event.GetAction() != "created" {
			return models.DeleteVCSProviderInstallRequestsForAccount(
				tx,
				models.ProviderGitHub,
				installation.AccountID,
				installation.AccountLogin,
			)
		}
		if err := installation.RecordRequestApproval(tx, time.Now().Add(githubInstallApprovalWindow)); err != nil {
			return err
		}
		repositories := githubRepositoryModels(installationID, event.Repositories)
		if err := models.ReplaceVCSProviderRepositories(tx, models.ProviderGitHub, installationID, repositories); err != nil {
			return err
		}
		if err := enqueueWebhookInstallationReconciliation(tx, installationID); err != nil {
			return err
		}
		return enqueueWebhookRepositories(tx, repositories)

	case *gh.InstallationRepositoriesEvent:
		if event.GetInstallation() != nil {
			installation := githubInstallationModel(event.GetInstallation())
			installation.RepositorySelection = event.GetRepositorySelection()
			if err := models.UpsertVCSProviderInstallation(tx, &installation); err != nil {
				return err
			}
			if err := models.DeleteVCSProviderInstallRequestsForAccount(tx, models.ProviderGitHub, installation.AccountID, installation.AccountLogin); err != nil {
				return err
			}
		}
		added := githubRepositoryModels(installationID, event.RepositoriesAdded)
		if err := models.UpsertVCSProviderRepositories(tx, models.ProviderGitHub, installationID, added); err != nil {
			return err
		}
		removedIDs := make([]int64, 0, len(event.RepositoriesRemoved))
		for _, repository := range event.RepositoriesRemoved {
			if repository != nil && repository.GetID() > 0 {
				removedIDs = append(removedIDs, repository.GetID())
			}
		}
		if err := models.DeleteVCSProviderRepositories(tx, models.ProviderGitHub, installationID, removedIDs); err != nil {
			return err
		}
		// The added and removed lists can be empty or truncated, including
		// when access changes to every repository. Replace the catalog from
		// the installation API.
		if err := enqueueWebhookInstallationReconciliation(tx, installationID); err != nil {
			return err
		}
		return enqueueWebhookRepositories(tx, added)

	case *gh.MemberEvent:
		if event.GetRepo().GetID() <= 0 {
			return nil
		}
		if _, err := models.FindVCSProviderRepository(tx, models.ProviderGitHub, event.GetRepo().GetID()); errors.Is(err, gorm.ErrRecordNotFound) {
			return models.EnqueueVCSProviderReconciliation(tx, models.ProviderGitHub, time.Now())
		} else if err != nil {
			return err
		}
		return models.DelayVCSProviderRepositorySync(
			tx,
			models.ProviderGitHub,
			event.GetRepo().GetID(),
			time.Now().Add(githubRepositoryAccessChangeDelay),
			models.VCSProviderRepositorySyncPriorityInteractive,
		)

	case *gh.TeamAddEvent:
		return delayGitHubRepositoryAccessSync(tx, event.GetRepo())

	case *gh.TeamEvent:
		if event.GetRepo().GetID() > 0 {
			return delayGitHubRepositoryAccessSync(tx, event.GetRepo())
		}
		if event.GetAction() == "deleted" {
			return delayGitHubInstallationAccessSync(tx, installationID)
		}
		return nil

	case *gh.MembershipEvent:
		return delayGitHubInstallationAccessSync(tx, installationID)

	case *gh.OrganizationEvent:
		switch event.GetAction() {
		case "member_added", "member_removed":
			return delayGitHubInstallationAccessSync(tx, installationID)
		}
		return nil

	case *gh.RepositoryEvent:
		action := event.GetAction()
		if action != "edited" && action != "renamed" {
			return nil
		}
		repo := event.GetRepo()
		if repo == nil {
			return nil
		}
		return refreshGitHubCatalogDefaultBranch(tx, installationID, repo.GetID(), repo.GetFullName(), repo.Private, repo.GetDefaultBranch())

	case *gh.CreateEvent:
		if event.GetRefType() != "branch" {
			return nil
		}
		repo := event.GetRepo()
		if repo == nil {
			return nil
		}
		defaultBranch := strings.TrimSpace(repo.GetDefaultBranch())
		if defaultBranch == "" {
			defaultBranch = strings.TrimSpace(event.GetMasterBranch())
		}
		return refreshGitHubCatalogDefaultBranch(tx, installationID, repo.GetID(), repo.GetFullName(), repo.Private, defaultBranch)
	}

	return nil
}

// GitHub can take a few seconds to publish access changes through the
// collaborators API, so access syncs wait before they run.
const (
	githubRepositoryAccessChangeDelay   = 10 * time.Second
	githubInstallationAccessChangeDelay = 30 * time.Second
)

func delayGitHubRepositoryAccessSync(tx *gorm.DB, repository *gh.Repository) error {
	if repository.GetID() <= 0 {
		return nil
	}
	if _, err := models.FindVCSProviderRepository(tx, models.ProviderGitHub, repository.GetID()); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	return models.DelayVCSProviderRepositorySync(
		tx,
		models.ProviderGitHub,
		repository.GetID(),
		time.Now().Add(githubRepositoryAccessChangeDelay),
		models.VCSProviderRepositorySyncPriorityInteractive,
	)
}

// Team and organization membership changes do not say which repositories
// they affect, so every repository of the installation is refreshed. These
// syncs use background priority, so a large organization does not delay
// onboarding refreshes.
func delayGitHubInstallationAccessSync(tx *gorm.DB, installationID int64) error {
	return models.DelayVCSProviderInstallationRepositorySyncs(
		tx,
		models.ProviderGitHub,
		installationID,
		time.Now().Add(githubInstallationAccessChangeDelay),
		models.VCSProviderRepositorySyncPriorityBackground,
	)
}

// refreshGitHubCatalogDefaultBranch stores the branch GitHub reports after
// an edit, a rename, or a new branch. A missing catalog row is reconciled
// later instead of inserting a partial repository.
func refreshGitHubCatalogDefaultBranch(
	tx *gorm.DB,
	installationID, repositoryID int64,
	fullName string,
	private *bool,
	defaultBranch string,
) error {
	if repositoryID <= 0 {
		return nil
	}
	existing, err := models.FindVCSProviderRepository(tx, models.ProviderGitHub, repositoryID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return models.EnqueueVCSProviderReconciliation(tx, models.ProviderGitHub, time.Now())
	}
	if err != nil {
		return err
	}
	fullName = strings.TrimSpace(fullName)
	if fullName == "" {
		fullName = existing.FullName
	}
	defaultBranch = strings.TrimSpace(defaultBranch)
	if defaultBranch == "" {
		defaultBranch = existing.DefaultBranch
	}
	isPrivate := existing.Private
	if private != nil {
		isPrivate = *private
	}
	if installationID <= 0 {
		installationID = existing.InstallationID
	}
	return models.UpsertVCSProviderRepositories(tx, models.ProviderGitHub, installationID, []models.VCSProviderRepository{{
		RepositoryID:   repositoryID,
		InstallationID: installationID,
		FullName:       fullName,
		Private:        isPrivate,
		DefaultBranch:  defaultBranch,
	}})
}

func enqueueWebhookInstallationReconciliation(tx *gorm.DB, installationID int64) error {
	return models.EnqueueVCSProviderInstallationReconciliation(tx, models.ProviderGitHub, installationID, uuid.Nil, time.Now())
}

func enqueueWebhookRepositories(tx *gorm.DB, repositories []models.VCSProviderRepository) error {
	runAt := time.Now()
	for _, repository := range repositories {
		if err := models.EnqueueVCSProviderRepositorySync(
			tx,
			models.ProviderGitHub,
			repository.RepositoryID,
			runAt,
			models.VCSProviderRepositorySyncPriorityInteractive,
		); err != nil {
			return err
		}
	}
	return nil
}

func githubInstallationID(payload []byte) (int64, bool) {
	var envelope struct {
		Installation struct {
			ID int64 `json:"id"`
		} `json:"installation"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil || envelope.Installation.ID <= 0 {
		return 0, false
	}
	return envelope.Installation.ID, true
}

func writeHostedGitHubAppAuthError(w http.ResponseWriter, status int) {
	switch status {
	case http.StatusUnauthorized:
		http.Error(w, "Unauthorized", status)
	case http.StatusForbidden:
		http.Error(w, "Forbidden", status)
	default:
		http.Error(w, http.StatusText(status), status)
	}
}

func githubInstallationModel(installation *gh.Installation) models.VCSProviderInstallation {
	var accountID *int64
	if installation.GetAccount().GetID() > 0 {
		value := installation.GetAccount().GetID()
		accountID = &value
	}
	var suspendedAt *time.Time
	if installation.SuspendedAt != nil {
		value := installation.SuspendedAt.Time
		suspendedAt = &value
	}
	return models.VCSProviderInstallation{
		Provider:            models.ProviderGitHub,
		InstallationID:      installation.GetID(),
		AccountID:           accountID,
		AccountLogin:        installation.GetAccount().GetLogin(),
		AccountType:         installation.GetTargetType(),
		HTMLURL:             installation.GetHTMLURL(),
		RepositorySelection: installation.GetRepositorySelection(),
		SuspendedAt:         suspendedAt,
	}
}

func githubRepositoryModels(installationID int64, repositories []*gh.Repository) []models.VCSProviderRepository {
	result := make([]models.VCSProviderRepository, 0, len(repositories))
	for _, repository := range repositories {
		if repository == nil || repository.GetID() <= 0 || repository.GetFullName() == "" {
			continue
		}
		result = append(result, models.VCSProviderRepository{
			RepositoryID:   repository.GetID(),
			InstallationID: installationID,
			FullName:       repository.GetFullName(),
			Private:        repository.GetPrivate(),
			DefaultBranch:  repository.GetDefaultBranch(),
		})
	}
	return result
}

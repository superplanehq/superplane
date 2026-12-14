package factories

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/githubapp"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/protobuf/encoding/protojson"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
)

func ListWorkspaceSetupRepositories(ctx context.Context, organizationID string) (*pb.ListWorkspaceSetupRepositoriesResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Could not list connected repositories.")
	}
	repositories, err := models.ListOrganizationTaskRepositoryNames(database.DB(ctx), orgID, models.ProviderGitHub)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Could not list connected repositories.")
	}
	return &pb.ListWorkspaceSetupRepositoriesResponse{Repositories: repositories}, nil
}

func PreviewWorkspaceSetup(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.WorkspaceSetupRequest) (*pb.WorkspaceSetupResult, error) {
	setup, plan, err := workspaceSetupPlan(ctx, deps, organizationID, req)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to preview workspace setup.")
	}
	if setup.FactoryID != nil && plan.Sync {
		err = workspaceSetupSyncState(database.DB(ctx), setup, plan)
	}
	return plan, err
}

func CreateWorkspaceSetup(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.WorkspaceSetupRequest) (*pb.WorkspaceSetupResult, error) {
	setup, plan, err := workspaceSetupPlan(ctx, deps, organizationID, req)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to load workspace setup.")
	}
	db := database.DB(ctx)
	var notifications []func()
	if setup.FactoryID == nil {
		remote, accessErr := workspaceSetupRemote(ctx, db, deps, setup, plan.Repository, false)
		if accessErr != nil {
			return nil, factoryErrorToStatus(accessErr, "Could not verify access to the destination.")
		}
		if remote.branch != plan.Branch {
			return nil, grpcerrors.FailedPrecondition(nil, "The repository default branch changed. Preview a new setup.")
		}
		err = db.Transaction(func(tx *gorm.DB) error {
			setup, plan, err = lockedSetupPlan(tx, setup)
			if err != nil || setup.FactoryID != nil {
				return err
			}
			template, err := resolveSetupTemplate(tx, plan.Template)
			if err != nil {
				return err
			}
			if template.SHA != plan.SourceSha {
				return grpcerrors.FailedPrecondition(nil, "The template revision changed. Preview a new setup.")
			}
			notifications, err = installWorkspaceSetup(ctx, tx, deps, setup, plan)
			if err != nil {
				return err
			}
			encoded, err := protojson.Marshal(plan)
			if err != nil {
				return err
			}
			return setup.Install(tx, uuid.MustParse(plan.FactoryId), encoded)
		})
		if err != nil {
			return nil, factoryErrorToStatus(err, "Failed to install workspace configuration.")
		}
		publishFactoryConfigurationNotifications(notifications)
	}
	if plan.Pr && !setup.PRFinished {
		repo, err := workspaceSetupRemote(ctx, db, deps, setup, plan.Repository, setupNeedsChanges(plan.Files))
		if err != nil {
			return nil, err
		}
		commitMessage, err := workspaceSetupCommitMessage(ctx, setup)
		if err != nil {
			return nil, factoryErrorToStatus(err, "Workspace is ready. Retry with the setup ID to recover the pull request.")
		}
		url, err := repo.pullRequest(ctx, plan, commitMessage)
		if err != nil {
			return nil, factoryErrorToStatus(err, "Workspace is ready. Retry with the setup ID to recover the pull request.")
		}
		err = db.Transaction(func(tx *gorm.DB) error {
			setup, plan, err = lockedSetupPlan(tx, setup)
			if err != nil || setup.PRFinished {
				return err
			}
			plan.PullRequestUrl = url
			encoded, err := protojson.Marshal(plan)
			if err != nil {
				return err
			}
			return setup.FinishPR(tx, encoded)
		})
		if err != nil {
			return nil, factoryErrorToStatus(err, "Workspace is ready. Retry with the setup ID to recover the pull request.")
		}
	}
	if plan.Sync {
		err = workspaceSetupSyncState(db, setup, plan)
	}
	return plan, err
}

func workspaceSetupSyncState(db *gorm.DB, setup *models.WorkspaceSetup, plan *pb.WorkspaceSetupResult) error {
	source, err := loadFactoryConfigurationSourceSummary(db, &models.Factory{ID: *setup.FactoryID, OrganizationID: setup.OrganizationID}, true)
	if err != nil {
		return err
	}
	plan.SyncState = source.GetStatus()
	if diagnostics := source.GetDiagnostics(); len(diagnostics) > 0 {
		plan.SyncError = diagnostics[0].GetMessage()
	} else if source.Generation == 1 && source.SuccessfulCommit == "" && (plan.SyncState == models.FactoryConfigurationSyncStatusPending || plan.SyncState == models.FactoryConfigurationSyncStatusSyncing) {
		for _, file := range plan.Files {
			if file.Path == plan.ManifestPath && !file.Exists {
				plan.SyncError = fmt.Sprintf("%s was missing from %s at %s. Sync will retry when the file lands.", file.Path, plan.Branch, plan.BaseSha)
				break
			}
		}
	}
	return nil
}

func workspaceSetupPlan(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.WorkspaceSetupRequest) (*models.WorkspaceSetup, *pb.WorkspaceSetupResult, error) {
	org, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, nil, err
	}
	db := database.DB(ctx)
	actor, err := requireFactoryConfigurationEditor(ctx, db, deps, &models.Factory{OrganizationID: org})
	if err != nil {
		return nil, nil, err
	}
	allowed, err := deps.AuthService.CheckOrganizationPermission(ctx, actor.String(), org.String(), "factories", "create")
	if err != nil {
		return nil, nil, err
	}
	if !allowed {
		return nil, nil, grpcerrors.PermissionDenied(nil, "Workspace creation permission is required.")
	}
	if err := requireFactoryConfigurationAccess(db, org); err != nil {
		return nil, nil, err
	}
	id, err := uuid.Parse(req.GetIdempotencyKey())
	if err != nil || id == uuid.Nil {
		return nil, nil, grpcerrors.InvalidArgument(err, "Use a UUID for the setup ID.")
	}
	setup, err := models.FindWorkspaceSetup(db, org, actor, id)
	if err == nil {
		plan, err := matchSetupPlan(setup, req)
		return setup, plan, err
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, err
	}
	if req.Template == "" && req.Repository == "" && req.Pr == nil && req.Sync == nil {
		return nil, nil, grpcerrors.NotFound(err, "Workspace setup not found.")
	}
	if req.Template == "" || req.Repository == "" || req.Pr == nil || req.Sync == nil {
		return nil, nil, grpcerrors.InvalidArgument(nil, "Provide the template, repository, pull request choice, and sync choice.")
	}
	template, err := resolveSetupTemplate(db, req.Template)
	if err != nil {
		return nil, nil, err
	}
	repository, err := findWorkspaceSetupRepository(ctx, db, org, 0, req.Repository)
	if err != nil {
		return nil, nil, configurationSourceRepositoryError(err)
	}
	setup = &models.WorkspaceSetup{ID: id, UserID: actor, OrganizationID: org, RepositoryID: repository.RepositoryID, InstallationID: repository.InstallationID}
	remote, err := workspaceSetupRemote(ctx, db, deps, setup, repository.FullName, false)
	if err != nil {
		return nil, nil, err
	}
	head, err := remote.head(ctx, remote.branch)
	if err != nil {
		return nil, nil, grpcerrors.FailedPrecondition(err, "Could not read the default branch. Check that the repository has a commit.")
	}
	plan := &pb.WorkspaceSetupResult{
		Id: id.String(), Template: template.Handle, SourceSha: template.SHA,
		Repository: repository.FullName, Branch: remote.branch, BaseSha: head.GetSHA(),
		Pr: req.GetPr(), Sync: req.GetSync(),
	}
	if req.GetSourceSha() != "" && req.SourceSha != plan.SourceSha || req.GetBaseSha() != "" && req.BaseSha != plan.BaseSha {
		return nil, nil, grpcerrors.FailedPrecondition(nil, "The template or destination changed. Preview a new setup.")
	}
	if !plan.Sync {
		plan.SyncState = models.FactoryConfigurationSyncStatusDisabled
	}
	baseName, err := setupTemplateName(template)
	if err != nil {
		return nil, nil, err
	}
	for {
		plan.WorkspaceName, err = models.NextWorkspaceSetupName(db, org, baseName)
		if err != nil {
			return nil, nil, err
		}
		contents, err := setupNamedFiles(template, baseName, plan.WorkspaceName)
		if err != nil {
			return nil, nil, err
		}
		err = reserveWorkspaceSetup(ctx, db, remote, head.GetTree().GetSHA(), setup, plan, template.ManifestPath, baseName, contents)
		if errors.Is(err, errSetupAlreadyReserved) {
			setup, err = models.FindWorkspaceSetup(db, org, actor, id)
			if err != nil {
				return nil, nil, err
			}
			plan, err = matchSetupPlan(setup, req)
		}
		if !errors.Is(err, errSetupNameChanged) {
			return setup, plan, err
		}
	}
}

var errSetupAlreadyReserved = errors.New("setup already reserved")
var errSetupNameChanged = errors.New("workspace name was reserved concurrently")

func setupTemplateName(template *models.WorkspaceTemplate) (string, error) {
	var metadata struct {
		Name string `yaml:"name"`
	}
	err := yaml.Unmarshal([]byte(template.Files[template.ManifestPath]), &metadata)
	return metadata.Name, err
}

func setupNamedFiles(template *models.WorkspaceTemplate, base, name string) (map[string]string, error) {
	if name == base {
		return template.Files, nil
	}
	var document yaml.Node
	if err := yaml.Unmarshal([]byte(template.Files[template.ManifestPath]), &document); err != nil {
		return nil, err
	}
	fields := document.Content[0].Content
	for i := 0; i < len(fields); i += 2 {
		if fields[i].Value != "name" {
			continue
		}
		fields[i+1].SetString(name)
		encoded, err := yaml.Marshal(&document)
		if err != nil {
			return nil, err
		}
		files := maps.Clone(template.Files)
		files[template.ManifestPath] = string(encoded)
		return files, nil
	}
	return nil, invalidArgument("The template must name its workspace.")
}

func reserveWorkspaceSetup(ctx context.Context, db *gorm.DB, remote *setupRepository, tree string, setup *models.WorkspaceSetup, plan *pb.WorkspaceSetupResult, manifestPath, baseName string, contents map[string]string) error {
	// Inspect both prefixes before taking the repository lock. A conflicting
	// directory or file in the checkout must never be replaced.
	type destination struct {
		prefix string
		paths  []string
		files  []*pb.WorkspaceSetupFile
	}
	var candidates []destination
	for _, prefix := range []string{".superplane", path.Join(".superplane", "setups", setup.ID.String())} {
		paths, files := setupDestinationFiles(prefix, contents)
		compatible, err := remote.inspect(ctx, tree, files)
		if err != nil {
			return err
		}
		if compatible {
			candidates = append(candidates, destination{prefix, paths, files})
		}
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := models.LockWorkspaceSetupAllocation(tx, setup.ID.String()); err != nil {
			return err
		}
		_, err := models.FindWorkspaceSetup(tx, setup.OrganizationID, setup.UserID, setup.ID)
		if err == nil {
			return errSetupAlreadyReserved
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := models.LockWorkspaceSetupAllocation(tx, fmt.Sprintf("github/%d", setup.RepositoryID)); err != nil {
			return err
		}
		if err := models.LockWorkspaceSetupAllocation(tx, setup.OrganizationID.String()+"/workspace-name"); err != nil {
			return err
		}
		name, err := models.NextWorkspaceSetupName(tx, setup.OrganizationID, baseName)
		if err != nil {
			return err
		}
		if plan.WorkspaceName != name {
			return errSetupNameChanged
		}
		for _, dest := range candidates {
			taken, err := models.WorkspaceSetupPathsTaken(tx, setup.RepositoryID, dest.paths)
			if err != nil {
				return err
			}
			if taken {
				continue
			}
			plan.ManifestPath = path.Join(dest.prefix, manifestPath)
			plan.Files = dest.files
			setup.Plan, err = protojson.Marshal(plan)
			if err != nil {
				return err
			}
			return setup.Reserve(tx, dest.paths)
		}
		return grpcerrors.FailedPrecondition(nil, "The destination paths are in use. Choose a new setup ID.")
	})
	return err
}

func findWorkspaceSetupRepository(ctx context.Context, db *gorm.DB, organizationID uuid.UUID, repositoryID int64, name string) (*models.GrantedVCSProviderRepository, error) {
	var grant *models.GrantedVCSProviderRepository
	var err error
	if repositoryID == 0 {
		grant, err = models.FindOrganizationTaskRepositoryByName(db, organizationID, models.ProviderGitHub, name)
	} else {
		grant, err = models.FindOrganizationTaskRepository(db, organizationID, models.ProviderGitHub, repositoryID)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return grant, err
	}

	// A person can connect a repository for the first time with their GitHub
	// collaborator access. An organization key can use an existing grant.
	org := organizationID.String()
	if githubapp.AccountConnectionRequired(ctx) {
		actor, err := models.FindActiveUserByIDInTransaction(db, org, versionOwnerID(ctx).String())
		if err != nil {
			return nil, err
		}
		if actor.IsAPIKey() {
			return nil, grpcerrors.PermissionDenied(nil, "Connect the repository to this SuperPlane organization before workspace setup.")
		}
	}
	var repository *models.AccessibleVCSProviderRepository
	if repositoryID == 0 {
		repository, err = findGitHubCatalogRepositoryByName(ctx, db, org, name)
	} else {
		repository, err = findGitHubCatalogRepository(ctx, db, org, repositoryID)
	}
	if err != nil {
		return nil, err
	}
	return &models.GrantedVCSProviderRepository{AccessibleVCSProviderRepository: *repository}, nil
}

func workspaceSetupRemote(ctx context.Context, tx *gorm.DB, deps IntakeDependencies, setup *models.WorkspaceSetup, name string, write bool) (*setupRepository, error) {
	repository, err := findWorkspaceSetupRepository(ctx, tx, setup.OrganizationID, setup.RepositoryID, name)
	if err != nil {
		return nil, configurationSourceRepositoryError(err)
	}
	if repository.InstallationID != setup.InstallationID || !strings.EqualFold(repository.FullName, name) {
		return nil, grpcerrors.FailedPrecondition(nil, "The repository installation changed. Check the GitHub connection.")
	}
	app, err := githubapp.Resolve(ctx, tx, deps.Encryptor)
	if err != nil {
		return nil, err
	}
	if !app.Enabled() {
		return nil, grpcerrors.FailedPrecondition(nil, "Connect the GitHub App before workspace setup.")
	}
	return openSetupRepository(ctx, app, &repository.AccessibleVCSProviderRepository, write)
}

func resolveSetupTemplate(tx *gorm.DB, handle string) (*models.WorkspaceTemplate, error) {
	template, err := models.ResolveWorkspaceTemplate(tx, handle)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, grpcerrors.NotFound(err, "This workspace template is no longer registered.")
	}
	return template, err
}

func matchSetupPlan(setup *models.WorkspaceSetup, req *pb.WorkspaceSetupRequest) (*pb.WorkspaceSetupResult, error) {
	plan := new(pb.WorkspaceSetupResult)
	if err := protojson.Unmarshal(setup.Plan, plan); err != nil {
		return nil, err
	}
	if (req.GetTemplate() != "" && req.Template != plan.Template) ||
		(req.GetRepository() != "" && !strings.EqualFold(req.Repository, plan.Repository)) ||
		(req.Pr != nil && req.GetPr() != plan.Pr) ||
		(req.Sync != nil && req.GetSync() != plan.Sync) ||
		(req.GetSourceSha() != "" && req.SourceSha != plan.SourceSha) ||
		(req.GetBaseSha() != "" && req.BaseSha != plan.BaseSha) {
		return nil, grpcerrors.Conflict(nil, "The setup ID belongs to another request. Use its original options or choose a new ID.")
	}
	return plan, nil
}

func lockedSetupPlan(tx *gorm.DB, setup *models.WorkspaceSetup) (*models.WorkspaceSetup, *pb.WorkspaceSetupResult, error) {
	current, err := models.LockWorkspaceSetup(tx, setup.OrganizationID, setup.UserID, setup.ID)
	if err != nil {
		return nil, nil, err
	}
	plan, err := matchSetupPlan(current, &pb.WorkspaceSetupRequest{})
	return current, plan, err
}

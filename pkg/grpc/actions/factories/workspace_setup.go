package factories

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/superplanehq/superplane/pkg/blob"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type workspaceSetupPlan struct {
	*pb.WorkspaceSetupResult
	repository *workspaceSetupRepository
	source     workspaceModelSource
}

func PreviewWorkspaceSetup(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.WorkspaceSetupRequest) (*pb.WorkspaceSetupResult, error) {
	plan, err := planWorkspaceSetup(ctx, deps, organizationID, req)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Could not preview the workspace setup.")
	}
	if _, err := plan.source.initialCatalog(ctx, database.DB(ctx), deps); err != nil {
		return nil, factoryErrorToStatus(err, "Could not preview the workspace setup.")
	}
	return plan.WorkspaceSetupResult, nil
}

func CreateWorkspaceSetup(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.WorkspaceSetupRequest) (*pb.WorkspaceSetupResult, error) {
	plan, err := createWorkspaceSetup(ctx, deps, organizationID, req)
	return plan, factoryErrorToStatus(err, "Could not create the workspace.")
}

func createWorkspaceSetup(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.WorkspaceSetupRequest) (*pb.WorkspaceSetupResult, error) {
	db := database.DB(ctx)
	plan, err := planWorkspaceSetup(ctx, deps, organizationID, req)
	if err != nil {
		return nil, err
	}
	// Older CLI clients do not send the previewed repository ID.
	if expected := req.GetEnterpriseRepositoryId(); expected != "" && expected != plan.EnterpriseRepositoryId {
		return nil, grpcerrors.FailedPrecondition(nil, "The GitHub Enterprise repository changed. Review the workspace setup again.")
	}
	catalog, err := plan.source.initialCatalog(ctx, db, deps)
	if err != nil {
		return nil, err
	}
	if err := plan.repository.checkEnterpriseAccess(ctx, db, deps); err != nil {
		return nil, err
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := models.LockWorkspaceSetupAllocation(tx, organizationID+"/factory-key"); err != nil {
			return err
		}
		// Keep membership, access policy and the selected connection stable
		// through the write. Each read needs its own GORM statement.
		locked := tx.Clauses(clause.Locking{Strength: "SHARE"}).Session(&gorm.Session{})
		caller, err := loadWorkspaceSetupCaller(ctx, locked, organizationID)
		if err != nil {
			return err
		}
		if err := caller.requireCreate(ctx, tx, deps); err != nil {
			return err
		}
		template, err := models.ResolveWorkspaceTemplate(tx, plan.Template)
		if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && template.SHA != plan.SourceSha) {
			return grpcerrors.FailedPrecondition(err, "The template revision changed. Review the workspace setup again.")
		}
		if err != nil {
			return err
		}
		drafts := tx.Clauses(clause.Locking{Strength: "UPDATE"})
		draft, err := models.FindInitialWorkspaceDraft(drafts, caller.organization, caller.user.AccountID)
		if err != nil {
			return err
		}
		name, err := workspaceSetupName(tx, caller.organization, template, draft)
		if err != nil {
			return err
		}
		if name != plan.WorkspaceName || (req.GetWorkspaceName() != "" && req.GetWorkspaceName() != plan.WorkspaceName) {
			return grpcerrors.FailedPrecondition(nil, "The workspace name changed. Review the workspace setup again.")
		}
		if err := checkWorkspaceSetupBilling(tx, caller.organization); err != nil {
			return err
		}
		// An absent policy cannot be locked. Insert the initial list first,
		// then validate whichever policy won the insert, including an empty
		// list saved by an administrator. A failed check rolls back our insert.
		if plan.source.needsCatalog {
			if err := models.CreateOrganizationBYOKModelAllowlistIfAbsent(tx, caller.organization.ID, plan.ModelSource, catalog); err != nil {
				return err
			}
		}
		sources, err := caller.modelSources(ctx, locked, deps)
		if err != nil {
			return err
		}
		source, err := sources.selectSource(plan.ModelSource)
		if err != nil {
			return err
		}
		if source.key != nil && (source.needsCatalog || source.key.ID != plan.source.key.ID) {
			return grpcerrors.FailedPrecondition(nil, "The provider connection changed. Review the workspace setup again.")
		}
		factory, err := configureWorkspaceSetupFactory(ctx, tx, deps, caller, plan, draft)
		if err != nil {
			return err
		}
		owner, _, _ := strings.Cut(plan.Repository, "/")
		if caller.user.AccountID != nil && caller.organization.IsPendingCLIWorkspaceOnboarding(*caller.user.AccountID) {
			if err := caller.organization.FinishCLIWorkspaceOnboarding(tx, factory, owner); err != nil {
				return err
			}
		} else if draft != nil {
			if err := caller.organization.NameFromInitialWorkspace(tx, draft, owner); err != nil {
				return err
			}
		}
		plan.OrganizationName = caller.organization.Name
		plan.FactoryId = factory.ID.String()
		plan.WorkspaceKey = factory.Key
		plan.WorkspaceUrl = setupWorkspaceURL(caller.organization, factory)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return plan.WorkspaceSetupResult, nil
}

func planWorkspaceSetup(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.WorkspaceSetupRequest) (*workspaceSetupPlan, error) {
	db := database.DB(ctx)
	caller, err := loadWorkspaceSetupCaller(ctx, db, organizationID)
	if err != nil {
		return nil, err
	}
	if err := caller.requireCreate(ctx, db, deps); err != nil {
		return nil, err
	}
	host, valid := workspaceconfig.WorkspaceRepositoryHost(req.GetRepositoryHost())
	if !valid || req.GetTemplate() == "" || !workspaceconfig.ValidWorkspaceRepository(host, req.GetRepository()) {
		return nil, grpcerrors.InvalidArgument(nil, "Provide the template and a repository in owner/name format from a supported Git provider.")
	}
	template, err := models.ResolveWorkspaceTemplate(db, req.GetTemplate())
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, grpcerrors.NotFound(err, "This workspace template is no longer registered.")
	}
	if err != nil {
		return nil, err
	}
	if req.GetSourceSha() != "" && req.GetSourceSha() != template.SHA {
		return nil, grpcerrors.FailedPrecondition(nil, "The template revision changed. Review the workspace setup again.")
	}
	repository, err := caller.resolveRepository(ctx, db, deps, host, req.GetRepository())
	if err != nil {
		return nil, workspaceSetupRepositoryError(err)
	}
	branch, err := repository.defaultBranch(ctx, db, deps)
	if err != nil {
		return nil, err
	}
	draft, err := models.FindInitialWorkspaceDraft(db, caller.organization, caller.user.AccountID)
	if err != nil {
		return nil, err
	}
	name, err := workspaceSetupName(db, caller.organization, template, draft)
	if err != nil {
		return nil, err
	}
	files, err := setupLocalBundle(template, name)
	if err != nil {
		return nil, err
	}
	if err := checkWorkspaceSetupBilling(db, caller.organization); err != nil {
		return nil, err
	}
	sources, err := caller.modelSources(ctx, db, deps)
	if err != nil {
		return nil, err
	}
	source, err := sources.selectSource(req.GetModelSource())
	if err != nil {
		return nil, err
	}
	result := &pb.WorkspaceSetupResult{
		ModelSource: source.id,
		Template:    template.Handle, SourceSha: template.SHA,
		Repository: repository.name, Branch: branch, ManifestPath: workspaceSetupManifestPath,
		Files: files, WorkspaceName: name, OrganizationName: caller.organization.Name,
	}
	if repository.enterprise != nil {
		if repository.enterpriseRepositoryID <= 0 {
			return nil, grpcerrors.FailedPrecondition(nil, "The GitHub Enterprise connection did not return a repository ID.")
		}
		result.EnterpriseRepositoryId = strconv.FormatInt(repository.enterpriseRepositoryID, 10)
	}
	return &workspaceSetupPlan{WorkspaceSetupResult: result, repository: repository, source: source}, nil
}

func workspaceSetupName(tx *gorm.DB, organization *models.Organization, template *models.WorkspaceTemplate, draft *models.Factory) (string, error) {
	base, err := setupTemplateName(template)
	if err != nil || draft != nil {
		return base, err
	}
	return models.NextWorkspaceSetupName(tx, organization.ID, base)
}

func setupWorkspaceURL(organization *models.Organization, factory *models.Factory) string {
	return fmt.Sprintf("%s/%s/workspaces/%s", blob.PublicBaseURL(), organization.Slug, factory.RouteSegment())
}

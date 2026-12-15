package factories

import (
	"context"
	"errors"
	"fmt"

	"github.com/superplanehq/superplane/pkg/blob"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
	"gorm.io/gorm"
)

func PreviewWorkspaceSetup(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.WorkspaceSetupRequest) (*pb.WorkspaceSetupResult, error) {
	caller, err := loadWorkspaceSetupCaller(ctx, database.DB(ctx), organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Could not load the workspace setup.")
	}
	ctx = caller.withActor(ctx)
	plan, _, err := planWorkspaceSetup(ctx, deps, caller, req)
	return plan, factoryErrorToStatus(err, "Could not preview the workspace setup.")
}

func CreateWorkspaceSetup(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.WorkspaceSetupRequest) (*pb.WorkspaceSetupResult, error) {
	plan, err := createWorkspaceSetup(ctx, deps, organizationID, req)
	return plan, factoryErrorToStatus(err, "Could not create the workspace.")
}

func createWorkspaceSetup(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.WorkspaceSetupRequest) (*pb.WorkspaceSetupResult, error) {
	db := database.DB(ctx)
	caller, err := loadWorkspaceSetupCaller(ctx, db, organizationID)
	if err != nil {
		return nil, err
	}
	ctx = caller.withActor(ctx)
	plan, repository, err := planWorkspaceSetup(ctx, deps, caller, req)
	if err != nil {
		return nil, err
	}
	if caller.organization == nil {
		if err := caller.createFirstOrganization(ctx, deps, repository); err != nil {
			return nil, err
		}
		ctx = caller.withActor(ctx)
	}
	if err := caller.requireCreate(ctx, db, deps); err != nil {
		return nil, err
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := models.LockWorkspaceSetupAllocation(tx, caller.organization.ID.String()+"/factory-key"); err != nil {
			return err
		}
		template, err := models.ResolveWorkspaceTemplate(tx, plan.Template)
		if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && template.SHA != plan.SourceSha) {
			return grpcerrors.FailedPrecondition(err, "The template revision changed. Review the workspace setup again.")
		}
		if err != nil {
			return err
		}
		base, err := setupTemplateName(template)
		if err != nil {
			return err
		}
		name, err := models.NextWorkspaceSetupName(tx, caller.organization.ID, base)
		if err != nil {
			return err
		}
		if name != plan.WorkspaceName || (req.GetWorkspaceName() != "" && req.GetWorkspaceName() != plan.WorkspaceName) {
			return grpcerrors.FailedPrecondition(nil, "The workspace name changed. Review the workspace setup again.")
		}
		if err := checkWorkspaceSetupBilling(tx, caller.organization); err != nil {
			return err
		}
		factory, err := createWorkspaceSetupFactory(ctx, tx, deps, caller.organization.ID, repository, plan)
		if err != nil {
			return err
		}
		plan.FactoryId = factory.ID.String()
		plan.WorkspaceKey = factory.Key
		plan.WorkspaceUrl = setupWorkspaceURL(caller.organization, factory)
		plan.OrganizationId = caller.organization.ID.String()
		plan.OrganizationName = caller.organization.Name
		return nil
	})
	if err != nil {
		return nil, err
	}
	return plan, nil
}

func planWorkspaceSetup(ctx context.Context, deps IntakeDependencies, caller *workspaceSetupCaller, req *pb.WorkspaceSetupRequest) (*pb.WorkspaceSetupResult, *models.GrantedVCSProviderRepository, error) {
	db := database.DB(ctx)
	if caller.organization != nil {
		if err := caller.requireCreate(ctx, db, deps); err != nil {
			return nil, nil, err
		}
	}
	if req.GetTemplate() == "" || !workspaceconfig.ValidCatalogRepository(req.GetRepository()) {
		return nil, nil, grpcerrors.InvalidArgument(nil, "Provide the template and a GitHub repository in owner/name format.")
	}
	template, err := models.ResolveWorkspaceTemplate(db, req.GetTemplate())
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, grpcerrors.NotFound(err, "This workspace template is no longer registered.")
	}
	if err != nil {
		return nil, nil, err
	}
	if req.GetSourceSha() != "" && req.GetSourceSha() != template.SHA {
		return nil, nil, grpcerrors.FailedPrecondition(nil, "The template revision changed. Review the workspace setup again.")
	}
	repository, err := caller.findRepository(ctx, db, req.GetRepository())
	if err != nil {
		return nil, nil, configurationSourceRepositoryError(err)
	}
	branch, err := workspaceSetupDefaultBranch(ctx, db, deps, &repository.AccessibleVCSProviderRepository)
	if err != nil {
		return nil, nil, err
	}
	name, err := setupTemplateName(template)
	if err != nil {
		return nil, nil, err
	}
	if caller.organization != nil {
		name, err = models.NextWorkspaceSetupName(db, caller.organization.ID, name)
		if err != nil {
			return nil, nil, err
		}
	}
	files, err := setupLocalBundle(template, name)
	if err != nil {
		return nil, nil, err
	}
	plan := &pb.WorkspaceSetupResult{
		Template: template.Handle, SourceSha: template.SHA,
		Repository: repository.FullName, Branch: branch, ManifestPath: workspaceSetupManifestPath,
		Files: files, WorkspaceName: name, OrganizationName: repository.AccountLogin,
	}
	if caller.organization != nil {
		plan.OrganizationId = caller.organization.ID.String()
		plan.OrganizationName = caller.organization.Name
	}
	return plan, repository, nil
}

func setupWorkspaceURL(organization *models.Organization, factory *models.Factory) string {
	return fmt.Sprintf("%s/%s/workspaces/%s", blob.PublicBaseURL(), organization.Slug, factory.RouteSegment())
}

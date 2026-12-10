package grpc

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	gh "github.com/google/go-github/v84/github"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/models"
	admin "github.com/superplanehq/superplane/pkg/protos/admin/workspace_templates"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	"gorm.io/gorm"
)

type AdminWorkspaceTemplatesService struct {
	client *gh.Client
}

func newAdminWorkspaceTemplatesService() *AdminWorkspaceTemplatesService {
	// Registration verifies public access without installation credentials.
	return &AdminWorkspaceTemplatesService{client: gh.NewClient(http.DefaultClient)}
}

func (s *AdminWorkspaceTemplatesService) RegisterTemplateRepository(ctx context.Context, req *admin.RegisterTemplateRepositoryRequest) (*pb.ListWorkspaceTemplatesResponse, error) {
	repository := strings.ToLower(strings.TrimSpace(req.Repository))
	sha := strings.ToLower(strings.TrimSpace(req.Sha))
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	catalog, err := workspaceconfig.LoadGitHubCatalog(ctx, s.client, repository, sha)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	templates := make([]models.WorkspaceTemplate, 0, len(catalog))
	for _, entry := range catalog {
		template, err := factories.ReviewWorkspaceTemplate(repository, sha, entry)
		if err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		templates = append(templates, *template)
	}
	if err := models.ReplaceWorkspaceTemplateRepository(database.DB(ctx), repository, templates); err != nil {
		var pgError *pgconn.PgError
		if errors.As(err, &pgError) && pgError.Code == "23505" {
			return nil, status.Error(codes.AlreadyExists, "a template handle already belongs to another registered repository")
		}
		return nil, status.Error(codes.Internal, "could not register template repository")
	}
	return serializeWorkspaceTemplates(templates), nil
}

func (*AdminWorkspaceTemplatesService) WithdrawTemplateRepository(ctx context.Context, req *admin.WithdrawTemplateRepositoryRequest) (*emptypb.Empty, error) {
	repository := strings.ToLower(req.Owner + "/" + req.Repository)
	if !workspaceconfig.ValidCatalogRepository(repository) {
		return nil, status.Error(codes.InvalidArgument, "enter a GitHub owner and repository")
	}
	if err := models.ReplaceWorkspaceTemplateRepository(database.DB(ctx), repository, nil); err != nil {
		return nil, status.Error(codes.Internal, "could not withdraw template repository")
	}
	return &emptypb.Empty{}, nil
}

func (*AdminWorkspaceTemplatesService) ListTemplateRepositories(ctx context.Context, _ *emptypb.Empty) (*pb.ListWorkspaceTemplatesResponse, error) {
	return listWorkspaceTemplates(ctx)
}

func (*FactoryService) ListWorkspaceTemplates(ctx context.Context, _ *pb.ListWorkspaceTemplatesRequest) (*pb.ListWorkspaceTemplatesResponse, error) {
	return listWorkspaceTemplates(ctx)
}

func listWorkspaceTemplates(ctx context.Context) (*pb.ListWorkspaceTemplatesResponse, error) {
	templates, err := models.ListWorkspaceTemplates(database.DB(ctx))
	if err != nil {
		return nil, status.Error(codes.Internal, "could not list workspace templates")
	}
	return serializeWorkspaceTemplates(templates), nil
}

func (*FactoryService) ResolveWorkspaceTemplate(ctx context.Context, req *pb.ResolveWorkspaceTemplateRequest) (*pb.ResolveWorkspaceTemplateResponse, error) {
	template, err := models.ResolveWorkspaceTemplate(database.DB(ctx), req.Handle)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, status.Error(codes.NotFound, "workspace template not found")
	}
	if err != nil {
		return nil, status.Error(codes.Internal, "could not resolve workspace template")
	}
	return &pb.ResolveWorkspaceTemplateResponse{Template: serializeWorkspaceTemplate(template), Bundle: factories.WorkspaceTemplateBundle(template)}, nil
}

func serializeWorkspaceTemplates(templates []models.WorkspaceTemplate) *pb.ListWorkspaceTemplatesResponse {
	response := &pb.ListWorkspaceTemplatesResponse{}
	for i := range templates {
		response.Templates = append(response.Templates, serializeWorkspaceTemplate(&templates[i]))
	}
	return response
}

func serializeWorkspaceTemplate(template *models.WorkspaceTemplate) *pb.WorkspaceTemplate {
	return &pb.WorkspaceTemplate{Handle: template.Handle, Description: template.Description, Repository: template.Repository, Sha: template.SHA, ManifestPath: template.ManifestPath}
}

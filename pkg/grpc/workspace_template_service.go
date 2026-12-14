package grpc

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
	gh "github.com/google/go-github/v84/github"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/githubapp"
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

const workspaceTemplateLoadTimeout = 90 * time.Second

type AdminWorkspaceTemplatesService struct {
	client       *gh.Client
	stdlibClient func(context.Context) (*gh.Client, error)
}

func newAdminWorkspaceTemplatesService() *AdminWorkspaceTemplatesService {
	// Public sources must be readable without installation credentials.
	return &AdminWorkspaceTemplatesService{client: gh.NewClient(http.DefaultClient), stdlibClient: stdlibGitHubClient}
}

func (s *AdminWorkspaceTemplatesService) RegisterTemplateRepository(ctx context.Context, req *admin.RegisterTemplateRepositoryRequest) (*pb.ListWorkspaceTemplatesResponse, error) {
	repository := strings.ToLower(strings.TrimSpace(req.Repository))
	sha := strings.ToLower(strings.TrimSpace(req.Sha))
	ctx, cancel := context.WithTimeout(ctx, workspaceTemplateLoadTimeout)
	defer cancel()

	client := s.client
	if repository == workspaceconfig.StdlibRepository {
		var err error
		client, err = s.stdlibClient(ctx)
		if err != nil {
			return nil, err
		}
	}

	catalog, err := workspaceconfig.LoadGitHubCatalog(ctx, client, repository, sha)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	templates, err := reviewWorkspaceTemplateCatalog(repository, sha, catalog)
	if err != nil {
		return nil, err
	}
	if err := models.ReplaceWorkspaceTemplateRepository(database.DB(ctx), repository, templates); err != nil {
		return nil, workspaceTemplateSaveError(err, "could not register template repository")
	}
	return serializeWorkspaceTemplates(templates), nil
}

func (s *AdminWorkspaceTemplatesService) RefreshStandardLibrary(ctx context.Context, req *admin.RefreshStandardLibraryRequest) (*pb.ListWorkspaceTemplatesResponse, error) {
	expectedSHA := strings.ToLower(strings.TrimSpace(req.GetExpectedSha()))
	if !workspaceconfig.ValidCatalogCommitSHA(expectedSHA) {
		return nil, status.Error(codes.InvalidArgument, "Reload the list to get the current commit SHA.")
	}
	ctx, cancel := context.WithTimeout(ctx, workspaceTemplateLoadTimeout)
	defer cancel()

	client, err := s.stdlibClient(ctx)
	if err != nil {
		return nil, err
	}
	sha, catalog, err := workspaceconfig.LoadLatestStdlibCatalog(ctx, client)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	repository := workspaceconfig.StdlibRepository
	templates, err := reviewWorkspaceTemplateCatalog(repository, sha, catalog)
	if err != nil {
		return nil, err
	}
	if err := models.RefreshWorkspaceTemplateRepository(database.DB(ctx), repository, expectedSHA, templates); err != nil {
		return nil, workspaceTemplateSaveError(err, "Could not refresh the SuperPlane standard library.")
	}
	return serializeWorkspaceTemplates(templates), nil
}

func reviewWorkspaceTemplateCatalog(repository, sha string, catalog []workspaceconfig.CatalogTemplate) ([]models.WorkspaceTemplate, error) {
	templates := make([]models.WorkspaceTemplate, 0, len(catalog))
	for _, entry := range catalog {
		template, err := factories.ReviewWorkspaceTemplate(repository, sha, entry)
		if err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		templates = append(templates, *template)
	}
	return templates, nil
}

func workspaceTemplateSaveError(err error, fallback string) error {
	if errors.Is(err, models.ErrWorkspaceTemplateRevisionChanged) {
		return status.Error(codes.Aborted, "The registered commit changed. Reload the list and try again.")
	}
	var pgError *pgconn.PgError
	if errors.As(err, &pgError) && pgError.Code == "23505" {
		return status.Error(codes.AlreadyExists, "a template handle already belongs to another registered repository")
	}
	return status.Error(codes.Internal, fallback)
}

func stdlibGitHubClient(ctx context.Context) (*gh.Client, error) {
	cfg, err := githubapp.ResolveProcess(ctx)
	if err != nil || !cfg.Enabled() {
		return nil, status.Error(codes.FailedPrecondition, "Configure the SuperPlane GitHub App to read superplanehq/stdlib.")
	}
	appTransport, err := ghinstallation.NewAppsTransport(http.DefaultTransport, cfg.ID, []byte(cfg.PrivateKey))
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "Check the SuperPlane GitHub App credentials.")
	}

	client := &http.Client{
		Transport: appTransport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	owner, name, _ := strings.Cut(workspaceconfig.StdlibRepository, "/")
	installation, _, err := gh.NewClient(client).Apps.FindRepositoryInstallation(ctx, owner, name)
	if err != nil || installation.GetID() <= 0 || installation.SuspendedAt != nil {
		return nil, status.Error(codes.FailedPrecondition, "Give the SuperPlane GitHub App read access to superplanehq/stdlib.")
	}

	transport := ghinstallation.NewFromAppsTransport(appTransport, installation.GetID())
	transport.InstallationTokenOptions = &gh.InstallationTokenOptions{
		Repositories: []string{name},
		Permissions:  &gh.InstallationPermissions{Contents: gh.Ptr("read")},
	}
	client.Transport = transport
	if _, err := transport.Token(ctx); err != nil {
		return nil, status.Error(codes.FailedPrecondition, "Give the SuperPlane GitHub App Contents read access to superplanehq/stdlib.")
	}
	return gh.NewClient(client), nil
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
	return &pb.WorkspaceTemplate{Handle: template.Handle, Description: template.Description, Repository: template.Repository, Sha: template.SHA, ManifestPath: template.ManifestPath, Name: factories.WorkspaceTemplateName(template)}
}

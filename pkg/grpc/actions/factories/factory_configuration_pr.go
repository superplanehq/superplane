package factories

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	gh "github.com/google/go-github/v84/github"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
)

func validConfigurationBranch(branch string) bool {
	if branch == "" || branch == "HEAD" || strings.HasPrefix(branch, "refs/") || strings.HasPrefix(branch, "-") || strings.HasSuffix(branch, ".") || strings.Contains(branch, "..") || strings.Contains(branch, "@{") || strings.ContainsAny(branch, " ~^:?*[\\") || strings.IndexFunc(branch, unicode.IsControl) >= 0 {
		return false
	}
	for _, part := range strings.Split(branch, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

type configurationProposal struct {
	target       *factoryConfigurationTarget
	change       workspaceconfig.GitHubChange
	integration  *models.Integration
	repositoryID int64
}

func (p *configurationProposal) prepare(tx *gorm.DB, organizationID string, req *pb.OpenFactoryConfigurationPullRequestRequest) error {
	org, err := parseOrganizationID(organizationID)
	if err != nil {
		return err
	}
	target, err := prepareFactoryConfigurationExport(tx, org, req.FactoryId, req.LineId)
	if err != nil {
		return err
	}
	p.target = target
	cfg := target.factory.OnboardingConfigValue()
	repo, base, provider := cfg.AppRepository, cfg.DefaultBranch, cfg.VCSProvider
	p.repositoryID = cfg.AppRepositoryID
	var manifestPath string
	source, err := models.FindFactoryConfigurationSource(tx, org, target.factory.ID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if err == nil && source.Enabled {
		if source.LineID != target.line.ID || source.ProviderName() != models.ProviderGitHub {
			return invalidArgument("Select the line that syncs with GitHub.")
		}
		if err := source.ValidateAccess(tx); err != nil {
			return err
		}
		manifestPath = source.ManifestPath
		repo, base, provider = source.Repository, source.Branch, source.ProviderName()
		p.repositoryID = source.RepositoryID
		p.integration, err = models.FindIntegrationInTransaction(tx, org, source.IntegrationID)
	} else {
		p.integration, err = findFactoryVCSIntegration(tx, target.factory, models.ProviderGitHub, errFactoryGitHubNotConnected)
	}
	if err != nil {
		return err
	}
	if (provider != "" && provider != models.ProviderGitHub) || repo == "" || base == "" || repo != req.Repository || base != req.BaseBranch {
		return invalidArgument("Check the GitHub repository and base branch in workspace settings.")
	}
	p.change = workspaceconfig.GitHubChange{Repository: repo, Base: base, Branch: req.Branch, Description: req.Description, ManifestPath: manifestPath}
	return nil
}

func (p *configurationProposal) load(ctx context.Context, client *gh.Client) (*pb.FactoryConfigurationBundle, bool, error) {
	owner, name, _ := strings.Cut(p.change.Repository, "/")
	repo, _, err := client.Repositories.Get(ctx, owner, name)
	if err != nil {
		return nil, false, err
	}
	if !strings.EqualFold(repo.GetFullName(), p.change.Repository) || (p.repositoryID != 0 && repo.GetID() != p.repositoryID) {
		return nil, false, invalidArgument("The GitHub repository changed. Check the workspace settings.")
	}
	manifestPath := p.change.ManifestPath
	if manifestPath == "" {
		manifestPath = factoryConfigurationManifestPath
	}
	parent, remote, err := workspaceconfig.LoadGitHubConfiguration(ctx, client, p.change.Repository, p.change.Base, manifestPath)
	var loadErr *workspaceconfig.LoadError
	initial := p.change.ManifestPath == "" && errors.As(err, &loadErr) && loadErr.Path == manifestPath && errors.Is(err, workspaceconfig.ErrFileMissing)
	if err != nil && !initial {
		return nil, false, err
	}
	commit, _, err := client.Git.GetCommit(ctx, owner, name, parent)
	if err != nil {
		return nil, false, err
	}
	p.change.Parent, p.change.Tree = parent, commit.GetTree().GetSHA()
	bundle := &pb.FactoryConfigurationBundle{ManifestPath: manifestPath}
	if !initial {
		bundle.ManifestPath = remote.ManifestPath
		for _, file := range remote.Files {
			bundle.Files = append(bundle.Files, &pb.FactoryConfigurationFile{Path: file.Path, Content: file.Content})
		}
		return bundle, false, nil
	}
	if err := setFactoryConfigurationReviewReferences(p.target, true); err != nil {
		return nil, false, err
	}
	export := exportFactoryConfigurationManifest(p.target)
	content, err := yaml.Marshal(export)
	if err != nil {
		return nil, false, err
	}
	bundle.Files = []*pb.FactoryConfigurationFile{{Path: bundle.ManifestPath, Content: string(content)}}
	paths := make([]string, 0, len(export.Sources))
	for path := range export.Sources {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	for _, path := range paths {
		bundle.Files = append(bundle.Files, &pb.FactoryConfigurationFile{Path: path, Content: export.Sources[path]})
	}
	return bundle, true, nil
}

func OpenFactoryConfigurationPullRequest(ctx context.Context, deps IntakeDependencies, org string, req *pb.OpenFactoryConfigurationPullRequestRequest) (*pb.OpenFactoryConfigurationPullRequestResponse, error) {
	if !req.PreviewOnly && (!validConfigurationBranch(req.Branch) || req.Branch == req.BaseBranch || len(req.Description) > 65536) {
		return nil, invalidArgument("Enter a valid new branch and a description of up to 65,536 bytes.")
	}
	db := database.DB(ctx)
	var proposal configurationProposal
	if err := db.Transaction(func(tx *gorm.DB) error { return proposal.prepare(tx, org, req) }); err != nil {
		return nil, factoryErrorToStatus(err, "Could not prepare the factory configuration.")
	}
	integration, err := newIntakeGitHubClient(deps, db, proposal.integration)
	if err != nil {
		return nil, grpcerrors.FailedPrecondition(err, "Check the GitHub connection.")
	}
	client := integration.GitHubClient()
	bundle, initial, err := proposal.load(ctx, client)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Could not read the configuration from GitHub. Check the repository and branch.")
	}
	response := &pb.OpenFactoryConfigurationPullRequestResponse{}
	if !initial {
		response.Previous = []*pb.FactoryConfigurationFile{{Path: bundle.ManifestPath, Content: bundle.Files[0].Content}}
	}
	if err := proposedConfiguration(proposal.target, req.StageConfiguration, bundle); err != nil {
		return nil, factoryErrorToStatus(err, "Could not prepare the YAML changes.")
	}
	plan, err := PlanFactoryConfiguration(ctx, deps, org, &pb.PlanFactoryConfigurationRequest{FactoryId: req.FactoryId, LineId: req.LineId, Bundle: bundle})
	if err != nil {
		return nil, err
	}
	if len(plan.Diagnostics) > 0 {
		return nil, invalidArgument(plan.Diagnostics[0].Message)
	}
	response.Proposed = bundle.Files[:1]
	if initial {
		response.Proposed = bundle.Files
		for _, file := range bundle.Files[1:] {
			if err := proposal.change.CheckNewFile(ctx, client, file.Path); err != nil {
				return nil, factoryErrorToStatus(err, "Could not add the automation file. Check the repository and branch.")
			}
		}
	}
	change := proposal.change
	hash := sha256.New()
	fmt.Fprintln(hash, change.Repository, change.Base, change.Parent, plan.BaseStateToken)
	files := make([]workspaceconfig.File, 0, len(response.Proposed))
	for _, file := range response.Proposed {
		fmt.Fprintf(hash, "%s\x00%s\x00", file.Path, file.Content)
		files = append(files, workspaceconfig.File{Path: file.Path, Content: file.Content})
	}
	response.PreviewToken = fmt.Sprintf("%x", hash.Sum(nil))
	if req.PreviewOnly {
		return response, nil
	}
	if req.PreviewToken != response.PreviewToken {
		return nil, grpcerrors.Conflict(nil, "The configuration changed. Reopen Save changes to review the latest YAML.")
	}
	link, err := change.Open(ctx, client, files)
	if errors.Is(err, workspaceconfig.ErrBranchRejected) {
		return nil, invalidArgument("GitHub rejected this branch name. Choose a new name.")
	}
	if errors.Is(err, workspaceconfig.ErrPullRequestRejected) {
		return nil, grpcerrors.FailedPrecondition(err, "GitHub created the branch but could not open the pull request. Open it from the new branch on GitHub.")
	}
	if err != nil {
		return nil, grpcerrors.FailedPrecondition(err, "Could not write the configuration. Check GitHub write permissions.")
	}
	return &pb.OpenFactoryConfigurationPullRequestResponse{Url: link}, nil
}

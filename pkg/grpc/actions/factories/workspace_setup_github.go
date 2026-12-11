package factories

import (
	"context"
	"crypto/sha1" // #nosec G505 -- GitHub's Git API identifies blobs by their SHA-1 object IDs.
	"fmt"
	"maps"
	"net/http"
	"net/mail"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/bradleyfalzon/ghinstallation/v2"
	gh "github.com/google/go-github/v84/github"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
)

type setupRepository struct {
	client      *gh.Client
	owner, name string
	branch      string
}

func openSetupRepository(ctx context.Context, app config.GitHubHostedAppConfig, repository *models.AccessibleVCSProviderRepository, write bool) (*setupRepository, error) {
	transport, err := ghinstallation.New(http.DefaultTransport, app.ID, repository.InstallationID, []byte(app.PrivateKey))
	if err != nil {
		return nil, err
	}
	permission := "read"
	if write {
		permission = "write"
	}
	permissions := &gh.InstallationPermissions{Contents: &permission}
	if write {
		permissions.PullRequests = &permission
	}
	transport.InstallationTokenOptions = &gh.InstallationTokenOptions{RepositoryIDs: []int64{repository.RepositoryID}, Permissions: permissions}
	client := gh.NewClient(&http.Client{Transport: transport, Timeout: 30 * time.Second})
	repo, _, err := client.Repositories.GetByID(ctx, repository.RepositoryID)
	if err != nil {
		return nil, grpcerrors.FailedPrecondition(err, "The GitHub App could not access the repository. Check its installation and permissions.")
	}
	if repo.GetID() != repository.RepositoryID || !strings.EqualFold(repo.GetFullName(), repository.FullName) || repo.GetDefaultBranch() == "" {
		return nil, grpcerrors.FailedPrecondition(nil, "The GitHub repository changed. Refresh the GitHub connection.")
	}
	owner, name, _ := strings.Cut(repo.GetFullName(), "/")
	return &setupRepository{client: client, owner: owner, name: name, branch: repo.GetDefaultBranch()}, nil
}

func (r *setupRepository) head(ctx context.Context, branch string) (*gh.Commit, error) {
	ref, _, err := r.client.Git.GetRef(ctx, r.owner, r.name, "heads/"+branch)
	if err != nil {
		return nil, err
	}
	commit, _, err := r.client.Git.GetCommit(ctx, r.owner, r.name, ref.GetObject().GetSHA())
	if err != nil {
		return nil, err
	}
	if commit.GetSHA() == "" || commit.GetTree().GetSHA() == "" {
		return nil, fmt.Errorf("GitHub returned an incomplete commit")
	}
	return commit, nil
}

// Check regular blobs and directory entries at an immutable tree. An existing
// file with different content belongs to the destination and must be preserved.
func (r *setupRepository) inspect(ctx context.Context, root string, files []*pb.WorkspaceSetupFile) (bool, error) {
	trees := map[string]*gh.Tree{}
	for _, file := range files {
		treeID := root
		segments := strings.Split(file.Path, "/")
		for index, segment := range segments {
			tree := trees[treeID]
			if tree == nil {
				var err error
				tree, _, err = r.client.Git.GetTree(ctx, r.owner, r.name, treeID, false)
				if err != nil {
					return false, err
				}
				if tree.GetTruncated() {
					return false, fmt.Errorf("GitHub returned an incomplete directory")
				}
				trees[treeID] = tree
			}
			pos := slices.IndexFunc(tree.Entries, func(e *gh.TreeEntry) bool { return e.GetPath() == segment })
			if pos < 0 {
				file.Exists = false
				file.Before = ""
				break
			}
			entry := tree.Entries[pos]
			if index < len(segments)-1 {
				if entry.GetType() != "tree" || entry.GetMode() != "040000" {
					return false, nil
				}
				treeID = entry.GetSHA()
				continue
			}
			hash := sha1.Sum([]byte(fmt.Sprintf("blob %d\x00%s", len(file.After), file.After))) // #nosec G401 -- Match the blob ID that GitHub returns for these bytes.
			if entry.GetType() != "blob" || (entry.GetMode() != "100644" && entry.GetMode() != "100755") || entry.GetSHA() != fmt.Sprintf("%x", hash) {
				return false, nil
			}
			file.Exists = true
			file.Before = file.After
		}
	}
	return true, nil
}

func setupDestinationFiles(prefix string, contents map[string]string) ([]string, []*pb.WorkspaceSetupFile) {
	names := slices.Sorted(maps.Keys(contents))
	paths := make([]string, 0, len(names))
	files := make([]*pb.WorkspaceSetupFile, 0, len(names))
	for _, name := range names {
		destination := path.Join(prefix, name)
		paths = append(paths, destination)
		files = append(files, &pb.WorkspaceSetupFile{Path: destination, After: contents[name]})
	}
	return paths, files
}

func setupNeedsChanges(files []*pb.WorkspaceSetupFile) bool {
	return slices.ContainsFunc(files, func(f *pb.WorkspaceSetupFile) bool { return !f.Exists })
}

func workspaceSetupCommitMessage(ctx context.Context, setup *models.WorkspaceSetup) (string, error) {
	const subject = "Add SuperPlane workspace configuration"
	actor, err := models.FindActiveUserByIDInTransaction(database.DB(ctx), setup.OrganizationID.String(), setup.UserID.String())
	if err != nil {
		return "", fmt.Errorf("load the workspace setup caller: %w", err)
	}
	if !actor.IsHuman() {
		return subject, nil
	}

	name, email := strings.TrimSpace(actor.Name), strings.TrimSpace(actor.GetEmail())
	invalidCharacter := strings.IndexFunc(name+email, func(character rune) bool {
		return unicode.In(character, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp)
	}) >= 0
	if name == "" || strings.ContainsAny(name, "<>") || invalidCharacter {
		return subject, nil
	}
	address, err := mail.ParseAddress(email)
	if err != nil || address.Name != "" || address.Address != email {
		return subject, nil
	}
	return fmt.Sprintf("%s\n\nCo-authored-by: %s <%s>", subject, name, email), nil
}

func (r *setupRepository) pullRequest(ctx context.Context, plan *pb.WorkspaceSetupResult, commitMessage string) (string, error) {
	branch := "superplane/workspace-" + plan.Id
	opts := &gh.PullRequestListOptions{State: "all", Head: r.owner + ":" + branch, Base: plan.Branch}
	if setupNeedsChanges(plan.Files) {
		pulls, _, err := r.client.PullRequests.List(ctx, r.owner, r.name, opts)
		if err != nil {
			return "", err
		}
		if len(pulls) > 0 {
			return pulls[0].GetHTMLURL(), nil
		}
	}
	head, err := r.head(ctx, plan.Branch)
	if err != nil {
		return "", err
	}
	// Only add missing files. An edit on the default branch after preview
	// must never be overwritten by the setup.
	files := make([]*pb.WorkspaceSetupFile, 0, len(plan.Files))
	for _, f := range plan.Files {
		files = append(files, &pb.WorkspaceSetupFile{Path: f.Path, After: f.After})
	}
	compatible, err := r.inspect(ctx, head.GetTree().GetSHA(), files)
	if err != nil {
		return "", err
	}
	if !compatible {
		return "", grpcerrors.FailedPrecondition(nil, "A reserved file changed on the destination branch. Review the file before you retry.")
	}
	for i, file := range files {
		if plan.Files[i].Exists && !file.Exists {
			return "", grpcerrors.FailedPrecondition(nil, "A reserved file was deleted after preview. Restore the file before you retry.")
		}
	}
	if !setupNeedsChanges(files) {
		return "", nil
	}
	// Generate the tree against the reviewed base. Its identity lets a retry
	// verify a branch that was pushed before the process lost its response.
	base, _, err := r.client.Git.GetCommit(ctx, r.owner, r.name, plan.BaseSha)
	if err != nil {
		return "", err
	}
	var entries []*gh.TreeEntry
	for _, f := range plan.Files {
		if !f.Exists {
			entries = append(entries, &gh.TreeEntry{Path: gh.Ptr(f.Path), Mode: gh.Ptr("100644"), Type: gh.Ptr("blob"), Content: gh.Ptr(f.After)})
		}
	}
	tree, _, err := r.client.Git.CreateTree(ctx, r.owner, r.name, base.GetTree().GetSHA(), entries)
	if err != nil {
		return "", err
	}
	if err := r.ensureSetupBranch(ctx, branch, plan.BaseSha, tree, commitMessage); err != nil {
		return "", err
	}
	body := fmt.Sprintf("Install the workspace from %s at %s.\n\nSetup ID: %s", plan.Template, plan.SourceSha, plan.Id)
	pr, resp, err := r.client.PullRequests.Create(ctx, r.owner, r.name, &gh.NewPullRequest{Title: gh.Ptr("Add SuperPlane workspace configuration"), Head: &branch, Base: &plan.Branch, Body: &body})
	if resp != nil && resp.StatusCode == http.StatusUnprocessableEntity {
		// Another request for this setup can open the PR between list and create.
		matches, _, listErr := r.client.PullRequests.List(ctx, r.owner, r.name, opts)
		if listErr == nil && len(matches) > 0 {
			return matches[0].GetHTMLURL(), nil
		}
	}
	if err != nil {
		return "", err
	}
	return pr.GetHTMLURL(), nil
}

func (r *setupRepository) ensureSetupBranch(ctx context.Context, branch, base string, tree *gh.Tree, commitMessage string) error {
	ref, resp, err := r.client.Git.GetRef(ctx, r.owner, r.name, "heads/"+branch)
	if resp != nil && resp.StatusCode == http.StatusNotFound {
		commit, _, err := r.client.Git.CreateCommit(ctx, r.owner, r.name, gh.Commit{Message: &commitMessage, Tree: tree, Parents: []*gh.Commit{{SHA: &base}}}, nil)
		if err != nil {
			return err
		}
		_, resp, err := r.client.Git.CreateRef(ctx, r.owner, r.name, gh.CreateRef{Ref: "refs/heads/" + branch, SHA: commit.GetSHA()})
		if err == nil {
			return nil
		}
		if resp == nil || resp.StatusCode != http.StatusUnprocessableEntity {
			return err
		}
		// A concurrent retry created the same ref. Verify its entire tree.
		return r.verifySetupRef(ctx, branch, base, tree.GetSHA())
	}
	if err != nil {
		return err
	}
	return r.verifySetupCommit(ctx, ref.GetObject().GetSHA(), base, tree.GetSHA())
}

func (r *setupRepository) verifySetupRef(ctx context.Context, branch, base, tree string) error {
	ref, _, err := r.client.Git.GetRef(ctx, r.owner, r.name, "heads/"+branch)
	if err != nil {
		return err
	}
	return r.verifySetupCommit(ctx, ref.GetObject().GetSHA(), base, tree)
}

func (r *setupRepository) verifySetupCommit(ctx context.Context, sha, base, tree string) error {
	saved, _, err := r.client.Git.GetCommit(ctx, r.owner, r.name, sha)
	if err != nil {
		return err
	}
	if saved.GetTree().GetSHA() != tree || len(saved.Parents) != 1 || saved.Parents[0].GetSHA() != base {
		return grpcerrors.FailedPrecondition(nil, "The setup branch changed. Check the branch before you retry.")
	}
	return nil
}

package workspaceconfig

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	gh "github.com/google/go-github/v84/github"
)

var ErrBranchRejected = errors.New("GitHub rejected the new branch")
var ErrPullRequestRejected = errors.New("GitHub could not open the pull request on the new branch")
var ErrFileMissing = errors.New("the configured file is missing from the commit")

type GitHubChange struct {
	Repository, Base, Branch, Description string
	Parent, Tree                          string
	ManifestPath                          string // If set, only update this existing manifest.
}

// Open writes an immutable Git tree and commit before creating a new ref.
// Never update an existing branch, including when concurrent submissions race.
func (change GitHubChange) Open(ctx context.Context, client *gh.Client, files []File) (string, error) {
	owner, repo, _ := strings.Cut(change.Repository, "/")
	entries := make([]*gh.TreeEntry, 0, len(files))
	for _, file := range files {
		name, err := NormalizePath(file.Path)
		allowed := strings.HasPrefix(name, ".superplane/")
		if change.ManifestPath != "" {
			allowed = name == change.ManifestPath
		}
		if err != nil || name != file.Path || !allowed {
			return "", fmt.Errorf("invalid factory file path")
		}
		entries = append(entries, &gh.TreeEntry{Path: &file.Path, Mode: gh.Ptr("100644"), Type: gh.Ptr("blob"), Content: &file.Content})
	}
	tree, _, err := client.Git.CreateTree(ctx, owner, repo, change.Tree, entries)
	if err != nil {
		return "", err
	}
	if tree.GetSHA() == change.Tree {
		return "", errors.New("the configuration already matches this branch")
	}
	title := "Update factory stages"
	commit, _, err := client.Git.CreateCommit(ctx, owner, repo, gh.Commit{Message: &title, Tree: &gh.Tree{SHA: tree.SHA}, Parents: []*gh.Commit{{SHA: &change.Parent}}}, nil)
	if err != nil {
		return "", err
	}
	_, resp, err := client.Git.CreateRef(ctx, owner, repo, gh.CreateRef{Ref: "refs/heads/" + change.Branch, SHA: commit.GetSHA()})
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnprocessableEntity {
			return "", ErrBranchRejected
		}
		return "", err
	}
	pr, _, err := client.PullRequests.Create(ctx, owner, repo, &gh.NewPullRequest{Title: &title, Head: &change.Branch, Base: &change.Base, Body: &change.Description, Draft: gh.Ptr(true)})
	if err != nil || pr.GetHTMLURL() == "" {
		return "", ErrPullRequestRejected
	}
	return pr.GetHTMLURL(), nil
}

// CheckNewFile prevents the initial export from replacing an unrelated automation.
func (change GitHubChange) CheckNewFile(ctx context.Context, client *gh.Client, path string) error {
	owner, repo, _ := strings.Cut(change.Repository, "/")
	loader := gitConfigurationLoader{client: client, owner: owner, name: repo, root: change.Tree, trees: map[string]*gh.Tree{}, remainingBytes: maxConfigurationBundleBytes}
	_, err := loader.read(ctx, path)
	if errors.Is(err, ErrFileMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("file already exists: %s", path)
}

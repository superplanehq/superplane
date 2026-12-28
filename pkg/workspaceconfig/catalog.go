package workspaceconfig

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	gh "github.com/google/go-github/v84/github"
	"gopkg.in/yaml.v3"
)

const (
	StdlibRepository    = "superplanehq/stdlib"
	maxCatalogTemplates = 64
)

var (
	githubOwnerPattern        = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]*$`)
	bitbucketWorkspacePattern = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
	repositoryNamePattern     = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)
	templateNamePattern       = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	commitPattern             = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

type CatalogTemplate struct {
	Name        string  `yaml:"name"`
	Description string  `yaml:"description"`
	Manifest    string  `yaml:"manifest"`
	Bundle      *Bundle `yaml:"-"`
}

func ValidCatalogRepository(repository string) bool {
	return ValidWorkspaceRepository(GitHubRepositoryHost, repository)
}

// ValidWorkspaceRepository checks owner/name for a normalized repository host.
func ValidWorkspaceRepository(host, repository string) bool {
	owner, name, _ := strings.Cut(repository, "/")
	if name == "." || name == ".." || !repositoryNamePattern.MatchString(name) {
		return false
	}
	if host == BitbucketRepositoryHost {
		return bitbucketWorkspacePattern.MatchString(owner)
	}
	return githubOwnerPattern.MatchString(owner)
}

const (
	GitHubRepositoryHost    = "github.com"
	BitbucketRepositoryHost = "bitbucket.org"
)

var enterpriseRepositoryHost = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.ghe\.com$`)

// WorkspaceRepositoryHost defaults older requests to GitHub.com.
func WorkspaceRepositoryHost(host string) (string, bool) {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" || host == "www.github.com" {
		return GitHubRepositoryHost, true
	}
	return host, host == GitHubRepositoryHost || host == BitbucketRepositoryHost || enterpriseRepositoryHost.MatchString(host)
}

func ValidCatalogCommitSHA(sha string) bool {
	return commitPattern.MatchString(sha)
}

// LoadGitHubCatalog reads manifests and referenced automation files from one commit.
// Only the SuperPlane standard library can be registered from a private repository.
func LoadGitHubCatalog(ctx context.Context, client *gh.Client, repository, sha string) ([]CatalogTemplate, error) {
	if !ValidCatalogRepository(repository) || !ValidCatalogCommitSHA(sha) {
		return nil, fmt.Errorf("enter a GitHub owner/repository and a full 40-character commit SHA")
	}
	if _, err := readGitHubCatalogRepository(ctx, client, repository); err != nil {
		return nil, err
	}
	return loadGitHubCatalogCommit(ctx, client, repository, sha)
}

// LoadLatestStdlibCatalog resolves the default branch once and loads its pinned commit.
func LoadLatestStdlibCatalog(ctx context.Context, client *gh.Client) (string, []CatalogTemplate, error) {
	repo, err := readGitHubCatalogRepository(ctx, client, StdlibRepository)
	if err != nil {
		return "", nil, err
	}
	branch := repo.GetDefaultBranch()
	if branch == "" {
		return "", nil, fmt.Errorf("the SuperPlane standard library has no default branch")
	}
	owner, name, _ := strings.Cut(StdlibRepository, "/")
	ref, _, err := client.Git.GetRef(ctx, owner, name, "heads/"+branch)
	if err != nil {
		return "", nil, fmt.Errorf("could not read the default branch of the SuperPlane standard library: %w", err)
	}
	sha := ref.GetObject().GetSHA()
	if ref.GetObject().GetType() != "commit" || !ValidCatalogCommitSHA(sha) {
		return "", nil, fmt.Errorf("the default branch must identify a commit")
	}
	templates, err := loadGitHubCatalogCommit(ctx, client, StdlibRepository, sha)
	return sha, templates, err
}

func readGitHubCatalogRepository(ctx context.Context, client *gh.Client, repository string) (*gh.Repository, error) {
	owner, name, _ := strings.Cut(repository, "/")
	repo, _, err := client.Repositories.Get(ctx, owner, name)
	if err != nil {
		return nil, fmt.Errorf("could not read GitHub repository %s: %w", repository, err)
	}
	if !strings.EqualFold(repo.GetFullName(), repository) {
		return nil, fmt.Errorf("select the GitHub repository by its current name")
	}
	if repo.GetPrivate() && !strings.EqualFold(repository, StdlibRepository) {
		return nil, fmt.Errorf("select a public GitHub repository")
	}
	return repo, nil
}

func loadGitHubCatalogCommit(ctx context.Context, client *gh.Client, repository, sha string) ([]CatalogTemplate, error) {
	owner, name, _ := strings.Cut(repository, "/")
	commit, _, err := client.Git.GetCommit(ctx, owner, name, sha)
	if err != nil {
		return nil, fmt.Errorf("could not read reviewed commit: %w", err)
	}
	if commit.GetSHA() != sha || commit.GetTree().GetSHA() == "" {
		return nil, fmt.Errorf("the selected revision must match the reviewed commit")
	}
	loader := gitConfigurationLoader{client: client, owner: owner, name: name, root: commit.GetTree().GetSHA(), trees: map[string]*gh.Tree{}, remainingBytes: maxConfigurationBundleBytes}
	var templates []CatalogTemplate
	if strings.EqualFold(repository, StdlibRepository) {
		templates, err = loadStdlibTemplates(ctx, &loader)
	} else {
		templates, err = loadIndexedTemplates(ctx, &loader)
	}
	if err != nil {
		return nil, err
	}
	return loadCatalogBundles(ctx, templates, loader.read)
}

func loadCatalogBundles(ctx context.Context, templates []CatalogTemplate, read func(context.Context, string) (string, error)) ([]CatalogTemplate, error) {
	for i := range templates {
		template := &templates[i]
		bundle, err := loadConfigurationBundle(ctx, template.Manifest, read)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", template.Name, err)
		}
		template.Bundle = bundle
	}
	return templates, nil
}

func loadStdlibTemplates(ctx context.Context, loader *gitConfigurationLoader) ([]CatalogTemplate, error) {
	root, err := loader.readTree(ctx, loader.root, ".")
	if err != nil {
		return nil, err
	}
	var templates []CatalogTemplate
	for _, directory := range root.Entries {
		name := directory.GetPath()
		if directory.GetMode() != "040000" || directory.GetType() != "tree" || !validStdlibTemplateName(name) {
			continue
		}
		tree, err := loader.readTree(ctx, directory.GetSHA(), name)
		if err != nil {
			return nil, err
		}
		if findGitTreeEntry(tree, "main.yml") == nil {
			continue
		}
		if len(templates) == maxCatalogTemplates {
			return nil, fmt.Errorf("the catalog supports up to %d factory folders", maxCatalogTemplates)
		}
		templates = append(templates, CatalogTemplate{Name: name, Manifest: name + "/main.yml"})
	}
	if len(templates) == 0 {
		return nil, fmt.Errorf("the commit must contain a factory folder with a main.yml file")
	}
	return templates, nil
}

func validStdlibTemplateName(name string) bool {
	return len(name) <= 100 && templateNamePattern.MatchString(name)
}

func loadIndexedTemplates(ctx context.Context, loader *gitConfigurationLoader) ([]CatalogTemplate, error) {
	index, err := loader.read(ctx, "templates.yml")
	if err != nil {
		return nil, err
	}
	templates, err := parseTemplateIndex(index)
	if err != nil {
		return nil, fmt.Errorf("templates.yml: %w", err)
	}
	return templates, nil
}

func parseTemplateIndex(source string) ([]CatalogTemplate, error) {
	var index struct {
		Templates []CatalogTemplate `yaml:"templates"`
	}
	decoder := yaml.NewDecoder(strings.NewReader(source))
	decoder.KnownFields(true)
	if err := decoder.Decode(&index); err != nil {
		return nil, err
	}
	if err := decoder.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("use one YAML document")
	}
	if len(index.Templates) == 0 || len(index.Templates) > maxCatalogTemplates {
		return nil, fmt.Errorf("list between 1 and %d templates", maxCatalogTemplates)
	}
	names := map[string]bool{}
	for _, entry := range index.Templates {
		if !templateNamePattern.MatchString(entry.Name) || len(entry.Name) > 100 || names[entry.Name] {
			return nil, fmt.Errorf("use a unique lowercase template name with letters, numbers, and hyphens: %q", entry.Name)
		}
		names[entry.Name] = true
		if strings.TrimSpace(entry.Description) == "" {
			return nil, fmt.Errorf("enter a description for %s", entry.Name)
		}
		normalized, err := NormalizePath(entry.Manifest)
		if err != nil || normalized != entry.Manifest || normalized == "templates.yml" {
			return nil, fmt.Errorf("use a relative manifest path for %s", entry.Name)
		}
	}
	return index.Templates, nil
}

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

var (
	repositoryPattern   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]*/[a-zA-Z0-9_.-]+$`)
	templateNamePattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	commitPattern       = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

type CatalogTemplate struct {
	Name        string  `yaml:"name"`
	Description string  `yaml:"description"`
	Manifest    string  `yaml:"manifest"`
	Bundle      *Bundle `yaml:"-"`
}

func ValidCatalogRepository(repository string) bool {
	_, name, _ := strings.Cut(repository, "/")
	return repositoryPattern.MatchString(repository) && name != "." && name != ".."
}

// LoadGitHubCatalog reads the index, manifests and automation files from one tree.
// The caller uses an anonymous client so registration requires public read access.
func LoadGitHubCatalog(ctx context.Context, client *gh.Client, repository, sha string) ([]CatalogTemplate, error) {
	if !ValidCatalogRepository(repository) || !commitPattern.MatchString(sha) {
		return nil, fmt.Errorf("enter a GitHub owner/repository and a full 40-character commit SHA")
	}
	owner, name, _ := strings.Cut(repository, "/")
	repo, _, err := client.Repositories.Get(ctx, owner, name)
	if err != nil {
		return nil, fmt.Errorf("could not read public GitHub repository %s: %w", repository, err)
	}
	if repo.GetPrivate() || !strings.EqualFold(repo.GetFullName(), repository) {
		return nil, fmt.Errorf("select a public GitHub repository by its current name")
	}
	commit, _, err := client.Git.GetCommit(ctx, owner, name, sha)
	if err != nil {
		return nil, fmt.Errorf("could not read reviewed commit: %w", err)
	}
	if commit.GetSHA() != sha || commit.GetTree().GetSHA() == "" {
		return nil, fmt.Errorf("the selected revision must match the reviewed commit")
	}
	loader := gitConfigurationLoader{client: client, owner: owner, name: name, root: commit.GetTree().GetSHA(), trees: map[string]*gh.Tree{}, remainingBytes: maxConfigurationBundleBytes}
	index, err := loader.read(ctx, "templates.yml")
	if err != nil {
		return nil, err
	}
	templates, err := parseTemplateIndex(index)
	if err != nil {
		return nil, fmt.Errorf("templates.yml: %w", err)
	}
	for i := range templates {
		template := &templates[i]
		template.Bundle, err = loadConfigurationBundle(ctx, template.Manifest, loader.read)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", template.Name, err)
		}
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
	if len(index.Templates) == 0 || len(index.Templates) > 64 {
		return nil, fmt.Errorf("list between 1 and 64 templates")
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

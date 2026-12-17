package workspaceconfig

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// LoadLocalStdlibCatalog loads a local checkout at HEAD without using GitHub.
func LoadLocalStdlibCatalog(ctx context.Context, checkout string) (string, []CatalogTemplate, error) {
	if _, err := os.Stat(filepath.Join(checkout, ".git")); err != nil {
		return "", nil, fmt.Errorf("provide a local stdlib Git checkout at %s: %w", checkout, err)
	}
	commit, err := readLocalGit(ctx, checkout, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", nil, err
	}
	sha := strings.TrimSpace(commit)
	if !ValidCatalogCommitSHA(sha) {
		return "", nil, fmt.Errorf("stdlib HEAD must identify a full 40-character commit SHA")
	}
	tree, err := readLocalGit(ctx, checkout, "ls-tree", "-rlz", "--full-tree", sha)
	if err != nil {
		return "", nil, err
	}

	sizes := map[string]int{}
	var templates []CatalogTemplate
	for entry := range strings.SplitSeq(tree, "\x00") {
		metadata, name, found := strings.Cut(entry, "\t")
		if !found {
			continue
		}
		fields := strings.Fields(metadata)
		if len(fields) != 4 {
			return "", nil, fmt.Errorf("%s: invalid Git tree entry", name)
		}
		mode, size := fields[0], fields[3]
		if mode == "100644" || mode == "100755" {
			sizes[name], err = strconv.Atoi(size)
			if err != nil {
				return "", nil, fmt.Errorf("%s: invalid Git blob size: %w", name, err)
			}
		}
		directory, file, _ := strings.Cut(name, "/")
		if file == "main.yml" && validStdlibTemplateName(directory) {
			templates = append(templates, CatalogTemplate{Name: directory, Manifest: name})
		}
	}
	if len(templates) == 0 || len(templates) > maxCatalogTemplates {
		return "", nil, fmt.Errorf("the stdlib commit must contain between 1 and %d factory folders with a main.yml file", maxCatalogTemplates)
	}

	remainingBytes := maxConfigurationBundleBytes
	templates, err = loadCatalogBundles(ctx, templates, func(ctx context.Context, name string) (string, error) {
		size, exists := sizes[name]
		if !exists {
			return "", fmt.Errorf("%s: expected a regular file in the stdlib commit", name)
		}
		if size > maxConfigurationFileBytes || size > remainingBytes {
			return "", fmt.Errorf("%s: stdlib file exceeds the catalog size limit", name)
		}
		remainingBytes -= size
		return readLocalGit(ctx, checkout, "cat-file", "blob", sha+":"+name)
	})
	return sha, templates, err
}

func readLocalGit(ctx context.Context, checkout string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-replace-objects", "-C", checkout}, args...)...) // #nosec G204 -- executable is fixed to git and arguments are built by this package.
	// Older Git versions ignore GIT_NO_LAZY_FETCH. Deny all fetch protocols too.
	cmd.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=")
	output, err := cmd.Output()
	if exit, ok := err.(*exec.ExitError); ok {
		return "", fmt.Errorf("git %s in %s: %w: %s", args[0], checkout, err, strings.TrimSpace(string(exit.Stderr)))
	}
	if err != nil {
		return "", fmt.Errorf("git %s in %s: %w", args[0], checkout, err)
	}
	return string(output), nil
}

package workspaceconfig

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/superplanehq/superplane/pkg/integrations/bitbucket"
)

// LoadBitbucketConfiguration resolves the branch once and reads all selected
// files and their metadata at that commit, including parent directory checks.
func LoadBitbucketConfiguration(ctx context.Context, client *bitbucket.Client, repository, branch, manifestPath string) (string, *Bundle, error) {
	normalized, err := NormalizePath(manifestPath)
	if err != nil {
		return "", nil, &LoadError{Path: manifestPath, Cause: err}
	}
	commit, err := client.ResolveBranch(ctx, repository, branch)
	if err != nil {
		return "", nil, err
	}
	if !bitbucket.IsValidFullCommitSHA(commit) {
		return commit, nil, &LoadError{Path: normalized, Cause: fmt.Errorf("the branch must identify a commit")}
	}
	loader := bitbucketConfigurationLoader{client: client, repository: repository, commit: commit, directories: map[string]bool{}, remainingBytes: maxConfigurationBundleBytes}
	bundle, err := loadConfigurationBundle(ctx, normalized, loader.read)
	return commit, bundle, err
}

type bitbucketConfigurationLoader struct {
	client             *bitbucket.Client
	repository, commit string
	directories        map[string]bool
	remainingBytes     int64
}

func (l *bitbucketConfigurationLoader) read(ctx context.Context, filePath string) (string, error) {
	parts := strings.Split(filePath, "/")
	var entry *bitbucket.SourceEntry
	for i := range parts {
		path := strings.Join(parts[:i+1], "/")
		if l.directories[path] {
			continue
		}
		var err error
		entry, err = l.client.GetSourceMetadata(ctx, l.repository, l.commit, path)
		if err != nil {
			return "", bitbucketLoadError(filePath, err)
		}
		if slices.Contains(entry.Attributes, "link") || slices.Contains(entry.Attributes, "subrepository") {
			return "", &LoadError{Path: filePath, Cause: fmt.Errorf("use regular files and directories without symbolic links or submodules")}
		}
		if entry.Commit.Hash != "" && entry.Commit.Hash != l.commit {
			return "", &LoadError{Path: filePath, Cause: fmt.Errorf("the file metadata does not match the selected commit")}
		}
		if i < len(parts)-1 {
			if entry.Type != "commit_directory" {
				return "", &LoadError{Path: filePath, Cause: fmt.Errorf("parent paths must be directories")}
			}
			l.directories[path] = true
		}
	}
	if entry == nil || entry.Type != "commit_file" || entry.Size == nil || *entry.Size < 0 {
		return "", &LoadError{Path: filePath, Cause: fmt.Errorf("select a regular YAML file with a valid file size")}
	}
	size := *entry.Size
	if size > maxConfigurationFileBytes {
		return "", &LoadError{Path: filePath, Cause: fmt.Errorf("the YAML file exceeds the 1 MiB file limit")}
	}
	if size > l.remainingBytes {
		return "", &LoadError{Path: filePath, Cause: fmt.Errorf("the selected YAML files exceed the 8 MiB bundle limit")}
	}
	content, err := l.client.ReadSourceFile(ctx, l.repository, l.commit, filePath, size)
	if err != nil {
		return "", bitbucketLoadError(filePath, err)
	}
	if int64(len(content)) != size {
		return "", &LoadError{Path: filePath, Cause: fmt.Errorf("the file size does not match its metadata")}
	}
	l.remainingBytes -= size
	return string(content), nil
}

func bitbucketLoadError(path string, err error) error {
	var api *bitbucket.APIError
	if errors.As(err, &api) && api.StatusCode == http.StatusNotFound {
		return &LoadError{Path: path, Cause: fmt.Errorf("the configured file is missing from the commit")}
	}
	if errors.Is(err, bitbucket.ErrSourceResponseTooLarge) {
		return &LoadError{Path: path, Cause: err}
	}
	return err
}

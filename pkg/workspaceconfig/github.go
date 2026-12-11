package workspaceconfig

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	gh "github.com/google/go-github/v84/github"
)

const (
	// Match the existing automation API file limit and bound each sync attempt.
	maxConfigurationFileBytes   = 1 << 20
	maxConfigurationBundleBytes = 8 << 20
	maxConfigurationReferences  = 256
)

type File struct {
	Path    string
	Content string
}

type Bundle struct {
	ManifestPath string
	Files        []File
}

// LoadError identifies an input that cannot be loaded safely from a commit.
// Provider and transport errors remain unwrapped so callers can retry them.
type LoadError struct {
	Path   string
	Line   int32
	Column int32
	Cause  error
}

func (e *LoadError) Error() string { return fmt.Sprintf("%s: %s", e.Path, e.Cause) }
func (e *LoadError) Unwrap() error { return e.Cause }

// LoadGitHubConfiguration resolves the exact branch once. Every file is then
// read through immutable Git trees and blobs, without following symbolic links.
func LoadGitHubConfiguration(ctx context.Context, client *gh.Client, repository, branch, manifestPath string) (string, *Bundle, error) {
	normalizedPath, err := NormalizePath(manifestPath)
	if err != nil {
		return "", nil, &LoadError{Path: manifestPath, Cause: err}
	}
	manifestPath = normalizedPath
	owner, name, ok := strings.Cut(repository, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return "", nil, &LoadError{Path: manifestPath, Cause: fmt.Errorf("select a valid GitHub repository")}
	}
	ref, _, err := client.Git.GetRef(ctx, owner, name, "heads/"+branch)
	if err != nil {
		return "", nil, err
	}
	commit := ref.GetObject().GetSHA()
	if commit == "" || ref.GetObject().GetType() != "commit" {
		return commit, nil, &LoadError{Path: manifestPath, Cause: fmt.Errorf("the branch must identify a commit")}
	}
	gitCommit, _, err := client.Git.GetCommit(ctx, owner, name, commit)
	if err != nil {
		return commit, nil, err
	}
	if gitCommit.GetTree().GetSHA() == "" {
		return commit, nil, &LoadError{Path: manifestPath, Cause: fmt.Errorf("the commit has no Git tree")}
	}
	loader := gitConfigurationLoader{client: client, owner: owner, name: name, root: gitCommit.GetTree().GetSHA(), trees: map[string]*gh.Tree{}, remainingBytes: maxConfigurationBundleBytes}
	bundle, err := loadConfigurationBundle(ctx, manifestPath, loader.read)
	return commit, bundle, err
}

func loadConfigurationBundle(ctx context.Context, manifestPath string, read func(context.Context, string) (string, error)) (*Bundle, error) {
	manifest, err := read(ctx, manifestPath)
	if err != nil {
		return nil, err
	}
	references, err := ManifestReferences(manifest, manifestPath)
	if err != nil {
		return nil, manifestLoadError(manifestPath, err)
	}
	if len(references) > maxConfigurationReferences {
		return nil, &LoadError{Path: manifestPath, Cause: fmt.Errorf("the manifest references more than %d automation files", maxConfigurationReferences)}
	}
	bundle := &Bundle{ManifestPath: manifestPath, Files: []File{{Path: manifestPath, Content: manifest}}}
	for _, reference := range references {
		content, err := read(ctx, reference)
		if err != nil {
			return nil, err
		}
		bundle.Files = append(bundle.Files, File{Path: reference, Content: content})
	}
	return bundle, nil
}

type gitConfigurationLoader struct {
	client         *gh.Client
	owner          string
	name           string
	root           string
	trees          map[string]*gh.Tree
	remainingBytes int64
}

func (l *gitConfigurationLoader) read(ctx context.Context, filePath string) (string, error) {
	treeID := l.root
	parts := strings.Split(filePath, "/")
	for index, part := range parts {
		tree, err := l.readTree(ctx, treeID, filePath)
		if err != nil {
			return "", err
		}
		entry := findGitTreeEntry(tree, part)
		if entry == nil {
			return "", &LoadError{Path: filePath, Cause: fmt.Errorf("the configured file is missing from the commit")}
		}
		if index != len(parts)-1 {
			if entry.GetMode() != "040000" || entry.GetType() != "tree" {
				return "", &LoadError{Path: filePath, Cause: fmt.Errorf("parent directories must be Git trees without symbolic links or submodules")}
			}
			treeID = entry.GetSHA()
			continue
		}
		if entry.GetType() != "blob" || entry.GetMode() != "100644" && entry.GetMode() != "100755" {
			return "", &LoadError{Path: filePath, Cause: fmt.Errorf("use a regular file without symbolic links or submodules")}
		}
		if entry.Size == nil || entry.GetSize() < 0 {
			return "", &LoadError{Path: filePath, Cause: fmt.Errorf("the Git tree entry has no valid file size")}
		}
		declaredBytes := int64(entry.GetSize())
		if declaredBytes > maxConfigurationFileBytes {
			return "", &LoadError{Path: filePath, Cause: fmt.Errorf("the YAML file exceeds the 1 MiB file limit")}
		}
		if declaredBytes > l.remainingBytes {
			return "", &LoadError{Path: filePath, Cause: fmt.Errorf("the selected YAML files exceed the 8 MiB bundle limit")}
		}
		blob, err := l.readBlob(ctx, filePath, entry.GetSHA(), declaredBytes)
		if err != nil {
			return "", err
		}
		if blob.GetEncoding() != "base64" {
			return "", &LoadError{Path: filePath, Cause: fmt.Errorf("the Git blob has an unsupported encoding")}
		}
		if blob.Size != nil && int64(blob.GetSize()) != declaredBytes {
			return "", &LoadError{Path: filePath, Cause: fmt.Errorf("the Git blob size does not match its tree entry")}
		}
		encodedBytes, maxEncodedBytes := 0, base64.StdEncoding.EncodedLen(int(declaredBytes))
		for _, character := range blob.GetContent() {
			if character == '\r' || character == '\n' {
				continue
			}
			encodedBytes++
			if encodedBytes > maxEncodedBytes {
				return "", &LoadError{Path: filePath, Cause: fmt.Errorf("the encoded Git blob exceeds its declared file size")}
			}
		}
		decoder := base64.NewDecoder(base64.StdEncoding, strings.NewReader(blob.GetContent()))
		content, err := io.ReadAll(io.LimitReader(decoder, declaredBytes+1))
		if err != nil {
			return "", &LoadError{Path: filePath, Cause: fmt.Errorf("the Git blob has invalid base64 content: %w", err)}
		}
		if int64(len(content)) != declaredBytes {
			return "", &LoadError{Path: filePath, Cause: fmt.Errorf("the decoded Git blob size does not match its tree entry")}
		}
		l.remainingBytes -= declaredBytes
		return string(content), nil
	}
	return "", &LoadError{Path: filePath, Cause: fmt.Errorf("select a regular YAML file")}
}

func (l *gitConfigurationLoader) readTree(ctx context.Context, treeID, filePath string) (*gh.Tree, error) {
	if tree, exists := l.trees[treeID]; exists {
		return tree, nil
	}
	tree, _, err := l.client.Git.GetTree(ctx, l.owner, l.name, treeID, false)
	if err != nil {
		return nil, err
	}
	if tree.GetTruncated() {
		return nil, &LoadError{Path: filePath, Cause: fmt.Errorf("the Git tree is incomplete")}
	}
	l.trees[treeID] = tree
	return tree, nil
}

func findGitTreeEntry(tree *gh.Tree, name string) *gh.TreeEntry {
	for _, entry := range tree.Entries {
		if entry.GetPath() == name {
			return entry
		}
	}
	return nil
}

func (l *gitConfigurationLoader) readBlob(ctx context.Context, filePath, sha string, declaredBytes int64) (*gh.Blob, error) {
	request, err := l.client.NewRequest("GET", fmt.Sprintf("repos/%s/%s/git/blobs/%s", l.owner, l.name, sha), nil)
	if err != nil {
		return nil, err
	}
	response, err := l.client.BareDo(ctx, request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	// Allow JSON metadata and escaped line breaks without buffering an unbounded response.
	responseLimit := int64(2*base64.StdEncoding.EncodedLen(int(declaredBytes)) + 4096)
	content, err := io.ReadAll(io.LimitReader(response.Body, responseLimit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(content)) > responseLimit {
		return nil, &LoadError{Path: filePath, Cause: fmt.Errorf("the Git blob response exceeds its declared file size")}
	}
	var blob gh.Blob
	if err := json.Unmarshal(content, &blob); err != nil {
		return nil, &LoadError{Path: filePath, Cause: fmt.Errorf("the Git blob response is invalid: %w", err)}
	}
	return &blob, nil
}

// yaml.v3 exposes parser locations in its error text. Semantic plan diagnostics
// use YAML nodes directly; discovery preserves the locations available here.
var manifestYAMLLocation = regexp.MustCompile(`(?:yaml:|\n|\()\s*line (\d+)(?:, column (\d+))?`)

func manifestLoadError(manifestPath string, cause error) *LoadError {
	diagnostic := &LoadError{Path: manifestPath, Cause: cause}
	location := manifestYAMLLocation.FindStringSubmatch(cause.Error())
	if len(location) == 0 {
		return diagnostic
	}
	line, _ := strconv.ParseInt(location[1], 10, 32)
	diagnostic.Line = int32(line)
	if location[2] != "" {
		column, _ := strconv.ParseInt(location[2], 10, 32)
		diagnostic.Column = int32(column)
	}
	return diagnostic
}

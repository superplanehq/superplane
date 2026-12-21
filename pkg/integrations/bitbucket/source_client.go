package bitbucket

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// SourceEntry describes a file or directory at an immutable revision.
type SourceEntry struct {
	Type       string   `json:"type"`
	Path       string   `json:"path"`
	Size       *int64   `json:"size"`
	Attributes []string `json:"attributes"`
	Commit     struct {
		Hash string `json:"hash"`
	} `json:"commit"`
}

func (c *Client) ResolveBranch(ctx context.Context, repository, branch string) (string, error) {
	path, err := repositoryPath(repository)
	if err != nil {
		return "", err
	}
	endpoint := fmt.Sprintf("%s/repositories/%s/refs/branches/%s", baseURL, path, url.PathEscape(branch))
	body, err := c.readSourceResponse(ctx, endpoint, 64<<10)
	if err != nil {
		return "", err
	}
	var response struct {
		Target struct {
			Hash string `json:"hash"`
		} `json:"target"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return "", err
	}
	return response.Target.Hash, nil
}

func (c *Client) ListBranchNames(ctx context.Context, repository string) ([]string, error) {
	path, err := repositoryPath(repository)
	if err != nil {
		return nil, err
	}
	branchURL, err := url.Parse(fmt.Sprintf("%s/repositories/%s/refs/branches", baseURL, path))
	if err != nil {
		return nil, err
	}
	endpoint := branchURL.String() + "?pagelen=100"
	var branches []string
	for endpoint != "" {
		body, err := c.readSourceResponse(ctx, endpoint, 1<<20)
		if err != nil {
			return nil, err
		}
		var page struct {
			Values []Branch `json:"values"`
			Next   string   `json:"next"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return nil, err
		}
		for _, branch := range page.Values {
			branches = append(branches, branch.Name)
		}
		if page.Next == "" {
			break
		}
		next, err := url.Parse(page.Next)
		if err != nil || next.Scheme != "https" || next.Host != branchURL.Host || next.User != nil || next.Path != branchURL.Path {
			return nil, fmt.Errorf("invalid Bitbucket branches pagination URL")
		}
		endpoint = next.String()
	}
	return branches, nil
}

func sourceEndpoint(repository, commit, filePath string) (string, error) {
	path, err := repositoryPath(repository)
	if err != nil {
		return "", err
	}
	parts := strings.Split(filePath, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return fmt.Sprintf("%s/repositories/%s/src/%s/%s", baseURL, path, url.PathEscape(commit), strings.Join(parts, "/")), nil
}

func (c *Client) GetSourceMetadata(ctx context.Context, repository, commit, filePath string) (*SourceEntry, error) {
	endpoint, err := sourceEndpoint(repository, commit, filePath)
	if err != nil {
		return nil, err
	}
	body, err := c.readSourceResponse(ctx, endpoint+"?format=meta", 64<<10)
	if err != nil {
		return nil, err
	}
	var entry SourceEntry
	if err := json.Unmarshal(body, &entry); err != nil {
		return nil, err
	}
	return &entry, nil
}

func (c *Client) ReadSourceFile(ctx context.Context, repository, commit, filePath string, limit int64) ([]byte, error) {
	endpoint, err := sourceEndpoint(repository, commit, filePath)
	if err != nil {
		return nil, err
	}
	return c.readSourceResponse(ctx, endpoint, limit)
}

var ErrSourceResponseTooLarge = errors.New("Bitbucket source response exceeds its size limit")

func (c *Client) readSourceResponse(ctx context.Context, endpoint string, limit int64) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	c.setAuthHeaders(request)
	response, err := c.HTTP.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, &APIError{StatusCode: response.StatusCode, Message: fmt.Sprintf("Bitbucket returned status %d", response.StatusCode)}
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, ErrSourceResponseTooLarge
	}
	return body, nil
}

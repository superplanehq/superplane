package gitlab

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const (
	maxProjectPage     = 1000000
	maxRunnerJSONBytes = 2 * 1024 * 1024
	maxJobLogBytes     = 128 * 1024
	maxJobArchiveBytes = 512 * 1024
)

type MergeRequestDiff struct {
	OldPath     string `json:"old_path"`
	NewPath     string `json:"new_path"`
	Diff        string `json:"diff"`
	NewFile     bool   `json:"new_file"`
	RenamedFile bool   `json:"renamed_file"`
	DeletedFile bool   `json:"deleted_file"`
	Collapsed   bool   `json:"collapsed"`
	TooLarge    bool   `json:"too_large"`
}

type MergeRequestDiscussion struct {
	ID             string `json:"id"`
	IndividualNote bool   `json:"individual_note"`
	Notes          []Note `json:"notes"`
}

type Job struct {
	ID            int             `json:"id"`
	Status        string          `json:"status"`
	Name          string          `json:"name"`
	Stage         string          `json:"stage"`
	Ref           string          `json:"ref"`
	WebURL        string          `json:"web_url"`
	Pipeline      *CommitPipeline `json:"pipeline,omitempty"`
	FailureReason string          `json:"failure_reason,omitempty"`
	AllowFailure  bool            `json:"allow_failure"`
}

type projectPage[T any] struct {
	Items    []T `json:"items"`
	NextPage int `json:"nextPage,omitempty"`
}

type jobLog struct {
	Content   string `json:"content"`
	Truncated bool   `json:"truncated"`
}

type jobArchive struct {
	Base64 string `json:"base64"`
	Bytes  int    `json:"bytes"`
}

func (c *Client) projectRequest(ctx context.Context, method, project string, query url.Values, path ...string) (*http.Response, error) {
	endpoint := c.baseURL + "/api/" + apiVersion + "/projects/" + url.PathEscape(project)
	for _, segment := range path {
		endpoint += "/" + url.PathEscape(segment)
	}
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("GitLab project request failed with status %d", resp.StatusCode)
	}
	return resp, nil
}

func readBounded(body io.Reader, limit int) ([]byte, bool, error) {
	content, err := io.ReadAll(io.LimitReader(body, int64(limit)+1))
	if len(content) > limit {
		return content[:limit], true, err
	}
	return content, false, err
}

func decodeProjectResponse(resp *http.Response, result any) error {
	defer resp.Body.Close()
	content, tooLarge, err := readBounded(resp.Body, maxRunnerJSONBytes)
	if err != nil {
		return err
	}
	if tooLarge {
		return fmt.Errorf("GitLab response exceeds the 2 MiB limit")
	}
	if err := json.Unmarshal(content, result); err != nil {
		return fmt.Errorf("GitLab did not return a valid result")
	}
	return nil
}

func fetchProjectResult[T any](ctx context.Context, client *Client, method, project string, path ...string) (*T, error) {
	resp, err := client.projectRequest(ctx, method, project, nil, path...)
	if err != nil {
		return nil, err
	}
	var result *T
	if err := decodeProjectResponse(resp, &result); err != nil {
		return nil, err
	}
	if result == nil {
		return nil, fmt.Errorf("GitLab did not return a result")
	}
	return result, nil
}

func fetchProjectPage[T any](ctx context.Context, client *Client, project string, query url.Values, path ...string) (projectPage[T], error) {
	result := projectPage[T]{Items: []T{}}
	resp, err := client.projectRequest(ctx, http.MethodGet, project, query, path...)
	if err != nil {
		return result, err
	}
	if err := decodeProjectResponse(resp, &result.Items); err != nil {
		return result, err
	}
	if result.Items == nil {
		return result, fmt.Errorf("GitLab did not return a result list")
	}
	current, _ := strconv.Atoi(query.Get("page"))
	if next := nextProjectPage(resp.Header); next > current && next <= maxProjectPage {
		result.NextPage = next
	}
	return result, nil
}

func nextProjectPage(headers http.Header) int {
	if next, err := strconv.Atoi(headers.Get("X-Next-Page")); err == nil {
		return next
	}
	for _, link := range headers.Values("Link") {
		for _, part := range strings.Split(link, ",") {
			target, relation, ok := strings.Cut(strings.TrimSpace(part), ">;")
			if !ok || strings.TrimSpace(relation) != `rel="next"` {
				continue
			}
			// Use only the page number. Never follow a provider-supplied list URL.
			if parsed, err := url.Parse(strings.TrimPrefix(target, "<")); err == nil {
				next, _ := strconv.Atoi(parsed.Query().Get("page"))
				return next
			}
		}
	}
	return 0
}

func (c *Client) getJobLogs(ctx context.Context, project, jobID string) (jobLog, error) {
	resp, err := c.projectRequest(ctx, http.MethodGet, project, nil, "jobs", jobID, "trace")
	if err != nil {
		return jobLog{}, err
	}
	defer resp.Body.Close()
	content, truncated, err := readBounded(resp.Body, maxJobLogBytes)
	return jobLog{Content: strings.ToValidUTF8(string(content), "\uFFFD"), Truncated: truncated}, err
}

func (c *Client) getJobArtifacts(ctx context.Context, project, jobID string) (jobArchive, error) {
	resp, err := c.projectRequest(ctx, http.MethodGet, project, nil, "jobs", jobID, "artifacts")
	if err != nil {
		return jobArchive{}, err
	}
	defer resp.Body.Close()
	content, tooLarge, err := readBounded(resp.Body, maxJobArchiveBytes)
	if err != nil {
		return jobArchive{}, err
	}
	if tooLarge {
		return jobArchive{}, fmt.Errorf("GitLab artifact archive exceeds the 512 KiB limit")
	}
	return jobArchive{Base64: base64.StdEncoding.EncodeToString(content), Bytes: len(content)}, nil
}

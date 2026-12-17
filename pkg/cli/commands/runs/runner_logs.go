package runs

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	logCursorHeader    = "X-SuperPlane-Log-Cursor"
	logStateHeader     = "X-SuperPlane-Log-State"
	logResetHeader     = "X-SuperPlane-Log-Reset"
	logURLHeader       = "X-SuperPlane-Log-URL"
	logNotReadyCode    = "live_log_session_not_ready"
	maxAttemptLogBytes = 32 << 20
)

type runnerLogReader struct {
	endpoint string
	client   *http.Client
	headers  map[string]string
}

func (r runnerLogReader) read(ctx context.Context, execution string) (string, string, error) {
	id, err := uuid.Parse(execution)
	if err != nil {
		return "", "error", fmt.Errorf("server returned an invalid execution ID")
	}
	endpoint := r.endpoint + "/" + id.String() + "/runner-logs"
	var logs strings.Builder
	cursor := ""
	resets, waits := 0, 0
	for {
		page, err := r.fetch(ctx, endpoint, cursor, maxAttemptLogBytes-logs.Len())
		if err != nil {
			return logs.String(), "error", err
		}
		switch page.status {
		case "reset":
			resets++
			if resets > 2 || cursor == "" {
				return logs.String(), "error", fmt.Errorf("runner log cursor did not recover")
			}
			logs.Reset()
			cursor = ""
			continue
		case "not-ready":
			if waits == 3 {
				return logs.String(), page.status, nil
			}
			select {
			case <-ctx.Done():
				return logs.String(), "error", ctx.Err()
			case <-time.After(250 * time.Millisecond << waits):
			}
			waits++
			continue
		case "missing", "not-runner":
			return logs.String(), page.status, nil
		}
		logs.WriteString(page.content)
		if page.archived || page.content == "" || page.cursor == "" || page.cursor == cursor {
			if logs.Len() == 0 {
				return "", "empty", nil
			}
			return logs.String(), "available", nil
		}
		cursor = page.cursor
	}
}

type logPage struct {
	content, cursor, status string
	archived                bool
}

func (r runnerLogReader) fetch(ctx context.Context, endpoint, cursor string, limit int) (logPage, error) {
	if cursor != "" {
		endpoint += "?" + url.Values{"after": {cursor}}.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return logPage{}, fmt.Errorf("invalid runner log endpoint")
	}
	for key, value := range r.headers {
		req.Header.Set(key, value)
	}
	req.Header.Set("Accept", "application/x-ndjson")
	// #nosec G704 -- endpoint uses the configured SuperPlane URL and recorded UUIDs.
	response, err := r.client.Do(req)
	if err != nil {
		return logPage{}, fmt.Errorf("could not contact the runner log endpoint")
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusConflict:
		if response.Header.Get(logResetHeader) == "true" {
			return logPage{status: "reset"}, nil
		}
	case http.StatusNotFound:
		if response.Header.Get("X-SuperPlane-Error-Code") == logNotReadyCode {
			return logPage{status: "not-ready"}, nil
		}
		return logPage{status: "missing"}, nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return logPage{}, fmt.Errorf("runner log access denied (HTTP %d)", response.StatusCode)
	case http.StatusBadRequest:
		if cursor == "" {
			body, _ := io.ReadAll(io.LimitReader(response.Body, 1024))
			if strings.TrimSpace(string(body)) == "Live logs are only available for Runner components" {
				return logPage{status: "not-runner"}, nil
			}
		}
	case http.StatusOK, http.StatusNoContent:
		page := logPage{cursor: response.Header.Get(logCursorHeader), archived: response.Header.Get(logStateHeader) == "archived"}
		if signedURL := response.Header.Get(logURLHeader); signedURL != "" {
			page.content, err = fetchLogArchive(ctx, signedURL, limit)
			page.archived = true
			return page, err
		}
		page.content, err = readLogContent(response.Body, limit)
		return page, err
	}
	return logPage{}, fmt.Errorf("runner log request failed (HTTP %d)", response.StatusCode)
}

func fetchLogArchive(ctx context.Context, signedURL string, limit int) (string, error) {
	target, err := url.Parse(signedURL)
	if err != nil || target.Hostname() == "" || target.User != nil || (target.Scheme != "https" && target.Scheme != "http") {
		return "", fmt.Errorf("server returned an invalid log archive URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return "", fmt.Errorf("invalid log archive request")
	}
	// Do not reuse the API client, its headers, cookies, or redirect policy.
	client := http.Client{Timeout: runnerLogRequestTimeout, CheckRedirect: rejectLogRedirect}
	// #nosec G704 -- the authorized endpoint provides a signed archive URL.
	response, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("could not download the log archive")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("log archive request failed (HTTP %d)", response.StatusCode)
	}
	return readLogContent(response.Body, limit)
}

func readLogContent(body io.Reader, limit int) (string, error) {
	buffer := bufio.NewReader(body)
	var source io.Reader = buffer
	if header, _ := buffer.Peek(2); len(header) == 2 && header[0] == 0x1f && header[1] == 0x8b {
		archive, err := gzip.NewReader(buffer)
		if err != nil {
			return "", fmt.Errorf("could not open compressed logs")
		}
		defer archive.Close()
		source = archive
	}
	content, err := io.ReadAll(io.LimitReader(source, int64(limit)+1))
	if err != nil {
		return "", fmt.Errorf("could not read runner log content")
	}
	if len(content) > limit {
		return "", fmt.Errorf("runner logs exceed %d MiB for one attempt", maxAttemptLogBytes>>20)
	}
	return string(content), nil
}

func writeLogRecords(w io.Writer, logs string) error {
	commands := map[int]string{}
	for line := range strings.SplitSeq(strings.TrimSuffix(logs, "\n"), "\n") {
		var record struct {
			Type, Text, Message, Status string
			Index                       int
		}
		if json.Unmarshal([]byte(line), &record) == nil {
			switch record.Type {
			case "line":
				line = record.Text
			case "error":
				line = record.Message
			case "cmd_start":
				commands[record.Index] = record.Text
				line = "-- " + record.Text + " --"
			case "cmd_end":
				if label := commands[record.Index]; label != "" {
					line = label + ": " + record.Status
				}
			case "ping":
				continue
			}
		}
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}

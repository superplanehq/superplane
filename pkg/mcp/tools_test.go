package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListToolsKeepsHeaderCredentialsOnHTTPSOrigin(t *testing.T) {
	for _, test := range []struct {
		name, method, destination, userinfo string
		wantError                           bool
	}{
		{"same origin", "initialize", "", "", false},
		{"same origin with userinfo", "initialize", "", "demo:dummy-password@", false},
		{"initialize changes host", "initialize", "https://other.example/mcp/", "demo:dummy-password@", true},
		{"notification changes port", "notifications/initialized", "https://service.example:8443/mcp/", "", false},
		{"next page changes scheme", "tools/list", "http://service.example:443/mcp/", "", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			endpoint := "https://" + test.userinfo + "service.example/mcp"
			canonical := "https://service.example:443/mcp/"
			canonicalLocation := canonical
			if test.userinfo != "" {
				canonical = endpoint + "/"
				canonicalLocation = "/mcp/"
			}
			var reachedCanonical bool
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				defer req.Body.Close()
				requestURL := req.URL.String()
				require.Contains(t, []string{endpoint, canonical}, requestURL, "request left the configured origin")
				assert.Equal(t, "dummy-key", req.Header.Get("X-MCP-Key"))
				if test.userinfo != "" {
					user, password, ok := req.BasicAuth()
					assert.True(t, ok)
					assert.Equal(t, "demo", user)
					assert.Equal(t, "dummy-password", password)
				}
				reachedCanonical = reachedCanonical || requestURL == canonical

				var payload struct {
					Method string `json:"method"`
					Params struct {
						Cursor string `json:"cursor"`
					} `json:"params"`
				}
				require.NoError(t, json.NewDecoder(req.Body).Decode(&payload))
				if payload.Method == test.method && (test.method != "tools/list" || payload.Params.Cursor == "next") {
					location := canonicalLocation
					if requestURL == canonical {
						location = test.destination
					}
					if location != "" {
						return &http.Response{StatusCode: http.StatusTemporaryRedirect, Body: http.NoBody, Header: http.Header{"Location": {location}}}, nil
					}
				}

				body := `{"jsonrpc":"2.0","result":{}}`
				if payload.Method == "tools/list" {
					body = `{"jsonrpc":"2.0","result":{"tools":[{"name":"search"}],"nextCursor":"next"}}`
					if payload.Params.Cursor != "" {
						body = `{"jsonrpc":"2.0","result":{"tools":[{"name":"read"}]}}`
					}
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}

			tools, err := ListTools(t.Context(), client, endpoint, map[string]string{"X-MCP-Key": "dummy-key"})
			assert.True(t, reachedCanonical, "expected discovery to follow the same-origin redirect")
			if test.wantError {
				require.ErrorContains(t, err, "HTTP 307")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, []Tool{{Name: "search"}, {Name: "read"}}, tools)
		})
	}
}

func TestListToolsRejectsHTTPBeforeSendingHeaderCredentials(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		t.Fatalf("unexpected request to %s", req.URL)
		return nil, nil
	})}
	_, err := ListTools(t.Context(), client, "http://service.example/mcp", map[string]string{"X-MCP-Key": "dummy-key"})
	require.Error(t, err)
}

func TestOAuthToolListingKeepsRedirectsWithinResource(t *testing.T) {
	const origin = "https://service.example"
	const query = "?tenant=a"
	for _, test := range []struct {
		name, destination string
		status            int
		allowed           bool
	}{
		{"canonical path", "/mcp/" + query, http.StatusTemporaryRedirect, true},
		{"descendant path", "/mcp/tools" + query, http.StatusPermanentRedirect, true},
		{"sibling path", "/other" + query, http.StatusTemporaryRedirect, false},
		{"different query", "/mcp/?tenant=b", http.StatusPermanentRedirect, false},
		{"different port", "https://service.example:8443/mcp/" + query, http.StatusTemporaryRedirect, false},
		{"downgrade", "http://service.example/mcp/" + query, http.StatusTemporaryRedirect, false},
		{"changes method", "/mcp/" + query, http.StatusFound, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			endpoint := origin + "/mcp" + query
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				assert.Equal(t, http.MethodPost, req.Method)
				assert.Equal(t, "Bearer dummy-token", req.Header.Get("Authorization"))
				if req.URL.String() == endpoint {
					return &http.Response{StatusCode: test.status, Body: http.NoBody, Header: http.Header{"Location": {test.destination}}}, nil
				}
				require.True(t, test.allowed, "unexpected request to %s", req.URL)
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","result":{"tools":[{"name":"search"}]}}`))}, nil
			})}
			tools, err := ListOAuthTools(t.Context(), client, endpoint, endpoint, map[string]string{"Authorization": "Bearer dummy-token"})
			if !test.allowed {
				require.ErrorContains(t, err, "HTTP "+strconv.Itoa(test.status))
				return
			}
			require.NoError(t, err)
			require.Len(t, tools, 1)
			assert.Equal(t, "search", tools[0].Name)
		})
	}
}

func TestListToolsReturnsJSONTools(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "application/json, text/event-stream", r.Header.Get("Accept"))
		assert.Equal(t, "Bearer secret", r.Header.Get("Authorization"))

		var payload rpcRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		switch payload.Method {
		case "initialize":
			w.Header().Set(mcpSessionHeader, "session-1")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"result": map[string]any{
					"protocolVersion": mcpProtocolVersion,
					"capabilities":    map[string]any{"tools": map[string]any{}},
					"serverInfo":      map[string]any{"name": "example"},
				},
			})
		case "notifications/initialized":
			assert.Equal(t, "session-1", r.Header.Get(mcpSessionHeader))
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			assert.Equal(t, "session-1", r.Header.Get(mcpSessionHeader))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      2,
				"result": map[string]any{
					"tools": []map[string]any{
						{"name": "search", "description": "Search the catalog.", "annotations": map[string]any{"readOnlyHint": true}},
						{"name": "create_issue", "description": "Create an issue."},
					},
				},
			})
		default:
			t.Fatalf("unexpected method %s", payload.Method)
		}
	}))
	t.Cleanup(server.Close)

	tools, err := ListTools(context.Background(), server.Client(), server.URL, map[string]string{
		"Authorization": "Bearer secret",
	})
	require.NoError(t, err)
	require.Equal(t, []Tool{
		{Name: "search", Description: "Search the catalog.", ReadOnly: true},
		{Name: "create_issue", Description: "Create an issue."},
	}, tools)
}

func TestListToolsReadsSSEPayload(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var payload rpcRequest
		require.NoError(t, json.Unmarshal(body, &payload))
		w.Header().Set("Content-Type", "text/event-stream")
		switch payload.Method {
		case "initialize":
			_, _ = io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}\n\n")
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_, _ = io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"tools\":[{\"name\":\"ping\",\"description\":\"Ping the server.\"}]}}\n\n")
		default:
			t.Fatalf("unexpected method %s", payload.Method)
		}
	}))
	t.Cleanup(server.Close)

	tools, err := ListTools(context.Background(), server.Client(), server.URL, nil)
	require.NoError(t, err)
	require.Equal(t, []Tool{{Name: "ping", Description: "Ping the server."}}, tools)
}

func TestListToolsReturnsEmptyList(t *testing.T) {
	server := httptest.NewServer(jsonRPCToolsHandler(t, []map[string]any{}))
	t.Cleanup(server.Close)

	tools, err := ListTools(context.Background(), server.Client(), server.URL, nil)
	require.NoError(t, err)
	assert.Empty(t, tools)
}

func TestListToolsRejectsNonJSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "<html>not json</html>")
	}))
	t.Cleanup(server.Close)

	_, err := ListTools(context.Background(), server.Client(), server.URL, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the MCP server did not return JSON")
}

func TestListToolsReadsMultilineSSEPayload(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var payload rpcRequest
		require.NoError(t, json.Unmarshal(body, &payload))
		w.Header().Set("Content-Type", "text/event-stream")
		switch payload.Method {
		case "initialize":
			_, _ = io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}\n\n")
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_, _ = io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":2,\ndata: \"result\":{\"tools\":[{\"name\":\"ping\",\"description\":\"Ping the server.\"}]}}\n\n")
		default:
			t.Fatalf("unexpected method %s", payload.Method)
		}
	}))
	t.Cleanup(server.Close)

	tools, err := ListTools(context.Background(), server.Client(), server.URL, nil)
	require.NoError(t, err)
	require.Equal(t, []Tool{{Name: "ping", Description: "Ping the server."}}, tools)
}

func TestListToolsReturnsBeforeSSEStreamEnds(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var payload rpcRequest
		require.NoError(t, json.Unmarshal(body, &payload))
		switch payload.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{}})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			flusher, ok := w.(http.Flusher)
			require.True(t, ok)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"tools\":[{\"name\":\"ping\",\"description\":\"Ping the server.\"}]}}\n\n")
			flusher.Flush()
			<-r.Context().Done()
		default:
			t.Fatalf("unexpected method %s", payload.Method)
		}
	}))
	t.Cleanup(server.Close)

	tools, err := ListTools(context.Background(), server.Client(), server.URL, nil)
	require.NoError(t, err)
	require.Equal(t, []Tool{{Name: "ping", Description: "Ping the server."}}, tools)
}

func TestListToolsSkipsSSENotifications(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var payload rpcRequest
		require.NoError(t, json.Unmarshal(body, &payload))
		w.Header().Set("Content-Type", "text/event-stream")
		switch payload.Method {
		case "initialize":
			_, _ = io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}\n\n")
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_, _ = io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\n")
			_, _ = io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"tools\":[{\"name\":\"ping\",\"description\":\"Ping the server.\"}]}}\n\n")
		default:
			t.Fatalf("unexpected method %s", payload.Method)
		}
	}))
	t.Cleanup(server.Close)

	tools, err := ListTools(context.Background(), server.Client(), server.URL, nil)
	require.NoError(t, err)
	require.Equal(t, []Tool{{Name: "ping", Description: "Ping the server."}}, tools)
}

func TestListToolsFollowsNextCursor(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Method string `json:"method"`
			Params struct {
				Cursor string `json:"cursor"`
			} `json:"params"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		switch payload.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{}})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			if payload.Params.Cursor == "" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      2,
					"result": map[string]any{
						"tools":      []map[string]any{{"name": "search", "description": "Search the catalog."}},
						"nextCursor": "page-2",
					},
				})
				return
			}
			assert.Equal(t, "page-2", payload.Params.Cursor)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      3,
				"result": map[string]any{
					"tools": []map[string]any{{"name": "create_issue", "description": "Create an issue."}},
				},
			})
		default:
			t.Fatalf("unexpected method %s", payload.Method)
		}
	}))
	t.Cleanup(server.Close)

	tools, err := ListTools(context.Background(), server.Client(), server.URL, nil)
	require.NoError(t, err)
	require.Equal(t, []Tool{
		{Name: "search", Description: "Search the catalog."},
		{Name: "create_issue", Description: "Create an issue."},
	}, tools)
}

func jsonRPCToolsHandler(t *testing.T, tools []map[string]any) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload rpcRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		switch payload.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{}})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      2,
				"result":  map[string]any{"tools": tools},
			})
		default:
			t.Fatalf("unexpected method %s", payload.Method)
		}
	})
}

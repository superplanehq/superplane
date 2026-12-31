package runnerapi

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"time"

	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	claudeMessagesMaxBodyBytes = 32 * 1024 * 1024
	claudeRunRecheckInterval   = time.Second
	claudeRunLookupTimeout     = time.Second
	claudeRunAuthorizationTTL  = 3 * time.Second
)

func (s *Server) registerClaudeSubscriptionRoutes(transport http.RoundTripper) {
	for _, path := range []string{"/v1/messages", "/v1/messages/count_tokens"} {
		s.router.HandleFunc(api.ClaudeSubscriptionPath+path, s.claudeSubscriptionMessages(path, transport)).Methods(http.MethodPost)
	}
	s.router.HandleFunc(api.ClaudeSubscriptionPath+"/usage", s.handleRunnerClaudeSubscriptionUsage).Methods(http.MethodPost)
}

func (s *Server) claudeSubscriptionMessages(path string, transport http.RoundTripper) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scope, ok := s.authenticateClaudeProxy(w, r)
		if !ok {
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		model, ok := readClaudeRequestModel(w, r)
		if !ok {
			return
		}
		var token []byte
		var task *models.RunnerTask
		var checkedAt time.Time
		err := database.DB(r.Context()).Transaction(func(tx *gorm.DB) error {
			checkedAt = time.Now()
			connection, activeTask, err := requireClaudeRunConnection(tx, scope, model)
			if err != nil {
				return err
			}
			task = activeTask
			token, err = s.encryptor.Decrypt(r.Context(), connection.TokenCiphertext, []byte(connection.ID.String()))
			return err
		})
		if err != nil {
			if errors.Is(err, models.ErrSubscriptionModelUnavailable) {
				http.Error(w, "The workspace does not allow this Claude model", http.StatusForbidden)
				return
			}
			writeClaudeRunError(w, err)
			return
		}
		if !runneraction.ValidClaudeOAuthToken(string(token)) {
			http.Error(w, "The Claude subscription token is unavailable", http.StatusConflict)
			return
		}
		if task.StartedAt == nil {
			writeClaudeRunError(w, models.ErrClaudeConnectionStale)
			return
		}
		payload, err := s.encryptor.Decrypt(r.Context(), task.PayloadCiphertext, []byte(task.ID.String()))
		var spec api.TaskPayload
		if err != nil || json.Unmarshal(payload, &spec) != nil {
			http.Error(w, "Claude subscription request failed", http.StatusInternalServerError)
			return
		}
		execution, stopExecution := context.WithDeadline(r.Context(), runnerTaskExecutionDeadline(*task.StartedAt, spec))
		defer stopExecution()
		if execution.Err() != nil {
			writeClaudeRunError(w, models.ErrClaudeConnectionStale)
			return
		}
		ctx, cancel := claudeRunAuthorizationContext(execution, scope, checkedAt)
		defer cancel()
		controller := http.NewResponseController(w)
		writeDeadlineApplied := make(chan struct{})
		stopWriteDeadline := context.AfterFunc(ctx, func() {
			_ = controller.SetWriteDeadline(time.Now())
			close(writeDeadlineApplied)
		})
		defer func() {
			// The callback must not touch the response after the handler returns.
			if !stopWriteDeadline() {
				<-writeDeadlineApplied
			}
		}()
		r = r.WithContext(ctx)
		proxy := httputil.ReverseProxy{
			Transport: transport,
			Rewrite: func(request *httputil.ProxyRequest) {
				request.Out.URL = &url.URL{Scheme: "https", Host: "api.anthropic.com", Path: path}
				if request.In.URL.Query().Get("beta") == "true" {
					request.Out.URL.RawQuery = "beta=true"
				}
				request.Out.Host = request.Out.URL.Host
				request.Out.Header = make(http.Header)
				for _, name := range []string{"Accept", "Content-Type", "User-Agent", "Anthropic-Version", "X-App"} {
					if value := request.In.Header.Get(name); value != "" {
						request.Out.Header.Set(name, value)
					}
				}
				const oauthBeta = "oauth-2025-04-20"
				betas := strings.FieldsFunc(request.In.Header.Get("Anthropic-Beta"), func(char rune) bool { return char == ',' || char == ' ' })
				if !slices.Contains(betas, oauthBeta) {
					betas = append(betas, oauthBeta)
				}
				request.Out.Header.Set("Anthropic-Beta", strings.Join(betas, ","))
				request.Out.Header.Set("Authorization", "Bearer "+string(token))
			},
			ModifyResponse: func(response *http.Response) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				if response.StatusCode >= 300 && response.StatusCode < 400 {
					return errors.New("unexpected redirect from Anthropic")
				}
				if response.StatusCode == http.StatusUnauthorized {
					markClaudeSubscriptionAuthFailure(r, scope)
					const rejected = `{"type":"error","error":{"type":"authentication_error","message":"Claude rejected the subscription token"}}`
					_ = response.Body.Close()
					response.Body = io.NopCloser(strings.NewReader(rejected))
					response.ContentLength = int64(len(rejected))
					response.Header = http.Header{"Content-Type": {"application/json"}}
				}
				for name := range response.Header {
					switch http.CanonicalHeaderKey(name) {
					case "Content-Length", "Content-Type", "Content-Encoding", "Request-Id", "Retry-After":
					default:
						if !strings.HasPrefix(strings.ToLower(name), "anthropic-ratelimit-") {
							response.Header.Del(name)
						}
					}
				}
				response.Trailer = nil
				response.Body = claudeAuthorizedBody{ReadCloser: response.Body, ctx: ctx}
				return nil
			},
			ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
				http.Error(w, "Claude subscription request failed", http.StatusBadGateway)
			},
		}
		proxy.ServeHTTP(w, r)
		// Flush buffered responses while cancellation can still interrupt the write.
		_ = controller.Flush()
	}
}

func claudeRunAuthorizationContext(parent context.Context, scope *runneraction.ClaudeSubscriptionScope, checkedAt time.Time) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	deadline := checkedAt.Add(claudeRunAuthorizationTTL)
	if !time.Now().Before(deadline) {
		cancel()
		return ctx, cancel
	}
	// A blocked lookup must not delay cancellation.
	cutoff := time.AfterFunc(time.Until(deadline), cancel)
	go func() {
		defer cancel()
		defer cutoff.Stop()
		checks := time.NewTimer(time.Until(checkedAt.Add(claudeRunRecheckInterval)))
		defer checks.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-checks.C:
			}
			// Measure freshness from before the reads so lookup latency cannot extend it.
			recheckedAt := time.Now()
			checks.Reset(time.Until(recheckedAt.Add(claudeRunRecheckInterval)))
			err := recheckClaudeRunAuthorization(ctx, scope)
			if !time.Now().Before(deadline) || models.IsPermanentSubscriptionAdmissionError(err) || errors.Is(err, gorm.ErrRecordNotFound) {
				return
			}
			if err != nil {
				continue
			}
			deadline = recheckedAt.Add(claudeRunAuthorizationTTL)
			if !cutoff.Reset(time.Until(deadline)) {
				return
			}
		}
	}()
	return ctx, cancel
}

func recheckClaudeRunAuthorization(ctx context.Context, scope *runneraction.ClaudeSubscriptionScope) error {
	lookup, cancel := context.WithTimeout(ctx, claudeRunLookupTimeout)
	defer cancel()
	tx := database.DB(lookup).Begin()
	if tx.Error != nil {
		return tx.Error
	}
	_, _, err := requireClaudeRunConnection(tx, scope, "")
	// The owner lookup can pin an assignment. A recheck must not persist it.
	rollbackErr := tx.Rollback().Error
	if err != nil {
		return err
	}
	return errors.Join(rollbackErr, lookup.Err())
}

type claudeAuthorizedBody struct {
	io.ReadCloser
	ctx context.Context
}

func (body claudeAuthorizedBody) Read(buf []byte) (int, error) {
	if err := body.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := body.ReadCloser.Read(buf)
	// The transport may return buffered bytes after the request is canceled.
	if canceled := body.ctx.Err(); canceled != nil {
		return 0, canceled
	}
	return n, err
}

func readClaudeRequestModel(w http.ResponseWriter, r *http.Request) (string, bool) {
	if r.ContentLength > claudeMessagesMaxBodyBytes {
		http.Error(w, "Claude request body is too large", http.StatusRequestEntityTooLarge)
		return "", false
	}
	reader := http.MaxBytesReader(w, r.Body, claudeMessagesMaxBodyBytes)
	defer reader.Close()
	body, err := io.ReadAll(reader)
	if err != nil {
		if errors.As(err, new(*http.MaxBytesError)) {
			http.Error(w, "Claude request body is too large", http.StatusRequestEntityTooLarge)
			return "", false
		}
		http.Error(w, "Invalid Claude request body", http.StatusBadRequest)
		return "", false
	}
	var fields map[string]jsontext.Value
	if err := json.Unmarshal(body, &fields); err != nil {
		http.Error(w, "Invalid Claude request body", http.StatusBadRequest)
		return "", false
	}
	for key := range fields {
		if key != "model" && strings.EqualFold(key, "model") {
			http.Error(w, "Invalid Claude request model", http.StatusBadRequest)
			return "", false
		}
	}
	var model string
	if err := json.Unmarshal(fields["model"], &model); err != nil || !models.IsClaudeNativeModelID(model) {
		http.Error(w, "Invalid Claude request model", http.StatusBadRequest)
		return "", false
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	return model, true
}

func (s *Server) authenticateClaudeProxy(w http.ResponseWriter, r *http.Request) (*runneraction.ClaudeSubscriptionScope, bool) {
	token, _ := bearerToken(r)
	scope, err := runneraction.ParseClaudeSubscriptionToken(s.signer, token, runneraction.ClaudeSubscriptionRunPurpose)
	if err != nil {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return nil, false
	}
	return scope, true
}

// requireClaudeRunConnection accepts callbacks only from the running task that owns the lease.
func requireClaudeRunConnection(tx *gorm.DB, scope *runneraction.ClaudeSubscriptionScope, requestedModel string) (*models.FactoryClaudeConnection, *models.RunnerTask, error) {
	task, err := models.FindRunnerTask(tx.Clauses(clause.Locking{Strength: "SHARE"}), scope.TaskID)
	if errors.Is(err, models.ErrRunnerTaskNotFound) {
		return nil, nil, models.ErrClaudeConnectionStale
	}
	if err != nil {
		return nil, nil, err
	}
	if task.OrganizationID != scope.OrganizationID || task.State != models.RunnerTaskStateRunning {
		return nil, nil, models.ErrClaudeConnectionStale
	}
	lease, err := models.FindClaudeRunLease(tx, scope.TaskID)
	if err != nil {
		return nil, nil, err
	}
	if lease == nil || lease.ConnectionID != scope.ConnectionID || lease.CredentialVersion != scope.Generation {
		return nil, nil, models.ErrClaudeConnectionStale
	}
	connection, err := lease.RequireConnection(tx, task, false)
	if err != nil {
		return nil, nil, err
	}
	// Usage and authentication failure callbacks do not send model requests.
	if requestedModel != "" {
		if err := connection.RequireClaudeRequestModel(tx, lease.FactoryID, requestedModel); err != nil {
			return nil, nil, err
		}
	}
	return connection, task, nil
}

// Only an upstream authentication failure can mark this credential version rejected.
func markClaudeSubscriptionAuthFailure(r *http.Request, scope *runneraction.ClaudeSubscriptionScope) {
	db := database.DB(r.Context())
	var marked bool
	err := db.Transaction(func(tx *gorm.DB) error {
		if _, _, err := requireClaudeRunConnection(tx, scope, ""); err != nil {
			return err
		}
		var err error
		marked, err = models.MarkClaudeConnectionReconnectRequired(tx, scope.ConnectionID, scope.Generation, time.Now())
		return err
	})
	if err == nil && marked {
		_ = messages.PublishOrganizationClaudeConnectionUpdated(db, scope.OrganizationID)
	}
}

func writeClaudeRunError(w http.ResponseWriter, err error) {
	var busy *models.CodexConnectionBusyError
	switch {
	case errors.As(err, &busy):
		http.Error(w, "The Claude subscription connection is busy", http.StatusServiceUnavailable)
	case models.IsPermanentSubscriptionAdmissionError(err):
		http.Error(w, "The Claude subscription task is no longer active", http.StatusConflict)
	default:
		http.Error(w, "Claude subscription request failed", http.StatusInternalServerError)
	}
}

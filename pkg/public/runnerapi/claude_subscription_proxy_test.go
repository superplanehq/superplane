package runnerapi

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type claudeProviderTransport func(*http.Request) (*http.Response, error)

func (transport claudeProviderTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return transport(r)
}

const claudeProxyTestProviderToken = "sk-ant-oat01-synthetic-claude-proxy-token"

type claudeRunProxyFixture struct {
	server     *Server
	connection *models.FactoryClaudeConnection
	task       *models.RunnerTask
	factoryID  uuid.UUID
	runID      uuid.UUID
	loginID    uuid.UUID
}

func setupClaudeRunProxy(t *testing.T) claudeRunProxyFixture {
	t.Helper()
	resource := support.Setup(t)
	support.SetHostedDefaultModel(t, "sonnet")
	db := database.DB(t.Context())
	signer := jwt.NewSigner("test-claude-proxy")
	server := &Server{router: mux.NewRouter(), signer: signer, encryptor: resource.Encryptor}
	orgID := resource.Organization.ID
	now := time.Now()
	connection, err := models.FindOrCreateClaudeConnection(db, orgID, resource.User, now)
	require.NoError(t, err)
	loginID := uuid.New()
	_, err = connection.BeginLogin(db, loginID, now)
	require.NoError(t, err)
	sealed, err := resource.Encryptor.Encrypt(t.Context(), []byte(claudeProxyTestProviderToken), []byte(connection.ID.String()))
	require.NoError(t, err)
	require.NoError(t, connection.StoreToken(db, loginID, connection.LoginGeneration, sealed, "", now))
	fleet := models.DefaultInstallationRunnerFleets(models.DefaultRunnerVersion)[0]
	require.NoError(t, fleet.Create(db))
	taskID := uuid.New()
	payload, err := resource.Encryptor.Encrypt(t.Context(), []byte(`{"claude_subscription":true,"execution_timeout_seconds":60}`), []byte(taskID.String()))
	require.NoError(t, err)
	task := &models.RunnerTask{ID: taskID, OrganizationID: orgID, FleetID: fleet.ID, Backend: models.RunnerTaskBackendIntegrated,
		State: models.RunnerTaskStateRunning, PayloadCiphertext: payload, QueuedAt: now, StartedAt: &now}
	require.NoError(t, db.Create(task).Error)
	factory, err := models.CreateFactory(db, orgID, support.RandomName("Claude runs"), "", "")
	require.NoError(t, err)
	runID := support.CreateSubscriptionOwnedRunInWorkspace(t, db, orgID, resource.User, factory.ID, task.ID)
	return claudeRunProxyFixture{
		server: server, connection: connection, task: task,
		factoryID: factory.ID, runID: runID, loginID: loginID,
	}
}

func (f claudeRunProxyFixture) mint(t *testing.T, purpose string, taskID uuid.UUID, generation int64) string {
	t.Helper()
	grant, err := runneraction.MintClaudeSubscriptionToken(f.server.signer, runneraction.ClaudeSubscriptionScope{
		Purpose: purpose, OrganizationID: f.task.OrganizationID, ConnectionID: f.connection.ID, TaskID: taskID, Generation: generation,
	}, time.Minute)
	require.NoError(t, err)
	return grant
}

func (f claudeRunProxyFixture) lockWorkOrder(tx *gorm.DB) error {
	return tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&models.FactoryWorkOrder{}, "source_run_id = ?", f.runID).Error
}

func TestClaudeRunProxiesAndReportsUsageOnlyForItsLease(t *testing.T) {
	f := setupClaudeRunProxy(t)
	db := database.DB(t.Context())
	server, connection, task := f.server, f.connection, f.task
	orgID := task.OrganizationID
	now := time.Now()
	mint := func(purpose string, taskID uuid.UUID, generation int64) string {
		return f.mint(t, purpose, taskID, generation)
	}
	token := mint(runneraction.ClaudeSubscriptionRunPurpose, task.ID, connection.CredentialVersion)
	upstreamStatus := http.StatusOK
	upstreamCalls := 0
	upstreamURL := "https://api.anthropic.com/v1/messages?beta=true"
	server.registerClaudeSubscriptionRoutes(claudeProviderTransport(func(r *http.Request) (*http.Response, error) {
		upstreamCalls++
		assert.Equal(t, upstreamURL, r.URL.String())
		assert.Equal(t, "Bearer "+claudeProxyTestProviderToken, r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("X-Api-Key"))
		body := "event: message_stop\ndata: {}\n\n"
		if upstreamStatus == http.StatusUnauthorized {
			body = "Rejected token: " + claudeProxyTestProviderToken
		}
		return &http.Response{StatusCode: upstreamStatus, Body: io.NopCloser(strings.NewReader(body)), ContentLength: -1,
			Header: http.Header{"Content-Type": {"text/event-stream"}, "Anthropic-Ratelimit-Unified-Status": {"allowed"}, "Set-Cookie": {"private=1"}}}, nil
	}))
	request := func(path, grant, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, api.ClaudeSubscriptionPath+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+grant)
		req.Header.Set("X-Api-Key", "client-key")
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, req)
		return response
	}
	proxy := func(grant string) *httptest.ResponseRecorder {
		return request("/v1/messages?beta=true", grant, `{"model":"claude-sonnet-4-6"}`)
	}
	require.Equal(t, http.StatusUnauthorized, proxy(mint(runneraction.ClaudeSubscriptionLoginPurpose, f.loginID, 1)).Code)
	require.Equal(t, http.StatusConflict, proxy(token).Code)
	assert.Zero(t, upstreamCalls)
	_, err := models.ReserveClaudeRunLease(db, orgID, f.factoryID, f.runID, task.ID, "sonnet", now)
	require.NoError(t, err)
	_, err = connection.Disconnect(db, now)
	require.ErrorIs(t, err, models.ErrClaudeConnectionActive)
	require.Equal(t, http.StatusNotFound, request("/credentials", token, "").Code)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := f.lockWorkOrder(tx); err != nil {
			return err
		}
		assert.Equal(t, http.StatusServiceUnavailable, proxy(token).Code)
		return nil
	}))
	response := proxy(token)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Equal(t, "event: message_stop\ndata: {}\n\n", response.Body.String())
	assert.Equal(t, "allowed", response.Header().Get("Anthropic-Ratelimit-Unified-Status"))
	assert.Empty(t, response.Header().Get("Set-Cookie"))

	observe := func(grant, window string, percent int) int {
		body := fmt.Sprintf(`{"model":"claude-sonnet-4-6","windows":[{"id":%q,"usedPercent":%d}]}`, window, percent)
		return request("/usage", grant, body).Code
	}
	require.Equal(t, http.StatusNoContent, observe(token, models.ClaudeUsageWindowFiveHour, 15))
	require.Equal(t, http.StatusNoContent, observe(token, models.ClaudeUsageWindowSevenDay, 40))
	stale := mint(runneraction.ClaudeSubscriptionRunPurpose, task.ID, connection.CredentialVersion+1)
	require.Equal(t, http.StatusConflict, observe(stale, models.ClaudeUsageWindowFiveHour, 99))
	reload := func() models.FactoryClaudeConnection {
		var saved models.FactoryClaudeConnection
		require.NoError(t, db.First(&saved, "id = ?", connection.ID).Error)
		return saved
	}
	recorded := reload()
	require.Len(t, recorded.UsageWindows, 2)
	assert.Equal(t, 15.0, recorded.UsageWindows[0].UsedPercent)
	assert.Equal(t, 40.0, recorded.UsageWindows[1].UsedPercent)
	require.Len(t, recorded.AvailableModels, 1)
	assert.Equal(t, "claude-sonnet-4-6", recorded.AvailableModels[0].ID)
	require.Equal(t, http.StatusNoContent, request("/usage", token, `{"model":"claude-opus-4-6"}`).Code)
	after := reload()
	require.Len(t, after.AvailableModels, 2)
	assert.Equal(t, recorded.UsageObservedAt, after.UsageObservedAt)
	assert.Equal(t, recorded.UsageWindows, after.UsageWindows)

	t.Run("workspace policy applies to messages and token counts", func(t *testing.T) {
		_, err := models.UpsertFactoryLLMModelAllowlist(db, orgID, f.factoryID, models.UsageProviderAnthropic, models.UsageFundingSourceSubscription, []string{"sonnet"})
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, proxy(token).Code)
		before := upstreamCalls
		for _, path := range []string{"/v1/messages?beta=true", "/v1/messages/count_tokens"} {
			response := request(path, token, `{"model":"claude-opus-4-6"}`)
			assert.Equal(t, http.StatusForbidden, response.Code, path)
		}
		for _, body := range []string{`{}`, `{"model":7}`, `{"model":"claude-sonnet-4-6","model":"claude-sonnet-4-6"}`} {
			assert.Equal(t, http.StatusBadRequest, request("/v1/messages?beta=true", token, body).Code)
		}
		require.Equal(t, before, upstreamCalls)
		upstreamURL = "https://api.anthropic.com/v1/messages/count_tokens"
		response := request("/v1/messages/count_tokens", token, `{"model":"claude-sonnet-4-6"}`)
		require.Equal(t, http.StatusOK, response.Code)
		assert.Equal(t, before+1, upstreamCalls)
		upstreamURL = "https://api.anthropic.com/v1/messages?beta=true"
	})
	t.Run("use the concrete model reported by the CLI catalog", func(t *testing.T) {
		require.NoError(t, connection.FinishCatalog(db, []models.ClaudeModel{{ID: "sonnet", DisplayName: "Claude Sonnet 5", ResolvedModel: "claude-sonnet-5"}}, now))
		response := request("/v1/messages?beta=true", token, `{"model":"claude-sonnet-5"}`)
		assert.Equal(t, http.StatusOK, response.Code)
		assert.Equal(t, http.StatusForbidden, proxy(token).Code)
		require.NoError(t, connection.FinishCatalog(db, []models.ClaudeModel{{ID: "sonnet", DisplayName: "Claude Sonnet 4.6", ResolvedModel: "claude-sonnet-4-6"}}, now))
	})

	upstreamStatus = http.StatusUnauthorized
	require.Equal(t, http.StatusConflict, proxy(stale).Code)
	assert.Equal(t, models.ClaudeConnectionStatusReady, reload().Status)
	response = proxy(token)
	require.Equal(t, http.StatusUnauthorized, response.Code)
	assert.NotContains(t, response.Body.String(), claudeProxyTestProviderToken)
	assert.Equal(t, models.ClaudeConnectionStatusReconnectRequired, reload().Status)
	require.Equal(t, http.StatusConflict, proxy(token).Code)
}

func TestClaudeStreamRechecksRunAuthorization(t *testing.T) {
	for _, scenario := range []string{"task canceled", "lease removed", "brief contention", "persistent contention", "execution deadline", "slow payload load"} {
		t.Run(scenario, func(t *testing.T) {
			f := setupClaudeRunProxy(t)
			db := database.DB(t.Context())
			lease, err := models.ReserveClaudeRunLease(db, f.task.OrganizationID, f.factoryID, f.runID, f.task.ID, "sonnet", time.Now())
			require.NoError(t, err)
			var stopBy time.Time
			if scenario == "execution deadline" {
				deadline := time.Now().Add(2 * time.Second)
				require.NoError(t, db.Model(f.task).Update("started_at", deadline.Add(-time.Minute)).Error)
				stopBy = deadline.Add(500 * time.Millisecond)
			}
			if scenario == "slow payload load" {
				f.server.encryptor = slowClaudePayloadDecryptor{Encryptor: f.server.encryptor, taskID: f.task.ID}
			}
			stream := openClaudeProxyTestStream(t, f)
			switch scenario {
			case "slow payload load":
				// The stream must survive past the original authorization cutoff.
				time.Sleep(time.Second)
				stream.nextEvent(t)
				return
			case "task canceled":
				require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
					_, err := models.RequestCancelRunnerTasks(tx, []models.RunnerTask{*f.task}, time.Now())
					return err
				}))
				current, err := models.FindRunnerTask(db, f.task.ID)
				require.NoError(t, err)
				require.Equal(t, models.RunnerTaskStateRunning, current.State)
				require.NotNil(t, current.CancelRequestedAt)
			case "lease removed":
				removed := db.Delete(lease)
				require.NoError(t, removed.Error)
				require.EqualValues(t, 1, removed.RowsAffected)
				current, err := models.FindRunnerTask(db, f.task.ID)
				require.NoError(t, err)
				require.Equal(t, models.RunnerTaskStateRunning, current.State)
				require.Nil(t, current.CancelRequestedAt)
			case "brief contention", "persistent contention":
				tx := db.Begin()
				require.NoError(t, tx.Error)
				defer tx.Rollback()
				require.NoError(t, f.lockWorkOrder(tx))
				if scenario == "brief contention" {
					// Span a recheck under contention, then allow a fresh check before the cutoff.
					time.Sleep(1500 * time.Millisecond)
					require.NoError(t, tx.Rollback().Error)
					time.Sleep(2 * time.Second)
					stream.nextEvent(t)
					return
				}
			}
			if stopBy.IsZero() {
				// Allow scheduling tolerance around the three-second authorization budget.
				stopBy = time.Now().Add(3500 * time.Millisecond)
			}
			stream.requireStopped(t, stopBy)
		})
	}
}

type slowClaudePayloadDecryptor struct {
	crypto.Encryptor
	taskID uuid.UUID
}

func (e slowClaudePayloadDecryptor) Decrypt(ctx context.Context, value, associatedData []byte) ([]byte, error) {
	if string(associatedData) == e.taskID.String() {
		time.Sleep(2250 * time.Millisecond)
	}
	return e.Encryptor.Decrypt(ctx, value, associatedData)
}

func TestClaudeStreamUnblocksDownstreamOnLeaseLoss(t *testing.T) {
	f := setupClaudeRunProxy(t)
	db := database.DB(t.Context())
	lease, err := models.ReserveClaudeRunLease(db, f.task.OrganizationID, f.factoryID, f.runID, f.task.ID, "sonnet", time.Now())
	require.NoError(t, err)
	f.server.registerClaudeSubscriptionRoutes(claudeProviderTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("data: {}\n\n")), ContentLength: -1,
			Header: http.Header{"Content-Type": {"text/event-stream"}}}, nil
	}))

	// A pipe has no socket buffer, so a client that never reads blocks the flush.
	client, peer := net.Pipe()
	conn := &claudeProxyPipeConn{Conn: peer, writing: make(chan struct{})}
	done := make(chan struct{})
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		f.server.Handler().ServeHTTP(w, r)
	}))
	server.Listener = &claudeProxyPipeListener{Listener: server.Listener, conn: conn}
	server.Start()
	t.Cleanup(server.Close)
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, client.SetWriteDeadline(time.Now().Add(time.Second)))
	req := httptest.NewRequest(http.MethodPost, api.ClaudeSubscriptionPath+"/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-6","stream":true}`))
	req.Header.Set("Authorization", "Bearer "+f.mint(t, runneraction.ClaudeSubscriptionRunPurpose, f.task.ID, f.connection.CredentialVersion))
	require.NoError(t, req.Write(client))
	select {
	case <-conn.writing:
	case <-time.After(time.Second):
		t.Fatal("the proxy did not start writing the response")
	}
	removed := db.Delete(lease)
	require.NoError(t, removed.Error)
	require.EqualValues(t, 1, removed.RowsAffected)
	select {
	case <-done:
	case <-time.After(3500 * time.Millisecond):
		t.Fatal("the downstream flush stayed blocked after lease loss")
	}
}

type claudeProxyPipeListener struct {
	net.Listener
	conn net.Conn
}

func (l *claudeProxyPipeListener) Accept() (net.Conn, error) {
	if l.conn != nil {
		conn := l.conn
		l.conn = nil
		return conn, nil
	}
	return l.Listener.Accept()
}

type claudeProxyPipeConn struct {
	net.Conn
	firstWrite sync.Once
	writing    chan struct{}
}

func (c *claudeProxyPipeConn) Write(data []byte) (int, error) {
	c.firstWrite.Do(func() { close(c.writing) })
	return c.Conn.Write(data)
}

func TestClaudeAuthorizedBodyDropsBufferedBytesOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const buffered = "buffered event"
	body := claudeAuthorizedBody{
		ReadCloser: io.NopCloser(cancelingClaudeReader{Reader: strings.NewReader(buffered), cancel: cancel}),
		ctx:        ctx,
	}

	n, err := body.Read(make([]byte, len(buffered)))
	require.Zero(t, n)
	require.ErrorIs(t, err, context.Canceled)
}

type cancelingClaudeReader struct {
	io.Reader
	cancel context.CancelFunc
}

func (r cancelingClaudeReader) Read(buf []byte) (int, error) {
	r.cancel()
	return r.Reader.Read(buf)
}

type claudeProxyTestStream struct {
	body     io.Reader
	events   chan string
	canceled chan struct{}
}

func openClaudeProxyTestStream(t *testing.T, f claudeRunProxyFixture) claudeProxyTestStream {
	t.Helper()
	stream := claudeProxyTestStream{events: make(chan string, 1), canceled: make(chan struct{})}
	f.server.registerClaudeSubscriptionRoutes(claudeProviderTransport(func(r *http.Request) (*http.Response, error) {
		body, writer := io.Pipe()
		context.AfterFunc(r.Context(), func() {
			close(stream.canceled)
			_ = writer.CloseWithError(r.Context().Err())
		})
		go func() {
			for {
				select {
				case <-r.Context().Done():
					return
				case event := <-stream.events:
					if _, err := io.WriteString(writer, event); err != nil {
						return
					}
				}
			}
		}()
		return &http.Response{StatusCode: http.StatusOK, Body: body, ContentLength: -1,
			Header: http.Header{"Content-Type": {"text/event-stream"}}}, nil
	}))
	server := httptest.NewServer(f.server.Handler())
	t.Cleanup(server.Close)
	client := server.Client()
	client.Timeout = 10 * time.Second
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+api.ClaudeSubscriptionPath+"/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-6","stream":true}`))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+f.mint(t, runneraction.ClaudeSubscriptionRunPurpose, f.task.ID, f.connection.CredentialVersion))
	const firstEvent = "event: message_start\ndata: {}\n\n"
	stream.events <- firstEvent
	response, err := client.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = response.Body.Close() })
	require.Equal(t, http.StatusOK, response.StatusCode)
	stream.body = response.Body
	stream.readEvent(t, firstEvent)
	return stream
}

func (s claudeProxyTestStream) nextEvent(t *testing.T) {
	t.Helper()
	const event = "event: content_block_delta\ndata: {}\n\n"
	s.events <- event
	s.readEvent(t, event)
}

func (s claudeProxyTestStream) readEvent(t *testing.T, event string) {
	t.Helper()
	got := make([]byte, len(event))
	_, err := io.ReadFull(s.body, got)
	require.NoError(t, err)
	require.Equal(t, event, string(got))
	select {
	case <-s.canceled:
		t.Fatal("upstream canceled while the run was authorized")
	default:
	}
}

func (s claudeProxyTestStream) requireStopped(t *testing.T, stopBy time.Time) {
	t.Helper()
	deadline, cancel := context.WithDeadline(t.Context(), stopBy)
	defer cancel()
	type streamEnd struct {
		body []byte
		err  error
	}
	ended := make(chan streamEnd, 1)
	go func() {
		body, err := io.ReadAll(s.body)
		ended <- streamEnd{body, err}
	}()
	select {
	case <-s.canceled:
	case <-deadline.Done():
		t.Fatal("proxy did not cancel the upstream stream by the expected deadline")
	}
	select {
	case end := <-ended:
		require.Empty(t, end.body)
		if end.err != nil {
			require.ErrorIs(t, end.err, io.ErrUnexpectedEOF)
		}
	case <-deadline.Done():
		t.Fatal("proxy did not end the downstream stream by the expected deadline")
	}
}

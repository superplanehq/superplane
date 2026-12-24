package runnerapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"google.golang.org/protobuf/encoding/protowire"
	"gorm.io/gorm/clause"
)

type cursorTransport func(*http.Request) (*http.Response, error)

func (f cursorTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type cursorTestReader func([]byte) (int, error)

func (f cursorTestReader) Read(p []byte) (int, error) { return f(p) }

type cursorTestStream struct {
	upstream uuid.UUID
	chunks   chan string
	reading  chan struct{}
	canceled chan time.Time
	client   *bufio.Reader
	calls    atomic.Int32
}

func installCursorTestStream(t *testing.T, server *Server) (*cursorTestStream, <-chan uuid.UUID) {
	t.Helper()
	stream := &cursorTestStream{chunks: make(chan string), reading: make(chan struct{}, 1), canceled: make(chan time.Time, 1)}
	opened := make(chan uuid.UUID, 1)
	provider := server.cursorProvider.Transport
	server.cursorProvider.Transport = cursorTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != cursor.Stream {
			return provider.RoundTrip(r)
		}
		if stream.calls.Add(1) != 1 {
			return nil, fmt.Errorf("provider stream was replayed")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		upstream, err := cursor.ParseStream(body)
		if err != nil {
			return nil, err
		}
		opened <- upstream
		next := cursorTestReader(func(p []byte) (int, error) {
			select {
			case stream.reading <- struct{}{}:
			default:
			}
			select {
			case chunk := <-stream.chunks:
				return copy(p, chunk), nil
			case <-r.Context().Done():
				stream.canceled <- time.Now()
				// An in-progress read can return buffered bytes on cancellation.
				return copy(p, "after cancellation\n"), io.EOF
			}
		})
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/connect+proto"}},
			Body: io.NopCloser(io.MultiReader(strings.NewReader("before cancellation\n"), next))}, nil
	})
	t.Cleanup(func() { server.cursorProvider.Transport = provider })
	return stream, opened
}

func cursorTestStreamRequest(ctx context.Context, t *testing.T, url, grant string, id uuid.UUID) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, cursor.Method(cursor.Stream), url+api.CursorSubscriptionPath+cursor.Stream, bytes.NewReader(cursor.StreamBody(id)))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+grant)
	req.Header.Set("Content-Type", "application/connect+proto")
	return req
}

func openCursorTestStream(t *testing.T, server *Server, grant string, id uuid.UUID) *cursorTestStream {
	t.Helper()
	stream, opened := installCursorTestStream(t, server)
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(httpServer.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	response, err := httpServer.Client().Do(cursorTestStreamRequest(ctx, t, httpServer.URL, grant, id))
	require.NoError(t, err)
	t.Cleanup(func() { _ = response.Body.Close() })
	require.Equal(t, http.StatusOK, response.StatusCode)
	select {
	case stream.upstream = <-opened:
	default:
		t.Fatal("proxy did not open an upstream stream")
	}
	stream.client = bufio.NewReader(response.Body)
	stream.readChunk(t, "before cancellation\n")
	return stream
}

func (s *cursorTestStream) readChunk(t *testing.T, want string) {
	t.Helper()
	chunk, err := s.client.ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, want, chunk)
	select {
	case <-s.reading:
	case <-time.After(time.Second):
		t.Fatal("proxy did not start reading the next provider chunk")
	}
}

func (s *cursorTestStream) requireCanceled(t *testing.T, endedAt time.Time) time.Time {
	t.Helper()
	deadline := endedAt.Add(3 * time.Second)
	var canceled time.Time
	select {
	case canceled = <-s.canceled:
		require.False(t, canceled.After(deadline), "upstream cancellation exceeded the three-second bound")
	case <-time.After(time.Until(deadline)):
		t.Fatal("upstream request was not canceled within three seconds")
	}
	rest, err := io.ReadAll(s.client)
	require.NoError(t, err)
	require.Empty(t, rest, "proxy forwarded provider output after cancellation")
	require.EqualValues(t, 1, s.calls.Load(), "the provider stream must not be replayed")
	return canceled
}

type blockedCursorResponse struct {
	*httptest.ResponseRecorder
	conn     net.Conn
	flushing chan struct{}
}

func (w *blockedCursorResponse) FlushError() error {
	close(w.flushing)
	_, err := w.conn.Write(w.Body.Bytes())
	return err
}

func (w *blockedCursorResponse) SetWriteDeadline(deadline time.Time) error {
	return w.conn.SetWriteDeadline(deadline)
}

func checkBlockedCursorStream(t *testing.T, server *Server, grant string, revoke func()) {
	t.Helper()
	installCursorTestStream(t, server)
	req := cursorTestStreamRequest(t.Context(), t, "", grant, uuid.New())
	downstream, runner := net.Pipe()
	// Wait for the handler before restoring the provider transport, even on failure.
	finished := make(chan struct{})
	t.Cleanup(func() {
		_ = runner.Close()
		_ = downstream.Close()
		<-finished
	})
	w := &blockedCursorResponse{ResponseRecorder: httptest.NewRecorder(), conn: downstream, flushing: make(chan struct{})}
	go func() {
		defer close(finished)
		server.Handler().ServeHTTP(w, req)
	}()
	select {
	case <-w.flushing:
	case <-time.After(3 * time.Second):
		t.Fatal("stream did not reach the downstream flush")
	}
	revoke()
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("revocation did not interrupt the blocked flush within three seconds")
	}
}

func fixtureCursorAccessToken() string {
	return "fixture." + base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"exp":%d}`, time.Now().Add(time.Hour).Unix()))) + ".fixture"
}

func cursorTestExchange(token string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"accessToken":"` + token + `"}`))}
}

func checkCursorStream(t *testing.T, server *Server, own, other api.RunnerAccessToken, holdOrder func(time.Duration) <-chan error, renew func(*Server) *httptest.ResponseRecorder, revoke func()) {
	t.Helper()
	const teamReposPath = "/aiserver.v1.DashboardService/GetTeamReposOrEmptyIfNotInTeam"
	replica, err := NewServer(server.signer, server.encryptor, server.activeLogStoreName, nil)
	require.NoError(t, err)
	id := uuid.New()
	jwt := fixtureCursorAccessToken()
	checkingModel := make(chan struct{})
	allowModelCheck := make(chan struct{})
	var pauseCatalog atomic.Bool
	var forwarded atomic.Int32
	provider := cursorTransport(func(r *http.Request) (*http.Response, error) {
		response := &http.Response{StatusCode: 200, Header: http.Header{"Set-Cookie": {jwt}}, Body: http.NoBody}
		switch r.URL.Path {
		case cursor.Exchange:
			return cursorTestExchange(jwt), nil
		case cursor.Catalog:
			if pauseCatalog.Swap(false) {
				close(checkingModel)
				select {
				case <-allowModelCheck:
				case <-r.Context().Done():
					return nil, r.Context().Err()
				}
			}
			response.Body = io.NopCloser(strings.NewReader(`{"items":[{"id":"other"},{"id":"native-model","variants":[{"isDefault":true,"isMaxMode":true,"params":[{"id":"thinking","value":"high"}]}]}]}`))
		case cursor.Bidi:
			if r.Header.Get("Authorization") != "Bearer "+jwt {
				return nil, fmt.Errorf("incorrect upstream authorization")
			}
			forwarded.Add(1)
		default:
			return nil, fmt.Errorf("unexpected upstream request")
		}
		return response, nil
	})
	previousTransport := server.cursorProvider.Transport
	server.cursorProvider.Transport = provider
	t.Cleanup(func() { server.cursorProvider.Transport = previousTransport })
	replica.cursorProvider.Transport = provider
	sendWithContext := func(ctx context.Context, s *Server, path, token string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(ctx, cursor.Method(path), api.CursorSubscriptionPath+path, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", map[string]string{cursor.Stream: "application/connect+proto", cursor.Bidi: "application/proto", cursor.Exchange: "application/json"}[path])
		out := httptest.NewRecorder()
		s.Handler().ServeHTTP(out, req)
		return out
	}
	send := func(s *Server, path, token string, body []byte) *httptest.ResponseRecorder {
		return sendWithContext(t.Context(), s, path, token, body)
	}
	require.Equal(t, 401, send(server, cursor.Exchange, own.Token, []byte("{}")).Code)
	grant := own.CursorSubscriptionToken
	response := send(server, cursor.Exchange, grant, []byte("{}"))
	require.Equal(t, 204, response.Code)
	require.Empty(t, response.Header().Get("Set-Cookie"))
	require.Empty(t, response.Body.String())
	catalog := send(server, cursor.Catalog, grant, nil)
	require.Equal(t, 200, catalog.Code)
	require.NotContains(t, catalog.Body.String(), "other")
	require.NotContains(t, catalog.Body.String(), "variants")
	require.NotContains(t, catalog.Body.String(), jwt)
	lookupTeamRepos := func(token string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, api.CursorSubscriptionPath+teamReposPath, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/proto")
		out := httptest.NewRecorder()
		server.Handler().ServeHTTP(out, req)
		return out
	}
	require.Equal(t, http.StatusUnauthorized, lookupTeamRepos(own.Token, nil).Code)
	require.Equal(t, http.StatusBadRequest, lookupTeamRepos(grant, []byte{8, 1}).Code)
	repos := lookupTeamRepos(grant, nil)
	require.Equal(t, http.StatusOK, repos.Code)
	require.Equal(t, "application/proto", repos.Header().Get("Content-Type"))
	require.Empty(t, repos.Body.Bytes())
	stream := openCursorTestStream(t, server, grant, id)
	require.NotEqual(t, id, stream.upstream)
	// Release the work-order row late in the first periodic recheck, but before it times out.
	time.Sleep(650 * time.Millisecond)
	require.NoError(t, <-holdOrder(1100*time.Millisecond))
	msg := func(id uuid.UUID, model string, seq byte) []byte {
		field := func(n protowire.Number, b []byte) []byte {
			return protowire.AppendBytes(protowire.AppendTag(nil, n, 2), b)
		}
		message := field(1, append(field(9, field(1, []byte(model))), field(25, []byte(id.String()))...))
		if seq > 0 {
			message = field(3, []byte{8, 1})
		}
		data := append(field(1, hex.AppendEncode(nil, message)), field(2, field(1, []byte(id.String())))...)
		if seq > 0 {
			data = append(data, 24, seq)
		}
		return data
	}
	appendMessage := func(token string, body []byte) int { return send(replica, cursor.Bidi, token, body).Code }
	require.Equal(t, http.StatusUnprocessableEntity, appendMessage(grant, msg(id, "other", 0)))
	wait, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	require.Equal(t, http.StatusGatewayTimeout, sendWithContext(wait, replica, cursor.Bidi, grant, msg(id, "", 1)).Code)
	require.Zero(t, forwarded.Load())

	pauseCatalog.Store(true)
	initial := make(chan int, 1)
	go func() { initial <- send(server, cursor.Bidi, grant, msg(id, "native-model", 0)).Code }()
	select {
	case <-checkingModel:
	case <-time.After(4 * time.Second):
		t.Fatal("initial append did not reach the model catalog")
	}
	continuation := make(chan int, 1)
	go func() { continuation <- appendMessage(grant, msg(id, "", 1)) }()
	select {
	case status := <-continuation:
		t.Fatalf("continuation returned HTTP %d before the model check finished", status)
	case <-time.After(2 * time.Second):
	}
	require.Zero(t, forwarded.Load())
	close(allowModelCheck)
	require.Equal(t, 200, <-initial)
	require.Equal(t, 200, <-continuation)
	require.EqualValues(t, 2, forwarded.Load(), "each append must reach Cursor exactly once")

	require.Equal(t, 403, appendMessage(other.CursorSubscriptionToken, msg(id, "", 1)))
	require.Equal(t, 403, appendMessage(grant, msg(id, "", 1)))
	require.Equal(t, 403, appendMessage(grant, msg(uuid.New(), "", 2)))
	later := make(chan int, 1)
	go func() { later <- appendMessage(grant, msg(id, "", 3)) }()
	released := holdOrder(150 * time.Millisecond)
	require.Equal(t, 200, appendMessage(grant, msg(id, "", 2)), "a short task update must not interrupt an authorized stream")
	require.NoError(t, <-released)
	require.Equal(t, 200, <-later)
	require.EqualValues(t, 4, forwarded.Load())

	renewed := readCursorGrant(t, renew(replica))
	require.True(t, renewed.ExpiresAt.After(own.ExpiresAt))
	require.True(t, renewed.ExpiresAt.Equal(renewed.ExecutionDeadline))
	time.Sleep(time.Until(own.ExpiresAt.Add(250 * time.Millisecond)))
	const renewedChunk = "after renewal\n"
	select {
	case stream.chunks <- renewedChunk:
	case <-time.After(time.Second):
		t.Fatal("provider stream did not remain open after the original grant expired")
	}
	stream.readChunk(t, renewedChunk)
	require.Equal(t, 401, appendMessage(grant, msg(id, "", 4)), "the original JWT must still expire for new requests")
	t.Run("concurrent readers allow exactly one copy of the next append", func(t *testing.T) {
		token := renewed.CursorSubscriptionToken
		scope, err := server.cursorGrant(token)
		require.NoError(t, err)
		tx := database.DB(t.Context()).Begin()
		require.NoError(t, tx.Error)
		defer tx.Rollback()
		lease, err := models.FindCursorRunLease(tx, scope.task)
		require.NoError(t, err)
		require.NotNil(t, lease)
		for _, row := range []any{
			&models.Runner{ID: scope.runner}, &models.RunnerTask{ID: scope.task},
			&models.FactoryWorkOrder{ID: lease.WorkOrderID}, &models.User{ID: lease.OwnerUserID},
		} {
			require.NoError(t, tx.Clauses(clause.Locking{Strength: "SHARE"}).Take(row).Error)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		status := make(chan int, 2)
		for _, apiServer := range []*Server{server, replica} {
			go func() { status <- sendWithContext(ctx, apiServer, cursor.Bidi, token, msg(id, "", 4)).Code }()
		}
		require.ElementsMatch(t, []int{200, 403}, []int{<-status, <-status})
		require.EqualValues(t, 5, forwarded.Load())
		require.ErrorIs(t, lease.AppendStream(tx, id, 4), models.ErrCursorRunIneligible, "a stale lease cannot claim the same sequence again")
	})
	revoking := time.Now()
	revoke()
	revoked := time.Now()
	require.Greater(t, renewed.ExpiresAt.Sub(revoked), 3*time.Second)
	require.False(t, stream.requireCanceled(t, revoked).Before(revoking), "stream closed before reassignment")
	grant = renewed.CursorSubscriptionToken
	require.Equal(t, 403, appendMessage(grant, msg(id, "", 5)))
	require.Equal(t, 403, renew(replica).Code)
}

func readCursorGrant(t *testing.T, r *httptest.ResponseRecorder) api.RunnerAccessToken {
	t.Helper()
	require.Equal(t, 200, r.Code)
	var credential api.RunnerAccessToken
	require.NoError(t, json.Unmarshal(r.Body.Bytes(), &credential))
	require.NotEmpty(t, credential.CursorSubscriptionToken)
	return credential
}

func TestCursorResponseStopsAtSplitCredential(t *testing.T) {
	w := httptest.NewRecorder()
	copyCursorResponse(t.Context(), w, io.MultiReader(strings.NewReader("prefix secr"), strings.NewReader("et suffix")), []byte("secret"))
	require.Equal(t, "prefix ", w.Body.String())
}

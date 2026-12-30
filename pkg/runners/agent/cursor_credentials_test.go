package agent

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/pkg/runners/models"
	"github.com/superplanehq/superplane/pkg/runners/protocol"
	"google.golang.org/protobuf/encoding/protowire"
)

func TestCursorAppendQueueWaitsForSlowAppend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		queue := cursorAppendQueue{stream: newCursorStream()}
		id := uuid.New()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		require.Zero(t, queue.open(ctx, id, cancel))
		defer queue.close()
		appendAsync := func(sequence int64) <-chan int {
			result := make(chan int, 1)
			go func() {
				stream, status := queue.wait(ctx, &cursor.Append{ID: id, Sequence: sequence})
				if stream != nil {
					queue.finish(stream, http.StatusOK)
					status = http.StatusOK
				}
				result <- status
			}()
			return result
		}

		queuedBefore := appendAsync(1)
		synctest.Wait()
		first, status := queue.wait(ctx, &cursor.Append{ID: id, Sequence: 0})
		require.Zero(t, status)
		require.NotNil(t, first)
		queuedDuring := appendAsync(2)
		synctest.Wait()

		time.Sleep(12 * time.Second)
		synctest.Wait()
		require.Empty(t, queuedBefore, "the queued append must wait for the response")
		require.Empty(t, queuedDuring, "the queued append must wait for the response")
		queue.finish(first, http.StatusOK)
		require.Equal(t, http.StatusOK, <-queuedBefore)
		require.Equal(t, http.StatusOK, <-queuedDuring)
	})
}

func TestCursorProxyOrdersAppendsWhileStreamIsOpen(t *testing.T) {
	replacement := uuid.New()
	opened := make(chan struct{}, 1)
	closed := make(chan struct{}, 2)
	received := make(chan int64, 8)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path == api.CursorSubscriptionPath+cursor.Stream {
			opened <- struct{}{}
			<-r.Context().Done()
			closed <- struct{}{}
			return
		}
		msg, err := cursor.ParseAppend(body, r.Header.Get(cursor.OriginalRequestIDHeader))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		received <- msg.Sequence
		if msg.Sequence == 3 {
			w.WriteHeader(http.StatusForbidden)
		}
		if msg.ID == replacement && msg.Sequence == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}))
	defer backend.Close()
	a := &Agent{Config: Config{BaseURL: backend.URL}}
	proxy, err := a.startCursorProxy(&api.RunnerAccessToken{CursorSubscriptionToken: "grant", ExpiresAt: time.Now().Add(time.Minute)})
	require.NoError(t, err)
	defer proxy.close()
	var session struct{ Credential string }
	require.NoError(t, json.Unmarshal([]byte(proxy.url), &session))
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	send := func(ctx context.Context, path string, body []byte) int {
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+session.Credential)
		response := httptest.NewRecorder()
		proxy.server.Handler.ServeHTTP(response, req)
		return response.Code
	}
	id := uuid.New()
	stream := cursor.StreamBody(id)
	go send(ctx, cursor.Stream, stream)
	select {
	case <-opened:
	case <-ctx.Done():
		t.Fatal("stream did not open")
	}
	frame := func(seq byte) []byte { return cursorAppendFrame(id, seq) }
	later := make(chan int, 1)
	go func() { later <- send(ctx, cursor.Bidi, frame(2)) }()
	select {
	case seq := <-received:
		t.Fatalf("forwarded sequence %d before the initial append", seq)
	case <-time.After(100 * time.Millisecond):
	}
	require.Equal(t, 200, send(ctx, cursor.Bidi, frame(0)))
	require.Equal(t, 200, send(ctx, cursor.Bidi, frame(1)))
	require.Equal(t, 200, <-later)
	for seq := range int64(3) {
		select {
		case actual := <-received:
			require.Equal(t, seq, actual)
		case <-ctx.Done():
			t.Fatal("missing append")
		}
	}
	wait, stop := context.WithTimeout(ctx, 50*time.Millisecond)
	defer stop()
	require.Equal(t, 504, send(wait, cursor.Bidi, frame(4)))
	require.Equal(t, 403, send(ctx, cursor.Bidi, frame(3)))
	require.EqualValues(t, 3, <-received)
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("the rejected append left the upstream stream open")
	}
	require.Equal(t, 403, send(ctx, cursor.Bidi, frame(4)), "a later append must preserve the upstream failure")
	require.Empty(t, received)
	go send(ctx, cursor.Stream, cursor.StreamBody(replacement))
	select {
	case <-opened:
	case <-ctx.Done():
		t.Fatal("replacement stream did not open")
	}
	require.Equal(t, 200, send(ctx, cursor.Bidi, cursorAppendFrame(replacement, 0)))
	require.EqualValues(t, 0, <-received)
	require.Equal(t, 429, send(ctx, cursor.Bidi, cursorAppendFrame(replacement, 1)))
	require.Equal(t, 429, send(ctx, cursor.Bidi, cursorAppendFrame(replacement, 2)))
	require.EqualValues(t, 1, <-received)
	require.Empty(t, received)
}

func TestCursorProxyWaitsForPreviousStreamToClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		previous, replacement := uuid.New(), uuid.New()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		previousCtx, stopPrevious := context.WithCancel(ctx)
		defer stopPrevious()
		opened := make(chan uuid.UUID, 2)
		appended := make(chan uuid.UUID, 1)
		a := &Agent{
			Config: Config{BaseURL: "http://runner-api.test", TaskIsolation: &TaskIsolation{}},
			HTTP: &http.Client{Transport: cursorTestTransport(func(r *http.Request) (*http.Response, error) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					return nil, err
				}
				if r.URL.Path == api.CursorSubscriptionPath+cursor.Stream {
					id, err := cursor.ParseStream(body)
					if err != nil {
						return nil, err
					}
					opened <- id
					if id == previous {
						<-previousCtx.Done()
					} else {
						<-r.Context().Done()
					}
				} else {
					msg, err := cursor.ParseAppend(body, r.Header.Get(cursor.OriginalRequestIDHeader))
					if err != nil {
						return nil, err
					}
					appended <- msg.ID
				}
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody, Request: r}, nil
			})},
		}
		proxy, err := a.startCursorProxy(&api.RunnerAccessToken{CursorSubscriptionToken: "grant", ExpiresAt: time.Now().Add(time.Minute)})
		require.NoError(t, err)
		defer proxy.close()
		var session struct{ Credential string }
		require.NoError(t, json.Unmarshal([]byte(proxy.url), &session))
		send := func(path string, body []byte) <-chan int {
			status := make(chan int, 1)
			go func() {
				req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, bytes.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+session.Credential)
				out := httptest.NewRecorder()
				proxy.server.Handler.ServeHTTP(out, req)
				status <- out.Code
			}()
			return status
		}

		first := send(cursor.Stream, cursor.StreamBody(previous))
		synctest.Wait()
		require.Len(t, opened, 1)
		require.Equal(t, previous, <-opened)

		initial := send(cursor.Bidi, cursorAppendFrame(replacement, 0))
		next := send(cursor.Stream, cursor.StreamBody(replacement))
		synctest.Wait()
		select {
		case status := <-next:
			t.Fatalf("replacement stream returned HTTP %d while the previous handler was open", status)
		default:
		}
		require.Empty(t, initial, "the initial append must wait for its stream")
		require.Empty(t, opened)
		require.Empty(t, appended)

		stopPrevious()
		synctest.Wait()
		require.Len(t, first, 1)
		require.Equal(t, http.StatusOK, <-first)
		require.Len(t, opened, 1)
		require.Equal(t, replacement, <-opened)
		require.Len(t, appended, 1)
		require.Equal(t, replacement, <-appended)
		require.Len(t, initial, 1)
		require.Equal(t, http.StatusOK, <-initial)
	})
}

func TestCursorProxyTimesOutStalledAppend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		forwarded := make(chan string, 8)
		a := &Agent{
			Config: Config{BaseURL: "http://runner-api.test", TaskIsolation: &TaskIsolation{}},
			HTTP: &http.Client{Transport: cursorTestTransport(func(r *http.Request) (*http.Response, error) {
				forwarded <- r.URL.Path
				<-r.Context().Done()
				return nil, r.Context().Err()
			})},
		}
		proxy, err := a.startCursorProxy(&api.RunnerAccessToken{CursorSubscriptionToken: "grant", ExpiresAt: time.Now().Add(time.Minute)})
		require.NoError(t, err)
		defer proxy.close()
		var session struct{ Credential string }
		require.NoError(t, json.Unmarshal([]byte(proxy.url), &session))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		send := func(path string, body []byte) <-chan int {
			result := make(chan int, 1)
			go func() {
				req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, bytes.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+session.Credential)
				response := httptest.NewRecorder()
				proxy.server.Handler.ServeHTTP(response, req)
				result <- response.Code
			}()
			return result
		}
		id := uuid.New()
		stream := send(cursor.Stream, cursor.StreamBody(id))
		synctest.Wait()
		require.Len(t, forwarded, 1)
		require.Equal(t, api.CursorSubscriptionPath+cursor.Stream, <-forwarded)
		first := send(cursor.Bidi, cursorAppendFrame(id, 0))
		synctest.Wait()
		require.Len(t, forwarded, 1)
		require.Equal(t, api.CursorSubscriptionPath+cursor.Bidi, <-forwarded)
		queued := send(cursor.Bidi, cursorAppendFrame(id, 1))
		synctest.Wait()

		time.Sleep(30 * time.Second)
		synctest.Wait()
		require.Len(t, first, 1, "the runner must time out without SDK cancellation")
		require.Equal(t, http.StatusGatewayTimeout, <-first)
		require.Len(t, queued, 1, "the timeout must release queued appends")
		require.Equal(t, http.StatusGatewayTimeout, <-queued)
		require.Len(t, stream, 1, "a failed append must release the stream for SDK recovery")
		retry := send(cursor.Bidi, cursorAppendFrame(id, 0))
		synctest.Wait()
		require.Len(t, retry, 1)
		require.Equal(t, http.StatusGatewayTimeout, <-retry)
		require.Empty(t, forwarded, "no queued or retried append should reach the API")
	})
}

type cursorTestTransport func(*http.Request) (*http.Response, error)

func (f cursorTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func cursorAppendFrame(id uuid.UUID, seq byte) []byte {
	field := func(n protowire.Number, b []byte) []byte {
		return protowire.AppendBytes(protowire.AppendTag(nil, n, protowire.BytesType), b)
	}
	message := field(3, []byte{8, 1})
	if seq == 0 {
		message = field(1, append(field(9, field(1, []byte("model"))), field(25, []byte(id.String()))...))
	}
	body := append(field(1, hex.AppendEncode(nil, message)), field(2, cursor.StreamBody(id)[5:])...)
	if seq > 0 {
		body = append(body, 24, seq)
	}
	return body
}

func TestCursorExchangeReturnsOnlyRecoveryStatus(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusTooManyRequests} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Provider-Detail", "private")
				http.Error(w, "private", status)
			}))
			defer backend.Close()
			a := &Agent{Config: Config{BaseURL: backend.URL}}
			proxy, err := a.startCursorProxy(&api.RunnerAccessToken{CursorSubscriptionToken: "grant", ExpiresAt: time.Now().Add(time.Minute)})
			require.NoError(t, err)
			defer proxy.close()
			var session struct{ URL, Credential string }
			require.NoError(t, json.Unmarshal([]byte(proxy.url), &session))
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, session.URL+cursor.Exchange, bytes.NewBufferString("{}"))
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer "+session.Credential)
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, status, resp.StatusCode)
			require.Empty(t, resp.Header.Get("X-Provider-Detail"))
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Empty(t, body)
		})
	}
}

func TestCursorTaskDoesNotExposeProviderCredentialToShell(t *testing.T) {
	for _, executable := range []string{"bash", "node"} {
		if _, err := exec.LookPath(executable); err != nil {
			t.Skipf("%s is unavailable", executable)
		}
	}
	t.Setenv("RUNNER_SHELL_USE_PIPE", "1")
	const key = "synthetic-cursor-provider-key"
	id := uuid.NewString()
	var requests atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/runner/v1/tasks/"+id+"/access-token" {
			_ = json.NewEncoder(w).Encode(api.RunnerAccessToken{CursorSubscriptionToken: "private-grant", ExpiresAt: time.Now().Add(time.Minute)})
			return
		}
		if r.URL.Path == api.CursorSubscriptionPath+"/auth/exchange_user_api_key" && r.Header.Get("Authorization") == "Bearer private-grant" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		requests.Add(1)
		_, _ = io.WriteString(w, key)
	}))
	defer backend.Close()
	a := &Agent{Config: Config{BaseURL: backend.URL, Registration: protocol.Registration{Ephemeral: true}}}
	task := &api.TaskPayload{
		ID: id, ExecutionMode: "host", CursorSubscription: true,
		Commands: models.CommandList{{Command: `node -e 'const {url,credential}=JSON.parse(process.env.SUPERPLANE_CURSOR_SUBSCRIPTION_PROXY);
if(process.env.SUPERPLANE_CURSOR_CREDENTIAL_SOCKET)process.exit(2);
console.log(process.env.SUPERPLANE_CURSOR_SUBSCRIPTION_PROXY);
(async()=>{for(const path of ["/credentials","/auth/exchange_user_api_key"]){
 const res=await fetch(url+path,{method:"POST",headers:{Authorization:"Bearer "+credential,"Content-Type":"application/json"},body:"{}"});
 if(res.ok!==path.endsWith("key"))process.exit(3);
 console.log(await res.text())
} console.log("checked")})()'`}},
	}
	var logs bytes.Buffer
	exit, err := a.executeWithCredentials(t.Context(), &HostExecutor{}, task, &logs, "")
	require.NotContains(t, logs.String(), key)
	require.Zero(t, requests.Load(), "the task must not reach a raw credential endpoint")
	require.NoError(t, err)
	require.Zero(t, exit)
	require.Contains(t, logs.String(), "checked")
	require.NotContains(t, logs.String(), "private-grant")
}

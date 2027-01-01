package runnerapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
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

func checkCursorStream(t *testing.T, server *Server, own, other api.RunnerAccessToken, holdOrder func(time.Duration) <-chan error, renew func(*Server) *httptest.ResponseRecorder, revoke func()) {
	t.Helper()
	const teamReposPath = "/aiserver.v1.DashboardService/GetTeamReposOrEmptyIfNotInTeam"
	replica, err := NewServer(server.signer, server.encryptor, server.activeLogStoreName, nil)
	require.NoError(t, err)
	id := uuid.New()
	jwt := "fixture." + base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"exp":%d}`, time.Now().Add(time.Hour).Unix()))) + ".fixture"
	opened := make(chan uuid.UUID, 1)
	checkingModel := make(chan struct{})
	allowModelCheck := make(chan struct{})
	var pauseCatalog atomic.Bool
	var forwarded atomic.Int32
	provider := cursorTransport(func(r *http.Request) (*http.Response, error) {
		response := &http.Response{StatusCode: 200, Header: http.Header{"Set-Cookie": {jwt}}, Body: http.NoBody}
		switch r.URL.Path {
		case cursor.Exchange:
			response.Body = io.NopCloser(strings.NewReader(`{"accessToken":"` + jwt + `"}`))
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
		case cursor.Stream:
			b, _ := io.ReadAll(r.Body)
			upstream, err := cursor.ParseStream(b)
			if err != nil {
				return nil, err
			}
			opened <- upstream
			<-r.Context().Done()
			return nil, r.Context().Err()
		case cursor.Bidi:
			if r.Header.Get("Authorization") != "Bearer "+jwt {
				return nil, fmt.Errorf("incorrect upstream authorization")
			}
			body, _ := io.ReadAll(r.Body)
			if _, err := cursor.ParseAppend(body, ""); err != nil {
				return nil, fmt.Errorf("invalid upstream append: %w", err)
			}
			forwarded.Add(1)
		default:
			return nil, fmt.Errorf("unexpected upstream request")
		}
		return response, nil
	})
	server.cursorProvider.Transport = provider
	replica.cursorProvider.Transport = provider
	sendWithContext := func(ctx context.Context, s *Server, path, token string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(ctx, cursor.Method(path), api.CursorSubscriptionPath+path, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", map[string]string{cursor.Stream: "application/connect+proto", cursor.Bidi: "application/proto", cursor.Exchange: "application/json"}[path])
		if path == cursor.Bidi {
			req.Header.Set("X-Original-Request-Id", id.String())
		}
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
	streamCtx, closeStream := context.WithCancel(t.Context())
	defer closeStream()
	done := make(chan struct{})
	go func() {
		defer close(done)
		sendWithContext(streamCtx, server, cursor.Stream, grant, cursor.StreamBody(id))
	}()
	var upstream uuid.UUID
	select {
	case upstream = <-opened:
	case <-time.After(4 * time.Second):
		t.Fatal("stream did not open")
	}
	require.NotEqual(t, id, upstream)
	msg := func(streamID uuid.UUID, model string, seq byte) []byte {
		field := func(n protowire.Number, b []byte) []byte {
			return protowire.AppendBytes(protowire.AppendTag(nil, n, 2), b)
		}
		message := field(1, append(field(9, field(1, []byte(model))), field(25, []byte(id.String()))...))
		if seq > 0 {
			message = field(3, []byte{8, 1})
		}
		data := append(field(1, hex.AppendEncode(nil, message)), field(2, field(1, []byte(streamID.String())))...)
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

	replacement := uuid.New()
	replacementDone := make(chan int, 1)
	replacementInitial := make(chan int, 1)
	go func() { replacementDone <- send(replica, cursor.Stream, grant, cursor.StreamBody(replacement)).Code }()
	go func() { replacementInitial <- appendMessage(grant, msg(replacement, "native-model", 0)) }()
	select {
	case code := <-replacementDone:
		t.Fatalf("replacement stream returned HTTP %d before the previous stream closed", code)
	case code := <-replacementInitial:
		t.Fatalf("replacement append returned HTTP %d before the previous stream closed", code)
	case <-opened:
		t.Fatal("replacement stream reached the provider before the previous stream closed")
	case <-time.After(200 * time.Millisecond):
	}
	closeStream()
	select {
	case replacementUpstream := <-opened:
		require.NotEqual(t, upstream, replacementUpstream)
	case code := <-replacementDone:
		t.Fatalf("replacement stream returned HTTP %d", code)
	case <-time.After(4 * time.Second):
		t.Fatal("replacement stream did not open after cleanup")
	}
	<-done
	require.Equal(t, http.StatusOK, <-replacementInitial)
	require.EqualValues(t, 5, forwarded.Load())

	renewed := readCursorGrant(t, renew(replica))
	require.True(t, renewed.ExpiresAt.After(own.ExpiresAt))
	require.True(t, renewed.ExpiresAt.Equal(renewed.ExecutionDeadline))
	// Hold the row across the old polling window and the original lease deadline.
	require.NoError(t, <-holdOrder(max(4*time.Second, time.Until(own.ExpiresAt.Add(250*time.Millisecond)))))
	select {
	case <-replacementDone:
		t.Fatal("work order lock interrupted the stream before its extended deadline")
	default:
	}
	require.Equal(t, 401, appendMessage(grant, msg(replacement, "", 1)), "the original JWT must still expire for new requests")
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
			go func() { status <- sendWithContext(ctx, apiServer, cursor.Bidi, token, msg(replacement, "", 1)).Code }()
		}
		require.ElementsMatch(t, []int{200, 403}, []int{<-status, <-status})
		require.EqualValues(t, 6, forwarded.Load())
		require.ErrorIs(t, lease.AppendStream(tx, replacement, 1), models.ErrCursorRunIneligible, "a stale lease cannot claim the same sequence again")
	})
	revoke()
	grant = renewed.CursorSubscriptionToken
	require.Equal(t, 403, appendMessage(grant, msg(replacement, "", 2)))
	require.Equal(t, 403, renew(replica).Code)
	select {
	case <-replacementDone:
		require.False(t, time.Now().Before(renewed.ExpiresAt), "the idle stream closed before its extended deadline")
	case <-time.After(time.Until(renewed.ExpiresAt.Add(2 * time.Second))):
		t.Fatal("idle stream remained active after the lease expired")
	}
	require.Empty(t, opened, "the provider stream must not be replayed")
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
	copyCursorResponse(w, io.MultiReader(strings.NewReader("prefix secr"), strings.NewReader("et suffix")), []byte("secret"))
	require.Equal(t, "prefix ", w.Body.String())
}

package runnerapi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

// Send only the status. Provider response details may contain account data.
func cursorProviderStatus(err error) int {
	switch {
	case errors.Is(err, cursor.ErrCatalogAccessDenied):
		return http.StatusForbidden
	case errors.Is(err, cursor.ErrRateLimited):
		return http.StatusTooManyRequests
	case errors.Is(err, cursor.ErrSelectionUnavailable):
		return http.StatusUnprocessableEntity
	default:
		return http.StatusBadGateway
	}
}

func (s *Server) cursorProxy(path string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		auth, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		grant, err := s.cursorGrant(auth)
		if !ok || err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var ctx context.Context
		var cancel context.CancelFunc
		if path == cursor.Stream {
			ctx, cancel = context.WithCancel(r.Context())
		} else {
			ctx, cancel = context.WithTimeout(r.Context(), 30*time.Second)
		}
		defer cancel()
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, cursor.MaxRequestBytes))
		if !grant.expires.After(time.Now()) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if err != nil || !validCursorRequest(r, path, body) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var msg *cursor.Append
		var streamID uuid.UUID
		switch path {
		case cursor.Bidi:
			msg, err = cursor.ParseAppend(body)
		case cursor.Stream:
			streamID, err = cursor.ParseStream(body)
		}
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		db := database.DB(ctx)
		var lease *models.FactoryCursorRunLease
		var connection *models.CursorConnection
		if msg != nil && msg.Sequence > 0 {
			// The initial model was checked before sequence zero was committed.
			body, connection, err = grant.appendMessage(ctx, msg)
		} else {
			err = grant.authorize(db, func(_ *gorm.DB, a *models.FactoryCursorRunLease, c *models.CursorConnection) error {
				lease, connection = a, c
				return nil
			})
		}
		if err != nil {
			w.WriteHeader(cursorGrantStatus(err))
			return
		}
		if path == cursor.TeamRepos {
			// The SDK expects this RPC, but task grants do not authorize team repository metadata.
			w.Header().Set("Content-Type", "application/proto")
			w.WriteHeader(http.StatusOK)
			return
		}
		key, err := s.encryptor.Decrypt(ctx, connection.CredentialCiphertext, []byte(connection.ID.String()))
		if err != nil || len(key) == 0 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		defer clear(key)
		provider := &s.cursorProvider
		if path == cursor.Catalog {
			_, data, err := provider.Selection(ctx, string(key), lease.Model, lease.Variant)
			if errors.Is(err, cursor.ErrSelectionUnavailable) {
				// The SDK can report a removed choice without exposing the rest of the catalog.
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"items":[]}`)
				return
			}
			if err != nil || bytes.Contains(data, key) {
				w.WriteHeader(cursorProviderStatus(err))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(data)
			return
		}
		version := connection.ID.String() + ":" + grant.generation
		token, err := provider.Access(ctx, version, string(key))
		if err != nil {
			w.WriteHeader(cursorProviderStatus(err))
			return
		}
		if path == cursor.Exchange {
			// The runner creates its own loopback session credential.
			w.WriteHeader(http.StatusNoContent)
			return
		}
		switch path {
		case cursor.Stream:
			var upstream uuid.UUID
			var deadline time.Time
			err = grant.authorize(db, func(tx *gorm.DB, a *models.FactoryCursorRunLease, _ *models.CursorConnection) error {
				if err := a.OpenStream(tx, streamID); err != nil {
					return err
				}
				upstream = *a.UpstreamID
				deadline = *a.GrantExpiresAt
				return nil
			})
			if err != nil {
				w.WriteHeader(cursorGrantStatus(err))
				return
			}
			watchDone := make(chan struct{})
			controller := http.NewResponseController(w)
			go func() {
				defer close(watchDone)
				grant.watchStream(ctx, upstream, deadline, func() {
					// Leave time to finish an unblocked response, but interrupt stalled writes.
					_ = controller.SetWriteDeadline(time.Now().Add(500 * time.Millisecond))
					cancel()
				})
			}()
			defer func() {
				cancel()
				<-watchDone // The watcher must stop using the response before the handler returns.
				releaseCursorStream(ctx, grant.task, upstream)
			}()
			body = cursor.StreamBody(upstream)
		case cursor.Bidi:
			if msg.Sequence == 0 {
				model, _, err := provider.Selection(ctx, string(key), lease.Model, lease.Variant)
				if err != nil {
					w.WriteHeader(cursorProviderStatus(err))
					return
				}
				if !msg.Allows(model) {
					w.WriteHeader(http.StatusUnprocessableEntity)
					return
				}
				body, _, err = grant.appendMessage(ctx, msg)
				if err != nil {
					w.WriteHeader(cursorGrantStatus(err))
					return
				}
			}
		}
		resp, err := provider.RPC(ctx, path, version, token, body, r.Header)
		if err != nil {
			status := cursorProviderStatus(err)
			if msg != nil {
				log.WithFields(log.Fields{
					"task_id": grant.task, "sequence": msg.Sequence, "status": status,
				}).Warn("Grok Build upstream append failed")
			}
			w.WriteHeader(status)
			return
		}
		defer resp.Body.Close()
		for _, h := range []string{"Content-Type", "Connect-Protocol-Version"} {
			if v := resp.Header.Get(h); v != "" && !strings.Contains(v, token) && !strings.Contains(v, string(key)) {
				w.Header().Set(h, v)
			}
		}
		w.WriteHeader(http.StatusOK)
		copyCursorResponse(ctx, w, resp.Body, key, []byte(token))
	}
}

func validCursorRequest(r *http.Request, path string, body []byte) bool {
	if r.URL.RawQuery != "" || r.URL.RawPath != "" || r.Header.Get("Content-Encoding") != "" || r.Header.Get("Connect-Content-Encoding") != "" {
		return false
	}
	kind := r.Header.Get("Content-Type")
	switch path {
	case cursor.Catalog:
		return len(body) == 0
	case cursor.Exchange:
		return kind == "application/json" && string(body) == "{}"
	case cursor.Stream:
		return kind == "application/connect+proto" && len(body) == 43
	case cursor.Bidi:
		return kind == "application/proto"
	case cursor.Config, cursor.TeamRepos:
		return kind == "application/proto" && len(body) == 0
	case cursor.Team:
		return kind == "application/proto" && bytes.Equal(body, []byte{16, 1})
	case cursor.Privacy:
		return kind == "application/proto" && bytes.Equal(body, []byte{8, 1})
	}
	return false
}

// Cancel within three seconds of revocation or expiry. Check at least once per
// second and at the persisted deadline, with one second per check including retries.
// The opening grant supplies the runner identity. Renewals update the persisted
// deadline across replicas without extending the opening token for new requests.
func (g *cursorGrant) watchStream(ctx context.Context, upstream uuid.UUID, deadline time.Time, revoke func()) {
	const checkInterval = time.Second
	timer := time.NewTimer(min(checkInterval, time.Until(deadline)))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		nextCheck := time.Now().Add(checkInterval)
		lookup, stop := context.WithTimeout(ctx, time.Second)
		err := g.authorize(database.DB(lookup), func(_ *gorm.DB, lease *models.FactoryCursorRunLease, _ *models.CursorConnection) error {
			if lease.UpstreamID == nil || *lease.UpstreamID != upstream {
				return models.ErrCursorRunIneligible
			}
			deadline = *lease.GrantExpiresAt
			return nil
		})
		checkErr := lookup.Err()
		stop()
		if err != nil || checkErr != nil {
			if ctx.Err() == nil {
				revoke()
			}
			return
		}
		timer.Reset(min(time.Until(nextCheck), time.Until(deadline)))
	}
}

func releaseCursorStream(ctx context.Context, task, upstream uuid.UUID) {
	closeStream := func(ctx context.Context, timeout time.Duration) error {
		cleanup, stop := context.WithTimeout(ctx, timeout)
		defer stop()
		return models.CloseCursorStream(database.DB(cleanup), task, upstream)
	}
	// Release promptly on normal close without holding the response open during an outage.
	cleanup := context.WithoutCancel(ctx)
	if closeStream(cleanup, 250*time.Millisecond) == nil {
		return
	}
	go func() {
		// Cleanup must outlive request cancellation, but must stop during a prolonged outage.
		retry, stop := context.WithTimeout(cleanup, 5*time.Minute)
		defer stop()
		// The upstream ID makes retries harmless if the reservation is already gone.
		for delay := time.Second; ; delay = min(delay*2, 30*time.Second) {
			select {
			case <-retry.Done():
				log.WithField("task_id", task).Warn("Cursor stream cleanup timed out")
				return
			case <-time.After(delay):
			}
			if closeStream(retry, 5*time.Second) == nil {
				return
			}
		}
	}()
}

// Stop on an echoed credential even when it spans two HTTP reads. Hold only
// a suffix that can still become a credential, so small events flush at once.
func copyCursorResponse(ctx context.Context, w http.ResponseWriter, r io.Reader, secrets ...[]byte) {
	buf := make([]byte, 32<<10)
	var pending []byte
	for ctx.Err() == nil {
		n, err := r.Read(buf)
		if ctx.Err() != nil {
			return
		}
		pending = append(pending, buf[:n]...)
		end := len(pending)
		for _, secret := range secrets {
			if bytes.Contains(pending, secret) {
				return
			}
			if err == nil {
				for i := min(len(pending), len(secret)-1); i > 0; i-- {
					if bytes.HasSuffix(pending, secret[:i]) {
						end = min(end, len(pending)-i)
						break
					}
				}
			}
		}
		if end > 0 {
			if ctx.Err() != nil {
				return
			}
			if _, writeErr := w.Write(pending[:end]); writeErr != nil {
				return
			}
			if flushErr := http.NewResponseController(w).Flush(); flushErr != nil {
				return
			}
			pending = append(pending[:0], pending[end:]...)
		}
		if err != nil {
			return
		}
	}
}

// SDK 1.5.3 sends concurrent appends. A later message can reach a replica
// first. Wait outside the transaction and never retry a forwarded request.
var errCursorOutOfOrder = errors.New("waiting for an earlier Cursor message")
var errCursorAwaitingInitialAppend = errors.New("waiting for Cursor model validation")

func (g *cursorGrant) appendMessage(ctx context.Context, msg *cursor.Append) ([]byte, *models.CursorConnection, error) {
	deadline := time.Now().Add(cursor.RequestTimeout + time.Second)
	if g.expires.Before(deadline) {
		deadline = g.expires
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	db := database.DB(ctx)
	var connection *models.CursorConnection
	var upstream, waitingOn uuid.UUID
	var expectedSequence int64
	var sequenceKnown bool
	advance := func(tx *gorm.DB, a *models.FactoryCursorRunLease, c *models.CursorConnection) error {
		expectedSequence, sequenceKnown = a.NextSequence, true
		if waitingOn != uuid.Nil && (a.UpstreamID == nil || *a.UpstreamID != waitingOn) {
			return models.ErrCursorRunIneligible
		}
		if a.StreamID == nil && msg.Sequence == 0 {
			return errCursorOutOfOrder
		}
		if a.StreamID != nil && *a.StreamID == msg.ID && msg.Sequence > a.NextSequence && msg.Sequence-a.NextSequence <= 16 {
			if a.NextSequence == 0 && a.UpstreamID != nil {
				waitingOn = *a.UpstreamID
				return errCursorAwaitingInitialAppend
			}
			return errCursorOutOfOrder
		}
		if err := a.AppendStream(tx, msg.ID, msg.Sequence); err != nil {
			return err
		}
		upstream = *a.UpstreamID
		connection = c
		return nil
	}
	// Only model validation gets the longer wait. Database contention keeps
	// the short transaction retry limit.
	for {
		err := g.authorize(db, advance)
		if err == nil {
			return msg.Forward(upstream), connection, nil
		}
		if errors.Is(err, errCursorAwaitingInitialAppend) {
			select {
			case <-time.After(100 * time.Millisecond):
				continue
			case <-ctx.Done():
				err = ctx.Err()
			}
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			if !g.expires.After(time.Now()) {
				return nil, nil, models.ErrCursorRunIneligible
			}
			fields := log.Fields{
				"task_id": g.task, "sequence": msg.Sequence,
				"waited_for_initial_append": waitingOn != uuid.Nil,
			}
			if sequenceKnown {
				fields["expected_sequence"] = expectedSequence
			}
			log.WithFields(fields).Warn("Grok Build append timed out before forwarding")
			return nil, nil, context.DeadlineExceeded
		}
		return nil, nil, err
	}
}

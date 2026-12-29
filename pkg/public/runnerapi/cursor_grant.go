package runnerapi

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"gorm.io/gorm"
)

const cursorPurpose = "cursor_subscription_proxy"

func validCursorTask(spec api.TaskPayload, id uuid.UUID) bool {
	return spec.ID == id.String() && spec.ExecutionMode == "host" && spec.DockerImage == "" && !spec.ClaudeSubscription && !isClaudeConnectionTask(spec)
}

func (s *Server) mintCursorGrant(db *gorm.DB, task *models.RunnerTask, runner uuid.UUID, expires time.Time) (string, error) {
	var token string
	err := cursorTransaction(db, func(tx *gorm.DB) error {
		lease, c, err := models.LockCursorRun(tx, task.ID, runner)
		if err != nil {
			return err
		}
		ttl := time.Until(expires)
		if ttl <= 0 {
			return models.ErrCursorRunIneligible
		}
		token, err = s.signer.GenerateWithClaims(ttl, map[string]string{
			"purpose": cursorPurpose, "task_id": task.ID.String(), "runner_id": runner.String(),
			"org_id": c.OrganizationID.String(), "factory_id": lease.FactoryID.String(),
			"connection_id": lease.ConnectionID.String(), "generation": hex.EncodeToString(lease.CredentialVersion),
		})
		if err != nil {
			return err
		}
		return lease.Admit(tx, runner, expires)
	})
	return token, err
}

type cursorGrant struct {
	task, runner uuid.UUID
	claims       map[string]any
	generation   string
	expires      time.Time
}

func (s *Server) cursorGrant(token string) (*cursorGrant, error) {
	claims, err := s.signer.ValidateAndGetClaims(token)
	if err != nil || claims["purpose"] != cursorPurpose {
		return nil, models.ErrCursorRunIneligible
	}
	task, _ := claims["task_id"].(string)
	runner, _ := claims["runner_id"].(string)
	generation, _ := claims["generation"].(string)
	expiry, _ := claims["exp"].(float64)
	if generation == "" || expiry <= 0 {
		return nil, models.ErrCursorRunIneligible
	}
	grant := &cursorGrant{claims: claims, generation: generation, expires: time.Unix(int64(expiry), 0)}
	if grant.task, err = uuid.Parse(task); err != nil {
		return nil, err
	}
	if grant.runner, err = uuid.Parse(runner); err != nil {
		return nil, err
	}
	return grant, nil
}

func (g *cursorGrant) authorize(db *gorm.DB, apply func(*gorm.DB, *models.FactoryCursorRunLease, *models.CursorConnection) error) error {
	return cursorTransaction(db, func(tx *gorm.DB) error {
		a, c, err := models.AuthorizeCursorRun(tx, g.task, g.runner)
		if err != nil {
			return err
		}
		now := time.Now()
		if !g.expires.After(now) || a.AdmittedRunnerID == nil || a.GrantExpiresAt == nil || !a.GrantExpiresAt.After(now) ||
			g.claims["org_id"] != c.OrganizationID.String() || g.claims["factory_id"] != a.FactoryID.String() ||
			g.claims["connection_id"] != a.ConnectionID.String() || g.generation != hex.EncodeToString(a.CredentialVersion) {
			return models.ErrCursorRunIneligible
		}
		return apply(tx, a, c)
	})
}

// Release all runner locks before waiting for a work-order writer or stream
// cleanup. Never retry a provider call or a policy denial.
func cursorTransaction(db *gorm.DB, check func(*gorm.DB) error) error {
	ctx := db.Statement.Context
	streamDeadline := time.Now().Add(cursorStreamCleanupTimeout + time.Second)
	for delay := 10 * time.Millisecond; ; delay = min(delay*2, 2*time.Second) {
		err := db.Transaction(check)
		var busy *models.CodexConnectionBusyError
		wait := delay
		switch {
		case errors.Is(err, models.ErrCursorStreamBusy), errors.Is(err, errCursorAwaitingStream):
			wait = min(wait, 250*time.Millisecond, time.Until(streamDeadline))
			if wait <= 0 {
				return err
			}
		case delay > time.Second || (!errors.As(err, &busy) && !errors.Is(err, errCursorOutOfOrder)):
			return err
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func cursorGrantStatus(err error) int {
	var busy *models.CodexConnectionBusyError
	if errors.Is(err, context.DeadlineExceeded) {
		return http.StatusGatewayTimeout
	}
	if errors.As(err, &busy) || errors.Is(err, models.ErrCursorStreamBusy) || errors.Is(err, errCursorAwaitingStream) {
		return http.StatusServiceUnavailable
	}
	return http.StatusForbidden
}

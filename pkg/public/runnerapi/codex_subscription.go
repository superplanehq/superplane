package runnerapi

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/encryption"
	"github.com/superplanehq/superplane/pkg/models"
	runnerpayload "github.com/superplanehq/superplane/pkg/runners/api"
)

// Mint the run token at delivery so queue time does not consume its lifetime.
// Login tokens keep their original deadline because login leases expire in queue.
func (s *Server) refreshSubscriptionTaskToken(ctx context.Context, task *models.RunnerTask, payload []byte, stored runneraction.StoredRunnerTaskPayload) (delivery []byte, untrackedCodexCredentials bool, err error) {
	db := database.DB(ctx)
	spec := stored.TaskPayload
	if stored.CodexPublication != nil {
		if _, err := stored.ValidateCodexPublication(db, task.ID, task.OrganizationID); err != nil {
			return nil, false, err
		}
	}
	lease, err := models.FindCodexLeaseByTask(db, task.ID)
	if err != nil {
		return nil, false, err
	}
	if lease != nil && lease.RevokedAt != nil {
		return nil, false, models.ErrCodexConnectionStale
	}
	if lease == nil {
		untracked := runneraction.UsesCodexSubscription(spec.Environment)
		claude, err := models.FindClaudeRunLease(db, task.ID)
		if err != nil {
			return nil, false, err
		}
		if claude == nil {
			if isClaudeConnectionTask(spec) {
				return payload, untracked, task.RequireClaudeLoginTaskAdmission(db)
			}
			return payload, untracked, nil
		}
		if err := task.RequireSubscriptionLeaseAdmission(db); err != nil {
			return nil, false, err
		}
		return payload, untracked, nil
	}
	if lease.Login() {
		// Sign-in and catalog tasks can get provider credentials outside the proxy.
		return payload, true, nil
	}
	if lease.FactoryID == nil {
		return nil, false, models.ErrCodexConnectionStale
	}
	if err := task.RequireSubscriptionLeaseAdmission(db); err != nil {
		return nil, false, err
	}
	connection, err := models.FindFactoryCodexConnectionByID(db, lease.ConnectionID)
	if err != nil {
		return nil, false, err
	}
	if connection.RevocationPendingAt != nil || connection.Status != models.CodexConnectionStatusReady {
		return nil, false, models.ErrCodexConnectionNotReady
	}
	delivery, err = refreshTaskCredential(payload, spec, runneraction.EnvCodexSubscriptionToken, func(ttl time.Duration) (string, error) {
		scope := runneraction.CodexSubscriptionScope{
			OrganizationID: connection.OrganizationID,
			FactoryID:      *lease.FactoryID,
			ConnectionID:   connection.ID,
			TaskID:         task.ID,
			Generation:     lease.Generation,
			Refinement:     spec.IsolateRefinementEnv,
		}
		token, err := runneraction.MintCodexSubscriptionToken(s.signer, scope, ttl)
		if err != nil || stored.CodexPublication == nil {
			return token, err
		}
		if stored.CodexPublication.Scope != scope {
			return "", models.ErrCodexConnectionStale
		}
		if err := stored.CodexPublication.RecordOffer(token); err != nil {
			return "", err
		}
		plain, err := json.Marshal(stored)
		if err != nil {
			return "", err
		}
		ciphertext, err := encryption.ForDB(db, s.encryptor).Encrypt(ctx, plain, []byte(task.ID.String()))
		if err != nil {
			return "", err
		}
		if err := task.UpdateReservedPayload(db, ciphertext); err != nil {
			return "", err
		}
		return token, nil
	})
	return delivery, false, err
}

func isClaudeConnectionTask(spec runnerpayload.TaskPayload) bool {
	return slices.ContainsFunc(spec.Environment, func(v runnerpayload.EnvironmentVariable) bool {
		return v.Name == runneraction.EnvClaudeSubscriptionToken
	})
}

func refreshTaskCredential(payload []byte, spec runnerpayload.TaskPayload, name string, mint func(time.Duration) (string, error)) ([]byte, error) {
	var document map[string]json.RawMessage
	if err := json.Unmarshal(payload, &document); err != nil {
		return nil, err
	}
	timeout := runnerpayload.DefaultExecutionTimeoutSeconds
	if spec.ExecutionTimeoutSeconds != nil && *spec.ExecutionTimeoutSeconds > 0 {
		timeout = *spec.ExecutionTimeoutSeconds
	}
	token, err := mint(time.Duration(timeout) * time.Second)
	if err != nil {
		return nil, err
	}
	for i := range spec.Environment {
		if spec.Environment[i].Name == name {
			spec.Environment[i].Value = token
		}
	}
	document["environment"], err = json.Marshal(spec.Environment)
	if err != nil {
		return nil, err
	}
	return json.Marshal(document)
}

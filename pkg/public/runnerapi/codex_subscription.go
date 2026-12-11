package runnerapi

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	runnerpayload "github.com/superplanehq/superplane/pkg/runners/api"
)

// Mint the run token at delivery so queue time does not consume its lifetime.
// Login tokens keep their original deadline because login leases expire in queue.
func (s *Server) refreshSubscriptionTaskToken(ctx context.Context, task *models.RunnerTask, payload []byte, spec runnerpayload.TaskPayload) ([]byte, error) {
	db := database.DB(ctx)
	lease, err := models.FindCodexLeaseByTask(db, task.ID)
	if err != nil {
		return nil, err
	}
	if lease != nil && lease.RevokedAt != nil {
		return nil, models.ErrCodexConnectionStale
	}
	if lease == nil {
		claude, err := models.FindClaudeRunLease(db, task.ID)
		if err != nil {
			return nil, err
		}
		if claude == nil {
			if isClaudeConnectionTask(spec) {
				return payload, task.RequireClaudeLoginTaskAdmission(db)
			}
			return payload, nil
		}
		if err := task.RequireSubscriptionLeaseAdmission(db); err != nil {
			return nil, err
		}
		return refreshTaskCredential(payload, spec, runneraction.EnvClaudeSubscriptionToken, func(ttl time.Duration) (string, error) {
			return runneraction.MintClaudeSubscriptionToken(s.signer, runneraction.ClaudeSubscriptionScope{
				Purpose:        runneraction.ClaudeSubscriptionRunPurpose,
				OrganizationID: task.OrganizationID,
				ConnectionID:   claude.ConnectionID,
				TaskID:         task.ID,
				Generation:     claude.CredentialVersion,
			}, ttl)
		})
	}
	if lease.Login() {
		return payload, nil
	}
	if lease.FactoryID == nil {
		return nil, models.ErrCodexConnectionStale
	}
	if err := task.RequireSubscriptionLeaseAdmission(db); err != nil {
		return nil, err
	}
	connection, err := models.FindFactoryCodexConnectionByID(db, lease.ConnectionID)
	if err != nil {
		return nil, err
	}
	if connection.RevocationPendingAt != nil || connection.Status != models.CodexConnectionStatusReady {
		return nil, models.ErrCodexConnectionNotReady
	}
	return refreshTaskCredential(payload, spec, runneraction.EnvCodexSubscriptionToken, func(ttl time.Duration) (string, error) {
		return runneraction.MintCodexSubscriptionToken(s.signer, runneraction.CodexSubscriptionScope{
			OrganizationID: connection.OrganizationID,
			FactoryID:      *lease.FactoryID,
			ConnectionID:   connection.ID,
			TaskID:         task.ID,
			Generation:     lease.Generation,
		}, ttl)
	})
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

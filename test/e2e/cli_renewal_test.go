package e2e

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

func TestCLISignInRenewalLifecycle(t *testing.T) {
	steps := &cliSetupSteps{t: t, session: ctx.NewSession(t), dir: t.TempDir()}
	steps.signInWithoutMemberships()
	steps.ageCLICredentials(30)
	steps.runConcurrentRenewalCommands()
	for range 6 {
		steps.ageCLICredentials(30)
		steps.requireCLIIdentity()
	}
	steps.ageCLICredentials(180)
	output, err := steps.cli("whoami").CombinedOutput()
	require.Error(t, err)
	require.Contains(t, string(output), "Run superplane auth login again")
}

func (s *cliSetupSteps) ageCLICredentials(days int) {
	s.t.Helper()
	// Age both copies of the deadlines. The browser's original proof is never renewed.
	db := database.DB(s.t.Context())
	result := db.Model(&models.CLIDeviceSession{}).Where("account_id = ? AND state = ?", s.session.Account.ID, models.CLIDeviceRedeemed).Updates(map[string]any{
		"session_started_at":       gorm.Expr("session_started_at - (? * interval '24 hours')", days),
		"session_expires_at":       gorm.Expr("session_expires_at - (? * interval '24 hours')", days),
		"refresh_token_expires_at": gorm.Expr("refresh_token_expires_at - (? * interval '24 hours')", days),
	})
	require.NoError(s.t, result.Error)
	require.EqualValues(s.t, 1, result.RowsAffected)

	files, err := filepath.Glob(filepath.Join(s.dir, ".superplane.yaml.credentials", "*"))
	require.NoError(s.t, err)
	require.Len(s.t, files, 1)
	// #nosec G304 -- the CLI writes its fixture credential inside t.TempDir.
	raw, err := os.ReadFile(files[0])
	require.NoError(s.t, err)
	var record map[string]json.RawMessage
	require.NoError(s.t, json.Unmarshal(raw, &record))
	for _, field := range []string{"access_expires_at", "refresh_expires_at"} {
		var expires time.Time
		require.NoError(s.t, json.Unmarshal(record[field], &expires))
		record[field], err = json.Marshal(expires.Add(-time.Duration(days) * 24 * time.Hour))
		require.NoError(s.t, err)
	}
	raw, err = json.Marshal(record)
	require.NoError(s.t, err)
	require.NoError(s.t, os.WriteFile(files[0], raw, 0o600))
}

func (s *cliSetupSteps) runConcurrentRenewalCommands() {
	s.t.Helper()
	first, second := s.cli("whoami"), s.cli("whoami")
	var firstOutput, secondOutput bytes.Buffer
	first.Stdout, first.Stderr = &firstOutput, &firstOutput
	second.Stdout, second.Stderr = &secondOutput, &secondOutput
	require.NoError(s.t, first.Start())
	require.NoError(s.t, second.Start())
	firstErr, secondErr := first.Wait(), second.Wait()
	require.NoError(s.t, firstErr, firstOutput.String())
	require.NoError(s.t, secondErr, secondOutput.String())
	require.Contains(s.t, firstOutput.String(), s.session.Account.Email)
	require.Contains(s.t, secondOutput.String(), s.session.Account.Email)
	var pairs int64
	db := database.DB(s.t.Context())
	sessions := db.Model(&models.CLIDeviceSession{}).Select("id").Where("account_id = ?", s.session.Account.ID)
	require.NoError(s.t, db.Model(&models.CLIRefreshToken{}).Where("session_id IN (?)", sessions).Count(&pairs).Error)
	require.EqualValues(s.t, 2, pairs, "the two processes must share a single renewal")
}

func (s *cliSetupSteps) requireCLIIdentity() {
	s.t.Helper()
	output, err := s.cli("whoami").CombinedOutput()
	require.NoError(s.t, err, string(output))
	require.Contains(s.t, string(output), s.session.Account.Email)
}

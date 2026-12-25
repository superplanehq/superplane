package models

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"gorm.io/gorm"
)

func TestNumericMagicCodeLockout(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	const email = "numeric-lockout@example.com"
	const limit = 3
	issue := func(hash string) *AccountMagicCode {
		t.Helper()
		code, err := CreateAccountMagicCode(db, email, hash, time.Now().Add(time.Minute))
		require.NoError(t, err)
		return code
	}
	fail := func() {
		t.Helper()
		require.NoError(t, RecordFailedNumericAttempt(db, email, limit))
	}

	older := issue("older")
	for range limit - 1 {
		fail()
	}
	newer := issue("newer")
	selected, err := FindValidNumericMagicCode(db, email, newer.CodeHash, limit)
	require.NoError(t, err)
	fail()

	for _, code := range []*AccountMagicCode{older, newer} {
		var stored AccountMagicCode
		require.NoError(t, db.First(&stored, "id = ?", code.ID).Error)
		require.Equal(t, limit, stored.VerifyAttempts)
		require.Nil(t, stored.UsedAt)
		_, err := FindValidNumericMagicCode(db, email, code.CodeHash, limit)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	}
	consumed, err := selected.ConsumeNumeric(db, limit)
	require.NoError(t, err)
	require.False(t, consumed, "a lookup before lockout must not bypass it")

	fresh := issue("fresh")
	fail()
	eligible, err := FindValidNumericMagicCode(db, email, fresh.CodeHash, limit)
	require.NoError(t, err)
	require.Equal(t, 1, eligible.VerifyAttempts)
}

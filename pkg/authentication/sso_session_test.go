package authentication

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestMergeSSOSessionReplacesOneConnection(t *testing.T) {
	first := uuid.MustParse("11111111-1111-4111-8111-111111111111")
	second := uuid.MustParse("22222222-2222-4222-8222-222222222222")
	merged := FormatSSOSessions([]SSOSession{{ConnectionID: first, AuthUnix: 10, SubjectOnly: true}})
	secondProof := SSOSession{ConnectionID: second, AuthUnix: 20, SubjectOnly: true}
	merged = MergeSSOSession(merged, secondProof)
	firstProof := SSOSession{ConnectionID: first, AuthUnix: 30}
	merged = MergeSSOSession(merged, firstProof)

	require.Equal(t, []SSOSession{firstProof, secondProof}, ParseSSOSessions(merged))
}

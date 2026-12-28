package authentication

import (
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// SSOSession is one organization sign-in recorded on the account token.
type SSOSession struct {
	ConnectionID uuid.UUID
	AuthUnix     int64
	SubjectOnly  bool
}

// Keep the marker separate so older readers still enforce the preceding proof.
const subjectOnlyMarker = "subject-only"

// ParseSSOSessions reads the sso claim. Invalid entries are skipped.
func ParseSSOSessions(raw string) []SSOSession {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	sessions := make([]SSOSession, 0, len(parts))
	for i, part := range parts {
		connectionID, authUnix, ok := strings.Cut(part, ":")
		if !ok {
			continue
		}
		id, err := uuid.Parse(connectionID)
		if err != nil {
			continue
		}
		unix, err := strconv.ParseInt(authUnix, 10, 64)
		if err != nil {
			continue
		}
		sessions = append(sessions, SSOSession{
			ConnectionID: id,
			AuthUnix:     unix,
			SubjectOnly:  i+1 < len(parts) && parts[i+1] == subjectOnlyMarker,
		})
	}
	return sessions
}

// FormatSSOSessions writes comma-separated connection_id:auth_unix entries.
// A subject-only marker follows each entry that uses subject-based logout.
func FormatSSOSessions(sessions []SSOSession) string {
	parts := make([]string, 0, len(sessions))
	for _, session := range sessions {
		parts = append(parts, session.ConnectionID.String()+":"+strconv.FormatInt(session.AuthUnix, 10))
		if session.SubjectOnly {
			parts = append(parts, subjectOnlyMarker)
		}
	}
	return strings.Join(parts, ",")
}

// MergeSSOSession replaces the proof for one connection and keeps the others.
func MergeSSOSession(raw string, proof SSOSession) string {
	sessions := ParseSSOSessions(raw)
	replaced := false
	for i, session := range sessions {
		if session.ConnectionID == proof.ConnectionID {
			sessions[i] = proof
			replaced = true
		}
	}
	if !replaced {
		sessions = append(sessions, proof)
	}
	return FormatSSOSessions(sessions)
}

// NewestSSOSession returns the entry with the latest auth time.
func NewestSSOSession(raw string) (SSOSession, bool) {
	sessions := ParseSSOSessions(raw)
	if len(sessions) == 0 {
		return SSOSession{}, false
	}
	newest := sessions[0]
	for _, session := range sessions[1:] {
		if session.AuthUnix >= newest.AuthUnix {
			newest = session
		}
	}
	return newest, true
}

// AccountSession contains signed account cookie claims.
type AccountSession struct {
	AccountID    string
	ID           string
	IssuedAt     int64
	SessionStart time.Time
	SSO          string
}

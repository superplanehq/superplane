package authentication

import (
	"context"

	"github.com/google/uuid"
)

type PersonalTokenCredentialKind string

const (
	PersonalTokenBrowserSession PersonalTokenCredentialKind = "browser_session"
	PersonalTokenNamedBearer    PersonalTokenCredentialKind = "named_bearer"
	PersonalTokenLegacyBearer   PersonalTokenCredentialKind = "legacy_bearer"
)

// PersonalTokenCredential records the credential that authorized a request.
// It travels only in server-side context so issuance can recheck it after locking the account.
type PersonalTokenCredential struct {
	Kind            PersonalTokenCredentialKind
	SubjectID       uuid.UUID // Account ID for a browser session, user ID for a bearer.
	PasswordVersion string
	TokenHash       string
}

type personalTokenCredentialKey struct{}

func WithPersonalTokenCredential(ctx context.Context, credential PersonalTokenCredential) context.Context {
	return context.WithValue(ctx, personalTokenCredentialKey{}, credential)
}

func PersonalTokenCredentialFromContext(ctx context.Context) (PersonalTokenCredential, bool) {
	credential, ok := ctx.Value(personalTokenCredentialKey{}).(PersonalTokenCredential)
	return credential, ok
}

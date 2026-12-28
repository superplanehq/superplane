package core

import (
	"fmt"

	"github.com/google/uuid"
)

const (
	CodeNotAvailable    = "sso_not_available"
	CodeFailed          = "sso_failed"
	CodeAccessDenied    = "sso_access_denied"
	CodeAccountConflict = "sso_account_conflict"
	CodeEmailUnverified = "sso_email_unverified"
	CodeSeatLimit       = "sso_seat_limit"
	CodeNotLicensed     = "sso_not_licensed"
	CodeAccountBlocked  = "account_blocked"
)

// Failure is a sign-in result the browser can show.
// Detail is a claim source. It is never an email address.
type Failure struct {
	Code               string
	Detail             string
	AttemptedAccountID uuid.UUID // Only set when the external identity maps to this account.
}

func (f *Failure) Error() string {
	if f == nil {
		return ""
	}
	return f.Code
}

func Fail(code string) error {
	return &Failure{Code: code}
}

func FailWithDetail(code, detail string) error {
	return &Failure{Code: code, Detail: detail}
}

func CodeOf(err error) string {
	if failure, ok := err.(*Failure); ok {
		return failure.Code
	}
	return ""
}

func DetailOf(err error) string {
	if failure, ok := err.(*Failure); ok {
		return failure.Detail
	}
	return ""
}

func WrapFailed(err error) error {
	if err == nil {
		return nil
	}
	if CodeOf(err) != "" {
		return err
	}
	return fmt.Errorf("%w", Fail(CodeFailed))
}

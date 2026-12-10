package models

import "errors"

// SubscriptionAdmissionError requires a correction before the attempt can run.
// Lock contention and database errors do not use this type.
type SubscriptionAdmissionError struct {
	message string
	// kind is a more general error that this error also matches.
	kind error
}

func (e *SubscriptionAdmissionError) Error() string {
	return e.message
}

func (e *SubscriptionAdmissionError) Is(target error) bool {
	return e.kind != nil && target == e.kind
}

func IsPermanentSubscriptionAdmissionError(err error) bool {
	var admissionError *SubscriptionAdmissionError
	return errors.As(err, &admissionError)
}

func newSubscriptionAdmissionError(message string) error {
	return &SubscriptionAdmissionError{message: message}
}

// newSubscriptionAdmissionErrorKind returns an error with its own message
// that errors.Is also matches to kind.
func newSubscriptionAdmissionErrorKind(message string, kind error) error {
	return &SubscriptionAdmissionError{message: message, kind: kind}
}

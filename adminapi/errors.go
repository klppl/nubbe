package adminapi

import "errors"

var (
	// ErrNotFound reports that the requested user or network does not exist.
	ErrNotFound = errors.New("not found")
	// ErrForbidden reports that the caller is not allowed to perform the action.
	ErrForbidden = errors.New("forbidden")
	// ErrInvalid reports invalid input or a violated constraint.
	ErrInvalid = errors.New("invalid")
	// ErrUnauthorized reports missing or invalid authentication credentials.
	ErrUnauthorized = errors.New("unauthorized")
	// ErrNotImplemented reports that the backend does not support the call.
	ErrNotImplemented = errors.New("not implemented")
)

type invalidError struct {
	msg string
}

func (e *invalidError) Error() string { return e.msg }
func (e *invalidError) Unwrap() error { return ErrInvalid }

// InvalidError wraps ErrInvalid with a user-facing validation message.
func InvalidError(msg string) error {
	if msg == "" {
		return ErrInvalid
	}
	return &invalidError{msg: msg}
}

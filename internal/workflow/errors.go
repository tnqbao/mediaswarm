package workflow

import "errors"

var (
	ErrNotFound          = errors.New("workflow not found")
	ErrInvalidTransition = errors.New("invalid workflow state transition")
	ErrApprovalRequired  = errors.New("state transition requires explicit approval record")
	ErrConflict          = errors.New("optimistic version conflict")
	ErrDigestMismatch    = errors.New("revision digest mismatch")
)

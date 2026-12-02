package services

import (
	"errors"
	"fmt"
)

var (
	// ErrAlreadyCheckedIn is returned when a guest is already checked in (FIFO conflict).
	ErrAlreadyCheckedIn = errors.New("guest already checked in")

	// ErrSeatOverlap is returned when a seat assignment overlaps with another guest.
	ErrSeatOverlap = errors.New("seat overlaps with another guest")

	// ErrGuestNotFound is returned when the guest does not exist in the wedding.
	ErrGuestNotFound = errors.New("guest not found")

	// ErrGuestPatchInvalid is returned when a sparse guest write carries a
	// value the API refuses.
	ErrGuestPatchInvalid = errors.New("invalid guest patch")

	ErrTableNotFound   = errors.New("table not found")
	ErrInvalidGuestPax = errors.New("guest pax must be at least 1")
	ErrSeatRange       = errors.New("seat range exceeds table capacity")
	// ErrTableFull is a headcount over capacity. It wraps ErrSeatRange for the
	// HTTP mapping but stays retryable in sync: another guest may leave the table.
	ErrTableFull       = fmt.Errorf("table is full: %w", ErrSeatRange)
	ErrSSECapacity     = errors.New("too many streams for wedding")
	ErrSSEUserCapacity = errors.New("too many streams for user")

	// ErrGuestCapExceeded is returned when adding guests would cross the cap.
	ErrGuestCapExceeded = errors.New("guest limit exceeded")

	// ErrTableCapExceeded is returned when creating a table would cross
	// MaxLayoutTables, which the layout save already rejects.
	ErrTableCapExceeded = fmt.Errorf("table limit reached (max %d)", MaxLayoutTables)

	// ErrGuestIDTaken is returned when a client-chosen guest ID already
	// belongs to another wedding.
	ErrGuestIDTaken = errors.New("guest ID already in use")

	// errTextInvalid is what every text validator returns for such a value; the
	// handlers map it to a 400.
	errTextInvalid = errors.New("text must be valid UTF-8 without NUL bytes")

	// errSyncCreateNameRequired fails a malformed create inside the transaction,
	// after the existence check, so a retried create for a stored guest still merges.
	errSyncCreateNameRequired = errors.New("name is required")

	// errSyncCreateDeleted marks a create of an id this wedding tombstoned.
	errSyncCreateDeleted = errors.New("guest was deleted")

	// errTooManyAttempts is returned by the per-IP and per-account login caps.
	errTooManyAttempts = errors.New("too many attempts, please try again later")
)

// ErrTokenRejected wraps every reason a presented access or refresh token is
// refused (bad, expired, revoked, blacklisted, stale version, replayed).
// Handlers map it to 401; any other auth error is an outage and maps to 503.
var ErrTokenRejected = errors.New("invalid or expired token")

// SelectWedding sentinels; handlers map them to 401/403.
var (
	ErrAdminNotFound   = errors.New("admin not found")
	ErrNoWeddingAccess = errors.New("no access to this wedding")
)

// ErrInvalidCredentials is returned by Login for an unknown email or a wrong
// password. Any other login error is an outage, not a rejection.
var ErrInvalidCredentials = errors.New("invalid credentials")

// ErrWeddingNotFound is returned by report generation when the wedding row
// does not exist.
var ErrWeddingNotFound = errors.New("wedding not found")

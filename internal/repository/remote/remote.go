// Package remote provides the shared error type for failures that happen while
// talking to an upstream remote (a git host or a helm chart repository), as
// opposed to failures caused by the request itself.
package remote

import (
	"context"
	"errors"
	"fmt"
	"net"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// UnavailableError marks a fetch where the remote itself failed to
// answer properly: it was unreachable, timed out, or failed at the transport
// or TLS level. The caller's request was not the problem, so retrying may
// succeed - this error maps to HTTP 502 in the API error handling.
type UnavailableError struct {
	Remote string
	err    error
}

// NewUnavailableError wraps reason, the underlying transport failure, in a
// UnavailableError for the given remote. The original error stays reachable
// via [errors.Unwrap], so callers can still match sentinel errors in it.
func NewUnavailableError(remote string, reason error) *UnavailableError {
	return &UnavailableError{Remote: remote, err: reason}
}

func (e *UnavailableError) Error() string {
	return fmt.Sprintf("upstream %s failed to respond: %s", e.Remote, e.err)
}

// Unwrap returns the underlying transport failure.
func (e *UnavailableError) Unwrap() error {
	return e.err
}

// RecordSpanError marks span as failed when err is non-nil, so remote
// operations that fail are visible as errors in traces. Pass the address of
// the named return error so every exit path is covered by a single call.
func RecordSpanError(span trace.Span, err *error) {
	if *err != nil {
		span.RecordError(*err)
		span.SetStatus(codes.Error, (*err).Error())
	}
}

// IsUpstreamFailure classifies err as a remote availability failure. It
// covers the transport-level errors that surface from both the go-git
// transports and the helm chart repository getter: deadline exceeded and any
// [net.Error] (connection refused, DNS failures, TLS handshake problems,
// i/o timeouts). Application-level statuses (401, 403, 404, ...) are not
// upstream failures and must be classified by the caller.
func IsUpstreamFailure(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}

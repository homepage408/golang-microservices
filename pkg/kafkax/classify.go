package kafkax

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/homepage408/golang-microservices/pkg/apperror"
)

type permanentError struct{ reason string }

func (e *permanentError) Error() string { return e.reason }

// Permanent returns an error for a message that can never be handled. The
// reason is stored in the dead letter queue and in logs, so it must not contain
// personal data.
func Permanent(reason string) error { return &permanentError{reason} }

type errorKind int

const (
	// kindOther is retried a few times, then the message is given up.
	kindOther errorKind = iota
	// kindPermanent is not retried.
	kindPermanent
	// kindUnavailable says nothing about the message. It is held until the
	// dependency is back.
	kindUnavailable
)

func classify(err error) errorKind {
	var permanent *permanentError
	if errors.As(err, &permanent) {
		return kindPermanent
	}
	if isUnavailable(err) {
		return kindUnavailable
	}
	return kindOther
}

func isUnavailable(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		var connectErr *pgconn.ConnectError
		return errors.As(err, &connectErr) ||
			strings.HasPrefix(pgErr.Code, "08") || // connection exception
			strings.HasPrefix(pgErr.Code, "53") || // insufficient resources
			strings.HasPrefix(pgErr.Code, "57P") || // shutting down or starting
			pgErr.Code == "25006" // read-only, for example during a failover
	}
	var appErr *apperror.Error
	if errors.As(err, &appErr) && (appErr.Code == apperror.ServiceUnavailable || appErr.Code == apperror.UpstreamTimeout) {
		return true
	}
	switch status.Code(err) {
	case codes.Unavailable, codes.DeadlineExceeded:
		return true
	}
	var connectErr *pgconn.ConnectError
	var netErr net.Error
	return errors.As(err, &connectErr) || errors.As(err, &netErr) || pgconn.SafeToRetry(err) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed)
}

// reason describes a failure without personal data, which error texts of
// unknown origin may contain.
func reason(err error) string {
	var permanent *permanentError
	var pgErr *pgconn.PgError
	var appErr *apperror.Error
	switch {
	case errors.As(err, &permanent):
		return permanent.reason
	case errors.As(err, &pgErr):
		return "database error " + pgErr.Code
	case errors.As(err, &appErr):
		return "application error " + string(appErr.Code)
	case errors.Is(err, errPanic):
		return errPanic.Error()
	default:
		return "unknown error, see the service log"
	}
}

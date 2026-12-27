// Package apperror defines the errors that clients may see, and how each one is
// represented in gRPC and HTTP.
package apperror

import (
	"net/http"

	"google.golang.org/grpc/codes"
)

// Code identifies an error in API responses. Clients depend on these values.
type Code string

// All codes of docs/pre-coding/05-api-contract.md, section 1.3.
const (
	ValidationFailed       Code = "VALIDATION_FAILED"
	InvalidCredentials     Code = "INVALID_CREDENTIALS" //nolint:gosec // an error code, not a secret
	InvalidAccessToken     Code = "INVALID_ACCESS_TOKEN"
	InvalidRefreshToken    Code = "INVALID_REFRESH_TOKEN"
	InvalidSignature       Code = "INVALID_SIGNATURE"
	Forbidden              Code = "FORBIDDEN"
	OriginNotAllowed       Code = "ORIGIN_NOT_ALLOWED"
	NotFound               Code = "NOT_FOUND"
	MethodNotAllowed       Code = "METHOD_NOT_ALLOWED"
	EmailAlreadyRegistered Code = "EMAIL_ALREADY_REGISTERED"
	EventNotEditable       Code = "EVENT_NOT_EDITABLE"
	EventNotPublishable    Code = "EVENT_NOT_PUBLISHABLE"
	TicketsUnavailable     Code = "TICKETS_UNAVAILABLE"
	PendingBookingExists   Code = "PENDING_BOOKING_EXISTS"
	IdempotencyKeyReused   Code = "IDEMPOTENCY_KEY_REUSED"
	BookingNotPayable      Code = "BOOKING_NOT_PAYABLE"
	BookingNotCancellable  Code = "BOOKING_NOT_CANCELLABLE"
	RateLimited            Code = "RATE_LIMITED"
	Internal               Code = "INTERNAL"
	ServiceUnavailable     Code = "SERVICE_UNAVAILABLE"
	UpstreamTimeout        Code = "UPSTREAM_TIMEOUT"
)

type definition struct {
	http    int
	grpc    codes.Code
	message string
}

// definitions is the only mapping between codes, HTTP and gRPC. The messages
// are shown to clients, so they never contain internal details.
var definitions = map[Code]definition{
	ValidationFailed:       {http.StatusBadRequest, codes.InvalidArgument, "Request tidak valid"},
	InvalidCredentials:     {http.StatusUnauthorized, codes.Unauthenticated, "Email atau password salah"},
	InvalidAccessToken:     {http.StatusUnauthorized, codes.Unauthenticated, "Access token tidak valid"},
	InvalidRefreshToken:    {http.StatusUnauthorized, codes.Unauthenticated, "Sesi tidak valid, silakan login kembali"},
	InvalidSignature:       {http.StatusUnauthorized, codes.Unauthenticated, "Tanda tangan tidak valid"},
	Forbidden:              {http.StatusForbidden, codes.PermissionDenied, "Anda tidak punya akses"},
	OriginNotAllowed:       {http.StatusForbidden, codes.PermissionDenied, "Origin tidak diizinkan"},
	NotFound:               {http.StatusNotFound, codes.NotFound, "Data tidak ditemukan"},
	MethodNotAllowed:       {http.StatusMethodNotAllowed, codes.Unimplemented, "Method tidak didukung"},
	EmailAlreadyRegistered: {http.StatusConflict, codes.AlreadyExists, "Email sudah terdaftar"},
	EventNotEditable:       {http.StatusConflict, codes.FailedPrecondition, "Event yang sudah dipublikasikan tidak bisa diubah"},
	EventNotPublishable:    {http.StatusConflict, codes.FailedPrecondition, "Event belum bisa dipublikasikan"},
	TicketsUnavailable:     {http.StatusConflict, codes.FailedPrecondition, "Tiket tidak tersedia"},
	PendingBookingExists:   {http.StatusConflict, codes.AlreadyExists, "Masih ada pesanan yang belum dibayar untuk event ini"},
	IdempotencyKeyReused:   {http.StatusConflict, codes.AlreadyExists, "Idempotency-Key sudah dipakai untuk request lain"},
	BookingNotPayable:      {http.StatusConflict, codes.FailedPrecondition, "Pesanan tidak bisa dibayar"},
	BookingNotCancellable:  {http.StatusConflict, codes.FailedPrecondition, "Pesanan tidak bisa dibatalkan"},
	RateLimited:            {http.StatusTooManyRequests, codes.ResourceExhausted, "Terlalu banyak request, coba lagi nanti"},
	Internal:               {http.StatusInternalServerError, codes.Internal, "Terjadi kesalahan pada server"},
	ServiceUnavailable:     {http.StatusServiceUnavailable, codes.Unavailable, "Layanan sedang tidak tersedia"},
	UpstreamTimeout:        {http.StatusGatewayTimeout, codes.DeadlineExceeded, "Layanan terlalu lama merespons"},
}

func (c Code) definition() definition {
	if d, ok := definitions[c]; ok {
		return d
	}
	return definitions[Internal]
}

// HTTPStatus returns the status code of a response with this error.
func (c Code) HTTPStatus() int { return c.definition().http }

// Message returns the text shown to clients.
func (c Code) Message() string { return c.definition().message }

// Field explains what is wrong with one input field.
type Field struct {
	Name   string
	Reason string
}

// Error carries a code to the client and keeps its cause for the logs.
type Error struct {
	Code   Code
	Fields []Field
	cause  error
}

// New returns an error without a cause.
func New(code Code) *Error { return &Error{Code: code} }

// Wrap returns an error whose cause is only visible in logs.
func Wrap(code Code, cause error) *Error { return &Error{Code: code, cause: cause} }

// Invalid returns a VALIDATION_FAILED error for the given fields.
func Invalid(fields ...Field) *Error { return &Error{Code: ValidationFailed, Fields: fields} }

func (e *Error) Error() string {
	if e.cause == nil {
		return string(e.Code)
	}
	return string(e.Code) + ": " + e.cause.Error()
}

// Unwrap returns the cause.
func (e *Error) Unwrap() error { return e.cause }

package apperror

import (
	"context"
	"errors"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const errorDomain = "golang-microservices"

// From returns the client-facing form of any error. Everything that is not an
// *Error or an expired deadline becomes INTERNAL.
func From(err error) *Error {
	var appErr *Error
	switch {
	case errors.As(err, &appErr):
		if _, known := definitions[appErr.Code]; !known {
			return Wrap(Internal, err)
		}
		return appErr
	case errors.Is(err, context.DeadlineExceeded):
		return Wrap(UpstreamTimeout, err)
	default:
		return Wrap(Internal, err)
	}
}

// ToStatus converts an error for the wire. The cause is left out.
func ToStatus(err error) *status.Status {
	if errors.Is(err, context.Canceled) {
		return status.New(codes.Canceled, "canceled")
	}
	appErr := From(err)
	st := status.New(appErr.Code.definition().grpc, appErr.Code.Message())

	info := &errdetails.ErrorInfo{Reason: string(appErr.Code), Domain: errorDomain}
	var detailed *status.Status
	var detailErr error
	if len(appErr.Fields) == 0 {
		detailed, detailErr = st.WithDetails(info)
	} else {
		violations := make([]*errdetails.BadRequest_FieldViolation, len(appErr.Fields))
		for i, f := range appErr.Fields {
			violations[i] = &errdetails.BadRequest_FieldViolation{Field: f.Name, Reason: f.Reason}
		}
		detailed, detailErr = st.WithDetails(info, &errdetails.BadRequest{FieldViolations: violations})
	}
	if detailErr != nil {
		return st
	}
	return detailed
}

// FromStatus converts an error returned by a gRPC call. A code is only taken
// over when the service set it on purpose; other failures are classified by
// their gRPC code.
func FromStatus(err error) *Error {
	if err == nil {
		return nil
	}
	st := status.Convert(err)

	result := Wrap(Internal, err)
	switch st.Code() {
	case codes.Unavailable:
		result.Code = ServiceUnavailable
	case codes.DeadlineExceeded:
		result.Code = UpstreamTimeout
	}
	for _, detail := range st.Details() {
		switch d := detail.(type) {
		case *errdetails.ErrorInfo:
			if _, known := definitions[Code(d.GetReason())]; known && d.GetDomain() == errorDomain {
				result.Code = Code(d.GetReason())
			}
		case *errdetails.BadRequest:
			for _, v := range d.GetFieldViolations() {
				result.Fields = append(result.Fields, Field{Name: v.GetField(), Reason: v.GetReason()})
			}
		}
	}
	return result
}

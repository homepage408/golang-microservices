package http

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/homepage408/golang-microservices/pkg/apperror"
	"github.com/homepage408/golang-microservices/pkg/requestid"
)

// statusClientClosedRequest is only logged; the client is already gone.
const statusClientClosedRequest = 499

type dataResponse struct {
	Data any `json:"data"`
}

type errorResponse struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code      apperror.Code `json:"code"`
	Message   string        `json:"message"`
	RequestID string        `json:"request_id"`
	Details   []errorDetail `json:"details,omitempty"`
}

type errorDetail struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
}

func writeData(c *gin.Context, status int, data any) {
	c.JSON(status, dataResponse{Data: data})
}

// writeError ends the request. The cause of err only reaches the access log.
func writeError(c *gin.Context, err error) {
	_ = c.Error(err)
	if errors.Is(c.Request.Context().Err(), context.Canceled) {
		c.AbortWithStatus(statusClientClosedRequest)
		return
	}
	appErr := apperror.From(err)
	body := errorBody{
		Code:      appErr.Code,
		Message:   appErr.Code.Message(),
		RequestID: requestid.FromContext(c.Request.Context()),
	}
	for _, f := range appErr.Fields {
		body.Details = append(body.Details, errorDetail{Field: f.Name, Reason: f.Reason})
	}
	c.AbortWithStatusJSON(appErr.Code.HTTPStatus(), errorResponse{Error: body})
}

// readJSON decodes a body that holds exactly one JSON object without unknown
// fields.
func readJSON(c *gin.Context, into any) error {
	mediaType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return apperror.Invalid(apperror.Field{Name: "Content-Type", Reason: "must_be_json"})
	}
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return invalidBody(err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return invalidBody(err)
	}
	return nil
}

func invalidBody(cause error) error {
	reason := "malformed"
	var tooLarge *http.MaxBytesError
	if errors.As(cause, &tooLarge) {
		reason = "too_large"
	}
	return apperror.Invalid(apperror.Field{Name: "body", Reason: reason})
}

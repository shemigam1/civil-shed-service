package httpx

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/shemigami/civil-shed-service/internal/request"
	"github.com/shemigami/civil-shed-service/internal/validator"
)

// Error codes shared across modules. Modules define their own codes for
// domain errors (e.g. "otp_invalid", "not_verified") with the same shape.
// Codes are part of the API contract: the client switches on them, so never
// rename one, only add new ones.
const (
	CodeBadRequest       = "bad_request"
	CodeValidationFailed = "validation_failed"
	CodeUnauthorized     = "unauthorized"
	CodeForbidden        = "forbidden"
	CodeCrossOrigin      = "cross_origin_request"
	CodeNotFound         = "not_found"
	CodeMethodNotAllowed = "method_not_allowed"
	CodeConflict         = "conflict"
	CodeRateLimited      = "rate_limited"
	CodeInternal         = "internal_error"
)

// Error is an error that is safe to show to the client. Anything else that
// reaches WriteError is logged and replaced with a generic 500.
type Error struct {
	Status  int
	Code    string
	Message string
	Fields  map[string]string
	// Headers are added to the response, e.g. Allow or Retry-After.
	Headers http.Header
}

func (e *Error) Error() string {
	return fmt.Sprintf("%d %s: %s", e.Status, e.Code, e.Message)
}

// NewError builds a client-facing error.
func NewError(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

func BadRequest(message string) *Error {
	return NewError(http.StatusBadRequest, CodeBadRequest, message)
}

func Unauthorized() *Error {
	return NewError(http.StatusUnauthorized, CodeUnauthorized, "You need to sign in to do that.")
}

func Forbidden(message string) *Error {
	return NewError(http.StatusForbidden, CodeForbidden, message)
}

func NotFound() *Error {
	return NewError(http.StatusNotFound, CodeNotFound, "The requested resource could not be found.")
}

// RateLimited is a 429 with Retry-After (whole seconds, rounded up).
func RateLimited(retryAfter time.Duration) *Error {
	secs := int(math.Ceil(retryAfter.Seconds()))
	e := NewError(http.StatusTooManyRequests, CodeRateLimited,
		fmt.Sprintf("Too many requests. Try again in %d seconds.", secs))
	e.Headers = http.Header{"Retry-After": {strconv.Itoa(secs)}}
	return e
}

func MethodNotAllowed(method string, allow string) *Error {
	e := NewError(http.StatusMethodNotAllowed, CodeMethodNotAllowed,
		fmt.Sprintf("The %s method is not supported for this resource.", method))
	if allow != "" {
		e.Headers = http.Header{"Allow": {allow}}
	}
	return e
}

func Conflict(message string) *Error {
	return NewError(http.StatusConflict, CodeConflict, message)
}

// Validation turns validator output into a 422. Field errors go in fields;
// general errors are joined into the message.
func Validation(v validator.Validator) *Error {
	message := "Some fields are invalid."
	if len(v.Errors) > 0 {
		message = strings.Join(v.Errors, " ")
	}
	return &Error{
		Status:  http.StatusUnprocessableEntity,
		Code:    CodeValidationFailed,
		Message: message,
		Fields:  v.FieldErrors,
	}
}

type errorBody struct {
	Error errorPayload `json:"error"`
}

type errorPayload struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields,omitempty"`
}

// WriteError writes err in the API's error format:
//
//	{"error": {"code": "...", "message": "...", "fields": {...}}}
//
// *Error values are sent as they are. Request-decoding errors become 400s.
// Anything else is logged with a stack trace and sent as a generic 500, so
// internal details never reach the client.
func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	var apiErr *Error
	var badReq *request.BadRequestError

	switch {
	case errors.As(err, &apiErr):
	case errors.As(err, &badReq):
		apiErr = BadRequest(badReq.Message)
	default:
		Logger(r.Context()).Error(err.Error(),
			slog.Group("request", "method", r.Method, "url", r.URL.String()),
			"trace", string(debug.Stack()),
		)
		apiErr = NewError(http.StatusInternalServerError, CodeInternal,
			"The server encountered a problem and could not process your request.")
	}

	if apiErr.Status >= 500 && apiErr.Code != CodeInternal {
		Logger(r.Context()).Error(apiErr.Error())
	}

	body := errorBody{Error: errorPayload{
		Code:    apiErr.Code,
		Message: apiErr.Message,
		Fields:  apiErr.Fields,
	}}

	if writeErr := JSONWithHeaders(w, apiErr.Status, body, apiErr.Headers); writeErr != nil {
		Logger(r.Context()).Error("write error response", "error", writeErr)
	}
}

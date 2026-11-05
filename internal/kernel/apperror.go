// Package kernel is the shared domain kernel: common errors and pagination
// used by every module. It depends on the standard library only.
package kernel

import (
	"errors"
	"net/http"
)

// Domain-level sentinel errors. Application code wraps them with context via
// Wrap or fmt.Errorf("...: %w", err); the HTTP layer maps them to RFC 9457
// problem codes, so domain code never knows about HTTP.
var (
	ErrNotFound              = errors.New("not found")
	ErrConflict              = errors.New("conflict")
	ErrInvalidState          = errors.New("invalid state")
	ErrValidation            = errors.New("validation failed")
	ErrForbidden             = errors.New("forbidden")
	ErrPreconditionFailed    = errors.New("precondition failed")
	ErrBadRequest            = errors.New("bad request")
	ErrUnauthorized          = errors.New("unauthorized")
	ErrDuplicateDocument     = errors.New("duplicate document")
	ErrTaskAlreadyClaimed    = errors.New("task already claimed")
	ErrTaskNotClaimedByYou   = errors.New("task not claimed by you")
	ErrPreconditionRequired  = errors.New("precondition required")
	ErrRateLimited           = errors.New("rate limited")
	ErrAccountLocked         = errors.New("account locked")
	ErrInvalidCredentials    = errors.New("invalid credentials")
	ErrRefreshInvalid        = errors.New("refresh invalid")
	ErrRefreshReused         = errors.New("refresh reused")
	ErrRequiredFieldsMissing = errors.New("required fields missing")
	ErrChecksumMismatch      = errors.New("checksum mismatch")
	ErrPayloadTooLarge       = errors.New("payload too large")
	ErrUnsupportedMediaType  = errors.New("unsupported media type")
	ErrDependencyUnavailable = errors.New("dependency unavailable")
)

// FieldError describes one invalid field in a validation failure.
type FieldError struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ValidationError carries field-level details and unwraps to ErrValidation.
type ValidationError struct {
	Detail string
	Fields []FieldError
}

func (e *ValidationError) Error() string { return e.Detail }
func (e *ValidationError) Unwrap() error { return ErrValidation }

// AppError is a typed domain error that carries the RFC 9457 problem `code`
// clients branch on. Domain and application code return these (or wrap
// sentinels); the HTTP layer renders them without re-interpreting.
type AppError struct {
	Code    ErrorCode
	Status  int
	Detail  string
	Fields  []FieldError
	Details map[string]any
	Err     error
}

func (e *AppError) Error() string {
	if e.Detail != "" {
		return string(e.Code) + ": " + e.Detail
	}
	if e.Err != nil {
		return string(e.Code) + ": " + e.Err.Error()
	}
	return string(e.Code)
}

func (e *AppError) Unwrap() error { return e.Err }

// HTTPStatus reports the HTTP status for this error.
func (e *AppError) HTTPStatus() int {
	if e.Status != 0 {
		return e.Status
	}
	return statusForCode(e.Code)
}

// NewAppError builds a typed error for an explicit problem code.
func NewAppError(code ErrorCode, detail string) *AppError {
	return &AppError{Code: code, Status: statusForCode(code), Detail: detail}
}

// WithDetails attaches structured details (merged, never nil-map panics).
func (e *AppError) WithDetails(details map[string]any) *AppError {
	if e.Details == nil {
		e.Details = map[string]any{}
	}
	for k, v := range details {
		e.Details[k] = v
	}
	return e
}

// WithFields attaches field-level validation details.
func (e *AppError) WithFields(fields []FieldError) *AppError {
	e.Fields = fields
	return e
}

// Wrap annotates a sentinel with context while preserving its code mapping.
func Wrap(sentinel error, msg string) *AppError {
	code := CodeOf(sentinel)
	detail := msg
	if sentinel != nil && msg == "" {
		detail = sentinel.Error()
	}
	return &AppError{Code: code, Status: statusForCode(code), Detail: detail, Err: sentinel}
}

// Constructors for every problem code in api/openapi.yaml.

func BadRequest(detail string) *AppError {
	return NewAppError(CodeBadRequest, detail)
}

func Unauthorized(detail string) *AppError {
	return NewAppError(CodeUnauthorized, detail)
}

func Forbidden(detail string) *AppError {
	return NewAppError(CodeForbidden, detail)
}

func NotFound(detail string) *AppError {
	if detail == "" {
		detail = "resource not found"
	}
	return NewAppError(CodeNotFound, detail)
}

func Conflict(detail string) *AppError { return NewAppError(CodeConflict, detail) }

func DuplicateDocument(detail string) *AppError {
	return NewAppError(CodeDuplicateDocument, detail)
}

func InvalidState(detail string) *AppError { return NewAppError(CodeInvalidState, detail) }

func TaskAlreadyClaimed(detail string, details map[string]any) *AppError {
	return NewAppError(CodeTaskAlreadyClaimed, detail).WithDetails(details)
}

func TaskNotClaimedByYou(detail string) *AppError {
	return NewAppError(CodeTaskNotClaimedByYou, detail)
}

func PreconditionFailed(detail string) *AppError {
	return NewAppError(CodePreconditionFailed, detail)
}

func PreconditionRequired(detail string) *AppError {
	return NewAppError(CodePreconditionRequired, detail)
}

func PayloadTooLarge(detail string) *AppError {
	return NewAppError(CodePayloadTooLarge, detail)
}

func UnsupportedMediaType(detail string) *AppError {
	return NewAppError(CodeUnsupportedMediaType, detail)
}

func ValidationFailed(detail string, fields []FieldError) *AppError {
	return NewAppError(CodeValidationFailed, detail).WithFields(fields)
}

func RequiredFieldsMissing(detail string, fields []FieldError) *AppError {
	return NewAppError(CodeRequiredFieldsMissing, detail).WithFields(fields)
}

func ChecksumMismatch(detail string) *AppError {
	return NewAppError(CodeChecksumMismatch, detail)
}

func AccountLocked(detail string) *AppError {
	return NewAppError(CodeAccountLocked, detail)
}

func RateLimited(detail string) *AppError { return NewAppError(CodeRateLimited, detail) }

func Internal(detail string) *AppError { return NewAppError(CodeInternalError, detail) }

func DependencyUnavailable(detail string, inner error) *AppError {
	e := NewAppError(CodeDependencyUnavailable, detail)
	e.Err = inner
	return e
}

func InvalidCredentials(detail string) *AppError {
	if detail == "" {
		detail = "invalid login or password"
	}
	return NewAppError(CodeInvalidCredentials, detail)
}

func RefreshInvalid(detail string) *AppError {
	return NewAppError(CodeRefreshInvalid, detail)
}

func RefreshReused(detail string) *AppError {
	return NewAppError(CodeRefreshReused, detail)
}

// CodeOf unwraps err to its problem code, defaulting to internal_error.
func CodeOf(err error) ErrorCode {
	if err == nil {
		return CodeInternalError
	}
	var ae *AppError
	if errors.As(err, &ae) {
		return ae.Code
	}
	var ve *ValidationError
	if errors.As(err, &ve) {
		return CodeValidationFailed
	}
	switch {
	case errors.Is(err, ErrNotFound):
		return CodeNotFound
	case errors.Is(err, ErrForbidden):
		return CodeForbidden
	case errors.Is(err, ErrUnauthorized):
		return CodeUnauthorized
	case errors.Is(err, ErrInvalidCredentials):
		return CodeInvalidCredentials
	case errors.Is(err, ErrRefreshInvalid):
		return CodeRefreshInvalid
	case errors.Is(err, ErrRefreshReused):
		return CodeRefreshReused
	case errors.Is(err, ErrAccountLocked):
		return CodeAccountLocked
	case errors.Is(err, ErrRateLimited):
		return CodeRateLimited
	case errors.Is(err, ErrDuplicateDocument):
		return CodeDuplicateDocument
	case errors.Is(err, ErrTaskAlreadyClaimed):
		return CodeTaskAlreadyClaimed
	case errors.Is(err, ErrTaskNotClaimedByYou):
		return CodeTaskNotClaimedByYou
	case errors.Is(err, ErrConflict):
		return CodeConflict
	case errors.Is(err, ErrInvalidState):
		return CodeInvalidState
	case errors.Is(err, ErrPreconditionFailed):
		return CodePreconditionFailed
	case errors.Is(err, ErrPreconditionRequired):
		return CodePreconditionRequired
	case errors.Is(err, ErrValidation):
		return CodeValidationFailed
	case errors.Is(err, ErrRequiredFieldsMissing):
		return CodeRequiredFieldsMissing
	case errors.Is(err, ErrChecksumMismatch):
		return CodeChecksumMismatch
	case errors.Is(err, ErrPayloadTooLarge):
		return CodePayloadTooLarge
	case errors.Is(err, ErrUnsupportedMediaType):
		return CodeUnsupportedMediaType
	case errors.Is(err, ErrDependencyUnavailable):
		return CodeDependencyUnavailable
	case errors.Is(err, ErrBadRequest):
		return CodeBadRequest
	default:
		return CodeInternalError
	}
}

// StatusOf unwraps err to its HTTP status, defaulting to 500.
func StatusOf(err error) int {
	if err == nil {
		return http.StatusOK
	}
	var ae *AppError
	if errors.As(err, &ae) {
		return ae.HTTPStatus()
	}
	var ve *ValidationError
	if errors.As(err, &ve) {
		return http.StatusUnprocessableEntity
	}
	return statusForCode(CodeOf(err))
}

// ValidationFields extracts field errors from a validation failure, if any.
func ValidationFields(err error) []FieldError {
	var ve *ValidationError
	if errors.As(err, &ve) {
		return ve.Fields
	}
	var ae *AppError
	if errors.As(err, &ae) {
		return ae.Fields
	}
	return nil
}

// DetailOf extracts the human-readable detail, falling back to err text.
func DetailOf(err error) string {
	var ae *AppError
	if errors.As(err, &ae) && ae.Detail != "" {
		return ae.Detail
	}
	var ve *ValidationError
	if errors.As(err, &ve) && ve.Detail != "" {
		return ve.Detail
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

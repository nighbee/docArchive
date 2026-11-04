package httpserver

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/gofiber/fiber/v2"

	"docarchive/internal/kernel"
)

// Problem is an RFC 9457 error body with the machine-readable `code` clients branch on.
type Problem struct {
	Type      string              `json:"type"`
	Title     string              `json:"title"`
	Status    int                 `json:"status"`
	Code      string              `json:"code"`
	Detail    string              `json:"detail,omitempty"`
	RequestID string              `json:"request_id,omitempty"`
	Errors    []kernel.FieldError `json:"errors,omitempty"`
	Details   map[string]any      `json:"details,omitempty"`
}

// NewProblem builds a problem for an explicit status and code; return it from a handler.
func NewProblem(status int, code, detail string) *Problem {
	return &Problem{Status: status, Code: code, Title: http.StatusText(status), Detail: detail}
}

func (p *Problem) Error() string { return p.Code + ": " + p.Detail }

// errorHandler converts any returned error into application/problem+json.
func errorHandler(log interface{ Error(string, ...any) }) fiber.ErrorHandler {
	return func(c *fiber.Ctx, err error) error {
		p := toProblem(err)
		if p.Status >= 500 {
			log.Error("request failed", "err", err, "path", c.Path(), "request_id", requestID(c))
		}
		p.Type = "about:blank#" + p.Code
		p.RequestID = requestID(c)
		// Marshal first: c.JSON would reset Content-Type to application/json,
		// breaking the RFC 9457 contract (TC-SEC-01).
		body, merr := json.Marshal(p)
		if merr != nil {
			body = []byte(`{"status":500,"code":"internal_error","title":"Internal Server Error"}`)
			p.Status = 500
		}
		c.Set(fiber.HeaderContentType, "application/problem+json")
		return c.Status(p.Status).Send(body)
	}
}

// MapError is the centralized domain->problem mapper handlers use explicitly.
func MapError(err error) *Problem { return toProblem(err) }

// toProblem converts any domain/application error into an RFC 9457 problem.
// Unknown errors become internal_error with no leak of internals.
func toProblem(err error) *Problem {
	var p *Problem
	if errors.As(err, &p) {
		if p.Status == 0 {
			p.Status = kernel.StatusOf(err)
		}
		if p.Code == "" {
			p.Code = string(kernel.CodeOf(err))
		}
		return p
	}
	var fe *fiber.Error
	if errors.As(err, &fe) {
		return NewProblem(fe.Code, fiberCode(fe.Code), fe.Message)
	}
	var ve *kernel.ValidationError
	if errors.As(err, &ve) {
		pr := NewProblem(http.StatusUnprocessableEntity, string(kernel.CodeValidationFailed), ve.Detail)
		pr.Errors = ve.Fields
		return pr
	}
	code := kernel.CodeOf(err)
	status := kernel.StatusOf(err)
	pr := NewProblem(status, string(code), kernel.DetailOf(err))
	if fields := kernel.ValidationFields(err); len(fields) > 0 {
		pr.Errors = fields
	}
	if ae := kernelAppError(err); ae != nil && len(ae.Details) > 0 {
		pr.Details = ae.Details
	}
	if code == kernel.CodeInternalError {
		pr.Detail = "report request_id to support"
	}
	return pr
}

func kernelAppError(err error) *kernel.AppError {
	var ae *kernel.AppError
	if errors.As(err, &ae) {
		return ae
	}
	return nil
}

func fiberCode(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "bad_request"
	case http.StatusUnauthorized:
		return "unauthorized"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusMethodNotAllowed:
		return "method_not_allowed"
	case http.StatusRequestEntityTooLarge:
		return "payload_too_large"
	case http.StatusUnsupportedMediaType:
		return "unsupported_media_type"
	case http.StatusTooManyRequests:
		return "rate_limited"
	default:
		return "internal_error"
	}
}

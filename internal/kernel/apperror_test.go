package kernel

import (
	"errors"
	"fmt"
	"testing"
)

func TestETagFormatParse(t *testing.T) {
	if got := FormatVersion(3); got != `"v3"` {
		t.Fatalf("got %q", got)
	}
	for _, tc := range []struct {
		in   string
		want int
		ok   bool
	}{
		{`"v1"`, 1, true},
		{`"v42"`, 42, true},
		{`v7`, 7, true},
		{`7`, 7, true},
		{`"v0"`, 0, false},
		{`"x"`, 0, false},
		{``, 0, false},
	} {
		got, ok := ParseETag(tc.in)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Fatalf("ParseETag(%q) = %d,%v want %d,%v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestParseIfMatch(t *testing.T) {
	tests := []struct {
		name    string
		header  string
		want    int
		wantErr bool
		code    ErrorCode
	}{
		{name: "ok", header: `"v3"`, want: 3},
		{name: "bare", header: `v2`, want: 2},
		{name: "first of list", header: `"v4", "v5"`, want: 4},
		{name: "missing needs 428", header: "", wantErr: true, code: CodePreconditionRequired},
		{name: "weak unsupported", header: `W/"v3"`, wantErr: true, code: CodeBadRequest},
		{name: "star unsupported", header: `*`, wantErr: true, code: CodeBadRequest},
		{name: "garbage", header: `"nope"`, wantErr: true, code: CodeBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseIfMatch(tt.header)
			if tt.wantErr {
				if err == nil {
					t.Fatal("want error")
				}
				if CodeOf(err) != tt.code {
					t.Fatalf("want code %s, got %s", tt.code, CodeOf(err))
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected: %v", err)
			}
			if got != tt.want {
				t.Fatalf("got %d want %d", got, tt.want)
			}
		})
	}
}

func TestCheckPrecondition(t *testing.T) {
	if err := CheckPrecondition(3, 3); err != nil {
		t.Fatalf("match must pass: %v", err)
	}
	err := CheckPrecondition(2, 3)
	if err == nil {
		t.Fatal("mismatch must fail")
	}
	if CodeOf(err) != CodePreconditionFailed || StatusOf(err) != 412 {
		t.Fatalf("want 412 precondition_failed, got %v %d", CodeOf(err), StatusOf(err))
	}
	var ae *AppError
	if !errors.As(err, &ae) || ae.Details["etag"] != `"v3"` {
		t.Fatalf("current etag must be in details: %+v", ae)
	}
}

func TestErrorMappingTable(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantCode   ErrorCode
		wantStatus int
	}{
		{name: "not found sentinel", err: ErrNotFound, wantCode: CodeNotFound, wantStatus: 404},
		{name: "forbidden", err: ErrForbidden, wantCode: CodeForbidden, wantStatus: 403},
		{name: "unauthorized", err: ErrUnauthorized, wantCode: CodeUnauthorized, wantStatus: 401},
		{name: "invalid credentials", err: InvalidCredentials(""), wantCode: CodeInvalidCredentials, wantStatus: 401},
		{name: "refresh reused", err: Wrap(ErrRefreshReused, "reuse"), wantCode: CodeRefreshReused, wantStatus: 401},
		{name: "account locked", err: AccountLocked("x"), wantCode: CodeAccountLocked, wantStatus: 423},
		{name: "rate limited", err: Wrap(ErrRateLimited, ""), wantCode: CodeRateLimited, wantStatus: 429},
		{name: "conflict", err: Conflict("dup"), wantCode: CodeConflict, wantStatus: 409},
		{name: "invalid state", err: fmt.Errorf("step: %w", ErrInvalidState), wantCode: CodeInvalidState, wantStatus: 409},
		{name: "precondition failed", err: ErrPreconditionFailed, wantCode: CodePreconditionFailed, wantStatus: 412},
		{name: "precondition required", err: ErrPreconditionRequired, wantCode: CodePreconditionRequired, wantStatus: 428},
		{name: "validation sentinel", err: ErrValidation, wantCode: CodeValidationFailed, wantStatus: 422},
		{name: "payload too large", err: PayloadTooLarge("big"), wantCode: CodePayloadTooLarge, wantStatus: 413},
		{name: "unsupported media", err: UnsupportedMediaType("t"), wantCode: CodeUnsupportedMediaType, wantStatus: 415},
		{name: "dependency", err: DependencyUnavailable("minio down", nil), wantCode: CodeDependencyUnavailable, wantStatus: 503},
		{name: "explicit bad request", err: BadRequest("q"), wantCode: CodeBadRequest, wantStatus: 400},
		{name: "unknown", err: errors.New("boom"), wantCode: CodeInternalError, wantStatus: 500},
		{name: "nil", err: nil, wantCode: CodeInternalError, wantStatus: 200},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := CodeOf(tt.err); got != tt.wantCode {
				t.Fatalf("code = %s want %s", got, tt.wantCode)
			}
			if got := StatusOf(tt.err); got != tt.wantStatus {
				t.Fatalf("status = %d want %d", got, tt.wantStatus)
			}
		})
	}
}

func TestValidationErrorMapping(t *testing.T) {
	err := ValidationFailed("bad", []FieldError{{Field: "name", Code: "length", Message: "1-200"}})
	if CodeOf(err) != CodeValidationFailed || StatusOf(err) != 422 {
		t.Fatalf("got %s %d", CodeOf(err), StatusOf(err))
	}
	if got := ValidationFields(err); len(got) != 1 || got[0].Field != "name" {
		t.Fatalf("fields lost: %+v", got)
	}
	if DetailOf(err) != "bad" {
		t.Fatalf("detail lost: %q", DetailOf(err))
	}
}

// --- TDD edge cases: error wrapping, sentinel identity, details (TC-SEC-01/02) ---

func TestErrorWrappingKeepsCode(t *testing.T) {
	// Deeply wrapped sentinels must keep their code through fmt.Errorf %w chains.
	err := fmt.Errorf("outer: %w", fmt.Errorf("middle: %w", ErrNotFound))
	if CodeOf(err) != CodeNotFound || StatusOf(err) != 404 {
		t.Fatalf("wrapped not-found = %s %d", CodeOf(err), StatusOf(err))
	}
	// Wrapped validation keeps fields.
	verr := fmt.Errorf("ctx: %w", ValidationFailed("bad", []FieldError{{Field: "bin", Code: "format", Message: "12 digits"}}))
	if CodeOf(verr) != CodeValidationFailed {
		t.Fatalf("wrapped validation code = %s", CodeOf(verr))
	}
	if got := ValidationFields(verr); len(got) != 1 || got[0].Field != "bin" {
		t.Fatalf("wrapped validation fields lost: %+v", got)
	}
}

func TestAppErrorDetailsSurvive(t *testing.T) {
	// BOLA path (TC-SEC-02): service maps missing scope to NotFound; handler
	// attaches the real scope in details for audit without leaking it.
	err := NotFound("resource not found").WithDetails(map[string]any{"need": "documents:read"})
	var ae *AppError
	if !errors.As(err, &ae) {
		t.Fatalf("WithDetails must stay *AppError, got %T", err)
	}
	if ae.Details["need"] != "documents:read" {
		t.Fatalf("details lost: %+v", ae.Details)
	}
	if CodeOf(err) != CodeNotFound {
		t.Fatalf("details must not change code: %s", CodeOf(err))
	}
}

func TestAllProblemCodesHaveStatus(t *testing.T) {
	// Every machine code in the contract must map to a non-zero HTTP status.
	codes := []ErrorCode{
		CodeBadRequest, CodeUnauthorized, CodeForbidden, CodeNotFound,
		CodeConflict, CodeInvalidState, CodePreconditionFailed,
		CodePreconditionRequired, CodePayloadTooLarge, CodeUnsupportedMediaType,
		CodeValidationFailed, CodeRequiredFieldsMissing, CodeChecksumMismatch,
		CodeAccountLocked, CodeRateLimited, CodeInternalError,
		CodeDependencyUnavailable, CodeInvalidCredentials, CodeRefreshInvalid,
		CodeRefreshReused, CodeTaskAlreadyClaimed, CodeTaskNotClaimedByYou,
		CodeDuplicateDocument,
	}
	for _, c := range codes {
		if st := StatusOf(NewAppError(c, "x")); st < 400 || st > 599 {
			t.Fatalf("code %q maps to bad status %d", c, st)
		}
	}
}

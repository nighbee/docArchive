// Package kernel extra tests: the constructors not covered in
// apperror_test.go, asserting CodeOf/StatusOf against the statusForCode
// mapping in codes.go. Table cases (wrapping, details, ETag, preconditions)
// live there; this file covers one constructor per remaining problem code.
package kernel

import (
	"errors"
	"testing"
)

func TestRemainingConstructorsMapping(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantCode   ErrorCode
		wantStatus int
	}{
		{name: "unauthorized", err: Unauthorized("no token"), wantCode: CodeUnauthorized, wantStatus: 401},
		{name: "forbidden", err: Forbidden("no scope"), wantCode: CodeForbidden, wantStatus: 403},
		{name: "duplicate document", err: DuplicateDocument("sha seen"), wantCode: CodeDuplicateDocument, wantStatus: 409},
		{name: "invalid state", err: InvalidState("batch closed"), wantCode: CodeInvalidState, wantStatus: 409},
		{name: "required fields missing", err: RequiredFieldsMissing("bad mapping", nil), wantCode: CodeRequiredFieldsMissing, wantStatus: 422},
		{name: "checksum mismatch", err: ChecksumMismatch("sha differs"), wantCode: CodeChecksumMismatch, wantStatus: 422},
		{name: "refresh invalid", err: RefreshInvalid("expired"), wantCode: CodeRefreshInvalid, wantStatus: 401},
		{name: "refresh reused", err: RefreshReused("reuse"), wantCode: CodeRefreshReused, wantStatus: 401},
		{name: "rate limited", err: RateLimited("slow down"), wantCode: CodeRateLimited, wantStatus: 429},
		{name: "internal", err: Internal("boom"), wantCode: CodeInternalError, wantStatus: 500},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := CodeOf(tt.err); got != tt.wantCode {
				t.Fatalf("code = %q, want %q", got, tt.wantCode)
			}
			if got := StatusOf(tt.err); got != tt.wantStatus {
				t.Fatalf("status = %d, want %d", got, tt.wantStatus)
			}
			// The mapping must agree with statusForCode directly.
			if got := statusForCode(tt.wantCode); got != tt.wantStatus {
				t.Fatalf("statusForCode(%q) = %d, want %d", tt.wantCode, got, tt.wantStatus)
			}
		})
	}
}

func TestRemainingConstructorsCarryDetail(t *testing.T) {
	err := Unauthorized("missing bearer")
	if DetailOf(err) != "missing bearer" {
		t.Fatalf("detail lost: %q", DetailOf(err))
	}
	if got := err.Error(); got == "" || len(got) < len(string(CodeUnauthorized)) {
		t.Fatalf("Error() must prefix the code, got %q", got)
	}
	inner := errors.New("minio down")
	dep := DependencyUnavailable("store", inner)
	if !errors.Is(dep, inner) {
		t.Fatal("DependencyUnavailable must unwrap to the inner cause")
	}
}

func TestSentinelToConstructorParity(t *testing.T) {
	// Every sentinel with a dedicated constructor must map to the same code
	// through CodeOf as the constructor produces.
	pairs := []struct {
		sentinel error
		ctor     *AppError
	}{
		{ErrUnauthorized, Unauthorized("x")},
		{ErrForbidden, Forbidden("x")},
		{ErrDuplicateDocument, DuplicateDocument("x")},
		{ErrInvalidState, InvalidState("x")},
		{ErrRequiredFieldsMissing, RequiredFieldsMissing("x", nil)},
		{ErrChecksumMismatch, ChecksumMismatch("x")},
		{ErrRefreshInvalid, RefreshInvalid("x")},
		{ErrRefreshReused, RefreshReused("x")},
		{ErrRateLimited, RateLimited("x")},
	}
	for _, p := range pairs {
		if CodeOf(p.sentinel) != p.ctor.Code {
			t.Fatalf("sentinel %v maps to %q, ctor gives %q", p.sentinel, CodeOf(p.sentinel), p.ctor.Code)
		}
		if StatusOf(p.sentinel) != StatusOf(p.ctor) {
			t.Fatalf("status mismatch for %v", p.sentinel)
		}
	}
}

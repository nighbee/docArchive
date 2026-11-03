// Package kernel is the shared domain kernel: common errors and pagination
// used by every module. It depends on the standard library only.
package kernel

// ErrorCode is the machine-readable `code` in RFC 9457 problem bodies.
// It matches api/openapi.yaml Problem codes exactly.
type ErrorCode string

const (
	CodeBadRequest              ErrorCode = "bad_request"
	CodeUnauthorized              ErrorCode = "unauthorized"
	CodeForbidden                 ErrorCode = "forbidden"
	CodeNotFound                  ErrorCode = "not_found"
	CodeTaskAlreadyClaimed        ErrorCode = "task_already_claimed"
	CodeTaskNotClaimedByYou       ErrorCode = "task_not_claimed_by_you"
	CodeDuplicateDocument         ErrorCode = "duplicate_document"
	CodeConflict                  ErrorCode = "conflict"
	CodeInvalidState              ErrorCode = "invalid_state"
	CodePreconditionFailed        ErrorCode = "precondition_failed"
	CodePayloadTooLarge           ErrorCode = "payload_too_large"
	CodeUnsupportedMediaType      ErrorCode = "unsupported_media_type"
	CodeValidationFailed          ErrorCode = "validation_failed"
	CodeRequiredFieldsMissing     ErrorCode = "required_fields_missing"
	CodeChecksumMismatch          ErrorCode = "checksum_mismatch"
	CodeAccountLocked             ErrorCode = "account_locked"
	CodePreconditionRequired      ErrorCode = "precondition_required"
	CodeRateLimited               ErrorCode = "rate_limited"
	CodeInternalError             ErrorCode = "internal_error"
	CodeDependencyUnavailable     ErrorCode = "dependency_unavailable"
	CodeInvalidCredentials        ErrorCode = "invalid_credentials"
	CodeRefreshInvalid            ErrorCode = "refresh_invalid"
	CodeRefreshReused             ErrorCode = "refresh_reused"
)

// statusForCode maps every problem code to its HTTP status.
func statusForCode(c ErrorCode) int {
	switch c {
	case CodeBadRequest:
		return 400
	case CodeUnauthorized, CodeInvalidCredentials, CodeRefreshInvalid, CodeRefreshReused:
		return 401
	case CodeForbidden:
		return 403
	case CodeNotFound:
		return 404
	case CodeTaskAlreadyClaimed, CodeTaskNotClaimedByYou, CodeDuplicateDocument, CodeConflict, CodeInvalidState:
		return 409
	case CodePreconditionFailed:
		return 412
	case CodePayloadTooLarge:
		return 413
	case CodeUnsupportedMediaType:
		return 415
	case CodeValidationFailed, CodeRequiredFieldsMissing, CodeChecksumMismatch:
		return 422
	case CodeAccountLocked:
		return 423
	case CodePreconditionRequired:
		return 428
	case CodeRateLimited:
		return 429
	case CodeDependencyUnavailable:
		return 503
	default:
		return 500
	}
}

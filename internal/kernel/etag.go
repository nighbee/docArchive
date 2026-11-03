package kernel

import (
	"fmt"
	"strconv"
	"strings"
)

// ETag helpers: documents/extractions carry `version INT`; GET returns
// ETag: "v<version>" (quoted per RFC 7232). PATCH requires If-Match.

func FormatVersion(version int) string {
	return `"v` + strconv.Itoa(version) + `"`
}

// ParseETag extracts the version from a stored ETag header value.
func ParseETag(etag string) (int, bool) {
	s := strings.TrimSpace(etag)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = s[1 : len(s)-1]
	}
	s = strings.TrimPrefix(s, "v")
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0, false
	}
	return n, true
}

// ParseIfMatch parses the If-Match request header into a version.
// Missing header -> (0, false) so handlers return 428 precondition_required;
// malformed or weak ("W/...") values -> error for 400 bad_request.
func ParseIfMatch(header string) (int, error) {
	h := strings.TrimSpace(header)
	if h == "" {
		return 0, PreconditionRequired("If-Match header is required")
	}
	if strings.HasPrefix(h, "W/") {
		return 0, BadRequest("weak ETags are not supported")
	}
	// Allow a list; use the first entry per RFC 7232 §3.1.
	if i := strings.Index(h, ","); i >= 0 {
		h = strings.TrimSpace(h[:i])
	}
	if h == "*" {
		return 0, BadRequest(`If-Match: * is not supported; send the ETag version`)
	}
	n, ok := ParseETag(h)
	if !ok {
		return 0, BadRequest(fmt.Sprintf("malformed If-Match header %q, want ETag like \"v3\"", header))
	}
	return n, nil
}

// CheckPrecondition compares the If-Match version against the current row
// version. Returns nil on match, else a 412 precondition_failed AppError
// carrying the current ETag in details for client recovery.
func CheckPrecondition(ifMatchVersion, currentVersion int) error {
	if ifMatchVersion != currentVersion {
		return PreconditionFailed(
			fmt.Sprintf("version mismatch: have v%d, current is v%d", ifMatchVersion, currentVersion),
		).WithDetails(map[string]any{"etag": FormatVersion(currentVersion)})
	}
	return nil
}

// Audit transport edge cases: RFC3339 from/to variants, empty shape,
// repo error mapping. Layer: Interface Adapters (HTTP transport).
// No Docker/DB: reuses fakes from handler_test.go
// (auditTestApp, doAudit, auditFakeStore).
package http

import (
	"errors"
	"strings"
	"testing"
)

func TestAuditList_ExtraEdges(t *testing.T) {
	tests := []struct {
		name   string
		target string
		want   int
	}{
		{name: "from with offset ok", target: "/audit-log?from=2024-01-01T00:00:00%2B03:00", want: 200},
		{name: "to with offset ok", target: "/audit-log?to=2024-12-31T23:59:59%2B03:00", want: 200},
		{name: "from date-only rejected", target: "/audit-log?from=2024-01-01", want: 400},
		{name: "to date-only rejected", target: "/audit-log?to=2024-01-01", want: 400},
		{name: "from garbage rejected", target: "/audit-log?from=yesterday", want: 400},
		{name: "cursor garbage rejected", target: "/audit-log?cursor=!!!", want: 400},
		{name: "limit 1 ok", target: "/audit-log?limit=1", want: 200},
		{name: "limit 200 ok", target: "/audit-log?limit=200", want: 200},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := auditTestApp(&auditFakeStore{})
			got, _ := doAudit(t, app, tt.target)
			if got != tt.want {
				t.Fatalf("status = %d want %d", got, tt.want)
			}
		})
	}
}

func TestAuditList_RepoError500(t *testing.T) {
	app := auditTestApp(&auditFakeStore{err: errors.New("db down")})
	got, _ := doAudit(t, app, "/audit-log")
	if got != 500 {
		t.Fatalf("status = %d want 500", got)
	}
}

func TestAuditList_EmptyItemsShape(t *testing.T) {
	app := auditTestApp(&auditFakeStore{})
	got, body := doAudit(t, app, "/audit-log")
	if got != 200 {
		t.Fatalf("status = %d want 200 body=%s", got, body)
	}
	if !strings.Contains(body, `"items"`) {
		t.Fatalf("body must carry items even when empty: %s", body)
	}
}

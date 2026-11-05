package domain

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

// --- TDD: RBAC matrix per spec (TC-SEC-01), login normalization,
// lockout boundaries, user validation edges ---

func TestRoleScopeMatrix(t *testing.T) {
	// Exact spec matrix: operator{documents:write,documents:read,review:write,cases:read},
	// analyst{documents:read,cases:read,export,stats:read},
	// manager{cases:read,export,stats:read,audit:read},
	// admin{schemas:write,users:write,apikeys:write,audit:read,stats:read}.
	matrix := map[Role]map[string]bool{
		RoleOperator: {
			ScopeDocumentsWrite: true, ScopeDocumentsRead: true,
			ScopeReviewWrite: true, ScopeCasesRead: true,
		},
		RoleAnalyst: {
			ScopeDocumentsRead: true, ScopeCasesRead: true,
			ScopeExport: true, ScopeStatsRead: true,
		},
		RoleManager: {
			ScopeCasesRead: true, ScopeExport: true,
			ScopeStatsRead: true, ScopeAuditRead: true,
		},
		RoleAdmin: {
			ScopeSchemasWrite: true, ScopeUsersWrite: true, ScopeAPIKeysWrite: true,
			ScopeAuditRead: true, ScopeStatsRead: true,
		},
		RoleService: {},
	}
	allScopes := []string{
		ScopeDocumentsRead, ScopeDocumentsWrite, ScopeReviewWrite, ScopeCasesRead,
		ScopeExport, ScopeStatsRead, ScopeSchemasWrite, ScopeUsersWrite,
		ScopeAPIKeysWrite, ScopeAuditRead,
	}
	for role, want := range matrix {
		u := &User{Role: role}
		for _, scope := range allScopes {
			if got := u.Can(scope); got != want[scope] {
				t.Errorf("role %q scope %q = %v, want %v", role, scope, got, want[scope])
			}
		}
		if got := ScopesForRole(role); len(got) != len(want) {
			t.Errorf("role %q scope count = %d, want %d", role, len(got), len(want))
		}
	}
	// Admin must NOT see document content (spec: 403 on content routes).
	admin := &User{Role: RoleAdmin}
	if admin.Can(ScopeDocumentsRead) || admin.Can(ScopeCasesRead) {
		t.Fatal("admin must not hold document/case read scopes")
	}
	// Unknown role holds nothing.
	if ScopesForRole(Role("ghost")) != nil {
		t.Fatal("unknown role must return nil scopes")
	}
	// Service accounts carry per-key scopes via extra.
	svc := &User{Role: RoleService}
	if !svc.Can(ScopeCasesRead, ScopeCasesRead) {
		t.Fatal("service extra scopes must grant")
	}
	if svc.Can(ScopeCasesRead) {
		t.Fatal("service without extra must deny")
	}
}

func TestNormalizeLoginEdges(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"A.Nurlanova", "a.nurlanova"},
		{"  OPERATOR  ", "operator"},
		{"Айгерім ", "айгерім"},
		{"", ""},
		{"   ", ""},
	}
	for _, tt := range tests {
		if got := NormalizeLogin(tt.in); got != tt.want {
			t.Errorf("NormalizeLogin(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestUserLockoutEdges(t *testing.T) {
	now := mustTime(t, "2026-11-04T10:00:00Z")
	past := mustTime(t, "2026-11-04T09:00:00Z")
	future := mustTime(t, "2026-11-04T10:15:00Z")
	if (&User{}).IsLocked(now) {
		t.Fatal("nil LockedUntil must not lock")
	}
	if (&User{LockedUntil: &past}).IsLocked(now) {
		t.Fatal("expired lock must not lock")
	}
	if !(&User{LockedUntil: &future}).IsLocked(now) {
		t.Fatal("future lock must lock")
	}
	// Boundary: LockedUntil == now is not "before", so not locked.
	at := now
	if (&User{LockedUntil: &at}).IsLocked(now) {
		t.Fatal("lock expiring exactly now must not lock")
	}
}

func TestValidateForCreateEdges(t *testing.T) {
	if err := ValidateForCreate("op", "Name", RoleOperator, "local"); err != nil {
		t.Fatalf("valid user rejected: %v", err)
	}
	if err := ValidateForCreate("OP", "  Name  ", RoleAnalyst, "ldap"); err != nil {
		t.Fatalf("ldap source must be valid: %v", err)
	}
	cases := []struct {
		name           string
		login, display string
		role           Role
		source         string
	}{
		{"empty login", "   ", "N", RoleOperator, "local"},
		{"empty name", "op", "   ", RoleOperator, "local"},
		{"bad role", "op", "N", Role("root"), "local"},
		{"bad source", "op", "N", RoleOperator, "saml"},
		{"empty source", "op", "N", RoleOperator, ""},
	}
	for _, tc := range cases {
		if err := ValidateForCreate(tc.login, tc.display, tc.role, tc.source); err == nil {
			t.Errorf("%s must fail validation", tc.name)
		}
	}
	_ = uuid.New
}

func mustTime(t *testing.T, s string) (out time.Time) {
	t.Helper()
	out, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

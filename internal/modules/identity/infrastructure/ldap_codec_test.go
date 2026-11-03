package infrastructure

import (
	"strings"
	"testing"
)

func TestEscapeLDAP(t *testing.T) {
	if got := escapeLDAP("a*b(c)\\d"); !strings.Contains(got, `\2a`) || !strings.Contains(got, `\28`) {
		t.Fatalf("escape broken: %q", got)
	}
	if got := escapeLDAP("plain"); got != "plain" {
		t.Fatalf("plain altered: %q", got)
	}
}

func TestBerFilter(t *testing.T) {
	f := berFilter("(uid=john)")
	if len(f) == 0 || f[0] != 0xa3 {
		t.Fatalf("filter tag wrong: %v", f)
	}
	if !strings.Contains(string(f), "uid") || !strings.Contains(string(f), "john") {
		t.Fatalf("filter body broken: %q", f)
	}
}

func TestLDAPEnvelope(t *testing.T) {
	pkt := ldapEnvelope(1, berString(0x04, "x"))
	if len(pkt) < 4 || pkt[0] != 0x30 {
		t.Fatalf("envelope broken: %v", pkt)
	}
}

func TestContainsResultOK(t *testing.T) {
	if !containsResultOK([]byte{0x30, 0x0a, 0x01, 0x00, 0x04}) {
		t.Fatal("should detect resultCode 0")
	}
	if containsResultOK([]byte{0x30, 0x0a, 0x01, 0x31}) {
		t.Fatal("must not match resultCode 49")
	}
}

func TestIsLDAPS(t *testing.T) {
	if !isLDAPS("ldaps://ad.local") || !isLDAPS("10.0.0.1:636") {
		t.Fatal("ldaps detect broken")
	}
	if isLDAPS("10.0.0.1:389") {
		t.Fatal("plain ldap misdetected")
	}
}

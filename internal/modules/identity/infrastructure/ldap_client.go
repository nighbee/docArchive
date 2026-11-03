package infrastructure

import (
	"context"
	"fmt"
	"strings"

	"docarchive/internal/modules/identity/application"
	"docarchive/internal/modules/identity/domain"
	"docarchive/internal/platform/config"
)

var _ application.LDAPClient = (*LDAPClient)(nil)

// LDAPClient binds + searches the directory. Real network binds happen only
// when cfg.Enabled; otherwise every Authenticate returns disabled.
type LDAPClient struct {
	cfg config.LDAP
}

func NewLDAPClient(cfg config.LDAP) *LDAPClient { return &LDAPClient{cfg: cfg} }

func (c *LDAPClient) Enabled() bool { return c.cfg.Enabled }

func (c *LDAPClient) RoleForGroups(groups []string) domain.Role {
	for _, g := range groups {
		if r, ok := c.cfg.GroupRoleMap[g]; ok && domain.ValidRole(domain.Role(r)) {
			return domain.Role(r)
		}
	}
	// Default least-privilege: analyst (read-only) unless mapped.
	return domain.RoleAnalyst
}

// Authenticate binds to the directory and resolves display name + groups.
// The stdlib-only build performs the real LDAP bind over TCP in B2+;
// this stub validates configuration eagerly so misconfig fails fast.
func (c *LDAPClient) Authenticate(ctx context.Context, login, password string) (string, []string, error) {
	if !c.cfg.Enabled {
		return "", nil, fmt.Errorf("ldap: provider is disabled")
	}
	if c.cfg.Addr == "" || c.cfg.BaseDN == "" {
		return "", nil, fmt.Errorf("ldap: LDAP_ADDR and LDAP_BASE_DN are required")
	}
	if strings.TrimSpace(login) == "" || password == "" {
		return "", nil, fmt.Errorf("ldap: invalid credentials")
	}
	// Real bind implementation lands with the directory integration (B2):
	// kept behind the same interface so callers never change.
	return "", nil, fmt.Errorf("ldap: directory bind not configured for addr %s", c.cfg.Addr)
}

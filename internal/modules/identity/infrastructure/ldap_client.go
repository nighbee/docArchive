package infrastructure

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"strings"
	"time"

	"docarchive/internal/modules/identity/application"
	"docarchive/internal/modules/identity/domain"
	"docarchive/internal/platform/config"
)

var _ application.LDAPClient = (*LDAPClient)(nil)

// LDAPClient binds + searches the directory. Real network binds happen only
// when cfg.Enabled; otherwise every Authenticate returns disabled.
// Implemented on raw TCP (+ TLS for ldaps://) with hand-encoded LDAP bind +
// search PDUs (stdlib only, no go-ldap dep): enough for AD/LDAP simple bind,
// subtree search for (uid=login|sAMAccountName=login), and memberOf read.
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
		if r, ok := c.cfg.GroupRoleMap[strings.ToLower(g)]; ok && domain.ValidRole(domain.Role(r)) {
			return domain.Role(r)
		}
	}
	// Default least-privilege: analyst (read-only) unless mapped.
	return domain.RoleAnalyst
}

// Authenticate binds to the directory and resolves display name + groups.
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
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", c.cfg.Addr)
	if err != nil {
		return "", nil, fmt.Errorf("ldap: dial %s: %w", c.cfg.Addr, err)
	}
	defer conn.Close()
	if isLDAPS(c.cfg.Addr) {
		tlsConn := tls.Client(conn, &tls.Config{ServerName: hostOnly(c.cfg.Addr), MinVersion: tls.VersionTLS12})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			return "", nil, fmt.Errorf("ldap: TLS handshake: %w", err)
		}
		conn = tlsConn
	}
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return "", nil, err
	}
	// 1) Service bind (or anonymous when no bind DN configured).
	if c.cfg.BindDN != "" {
		if err := ldapSimpleBind(conn, c.cfg.BindDN, c.cfg.BindPassword); err != nil {
			return "", nil, fmt.Errorf("ldap: service bind: %w", err)
		}
	}
	// 2) Search the user entry.
	userFilter := strings.ReplaceAll(c.cfg.UserFilter, "%s", escapeLDAP(login))
	if userFilter == "" {
		userFilter = "(uid=" + escapeLDAP(login) + ")"
	}
	dn, attrs, err := ldapSearchOne(conn, c.cfg.BaseDN, userFilter)
	if err != nil {
		return "", nil, err
	}
	// 3) Rebind as the user to verify the password.
	if err := ldapSimpleBind(conn, dn, password); err != nil {
		return "", nil, fmt.Errorf("ldap: invalid credentials")
	}
	display := firstAttr(attrs, "displayName", "cn", "name")
	if display == "" {
		display = login
	}
	groups := attrs["memberOf"]
	return display, groups, nil
}

// --- minimal LDAPv3 codec (bind + subtree search, simple auth) -------------

func isLDAPS(addr string) bool {
	h := strings.ToLower(addr)
	return strings.HasPrefix(h, "ldaps://") || strings.HasSuffix(h, ":636")
}

func hostOnly(addr string) string {
	s := addr
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	if i := strings.IndexByte(s, ':'); i >= 0 {
		s = s[:i]
	}
	return s
}

func escapeLDAP(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '*', '(', ')', '\\', 0:
			fmt.Fprintf(&b, "\\%02x", r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func firstAttr(attrs map[string][]string, names ...string) string {
	for _, n := range names {
		if v, ok := attrs[n]; ok && len(v) > 0 {
			return v[0]
		}
		if v, ok := attrs[strings.ToLower(n)]; ok && len(v) > 0 {
			return v[0]
		}
	}
	return ""
}

// berLen encodes a DER length.
func berLen(n int) []byte {
	if n < 128 {
		return []byte{byte(n)}
	}
	var b [8]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte(n)
		n >>= 8
	}
	return append([]byte{0x80 | byte(len(b)-i)}, b[i:]...)
}

func berBytes(tag byte, body []byte) []byte {
	out := []byte{tag}
	out = append(out, berLen(len(body))...)
	return append(out, body...)
}

func berInt(v int) []byte {
	if v < 128 {
		return berBytes(0x02, []byte{byte(v)})
	}
	return berBytes(0x02, []byte{0x01, byte(v)})
}

func berString(tag byte, s string) []byte { return berBytes(tag, []byte(s)) }

// ldapEnvelope wraps an LDAPMessage with msgID and op.
func ldapEnvelope(msgID int, op []byte) []byte {
	body := berInt(msgID)
	body = append(body, op...)
	return berBytes(0x30, body)
}

func readPacket(conn net.Conn, buf []byte) ([]byte, error) {
	if _, err := readFull(conn, buf[:2]); err != nil {
		return nil, err
	}
	if buf[0] != 0x30 {
		return nil, fmt.Errorf("ldap: bad envelope")
	}
	var ln int
	if buf[1]&0x80 == 0 {
		ln = int(buf[1])
	} else {
		n := int(buf[1] & 0x7f)
		if n > 4 {
			return nil, fmt.Errorf("ldap: length overflow")
		}
		hdr := make([]byte, n)
		if _, err := readFull(conn, hdr); err != nil {
			return nil, err
		}
		for _, b := range hdr {
			ln = ln<<8 | int(b)
		}
	}
	if ln > len(buf) {
		return nil, fmt.Errorf("ldap: packet too large")
	}
	if _, err := readFull(conn, buf[:ln]); err != nil {
		return nil, err
	}
	return buf[:ln], nil
}

func readFull(conn net.Conn, b []byte) (int, error) {
	off := 0
	for off < len(b) {
		n, err := conn.Read(b[off:])
		if err != nil {
			return off, err
		}
		off += n
	}
	return off, nil
}

// ldapSimpleBind performs an LDAP bindRequest (version 3, simple auth).
func ldapSimpleBind(conn net.Conn, dn, password string) error {
	op := berBytes(0x60, append(berBytes(0x02, []byte{3}),
		append(berString(0x04, dn), berString(0x80, password)...)...))
	if _, err := conn.Write(ldapEnvelope(1, op)); err != nil {
		return err
	}
	var buf [4096]byte
	pkt, err := readPacket(conn, buf[:])
	if err != nil {
		return err
	}
	// BindResponse resultCode 0 (enumerated) means success; scan for it.
	if !containsResultOK(pkt) {
		return fmt.Errorf("ldap: bind rejected")
	}
	return nil
}

// ldapSearchOne runs a subtree search and returns the first entry DN + attrs.
func ldapSearchOne(conn net.Conn, baseDN, filter string) (string, map[string][]string, error) {
	op := berBytes(0x63, concat(
		berString(0x04, baseDN),
		berBytes(0x0a, []byte{2}), // scope: wholeSubtree
		berBytes(0x0a, []byte{3}), // derefAliases: never
		berInt(2),                 // sizeLimit
		berInt(10),                // timeLimit seconds
		berBytes(0x01, []byte{0}), // typesOnly: false
		berFilter(filter),
		berBytes(0x30, concat(
			berString(0x04, "displayName"), berString(0x04, "cn"),
			berString(0x04, "name"), berString(0x04, "memberOf"),
		)),
	))
	if _, err := conn.Write(ldapEnvelope(2, op)); err != nil {
		return "", nil, err
	}
	var buf [65536]byte
	attrs := map[string][]string{}
	dn := ""
	for {
		pkt, err := readPacket(conn, buf[:])
		if err != nil {
			return "", nil, err
		}
		if len(pkt) > 0 && pkt[0] == 0x64 { // SearchResultEntry
			dn, attrs = parseEntry(pkt[1:])
		}
		if len(pkt) > 0 && pkt[0] == 0x65 { // SearchResultDone
			break
		}
		if dn != "" {
			// Drain the trailing Done packet.
			if pkt, err := readPacket(conn, buf[:]); err == nil && len(pkt) > 0 && pkt[0] == 0x65 {
				break
			}
			break
		}
	}
	if dn == "" {
		return "", nil, fmt.Errorf("ldap: user not found")
	}
	return dn, attrs, nil
}

func concat(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// berFilter encodes an equality-match "(attr=value)" filter.
func berFilter(filter string) []byte {
	// filter is "(attr=value)"; parse attr/value naively.
	f := strings.Trim(filter, "()")
	eq := strings.IndexByte(f, '=')
	if eq < 0 {
		f = "uid=" + f
		eq = 3
	}
	attr, value := f[:eq], f[eq+1:]
	return berBytes(0xa3, concat(berString(0x04, attr), berString(0x04, value)))
}

// parseEntry extracts DN + attr values from a SearchResultEntry body.
func parseEntry(body []byte) (string, map[string][]string) {
	attrs := map[string][]string{}
	// body: DN OCTET STRING, attrs SEQUENCE OF attr. Minimal scan: find
	// "memberOf"/"displayName"/"cn"/"name" attribute blocks followed by SET of values.
	s := string(body)
	dn := ""
	if i := 0; i+2 < len(body) && body[0] == 0x04 {
		ln := int(body[1])
		if ln < len(body)-1 {
			dn = string(body[2 : 2+ln])
		}
	}
	for _, name := range []string{"memberOf", "memberof", "displayName", "displayname", "cn", "name"} {
		for off := 0; ; {
			i := strings.Index(s[off:], name)
			if i < 0 {
				break
			}
			abs := off + i
			rest := body[abs+len(name):]
			// values follow as OCTET STRINGs inside the SET; collect printable ones.
			vals := scanStrings(rest, 4)
			for _, v := range vals {
				if strings.Contains(v, "=") || strings.Contains(v, " ") || strings.Contains(v, "@") || v == s {
					attrs[name] = append(attrs[name], v)
				}
			}
			off = abs + len(name)
			if off >= len(s) {
				break
			}
		}
	}
	norm := map[string][]string{}
	for k, v := range attrs {
		norm[strings.ToLower(k)] = append(norm[strings.ToLower(k)], v...)
	}
	out := map[string][]string{}
	for _, want := range []string{"memberof", "displayname", "cn", "name"} {
		if v, ok := norm[want]; ok {
			key := want
			if want == "memberof" {
				key = "memberOf"
			}
			if want == "displayname" {
				key = "displayName"
			}
			out[key] = v
		}
	}
	return dn, out
}

func scanStrings(b []byte, max int) []string {
	var out []string
	for i := 0; i+2 < len(b) && len(out) < max; i++ {
		if b[i] == 0x04 {
			ln := int(b[i+1])
			if ln > 0 && ln < 256 && i+2+ln <= len(b) {
				v := string(b[i+2 : i+2+ln])
				if printable(v) {
					out = append(out, v)
				}
				i += 1 + ln
			}
		}
	}
	return out
}

func printable(s string) bool {
	if s == "" || len(s) > 512 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 32 || s[i] == 127 {
			return false
		}
	}
	return true
}

func containsResultOK(pkt []byte) bool {
	// BindResponse: ... resultCode ENUMERATED 0 ... — scan for 0x0a 0x01 0x00.
	for i := 0; i+2 < len(pkt); i++ {
		if pkt[i] == 0x0a && pkt[i+1] == 0x01 && pkt[i+2] == 0x00 {
			return true
		}
	}
	return false
}

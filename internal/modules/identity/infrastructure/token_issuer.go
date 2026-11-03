package infrastructure

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/modules/identity/application"
	"docarchive/internal/modules/identity/domain"
)

var _ application.TokenIssuer = (*Ed25519Issuer)(nil)

// Ed25519Issuer mints/verifies access JWTs (EdDSA, kid header for rotation).
type Ed25519Issuer struct {
	private ed25519.PrivateKey
	public  ed25519.PublicKey
	kid     string
}

// NewEd25519Issuer loads the PEM/DER seed from path, or generates an
// ephemeral dev key when path is empty (dev-compatible; prod must set the path).
func NewEd25519Issuer(privateKeyPath, kid string) (*Ed25519Issuer, error) {
	if privateKeyPath == "" {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		return &Ed25519Issuer{private: priv, public: pub, kid: kid}, nil
	}
	raw, err := os.ReadFile(privateKeyPath)
	if err != nil {
		return nil, fmt.Errorf("jwt: read key: %w", err)
	}
	seed, err := parseSeed(raw)
	if err != nil {
		return nil, err
	}
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	return &Ed25519Issuer{private: priv, public: pub, kid: kid}, nil
}

// Public returns the verify key (for tests / JWKS later).
func (i *Ed25519Issuer) Public() ed25519.PublicKey { return i.public }

func parseSeed(raw []byte) ([]byte, error) {
	s := strings.TrimSpace(string(raw))
	// Accept raw base64 seed, or PEM-wrapped PKCS8/seed.
	if strings.Contains(s, "-----BEGIN") {
		lines := strings.Split(s, "\n")
		var b64 strings.Builder
		for _, l := range lines {
			l = strings.TrimSpace(l)
			if strings.HasPrefix(l, "-----") || l == "" {
				continue
			}
			b64.WriteString(l)
		}
		der, err := base64.StdEncoding.DecodeString(b64.String())
		if err != nil {
			der, err = base64.RawStdEncoding.DecodeString(b64.String())
			if err != nil {
				return nil, fmt.Errorf("jwt: decode pem: %w", err)
			}
		}
		// PKCS8 Ed25519: last 32 bytes are the seed.
		if len(der) >= 32 {
			return der[len(der)-32:], nil
		}
		return nil, fmt.Errorf("jwt: short pkcs8 key")
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil && len(b) == ed25519.SeedSize {
		return b, nil
	}
	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil && len(b) == ed25519.SeedSize {
		return b, nil
	}
	return nil, fmt.Errorf("jwt: unrecognized key format (want base64 32-byte seed or PEM)")
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
	Kid string `json:"kid,omitempty"`
}

type jwtClaims struct {
	Sub    string   `json:"sub"`
	Role   string   `json:"role"`
	Scopes []string `json:"scopes"`
	Iat    int64    `json:"iat"`
	Exp    int64    `json:"exp"`
	Jti    string   `json:"jti"`
}

// IssueAccess mints a signed JWT with claims sub/role/scopes/iat/exp/jti.
func (i *Ed25519Issuer) IssueAccess(user *domain.User, scopes []string, ttl time.Duration) (string, int64, error) {
	now := time.Now()
	header := jwtHeader{Alg: "EdDSA", Typ: "JWT", Kid: i.kid}
	claims := jwtClaims{
		Sub:    user.ID.String(),
		Role:   string(user.Role),
		Scopes: scopes,
		Iat:    now.Unix(),
		Exp:    now.Add(ttl).Unix(),
		Jti:    uuid.NewString(),
	}
	hb, err := json.Marshal(header)
	if err != nil {
		return "", 0, err
	}
	cb, err := json.Marshal(claims)
	if err != nil {
		return "", 0, err
	}
	enc := base64.RawURLEncoding
	signing := enc.EncodeToString(hb) + "." + enc.EncodeToString(cb)
	sig := ed25519.Sign(i.private, []byte(signing))
	return signing + "." + enc.EncodeToString(sig), int64(ttl.Seconds()), nil
}

// VerifyAccess checks signature + expiry and returns the caller identity.
func (i *Ed25519Issuer) VerifyAccess(token string) (uuid.UUID, domain.Role, []string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return uuid.UUID{}, "", nil, fmt.Errorf("jwt: malformed token")
	}
	enc := base64.RawURLEncoding
	sig, err := enc.DecodeString(parts[2])
	if err != nil {
		return uuid.UUID{}, "", nil, fmt.Errorf("jwt: bad signature: %w", err)
	}
	if !ed25519.Verify(i.public, []byte(parts[0]+"."+parts[1]), sig) {
		return uuid.UUID{}, "", nil, fmt.Errorf("jwt: invalid signature")
	}
	cb, err := enc.DecodeString(parts[1])
	if err != nil {
		return uuid.UUID{}, "", nil, fmt.Errorf("jwt: bad claims: %w", err)
	}
	var claims jwtClaims
	if err := json.Unmarshal(cb, &claims); err != nil {
		return uuid.UUID{}, "", nil, fmt.Errorf("jwt: bad claims: %w", err)
	}
	if time.Now().Unix() > claims.Exp {
		return uuid.UUID{}, "", nil, fmt.Errorf("jwt: expired")
	}
	id, err := uuid.Parse(claims.Sub)
	if err != nil {
		return uuid.UUID{}, "", nil, fmt.Errorf("jwt: bad sub: %w", err)
	}
	return id, domain.Role(claims.Role), claims.Scopes, nil
}

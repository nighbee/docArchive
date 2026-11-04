package application

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/modules/identity/domain"
	"docarchive/internal/platform/auditlog"
	"docarchive/internal/platform/postgres"
)

// APIKeyService creates and revokes per-service credentials.
// The plaintext key is returned once; only prefix + hash persist.
type APIKeyService struct {
	keys APIKeyStore
	now  func() time.Time

	auditPool postgres.Beginner
	audit     auditlog.WriteFunc
}

func NewAPIKeyService(keys APIKeyStore) *APIKeyService {
	return &APIKeyService{keys: keys, now: time.Now}
}

// WithAudit enables the key audit journal (apikey.create / apikey.revoke).
// Audit rows never carry the secret or its hash.
func (s *APIKeyService) WithAudit(pool postgres.Beginner, w auditlog.WriteFunc) *APIKeyService {
	s.auditPool = pool
	s.audit = w
	return s
}

type CreateKeyInput struct {
	Name      string
	Scopes    []string
	ExpiresAt *time.Time
	AllowedIP []string
	OwnerID   uuid.UUID
}

type CreateKeyResult struct {
	Key    *domain.APIKey
	Secret string // plaintext, shown once
}

func (s *APIKeyService) Create(ctx context.Context, in CreateKeyInput) (*CreateKeyResult, error) {
	if err := domain.ValidateKeyInput(in.Name, in.Scopes); err != nil {
		return nil, err
	}
	var entropy [24]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return nil, err
	}
	secret := "dsk_live_" + base64.RawURLEncoding.EncodeToString(entropy[:])
	k := &domain.APIKey{
		ID:        uuid.New(),
		UserID:    in.OwnerID,
		Name:      in.Name,
		Prefix:    domain.KeyPrefixOf(secret),
		KeyHash:   domain.HashRefreshToken(secret),
		Scopes:    in.Scopes,
		AllowedIP: in.AllowedIP,
		ExpiresAt: in.ExpiresAt,
		CreatedAt: s.now(),
	}
	if err := s.keys.Create(ctx, k); err != nil {
		return nil, err
	}
	if err := auditlog.Record(ctx, s.auditPool, s.audit, "apikey.create", "api_key", k.ID.String(),
		map[string]any{"name": k.Name, "scopes": k.Scopes, "owner_id": k.UserID.String()}); err != nil {
		return nil, err
	}
	return &CreateKeyResult{Key: k, Secret: secret}, nil
}

func (s *APIKeyService) Revoke(ctx context.Context, id uuid.UUID) error {
	if err := s.keys.Revoke(ctx, id, s.now()); err != nil {
		return err
	}
	return auditlog.Record(ctx, s.auditPool, s.audit, "apikey.revoke", "api_key", id.String(), map[string]any{})
}

package application

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/modules/identity/domain"
)

// APIKeyService creates and revokes per-service credentials.
// The plaintext key is returned once; only prefix + hash persist.
type APIKeyService struct {
	keys APIKeyStore
	now  func() time.Time
}

func NewAPIKeyService(keys APIKeyStore) *APIKeyService {
	return &APIKeyService{keys: keys, now: time.Now}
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
	return &CreateKeyResult{Key: k, Secret: secret}, nil
}

func (s *APIKeyService) Revoke(ctx context.Context, id uuid.UUID) error {
	return s.keys.Revoke(ctx, id, s.now())
}

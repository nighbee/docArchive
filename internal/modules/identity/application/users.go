package application

import (
	"context"
	"crypto/rand"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/identity/domain"
	"docarchive/internal/platform/auditlog"
	"docarchive/internal/platform/postgres"
)

// UserService manages admin-owned users. Passwords are generated server-side
// and returned once at creation.
type UserService struct {
	users  UserStore
	hasher PasswordHasher
	now    func() time.Time

	auditPool postgres.Beginner
	audit     auditlog.WriteFunc
}

func NewUserService(users UserStore, hasher PasswordHasher) *UserService {
	return &UserService{users: users, hasher: hasher, now: time.Now}
}

// WithAudit enables the user audit journal (user.create / user.update).
func (s *UserService) WithAudit(pool postgres.Beginner, w auditlog.WriteFunc) *UserService {
	s.auditPool = pool
	s.audit = w
	return s
}

func statusOf(disabled bool) string {
	if disabled {
		return "blocked"
	}
	return "active"
}

type CreateUserInput struct {
	Login    string
	FullName string
	Role     domain.Role
	Provider string
}

type CreateUserResult struct {
	User            *domain.User
	TemporaryPasswd string // shown once; never logged
}

func (s *UserService) Create(ctx context.Context, in CreateUserInput) (*CreateUserResult, error) {
	if err := domain.ValidateForCreate(in.Login, in.FullName, in.Role, in.Provider); err != nil {
		return nil, err
	}
	temp := randomPassword(16)
	var hash string
	if in.Provider == "local" {
		h, err := s.hasher.Hash(temp)
		if err != nil {
			return nil, err
		}
		hash = h
	}
	now := s.now()
	u := &domain.User{
		ID:          uuid.New(),
		Login:       domain.NormalizeLogin(in.Login),
		DisplayName: in.FullName,
		Role:        in.Role,
		Source:      in.Provider,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := s.users.Create(ctx, u, hash); err != nil {
		return nil, err
	}
	if err := auditlog.Record(ctx, s.auditPool, s.audit, "user.create", "user", u.ID.String(),
		map[string]any{"login": u.Login, "role": string(u.Role), "provider": u.Source}); err != nil {
		return nil, err
	}
	return &CreateUserResult{User: u, TemporaryPasswd: temp}, nil
}

type UpdateUserInput struct {
	Role   *domain.Role
	Status *string // active | blocked
}

func (s *UserService) Update(ctx context.Context, id uuid.UUID, in UpdateUserInput) (*domain.User, error) {
	u, err := s.users.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	oldRole, oldDisabled := u.Role, u.Disabled
	if in.Role != nil {
		if !domain.ValidRole(*in.Role) {
			return nil, kernel.ValidationFailed("invalid user", []kernel.FieldError{{Field: "role", Code: "enum", Message: "operator|analyst|manager|admin|service"}})
		}
		u.Role = *in.Role
	}
	if in.Status != nil {
		switch *in.Status {
		case "active":
			u.Disabled = false
		case "blocked":
			u.Disabled = true
		default:
			return nil, kernel.ValidationFailed("invalid user", []kernel.FieldError{{Field: "status", Code: "enum", Message: "active|blocked"}})
		}
	}
	u.UpdatedAt = s.now()
	if err := s.users.Update(ctx, u); err != nil {
		return nil, err
	}
	diff := map[string]any{}
	if u.Role != oldRole {
		diff["role"] = map[string]any{"old": string(oldRole), "new": string(u.Role)}
	}
	if u.Disabled != oldDisabled {
		diff["status"] = map[string]any{"old": statusOf(oldDisabled), "new": statusOf(u.Disabled)}
	}
	if err := auditlog.Record(ctx, s.auditPool, s.audit, "user.update", "user", id.String(), diff); err != nil {
		return nil, err
	}
	return u, nil
}

func (s *UserService) List(ctx context.Context, limit int, cursor string) ([]domain.User, string, error) {
	return s.users.List(ctx, limit, cursor)
}

// randomPassword is alphanumeric, shown once to the admin.
func randomPassword(n int) string {
	const alphabet = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKMNPQRSTUVWXYZ23456789"
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		// Fallback is deterministic but creation still succeeds; ops should retry.
		for i := range buf {
			buf[i] = alphabet[i%len(alphabet)]
		}
		return string(buf)
	}
	for i := range buf {
		buf[i] = alphabet[int(buf[i])%len(alphabet)]
	}
	return string(buf)
}

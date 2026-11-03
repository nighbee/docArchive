package domain

import "docarchive/internal/kernel"

// Identity sentinel errors. Transport maps them to problem codes via
// kernel.CodeOf (invalid_credentials, refresh_invalid, refresh_reused,
// account_locked); services for object reads return kernel.ErrNotFound for
// BOLA (missing documents:read -> 404, not 403).
var (
	ErrInvalidCredentials = kernel.ErrInvalidCredentials
	ErrAccountLocked      = kernel.ErrAccountLocked
	ErrRefreshInvalid     = kernel.ErrRefreshInvalid
	ErrRefreshReused      = kernel.ErrRefreshReused
	ErrForbidden          = kernel.ErrForbidden
)

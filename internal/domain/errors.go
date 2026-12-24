// Package domain holds the entities and rules of the storage service.
// It depends on nothing but the standard library (and Unicode normalization).
package domain

import "errors"

var (
	ErrNotFound         = errors.New("not found")
	ErrForbidden        = errors.New("forbidden")
	ErrUnauthenticated  = errors.New("login required")
	ErrConflict         = errors.New("conflict")
	ErrInvalid          = errors.New("invalid")
	ErrTooLarge         = errors.New("too large")
	ErrQuotaExceeded    = errors.New("storage is full")
	ErrSealed           = errors.New("sealed")
	ErrGone             = errors.New("gone")
	ErrPasswordRequired = errors.New("password required")
	ErrRateLimited      = errors.New("too many attempts")
)

package usecase

import (
	"context"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/auth/domain"
)

// Page sizes of the users list. The server caps every list at 50 (docs/openapi.yaml).
const (
	DefaultPageSize = 20
	MaxPageSize     = 50
	// MaxUserQuery is the longest users list search text.
	MaxUserQuery = 100
)

// LockAccount locks the user's row until the context's transaction ends and returns the user,
// for a moderation action. ErrNotFound when there is no such user.
func (s *Service) LockAccount(ctx context.Context, userID string) (domain.User, error) {
	return s.store.LockUser(ctx, userID)
}

// Suspend suspends the account and ends its sessions in the context's transaction (FR-15.7).
// The caller, the moderation module, has checked who may be suspended.
func (s *Service) Suspend(ctx context.Context, userID string, at time.Time, until *time.Time, reason string) error {
	return s.store.Suspend(ctx, userID, at, until, reason)
}

// Restore ends the account's suspension in the context's transaction (FR-15.3).
func (s *Service) Restore(ctx context.Context, userID string) error {
	return s.store.Restore(ctx, userID)
}

// ListUsers returns one page of users, newest first, for an administrator (FR-15.3). The
// caller has already checked the role (httpx.RequirePlatform). page counts from 1; a
// pageSize above MaxPageSize is reduced to it. A page or page size below 1 returns
// ErrInvalidPage.
//
// f.Q is trimmed and may have at most MaxUserQuery characters (ErrInvalidUserQuery); f.Status
// must be empty or a domain.UserStatus constant (ErrInvalidUserStatus).
func (s *Service) ListUsers(ctx context.Context, f domain.UserFilter, page, pageSize int) (domain.UserPage, error) {
	f.Q = strings.TrimSpace(f.Q)
	if utf8.RuneCountInString(f.Q) > MaxUserQuery || !utf8.ValidString(f.Q) || strings.ContainsRune(f.Q, 0) {
		return domain.UserPage{}, domain.ErrInvalidUserQuery
	}
	switch f.Status {
	case "", domain.UserStatusActive, domain.UserStatusSuspended, domain.UserStatusUnverified, domain.UserStatusRestricted:
	default:
		return domain.UserPage{}, domain.ErrInvalidUserStatus
	}
	if page < 1 || pageSize < 1 {
		return domain.UserPage{}, domain.ErrInvalidPage
	}
	pageSize = min(pageSize, MaxPageSize)
	if page-1 > math.MaxInt32/pageSize {
		return domain.UserPage{}, domain.ErrInvalidPage
	}
	users, err := s.store.ListUsers(ctx, f, pageSize, (page-1)*pageSize)
	if err != nil {
		return domain.UserPage{}, err
	}
	total, err := s.store.CountUsers(ctx, f)
	if err != nil {
		return domain.UserPage{}, err
	}
	if users == nil {
		users = []domain.User{}
	}
	return domain.UserPage{Users: users, Page: page, PageSize: pageSize, Total: total, At: s.now()}, nil
}

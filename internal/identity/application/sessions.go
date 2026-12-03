package application

import (
	"context"
	"errors"
	"fmt"

	"github.com/edutrak/backend/internal/identity/domain"
	"github.com/google/uuid"
)

// ListSessions returns the caller's active logins (one entry per device/login, however many times its
// refresh token rotated). The entry the request belongs to is flagged Current.
func (s *Service) ListSessions(ctx context.Context, p domain.Principal) ([]domain.SessionInfo, error) {
	now := s.Clock.Now()
	cur, err := s.Sessions.FindByID(ctx, p.SessionID)
	if err != nil {
		return nil, domain.ErrUnauthenticated
	}
	list, err := s.Sessions.ListActiveByUser(ctx, p.UserID, now)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	for i := range list {
		list[i].Current = list[i].ID == cur.FamilyID
	}
	return list, nil
}

// RevokeSession closes one other login of the caller. Foreign or unknown ids answer the same 404, so ids
// of other users cannot be probed. The user row is locked first, the same order a refresh uses, so a
// rotation racing with this call either completes before it (and its successor is revoked here) or fails.
func (s *Service) RevokeSession(ctx context.Context, p domain.Principal, familyID uuid.UUID) error {
	cur, err := s.Sessions.FindByID(ctx, p.SessionID)
	if err != nil {
		return domain.ErrUnauthenticated
	}
	if cur.FamilyID == familyID {
		return domain.ErrCannotRevokeCurrent
	}
	now := s.Clock.Now()
	return s.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if _, err := s.Users.FindByIDForUpdate(ctx, p.UserID); err != nil {
			if errors.Is(err, domain.ErrUserNotFound) {
				return domain.ErrUnauthenticated
			}
			return fmt.Errorf("lock user: %w", err)
		}
		ok, err := s.Sessions.RevokeFamily(ctx, p.UserID, familyID, now, domain.RevokeRemote)
		if err != nil {
			return fmt.Errorf("revoke session: %w", err)
		}
		if !ok {
			return domain.ErrSessionNotFound
		}
		return s.record(ctx, &p.UserID, "identity.session_revoked", p.UserID, map[string]any{"session_family": familyID.String()})
	})
}

// RevokeOtherSessions closes every login of the caller except the current one.
func (s *Service) RevokeOtherSessions(ctx context.Context, p domain.Principal) error {
	now := s.Clock.Now()
	return s.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if _, err := s.Users.FindByIDForUpdate(ctx, p.UserID); err != nil {
			if errors.Is(err, domain.ErrUserNotFound) {
				return domain.ErrUnauthenticated
			}
			return fmt.Errorf("lock user: %w", err)
		}
		if err := s.Sessions.RevokeOthersForUser(ctx, p.UserID, p.SessionID, now, domain.RevokeRemote); err != nil {
			return fmt.Errorf("revoke other sessions: %w", err)
		}
		return s.record(ctx, &p.UserID, "identity.other_sessions_revoked", p.UserID, nil)
	})
}

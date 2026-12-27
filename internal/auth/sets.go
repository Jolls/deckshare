package auth

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/db"
)

// Session sets (#179): the accounts one browser is signed in to share a sessions.set_id, and the
// cookie holds the active one's token. Every method takes that raw token and finds the set itself,
// so a set id never leaves this package.
//
// Transactions here and in ChangePassword and ResetPassword take their locks in one order:
// password_reset_tokens, then users, then the acting set (lockSet), then the account's sessions in
// other sets.

// ErrNotInSet means the account has no live, unlocked session in the caller's set. It never says whether
// the account exists.
var ErrNotInSet = errors.New("auth: account is not signed in on this browser")

// lockSet locks the live sessions in token's set until the transaction ends and returns them, or nil
// if token is not a live session.
func lockSet(ctx context.Context, q *db.Queries, token string) ([]db.Session, error) {
	id := hashToken(token)
	set, err := q.LockSessionSet(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("lock session set: %w", err)
	}
	// The transaction this one waited for may have deleted token's row or given it a new id.
	if !slices.ContainsFunc(set, func(s db.Session) bool { return s.ID == id }) {
		return nil, nil
	}
	return set, nil
}

// lockActiveSet is lockSet for changes that need the acting account: a locked session counts as signed
// out, also when the lock landed after the middleware let the request through (#180).
func lockActiveSet(ctx context.Context, q *db.Queries, token string) ([]db.Session, error) {
	set, err := lockSet(ctx, q, token)
	if err != nil {
		return nil, err
	}
	id := hashToken(token)
	if slices.ContainsFunc(set, func(s db.Session) bool { return s.ID == id && s.LockedAt.Valid }) {
		return nil, nil
	}
	return set, nil
}

// SetMembers lists the accounts signed in on the browser holding token.
func (s *Service) SetMembers(ctx context.Context, token string) ([]db.ListSetMembersRow, error) {
	members, err := s.q.ListSetMembers(ctx, hashToken(token))
	if err != nil {
		return nil, fmt.Errorf("list set members: %w", err)
	}
	return members, nil
}

// SwitchUser returns a new session token for target, which must already have a live, unlocked session in
// token's set; otherwise ErrNotInSet. No password is asked for. The account switched away from keeps its
// session and token, so grades its tabs have in flight are still saved.
func (s *Service) SwitchUser(ctx context.Context, token string, target pgtype.UUID) (string, error) {
	var newToken string
	err := pgx.BeginFunc(ctx, s.beginner, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if _, err := q.LockUserPasswordHash(ctx, target); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotInSet
			}
			return fmt.Errorf("lock user: %w", err)
		}
		set, err := lockActiveSet(ctx, q, token)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(set, func(m db.Session) bool { return m.UserID == target && !m.LockedAt.Valid })
		if i < 0 {
			return ErrNotInSet
		}
		newToken, err = createSession(ctx, q, target, set[i].SetID)
		return err
	})
	if err != nil {
		return "", err
	}
	return newToken, nil
}

// RemoveMember signs target out of token's set. An account that is not in the set is not an error.
// To remove the active account, use Logout: this would leave the cookie dead.
func (s *Service) RemoveMember(ctx context.Context, token string, target pgtype.UUID) error {
	if err := s.q.DeleteSetMember(ctx, db.DeleteSetMemberParams{UserID: target, TokenID: hashToken(token)}); err != nil {
		return fmt.Errorf("delete set member: %w", err)
	}
	return nil
}

// Logout deletes the session token names. If other accounts are signed in on the browser, it returns
// a new token for the most recently used unlocked one, or for a locked one, which stays locked, if there is
// no other; otherwise "". An absent session is not an error.
func (s *Service) Logout(ctx context.Context, token string) (string, error) {
	var newToken string
	err := pgx.BeginFunc(ctx, s.beginner, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		set, err := lockSet(ctx, q, token)
		if err != nil {
			return err
		}
		id := hashToken(token)
		if err := q.DeleteSession(ctx, id); err != nil {
			return fmt.Errorf("delete session: %w", err)
		}
		siblings := slices.DeleteFunc(set, func(m db.Session) bool { return m.ID == id })
		if len(siblings) == 0 {
			return nil
		}
		// The most recently used unlocked account, or a locked one if there is no other.
		next := slices.MaxFunc(siblings, func(a, b db.Session) int {
			if a.LockedAt.Valid != b.LockedAt.Valid {
				if a.LockedAt.Valid {
					return -1
				}
				return 1
			}
			return a.CreatedAt.Time.Compare(b.CreatedAt.Time)
		})
		if next.LockedAt.Valid {
			newToken, err = replaceLockedToken(ctx, q, next.ID)
			return err
		}
		newToken, err = createSession(ctx, q, next.UserID, next.SetID)
		return err
	})
	if err != nil {
		return "", err
	}
	return newToken, nil
}

// LogoutSet signs every account out of the browser holding token.
func (s *Service) LogoutSet(ctx context.Context, token string) error {
	return pgx.BeginFunc(ctx, s.beginner, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		set, err := lockSet(ctx, q, token)
		if err != nil || set == nil {
			return err
		}
		if err := q.DeleteSessionSet(ctx, set[0].SetID); err != nil {
			return fmt.Errorf("delete session set: %w", err)
		}
		return nil
	})
}

package auth

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/alexedwards/argon2id"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/db"
)

// Lock suspends every account signed in on the browser holding token (#180). The token stays valid, but a
// locked session counts as signed out until Unlock or Login. A dead token is not an error.
func (s *Service) Lock(ctx context.Context, token string) error {
	return pgx.BeginFunc(ctx, s.beginner, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		set, err := lockSet(ctx, q, token)
		if err != nil || set == nil {
			return err
		}
		if err := q.SetSessionSetLocked(ctx, set[0].SetID); err != nil {
			return fmt.Errorf("lock session set: %w", err)
		}
		return nil
	})
}

// Unlock checks target's password, clears the lock on that account alone and returns a new token for it. Every
// older token of the set stops working, as in Login. A wrong password and an account without a live session in
// token's set give the same ErrInvalidCredentials at the same cost. Anyone who knows an account's id can use up
// its tries, as with an email in Login; Login has its own limit and still works.
func (s *Service) Unlock(ctx context.Context, ip, token string, target pgtype.UUID, password string) (string, error) {
	if ok, retryAfter := s.unlockIP.Allow(ip); !ok {
		return "", &RateLimitError{RetryAfter: retryAfter}
	}
	if ok, retryAfter := s.unlockAccount.Allow(target.String()); !ok {
		s.unlockIP.Refund(ip) // one stubborn person must not use up everyone's tries
		return "", &RateLimitError{RetryAfter: retryAfter}
	}

	checked, err := s.q.GetSetMemberPasswordHash(ctx, db.GetSetMemberPasswordHashParams{UserID: target, TokenID: hashToken(token)})
	found := err == nil
	if errors.Is(err, pgx.ErrNoRows) {
		checked = s.dummyHash
	} else if err != nil {
		return "", fmt.Errorf("get set member: %w", err)
	}
	match, err := argon2id.ComparePasswordAndHash(password, checked)
	if err != nil {
		return "", fmt.Errorf("compare password: %w", err)
	}
	if !found || !match {
		return "", ErrInvalidCredentials
	}
	// Only failed tries count: people unlock often, and a class can share one address. Refunded and not
	// counted afterwards, so that many tries at once can't slip past the limit.
	s.unlockIP.Refund(ip)
	s.unlockAccount.Refund(target.String())

	var unlocked string
	err = pgx.BeginFunc(ctx, s.beginner, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if err := lockCheckedUser(ctx, q, target, checked); err != nil {
			return err
		}
		set, err := lockSet(ctx, q, token)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(set, func(m db.Session) bool { return m.UserID == target }) {
			return ErrInvalidCredentials
		}
		unlocked, err = joinSet(ctx, q, target, set[0].SetID)
		return err
	})
	if err != nil {
		return "", err
	}
	return unlocked, nil
}

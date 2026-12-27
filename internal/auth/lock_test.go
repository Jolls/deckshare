package auth

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/db"
)

// session returns the row a token names.
func session(t *testing.T, s *Service, token string) db.Session {
	t.Helper()
	row, err := s.q.GetSession(context.Background(), hashToken(token))
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	return row
}

func wantLocked(t *testing.T, s *Service, name, token string, want bool) {
	t.Helper()
	if got := session(t, s, token).LockedAt.Valid; got != want {
		t.Errorf("%s: locked = %v, want %v", name, got, want)
	}
}

// wantUnlocked checks that these accounts, and no others in the token's set, are unlocked.
func wantUnlocked(t *testing.T, s *Service, token string, unlocked ...pgtype.UUID) {
	t.Helper()
	members, err := s.SetMembers(context.Background(), token)
	if err != nil || len(members) == 0 {
		t.Fatalf("SetMembers = %v, %v", members, err)
	}
	for _, m := range members {
		if want := !slices.Contains(unlocked, m.ID); m.LockedAt.Valid != want {
			t.Errorf("%s: locked = %v, want %v", m.Email, m.LockedAt.Valid, want)
		}
	}
}

// lockRows locks the sessions directly, so a test of something else doesn't depend on Lock.
func lockRows(t *testing.T, tx db.DBTX, tokens ...string) {
	t.Helper()
	for _, token := range tokens {
		tag, err := tx.Exec(context.Background(), `UPDATE sessions SET locked_at = now() WHERE id = $1`, hashToken(token))
		if err != nil || tag.RowsAffected() != 1 {
			t.Fatalf("lock session: %v, %v", tag, err)
		}
	}
}

// setRows is every session of the set and of the user, as text.
func setRows(t *testing.T, tx pgx.Tx, set, user pgtype.UUID) (rows string) {
	t.Helper()
	if err := tx.QueryRow(context.Background(),
		`SELECT string_agg(s::text, E'\n' ORDER BY s.id) FROM sessions s WHERE s.set_id = $1 OR s.user_id = $2`,
		set, user).Scan(&rows); err != nil {
		t.Fatalf("read sessions: %v", err)
	}
	return rows
}

func TestLock_LocksEveryAccount(t *testing.T) {
	s := newTestService(t, beginTx(t))
	ts := newTestSet(t, s, 3)
	elsewhere := newSession(t, s, ts.users[0], pgtype.UUID{})
	var expiries []time.Time
	for _, tok := range ts.toks {
		expiries = append(expiries, session(t, s, tok).ExpiresAt.Time)
	}

	if err := s.Lock(context.Background(), ts.toks[0]); err != nil {
		t.Fatalf("Lock: %v", err)
	}
	for i, tok := range ts.toks { // the tokens still name the rows
		wantLocked(t, s, ts.users[i].Email, tok, true)
		if got := session(t, s, tok).ExpiresAt.Time; !got.Equal(expiries[i]) {
			t.Errorf("account %d: expires_at changed from %v to %v", i, expiries[i], got)
		}
	}
	wantLocked(t, s, "the first account in another browser", elsewhere, false)

	if err := s.Lock(context.Background(), "not-a-token"); err != nil {
		t.Errorf("Lock with a dead token: %v, want no error", err)
	}
}

func TestUnlock_OnlyThatAccount(t *testing.T) {
	tx := beginTx(t)
	s := newTestService(t, tx)
	ctx := context.Background()
	ts := newTestSet(t, s, 2)
	if _, err := tx.Exec(ctx, `UPDATE sessions SET expires_at = now() + interval '1 day' WHERE set_id = $1`, ts.id); err != nil {
		t.Fatal(err)
	}
	lockRows(t, tx, ts.toks...)

	// From B's cookie: the account that locked the browser needn't be the one that comes back.
	tok, err := s.Unlock(ctx, "1.2.3.4", ts.toks[1], ts.users[0].ID, setPassword)
	if err != nil || tok == "" {
		t.Fatalf("Unlock = %q, %v; want a token", tok, err)
	}
	if got := actingUser(t, s, tok); got != ts.users[0].ID {
		t.Errorf("the token acts as %v, want %v", got, ts.users[0].ID)
	}
	wantUnlocked(t, s, tok, ts.users[0].ID)
	if left := time.Until(session(t, s, tok).ExpiresAt.Time); left < SessionLifetime-time.Hour {
		t.Errorf("the new session expires in %v, want about %v", left, SessionLifetime)
	}
	if actingUser(t, s, ts.toks[0]).Valid {
		t.Error("the unlocked account's old token still works")
	}
	if n := countRows(t, tx, countSetRows, ts.id); n != 2 {
		t.Errorf("rows in the set = %d, want 2", n)
	}
}

// Someone can log in as themselves on a locked browser and copy their cookie. It must not lead to an account
// unlocked there afterwards.
func TestUnlock_EndsOlderTokens(t *testing.T) {
	for name, attackerLocked := range map[string]bool{"left locked": true, "left unlocked": false} {
		t.Run(name, func(t *testing.T) {
			tx := beginTx(t)
			s := newTestService(t, tx)
			ctx := context.Background()
			ts := newTestSet(t, s, 2)
			owner, attacker := ts.users[0], ts.users[1]
			copied := ts.toks[1]
			lockRows(t, tx, ts.toks[0])
			if attackerLocked {
				lockRows(t, tx, copied)
			}
			tok, err := s.Unlock(ctx, "1.2.3.4", copied, owner.ID, setPassword)
			if err != nil {
				t.Fatalf("Unlock: %v", err)
			}

			if _, err := s.SwitchUser(ctx, copied, owner.ID); !errors.Is(err, ErrNotInSet) {
				t.Errorf("switching with the copied cookie = %v, want ErrNotInSet", err)
			}
			if _, err := s.Unlock(ctx, "5.6.7.8", copied, attacker.ID, setPassword); !errors.Is(err, ErrInvalidCredentials) {
				t.Errorf("unlocking the attacker's own account with it = %v, want ErrInvalidCredentials", err)
			}
			_, joined, err := s.Login(ctx, "5.6.7.8", attacker.Email, setPassword, copied)
			if err != nil {
				t.Fatalf("Login: %v", err)
			}
			if _, err := s.SwitchUser(ctx, joined, owner.ID); !errors.Is(err, ErrNotInSet) {
				t.Errorf("logging in with it and switching = %v, want ErrNotInSet", err)
			}
			if got := actingUser(t, s, tok); got != owner.ID {
				t.Error("the owner should stay signed in")
			}
		})
	}
}

// Replacing a session must not unlock it: only a password does (Login and Unlock).
func TestCreateSession_KeepsLock(t *testing.T) {
	tx := beginTx(t)
	s := newTestService(t, tx)
	ts := newTestSet(t, s, 1)
	lockRows(t, tx, ts.toks[0])
	wantLocked(t, s, "the replaced session", newSession(t, s, ts.users[0], ts.id), true)
}

func TestUnlock_Refuses(t *testing.T) {
	for _, tt := range []struct {
		name, password string
		// arrange returns the token to act with and the account to unlock, given the locked set {A, B}.
		arrange func(t *testing.T, tx pgx.Tx, ts testSet) (string, pgtype.UUID)
	}{
		{"a wrong password", "wrong-password", nil},
		{"a password too short to be one", "short", nil},
		{"no password", "", nil},
		{"a stranger with the right password", setPassword, func(t *testing.T, tx pgx.Tx, ts testSet) (string, pgtype.UUID) {
			other := newTestSet(t, ts.s, 1)
			return ts.toks[0], other.users[0].ID
		}},
		{"an id with no account", setPassword, func(t *testing.T, tx pgx.Tx, ts testSet) (string, pgtype.UUID) {
			return ts.toks[0], randomUUID()
		}},
		{"a member whose session expired", setPassword, func(t *testing.T, tx pgx.Tx, ts testSet) (string, pgtype.UUID) {
			expire(t, tx, ts.toks[1])
			return ts.toks[0], ts.users[1].ID
		}},
		{"an unknown acting token", setPassword, func(t *testing.T, tx pgx.Tx, ts testSet) (string, pgtype.UUID) {
			return "not-a-token", ts.users[1].ID
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tx := beginTx(t)
			s := newTestService(t, tx)
			ts := newTestSet(t, s, 2)
			lockRows(t, tx, ts.toks...)
			token, target := ts.toks[0], ts.users[1].ID
			if tt.arrange != nil {
				token, target = tt.arrange(t, tx, ts)
			}
			before := setRows(t, tx, ts.id, target)

			tok, err := s.Unlock(context.Background(), "1.2.3.4", token, target, tt.password)
			if !errors.Is(err, ErrInvalidCredentials) || tok != "" {
				t.Errorf("Unlock = %q, %v; want no token and ErrInvalidCredentials", tok, err)
			}
			if after := setRows(t, tx, ts.id, target); after != before {
				t.Errorf("sessions changed:\n%s\nwant\n%s", after, before)
			}
		})
	}
}

func TestUnlock_NotInSetStillHashes(t *testing.T) {
	tx := beginTx(t)
	s := newTestService(t, tx)
	ctx := context.Background()
	ts := newTestSet(t, s, 1)
	lockRows(t, tx, ts.toks...)

	start := time.Now()
	_, memberErr := s.Unlock(ctx, "1.2.3.4", ts.toks[0], ts.users[0].ID, "wrong-password")
	member := time.Since(start)
	start = time.Now()
	_, strangerErr := s.Unlock(ctx, "1.2.3.4", ts.toks[0], randomUUID(), "wrong-password")
	stranger := time.Since(start)

	if !errors.Is(memberErr, ErrInvalidCredentials) || !errors.Is(strangerErr, ErrInvalidCredentials) {
		t.Fatalf("errors = %v and %v, want ErrInvalidCredentials", memberErr, strangerErr)
	}
	if stranger < member/2 {
		t.Errorf("an unknown account took %v and a member %v; want comparable cost", stranger, member)
	}
}

func TestUnlock_RateLimitedPerAccount(t *testing.T) {
	tx := beginTx(t)
	s := newTestService(t, tx)
	ctx := context.Background()
	ts := newTestSet(t, s, 2)
	lockRows(t, tx, ts.toks...)
	for _, target := range []pgtype.UUID{ts.users[0].ID, randomUUID()} {
		for i := range unlockAccountLimit {
			if _, err := s.Unlock(ctx, "1.2.3.4", ts.toks[0], target, "wrong-password"); !errors.Is(err, ErrInvalidCredentials) {
				t.Fatalf("try %d: %v, want ErrInvalidCredentials", i+1, err)
			}
		}
		_, err := s.Unlock(ctx, "5.6.7.8", ts.toks[0], target, setPassword)
		var limited *RateLimitError
		if !errors.As(err, &limited) || limited.RetryAfter <= 0 {
			t.Errorf("a try over the limit, from another address and with the right password: %v, want a RateLimitError", err)
		}
	}
	if _, err := s.Unlock(ctx, "5.6.7.8", ts.toks[0], ts.users[1].ID, setPassword); err != nil {
		t.Errorf("the other account: %v, want it to have its own limit", err)
	}
}

func TestUnlock_RateLimitedPerIP(t *testing.T) {
	tx := beginTx(t)
	s := newTestService(t, tx)
	ctx := context.Background()
	ts := newTestSet(t, s, 1)
	lockRows(t, tx, ts.toks...)
	for i := range unlockIPLimit {
		if _, err := s.Unlock(ctx, "1.2.3.4", ts.toks[0], randomUUID(), "wrong-password"); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("try %d: %v, want ErrInvalidCredentials", i+1, err)
		}
	}
	if _, err := s.Unlock(ctx, "1.2.3.4", ts.toks[0], ts.users[0].ID, setPassword); !errors.Is(err, ErrRateLimited) {
		t.Errorf("a try over the limit = %v, want ErrRateLimited", err)
	}
	if _, err := s.Unlock(ctx, "5.6.7.8", ts.toks[0], ts.users[0].ID, setPassword); err != nil {
		t.Errorf("from another address: %v, want success", err)
	}
}

// A right password gives its tries back: people unlock often, and a class can share one address.
func TestUnlock_SuccessIsNotCounted(t *testing.T) {
	tx := beginTx(t)
	s := newTestService(t, tx)
	ts := newTestSet(t, s, 1)
	tok := ts.toks[0]
	for i := range unlockIPLimit + 1 {
		lockRows(t, tx, tok)
		var err error
		if tok, err = s.Unlock(context.Background(), "1.2.3.4", tok, ts.users[0].ID, setPassword); err != nil {
			t.Fatalf("unlock %d: %v", i+1, err)
		}
	}
	for i := range unlockAccountLimit {
		if _, err := s.Unlock(context.Background(), "1.2.3.4", tok, ts.users[0].ID, "wrong-password"); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("wrong try %d: %v, want ErrInvalidCredentials", i+1, err)
		}
	}
	if _, err := s.Unlock(context.Background(), "1.2.3.4", tok, ts.users[0].ID, "wrong-password"); !errors.Is(err, ErrRateLimited) {
		t.Errorf("a wrong try over the limit = %v, want ErrRateLimited", err)
	}
}

// Someone who keeps trying one account must not use up the tries of everyone at the same address.
func TestUnlock_RefusedAccountDoesNotUseIPTries(t *testing.T) {
	tx := beginTx(t)
	s := newTestService(t, tx)
	ctx := context.Background()
	ts := newTestSet(t, s, 2)
	lockRows(t, tx, ts.toks...)
	for range unlockIPLimit + 1 {
		_, _ = s.Unlock(ctx, "1.2.3.4", ts.toks[0], ts.users[0].ID, "wrong-password")
	}
	if _, err := s.Unlock(ctx, "1.2.3.4", ts.toks[0], ts.users[1].ID, setPassword); err != nil {
		t.Errorf("another account at the same address: %v, want success", err)
	}
}

// Without this, the account menu would be a way around the lock.
func TestSwitchUser_RefusesLocked(t *testing.T) {
	for name, locked := range map[string]int{"the account asked for": 1, "the acting account": 0} {
		t.Run(name, func(t *testing.T) {
			tx := beginTx(t)
			s := newTestService(t, tx)
			ts := newTestSet(t, s, 2)
			lockRows(t, tx, ts.toks[locked])
			before := setRows(t, tx, ts.id, ts.users[1].ID)

			tok, err := s.SwitchUser(context.Background(), ts.toks[0], ts.users[1].ID)
			if !errors.Is(err, ErrNotInSet) || tok != "" {
				t.Errorf("SwitchUser = %q, %v; want no token and ErrNotInSet", tok, err)
			}
			if after := setRows(t, tx, ts.id, ts.users[1].ID); after != before {
				t.Errorf("sessions changed:\n%s\nwant\n%s", after, before)
			}
		})
	}
}

func TestLogout_PrefersUnlockedSibling(t *testing.T) {
	tx := beginTx(t)
	s := newTestService(t, tx)
	ctx := context.Background()
	ts := newTestSet(t, s, 3)
	if _, err := tx.Exec(ctx, `UPDATE sessions SET created_at = now() - interval '1 hour' WHERE id = $1`, hashToken(ts.toks[1])); err != nil {
		t.Fatal(err)
	}
	lockRows(t, tx, ts.toks[2]) // the most recently used one

	tok, err := s.Logout(ctx, ts.toks[0])
	if err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if got := actingUser(t, s, tok); got != ts.users[1].ID {
		t.Errorf("the token acts as %v, want the unlocked account %v", got, ts.users[1].ID)
	}
	wantLocked(t, s, "the locked account", ts.toks[2], true)
}

func TestLogout_OnlyLockedSiblings(t *testing.T) {
	tx := beginTx(t)
	s := newTestService(t, tx)
	ts := newTestSet(t, s, 2)
	lockRows(t, tx, ts.toks[1])
	before := session(t, s, ts.toks[1])

	tok, err := s.Logout(context.Background(), ts.toks[0])
	if err != nil || tok == "" {
		t.Fatalf("Logout = %q, %v; want a token for the locked account", tok, err)
	}
	after := session(t, s, tok)
	if after.ID == before.ID {
		t.Error("the locked account's old token was handed out again")
	}
	// Arriving at a locked account is a new lock for the browser's other tabs (lock.js).
	if !after.LockedAt.Time.After(before.LockedAt.Time) {
		t.Errorf("locked_at = %v, want later than %v", after.LockedAt.Time, before.LockedAt.Time)
	}
	after.ID, after.LockedAt = before.ID, before.LockedAt
	if after != before {
		t.Errorf("the session changed:\n%+v\nwant\n%+v", after, before)
	}
}

func TestLogin_WhileLocked(t *testing.T) {
	tx := beginTx(t)
	s := newTestService(t, tx)
	ctx := context.Background()
	ts, c := newTestSet(t, s, 2), newSetUser(t, s)
	lockRows(t, tx, ts.toks...)

	_, tok, err := s.Login(ctx, "1.2.3.4", c.Email, setPassword, ts.toks[0])
	if err != nil {
		t.Fatalf("Login as a new account: %v", err)
	}
	if got := setOf(t, s, tok); got != ts.id {
		t.Errorf("the new account's set = %v, want the browser's %v", got, ts.id)
	}
	wantUnlocked(t, s, tok, c.ID)

	_, tok, err = s.Login(ctx, "1.2.3.4", ts.users[0].Email, setPassword, tok)
	if err != nil {
		t.Fatalf("Login as a locked account: %v", err)
	}
	wantUnlocked(t, s, tok, c.ID, ts.users[0].ID)
}

func TestChangePassword_LockedMeanwhile(t *testing.T) {
	tx := beginTx(t)
	s := newTestService(t, tx)
	ctx := context.Background()
	ts := newTestSet(t, s, 1)
	lockRows(t, tx, ts.toks[0])

	u := ts.users[0]
	if _, err := s.ChangePassword(ctx, u.ID, u.PasswordHash, setPassword, "a-new-password", ts.toks[0]); !errors.Is(err, ErrSessionEnded) {
		t.Errorf("ChangePassword = %v, want ErrSessionEnded", err)
	}
	wantLocked(t, s, "the account", ts.toks[0], true)
	if got, err := s.q.GetUserByEmail(ctx, u.Email); err != nil || got.PasswordHash != u.PasswordHash {
		t.Errorf("the password changed (%v)", err)
	}
}

func TestRenewSession_SkipsLocked(t *testing.T) {
	tx := beginTx(t)
	s := newTestService(t, tx)
	ts := newTestSet(t, s, 1)
	lockRows(t, tx, ts.toks[0])
	before := session(t, s, ts.toks[0])
	if err := s.q.RenewSession(context.Background(), db.RenewSessionParams{
		ID: before.ID, ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(2 * SessionLifetime), Valid: true},
	}); err != nil {
		t.Fatalf("RenewSession: %v", err)
	}
	if after := session(t, s, ts.toks[0]); after != before {
		t.Errorf("a locked session was renewed until %v", after.ExpiresAt.Time)
	}
}

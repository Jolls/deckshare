package auth

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Jolls/deckshare/internal/db"
)

// These tests commit, because two transactions can only wait for each other across connections.
// Every user has a random email and is deleted afterwards, which cascades to its sessions.

// gate is a pool whose transactions report their backend pid and, if hold is set, stop just before
// COMMIT until it closes.
type gate struct {
	*pgxpool.Pool
	pid     chan uint32
	reached chan struct{}
	hold    chan struct{}
}

type gatedTx struct {
	pgx.Tx
	g *gate
}

func (g *gate) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := g.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	g.pid <- tx.Conn().PgConn().PID()
	return &gatedTx{Tx: tx, g: g}, nil
}

func (t *gatedTx) Commit(ctx context.Context) error {
	if t.g.hold != nil {
		close(t.g.reached)
		<-t.g.hold
	}
	return t.Tx.Commit(ctx)
}

func raceService(t *testing.T, b db.Beginner) *Service {
	t.Helper()
	s, err := New(b, Config{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s
}

// race runs first up to its COMMIT, runs second until Postgres reports it waiting for a lock or it
// finishes, then lets first commit. The order never depends on timing.
func race(t *testing.T, first, second func(*Service) error) (firstErr, secondErr error) {
	t.Helper()
	p := testPool(t)
	g1 := &gate{Pool: p, pid: make(chan uint32, 1), reached: make(chan struct{}), hold: make(chan struct{})}
	g2 := &gate{Pool: p, pid: make(chan uint32, 1)}
	commit := sync.OnceFunc(func() { close(g1.hold) })
	defer commit()
	s1, s2 := raceService(t, g1), raceService(t, g2)

	done1, done2 := make(chan error, 1), make(chan error, 1)
	go func() { done1 <- first(s1) }()
	select {
	case <-g1.reached:
	case err := <-done1:
		t.Fatalf("first returned without reaching COMMIT: %v", err)
	}
	go func() { done2 <- second(s2) }()
	var pid uint32
	select {
	case pid = <-g2.pid:
	case err := <-done2: // no transaction: already finished
		done2 <- err
	}
	for deadline := time.Now().Add(20 * time.Second); ; {
		var waiting bool
		if err := p.QueryRow(context.Background(), `SELECT cardinality(pg_blocking_pids($1)) > 0`, int32(pid)).Scan(&waiting); err != nil {
			t.Fatalf("pg_blocking_pids: %v", err)
		}
		if waiting || len(done2) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("second neither waited nor finished")
		}
	}
	commit()
	return <-done1, <-done2
}

// raceSet is a committed testSet.
type raceSet struct{ testSet }

func newRaceSet(t *testing.T, n int) raceSet {
	t.Helper()
	rs := raceSet{newTestSet(t, raceService(t, testPool(t)), n)}
	for _, u := range rs.users {
		deleteUserAfter(t, u)
	}
	return rs
}

func deleteUserAfter(t *testing.T, u db.User) {
	t.Helper()
	t.Cleanup(func() {
		if _, err := testPool(t).Exec(context.Background(), `DELETE FROM users WHERE id = $1`, u.ID); err != nil {
			t.Errorf("delete user: %v", err)
		}
	})
}

// elsewhere signs the account in to a set of its own, as on another browser.
func (rs raceSet) elsewhere(t *testing.T, u int) string {
	t.Helper()
	return newSession(t, rs.s, rs.users[u], pgtype.UUID{})
}

func (rs raceSet) wantRows(t *testing.T, want int) {
	t.Helper()
	var n int
	if err := testPool(t).QueryRow(context.Background(), countSetRows, rs.id).Scan(&n); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if n != want {
		t.Errorf("rows in the set = %d, want %d", n, want)
	}
}

func (rs raceSet) wantLive(t *testing.T, name, token string, want bool) {
	t.Helper()
	if got := actingUser(t, rs.s, token).Valid; got != want {
		t.Errorf("%s: live = %v, want %v", name, got, want)
	}
}

func wantErrs(t *testing.T, firstErr, secondErr, wantSecond error) {
	t.Helper()
	if firstErr != nil {
		t.Errorf("first: %v, want success", firstErr)
	}
	if !errors.Is(secondErr, wantSecond) {
		t.Errorf("second: %v, want %v", secondErr, wantSecond)
	}
}

// switchTo, change and login build one side of a race; *out receives the token it returns.
func (rs raceSet) switchTo(from, to int, out *string) func(*Service) error {
	return func(s *Service) (err error) {
		*out, err = s.SwitchUser(context.Background(), rs.toks[from], rs.users[to].ID)
		return err
	}
}

func (rs raceSet) change(u int, token string, out *string) func(*Service) error {
	return func(s *Service) (err error) {
		*out, err = s.ChangePassword(context.Background(), rs.users[u].ID, rs.users[u].PasswordHash, setPassword, "a-new-password", token)
		return err
	}
}

func raceLogin(email, currentToken string, out *string) func(*Service) error {
	return func(s *Service) (err error) {
		_, *out, err = s.Login(context.Background(), "1.2.3.4", email, setPassword, currentToken)
		return err
	}
}

func TestRace_PasswordChangeElsewhereThenSwitch(t *testing.T) {
	rs := newRaceSet(t, 2)
	var changed, switched string
	err1, err2 := race(t, rs.change(1, rs.elsewhere(t, 1), &changed), rs.switchTo(0, 1, &switched))
	wantErrs(t, err1, err2, ErrNotInSet)
	rs.wantRows(t, 1)
}

func TestRace_SwitchThenPasswordChangeElsewhere(t *testing.T) {
	rs := newRaceSet(t, 2)
	var switched, changed string
	err1, err2 := race(t, rs.switchTo(0, 1, &switched), rs.change(1, rs.elsewhere(t, 1), &changed))
	wantErrs(t, err1, err2, nil)
	rs.wantLive(t, "the switch's token", switched, false)
}

// The switch targets C, so it never locks B's users row: only the lock on the set stops it.
func TestRace_PasswordChangeThenOldTokenSwitchesToThird(t *testing.T) {
	rs := newRaceSet(t, 3)
	var changed, switched string
	err1, err2 := race(t, rs.change(1, rs.toks[1], &changed), rs.switchTo(0, 2, &switched))
	wantErrs(t, err1, err2, ErrNotInSet)
	rs.wantRows(t, 3)
}

func TestRace_OldTokenSwitchesToThirdThenPasswordChange(t *testing.T) {
	rs := newRaceSet(t, 3)
	var switched, changed string
	err1, err2 := race(t, rs.switchTo(0, 2, &switched), rs.change(1, rs.toks[1], &changed))
	wantErrs(t, err1, err2, nil)
	rs.wantLive(t, "the switch's token", switched, false)
	rs.wantLive(t, "the password change's token", changed, true)
	rs.wantRows(t, 3)
}

func TestRace_SameSwitchTwice(t *testing.T) {
	rs := newRaceSet(t, 2)
	var tok1, tok2 string
	err1, err2 := race(t, rs.switchTo(0, 1, &tok1), rs.switchTo(0, 1, &tok2))
	wantErrs(t, err1, err2, nil)
	rs.wantLive(t, "the first token", tok1, false)
	rs.wantLive(t, "the second token", tok2, true)
	rs.wantRows(t, 2)
}

func TestRace_SwitchThenLogoutSet(t *testing.T) {
	rs := newRaceSet(t, 2)
	var switched string
	err1, err2 := race(t, rs.switchTo(0, 1, &switched), func(s *Service) error {
		return s.LogoutSet(context.Background(), rs.toks[0])
	})
	wantErrs(t, err1, err2, nil)
	rs.wantRows(t, 0)
}

// A double-submitted "Add another account": the second request's cookie is dead by the time it runs,
// so it starts a set of its own.
func TestRace_SameLoginTwice(t *testing.T) {
	rs := newRaceSet(t, 1)
	v := newSetUser(t, rs.s)
	deleteUserAfter(t, v)
	var tok1, tok2 string
	err1, err2 := race(t, raceLogin(v.Email, rs.toks[0], &tok1), raceLogin(v.Email, rs.toks[0], &tok2))
	wantErrs(t, err1, err2, nil)
	rs.wantLive(t, "the first token", tok1, true)
	rs.wantLive(t, "the second token", tok2, true)
	rs.wantRows(t, 2)
}

func TestRace_PasswordChangeThenLoginWithOldPassword(t *testing.T) {
	rs := newRaceSet(t, 1)
	var changed, tok string
	err1, err2 := race(t, rs.change(0, rs.toks[0], &changed), raceLogin(rs.users[0].Email, "", &tok))
	wantErrs(t, err1, err2, ErrInvalidCredentials)
}

func TestRace_ResetThenPasswordChange(t *testing.T) {
	rs := newRaceSet(t, 1)
	raw := mintReset(t, rs.s, rs.users[0].Email)
	var reset, changed string
	err1, err2 := race(t, func(s *Service) (err error) {
		reset, err = s.ResetPassword(context.Background(), "1.2.3.4", raw, "the-reset-password")
		return err
	}, rs.change(0, rs.toks[0], &changed))
	wantErrs(t, err1, err2, ErrSessionEnded)
	rs.wantLive(t, "the reset's token", reset, true)
}

// lock and unlock build one side of a race, like switchTo.
func (rs raceSet) lock() func(*Service) error {
	return func(s *Service) error { return s.Lock(context.Background(), rs.toks[0]) }
}

func (rs raceSet) unlock(u int, out *string) func(*Service) error {
	return func(s *Service) (err error) {
		*out, err = s.Unlock(context.Background(), "1.2.3.4", rs.toks[0], rs.users[u].ID, setPassword)
		return err
	}
}

func TestRace_LockThenSwitch(t *testing.T) {
	rs := newRaceSet(t, 2)
	var switched string
	err1, err2 := race(t, rs.lock(), rs.switchTo(0, 1, &switched))
	wantErrs(t, err1, err2, ErrNotInSet)
	wantLocked(t, rs.s, "the acting account", rs.toks[0], true)
	wantLocked(t, rs.s, "the account asked for", rs.toks[1], true)
}

func TestRace_SwitchThenLock(t *testing.T) {
	rs := newRaceSet(t, 2)
	var switched string
	err1, err2 := race(t, rs.switchTo(0, 1, &switched), rs.lock())
	wantErrs(t, err1, err2, nil)
	wantLocked(t, rs.s, "the switch's session", switched, true)
}

func TestRace_LockThenLogout(t *testing.T) {
	rs := newRaceSet(t, 2)
	var tok string
	err1, err2 := race(t, rs.lock(), func(s *Service) (err error) {
		tok, err = s.Logout(context.Background(), rs.toks[0])
		return err
	})
	wantErrs(t, err1, err2, nil)
	wantLocked(t, rs.s, "the session the logout moved to", tok, true)
}

func TestRace_LockThenPasswordChange(t *testing.T) {
	rs := newRaceSet(t, 1)
	var changed string
	err1, err2 := race(t, rs.lock(), rs.change(0, rs.toks[0], &changed))
	wantErrs(t, err1, err2, ErrSessionEnded)
}

func TestRace_LockThenLogin(t *testing.T) {
	rs := newRaceSet(t, 1)
	v := newSetUser(t, rs.s)
	deleteUserAfter(t, v)
	var tok string
	err1, err2 := race(t, rs.lock(), raceLogin(v.Email, rs.toks[0], &tok))
	wantErrs(t, err1, err2, nil)
	members, err := rs.s.SetMembers(context.Background(), tok)
	if err != nil || len(members) != 2 {
		t.Fatalf("members = %v, %v; want 2", members, err)
	}
	for _, m := range members {
		if m.LockedAt.Valid == m.Active {
			t.Errorf("active = %v, locked = %v; want only the account that logged in unlocked", m.Active, m.LockedAt.Valid)
		}
	}
}

func TestRace_PasswordChangeElsewhereThenUnlock(t *testing.T) {
	rs := newRaceSet(t, 2)
	lockRows(t, testPool(t), rs.toks...)
	var changed, unlocked string
	err1, err2 := race(t, rs.change(1, rs.elsewhere(t, 1), &changed), rs.unlock(1, &unlocked))
	wantErrs(t, err1, err2, ErrInvalidCredentials)
	rs.wantRows(t, 1)
}

func TestRace_UnlockThenPasswordChangeElsewhere(t *testing.T) {
	rs := newRaceSet(t, 2)
	lockRows(t, testPool(t), rs.toks...)
	var unlocked, changed string
	err1, err2 := race(t, rs.unlock(1, &unlocked), rs.change(1, rs.elsewhere(t, 1), &changed))
	wantErrs(t, err1, err2, nil)
	rs.wantLive(t, "the unlock's token", unlocked, false)
}

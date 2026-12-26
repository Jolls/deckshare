package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/alexedwards/argon2id"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/db"
)

const setPassword = "correct-horse-battery"

var setHash = sync.OnceValues(func() (string, error) {
	return argon2id.CreateHash(setPassword, argon2id.DefaultParams)
})

// testSet is one browser's session set, with each account's live token.
type testSet struct {
	s     *Service
	id    pgtype.UUID
	users []db.User
	toks  []string
}

// newTestSet signs n new accounts in to one set. It stores the rows directly, so it doesn't depend
// on Login joining a set.
func newTestSet(t *testing.T, s *Service, n int) testSet {
	t.Helper()
	ts := testSet{s: s, id: randomUUID()}
	for range n {
		u := newSetUser(t, s)
		ts.users, ts.toks = append(ts.users, u), append(ts.toks, newSession(t, s, u, ts.id))
	}
	return ts
}

func newSetUser(t *testing.T, s *Service) db.User {
	t.Helper()
	hash, err := setHash()
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	var b [8]byte
	_, _ = rand.Read(b[:])
	u, err := s.q.CreateUser(context.Background(), db.CreateUserParams{
		Email: "set179-" + hex.EncodeToString(b[:]) + "@example.com", PasswordHash: hash, DisplayName: "Set",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	return u
}

// newSession signs u in to the set, or in to a new set of its own if set is the zero UUID.
func newSession(t *testing.T, s *Service, u db.User, set pgtype.UUID) string {
	t.Helper()
	tok, err := createSession(context.Background(), s.q, u.ID, set)
	if err != nil {
		t.Fatalf("createSession: %v", err)
	}
	return tok
}

func randomUUID() pgtype.UUID {
	id := pgtype.UUID{Valid: true}
	_, _ = rand.Read(id.Bytes[:])
	return id
}

// actingUser returns the account a live token acts as, or the zero UUID if the token is dead.
func actingUser(t *testing.T, s *Service, token string) pgtype.UUID {
	t.Helper()
	row, err := s.q.GetSessionUser(context.Background(), hashToken(token))
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("GetSessionUser: %v", err)
	}
	return row.User.ID
}

func setOf(t *testing.T, s *Service, token string) pgtype.UUID {
	t.Helper()
	sess, err := s.q.GetSession(context.Background(), hashToken(token))
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	return sess.SetID
}

func memberIDs(t *testing.T, s *Service, token string) []pgtype.UUID {
	t.Helper()
	members, err := s.SetMembers(context.Background(), token)
	if err != nil {
		t.Fatalf("SetMembers: %v", err)
	}
	var ids []pgtype.UUID
	for _, m := range members {
		ids = append(ids, m.ID)
	}
	return ids
}

func expire(t *testing.T, tx pgx.Tx, token string) {
	t.Helper()
	if _, err := tx.Exec(context.Background(), `UPDATE sessions SET expires_at = now() - interval '1 hour' WHERE id = $1`,
		hashToken(token)); err != nil {
		t.Fatalf("expire session: %v", err)
	}
}

const (
	countSetRows  = `SELECT count(*) FROM sessions WHERE set_id = $1`
	countUserRows = `SELECT count(*) FROM sessions WHERE user_id = $1`
)

func TestLogin_JoinsLiveSet(t *testing.T) {
	s := newTestService(t, beginTx(t))
	ts, b := newTestSet(t, s, 1), newSetUser(t, s)

	_, tok, err := s.Login(context.Background(), "1.2.3.4", b.Email, setPassword, ts.toks[0])
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if got := setOf(t, s, tok); got != ts.id {
		t.Errorf("new session's set = %v, want the browser's set %v", got, ts.id)
	}
	if got := actingUser(t, s, tok); got != b.ID {
		t.Errorf("new session acts as %v, want %v", got, b.ID)
	}
}

// Someone who copied the browser's cookie must not gain the account added after them.
func TestLogin_JoinEndsOlderTokens(t *testing.T) {
	s := newTestService(t, beginTx(t))
	ctx := context.Background()
	ts, b := newTestSet(t, s, 1), newSetUser(t, s)

	_, tok, err := s.Login(ctx, "1.2.3.4", b.Email, setPassword, ts.toks[0])
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if actingUser(t, s, ts.toks[0]).Valid {
		t.Error("the token from before the login still works")
	}
	if got := memberIDs(t, s, tok); !slices.Contains(got, ts.users[0].ID) {
		t.Errorf("members = %v, want the first account still signed in", got)
	}
	if _, err := s.SwitchUser(ctx, ts.toks[0], b.ID); !errors.Is(err, ErrNotInSet) {
		t.Errorf("SwitchUser with the old token error = %v, want ErrNotInSet", err)
	}
}

func TestLogin_SameAccountTwiceKeepsOneRow(t *testing.T) {
	tx := beginTx(t)
	s := newTestService(t, tx)
	ts := newTestSet(t, s, 1)

	_, tok, err := s.Login(context.Background(), "1.2.3.4", ts.users[0].Email, setPassword, ts.toks[0])
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if n := countRows(t, tx, countUserRows, ts.users[0].ID); n != 1 {
		t.Errorf("sessions for the account = %d, want 1", n)
	}
	if actingUser(t, s, tok) != ts.users[0].ID || setOf(t, s, tok) != ts.id {
		t.Error("the new token should act as the account, in the same set")
	}
	if actingUser(t, s, ts.toks[0]).Valid {
		t.Error("the replaced token still works")
	}
}

func TestLogin_ReplacesExpiredSibling(t *testing.T) {
	tx := beginTx(t)
	s := newTestService(t, tx)
	ts := newTestSet(t, s, 2)
	expire(t, tx, ts.toks[1])

	_, tok, err := s.Login(context.Background(), "1.2.3.4", ts.users[1].Email, setPassword, ts.toks[0])
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if got := setOf(t, s, tok); got != ts.id {
		t.Errorf("new session's set = %v, want %v", got, ts.id)
	}
	if n := countRows(t, tx, countUserRows+` AND expires_at > now()`, ts.users[1].ID); n != 1 {
		t.Errorf("live sessions for the account = %d, want 1", n)
	}
	if n := countRows(t, tx, countUserRows, ts.users[1].ID); n != 1 {
		t.Errorf("sessions for the account = %d, want the expired one replaced", n)
	}
}

func TestSwitchUser_RoundTripKeepsOneRowEach(t *testing.T) {
	tx := beginTx(t)
	s := newTestService(t, tx)
	ctx := context.Background()
	ts := newTestSet(t, s, 2)

	tokB, err := s.SwitchUser(ctx, ts.toks[0], ts.users[1].ID)
	if err != nil {
		t.Fatalf("SwitchUser A to B: %v", err)
	}
	if got := actingUser(t, s, tokB); got != ts.users[1].ID {
		t.Errorf("after A to B the token acts as %v, want B", got)
	}
	tokA, err := s.SwitchUser(ctx, tokB, ts.users[0].ID)
	if err != nil {
		t.Fatalf("SwitchUser B to A: %v", err)
	}
	if got := actingUser(t, s, tokA); got != ts.users[0].ID {
		t.Errorf("after B to A the token acts as %v, want A", got)
	}
	for i, u := range ts.users {
		if n := countRows(t, tx, countSetRows+` AND user_id = $2`, ts.id, u.ID); n != 1 {
			t.Errorf("account %d has %d rows in the set, want 1", i, n)
		}
	}
}

// Grades the departed account's tabs still have in flight must be saved, not lost.
func TestSwitchUser_KeepsDepartedToken(t *testing.T) {
	s := newTestService(t, beginTx(t))
	ts := newTestSet(t, s, 2)

	if _, err := s.SwitchUser(context.Background(), ts.toks[0], ts.users[1].ID); err != nil {
		t.Fatalf("SwitchUser: %v", err)
	}
	if got := actingUser(t, s, ts.toks[0]); got != ts.users[0].ID {
		t.Errorf("the departed token acts as %v, want A still", got)
	}
}

func TestSwitchUser_Refuses(t *testing.T) {
	for _, tt := range []struct {
		name string
		// arrange returns the token to act with and the account to ask for, given the set {A, B}.
		arrange func(t *testing.T, tx pgx.Tx, ts testSet) (string, pgtype.UUID)
	}{
		{"a stranger signed in elsewhere", func(t *testing.T, tx pgx.Tx, ts testSet) (string, pgtype.UUID) {
			other := newTestSet(t, ts.s, 1)
			return ts.toks[0], other.users[0].ID
		}},
		{"an id with no account", func(t *testing.T, tx pgx.Tx, ts testSet) (string, pgtype.UUID) {
			return ts.toks[0], randomUUID()
		}},
		{"a member whose session expired", func(t *testing.T, tx pgx.Tx, ts testSet) (string, pgtype.UUID) {
			expire(t, tx, ts.toks[1])
			return ts.toks[0], ts.users[1].ID
		}},
		{"an expired acting token", func(t *testing.T, tx pgx.Tx, ts testSet) (string, pgtype.UUID) {
			expire(t, tx, ts.toks[0])
			return ts.toks[0], ts.users[1].ID
		}},
		{"an unknown acting token", func(t *testing.T, tx pgx.Tx, ts testSet) (string, pgtype.UUID) {
			return "not-a-token", ts.users[1].ID
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tx := beginTx(t)
			s := newTestService(t, tx)
			ts := newTestSet(t, s, 2)
			token, target := tt.arrange(t, tx, ts)
			snapshot := func() (rows string) {
				t.Helper()
				if err := tx.QueryRow(context.Background(),
					`SELECT string_agg(s::text, E'\n' ORDER BY s.id) FROM sessions s WHERE s.set_id = $1 OR s.user_id = $2`,
					ts.id, target).Scan(&rows); err != nil {
					t.Fatalf("snapshot: %v", err)
				}
				return rows
			}
			before := snapshot()

			tok, err := s.SwitchUser(context.Background(), token, target)
			if !errors.Is(err, ErrNotInSet) || tok != "" {
				t.Errorf("SwitchUser = %q, %v; want no token and ErrNotInSet", tok, err)
			}
			if after := snapshot(); after != before {
				t.Errorf("sessions changed:\n%s\nwant\n%s", after, before)
			}
		})
	}
}

func TestChangePassword_KeepsSetAndEndsSiblingTokens(t *testing.T) {
	s := newTestService(t, beginTx(t))
	ts := newTestSet(t, s, 2)
	a, b := ts.users[0], ts.users[1]
	elsewhere := newSession(t, s, a, pgtype.UUID{})

	tok, err := s.ChangePassword(context.Background(), a.ID, a.PasswordHash, setPassword, "a-new-password", ts.toks[0])
	if err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}
	if got := setOf(t, s, tok); got != ts.id {
		t.Errorf("replacement session's set = %v, want %v", got, ts.id)
	}
	if got := memberIDs(t, s, tok); !slices.Contains(got, b.ID) {
		t.Errorf("members = %v, want B still signed in", got)
	}
	if actingUser(t, s, ts.toks[1]).Valid {
		t.Error("B's old token still works, so a copy of it could switch back to A")
	}
	if actingUser(t, s, elsewhere).Valid {
		t.Error("A's session in another browser still works")
	}
}

func TestChangePassword_DeadActingSession(t *testing.T) {
	tx := beginTx(t)
	s := newTestService(t, tx)
	ctx := context.Background()
	ts := newTestSet(t, s, 1)
	a := ts.users[0]
	if err := s.q.DeleteSession(ctx, hashToken(ts.toks[0])); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}

	if _, err := s.ChangePassword(ctx, a.ID, a.PasswordHash, setPassword, "a-new-password", ts.toks[0]); !errors.Is(err, ErrSessionEnded) {
		t.Errorf("ChangePassword error = %v, want ErrSessionEnded", err)
	}
	assertPasswordUnchanged(t, tx, a)
}

func TestResetPassword_StartsNewSetAndLeavesSiblings(t *testing.T) {
	tx := beginTx(t)
	s := newTestService(t, tx)
	ts := newTestSet(t, s, 2)

	tok, err := s.ResetPassword(context.Background(), "1.2.3.4", mintReset(t, s, ts.users[0].Email), "a-new-password")
	if err != nil {
		t.Fatalf("ResetPassword: %v", err)
	}
	if setOf(t, s, tok) == ts.id {
		t.Error("the reset's session should be in a new set")
	}
	if n := countRows(t, tx, countSetRows, ts.id); n != 1 {
		t.Errorf("rows left in the old set = %d, want B's only", n)
	}
	if got := actingUser(t, s, ts.toks[1]); got != ts.users[1].ID {
		t.Errorf("B's token acts as %v, want B still", got)
	}
}

func TestLogout_FallsBackToNewestSibling(t *testing.T) {
	for _, newest := range []int{1, 2} {
		tx := beginTx(t)
		s := newTestService(t, tx)
		ctx := context.Background()
		ts := newTestSet(t, s, 3)
		for i := 1; i <= 2; i++ {
			age := "2 hours"
			if i == newest {
				age = "1 hour"
			}
			if _, err := tx.Exec(ctx, `UPDATE sessions SET created_at = now() - $2::text::interval WHERE id = $1`,
				hashToken(ts.toks[i]), age); err != nil {
				t.Fatalf("set created_at: %v", err)
			}
		}

		tok, err := s.Logout(ctx, ts.toks[0])
		if err != nil {
			t.Fatalf("Logout: %v", err)
		}
		if got := actingUser(t, s, tok); got != ts.users[newest].ID {
			t.Errorf("newest = account %d: the returned token acts as %v, want %v", newest, got, ts.users[newest].ID)
		}
		if n := countRows(t, tx, countUserRows, ts.users[0].ID); n != 0 {
			t.Errorf("sessions for the signed-out account = %d, want 0", n)
		}
		if n := countRows(t, tx, countSetRows, ts.id); n != 2 {
			t.Errorf("rows left in the set = %d, want 2", n)
		}
	}
}

func TestLogoutSet_OnlyThisSet(t *testing.T) {
	tx := beginTx(t)
	s := newTestService(t, tx)
	ts := newTestSet(t, s, 2)
	elsewhere := newSession(t, s, ts.users[0], pgtype.UUID{})

	if err := s.LogoutSet(context.Background(), ts.toks[0]); err != nil {
		t.Fatalf("LogoutSet: %v", err)
	}
	if n := countRows(t, tx, countSetRows, ts.id); n != 0 {
		t.Errorf("rows left in the set = %d, want 0", n)
	}
	if !actingUser(t, s, elsewhere).Valid {
		t.Error("the account's session in another browser should still work")
	}
}

func TestRemoveMember_OnlyThisSet(t *testing.T) {
	tx := beginTx(t)
	s := newTestService(t, tx)
	ctx := context.Background()
	ts, stranger := newTestSet(t, s, 2), newTestSet(t, s, 1)
	elsewhere := newSession(t, s, ts.users[1], pgtype.UUID{})

	if err := s.RemoveMember(ctx, ts.toks[0], ts.users[1].ID); err != nil {
		t.Errorf("RemoveMember: %v", err)
	}
	if actingUser(t, s, ts.toks[1]).Valid {
		t.Error("the removed account's session in this set still works")
	}
	if !actingUser(t, s, elsewhere).Valid {
		t.Error("the removed account's session in another browser should still work")
	}

	if err := s.RemoveMember(ctx, ts.toks[0], stranger.users[0].ID); err != nil {
		t.Errorf("RemoveMember on an account that isn't in the set: %v, want nil", err)
	}
	if !actingUser(t, s, stranger.toks[0]).Valid || !actingUser(t, s, ts.toks[0]).Valid {
		t.Error("removing a stranger changed a session")
	}
}

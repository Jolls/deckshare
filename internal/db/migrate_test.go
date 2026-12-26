package db

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io/fs"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"unicode"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Jolls/deckshare"
)

// migrationPool opens a pool whose search_path is a throwaway schema, so Migrate's tables and its
// goose_db_version bookkeeping all land there and the shared dev database is never touched or reset
// (CLAUDE.md §16). Skipped without DATABASE_URL.
func migrationPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	admin := testPool(t)
	ctx := context.Background()

	var suffix [4]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatalf("random schema suffix: %v", err)
	}
	schema := "migtest_" + hex.EncodeToString(suffix[:])
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}

	u, err := url.Parse(os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatalf("parse DATABASE_URL: %v", err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	p, err := NewPool(ctx, u.String())
	if err != nil {
		t.Fatalf("open migration pool: %v", err)
	}
	t.Cleanup(func() {
		p.Close()
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("drop schema %s: %v", schema, err)
		}
	})
	return p
}

// embeddedMigrationNames is the sorted .sql names of the embedded migrations.
func embeddedMigrationNames(t *testing.T) []string {
	t.Helper()
	names, err := fs.Glob(deckshare.Migrations(), "*.sql")
	if err != nil {
		t.Fatalf("glob embedded migrations: %v", err)
	}
	slices.Sort(names)
	if len(names) == 0 {
		t.Fatal("no embedded migrations")
	}
	return names
}

// migrateToBefore applies the embedded migrations that come before the one named prefix*, so a test
// can seed the rows that migration has to fix.
func migrateToBefore(t *testing.T, pool *pgxpool.Pool, prefix string) {
	t.Helper()
	names := embeddedMigrationNames(t)
	idx := slices.IndexFunc(names, func(n string) bool { return strings.HasPrefix(n, prefix) })
	if idx < 0 {
		t.Fatalf("no %s* migration embedded", prefix)
	}
	before := fstest.MapFS{}
	for _, name := range names[:idx] {
		b, err := fs.ReadFile(deckshare.Migrations(), name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		before[name] = &fstest.MapFile{Data: b}
	}
	if _, err := Migrate(context.Background(), pool, before); err != nil {
		t.Fatalf("Migrate up to just before %s*: %v", prefix, err)
	}
}

func scalar[T any](t *testing.T, pool *pgxpool.Pool, query string, args ...any) T {
	t.Helper()
	var v T
	if err := pool.QueryRow(context.Background(), query, args...).Scan(&v); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return v
}

func tableExists(t *testing.T, pool *pgxpool.Pool, name string) bool {
	t.Helper()
	return scalar[bool](t, pool, "SELECT to_regclass(current_schema() || '.' || $1) IS NOT NULL", name)
}

func TestMigrate_AppliesAllToFreshSchema(t *testing.T) {
	pool := migrationPool(t)
	names := embeddedMigrationNames(t)

	applied, err := Migrate(context.Background(), pool, deckshare.Migrations())
	if err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if applied != len(names) {
		t.Errorf("applied = %d, want %d", applied, len(names))
	}
	for _, table := range []string{"users", "sessions", "review_log", "user_card_state", "goose_db_version"} {
		if !tableExists(t, pool, table) {
			t.Errorf("table %s missing after Migrate", table)
		}
	}
	last, err := strconv.Atoi(strings.SplitN(names[len(names)-1], "_", 2)[0])
	if err != nil {
		t.Fatalf("parse last migration number: %v", err)
	}
	if got := scalar[int64](t, pool, "SELECT max(version_id) FROM goose_db_version"); got != int64(last) {
		t.Errorf("max(version_id) = %d, want %d", got, last)
	}
	// Migrate borrowed the pool through database/sql; it must not have closed it.
	if err := pool.Ping(context.Background()); err != nil {
		t.Errorf("pool unusable after Migrate: %v", err)
	}
}

func TestMigrate_Idempotent(t *testing.T) {
	pool := migrationPool(t)
	ctx := context.Background()

	if _, err := Migrate(ctx, pool, deckshare.Migrations()); err != nil {
		t.Fatalf("first Migrate: %v", err)
	}
	if !tableExists(t, pool, "users") {
		t.Fatal("users table missing after first Migrate")
	}
	rows := scalar[int64](t, pool, "SELECT count(*) FROM goose_db_version")

	applied, err := Migrate(ctx, pool, deckshare.Migrations())
	if err != nil {
		t.Fatalf("second Migrate: %v", err)
	}
	if applied != 0 {
		t.Errorf("second Migrate applied %d, want 0", applied)
	}
	if got := scalar[int64](t, pool, "SELECT count(*) FROM goose_db_version"); got != rows {
		t.Errorf("goose_db_version rows = %d after second Migrate, want %d", got, rows)
	}
}

// A dev database already migrated by the goose CLI up to some version must be picked up from there.
func TestMigrate_ResumesFromPartiallyMigrated(t *testing.T) {
	pool := migrationPool(t)
	ctx := context.Background()
	names := embeddedMigrationNames(t)

	first := fstest.MapFS{}
	for _, name := range names[:3] {
		b, err := fs.ReadFile(deckshare.Migrations(), name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		first[name] = &fstest.MapFile{Data: b}
	}
	applied, err := Migrate(ctx, pool, first)
	if err != nil {
		t.Fatalf("partial Migrate: %v", err)
	}
	if applied != 3 {
		t.Fatalf("partial Migrate applied %d, want 3", applied)
	}

	applied, err = Migrate(ctx, pool, deckshare.Migrations())
	if err != nil {
		t.Fatalf("resumed Migrate: %v", err)
	}
	if want := len(names) - 3; applied != want {
		t.Errorf("resumed Migrate applied %d, want %d", applied, want)
	}
	if !tableExists(t, pool, "review_log") {
		t.Error("review_log missing after resumed Migrate")
	}
}

func TestMigrate_FailsFastOnBadSQL(t *testing.T) {
	pool := migrationPool(t)
	fsys := fstest.MapFS{
		"00001_ok.sql":  {Data: []byte("-- +goose Up\nCREATE TABLE t1 (id int);\n")},
		"00002_bad.sql": {Data: []byte("-- +goose Up\nTHIS IS NOT SQL;\n")},
	}

	_, err := Migrate(context.Background(), pool, fsys)
	if err == nil {
		t.Fatal("Migrate succeeded on invalid SQL, want an error")
	}
	if !strings.Contains(err.Error(), "00002_bad.sql") {
		t.Errorf("error %q does not name the failing file 00002_bad.sql", err)
	}
	if !tableExists(t, pool, "t1") {
		t.Error("t1 missing: the migration before the failure should stay applied")
	}
	if n := scalar[int64](t, pool, "SELECT count(*) FROM goose_db_version WHERE version_id = 2"); n != 0 {
		t.Errorf("goose_db_version has %d row(s) for the failed version 2, want 0", n)
	}
}

// #240: migration 00027 gives every position-less card the same treatment CreateCard now does --
// per deck, in card-id (creation) order, after the deck's current highest position -- and leaves
// already-positioned cards alone. Seeded at the state just before the migration, in a committed
// transaction on the throwaway schema, then migrated.
func TestMigrate_00027BackfillsNullPositionsPerDeck(t *testing.T) {
	pool := migrationPool(t)
	ctx := context.Background()
	migrateToBefore(t, pool, "00027_")

	seed, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin seed tx: %v", err)
	}
	user := mustUser(t, seed)
	noteType := mustNoteType(t, seed, user)
	template := mustTemplate(t, seed, noteType, 0)
	seedDeck := func(positions ...*int32) (deck pgtype.UUID, cards []pgtype.UUID) {
		deck = mustDeck(t, seed, user)
		for _, pos := range positions {
			cards = append(cards, mustCardWithPosition(t, seed, mustNote(t, seed, user, noteType, deck), template, deck, 0, pos))
		}
		return deck, cards
	}
	_, a := seedDeck(int32p(5), nil, int32p(3), nil)
	_, b := seedDeck(nil, nil)
	_, c := seedDeck(int32p(2), int32p(4))
	if err := seed.Commit(ctx); err != nil {
		t.Fatalf("commit seed: %v", err)
	}

	if _, err := Migrate(ctx, pool, deckshare.Migrations()); err != nil {
		t.Fatalf("Migrate (00027 onward): %v", err)
	}

	for _, tc := range []struct {
		name  string
		cards []pgtype.UUID
		want  []int32
	}{
		{"deck A: NULLs continue after max 5, ids in order", a, []int32{5, 6, 3, 7}},
		{"deck B: all NULL start at 1", b, []int32{1, 2}},
		{"deck C: nothing to backfill", c, []int32{2, 4}},
	} {
		for i, card := range tc.cards {
			var got pgtype.Int4
			if err := pool.QueryRow(ctx, `SELECT import_due_position FROM cards WHERE id = $1`, card).Scan(&got); err != nil {
				t.Fatalf("%s: read card %d: %v", tc.name, i, err)
			}
			if !got.Valid || got.Int32 != tc.want[i] {
				t.Errorf("%s: card %d import_due_position = %+v, want %d", tc.name, i, got, tc.want[i])
			}
		}
	}
}

// #349: migration 00029 rewrites tags holding spaces the way AI import now stores them, and leaves
// every other note alone.
func TestMigrate_00029JoinsSpacedTags(t *testing.T) {
	pool := migrationPool(t)
	ctx := context.Background()
	migrateToBefore(t, pool, "00029_")

	var everySpace string
	for r := range rune(0x10000) {
		if unicode.IsSpace(r) {
			everySpace += "a" + string(r)
		}
	}
	everySpace += "a"

	cases := []struct {
		name       string
		tags, want []string
		note       pgtype.UUID
	}{
		{name: "words joined", tags: []string{"x", "heart failure"}, want: []string{"x", "heart_failure"}},
		{name: "runs of whitespace, trimmed", tags: []string{" a \t\n b "}, want: []string{"a_b"}},
		{name: "every space strings.Fields splits on", tags: []string{everySpace}, want: []string{strings.Join(strings.Fields(everySpace), "_")}},
		{name: "repeat after joining keeps the first place", tags: []string{"b c", "a", "b_c"}, want: []string{"b_c", "a"}},
		{name: "only blanks", tags: []string{" ", ""}, want: []string{}},
		{name: "underscores kept", tags: []string{"_a b_"}, want: []string{"_a_b_"}},
		{name: "nothing to fix", tags: []string{"b", "a", "b"}, want: []string{"b", "a", "b"}},
		{name: "no tags", tags: []string{}, want: []string{}},
	}
	seed, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin seed tx: %v", err)
	}
	user := mustUser(t, seed)
	noteType, deck := mustNoteType(t, seed, user), mustDeck(t, seed, user)
	for i := range cases {
		cases[i].note = mustNote(t, seed, user, noteType, deck)
		if _, err := seed.Exec(ctx, `UPDATE notes SET tags = $2 WHERE id = $1`, cases[i].note, cases[i].tags); err != nil {
			t.Fatalf("%s: seed tags: %v", cases[i].name, err)
		}
	}
	if err := seed.Commit(ctx); err != nil {
		t.Fatalf("commit seed: %v", err)
	}

	if _, err := Migrate(ctx, pool, deckshare.Migrations()); err != nil {
		t.Fatalf("Migrate (00029 onward): %v", err)
	}
	for _, tc := range cases {
		if got := scalar[[]string](t, pool, `SELECT tags FROM notes WHERE id = $1`, tc.note); !slices.Equal(got, tc.want) {
			t.Errorf("%s: tags = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// #179: sessions that exist when 00030 runs stay signed in, each alone in a set of its own.
func TestMigrate_00030GivesEachSessionItsOwnSet(t *testing.T) {
	pool := migrationPool(t)
	ctx := context.Background()
	migrateToBefore(t, pool, "00030_")

	seed, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin seed tx: %v", err)
	}
	first, second := mustUser(t, seed), mustUser(t, seed)
	want := []string{"first-a", "first-b", "second-a"}
	for i, user := range []pgtype.UUID{first, first, second} {
		if _, err := seed.Exec(ctx, `INSERT INTO sessions (id, user_id, expires_at) VALUES ($1, $2, now() + interval '1 day')`,
			want[i], user); err != nil {
			t.Fatalf("seed session %s: %v", want[i], err)
		}
	}
	if err := seed.Commit(ctx); err != nil {
		t.Fatalf("commit seed: %v", err)
	}

	if _, err := Migrate(ctx, pool, deckshare.Migrations()); err != nil {
		t.Fatalf("Migrate (00030 onward): %v", err)
	}
	if got := scalar[[]string](t, pool, `SELECT array_agg(id ORDER BY id) FROM sessions`); !slices.Equal(got, want) {
		t.Errorf("session ids = %q, want %q", got, want)
	}
	if got := scalar[int64](t, pool, `SELECT count(DISTINCT set_id) FROM sessions`); got != 3 {
		t.Errorf("distinct set_ids = %d, want 3", got)
	}
}

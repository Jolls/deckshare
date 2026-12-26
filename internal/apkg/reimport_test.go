package apkg

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/db"
)

// A review made in DeckShare has no anki_id, so the dedup key alone would log it again when the user
// re-imports their own export -- permanently wrong training data (CLAUDE.md §2.5).
func TestImport_OwnExportDoesNotDuplicateReviews(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	store := testMediaStore(t)
	owner := importSpec(t, tx, defaultSynthSpec(t), store)
	deck := deckNamed(t, tx, owner, "Default")
	if _, err := tx.Exec(ctx, `
		INSERT INTO review_log (user_id, card_id, rating, reviewed_at, state_before, learning_steps_before,
		                        elapsed_days_before, scheduled_days_after, review_kind)
		SELECT n.owner_id, c.id, 3, '2025-01-01T10:00:00.123456Z', 2, 0, 3, 8, 1
		FROM cards c JOIN notes n ON n.id = c.note_id
		WHERE n.owner_id = $1 AND n.guid = 'guid-note-1' AND c.ordinal = 0`, owner); err != nil {
		t.Fatalf("insert review: %v", err)
	}
	count := func() (n int) {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM review_log WHERE user_id = $1`, owner).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := count()
	for i := range 2 {
		col, err := Export(ctx, tx, deck.ID, owner, time.Now(), store)
		if err != nil {
			t.Fatalf("Export %d: %v", i, err)
		}
		if _, err := Import(ctx, tx, owner, writeAndRead(t, col), time.Now(), store); err != nil {
			t.Fatalf("Import %d: %v", i, err)
		}
		if got := count(); got != before {
			t.Errorf("after re-import %d: %d reviews, want %d", i+1, got, before)
		}
	}
}

// Reviews of two cards can share an id when the cards came from different collections. Export then moves
// one of them by a millisecond, and a re-import must still recognise it.
func TestImport_OwnExportWithClashingReviewIDsDoesNotDuplicate(t *testing.T) {
	for _, ankiID := range []string{"rl.anki_id", "NULL"} {
		t.Run(ankiID, func(t *testing.T) {
			tx := beginTx(t)
			ctx := context.Background()
			store := testMediaStore(t)
			owner := importSpec(t, tx, defaultSynthSpec(t), store)
			deck := deckNamed(t, tx, owner, "Default")
			if _, err := tx.Exec(ctx, `
				INSERT INTO review_log (user_id, card_id, rating, reviewed_at, state_before, learning_steps_before,
				                        elapsed_days_before, scheduled_days_after, review_kind, anki_id)
				SELECT rl.user_id, c.id, rl.rating, rl.reviewed_at, 2, 0, 0, 1, 1, `+ankiID+`
				FROM review_log rl, cards c JOIN notes n ON n.id = c.note_id
				WHERE rl.user_id = $1 AND n.owner_id = $1 AND n.guid = 'guid-note-3'`, owner); err != nil {
				t.Fatalf("insert reviews: %v", err)
			}
			for i := range 2 {
				col, err := Export(ctx, tx, deck.ID, owner, time.Now(), store)
				if err != nil {
					t.Fatalf("Export %d: %v", i, err)
				}
				res, err := Import(ctx, tx, owner, writeAndRead(t, col), time.Now(), store)
				if err != nil {
					t.Fatalf("Import %d: %v", i, err)
				}
				if res.ReviewsInserted != 0 {
					t.Errorf("re-import %d logged %d reviews again", i+1, res.ReviewsInserted)
				}
			}
		})
	}
}

// A grade dated in the future is stored as the time it arrived, so a batch can hold two reviews of one card
// with the same rating at the same instant. Both are real, and an import has to keep both.
func TestImport_KeepsReviewsAtTheSameInstant(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	store := testMediaStore(t)
	owner := importSpec(t, tx, defaultSynthSpec(t), store)
	deck := deckNamed(t, tx, owner, "Default")
	if _, err := tx.Exec(ctx, `
		INSERT INTO review_log (user_id, card_id, rating, reviewed_at, state_before, learning_steps_before,
		                        elapsed_days_before, scheduled_days_after, review_kind)
		SELECT n.owner_id, c.id, 3, '2025-01-01T10:00:00.123456Z', 2, 0, 0, 8, 1
		FROM cards c JOIN notes n ON n.id = c.note_id, generate_series(1, 2)
		WHERE n.owner_id = $1 AND n.guid = 'guid-note-1' AND c.ordinal = 0`, owner); err != nil {
		t.Fatalf("insert reviews: %v", err)
	}
	col, err := Export(ctx, tx, deck.ID, owner, time.Now(), store)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	other := seedUser(t, tx)
	for _, tt := range []struct {
		name string
		user pgtype.UUID
		want int
	}{{"another account", other, len(col.Reviews)}, {"again", other, 0}, {"the same account", owner, 0}} {
		res, err := Import(ctx, tx, tt.user, writeAndRead(t, col), time.Now(), store)
		if err != nil {
			t.Fatalf("Import into %s: %v", tt.name, err)
		}
		if res.ReviewsInserted != tt.want {
			t.Errorf("import into %s logged %d reviews, want %d", tt.name, res.ReviewsInserted, tt.want)
		}
	}
}

func TestUnloggedReviews(t *testing.T) {
	at := func(ms int64) pgtype.Timestamptz { return pgtype.Timestamptz{Time: time.UnixMilli(ms), Valid: true} }
	logged := func(rating int16, ms, ankiID int64) db.ListReviewsForImportRow {
		return db.ListReviewsForImportRow{Rating: rating, ReviewedAt: at(ms), AnkiID: pgtype.Int8{Int64: ankiID, Valid: ankiID != 0}}
	}
	const t0 = 1_700_000_000_000
	tests := []struct {
		name   string
		ids    []int64 // this card's reviews in the package, all rated 3
		others []int64 // other cards' reviews in the package
		logged []db.ListReviewsForImportRow
		want   []int64
	}{
		{name: "nothing logged", ids: []int64{t0, t0 + 1}, want: []int64{t0, t0 + 1}},
		{name: "same id", ids: []int64{t0}, logged: []db.ListReviewsForImportRow{logged(1, t0, t0)}},
		{name: "no id", ids: []int64{t0}, logged: []db.ListReviewsForImportRow{logged(3, t0, 0)}},
		{name: "another rating", ids: []int64{t0}, logged: []db.ListReviewsForImportRow{logged(1, t0, 0)}, want: []int64{t0}},
		{name: "moved past other ids", ids: []int64{t0 + 2}, others: []int64{t0, t0 + 1}, logged: []db.ListReviewsForImportRow{logged(3, t0, 0)}},
		{name: "moved past ids another app has dropped", ids: []int64{t0 + 2}, logged: []db.ListReviewsForImportRow{logged(3, t0, 0)}},
		{name: "too late to have been moved", ids: []int64{t0 + 200}, logged: []db.ListReviewsForImportRow{logged(3, t0, 0)}, want: []int64{t0 + 200}},
		{name: "one logged, two arriving", ids: []int64{t0, t0 + 1}, logged: []db.ListReviewsForImportRow{logged(3, t0, 0)}, want: []int64{t0 + 1}},
		{name: "logged later", ids: []int64{t0}, logged: []db.ListReviewsForImportRow{logged(3, t0+1, 0)}, want: []int64{t0}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var all, card []IrReview
			for _, id := range tt.others {
				all = append(all, IrReview{AnkiID: id, CardAnkiID: 2, Rating: 3})
			}
			for _, id := range tt.ids {
				card = append(card, IrReview{AnkiID: id, CardAnkiID: 1, Rating: 3})
			}
			var got []int64
			for _, r := range unloggedReviews(card, tt.logged, reviewIDRuns(append(all, card...))) {
				got = append(got, r.AnkiID)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("unlogged = %v, want %v", got, tt.want)
			}
		})
	}
}

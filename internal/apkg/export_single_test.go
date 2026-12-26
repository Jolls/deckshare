package apkg

import (
	"context"
	"slices"
	"testing"
	"time"
)

// A card that was not new in Anki has no stored queue position; once new again it takes its place in the
// deck, counting from 1.
func TestExport_NoPositionFallsBackToDeckOrder(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	store := testMediaStore(t)
	owner := importSpec(t, tx, defaultSynthSpec(t), store)
	if _, err := tx.Exec(ctx, `UPDATE cards SET import_due_position = NULL FROM notes n
		WHERE n.id = cards.note_id AND n.owner_id = $1`, owner); err != nil {
		t.Fatal(err)
	}
	for deck, want := range map[string][]int32{"Default": {2, 3}, "Default::Sub": {1, 2}} { // Default's first card is in review
		col, err := Export(ctx, tx, deckNamed(t, tx, owner, deck).ID, owner, time.Now(), store)
		if err != nil {
			t.Fatalf("Export(%q): %v", deck, err)
		}
		var got []int32
		for _, c := range col.Cards {
			if c.Due.Kind == DuePosition {
				got = append(got, c.Due.Position)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: positions = %v, want %v", deck, got, want)
		}
	}
}

func TestExport_CrtIsEarliestReviewDay(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	store := testMediaStore(t)
	spec := defaultSynthSpec(t)
	spec.Revlog = nil // its 1970 ids would be replayed into a 1970 due date
	owner := importSpec(t, tx, spec, store)
	if _, err := tx.Exec(ctx, `INSERT INTO user_card_state (user_id, card_id, state, due, stability, difficulty, reps, lapses)
		SELECT n.owner_id, c.id, 2, '2023-05-06T17:00:00Z', 1, 1, 1, 0 FROM cards c JOIN notes n ON n.id = c.note_id
		WHERE n.owner_id = $1 AND n.guid = 'guid-note-3'`, owner); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2025, 2, 3, 4, 5, 6, 0, time.UTC)
	for deck, want := range map[string]time.Time{
		"Default":      time.Date(2023, 5, 6, 0, 0, 0, 0, time.UTC),
		"Default::Sub": time.Date(2025, 2, 3, 0, 0, 0, 0, time.UTC), // nothing in review
	} {
		col, err := Export(ctx, tx, deckNamed(t, tx, owner, deck).ID, owner, now, store)
		if err != nil {
			t.Fatalf("Export(%q): %v", deck, err)
		}
		if !col.Crt.Equal(want) {
			t.Errorf("%s: crt = %v, want %v", deck, col.Crt, want)
		}
	}
}

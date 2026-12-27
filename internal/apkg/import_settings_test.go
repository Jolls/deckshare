package apkg

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/db"
)

// Suspension (#223) and flags (#356) on an imported card that has review history. Card 201 is the one with
// reviews in defaultSynthSpec.

func importCard201(t *testing.T, tx pgx.Tx, ownerID pgtype.UUID, queue, flags int32, now time.Time) (db.UserCardState, ImportResult) {
	t.Helper()
	ctx := context.Background()
	spec := defaultSynthSpec(t)
	for i := range spec.Cards {
		if spec.Cards[i].AnkiID == 201 {
			spec.Cards[i].Queue, spec.Cards[i].Flags = queue, flags
		}
	}
	col := readBytes(t, buildSchema11Package(t, spec))
	result, err := Import(ctx, tx, ownerID, col, now, testMediaStore(t))
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	return cardState(t, tx, ownerID, 201), result
}

func cardState(t *testing.T, tx pgx.Tx, ownerID pgtype.UUID, ankiID int64) db.UserCardState {
	t.Helper()
	var s db.UserCardState
	rows, err := tx.Query(context.Background(),
		`SELECT ucs.* FROM user_card_state ucs JOIN cards c ON c.id = ucs.card_id
		 WHERE ucs.user_id = $1 AND c.anki_id = $2`, ownerID, ankiID)
	if err == nil {
		s, err = pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[db.UserCardState])
	}
	if err != nil {
		t.Fatalf("card %d state: %v", ankiID, err)
	}
	return s
}

func TestImport_SuspendedAndFlaggedCardWithReviews(t *testing.T) {
	tx := beginTx(t)
	now := time.Now()
	plain, plainResult := importCard201(t, tx, seedUser(t, tx), ankiQueueReview, 0, now)
	got, result := importCard201(t, tx, seedUser(t, tx), ankiQueueSuspended, 3, now)

	if got.Flag != 3 {
		t.Errorf("flag = %d, want 3", got.Flag)
	}
	if plainResult.SuspendedCards != 0 || result.SuspendedCards != 1 {
		t.Errorf("SuspendedCards = %d and %d, want 0 and 1", plainResult.SuspendedCards, result.SuspendedCards)
	}
	// Everything else is the same as if it had never been suspended: active, scheduled by the replay.
	got.UserID, got.CardID, got.Flag = plain.UserID, plain.CardID, plain.Flag
	if got != plain {
		t.Errorf("state = %+v, want %+v", got, plain)
	}
}

func TestImport_ReimportKeepsOwnProgress(t *testing.T) {
	tx := beginTx(t)
	ownerID := seedUser(t, tx)
	before, _ := importCard201(t, tx, ownerID, ankiQueueReview, 0, time.Now())
	got, result := importCard201(t, tx, ownerID, ankiQueueSuspended, 3, time.Now())
	if got != before {
		t.Errorf("re-import changed the state to %+v, want %+v", got, before)
	}
	if result.SuspendedCards != 0 {
		t.Errorf("SuspendedCards = %d, want 0: the card isn't new to this user", result.SuspendedCards)
	}

	if _, err := tx.Exec(context.Background(), `UPDATE user_card_state SET flag = 2 WHERE user_id = $1 AND card_id = $2`, ownerID, before.CardID); err != nil {
		t.Fatalf("update state: %v", err)
	}
	if got, _ := importCard201(t, tx, ownerID, ankiQueueReview, 0, time.Now()); got.Flag != 2 {
		t.Errorf("re-import left flag = %d, want the user's own 2", got.Flag)
	}
}

package apkg

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/db"
)

// Suspension and flags on an imported card that has review history (#356). Card 201 is the one with
// reviews in defaultSynthSpec.

func importCard201(t *testing.T, tx pgx.Tx, ownerID pgtype.UUID, queue, flags int32, now time.Time) db.UserCardState {
	t.Helper()
	ctx := context.Background()
	spec := defaultSynthSpec(t)
	for i := range spec.Cards {
		if spec.Cards[i].AnkiID == 201 {
			spec.Cards[i].Queue, spec.Cards[i].Flags = queue, flags
		}
	}
	col := readBytes(t, buildSchema11Package(t, spec))
	if _, err := Import(ctx, tx, ownerID, col, now, testMediaStore(t)); err != nil {
		t.Fatalf("Import: %v", err)
	}
	return card201State(t, tx, ownerID)
}

func card201State(t *testing.T, tx pgx.Tx, ownerID pgtype.UUID) db.UserCardState {
	t.Helper()
	var s db.UserCardState
	rows, err := tx.Query(context.Background(),
		`SELECT ucs.* FROM user_card_state ucs JOIN cards c ON c.id = ucs.card_id
		 WHERE ucs.user_id = $1 AND c.anki_id = 201`, ownerID)
	if err == nil {
		s, err = pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[db.UserCardState])
	}
	if err != nil {
		t.Fatalf("card 201 state: %v", err)
	}
	return s
}

func TestImport_SuspendedAndFlaggedCardWithReviews(t *testing.T) {
	tx := beginTx(t)
	now := time.Now()
	plain := importCard201(t, tx, seedUser(t, tx), ankiQueueReview, 0, now)
	got := importCard201(t, tx, seedUser(t, tx), ankiQueueSuspended, 3, now)

	if !got.Suspended || got.Flag != 3 {
		t.Errorf("suspended = %v, flag = %d, want true and 3", got.Suspended, got.Flag)
	}
	// The scheduling still comes from the replay alone.
	got.UserID, got.CardID, got.Suspended, got.Flag = plain.UserID, plain.CardID, plain.Suspended, plain.Flag
	if got != plain {
		t.Errorf("scheduling = %+v, want %+v", got, plain)
	}
}

func TestImport_ReimportDoesNotSuspend(t *testing.T) {
	tx := beginTx(t)
	ownerID := seedUser(t, tx)
	importCard201(t, tx, ownerID, ankiQueueReview, 0, time.Now())
	if got := importCard201(t, tx, ownerID, ankiQueueSuspended, 3, time.Now()); got.Suspended || got.Flag != 0 {
		t.Errorf("re-import set suspended = %v, flag = %d on a card with progress", got.Suspended, got.Flag)
	}
}

func TestImport_ReimportKeepsOwnSuspensionAndFlag(t *testing.T) {
	tx := beginTx(t)
	ownerID := seedUser(t, tx)
	s := importCard201(t, tx, ownerID, ankiQueueReview, 0, time.Now())
	if _, err := tx.Exec(context.Background(),
		`UPDATE user_card_state SET suspended = true, flag = 2 WHERE user_id = $1 AND card_id = $2`, ownerID, s.CardID); err != nil {
		t.Fatalf("update state: %v", err)
	}
	if got := importCard201(t, tx, ownerID, ankiQueueReview, 0, time.Now()); !got.Suspended || got.Flag != 2 {
		t.Errorf("re-import left suspended = %v, flag = %d, want true and 2", got.Suspended, got.Flag)
	}
}

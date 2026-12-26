package db

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// mustCardWithPosition is mustCard plus an explicit import_due_position (nil for a manually
// created card, which leaves it NULL).
func mustCardWithPosition(t *testing.T, tx pgx.Tx, noteID, templateID, deckID pgtype.UUID, ordinal int, importDuePosition *int32) pgtype.UUID {
	t.Helper()
	var id pgtype.UUID
	err := tx.QueryRow(context.Background(),
		`INSERT INTO cards (note_id, template_id, ordinal, deck_id, import_due_position) VALUES ($1, $2, $3, $4, $5) RETURNING id`,
		noteID, templateID, ordinal, deckID, importDuePosition,
	).Scan(&id)
	if err != nil {
		t.Fatalf("insert card: %v", err)
	}
	return id
}

// notesInTeachingOrder is a small helper collecting every note ListNotesInDeck returns for deckID,
// paging through with the given page size so callers can exercise both "whole list in one page"
// and "several small pages" without duplicating the walk.
func notesInTeachingOrder(t *testing.T, q *Queries, userID, deckID pgtype.UUID, pageSize int32) []pgtype.UUID {
	t.Helper()
	ctx := context.Background()
	atStart := true
	var cursorSortKey int64
	var cursorID pgtype.UUID
	var ids []pgtype.UUID
	seen := map[pgtype.UUID]bool{}
	for {
		rows, err := q.ListNotesInDeck(ctx, ListNotesInDeckParams{
			UserID: userID, DeckID: deckID,
			AtStart: atStart, CursorSortKey: cursorSortKey, CursorID: cursorID,
			LimitCount: pageSize,
		})
		if err != nil {
			t.Fatalf("ListNotesInDeck: %v", err)
		}
		for _, r := range rows {
			if seen[r.ID] {
				t.Fatalf("ListNotesInDeck: duplicate note %v across pages", r.ID)
			}
			seen[r.ID] = true
			ids = append(ids, r.ID)
		}
		if int32(len(rows)) < pageSize {
			return ids
		}
		last := rows[len(rows)-1]
		atStart, cursorSortKey, cursorID = false, last.SortKey, last.ID
	}
}

// #90: the notes list sorts by teaching order -- (import_due_position, id) -- not modified_at, and
// a NULL position (a manually created card, or a note with no cards yet) sorts last. Notes are
// created in an order that disagrees with both the desired sort and with modified_at, so a test
// that accidentally sorted by creation order or by modified_at would fail.
func TestListNotesInDeck_TeachingOrder(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()

	user := mustUser(t, tx)
	deck := mustDeck(t, tx, user)
	mustDeckAccess(t, tx, deck, user, fullAccess())
	noteType := mustNoteType(t, tx, user)
	template := mustTemplate(t, tx, noteType, 0)

	pos := func(v int32) *int32 { return &v }

	noteNoCards := mustNote(t, tx, user, noteType, deck) // no cards at all: sort_key's MIN is NULL -> sentinel
	noteSecond := mustNote(t, tx, user, noteType, deck)
	mustCardWithPosition(t, tx, noteSecond, template, deck, 0, pos(20))
	noteManual := mustNote(t, tx, user, noteType, deck) // import_due_position NULL -> same sentinel as noteNoCards
	mustCardWithPosition(t, tx, noteManual, template, deck, 0, nil)
	noteFirst := mustNote(t, tx, user, noteType, deck)
	mustCardWithPosition(t, tx, noteFirst, template, deck, 0, pos(10))

	// Bump modified_at on the note that should sort FIRST to be the most recently edited --
	// if the query still consulted modified_at at all, this would move it last.
	if _, err := tx.Exec(ctx, `UPDATE notes SET modified_at = now() + interval '1 hour' WHERE id = $1`, noteFirst); err != nil {
		t.Fatalf("bump modified_at: %v", err)
	}

	q := New(tx)
	got := notesInTeachingOrder(t, q, user, deck, 200)
	want := []pgtype.UUID{noteFirst, noteSecond, noteNoCards, noteManual}
	if len(got) != len(want) {
		t.Fatalf("got %d notes, want %d: %v", len(got), len(want), got)
	}
	// noteNoCards and noteManual tie at the NULL sentinel; both possible orders between them
	// are fine (id tiebreak), but they must both sort after noteFirst/noteSecond.
	for i, id := range got[:2] {
		if id != want[i] {
			t.Errorf("got[%d] = %v, want %v", i, id, want[i])
		}
	}
}

// #90/#238: paging must survive an edit -- the cursor is a stable (import_due_position, id) key,
// not an offset that reshuffles when modified_at changes underneath it. Walking the list one row
// at a time must visit every note exactly once, in the same order a single unpaged fetch would.
func TestListNotesInDeck_KeysetCursorSurvivesEdit(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()

	user := mustUser(t, tx)
	deck := mustDeck(t, tx, user)
	mustDeckAccess(t, tx, deck, user, fullAccess())
	noteType := mustNoteType(t, tx, user)
	template := mustTemplate(t, tx, noteType, 0)

	pos := func(v int32) *int32 { return &v }
	var notes []pgtype.UUID
	for i, p := range []int32{40, 10, 30, 20, 50} {
		n := mustNote(t, tx, user, noteType, deck)
		mustCardWithPosition(t, tx, n, template, deck, i, pos(p))
		notes = append(notes, n)
	}
	// notes[] is in creation order (40,10,30,20,50); teaching order is 10,20,30,40,50.
	want := []pgtype.UUID{notes[1], notes[3], notes[2], notes[0], notes[4]}

	q := New(tx)
	singlePage := notesInTeachingOrder(t, q, user, deck, 200)
	if len(singlePage) != len(want) {
		t.Fatalf("single page: got %d notes, want %d", len(singlePage), len(want))
	}
	for i, id := range singlePage {
		if id != want[i] {
			t.Fatalf("single page[%d] = %v, want %v", i, id, want[i])
		}
	}

	// A bulk edit between pages mutates modified_at on the already-fetched note -- an
	// offset-based page would have reshuffled around this; the keyset cursor must not.
	if _, err := tx.Exec(ctx, `UPDATE notes SET modified_at = now() + interval '1 hour' WHERE id = $1`, notes[1]); err != nil {
		t.Fatalf("bump modified_at: %v", err)
	}
	pagedTwoAtATime := notesInTeachingOrder(t, q, user, deck, 2)
	if len(pagedTwoAtATime) != len(want) {
		t.Fatalf("paged: got %d notes, want %d", len(pagedTwoAtATime), len(want))
	}
	for i, id := range pagedTwoAtATime {
		if id != want[i] {
			t.Fatalf("paged[%d] = %v, want %v", i, id, want[i])
		}
	}
}

// Migration 00015's composite FK regression: notes.(deck_id, owner_id) must reference
// decks(id, owner_id) -- a note whose owner_id doesn't match its deck's owner is rejected at
// the database level, not just by convention (docs/schema.md, Identifiers).
func TestNotesOwnerMatchesDeck_RejectsMismatch(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()

	deckOwner := mustUser(t, tx)
	otherUser := mustUser(t, tx)
	deck := mustDeck(t, tx, deckOwner)
	noteType := mustNoteType(t, tx, deckOwner)

	_, err := tx.Exec(ctx,
		`INSERT INTO notes (guid, owner_id, note_type_id, deck_id, checksum) VALUES ('g', $1, $2, $3, 0)`,
		otherUser, noteType, deck,
	)
	if !isForeignKeyViolation(err) {
		t.Fatalf("insert with mismatched owner_id error = %v, want foreign_key_violation", err)
	}
}

// #138: UpdateNoteWithCards must be able to change a note's note_type_id, not just its
// fields/tags -- the one call site (internal/http/notes.go's POST /notes/{id}/edit) passes the
// target note type id for a note-type change and note.NoteTypeID unchanged otherwise.
func TestUpdateNoteWithCards_ChangesNoteType(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()

	user := mustUser(t, tx)
	deck := mustDeck(t, tx, user)
	mustDeckAccess(t, tx, deck, user, fullAccess())
	noteTypeA := mustNoteType(t, tx, user)
	noteTypeB := mustNoteType(t, tx, user)
	templateB := mustTemplate(t, tx, noteTypeB, 0)
	note := mustNote(t, tx, user, noteTypeA, deck)

	desired := []DesiredCard{{Ordinal: 0, TemplateID: templateB}}
	if err := UpdateNoteWithCards(ctx, tx, user, note, noteTypeB, []byte(`["a"]`), []string{}, 0, desired); err != nil {
		t.Fatalf("UpdateNoteWithCards: %v", err)
	}

	var gotNoteTypeID pgtype.UUID
	if err := tx.QueryRow(ctx, `SELECT note_type_id FROM notes WHERE id = $1`, note).Scan(&gotNoteTypeID); err != nil {
		t.Fatalf("select note: %v", err)
	}
	if gotNoteTypeID != noteTypeB {
		t.Errorf("notes.note_type_id = %v, want %v", gotNoteTypeID, noteTypeB)
	}
}

func TestMoveNote_UpdatesOwnerAndCards(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()

	owner1 := mustUser(t, tx)
	owner2 := mustUser(t, tx)
	d1 := mustDeck(t, tx, owner1)
	d2 := mustDeck(t, tx, owner2)
	mustDeckAccess(t, tx, d1, owner1, fullAccess())
	mustDeckAccess(t, tx, d2, owner1, fullAccess())
	noteType := mustNoteType(t, tx, owner1)
	template := mustTemplate(t, tx, noteType, 0)
	note := mustNote(t, tx, owner1, noteType, d1)
	card := mustCard(t, tx, note, template, d1, 0)

	if err := MoveNote(ctx, tx, owner1, note, d2); err != nil {
		t.Fatalf("MoveNote: %v", err)
	}

	var deckID, ownerID pgtype.UUID
	if err := tx.QueryRow(ctx, `SELECT deck_id, owner_id FROM notes WHERE id = $1`, note).Scan(&deckID, &ownerID); err != nil {
		t.Fatalf("select note: %v", err)
	}
	if deckID != d2 {
		t.Errorf("note.deck_id = %v, want %v", deckID, d2)
	}
	if ownerID != owner2 {
		t.Errorf("note.owner_id = %v, want %v", ownerID, owner2)
	}
	var cardDeckID pgtype.UUID
	if err := tx.QueryRow(ctx, `SELECT deck_id FROM cards WHERE id = $1`, card).Scan(&cardDeckID); err != nil {
		t.Fatalf("select card: %v", err)
	}
	if cardDeckID != d2 {
		t.Errorf("card.deck_id = %v, want %v", cardDeckID, d2)
	}
}

// Media resolves per deck, so a moved note needs refs in its new deck -- but only for the files it
// uses, since a ref makes the blob visible to everyone on that deck.
func TestMoveNote_CopiesOnlyReferencedMedia(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()

	owner := mustUser(t, tx)
	d1 := mustDeck(t, tx, owner)
	d2 := mustDeck(t, tx, owner)
	mustDeckAccess(t, tx, d1, owner, fullAccess())
	mustDeckAccess(t, tx, d2, owner, fullAccess())
	noteType := mustNoteType(t, tx, owner)
	for i, name := range []string{"Front", "Back", "Image"} {
		mustField(t, tx, noteType, i, name)
	}
	template := mustTemplate(t, tx, noteType, 0)
	note := mustNote(t, tx, owner, noteType, d1)
	if _, err := tx.Exec(ctx, `UPDATE notes SET fields = $1 WHERE id = $2`,
		[]byte(`["<img src=\"flag.svg\" />", "<img src=\"my map.png\"><img src=\"taken.png\"><img src=\"caf%E9.jpg\"><img src=\"%00.jpg\">[sound:a.mp3]", "photo.jpg"]`), note); err != nil {
		t.Fatalf("set fields: %v", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE templates SET qfmt = '{{Front}}<img src="_logo.png"><img src="{{Image}}">' WHERE id = $1`, template); err != nil {
		t.Fatalf("set qfmt: %v", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE templates SET browser_qfmt = '<img src="bq.png">', browser_afmt = '<img src="ba.png">' WHERE id = $1`, template); err != nil {
		t.Fatalf("set browser templates: %v", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE note_types SET css = '.card { background: url("bg.png") }' WHERE id = $1`, noteType); err != nil {
		t.Fatalf("set css: %v", err)
	}

	shas := map[string]string{}
	for _, name := range []string{"flag.svg", "my map.png", "_logo.png", "photo.jpg", "a.mp3", "taken.png", "unrelated.png", "bq.png", "ba.png", "bg.png"} {
		shas[name] = fmt.Sprintf("%064d", nextSeq())
		mustMediaBlob(t, tx, shas[name])
		mustMediaRef(t, tx, d1, name, shas[name])
	}
	// d2 already has its own taken.png: first-seen wins, so the move must not replace it.
	existing := fmt.Sprintf("%064d", nextSeq())
	mustMediaBlob(t, tx, existing)
	mustMediaRef(t, tx, d2, "taken.png", existing)

	if err := MoveNote(ctx, tx, owner, note, d2); err != nil {
		t.Fatalf("MoveNote: %v", err)
	}

	refs, err := New(tx).ListMediaRefsForDeck(ctx, d2)
	if err != nil {
		t.Fatalf("ListMediaRefsForDeck: %v", err)
	}
	got := map[string]string{}
	for _, r := range refs {
		got[r.Filename] = r.Sha256
	}
	want := map[string]string{
		"flag.svg": shas["flag.svg"], "my map.png": shas["my map.png"], "_logo.png": shas["_logo.png"],
		"photo.jpg": shas["photo.jpg"], "a.mp3": shas["a.mp3"], "taken.png": existing,
		"bq.png": shas["bq.png"], "ba.png": shas["ba.png"], "bg.png": shas["bg.png"],
	}
	if !maps.Equal(got, want) {
		t.Errorf("target deck media_refs = %v, want %v", got, want)
	}
}

func TestMoveNote_DeniedWithoutTargetAccess(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()

	owner1 := mustUser(t, tx)
	owner2 := mustUser(t, tx)
	d1 := mustDeck(t, tx, owner1)
	d2 := mustDeck(t, tx, owner2)
	mustDeckAccess(t, tx, d1, owner1, fullAccess())
	noteType := mustNoteType(t, tx, owner1)
	note := mustNote(t, tx, owner1, noteType, d1)

	err := MoveNote(ctx, tx, owner1, note, d2)
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("MoveNote error = %v, want pgx.ErrNoRows", err)
	}
}

// roundTripTx counts the calls that reach the database through it.
type roundTripTx struct {
	pgx.Tx
	calls int
}

func (c *roundTripTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	c.calls++
	return c.Tx.Exec(ctx, sql, args...)
}

func (c *roundTripTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	c.calls++
	return c.Tx.Query(ctx, sql, args...)
}

func (c *roundTripTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	c.calls++
	return c.Tx.QueryRow(ctx, sql, args...)
}

func (c *roundTripTx) SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults {
	c.calls++
	return c.Tx.SendBatch(ctx, b)
}

// newNotes builds n one-card notes for CreateNotesWithCards.
func newNotes(n int, user, noteType, deck, template pgtype.UUID) []NewNote {
	notes := make([]NewNote, n)
	for i := range notes {
		notes[i] = NewNote{
			Params: CreateNoteParams{
				Guid: fmt.Sprintf("batch-%d", nextSeq()), Fields: []byte(`["Q","A"]`), Tags: []string{}, Checksum: 1,
				UserID: user, NoteTypeID: noteType, DeckID: deck,
			},
			Desired: []DesiredCard{{Ordinal: 0, TemplateID: template}},
		}
	}
	return notes
}

// #221: a 500-note paste must not cost 500 times what one note does.
func TestCreateNotesWithCards_FixedRoundTrips(t *testing.T) {
	tx := beginTx(t)
	user := mustUser(t, tx)
	deck := mustDeck(t, tx, user)
	mustDeckAccess(t, tx, deck, user, fullAccess())
	noteType := mustNoteType(t, tx, user)
	template := mustTemplate(t, tx, noteType, 0)

	calls := func(n int) int {
		c := &roundTripTx{Tx: tx}
		if err := CreateNotesWithCards(context.Background(), c, newNotes(n, user, noteType, deck, template)); err != nil {
			t.Fatalf("CreateNotesWithCards(%d notes): %v", n, err)
		}
		return c.calls
	}
	few, many := calls(2), calls(20)
	if few != many {
		t.Errorf("2 notes took %d calls and 20 took %d, want the same", few, many)
	}
	if got := countRows(t, tx, `SELECT count(*) FROM notes WHERE deck_id = $1`, deck); got != 22 {
		t.Errorf("deck has %d notes, want 22", got)
	}
}

func TestCreateNotesWithCards_NoCardsWritesNothing(t *testing.T) {
	tx := beginTx(t)
	user := mustUser(t, tx)
	deck := mustDeck(t, tx, user)
	mustDeckAccess(t, tx, deck, user, fullAccess())
	noteType := mustNoteType(t, tx, user)
	notes := newNotes(3, user, noteType, deck, mustTemplate(t, tx, noteType, 0))
	notes[2].Desired = nil

	if err := CreateNotesWithCards(context.Background(), tx, notes); !errors.Is(err, ErrNoCards) {
		t.Errorf("err = %v, want ErrNoCards", err)
	}
	if got := countRows(t, tx, `SELECT count(*) FROM notes WHERE deck_id = $1`, deck); got != 0 {
		t.Errorf("deck has %d notes, want 0", got)
	}
}

// An imported note type can hold two templates with one ordinal. Such a note gets one card, on the
// last of them, as SyncNoteCards gives it.
func TestCreateNotesWithCards_DuplicateOrdinalMakesOneCard(t *testing.T) {
	tx := beginTx(t)
	user := mustUser(t, tx)
	deck := mustDeck(t, tx, user)
	mustDeckAccess(t, tx, deck, user, fullAccess())
	noteType := mustNoteType(t, tx, user)
	first, last := mustTemplate(t, tx, noteType, 0), mustTemplate(t, tx, noteType, 0)
	notes := newNotes(1, user, noteType, deck, first)
	notes[0].Desired = append(notes[0].Desired, DesiredCard{Ordinal: 0, TemplateID: last})

	if err := CreateNotesWithCards(context.Background(), tx, notes); err != nil {
		t.Fatalf("CreateNotesWithCards: %v", err)
	}
	var got []pgtype.UUID
	if err := tx.QueryRow(context.Background(), `SELECT array_agg(template_id) FROM cards WHERE deck_id = $1`, deck).Scan(&got); err != nil {
		t.Fatalf("read cards: %v", err)
	}
	if len(got) != 1 || got[0] != last {
		t.Errorf("card templates = %v, want only %v", got, last)
	}
}

func TestCreateNotesWithCards_RequiresCanEditContent(t *testing.T) {
	tx := beginTx(t)
	owner, viewer := mustUser(t, tx), mustUser(t, tx)
	deck := mustDeck(t, tx, owner)
	access := fullAccess()
	access.canEditContent = false
	mustDeckAccess(t, tx, deck, viewer, access)
	noteType := mustNoteType(t, tx, viewer)

	err := CreateNotesWithCards(context.Background(), tx, newNotes(2, viewer, noteType, deck, mustTemplate(t, tx, noteType, 0)))
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("err = %v, want pgx.ErrNoRows", err)
	}
	if got := countRows(t, tx, `SELECT count(*) FROM notes WHERE deck_id = $1`, deck); got != 0 {
		t.Errorf("deck has %d notes, want 0", got)
	}
}

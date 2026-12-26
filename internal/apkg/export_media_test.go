package apkg

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/db"
	"github.com/Jolls/deckshare/internal/media"
)

// importSpec imports spec, plus files, as a new user.
func importSpec(t *testing.T, tx pgx.Tx, spec synthSpec, store *media.Store, files ...IrMedia) pgtype.UUID {
	t.Helper()
	owner := seedUser(t, tx)
	col := readBytes(t, buildSchema11Package(t, spec))
	col.Media = files
	if _, err := Import(context.Background(), tx, owner, col, time.Now(), store); err != nil {
		t.Fatalf("Import: %v", err)
	}
	return owner
}

func deckNamed(t *testing.T, tx pgx.Tx, owner pgtype.UUID, name string) db.Deck {
	t.Helper()
	d, err := db.New(tx).GetDeckByOwnerAndName(context.Background(), db.GetDeckByOwnerAndNameParams{OwnerID: owner, Name: name})
	if err != nil {
		t.Fatalf("deck %q: %v", name, err)
	}
	return d
}

func writeAndRead(t *testing.T, col *IrCollection) *IrCollection {
	t.Helper()
	var buf bytes.Buffer
	if err := Write(col, &buf); err != nil {
		t.Fatalf("Write: %v", err)
	}
	return readBytes(t, buf.Bytes())
}

func mediaBytes(col *IrCollection) map[string]string {
	out := map[string]string{}
	for _, m := range col.Media {
		out[m.Filename] = string(m.Data)
	}
	return out
}

func TestExport_MediaRoundTrips(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	store := testMediaStore(t)

	spec := defaultSynthSpec(t)
	spec.Notes[0].Fields = []string{`<img src="caf&eacute;.jpg">`, "[sound:猫.mp3]", "pic.png"}
	spec.Notes[2].Fields = []string{`{{c1::<img src="my%20map.png">}}`} // its only card is in Default
	spec.NoteTypes[0].Templates[0].Qfmt = `{{Front}}<img src="{{Extra}}">`
	spec.NoteTypes[0].CSS = `.card { background: url("bg.png") }`
	names := []string{"café.jpg", "猫.mp3", "pic.png", "my map.png", "bg.png", "_script.js", "unused.png"}
	files := make([]IrMedia, len(names))
	for i, n := range names {
		files[i] = syntheticMedia(n, []byte("bytes of "+n))
	}
	owner := importSpec(t, tx, spec, store, files...)

	for _, tt := range []struct {
		deck string
		want []string
	}{
		{"Default", []string{"café.jpg", "猫.mp3", "pic.png", "my map.png", "bg.png", "_script.js"}},
		{"Default::Sub", []string{"café.jpg", "猫.mp3", "pic.png", "bg.png", "_script.js"}},
	} {
		col, err := Export(ctx, tx, deckNamed(t, tx, owner, tt.deck).ID, owner, time.Now(), store)
		if err != nil {
			t.Fatalf("Export(%q): %v", tt.deck, err)
		}
		want := map[string]string{}
		for _, n := range tt.want {
			want[n] = "bytes of " + n
		}
		got := writeAndRead(t, col)
		if !maps.Equal(mediaBytes(got), want) {
			t.Errorf("%s: package media = %v, want %v", tt.deck, mediaBytes(got), want)
		}

		// and into a second account
		other, store2 := seedUser(t, tx), testMediaStore(t)
		if _, err := Import(ctx, tx, other, got, time.Now(), store2); err != nil {
			t.Fatalf("re-import: %v", err)
		}
		refs, err := db.New(tx).ListMediaRefsForDeck(ctx, deckNamed(t, tx, other, tt.deck).ID)
		if err != nil {
			t.Fatal(err)
		}
		back := map[string]string{}
		for _, r := range refs {
			f, err := store2.Open(r.Sha256)
			if err != nil {
				t.Fatalf("open %q: %v", r.Filename, err)
			}
			b, err := io.ReadAll(f)
			closeQuietly(f)
			if err != nil {
				t.Fatal(err)
			}
			back[r.Filename] = string(b)
		}
		if !maps.Equal(back, want) {
			t.Errorf("%s: re-imported media = %v, want %v", tt.deck, back, want)
		}
	}
}

func TestExport_MissingMediaFileLeftOut(t *testing.T) {
	tx := beginTx(t)
	store := testMediaStore(t)
	spec := defaultSynthSpec(t)
	spec.Notes[0].Fields[0] = `<img src="here.png"><img src="gone.png">`
	gone := syntheticMedia("gone.png", []byte("gone"))
	owner := importSpec(t, tx, spec, store, syntheticMedia("here.png", []byte("here")), gone)
	if err := os.Remove(filepath.Join(store.Root, gone.SHA256[:2], gone.SHA256)); err != nil {
		t.Fatal(err)
	}

	col, err := Export(context.Background(), tx, deckNamed(t, tx, owner, "Default").ID, owner, time.Now(), store)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if len(col.Warnings) != 1 || !strings.Contains(col.Warnings[0], "gone.png") {
		t.Errorf("Warnings = %q, want one naming gone.png", col.Warnings)
	}
	if got := mediaBytes(writeAndRead(t, col)); !maps.Equal(got, map[string]string{"here.png": "here"}) {
		t.Errorf("package media = %v, want just here.png", got)
	}
}

func TestExport_NotesCreatedInOneTransaction(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	store := testMediaStore(t)
	owner := importSpec(t, tx, defaultSynthSpec(t), store)
	deck := deckNamed(t, tx, owner, "Default")
	template, err := findCardByAnkiID(ctx, tx, 201)
	if err != nil {
		t.Fatal(err)
	}
	src, err := db.New(tx).GetNoteByOwnerAndGuid(ctx, db.GetNoteByOwnerAndGuidParams{OwnerID: owner, Guid: "guid-note-1"})
	if err != nil {
		t.Fatal(err)
	}
	const n = 50
	notes := make([]db.NewNote, n)
	for i := range notes {
		notes[i] = db.NewNote{
			Params: db.CreateNoteParams{
				Guid: fmt.Sprintf("ai-%d", i), Fields: fmt.Appendf(nil, `["front %d","back",""]`, i), Tags: []string{},
				UserID: owner, NoteTypeID: src.NoteTypeID, DeckID: deck.ID,
			},
			Desired: []db.DesiredCard{{Ordinal: 0, TemplateID: template.TemplateID}},
		}
	}
	if err := db.CreateNotesWithCards(ctx, tx, notes); err != nil {
		t.Fatalf("CreateNotesWithCards: %v", err)
	}

	col, err := Export(ctx, tx, deck.ID, owner, time.Now(), store)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	other := seedUser(t, tx)
	res, err := Import(ctx, tx, other, writeAndRead(t, col), time.Now(), store)
	if err != nil {
		t.Fatalf("re-import: %v", err)
	}
	if want := n + 3; res.NotesInserted != want || res.CardsUpserted != want {
		t.Errorf("re-import: %d notes, %d cards, want %d of each", res.NotesInserted, res.CardsUpserted, want)
	}
	for i := range notes {
		got, err := db.New(tx).GetNoteByOwnerAndGuid(ctx, db.GetNoteByOwnerAndGuidParams{OwnerID: other, Guid: fmt.Sprintf("ai-%d", i)})
		if err != nil {
			t.Fatalf("note %d: %v", i, err)
		}
		if !bytes.Contains(got.Fields, fmt.Appendf(nil, `"front %d"`, i)) {
			t.Errorf("note %d: fields = %s", i, got.Fields)
		}
	}
}

// Rows from different collections can share an anki_id. Every row must still get its own id in the
// package, with everything that points at it following.
func TestExport_ClashingAnkiIDs(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	store := testMediaStore(t)
	owner := importSpec(t, tx, defaultSynthSpec(t), store)
	deck := deckNamed(t, tx, owner, "Default")
	for _, sql := range []string{
		`UPDATE note_types SET anki_id = 1001 WHERE owner_id = $1`,
		`UPDATE notes SET anki_id = 101 WHERE owner_id = $1`,
		`UPDATE cards SET anki_id = 201 FROM notes n WHERE n.id = cards.note_id AND n.owner_id = $1`,
		// a second card with the same history as card 201
		`INSERT INTO review_log (user_id, card_id, rating, reviewed_at, state_before, learning_steps_before,
		                         elapsed_days_before, scheduled_days_after, review_kind, anki_id)
		 SELECT rl.user_id, c.id, rl.rating, rl.reviewed_at, 2, 0, 0, 1, 1, rl.anki_id
		 FROM review_log rl, cards c JOIN notes n ON n.id = c.note_id
		 WHERE rl.user_id = $1 AND n.owner_id = $1 AND n.guid = 'guid-note-3'`,
	} {
		if _, err := tx.Exec(ctx, sql, owner); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}

	col, err := Export(ctx, tx, deck.ID, owner, time.Now(), store)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	again, err := Export(ctx, tx, deck.ID, owner, time.Now(), store)
	if err != nil {
		t.Fatalf("second Export: %v", err)
	}
	ids := func(c *IrCollection) (nts, notes, cards, reviews []int64) {
		for _, x := range c.NoteTypes {
			nts = append(nts, x.AnkiID)
		}
		for _, x := range c.Notes {
			notes = append(notes, x.AnkiID)
		}
		for _, x := range c.Cards {
			cards = append(cards, x.AnkiID)
		}
		for _, x := range c.Reviews {
			reviews = append(reviews, x.AnkiID)
		}
		return
	}
	a1, a2, a3, a4 := ids(col)
	b1, b2, b3, b4 := ids(again)
	for i, pair := range [][2][]int64{{a1, b1}, {a2, b2}, {a3, b3}, {a4, b4}} {
		if !slices.Equal(pair[0], pair[1]) {
			t.Errorf("table %d: ids changed between exports: %v then %v", i, pair[0], pair[1])
		}
		sorted := slices.Sorted(slices.Values(pair[0]))
		if len(slices.Compact(slices.Clone(sorted))) != len(sorted) {
			t.Errorf("table %d: ids not unique: %v", i, sorted)
		}
		if want := []int64{1001, 101, 201, 301}[i]; !slices.Contains(sorted, want) {
			t.Errorf("table %d: ids = %v, want one to keep %d", i, sorted, want)
		}
	}

	got := writeAndRead(t, col)
	other := seedUser(t, tx)
	res, err := Import(ctx, tx, other, got, time.Now(), store)
	if err != nil {
		t.Fatalf("re-import: %v", err)
	}
	if res.NotesInserted != 3 || res.CardsUpserted != 3 || res.ReviewsInserted != 4 || len(res.Warnings) != 0 {
		t.Errorf("re-import = %+v, want 3 notes, 3 cards, 4 reviews and no warnings", res)
	}
	cloze, err := db.New(tx).GetNoteByOwnerAndGuid(ctx, db.GetNoteByOwnerAndGuidParams{OwnerID: other, Guid: "guid-note-3"})
	if err != nil {
		t.Fatal(err)
	}
	var isCloze bool
	var reviews int
	if err := tx.QueryRow(ctx, `SELECT nt.is_cloze, (SELECT count(*) FROM review_log rl JOIN cards c ON c.id = rl.card_id WHERE c.note_id = n.id)
		FROM notes n JOIN note_types nt ON nt.id = n.note_type_id WHERE n.id = $1`, cloze.ID).Scan(&isCloze, &reviews); err != nil {
		t.Fatal(err)
	}
	if !isCloze || reviews != 2 {
		t.Errorf("guid-note-3: cloze %v, %d reviews, want its own note type and 2 reviews", isCloze, reviews)
	}
}

func TestExport_KeepsOriginalAnkiIDs(t *testing.T) {
	tx := beginTx(t)
	store := testMediaStore(t)
	owner := importSpec(t, tx, defaultSynthSpec(t), store)
	col, err := Export(context.Background(), tx, deckNamed(t, tx, owner, "Default").ID, owner, time.Now(), store)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	got := map[string][]int64{"deck": {col.Decks[0].AnkiID}}
	for _, x := range col.NoteTypes {
		got["note type"] = append(got["note type"], x.AnkiID)
	}
	for _, x := range col.Notes {
		got["note"] = append(got["note"], x.AnkiID)
	}
	for _, x := range col.Cards {
		got["card"] = append(got["card"], x.AnkiID)
	}
	for _, x := range col.Reviews {
		got["review"] = append(got["review"], x.AnkiID)
	}
	want := map[string][]int64{"deck": {1}, "note type": {1001, 1002}, "note": {101, 102, 103}, "card": {201, 204, 205}, "review": {301, 302}}
	for k := range want {
		slices.Sort(got[k])
		if !slices.Equal(got[k], want[k]) {
			t.Errorf("%s ids = %v, want %v", k, got[k], want[k])
		}
	}
}

func TestUniqueAnkiIDs(t *testing.T) {
	id := func(v int64) pgtype.Int8 { return pgtype.Int8{Int64: v, Valid: true} }
	type row struct {
		ankiID   pgtype.Int8
		fallback int64
	}
	rows := []row{{pgtype.Int8{}, 7}, {id(7), 100}, {id(7), 100}, {pgtype.Int8{}, 7}, {id(100), 0}, {id(8), 0}}
	got := uniqueAnkiIDs(rows, func(r row) (pgtype.Int8, int64) { return r.ankiID, r.fallback })
	// 7, 100 and 8 are real ids and stay put, whichever row comes first; the rest count up past them.
	if want := []int64{9, 7, 101, 10, 100, 8}; !slices.Equal(got, want) {
		t.Errorf("uniqueAnkiIDs = %v, want %v", got, want)
	}
}

// Anki names a rendered formula's image after its source, so the note never says which file it is.
func TestExport_LatexImages(t *testing.T) {
	tx := beginTx(t)
	store := testMediaStore(t)
	spec := defaultSynthSpec(t)
	spec.Notes[2].Fields = []string{`{{c1::[$]x^2[/$]}}`} // its only card is in Default
	owner := importSpec(t, tx, spec, store, syntheticMedia("latex-1f2e.png", []byte("formula")))
	for deck, want := range map[string]int{"Default": 1, "Default::Sub": 0} {
		col, err := Export(context.Background(), tx, deckNamed(t, tx, owner, deck).ID, owner, time.Now(), store)
		if err != nil {
			t.Fatalf("Export: %v", err)
		}
		if len(col.Media) != want {
			t.Errorf("%s: %d files, want %d", deck, len(col.Media), want)
		}
	}
}

// The media garbage collector can delete a file after the export has read the database.
func TestWrite_FileDeletedMeanwhile(t *testing.T) {
	col := readBytes(t, buildSchema11Package(t, defaultSynthSpec(t)))
	col.Media = []IrMedia{
		{Index: "0", Filename: "gone.png", Open: func() (io.ReadCloser, error) { return nil, fmt.Errorf("open: %w", fs.ErrNotExist) }},
		{Index: "1", Filename: "kept.png", Data: []byte("kept")},
	}
	if got := mediaBytes(writeAndRead(t, col)); !maps.Equal(got, map[string]string{"kept.png": "kept"}) {
		t.Errorf("media = %v, want only kept.png", got)
	}
}

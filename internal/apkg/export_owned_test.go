package apkg

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/db"
	"github.com/Jolls/deckshare/internal/media"
)

// clashSpec is a one-deck, one-note collection. Two of them, imported by one user with different bytes
// for the same filename, are what a media clash looks like: refs are first-seen-wins per deck.
func clashSpec(t *testing.T, deck, guid string, fields ...string) synthSpec {
	t.Helper()
	spec := defaultSynthSpec(t)
	spec.Decks = []synthDeck{{AnkiID: 1, Name: deck}}
	spec.NoteTypes = spec.NoteTypes[:1]
	spec.Notes = []synthNote{{AnkiID: 101, Guid: guid, NoteTypeAnkiID: 1001, Fields: append(fields, make([]string, 3-len(fields))...), Csum: 1, Mod: 1}}
	spec.Cards = []synthCard{{AnkiID: 201, NoteAnkiID: 101, Did: 1, Type: ankiTypeReview, Queue: ankiQueueReview, Due: 5, Ivl: 3}}
	spec.Revlog = []synthRevlog{{AnkiID: 301, CardAnkiID: 201, Ease: 3, Ivl: 3, Time: 1000, Type: 1}}
	return spec
}

func importInto(t *testing.T, tx pgx.Tx, owner pgtype.UUID, spec synthSpec, store *media.Store, files ...IrMedia) {
	t.Helper()
	col := readBytes(t, buildSchema11Package(t, spec))
	col.Media = files
	if _, err := Import(context.Background(), tx, owner, col, time.Now(), store); err != nil {
		t.Fatalf("Import: %v", err)
	}
}

type exportFunc func(context.Context, db.DBTX, pgtype.UUID, time.Time, *media.Store) (*IrCollection, error)

func exportAll(t *testing.T, export exportFunc, tx pgx.Tx, caller pgtype.UUID, store *media.Store) *IrCollection {
	t.Helper()
	col, err := export(context.Background(), tx, caller, time.Now(), store)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	return writeAndRead(t, col)
}

func exportOwned(t *testing.T, tx pgx.Tx, owner pgtype.UUID, store *media.Store) *IrCollection {
	t.Helper()
	return exportAll(t, ExportOwned, tx, owner, store)
}

// noteMedia is the bytes of every file a note refers to in the package, resolved the way a reader would.
func noteMedia(t *testing.T, col *IrCollection, guid string) []string {
	t.Helper()
	byName := mediaBytes(col)
	for _, n := range col.Notes {
		if n.Guid != guid {
			continue
		}
		i := slices.IndexFunc(col.NoteTypes, func(nt IrNoteType) bool { return nt.AnkiID == n.NoteTypeAnkiID })
		var out []string
		for name := range readTypeMedia(col.NoteTypes[i]).used(n) {
			if b, ok := byName[name]; ok {
				out = append(out, b)
			}
		}
		slices.Sort(out)
		return out
	}
	t.Fatalf("note %q not in package", guid)
	return nil
}

func TestExportOwned_RoundTrips(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	store := testMediaStore(t)
	spec := defaultSynthSpec(t)
	spec.Notes[0].Fields[0] = `<img src="猫.png">`
	spec.Notes[2].Fields[0] = `{{c1::[sound:a.mp3]}}`
	// Suspended and flagged, one card with reviews and one without (#356).
	for i := range spec.Cards {
		if id := spec.Cards[i].AnkiID; id == 201 || id == 204 {
			spec.Cards[i].Queue, spec.Cards[i].Flags = ankiQueueSuspended, 3
		}
	}
	owner := importSpec(t, tx, spec, store, syntheticMedia("猫.png", []byte("cat")), syntheticMedia("a.mp3", []byte("sound")))

	got := exportOwned(t, tx, owner, store)
	if want := map[string]string{"猫.png": "cat", "a.mp3": "sound"}; !maps.Equal(mediaBytes(got), want) {
		t.Errorf("media = %v, want %v", mediaBytes(got), want)
	}
	// deck, first field, ordinal and history of every card, by note guid
	contents := func(user pgtype.UUID) []string {
		rows, err := tx.Query(ctx, `
			SELECT concat_ws('|', n.guid, d.name, nt.name, n.fields, n.tags, n.checksum, c.ordinal, c.import_due_position,
			       CASE WHEN ucs.state > 0 THEN ucs.due END, -- a new card's is only the time of the import
			       ucs.stability, ucs.difficulty, ucs.state, ucs.reps, ucs.lapses,
			       ucs.suspended, ucs.flag,
			       (SELECT string_agg(rl.rating || '@' || rl.reviewed_at, ',' ORDER BY rl.reviewed_at)
			        FROM review_log rl WHERE rl.card_id = c.id AND rl.user_id = $1))
			FROM cards c JOIN notes n ON n.id = c.note_id JOIN decks d ON d.id = c.deck_id
			JOIN note_types nt ON nt.id = n.note_type_id
			LEFT JOIN user_card_state ucs ON ucs.card_id = c.id AND ucs.user_id = $1
			WHERE n.owner_id = $1 ORDER BY n.guid, c.ordinal`, user)
		if err != nil {
			t.Fatal(err)
		}
		out, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	other := seedUser(t, tx)
	if _, err := Import(ctx, tx, other, got, time.Now(), testMediaStore(t)); err != nil {
		t.Fatalf("re-import: %v", err)
	}
	want := contents(owner)
	if len(want) != len(spec.Cards) {
		t.Fatalf("%d cards, want %d", len(want), len(spec.Cards))
	}
	if have := contents(other); !slices.Equal(have, want) {
		t.Errorf("re-imported:\n%s\nwant:\n%s", strings.Join(have, "\n"), strings.Join(want, "\n"))
	}
}

func TestExportOwned_TwoDecksWithIDOne(t *testing.T) {
	tx := beginTx(t)
	store := testMediaStore(t)
	owner := seedUser(t, tx)
	importInto(t, tx, owner, clashSpec(t, "First", "g1", "one"), store)
	importInto(t, tx, owner, clashSpec(t, "Second", "g2", "two"), store)

	got := exportOwned(t, tx, owner, store)
	deckOf := map[string]string{}
	names := map[int64]string{}
	for _, d := range got.Decks {
		names[d.AnkiID] = d.Name
	}
	for _, n := range got.Notes {
		deckOf[n.Guid] = names[n.HomeDeckAnkiID]
	}
	if want := map[string]string{"g1": "First", "g2": "Second"}; !maps.Equal(deckOf, want) {
		t.Errorf("decks by note = %v, want %v", deckOf, want)
	}
	if len(got.Cards) != 2 || len(got.Reviews) != 2 {
		t.Errorf("%d cards, %d reviews, want 2 of each", len(got.Cards), len(got.Reviews))
	}
}

func TestExportOwned_ClashingMediaNames(t *testing.T) {
	tests := []struct {
		name, field, file string
		template, css     string // added to the shared note type
		noteTypes         int
	}{
		{name: "img", field: `<img src="x.png">`, file: "x.png", noteTypes: 1},
		{name: "percent-encoded", field: `<img src="my%20cat.png">`, file: "my cat.png", noteTypes: 1},
		{name: "entity", field: `<img src="caf&eacute;.png">`, file: "café.png", noteTypes: 1},
		{name: "non-ASCII sound", field: `[sound:猫.mp3]`, file: "猫.mp3", noteTypes: 1},
		{name: "field used as a name", field: `x.png`, file: "x.png", template: `<img src="{{Front}}">`, noteTypes: 1},
		{name: "template", field: `text`, file: "_logo.png", template: `<img src="_logo.png">`, noteTypes: 2},
		{name: "css", field: `text`, file: "bg.png", css: `.card { background: url('bg.png') }`, noteTypes: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tx := beginTx(t)
			store := testMediaStore(t)
			owner := seedUser(t, tx)
			for i, bytes := range []string{"first", "second"} {
				spec := clashSpec(t, fmt.Sprintf("Deck %d", i), fmt.Sprintf("g%d", i), tt.field)
				spec.NoteTypes[0].Templates[0].Qfmt += tt.template
				spec.NoteTypes[0].CSS += tt.css
				importInto(t, tx, owner, spec, store, syntheticMedia(tt.file, []byte(bytes)))
			}

			got := exportOwned(t, tx, owner, store)
			if len(got.Media) != 2 || mediaBytes(got)[tt.file] != "first" {
				t.Errorf("media = %v, want both files, the first keeping its name", mediaBytes(got))
			}
			for guid, want := range map[string]string{"g0": "first", "g1": "second"} {
				if have := noteMedia(t, got, guid); !slices.Equal(have, []string{want}) {
					t.Errorf("%s refers to %q, want %q", guid, have, want)
				}
			}
			names := map[string]bool{}
			for _, nt := range got.NoteTypes {
				names[nt.Name] = true
			}
			if len(got.NoteTypes) != tt.noteTypes || len(names) != tt.noteTypes {
				t.Errorf("note types = %v, want %d with different names", names, tt.noteTypes)
			}
		})
	}
}

func TestExportOwned_UnrenamableClash(t *testing.T) {
	tx := beginTx(t)
	store := testMediaStore(t)
	owner := seedUser(t, tx)
	for i, bytes := range []string{"first", "second"} {
		spec := clashSpec(t, fmt.Sprintf("Deck %d", i), fmt.Sprintf("g%d", i), "x.png")
		spec.NoteTypes[0].Templates[0].Qfmt = `<img src="big_{{Front}}">`
		importInto(t, tx, owner, spec, store, syntheticMedia("big_x.png", []byte(bytes)))
	}
	_, err := ExportOwned(context.Background(), tx, owner, time.Now(), store)
	var clash *MediaClashError
	if !errors.As(err, &clash) || clash.Name != "big_x.png" {
		t.Errorf("err = %v, want a MediaClashError for big_x.png", err)
	}
}

// Only the caller's own decks and progress, whatever else they can reach (CLAUDE.md §9).
func TestExportOwned_Access(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	store := testMediaStore(t)
	caller, other := seedUser(t, tx), seedUser(t, tx)
	importInto(t, tx, caller, clashSpec(t, "Mine", "mine", `<img src="m.png">`), store, syntheticMedia("m.png", []byte("mine")))
	importInto(t, tx, other, clashSpec(t, "Theirs", "theirs", `<img src="t.png">`), store, syntheticMedia("t.png", []byte("theirs")))
	mine, theirs := deckNamed(t, tx, caller, "Mine"), deckNamed(t, tx, other, "Theirs")
	for _, sql := range []string{
		// theirs is shared with the caller, with every permission
		fmt.Sprintf(`INSERT INTO deck_access (deck_id, user_id, can_view, can_study, can_edit_content, can_edit_settings, can_manage_access, can_delete)
			VALUES ('%s', '%s', true, true, true, true, true, true)`, theirs.ID, caller),
		// and other studies the caller's deck
		fmt.Sprintf(`INSERT INTO deck_access (deck_id, user_id, can_view, can_study) VALUES ('%s', '%s', true, true)`, mine.ID, other),
		fmt.Sprintf(`INSERT INTO user_card_state (user_id, card_id, state, due, stability, difficulty, reps, lapses)
			SELECT '%s', id, 2, now(), 42.5, 3, 9, 9 FROM cards WHERE deck_id = '%s'`, other, mine.ID),
		fmt.Sprintf(`INSERT INTO review_log (user_id, card_id, rating, reviewed_at, state_before, learning_steps_before, elapsed_days_before, scheduled_days_after, review_kind)
			SELECT '%s', id, 1, now(), 2, 0, 0, 0, 1 FROM cards WHERE deck_id = '%s'`, other, mine.ID),
	} {
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}

	col := exportOwned(t, tx, caller, store)
	if len(col.Decks) != 1 || col.Decks[0].Name != "Mine" || len(col.Notes) != 1 || col.Notes[0].Guid != "mine" {
		t.Fatalf("decks = %+v, notes = %+v, want only the caller's", col.Decks, col.Notes)
	}
	if !maps.Equal(mediaBytes(col), map[string]string{"m.png": "mine"}) {
		t.Errorf("media = %v", mediaBytes(col))
	}
	if len(col.Reviews) != 1 || col.Reviews[0].Rating != 3 || col.Cards[0].Reps == 9 {
		t.Errorf("reviews = %+v, card = %+v, want only the caller's progress", col.Reviews, col.Cards[0])
	}

	// owning a deck is not enough without a deck_access row
	if _, err := tx.Exec(ctx, `DELETE FROM deck_access WHERE deck_id = $1 AND user_id = $2`, mine.ID, caller); err != nil {
		t.Fatal(err)
	}
	if col := exportOwned(t, tx, caller, store); len(col.Decks) != 0 {
		t.Errorf("decks without access = %+v, want none", col.Decks)
	}
}

// A collaborator's note can have a card in the caller's deck. It comes along, and its guid and note type
// name, unique only per owner, must not be merged with the caller's.
func TestExportOwned_CollaboratorsNote(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	store := testMediaStore(t)
	caller, other := seedUser(t, tx), seedUser(t, tx)
	importInto(t, tx, caller, clashSpec(t, "Mine", "same-guid", "mine"), store)
	theirs := defaultSynthSpec(t)
	theirs.Notes[0].Guid = "same-guid"
	importInto(t, tx, other, theirs, store)
	// card 0 of their note is filed in the caller's deck; card 1 stays in theirs
	if _, err := tx.Exec(ctx, `UPDATE cards SET deck_id = $1 FROM notes n
		WHERE n.id = cards.note_id AND n.owner_id = $2 AND n.guid = 'same-guid' AND cards.ordinal = 0`,
		deckNamed(t, tx, caller, "Mine").ID, other); err != nil {
		t.Fatal(err)
	}

	got := exportOwned(t, tx, caller, store)
	res, err := Import(ctx, tx, seedUser(t, tx), got, time.Now(), store)
	if err != nil {
		t.Fatalf("re-import: %v", err)
	}
	if res.DecksCreated != 1 || res.NotesInserted != 2 || res.CardsUpserted != 2 || res.NoteTypesCreated != 2 || len(res.Warnings) != 0 {
		t.Errorf("re-import = %+v, want 1 deck, 2 notes, 2 cards and 2 note types", res)
	}
	guids := map[string]string{}
	for _, n := range got.Notes {
		guids[n.Fields[0]] = n.Guid
	}
	if guids["mine"] != "same-guid" {
		t.Errorf("guids = %v, want the caller's own note to keep its guid", guids)
	}
}

// One note, two decks, two different files: no single name in the note's text can mean both.
func TestExportOwned_NoteInTwoDecksThatDisagree(t *testing.T) {
	tx := beginTx(t)
	store := testMediaStore(t)
	owner := seedUser(t, tx)
	importInto(t, tx, owner, clashSpec(t, "Default::Sub", "g1", "text"), store, syntheticMedia("x.png", []byte("first")))
	spec := defaultSynthSpec(t)
	spec.Notes[0].Fields[0] = `<img src="x.png">` // guid-note-1 has a card in each deck
	importInto(t, tx, owner, spec, store, syntheticMedia("x.png", []byte("second")))

	_, err := ExportOwned(context.Background(), tx, owner, time.Now(), store)
	var clash *MediaClashError
	if !errors.As(err, &clash) || clash.Name != "x.png" {
		t.Errorf("err = %v, want a MediaClashError for x.png", err)
	}
}

// The second deck's file is gone from the media store. Its note must end up with no picture, not with the
// first deck's.
func TestExportOwned_MissingFileThatClashes(t *testing.T) {
	tx := beginTx(t)
	store := testMediaStore(t)
	owner := seedUser(t, tx)
	importInto(t, tx, owner, clashSpec(t, "First", "g1", `<img src="x.png">`), store, syntheticMedia("x.png", []byte("first")))
	importInto(t, tx, owner, clashSpec(t, "Second", "g2", `<img src="x.png">`), testMediaStore(t), syntheticMedia("x.png", []byte("second")))

	col, err := ExportOwned(context.Background(), tx, owner, time.Now(), store)
	if err != nil {
		t.Fatalf("ExportOwned: %v", err)
	}
	if len(col.Media) != 1 || len(col.Warnings) != 1 {
		t.Errorf("%d files and warnings %q, want 1 of each", len(col.Media), col.Warnings)
	}
	got := writeAndRead(t, col)
	for guid, want := range map[string][]string{"g1": {"first"}, "g2": nil} {
		if have := noteMedia(t, got, guid); !slices.Equal(have, want) {
			t.Errorf("%s refers to %q, want %q", guid, have, want)
		}
	}
}

// A new name for a note type must not be one the caller already uses, or importing the file back would
// merge the two.
func TestExportOwned_NewNoteTypeNameIsFree(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	store := testMediaStore(t)
	owner := seedUser(t, tx)
	var name string
	for i, bytes := range []string{"first", "second"} {
		spec := clashSpec(t, fmt.Sprintf("Deck %d", i), fmt.Sprintf("g%d", i), "text")
		spec.NoteTypes[0].CSS += `.card { background: url('bg.png') }`
		name = spec.NoteTypes[0].Name
		importInto(t, tx, owner, spec, store, syntheticMedia("bg.png", []byte(bytes)))
	}
	if _, err := tx.Exec(ctx, `INSERT INTO note_types (owner_id, name, css, is_cloze, sort_field_idx) VALUES ($1, $2, '', false, 0)`,
		owner, name+" (2)"); err != nil {
		t.Fatal(err)
	}

	got := exportOwned(t, tx, owner, store)
	names := make([]string, len(got.NoteTypes))
	for i, nt := range got.NoteTypes {
		names[i] = nt.Name
	}
	slices.Sort(names)
	if want := []string{name, name + " (3)"}; !slices.Equal(names, want) {
		t.Errorf("note types = %q, want %q", names, want)
	}
	if _, err := Import(ctx, tx, owner, got, time.Now(), store); err != nil {
		t.Errorf("re-import: %v", err)
	}
}

// A collaborator's note type is renamed if the caller has a different one of that name, even one no exported
// note uses: importing the file back would put the notes on it, or fail. An identical one keeps its name.
func TestExportOwned_CollaboratorsNoteTypeVersusUnusedOwn(t *testing.T) {
	for _, tt := range []struct{ name, change, want string }{
		{"different", `UPDATE fields SET name = 'Question' WHERE ordinal = 0 AND note_type_id = $1`, "Basic (2)"},
		{"identical", `SELECT $1::uuid`, "Basic"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tx := beginTx(t)
			ctx := context.Background()
			store := testMediaStore(t)
			caller, other := seedUser(t, tx), seedUser(t, tx)
			importInto(t, tx, caller, clashSpec(t, "Mine", "mine", "mine"), store)
			importInto(t, tx, other, clashSpec(t, "Theirs", "theirs", "theirs"), store)
			var own pgtype.UUID
			if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE owner_id = $1 AND name = 'Basic'`, caller).Scan(&own); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(ctx, tt.change, own); err != nil {
				t.Fatal(err)
			}
			mine := deckNamed(t, tx, caller, "Mine")
			for _, sql := range []string{`DELETE FROM notes WHERE owner_id = $1`, // leaves their Basic unused
				`UPDATE cards SET deck_id = (SELECT id FROM decks WHERE owner_id = $1 AND name = 'Mine')
				 WHERE note_id IN (SELECT id FROM notes WHERE owner_id = '` + other.String() + `')`} {
				if _, err := tx.Exec(ctx, sql, caller); err != nil {
					t.Fatal(err)
				}
			}
			got, err := Export(ctx, tx, mine.ID, caller, time.Now(), store)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.NoteTypes) != 1 || got.NoteTypes[0].Name != tt.want {
				t.Errorf("note types = %+v, want only %q", got.NoteTypes, tt.want)
			}
		})
	}
}

func exportViewable(t *testing.T, tx pgx.Tx, caller pgtype.UUID, store *media.Store) *IrCollection {
	t.Helper()
	return exportAll(t, ExportViewable, tx, caller, store)
}

func grantStudy(t *testing.T, tx pgx.Tx, deck, user pgtype.UUID, canView bool) {
	t.Helper()
	if _, err := tx.Exec(context.Background(), `INSERT INTO deck_access (deck_id, user_id, can_view, can_study) VALUES ($1, $2, $3, true)`,
		deck, user, canView); err != nil {
		t.Fatal(err)
	}
}

// addProgress gives user one review, and a state with that many reps, on every card of deck.
func addProgress(t *testing.T, tx pgx.Tx, deck, user pgtype.UUID, rating, reps int) {
	t.Helper()
	ctx := context.Background()
	if _, err := tx.Exec(ctx, `INSERT INTO user_card_state (user_id, card_id, state, due, stability, difficulty, reps, lapses)
		SELECT $1, id, 2, now(), 42.5, 3, $3, 0 FROM cards WHERE deck_id = $2`, user, deck, reps); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO review_log (user_id, card_id, rating, reviewed_at, state_before, learning_steps_before, elapsed_days_before, scheduled_days_after, review_kind)
		SELECT $1, id, $3, now(), 2, 0, 0, 0, 1 FROM cards WHERE deck_id = $2`, user, deck, rating); err != nil {
		t.Fatal(err)
	}
}

// Every deck the caller can view and no other, with only the caller's progress (CLAUDE.md §9).
func TestExportViewable_Access(t *testing.T) {
	tx := beginTx(t)
	store := testMediaStore(t)
	caller, other := seedUser(t, tx), seedUser(t, tx)
	importDeck := func(owner pgtype.UUID, name string) pgtype.UUID {
		file := name + ".png"
		importInto(t, tx, owner, clashSpec(t, name, name, `<img src="`+file+`">`), store, syntheticMedia(file, []byte(name)))
		return deckNamed(t, tx, owner, name).ID
	}
	// The import gives each owner one review, rated 3.
	mine := importDeck(caller, "Mine")
	grantStudy(t, tx, mine, other, true)
	addProgress(t, tx, mine, other, 1, 9)
	shared := importDeck(other, "Shared")
	grantStudy(t, tx, shared, caller, true)
	addProgress(t, tx, shared, caller, 2, 7)
	hidden := importDeck(other, "Hidden")
	grantStudy(t, tx, hidden, caller, false)
	addProgress(t, tx, hidden, caller, 4, 8)
	addProgress(t, tx, importDeck(other, "Unshared"), caller, 4, 8)

	col := exportViewable(t, tx, caller, store)
	names := map[int64]string{}
	for _, d := range col.Decks {
		names[d.AnkiID] = d.Name
	}
	ratings, reps := map[string][]int16{}, map[string]int32{}
	deckOf := map[int64]string{}
	for _, c := range col.Cards {
		deckOf[c.AnkiID] = names[c.DeckAnkiID]
		reps[names[c.DeckAnkiID]] = c.Reps
	}
	for _, r := range col.Reviews {
		ratings[deckOf[r.CardAnkiID]] = append(ratings[deckOf[r.CardAnkiID]], r.Rating)
	}
	if want := map[string][]int16{"Mine": {3}, "Shared": {2}}; !maps.EqualFunc(ratings, want, slices.Equal) {
		t.Errorf("ratings by deck = %v, want %v", ratings, want)
	}
	if len(reps) != 2 || reps["Mine"] == 9 || reps["Shared"] != 7 {
		t.Errorf("reps by deck = %v, want only the caller's", reps)
	}
	if len(col.Decks) != 2 || len(col.Notes) != 2 {
		t.Errorf("decks = %v, %d notes, want Mine and Shared with a note each", names, len(col.Notes))
	}
	if want := map[string]string{"Mine.png": "Mine", "Shared.png": "Shared"}; !maps.Equal(mediaBytes(col), want) {
		t.Errorf("media = %v, want %v", mediaBytes(col), want)
	}
}

// sameDeckTwice is a caller with their own copy of a deck that is also shared with them: same names, guids
// and ids. The first field tells the copies apart.
func sameDeckTwice(t *testing.T, tx pgx.Tx, store *media.Store) (caller pgtype.UUID) {
	t.Helper()
	caller, other := seedUser(t, tx), seedUser(t, tx)
	importInto(t, tx, other, clashSpec(t, "Spanish", "same-guid", "theirs"), store) // first, so its row is the older
	importInto(t, tx, caller, clashSpec(t, "Spanish", "same-guid", "mine"), store)
	shared := deckNamed(t, tx, other, "Spanish").ID
	grantStudy(t, tx, shared, caller, true)
	addProgress(t, tx, shared, caller, 2, 7)
	return caller
}

func guidsByFirstField(col *IrCollection) map[string]string {
	guids := map[string]string{}
	for _, n := range col.Notes {
		guids[n.Fields[0]] = n.Guid
	}
	return guids
}

func TestExportViewable_SameDeckTwice(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	store := testMediaStore(t)
	got := exportViewable(t, tx, sameDeckTwice(t, tx, store), store)
	if guid := guidsByFirstField(got)["mine"]; guid != "same-guid" {
		t.Errorf("guid of the caller's own note = %q, want it kept", guid)
	}

	third := seedUser(t, tx)
	res, err := Import(ctx, tx, third, got, time.Now(), store)
	if err != nil {
		t.Fatalf("re-import: %v", err)
	}
	if res.DecksCreated != 2 || res.NotesInserted != 2 || len(res.Warnings) != 0 {
		t.Errorf("re-import = %+v, want 2 decks, 2 notes and no warnings", res)
	}
	rows, err := tx.Query(ctx, `
		SELECT concat_ws('|', d.name, n.fields->>0, (SELECT string_agg(rl.rating::text, ',') FROM review_log rl WHERE rl.card_id = c.id))
		FROM cards c JOIN notes n ON n.id = c.note_id JOIN decks d ON d.id = c.deck_id
		WHERE d.owner_id = $1 ORDER BY 1`, third)
	if err != nil {
		t.Fatal(err)
	}
	have, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(have)
	if want := []string{"Spanish (2)|theirs|2", "Spanish|mine|3"}; !slices.Equal(have, want) {
		t.Errorf("re-imported %q, want %q", have, want)
	}
}

// Importing a second export must update the shared copy's note, not add another.
func TestExportViewable_StableGuids(t *testing.T) {
	tx := beginTx(t)
	store := testMediaStore(t)
	caller := sameDeckTwice(t, tx, store)
	first := guidsByFirstField(exportViewable(t, tx, caller, store))
	second := guidsByFirstField(exportViewable(t, tx, caller, store))
	if len(first) != 2 || first["theirs"] == first["mine"] || !maps.Equal(first, second) {
		t.Errorf("guids = %v, then %v, want two different ones, the same both times", first, second)
	}
}

// Importing an export into the caller's own account leaves them a note whose guid is the shared note's new
// one. The next export must not use it twice, or an import would put two notes' reviews on one card.
func TestExportViewable_AfterImportingOne(t *testing.T) {
	tx := beginTx(t)
	store := testMediaStore(t)
	caller := sameDeckTwice(t, tx, store)
	if _, err := Import(context.Background(), tx, caller, exportViewable(t, tx, caller, store), time.Now(), store); err != nil {
		t.Fatalf("import: %v", err)
	}
	col := exportViewable(t, tx, caller, store)
	guids := map[string]bool{}
	for _, n := range col.Notes {
		guids[n.Guid] = true
	}
	if len(col.Notes) != 3 || len(guids) != 3 {
		t.Errorf("%d notes with %d guids, want 3 of each", len(col.Notes), len(guids))
	}
}

func TestUniqueDeckNames(t *testing.T) {
	// one deck per string, "owner/name"
	tests := []struct {
		name     string
		in, want []string
	}{
		{"no clash", []string{"me/Spanish", "me/spanish", "a/French"}, []string{"Spanish", "spanish", "French"}},
		{"clash", []string{"me/Spanish", "a/Spanish"}, []string{"Spanish", "Spanish (2)"}},
		{"subdecks follow", []string{"me/Spanish::Verbs", "a/Spanish", "a/Spanish::Verbs"},
			[]string{"Spanish::Verbs", "Spanish (2)", "Spanish (2)::Verbs"}},
		{"two other owners", []string{"me/Spanish", "a/Spanish", "b/Spanish"}, []string{"Spanish", "Spanish (2)", "Spanish (3)"}},
		{"(2) is taken", []string{"me/Spanish", "a/Spanish", "b/spanish (2)::Old"},
			[]string{"Spanish", "Spanish (3)", "spanish (2)::Old"}},
		{"case", []string{"me/Spanish", "a/SPANISH"}, []string{"Spanish", "SPANISH (2)"}},
		{"shared subdeck, own parent", []string{"me/Spanish", "a/Spanish::Verbs"}, []string{"Spanish", "Spanish::Verbs"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			decks := make([]IrDeck, len(tt.in))
			rows := make([]db.Deck, len(tt.in))
			for i, s := range tt.in {
				owner, name, _ := strings.Cut(s, "/")
				decks[i].Name = name
				copy(rows[i].OwnerID.Bytes[:], owner)
			}
			uniqueDeckNames(decks, rows)
			got := make([]string, len(decks))
			for i, d := range decks {
				got[i] = d.Name
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

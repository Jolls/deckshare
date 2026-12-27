package apkg

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// realFixtures are four exports of one self-made collection by Anki 26.11 (#346,
// tests/fixtures/apkg/README.md).
var realFixtures = []struct {
	file       string
	schema     int
	scheduling bool
}{
	{"fixture-schema11.apkg", 11, true},
	{"fixture-schema18.apkg", 18, true},
	{"fixture-schema18-no-scheduling.apkg", 18, false},
	{"fixture-schema18.colpkg", 18, true},
}

func readFixture(t *testing.T, name string) *IrCollection {
	t.Helper()
	col, err := ReadFile("../../tests/fixtures/apkg/"+name, DefaultArchiveLimits())
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", name, err)
	}
	return col
}

func TestRead_RealFixtures(t *testing.T) {
	for _, f := range realFixtures {
		t.Run(f.file, func(t *testing.T) {
			col := readFixture(t, f.file)
			if int(col.SchemaVersion) != f.schema {
				t.Errorf("SchemaVersion = %d, want %d", col.SchemaVersion, f.schema)
			}

			i := slices.IndexFunc(col.NoteTypes, func(nt IrNoteType) bool { return nt.Name == "Fixture Basic" })
			j := slices.IndexFunc(col.NoteTypes, func(nt IrNoteType) bool { return nt.Name == "Fixture Cloze" })
			if i < 0 || j < 0 {
				t.Fatalf("note types missing from %d read", len(col.NoteTypes))
			}
			basic, cloze := col.NoteTypes[i], col.NoteTypes[j]
			if basic.IsCloze || !cloze.IsCloze {
				t.Errorf("IsCloze = %v/%v, want false/true", basic.IsCloze, cloze.IsCloze)
			}
			if basic.SortFieldIdx != 1 || cloze.SortFieldIdx != 0 {
				t.Errorf("SortFieldIdx = %d/%d, want 1/0", basic.SortFieldIdx, cloze.SortFieldIdx)
			}
			wantFields := []IrField{
				{Ordinal: 0, Name: "Front", Font: "Arial", Size: 20},
				{Ordinal: 1, Name: "Back", Font: "Arial", Size: 20},
				{Ordinal: 2, Name: "Arabic", Font: "Arial", Size: 20, IsRTL: true},
				{Ordinal: 3, Name: "Source", Font: "Courier New", Size: 14, Sticky: true},
			}
			if !slices.Equal(basic.Fields, wantFields) {
				t.Errorf("fields = %+v, want %+v", basic.Fields, wantFields)
			}
			if tm := basic.Templates[0]; tm.BrowserQfmt != "browser Q {{Front}}" || tm.BrowserAfmt != "browser A {{Back}}" {
				t.Errorf("browser templates = %q/%q", tm.BrowserQfmt, tm.BrowserAfmt)
			}
			if tm := basic.Templates[1]; tm.BrowserQfmt != "" || tm.BrowserAfmt != "" {
				t.Errorf("second template's browser templates = %q/%q, want none", tm.BrowserQfmt, tm.BrowserAfmt)
			}

			decks := map[string]IrDeck{}
			for _, d := range col.Decks {
				decks[d.Name] = d
			}
			if got, want := decks["Fixture"].Description, "Self-made test deck. Ünïcode & <b>bold</b>."; got != want {
				t.Errorf("description = %q, want %q", got, want)
			}
			// Without scheduling, Anki writes the filtered deck as an ordinary one.
			if d, ok := decks["Fixture filtered"]; !ok || d.IsFiltered != f.scheduling {
				t.Errorf("filtered deck = %+v (present %v), want IsFiltered %v", d, ok, f.scheduling)
			}

			names := slices.Sorted(maps.Keys(mediaBytes(col)))
			if want := []string{"beep.wav", "café.png", "画像.png"}; !slices.Equal(names, want) {
				t.Errorf("media = %q, want %q", names, want)
			}
			for name, data := range mediaBytes(col) {
				if magic := map[bool]string{true: "RIFF", false: "\x89PNG"}[name == "beep.wav"]; !strings.HasPrefix(data, magic) {
					t.Errorf("%s doesn't start with %q", name, magic)
				}
			}

			var suspended, buried, flagged, withFSRS int
			for _, c := range col.Cards {
				switch c.Queue {
				case ankiQueueSuspended:
					suspended++
				case ankiQueueSchedBuried, ankiQueueUserBuried:
					buried++
				}
				if c.Flag != 0 {
					flagged++
				}
				if c.FSRS != nil {
					withFSRS++
				}
			}
			got := fmt.Sprint(len(col.Notes), len(col.Cards), suspended, buried, flagged, withFSRS, len(col.Reviews))
			want := "7 14 2 1 2 6 10" // of 11 history rows, one is a manual "set due date", dropped by design
			if !f.scheduling {
				want = "7 14 0 0 0 0 0"
			}
			if got != want {
				t.Errorf("notes, cards, suspended, buried, flagged, with FSRS, reviews = %s, want %s", got, want)
			}
		})
	}
}

// importedContents is what an import stored for a user, one line per card, field, template and
// deck, without the ids that differ between users. Note types without notes are left out, as they
// are from an export: a .colpkg carries Anki's unused stock ones.
func importedContents(t *testing.T, tx pgx.Tx, user pgtype.UUID) []string {
	t.Helper()
	rows, err := tx.Query(context.Background(), `
		SELECT concat_ws('|', 'card', n.guid, d.name, nt.name, n.fields, n.tags, n.checksum, c.ordinal, c.import_due_position,
		       CASE WHEN ucs.state > 0 THEN ucs.due END, -- a new card's is only the time of the import
		       ucs.stability, ucs.difficulty, ucs.state, ucs.reps, ucs.lapses,
		       ucs.flag,
		       (SELECT string_agg(rl.rating || '@' || rl.reviewed_at, ',' ORDER BY rl.reviewed_at)
		        FROM review_log rl WHERE rl.card_id = c.id AND rl.user_id = $1))
		FROM cards c JOIN notes n ON n.id = c.note_id JOIN decks d ON d.id = c.deck_id
		JOIN note_types nt ON nt.id = n.note_type_id
		LEFT JOIN user_card_state ucs ON ucs.card_id = c.id AND ucs.user_id = $1
		WHERE n.owner_id = $1
		UNION ALL
		SELECT concat_ws('|', 'field', nt.name, nt.css, nt.is_cloze, nt.sort_field_idx, f.ordinal, f.name, f.font, f.size, f.is_rtl, f.sticky)
		FROM fields f JOIN note_types nt ON nt.id = f.note_type_id
		WHERE nt.owner_id = $1 AND EXISTS (SELECT FROM notes n WHERE n.note_type_id = nt.id)
		UNION ALL
		SELECT concat_ws('|', 'template', nt.name, ct.ordinal, ct.name, ct.qfmt, ct.afmt, ct.browser_qfmt, ct.browser_afmt)
		FROM templates ct JOIN note_types nt ON nt.id = ct.note_type_id
		WHERE nt.owner_id = $1 AND EXISTS (SELECT FROM notes n WHERE n.note_type_id = nt.id)
		UNION ALL
		SELECT concat_ws('|', 'deck', name, description) FROM decks WHERE owner_id = $1
		ORDER BY 1`, user)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestRealFixtures_RoundTrip is CLAUDE.md §10.3's import(export(import(f))) == import(f), against
// files Anki wrote.
func TestRealFixtures_RoundTrip(t *testing.T) {
	for _, f := range realFixtures {
		t.Run(f.file, func(t *testing.T) {
			tx := beginTx(t)
			ctx := context.Background()
			store := testMediaStore(t)
			col := readFixture(t, f.file)
			owner, other := seedUser(t, tx), seedUser(t, tx)
			if _, err := Import(ctx, tx, owner, col, time.Now(), store); err != nil {
				t.Fatalf("import: %v", err)
			}
			exported := exportOwned(t, tx, owner, store)
			if _, err := Import(ctx, tx, other, exported, time.Now(), testMediaStore(t)); err != nil {
				t.Fatalf("re-import: %v", err)
			}
			if got, want := mediaBytes(exported), mediaBytes(col); !maps.Equal(got, want) {
				t.Errorf("media: %d files, want the same %d", len(got), len(want))
			}
			want, have := importedContents(t, tx, owner), importedContents(t, tx, other)
			if n := countPrefix(want, "card|"); n != len(col.Cards) {
				t.Fatalf("%d cards imported, want %d", n, len(col.Cards))
			}
			if !slices.Equal(have, want) {
				t.Errorf("re-imported:\n%s\nwant:\n%s", strings.Join(have, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

func countPrefix(lines []string, prefix string) int {
	n := 0
	for _, l := range lines {
		if strings.HasPrefix(l, prefix) {
			n++
		}
	}
	return n
}

// TestImport_ReplayMatchesAnki: the memory state DeckShare computes from the imported history is the
// one Anki computed when the reviews were made, which the file carries on each card.
func TestImport_ReplayMatchesAnki(t *testing.T) {
	tx := beginTx(t)
	col := readFixture(t, "fixture-schema18.apkg")
	owner := seedUser(t, tx)
	if _, err := Import(context.Background(), tx, owner, col, time.Now(), testMediaStore(t)); err != nil {
		t.Fatalf("import: %v", err)
	}
	checked := 0
	for _, c := range col.Cards {
		if c.FSRS == nil {
			continue
		}
		got := cardState(t, tx, owner, c.AnkiID)
		if math.Abs(got.Stability-c.FSRS.Stability) > 0.001 || math.Abs(got.Difficulty-c.FSRS.Difficulty) > 0.001 {
			t.Errorf("card %d: stability/difficulty = %v/%v, Anki has %v/%v", c.AnkiID, got.Stability, got.Difficulty, c.FSRS.Stability, c.FSRS.Difficulty)
		}
		checked++
	}
	if checked != 6 {
		t.Errorf("checked %d cards, want 6", checked)
	}
}

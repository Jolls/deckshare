package apkg

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/db"
	"github.com/Jolls/deckshare/internal/media"
)

// Export reads one deck's decks/note types/notes/cards row set, plus callerID's own scheduling
// state and review history on that deck's cards, into an IrCollection (db -> IR,
// architecture.md §4). It only reads; run it in one db.ReadSnapshot, so its statements agree.
//
// Deck-scoped and caller-scoped, matching GET /decks/{id}/export (docs/routes.md, #140): a
// collaborator with can_view on someone else's shared deck exports that deck's content with
// THEIR OWN progress on it. Authorisation lives in export.sql's deck_access joins, not here --
// a caller without can_view gets pgx.ErrNoRows from GetDeckForExport and nothing else runs.
//
// Lossy in one direction by definition (apkg-format.md's Export section): a shared deck's other
// users' progress cannot fit in a single Anki collection.
//
// Media files are opened by Write, not here, so the caller can end its transaction first.
func Export(ctx context.Context, tx db.DBTX, deckID, callerID pgtype.UUID, now time.Time, blobs *media.Store) (*IrCollection, error) {
	deck, err := db.New(tx).GetDeckForExport(ctx, db.GetDeckForExportParams{DeckID: deckID, CallerID: callerID})
	if err != nil {
		return nil, fmt.Errorf("apkg: reading deck for export: %w", err)
	}
	return exportDecks(ctx, tx, []db.Deck{deck}, callerID, now, blobs)
}

// ExportOwned is Export for every deck callerID owns, in one package (#84). A caller who owns no deck
// gets a collection with no Decks.
func ExportOwned(ctx context.Context, tx db.DBTX, callerID pgtype.UUID, now time.Time, blobs *media.Store) (*IrCollection, error) {
	decks, err := db.New(tx).ListOwnedDecksForExport(ctx, callerID)
	if err != nil {
		return nil, fmt.Errorf("apkg: listing decks for export: %w", err)
	}
	return exportDecks(ctx, tx, decks, callerID, now, blobs)
}

// ExportViewable is ExportOwned plus every deck shared with callerID (#355). A shared deck comes with
// callerID's own progress on it, as in Export.
func ExportViewable(ctx context.Context, tx db.DBTX, callerID pgtype.UUID, now time.Time, blobs *media.Store) (*IrCollection, error) {
	decks, err := db.New(tx).ListViewableDecksForExport(ctx, callerID)
	if err != nil {
		return nil, fmt.Errorf("apkg: listing decks for export: %w", err)
	}
	return exportDecks(ctx, tx, decks, callerID, now, blobs)
}

func exportDecks(ctx context.Context, tx db.DBTX, deckRows []db.Deck, callerID pgtype.UUID, now time.Time, blobs *media.Store) (*IrCollection, error) {
	q := db.New(tx)
	deckIDs := make([]pgtype.UUID, len(deckRows))
	for i, d := range deckRows {
		deckIDs[i] = d.ID
	}

	noteTypeRows, err := q.ListNoteTypesForExport(ctx, db.ListNoteTypesForExportParams{DeckIds: deckIDs, CallerID: callerID})
	if err != nil {
		return nil, fmt.Errorf("apkg: listing note types for export: %w", err)
	}
	fieldRows, err := q.ListFieldsForExport(ctx, db.ListFieldsForExportParams{DeckIds: deckIDs, CallerID: callerID})
	if err != nil {
		return nil, fmt.Errorf("apkg: listing fields for export: %w", err)
	}
	templateRows, err := q.ListTemplatesForExport(ctx, db.ListTemplatesForExportParams{DeckIds: deckIDs, CallerID: callerID})
	if err != nil {
		return nil, fmt.Errorf("apkg: listing templates for export: %w", err)
	}
	noteRows, err := q.ListNotesForExport(ctx, db.ListNotesForExportParams{DeckIds: deckIDs, CallerID: callerID})
	if err != nil {
		return nil, fmt.Errorf("apkg: listing notes for export: %w", err)
	}
	cardRows, err := q.ListCardsForExport(ctx, db.ListCardsForExportParams{DeckIds: deckIDs, CallerID: callerID})
	if err != nil {
		return nil, fmt.Errorf("apkg: listing cards for export: %w", err)
	}
	stateRows, err := q.ListUserCardStateForExport(ctx, db.ListUserCardStateForExportParams{DeckIds: deckIDs, CallerID: callerID})
	if err != nil {
		return nil, fmt.Errorf("apkg: listing scheduling state for export: %w", err)
	}
	reviewRows, err := q.ListReviewLogForExport(ctx, db.ListReviewLogForExportParams{DeckIds: deckIDs, CallerID: callerID})
	if err != nil {
		return nil, fmt.Errorf("apkg: listing review history for export: %w", err)
	}
	mediaRows, err := q.ListMediaRefsForExport(ctx, db.ListMediaRefsForExportParams{DeckIds: deckIDs, CallerID: callerID})
	if err != nil {
		return nil, fmt.Errorf("apkg: listing media for export: %w", err)
	}

	deckAnkiIDs := uniqueAnkiIDs(deckRows, func(d db.Deck) (pgtype.Int8, int64) { return d.AnkiID, d.CreatedAt.Time.UnixMilli() })
	deckAnkiID := make(map[pgtype.UUID]int64, len(deckRows))
	decks := make([]IrDeck, len(deckRows))
	for i, d := range deckRows {
		deckAnkiID[d.ID] = deckAnkiIDs[i]
		decks[i] = IrDeck{AnkiID: deckAnkiIDs[i], Name: d.Name, Description: d.Description}
	}
	uniqueDeckNames(decks, deckRows)

	noteTypeIDs := uniqueAnkiIDs(noteTypeRows, func(nt db.NoteType) (pgtype.Int8, int64) { return nt.AnkiID, uuidFallbackID(nt.ID) })
	noteTypeAnkiID := make(map[pgtype.UUID]int64, len(noteTypeRows))
	noteTypeIdx := make(map[pgtype.UUID]int, len(noteTypeRows))
	noteTypes := make([]IrNoteType, 0, len(noteTypeRows))
	for i, nt := range noteTypeRows {
		id := noteTypeIDs[i]
		noteTypeAnkiID[nt.ID] = id
		noteTypeIdx[nt.ID] = len(noteTypes)
		noteTypes = append(noteTypes, IrNoteType{
			AnkiID: id, Name: nt.Name, CSS: nt.Css, IsCloze: nt.IsCloze, SortFieldIdx: nt.SortFieldIdx,
		})
	}
	for _, f := range fieldRows {
		i, ok := noteTypeIdx[f.NoteTypeID]
		if !ok {
			continue
		}
		noteTypes[i].Fields = append(noteTypes[i].Fields, IrField{
			Ordinal: f.Ordinal, Name: f.Name, Font: f.Font, Size: f.Size, IsRTL: f.IsRtl, Sticky: f.Sticky,
		})
	}
	for _, t := range templateRows {
		i, ok := noteTypeIdx[t.NoteTypeID]
		if !ok {
			continue
		}
		noteTypes[i].Templates = append(noteTypes[i].Templates, IrTemplate{
			Ordinal: t.Ordinal, Name: t.Name, Qfmt: t.Qfmt, Afmt: t.Afmt,
			BrowserQfmt: t.BrowserQfmt, BrowserAfmt: t.BrowserAfmt,
		})
	}

	noteIDs := uniqueAnkiIDs(noteRows, func(n db.Note) (pgtype.Int8, int64) { return n.AnkiID, n.CreatedAt.Time.UnixMilli() })
	noteAnkiID := make(map[pgtype.UUID]int64, len(noteRows))
	notes := make([]IrNote, 0, len(noteRows))
	guids := make(map[string]bool, len(noteRows))
	rowGuids := make(map[string]bool, len(noteRows))
	for _, n := range noteRows {
		rowGuids[n.Guid] = true
	}
	for i, n := range noteRows {
		id := noteIDs[i]
		noteAnkiID[n.ID] = id
		var fields []string
		if err := json.Unmarshal(n.Fields, &fields); err != nil {
			return nil, fmt.Errorf("apkg: decoding fields of note %q: %w", n.Guid, err)
		}
		// Guids are unique per owner, and a deck can hold cards of a collaborator's note. Two notes
		// with one guid would be merged by the next import. The new one can be taken too, by a note the
		// caller got by importing an earlier export.
		guid := n.Guid
		if guids[guid] {
			guid = n.ID.String()
			for k := 2; rowGuids[guid]; k++ {
				guid = fmt.Sprintf("%s-%d", n.ID, k)
			}
		}
		guids[guid] = true
		notes = append(notes, IrNote{
			AnkiID: id, Guid: guid, NoteTypeAnkiID: noteTypeAnkiID[n.NoteTypeID],
			Fields: fields, Tags: append([]string(nil), n.Tags...), Checksum: n.Checksum,
			Created: n.CreatedAt.Time.UTC(), Modified: n.ModifiedAt.Time.UTC(),
		})
	}

	stateByCard := make(map[pgtype.UUID]db.UserCardState, len(stateRows))
	for _, s := range stateRows {
		stateByCard[s.CardID] = s
	}

	cardIDs := uniqueAnkiIDs(cardRows, func(c db.Card) (pgtype.Int8, int64) { return c.AnkiID, uuidFallbackID(c.ID) })
	cardAnkiID := make(map[pgtype.UUID]int64, len(cardRows))
	cards := make([]IrCard, 0, len(cardRows))
	var reviewDueAts []time.Time
	position := make(map[pgtype.UUID]int32, len(deckRows))
	for i, c := range cardRows {
		id := cardIDs[i]
		cardAnkiID[c.ID] = id
		position[c.DeckID]++

		// A card's queue position (#82: Anki's on import; #240: deck max + 1 on creation) exports
		// as itself, round-tripping the order the user actually saw. Only a card still carrying
		// NULL -- one that was not new in Anki when imported -- falls back to its place in the deck.
		cardPosition := position[c.DeckID]
		if c.ImportDuePosition.Valid {
			cardPosition = c.ImportDuePosition.Int32
		}

		state, hasState := stateByCard[c.ID]
		sched := deriveCardScheduling(state, hasState, now, cardPosition)
		if sched.Type == ankiTypeReview && sched.Due.Kind == DueAt {
			reviewDueAts = append(reviewDueAts, sched.Due.At)
		}

		cards = append(cards, IrCard{
			AnkiID: id, NoteAnkiID: noteAnkiID[c.NoteID], DeckAnkiID: deckAnkiID[c.DeckID],
			Ordinal: c.Ordinal, Type: sched.Type, Queue: sched.Queue, Due: sched.Due,
			IntervalSeconds: sched.IntervalSeconds, Factor: ankiDefaultFactor,
			Reps: sched.Reps, Lapses: sched.Lapses, Flag: sched.Flag,
			Suspended: sched.Queue == ankiQueueSuspended,
			Buried:    sched.Queue == ankiQueueSchedBuried || sched.Queue == ankiQueueUserBuried,
			FSRS:      sched.FSRS,
		})
	}
	crt := deriveCrt(reviewDueAts, now)

	reviewIDs := uniqueAnkiIDs(reviewRows, func(r db.ReviewLog) (pgtype.Int8, int64) { return r.AnkiID, r.ReviewedAt.Time.UnixMilli() })
	reviews := make([]IrReview, 0, len(reviewRows))
	for i, r := range reviewRows {
		cid, ok := cardAnkiID[r.CardID]
		if !ok {
			continue
		}
		reviews = append(reviews, IrReview{
			AnkiID: reviewIDs[i], CardAnkiID: cid, ReviewedAt: r.ReviewedAt.Time.UTC(),
			Rating: r.Rating, IntervalSeconds: int64(r.ScheduledDaysAfter) * secondsPerDay,
			DurationMs: durationMsValue(r.DurationMs), Kind: r.ReviewKind,
		})
	}

	files := make(map[int64]map[string]string, len(deckRows))
	for _, m := range mediaRows {
		id := deckAnkiID[m.DeckID]
		if files[id] == nil {
			files[id] = map[string]string{}
		}
		files[id][m.Filename] = m.Sha256
	}

	col := &IrCollection{
		Crt: crt, SchemaVersion: 11,
		NoteTypes: noteTypes, Decks: decks, Notes: notes, Cards: cards, Reviews: reviews,
	}
	// From the cards, as the reader does it, and not from notes.deck_id: that deck may not be in the
	// package, and importNotes skips a note whose home deck isn't.
	col.Warnings = resolveHomeDecks(col.Notes, col.Cards)
	firstFields := make([]string, len(col.Notes))
	for i, n := range col.Notes {
		firstFields[i] = strings.Join(n.Fields[:min(1, len(n.Fields))], "")
	}
	if err := addMedia(col, files, blobs); err != nil {
		return nil, err
	}
	for i, n := range col.Notes {
		if len(n.Fields) > 0 && n.Fields[0] != firstFields[i] { // a renamed file; csum covers this field
			col.Notes[i].Checksum = db.ComputeNoteChecksum(n.Fields[0])
		}
	}
	owned, err := q.ListOwnedNoteTypesForExport(ctx, callerID)
	if err != nil {
		return nil, fmt.Errorf("apkg: listing the caller's note types for export: %w", err)
	}
	foreign := map[int64]bool{}
	for i, nt := range noteTypeRows {
		foreign[noteTypeIDs[i]] = nt.OwnerID != callerID
	}
	uniqueNoteTypeNames(col.NoteTypes, foreign, owned)
	return col, nil
}

// uniqueDeckNames numbers a deck name that two owners both use, since an import matches decks by name:
// "Spanish", "Spanish (2)" (#355). rows are the decks' own. The number goes on the top-level name, and
// on all of that owner's decks under it, so subdecks stay with their parent. Names compare without case, as
// Anki's do (anki-schema.md).
func uniqueDeckNames(decks []IrDeck, rows []db.Deck) {
	type group struct {
		owner pgtype.UUID
		top   string // lowercase
	}
	var groups []group
	members := make(map[group][]int, len(decks))
	tops := make(map[string]bool, len(decks))
	for i, d := range decks {
		top, _, _ := strings.Cut(strings.ToLower(d.Name), "::")
		g := group{rows[i].OwnerID, top}
		if members[g] == nil {
			groups = append(groups, g)
		}
		members[g] = append(members[g], i)
		tops[top] = true
	}
	taken := make(map[string]bool, len(decks))
	for _, g := range groups {
		if slices.ContainsFunc(members[g], func(i int) bool { return taken[strings.ToLower(decks[i].Name)] }) {
			suffix := " (2)"
			for n := 3; tops[g.top+suffix]; n++ {
				suffix = fmt.Sprintf(" (%d)", n)
			}
			tops[g.top+suffix] = true
			for _, i := range members[g] {
				top, sub, isSub := strings.Cut(decks[i].Name, "::")
				decks[i].Name = top + suffix
				if isSub {
					decks[i].Name += "::" + sub
				}
			}
		}
		for _, i := range members[g] {
			taken[strings.ToLower(decks[i].Name)] = true
		}
	}
}

// uniqueNoteTypeNames numbers a name that would make an import merge two note types, since it matches them
// by name: "Basic", "Basic (2)". That is a name used twice in the package, or one that a collaborator's note
// type (foreign, by id) shares with a different one of the caller's. owned is all the caller's note types,
// and a new name is never one of theirs.
func uniqueNoteTypeNames(noteTypes []IrNoteType, foreign map[int64]bool, owned []db.ListOwnedNoteTypesForExportRow) {
	used := make(map[string]bool, len(noteTypes)+len(owned))
	ownedByName := make(map[string]db.ListOwnedNoteTypesForExportRow, len(owned))
	for _, o := range owned {
		used[o.Name] = true
		ownedByName[o.Name] = o
	}
	for _, nt := range noteTypes {
		used[nt.Name] = true
	}
	seen := make(map[string]bool, len(noteTypes))
	for i := range noteTypes {
		nt := &noteTypes[i]
		name := nt.Name
		own, taken := ownedByName[name]
		if seen[name] || (foreign[nt.AnkiID] && taken && !sameNoteType(*nt, own)) {
			for n := 2; used[nt.Name]; n++ {
				nt.Name = fmt.Sprintf("%s (%d)", name, n)
			}
			used[nt.Name] = true
		}
		seen[name] = true
	}
}

// sameNoteType reports whether notes of nt would look the same under the caller's own note type.
func sameNoteType(nt IrNoteType, own db.ListOwnedNoteTypesForExportRow) bool {
	return nt.IsCloze == own.IsCloze &&
		slices.EqualFunc(nt.Fields, own.Fields, func(f IrField, name string) bool { return f.Name == name }) &&
		slices.EqualFunc(nt.Templates, own.Qfmts, func(t IrTemplate, qfmt string) bool { return t.Qfmt == qfmt }) &&
		slices.EqualFunc(nt.Templates, own.Afmts, func(t IrTemplate, afmt string) bool { return t.Afmt == afmt })
}

// cardScheduling is what deriveCardScheduling reconstructs from a (possibly absent)
// user_card_state row -- everything IrCard needs beyond identity and content linkage.
type cardScheduling struct {
	Queue           int32
	Type            int32
	Due             IrDue
	IntervalSeconds int64
	Reps            int32
	Lapses          int32
	Flag            int16
	FSRS            *IrFSRSState
}

// deriveCardScheduling reconstructs the Anki type/queue/due triple a card would need to write.
// DeckShare keeps no separate "queue" column -- FSRS state, suspended, and buried_until stand in for
// it, which loses Anki's five-way queue split (short-term learning vs. day-learning vs. preview
// all collapse to one epoch-seconds "learning" queue on export). That is the same "lossy in this
// direction by definition" apkg-format.md's Export section already documents for user_card_state
// generally, not a new gap.
//
// A card with no row at all is the common case dbwrite.go's seedCardStates leaves behind: new,
// unsuspended, unflagged, never reviewed.
//
// position is the new-card queue position to write into a never-seen card's Due: the caller
// resolves it to cards.import_due_position when the card carries one (#82), else an export-order
// counter.
func deriveCardScheduling(state db.UserCardState, hasState bool, now time.Time, position int32) cardScheduling {
	if !hasState {
		return cardScheduling{Queue: ankiQueueNew, Type: ankiTypeNew, Due: IrDue{Kind: DuePosition, Position: position}}
	}

	typ := int32(state.State) // go-fsrs's State enum and Anki's cards.type agree: 0 new, 1
	// learning, 2 review, 3 relearning (dbwrite.go's seedCardStates relies on the same identity).
	buried := state.BuriedUntil.Valid && state.BuriedUntil.Time.After(now)

	var queue int32
	switch {
	case state.Suspended:
		queue = ankiQueueSuspended
	case buried:
		queue = ankiQueueUserBuried
	case typ == ankiTypeNew:
		queue = ankiQueueNew
	case typ == ankiTypeReview:
		queue = ankiQueueReview
	default: // learning (1) or relearning (3)
		queue = ankiQueueLearning
	}

	due := IrDue{Kind: DueAt, At: state.Due.Time.UTC()}
	if typ == ankiTypeNew {
		due = IrDue{Kind: DuePosition, Position: position}
	}

	return cardScheduling{
		Queue: queue, Type: typ, Due: due,
		IntervalSeconds: int64(state.ScheduledDays) * secondsPerDay,
		Reps:            state.Reps, Lapses: state.Lapses, Flag: state.Flag,
		FSRS: &IrFSRSState{Stability: state.Stability, Difficulty: state.Difficulty},
	}
}

// deriveCrt picks a synthetic col.crt anchor. DeckShare persists no per-package creation instant
// (apkg-format.md's Export section), so this uses the earliest review-state due date being
// exported, floored to midnight UTC: every review-state card's day-since-crt offset comes out
// non-negative, and for cards that share one real original anchor (the common case -- they all
// came from one earlier import) the offsets are exact, because their due dates already differ
// from each other by whole days.
func deriveCrt(reviewDueAts []time.Time, fallback time.Time) time.Time {
	earliest := fallback
	if len(reviewDueAts) > 0 {
		earliest = reviewDueAts[0]
		for _, t := range reviewDueAts[1:] {
			if t.Before(earliest) {
				earliest = t
			}
		}
	}
	return time.Date(earliest.Year(), earliest.Month(), earliest.Day(), 0, 0, 0, 0, time.UTC)
}

func durationMsValue(v pgtype.Int4) int32 {
	if !v.Valid {
		return 0
	}
	return v.Int32
}

// uniqueAnkiIDs gives each row of one table an id no other row in the package has. A row keeps its
// anki_id unless an earlier row holds the same one, which happens when they came from different
// collections. Every other row takes the first free id counting up from its fallback. The same rows in
// the same order always get the same ids.
func uniqueAnkiIDs[R any](rows []R, id func(R) (ankiID pgtype.Int8, fallback int64)) []int64 {
	ids := make([]int64, len(rows))
	used := make(map[int64]bool, len(rows))
	var rest []int
	for i, r := range rows {
		ankiID, _ := id(r)
		if !ankiID.Valid || used[ankiID.Int64] {
			rest = append(rest, i)
			continue
		}
		ids[i] = ankiID.Int64
		used[ankiID.Int64] = true
	}
	for _, i := range rest {
		_, next := id(rows[i])
		for used[next] {
			next++
		}
		ids[i] = next
		used[next] = true
	}
	return ids
}

// uuidFallbackID derives a stable positive int64 from a row's own id for tables (note_types,
// cards) that carry no timestamp column an Anki id could otherwise be drawn from.
func uuidFallbackID(id pgtype.UUID) int64 {
	v := int64(binary.BigEndian.Uint64(id.Bytes[:8])) //nolint:gosec // G115: deliberate bit reinterpretation; a negative result is folded positive just below
	if v < 0 {
		v = -v
	}
	if v == 0 {
		v = 1
	}
	return v
}

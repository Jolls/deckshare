package apkg

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"path/filepath"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/db"
	"github.com/Jolls/deckshare/internal/fsrs"
	"github.com/Jolls/deckshare/internal/media"
	"github.com/Jolls/deckshare/internal/review"
)

// ImportResult is the per-import tally the import UI (#62) reports.
type ImportResult struct {
	DecksCreated       int
	DecksReused        int
	NoteTypesCreated   int
	NoteTypesReused    int
	NotesInserted      int
	NotesUpdated       int
	CardsUpserted      int
	ReviewsInserted    int
	CardStatesSeeded   int
	CardStatesReplayed int
	MediaImported      int
	SuspendedCards     int // cards new to this user that Anki had suspended; they're active here (#223)
	Warnings           []string
	// Decks is every non-filtered deck this import touched, with how many cards it received --
	// the import UI (#62) uses this to redirect to whichever deck the package's cards actually
	// landed in, since a package's Decks slice on its own doesn't say which one that is (Anki
	// collections routinely carry an untouched "Default" deck alongside the one actually
	// exported).
	Decks []ImportedDeck
}

// ImportedDeck is one deck touched by an import, and how many of its cards came from this
// import specifically (not the deck's total card count, which may be larger on a re-import).
type ImportedDeck struct {
	ID        pgtype.UUID
	CardCount int
}

// Import files col into the database under ownerID, writing media bytes into blobs. Must be
// called inside a transaction it does not own; the caller commits. Idempotent: re-importing the
// same package updates rather than duplicates (CLAUDE.md §2.2).
func Import(ctx context.Context, tx pgx.Tx, ownerID pgtype.UUID, col *IrCollection, now time.Time, blobs *media.Store) (ImportResult, error) {
	q := db.New(tx)
	result := ImportResult{Warnings: append([]string(nil), col.Warnings...)}

	if err := q.LockImport(ctx, ownerID); err != nil {
		return ImportResult{}, fmt.Errorf("apkg: locking imports: %w", err)
	}

	deckByAnkiID, err := importDecks(ctx, tx, q, ownerID, col.Decks, &result)
	if err != nil {
		return ImportResult{}, err
	}

	noteTypeByAnkiID, err := importNoteTypes(ctx, q, ownerID, col.NoteTypes, &result)
	if err != nil {
		return ImportResult{}, err
	}

	noteByAnkiID, err := importNotes(ctx, q, ownerID, col.Notes, deckByAnkiID, noteTypeByAnkiID, &result)
	if err != nil {
		return ImportResult{}, err
	}

	cards, err := importCards(ctx, q, col, noteByAnkiID, noteTypeByAnkiID, deckByAnkiID, &result)
	if err != nil {
		return ImportResult{}, err
	}

	if err := seedDeckRetention(ctx, q, ownerID, col.Cards, cards, &result); err != nil {
		return ImportResult{}, err
	}

	// Ordered by the package's own deck list, not by map iteration: ImportResult.Decks decides
	// which deck /import redirects to (internal/http/import.go), and randomised order makes that
	// redirect vary run to run whenever two decks tie on card count. Deduped because two Anki
	// deck ids can resolve to one DeckShare deck, and importMedia refs each deck once.
	seenDeck := make(map[pgtype.UUID]bool, len(deckByAnkiID))
	deckIDs := make([]pgtype.UUID, 0, len(deckByAnkiID))
	for _, d := range col.Decks {
		id, ok := deckByAnkiID[d.AnkiID]
		if !ok || seenDeck[id] {
			continue
		}
		seenDeck[id] = true
		deckIDs = append(deckIDs, id)
		result.Decks = append(result.Decks, ImportedDeck{ID: id, CardCount: cards.CountByDeck[id]})
	}

	lockIDs := make([]pgtype.UUID, 0, len(cards.IDByAnkiID))
	for _, id := range cards.IDByAnkiID {
		lockIDs = append(lockIDs, id)
	}
	if len(lockIDs) > 0 {
		if err := review.LockCards(ctx, q, ownerID, lockIDs); err != nil {
			return ImportResult{}, err
		}
	}

	cardHasReviews, err := importReviews(ctx, tx, q, ownerID, col.Reviews, col.Cards, cards, now, &result)
	if err != nil {
		return ImportResult{}, err
	}

	if err := seedCardStates(ctx, q, ownerID, col.Cards, cards.IDByAnkiID, cardHasReviews, now, &result); err != nil {
		return ImportResult{}, err
	}

	if err := importMedia(ctx, q, blobs, deckIDs, col.Media, &result); err != nil {
		return ImportResult{}, err
	}

	return result, nil
}

// detectMediaMime prefers the original filename's extension: http.DetectContentType's byte
// sniffing has no signature for SVG (XML with no fixed magic bytes) and misidentifies it as
// text/plain, which browsers refuse to render in an <img>. mime.TypeByExtension covers SVG and
// every other extension Anki media commonly uses; sniffing is the fallback for an unknown or
// missing extension. This is not the safety boundary for what gets served back to a browser --
// that judgement is made fresh on every response by mediaContentType (internal/http/media.go),
// which decides whether the stored value here is safe to hand out as Content-Type verbatim.
func detectMediaMime(filename string, data []byte) string {
	if t := mime.TypeByExtension(filepath.Ext(filename)); t != "" {
		return t
	}
	return http.DetectContentType(data)
}

// importMedia writes each media file's bytes into blobs under its sha256, records the blob's
// metadata, and refs it from every deck this import touched. The package format does not
// attribute individual media files to individual decks -- Anki's own exporter only ever bundles
// the media actually referenced by the notes it exports, so crediting every deck in the import is
// the closest available approximation without parsing filename references out of note HTML.
func importMedia(ctx context.Context, q *db.Queries, blobs *media.Store, deckIDs []pgtype.UUID, mediaFiles []IrMedia, result *ImportResult) error {
	for _, m := range mediaFiles {
		if err := blobs.Put(m.SHA256, m.Data); err != nil {
			return fmt.Errorf("apkg: writing media blob %q (%s): %w", m.Filename, m.SHA256, err)
		}
		if err := q.CreateMediaBlob(ctx, db.CreateMediaBlobParams{
			Sha256:    m.SHA256,
			SizeBytes: m.SizeBytes,
			Mime:      detectMediaMime(m.Filename, m.Data),
		}); err != nil {
			return fmt.Errorf("apkg: recording media blob %q (%s): %w", m.Filename, m.SHA256, err)
		}
		for _, deckID := range deckIDs {
			if err := q.CreateMediaRef(ctx, db.CreateMediaRefParams{
				DeckID:   deckID,
				Filename: m.Filename,
				Sha256:   m.SHA256,
			}); err != nil {
				return fmt.Errorf("apkg: recording media ref %q (%s): %w", m.Filename, m.SHA256, err)
			}
		}
		result.MediaImported++
	}
	return nil
}

// importDecks creates or reuses each deck by (owner, name). A filtered deck is never created --
// no card is ever filed in one (IrCard.DeckAnkiID is always the home deck).
func importDecks(ctx context.Context, tx pgx.Tx, q *db.Queries, ownerID pgtype.UUID, decks []IrDeck, result *ImportResult) (map[int64]pgtype.UUID, error) {
	deckByAnkiID := make(map[int64]pgtype.UUID, len(decks))
	for _, d := range decks {
		if d.IsFiltered {
			result.Warnings = append(result.Warnings, fmt.Sprintf("deck %q is a filtered deck and was not created; its cards are filed under their home deck", d.Name))
			continue
		}

		ankiID := pgtype.Int8{Int64: d.AnkiID, Valid: true}

		existing, err := q.GetDeckByOwnerAndName(ctx, db.GetDeckByOwnerAndNameParams{OwnerID: ownerID, Name: d.Name})
		if errors.Is(err, pgx.ErrNoRows) {
			created, err := db.CreateDeckWithAccess(ctx, tx, ownerID, d.Name, d.Description)
			if err != nil {
				return nil, fmt.Errorf("apkg: creating deck %q: %w", d.Name, err)
			}
			if _, err := q.SetDeckAnkiID(ctx, db.SetDeckAnkiIDParams{DeckID: created.ID, AnkiID: ankiID}); err != nil {
				return nil, fmt.Errorf("apkg: setting anki_id on deck %q: %w", d.Name, err)
			}
			deckByAnkiID[d.AnkiID] = created.ID
			result.DecksCreated++
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("apkg: looking up deck %q: %w", d.Name, err)
		}

		if _, err := q.GetDeckForContentEdit(ctx, db.GetDeckForContentEditParams{UserID: ownerID, DeckID: existing.ID}); err != nil {
			return nil, fmt.Errorf("apkg: owner lacks edit access to their own deck %q: %w", d.Name, err)
		}
		if _, err := q.SetDeckAnkiID(ctx, db.SetDeckAnkiIDParams{DeckID: existing.ID, AnkiID: ankiID}); err != nil {
			return nil, fmt.Errorf("apkg: setting anki_id on deck %q: %w", d.Name, err)
		}
		deckByAnkiID[d.AnkiID] = existing.ID
		result.DecksReused++
	}
	return deckByAnkiID, nil
}

// importedNoteType is what importNoteTypes resolved for one of the package's note types: the row
// it created or reused, that row's templates keyed by ordinal, and whether it is a cloze type --
// which files every card under template ordinal 0 whatever the card's own ordinal says.
type importedNoteType struct {
	ID        pgtype.UUID
	Templates map[int32]pgtype.UUID
	IsCloze   bool
}

// importNoteTypes creates or reuses each note type by (owner, name). Reuse requires the same
// field count -- notes.fields is a positional array indexed by fields.ordinal, so importing into
// a note type of a different width renders every field into the wrong slot.
func importNoteTypes(ctx context.Context, q *db.Queries, ownerID pgtype.UUID, noteTypes []IrNoteType, result *ImportResult) (map[int64]importedNoteType, error) {
	noteTypeByAnkiID := make(map[int64]importedNoteType, len(noteTypes))

	for _, nt := range noteTypes {
		ankiID := pgtype.Int8{Int64: nt.AnkiID, Valid: true}

		existing, err := q.GetNoteTypeByOwnerAndName(ctx, db.GetNoteTypeByOwnerAndNameParams{OwnerID: ownerID, Name: nt.Name})
		if errors.Is(err, pgx.ErrNoRows) {
			created, err := q.CreateImportedNoteType(ctx, db.CreateImportedNoteTypeParams{
				OwnerID:      ownerID,
				Name:         nt.Name,
				Css:          nt.CSS,
				IsCloze:      nt.IsCloze,
				SortFieldIdx: nt.SortFieldIdx,
				AnkiID:       ankiID,
			})
			if err != nil {
				return nil, fmt.Errorf("apkg: creating note type %q: %w", nt.Name, err)
			}
			for _, f := range nt.Fields {
				if _, err := q.CreateImportedField(ctx, db.CreateImportedFieldParams{
					NoteTypeID: created.ID,
					Ordinal:    f.Ordinal,
					Name:       f.Name,
					Font:       f.Font,
					Size:       f.Size,
					IsRtl:      f.IsRTL,
					Sticky:     f.Sticky,
				}); err != nil {
					return nil, fmt.Errorf("apkg: creating field %q of note type %q: %w", f.Name, nt.Name, err)
				}
			}
			templates := make(map[int32]pgtype.UUID, len(nt.Templates))
			for _, t := range nt.Templates {
				createdT, err := q.CreateImportedTemplate(ctx, db.CreateImportedTemplateParams{
					NoteTypeID:  created.ID,
					Ordinal:     t.Ordinal,
					Name:        t.Name,
					Qfmt:        t.Qfmt,
					Afmt:        t.Afmt,
					BrowserQfmt: t.BrowserQfmt,
					BrowserAfmt: t.BrowserAfmt,
				})
				if err != nil {
					return nil, fmt.Errorf("apkg: creating template %q of note type %q: %w", t.Name, nt.Name, err)
				}
				templates[t.Ordinal] = createdT.ID
			}
			noteTypeByAnkiID[nt.AnkiID] = importedNoteType{ID: created.ID, Templates: templates, IsCloze: nt.IsCloze}
			result.NoteTypesCreated++
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("apkg: looking up note type %q: %w", nt.Name, err)
		}

		existingFields, err := q.ListFieldsForNoteType(ctx, existing.ID)
		if err != nil {
			return nil, fmt.Errorf("apkg: listing fields of note type %q: %w", nt.Name, err)
		}
		if len(existingFields) != len(nt.Fields) {
			return nil, fmt.Errorf("apkg: note type %q: %w", nt.Name, ErrNoteTypeMismatch)
		}
		existingTemplates, err := q.ListTemplatesForNoteType(ctx, existing.ID)
		if err != nil {
			return nil, fmt.Errorf("apkg: listing templates of note type %q: %w", nt.Name, err)
		}
		templates := make(map[int32]pgtype.UUID, len(existingTemplates))
		for _, t := range existingTemplates {
			templates[t.Ordinal] = t.ID
		}
		noteTypeByAnkiID[nt.AnkiID] = importedNoteType{ID: existing.ID, Templates: templates, IsCloze: existing.IsCloze}
		result.NoteTypesReused++
	}
	return noteTypeByAnkiID, nil
}

// importNotes creates or updates each note by (owner, guid). A re-import never moves deck_id --
// a note the user has since filed elsewhere must stay there.
func importNotes(ctx context.Context, q *db.Queries, ownerID pgtype.UUID, notes []IrNote, deckByAnkiID map[int64]pgtype.UUID, noteTypeByAnkiID map[int64]importedNoteType, result *ImportResult) (map[int64]pgtype.UUID, error) {
	noteByAnkiID := make(map[int64]pgtype.UUID, len(notes))
	for _, n := range notes {
		nt, ok := noteTypeByAnkiID[n.NoteTypeAnkiID]
		if !ok {
			result.Warnings = append(result.Warnings, fmt.Sprintf("note %q: note type did not resolve; skipped", n.Guid))
			continue
		}
		deckID, ok := deckByAnkiID[n.HomeDeckAnkiID]
		if !ok {
			result.Warnings = append(result.Warnings, fmt.Sprintf("note %q: home deck did not resolve; skipped", n.Guid))
			continue
		}

		fieldsJSON, err := json.Marshal(n.Fields)
		if err != nil {
			return nil, fmt.Errorf("apkg: marshalling fields of note %q: %w", n.Guid, err)
		}
		ankiID := pgtype.Int8{Int64: n.AnkiID, Valid: true}

		existing, err := q.GetNoteByOwnerAndGuid(ctx, db.GetNoteByOwnerAndGuidParams{OwnerID: ownerID, Guid: n.Guid})
		if errors.Is(err, pgx.ErrNoRows) {
			created, err := q.CreateImportedNote(ctx, db.CreateImportedNoteParams{
				Guid:       n.Guid,
				UserID:     ownerID,
				NoteTypeID: nt.ID,
				DeckID:     deckID,
				Fields:     fieldsJSON,
				Tags:       n.Tags,
				Checksum:   n.Checksum,
				CreatedAt:  pgtype.Timestamptz{Time: n.Created, Valid: true},
				ModifiedAt: pgtype.Timestamptz{Time: n.Modified, Valid: true},
				AnkiID:     ankiID,
			})
			if err != nil {
				return nil, fmt.Errorf("apkg: creating note %q: %w", n.Guid, err)
			}
			noteByAnkiID[n.AnkiID] = created.ID
			result.NotesInserted++
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("apkg: looking up note %q: %w", n.Guid, err)
		}

		if _, err := q.UpdateImportedNote(ctx, db.UpdateImportedNoteParams{
			Fields:     fieldsJSON,
			Tags:       n.Tags,
			Checksum:   n.Checksum,
			NoteTypeID: nt.ID,
			ModifiedAt: pgtype.Timestamptz{Time: n.Modified, Valid: true},
			AnkiID:     ankiID,
			NoteID:     existing.ID,
			UserID:     ownerID,
		}); err != nil {
			return nil, fmt.Errorf("apkg: updating note %q: %w", n.Guid, err)
		}
		noteByAnkiID[n.AnkiID] = existing.ID
		result.NotesUpdated++
	}
	return noteByAnkiID, nil
}

// importCards upserts each card, filing deck_id from the card's OWN home deck (architecture.md
// §20), never the note's. ON CONFLICT (note_id, ordinal) keeps the existing card id and, with it,
// its user_card_state and review_log history.
// importedCards is what importCards resolved: the database id and the deck of every card it
// wrote, keyed by the card's Anki id, plus the per-deck tally ImportResult.Decks reports.
type importedCards struct {
	IDByAnkiID   map[int64]pgtype.UUID
	DeckByAnkiID map[int64]pgtype.UUID
	CountByDeck  map[pgtype.UUID]int
}

func importCards(ctx context.Context, q *db.Queries, col *IrCollection, noteByAnkiID map[int64]pgtype.UUID, noteTypeByAnkiID map[int64]importedNoteType, deckByAnkiID map[int64]pgtype.UUID, result *ImportResult) (importedCards, error) {
	noteTypeOf := make(map[int64]importedNoteType, len(col.Notes))
	homeDeckOf := make(map[int64]int64, len(col.Notes))
	for _, n := range col.Notes {
		noteTypeOf[n.AnkiID] = noteTypeByAnkiID[n.NoteTypeAnkiID]
		homeDeckOf[n.AnkiID] = n.HomeDeckAnkiID
	}

	out := importedCards{
		IDByAnkiID:   make(map[int64]pgtype.UUID, len(col.Cards)),
		DeckByAnkiID: make(map[int64]pgtype.UUID, len(col.Cards)),
		CountByDeck:  make(map[pgtype.UUID]int, len(deckByAnkiID)),
	}
	for _, c := range col.Cards {
		noteID, ok := noteByAnkiID[c.NoteAnkiID]
		if !ok {
			result.Warnings = append(result.Warnings, fmt.Sprintf("card (anki_id %d): note did not resolve; skipped", c.AnkiID))
			continue
		}
		nt := noteTypeOf[c.NoteAnkiID]

		var templateID pgtype.UUID
		if nt.IsCloze {
			id, ok := nt.Templates[0]
			if !ok {
				result.Warnings = append(result.Warnings, fmt.Sprintf("card (anki_id %d): cloze note type has no template 0; skipped", c.AnkiID))
				continue
			}
			templateID = id
		} else {
			id, ok := nt.Templates[c.Ordinal]
			if !ok {
				result.Warnings = append(result.Warnings, fmt.Sprintf("card (anki_id %d): no template at ordinal %d; skipped", c.AnkiID, c.Ordinal))
				continue
			}
			templateID = id
		}

		deckID, ok := deckByAnkiID[c.DeckAnkiID]
		if !ok {
			// Fall back to the note's home deck only when the card's own deck id does not
			// resolve (a package referencing a deck it does not define).
			deckID, ok = deckByAnkiID[homeDeckOf[c.NoteAnkiID]]
			if !ok {
				result.Warnings = append(result.Warnings, fmt.Sprintf("card (anki_id %d): neither its own deck nor its note's home deck resolved; skipped", c.AnkiID))
				continue
			}
			result.Warnings = append(result.Warnings, fmt.Sprintf("card (anki_id %d): its own deck (anki_id %d) did not resolve; filed under its note's home deck instead", c.AnkiID, c.DeckAnkiID))
		}

		var importDuePosition pgtype.Int4
		if c.Due.Kind == DuePosition {
			importDuePosition = pgtype.Int4{Int32: c.Due.Position, Valid: true}
		}

		created, err := q.UpsertImportedCard(ctx, db.UpsertImportedCardParams{
			NoteID:            noteID,
			TemplateID:        templateID,
			Ordinal:           c.Ordinal,
			DeckID:            deckID,
			AnkiID:            pgtype.Int8{Int64: c.AnkiID, Valid: true},
			ImportDuePosition: importDuePosition,
		})
		if err != nil {
			return importedCards{}, fmt.Errorf("apkg: upserting card (anki_id %d): %w", c.AnkiID, err)
		}
		out.IDByAnkiID[c.AnkiID] = created.ID
		out.DeckByAnkiID[c.AnkiID] = deckID
		out.CountByDeck[deckID]++
		result.CardsUpserted++
		if c.Queue == ankiQueueSuspended && created.Created {
			result.SuspendedCards++
		}
	}
	return out, nil
}

// review_log.state_before values, matching go-fsrs's State enum (docs/schema.md).
const (
	reviewStateLearning   int16 = 1
	reviewStateReview     int16 = 2
	reviewStateRelearning int16 = 3
)

// reviewKindToState maps revlog.type onto review_log.state_before: 0 learning -> Learning,
// 1 review -> Review, 2 relearning -> Relearning, 3 cram -> Review (closest existing state;
// review_kind itself carries 3 verbatim, per docs/plans/58-apkg-import.md §10.4).
func reviewKindToState(kind int16) int16 {
	switch kind {
	case 0:
		return reviewStateLearning
	case 2:
		return reviewStateRelearning
	default: // 1 (review), 3 (cram)
		return reviewStateReview
	}
}

// importReviews inserts each review_log row and replays the affected card's history through the
// scheduler -- apkg-format.md's preferred warm-start over seeding from a snapshot. Returns which
// cards received at least one review, so seedCardStates knows which ones to skip.
func importReviews(ctx context.Context, tx pgx.Tx, q *db.Queries, ownerID pgtype.UUID, reviews []IrReview, irCards []IrCard, cards importedCards, now time.Time, result *ImportResult) (map[int64]bool, error) {
	// Grouped in first-appearance order rather than iterated as a map: ImportResult.Warnings is
	// shown to the importing user, and map iteration is randomised per process, so the same
	// package would otherwise report its warnings in a different order every run.
	order := make([]int64, 0, len(reviews))
	byCard := make(map[int64][]IrReview, len(reviews))
	for _, r := range reviews {
		if _, seen := byCard[r.CardAnkiID]; !seen {
			order = append(order, r.CardAnkiID)
		}
		byCard[r.CardAnkiID] = append(byCard[r.CardAnkiID], r)
	}

	flags := make(map[int64]int16)
	for _, c := range irCards {
		if c.Flag != 0 {
			flags[c.AnkiID] = c.Flag
		}
	}

	cardIDs := make([]pgtype.UUID, 0, len(order))
	for _, cardAnkiID := range order {
		if id, ok := cards.IDByAnkiID[cardAnkiID]; ok {
			cardIDs = append(cardIDs, id)
		}
	}
	loggedRows, err := q.ListReviewsForImport(ctx, db.ListReviewsForImportParams{UserID: ownerID, CardIds: cardIDs})
	if err != nil {
		return nil, fmt.Errorf("apkg: listing reviews already logged: %w", err)
	}
	logged := make(map[pgtype.UUID][]db.ListReviewsForImportRow)
	for _, l := range loggedRows {
		logged[l.CardID] = append(logged[l.CardID], l)
	}
	runs := reviewIDRuns(reviews)

	cardHasReviews := make(map[int64]bool, len(byCard))
	paramsCache := review.NewParamsCache()

	for _, cardAnkiID := range order {
		cardID, ok := cards.IDByAnkiID[cardAnkiID]
		if !ok {
			result.Warnings = append(result.Warnings, fmt.Sprintf("review log for card (anki_id %d): card did not resolve; skipped", cardAnkiID))
			continue
		}

		for _, r := range unloggedReviews(byCard[cardAnkiID], logged[cardID], runs) {
			n, err := q.InsertImportedReviewLog(ctx, db.InsertImportedReviewLogParams{
				UserID:              ownerID,
				CardID:              cardID,
				Rating:              r.Rating,
				ReviewedAt:          pgtype.Timestamptz{Time: r.ReviewedAt, Valid: true},
				DurationMs:          durationMsParam(r.DurationMs),
				StateBefore:         reviewKindToState(r.Kind),
				LearningStepsBefore: 0,
				ElapsedDaysBefore:   0,
				ScheduledDaysAfter:  max(0, clampInt32(r.IntervalSeconds/secondsPerDay)),
				ReviewKind:          r.Kind,
				AnkiID:              pgtype.Int8{Int64: r.AnkiID, Valid: true},
			})
			if err != nil {
				return nil, fmt.Errorf("apkg: inserting review log row (anki_id %d): %w", r.AnkiID, err)
			}
			result.ReviewsInserted += int(n)
		}

		// The card's deck is what importCards just filed it under: UpsertImportedCard's
		// ON CONFLICT sets deck_id = EXCLUDED.deck_id, so re-reading the row cannot disagree.
		params, err := paramsCache.Get(ctx, q, ownerID, cards.DeckByAnkiID[cardAnkiID])
		if err != nil {
			return nil, fmt.Errorf("apkg: resolving fsrs params for card (anki_id %d): %w", cardAnkiID, err)
		}
		// Before the replay, which leaves flag alone (#356): a card new to this user gets it from the
		// package, and one they already have progress on keeps its own (DO NOTHING). The replay
		// overwrites everything else in this row.
		if flag, ok := flags[cardAnkiID]; ok {
			if _, err := q.SeedImportedUserCardState(ctx, db.SeedImportedUserCardStateParams{
				UserID: ownerID, CardID: cardID, Due: pgtype.Timestamptz{Time: now, Valid: true},
				Flag: flag,
			}); err != nil {
				return nil, fmt.Errorf("apkg: seeding flag for card (anki_id %d): %w", cardAnkiID, err)
			}
		}
		if _, err := review.ReplayCard(ctx, tx, params, ownerID, cardID); err != nil {
			return nil, fmt.Errorf("apkg: replaying review history for card (anki_id %d): %w", cardAnkiID, err)
		}
		result.CardStatesReplayed++
		cardHasReviews[cardAnkiID] = true
	}
	return cardHasReviews, nil
}

// reviewIDRuns maps each review id to the earliest instant it can have been moved from. Export moves a
// review whose id is taken up to the next free one (uniqueAnkiIDs), so that is the start of the unbroken
// run of ids it ends. Another app may have dropped some of those ids since, so it is at least 100 ms:
// nobody gives a card the same rating twice in that time.
func reviewIDRuns(reviews []IrReview) map[int64]int64 {
	ids := make([]int64, len(reviews))
	for i, r := range reviews {
		ids[i] = r.AnkiID
	}
	slices.Sort(ids)
	runs := make(map[int64]int64, len(ids))
	for _, id := range ids {
		start, ok := runs[id-1]
		if !ok {
			start = id
		}
		runs[id] = start
	}
	for id, start := range runs {
		runs[id] = min(start, id-100)
	}
	return runs
}

// unloggedReviews returns one card's reviews that logged, its reviews already in review_log, doesn't have.
// The dedup key (user, card, anki_id) misses two that a user's own export holds: one made in DeckShare,
// which has no anki_id, and one whose id export moved. Logging either again would be permanently wrong
// training data (CLAUDE.md §2.5), and so would dropping a real one, so each logged review accounts for at
// most one arriving review with its rating. logged is in time order.
func unloggedReviews(reviews []IrReview, logged []db.ListReviewsForImportRow, runs map[int64]int64) []IrReview {
	if len(logged) == 0 {
		return reviews
	}
	used := make([]bool, len(logged))
	byAnkiID := make(map[int64]int, len(logged))
	byRating := map[int16][]int{}
	for i, l := range logged {
		if l.AnkiID.Valid {
			byAnkiID[l.AnkiID.Int64] = i
		}
		byRating[l.Rating] = append(byRating[l.Rating], i)
	}
	at := func(i int) int64 { return logged[i].ReviewedAt.Time.UnixMilli() }

	var out []IrReview
	for _, r := range slices.SortedStableFunc(slices.Values(reviews), func(a, b IrReview) int { return cmp.Compare(a.AnkiID, b.AnkiID) }) {
		if i, ok := byAnkiID[r.AnkiID]; ok {
			used[i] = true
			continue
		}
		left := byRating[r.Rating]
		for len(left) > 0 && (used[left[0]] || at(left[0]) < runs[r.AnkiID]) {
			left = left[1:]
		}
		if len(left) > 0 && at(left[0]) <= r.AnkiID {
			left = left[1:]
		} else {
			out = append(out, r)
		}
		byRating[r.Rating] = left
	}
	return out
}

func durationMsParam(ms int32) pgtype.Int4 {
	if ms <= 0 {
		return pgtype.Int4{}
	}
	return pgtype.Int4{Int32: ms, Valid: true}
}

// seedDeckRetention derives one representative desired retention per deck from the cards being
// imported and seeds it into user_fsrs_params, so review.EffectiveParams resolves the source
// collection's retention target for every card in the deck -- not just the zero-review cards
// seedCardStates writes directly, but also cards replayed through importReviews. A deck's
// cards.data.dr can differ card to card (Anki restamps it whenever the deck's retention setting
// changes), so the majority value wins, ties broken by first-seen order for determinism.
// SeedDeckFsrsRetention does nothing on conflict, so a re-import never clobbers a retention the
// user has since changed via /settings. Must run before importReviews, since ReplayCard resolves
// retention through EffectiveParams as it goes.
func seedDeckRetention(ctx context.Context, q *db.Queries, ownerID pgtype.UUID, irCards []IrCard, cards importedCards, result *ImportResult) error {
	// A deck's cards.data.dr rarely carries more than a handful of distinct values (one, almost
	// always -- a handful only after a mid-collection retention change), so a linear scan-and-
	// increment per card is simpler than a map and just as cheap at that cardinality.
	type retentionTally struct {
		value float64
		count int
	}
	var deckOrder []pgtype.UUID
	tallies := make(map[pgtype.UUID][]retentionTally)

	for _, c := range irCards {
		if c.FSRS == nil || c.FSRS.DesiredRetention == 0 {
			continue
		}
		deckID, ok := cards.DeckByAnkiID[c.AnkiID]
		if !ok {
			continue
		}
		t, ok := tallies[deckID]
		if !ok {
			deckOrder = append(deckOrder, deckID)
		}
		found := false
		for i := range t {
			if t[i].value == c.FSRS.DesiredRetention {
				t[i].count++
				found = true
				break
			}
		}
		if !found {
			t = append(t, retentionTally{value: c.FSRS.DesiredRetention, count: 1})
		}
		tallies[deckID] = t
	}

	for _, deckID := range deckOrder {
		bestTally := tallies[deckID][0]
		for _, cand := range tallies[deckID][1:] {
			if cand.count > bestTally.count {
				bestTally = cand
			}
		}
		best := bestTally.value

		params, err := fsrs.NewDefaultParams(best)
		if err != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("deck (id %s): imported desired retention %v is out of range; kept the existing default", deckID.String(), best))
			continue
		}

		if err := q.SeedDeckFsrsRetention(ctx, db.SeedDeckFsrsRetentionParams{
			UserID:           ownerID,
			DeckID:           deckID,
			FsrsVersion:      int16(params.Version()), //nolint:gosec // G115: Version() is a validated FSRS version (4-6)
			DesiredRetention: best,
		}); err != nil {
			return fmt.Errorf("apkg: seeding desired retention for deck (id %s): %w", deckID.String(), err)
		}
	}
	return nil
}

// seedCardStates writes user_card_state for a card that carries scheduling state but has zero
// imported reviews; importReviews writes the rest. ir.Factor is never written anywhere -- SM-2 ease is meaningless under FSRS.
func seedCardStates(ctx context.Context, q *db.Queries, ownerID pgtype.UUID, cards []IrCard, cardByAnkiID map[int64]pgtype.UUID, cardHasReviews map[int64]bool, now time.Time, result *ImportResult) error {
	for _, c := range cards {
		if cardHasReviews[c.AnkiID] {
			continue
		}
		cardID, ok := cardByAnkiID[c.AnkiID]
		if !ok {
			continue
		}
		hasState := c.FSRS != nil || c.Type != ankiTypeNew || c.Flag != 0
		if !hasState {
			continue
		}
		// user_card_state.state is CHECKed 0..3, the same range as Anki's cards.type. Outside it
		// the seed would fail the whole import or, narrowed to int16, wrap into a real state.
		if c.Type < ankiTypeNew || c.Type > ankiTypeRelearning {
			result.Warnings = append(result.Warnings, fmt.Sprintf("card (anki_id %d): out-of-range type %d; imported as new", c.AnkiID, c.Type))
			continue
		}

		due := now
		var lastReview pgtype.Timestamptz
		if c.Due.Kind == DueAt {
			due = c.Due.At
			if c.IntervalSeconds > 0 {
				lastReview = pgtype.Timestamptz{Time: due.Add(-time.Duration(c.IntervalSeconds) * time.Second), Valid: true}
			}
		}

		var stability, difficulty float64
		if c.FSRS != nil {
			stability = c.FSRS.Stability
			difficulty = c.FSRS.Difficulty
		}

		n, err := q.SeedImportedUserCardState(ctx, db.SeedImportedUserCardStateParams{
			UserID:        ownerID,
			CardID:        cardID,
			Due:           pgtype.Timestamptz{Time: due, Valid: true},
			Stability:     stability,
			Difficulty:    difficulty,
			State:         int16(c.Type), //nolint:gosec // G115: range-checked to 0..3 above
			Reps:          c.Reps,
			Lapses:        c.Lapses,
			ElapsedDays:   0,
			ScheduledDays: max(0, clampInt32(c.IntervalSeconds/secondsPerDay)),
			LearningSteps: 0,
			LastReview:    lastReview,
			Flag:          c.Flag,
		})
		if err != nil {
			return fmt.Errorf("apkg: seeding user_card_state for card (anki_id %d): %w", c.AnkiID, err)
		}
		result.CardStatesSeeded += int(n)
	}
	return nil
}

package db

import (
	"context"
	"crypto/sha1" //nolint:gosec // Anki csum compatibility, not a security use of SHA-1
	"encoding/binary"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/render"
)

var htmlTagRe = regexp.MustCompile(`<[^>]*>`)

// ComputeNoteChecksum is Anki's own csum algorithm: truncated SHA-1 of a note's first field with
// HTML tags stripped. Shared by internal/http/notes.go's validateNoteFields (ordinary note
// create/edit) and UpdateNoteType's bulk recompute (#89, when a field remap changes which field is
// now first).
func ComputeNoteChecksum(firstField string) int64 {
	stripped := htmlTagRe.ReplaceAllString(firstField, "")
	sum := sha1.Sum([]byte(stripped)) //nolint:gosec // Anki csum compatibility, not a security use of SHA-1
	return int64(binary.BigEndian.Uint32(sum[:4]))
}

// CreateNoteWithCards creates a note and generates its cards in one transaction. Must be called
// inside a transaction it does not own; the caller commits.
func CreateNoteWithCards(ctx context.Context, tx pgx.Tx, arg CreateNoteParams, desired []DesiredCard) (Note, error) {
	q := New(tx)
	note, err := q.CreateNote(ctx, arg)
	if err != nil {
		return Note{}, err
	}
	if err := SyncNoteCards(ctx, tx, note.ID, note.DeckID, desired); err != nil {
		return Note{}, err
	}
	return note, nil
}

// NewNote is one note for CreateNotesWithCards, and the cards it should have.
type NewNote struct {
	Params  CreateNoteParams
	Desired []DesiredCard
}

// CreateNotesWithCards is CreateNoteWithCards for many notes in two round trips: one batch of
// notes, then one of their cards (#221). It queues the same generated SQL, so authorisation and
// queue positions follow the same rules. Must be called inside a transaction it does not own; on
// any error the caller rolls back, as earlier notes may already be written.
func CreateNotesWithCards(ctx context.Context, tx pgx.Tx, notes []NewNote) error {
	// Argument order in both batches is the generated CreateNote/CreateCard's.
	created := make([]Note, len(notes))
	var noteBatch pgx.Batch
	for i, n := range notes {
		if len(n.Desired) == 0 {
			return ErrNoCards // nothing is sent yet
		}
		p := n.Params
		noteBatch.Queue(createNote, p.Guid, p.Fields, p.Tags, p.Checksum, p.UserID, p.NoteTypeID, p.DeckID).
			Query(func(rows pgx.Rows) error {
				var err error
				created[i], err = pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Note])
				return err
			})
	}
	if err := tx.SendBatch(ctx, &noteBatch).Close(); err != nil {
		return err
	}

	// CreateCard hands out queue positions in call order (#240): notes as given, then ordinals. As in
	// SyncNoteCards, the last template wins an ordinal two of them share.
	var cardBatch pgx.Batch
	for i, n := range notes {
		templateByOrdinal := make(map[int32]pgtype.UUID, len(n.Desired))
		for _, d := range n.Desired {
			templateByOrdinal[d.Ordinal] = d.TemplateID
		}
		for _, ord := range slices.Sorted(maps.Keys(templateByOrdinal)) {
			cardBatch.Queue(createCard, created[i].ID, templateByOrdinal[ord], ord, created[i].DeckID)
		}
	}
	return tx.SendBatch(ctx, &cardBatch).Close()
}

// UpdateNoteWithCards locks the note (authorising the caller), updates its content -- including
// its note type, e.g. for a #138 note-type change -- and syncs its cards to desired. Must be
// called inside a transaction it does not own; the caller commits. Returns pgx.ErrNoRows if the
// note is absent, invisible, or the caller lacks can_edit_content.
func UpdateNoteWithCards(ctx context.Context, tx pgx.Tx, userID, noteID, noteTypeID pgtype.UUID, fields []byte, tags []string, checksum int64, desired []DesiredCard) error {
	q := New(tx)
	note, err := q.LockNoteForContentEdit(ctx, LockNoteForContentEditParams{
		UserID: userID,
		NoteID: noteID,
	})
	if err != nil {
		return err
	}
	if _, err := q.UpdateNoteContent(ctx, UpdateNoteContentParams{
		Fields:     fields,
		Tags:       tags,
		Checksum:   checksum,
		NoteTypeID: noteTypeID,
		NoteID:     noteID,
	}); err != nil {
		return err
	}
	return SyncNoteCards(ctx, tx, noteID, note.DeckID, desired)
}

// MoveNote changes a note's deck, re-syncing owner_id to the target deck's owner and moving any
// of the note's cards that were filed in its old home deck along with it, plus refs for the media
// it uses. Must be called inside a transaction it does not own; the caller commits. Returns
// pgx.ErrNoRows when the caller lacks can_view + can_edit_content on either the source or the
// target deck -- the two cases are deliberately indistinguishable.
func MoveNote(ctx context.Context, tx pgx.Tx, userID, noteID, targetDeckID pgtype.UUID) error {
	q := New(tx)
	note, err := q.LockNoteForContentEdit(ctx, LockNoteForContentEditParams{
		UserID: userID,
		NoteID: noteID,
	})
	if err != nil {
		return err
	}
	sourceDeckID := note.DeckID

	n, err := q.MoveNoteToDeck(ctx, MoveNoteToDeckParams{
		NoteID:       noteID,
		TargetDeckID: targetDeckID,
		UserID:       userID,
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return pgx.ErrNoRows
	}

	if _, err := q.MoveNoteCardsFromDeck(ctx, MoveNoteCardsFromDeckParams{
		TargetDeckID: targetDeckID,
		NoteID:       noteID,
		SourceDeckID: sourceDeckID,
	}); err != nil {
		return err
	}
	return copyNoteMediaRefs(ctx, q, note, targetDeckID)
}

// copyNoteMediaRefs gives targetDeckID a media_refs row for each file note's fields, templates or
// stylesheet reference. Media resolves per deck, so without this a moved note's images break. note is the row
// as it was before the move: its DeckID is the source deck.
func copyNoteMediaRefs(ctx context.Context, q *Queries, note Note, targetDeckID pgtype.UUID) error {
	var values []string
	if err := json.Unmarshal(note.Fields, &values); err != nil {
		return fmt.Errorf("db: unmarshal fields of note %s: %w", note.ID.String(), err)
	}
	fieldRows, err := q.ListFieldsForNoteType(ctx, note.NoteTypeID)
	if err != nil {
		return err
	}
	templateRows, err := q.ListTemplatesForNoteType(ctx, note.NoteTypeID)
	if err != nil {
		return err
	}

	noteType, err := q.GetNoteType(ctx, note.NoteTypeID)
	if err != nil {
		return err
	}

	fields := make([]render.Field, len(values))
	for i, v := range values {
		fields[i].Value = v
		if i < len(fieldRows) {
			fields[i].Name = fieldRows[i].Name
		}
	}
	templates := make([]render.Template, 0, 2*len(templateRows))
	for _, t := range templateRows {
		templates = append(templates, render.Template{Qfmt: t.Qfmt, Afmt: t.Afmt},
			render.Template{Qfmt: t.BrowserQfmt, Afmt: t.BrowserAfmt})
	}
	return q.CopyMediaRefs(ctx, CopyMediaRefsParams{
		TargetDeckID: targetDeckID,
		SourceDeckID: note.DeckID,
		Filenames:    append(render.MediaFilenames(fields, templates), render.MediaNamesIn(noteType.Css)...),
	})
}

package http

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/auth"
	"github.com/Jolls/deckshare/internal/db"
	noterender "github.com/Jolls/deckshare/internal/render"
	"github.com/Jolls/deckshare/internal/review"
)

var errNoClozeMarkers = errors.New("a cloze note must contain at least one {{c1::...}} marker")

// notesPageSize is the deck-detail notes list's page size (#90). One page comfortably covers the
// vast majority of decks; #238's 500-card classroom deck is the case pagination exists for.
const notesPageSize = 200

// maxBulkSelection bounds a bulk-edit request (#241): the selection UI only ever offers checkboxes
// for the current page, so this can never legitimately be exceeded -- it exists to reject a
// hand-crafted request rather than to trim one, matching the #231-flagged risk of an unbounded
// id = ANY($1).
const maxBulkSelection = notesPageSize

// noteCursor is the opaque keyset position over ListNotesInDeck's (sort_key, id) teaching order.
// AtStart, not a sentinel value in sortKey/id, marks the beginning of the list (mirrors
// review.Cursor's own AtStart field, internal/review/types.go) -- sortKey/id are meaningless
// when AtStart is true, so there is no numeric range to reason about being "below every real
// value" and no risk of a real row ever colliding with the start-of-list position.
type noteCursor struct {
	atStart bool
	sortKey int64
	id      pgtype.UUID
}

var noteCursorAtStart = noteCursor{atStart: true}

// encodeNoteCursor renders c as an opaque string safe to round-trip through a URL query
// parameter. The start-of-list cursor encodes as "" so the first page needs no query param.
func encodeNoteCursor(c noteCursor) string {
	if c.atStart {
		return ""
	}
	raw := strconv.FormatInt(c.sortKey, 10) + ":" + c.id.String()
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

// decodeNoteCursor parses a string produced by encodeNoteCursor. "" decodes to the start-of-list
// cursor. ok is false for a malformed cursor -- callers should answer 400 rather than guess.
func decodeNoteCursor(s string) (c noteCursor, ok bool) {
	if s == "" {
		return noteCursorAtStart, true
	}
	rawBytes, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return noteCursor{}, false
	}
	sortKeyPart, idPart, found := strings.Cut(string(rawBytes), ":")
	if !found {
		return noteCursor{}, false
	}
	sortKey, err := strconv.ParseInt(sortKeyPart, 10, 64)
	if err != nil {
		return noteCursor{}, false
	}
	var id pgtype.UUID
	if err := id.Scan(idPart); err != nil {
		return noteCursor{}, false
	}
	return noteCursor{sortKey: sortKey, id: id}, true
}

func registerNoteRoutes(mux *http.ServeMux, store db.Beginner, pages map[string]*template.Template, now func() time.Time) {
	mux.Handle("GET /decks/{deckId}/notes/new", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())
		deckID, ok := pathUUID(r, "deckId")
		if !ok {
			notFoundPage(w, pages, user)
			return
		}
		q := db.New(store)
		deck, err := q.GetDeckForContentEdit(r.Context(), db.GetDeckForContentEditParams{UserID: user.ID, DeckID: deckID})
		if handleQueryErrPage(w, r, pages, user, err) {
			return
		}

		noteTypeIDStr := r.URL.Query().Get("note_type_id")
		if noteTypeIDStr == "" {
			noteTypes, err := q.ListNoteTypesForNoteForm(r.Context(), db.ListNoteTypesForNoteFormParams{DeckID: deckID, UserID: user.ID})
			if err != nil {
				serverError(w, r, err)
				return
			}
			render(w, pages["note_form"], http.StatusOK, map[string]any{
				"User": user, "Deck": deck, "NoteTypes": noteTypes, "PickNoteType": true,
			})
			return
		}
		var noteTypeID pgtype.UUID
		if err := noteTypeID.Scan(noteTypeIDStr); err != nil {
			notFoundPage(w, pages, user)
			return
		}
		nt, err := q.GetNoteTypeForRead(r.Context(), db.GetNoteTypeForReadParams{ID: noteTypeID, UserID: user.ID})
		if handleQueryErrPage(w, r, pages, user, err) {
			return
		}
		fields, err := q.ListFieldsForNoteType(r.Context(), noteTypeID)
		if err != nil {
			serverError(w, r, err)
			return
		}
		render(w, pages["note_form"], http.StatusOK, map[string]any{
			"User": user, "Deck": deck, "NoteType": nt, "Fields": fields, "IsNew": true,
		})
	})))

	mux.Handle("POST /decks/{deckId}/notes", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())
		deckID, ok := pathUUID(r, "deckId")
		if !ok {
			notFoundPage(w, pages, user)
			return
		}
		if !parseForm(w, r) {
			return
		}
		var noteTypeID pgtype.UUID
		if err := noteTypeID.Scan(r.PostForm.Get("note_type_id")); err != nil {
			badRequest(w)
			return
		}

		q := db.New(store)
		nt, err := q.GetNoteTypeForRead(r.Context(), db.GetNoteTypeForReadParams{ID: noteTypeID, UserID: user.ID})
		if handleQueryErrPage(w, r, pages, user, err) {
			return
		}
		templates, err := q.ListTemplatesForNoteType(r.Context(), noteTypeID)
		if err != nil {
			serverError(w, r, err)
			return
		}
		fields, err := q.ListFieldsForNoteType(r.Context(), noteTypeID)
		if err != nil {
			serverError(w, r, err)
			return
		}

		fieldValues := r.PostForm["field[]"]
		fieldsJSON, checksum, err := validateNoteFields(fieldValues, len(fields))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		desired, err := desiredCards(nt, templates, fieldValues)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		tags, ok := parseNoteTags(w, r, nil)
		if !ok {
			return
		}
		guid, err := randomGuid()
		if err != nil {
			serverError(w, r, err)
			return
		}

		tx, ok := startTx(w, r, store)
		if !ok {
			return
		}
		defer func() { _ = tx.Rollback(r.Context()) }()

		_, err = db.CreateNoteWithCards(r.Context(), tx, db.CreateNoteParams{
			Guid:       guid,
			Fields:     fieldsJSON,
			Tags:       tags,
			Checksum:   checksum,
			UserID:     user.ID,
			NoteTypeID: noteTypeID,
			DeckID:     deckID,
		}, desired)
		if err != nil {
			switch {
			case errors.Is(err, pgx.ErrNoRows):
				notFoundPage(w, pages, user)
			case errors.Is(err, db.ErrNoCards):
				http.Error(w, "a cloze note must keep at least one cloze marker", http.StatusBadRequest)
			default:
				serverError(w, r, err)
			}
			return
		}
		if !commitTx(w, r, tx) {
			return
		}
		http.Redirect(w, r, "/decks/"+deckID.String(), http.StatusSeeOther)
	})))

	mux.Handle("GET /notes/{id}/edit", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())
		noteID, ok := pathUUID(r, "id")
		if !ok {
			notFoundPage(w, pages, user)
			return
		}
		q := db.New(store)
		note, err := q.GetNoteForContentEdit(r.Context(), db.GetNoteForContentEditParams{UserID: user.ID, NoteID: noteID})
		if handleQueryErrPage(w, r, pages, user, err) {
			return
		}
		nt, err := q.GetNoteType(r.Context(), note.NoteTypeID)
		if err != nil {
			serverError(w, r, err)
			return
		}
		fields, err := q.ListFieldsForNoteType(r.Context(), note.NoteTypeID)
		if err != nil {
			serverError(w, r, err)
			return
		}
		var fieldValues []string
		if err := json.Unmarshal(note.Fields, &fieldValues); err != nil {
			serverError(w, r, err)
			return
		}
		decks, err := q.ListDecksForUser(r.Context(), user.ID)
		if err != nil {
			serverError(w, r, err)
			return
		}
		compatible, err := q.ListFieldCompatibleNoteTypesForUser(r.Context(), db.ListFieldCompatibleNoteTypesForUserParams{
			UserID: user.ID, IsCloze: nt.IsCloze, CurrentNoteTypeID: note.NoteTypeID,
		})
		if err != nil {
			serverError(w, r, err)
			return
		}
		render(w, pages["note_form"], http.StatusOK, map[string]any{
			"User": user, "Note": note, "NoteType": nt, "Fields": fields, "FieldValues": fieldValues,
			"Decks": decks, "NoteTypeOptions": compatible,
		})
	})))

	mux.Handle("POST /notes/{id}/edit", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())
		noteID, ok := pathUUID(r, "id")
		if !ok {
			notFoundPage(w, pages, user)
			return
		}
		if !parseForm(w, r) {
			return
		}

		q := db.New(store)
		note, err := q.GetNoteForContentEdit(r.Context(), db.GetNoteForContentEditParams{UserID: user.ID, NoteID: noteID})
		if handleQueryErrPage(w, r, pages, user, err) {
			return
		}
		nt, err := q.GetNoteType(r.Context(), note.NoteTypeID)
		if err != nil {
			serverError(w, r, err)
			return
		}
		templates, err := q.ListTemplatesForNoteType(r.Context(), note.NoteTypeID)
		if err != nil {
			serverError(w, r, err)
			return
		}
		fields, err := q.ListFieldsForNoteType(r.Context(), note.NoteTypeID)
		if err != nil {
			serverError(w, r, err)
			return
		}

		fieldValues := r.PostForm["field[]"]

		var targetNoteTypeID pgtype.UUID
		if err := targetNoteTypeID.Scan(r.PostForm.Get("note_type_id")); err != nil {
			badRequest(w)
			return
		}

		newNoteTypeID := note.NoteTypeID
		targetNT := nt
		targetTemplates := templates
		wantFieldCount := len(fields)

		if targetNoteTypeID != note.NoteTypeID {
			// A note-type change is a more destructive, cross-user-impacting action than an
			// ordinary content edit (it can delete cards and other users' user_card_state on a
			// shared deck), so it requires can_manage_access in addition to can_edit_content --
			// checked first, before anything else in this branch (#138 resolved decision).
			_, err := q.GetNoteForNoteTypeChange(r.Context(), db.GetNoteForNoteTypeChangeParams{
				UserID: user.ID, NoteID: noteID,
			})
			if handleQueryErrPage(w, r, pages, user, err) {
				return
			}

			targetNT, err = q.GetNoteTypeForRead(r.Context(), db.GetNoteTypeForReadParams{ID: targetNoteTypeID, UserID: user.ID})
			if handleQueryErrPage(w, r, pages, user, err) {
				return
			}
			targetFields, err := q.ListFieldsForNoteType(r.Context(), targetNoteTypeID)
			if err != nil {
				serverError(w, r, err)
				return
			}
			if !fieldsCompatible(nt, fields, targetNT, targetFields) {
				http.Error(w, "note types must have the same fields in the same order to switch between them", http.StatusBadRequest)
				return
			}
			targetTemplates, err = q.ListTemplatesForNoteType(r.Context(), targetNoteTypeID)
			if err != nil {
				serverError(w, r, err)
				return
			}
			wantFieldCount = len(targetFields)
			newNoteTypeID = targetNoteTypeID
		}

		fieldsJSON, checksum, err := validateNoteFields(fieldValues, wantFieldCount)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		desired, err := desiredCards(targetNT, targetTemplates, fieldValues)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		tags, ok := parseNoteTags(w, r, note.Tags)
		if !ok {
			return
		}

		if targetNoteTypeID != note.NoteTypeID && r.PostForm.Get("confirm_note_type_change") != "1" {
			existingOrdinals, err := q.ListCardsForNote(r.Context(), noteID)
			if err != nil {
				serverError(w, r, err)
				return
			}
			existingSet := make(map[int32]struct{}, len(existingOrdinals))
			for _, o := range existingOrdinals {
				existingSet[o] = struct{}{}
			}
			desiredSet := make(map[int32]struct{}, len(desired))
			for _, d := range desired {
				desiredSet[d.Ordinal] = struct{}{}
			}
			var removedCount, addedCount int
			for o := range existingSet {
				if _, ok := desiredSet[o]; !ok {
					removedCount++
				}
			}
			for o := range desiredSet {
				if _, ok := existingSet[o]; !ok {
					addedCount++
				}
			}
			render(w, pages["note_form"], http.StatusOK, map[string]any{
				"User": user, "Note": note, "NoteType": nt, "TargetNoteType": targetNT,
				"ConfirmNoteTypeChange": true, "RemovedCount": removedCount, "AddedCount": addedCount,
				"FieldValues": fieldValues, "Tags": r.PostForm.Get("tags"),
			})
			return
		}

		tx, ok := startTx(w, r, store)
		if !ok {
			return
		}
		defer func() { _ = tx.Rollback(r.Context()) }()

		err = db.UpdateNoteWithCards(r.Context(), tx, user.ID, noteID, newNoteTypeID, fieldsJSON, tags, checksum, desired)
		if err != nil {
			switch {
			case errors.Is(err, pgx.ErrNoRows):
				notFoundPage(w, pages, user)
			case errors.Is(err, db.ErrNoCards):
				http.Error(w, "a cloze note must keep at least one cloze marker", http.StatusBadRequest)
			default:
				serverError(w, r, err)
			}
			return
		}
		if !commitTx(w, r, tx) {
			return
		}
		http.Redirect(w, r, "/decks/"+note.DeckID.String(), http.StatusSeeOther)
	})))

	mux.Handle("POST /notes/{id}/delete", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())
		noteID, ok := pathUUID(r, "id")
		if !ok {
			notFoundPage(w, pages, user)
			return
		}
		q := db.New(store)
		note, err := q.GetNoteForContentEdit(r.Context(), db.GetNoteForContentEditParams{UserID: user.ID, NoteID: noteID})
		if handleQueryErrPage(w, r, pages, user, err) {
			return
		}
		deckID := note.DeckID

		n, err := q.DeleteNote(r.Context(), db.DeleteNoteParams{NoteID: noteID, UserID: user.ID})
		if err != nil {
			serverError(w, r, err)
			return
		}
		if n == 0 {
			notFoundPage(w, pages, user)
			return
		}
		http.Redirect(w, r, "/decks/"+deckID.String(), http.StatusSeeOther)
	})))

	mux.Handle("POST /notes/{id}/move", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())
		noteID, ok := pathUUID(r, "id")
		if !ok {
			notFoundPage(w, pages, user)
			return
		}
		if !parseForm(w, r) {
			return
		}
		var targetDeckID pgtype.UUID
		if err := targetDeckID.Scan(r.PostForm.Get("target_deck_id")); err != nil {
			badRequest(w)
			return
		}

		tx, ok := startTx(w, r, store)
		if !ok {
			return
		}
		defer func() { _ = tx.Rollback(r.Context()) }()

		if handleQueryErrPage(w, r, pages, user, db.MoveNote(r.Context(), tx, user.ID, noteID, targetDeckID)) {
			return
		}
		if !commitTx(w, r, tx) {
			return
		}
		http.Redirect(w, r, "/decks/"+targetDeckID.String(), http.StatusSeeOther)
	})))

	mux.Handle("POST /decks/{deckId}/notes/bulk-delete", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())
		deckID, noteIDs, ok := parseBulkRequest(w, r, pages, user)
		if !ok {
			return
		}
		q := db.New(store)
		n, err := q.BulkDeleteNotes(r.Context(), db.BulkDeleteNotesParams{NoteIds: noteIDs, DeckID: deckID, UserID: user.ID})
		finishBulk(w, r, pages, user, deckID, n, err)
	})))

	mux.Handle("POST /decks/{deckId}/notes/bulk-tag-add", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())
		deckID, noteIDs, ok := parseBulkRequest(w, r, pages, user)
		if !ok {
			return
		}
		tags, ok := parseBulkTags(w, r)
		if !ok {
			return
		}
		// #231: only add is bounded; bulk-tag-remove must still clear oversized (e.g. imported) tags.
		// This bounds the request; the query's max_tags guard bounds each note's merged list.
		if err := validateTags(tags, nil); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		q := db.New(store)
		n, err := q.BulkAddNoteTags(r.Context(), db.BulkAddNoteTagsParams{Tags: tags, NoteIds: noteIDs, DeckID: deckID, UserID: user.ID, MaxTags: maxTagsPerNote})
		finishBulk(w, r, pages, user, deckID, n, err)
	})))

	mux.Handle("POST /decks/{deckId}/notes/bulk-tag-remove", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())
		deckID, noteIDs, ok := parseBulkRequest(w, r, pages, user)
		if !ok {
			return
		}
		tags, ok := parseBulkTags(w, r)
		if !ok {
			return
		}
		q := db.New(store)
		n, err := q.BulkRemoveNoteTags(r.Context(), db.BulkRemoveNoteTagsParams{Tags: tags, NoteIds: noteIDs, DeckID: deckID, UserID: user.ID})
		finishBulk(w, r, pages, user, deckID, n, err)
	})))

	// Assigning the lesson (#242) is a bulk action rather than a per-row input: a teacher pacing a
	// 500-card deck sets day 3 on forty notes at once, and the selection surface for that already
	// exists (#241).
	mux.Handle("POST /decks/{deckId}/notes/bulk-release-day", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())
		deckID, noteIDs, ok := parseBulkRequest(w, r, pages, user)
		if !ok {
			return
		}
		releaseDay, ok := parseBulkReleaseDay(w, r)
		if !ok {
			return
		}
		q := db.New(store)
		n, err := q.BulkSetNoteReleaseDay(r.Context(), db.BulkSetNoteReleaseDayParams{
			ReleaseDay: releaseDay, NoteIds: noteIDs, DeckID: deckID, UserID: user.ID,
		})
		finishBulk(w, r, pages, user, deckID, n, err)
	})))

	// Per-note suspend toggle (#223): can_study, independent of the CanEditContent-gated bulk
	// toolbar above -- this writes the caller's own scheduling state, not deck content (§2.1), so
	// it must reach a student on a shared deck too, not just an editor. Applies to every card
	// generated from the note (ToggleSuspendCardsForNote), toggling based on the note's current
	// all-suspended state so a double submit is inert.
	mux.Handle("POST /decks/{deckId}/notes/{id}/suspend-cards", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())
		deckID, ok := pathUUID(r, "deckId")
		if !ok {
			notFoundPage(w, pages, user)
			return
		}
		noteID, ok := pathUUID(r, "id")
		if !ok {
			notFoundPage(w, pages, user)
			return
		}
		q := db.New(store)
		n, err := q.ToggleSuspendCardsForNote(r.Context(), db.ToggleSuspendCardsForNoteParams{
			UserID: user.ID, NoteID: noteID, DeckID: deckID,
		})
		if err != nil {
			serverError(w, r, err)
			return
		}
		// Same no-rows-means-404 convention as finishBulk/DeleteNote: a note with no cards under
		// this deck_id, or a caller without can_study on it, both leave target_cards empty and
		// so 0 rows written -- indistinguishable from "not found" (CLAUDE.md §9).
		if n == 0 {
			notFoundPage(w, pages, user)
			return
		}
		// Suspending the last card can leave the deck finished for the day (#336).
		recordStudyGoals(r.Context(), store, user.ID, now(), nil, deckID)
		http.Redirect(w, r, "/decks/"+deckID.String()+"#notes", http.StatusSeeOther)
	})))
}

// parseBulkRequest resolves the {deckId} path param and the "note_id" checkbox selection shared
// by every bulk-edit route, writing the appropriate error response and reporting ok=false on
// failure. The caller must return immediately when this reports false.
func parseBulkRequest(w http.ResponseWriter, r *http.Request, pages map[string]*template.Template, user db.User) (deckID pgtype.UUID, noteIDs []pgtype.UUID, ok bool) {
	deckID, ok = pathUUID(r, "deckId")
	if !ok {
		notFoundPage(w, pages, user)
		return
	}
	if !parseForm(w, r) {
		return deckID, nil, false // parseForm has already written the 400
	}
	noteIDs, ok = parseBulkNoteIDs(w, r)
	return
}

// parseBulkNoteIDs reads the "note_id" checkbox values off an already-parsed bulk-edit form,
// writing the 400 response and reporting ok=false for an empty selection, an over-limit
// selection (maxBulkSelection), or a malformed id. The caller must return immediately when this
// reports false.
func parseBulkNoteIDs(w http.ResponseWriter, r *http.Request) (ids []pgtype.UUID, ok bool) {
	raw := r.PostForm["note_id"]
	if len(raw) == 0 {
		http.Error(w, "select at least one note", http.StatusBadRequest)
		return nil, false
	}
	if len(raw) > maxBulkSelection {
		http.Error(w, fmt.Sprintf("too many notes selected (max %d)", maxBulkSelection), http.StatusBadRequest)
		return nil, false
	}
	ids = make([]pgtype.UUID, len(raw))
	for i, s := range raw {
		if err := ids[i].Scan(s); err != nil {
			badRequest(w)
			return nil, false
		}
	}
	return ids, true
}

// parseBulkTags reads and validates the "tags" field shared by bulk-tag-add and
// bulk-tag-remove, writing the 400 response and reporting ok=false when it's empty. The caller
// must return immediately when this reports false.
func parseBulkTags(w http.ResponseWriter, r *http.Request) (tags []string, ok bool) {
	tags = parseTags(r.PostForm.Get("tags"))
	if len(tags) == 0 {
		http.Error(w, "enter at least one tag", http.StatusBadRequest)
		return nil, false
	}
	return tags, true
}

// parseBulkReleaseDay reads the "release_day" field off an already-parsed bulk-edit form (#242),
// writing the 400 response and reporting ok=false for a non-integer or out-of-range value. An
// EMPTY value is not an error: it means 0, "no lesson assigned, available immediately", which is
// how a teacher un-assigns. The caller must return immediately when this reports false.
func parseBulkReleaseDay(w http.ResponseWriter, r *http.Request) (day int32, ok bool) {
	raw := strings.TrimSpace(r.PostForm.Get("release_day"))
	if raw == "" {
		return 0, true
	}
	// Range-checked as an int, before any narrowing: int32(4294967296) is 0, which would silently
	// clear the selection's lessons instead of being rejected.
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 || v > int(review.MaxReleaseDay) {
		http.Error(w, fmt.Sprintf("lesson must be between 0 and %d, or blank to clear it", review.MaxReleaseDay), http.StatusBadRequest)
		return 0, false
	}
	return int32(v), true
}

// finishBulk renders the shared response tail for a bulk-edit route: a 500 on a query error,
// otherwise the same no-rows-means-404 convention DeleteNote uses (n == 0 cannot be
// distinguished from "no permission" and is treated the same way), or a redirect back to the
// deck's notes list on success.
//
// The redirect returns to the PAGE the selection was made on (#90/#241): pacing a 500-card deck
// is dozens of apply-to-many rounds deep into the list, and landing back at page 1 after each one
// makes the two features useless together. The cursor is decoded and re-encoded rather than
// echoed, so only this file's own alphabet can reach the Location header. A cursor left pointing
// past the end -- the last page, bulk-deleted -- lands on the list's own "back to the start" empty
// state, which is the honest answer.
func finishBulk(w http.ResponseWriter, r *http.Request, pages map[string]*template.Template, user db.User, deckID pgtype.UUID, n int64, err error) {
	if err != nil {
		serverError(w, r, err)
		return
	}
	if n == 0 {
		notFoundPage(w, pages, user)
		return
	}
	dest := "/decks/" + deckID.String()
	if cur, ok := decodeNoteCursor(r.PostForm.Get("notesCursor")); ok && !cur.atStart {
		dest += "?notesCursor=" + encodeNoteCursor(cur)
	}
	http.Redirect(w, r, dest+"#notes", http.StatusSeeOther) //nolint:gosec // dest is built from a server-known deck UUID and this file's own cursor alphabet, never echoed user input (see finishBulk)
}

// fieldsCompatible implements the #138 v1 field-compatibility rule for a note-type change: the
// same is_cloze flag, and the same field names in the same ordinal order (which implies the same
// count). This is the authoritative, Go-side check -- the GET edit page's dropdown is populated
// from ListFieldCompatibleNoteTypesForUser, but the POST handler never trusts that the submitted
// note_type_id actually came from that list.
func fieldsCompatible(fromNT db.NoteType, fromFields []db.Field, toNT db.NoteType, toFields []db.Field) bool {
	if fromNT.IsCloze != toNT.IsCloze {
		return false
	}
	if len(fromFields) != len(toFields) {
		return false
	}
	for i := range fromFields {
		if fromFields[i].Name != toFields[i].Name {
			return false
		}
	}
	return true
}

// desiredCards is the one place that decides what cards a note has (architecture.md §8's card
// generation shape): one card per template for a non-cloze note type, N cards by distinct cloze
// ordinal for a cloze note type.
func desiredCards(nt db.NoteType, templates []db.Template, fieldValues []string) ([]db.DesiredCard, error) {
	if !nt.IsCloze {
		desired := make([]db.DesiredCard, 0, len(templates))
		for _, t := range templates {
			desired = append(desired, db.DesiredCard{Ordinal: t.Ordinal, TemplateID: t.ID})
		}
		return desired, nil
	}
	if len(templates) == 0 {
		return nil, errors.New("cloze note type has no template")
	}
	clozeNumbers := noterender.ClozeOrdinals(fieldValues)
	if len(clozeNumbers) == 0 {
		return nil, errNoClozeMarkers
	}
	desired := make([]db.DesiredCard, 0, len(clozeNumbers))
	for _, n := range clozeNumbers {
		desired = append(desired, db.DesiredCard{Ordinal: n - 1, TemplateID: templates[0].ID})
	}
	return desired, nil
}

const maxFieldBytes = 64 * 1024

// #231: parseTags was the other unbounded write on this surface -- tags are a text[] column with
// no cap, and nothing stopped a direct POST from writing thousands.
const (
	maxTagsPerNote = 64
	maxTagChars    = 100
)

// validateTags bounds the tag list a note can carry (#231). The count is checked AFTER parseTags's
// dedup, so a paste with repeats is not rejected for length it does not actually store. Length is
// in characters (runes), the unit the error message states. existing is the note's current tag
// list (nil for a new note): .apkg import is not bounded, so a tag the note already carries, or a
// count it already has, is grandfathered -- otherwise resubmitting an imported note's own tags
// would make it uneditable.
func validateTags(tags, existing []string) error {
	if len(tags) > maxTagsPerNote && len(tags) > len(existing) {
		return fmt.Errorf("at most %d tags", maxTagsPerNote)
	}
	for _, t := range tags {
		if utf8.RuneCountInString(t) > maxTagChars && !slices.Contains(existing, t) {
			return fmt.Errorf("a tag is too long (max %d characters)", maxTagChars)
		}
	}
	return nil
}

// parseNoteTags reads the "tags" field off an already-parsed note form and bounds it against the
// note's existing tags (validateTags), writing the 400 response and reporting ok=false when it is
// over a limit. The caller must return immediately when this reports false.
func parseNoteTags(w http.ResponseWriter, r *http.Request, existing []string) (tags []string, ok bool) {
	tags = parseTags(r.PostForm.Get("tags"))
	if err := validateTags(tags, existing); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return nil, false
	}
	return tags, true
}

// validateNoteFields marshals field values to the notes.fields jsonb shape and computes the
// Anki-style checksum (truncated SHA-1 of the first field with HTML tags stripped). wantCount is
// the note type's field count: notes.fields is a positional array indexed by fields.ordinal
// (docs/schema.md), so a submission with the wrong number of values -- the HTML form always
// renders exactly one per field, but nothing stops a direct POST -- would otherwise write a
// misaligned array.
func validateNoteFields(fieldValues []string, wantCount int) (fieldsJSON []byte, checksum int64, err error) {
	if len(fieldValues) != wantCount {
		return nil, 0, fmt.Errorf("expected %d fields, got %d", wantCount, len(fieldValues))
	}
	if len(fieldValues) == 0 || strings.TrimSpace(fieldValues[0]) == "" {
		return nil, 0, errors.New("the first field must not be empty")
	}
	for _, v := range fieldValues {
		if len(v) > maxFieldBytes {
			return nil, 0, errors.New("a field is too large")
		}
	}
	fieldsJSON, err = json.Marshal(fieldValues)
	if err != nil {
		return nil, 0, err
	}
	checksum = db.ComputeNoteChecksum(fieldValues[0])
	return fieldsJSON, checksum, nil
}

func parseTags(raw string) []string {
	fields := strings.Fields(raw)
	seen := map[string]struct{}{}
	tags := make([]string, 0, len(fields))
	for _, f := range fields {
		if _, ok := seen[f]; ok {
			continue
		}
		seen[f] = struct{}{}
		tags = append(tags, f)
	}
	return tags
}

func randomGuid() (string, error) {
	b := make([]byte, 10)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

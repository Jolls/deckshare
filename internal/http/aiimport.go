package http

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/auth"
	"github.com/Jolls/deckshare/internal/db"
	"github.com/Jolls/deckshare/internal/textimport"
)

const (
	maxAIImportBytes = 2 << 20 // pasted NDJSON text, not a binary upload -- cf. import.go's maxUploadBytes
	maxAIImportNotes = 500     // bounds one synchronous request; no job queue for MVP
)

// registerAIImportRoutes wires GET/POST /import/ai (docs/routes.md): pick a deck + note type,
// generate a prompt to run through the user's own AI, then parse and commit the pasted NDJSON
// reply -- issue #85. Every note is authored fresh via the same pipeline
// POST /decks/{deckId}/notes uses (notes.go), never internal/apkg -- there is no Anki source
// here, so the apkg IR's guid/anki_id/due-state baggage doesn't apply.
//
// GET renders one of three steps, driven entirely by which of deck_id/note_type_id resolved:
// neither -> pick both; deck_id only (e.g. linked from within a deck, deck.html's "Import via
// AI") -> deck fixed, pick a note type; both -> show the generated prompt.
func registerAIImportRoutes(mux *http.ServeMux, store db.Beginner, pages map[string]*template.Template) {
	mux.Handle("GET /import/ai", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())
		q := db.New(store)

		depth := parseClozeDepth(r.URL.Query().Get("depth"))

		deckID, deckOK := parseUUIDParam(r.URL.Query().Get("deck_id"))
		if !deckOK {
			decks, err := q.ListDecksForUser(r.Context(), user.ID)
			if err != nil {
				serverError(w, r, err)
				return
			}
			// No deck chosen yet, so there's no deck to scope the "in this deck" ordering to --
			// every READABLE note type, not just the caller's own (docs/plans/192-note-type-authority.md).
			noteTypes, err := q.ListNoteTypesForUser(r.Context(), user.ID)
			if err != nil {
				serverError(w, r, err)
				return
			}
			render(w, pages["import_ai"], http.StatusOK, map[string]any{
				"User": user, "Decks": decks, "NoteTypes": noteTypes,
				"ClozeDepths": textimport.ClozeDepths, "Depth": depth,
			})
			return
		}

		deck, err := q.GetDeckForContentEdit(r.Context(), db.GetDeckForContentEditParams{UserID: user.ID, DeckID: deckID})
		if handleQueryErrPage(w, r, pages, user, err) {
			return
		}
		noteTypes, err := q.ListNoteTypesForNoteForm(r.Context(), db.ListNoteTypesForNoteFormParams{DeckID: deckID, UserID: user.ID})
		if err != nil {
			serverError(w, r, err)
			return
		}

		noteTypeID, ntOK := parseUUIDParam(r.URL.Query().Get("note_type_id"))
		if !ntOK {
			render(w, pages["import_ai"], http.StatusOK, map[string]any{
				"User": user, "Deck": deck, "NoteTypes": noteTypes,
				"ClozeDepths": textimport.ClozeDepths, "Depth": depth,
			})
			return
		}

		nt, fields, err := loadNoteType(r.Context(), q, user.ID, noteTypeID)
		if handleQueryErrPage(w, r, pages, user, err) {
			return
		}

		render(w, pages["import_ai"], http.StatusOK, map[string]any{
			"User": user, "Deck": deck, "NoteType": nt, "Depth": depth,
			"Prompt": textimport.BuildPrompt(textimport.PromptOptions{
				NoteTypeName: nt.Name, FieldNames: fieldNames(fields), IsCloze: nt.IsCloze, ClozeDepth: depth,
			}),
		})
	})))

	mux.Handle("POST /import/ai", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())

		r.Body = http.MaxBytesReader(w, r.Body, maxAIImportBytes)
		if !parseForm(w, r) {
			return
		}
		if !actingUserMatches(r, user.ID) {
			http.Error(w, importSessionChanged+" Go back to copy your text, then switch accounts or open the import page again.", http.StatusConflict)
			return
		}

		var deckID, noteTypeID pgtype.UUID
		if err := deckID.Scan(r.PostForm.Get("deck_id")); err != nil {
			badRequest(w)
			return
		}
		if err := noteTypeID.Scan(r.PostForm.Get("note_type_id")); err != nil {
			badRequest(w)
			return
		}
		pasted := r.PostForm.Get("text")
		depth := parseClozeDepth(r.PostForm.Get("depth"))

		q := db.New(store)
		deck, nt, fields, err := loadDeckAndNoteType(r.Context(), q, user.ID, deckID, noteTypeID)
		if handleQueryErrPage(w, r, pages, user, err) {
			return
		}
		templates, err := q.ListTemplatesForNoteType(r.Context(), noteTypeID)
		if err != nil {
			serverError(w, r, err)
			return
		}

		rerender := func(status int, errs []string) {
			render(w, pages["import_ai"], status, map[string]any{
				"User": user, "Deck": deck, "NoteType": nt, "Depth": depth,
				"Prompt": textimport.BuildPrompt(textimport.PromptOptions{
					NoteTypeName: nt.Name, FieldNames: fieldNames(fields), IsCloze: nt.IsCloze, ClozeDepth: depth,
				}),
				"Pasted": pasted, "Errors": errs,
			})
		}

		notes, lineErrs := textimport.Parse(pasted)
		if len(notes) == 0 && len(lineErrs) == 0 {
			rerender(http.StatusBadRequest, []string{"paste your AI's reply first"})
			return
		}
		if len(notes) > maxAIImportNotes {
			rerender(http.StatusBadRequest, []string{fmt.Sprintf("too many cards in one paste (max %d)", maxAIImportNotes)})
			return
		}

		var errs []string
		for _, e := range lineErrs {
			errs = append(errs, e.Error())
		}

		prepared := make([]db.NewNote, 0, len(notes))
		for i, n := range notes {
			fieldsJSON, checksum, ferr := validateNoteFields(n.Fields, len(fields))
			if ferr != nil {
				errs = append(errs, fmt.Sprintf("card %d: %s", i+1, ferr))
				continue
			}
			desired, derr := desiredCards(nt, templates, n.Fields)
			if derr != nil {
				errs = append(errs, fmt.Sprintf("card %d: %s", i+1, derr))
				continue
			}
			tags := joinTagWords(n.Tags)
			if terr := validateTags(tags, nil); terr != nil {
				errs = append(errs, fmt.Sprintf("card %d: %s", i+1, terr))
				continue
			}
			guid, gerr := randomGuid()
			if gerr != nil {
				serverError(w, r, gerr)
				return
			}
			prepared = append(prepared, db.NewNote{
				Params: db.CreateNoteParams{
					Guid:       guid,
					Fields:     fieldsJSON,
					Tags:       tags,
					Checksum:   checksum,
					UserID:     user.ID,
					NoteTypeID: noteTypeID,
					DeckID:     deckID,
				},
				Desired: desired,
			})
		}

		if len(errs) > 0 {
			rerender(http.StatusBadRequest, errs)
			return
		}

		tx, ok := startTx(w, r, store)
		if !ok {
			return
		}
		defer func() { _ = tx.Rollback(r.Context()) }()

		if err := db.CreateNotesWithCards(r.Context(), tx, prepared); err != nil {
			serverError(w, r, err)
			return
		}
		if !commitTx(w, r, tx) {
			return
		}
		http.Redirect(w, r, "/decks/"+deckID.String(), http.StatusSeeOther)
	})))
}

// loadDeckAndNoteType resolves and authorises both halves of the picker (can_edit_content on the
// deck, READABLE on the note type -- docs/plans/192-note-type-authority.md) -- the hidden
// deck_id/note_type_id form fields on the POST are never trusted without re-resolving them the
// same way the GET did.
func loadDeckAndNoteType(ctx context.Context, q *db.Queries, userID, deckID, noteTypeID pgtype.UUID) (db.Deck, db.NoteType, []db.Field, error) {
	deck, err := q.GetDeckForContentEdit(ctx, db.GetDeckForContentEditParams{UserID: userID, DeckID: deckID})
	if err != nil {
		return db.Deck{}, db.NoteType{}, nil, err
	}
	nt, fields, err := loadNoteType(ctx, q, userID, noteTypeID)
	if err != nil {
		return db.Deck{}, db.NoteType{}, nil, err
	}
	return deck, nt, fields, nil
}

func loadNoteType(ctx context.Context, q *db.Queries, userID, noteTypeID pgtype.UUID) (db.NoteType, []db.Field, error) {
	nt, err := q.GetNoteTypeForRead(ctx, db.GetNoteTypeForReadParams{ID: noteTypeID, UserID: userID})
	if err != nil {
		return db.NoteType{}, nil, err
	}
	fields, err := q.ListFieldsForNoteType(ctx, noteTypeID)
	if err != nil {
		return db.NoteType{}, nil, err
	}
	return nt, fields, nil
}

func fieldNames(fields []db.Field) []string {
	names := make([]string, len(fields))
	for i, f := range fields {
		names[i] = f.Name
	}
	return names
}

// parseClozeDepth never fails: an empty or unrecognised value falls back to
// textimport.DefaultClozeDepth, since a bad depth only means a slightly-off prompt, never a
// correctness issue -- nothing downstream of BuildPrompt reads it.
func parseClozeDepth(s string) textimport.ClozeDepth {
	d := textimport.ClozeDepth(s)
	for _, opt := range textimport.ClozeDepths {
		if opt.Value == d {
			return d
		}
	}
	return textimport.DefaultClozeDepth
}

func parseUUIDParam(s string) (pgtype.UUID, bool) {
	var id pgtype.UUID
	if s == "" || id.Scan(s) != nil {
		return pgtype.UUID{}, false
	}
	return id, true
}

// joinTagWords is parseTags (notes.go) for tags that arrive as a list. Tags are space-separated
// everywhere else, so a tag of several words has them joined with underscores (#349).
func joinTagWords(raw []string) []string {
	joined := make([]string, len(raw))
	for i, t := range raw {
		joined[i] = strings.Join(strings.Fields(t), "_")
	}
	return parseTags(strings.Join(joined, " "))
}

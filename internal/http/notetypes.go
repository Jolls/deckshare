package http

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/auth"
	"github.com/Jolls/deckshare/internal/db"
)

// noteTypeListRow is a read-only-section row for the notetypes list: the ordinary listing fields
// plus the one-line reason it can't be edited (docs/plans/192-note-type-authority.md).
type noteTypeListRow struct {
	db.ListNoteTypesForUserRow
	Reason string
}

// splitNoteTypesByEdit partitions ListNoteTypesForUser's rows into the two sections
// notetypes.html renders, computing each read-only row's denial reason from the decks that use
// it (one extra query per read-only row -- bounded by how many note types a user has, not worth
// a bulk join).
func splitNoteTypesByEdit(ctx context.Context, q *db.Queries, userID pgtype.UUID, rows []db.ListNoteTypesForUserRow) (editable []db.ListNoteTypesForUserRow, readOnly []noteTypeListRow, err error) {
	for _, nt := range rows {
		if nt.CanEdit.Bool {
			editable = append(editable, nt)
			continue
		}
		decks, derr := q.ListDecksUsingNoteType(ctx, db.ListDecksUsingNoteTypeParams{UserID: userID, NoteTypeID: nt.ID})
		if derr != nil {
			return nil, nil, derr
		}
		readOnly = append(readOnly, noteTypeListRow{ListNoteTypesForUserRow: nt, Reason: noteTypeDenialReason(decks)})
	}
	return editable, readOnly, nil
}

// noteTypeDenialReason explains why a note type is read-only, using only the decks that actually
// block WRITABLE (editable == false) -- a deck the caller can already edit content in is not a
// reason -- and without leaking the name of a blocking deck the caller can't see: a visible
// blocking deck is named, an invisible one is only counted.
func noteTypeDenialReason(decks []db.ListDecksUsingNoteTypeRow) string {
	var visibleNames []string
	hidden := 0
	for _, d := range decks {
		if d.Editable {
			continue
		}
		if d.Visible {
			visibleNames = append(visibleNames, d.Name)
		} else {
			hidden++
		}
	}
	switch {
	case len(visibleNames) == 0:
		return fmt.Sprintf("Also used in %s you don't have access to.", pluralDecks(hidden))
	case hidden == 0:
		return fmt.Sprintf("Also used in %s, which you can't edit content in.", strings.Join(visibleNames, ", "))
	default:
		return fmt.Sprintf("Also used in %s, which you can't edit content in, and %s you don't have access to.",
			strings.Join(visibleNames, ", "), pluralDecks(hidden))
	}
}

func pluralDecks(n int) string {
	if n == 1 {
		return "1 deck"
	}
	return fmt.Sprintf("%d decks", n)
}

// #231: the note-type form is the one input surface that establishes a permanent storage
// multiplier -- a note type with N templates generates N cards for every note ever written with
// it (desiredCards, notes.go) -- so it is bounded here the way every other write surface already
// is (deck name <= 200, note field <= 64 KiB, bulk selection <= 200). Names are counted in
// characters (runes), the unit the form's maxlength and the error messages use; CSS and formats in
// bytes, matching validateNoteFields's maxFieldBytes. The .apkg importer is deliberately not
// subject to these (it carries someone else's already-authored deck, and a hard limit there would
// fail a legitimate import) -- which is why an edit grandfathers what it doesn't change
// (noteTypeLimitErr).
const (
	maxFieldsPerNoteType    = 64
	maxTemplatesPerNoteType = 64
	maxNameChars            = 200 // deck, note-type, field and template names alike
	maxCSSBytes             = 64 * 1024
	maxFormatBytes          = 64 * 1024 // qfmt / afmt each
)

func registerNoteTypeRoutes(mux *http.ServeMux, store db.Beginner, pages map[string]*template.Template) {
	mux.Handle("GET /note-types", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())
		q := db.New(store)
		noteTypes, err := q.ListNoteTypesForUser(r.Context(), user.ID)
		if err != nil {
			serverError(w, r, err)
			return
		}
		editable, readOnly, err := splitNoteTypesByEdit(r.Context(), q, user.ID, noteTypes)
		if err != nil {
			serverError(w, r, err)
			return
		}
		render(w, pages["notetypes"], http.StatusOK, map[string]any{"User": user, "Editable": editable, "ReadOnly": readOnly})
	})))

	mux.Handle("GET /note-types/new", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())
		render(w, pages["notetype_form"], http.StatusOK, map[string]any{"User": user, "IsNew": true})
	})))

	mux.Handle("POST /note-types", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())
		if !parseForm(w, r) {
			return
		}
		name := strings.TrimSpace(r.PostForm.Get("name"))
		css := r.PostForm.Get("css")
		isCloze := r.PostForm.Get("is_cloze") == "on"
		fieldNames := trimmedNonEmpty(r.PostForm["field_name[]"])
		templateNames := r.PostForm["template_name[]"]
		templateQfmts := r.PostForm["qfmt[]"]
		templateAfmts := r.PostForm["afmt[]"]

		if name == "" || len(fieldNames) == 0 {
			http.Error(w, "a note type needs a name and at least one field", http.StatusBadRequest)
			return
		}
		if isCloze && len(templateNames) != 1 {
			http.Error(w, "a cloze note type has exactly one template", http.StatusBadRequest)
			return
		}
		if len(templateNames) == 0 || len(templateNames) != len(templateQfmts) || len(templateNames) != len(templateAfmts) {
			http.Error(w, "at least one template is required", http.StatusBadRequest)
			return
		}

		templates := make([]db.TemplateEdit, 0, len(templateNames))
		for i, n := range templateNames {
			n = strings.TrimSpace(n)
			if n == "" {
				http.Error(w, "every template needs a name", http.StatusBadRequest)
				return
			}
			templates = append(templates, db.TemplateEdit{Name: n, Qfmt: templateQfmts[i], Afmt: templateAfmts[i]})
		}
		fields := make([]db.FieldEdit, len(fieldNames))
		for i, n := range fieldNames {
			fields[i] = db.FieldEdit{Name: n}
		}
		if msg := noteTypeLimitErr(name, css, fields, templates, db.NoteType{}, nil, nil); msg != "" {
			http.Error(w, msg, http.StatusBadRequest)
			return
		}

		tx, ok := startTx(w, r, store)
		if !ok {
			return
		}
		defer func() { _ = tx.Rollback(r.Context()) }()

		_, err := db.CreateNoteTypeWithFieldsAndTemplates(r.Context(), tx, user.ID, name, css, isCloze, 0, fieldNames, templates)
		if err != nil {
			if db.IsUniqueViolation(err, "note_types_owner_id_name_key") {
				http.Error(w, "you already have a note type with that name", http.StatusConflict)
				return
			}
			serverError(w, r, err)
			return
		}
		if !commitTx(w, r, tx) {
			return
		}
		http.Redirect(w, r, "/note-types", http.StatusSeeOther)
	})))

	mux.Handle("GET /note-types/{id}/edit", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())
		id, ok := pathUUID(r, "id")
		if !ok {
			notFoundPage(w, pages, user)
			return
		}
		q := db.New(store)
		nt, err := q.GetNoteTypeForRead(r.Context(), db.GetNoteTypeForReadParams{ID: id, UserID: user.ID})
		if handleQueryErrPage(w, r, pages, user, err) {
			return
		}
		fields, err := q.ListFieldsForNoteType(r.Context(), id)
		if err != nil {
			serverError(w, r, err)
			return
		}
		templates, err := q.ListTemplatesForNoteType(r.Context(), id)
		if err != nil {
			serverError(w, r, err)
			return
		}
		canEdit, err := q.CanEditNoteType(r.Context(), db.CanEditNoteTypeParams{ID: id, UserID: user.ID})
		if err != nil {
			serverError(w, r, err)
			return
		}
		render(w, pages["notetype_form"], http.StatusOK, map[string]any{
			"User": user, "NoteType": nt, "Fields": fields, "Templates": templates, "CanEdit": canEdit.Bool,
		})
	})))

	mux.Handle("POST /note-types/{id}/edit", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())
		id, ok := pathUUID(r, "id")
		if !ok {
			notFoundPage(w, pages, user)
			return
		}
		if !parseForm(w, r) {
			return
		}

		name := strings.TrimSpace(r.PostForm.Get("name"))
		css := r.PostForm.Get("css")
		if name == "" {
			badRequest(w)
			return
		}

		fields, sortFieldIdx, ok := parseFieldEdits(w, r)
		if !ok {
			return
		}
		if len(fields) == 0 {
			http.Error(w, "a note type needs at least one field", http.StatusBadRequest)
			return
		}

		templates, ok := parseTemplateEdits(w, r)
		if !ok {
			return
		}
		if len(templates) == 0 {
			http.Error(w, "at least one template is required", http.StatusBadRequest)
			return
		}

		q := db.New(store)
		nt, err := q.LockNoteTypeForEdit(r.Context(), db.LockNoteTypeForEditParams{ID: id, UserID: user.ID})
		if handleQueryErrPage(w, r, pages, user, err) {
			return
		}
		if nt.IsCloze && len(templates) != 1 {
			http.Error(w, "a cloze note type must have exactly one template", http.StatusBadRequest)
			return
		}

		existingFields, err := q.ListFieldsForNoteType(r.Context(), id)
		if err != nil {
			serverError(w, r, err)
			return
		}
		existingTemplates, err := q.ListTemplatesForNoteType(r.Context(), id)
		if err != nil {
			serverError(w, r, err)
			return
		}
		if msg := noteTypeLimitErr(name, css, fields, templates, nt, existingFields, existingTemplates); msg != "" {
			http.Error(w, msg, http.StatusBadRequest)
			return
		}

		if sortFieldIdx < 0 {
			sortFieldIdx = followSortField(nt.SortFieldIdx, existingFields, fields)
		}

		structural := db.FieldOrderChanged(existingFields, fields) || db.TemplateOrderChanged(existingTemplates, templates)
		noteCount, err := q.CountNotesOfNoteType(r.Context(), id)
		if err != nil {
			serverError(w, r, err)
			return
		}

		if structural && noteCount > 0 && r.PostForm.Get("confirm_structural_change") != "1" {
			preview, err := buildStructuralChangePreview(r.Context(), q, user.ID, id, existingFields, fields, existingTemplates, templates, noteCount)
			if err != nil {
				serverError(w, r, err)
				return
			}
			render(w, pages["notetype_form"], http.StatusOK, map[string]any{
				"User": user, "NoteType": nt, "Fields": previewFields(fields), "Templates": previewTemplates(templates),
				"ConfirmStructuralChange": true, "Preview": preview,
				"Name": name, "Css": css, "SortFieldIdx": sortFieldIdx,
			})
			return
		}

		tx, ok := startTx(w, r, store)
		if !ok {
			return
		}
		defer func() { _ = tx.Rollback(r.Context()) }()

		err = db.UpdateNoteType(r.Context(), tx, user.ID, id, name, css, sortFieldIdx, fields, templates)
		if err != nil {
			switch {
			case errors.Is(err, pgx.ErrNoRows):
				notFoundPage(w, pages, user)
			case errors.Is(err, db.ErrClozeNoteTypeSingleTemplate):
				http.Error(w, "a cloze note type must have exactly one template", http.StatusBadRequest)
			case errors.Is(err, db.ErrFieldNotFound), errors.Is(err, db.ErrTemplateNotFound):
				badRequest(w)
			case db.IsUniqueViolation(err, "note_types_owner_id_name_key"):
				http.Error(w, "you already have a note type with that name", http.StatusConflict)
			default:
				serverError(w, r, err)
			}
			return
		}
		if !commitTx(w, r, tx) {
			return
		}
		http.Redirect(w, r, "/note-types", http.StatusSeeOther)
	})))

	mux.Handle("POST /note-types/{id}/delete", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())
		id, ok := pathUUID(r, "id")
		if !ok {
			notFoundPage(w, pages, user)
			return
		}
		n, err := db.New(store).DeleteNoteType(r.Context(), db.DeleteNoteTypeParams{ID: id, OwnerID: user.ID})
		if err != nil {
			if db.IsForeignKeyViolation(err, "notes_note_type_id_fkey") {
				http.Error(w, "delete or re-type its notes first", http.StatusConflict)
				return
			}
			serverError(w, r, err)
			return
		}
		if n == 0 {
			notFoundPage(w, pages, user)
			return
		}
		http.Redirect(w, r, "/note-types", http.StatusSeeOther)
	})))
}

// noteTypeLimitErr applies #231's limits to a note-type write, returning the user-facing reason it
// is over one, or "" when it is within them. prev, prevFields and prevTemplates are the note type
// being edited (zero values for a create): since imports are not bounded, a value the edit leaves
// alone is grandfathered -- a count may stay where it is, and an unchanged name, CSS or format
// passes at any size -- or resubmitting an imported note type's own form would make it uneditable.
// Unchanged is judged by ID, so a new row always gets the limit.
func noteTypeLimitErr(name, css string, fields []db.FieldEdit, templates []db.TemplateEdit, prev db.NoteType, prevFields []db.Field, prevTemplates []db.Template) string {
	if name != prev.Name && utf8.RuneCountInString(name) > maxNameChars {
		return fmt.Sprintf("the note type name is too long (max %d characters)", maxNameChars)
	}
	if css != prev.Css && len(css) > maxCSSBytes {
		return fmt.Sprintf("the CSS is too large (max %d KiB)", maxCSSBytes/1024)
	}
	if len(fields) > maxFieldsPerNoteType && len(fields) > len(prevFields) {
		return fmt.Sprintf("a note type can have at most %d fields", maxFieldsPerNoteType)
	}
	if len(templates) > maxTemplatesPerNoteType && len(templates) > len(prevTemplates) {
		return fmt.Sprintf("a note type can have at most %d templates", maxTemplatesPerNoteType)
	}

	prevFieldNames := make(map[pgtype.UUID]string, len(prevFields))
	for _, f := range prevFields {
		prevFieldNames[f.ID] = f.Name
	}
	for i, f := range fields {
		if f.Name != prevFieldNames[f.ID] && utf8.RuneCountInString(f.Name) > maxNameChars {
			return fmt.Sprintf("field %d's name is too long (max %d characters)", i+1, maxNameChars)
		}
	}

	prevTemplatesByID := make(map[pgtype.UUID]db.Template, len(prevTemplates))
	for _, t := range prevTemplates {
		prevTemplatesByID[t.ID] = t
	}
	for i, t := range templates {
		p := prevTemplatesByID[t.ID]
		if t.Name != p.Name && utf8.RuneCountInString(t.Name) > maxNameChars {
			return fmt.Sprintf("template %d's name is too long (max %d characters)", i+1, maxNameChars)
		}
		if (t.Qfmt != p.Qfmt && len(t.Qfmt) > maxFormatBytes) || (t.Afmt != p.Afmt && len(t.Afmt) > maxFormatBytes) {
			return fmt.Sprintf("template %d's question or answer format is too large (max %d KiB each)", i+1, maxFormatBytes/1024)
		}
	}
	return ""
}

func trimmedNonEmpty(vals []string) []string {
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		v = strings.TrimSpace(v)
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// parseFieldEdits parses field_id[]/field_name[]/field_position[] into submission order sorted by
// position (#89's plain-HTML reorder affordance). A blank name (after trim) is today's "remove via
// blank" convention -- the row is dropped, not carried forward as an edit. A stable sort means an
// untouched position value never reorders a row relative to its submission-order siblings.
//
// field_rtl (checkboxes) and sort_field (a radio) are each valued with a row's index in the
// submitted arrays, not parallel to them: a browser omits unticked boxes (#224). The returned sort
// index is the chosen field's place in the returned slice, or -1 if none was chosen or its row was
// dropped.
func parseFieldEdits(w http.ResponseWriter, r *http.Request) ([]db.FieldEdit, int32, bool) {
	ids := r.PostForm["field_id[]"]
	names := r.PostForm["field_name[]"]
	positions := r.PostForm["field_position[]"]
	if len(ids) != len(names) || len(names) != len(positions) {
		badRequest(w)
		return nil, 0, false
	}
	rtlRows, rtlOK := fieldRowIndexes(r.PostForm["field_rtl"], len(names))
	sortRows, sortOK := fieldRowIndexes(r.PostForm["sort_field"], len(names))
	if !rtlOK || !sortOK {
		badRequest(w)
		return nil, 0, false
	}

	type entry struct {
		edit     db.FieldEdit
		position int
		row      int
	}
	entries := make([]entry, 0, len(names))
	for i, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		var fieldID pgtype.UUID
		if ids[i] != "" {
			if err := fieldID.Scan(ids[i]); err != nil {
				badRequest(w)
				return nil, 0, false
			}
		}
		pos, err := strconv.Atoi(positions[i])
		if err != nil {
			badRequest(w)
			return nil, 0, false
		}
		entries = append(entries, entry{
			edit:     db.FieldEdit{ID: fieldID, Name: name, IsRTL: rtlRows[i]},
			position: pos,
			row:      i,
		})
	}
	slices.SortStableFunc(entries, func(a, b entry) int { return cmp.Compare(a.position, b.position) })

	sortFieldIdx := int32(-1)
	out := make([]db.FieldEdit, len(entries))
	for i, e := range entries {
		out[i] = e.edit
		if sortRows[e.row] {
			sortFieldIdx = int32(i)
		}
	}
	return out, sortFieldIdx, true
}

// fieldRowIndexes marks which of the n field rows the posted indexes name, rejecting any that name
// none of them.
func fieldRowIndexes(vals []string, n int) ([]bool, bool) {
	out := make([]bool, n)
	for _, v := range vals {
		row, err := strconv.Atoi(v)
		if err != nil || row < 0 || row >= n {
			return nil, false
		}
		out[row] = true
	}
	return out, true
}

// followSortField is the current sort field's index after an edit that didn't choose a kept one: the
// field is followed by id, and the first field takes over if it was removed.
func followSortField(current int32, existing []db.Field, fields []db.FieldEdit) int32 {
	for _, ex := range existing {
		if ex.Ordinal == current {
			i := slices.IndexFunc(fields, func(f db.FieldEdit) bool { return f.ID == ex.ID })
			return int32(max(i, 0))
		}
	}
	return 0
}

// parseTemplateEdits is parseFieldEdits's template-side counterpart, over
// template_id[]/template_name[]/qfmt[]/afmt[]/template_position[].
func parseTemplateEdits(w http.ResponseWriter, r *http.Request) ([]db.TemplateEdit, bool) {
	ids := r.PostForm["template_id[]"]
	names := r.PostForm["template_name[]"]
	qfmts := r.PostForm["qfmt[]"]
	afmts := r.PostForm["afmt[]"]
	positions := r.PostForm["template_position[]"]
	if len(ids) != len(names) || len(names) != len(qfmts) || len(names) != len(afmts) || len(names) != len(positions) {
		badRequest(w)
		return nil, false
	}

	type entry struct {
		edit     db.TemplateEdit
		position int
	}
	entries := make([]entry, 0, len(names))
	for i, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		var templateID pgtype.UUID
		if ids[i] != "" {
			if err := templateID.Scan(ids[i]); err != nil {
				badRequest(w)
				return nil, false
			}
		}
		pos, err := strconv.Atoi(positions[i])
		if err != nil {
			badRequest(w)
			return nil, false
		}
		entries = append(entries, entry{
			edit:     db.TemplateEdit{ID: templateID, Name: name, Qfmt: qfmts[i], Afmt: afmts[i]},
			position: pos,
		})
	}
	slices.SortStableFunc(entries, func(a, b entry) int { return cmp.Compare(a.position, b.position) })

	out := make([]db.TemplateEdit, len(entries))
	for i, e := range entries {
		out[i] = e.edit
	}
	return out, true
}

// previewFieldRow/previewTemplateRow give the confirmation page (#89) the same {{.ID}}/{{.Name}}/
// {{.IsRtl}}/{{.Qfmt}}/{{.Afmt}}/{{.Ordinal}} shape web/templates/notetype_form.html already renders
// for db.Field/db.Template on the ordinary edit page, but built from the submitted, already-sorted
// []db.FieldEdit/[]db.TemplateEdit -- .Ordinal here is really "submitted position," not a stored
// row's ordinal, since these fields/templates have not been written yet.
type previewFieldRow struct {
	ID      pgtype.UUID
	Name    string
	IsRtl   bool
	Ordinal int32
}

type previewTemplateRow struct {
	ID      pgtype.UUID
	Name    string
	Qfmt    string
	Afmt    string
	Ordinal int32
}

func previewFields(fields []db.FieldEdit) []previewFieldRow {
	out := make([]previewFieldRow, len(fields))
	for i, f := range fields {
		out[i] = previewFieldRow{ID: f.ID, Name: f.Name, IsRtl: f.IsRTL, Ordinal: int32(i)}
	}
	return out
}

func previewTemplates(templates []db.TemplateEdit) []previewTemplateRow {
	out := make([]previewTemplateRow, len(templates))
	for i, t := range templates {
		out[i] = previewTemplateRow{ID: t.ID, Name: t.Name, Qfmt: t.Qfmt, Afmt: t.Afmt, Ordinal: int32(i)}
	}
	return out
}

// structuralChangePreview is the #89 confirmation page's data: what a structural field/template
// change will discard or add, computed once before the user confirms. AffectedDeckNames is safe
// to render unconditionally: reaching this page requires WRITABLE, which implies can_view on
// every deck holding a note that uses this note type (docs/plans/192-note-type-authority.md).
type structuralChangePreview struct {
	NoteCount            int64
	AffectedDeckNames    []string
	OtherUserCount       int64
	RemovedFieldNames    []string
	RemovedTemplateNames []string
	RemovedCardCount     int64
	AddedTemplateCount   int
	AddedCardEstimate    int64
}

func buildStructuralChangePreview(
	ctx context.Context, q *db.Queries, userID, noteTypeID pgtype.UUID,
	existingFields []db.Field, fields []db.FieldEdit,
	existingTemplates []db.Template, templates []db.TemplateEdit,
	noteCount int64,
) (structuralChangePreview, error) {
	otherUserCount, err := q.NoteTypeOtherUserCount(ctx, db.NoteTypeOtherUserCountParams{NoteTypeID: noteTypeID, OwnerID: userID})
	if err != nil {
		return structuralChangePreview{}, err
	}
	decksUsingNT, err := q.ListDecksUsingNoteType(ctx, db.ListDecksUsingNoteTypeParams{UserID: userID, NoteTypeID: noteTypeID})
	if err != nil {
		return structuralChangePreview{}, err
	}
	deckNames := make([]string, len(decksUsingNT))
	for i, d := range decksUsingNT {
		deckNames[i] = d.Name
	}

	submittedFieldIDs := make(map[pgtype.UUID]bool, len(fields))
	for _, f := range fields {
		if f.ID.Valid {
			submittedFieldIDs[f.ID] = true
		}
	}
	var removedFieldNames []string
	for _, f := range existingFields {
		if !submittedFieldIDs[f.ID] {
			removedFieldNames = append(removedFieldNames, f.Name)
		}
	}

	submittedTemplateIDs := make(map[pgtype.UUID]bool, len(templates))
	for _, t := range templates {
		if t.ID.Valid {
			submittedTemplateIDs[t.ID] = true
		}
	}
	var removedTemplateNames []string
	var removedTemplateIDs []pgtype.UUID
	for _, t := range existingTemplates {
		if !submittedTemplateIDs[t.ID] {
			removedTemplateNames = append(removedTemplateNames, t.Name)
			removedTemplateIDs = append(removedTemplateIDs, t.ID)
		}
	}

	var removedCardCount int64
	if len(removedTemplateIDs) > 0 {
		removedCardCount, err = q.CountCardsForTemplates(ctx, removedTemplateIDs)
		if err != nil {
			return structuralChangePreview{}, err
		}
	}

	addedTemplateCount := 0
	for _, t := range templates {
		if !t.ID.Valid {
			addedTemplateCount++
		}
	}

	return structuralChangePreview{
		NoteCount:            noteCount,
		AffectedDeckNames:    deckNames,
		OtherUserCount:       otherUserCount,
		RemovedFieldNames:    removedFieldNames,
		RemovedTemplateNames: removedTemplateNames,
		RemovedCardCount:     removedCardCount,
		AddedTemplateCount:   addedTemplateCount,
		AddedCardEstimate:    int64(addedTemplateCount) * noteCount,
	}, nil
}

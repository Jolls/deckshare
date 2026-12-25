package http

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/Jolls/deckshare/internal/auth"
)

// newNoteTypeBody's name is "Basic2", not "Basic" -- every test user already has a seeded
// "Basic" note type from signup (#97), so tests that create their own must use a name that
// doesn't collide with it.
func newNoteTypeBody() string {
	v := url.Values{}
	v.Set("name", "Basic2")
	v.Set("css", "")
	v.Add("field_name[]", "Front")
	v.Add("field_name[]", "Back")
	v.Add("template_name[]", "Card 1")
	v.Add("qfmt[]", "{{Front}}")
	v.Add("afmt[]", "{{FrontSide}}<hr>{{Back}}")
	return v.Encode()
}

func TestNoteTypeRoutes_GoldenPath(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	w := doRequest(handler, "POST", "/note-types", newNoteTypeBody(), cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST /note-types status = %d, want 303: %s", w.Code, w.Body.String())
	}

	w = doRequest(handler, "GET", "/note-types", "", cookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /note-types status = %d, want 200", w.Code)
	}

	var noteTypeID string
	if err := tx.QueryRow(context.Background(), `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("note type row should exist: %v", err)
	}
	if countRows(t, tx, `SELECT count(*) FROM fields WHERE note_type_id = $1`, noteTypeID) != 2 {
		t.Error("both fields should have been created")
	}
	if countRows(t, tx, `SELECT count(*) FROM templates WHERE note_type_id = $1`, noteTypeID) != 1 {
		t.Error("template should have been created")
	}
}

// A note type structural edit (remove/reorder a field or template) once the note type has notes
// (#89) shows a confirmation page instead of applying immediately, and applies nothing until the
// caller resubmits with confirm_structural_change=1.
func TestNoteTypeEdit_StructuralChangeWithNotes_RequiresConfirmation(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()

	doRequest(handler, "POST", "/note-types", newNoteTypeBody(), cookie, "http://example.com")

	var noteTypeID, frontFieldID, templateID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM fields WHERE note_type_id = $1 ORDER BY ordinal LIMIT 1`, noteTypeID).Scan(&frontFieldID); err != nil {
		t.Fatalf("lookup field: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM templates WHERE note_type_id = $1`, noteTypeID).Scan(&templateID); err != nil {
		t.Fatalf("lookup template: %v", err)
	}

	w := doRequest(handler, "POST", "/decks", "name=D", cookie, "http://example.com")
	deckPath := w.Header().Get("Location")
	noteBody := url.Values{}
	noteBody.Set("note_type_id", noteTypeID)
	noteBody.Add("field[]", "Q")
	noteBody.Add("field[]", "A")
	w = doRequest(handler, "POST", deckPath+"/notes", noteBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("create note status = %d, want 303: %s", w.Code, w.Body.String())
	}

	// Attempt to remove the "Back" field (omit its field_id[]/field_name[] pair) while a note exists.
	editBody := url.Values{}
	editBody.Set("name", "Basic2")
	editBody.Set("css", "")
	editBody.Add("field_id[]", frontFieldID)
	editBody.Add("field_name[]", "Front")
	editBody.Add("field_position[]", "0")
	editBody.Add("template_id[]", templateID)
	editBody.Add("template_name[]", "Card 1")
	editBody.Add("qfmt[]", "{{Front}}")
	editBody.Add("afmt[]", "{{FrontSide}}<hr>{{Back}}")
	editBody.Add("template_position[]", "0")
	w = doRequest(handler, "POST", "/note-types/"+noteTypeID+"/edit", editBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (preview page): %s", w.Code, w.Body.String())
	}
	if countRows(t, tx, `SELECT count(*) FROM fields WHERE note_type_id = $1`, noteTypeID) != 2 {
		t.Error("no field should have been removed without confirmation")
	}

	editBody.Set("confirm_structural_change", "1")
	w = doRequest(handler, "POST", "/note-types/"+noteTypeID+"/edit", editBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("confirmed edit status = %d, want 303: %s", w.Code, w.Body.String())
	}
	if countRows(t, tx, `SELECT count(*) FROM fields WHERE note_type_id = $1`, noteTypeID) != 1 {
		t.Error("the Back field should have been removed after confirmation")
	}
	var fieldsJSON string
	if err := tx.QueryRow(ctx, `SELECT fields::text FROM notes WHERE note_type_id = $1`, noteTypeID).Scan(&fieldsJSON); err != nil {
		t.Fatalf("select note fields: %v", err)
	}
	if fieldsJSON != `["Q"]` {
		t.Errorf("note fields = %s, want [\"Q\"] (Back's value discarded)", fieldsJSON)
	}
}

// A malformed field_id[]/template_id[] (not empty, not a valid UUID -- e.g. a forged or
// corrupted submission) must be rejected, not silently coerced into an "append" via a discarded
// Scan error.
func TestNoteTypeEdit_MalformedFieldID_400(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()

	doRequest(handler, "POST", "/note-types", newNoteTypeBody(), cookie, "http://example.com")
	var noteTypeID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}

	editBody := url.Values{}
	editBody.Set("name", "Basic2")
	editBody.Set("css", "")
	editBody.Add("field_id[]", "not-a-uuid")
	editBody.Add("field_name[]", "Front")
	w := doRequest(handler, "POST", "/note-types/"+noteTypeID+"/edit", editBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", w.Code)
	}
}

// Renaming a note type to collide with another of the caller's note types must 409, not 500.
func TestNoteTypeEdit_DuplicateName_409(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()

	doRequest(handler, "POST", "/note-types", newNoteTypeBody(), cookie, "http://example.com")
	other := url.Values{}
	other.Set("name", "Other")
	other.Set("css", "")
	other.Add("field_name[]", "Solo")
	other.Add("template_name[]", "Card 1")
	other.Add("qfmt[]", "{{Solo}}")
	other.Add("afmt[]", "{{Solo}}")
	doRequest(handler, "POST", "/note-types", other.Encode(), cookie, "http://example.com")

	var otherID, soloFieldID, soloTemplateID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Other'`).Scan(&otherID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM fields WHERE note_type_id = $1`, otherID).Scan(&soloFieldID); err != nil {
		t.Fatalf("lookup field: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM templates WHERE note_type_id = $1`, otherID).Scan(&soloTemplateID); err != nil {
		t.Fatalf("lookup template: %v", err)
	}

	editBody := url.Values{}
	editBody.Set("name", "Basic2") // collides with the first note type
	editBody.Set("css", "")
	editBody.Add("field_id[]", soloFieldID)
	editBody.Add("field_name[]", "Solo")
	editBody.Add("field_position[]", "0")
	editBody.Add("template_id[]", soloTemplateID)
	editBody.Add("template_name[]", "Card 1")
	editBody.Add("qfmt[]", "{{Solo}}")
	editBody.Add("afmt[]", "{{Solo}}")
	editBody.Add("template_position[]", "0")
	w := doRequest(handler, "POST", "/note-types/"+otherID+"/edit", editBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusConflict {
		t.Errorf("status = %d, want 409: %s", w.Code, w.Body.String())
	}
}

// Inserting a new field in the middle of the submitted list (not just appending at the end) must
// land at the submitted position, not silently at the end of the stored order.
func TestNoteTypeEdit_InsertFieldInMiddle_LandsAtSubmittedPosition(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()

	doRequest(handler, "POST", "/note-types", newNoteTypeBody(), cookie, "http://example.com")
	var noteTypeID, frontID, backID, templateID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM fields WHERE note_type_id = $1 AND name = 'Front'`, noteTypeID).Scan(&frontID); err != nil {
		t.Fatalf("lookup field: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM fields WHERE note_type_id = $1 AND name = 'Back'`, noteTypeID).Scan(&backID); err != nil {
		t.Fatalf("lookup field: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM templates WHERE note_type_id = $1`, noteTypeID).Scan(&templateID); err != nil {
		t.Fatalf("lookup template: %v", err)
	}

	editBody := url.Values{}
	editBody.Set("name", "Basic2")
	editBody.Set("css", "")
	editBody.Add("field_id[]", frontID)
	editBody.Add("field_name[]", "Front")
	editBody.Add("field_position[]", "0")
	editBody.Add("field_id[]", "") // new field inserted between Front and Back
	editBody.Add("field_name[]", "Middle")
	editBody.Add("field_position[]", "1")
	editBody.Add("field_id[]", backID)
	editBody.Add("field_name[]", "Back")
	editBody.Add("field_position[]", "2")
	editBody.Add("template_id[]", templateID)
	editBody.Add("template_name[]", "Card 1")
	editBody.Add("qfmt[]", "{{Front}}")
	editBody.Add("afmt[]", "{{FrontSide}}<hr>{{Back}}")
	editBody.Add("template_position[]", "0")
	w := doRequest(handler, "POST", "/note-types/"+noteTypeID+"/edit", editBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("edit status = %d, want 303: %s", w.Code, w.Body.String())
	}

	rows, err := tx.Query(ctx, `SELECT name FROM fields WHERE note_type_id = $1 ORDER BY ordinal`, noteTypeID)
	if err != nil {
		t.Fatalf("query fields: %v", err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatalf("scan: %v", err)
		}
		names = append(names, n)
	}
	want := []string{"Front", "Middle", "Back"}
	if len(names) != len(want) {
		t.Fatalf("field order = %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Errorf("field order = %v, want %v", names, want)
			break
		}
	}
}

func TestNoteTypeRoutes_AccessControl(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	strangerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()

	doRequest(handler, "POST", "/note-types", newNoteTypeBody(), ownerCookie, "http://example.com")
	var noteTypeID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}

	w := doRequest(handler, "GET", "/note-types/"+noteTypeID+"/edit", "", strangerCookie, "")
	if w.Code != http.StatusNotFound {
		t.Errorf("stranger GET edit status = %d, want 404", w.Code)
	}
	w = doRequest(handler, "POST", "/note-types/"+noteTypeID+"/delete", "", strangerCookie, "http://example.com")
	if w.Code != http.StatusNotFound {
		t.Errorf("stranger POST delete status = %d, want 404", w.Code)
	}

	// #89: a stranger's structural edit attempt (with or without confirm_structural_change) must
	// still 404 -- note-type ownership is the only gate (§10's "no new gate" decision), and this
	// confirms it wasn't accidentally loosened.
	var frontFieldID, templateID string
	if err := tx.QueryRow(ctx, `SELECT id FROM fields WHERE note_type_id = $1 ORDER BY ordinal LIMIT 1`, noteTypeID).Scan(&frontFieldID); err != nil {
		t.Fatalf("lookup field: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM templates WHERE note_type_id = $1`, noteTypeID).Scan(&templateID); err != nil {
		t.Fatalf("lookup template: %v", err)
	}
	structuralBody := url.Values{}
	structuralBody.Set("name", "Basic2")
	structuralBody.Set("css", "")
	structuralBody.Add("field_id[]", frontFieldID)
	structuralBody.Add("field_name[]", "Front")
	structuralBody.Add("field_position[]", "0")
	structuralBody.Add("template_id[]", templateID)
	structuralBody.Add("template_name[]", "Card 1")
	structuralBody.Add("qfmt[]", "{{Front}}")
	structuralBody.Add("afmt[]", "{{FrontSide}}<hr>{{Back}}")
	structuralBody.Add("template_position[]", "0")
	for _, confirm := range []string{"", "1"} {
		body := url.Values{}
		for k, v := range structuralBody {
			body[k] = v
		}
		if confirm != "" {
			body.Set("confirm_structural_change", confirm)
		}
		w = doRequest(handler, "POST", "/note-types/"+noteTypeID+"/edit", body.Encode(), strangerCookie, "http://example.com")
		if w.Code != http.StatusNotFound {
			t.Errorf("stranger structural edit (confirm=%q) status = %d, want 404", confirm, w.Code)
		}
	}
	if countRows(t, tx, `SELECT count(*) FROM fields WHERE note_type_id = $1`, noteTypeID) != 2 {
		t.Error("stranger's structural edit attempts should not have changed anything")
	}
}

// A cloze note type must never end up with more than one template: desiredCards's cloze branch
// only ever addresses the first template, so a second one creates cards that a later edit's
// SyncNoteCards treats as undesired and deletes -- discarding user_card_state/review_log.
func TestNoteTypeEdit_RejectsSecondTemplateOnClozeNoteType(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()

	ntBody := url.Values{}
	ntBody.Set("name", "Cloze2")
	ntBody.Set("css", "")
	ntBody.Add("is_cloze", "on")
	ntBody.Add("field_name[]", "Text")
	ntBody.Add("template_name[]", "Cloze")
	ntBody.Add("qfmt[]", "{{cloze:Text}}")
	ntBody.Add("afmt[]", "{{cloze:Text}}")
	doRequest(handler, "POST", "/note-types", ntBody.Encode(), cookie, "http://example.com")

	var noteTypeID, templateID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Cloze2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup cloze note type: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM templates WHERE note_type_id = $1`, noteTypeID).Scan(&templateID); err != nil {
		t.Fatalf("lookup template: %v", err)
	}

	editBody := url.Values{}
	editBody.Set("name", "Cloze2")
	editBody.Set("css", "")
	editBody.Add("template_id[]", templateID)
	editBody.Add("template_name[]", "Cloze")
	editBody.Add("qfmt[]", "{{cloze:Text}}")
	editBody.Add("afmt[]", "{{cloze:Text}}")
	editBody.Add("template_id[]", "") // append attempt: a second template
	editBody.Add("template_name[]", "Cloze 2")
	editBody.Add("qfmt[]", "{{cloze:Text}}")
	editBody.Add("afmt[]", "{{cloze:Text}}")
	w := doRequest(handler, "POST", "/note-types/"+noteTypeID+"/edit", editBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", w.Code)
	}
	if countRows(t, tx, `SELECT count(*) FROM templates WHERE note_type_id = $1`, noteTypeID) != 1 {
		t.Error("cloze note type should still have exactly one template")
	}
}

// #89: a template reorder confirmed while the note type has notes must keep each card's id and
// template_id fixed and only move cards.ordinal -- the end-to-end version of
// TestRemapNoteTypeCards_ReorderKeepsCardIdentityAndRepointsOrdinal, through the HTTP confirm flow.
func TestNoteTypeEdit_TemplateReorderWithNotes_PreservesCardIdentityAcrossConfirm(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()

	doRequest(handler, "POST", "/note-types", newReversedNoteTypeBody("Reversed2"), cookie, "http://example.com")
	var noteTypeID, frontID, backID, template1ID, template2ID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Reversed2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM fields WHERE note_type_id = $1 AND name = 'Front'`, noteTypeID).Scan(&frontID); err != nil {
		t.Fatalf("lookup field: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM fields WHERE note_type_id = $1 AND name = 'Back'`, noteTypeID).Scan(&backID); err != nil {
		t.Fatalf("lookup field: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM templates WHERE note_type_id = $1 AND name = 'Card 1'`, noteTypeID).Scan(&template1ID); err != nil {
		t.Fatalf("lookup template 1: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM templates WHERE note_type_id = $1 AND name = 'Card 2'`, noteTypeID).Scan(&template2ID); err != nil {
		t.Fatalf("lookup template 2: %v", err)
	}

	w := doRequest(handler, "POST", "/decks", "name=D", cookie, "http://example.com")
	deckPath := w.Header().Get("Location")
	noteBody := url.Values{}
	noteBody.Set("note_type_id", noteTypeID)
	noteBody.Add("field[]", "Q")
	noteBody.Add("field[]", "A")
	w = doRequest(handler, "POST", deckPath+"/notes", noteBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("create note status = %d, want 303: %s", w.Code, w.Body.String())
	}

	var card1ID, card2ID string
	if err := tx.QueryRow(ctx, `SELECT id FROM cards WHERE template_id = $1`, template1ID).Scan(&card1ID); err != nil {
		t.Fatalf("lookup card1: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM cards WHERE template_id = $1`, template2ID).Scan(&card2ID); err != nil {
		t.Fatalf("lookup card2: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO user_card_state (user_id, card_id, due) VALUES ((SELECT owner_id FROM note_types WHERE id = $1), $2, now())`, noteTypeID, card1ID); err != nil {
		t.Fatalf("seed user_card_state: %v", err)
	}

	// Swap templates: Card 2 to position 0, Card 1 to position 1.
	editBody := url.Values{}
	editBody.Set("name", "Reversed2")
	editBody.Set("css", "")
	editBody.Add("field_id[]", frontID)
	editBody.Add("field_name[]", "Front")
	editBody.Add("field_position[]", "0")
	editBody.Add("field_id[]", backID)
	editBody.Add("field_name[]", "Back")
	editBody.Add("field_position[]", "1")
	editBody.Add("template_id[]", template2ID)
	editBody.Add("template_name[]", "Card 2")
	editBody.Add("qfmt[]", "{{Back}}")
	editBody.Add("afmt[]", "{{FrontSide}}<hr>{{Front}}")
	editBody.Add("template_position[]", "0")
	editBody.Add("template_id[]", template1ID)
	editBody.Add("template_name[]", "Card 1")
	editBody.Add("qfmt[]", "{{Front}}")
	editBody.Add("afmt[]", "{{FrontSide}}<hr>{{Back}}")
	editBody.Add("template_position[]", "1")
	editBody.Add("confirm_structural_change", "1")
	w = doRequest(handler, "POST", "/note-types/"+noteTypeID+"/edit", editBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("edit status = %d, want 303: %s", w.Code, w.Body.String())
	}

	var ord1, ord2 int32
	var tid1, tid2 string
	if err := tx.QueryRow(ctx, `SELECT ordinal, template_id FROM cards WHERE id = $1`, card1ID).Scan(&ord1, &tid1); err != nil {
		t.Fatalf("select card1: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT ordinal, template_id FROM cards WHERE id = $1`, card2ID).Scan(&ord2, &tid2); err != nil {
		t.Fatalf("select card2: %v", err)
	}
	if ord1 != 1 || tid1 != template1ID {
		t.Errorf("card1: ordinal=%d template_id=%s, want ordinal=1 template_id=%s (fixed identity)", ord1, tid1, template1ID)
	}
	if ord2 != 0 || tid2 != template2ID {
		t.Errorf("card2: ordinal=%d template_id=%s, want ordinal=0 template_id=%s (fixed identity)", ord2, tid2, template2ID)
	}
	if countRows(t, tx, `SELECT count(*) FROM user_card_state WHERE card_id = $1`, card1ID) != 1 {
		t.Error("card1's user_card_state should survive the reorder untouched")
	}
}

// #89, end-to-end version of TestRemapNoteTypeCards_RemovedTemplate...: removing a template while
// the note type has notes, through the confirm flow, must delete the backed cards (cascading
// user_card_state) and leave review_log orphaned, not deleted.
func TestNoteTypeEdit_TemplateRemovalWithNotes_DeletesCardsOrphansReviewLog(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()

	doRequest(handler, "POST", "/note-types", newReversedNoteTypeBody("Reversed2"), cookie, "http://example.com")
	var noteTypeID, frontID, backID, template1ID, template2ID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Reversed2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM fields WHERE note_type_id = $1 AND name = 'Front'`, noteTypeID).Scan(&frontID); err != nil {
		t.Fatalf("lookup field: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM fields WHERE note_type_id = $1 AND name = 'Back'`, noteTypeID).Scan(&backID); err != nil {
		t.Fatalf("lookup field: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM templates WHERE note_type_id = $1 AND name = 'Card 1'`, noteTypeID).Scan(&template1ID); err != nil {
		t.Fatalf("lookup template 1: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM templates WHERE note_type_id = $1 AND name = 'Card 2'`, noteTypeID).Scan(&template2ID); err != nil {
		t.Fatalf("lookup template 2: %v", err)
	}

	w := doRequest(handler, "POST", "/decks", "name=D", cookie, "http://example.com")
	deckPath := w.Header().Get("Location")
	noteBody := url.Values{}
	noteBody.Set("note_type_id", noteTypeID)
	noteBody.Add("field[]", "Q")
	noteBody.Add("field[]", "A")
	w = doRequest(handler, "POST", deckPath+"/notes", noteBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("create note status = %d, want 303: %s", w.Code, w.Body.String())
	}

	var card2ID string
	if err := tx.QueryRow(ctx, `SELECT id FROM cards WHERE template_id = $1`, template2ID).Scan(&card2ID); err != nil {
		t.Fatalf("lookup card2: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO user_card_state (user_id, card_id, due) VALUES ((SELECT owner_id FROM note_types WHERE id = $1), $2, now())`, noteTypeID, card2ID); err != nil {
		t.Fatalf("seed user_card_state: %v", err)
	}
	var reviewLogID string
	if err := tx.QueryRow(ctx, `INSERT INTO review_log
			(user_id, card_id, rating, reviewed_at, state_before, learning_steps_before, elapsed_days_before, scheduled_days_after, review_kind)
		VALUES ((SELECT owner_id FROM note_types WHERE id = $1), $2, 3, now(), 0, 0, 0, 0, 0) RETURNING id`, noteTypeID, card2ID).Scan(&reviewLogID); err != nil {
		t.Fatalf("seed review_log: %v", err)
	}

	// Remove Card 2 -- only Card 1 is submitted.
	editBody := url.Values{}
	editBody.Set("name", "Reversed2")
	editBody.Set("css", "")
	editBody.Add("field_id[]", frontID)
	editBody.Add("field_name[]", "Front")
	editBody.Add("field_position[]", "0")
	editBody.Add("field_id[]", backID)
	editBody.Add("field_name[]", "Back")
	editBody.Add("field_position[]", "1")
	editBody.Add("template_id[]", template1ID)
	editBody.Add("template_name[]", "Card 1")
	editBody.Add("qfmt[]", "{{Front}}")
	editBody.Add("afmt[]", "{{FrontSide}}<hr>{{Back}}")
	editBody.Add("template_position[]", "0")

	w = doRequest(handler, "POST", "/note-types/"+noteTypeID+"/edit", editBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (preview page): %s", w.Code, w.Body.String())
	}
	if countRows(t, tx, `SELECT count(*) FROM cards WHERE id = $1`, card2ID) != 1 {
		t.Error("card2 should not have been removed without confirmation")
	}

	editBody.Set("confirm_structural_change", "1")
	w = doRequest(handler, "POST", "/note-types/"+noteTypeID+"/edit", editBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("confirmed edit status = %d, want 303: %s", w.Code, w.Body.String())
	}
	if countRows(t, tx, `SELECT count(*) FROM cards WHERE id = $1`, card2ID) != 0 {
		t.Error("card2 should be gone after confirmation")
	}
	if countRows(t, tx, `SELECT count(*) FROM user_card_state WHERE card_id = $1`, card2ID) != 0 {
		t.Error("user_card_state should have cascaded away")
	}
	if countRows(t, tx, `SELECT count(*) FROM review_log WHERE id = $1 AND card_id = $2`, reviewLogID, card2ID) != 1 {
		t.Error("review_log should survive, orphaned, with card_id unchanged")
	}
	if countRows(t, tx, `SELECT count(*) FROM templates WHERE id = $1`, template2ID) != 0 {
		t.Error("the now-cardless template row should also be gone")
	}
}

// A pure rename and a pure trailing append while notes exist must apply immediately, with no
// confirmation page -- regression guard against the #89 confirmation gate becoming too broad.
func TestNoteTypeEdit_PureAppendOrRenameWithNotes_NoConfirmationNeeded(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()

	deckPath := setupDeckAndNoteType(t, handler, cookie)
	var noteTypeID, frontID, backID, templateID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM fields WHERE note_type_id = $1 AND name = 'Front'`, noteTypeID).Scan(&frontID); err != nil {
		t.Fatalf("lookup field: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM fields WHERE note_type_id = $1 AND name = 'Back'`, noteTypeID).Scan(&backID); err != nil {
		t.Fatalf("lookup field: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM templates WHERE note_type_id = $1`, noteTypeID).Scan(&templateID); err != nil {
		t.Fatalf("lookup template: %v", err)
	}

	noteBody := url.Values{}
	noteBody.Set("note_type_id", noteTypeID)
	noteBody.Add("field[]", "Q")
	noteBody.Add("field[]", "A")
	w := doRequest(handler, "POST", deckPath+"/notes", noteBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("create note status = %d, want 303: %s", w.Code, w.Body.String())
	}

	editBody := url.Values{}
	editBody.Set("name", "Basic2")
	editBody.Set("css", "")
	editBody.Add("field_id[]", frontID)
	editBody.Add("field_name[]", "Front Renamed")
	editBody.Add("field_position[]", "0")
	editBody.Add("field_id[]", backID)
	editBody.Add("field_name[]", "Back")
	editBody.Add("field_position[]", "1")
	editBody.Add("field_id[]", "")
	editBody.Add("field_name[]", "Extra")
	editBody.Add("field_position[]", "2")
	editBody.Add("template_id[]", templateID)
	editBody.Add("template_name[]", "Card 1")
	editBody.Add("qfmt[]", "{{Front}}")
	editBody.Add("afmt[]", "{{FrontSide}}<hr>{{Back}}")
	editBody.Add("template_position[]", "0")
	w = doRequest(handler, "POST", "/note-types/"+noteTypeID+"/edit", editBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303 (no confirmation needed): %s", w.Code, w.Body.String())
	}
	if countRows(t, tx, `SELECT count(*) FROM fields WHERE note_type_id = $1`, noteTypeID) != 3 {
		t.Error("the appended field should have been created")
	}
}

// A non-numeric field_position[] (a forged or corrupted submission) must be rejected, not
// silently coerced.
func TestNoteTypeEdit_MalformedFieldPosition_400(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()

	doRequest(handler, "POST", "/note-types", newNoteTypeBody(), cookie, "http://example.com")
	var noteTypeID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}

	editBody := url.Values{}
	editBody.Set("name", "Basic2")
	editBody.Set("css", "")
	editBody.Add("field_id[]", "")
	editBody.Add("field_name[]", "Front")
	editBody.Add("field_position[]", "not-a-number")
	w := doRequest(handler, "POST", "/note-types/"+noteTypeID+"/edit", editBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", w.Code)
	}
}

// A submission that blanks every field name, or every template name, must 400 -- new validation
// #89 adds to the edit path (previously only the create path required at least one of each).
func TestNoteTypeEdit_EmptyFieldsOrTemplates_400(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()

	doRequest(handler, "POST", "/note-types", newNoteTypeBody(), cookie, "http://example.com")
	var noteTypeID, frontID, templateID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM fields WHERE note_type_id = $1 AND name = 'Front'`, noteTypeID).Scan(&frontID); err != nil {
		t.Fatalf("lookup field: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM templates WHERE note_type_id = $1`, noteTypeID).Scan(&templateID); err != nil {
		t.Fatalf("lookup template: %v", err)
	}

	t.Run("all fields blank", func(t *testing.T) {
		editBody := url.Values{}
		editBody.Set("name", "Basic2")
		editBody.Set("css", "")
		editBody.Add("field_id[]", frontID)
		editBody.Add("field_name[]", "")
		editBody.Add("field_position[]", "0")
		editBody.Add("template_id[]", templateID)
		editBody.Add("template_name[]", "Card 1")
		editBody.Add("qfmt[]", "{{Front}}")
		editBody.Add("afmt[]", "{{FrontSide}}<hr>{{Back}}")
		editBody.Add("template_position[]", "0")
		w := doRequest(handler, "POST", "/note-types/"+noteTypeID+"/edit", editBody.Encode(), cookie, "http://example.com")
		if w.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", w.Code)
		}
	})

	t.Run("all templates blank", func(t *testing.T) {
		editBody := url.Values{}
		editBody.Set("name", "Basic2")
		editBody.Set("css", "")
		editBody.Add("field_id[]", frontID)
		editBody.Add("field_name[]", "Front")
		editBody.Add("field_position[]", "0")
		editBody.Add("template_id[]", templateID)
		editBody.Add("template_name[]", "")
		editBody.Add("qfmt[]", "{{Front}}")
		editBody.Add("afmt[]", "{{FrontSide}}<hr>{{Back}}")
		editBody.Add("template_position[]", "0")
		w := doRequest(handler, "POST", "/note-types/"+noteTypeID+"/edit", editBody.Encode(), cookie, "http://example.com")
		if w.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", w.Code)
		}
	})
}

// The #89-scale version of #138's multiuser regression: a note-type template removal must cascade
// user_card_state and orphan review_log for EVERY user on a shared deck, not just the owner --
// CLAUDE.md §15's "silently corrupts review_log or user_card_state" sev:critical bucket.
func TestNoteTypeEdit_TemplateRemovalWithNotes_MultiuserSchedulingStateSurvives(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerEmail := testEmail()
	ownerCookie := loginCookie(t, tx, a, ownerEmail, "correct-horse-battery")
	mateEmail := testEmail()
	loginCookie(t, tx, a, mateEmail, "correct-horse-battery")
	ctx := context.Background()

	doRequest(handler, "POST", "/note-types", newReversedNoteTypeBody("Reversed2"), ownerCookie, "http://example.com")
	var noteTypeID, frontID, backID, template1ID, template2ID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Reversed2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM fields WHERE note_type_id = $1 AND name = 'Front'`, noteTypeID).Scan(&frontID); err != nil {
		t.Fatalf("lookup field: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM fields WHERE note_type_id = $1 AND name = 'Back'`, noteTypeID).Scan(&backID); err != nil {
		t.Fatalf("lookup field: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM templates WHERE note_type_id = $1 AND name = 'Card 1'`, noteTypeID).Scan(&template1ID); err != nil {
		t.Fatalf("lookup template 1: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM templates WHERE note_type_id = $1 AND name = 'Card 2'`, noteTypeID).Scan(&template2ID); err != nil {
		t.Fatalf("lookup template 2: %v", err)
	}

	w := doRequest(handler, "POST", "/decks", "name=D", ownerCookie, "http://example.com")
	deckPath := w.Header().Get("Location")
	var deckID string
	if err := tx.QueryRow(ctx, `SELECT id FROM decks WHERE name = 'D'`).Scan(&deckID); err != nil {
		t.Fatalf("lookup deck: %v", err)
	}
	mateID := userID(t, ctx, tx, mateEmail)
	if _, err := tx.Exec(ctx,
		`INSERT INTO deck_access (deck_id, user_id, can_view, can_study) VALUES ($1, $2, true, true)`,
		deckID, mateID); err != nil {
		t.Fatalf("grant mate access: %v", err)
	}

	noteBody := url.Values{}
	noteBody.Set("note_type_id", noteTypeID)
	noteBody.Add("field[]", "Q")
	noteBody.Add("field[]", "A")
	w = doRequest(handler, "POST", deckPath+"/notes", noteBody.Encode(), ownerCookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("create note status = %d, want 303: %s", w.Code, w.Body.String())
	}

	var survivingCardID, removedCardID string
	if err := tx.QueryRow(ctx, `SELECT id FROM cards WHERE template_id = $1`, template1ID).Scan(&survivingCardID); err != nil {
		t.Fatalf("lookup surviving card: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM cards WHERE template_id = $1`, template2ID).Scan(&removedCardID); err != nil {
		t.Fatalf("lookup removed card: %v", err)
	}

	ownerID := userID(t, ctx, tx, ownerEmail)
	reviewLogIDs := map[string]string{}
	for _, u := range []string{ownerID, mateID} {
		for _, c := range []string{survivingCardID, removedCardID} {
			if _, err := tx.Exec(ctx, `INSERT INTO user_card_state (user_id, card_id, due) VALUES ($1, $2, now())`, u, c); err != nil {
				t.Fatalf("seed user_card_state(%s,%s): %v", u, c, err)
			}
			var rl string
			if err := tx.QueryRow(ctx, `INSERT INTO review_log
					(user_id, card_id, rating, reviewed_at, state_before, learning_steps_before, elapsed_days_before, scheduled_days_after, review_kind)
				VALUES ($1, $2, 3, now(), 0, 0, 0, 0, 0) RETURNING id`, u, c).Scan(&rl); err != nil {
				t.Fatalf("seed review_log(%s,%s): %v", u, c, err)
			}
			reviewLogIDs[u+c] = rl
		}
	}

	editBody := url.Values{}
	editBody.Set("name", "Reversed2")
	editBody.Set("css", "")
	editBody.Add("field_id[]", frontID)
	editBody.Add("field_name[]", "Front")
	editBody.Add("field_position[]", "0")
	editBody.Add("field_id[]", backID)
	editBody.Add("field_name[]", "Back")
	editBody.Add("field_position[]", "1")
	editBody.Add("template_id[]", template1ID)
	editBody.Add("template_name[]", "Card 1")
	editBody.Add("qfmt[]", "{{Front}}")
	editBody.Add("afmt[]", "{{FrontSide}}<hr>{{Back}}")
	editBody.Add("template_position[]", "0")
	editBody.Add("confirm_structural_change", "1")
	w = doRequest(handler, "POST", "/note-types/"+noteTypeID+"/edit", editBody.Encode(), ownerCookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("confirmed edit status = %d, want 303: %s", w.Code, w.Body.String())
	}

	for _, u := range []string{ownerID, mateID} {
		if countRows(t, tx, `SELECT count(*) FROM user_card_state WHERE user_id = $1 AND card_id = $2`, u, survivingCardID) != 1 {
			t.Errorf("user %s: surviving card's user_card_state should be untouched", u)
		}
		if countRows(t, tx, `SELECT count(*) FROM user_card_state WHERE user_id = $1 AND card_id = $2`, u, removedCardID) != 0 {
			t.Errorf("user %s: removed card's user_card_state should be gone", u)
		}
		rl := reviewLogIDs[u+removedCardID]
		if countRows(t, tx, `SELECT count(*) FROM review_log WHERE id = $1 AND card_id = $2`, rl, removedCardID) != 1 {
			t.Errorf("user %s: removed card's review_log should survive, orphaned", u)
		}
	}
}

// grantEditor inserts a can_view+can_edit_content deck_access row directly -- the docs/plans/
// 192-note-type-authority.md WRITABLE tests' fixture shape for a collaborator who can edit
// content on a deck but was granted nothing else.
func grantEditor(t *testing.T, tx pgx.Tx, deckID, userID string) {
	t.Helper()
	if _, err := tx.Exec(context.Background(),
		`INSERT INTO deck_access (deck_id, user_id, can_view, can_edit_content) VALUES ($1, $2, true, true)`, deckID, userID); err != nil {
		t.Fatalf("grant editor access: %v", err)
	}
}

// setupNoteTypeAcrossTwoDecks creates two decks (A named "D" via setupDeckAndNoteType, B named
// "SecretDeck") and one note type ("Basic2") with one note in each deck -- the fixture the #192
// WRITABLE/multi-deck tests below share. B's distinctive name makes an accidental substring match
// in a denial message easy to catch.
func setupNoteTypeAcrossTwoDecks(t *testing.T, tx pgx.Tx, handler http.Handler, ownerCookie *http.Cookie) (noteTypeID, deckAID, deckBID string) {
	t.Helper()
	ctx := context.Background()

	deckPathA := setupDeckAndNoteType(t, handler, ownerCookie)
	deckAID = strings.TrimPrefix(deckPathA, "/decks/")

	w := doRequest(handler, "POST", "/decks", "name=SecretDeck", ownerCookie, "http://example.com")
	deckPathB := w.Header().Get("Location")
	deckBID = strings.TrimPrefix(deckPathB, "/decks/")

	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}
	addNotes(t, handler, ownerCookie, deckPathA, noteTypeID, 1)
	addNotes(t, handler, ownerCookie, deckPathB, noteTypeID, 1)
	return noteTypeID, deckAID, deckBID
}

// renameNoteTypeEditBody builds a pure-rename edit submission against newNoteTypeBody's two
// fields (Front, Back) and one template -- submitting both fields at their existing ordinals
// keeps this a non-structural change, so it applies without a confirmation step.
func renameNoteTypeEditBody(name, frontFieldID, backFieldID, templateID string) url.Values {
	v := url.Values{}
	v.Set("name", name)
	v.Set("css", "")
	v.Add("field_id[]", frontFieldID)
	v.Add("field_name[]", "Front")
	v.Add("field_position[]", "0")
	v.Add("field_id[]", backFieldID)
	v.Add("field_name[]", "Back")
	v.Add("field_position[]", "1")
	v.Add("template_id[]", templateID)
	v.Add("template_name[]", "Card 1")
	v.Add("qfmt[]", "{{Front}}")
	v.Add("afmt[]", "{{FrontSide}}<hr>{{Back}}")
	v.Add("template_position[]", "0")
	return v
}

func lookupFieldAndTemplate(t *testing.T, tx pgx.Tx, noteTypeID string) (frontFieldID, backFieldID, templateID string) {
	t.Helper()
	ctx := context.Background()
	if err := tx.QueryRow(ctx, `SELECT id FROM fields WHERE note_type_id = $1 AND name = 'Front'`, noteTypeID).Scan(&frontFieldID); err != nil {
		t.Fatalf("lookup Front field: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM fields WHERE note_type_id = $1 AND name = 'Back'`, noteTypeID).Scan(&backFieldID); err != nil {
		t.Fatalf("lookup Back field: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM templates WHERE note_type_id = $1`, noteTypeID).Scan(&templateID); err != nil {
		t.Fatalf("lookup template: %v", err)
	}
	return frontFieldID, backFieldID, templateID
}

// #192 test 1, the classroom case and the point of the rule: a note type backing notes in decks
// A and B is WRITABLE only for someone who can edit content in both. A collaborator who can edit
// content on A alone is denied, and the notetypes list's denial reason must not name B, which
// they cannot see.
func TestNoteTypeAccess_ClassroomCase_EditDeniedWithoutNamingInvisibleBlockingDeck(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	mateEmail := testEmail()
	mateCookie := loginCookie(t, tx, a, mateEmail, "correct-horse-battery")
	ctx := context.Background()
	mateID := userID(t, ctx, tx, mateEmail)

	noteTypeID, deckAID, _ := setupNoteTypeAcrossTwoDecks(t, tx, handler, ownerCookie)
	grantEditor(t, tx, deckAID, mateID)

	w := doRequest(handler, "GET", "/note-types", "", mateCookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /note-types status = %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "SecretDeck") {
		t.Errorf("denial reason must not name deck B, which mate cannot see: %s", w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "1 deck you don&#39;t have access to") {
		t.Errorf("denial reason should count the invisible blocking deck: %s", w.Body.String())
	}

	frontID, backID, templateID := lookupFieldAndTemplate(t, tx, noteTypeID)
	w = doRequest(handler, "POST", "/note-types/"+noteTypeID+"/edit",
		renameNoteTypeEditBody("Renamed", frontID, backID, templateID).Encode(), mateCookie, "http://example.com")
	if w.Code != http.StatusNotFound {
		t.Errorf("edit status = %d, want 404 (deck B blocks WRITABLE)", w.Code)
	}
}

// The denial reason can name a visible blocking deck and count an invisible one in the same
// message -- both branches of noteTypeDenialReason firing together. This is also what
// cmd/seed's fixtures show for real: "Basic" backs notes in Teacher A Solo (a student has no
// access at all) and Shared Classroom (view-only for a student), so a student's reason on a
// seeded dev DB reads the same way.
func TestNoteTypeAccess_ClassroomCase_DenialReasonMixesNamedAndCountedBlockingDecks(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	mateEmail := testEmail()
	mateCookie := loginCookie(t, tx, a, mateEmail, "correct-horse-battery")
	ctx := context.Background()
	mateID := userID(t, ctx, tx, mateEmail)

	_, deckAID, _ := setupNoteTypeAcrossTwoDecks(t, tx, handler, ownerCookie)
	grantViewer(t, tx, deckAID, mateID) // visible (can_view), but not editable -- a named blocker

	w := doRequest(handler, "GET", "/note-types", "", mateCookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /note-types status = %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "D, which you can&#39;t edit content in") {
		t.Errorf("denial reason should name the visible blocking deck: %s", body)
	}
	if !strings.Contains(body, "1 deck you don&#39;t have access to") {
		t.Errorf("denial reason should also count the invisible blocking deck: %s", body)
	}
	if strings.Contains(body, "SecretDeck") {
		t.Errorf("denial reason must not name deck B, which mate cannot see: %s", body)
	}
}

// #192 test 2: the same fixture, but the collaborator can edit content on both A and B -- WRITABLE
// holds and the edit applies.
func TestNoteTypeAccess_ClassroomCase_EditAllowedWhenBothDecksEditable(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	mateEmail := testEmail()
	mateCookie := loginCookie(t, tx, a, mateEmail, "correct-horse-battery")
	ctx := context.Background()
	mateID := userID(t, ctx, tx, mateEmail)

	noteTypeID, deckAID, deckBID := setupNoteTypeAcrossTwoDecks(t, tx, handler, ownerCookie)
	grantEditor(t, tx, deckAID, mateID)
	grantEditor(t, tx, deckBID, mateID)

	frontID, backID, templateID := lookupFieldAndTemplate(t, tx, noteTypeID)
	w := doRequest(handler, "POST", "/note-types/"+noteTypeID+"/edit",
		renameNoteTypeEditBody("Renamed", frontID, backID, templateID).Encode(), mateCookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("edit status = %d, want 303: %s", w.Code, w.Body.String())
	}
	if n := countRows(t, tx, `SELECT count(*) FROM note_types WHERE id = $1 AND name = 'Renamed'`, noteTypeID); n != 1 {
		t.Error("rename should have applied")
	}
}

// #192 test 3: a note type with zero notes has no decks, so WRITABLE's per-deck requirement is
// vacuous and falls through to ownership -- the owner may edit, a stranger with no ownership or
// access may not.
func TestNoteTypeAccess_ZeroNotes_OwnerCanEditStrangerCannot(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	strangerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()

	doRequest(handler, "POST", "/note-types", newNoteTypeBody(), ownerCookie, "http://example.com")
	var noteTypeID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}
	frontID, backID, templateID := lookupFieldAndTemplate(t, tx, noteTypeID)

	w := doRequest(handler, "POST", "/note-types/"+noteTypeID+"/edit",
		renameNoteTypeEditBody("Stranger Rename", frontID, backID, templateID).Encode(), strangerCookie, "http://example.com")
	if w.Code != http.StatusNotFound {
		t.Errorf("stranger edit status = %d, want 404", w.Code)
	}

	w = doRequest(handler, "POST", "/note-types/"+noteTypeID+"/edit",
		renameNoteTypeEditBody("Owner Rename", frontID, backID, templateID).Encode(), ownerCookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("owner edit status = %d, want 303: %s", w.Code, w.Body.String())
	}
}

// #192 test 4: READABLE only needs can_view on any one deck using the note type, even when it's
// also used in a deck the caller can't see.
func TestNoteTypeAccess_Read_CanViewOnOneDeckIsEnough(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	mateEmail := testEmail()
	mateCookie := loginCookie(t, tx, a, mateEmail, "correct-horse-battery")
	ctx := context.Background()
	mateID := userID(t, ctx, tx, mateEmail)

	noteTypeID, deckAID, _ := setupNoteTypeAcrossTwoDecks(t, tx, handler, ownerCookie)
	grantViewer(t, tx, deckAID, mateID)

	w := doRequest(handler, "GET", "/note-types/"+noteTypeID+"/edit", "", mateCookie, "")
	if w.Code != http.StatusOK {
		t.Errorf("read status = %d, want 200 (READABLE via deck A alone): %s", w.Code, w.Body.String())
	}
}

// #192 test 5: no ownership and no deck_access anywhere on a deck using the note type denies read.
func TestNoteTypeAccess_Read_DeniedWithNoAccessAnywhere(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	strangerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	noteTypeID, _, _ := setupNoteTypeAcrossTwoDecks(t, tx, handler, ownerCookie)

	w := doRequest(handler, "GET", "/note-types/"+noteTypeID+"/edit", "", strangerCookie, "")
	if w.Code != http.StatusNotFound {
		t.Errorf("stranger read status = %d, want 404", w.Code)
	}
}

// #192 test 6, the revoked-owner case that motivated this rule (issue #192): note_types.owner_id
// still names the creator, but once their own deck_access row on the note type's only deck is
// gone, WRITABLE's "or user owns it" fallback does not rescue them -- that fallback only covers a
// note type backing zero notes. READABLE, which checks ownership unconditionally, still lets them
// see it.
func TestNoteTypeAccess_RevokedOwner_EditDeniedReadAllowed(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerEmail := testEmail()
	ownerCookie := loginCookie(t, tx, a, ownerEmail, "correct-horse-battery")
	ctx := context.Background()
	ownerID := userID(t, ctx, tx, ownerEmail)

	deckPath := setupDeckAndNoteType(t, handler, ownerCookie)
	deckID := strings.TrimPrefix(deckPath, "/decks/")
	var noteTypeID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}
	addNotes(t, handler, ownerCookie, deckPath, noteTypeID, 1)

	// The scenario issue #192 was filed for: the deck's admin revokes the creator's own access.
	if _, err := tx.Exec(ctx, `DELETE FROM deck_access WHERE deck_id = $1 AND user_id = $2`, deckID, ownerID); err != nil {
		t.Fatalf("revoke owner's own access: %v", err)
	}

	frontID, backID, templateID := lookupFieldAndTemplate(t, tx, noteTypeID)
	w := doRequest(handler, "POST", "/note-types/"+noteTypeID+"/edit",
		renameNoteTypeEditBody("Renamed", frontID, backID, templateID).Encode(), ownerCookie, "http://example.com")
	if w.Code != http.StatusNotFound {
		t.Errorf("revoked owner edit status = %d, want 404", w.Code)
	}

	w = doRequest(handler, "GET", "/note-types/"+noteTypeID+"/edit", "", ownerCookie, "")
	if w.Code != http.StatusOK {
		t.Errorf("revoked owner read status = %d, want 200 (READABLE via ownership)", w.Code)
	}
}

// #192 test 7: ListNoteTypesForNoteForm lets a collaborator with only can_edit_content on someone
// else's deck select that deck's existing note types on the new-note picker, even though they own
// none of them -- the live bug this query fixes.
func TestNoteTypeAccess_NewNoteForm_CollaboratorSeesDecksExistingNoteTypes(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	mateEmail := testEmail()
	mateCookie := loginCookie(t, tx, a, mateEmail, "correct-horse-battery")
	ctx := context.Background()
	mateID := userID(t, ctx, tx, mateEmail)

	deckPath := setupDeckAndNoteType(t, handler, ownerCookie)
	deckID := strings.TrimPrefix(deckPath, "/decks/")
	var noteTypeID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}
	addNotes(t, handler, ownerCookie, deckPath, noteTypeID, 1)
	grantEditor(t, tx, deckID, mateID)

	w := doRequest(handler, "GET", deckPath+"/notes/new", "", mateCookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("collaborator GET new-note status = %d, want 200: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "Basic2") {
		t.Errorf("collaborator should see the deck's existing note type in the picker: %s", w.Body.String())
	}

	// The picker offering it is not enough on its own -- CreateNote's authorization must also
	// accept a READABLE-but-not-owned note type, not just an owned one.
	noteBody := url.Values{}
	noteBody.Set("note_type_id", noteTypeID)
	noteBody.Add("field[]", "collaborator's front")
	noteBody.Add("field[]", "collaborator's back")
	w = doRequest(handler, "POST", deckPath+"/notes", noteBody.Encode(), mateCookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("collaborator create-note status = %d, want 303: %s", w.Code, w.Body.String())
	}
	if n := countRows(t, tx, `SELECT count(*) FROM notes WHERE note_type_id = $1 AND deck_id = $2`, noteTypeID, deckID); n != 2 {
		t.Errorf("deck should have 2 notes of this type (owner's + collaborator's), got %d", n)
	}
}

// limitsBody builds a create-note-type body with nFields fields and nTemplates templates, for the
// #231 boundary tests; mutate lets a case override one value.
func limitsBody(name string, nFields, nTemplates int, mutate func(v url.Values)) string {
	v := url.Values{}
	v.Set("name", name)
	v.Set("css", "")
	for i := 0; i < nFields; i++ {
		v.Add("field_name[]", fmt.Sprintf("F%d", i))
	}
	for i := 0; i < nTemplates; i++ {
		v.Add("template_name[]", fmt.Sprintf("T%d", i))
		v.Add("qfmt[]", "{{F0}}")
		v.Add("afmt[]", "{{FrontSide}}")
	}
	if mutate != nil {
		mutate(v)
	}
	return v.Encode()
}

// #231: each create-form limit is a boundary pair -- at the limit succeeds and writes, one over is
// a 400 and writes nothing.
func TestNoteTypeCreate_LimitBoundaries(t *testing.T) {
	big := strings.Repeat("x", 64*1024)
	over := big + "x"
	tests := []struct {
		name   string
		body   string
		wantOK bool
	}{
		{"fields at limit", limitsBody("L1", 64, 1, nil), true},
		{"fields over limit", limitsBody("L2", 65, 1, nil), false},
		{"templates at limit", limitsBody("L3", 1, 64, nil), true},
		{"templates over limit", limitsBody("L4", 1, 65, nil), false},
		{"name at limit", limitsBody(strings.Repeat("a", 200), 1, 1, nil), true},
		{"name over limit", limitsBody(strings.Repeat("a", 201), 1, 1, nil), false},
		{"non-ASCII name at limit", limitsBody(strings.Repeat("é", 200), 1, 1, nil), true},
		{"field name at limit", limitsBody("L5", 1, 1, func(v url.Values) { v["field_name[]"] = []string{strings.Repeat("a", 200)} }), true},
		{"field name over limit", limitsBody("L6", 1, 1, func(v url.Values) { v["field_name[]"] = []string{strings.Repeat("a", 201)} }), false},
		{"template name at limit", limitsBody("L7", 1, 1, func(v url.Values) { v["template_name[]"] = []string{strings.Repeat("a", 200)} }), true},
		{"template name over limit", limitsBody("L8", 1, 1, func(v url.Values) { v["template_name[]"] = []string{strings.Repeat("a", 201)} }), false},
		{"css at limit", limitsBody("L9", 1, 1, func(v url.Values) { v.Set("css", big) }), true},
		{"css over limit", limitsBody("L10", 1, 1, func(v url.Values) { v.Set("css", over) }), false},
		{"qfmt at limit", limitsBody("L11", 1, 1, func(v url.Values) { v["qfmt[]"] = []string{big} }), true},
		{"qfmt over limit", limitsBody("L12", 1, 1, func(v url.Values) { v["qfmt[]"] = []string{over} }), false},
		{"afmt at limit", limitsBody("L13", 1, 1, func(v url.Values) { v["afmt[]"] = []string{big} }), true},
		{"afmt over limit", limitsBody("L14", 1, 1, func(v url.Values) { v["afmt[]"] = []string{over} }), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tx := beginTx(t)
			handler, a := newTestHandler(t, tx, auth.Config{})
			email := testEmail()
			cookie := loginCookie(t, tx, a, email, "correct-horse-battery")

			w := doRequest(handler, "POST", "/note-types", tt.body, cookie, "http://example.com")
			want := http.StatusSeeOther
			if !tt.wantOK {
				want = http.StatusBadRequest
			}
			if w.Code != want {
				t.Fatalf("status = %d, want %d: %.200s", w.Code, want, w.Body.String())
			}
			parsed, err := url.ParseQuery(tt.body)
			if err != nil {
				t.Fatalf("parse body: %v", err)
			}
			rows := countRows(t, tx, `SELECT count(*) FROM note_types nt JOIN users u ON u.id = nt.owner_id WHERE nt.name = $1 AND u.email = $2`, parsed.Get("name"), email)
			if tt.wantOK && rows != 1 {
				t.Errorf("note type rows = %d, want 1", rows)
			}
			if !tt.wantOK && rows != 0 {
				t.Errorf("rejected request still wrote %d note type rows", rows)
			}
		})
	}
}

// createOwnBasic2 creates newNoteTypeBody's "Basic2" and returns its id, looked up by the owner's
// email so another user's "Basic2" in a populated database is never picked up.
func createOwnBasic2(t *testing.T, tx pgx.Tx, handler http.Handler, cookie *http.Cookie, email string) string {
	t.Helper()
	if w := doRequest(handler, "POST", "/note-types", newNoteTypeBody(), cookie, "http://example.com"); w.Code != http.StatusSeeOther {
		t.Fatalf("create note type status = %d: %s", w.Code, w.Body.String())
	}
	var id string
	if err := tx.QueryRow(context.Background(),
		`SELECT nt.id FROM note_types nt JOIN users u ON u.id = nt.owner_id WHERE nt.name = 'Basic2' AND u.email = $1`, email,
	).Scan(&id); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}
	return id
}

// #231: the importer is not bounded, so an edit grandfathers the over-limit values it leaves alone
// -- renaming an imported note type must not 400 on its own CSS, field name or format -- while a
// value the edit does change is still bounded, with a message saying which one.
func TestNoteTypeEdit_GrandfathersImportedValues(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	email := testEmail()
	cookie := loginCookie(t, tx, a, email, "correct-horse-battery")
	ctx := context.Background()

	noteTypeID := createOwnBasic2(t, tx, handler, cookie, email)
	front, back, tmpl := lookupFieldAndTemplate(t, tx, noteTypeID)
	path := "/note-types/" + noteTypeID + "/edit"
	big := strings.Repeat("x", 64*1024+1)
	longName := strings.Repeat("a", 201)
	if _, err := tx.Exec(ctx, `UPDATE note_types SET css = $2 WHERE id = $1`, noteTypeID, big); err != nil {
		t.Fatalf("seed imported css: %v", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE fields SET name = $2 WHERE id = $1`, front, longName); err != nil {
		t.Fatalf("seed imported field name: %v", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE templates SET qfmt = $2 WHERE id = $1`, tmpl, big); err != nil {
		t.Fatalf("seed imported qfmt: %v", err)
	}
	imported := func() url.Values {
		v := renameNoteTypeEditBody("Renamed", front, back, tmpl)
		v.Set("css", big)
		v["field_name[]"][0] = longName
		v["qfmt[]"][0] = big
		return v
	}

	v := imported()
	v["field_name[]"][1] = longName // Back is not grandfathered: it was never over the limit
	w := doRequest(handler, "POST", path, v.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "field 2") {
		t.Errorf("changed field over limit: status = %d body = %q, want 400 naming field 2", w.Code, w.Body.String())
	}

	w = doRequest(handler, "POST", path, imported().Encode(), cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("rename of an imported note type status = %d, want 303: %.200s", w.Code, w.Body.String())
	}
	if n := countRows(t, tx, `SELECT count(*) FROM note_types WHERE id = $1 AND name = 'Renamed'`, noteTypeID); n != 1 {
		t.Error("rename was not written")
	}
}

// #231: the edit endpoint enforces the same limits and a rejected edit changes nothing.
func TestNoteTypeEdit_LimitsEnforced(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	email := testEmail()
	cookie := loginCookie(t, tx, a, email, "correct-horse-battery")

	noteTypeID := createOwnBasic2(t, tx, handler, cookie, email)
	front, back, tmpl := lookupFieldAndTemplate(t, tx, noteTypeID)
	path := "/note-types/" + noteTypeID + "/edit"
	big := strings.Repeat("x", 64*1024+1)

	tests := []struct {
		name   string
		mutate func(v url.Values)
	}{
		{"65 fields", func(v url.Values) {
			for i := 2; i < 65; i++ {
				v.Add("field_id[]", "")
				v.Add("field_name[]", fmt.Sprintf("N%d", i))
				v.Add("field_position[]", fmt.Sprint(i))
			}
		}},
		{"65 templates", func(v url.Values) {
			for i := 1; i < 65; i++ {
				v.Add("template_id[]", "")
				v.Add("template_name[]", fmt.Sprintf("N%d", i))
				v.Add("qfmt[]", "{{Front}}")
				v.Add("afmt[]", "{{Back}}")
				v.Add("template_position[]", fmt.Sprint(i))
			}
		}},
		{"201-byte name", func(v url.Values) { v.Set("name", strings.Repeat("a", 201)) }},
		{"201-byte field name", func(v url.Values) { v["field_name[]"][0] = strings.Repeat("a", 201) }},
		{"oversized qfmt", func(v url.Values) { v["qfmt[]"][0] = big }},
		{"oversized css", func(v url.Values) { v.Set("css", big) }},
	}
	for _, tt := range tests {
		v := renameNoteTypeEditBody("Basic2", front, back, tmpl)
		tt.mutate(v)
		w := doRequest(handler, "POST", path, v.Encode(), cookie, "http://example.com")
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", tt.name, w.Code)
		}
	}
	if n := countRows(t, tx, `SELECT count(*) FROM fields WHERE note_type_id = $1`, noteTypeID); n != 2 {
		t.Errorf("fields = %d after rejected edits, want 2", n)
	}
	if n := countRows(t, tx, `SELECT count(*) FROM templates WHERE note_type_id = $1`, noteTypeID); n != 1 {
		t.Errorf("templates = %d after rejected edits, want 1", n)
	}
	if n := countRows(t, tx, `SELECT count(*) FROM note_types WHERE id = $1 AND name = 'Basic2' AND css = ''`, noteTypeID); n != 1 {
		t.Error("note type name/css changed by a rejected edit")
	}

	// At the limit: 64 fields succeeds.
	v := renameNoteTypeEditBody("Basic2", front, back, tmpl)
	for i := 2; i < 64; i++ {
		v.Add("field_id[]", "")
		v.Add("field_name[]", fmt.Sprintf("N%d", i))
		v.Add("field_position[]", fmt.Sprint(i))
	}
	w := doRequest(handler, "POST", path, v.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("64-field edit status = %d, want 303: %.200s", w.Code, w.Body.String())
	}
}

// fieldFlagFixture is one user's own "Basic2" (Front, Back) for the #224 field-attribute tests.
type fieldFlagFixture struct {
	tx                pgx.Tx
	handler           http.Handler
	cookie            *http.Cookie
	id                string
	front, back, tmpl string
}

func newFieldFlagFixture(t *testing.T) fieldFlagFixture {
	t.Helper()
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	email := testEmail()
	cookie := loginCookie(t, tx, a, email, "correct-horse-battery")
	id := createOwnBasic2(t, tx, handler, cookie, email)
	front, back, tmpl := lookupFieldAndTemplate(t, tx, id)
	return fieldFlagFixture{tx: tx, handler: handler, cookie: cookie, id: id, front: front, back: back, tmpl: tmpl}
}

func (f fieldFlagFixture) body() url.Values {
	return renameNoteTypeEditBody("Basic2", f.front, f.back, f.tmpl)
}

func (f fieldFlagFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := f.tx.Exec(context.Background(), query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

// save posts an edit that must apply without a confirmation page.
func (f fieldFlagFixture) save(t *testing.T, v url.Values) {
	t.Helper()
	w := doRequest(f.handler, "POST", "/note-types/"+f.id+"/edit", v.Encode(), f.cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("edit status = %d, want 303: %s", w.Code, w.Body.String())
	}
}

var hiddenInputRe = regexp.MustCompile(`<input type="hidden" name="([^"]*)" value="([^"]*)">`)

// saveConfirmed posts a structural edit, then submits the confirmation page's own hidden inputs,
// the way the browser would.
func (f fieldFlagFixture) saveConfirmed(t *testing.T, v url.Values) {
	t.Helper()
	w := doRequest(f.handler, "POST", "/note-types/"+f.id+"/edit", v.Encode(), f.cookie, "http://example.com")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Confirm note type change") {
		t.Fatalf("edit status = %d, want the confirmation page: %s", w.Code, w.Body.String())
	}
	confirmed := url.Values{}
	for _, m := range hiddenInputRe.FindAllStringSubmatch(w.Body.String(), -1) {
		confirmed.Add(html.UnescapeString(m[1]), html.UnescapeString(m[2]))
	}
	f.save(t, confirmed)
}

func (f fieldFlagFixture) sortFieldIdx(t *testing.T) int64 {
	t.Helper()
	return countRows(t, f.tx, `SELECT sort_field_idx FROM note_types WHERE id = $1`, f.id)
}

// rtlFields returns the names of the note type's right-to-left fields, in field order.
func (f fieldFlagFixture) rtlFields(t *testing.T) string {
	t.Helper()
	var names string
	if err := f.tx.QueryRow(context.Background(),
		`SELECT coalesce(string_agg(name, ',' ORDER BY ordinal), '') FROM fields WHERE note_type_id = $1 AND is_rtl`, f.id,
	).Scan(&names); err != nil {
		t.Fatalf("select rtl fields: %v", err)
	}
	return names
}

// #224: font, size and sticky have no control on the edit page, so saving it must leave them alone.
func TestNoteTypeEdit_KeepsInertFieldAttributes(t *testing.T) {
	f := newFieldFlagFixture(t)
	f.exec(t, `UPDATE fields SET font = 'Amiri', size = 31, sticky = true WHERE id = $1`, f.back)

	v := f.body()
	v["field_name[]"][1] = "Rear"
	v["field_position[]"] = []string{"1", "0"}
	f.save(t, v)

	if n := countRows(t, f.tx,
		`SELECT count(*) FROM fields WHERE id = $1 AND name = 'Rear' AND ordinal = 0 AND font = 'Amiri' AND size = 31 AND sticky`, f.back); n != 1 {
		t.Error("font, size and sticky should survive a rename and reorder")
	}
}

// #224: an edit that says nothing about the sort field used to reset it to the first field.
func TestNoteTypeEdit_KeepsSortField(t *testing.T) {
	t.Run("css-only edit", func(t *testing.T) {
		f := newFieldFlagFixture(t)
		f.exec(t, `UPDATE note_types SET sort_field_idx = 1 WHERE id = $1`, f.id)
		v := f.body()
		v.Set("css", ".card { color: red }")
		f.save(t, v)
		if got := f.sortFieldIdx(t); got != 1 {
			t.Errorf("sort_field_idx = %d, want 1", got)
		}
	})
	t.Run("follows the field when it moves", func(t *testing.T) {
		f := newFieldFlagFixture(t) // sorts by Front, index 0
		v := f.body()
		v["field_position[]"] = []string{"1", "0"}
		f.save(t, v)
		if got := f.sortFieldIdx(t); got != 1 {
			t.Errorf("sort_field_idx = %d, want 1 (Front's new position)", got)
		}
	})
	t.Run("first field once it is removed", func(t *testing.T) {
		f := newFieldFlagFixture(t)
		f.exec(t, `UPDATE note_types SET sort_field_idx = 1 WHERE id = $1`, f.id)
		v := f.body()
		v["field_name[]"][1] = ""
		f.save(t, v)
		if got := f.sortFieldIdx(t); got != 0 {
			t.Errorf("sort_field_idx = %d, want 0", got)
		}
	})
}

func TestNoteTypeEdit_SortField(t *testing.T) {
	t.Run("chosen field is stored, preselected and listed", func(t *testing.T) {
		f := newFieldFlagFixture(t)
		deckPath := doRequest(f.handler, "POST", "/decks", "name=D", f.cookie, "http://example.com").Header().Get("Location")
		addNotes(t, f.handler, f.cookie, deckPath, f.id, 1)

		v := f.body()
		v.Set("sort_field", "1")
		f.save(t, v)
		if got := f.sortFieldIdx(t); got != 1 {
			t.Errorf("sort_field_idx = %d, want 1", got)
		}
		page := doRequest(f.handler, "GET", "/note-types/"+f.id+"/edit", "", f.cookie, "").Body.String()
		if !strings.Contains(page, `name="sort_field" value="1" checked>`) || strings.Contains(page, `name="sort_field" value="0" checked>`) {
			t.Errorf("edit page should preselect only Back: %s", page)
		}
		if list := doRequest(f.handler, "GET", deckPath, "", f.cookie, "").Body.String(); !strings.Contains(list, "<td>A0</td>") {
			t.Errorf("note list should show Back's value: %s", list)
		}
	})
	t.Run("follows a reorder through the confirmation page", func(t *testing.T) {
		f := newFieldFlagFixture(t)
		deckPath := doRequest(f.handler, "POST", "/decks", "name=D", f.cookie, "http://example.com").Header().Get("Location")
		addNotes(t, f.handler, f.cookie, deckPath, f.id, 1)

		v := f.body()
		v["field_position[]"] = []string{"1", "0"}
		v.Set("sort_field", "0") // Front, which moves to index 1
		f.saveConfirmed(t, v)
		if got := f.sortFieldIdx(t); got != 1 {
			t.Errorf("sort_field_idx = %d, want 1 (Front's new position)", got)
		}
		if list := doRequest(f.handler, "GET", deckPath, "", f.cookie, "").Body.String(); !strings.Contains(list, "<td>Q0</td>") {
			t.Errorf("note list should still show Front's value: %s", list)
		}
	})
	t.Run("removing another field does not shift the choice", func(t *testing.T) {
		f := newFieldFlagFixture(t)
		v := f.body()
		v["field_name[]"][0] = "" // row 0 dropped
		v.Add("field_id[]", "")
		v.Add("field_name[]", "Extra")
		v.Add("field_position[]", "2")
		v.Set("sort_field", "2") // Extra, stored at index 1
		f.save(t, v)
		if got := f.sortFieldIdx(t); got != 1 {
			t.Errorf("sort_field_idx = %d, want 1 (Extra)", got)
		}
	})
	t.Run("choosing the blank new-field row changes nothing", func(t *testing.T) {
		f := newFieldFlagFixture(t)
		f.exec(t, `UPDATE note_types SET sort_field_idx = 1 WHERE id = $1`, f.id)
		v := f.body()
		v.Add("field_id[]", "")
		v.Add("field_name[]", "")
		v.Add("field_position[]", "2")
		v.Set("sort_field", "2")
		f.save(t, v)
		if got := f.sortFieldIdx(t); got != 1 {
			t.Errorf("sort_field_idx = %d, want 1", got)
		}
	})
	t.Run("removing the chosen field falls back to the first", func(t *testing.T) {
		f := newFieldFlagFixture(t)
		f.exec(t, `UPDATE note_types SET sort_field_idx = 1 WHERE id = $1`, f.id)
		v := f.body()
		v["field_name[]"][1] = ""
		v.Set("sort_field", "1")
		f.save(t, v)
		if got := f.sortFieldIdx(t); got != 0 {
			t.Errorf("sort_field_idx = %d, want 0", got)
		}
	})
}

func TestNoteTypeEdit_RTL(t *testing.T) {
	t.Run("set and cleared", func(t *testing.T) {
		f := newFieldFlagFixture(t)
		v := f.body()
		v.Set("field_rtl", "1")
		f.save(t, v)
		if got := f.rtlFields(t); got != "Back" {
			t.Errorf("right-to-left fields = %q, want Back", got)
		}
		page := doRequest(f.handler, "GET", "/note-types/"+f.id+"/edit", "", f.cookie, "").Body.String()
		if !strings.Contains(page, `name="field_rtl" value="1" checked>`) || strings.Contains(page, `name="field_rtl" value="0" checked>`) {
			t.Errorf("edit page should tick only Back: %s", page)
		}

		f.exec(t, `UPDATE fields SET is_rtl = true WHERE id = $1`, f.back)
		f.save(t, f.body())
		if got := f.rtlFields(t); got != "" {
			t.Errorf("right-to-left fields = %q, want none after unticking", got)
		}
	})
	t.Run("survives the confirmation page", func(t *testing.T) {
		f := newFieldFlagFixture(t)
		deckPath := doRequest(f.handler, "POST", "/decks", "name=D", f.cookie, "http://example.com").Header().Get("Location")
		addNotes(t, f.handler, f.cookie, deckPath, f.id, 1)
		v := f.body()
		v["field_position[]"] = []string{"1", "0"}
		v.Set("field_rtl", "0")
		f.saveConfirmed(t, v)
		if got := f.rtlFields(t); got != "Front" {
			t.Errorf("right-to-left fields = %q, want Front", got)
		}
	})
	t.Run("on a new field", func(t *testing.T) {
		f := newFieldFlagFixture(t)
		v := f.body()
		v.Add("field_id[]", "")
		v.Add("field_name[]", "Extra")
		v.Add("field_position[]", "2")
		v.Set("field_rtl", "2")
		f.save(t, v)
		if got := f.rtlFields(t); got != "Extra" {
			t.Errorf("right-to-left fields = %q, want Extra", got)
		}
	})
}

func TestNoteTypeEdit_BadFieldFlags_400(t *testing.T) {
	for _, key := range []string{"field_rtl", "sort_field"} {
		for _, val := range []string{"x", "", "-1", "2"} {
			t.Run(key+"="+val, func(t *testing.T) {
				f := newFieldFlagFixture(t)
				v := f.body()
				v.Set("name", "Renamed")
				v.Set(key, val)
				w := doRequest(f.handler, "POST", "/note-types/"+f.id+"/edit", v.Encode(), f.cookie, "http://example.com")
				if w.Code != http.StatusBadRequest {
					t.Errorf("status = %d, want 400", w.Code)
				}
				if n := countRows(t, f.tx, `SELECT count(*) FROM note_types WHERE id = $1 AND name = 'Basic2'`, f.id); n != 1 {
					t.Error("a rejected edit must not write anything")
				}
			})
		}
	}
}

func TestNoteTypeReadOnly_ShowsFieldFlags(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerEmail, mateEmail := testEmail(), testEmail()
	ownerCookie := loginCookie(t, tx, a, ownerEmail, "correct-horse-battery")
	mateCookie := loginCookie(t, tx, a, mateEmail, "correct-horse-battery")
	ctx := context.Background()

	id := createOwnBasic2(t, tx, handler, ownerCookie, ownerEmail)
	deckPath := doRequest(handler, "POST", "/decks", "name=D", ownerCookie, "http://example.com").Header().Get("Location")
	addNotes(t, handler, ownerCookie, deckPath, id, 1)
	grantViewer(t, tx, strings.TrimPrefix(deckPath, "/decks/"), userID(t, ctx, tx, mateEmail))
	if _, err := tx.Exec(ctx, `UPDATE note_types SET sort_field_idx = 1 WHERE id = $1`, id); err != nil {
		t.Fatalf("set sort field: %v", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE fields SET is_rtl = true WHERE note_type_id = $1 AND name = 'Front'`, id); err != nil {
		t.Fatalf("set right-to-left: %v", err)
	}

	page := doRequest(handler, "GET", "/note-types/"+id+"/edit", "", mateCookie, "").Body.String()
	for _, want := range []string{"<div>Front · Right-to-left</div>", "<div>Back · Sort field</div>"} {
		if !strings.Contains(page, want) {
			t.Errorf("read-only view should contain %q: %s", want, page)
		}
	}
}

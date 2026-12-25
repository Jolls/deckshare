package http

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/auth"
)

func setupDeckAndNoteType(t *testing.T, handler http.Handler, cookie *http.Cookie) (deckPath string) {
	t.Helper()
	w := doRequest(handler, "POST", "/decks", "name=D", cookie, "http://example.com")
	deckPath = w.Header().Get("Location")

	w = doRequest(handler, "POST", "/note-types", newNoteTypeBody(), cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("create note type status = %d: %s", w.Code, w.Body.String())
	}
	return deckPath
}

// newReversedNoteTypeBody creates a note type with the same two fields as newNoteTypeBody's
// "Basic2" (Front, Back) but two templates -- the "Basic (and reversed card)"-shaped fixture
// #138's plan uses as its motivating example, field-compatible with "Basic2" for a note-type
// change.
func newReversedNoteTypeBody(name string) string {
	v := url.Values{}
	v.Set("name", name)
	v.Set("css", "")
	v.Add("field_name[]", "Front")
	v.Add("field_name[]", "Back")
	v.Add("template_name[]", "Card 1")
	v.Add("qfmt[]", "{{Front}}")
	v.Add("afmt[]", "{{FrontSide}}<hr>{{Back}}")
	v.Add("template_name[]", "Card 2")
	v.Add("qfmt[]", "{{Back}}")
	v.Add("afmt[]", "{{FrontSide}}<hr>{{Front}}")
	return v.Encode()
}

// The v1 note-type-change flow (#138): a note on a 2-template note type previews a change to a
// field-compatible 1-template note type (no DB change until confirmed), then confirms it -- one
// card is removed, the surviving card keeps its id but has its template_id repointed to the new
// note type's template.
func TestNoteRoutes_ChangeNoteType_ConfirmFlow(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()

	deckPath := setupDeckAndNoteType(t, handler, cookie) // "Basic2": 1 template, Front/Back
	var basicID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&basicID); err != nil {
		t.Fatalf("lookup Basic2: %v", err)
	}
	w := doRequest(handler, "POST", "/note-types", newReversedNoteTypeBody("Reversed2"), cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("create reversed note type status = %d: %s", w.Code, w.Body.String())
	}
	var reversedID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Reversed2'`).Scan(&reversedID); err != nil {
		t.Fatalf("lookup Reversed2: %v", err)
	}

	noteBody := url.Values{}
	noteBody.Set("note_type_id", reversedID)
	noteBody.Add("field[]", "Q")
	noteBody.Add("field[]", "A")
	w = doRequest(handler, "POST", deckPath+"/notes", noteBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("create note status = %d: %s", w.Code, w.Body.String())
	}
	var noteID string
	if err := tx.QueryRow(ctx, `SELECT id FROM notes WHERE note_type_id = $1`, reversedID).Scan(&noteID); err != nil {
		t.Fatalf("lookup note: %v", err)
	}
	if countRows(t, tx, `SELECT count(*) FROM cards WHERE note_id = $1`, noteID) != 2 {
		t.Fatal("note should start with 2 cards (one per template)")
	}
	var ordinal0CardID string
	if err := tx.QueryRow(ctx, `SELECT id FROM cards WHERE note_id = $1 AND ordinal = 0`, noteID).Scan(&ordinal0CardID); err != nil {
		t.Fatalf("lookup ordinal 0 card: %v", err)
	}

	// Unconfirmed: preview only, no DB change.
	editBody := url.Values{}
	editBody.Set("note_type_id", basicID)
	editBody.Add("field[]", "Q")
	editBody.Add("field[]", "A")
	editBody.Set("tags", "")
	w = doRequest(handler, "POST", "/notes/"+noteID+"/edit", editBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusOK {
		t.Fatalf("unconfirmed edit status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var gotNoteTypeID string
	if err := tx.QueryRow(ctx, `SELECT note_type_id FROM notes WHERE id = $1`, noteID).Scan(&gotNoteTypeID); err != nil {
		t.Fatalf("select note: %v", err)
	}
	if gotNoteTypeID != reversedID {
		t.Error("note_type_id should not change before confirmation")
	}
	if countRows(t, tx, `SELECT count(*) FROM cards WHERE note_id = $1`, noteID) != 2 {
		t.Error("card count should not change before confirmation")
	}

	// Confirmed.
	editBody.Set("confirm_note_type_change", "1")
	w = doRequest(handler, "POST", "/notes/"+noteID+"/edit", editBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("confirmed edit status = %d, want 303: %s", w.Code, w.Body.String())
	}
	if err := tx.QueryRow(ctx, `SELECT note_type_id FROM notes WHERE id = $1`, noteID).Scan(&gotNoteTypeID); err != nil {
		t.Fatalf("select note: %v", err)
	}
	if gotNoteTypeID != basicID {
		t.Errorf("note_type_id = %s, want %s", gotNoteTypeID, basicID)
	}
	if countRows(t, tx, `SELECT count(*) FROM cards WHERE note_id = $1`, noteID) != 1 {
		t.Error("one card should have been removed")
	}
	var survivingCardID, survivingTemplateID string
	if err := tx.QueryRow(ctx, `SELECT id, template_id FROM cards WHERE note_id = $1 AND ordinal = 0`, noteID).Scan(&survivingCardID, &survivingTemplateID); err != nil {
		t.Fatalf("lookup surviving card: %v", err)
	}
	if survivingCardID != ordinal0CardID {
		t.Errorf("surviving card id changed: got %s, want %s (original)", survivingCardID, ordinal0CardID)
	}
	var basicTemplateID string
	if err := tx.QueryRow(ctx, `SELECT id FROM templates WHERE note_type_id = $1`, basicID).Scan(&basicTemplateID); err != nil {
		t.Fatalf("lookup basic template: %v", err)
	}
	if survivingTemplateID != basicTemplateID {
		t.Errorf("surviving card template_id = %s, want %s (new note type's template)", survivingTemplateID, basicTemplateID)
	}
}

// A target note type with a different field count must be rejected with 400, and nothing changed.
func TestNoteRoutes_ChangeNoteType_FieldMismatch_400(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()

	deckPath := setupDeckAndNoteType(t, handler, cookie)
	var basicID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&basicID); err != nil {
		t.Fatalf("lookup Basic2: %v", err)
	}
	noteBody := url.Values{}
	noteBody.Set("note_type_id", basicID)
	noteBody.Add("field[]", "Q")
	noteBody.Add("field[]", "A")
	doRequest(handler, "POST", deckPath+"/notes", noteBody.Encode(), cookie, "http://example.com")
	var noteID string
	if err := tx.QueryRow(ctx, `SELECT id FROM notes WHERE note_type_id = $1`, basicID).Scan(&noteID); err != nil {
		t.Fatalf("lookup note: %v", err)
	}

	other := url.Values{}
	other.Set("name", "Solo2")
	other.Set("css", "")
	other.Add("field_name[]", "Solo")
	other.Add("template_name[]", "Card 1")
	other.Add("qfmt[]", "{{Solo}}")
	other.Add("afmt[]", "{{Solo}}")
	doRequest(handler, "POST", "/note-types", other.Encode(), cookie, "http://example.com")
	var soloID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Solo2'`).Scan(&soloID); err != nil {
		t.Fatalf("lookup Solo2: %v", err)
	}

	editBody := url.Values{}
	editBody.Set("note_type_id", soloID)
	editBody.Add("field[]", "Q")
	editBody.Add("field[]", "A")
	w := doRequest(handler, "POST", "/notes/"+noteID+"/edit", editBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400: %s", w.Code, w.Body.String())
	}
	var gotNoteTypeID string
	if err := tx.QueryRow(ctx, `SELECT note_type_id FROM notes WHERE id = $1`, noteID).Scan(&gotNoteTypeID); err != nil {
		t.Fatalf("select note: %v", err)
	}
	if gotNoteTypeID != basicID {
		t.Error("note_type_id should not change on a 400")
	}
}

// A target note type with a different is_cloze flag must be rejected with 400.
func TestNoteRoutes_ChangeNoteType_ClozeMismatch_400(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()

	deckPath := setupDeckAndNoteType(t, handler, cookie)
	var basicID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&basicID); err != nil {
		t.Fatalf("lookup Basic2: %v", err)
	}
	noteBody := url.Values{}
	noteBody.Set("note_type_id", basicID)
	noteBody.Add("field[]", "Q")
	noteBody.Add("field[]", "A")
	doRequest(handler, "POST", deckPath+"/notes", noteBody.Encode(), cookie, "http://example.com")
	var noteID string
	if err := tx.QueryRow(ctx, `SELECT id FROM notes WHERE note_type_id = $1`, basicID).Scan(&noteID); err != nil {
		t.Fatalf("lookup note: %v", err)
	}

	ntBody := url.Values{}
	ntBody.Set("name", "Cloze2")
	ntBody.Set("css", "")
	ntBody.Add("is_cloze", "on")
	ntBody.Add("field_name[]", "Text")
	ntBody.Add("template_name[]", "Cloze")
	ntBody.Add("qfmt[]", "{{cloze:Text}}")
	ntBody.Add("afmt[]", "{{cloze:Text}}")
	doRequest(handler, "POST", "/note-types", ntBody.Encode(), cookie, "http://example.com")
	var clozeID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Cloze2'`).Scan(&clozeID); err != nil {
		t.Fatalf("lookup Cloze2: %v", err)
	}

	editBody := url.Values{}
	editBody.Set("note_type_id", clozeID)
	editBody.Add("field[]", "Q")
	editBody.Add("field[]", "A")
	w := doRequest(handler, "POST", "/notes/"+noteID+"/edit", editBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400: %s", w.Code, w.Body.String())
	}
}

// #138's ownership precedent, mirroring CreateNote: a collaborator with full access (including
// can_manage_access) on the owner's shared deck still cannot switch a note to a note type owned
// by someone else -- isolates the ownership rule from the can_manage_access gate tested by
// TestNoteRoutes_ChangeNoteType_NoManageAccess_404, below.
func TestNoteRoutes_ChangeNoteType_TargetNoteTypeOwnedByOther_404(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	collabEmail := testEmail()
	collabCookie := loginCookie(t, tx, a, collabEmail, "correct-horse-battery")
	ctx := context.Background()

	deckPath := setupDeckAndNoteType(t, handler, ownerCookie)
	deckID := strings.TrimPrefix(deckPath, "/decks/")
	var basicID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&basicID); err != nil {
		t.Fatalf("lookup Basic2: %v", err)
	}
	w := doRequest(handler, "POST", "/note-types", newReversedNoteTypeBody("Reversed2"), ownerCookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("create reversed note type status = %d: %s", w.Code, w.Body.String())
	}
	var reversedID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Reversed2'`).Scan(&reversedID); err != nil {
		t.Fatalf("lookup Reversed2: %v", err)
	}

	noteBody := url.Values{}
	noteBody.Set("note_type_id", basicID)
	noteBody.Add("field[]", "Q")
	noteBody.Add("field[]", "A")
	doRequest(handler, "POST", deckPath+"/notes", noteBody.Encode(), ownerCookie, "http://example.com")
	var noteID string
	if err := tx.QueryRow(ctx, `SELECT id FROM notes WHERE note_type_id = $1`, basicID).Scan(&noteID); err != nil {
		t.Fatalf("lookup note: %v", err)
	}

	var collabID string
	if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE email = $1`, collabEmail).Scan(&collabID); err != nil {
		t.Fatalf("lookup collaborator: %v", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO deck_access (deck_id, user_id, can_view, can_study, can_edit_content, can_edit_settings, can_manage_access, can_delete)
		 VALUES ($1, $2, true, true, true, true, true, true)`,
		deckID, collabID,
	); err != nil {
		t.Fatalf("grant collaborator access: %v", err)
	}

	editBody := url.Values{}
	editBody.Set("note_type_id", reversedID) // owned by the deck owner, not the collaborator
	editBody.Add("field[]", "Q2")
	editBody.Add("field[]", "A2")
	w = doRequest(handler, "POST", "/notes/"+noteID+"/edit", editBody.Encode(), collabCookie, "http://example.com")
	if w.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404: %s", w.Code, w.Body.String())
	}
}

// The #138 Resolved-decision gate: a collaborator with can_view + can_edit_content but not
// can_manage_access on the owner's shared deck is refused a note-type change even when targeting
// a note type they themselves own (so the ownership check alone would pass) -- isolates the
// can_manage_access gate specifically.
func TestNoteRoutes_ChangeNoteType_NoManageAccess_404(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	collabEmail := testEmail()
	collabCookie := loginCookie(t, tx, a, collabEmail, "correct-horse-battery")
	ctx := context.Background()

	deckPath := setupDeckAndNoteType(t, handler, ownerCookie)
	deckID := strings.TrimPrefix(deckPath, "/decks/")
	var basicID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&basicID); err != nil {
		t.Fatalf("lookup Basic2: %v", err)
	}
	noteBody := url.Values{}
	noteBody.Set("note_type_id", basicID)
	noteBody.Add("field[]", "Q")
	noteBody.Add("field[]", "A")
	doRequest(handler, "POST", deckPath+"/notes", noteBody.Encode(), ownerCookie, "http://example.com")
	var noteID string
	if err := tx.QueryRow(ctx, `SELECT id FROM notes WHERE note_type_id = $1`, basicID).Scan(&noteID); err != nil {
		t.Fatalf("lookup note: %v", err)
	}

	var collabID string
	if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE email = $1`, collabEmail).Scan(&collabID); err != nil {
		t.Fatalf("lookup collaborator: %v", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO deck_access (deck_id, user_id, can_view, can_edit_content) VALUES ($1, $2, true, true)`,
		deckID, collabID,
	); err != nil {
		t.Fatalf("grant collaborator access: %v", err)
	}

	// A note type the collaborator owns, field-compatible with Basic2, so the ownership check
	// alone would pass.
	w := doRequest(handler, "POST", "/note-types", newNoteTypeBody(), collabCookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("create collaborator's note type status = %d: %s", w.Code, w.Body.String())
	}
	var collabNoteTypeID string
	if err := tx.QueryRow(ctx,
		`SELECT id FROM note_types WHERE name = 'Basic2' AND owner_id = $1`, collabID,
	).Scan(&collabNoteTypeID); err != nil {
		t.Fatalf("lookup collaborator's note type: %v", err)
	}

	editBody := url.Values{}
	editBody.Set("note_type_id", collabNoteTypeID)
	editBody.Add("field[]", "Q2")
	editBody.Add("field[]", "A2")
	w = doRequest(handler, "POST", "/notes/"+noteID+"/edit", editBody.Encode(), collabCookie, "http://example.com")
	if w.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404: %s", w.Code, w.Body.String())
	}
}

// The concrete #138 regression for the "sev: critical" silently-corrupts-scheduling-state bucket
// (CLAUDE.md §15): a note-type change on a shared deck must not touch another user's
// user_card_state/review_log for a surviving card, and must cascade/orphan a removed card's
// per-user state the same way for every user with data on it, not just the caller.
func TestNoteRoutes_ChangeNoteType_MultiuserSchedulingStatePreserved(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerEmail := testEmail()
	ownerCookie := loginCookie(t, tx, a, ownerEmail, "correct-horse-battery")
	studentEmail := testEmail()
	loginCookie(t, tx, a, studentEmail, "correct-horse-battery")
	ctx := context.Background()

	deckPath := setupDeckAndNoteType(t, handler, ownerCookie)
	deckID := strings.TrimPrefix(deckPath, "/decks/")
	var basicID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&basicID); err != nil {
		t.Fatalf("lookup Basic2: %v", err)
	}
	w := doRequest(handler, "POST", "/note-types", newReversedNoteTypeBody("Reversed2"), ownerCookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("create reversed note type status = %d: %s", w.Code, w.Body.String())
	}
	var reversedID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Reversed2'`).Scan(&reversedID); err != nil {
		t.Fatalf("lookup Reversed2: %v", err)
	}

	noteBody := url.Values{}
	noteBody.Set("note_type_id", reversedID)
	noteBody.Add("field[]", "Q")
	noteBody.Add("field[]", "A")
	doRequest(handler, "POST", deckPath+"/notes", noteBody.Encode(), ownerCookie, "http://example.com")
	var noteID string
	if err := tx.QueryRow(ctx, `SELECT id FROM notes WHERE note_type_id = $1`, reversedID).Scan(&noteID); err != nil {
		t.Fatalf("lookup note: %v", err)
	}
	var card1ID, card2ID string
	if err := tx.QueryRow(ctx, `SELECT id FROM cards WHERE note_id = $1 AND ordinal = 0`, noteID).Scan(&card1ID); err != nil {
		t.Fatalf("lookup card1: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM cards WHERE note_id = $1 AND ordinal = 1`, noteID).Scan(&card2ID); err != nil {
		t.Fatalf("lookup card2: %v", err)
	}

	var ownerID, studentID string
	if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE email = $1`, ownerEmail).Scan(&ownerID); err != nil {
		t.Fatalf("lookup owner: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE email = $1`, studentEmail).Scan(&studentID); err != nil {
		t.Fatalf("lookup student: %v", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO deck_access (deck_id, user_id, can_view, can_study) VALUES ($1, $2, true, true)`,
		deckID, studentID,
	); err != nil {
		t.Fatalf("grant student access: %v", err)
	}

	// Seed both users' scheduling state directly for speed (both cards, both users), the same
	// shape the grading path would leave behind.
	for _, uid := range []string{ownerID, studentID} {
		for _, cid := range []string{card1ID, card2ID} {
			if _, err := tx.Exec(ctx,
				`INSERT INTO user_card_state (user_id, card_id, due) VALUES ($1, $2, now())`,
				uid, cid,
			); err != nil {
				t.Fatalf("seed user_card_state: %v", err)
			}
			if _, err := tx.Exec(ctx,
				`INSERT INTO review_log
					(user_id, card_id, rating, reviewed_at, state_before, learning_steps_before,
					 elapsed_days_before, scheduled_days_after, review_kind)
				 VALUES ($1, $2, 3, now(), 0, 0, 0, 0, 0)`,
				uid, cid,
			); err != nil {
				t.Fatalf("seed review_log: %v", err)
			}
		}
	}

	editBody := url.Values{}
	editBody.Set("note_type_id", basicID) // drops card2's template/ordinal
	editBody.Add("field[]", "Q")
	editBody.Add("field[]", "A")
	editBody.Set("confirm_note_type_change", "1")
	w = doRequest(handler, "POST", "/notes/"+noteID+"/edit", editBody.Encode(), ownerCookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("note-type change status = %d, want 303: %s", w.Code, w.Body.String())
	}

	if countRows(t, tx, `SELECT count(*) FROM cards WHERE id = $1`, card2ID) != 0 {
		t.Fatal("card2 should have been removed")
	}
	for _, uid := range []string{ownerID, studentID} {
		if countRows(t, tx, `SELECT count(*) FROM user_card_state WHERE user_id = $1 AND card_id = $2`, uid, card1ID) != 1 {
			t.Errorf("card1 user_card_state for user %s should be untouched", uid)
		}
		if countRows(t, tx, `SELECT count(*) FROM user_card_state WHERE user_id = $1 AND card_id = $2`, uid, card2ID) != 0 {
			t.Errorf("card2 user_card_state for user %s should have cascaded away", uid)
		}
		if countRows(t, tx, `SELECT count(*) FROM review_log WHERE user_id = $1 AND card_id = $2`, uid, card2ID) != 1 {
			t.Errorf("card2 review_log for user %s should survive orphaned", uid)
		}
	}
}

func TestNoteRoutes_GoldenPath(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()

	deckPath := setupDeckAndNoteType(t, handler, cookie)
	deckID := strings.TrimPrefix(deckPath, "/decks/")
	var noteTypeID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}

	noteBody := url.Values{}
	noteBody.Set("note_type_id", noteTypeID)
	noteBody.Add("field[]", "Question")
	noteBody.Add("field[]", "Answer")
	noteBody.Set("tags", "tag1 tag2")
	w := doRequest(handler, "POST", deckPath+"/notes", noteBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("create note status = %d, want 303: %s", w.Code, w.Body.String())
	}

	var noteID string
	if err := tx.QueryRow(ctx, `SELECT id FROM notes WHERE deck_id = $1 ORDER BY id DESC LIMIT 1`, deckID).Scan(&noteID); err != nil {
		t.Fatalf("lookup note: %v", err)
	}
	if countRows(t, tx, `SELECT count(*) FROM cards WHERE note_id = $1`, noteID) != 1 {
		t.Error("one card should have been generated (single non-cloze template)")
	}

	w = doRequest(handler, "GET", "/notes/"+noteID+"/edit", "", cookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET edit status = %d, want 200", w.Code)
	}

	editBody := url.Values{}
	editBody.Set("note_type_id", noteTypeID)
	editBody.Add("field[]", "Updated Q")
	editBody.Add("field[]", "Updated A")
	editBody.Set("tags", "tag1")
	w = doRequest(handler, "POST", "/notes/"+noteID+"/edit", editBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("edit status = %d, want 303: %s", w.Code, w.Body.String())
	}

	w = doRequest(handler, "POST", "/notes/"+noteID+"/delete", "", cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("delete status = %d, want 303", w.Code)
	}
	if countRows(t, tx, `SELECT count(*) FROM notes WHERE id = $1`, noteID) != 0 {
		t.Error("note should be gone")
	}
}

func TestNoteRoutes_ClozeGeneratesCardsByOrdinal(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()

	w := doRequest(handler, "POST", "/decks", "name=D", cookie, "http://example.com")
	deckPath := w.Header().Get("Location")
	deckID := strings.TrimPrefix(deckPath, "/decks/")

	ntBody := url.Values{}
	ntBody.Set("name", "Cloze2")
	ntBody.Set("css", "")
	ntBody.Add("is_cloze", "on")
	ntBody.Add("field_name[]", "Text")
	ntBody.Add("template_name[]", "Cloze")
	ntBody.Add("qfmt[]", "{{cloze:Text}}")
	ntBody.Add("afmt[]", "{{cloze:Text}}")
	w = doRequest(handler, "POST", "/note-types", ntBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("create cloze note type status = %d: %s", w.Code, w.Body.String())
	}
	var noteTypeID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Cloze2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup cloze note type: %v", err)
	}

	noteBody := url.Values{}
	noteBody.Set("note_type_id", noteTypeID)
	noteBody.Add("field[]", "{{c1::one}} and {{c2::two}}")
	w = doRequest(handler, "POST", deckPath+"/notes", noteBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("create cloze note status = %d: %s", w.Code, w.Body.String())
	}

	var noteID string
	if err := tx.QueryRow(ctx, `SELECT id FROM notes WHERE deck_id = $1 ORDER BY id DESC LIMIT 1`, deckID).Scan(&noteID); err != nil {
		t.Fatalf("lookup note: %v", err)
	}
	if countRows(t, tx, `SELECT count(*) FROM cards WHERE note_id = $1`, noteID) != 2 {
		t.Error("two cards should have been generated, one per cloze number")
	}
}

// notes.fields is a positional array indexed by fields.ordinal (docs/schema.md); a submission
// with the wrong number of values must be rejected, not silently written misaligned.
func TestNoteRoutes_FieldCountMismatch_400(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()

	deckPath := setupDeckAndNoteType(t, handler, cookie) // note type "Basic2" has 2 fields
	deckID := strings.TrimPrefix(deckPath, "/decks/")
	var noteTypeID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}

	noteBody := url.Values{}
	noteBody.Set("note_type_id", noteTypeID)
	noteBody.Add("field[]", "only one field")
	w := doRequest(handler, "POST", deckPath+"/notes", noteBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", w.Code)
	}
	if countRows(t, tx, `SELECT count(*) FROM notes WHERE deck_id = $1`, deckID) != 0 {
		t.Error("no note should have been created")
	}
}

func TestNoteRoutes_ClozeWithoutMarkers_400(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()

	w := doRequest(handler, "POST", "/decks", "name=D", cookie, "http://example.com")
	deckPath := w.Header().Get("Location")

	ntBody := url.Values{}
	ntBody.Set("name", "Cloze2")
	ntBody.Set("css", "")
	ntBody.Add("is_cloze", "on")
	ntBody.Add("field_name[]", "Text")
	ntBody.Add("template_name[]", "Cloze")
	ntBody.Add("qfmt[]", "{{cloze:Text}}")
	ntBody.Add("afmt[]", "{{cloze:Text}}")
	doRequest(handler, "POST", "/note-types", ntBody.Encode(), cookie, "http://example.com")
	var noteTypeID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Cloze2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup cloze note type: %v", err)
	}

	noteBody := url.Values{}
	noteBody.Set("note_type_id", noteTypeID)
	noteBody.Add("field[]", "no markers here")
	w = doRequest(handler, "POST", deckPath+"/notes", noteBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", w.Code)
	}
}

// A note type left with zero templates (no longer reachable through the app since #89 made the
// edit handler require at least one template, same as create -- so this simulates a data anomaly
// via a direct SQL delete) must reject a note creation attempt with 400, not 500, matching
// desiredCards's ErrNoCards-adjacent "cloze note type has no template" handling.
func TestNoteRoutes_CreateAgainstNoteTypeWithNoTemplates_400(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()

	deckPath := setupDeckAndNoteType(t, handler, cookie)
	var noteTypeID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}

	if _, err := tx.Exec(ctx, `DELETE FROM templates WHERE note_type_id = $1`, noteTypeID); err != nil {
		t.Fatalf("strip templates: %v", err)
	}

	noteBody := url.Values{}
	noteBody.Set("note_type_id", noteTypeID)
	noteBody.Add("field[]", "Q")
	noteBody.Add("field[]", "A")
	w := doRequest(handler, "POST", deckPath+"/notes", noteBody.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400: %s", w.Code, w.Body.String())
	}
}

// A collaborator with can_view but not can_edit_content must not see or use the add-note form:
// GET .../notes/new authorises the same way POST .../notes already does.
func TestNoteRoutes_ViewOnlyCollaborator_CannotAddNote(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	viewerEmail := testEmail()
	viewerCookie := loginCookie(t, tx, a, viewerEmail, "correct-horse-battery")
	ctx := context.Background()

	deckPath := setupDeckAndNoteType(t, handler, ownerCookie)
	deckID := strings.TrimPrefix(deckPath, "/decks/")
	var viewerID string
	if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE email = $1`, viewerEmail).Scan(&viewerID); err != nil {
		t.Fatalf("lookup viewer: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO deck_access (deck_id, user_id, can_view) VALUES ($1, $2, true)`, deckID, viewerID); err != nil {
		t.Fatalf("grant view access: %v", err)
	}

	w := doRequest(handler, "GET", deckPath+"/notes/new", "", viewerCookie, "")
	if w.Code != http.StatusNotFound {
		t.Errorf("view-only GET notes/new status = %d, want 404", w.Code)
	}
}

// #182: the note-type-change dropdown on note_form.html needs can_manage_access on top of the
// can_edit_content that already gates reaching the edit page -- a collaborator without it falls
// back to the hidden fixed note_type_id input, same as a caller with no compatible note types.
func TestNoteRoutes_NoteTypeDropdownGatedByCanManageAccess(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	collabEmail := testEmail()
	collabCookie := loginCookie(t, tx, a, collabEmail, "correct-horse-battery")
	ctx := context.Background()

	deckPath := setupDeckAndNoteType(t, handler, ownerCookie)
	deckID := strings.TrimPrefix(deckPath, "/decks/")
	var basicID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&basicID); err != nil {
		t.Fatalf("lookup Basic2: %v", err)
	}
	// A second field-compatible note type so NoteTypeOptions is non-empty -- otherwise the
	// dropdown would be absent regardless of can_manage_access, and the test would not isolate
	// the flag.
	w := doRequest(handler, "POST", "/note-types", newReversedNoteTypeBody("Reversed2"), ownerCookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("create reversed note type status = %d: %s", w.Code, w.Body.String())
	}

	noteBody := url.Values{}
	noteBody.Set("note_type_id", basicID)
	noteBody.Add("field[]", "Q")
	noteBody.Add("field[]", "A")
	doRequest(handler, "POST", deckPath+"/notes", noteBody.Encode(), ownerCookie, "http://example.com")
	var noteID string
	if err := tx.QueryRow(ctx, `SELECT id FROM notes WHERE note_type_id = $1`, basicID).Scan(&noteID); err != nil {
		t.Fatalf("lookup note: %v", err)
	}

	var collabID string
	if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE email = $1`, collabEmail).Scan(&collabID); err != nil {
		t.Fatalf("lookup collaborator: %v", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO deck_access (deck_id, user_id, can_view, can_edit_content) VALUES ($1, $2, true, true)`,
		deckID, collabID,
	); err != nil {
		t.Fatalf("grant collaborator access: %v", err)
	}

	w = doRequest(handler, "GET", "/notes/"+noteID+"/edit", "", collabCookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("collaborator without can_manage_access GET edit status = %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), `<select id="note_type_id" name="note_type_id">`) {
		t.Errorf("collaborator without can_manage_access should not see the note-type dropdown:\n%s", w.Body.String())
	}

	if _, err := tx.Exec(ctx,
		`UPDATE deck_access SET can_manage_access = true WHERE deck_id = $1 AND user_id = $2`,
		deckID, collabID,
	); err != nil {
		t.Fatalf("grant can_manage_access: %v", err)
	}
	w = doRequest(handler, "GET", "/notes/"+noteID+"/edit", "", collabCookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("collaborator with can_manage_access GET edit status = %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `<select id="note_type_id" name="note_type_id">`) {
		t.Errorf("collaborator with can_manage_access should see the note-type dropdown:\n%s", w.Body.String())
	}
}

func TestNoteRoutes_AccessControl(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	strangerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()

	deckPath := setupDeckAndNoteType(t, handler, ownerCookie)
	deckID := strings.TrimPrefix(deckPath, "/decks/")
	var noteTypeID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}
	noteBody := url.Values{}
	noteBody.Set("note_type_id", noteTypeID)
	noteBody.Add("field[]", "Q")
	noteBody.Add("field[]", "A")
	doRequest(handler, "POST", deckPath+"/notes", noteBody.Encode(), ownerCookie, "http://example.com")
	var noteID string
	if err := tx.QueryRow(ctx, `SELECT id FROM notes WHERE deck_id = $1 ORDER BY id DESC LIMIT 1`, deckID).Scan(&noteID); err != nil {
		t.Fatalf("lookup note: %v", err)
	}

	tests := []struct {
		name, method, path, body string
		wantStatus               int
	}{
		{"stranger GET edit", "GET", "/notes/" + noteID + "/edit", "", http.StatusNotFound},
		{"stranger POST edit", "POST", "/notes/" + noteID + "/edit", "note_type_id=" + noteTypeID + "&field[]=X&field[]=Y", http.StatusNotFound},
		{"stranger POST delete", "POST", "/notes/" + noteID + "/delete", "", http.StatusNotFound},
		{"stranger GET new note in owner's deck", "GET", deckPath + "/notes/new", "", http.StatusNotFound},
		{"stranger POST note preview", "POST", "/notes/" + noteID + "/preview", "note_type_id=" + noteTypeID + "&field[]=X&field[]=Y", http.StatusNotFound},
		{"stranger POST new-note preview in owner's deck", "POST", deckPath + "/notes/preview", "note_type_id=" + noteTypeID + "&field[]=X&field[]=Y", http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := doRequest(handler, tt.method, tt.path, tt.body, strangerCookie, "http://example.com")
			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
			}
		})
	}
}

// createTestNote creates a Basic2 note (the fixture setupDeckAndNoteType leaves behind) in
// deckPath with the given space-separated tags, using the note type owned by whoever deckPath
// belongs to, and returns the new note's id.
func createTestNote(t *testing.T, tx pgx.Tx, handler http.Handler, deckPath string, cookie *http.Cookie, tags string) (noteID string) {
	t.Helper()
	ctx := context.Background()
	deckID := strings.TrimPrefix(deckPath, "/decks/")
	var noteTypeID string
	if err := tx.QueryRow(ctx, `
		SELECT nt.id FROM note_types nt
		JOIN decks d ON d.owner_id = nt.owner_id
		WHERE nt.name = 'Basic2' AND d.id = $1
	`, deckID).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}
	body := url.Values{}
	body.Set("note_type_id", noteTypeID)
	body.Add("field[]", "Q")
	body.Add("field[]", "A")
	body.Set("tags", tags)
	w := doRequest(handler, "POST", deckPath+"/notes", body.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("create note status = %d, want 303: %s", w.Code, w.Body.String())
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM notes WHERE deck_id = $1 ORDER BY id DESC LIMIT 1`, deckID).Scan(&noteID); err != nil {
		t.Fatalf("lookup created note: %v", err)
	}
	return noteID
}

// #241: a caller without can_edit_content on a deck cannot bulk-edit any note in it -- table-
// driven per (permission, operation) as CLAUDE.md §10.5 asks -- including by id-smuggling a note
// id from a *different* deck the caller can legitimately edit into the request. BulkDeleteNotes/
// BulkAddNoteTags/BulkRemoveNoteTags scope to n.deck_id = the route's deck id, so a smuggled note
// from elsewhere never matches and is silently excluded rather than acted on.
func TestNoteRoutes_BulkAccessControl(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	viewerEmail := testEmail()
	viewerCookie := loginCookie(t, tx, a, viewerEmail, "correct-horse-battery")
	strangerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()

	deckAPath := setupDeckAndNoteType(t, handler, ownerCookie)
	deckAID := strings.TrimPrefix(deckAPath, "/decks/")
	noteAID := createTestNote(t, tx, handler, deckAPath, ownerCookie, "tag1")

	// A deck the stranger fully owns (and can edit) -- its note is the smuggling payload: it is
	// a note the stranger CAN edit, submitted against deck A's bulk route, where the stranger
	// has no access at all.
	deckBPath := setupDeckAndNoteType(t, handler, strangerCookie)
	noteBID := createTestNote(t, tx, handler, deckBPath, strangerCookie, "")

	var viewerID string
	if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE email = $1`, viewerEmail).Scan(&viewerID); err != nil {
		t.Fatalf("lookup viewer: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO deck_access (deck_id, user_id, can_view) VALUES ($1, $2, true)`, deckAID, viewerID); err != nil {
		t.Fatalf("grant view access: %v", err)
	}

	tests := []struct {
		name, path, body string
		cookie           *http.Cookie
	}{
		{"stranger bulk-delete", deckAPath + "/notes/bulk-delete", "note_id=" + noteAID, strangerCookie},
		{"stranger bulk-tag-add", deckAPath + "/notes/bulk-tag-add", "note_id=" + noteAID + "&tags=x", strangerCookie},
		{"stranger bulk-tag-remove", deckAPath + "/notes/bulk-tag-remove", "note_id=" + noteAID + "&tags=tag1", strangerCookie},
		{"view-only collaborator bulk-delete", deckAPath + "/notes/bulk-delete", "note_id=" + noteAID, viewerCookie},
		{"view-only collaborator bulk-tag-add", deckAPath + "/notes/bulk-tag-add", "note_id=" + noteAID + "&tags=x", viewerCookie},
		{"view-only collaborator bulk-tag-remove", deckAPath + "/notes/bulk-tag-remove", "note_id=" + noteAID + "&tags=tag1", viewerCookie},
		{"id-smuggling: own note from a different deck", deckAPath + "/notes/bulk-delete", "note_id=" + noteBID, strangerCookie},
		// #242: assigning the lesson is content, so it takes can_edit_content like the rest.
		{"stranger bulk-release-day", deckAPath + "/notes/bulk-release-day", "note_id=" + noteAID + "&release_day=3", strangerCookie},
		{"view-only collaborator bulk-release-day", deckAPath + "/notes/bulk-release-day", "note_id=" + noteAID + "&release_day=3", viewerCookie},
		{"id-smuggling: bulk-release-day on another deck's note", deckAPath + "/notes/bulk-release-day", "note_id=" + noteBID + "&release_day=3", strangerCookie},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := doRequest(handler, "POST", tt.path, tt.body, tt.cookie, "http://example.com")
			if w.Code != http.StatusNotFound {
				t.Errorf("status = %d, want 404: %s", w.Code, w.Body.String())
			}
		})
	}

	if countRows(t, tx, `SELECT count(*) FROM notes WHERE id = $1`, noteAID) != 1 {
		t.Error("noteA should not have been deleted by an unauthorized bulk-delete")
	}
	if countRows(t, tx, `SELECT count(*) FROM notes WHERE release_day <> 0 AND id IN ($1, $2)`, noteAID, noteBID) != 0 {
		t.Error("an unauthorized bulk-release-day assigned a lesson anyway")
	}
	if countRows(t, tx, `SELECT count(*) FROM notes WHERE id = $1`, noteBID) != 1 {
		t.Error("noteB should not have been deleted (id-smuggled into deck A's bulk-delete)")
	}
}

// #241: the allow path for bulk-delete, exercised alongside a mixed selection -- one note the
// caller can legitimately delete plus one smuggled from a deck they cannot touch. The valid note
// must still be deleted (n > 0 -> success), and the smuggled one must be silently excluded, not
// merely uncounted: TestNoteRoutes_BulkAccessControl only covers the all-deny case, so this is
// the only place an authorized bulk-delete of real notes actually runs.
func TestNoteRoutes_BulkDelete_MixedSelection_DeletesAuthorizedIgnoresSmuggled(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	strangerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	deckAPath := setupDeckAndNoteType(t, handler, ownerCookie)
	noteA1ID := createTestNote(t, tx, handler, deckAPath, ownerCookie, "")
	noteA2ID := createTestNote(t, tx, handler, deckAPath, ownerCookie, "")

	deckBPath := setupDeckAndNoteType(t, handler, strangerCookie)
	noteBID := createTestNote(t, tx, handler, deckBPath, strangerCookie, "")

	body := "note_id=" + noteA1ID + "&note_id=" + noteBID
	w := doRequest(handler, "POST", deckAPath+"/notes/bulk-delete", body, ownerCookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("bulk-delete status = %d, want 303: %s", w.Code, w.Body.String())
	}

	if countRows(t, tx, `SELECT count(*) FROM notes WHERE id = $1`, noteA1ID) != 0 {
		t.Error("noteA1 (authorized, selected) should have been deleted")
	}
	if countRows(t, tx, `SELECT count(*) FROM notes WHERE id = $1`, noteA2ID) != 1 {
		t.Error("noteA2 (authorized, NOT selected) should not have been touched")
	}
	if countRows(t, tx, `SELECT count(*) FROM notes WHERE id = $1`, noteBID) != 1 {
		t.Error("noteB (smuggled from an inaccessible deck) should not have been deleted")
	}
}

// #241: the bulk-edit selection UI only ever offers checkboxes for the current page
// (notesPageSize), so a request naming more than maxBulkSelection ids is a hand-crafted request,
// not a real selection -- it must be rejected outright, not silently truncated to the bound.
func TestNoteRoutes_BulkDelete_SelectionOverLimit_400(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	deckPath := setupDeckAndNoteType(t, handler, cookie)

	v := url.Values{}
	for i := 0; i < maxBulkSelection+1; i++ {
		v.Add("note_id", "not-a-real-id")
	}
	w := doRequest(handler, "POST", deckPath+"/notes/bulk-delete", v.Encode(), cookie, "http://example.com")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", w.Code, w.Body.String())
	}
}

// A body ParseForm rejects must stop the handler dead: before the fix, parseBulkRequest returned
// the ok it got from pathUUID, so every bulk route ran its query with a nil selection and then
// appended a second response body to the 400 parseForm had already written.
func TestNoteRoutes_BulkMalformedBody_400Only(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	deckPath := setupDeckAndNoteType(t, handler, cookie)

	for _, action := range []string{"bulk-delete", "bulk-tag-add", "bulk-tag-remove", "bulk-release-day"} {
		t.Run(action, func(t *testing.T) {
			w := doRequest(handler, "POST", deckPath+"/notes/"+action, "note_id=%zz", cookie, "http://example.com")
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", w.Code, w.Body.String())
			}
			// Exactly parseForm's own body, nothing appended: the leak let the handler run on
			// and write a second response (the 404 page, or the next validator's message) after
			// this 400 was already sent.
			if got := w.Body.String(); got != "bad request\n" {
				t.Errorf("body = %q, want just parseForm's 400", got)
			}
		})
	}
}

// #90/#241: a bulk action returns to the page the selection was made on, not to page 1 -- pacing a
// large deck is dozens of apply-to-many rounds deep into the list. The cursor is re-encoded rather
// than echoed, so a malformed one drops back to the start instead of reaching the Location header.
func TestNoteRoutes_BulkRedirect_KeepsThePage(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	deckPath := setupDeckAndNoteType(t, handler, cookie)
	noteID := createTestNote(t, tx, handler, deckPath, cookie, "keep")

	var cursorID pgtype.UUID
	if err := cursorID.Scan(noteID); err != nil {
		t.Fatalf("scan note id: %v", err)
	}
	cursor := encodeNoteCursor(noteCursor{sortKey: 7, id: cursorID})
	tests := []struct {
		name, cursor, wantLocation string
	}{
		{"page cursor is kept", cursor, deckPath + "?notesCursor=" + cursor + "#notes"},
		{"first page has no cursor", "", deckPath + "#notes"},
		{"malformed cursor falls back to the start", "not!base64", deckPath + "#notes"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := url.Values{"note_id": {noteID}, "tags": {"x"}, "notesCursor": {tt.cursor}}.Encode()
			w := doRequest(handler, "POST", deckPath+"/notes/bulk-tag-add", body, cookie, "http://example.com")
			if w.Code != http.StatusSeeOther {
				t.Fatalf("status = %d, want 303: %s", w.Code, w.Body.String())
			}
			if got := w.Header().Get("Location"); got != tt.wantLocation {
				t.Errorf("Location = %q, want %q", got, tt.wantLocation)
			}
		})
	}
}

// #241: bulk tag add/remove must be idempotent (replaying the same operation is a no-op) and
// must not disturb tags outside the ones named in the request.
func TestNoteRoutes_BulkTags_IdempotentPreservesOtherTags(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()

	deckPath := setupDeckAndNoteType(t, handler, cookie)
	noteID := createTestNote(t, tx, handler, deckPath, cookie, "keep")

	readTags := func() []string {
		var tags []string
		if err := tx.QueryRow(ctx, `SELECT tags FROM notes WHERE id = $1`, noteID).Scan(&tags); err != nil {
			t.Fatalf("read tags: %v", err)
		}
		slices.Sort(tags)
		return tags
	}
	wantEqual := func(got, want []string) {
		if len(got) != len(want) {
			t.Fatalf("tags = %v, want %v", got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("tags = %v, want %v", got, want)
			}
		}
	}

	addBody := "note_id=" + noteID + "&tags=new"
	for i := 0; i < 2; i++ {
		w := doRequest(handler, "POST", deckPath+"/notes/bulk-tag-add", addBody, cookie, "http://example.com")
		if w.Code != http.StatusSeeOther {
			t.Fatalf("bulk-tag-add[%d] status = %d, want 303: %s", i, w.Code, w.Body.String())
		}
	}
	wantEqual(readTags(), []string{"keep", "new"})

	removeBody := "note_id=" + noteID + "&tags=new"
	for i := 0; i < 2; i++ {
		w := doRequest(handler, "POST", deckPath+"/notes/bulk-tag-remove", removeBody, cookie, "http://example.com")
		if w.Code != http.StatusSeeOther {
			t.Fatalf("bulk-tag-remove[%d] status = %d, want 303: %s", i, w.Code, w.Body.String())
		}
	}
	wantEqual(readTags(), []string{"keep"})
}

// #242: the allow path for assigning a lesson to a selection -- set, then un-assign (a blank value
// means lesson 0, "available immediately"), with an unselected note untouched throughout.
func TestNoteRoutes_BulkSetReleaseDay(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	deckPath := setupDeckAndNoteType(t, handler, cookie)
	selected := createTestNote(t, tx, handler, deckPath, cookie, "")
	untouched := createTestNote(t, tx, handler, deckPath, cookie, "")

	releaseDay := func(t *testing.T, noteID string) int32 {
		t.Helper()
		var day int32
		if err := tx.QueryRow(context.Background(), `SELECT release_day FROM notes WHERE id = $1`, noteID).Scan(&day); err != nil {
			t.Fatalf("read release_day: %v", err)
		}
		return day
	}

	w := doRequest(handler, "POST", deckPath+"/notes/bulk-release-day", "note_id="+selected+"&release_day=3", cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("bulk-release-day status = %d, want 303: %s", w.Code, w.Body.String())
	}
	if got := releaseDay(t, selected); got != 3 {
		t.Errorf("selected note release_day = %d, want 3", got)
	}
	if got := releaseDay(t, untouched); got != 0 {
		t.Errorf("unselected note release_day = %d, want 0", got)
	}

	t.Run("a blank value un-assigns", func(t *testing.T) {
		w := doRequest(handler, "POST", deckPath+"/notes/bulk-release-day", "note_id="+selected+"&release_day=", cookie, "http://example.com")
		if w.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303: %s", w.Code, w.Body.String())
		}
		if got := releaseDay(t, selected); got != 0 {
			t.Errorf("release_day = %d after un-assigning, want 0", got)
		}
	})

	for _, v := range []string{"abc", "-1", "1000", "4294967296"} {
		t.Run("rejects release_day="+v, func(t *testing.T) {
			w := doRequest(handler, "POST", deckPath+"/notes/bulk-release-day", "note_id="+selected+"&release_day="+v, cookie, "http://example.com")
			if w.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400: %s", w.Code, w.Body.String())
			}
			if got := releaseDay(t, selected); got != 0 {
				t.Errorf("release_day = %d after a rejected request, want it unchanged (0)", got)
			}
		})
	}
}

// #223: the per-note Suspend/Unsuspend toggle applies to every card generated from the note, for
// the caller's own user_card_state rows -- gated on can_study (independent of the
// CanEditContent-gated bulk toolbar tested above). Uses newReversedNoteTypeBody's 2-template
// note type so the note has 2 cards, exercising the "flip every card to the same new state"
// behaviour ToggleSuspendCardsForNote computes from their current combined state.
func TestNoteRoutes_SuspendCards_GoldenPath(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	deckPath := setupDeckAndNoteType(t, handler, ownerCookie)
	deckID := strings.TrimPrefix(deckPath, "/decks/")

	w := doRequest(handler, "POST", "/note-types", newReversedNoteTypeBody("Reversed2"), ownerCookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("create reversed note type status = %d: %s", w.Code, w.Body.String())
	}
	var reversedID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Reversed2'`).Scan(&reversedID); err != nil {
		t.Fatalf("lookup Reversed2: %v", err)
	}
	noteBody := url.Values{}
	noteBody.Set("note_type_id", reversedID)
	noteBody.Add("field[]", "Q")
	noteBody.Add("field[]", "A")
	w = doRequest(handler, "POST", deckPath+"/notes", noteBody.Encode(), ownerCookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("create note status = %d: %s", w.Code, w.Body.String())
	}
	var noteID string
	if err := tx.QueryRow(ctx, `SELECT id FROM notes WHERE note_type_id = $1`, reversedID).Scan(&noteID); err != nil {
		t.Fatalf("lookup note: %v", err)
	}
	if countRows(t, tx, `SELECT count(*) FROM cards WHERE note_id = $1`, noteID) != 2 {
		t.Fatal("note should have 2 cards (one per template)")
	}

	studentEmail := testEmail()
	studentCookie := loginCookie(t, tx, a, studentEmail, "correct-horse-battery")
	studentID := userID(t, ctx, tx, studentEmail)
	if _, err := tx.Exec(ctx, `INSERT INTO deck_access (deck_id, user_id, can_view, can_study) VALUES ($1, $2, true, true)`,
		deckID, studentID); err != nil {
		t.Fatalf("grant student access: %v", err)
	}

	suspendPath := deckPath + "/notes/" + noteID + "/suspend-cards"
	countSuspended := func(t *testing.T) int64 {
		t.Helper()
		return countRows(t, tx, `SELECT count(*) FROM user_card_state ucs
			JOIN cards c ON c.id = ucs.card_id
			WHERE c.note_id = $1 AND ucs.user_id = $2 AND ucs.suspended`, noteID, studentID)
	}

	// Never-seen cards (no user_card_state rows yet): toggling suspends both.
	w = doRequest(handler, "POST", suspendPath, "", studentCookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("suspend status = %d, want 303: %s", w.Code, w.Body.String())
	}
	if n := countSuspended(t); n != 2 {
		t.Fatalf("suspended card count = %d, want 2", n)
	}

	// Toggling again un-suspends both.
	w = doRequest(handler, "POST", suspendPath, "", studentCookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("unsuspend status = %d, want 303: %s", w.Code, w.Body.String())
	}
	if n := countSuspended(t); n != 0 {
		t.Fatalf("suspended card count = %d, want 0 after toggling back", n)
	}
}

// Mirrors TestFlagRoutes_AccessControl's shape: stranger/view-only/manager-without-can_study
// all 404, and a note real but belonging to a different deck than the URL's {deckId} also 404s.
func TestNoteRoutes_SuspendCards_AccessControl(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	deckPath := setupDeckAndNoteType(t, handler, ownerCookie)
	deckID := strings.TrimPrefix(deckPath, "/decks/")
	noteID := createTestNote(t, tx, handler, deckPath, ownerCookie, "")

	strangerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	viewOnlyEmail := testEmail()
	viewOnlyCookie := loginCookie(t, tx, a, viewOnlyEmail, "correct-horse-battery")
	viewOnlyID := userID(t, ctx, tx, viewOnlyEmail)
	if _, err := tx.Exec(ctx, `INSERT INTO deck_access (deck_id, user_id, can_view) VALUES ($1, $2, true)`,
		deckID, viewOnlyID); err != nil {
		t.Fatalf("grant view-only access: %v", err)
	}

	managerEmail := testEmail()
	managerCookie := loginCookie(t, tx, a, managerEmail, "correct-horse-battery")
	managerID := userID(t, ctx, tx, managerEmail)
	if _, err := tx.Exec(ctx, `INSERT INTO deck_access (deck_id, user_id, can_view, can_manage_access) VALUES ($1, $2, true, true)`,
		deckID, managerID); err != nil {
		t.Fatalf("grant manager access: %v", err)
	}

	suspendPath := deckPath + "/notes/" + noteID + "/suspend-cards"
	tests := []struct {
		name       string
		cookie     *http.Cookie
		wantStatus int
	}{
		{"stranger", strangerCookie, http.StatusNotFound},
		{"view-only (no can_study)", viewOnlyCookie, http.StatusNotFound},
		{"manager (can_manage_access, no can_study)", managerCookie, http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := doRequest(handler, "POST", suspendPath, "", tt.cookie, "http://example.com")
			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d: %s", w.Code, tt.wantStatus, w.Body.String())
			}
		})
	}
	if n := countRows(t, tx, `SELECT count(*) FROM user_card_state ucs JOIN cards c ON c.id = ucs.card_id
		WHERE c.note_id = $1 AND ucs.suspended`, noteID); n != 0 {
		t.Error("an unauthorized suspend-cards request must not have suspended anything")
	}

	// A note real but belonging to a different deck than the URL's {deckId} must 404. No note
	// type needed on deck B -- it only has to exist, matching flags_test.go's equivalent
	// cross-deck check -- and setupDeckAndNoteType can't be reused here since note types are
	// owner-scoped unique by name (CLAUDE.md §2.2), so a second call for the same owner 409s.
	w := doRequest(handler, "POST", "/decks", "name=Other Deck", ownerCookie, "http://example.com")
	deckBID := strings.TrimPrefix(w.Header().Get("Location"), "/decks/")
	w = doRequest(handler, "POST", "/decks/"+deckBID+"/notes/"+noteID+"/suspend-cards", "", ownerCookie, "http://example.com")
	if w.Code != http.StatusNotFound {
		t.Errorf("suspending deck A's note via deck B's URL status = %d, want 404: %s", w.Code, w.Body.String())
	}
}

// #231: tags are bounded by count (after dedup) and per-tag byte length, on create and on bulk add.
func TestNoteTags_Limits(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()
	deckPath := setupDeckAndNoteType(t, handler, cookie)
	deckID := strings.TrimPrefix(deckPath, "/decks/")

	manyTags := func(n int) string {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = fmt.Sprintf("t%d", i)
		}
		return strings.Join(parts, " ")
	}
	var noteTypeID string
	if err := tx.QueryRow(ctx, `SELECT nt.id FROM note_types nt JOIN decks d ON d.owner_id = nt.owner_id WHERE nt.name = 'Basic2' AND d.id = $1`, deckID).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}
	create := func(tags string) int {
		v := url.Values{"note_type_id": {noteTypeID}, "field[]": {"Q", "A"}, "tags": {tags}}
		return doRequest(handler, "POST", deckPath+"/notes", v.Encode(), cookie, "http://example.com").Code
	}
	tests := []struct {
		name string
		tags string
		want int
	}{
		{"64 tags", manyTags(64), http.StatusSeeOther},
		{"65 tags", manyTags(65), http.StatusBadRequest},
		{"100-byte tag", strings.Repeat("a", 100), http.StatusSeeOther},
		{"101-byte tag", strings.Repeat("a", 101), http.StatusBadRequest},
	}
	for _, tt := range tests {
		before := countRows(t, tx, `SELECT count(*) FROM notes WHERE deck_id = $1`, deckID)
		if got := create(tt.tags); got != tt.want {
			t.Errorf("%s: status = %d, want %d", tt.name, got, tt.want)
		}
		after := countRows(t, tx, `SELECT count(*) FROM notes WHERE deck_id = $1`, deckID)
		if wrote := after - before; (tt.want == http.StatusSeeOther) != (wrote == 1) {
			t.Errorf("%s: wrote %d notes", tt.name, wrote)
		}
	}

	noteID := createTestNote(t, tx, handler, deckPath, cookie, "keep")
	body := url.Values{"note_id": {noteID}, "tags": {manyTags(65)}}.Encode()
	w := doRequest(handler, "POST", deckPath+"/notes/bulk-tag-add", body, cookie, "http://example.com")
	if w.Code != http.StatusBadRequest {
		t.Errorf("bulk-tag-add 65 tags status = %d, want 400", w.Code)
	}
	if n := countRows(t, tx, `SELECT cardinality(tags) FROM notes WHERE id = $1`, noteID); n != 1 {
		t.Errorf("tags changed by rejected bulk add: cardinality = %d, want 1", n)
	}

	// Bulk add bounds each note's merged list, not just the request: 60 + 5 new would be 65.
	if _, err := tx.Exec(ctx, `UPDATE notes SET tags = string_to_array($2, ' ') WHERE id = $1`, noteID, manyTags(60)); err != nil {
		t.Fatalf("seed 60 tags: %v", err)
	}
	body = url.Values{"note_id": {noteID}, "tags": {"x1 x2 x3 x4 x5"}}.Encode()
	doRequest(handler, "POST", deckPath+"/notes/bulk-tag-add", body, cookie, "http://example.com")
	if n := countRows(t, tx, `SELECT cardinality(tags) FROM notes WHERE id = $1`, noteID); n != 60 {
		t.Errorf("bulk add past the per-note cap: cardinality = %d, want 60", n)
	}
	body = url.Values{"note_id": {noteID}, "tags": {"x1 x2 x3 x4"}}.Encode()
	if w := doRequest(handler, "POST", deckPath+"/notes/bulk-tag-add", body, cookie, "http://example.com"); w.Code != http.StatusSeeOther {
		t.Errorf("bulk add up to the cap status = %d, want 303", w.Code)
	}
	if n := countRows(t, tx, `SELECT cardinality(tags) FROM notes WHERE id = $1`, noteID); n != 64 {
		t.Errorf("bulk add up to the cap: cardinality = %d, want 64", n)
	}

	// Characters, not bytes: 100 two-byte runes is at the limit.
	if got := create(strings.Repeat("é", 100)); got != http.StatusSeeOther {
		t.Errorf("100-char non-ASCII tag status = %d, want 303", got)
	}
}

// #231: an edit grandfathers the tags an (unbounded) import left on the note, so resubmitting them
// still saves, but it bounds whatever the edit adds.
func TestNoteEdit_GrandfathersImportedTags(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	ctx := context.Background()
	deckPath := setupDeckAndNoteType(t, handler, cookie)
	noteID := createTestNote(t, tx, handler, deckPath, cookie, "keep")
	var noteTypeID string
	if err := tx.QueryRow(ctx, `SELECT note_type_id FROM notes WHERE id = $1`, noteID).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}

	parts := make([]string, 65)
	for i := range parts {
		parts[i] = fmt.Sprintf("t%d", i)
	}
	imported := strings.Join(parts, " ") + " " + strings.Repeat("a", 101) // 66 tags, one over-long
	if _, err := tx.Exec(ctx, `UPDATE notes SET tags = string_to_array($2, ' ') WHERE id = $1`, noteID, imported); err != nil {
		t.Fatalf("seed imported tags: %v", err)
	}
	edit := func(tags string) int {
		v := url.Values{"note_type_id": {noteTypeID}, "field[]": {"Q2", "A"}, "tags": {tags}}
		return doRequest(handler, "POST", "/notes/"+noteID+"/edit", v.Encode(), cookie, "http://example.com").Code
	}

	if got := edit(imported); got != http.StatusSeeOther {
		t.Errorf("resubmitting imported tags status = %d, want 303", got)
	}
	if got := edit(imported + " extra"); got != http.StatusBadRequest {
		t.Errorf("growing an over-cap tag list status = %d, want 400", got)
	}
	if got := edit(strings.Replace(imported, "t0 ", strings.Repeat("b", 101)+" ", 1)); got != http.StatusBadRequest {
		t.Errorf("adding a new over-long tag status = %d, want 400", got)
	}
}

// #231: bulk-tag-remove is not subject to the tag limits, so an oversized tag (e.g. imported) can
// still be cleared.
func TestBulkTagRemove_OversizedTagStillRemovable(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	deckPath := setupDeckAndNoteType(t, handler, cookie)
	noteID := createTestNote(t, tx, handler, deckPath, cookie, "keep")
	long := strings.Repeat("a", 101)
	if _, err := tx.Exec(context.Background(), `UPDATE notes SET tags = ARRAY['keep', $2]::text[] WHERE id = $1`, noteID, long); err != nil {
		t.Fatalf("seed oversized tag: %v", err)
	}
	body := url.Values{"note_id": {noteID}, "tags": {long}}.Encode()
	w := doRequest(handler, "POST", deckPath+"/notes/bulk-tag-remove", body, cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("bulk-tag-remove status = %d, want 303: %s", w.Code, w.Body.String())
	}
	if n := countRows(t, tx, `SELECT cardinality(tags) FROM notes WHERE id = $1`, noteID); n != 1 {
		t.Errorf("cardinality = %d, want 1", n)
	}
}

// #224: only a right-to-left field's textarea gets dir="rtl", on the add and the edit form.
func TestNoteForm_RTLField(t *testing.T) {
	f := newFieldFlagFixture(t)
	f.exec(t, `UPDATE fields SET is_rtl = true WHERE id = $1`, f.back)
	deckPath := doRequest(f.handler, "POST", "/decks", "name=D", f.cookie, "http://example.com").Header().Get("Location")
	addNotes(t, f.handler, f.cookie, deckPath, f.id, 1)
	var noteID string
	if err := f.tx.QueryRow(context.Background(), `SELECT id FROM notes WHERE note_type_id = $1`, f.id).Scan(&noteID); err != nil {
		t.Fatalf("lookup note: %v", err)
	}

	for _, tc := range []struct{ name, path, front, back string }{
		{"add", deckPath + "/notes/new?note_type_id=" + f.id, `<textarea name="field[]"></textarea>`, `<textarea name="field[]" dir="rtl"></textarea>`},
		{"edit", "/notes/" + noteID + "/edit", `<textarea name="field[]">Q0</textarea>`, `<textarea name="field[]" dir="rtl">A0</textarea>`},
	} {
		page := doRequest(f.handler, "GET", tc.path, "", f.cookie, "").Body.String()
		if strings.Count(page, tc.front) != 1 || strings.Count(page, tc.back) != 1 {
			t.Errorf("%s form: want one %s and one %s: %s", tc.name, tc.front, tc.back, page)
		}
	}
}

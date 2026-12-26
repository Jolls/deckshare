package http

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Jolls/deckshare/internal/auth"
)

// An import form left open while another tab switches accounts must not import into the new one: a
// package can carry review history, which is permanent (#179, CLAUDE.md §2.5).
func TestImportRoutes_FormFromAnotherAccount(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	first := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	secondEmail := testEmail()
	second := loginCookie(t, tx, a, secondEmail, "correct-horse-battery")
	action := postAction(t, handler, "/import", "/import", first)

	w := doUploadRequest(t, asBrowser(handler), action, "file", "m.apkg", readMathFixture(t), second, "http://example.com")
	if w.Code != http.StatusConflict {
		t.Errorf("status = %d, want 409", w.Code)
	}
	if !strings.Contains(w.Body.String(), "nothing was saved") {
		t.Error("the page does not say that nothing was saved")
	}
	if n := countRows(t, tx, `SELECT count(*) FROM decks d JOIN users u ON u.id = d.owner_id WHERE u.email = $1`, secondEmail); n != 0 {
		t.Errorf("%d decks imported into the other account, want 0", n)
	}
	for name, tt := range map[string]struct {
		action string
		cookie *http.Cookie
	}{"first account": {action, first}, "second account, trying again": {postAction(t, handler, "/import", "/import", second), second}} {
		if w := doUploadRequest(t, handler, tt.action, "file", "m.apkg", readMathFixture(t), tt.cookie, "http://example.com"); w.Code != http.StatusSeeOther {
			t.Errorf("%s: status = %d, want 303", name, w.Code)
		}
	}
}

func TestAIImportRoutes_FormFromAnotherAccount(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	handler, a := newTestHandler(t, tx, auth.Config{})
	first := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	secondEmail := testEmail()
	second := loginCookie(t, tx, a, secondEmail, "correct-horse-battery")
	deckID := strings.TrimPrefix(setupDeckAndNoteType(t, handler, first), "/decks/")
	var noteTypeID string
	if err := tx.QueryRow(ctx, `SELECT nt.id FROM note_types nt JOIN decks d ON d.owner_id = nt.owner_id
		WHERE d.id = $1 AND nt.name = 'Basic2'`, deckID).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}
	// The second account can edit the deck too, so only the account check can refuse it.
	if _, err := tx.Exec(ctx, `INSERT INTO deck_access (deck_id, user_id, can_view, can_edit_content)
		SELECT $1, id, true, true FROM users WHERE email = $2`, deckID, secondEmail); err != nil {
		t.Fatalf("grant access: %v", err)
	}
	// A note, so the second account may use the note type.
	form := url.Values{"deck_id": {deckID}, "note_type_id": {noteTypeID}, "text": {`{"fields":["Q1","A1"]}`}}
	if w := doRequest(handler, "POST", "/import/ai", form.Encode(), first, "http://example.com"); w.Code != http.StatusSeeOther {
		t.Fatalf("setup import = %d: %s", w.Code, w.Body.String())
	}
	action := postAction(t, handler, "/import/ai?deck_id="+deckID+"&note_type_id="+noteTypeID, "/import/ai", first)

	for _, tt := range []struct {
		name   string
		cookie *http.Cookie
		status int
		notes  int
	}{{"other account", second, http.StatusConflict, 1}, {"same account", first, http.StatusSeeOther, 2}} {
		form.Set("text", `{"fields":["Q2","A2"]}`)
		if w := doRequest(handler, "POST", action, form.Encode(), tt.cookie, "http://example.com"); w.Code != tt.status {
			t.Errorf("%s: status = %d, want %d: %s", tt.name, w.Code, tt.status, w.Body.String())
		}
		if n := countRows(t, tx, `SELECT count(*) FROM notes WHERE deck_id = $1`, deckID); int(n) != tt.notes {
			t.Errorf("%s: %d notes, want %d", tt.name, n, tt.notes)
		}
	}
}

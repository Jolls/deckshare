package http

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Jolls/deckshare/internal/auth"
)

func grantStudier(t *testing.T, tx pgx.Tx, deckID, userID string) {
	t.Helper()
	if _, err := tx.Exec(context.Background(),
		`INSERT INTO deck_access (deck_id, user_id, can_view, can_study) VALUES ($1, $2, true, true)`, deckID, userID); err != nil {
		t.Fatalf("grant study access: %v", err)
	}
}

// The page, its refill and Study All each carry the card's note id, for the Edit note link (#229), only
// when the user may edit that note.
func TestReviewCards_EditNoteID(t *testing.T) {
	ctx := context.Background()
	clock := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{}, func() time.Time { return clock })
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	deckID, cardID := setupOneCard(t, tx, handler, ownerCookie)
	email := testEmail()
	studierCookie := loginCookie(t, tx, a, email, "correct-horse-battery")
	grantStudier(t, tx, deckID, userID(t, ctx, tx, email))
	studierDeckID, studierCardID := setupOneCard(t, tx, handler, studierCookie)

	noteOf := func(card string) (id string) {
		t.Helper()
		if err := tx.QueryRow(ctx, `SELECT note_id FROM cards WHERE id = $1`, card).Scan(&id); err != nil {
			t.Fatalf("lookup note: %v", err)
		}
		return id
	}
	check := func(name, path string, cookie *http.Cookie, card, want string) {
		t.Helper()
		body := doRequest(handler, "GET", path, "", cookie, "").Body.String()
		if got := extractCardAttrs(t, body, card)["data-edit-note-id"]; got != want {
			t.Errorf("%s: data-edit-note-id = %q, want %q", name, got, want)
		}
	}
	page, refill := "/decks/"+deckID+"/review", "/api/reviews/next?deck="+deckID+"&cursor="
	check("owner, page", page, ownerCookie, cardID, noteOf(cardID))
	check("owner, refill", refill, ownerCookie, cardID, noteOf(cardID))
	check("study-only, page", page, studierCookie, cardID, "")
	check("study-only, refill", refill, studierCookie, cardID, "")
	// Study All mixes decks, so the answer differs from card to card.
	check("Study All, shared deck", "/study", studierCookie, cardID, "")
	check("Study All, own deck", "/study", studierCookie, studierCardID, noteOf(studierCardID))

	// An import can file a note's cards outside the note's own deck. The note's deck decides, for
	// the link as for the route behind it.
	if _, err := tx.Exec(ctx, `UPDATE cards SET deck_id = $1 WHERE id = $2`, studierDeckID, cardID); err != nil {
		t.Fatalf("move card: %v", err)
	}
	check("card in own deck, note in shared deck", "/study", studierCookie, cardID, "")
	if w := doRequest(handler, "GET", "/notes/"+noteOf(cardID)+"/edit", "", studierCookie, ""); w.Code != http.StatusNotFound {
		t.Errorf("edit form status = %d, want 404", w.Code)
	}
}

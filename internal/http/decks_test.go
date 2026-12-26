package http

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Jolls/deckshare/internal/auth"
	"github.com/Jolls/deckshare/internal/review"
)

func TestDeckRoutes_GoldenPath(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	w := doRequest(handler, "POST", "/decks", "name=My Deck&description=desc", cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST /decks status = %d, want 303", w.Code)
	}
	loc := w.Header().Get("Location")
	if loc == "" || loc == "/decks" {
		t.Fatalf("Location = %q, want /decks/{id}", loc)
	}

	w = doRequest(handler, "GET", loc, "", cookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200", loc, w.Code)
	}

	w = doRequest(handler, "GET", "/decks", "", cookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /decks status = %d, want 200", w.Code)
	}

	w = doRequest(handler, "POST", loc+"/edit", "name=Renamed&description=", cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST edit status = %d, want 303", w.Code)
	}

	w = doRequest(handler, "POST", loc+"/delete", "", cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST delete status = %d, want 303", w.Code)
	}

	w = doRequest(handler, "GET", loc, "", cookie, "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("GET deleted deck status = %d, want 404", w.Code)
	}
}

// A deck that exists but is invisible to the caller must 404, never 403 -- one row per route
// asserting exactly that (CLAUDE.md §10.5).
func TestDeckRoutes_AccessControl(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	strangerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	w := doRequest(handler, "POST", "/decks", "name=Owner Deck", ownerCookie, "http://example.com")
	deckPath := w.Header().Get("Location")

	tests := []struct {
		name, method, path, body string
		cookie                   *http.Cookie
		wantStatus               int
	}{
		{"no session GET deck", "GET", deckPath, "", nil, http.StatusSeeOther},
		{"stranger GET deck", "GET", deckPath, "", strangerCookie, http.StatusNotFound},
		{"stranger GET edit", "GET", deckPath + "/edit", "", strangerCookie, http.StatusNotFound},
		{"stranger POST edit", "POST", deckPath + "/edit", "name=Hijacked", strangerCookie, http.StatusNotFound},
		{"stranger POST delete", "POST", deckPath + "/delete", "", strangerCookie, http.StatusNotFound},
		{"nonexistent deck", "GET", "/decks/00000000-0000-0000-0000-000000000000", "", ownerCookie, http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			origin := ""
			if tt.method == "POST" {
				origin = "http://example.com"
			}
			w := doRequest(handler, tt.method, tt.path, tt.body, tt.cookie, origin)
			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
			}
		})
	}
}

func TestDeckFsrsRoute_GoldenPath(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	handler, a := newTestHandler(t, tx, auth.Config{})
	email := testEmail()
	cookie := loginCookie(t, tx, a, email, "correct-horse-battery")

	w := doRequest(handler, "POST", "/decks", "name=My Deck", cookie, "http://example.com")
	deckPath := w.Header().Get("Location")
	deckID := strings.TrimPrefix(deckPath, "/decks/")

	w = doRequest(handler, "POST", deckPath+"/settings/fsrs", "desired_retention=0.8", cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303: %s", w.Code, w.Body.String())
	}
	if loc := w.Header().Get("Location"); loc != deckPath {
		t.Errorf("Location = %q, want %q", loc, deckPath)
	}

	id := userID(t, ctx, tx, email)
	if n := countRows(t, tx, `SELECT count(*) FROM user_fsrs_params WHERE user_id = $1 AND deck_id = $2 AND desired_retention = 0.8`, id, deckID); n != 1 {
		t.Error("per-deck row should reflect the update")
	}
}

// A caller with can_view but not can_study on the deck must 404, the same collapse-existence
// rule as every other deck route (CLAUDE.md §10.5) -- and no row should be written.
func TestDeckFsrsRoute_DeniesWithoutCanStudy(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	viewerEmail := testEmail()
	viewerCookie := loginCookie(t, tx, a, viewerEmail, "correct-horse-battery")
	viewerID := userID(t, ctx, tx, viewerEmail)

	w := doRequest(handler, "POST", "/decks", "name=Owner Deck", ownerCookie, "http://example.com")
	deckPath := w.Header().Get("Location")
	deckID := strings.TrimPrefix(deckPath, "/decks/")

	if _, err := tx.Exec(ctx, `INSERT INTO deck_access (deck_id, user_id, can_view) VALUES ($1, $2, true)`, deckID, viewerID); err != nil {
		t.Fatalf("grant viewer access: %v", err)
	}

	w = doRequest(handler, "POST", deckPath+"/settings/fsrs", "desired_retention=0.8", viewerCookie, "http://example.com")
	if w.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", w.Code)
	}
	if n := countRows(t, tx, `SELECT count(*) FROM user_fsrs_params WHERE user_id = $1 AND deck_id = $2`, viewerID, deckID); n != 0 {
		t.Error("no row should have been written without can_study")
	}
}

// The queue summary (#80) counts New, Learning, and Due using the same eligibility rules as the
// review queue itself (reviews.sql). state/due/last_review are set directly rather than through
// grading, since a card graded today is deliberately excluded from today's queue (same-day
// last_review guard) and would not exercise the Learning/Due buckets otherwise.
func TestDeckQueueCounts(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	clock := time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC) // study day: 03-02 04:00Z .. 03-03 04:00Z
	handler, a := newTestHandler(t, tx, auth.Config{}, func() time.Time { return clock })
	email := testEmail()
	cookie := loginCookie(t, tx, a, email, "correct-horse-battery")

	deckPath := setupDeckAndNoteType(t, handler, cookie)
	deckID := strings.TrimPrefix(deckPath, "/decks/")
	var noteTypeID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}
	addNotes(t, handler, cookie, deckPath, noteTypeID, 3)

	rows, err := tx.Query(ctx, `SELECT id FROM cards WHERE deck_id = $1 ORDER BY id`, deckID)
	if err != nil {
		t.Fatalf("list cards: %v", err)
	}
	var cardIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan card id: %v", err)
		}
		cardIDs = append(cardIDs, id)
	}
	rows.Close()
	if len(cardIDs) != 3 {
		t.Fatalf("got %d cards, want 3", len(cardIDs))
	}
	id := userID(t, ctx, tx, email)

	// cardIDs[0] stays unseen (New). cardIDs[1] is mid-learning from yesterday, due now.
	// cardIDs[2] is a review card from yesterday, due now.
	yesterday := clock.Add(-24 * time.Hour)
	if _, err := tx.Exec(ctx, `INSERT INTO user_card_state (user_id, card_id, due, state, last_review)
		VALUES ($1, $2, $3, 1, $4)`, id, cardIDs[1], clock, yesterday); err != nil {
		t.Fatalf("insert learning state: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO user_card_state (user_id, card_id, due, state, last_review)
		VALUES ($1, $2, $3, 2, $4)`, id, cardIDs[2], clock, yesterday); err != nil {
		t.Fatalf("insert review state: %v", err)
	}

	w := doRequest(handler, "GET", deckPath, "", cookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d", deckPath, w.Code)
	}
	if body := w.Body.String(); !strings.Contains(body, "New: 1") || !strings.Contains(body, "Learning: 1") || !strings.Contains(body, "Due: 1") {
		t.Errorf("deck page body missing expected queue summary:\n%s", body)
	}

	w = doRequest(handler, "GET", "/decks", "", cookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /decks status = %d", w.Code)
	}
	body := w.Body.String()
	rowRe := regexp.MustCompile(`<td>3</td>\s*<td>1</td>\s*<td>1</td>\s*<td>1</td>`)
	if !rowRe.MatchString(body) {
		t.Errorf("/decks body missing expected Cards/New/Learning/Due row:\n%s", body)
	}
}

// A collaborator with can_view but not can_study must not see queue counts for a deck they
// cannot actually study (#80) -- the same collapse-to-nothing rule the review queue itself
// applies (ListDueCardsForStudy requires can_view AND can_study).
func TestDeckQueueCounts_RequiresCanStudy(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	viewerEmail := testEmail()
	viewerCookie := loginCookie(t, tx, a, viewerEmail, "correct-horse-battery")
	viewerID := userID(t, ctx, tx, viewerEmail)

	deckID, _ := setupOneCard(t, tx, handler, ownerCookie)
	deckPath := "/decks/" + deckID

	if _, err := tx.Exec(ctx, `INSERT INTO deck_access (deck_id, user_id, can_view) VALUES ($1, $2, true)`, deckID, viewerID); err != nil {
		t.Fatalf("grant viewer access: %v", err)
	}

	w := doRequest(handler, "GET", deckPath, "", viewerCookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d", deckPath, w.Code)
	}
	if body := w.Body.String(); !strings.Contains(body, "New: 0") || !strings.Contains(body, "Learning: 0") || !strings.Contains(body, "Due: 0") {
		t.Errorf("view-only collaborator should see zero queue counts, got:\n%s", body)
	}
}

// The per-deck daily new-card limit (#101): editable from the deck edit page, persists, and an
// absent field on a later edit leaves the stored value untouched rather than resetting it.
func TestDeckEditRoute_NewPerDay(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	w := doRequest(handler, "POST", "/decks", "name=My Deck", cookie, "http://example.com")
	deckPath := w.Header().Get("Location")

	w = doRequest(handler, "GET", deckPath+"/edit", "", cookie, "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `value="20"`) {
		t.Fatalf("new deck should default to new_per_day=20, got status %d:\n%s", w.Code, w.Body.String())
	}

	w = doRequest(handler, "POST", deckPath+"/edit", "name=My Deck&description=&new_per_day=5", cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST edit status = %d, want 303: %s", w.Code, w.Body.String())
	}
	w = doRequest(handler, "GET", deckPath+"/edit", "", cookie, "")
	if !strings.Contains(w.Body.String(), `value="5"`) {
		t.Errorf("edit page should reflect new_per_day=5:\n%s", w.Body.String())
	}

	t.Run("absent field leaves value untouched", func(t *testing.T) {
		w := doRequest(handler, "POST", deckPath+"/edit", "name=My Deck&description=", cookie, "http://example.com")
		if w.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303: %s", w.Code, w.Body.String())
		}
		w = doRequest(handler, "GET", deckPath+"/edit", "", cookie, "")
		if !strings.Contains(w.Body.String(), `value="5"`) {
			t.Errorf("new_per_day should remain 5 when the field is absent:\n%s", w.Body.String())
		}
	})

	for _, v := range []string{"abc", "-1", "10000", "3000000000", "4294967301"} {
		t.Run("rejects new_per_day="+v, func(t *testing.T) {
			w := doRequest(handler, "POST", deckPath+"/edit", "name=My Deck&description=&new_per_day="+v, cookie, "http://example.com")
			if w.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", w.Code)
			}
			w = doRequest(handler, "GET", deckPath+"/edit", "", cookie, "")
			if !strings.Contains(w.Body.String(), `value="5"`) {
				t.Errorf("deck should be unchanged after a rejected new_per_day:\n%s", w.Body.String())
			}
		})
	}
}

func TestDeckEditRoute_RevPerDay(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	w := doRequest(handler, "POST", "/decks", "name=My Deck", cookie, "http://example.com")
	deckPath := w.Header().Get("Location")

	w = doRequest(handler, "GET", deckPath+"/edit", "", cookie, "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `value="200"`) {
		t.Fatalf("new deck should default to rev_per_day=200, got status %d:\n%s", w.Code, w.Body.String())
	}

	w = doRequest(handler, "POST", deckPath+"/edit", "name=My Deck&description=&rev_per_day=50", cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST edit status = %d, want 303: %s", w.Code, w.Body.String())
	}
	w = doRequest(handler, "GET", deckPath+"/edit", "", cookie, "")
	if !strings.Contains(w.Body.String(), `value="50"`) {
		t.Errorf("edit page should reflect rev_per_day=50:\n%s", w.Body.String())
	}

	t.Run("absent field leaves value untouched", func(t *testing.T) {
		w := doRequest(handler, "POST", deckPath+"/edit", "name=My Deck&description=", cookie, "http://example.com")
		if w.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303: %s", w.Code, w.Body.String())
		}
		w = doRequest(handler, "GET", deckPath+"/edit", "", cookie, "")
		if !strings.Contains(w.Body.String(), `value="50"`) {
			t.Errorf("rev_per_day should remain 50 when the field is absent:\n%s", w.Body.String())
		}
	})

	for _, v := range []string{"abc", "-1", "10000", "3000000000", "4294967301"} {
		t.Run("rejects rev_per_day="+v, func(t *testing.T) {
			w := doRequest(handler, "POST", deckPath+"/edit", "name=My Deck&description=&rev_per_day="+v, cookie, "http://example.com")
			if w.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", w.Code)
			}
			w = doRequest(handler, "GET", deckPath+"/edit", "", cookie, "")
			if !strings.Contains(w.Body.String(), `value="50"`) {
				t.Errorf("deck should be unchanged after a rejected rev_per_day:\n%s", w.Body.String())
			}
		})
	}

	t.Run("new_per_day and rev_per_day update independently", func(t *testing.T) {
		w := doRequest(handler, "POST", deckPath+"/edit", "name=My Deck&description=&new_per_day=7", cookie, "http://example.com")
		if w.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303: %s", w.Code, w.Body.String())
		}
		w = doRequest(handler, "GET", deckPath+"/edit", "", cookie, "")
		if !strings.Contains(w.Body.String(), `value="7"`) || !strings.Contains(w.Body.String(), `value="50"`) {
			t.Errorf("new_per_day should be 7 and rev_per_day should remain 50:\n%s", w.Body.String())
		}
	})
}

func TestDeckEditRoute_DueLookAheadMinutes(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	w := doRequest(handler, "POST", "/decks", "name=My Deck", cookie, "http://example.com")
	deckPath := w.Header().Get("Location")

	w = doRequest(handler, "GET", deckPath+"/edit", "", cookie, "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `value="0"`) {
		t.Fatalf("new deck should default to due_look_ahead_minutes=0, got status %d:\n%s", w.Code, w.Body.String())
	}

	w = doRequest(handler, "POST", deckPath+"/edit", "name=My Deck&description=&due_look_ahead_minutes=45", cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST edit status = %d, want 303: %s", w.Code, w.Body.String())
	}
	w = doRequest(handler, "GET", deckPath+"/edit", "", cookie, "")
	if !strings.Contains(w.Body.String(), `value="45"`) {
		t.Errorf("edit page should reflect due_look_ahead_minutes=45:\n%s", w.Body.String())
	}

	t.Run("absent field leaves value untouched", func(t *testing.T) {
		w := doRequest(handler, "POST", deckPath+"/edit", "name=My Deck&description=", cookie, "http://example.com")
		if w.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303: %s", w.Code, w.Body.String())
		}
		w = doRequest(handler, "GET", deckPath+"/edit", "", cookie, "")
		if !strings.Contains(w.Body.String(), `value="45"`) {
			t.Errorf("due_look_ahead_minutes should remain 45 when the field is absent:\n%s", w.Body.String())
		}
	})

	for _, v := range []string{"abc", "-1", "1441", "3000000000", "4294967301"} {
		t.Run("rejects due_look_ahead_minutes="+v, func(t *testing.T) {
			w := doRequest(handler, "POST", deckPath+"/edit", "name=My Deck&description=&due_look_ahead_minutes="+v, cookie, "http://example.com")
			if w.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", w.Code)
			}
			w = doRequest(handler, "GET", deckPath+"/edit", "", cookie, "")
			if !strings.Contains(w.Body.String(), `value="45"`) {
				t.Errorf("deck should be unchanged after a rejected due_look_ahead_minutes:\n%s", w.Body.String())
			}
		})
	}
}

func TestDeckEditRoute_RevOrder(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	w := doRequest(handler, "POST", "/decks", "name=My Deck", cookie, "http://example.com")
	deckPath := w.Header().Get("Location")

	w = doRequest(handler, "GET", deckPath+"/edit", "", cookie, "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `<option value="due" selected>`) {
		t.Fatalf("new deck should default to rev_order=due, got status %d:\n%s", w.Code, w.Body.String())
	}

	w = doRequest(handler, "POST", deckPath+"/edit", "name=My Deck&description=&rev_order=random", cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST edit status = %d, want 303: %s", w.Code, w.Body.String())
	}
	w = doRequest(handler, "GET", deckPath+"/edit", "", cookie, "")
	if !strings.Contains(w.Body.String(), `<option value="random" selected>`) {
		t.Errorf("edit page should reflect rev_order=random:\n%s", w.Body.String())
	}

	t.Run("absent field leaves value untouched", func(t *testing.T) {
		w := doRequest(handler, "POST", deckPath+"/edit", "name=My Deck&description=", cookie, "http://example.com")
		if w.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303: %s", w.Code, w.Body.String())
		}
		w = doRequest(handler, "GET", deckPath+"/edit", "", cookie, "")
		if !strings.Contains(w.Body.String(), `<option value="random" selected>`) {
			t.Errorf("rev_order should remain random when the field is absent:\n%s", w.Body.String())
		}
	})

	t.Run("rejects unrecognised rev_order", func(t *testing.T) {
		w := doRequest(handler, "POST", deckPath+"/edit", "name=My Deck&description=&rev_order=bogus", cookie, "http://example.com")
		if w.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", w.Code)
		}
		w = doRequest(handler, "GET", deckPath+"/edit", "", cookie, "")
		if !strings.Contains(w.Body.String(), `<option value="random" selected>`) {
			t.Errorf("deck should be unchanged after a rejected rev_order:\n%s", w.Body.String())
		}
	})
}

func TestDeckEditRoute_Priority(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	w := doRequest(handler, "POST", "/decks", "name=My Deck", cookie, "http://example.com")
	deckPath := w.Header().Get("Location")

	w = doRequest(handler, "GET", deckPath+"/edit", "", cookie, "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `<option value="due" selected>`) {
		t.Fatalf("new deck should default to priority=due, got status %d:\n%s", w.Code, w.Body.String())
	}

	w = doRequest(handler, "POST", deckPath+"/edit", "name=My Deck&description=&priority=mixed", cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST edit status = %d, want 303: %s", w.Code, w.Body.String())
	}
	w = doRequest(handler, "GET", deckPath+"/edit", "", cookie, "")
	if !strings.Contains(w.Body.String(), `<option value="mixed" selected>`) {
		t.Errorf("edit page should reflect priority=mixed:\n%s", w.Body.String())
	}

	t.Run("absent field leaves value untouched", func(t *testing.T) {
		w := doRequest(handler, "POST", deckPath+"/edit", "name=My Deck&description=", cookie, "http://example.com")
		if w.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303: %s", w.Code, w.Body.String())
		}
		w = doRequest(handler, "GET", deckPath+"/edit", "", cookie, "")
		if !strings.Contains(w.Body.String(), `<option value="mixed" selected>`) {
			t.Errorf("priority should remain mixed when the field is absent:\n%s", w.Body.String())
		}
	})

	t.Run("rejects unrecognised priority", func(t *testing.T) {
		w := doRequest(handler, "POST", deckPath+"/edit", "name=My Deck&description=&priority=bogus", cookie, "http://example.com")
		if w.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", w.Code)
		}
		w = doRequest(handler, "GET", deckPath+"/edit", "", cookie, "")
		if !strings.Contains(w.Body.String(), `<option value="mixed" selected>`) {
			t.Errorf("deck should be unchanged after a rejected priority:\n%s", w.Body.String())
		}
	})
}

// "Left today" (#137) reflects the daily new-card cap, not just the raw New queue count: a deck
// with more New cards than its new.perDay allowance shows a smaller Left figure than New on both
// the deck page and the /decks list.
func TestDeckQueueCounts_LeftRespectsNewPerDayCap(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	handler, a := newTestHandler(t, tx, auth.Config{})
	email := testEmail()
	cookie := loginCookie(t, tx, a, email, "correct-horse-battery")

	deckPath := setupDeckAndNoteType(t, handler, cookie)
	var noteTypeID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}
	addNotes(t, handler, cookie, deckPath, noteTypeID, 3) // 3 New cards, cap will be set to 1

	w := doRequest(handler, "POST", deckPath+"/edit", "name=D&description=&new_per_day=1", cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST edit status = %d, want 303: %s", w.Code, w.Body.String())
	}

	w = doRequest(handler, "GET", deckPath, "", cookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d", deckPath, w.Code)
	}
	if body := w.Body.String(); !strings.Contains(body, "New: 1") || !strings.Contains(body, "Left today: 1") {
		t.Errorf("deck page should show New: 1 (capped by new_per_day=1, #106) and Left today: 1:\n%s", body)
	}

	w = doRequest(handler, "GET", "/decks", "", cookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /decks status = %d", w.Code)
	}
	body := w.Body.String()
	rowRe := regexp.MustCompile(`<td>3</td>\s*<td>1</td>\s*<td>0</td>\s*<td>0</td>\s*<td>1</td>`)
	if !rowRe.MatchString(body) {
		t.Errorf("/decks body missing expected Cards/New/Learning/Due/Left row (New and Left both capped to 1, #106):\n%s", body)
	}
}

// #248: the /decks list reads rev.perDay and the due look-ahead from each deck's preset (it parses
// them separately from the study path), so pin both before the parse is consolidated.
func TestDeckQueueCounts_ListHonoursRevPerDayAndLookAhead(t *testing.T) {
	clock := time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC)

	listBody := func(t *testing.T, f deckFixture) string {
		t.Helper()
		w := doRequest(f.handler, "GET", "/decks", "", f.cookie, "")
		if w.Code != http.StatusOK {
			t.Fatalf("GET /decks status = %d", w.Code)
		}
		return w.Body.String()
	}

	t.Run("rev.perDay caps the Left figure", func(t *testing.T) {
		f := newDeckFixture(t, clock, 3)
		f.setPreset(t, `{"rev":{"perDay":2}}`)
		row := regexp.MustCompile(`<td>3</td>\s*<td>3</td>\s*<td>0</td>\s*<td>0</td>\s*<td>2</td>`)
		if body := listBody(t, f); !row.MatchString(body) {
			t.Errorf("/decks should list 3 cards, 3 New, Left capped to 2 by rev.perDay:\n%s", body)
		}
	})

	t.Run("lookAheadMinutes widens the Due count", func(t *testing.T) {
		f := newDeckFixture(t, clock, 1)
		f.seedReviewState(t, lookupCardIDs(t, context.Background(), f.tx, f.deckID)[0], clock.Add(20*time.Minute), clock.Add(-48*time.Hour))
		dueRow := regexp.MustCompile(`<td>1</td>\s*<td>0</td>\s*<td>0</td>\s*<td>1</td>\s*<td>1</td>`)
		notDueRow := regexp.MustCompile(`<td>1</td>\s*<td>0</td>\s*<td>0</td>\s*<td>0</td>\s*<td>0</td>`)

		f.setPreset(t, `{"due":{"lookAheadMinutes":30}}`)
		if body := listBody(t, f); !dueRow.MatchString(body) {
			t.Errorf("lookAheadMinutes=30 should count the card due in 20m as Due:\n%s", body)
		}
		f.setPreset(t, `{"due":{"lookAheadMinutes":0}}`)
		if body := listBody(t, f); !notDueRow.MatchString(body) {
			t.Errorf("lookAheadMinutes=0 should not count the card due in 20m:\n%s", body)
		}
	})
}

// #106: once the day's new-card allowance is fully used up, the displayed New count drops to 0
// -- it must not keep reporting the deck's total unseen-card count -- while Due, which the daily
// new-card limit never touches, is unaffected.
func TestDeckQueueCounts_NewCappedToZeroWhenAllowanceExhausted(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	clock := time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC) // study day: 03-02 04:00Z .. 03-03 04:00Z
	handler, a := newTestHandler(t, tx, auth.Config{}, func() time.Time { return clock })
	email := testEmail()
	cookie := loginCookie(t, tx, a, email, "correct-horse-battery")

	deckPath := setupDeckAndNoteType(t, handler, cookie)
	deckID := strings.TrimPrefix(deckPath, "/decks/")
	var noteTypeID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}
	addNotes(t, handler, cookie, deckPath, noteTypeID, 3)

	rows, err := tx.Query(ctx, `SELECT id FROM cards WHERE deck_id = $1 ORDER BY id`, deckID)
	if err != nil {
		t.Fatalf("list cards: %v", err)
	}
	var cardIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan card id: %v", err)
		}
		cardIDs = append(cardIDs, id)
	}
	rows.Close()
	if len(cardIDs) != 3 {
		t.Fatalf("got %d cards, want 3", len(cardIDs))
	}
	id := userID(t, ctx, tx, email)

	w := doRequest(handler, "POST", deckPath+"/edit", "name=D&description=&new_per_day=1", cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST edit status = %d, want 303: %s", w.Code, w.Body.String())
	}

	// cardIDs[0] was introduced and answered earlier today, consuming the day's one-card new
	// allowance -- already studied today, so it drops out of today's queue entirely (same rule
	// ListDueCardsForStudy applies). cardIDs[1] stays unseen (New, but the allowance is gone).
	// cardIDs[2] is a review card from yesterday, due now -- Due must be unaffected by the cap.
	if _, err := tx.Exec(ctx, `INSERT INTO review_log (user_id, card_id, rating, reviewed_at, state_before,
		learning_steps_before, elapsed_days_before, scheduled_days_after, review_kind)
		VALUES ($1, $2, 3, $3, 0, 0, 0, 0, 0)`, id, cardIDs[0], clock); err != nil {
		t.Fatalf("insert review_log row: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO user_card_state (user_id, card_id, due, state, last_review)
		VALUES ($1, $2, $3, 2, $4)`, id, cardIDs[0], clock, clock); err != nil {
		t.Fatalf("insert review state for introduced card: %v", err)
	}
	yesterday := clock.Add(-24 * time.Hour)
	if _, err := tx.Exec(ctx, `INSERT INTO user_card_state (user_id, card_id, due, state, last_review)
		VALUES ($1, $2, $3, 2, $4)`, id, cardIDs[2], clock, yesterday); err != nil {
		t.Fatalf("insert due review state: %v", err)
	}

	w = doRequest(handler, "GET", deckPath, "", cookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d", deckPath, w.Code)
	}
	if body := w.Body.String(); !strings.Contains(body, "New: 0") || !strings.Contains(body, "Due: 1") {
		t.Errorf("deck page should show New: 0 (allowance exhausted) and Due: 1 (unaffected):\n%s", body)
	}

	w = doRequest(handler, "GET", "/decks", "", cookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /decks status = %d", w.Code)
	}
	body := w.Body.String()
	rowRe := regexp.MustCompile(`<td>3</td>\s*<td>0</td>\s*<td>0</td>\s*<td>1</td>\s*<td>1</td>`)
	if !rowRe.MatchString(body) {
		t.Errorf("/decks body missing expected Cards/New/Learning/Due/Left row (New: 0, Due: 1):\n%s", body)
	}
}

// #182: a 404 from a deck route renders the styled not_found page (header/nav, vague copy) via
// notFoundPage/handleQueryErrPage, not the bare-text response the pre-#182 notFound wrote. One
// check is enough to cover the wiring; it does not need repeating per route (docs/plans/
// 182-deck-edit-permission-gating.md). httptest.ResponseRecorder does not reproduce the real
// server's Content-Type sniffing here (render calls WriteHeader before Write, so the recorder's
// own sniff-on-first-Write never fires) -- render body content is the reliable signal instead.
func TestDeckRoutes_NotFoundRendersStyledPage(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	w := doRequest(handler, "GET", "/decks/00000000-0000-0000-0000-000000000000", "", cookie, "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
	body := w.Body.String()
	if strings.TrimSpace(body) == "not found" {
		t.Errorf("body is the old bare-text 404, want the styled not_found page:\n%s", body)
	}
	if !strings.Contains(body, "don't have access") || !strings.Contains(body, "Back to decks") {
		t.Errorf("body should render the styled not_found page:\n%s", body)
	}
}

// #182: deck.html and decks.html hide the edit/manage-access/add-note/import-AI controls and the
// per-note edit/delete controls -- display only, the query-layer check is unchanged -- from a
// caller who lacks the corresponding deck_access flag.
func TestDeckRoutes_ControlsGatedByPermission(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	deckPath := setupDeckAndNoteType(t, handler, ownerCookie)
	deckID := strings.TrimPrefix(deckPath, "/decks/")
	var noteTypeID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}
	addNotes(t, handler, ownerCookie, deckPath, noteTypeID, 1)
	var noteID string
	if err := tx.QueryRow(ctx, `SELECT id FROM notes WHERE deck_id = $1`, deckID).Scan(&noteID); err != nil {
		t.Fatalf("lookup note: %v", err)
	}

	w := doRequest(handler, "GET", deckPath, "", ownerCookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("owner GET deck status = %d", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{"Edit deck", "Manage access", "Add note", "Import via AI", "/notes/" + noteID + "/edit"} {
		if !strings.Contains(body, want) {
			t.Errorf("owner (all flags) body missing %q:\n%s", want, body)
		}
	}

	w = doRequest(handler, "GET", "/decks", "", ownerCookie, "")
	if !strings.Contains(w.Body.String(), "/decks/"+deckID+"/edit") {
		t.Errorf("owner /decks body missing edit link for their own deck:\n%s", w.Body.String())
	}

	viewerEmail := testEmail()
	viewerCookie := loginCookie(t, tx, a, viewerEmail, "correct-horse-battery")
	viewerID := userID(t, ctx, tx, viewerEmail)
	grantViewer(t, tx, deckID, viewerID)

	w = doRequest(handler, "GET", deckPath, "", viewerCookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("viewer GET deck status = %d", w.Code)
	}
	body = w.Body.String()
	for _, unwanted := range []string{deckPath + "/edit", deckPath + "/access", deckPath + "/notes/new", "/notes/" + noteID + "/edit"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("view-only collaborator body should not contain %q:\n%s", unwanted, body)
		}
	}

	w = doRequest(handler, "GET", "/decks", "", viewerCookie, "")
	if strings.Contains(w.Body.String(), "/decks/"+deckID+"/edit") {
		t.Errorf("view-only collaborator /decks body should not contain edit link:\n%s", w.Body.String())
	}

	settingsEmail := testEmail()
	settingsCookie := loginCookie(t, tx, a, settingsEmail, "correct-horse-battery")
	settingsID := userID(t, ctx, tx, settingsEmail)
	if _, err := tx.Exec(ctx, `INSERT INTO deck_access (deck_id, user_id, can_view, can_edit_settings) VALUES ($1, $2, true, true)`, deckID, settingsID); err != nil {
		t.Fatalf("grant can_edit_settings access: %v", err)
	}
	w = doRequest(handler, "GET", deckPath, "", settingsCookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("can_edit_settings collaborator GET deck status = %d", w.Code)
	}
	body = w.Body.String()
	if !strings.Contains(body, deckPath+"/edit") {
		t.Errorf("can_edit_settings collaborator body should contain the edit link:\n%s", body)
	}
	for _, unwanted := range []string{deckPath + "/access", deckPath + "/notes/new"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("can_edit_settings-only collaborator body should not contain %q:\n%s", unwanted, body)
		}
	}
}

// #182: deck_edit.html's Delete button needs can_delete on top of the can_edit_settings that
// already gates reaching the page.
func TestDeckEditRoute_DeleteButtonGatedByCanDelete(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	w := doRequest(handler, "POST", "/decks", "name=Owner Deck", ownerCookie, "http://example.com")
	deckPath := w.Header().Get("Location")
	deckID := strings.TrimPrefix(deckPath, "/decks/")
	deleteAction := `action="` + deckPath + `/delete?u=`

	settingsOnlyEmail := testEmail()
	settingsOnlyCookie := loginCookie(t, tx, a, settingsOnlyEmail, "correct-horse-battery")
	settingsOnlyID := userID(t, ctx, tx, settingsOnlyEmail)
	if _, err := tx.Exec(ctx, `INSERT INTO deck_access (deck_id, user_id, can_view, can_edit_settings) VALUES ($1, $2, true, true)`, deckID, settingsOnlyID); err != nil {
		t.Fatalf("grant can_edit_settings access: %v", err)
	}
	w = doRequest(handler, "GET", deckPath+"/edit", "", settingsOnlyCookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("can_edit_settings collaborator GET edit status = %d", w.Code)
	}
	if strings.Contains(w.Body.String(), deleteAction) {
		t.Errorf("collaborator without can_delete should not see the delete button:\n%s", w.Body.String())
	}

	bothEmail := testEmail()
	bothCookie := loginCookie(t, tx, a, bothEmail, "correct-horse-battery")
	bothID := userID(t, ctx, tx, bothEmail)
	if _, err := tx.Exec(ctx, `INSERT INTO deck_access (deck_id, user_id, can_view, can_edit_settings, can_delete) VALUES ($1, $2, true, true, true)`, deckID, bothID); err != nil {
		t.Fatalf("grant can_edit_settings+can_delete access: %v", err)
	}
	w = doRequest(handler, "GET", deckPath+"/edit", "", bothCookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("both-flags collaborator GET edit status = %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), deleteAction) {
		t.Errorf("collaborator with can_delete should see the delete button:\n%s", w.Body.String())
	}
}

func TestDeckRoutes_DuplicateName_409(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	doRequest(handler, "POST", "/decks", "name=Dup", cookie, "http://example.com")
	w := doRequest(handler, "POST", "/decks", "name=Dup", cookie, "http://example.com")
	if w.Code != http.StatusConflict {
		t.Errorf("status = %d, want 409", w.Code)
	}
}

// #90: once a deck holds more than notesPageSize notes, the deck page's Next link carries a
// cursor to the remainder, and following it doesn't re-offer a further page.
func TestDeckRoute_NotesPagination(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	deckPath := setupDeckAndNoteType(t, handler, cookie)
	deckID := strings.TrimPrefix(deckPath, "/decks/")
	var noteTypeID, templateID string
	if err := tx.QueryRow(ctx, `SELECT id FROM note_types WHERE name = 'Basic2'`).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM templates WHERE note_type_id = $1`, noteTypeID).Scan(&templateID); err != nil {
		t.Fatalf("lookup template: %v", err)
	}

	// Seeded directly rather than through notesPageSize+1 HTTP round trips, with a distinct
	// import_due_position per note so teaching order (and thus the split across pages) is
	// unambiguous.
	const total = notesPageSize + 1
	for i := 0; i < total; i++ {
		var noteID string
		if err := tx.QueryRow(ctx,
			`INSERT INTO notes (guid, owner_id, note_type_id, deck_id, fields, checksum)
			 SELECT $1, owner_id, $2, id, '["Q","A"]'::jsonb, 0 FROM decks WHERE id = $3
			 RETURNING id`,
			fmt.Sprintf("notes-pagination-guid-%d", i), noteTypeID, deckID,
		).Scan(&noteID); err != nil {
			t.Fatalf("insert note %d: %v", i, err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO cards (note_id, template_id, ordinal, deck_id, import_due_position) VALUES ($1, $2, 0, $3, $4)`,
			noteID, templateID, deckID, i,
		); err != nil {
			t.Fatalf("insert card %d: %v", i, err)
		}
	}

	w := doRequest(handler, "GET", deckPath, "", cookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200", deckPath, w.Code)
	}
	body := w.Body.String()
	cursorMatch := regexp.MustCompile(`notesCursor=([^"&#]+)`).FindStringSubmatch(body)
	if cursorMatch == nil {
		t.Fatalf("page 1 body missing a Next link with notesCursor: %s", body)
	}

	w2 := doRequest(handler, "GET", deckPath+"?notesCursor="+cursorMatch[1], "", cookie, "")
	if w2.Code != http.StatusOK {
		t.Fatalf("GET page 2 status = %d, want 200", w2.Code)
	}
	if strings.Contains(w2.Body.String(), "notesCursor=") {
		t.Errorf("page 2 body has a further Next link, want none (only %d notes left)", total-notesPageSize)
	}
}

// A cursor this deck page never produced -- garbage, or one from a different session --
// answers 400 rather than being silently reinterpreted as some other position.
func TestDeckRoute_NotesCursor_MalformedReturns400(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	deckPath := setupDeckAndNoteType(t, handler, cookie)

	w := doRequest(handler, "GET", deckPath+"?notesCursor=not-valid-base64!!!", "", cookie, "")
	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", w.Code)
	}
}

// #242: the deck's class calendar round-trips through decks.preset.calendar, and clearing the
// start date removes it -- the calendar's presence is the release gate's only switch, so "clear"
// has to delete the key rather than write an empty one.
func TestDeckEditRoute_Calendar(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	w := doRequest(handler, "POST", "/decks", "name=My Deck", cookie, "http://example.com")
	deckPath := w.Header().Get("Location")
	deckID := strings.TrimPrefix(deckPath, "/decks/")

	presetCalendar := func(t *testing.T) string {
		t.Helper()
		var raw *string
		if err := tx.QueryRow(context.Background(),
			`SELECT (preset -> 'calendar')::text FROM decks WHERE id = $1`, deckID).Scan(&raw); err != nil {
			t.Fatalf("read preset: %v", err)
		}
		if raw == nil {
			return ""
		}
		return *raw
	}

	body := "name=My Deck&description=&calendar_start_date=2026-09-08" +
		"&calendar_weekday=2&calendar_weekday=4&calendar_skip=2026-11-26"
	w = doRequest(handler, "POST", deckPath+"/edit", body, cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST edit status = %d, want 303: %s", w.Code, w.Body.String())
	}
	stored := presetCalendar(t)
	for _, want := range []string{`"startDate": "2026-09-08"`, `[2, 4]`, `"2026-11-26"`} {
		if !strings.Contains(stored, want) {
			t.Errorf("stored calendar %s, want it to contain %s", stored, want)
		}
	}
	w = doRequest(handler, "GET", deckPath+"/edit", "", cookie, "")
	if !strings.Contains(w.Body.String(), `value="2026-09-08"`) {
		t.Errorf("edit form should show the stored start date:\n%s", w.Body.String())
	}

	t.Run("other settings survive a calendar-less edit", func(t *testing.T) {
		w := doRequest(handler, "POST", deckPath+"/edit", "name=My Deck&description=&new_per_day=7", cookie, "http://example.com")
		if w.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303: %s", w.Code, w.Body.String())
		}
		if presetCalendar(t) == "" {
			t.Error("a form that never carried calendar_start_date wiped the calendar")
		}
	})

	for _, tt := range []struct{ name, body string }{
		{"unparseable start date", "name=My Deck&description=&calendar_start_date=8+Sep+2026&calendar_weekday=2"},
		{"no meeting weekdays", "name=My Deck&description=&calendar_start_date=2026-09-08"},
		{"weekday out of range", "name=My Deck&description=&calendar_start_date=2026-09-08&calendar_weekday=9"},
		{"unparseable skip date", "name=My Deck&description=&calendar_start_date=2026-09-08&calendar_weekday=2&calendar_skip=Thanksgiving"},
		// Removal is its own checkbox: a blank start date with the rest of the calendar filled
		// in is an incomplete calendar, never a silent request to delete the term's pacing.
		{"blank start date with meeting weekdays", "name=My Deck&description=&calendar_start_date=&calendar_weekday=2"},
	} {
		t.Run("rejects "+tt.name, func(t *testing.T) {
			w := doRequest(handler, "POST", deckPath+"/edit", tt.body, cookie, "http://example.com")
			if w.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400: %s", w.Code, w.Body.String())
			}
			if presetCalendar(t) == "" {
				t.Error("a rejected calendar edit cleared the stored calendar")
			}
		})
	}

	t.Run("an empty calendar section leaves the calendar untouched", func(t *testing.T) {
		w := doRequest(handler, "POST", deckPath+"/edit", "name=My Deck&description=&calendar_start_date=&calendar_skip=", cookie, "http://example.com")
		if w.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303: %s", w.Code, w.Body.String())
		}
		if presetCalendar(t) == "" {
			t.Error("an empty calendar section removed the calendar, want the explicit checkbox to be the only way")
		}
	})

	t.Run("the remove checkbox removes the calendar", func(t *testing.T) {
		w := doRequest(handler, "POST", deckPath+"/edit", "name=My Deck&description=&calendar_clear=1", cookie, "http://example.com")
		if w.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303: %s", w.Code, w.Body.String())
		}
		if got := presetCalendar(t); got != "" {
			t.Errorf("calendar = %s after ticking the remove checkbox, want it removed", got)
		}
		var newPerDay int
		if err := tx.QueryRow(context.Background(),
			`SELECT (preset -> 'new' ->> 'perDay')::int FROM decks WHERE id = $1`, deckID).Scan(&newPerDay); err != nil {
			t.Fatalf("read preset: %v", err)
		}
		if newPerDay != 7 {
			t.Errorf("new.perDay = %d after clearing the calendar, want the other settings untouched (7)", newPerDay)
		}
	})
}

// #243: a student who has run out of unlocked material is told when the next lesson opens, on the
// deck page and in the reviewer's empty state alike. Without it the pacing is invisible to the only
// person it acts on: "nothing left" reads the same as a finished deck or a broken one.
func TestNextUnlockDate(t *testing.T) {
	tx := beginTx(t)
	// Pinned, and on a Monday: the class day resolves from GetStudyDayWindow's local date, which
	// runs from 04:00, so a wall clock would put a real 01:00 Monday run on Sunday's study day and
	// leave lesson 1 locked.
	clock := time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC) // Monday; study day 03-02 04:00Z .. 03-03 04:00Z
	handler, a := newTestHandler(t, tx, auth.Config{}, func() time.Time { return clock })
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	deckPath := setupDeckAndNoteType(t, handler, cookie)
	deckID := strings.TrimPrefix(deckPath, "/decks/")
	createTestNote(t, tx, handler, deckPath, cookie, "")

	// A Monday-only calendar starting today, so the deck sits at class day 1 and a note assigned to
	// lesson 2 is pending, opening on the following Monday.
	start := clock.Truncate(24 * time.Hour)
	setLesson := func(t *testing.T, day int32) {
		t.Helper()
		if _, err := tx.Exec(context.Background(),
			`UPDATE notes SET release_day = $2 WHERE deck_id = $1`, deckID, day); err != nil {
			t.Fatalf("assign release_day: %v", err)
		}
	}
	editDeck := func(t *testing.T, calendarFields string) {
		t.Helper()
		if w := doRequest(handler, "POST", deckPath+"/edit", "name=Test Deck&description="+calendarFields,
			cookie, "http://example.com"); w.Code != http.StatusSeeOther {
			t.Fatalf("POST edit status = %d, want 303: %s", w.Code, w.Body.String())
		}
	}
	editDeck(t, "&calendar_start_date="+start.Format(review.CalendarDateLayout)+"&calendar_weekday=1")

	tests := []struct {
		name   string
		lesson int32
		clear  bool
		want   string // "" = no unlock line at all
	}{
		{"material pending", 2, false, "Lesson 2 unlocks " + start.AddDate(0, 0, 7).Format(unlockDateLayout)},
		// Nothing pending: every note is unlocked, so the ordinary empty state is the honest one --
		// the difference between "more material later" and "nothing left at all".
		{"nothing pending", 1, false, ""},
		// An unpaced deck keeps today's empty state exactly: the calendar's presence is the switch.
		{"unpaced deck", 9, true, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setLesson(t, tt.lesson)
			if tt.clear {
				editDeck(t, "&calendar_clear=1")
			}
			for _, path := range []string{deckPath, deckPath + "/review"} {
				w := doRequest(handler, "GET", path, "", cookie, "")
				if w.Code != http.StatusOK {
					t.Fatalf("GET %s status = %d, want 200", path, w.Code)
				}
				if tt.want == "" {
					if strings.Contains(w.Body.String(), "unlocks") {
						t.Errorf("GET %s named an unlock date, want none:\n%s", path, w.Body.String())
					}
				} else if !strings.Contains(w.Body.String(), tt.want) {
					t.Errorf("GET %s should name the next unlock (%q):\n%s", path, tt.want, w.Body.String())
				}
			}
		})
	}
}

// #243: the unlock line sits beside the class-calendar table, which is a can_view section, so a
// view-only co-teacher must get both halves. NextLockedLesson requiring can_study left them
// reading "Locked" rows with nothing saying when those rows open.
func TestNextUnlockDate_VisibleToAViewOnlyCollaborator(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	clock := time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC) // Monday, as in TestNextUnlockDate
	handler, a := newTestHandler(t, tx, auth.Config{}, func() time.Time { return clock })
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	viewerEmail := testEmail()
	viewerCookie := loginCookie(t, tx, a, viewerEmail, "correct-horse-battery")
	viewerID := userID(t, ctx, tx, viewerEmail)

	deckPath := setupDeckAndNoteType(t, handler, ownerCookie)
	deckID := strings.TrimPrefix(deckPath, "/decks/")
	createTestNote(t, tx, handler, deckPath, ownerCookie, "")

	start := clock.Truncate(24 * time.Hour)
	if w := doRequest(handler, "POST", deckPath+"/edit",
		"name=Test Deck&description=&calendar_start_date="+start.Format(review.CalendarDateLayout)+"&calendar_weekday=1",
		ownerCookie, "http://example.com"); w.Code != http.StatusSeeOther {
		t.Fatalf("POST edit status = %d, want 303: %s", w.Code, w.Body.String())
	}
	if _, err := tx.Exec(ctx, `UPDATE notes SET release_day = 2 WHERE deck_id = $1`, deckID); err != nil {
		t.Fatalf("assign release_day: %v", err)
	}
	// can_view only -- no can_study, which is the flag CountQueueForDeck needs and this line does not.
	if _, err := tx.Exec(ctx, `INSERT INTO deck_access (deck_id, user_id, can_view) VALUES ($1, $2, true)`, deckID, viewerID); err != nil {
		t.Fatalf("grant viewer access: %v", err)
	}

	w := doRequest(handler, "GET", deckPath, "", viewerCookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	want := "Lesson 2 unlocks " + start.AddDate(0, 0, 7).Format(unlockDateLayout)
	if !strings.Contains(w.Body.String(), want) {
		t.Errorf("view-only collaborator should see %q:\n%s", want, w.Body.String())
	}
}

// #242: a paced deck's own page and the decks list both count only what they would actually
// serve -- gating the fetch without gating the counts is the #101/#106 divergence repeated.
func TestDeckQueueCounts_RespectTheReleaseGate(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	deckPath := setupDeckAndNoteType(t, handler, cookie)
	deckID := strings.TrimPrefix(deckPath, "/decks/")
	createTestNote(t, tx, handler, deckPath, cookie, "")
	createTestNote(t, tx, handler, deckPath, cookie, "")
	createTestNote(t, tx, handler, deckPath, cookie, "")

	// Every note is assigned to a lesson far past the calendar's first meeting, and the
	// calendar starts today -- so the deck is paced, at class day 1, with nothing unlocked.
	if _, err := tx.Exec(context.Background(),
		`UPDATE notes SET release_day = 9 WHERE deck_id = $1`, deckID); err != nil {
		t.Fatalf("assign release_day: %v", err)
	}
	body := "name=Test Deck&description=&calendar_start_date=" + time.Now().UTC().Format(review.CalendarDateLayout) +
		"&calendar_weekday=1&calendar_weekday=2&calendar_weekday=3&calendar_weekday=4&calendar_weekday=5&calendar_weekday=6&calendar_weekday=7"
	if w := doRequest(handler, "POST", deckPath+"/edit", body, cookie, "http://example.com"); w.Code != http.StatusSeeOther {
		t.Fatalf("POST edit status = %d, want 303: %s", w.Code, w.Body.String())
	}

	w := doRequest(handler, "GET", deckPath, "", cookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET deck status = %d, want 200", w.Code)
	}
	if !strings.Contains(w.Body.String(), "New: 0") {
		t.Errorf("deck page should report New: 0 for a fully locked deck:\n%s", w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "Class calendar") {
		t.Errorf("deck page should show the class calendar view:\n%s", w.Body.String())
	}

	// The decks list renders its counts as cells rather than the deck page's "New: n" line: three
	// cards, then New/Learning/Due/Left all zero.
	w = doRequest(handler, "GET", "/decks", "", cookie, "")
	lockedRow := regexp.MustCompile(`<td>3</td>\s*<td>0</td>\s*<td>0</td>\s*<td>0</td>\s*<td>0</td>`)
	if !lockedRow.MatchString(w.Body.String()) {
		t.Errorf("decks list should count 3 cards and 0 new for a fully locked deck:\n%s", w.Body.String())
	}
}

// The decks list, the deck page and the "Study All" button each total the same decks, so their
// "Left today" figures must agree (#336 folds the calculations into one).
func TestDeckQueueCounts_ListDeckPageAndTotalAgree(t *testing.T) {
	ctx := context.Background()
	clock := time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC)
	f := newDeckFixture(t, clock, 5)
	f.setPreset(t, `{"new":{"perDay":2},"rev":{"perDay":3},"priority":"mixed"}`)
	cards := lookupCardIDs(t, ctx, f.tx, f.deckID)
	for _, id := range cards[:3] {
		f.seedReviewState(t, id, clock.Add(-time.Hour), clock.Add(-48*time.Hour))
	}
	gradeCard(t, f.handler, f.cookie, cards[0], 3, clock)

	var noteTypeID string
	if err := f.tx.QueryRow(ctx, `SELECT id FROM note_types WHERE owner_id = $1 AND name = 'Basic2'`, f.userID).Scan(&noteTypeID); err != nil {
		t.Fatalf("lookup note type: %v", err)
	}
	secondPath := doRequest(f.handler, "POST", "/decks", "name=Second Deck", f.cookie, "http://example.com").Header().Get("Location")
	addNotes(t, f.handler, f.cookie, secondPath, noteTypeID, 4)

	get := func(path string) string {
		w := doRequest(f.handler, "GET", path, "", f.cookie, "")
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d", path, w.Code)
		}
		return w.Body.String()
	}
	list := get("/decks")
	for _, tt := range []struct{ path, left, row string }{
		{f.deckPath, "Left today: 2", `<td>5</td>\s*<td>2</td>\s*<td>0</td>\s*<td>2</td>\s*<td>2</td>`},
		{secondPath, "Left today: 4", `<td>4</td>\s*<td>4</td>\s*<td>0</td>\s*<td>0</td>\s*<td>4</td>`},
	} {
		if body := get(tt.path); !strings.Contains(body, tt.left) {
			t.Errorf("GET %s missing %q:\n%s", tt.path, tt.left, body)
		}
		if !regexp.MustCompile(tt.row).MatchString(list) {
			t.Errorf("/decks missing row %s:\n%s", tt.row, list)
		}
	}
	if !strings.Contains(list, "Study All (6)") {
		t.Errorf("/decks should total 6 left:\n%s", list)
	}
}

// A card buried, suspended or flagged before its first answer keeps a state-0 row. Once it is back
// it is an ordinary new card: counted in New and "Left today", inside the daily limits (#338).
func TestDeckQueueCounts_UnansweredCardWithStateRow(t *testing.T) {
	clock := time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC)
	for _, tt := range []struct{ name, preset, row string }{
		{"within the limits", `{}`, `<td>2</td>\s*<td>2</td>\s*<td>0</td>\s*<td>0</td>\s*<td>2</td>`},
		{"limits used up", `{"new":{"perDay":0},"rev":{"perDay":0}}`, `<td>2</td>\s*<td>0</td>\s*<td>0</td>\s*<td>0</td>\s*<td>0</td>`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newDeckFixture(t, clock, 2)
			f.setPreset(t, tt.preset)
			cards := lookupCardIDs(t, context.Background(), f.tx, f.deckID)
			if _, err := f.tx.Exec(context.Background(), `INSERT INTO user_card_state (user_id, card_id, due, buried_until)
				VALUES ($1, $2, $3, '2026-03-02')`, f.userID, cards[0], clock.Add(-24*time.Hour)); err != nil {
				t.Fatalf("seed expired bury: %v", err)
			}
			list := doRequest(f.handler, "GET", "/decks", "", f.cookie, "").Body.String()
			if !regexp.MustCompile(tt.row).MatchString(list) {
				t.Errorf("/decks missing row %s:\n%s", tt.row, list)
			}
			left := len(extractCardIDs(doRequest(f.handler, "GET", f.deckPath+"/review", "", f.cookie, "").Body.String()))
			if want := fmt.Sprintf("Left today: %d", left); !strings.Contains(doRequest(f.handler, "GET", f.deckPath, "", f.cookie, "").Body.String(), want) {
				t.Errorf("deck page should read %q, the number of cards the reviewer serves", want)
			}
		})
	}
}

// The deck page's note/card line, "Progress visible to" disclosure (#87) and Flags badge.
func TestDeckPage_HeaderCounts(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerEmail, instructorEmail, studentEmail := testEmail(), testEmail(), testEmail()
	owner := loginCookie(t, tx, a, ownerEmail, "correct-horse-battery")
	instructor := loginCookie(t, tx, a, instructorEmail, "correct-horse-battery")
	student := loginCookie(t, tx, a, studentEmail, "correct-horse-battery")
	studentID := userID(t, ctx, tx, studentEmail)

	deckID, cardID := setupOneCard(t, tx, handler, owner)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec(`INSERT INTO deck_access (deck_id, user_id, can_view, can_view_progress, can_view_flags) VALUES ($1, $2, true, true, true)`,
		deckID, userID(t, ctx, tx, instructorEmail))
	grantStudier(t, tx, deckID, studentID)
	exec(`UPDATE deck_access SET can_view_progress = true, can_view_flags = true WHERE deck_id = $1 AND user_id = $2`,
		deckID, userID(t, ctx, tx, ownerEmail))
	// A second card on the one note, so the two counts differ.
	exec(`INSERT INTO cards (note_id, template_id, ordinal, deck_id) SELECT note_id, template_id, 1, deck_id FROM cards WHERE id = $1`, cardID)
	exec(`INSERT INTO card_flags (deck_id, card_id, flagged_by_user_id, comment, status) VALUES ($1, $2, $3, 'open one', 'open')`,
		deckID, cardID, studentID)
	exec(`INSERT INTO card_flags (deck_id, card_id, flagged_by_user_id, comment, status) VALUES ($1, $2, $3, 'old one', 'resolved')`,
		deckID, cardID, studentID)

	for _, tc := range []struct {
		name       string
		cookie     *http.Cookie
		disclosure string
		flags      bool
	}{
		{"owner", owner, "Progress visible to 1 instructor.", true},
		{"instructor", instructor, "Progress visible to 1 instructor.", true},
		{"student", student, "Progress visible to 2 instructors.", false},
	} {
		w := doRequest(handler, "GET", "/decks/"+deckID, "", tc.cookie, "")
		if w.Code != http.StatusOK {
			t.Fatalf("%s: GET deck status = %d", tc.name, w.Code)
		}
		body := w.Body.String()
		for _, want := range []string{"1 notes, 2 cards", tc.disclosure} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: deck page missing %q", tc.name, want)
			}
		}
		if got := strings.Contains(body, "Flags (1)"); got != tc.flags {
			t.Errorf("%s: Flags badge shown = %v, want %v", tc.name, got, tc.flags)
		}
	}
}

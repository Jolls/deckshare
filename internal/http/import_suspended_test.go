package http

import (
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/Jolls/deckshare/internal/auth"
	"github.com/Jolls/deckshare/internal/db"
)

// getWith is a GET that sends the session cookie and any others, as a browser does after a redirect.
func getWith(handler http.Handler, path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	r.Host = "example.com"
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

// TestImport_SuspendedCardsAreActive (#223): DeckShare has no suspending, so the two cards suspended in
// this real Anki export come up in study, and the deck page says so once.
func TestImport_SuspendedCardsAreActive(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie, email := signUpAs(t, a, "Importer")
	data, err := os.ReadFile("../../tests/fixtures/apkg/fixture-schema18.apkg")
	if err != nil {
		t.Fatal(err)
	}
	const message = "2 cards were suspended in Anki. They are active here and will come up in study."

	if w := getWith(handler, "/import", cookie); !strings.Contains(w.Body.String(), "Cards you suspended in Anki become active here.") {
		t.Error("the import page doesn't say what happens to suspended cards")
	}
	upload := func() (string, []*http.Cookie) {
		t.Helper()
		w := doUploadRequest(t, handler, "/import", "file", "a.apkg", data, cookie, "http://example.com")
		if w.Code != http.StatusSeeOther {
			t.Fatalf("import status = %d: %s", w.Code, w.Body.String())
		}
		return w.Header().Get("Location"), w.Result().Cookies()
	}

	loc, set := upload()
	first := getWith(handler, loc, append(set, cookie)...)
	if !strings.Contains(first.Body.String(), message) {
		t.Errorf("the deck page after the import doesn't say %q", message)
	}
	// The browser applies what that page set before the next visit.
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	deckURL := &url.URL{Scheme: "https", Host: "example.com", Path: loc}
	jar.SetCookies(deckURL, set)
	jar.SetCookies(deckURL, first.Result().Cookies())
	if w := getWith(handler, loc, append(jar.Cookies(deckURL), cookie)...); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "suspended in Anki") {
		t.Errorf("second visit: status = %d, want 200 without the message", w.Code)
	}

	// Of Fixture::Cloze's four cards, two are new: one suspended in Anki, one buried there.
	cloze, err := db.New(tx).GetDeckByOwnerAndName(t.Context(), db.GetDeckByOwnerAndNameParams{
		OwnerID: pgUUID(t, userID(t, t.Context(), tx, email)), Name: "Fixture::Cloze"})
	if err != nil {
		t.Fatal(err)
	}
	if w := getWith(handler, "/decks/"+cloze.ID.String(), cookie); !strings.Contains(w.Body.String(), "New: 2 ") {
		t.Error("a new card suspended in Anki isn't in the study queue")
	}

	// They aren't new to this user any more, so importing the file again says nothing.
	loc, set = upload()
	if w := getWith(handler, loc, append(set, cookie)...); strings.Contains(w.Body.String(), "suspended in Anki") {
		t.Error("re-import repeats the message")
	}
}

// TestNoWayToSetACardAside (#223): a card in a deck was assigned, so nothing hides it from study.
func TestNoWayToSetACardAside(t *testing.T) {
	tx := beginTx(t)
	sc := newSharedCard(t, tx)
	var noteID string
	if err := tx.QueryRow(t.Context(), `SELECT note_id FROM cards WHERE id = $1`, sc.cardID).Scan(&noteID); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{
		"/decks/" + sc.deckID + "/cards/state?u=" + sc.studentID:                        "suspend=1&cardId=" + sc.cardID,
		"/decks/" + sc.deckID + "/notes/" + noteID + "/suspend-cards?u=" + sc.studentID: "x=1",
	} {
		if w := doRequest(sc.handler, "POST", path, body, sc.student, "http://example.com"); w.Code != http.StatusNotFound {
			t.Errorf("POST %s = %d, want 404", path, w.Code)
		}
	}
	for _, path := range []string{"/decks/" + sc.deckID, "/decks/" + sc.deckID + "/review", "/study", "/stats"} {
		w := getWith(sc.handler, path, sc.student)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", path, w.Code)
		}
		if body := strings.ToLower(w.Body.String()); strings.Contains(body, "suspend") || strings.Contains(body, "data-bury") || strings.Contains(body, "data-flag-cycle") {
			t.Errorf("%s still offers to suspend, bury or mark", path)
		}
	}
}

// Anki stores a deck's description as HTML. The deck page shows its text, and editing keeps the HTML.
func TestDeckPage_DescriptionFromAnki(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	w := doRequest(handler, "POST", "/decks", url.Values{
		"name": {"Described"}, "description": {`Line one<br>two & <b>bold</b>, x &lt; y <a href="https://example.com">site</a>`},
	}.Encode(), cookie, "http://example.com")
	path := w.Header().Get("Location")
	if body := getWith(handler, path, cookie).Body.String(); !strings.Contains(body, "<p>Line one two &amp; bold, x &lt; y site</p>") {
		t.Errorf("the deck page doesn't show the description as text:\n%.600s", body[strings.Index(body, "<h1>"):])
	}
	if body := getWith(handler, path+"/edit", cookie).Body.String(); !strings.Contains(body, "&lt;b&gt;bold&lt;/b&gt;") {
		t.Error("the edit page lost the description's HTML")
	}
}

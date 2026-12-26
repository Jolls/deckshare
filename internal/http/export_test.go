package http

import (
	"bytes"
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/Jolls/deckshare/internal/apkg"
	"github.com/Jolls/deckshare/internal/auth"
)

// TestExportRoute_GoldenPath imports the real schema-18 fixture through /import, then exports the
// resulting deck back out through /decks/{id}/export and re-reads the response with apkg.Read --
// the HTTP half of CLAUDE.md §10.3's round-trip target (#140).
// TestExportRoute_GoldenPath also covers docs/plans/213-timeouts.md Decision 4's regression test:
// a normal-sized fixture still exports successfully now that the transaction runs under
// context.WithTimeout(r.Context(), exportTimeout) rather than r.Context() unwrapped -- a
// too-short constant or a context wired to the wrong scope would fail this test.
func TestExportRoute_GoldenPath(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	data, err := os.ReadFile(mathFixture)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	w := doUploadRequest(t, handler, "/import", "file", "mathematics-schema18.apkg", data, cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST /import status = %d, want 303, body=%s", w.Code, w.Body.String())
	}
	loc := w.Header().Get("Location")
	if loc == "" || loc == "/decks" {
		t.Fatalf("Location = %q, want /decks/{id}", loc)
	}
	deckID := strings.TrimPrefix(loc, "/decks/")

	w = doRequest(handler, "GET", loc+"/export", "", cookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s/export status = %d, want 200, body=%s", loc, w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/octet-stream" {
		t.Errorf("Content-Type = %q, want application/octet-stream", ct)
	}
	cd := w.Header().Get("Content-Disposition")
	if !strings.HasPrefix(cd, `attachment; filename="`) || !strings.HasSuffix(cd, `.apkg"`) {
		t.Errorf("Content-Disposition = %q, want an attachment .apkg filename", cd)
	}

	body := w.Body.Bytes()
	col, err := apkg.Read(bytes.NewReader(body), int64(len(body)), apkg.DefaultArchiveLimits())
	if err != nil {
		t.Fatalf("re-reading the exported package: %v", err)
	}
	if len(col.Decks) != 1 {
		t.Errorf("exported package has %d decks, want 1", len(col.Decks))
	}
	// Derived from what the import actually produced rather than hardcoded: the export set is
	// exactly the cards whose own deck_id is this deck.
	wantCards := countRows(t, tx, `SELECT count(*) FROM cards WHERE deck_id = $1`, deckID)
	if wantCards == 0 {
		t.Fatal("the imported deck has no cards; the fixture assertion below would be vacuous")
	}
	if int64(len(col.Cards)) != wantCards {
		t.Errorf("exported package has %d cards, want %d", len(col.Cards), wantCards)
	}
}

// TestExportRoute_NoAccessIs404 is the authorisation half: a signed-in user with no deck_access
// row on someone else's deck gets the 404 page, not the package (CLAUDE.md §9).
func TestExportRoute_NoAccessIs404(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	strangerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	w := doRequest(handler, "POST", "/decks", "name=Owner Deck", ownerCookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST /decks status = %d, want 303", w.Code)
	}
	deckPath := w.Header().Get("Location")

	w = doRequest(handler, "GET", deckPath+"/export", "", strangerCookie, "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("stranger export status = %d, want 404", w.Code)
	}
	if bytes.HasPrefix(w.Body.Bytes(), []byte("PK\x03\x04")) {
		t.Error("stranger received a package body")
	}

	w = doRequest(handler, "GET", "/decks/not-a-uuid/export", "", ownerCookie, "")
	if w.Code != http.StatusNotFound {
		t.Errorf("malformed id status = %d, want 404", w.Code)
	}
}

// TestExportFilename is a pure unit test of the Content-Disposition sanitiser -- no DB, so it runs
// with DATABASE_URL unset.
func TestExportFilename(t *testing.T) {
	tests := []struct{ in, want string }{
		{"Japanese Core", "Japanese_Core.apkg"},
		{"Default::Sub", "Default_Sub.apkg"},
		{`a"b\c`, "a_b_c.apkg"},
		{"日本語", "deck.apkg"},
		{"", "deck.apkg"},
		{"...", "deck.apkg"},
	}
	for _, tt := range tests {
		if got := exportFilename(tt.in); got != tt.want {
			t.Errorf("exportFilename(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}

	if got := exportFilename(strings.Repeat("x", 200)); len(got) > 85 {
		t.Errorf("exportFilename(200 chars) = %q (len %d), want <= 85", got, len(got))
	}
}

// The fixture's 14 images go in through /import and must come back out of the deck that uses them.
func TestExportRoute_IncludesMedia(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	fixture, err := apkg.ReadFile(mathFixture, apkg.DefaultArchiveLimits())
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	shas := map[string]string{}
	for _, m := range fixture.Media {
		shas[m.Filename] = m.SHA256
	}

	w := doUploadRequest(t, handler, "/import", "file", "m.apkg", readMathFixture(t), cookie, "http://example.com")
	w = doRequest(handler, "GET", w.Header().Get("Location")+"/export", "", cookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("export status = %d, body=%s", w.Code, w.Body.String())
	}
	if got, want := w.Header().Get("Content-Length"), strconv.Itoa(w.Body.Len()); got != want {
		t.Errorf("Content-Length = %q, want %q", got, want)
	}
	col, err := apkg.Read(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()), apkg.DefaultArchiveLimits())
	if err != nil {
		t.Fatalf("re-reading the exported package: %v", err)
	}
	if len(col.Media) != len(fixture.Media) {
		t.Errorf("exported %d media files, want %d", len(col.Media), len(fixture.Media))
	}
	for _, m := range col.Media {
		if m.SHA256 != shas[m.Filename] {
			t.Errorf("%s: sha256 = %s, want %s", m.Filename, m.SHA256, shas[m.Filename])
		}
	}
}

func TestBuildPackage_TooLarge(t *testing.T) {
	col, err := apkg.ReadFile(mathFixture, apkg.DefaultArchiveLimits())
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	w := httptest.NewRecorder()
	if pkg := buildPackage(w, httptest.NewRequest("GET", "/decks/x/export", nil), col, "x.apkg", 1024, ""); pkg != nil {
		pkg.remove()
		t.Error("an oversize package was built")
	}
	if w.Code != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want 422", w.Code)
	}
	if !strings.Contains(w.Body.String(), "Too big to export") {
		t.Errorf("body = %q", w.Body.String())
	}
	if w.Header().Get("Content-Disposition") != "" {
		t.Error("an oversize export was offered as a download")
	}
}

func TestExportAllRoute(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	otherCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	const button = `href="/decks/export"`

	// Nothing to export: no button, and the URL goes back to the decks page.
	if w := doRequest(handler, "GET", "/decks", "", cookie, ""); strings.Contains(w.Body.String(), button) {
		t.Error("Export all decks shown to a user with no decks")
	}
	w := doRequest(handler, "GET", "/decks/export", "", cookie, "")
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/decks" {
		t.Errorf("no decks: status = %d, Location = %q, want 303 to /decks", w.Code, w.Header().Get("Location"))
	}

	for _, name := range []string{"One", "Two"} {
		doRequest(handler, "POST", "/decks", "name="+name, cookie, "http://example.com")
	}
	doRequest(handler, "POST", "/decks", "name=Other", otherCookie, "http://example.com")
	if w := doRequest(handler, "GET", "/decks", "", cookie, ""); !strings.Contains(w.Body.String(), button) {
		t.Error("no Export all decks button")
	}
	w = doRequest(handler, "GET", "/decks/export", "", cookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Content-Disposition"); got != `attachment; filename="all-decks.apkg"` {
		t.Errorf("Content-Disposition = %q", got)
	}
	col, err := apkg.Read(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()), apkg.DefaultArchiveLimits())
	if err != nil {
		t.Fatalf("re-reading the exported package: %v", err)
	}
	names := map[string]bool{}
	for _, d := range col.Decks {
		names[d.Name] = true
	}
	if !maps.Equal(names, map[string]bool{"One": true, "Two": true}) {
		t.Errorf("decks = %v, want One and Two", names)
	}
}

func TestExportSharedRoute(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	email := testEmail()
	cookie := loginCookie(t, tx, a, email, "correct-horse-battery")
	otherCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	const button = `href="/decks/export?shared=1"`

	w := doRequest(handler, "GET", "/decks/export?shared=1", "", cookie, "")
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/decks" {
		t.Errorf("no decks: status = %d, Location = %q, want 303 to /decks", w.Code, w.Header().Get("Location"))
	}

	doRequest(handler, "POST", "/decks", "name=Mine", cookie, "http://example.com")
	w = doRequest(handler, "POST", "/decks", "name=Theirs", otherCookie, "http://example.com")
	theirs := strings.TrimPrefix(w.Header().Get("Location"), "/decks/")
	if w := doRequest(handler, "GET", "/decks", "", cookie, ""); strings.Contains(w.Body.String(), button) {
		t.Error("Export with shared decks shown to a user with none")
	}
	grantViewer(t, tx, theirs, userID(t, context.Background(), tx, email))
	if w := doRequest(handler, "GET", "/decks", "", cookie, ""); !strings.Contains(w.Body.String(), button) {
		t.Error("no Export with shared decks button")
	}

	for _, tt := range []struct {
		path, file string
		decks      map[string]bool
	}{
		{"/decks/export?shared=1", "all-decks-with-shared.apkg", map[string]bool{"Mine": true, "Theirs": true}},
		{"/decks/export", "all-decks.apkg", map[string]bool{"Mine": true}},
		{"/decks/export?shared=0", "all-decks.apkg", map[string]bool{"Mine": true}},
	} {
		w := doRequest(handler, "GET", tt.path, "", cookie, "")
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, body = %s", tt.path, w.Code, w.Body.String())
		}
		if got := w.Header().Get("Content-Disposition"); got != `attachment; filename="`+tt.file+`"` {
			t.Errorf("%s: Content-Disposition = %q, want %s", tt.path, got, tt.file)
		}
		col, err := apkg.Read(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()), apkg.DefaultArchiveLimits())
		if err != nil {
			t.Fatalf("%s: re-reading the exported package: %v", tt.path, err)
		}
		names := map[string]bool{}
		for _, d := range col.Decks {
			names[d.Name] = true
		}
		if !maps.Equal(names, tt.decks) {
			t.Errorf("%s: decks = %v, want %v", tt.path, names, tt.decks)
		}
	}
}

// Nobody is waiting for a cancelled export, and it would hold one of the few slots.
func TestBuildPackage_Cancelled(t *testing.T) {
	col, err := apkg.ReadFile(mathFixture, apkg.DefaultArchiveLimits())
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := httptest.NewRequest("GET", "/decks/x/export", nil).WithContext(ctx)
	if pkg := buildPackage(httptest.NewRecorder(), r, col, "x.apkg", maxExportBytes, ""); pkg != nil {
		pkg.remove()
		t.Error("a package was built for a cancelled request")
	}
}

package http

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Jolls/deckshare/internal/apkg"
	"github.com/Jolls/deckshare/internal/auth"
)

func serveLimited(slots chan struct{}, next http.HandlerFunc) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	withSlot(w, slots, func() { next(w, httptest.NewRequest("GET", "/", nil)) })
	return w
}

func TestWithSlot_FullReturns503WithRetryAfter(t *testing.T) {
	slots := make(chan struct{}, 1)
	slots <- struct{}{}
	called := false
	w := serveLimited(slots, func(http.ResponseWriter, *http.Request) { called = true })

	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", w.Code)
	}
	if got := w.Header().Get("Retry-After"); got != "30" {
		t.Errorf("Retry-After = %q, want 30", got)
	}
	if called {
		t.Error("next ran with every slot taken")
	}
	if len(slots) != 1 {
		t.Errorf("len(slots) = %d, want 1 (a rejected request must not touch the slot it never held)", len(slots))
	}
}

func TestWithSlot_ReleasesOnCompletion(t *testing.T) {
	slots := make(chan struct{}, 1)
	heldWhileRunning := -1
	w := serveLimited(slots, func(w http.ResponseWriter, _ *http.Request) {
		heldWhileRunning = len(slots)
		w.WriteHeader(http.StatusOK)
	})
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if heldWhileRunning != 1 {
		t.Errorf("slots held while next ran = %d, want 1", heldWhileRunning)
	}
	if len(slots) != 0 {
		t.Errorf("len(slots) = %d after completion, want 0", len(slots))
	}
	if w := serveLimited(slots, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }); w.Code != http.StatusOK {
		t.Errorf("second request status = %d, want 200", w.Code)
	}
}

func TestWithSlot_ReleasesOnPanic(t *testing.T) {
	slots := make(chan struct{}, 1)
	panicked := false
	func() {
		defer func() { panicked = recover() != nil }()
		serveLimited(slots, func(http.ResponseWriter, *http.Request) { panic("boom") })
	}()
	if !panicked {
		t.Fatal("the handler's panic did not propagate")
	}
	if len(slots) != 0 {
		t.Errorf("len(slots) = %d after a panic, want 0", len(slots))
	}
}

func TestCappedWriter_RefusesPastMax(t *testing.T) {
	var buf bytes.Buffer
	c := cappedWriter{ctx: context.Background(), w: &buf, max: 4}
	if n, err := c.Write([]byte("abc")); err != nil || n != 3 {
		t.Fatalf("first Write = (%d, %v), want (3, nil)", n, err)
	}
	n, err := c.Write([]byte("de"))
	if !errors.Is(err, errExportTooLarge) || n != 0 {
		t.Errorf("second Write = (%d, %v), want (0, errExportTooLarge)", n, err)
	}
	if buf.Len() != 3 || c.n != 3 {
		t.Errorf("Len = %d, n = %d, want 3 (the refused write must not land)", buf.Len(), c.n)
	}
}

// The sentinel has to survive apkg.Write's error wrapping, or the export route cannot tell an
// oversize package from any other failure.
func TestExportWrite_CappedWriterSurfacesSentinel(t *testing.T) {
	col, err := apkg.ReadFile(mathFixture, apkg.DefaultArchiveLimits())
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	out := cappedWriter{ctx: context.Background(), w: io.Discard, max: 1024}
	if err := apkg.Write(col, &out); !errors.Is(err, errExportTooLarge) {
		t.Errorf("apkg.Write into a 1 KiB cap = %v, want errExportTooLarge", err)
	}
}

func fullSlots() chan struct{} {
	slots := make(chan struct{}, 1)
	slots <- struct{}{}
	return slots
}

func readMathFixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(mathFixture)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return data
}

// assertBusy checks the response a request gets when every slot is taken, and that no package
// went out with it.
func assertBusy(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", w.Code)
	}
	if got := w.Header().Get("Retry-After"); got != "30" {
		t.Errorf("Retry-After = %q, want 30", got)
	}
	if !strings.Contains(w.Body.String(), "busy") {
		t.Errorf("response body (%d bytes) does not contain a 'busy' message", w.Body.Len())
	}
	if loc := w.Header().Get("Location"); loc != "" {
		t.Errorf("Location = %q, want none -- nothing should have run", loc)
	}
}

func TestImportRoute_SlotsFull_503(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandlerWithSlots(t, tx, auth.Config{}, fullSlots())
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	assertBusy(t, doUploadRequest(t, handler, "/import", "file", "m.apkg", readMathFixture(t), cookie, "http://example.com"))
}

func TestImportRoute_ReleasesSlotOnEarlyReturn(t *testing.T) {
	tx := beginTx(t)
	slots := make(chan struct{}, 1)
	handler, a := newTestHandlerWithSlots(t, tx, auth.Config{}, slots)
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	w := doUploadRequest(t, handler, "/import", "file", "x.apkg", []byte("not a zip file"), cookie, "http://example.com")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
	if len(slots) != 0 {
		t.Fatalf("len(slots) = %d after a 400, want 0", len(slots))
	}
	if w := doUploadRequest(t, handler, "/import", "file", "m.apkg", readMathFixture(t), cookie, "http://example.com"); w.Code != http.StatusSeeOther {
		t.Errorf("import after the 400 = %d, want 303", w.Code)
	}
}

func TestExportRoute_ReleasesSlotOnNotFound(t *testing.T) {
	tx := beginTx(t)
	slots := make(chan struct{}, 1)
	handler, a := newTestHandlerWithSlots(t, tx, auth.Config{}, slots)
	ownerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	strangerCookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	w := doRequest(handler, "POST", "/decks", "name=Owner Deck", ownerCookie, "http://example.com")
	deckPath := w.Header().Get("Location")

	for name, tc := range map[string]struct {
		path   string
		cookie *http.Cookie
	}{
		"malformed id":        {"/decks/not-a-uuid/export", ownerCookie},
		"deck without access": {deckPath + "/export", strangerCookie},
	} {
		w := doRequest(handler, "GET", tc.path, "", tc.cookie, "")
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", name, w.Code)
		}
		if len(slots) != 0 {
			t.Errorf("%s: len(slots) = %d after a 404, want 0", name, len(slots))
		}
	}
}

func TestSlotsFull_UnrelatedRouteUnaffected(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandlerWithSlots(t, tx, auth.Config{}, fullSlots())
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	for _, path := range []string{"/decks", "/import"} {
		if w := doRequest(handler, "GET", path, "", cookie, ""); w.Code != http.StatusOK {
			t.Errorf("GET %s with every slot taken = %d, want 200", path, w.Code)
		}
	}
}

// Import and export draw on one pool of slots: memory is the resource being bounded, so the total
// number of whole packages in flight is what matters, not how many of each.
func TestImportExport_ShareSlots(t *testing.T) {
	tx := beginTx(t)
	slots := make(chan struct{}, 1)
	handler, a := newTestHandlerWithSlots(t, tx, auth.Config{}, slots)
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	w := doUploadRequest(t, handler, "/import", "file", "m.apkg", readMathFixture(t), cookie, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("setup import status = %d, want 303", w.Code)
	}
	deckPath := w.Header().Get("Location")

	slots <- struct{}{} // an import in flight
	w = doRequest(handler, "GET", deckPath+"/export", "", cookie, "")
	assertBusy(t, w)
	if bytes.HasPrefix(w.Body.Bytes(), []byte("PK\x03\x04")) {
		t.Error("a package body was sent with every slot taken")
	}
	assertBusy(t, doRequest(handler, "GET", "/decks/export", "", cookie, ""))
}

// The slot is taken only once the upload has been read: a client trickling its body (the server
// deliberately sets no ReadTimeout, so large uploads can finish) must not hold one of the few
// slots while it does. A body that is not multipart fails at the parse, before any slot is needed,
// so it answers 400 even with every slot taken.
func TestImportRoute_SlotNotTakenBeforeBodyRead(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandlerWithSlots(t, tx, auth.Config{}, fullSlots())
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	w := doRequest(handler, "POST", "/import", "not multipart", cookie, "http://example.com")
	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 (the parse fails before a slot is needed)", w.Code)
	}
}

// downloadWriter records what is going on when the body starts: whether a slot is still held, and
// whether the client has been given a deadline.
type downloadWriter struct {
	*httptest.ResponseRecorder
	slots    chan struct{}
	deadline time.Time
	held     int
}

func (d *downloadWriter) SetWriteDeadline(t time.Time) error {
	d.deadline = t
	return nil
}

func (d *downloadWriter) Write(p []byte) (int, error) {
	if d.Body.Len() == 0 {
		d.held = len(d.slots)
	}
	return d.ResponseRecorder.Write(p)
}

// A client that reads its download slowly, or not at all, must not hold one of the few slots.
func TestExportRoute_SlotNotHeldWhileSending(t *testing.T) {
	tx := beginTx(t)
	slots := make(chan struct{}, 1)
	handler, a := newTestHandlerWithSlots(t, tx, auth.Config{}, slots)
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	up := doUploadRequest(t, handler, "/import", "file", "m.apkg", readMathFixture(t), cookie, "http://example.com")
	if up.Code != http.StatusSeeOther {
		t.Fatalf("setup import status = %d, want 303", up.Code)
	}
	for _, path := range []string{up.Header().Get("Location") + "/export", "/decks/export"} {
		w := &downloadWriter{ResponseRecorder: httptest.NewRecorder(), slots: slots, held: -1}
		req := httptest.NewRequest("GET", path, nil)
		req.AddCookie(cookie)
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusOK || !bytes.HasPrefix(w.Body.Bytes(), []byte("PK\x03\x04")) {
			t.Fatalf("GET %s = %d, want a package", path, w.Code)
		}
		if w.held != 0 {
			t.Errorf("GET %s: %d slots held while sending, want 0", path, w.held)
		}
		if w.deadline.IsZero() {
			t.Errorf("GET %s: no write deadline, so a client that stops reading keeps the temp file forever", path)
		}
	}
}

// nestedWriter starts another export when its own body begins, so every download before it is unfinished.
type nestedWriter struct {
	*httptest.ResponseRecorder
	onBody func()
}

func (n *nestedWriter) Write(p []byte) (int, error) {
	if f := n.onBody; f != nil {
		n.onBody = nil
		f()
	}
	return n.ResponseRecorder.Write(p)
}

// Each unfinished download holds a temp file, so their number is bounded too.
func TestExportRoute_UnfinishedDownloadsBounded(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	up := doUploadRequest(t, handler, "/import", "file", "m.apkg", readMathFixture(t), cookie, "http://example.com")
	var codes []int
	var export func()
	export = func() {
		w := &nestedWriter{ResponseRecorder: httptest.NewRecorder()}
		if len(codes) < maxDownloads {
			w.onBody = export
		}
		req := httptest.NewRequest("GET", up.Header().Get("Location")+"/export", nil)
		req.AddCookie(cookie)
		codes = append(codes, 0)
		i := len(codes) - 1
		handler.ServeHTTP(w, req)
		codes[i] = w.Code
	}
	export()
	if len(codes) != maxDownloads+1 || codes[maxDownloads] != http.StatusServiceUnavailable || codes[maxDownloads-1] != http.StatusOK {
		t.Errorf("statuses = %v, want %d downloads and then a 503", codes, maxDownloads)
	}
	codes = nil
	export() // every download has ended, so there is room again
	if codes[0] != http.StatusOK {
		t.Errorf("status afterwards = %d, want 200", codes[0])
	}
}

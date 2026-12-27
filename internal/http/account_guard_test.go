package http

import (
	"bytes"
	"context"
	"html"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Jolls/deckshare/internal/auth"
	"github.com/Jolls/deckshare/internal/db"
	"github.com/Jolls/deckshare/web"
)

// postAction is where the form or button on a page that submits to path really posts, query included.
func postAction(t *testing.T, handler http.Handler, page, path string, cookie *http.Cookie) string {
	t.Helper()
	w := doRequest(handler, "GET", page, "", cookie, "")
	m := regexp.MustCompile(`action="(` + regexp.QuoteMeta(path) + `(?:\?[^"]*)?)"`).FindStringSubmatch(w.Body.String())
	if w.Code != http.StatusOK || m == nil {
		t.Fatalf("GET %s = %d, want a page with a form that posts to %s", page, w.Code, path)
	}
	return html.UnescapeString(m[1])
}

// asBrowser sends every request with the Accept header of a browser submitting a form.
func asBrowser(handler http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
		handler.ServeHTTP(w, r)
	})
}

// accountRoutes are the forms that must work from a page opened under another account, so they don't
// say which one that was.
var accountRoutes = []string{
	"/login", "/signup", "/reset-password", "/logout", "/logout/all", "/accounts/switch", "/accounts/remove",
	"/lock", "/lock/unlock",
}

var (
	templateCommentRe = regexp.MustCompile(`(?s)\{\{-?\s*/\*.*?\*/\s*-?\}\}|<!--.*?-->`)
	formRe            = regexp.MustCompile(`(?s)<form\b([^>]*)>(.*?)</form>`)
	methodPostRe      = regexp.MustCompile(`(?i)\bmethod=["']?post`)
	actionRe          = regexp.MustCompile(`\saction="([^"]*)"`)
	formactionRe      = regexp.MustCompile(`\sformaction="([^"]*)"`)
	namesAccountRe    = regexp.MustCompile(`\?u=\{\{\$?\.User\.ID\}\}`)
)

// A POST form that doesn't say who opened it saves into whichever account is active when it is sent
// (#358), so a new one can't ship without ?u=.
func TestPostFormsNameTheirAccount(t *testing.T) {
	files, err := fs.Glob(web.Templates, "templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, file := range files {
		raw, err := fs.ReadFile(web.Templates, file)
		if err != nil {
			t.Fatal(err)
		}
		src := templateCommentRe.ReplaceAllString(string(raw), "")
		for _, m := range formactionRe.FindAllStringSubmatch(src, -1) {
			if !namesAccountRe.MatchString(m[1]) {
				t.Errorf("%s: formaction %q has no ?u=", file, m[1])
			}
		}
		for _, form := range formRe.FindAllStringSubmatch(src, -1) {
			if !methodPostRe.MatchString(form[1]) {
				continue
			}
			found++
			action := actionRe.FindStringSubmatch(form[1])
			switch {
			case action == nil:
				if !formactionRe.MatchString(form[2]) {
					t.Errorf("%s: a form has neither an action nor a formaction", file)
				}
			case !slices.Contains(accountRoutes, action[1]) && !namesAccountRe.MatchString(action[1]):
				t.Errorf("%s: form action %q has no ?u=", file, action[1])
			}
		}
	}
	if found == 0 {
		t.Error("no POST forms found")
	}
}

// Every form's route, sent from a page the first account opened after the browser moved to the
// second. The second holds every permission on the deck, and each request is first shown to work for
// it, so only the account check can be what refuses the write.
func TestStaleForm_Refused(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	handler, a := newTestHandler(t, tx, auth.Config{})
	first, second := newAccount(t, tx, a, "First"), newAccount(t, tx, a, "Second")
	student, outsider := newAccount(t, tx, a, "Student"), newAccount(t, tx, a, "Outsider")

	deckPath := setupDeckAndNoteType(t, handler, first.cookie)
	deckID := strings.TrimPrefix(deckPath, "/decks/")
	noteID := createTestNote(t, tx, handler, deckPath, first.cookie, "old")
	if err := db.New(tx).GrantFullDeckAccess(ctx, db.GrantFullDeckAccessParams{
		DeckID: pgUUID(t, deckID), UserID: pgUUID(t, second.id)}); err != nil {
		t.Fatalf("grant access: %v", err)
	}
	grantStudier(t, tx, deckID, student.id)
	var noteTypeID, cardID, flagID string
	if err := tx.QueryRow(ctx, `SELECT n.note_type_id, c.id FROM notes n JOIN cards c ON c.note_id = n.id WHERE n.id = $1`,
		noteID).Scan(&noteTypeID, &cardID); err != nil {
		t.Fatalf("lookup card: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO user_card_state (user_id, card_id, due) VALUES ($1, $2, now())`, student.id, cardID); err != nil {
		t.Fatalf("seed progress: %v", err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO card_flags (card_id, deck_id, flagged_by_user_id, comment)
		VALUES ($1, $2, $3, 'Typo') RETURNING id`, cardID, deckID, student.id).Scan(&flagID); err != nil {
		t.Fatalf("seed flag: %v", err)
	}
	ownDeckID := strings.TrimPrefix(doRequest(handler, "POST", "/decks", "name=Own", second.cookie, testOrigin).Header().Get("Location"), "/decks/")
	ownNoteTypeID := createOwnBasic2(t, tx, handler, second.cookie, second.email)
	setLastSeen(t, tx, second.id, "0.0.1")
	frontID, backID, templateID := lookupFieldAndTemplate(t, tx, noteTypeID)

	saved := func() string {
		t.Helper()
		var sum string
		if err := tx.QueryRow(ctx, `WITH
			nt AS (SELECT * FROM note_types WHERE owner_id = ANY($1::uuid[])),
			n AS (SELECT * FROM notes WHERE owner_id = ANY($1::uuid[])),
			d AS (SELECT * FROM decks WHERE owner_id = ANY($1::uuid[])),
			everything AS (
				SELECT u::text AS line FROM users u WHERE id = ANY($1::uuid[])
				UNION ALL SELECT d::text FROM d
				UNION ALL SELECT n::text FROM n
				UNION ALL SELECT nt::text FROM nt
				UNION ALL SELECT f::text FROM fields f WHERE note_type_id IN (SELECT id FROM nt)
				UNION ALL SELECT t::text FROM templates t WHERE note_type_id IN (SELECT id FROM nt)
				UNION ALL SELECT c::text FROM cards c WHERE note_id IN (SELECT id FROM n)
				UNION ALL SELECT x::text FROM deck_access x WHERE deck_id IN (SELECT id FROM d)
				UNION ALL SELECT x::text FROM card_flags x WHERE deck_id IN (SELECT id FROM d)
				UNION ALL SELECT s::text FROM user_card_state s WHERE user_id = ANY($1::uuid[])
				UNION ALL SELECT p::text FROM user_fsrs_params p WHERE user_id = ANY($1::uuid[]))
			SELECT md5(string_agg(line, E'\n' ORDER BY line)) FROM everything`,
			[]string{first.id, second.id, student.id, outsider.id}).Scan(&sum); err != nil {
			t.Fatalf("read what is saved: %v", err)
		}
		return sum
	}

	noteForm := "note_type_id=" + noteTypeID + "&field[]=Q2&field[]=A2"
	for _, tt := range []struct {
		path, body string
		field      string // set for an upload, whose content is file
		file       []byte
	}{
		{path: "/decks", body: "name=New"},
		{path: deckPath + "/edit", body: "name=Renamed"},
		{path: deckPath + "/delete"},
		{path: deckPath + "/settings/fsrs", body: "desired_retention=0.8"},
		{path: deckPath + "/access", body: url.Values{"email": {outsider.email}, "can_view": {"on"}}.Encode()},
		{path: deckPath + "/access/" + student.id + "/edit", body: "can_view=on"},
		{path: deckPath + "/access/" + student.id + "/reset"},
		{path: deckPath + "/access/" + student.id + "/delete"},
		{path: deckPath + "/flags/" + flagID + "/resolve"},
		{path: deckPath + "/notes", body: noteForm},
		{path: deckPath + "/notes/bulk-tag-add", body: "tags=new&note_id=" + noteID},
		{path: deckPath + "/notes/bulk-tag-remove", body: "tags=old&note_id=" + noteID},
		{path: deckPath + "/notes/bulk-delete", body: "note_id=" + noteID},
		{path: deckPath + "/notes/bulk-release-day", body: "release_day=3&note_id=" + noteID},
		{path: "/notes/" + noteID + "/edit", body: noteForm},
		{path: "/notes/" + noteID + "/move", body: "target_deck_id=" + ownDeckID},
		{path: "/notes/" + noteID + "/delete"},
		{path: "/note-types", body: newReversedNoteTypeBody("Reversed")},
		{path: "/note-types/" + noteTypeID + "/edit", body: renameNoteTypeEditBody("Renamed", frontID, backID, templateID).Encode()},
		{path: "/note-types/" + ownNoteTypeID + "/delete"},
		{path: "/settings", body: "display_name=Renamed&timezone=UTC&day_start_hour=5"},
		{path: "/settings/password", body: "current_password=" + testPassword + "&new_password=another-long-one&confirm_password=another-long-one"},
		{path: "/settings/fsrs", body: "desired_retention=0.8"},
		{path: "/settings/appearance", body: "color_scheme=dark&accent=red"},
		{path: "/settings/streak", body: "weekends_off=1"},
		{path: "/settings/avatar", field: "avatar", file: smallJPEG(t, 4)},
		{path: "/release-notes/dismiss"},
		{path: "/import", field: "file", file: readMathFixture(t)},
		{path: "/import/ai", body: url.Values{"deck_id": {deckID}, "note_type_id": {noteTypeID}, "text": {`{"fields":["Q3","A3"]}`}}.Encode()},
	} {
		t.Run(tt.path, func(t *testing.T) {
			send := func(openedBy account) *httptest.ResponseRecorder {
				path := tt.path + "?u=" + openedBy.id
				if tt.field != "" {
					return doUploadRequest(t, handler, path, tt.field, "upload", tt.file, second.cookie, testOrigin)
				}
				return doRequest(handler, "POST", path, tt.body, second.cookie, testOrigin)
			}
			before := saved()
			inSavepoint(t, tx, func() {
				if w := send(second); w.Code >= 400 || saved() == before {
					t.Errorf("own form: status = %d, want it to be accepted and change something: %s", w.Code, w.Body.String())
				}
			})
			inSavepoint(t, tx, func() {
				if w := send(first); w.Code != http.StatusConflict {
					t.Errorf("stale form: status = %d, want 409", w.Code)
				}
				if saved() != before {
					t.Error("stale form: something was written")
				}
			})
		})
	}
}

func TestStaleForm_SameAccountWorks(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	owner := newAccount(t, tx, a, "Owner")
	deckPath := setupDeckAndNoteType(t, handler, owner.cookie)
	deckID := strings.TrimPrefix(deckPath, "/decks/")
	noteID := createTestNote(t, tx, handler, deckPath, owner.cookie, "")

	for _, tt := range []struct{ name, page, path, body, check string }{
		{"form", deckPath + "/edit", deckPath + "/edit", "name=Renamed",
			`SELECT count(*) FROM decks WHERE id = $1 AND name = 'Renamed'`},
		{"button with its own address", deckPath, deckPath + "/notes/bulk-tag-add", "tags=new&note_id=" + noteID,
			`SELECT count(*) FROM notes WHERE deck_id = $1 AND tags = '{new}'`},
		{"form in a table row", deckPath, "/notes/" + noteID + "/delete", "",
			`SELECT count(*) FROM decks d WHERE id = $1 AND NOT EXISTS (SELECT 1 FROM notes WHERE deck_id = d.id)`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			action := postAction(t, handler, tt.page, tt.path, owner.cookie)
			if want := tt.path + "?u=" + owner.id; action != want {
				t.Errorf("action = %q, want %q", action, want)
			}
			if w := doRequest(handler, "POST", action, tt.body, owner.cookie, testOrigin); w.Code != http.StatusSeeOther {
				t.Errorf("status = %d, want 303: %s", w.Code, w.Body.String())
			}
			if countRows(t, tx, tt.check, deckID) != 1 {
				t.Error("not saved")
			}
		})
	}
}

// Signing in and out and switching are how a stale page is put right, so they work from one.
func TestStaleForm_AccountRoutesStillWork(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	first, second := newAccount(t, tx, a, "First"), newAccount(t, tx, a, "Second")
	third := newAccount(t, tx, a, "Third")
	sameBrowser(t, tx, first, second)
	sameBrowser(t, tx, first, third)
	lockAccounts(t, tx, third)
	reset := mintResetLink(t, tx, a)

	covered := map[string]bool{}
	for _, tt := range []struct {
		page, path, body, location string
		cookie                     *http.Cookie // the session the page was opened under
	}{
		{"/accounts/menu", "/accounts/switch", userForm(first.id), "/decks", first.cookie},
		{"/accounts/menu", "/accounts/remove", userForm(first.id), "/decks", first.cookie},
		{"/accounts/menu", "/logout", "", "/decks", first.cookie},
		{"/accounts/menu", "/logout/all", "", "/login", first.cookie},
		{"/accounts/menu", "/lock", "", "/lock", first.cookie},
		{"/lock", "/lock/unlock", unlockForm(third.id, testPassword), "/decks", first.cookie},
		{"/login?add=1", "/login", loginBody(first.email, testPassword), "/decks", first.cookie},
		{"/signup", "/signup", loginBody(testEmail(), testPassword) + "&display_name=New", "/decks", nil},
		{"/reset-password?token=" + reset, "/reset-password", resetBody(reset, "another-long-one", "another-long-one"), "/decks", nil},
	} {
		covered[tt.path] = true
		t.Run(tt.path, func(t *testing.T) {
			action := postAction(t, handler, tt.page, tt.path, tt.cookie)
			inSavepoint(t, tx, func() {
				w := doRequest(handler, "POST", action, tt.body, second.cookie, testOrigin)
				if w.Code != http.StatusSeeOther || w.Header().Get("Location") != tt.location {
					t.Errorf("= %d to %q, want 303 to %q: %s", w.Code, w.Header().Get("Location"), tt.location, w.Body.String())
				}
			})
		})
	}
	for _, path := range accountRoutes {
		if !covered[path] {
			t.Errorf("%s is not tested", path)
		}
	}
}

func TestStaleForm_Answer(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	first, second := newAccount(t, tx, a, "First"), newAccount(t, tx, a, "Second")

	const page, script = "text/html; charset=utf-8", "application/json"
	for name, tt := range map[string]struct{ accept, hxRequest, contentType, body string }{
		"form":  {"text/html,application/xhtml+xml,*/*;q=0.8", "", page, "signed in as Second"},
		"fetch": {"*/*", "", script, `"session_changed"`},
		"htmx":  {"text/html, */*", "true", script, `"session_changed"`},
	} {
		t.Run(name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/settings/streak?u="+first.id, nil)
			r.Header.Set("Origin", testOrigin)
			r.Header.Set("Accept", tt.accept)
			if tt.hxRequest != "" {
				r.Header.Set("HX-Request", tt.hxRequest)
			}
			r.AddCookie(second.cookie)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != http.StatusConflict || w.Header().Get("Content-Type") != tt.contentType {
				t.Errorf("= %d %q, want 409 %q", w.Code, w.Header().Get("Content-Type"), tt.contentType)
			}
			if !strings.Contains(w.Body.String(), tt.body) {
				t.Errorf("body does not contain %q", tt.body)
			}
		})
	}

	// Over a real connection: a server that answers before reading the upload resets it, and the
	// browser shows that instead of the page.
	t.Run("big upload is read first", func(t *testing.T) {
		srv := httptest.NewServer(handler)
		defer srv.Close()
		const size = 32 << 20
		var sent atomic.Int64
		body := io.TeeReader(bytes.NewReader(make([]byte, size)), countWriter{&sent})
		r, err := http.NewRequest("POST", srv.URL+"/settings/avatar?u="+first.id, body)
		if err != nil {
			t.Fatal(err)
		}
		r.ContentLength = size
		r.Header.Set("Content-Type", "multipart/form-data; boundary=x")
		r.Header.Set("Origin", srv.URL)
		r.Header.Set("Accept", "text/html")
		r.AddCookie(second.cookie)
		resp, err := srv.Client().Do(r)
		if err != nil {
			t.Fatalf("no answer: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		answer, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read answer: %v", err)
		}
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(answer), "nothing was saved") {
			t.Errorf("status = %d, want 409 with the page", resp.StatusCode)
		}
		if sent.Load() != size {
			t.Errorf("answered after %d of %d bytes", sent.Load(), size)
		}
	})
}

type countWriter struct{ n *atomic.Int64 }

func (c countWriter) Write(p []byte) (int, error) {
	c.n.Add(int64(len(p)))
	return len(p), nil
}

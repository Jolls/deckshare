package http

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/Jolls/deckshare/internal/auth"
	"github.com/Jolls/deckshare/internal/media"
)

const sessionIDOf = `encode(sha256(convert_to($1, 'UTF8')), 'hex')` // auth.hashToken, in SQL

// account is one signed-in account under test.
type account struct {
	id, email, name string
	cookie          *http.Cookie
}

func newAccount(t *testing.T, tx pgx.Tx, a *auth.Service, name string) account {
	t.Helper()
	cookie, email := signUpAs(t, a, name)
	return account{id: userID(t, context.Background(), tx, email), email: email, name: name, cookie: cookie}
}

// sameBrowser puts both sessions in one set, as adding the second account in the first's browser does.
func sameBrowser(t *testing.T, tx pgx.Tx, first, second account) {
	t.Helper()
	tag, err := tx.Exec(context.Background(), `UPDATE sessions SET set_id = (SELECT set_id FROM sessions WHERE id = `+sessionIDOf+`)
		WHERE id = `+strings.ReplaceAll(sessionIDOf, "$1", "$2"), first.cookie.Value, second.cookie.Value)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("join set: %v, %v", tag, err)
	}
}

func userForm(id string) string { return url.Values{"user_id": {id}}.Encode() }

const testOrigin = "http://example.com"

func TestAccounts_AccessControl(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	acting, member := newAccount(t, tx, a, "Acting"), newAccount(t, tx, a, "Member")
	stranger, expired := newAccount(t, tx, a, "Stranger"), newAccount(t, tx, a, "Expired")
	sameBrowser(t, tx, acting, member)
	sameBrowser(t, tx, acting, expired)
	expireAccounts(t, tx, expired)

	for _, tt := range []struct {
		name, target string
		wantStatus   int
	}{
		{"stranger", stranger.id, http.StatusForbidden},
		{"no such account", "00000000-0000-4000-8000-000000000000", http.StatusForbidden},
		{"expired member", expired.id, http.StatusForbidden},
		{"malformed id", "nope", http.StatusBadRequest},
		{"no id", "", http.StatusBadRequest},
	} {
		t.Run("switch to "+tt.name, func(t *testing.T) {
			w := doRequest(handler, "POST", "/accounts/switch", userForm(tt.target), acting.cookie, testOrigin)
			if w.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", w.Code, tt.wantStatus)
			}
			// One body for every refusal: it must not say whether the account exists.
			if body := w.Body.String(); tt.wantStatus == http.StatusForbidden && body != "forbidden\n" {
				t.Errorf("body = %q, want %q", body, "forbidden\n")
			}
			if c := sessionCookieIn(w); c != nil {
				t.Errorf("a refused switch set a session cookie: %v", c)
			}
		})
	}

	for _, path := range []string{"/accounts/switch", "/accounts/remove", "/logout/all"} {
		t.Run("no session "+path, func(t *testing.T) {
			w := doRequest(handler, "POST", path, userForm(member.id), nil, testOrigin)
			if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
				t.Errorf("= %d to %q, want 303 to /login", w.Code, w.Header().Get("Location"))
			}
		})
		for _, origin := range []string{"", "http://evil.com"} {
			t.Run("origin "+origin+" "+path, func(t *testing.T) {
				if w := doRequest(handler, "POST", path, userForm(member.id), acting.cookie, origin); w.Code != http.StatusForbidden {
					t.Errorf("status = %d, want 403", w.Code)
				}
			})
		}
	}
	t.Run("no session menu", func(t *testing.T) {
		if w := doRequest(handler, "GET", "/accounts/menu", "", nil, ""); w.Code != http.StatusSeeOther {
			t.Errorf("status = %d, want 303", w.Code)
		}
	})
	t.Run("switch by GET", func(t *testing.T) {
		if w := doRequest(handler, "GET", "/accounts/switch?user_id="+member.id, "", acting.cookie, ""); w.Code != http.StatusMethodNotAllowed {
			t.Errorf("status = %d, want 405", w.Code)
		}
	})

	t.Run("switch to member", func(t *testing.T) {
		w := doRequest(handler, "POST", "/accounts/switch", userForm(member.id), acting.cookie, testOrigin)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/decks" {
			t.Fatalf("= %d to %q, want 303 to /decks", w.Code, w.Header().Get("Location"))
		}
		if !actsAs(handler, sessionCookieIn(w), member.name) {
			t.Error("the new cookie should act as the member")
		}
	})
}

func TestAccountsRemove_Member(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	acting, member := newAccount(t, tx, a, "Acting"), newAccount(t, tx, a, "Member")
	sameBrowser(t, tx, acting, member)

	w := doRequest(handler, "POST", "/accounts/remove", userForm(member.id), acting.cookie, testOrigin)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/decks" {
		t.Fatalf("= %d to %q, want 303 to /decks", w.Code, w.Header().Get("Location"))
	}
	if actsAs(handler, member.cookie, member.name) {
		t.Error("the removed account is still signed in")
	}
	if !actsAs(handler, acting.cookie, acting.name) {
		t.Error("the active account should stay signed in")
	}
}

func TestAccountsRemove_CannotTouchAnotherSet(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	x, b := newAccount(t, tx, a, "Account X"), newAccount(t, tx, a, "Account B")

	w := doRequest(handler, "POST", "/accounts/remove", userForm(b.id), x.cookie, testOrigin)
	if w.Code != http.StatusSeeOther {
		t.Errorf("status = %d, want 303", w.Code)
	}
	if !actsAs(handler, b.cookie, b.name) {
		t.Error("B's session in another browser should still work")
	}
}

// A page rendered before a switch can offer to remove the account that is active by the time it's used.
func TestAccountsRemove_ActiveAccountLogsOut(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	acting, sibling := newAccount(t, tx, a, "Acting"), newAccount(t, tx, a, "Sibling")
	sameBrowser(t, tx, acting, sibling)

	w := doRequest(handler, "POST", "/accounts/remove", userForm(acting.id), acting.cookie, testOrigin)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/decks" {
		t.Fatalf("= %d to %q, want 303 to /decks", w.Code, w.Header().Get("Location"))
	}
	if !actsAs(handler, sessionCookieIn(w), sibling.name) {
		t.Error("the cookie should act as the sibling")
	}
}

func TestAccountsMenu(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	acting, member := newAccount(t, tx, a, "Acting"), newAccount(t, tx, a, "Member <b>")
	stranger := newAccount(t, tx, a, "Stranger")
	sameBrowser(t, tx, acting, member)

	w := doRequest(handler, "GET", "/accounts/menu", "", acting.cookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	body := w.Body.String()
	for _, want := range []string{acting.email + " (current)", member.email, "Switch to Member &lt;b&gt;",
		`value="` + member.id + `"`, `action="/logout/all"`} {
		if !strings.Contains(body, want) {
			t.Errorf("menu lacks %q:\n%s", want, body)
		}
	}
	var setID string
	if err := tx.QueryRow(context.Background(), `SELECT set_id FROM sessions WHERE id = `+sessionIDOf, acting.cookie.Value).Scan(&setID); err != nil {
		t.Fatalf("read set_id: %v", err)
	}
	for _, not := range []string{member.email + " (current)", stranger.email, stranger.id, setID} {
		if strings.Contains(body, not) {
			t.Errorf("menu contains %q:\n%s", not, body)
		}
	}

	alone := doRequest(handler, "GET", "/accounts/menu", "", stranger.cookie, "").Body.String()
	if !strings.Contains(alone, stranger.email+" (current)") || strings.Contains(alone, "/logout/all") {
		t.Errorf("a lone account's menu should list only that account:\n%s", alone)
	}
}

func TestLogout_SwitchesToSibling(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	acting, sibling := newAccount(t, tx, a, "Acting"), newAccount(t, tx, a, "Sibling")
	sameBrowser(t, tx, acting, sibling)

	w := doRequest(handler, "POST", "/logout", "", acting.cookie, testOrigin)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/decks" {
		t.Fatalf("= %d to %q, want 303 to /decks", w.Code, w.Header().Get("Location"))
	}
	if !actsAs(handler, sessionCookieIn(w), sibling.name) {
		t.Error("the new cookie should act as the sibling")
	}
	if actsAs(handler, acting.cookie, acting.name) {
		t.Error("the signed-out account's cookie still works")
	}
}

func TestLogoutAll(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	acting, sibling := newAccount(t, tx, a, "Acting"), newAccount(t, tx, a, "Sibling")
	sameBrowser(t, tx, acting, sibling)

	w := doRequest(handler, "POST", "/logout/all", "", acting.cookie, testOrigin)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Fatalf("= %d to %q, want 303 to /login", w.Code, w.Header().Get("Location"))
	}
	if c := sessionCookieIn(w); c == nil || c.MaxAge >= 0 {
		t.Errorf("session cookie = %v, want it cleared", c)
	}
	for _, acc := range []account{acting, sibling} {
		if actsAs(handler, acc.cookie, acc.name) {
			t.Errorf("%s is still signed in", acc.name)
		}
	}
}

// Another tab may have replaced the cookie since, so a dead session must not clear it.
func TestLogoutAll_DeadSessionLeavesCookieAlone(t *testing.T) {
	handler, _ := newTestHandler(t, beginTx(t), auth.Config{})
	w := doRequest(handler, "POST", "/logout/all", "", &http.Cookie{Name: auth.CookieName, Value: "not-a-token"}, testOrigin)
	wantRedirect(t, w, "/login")
	if c := sessionCookieIn(w); c != nil {
		t.Errorf("a dead session set the cookie to %v", c)
	}
}

func TestLoginPage_Add(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	acc := newAccount(t, tx, a, "Acting")

	w := doRequest(handler, "GET", "/login?add=1", "", acc.cookie, "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<h1>Add another account</h1>") {
		t.Errorf("GET = %d, want 200 with the add-account form", w.Code)
	}
	w = doRequest(handler, "POST", "/login", loginBody(acc.email, "wrong-password"), acc.cookie, testOrigin)
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "<h1>Add another account</h1>") {
		t.Errorf("failed POST = %d, want 401 with the add-account form", w.Code)
	}
}

func TestSettingsPassword_KeepsSiblings(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	acting, sibling := newAccount(t, tx, a, "Acting"), newAccount(t, tx, a, "Sibling")
	sameBrowser(t, tx, acting, sibling)

	w := doRequest(handler, "POST", "/settings/password",
		"current_password="+testPassword+"&new_password=a-new-password&confirm_password=a-new-password", acting.cookie, testOrigin)
	if w.Code != http.StatusOK {
		t.Fatalf("password change status = %d, want 200", w.Code)
	}
	menu := doRequest(handler, "GET", "/accounts/menu", "", sessionCookieIn(w), "")
	if menu.Code != http.StatusOK || !strings.Contains(menu.Body.String(), sibling.email) {
		t.Errorf("menu after the change = %d, want 200 listing the sibling:\n%s", menu.Code, menu.Body.String())
	}
}

// Two tabs share one cookie, so an answer to a request sent before a switch or a logout must not touch the
// cookie that has replaced it since.
func TestMiddleware_LateAnswerLeavesCookieAlone(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	acc := newAccount(t, tx, a, "Ana")

	if _, err := tx.Exec(context.Background(), `UPDATE sessions SET expires_at = now() + interval '1 day' WHERE id = `+sessionIDOf, acc.cookie.Value); err != nil {
		t.Fatal(err)
	}
	w := doRequest(handler, "POST", "/settings/streak", "weekends_off=on", acc.cookie, testOrigin)
	if w.Code >= 400 {
		t.Fatalf("POST status = %d", w.Code)
	}
	if c := sessionCookieIn(w); c != nil {
		t.Errorf("POST set the session cookie to %v; a slow one could undo a switch", c)
	}
	if c := sessionCookieIn(doRequest(handler, "GET", "/decks", "", acc.cookie, "")); c == nil || c.Value != acc.cookie.Value {
		t.Errorf("GET session cookie = %v, want it renewed", c)
	}

	if _, err := tx.Exec(context.Background(), `DELETE FROM sessions WHERE id = `+sessionIDOf, acc.cookie.Value); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"GET", "POST"} {
		path := map[string]string{"GET": "/decks", "POST": "/logout"}[method]
		w := doRequest(handler, method, path, "", acc.cookie, testOrigin)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Errorf("%s with a dead session = %d to %q, want the login page", method, w.Code, w.Header().Get("Location"))
		}
		if c := sessionCookieIn(w); c != nil {
			t.Errorf("%s with a dead session set the cookie to %v", method, c)
		}
	}
}

// The session can end between the middleware and the change, as when the button is double-clicked. The
// password that was typed is then not what is wrong.
func TestSettingsPassword_SessionEndedMeanwhile(t *testing.T) {
	tx := beginTx(t)
	_, a := newTestHandler(t, tx, auth.Config{})
	acc := newAccount(t, tx, a, "Ana")
	pages, err := parseTemplates()
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	registerSettingsRoutes(mux, a, tx, pages, media.New(t.TempDir()))
	handler := a.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := tx.Exec(r.Context(), `DELETE FROM sessions WHERE id = `+sessionIDOf, acc.cookie.Value); err != nil {
			t.Error(err)
		}
		mux.ServeHTTP(w, r)
	}))
	form := url.Values{"current_password": {"correct-horse-battery"}, "new_password": {"a-new-password"}, "confirm_password": {"a-new-password"}}
	w := doRequest(handler, "POST", "/settings/password", form.Encode(), acc.cookie, testOrigin)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Errorf("status = %d to %q, want a redirect to /login", w.Code, w.Header().Get("Location"))
	}
}

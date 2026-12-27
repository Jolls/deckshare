package http

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Jolls/deckshare/internal/auth"
)

// lockAccounts locks the accounts' sessions directly, so a test doesn't depend on POST /lock.
func lockAccounts(t *testing.T, tx pgx.Tx, accounts ...account) {
	t.Helper()
	for _, acc := range accounts {
		tag, err := tx.Exec(context.Background(), `UPDATE sessions SET locked_at = now() WHERE id = `+sessionIDOf, acc.cookie.Value)
		if err != nil || tag.RowsAffected() != 1 {
			t.Fatalf("lock %s: %v, %v", acc.name, tag, err)
		}
	}
}

func expireAccounts(t *testing.T, tx pgx.Tx, accounts ...account) {
	t.Helper()
	for _, acc := range accounts {
		if _, err := tx.Exec(context.Background(), `UPDATE sessions SET expires_at = now() - interval '1 hour' WHERE id = `+sessionIDOf,
			acc.cookie.Value); err != nil {
			t.Fatalf("expire %s: %v", acc.name, err)
		}
	}
}

func unlockForm(id, password string) string {
	return url.Values{"user_id": {id}, "password": {password}}.Encode()
}

func wantRedirect(t *testing.T, w *httptest.ResponseRecorder, to string) {
	t.Helper()
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != to {
		t.Errorf("= %d to %q, want 303 to %q: %.300s", w.Code, w.Header().Get("Location"), to, w.Body.String())
	}
}

var (
	routeRe    = regexp.MustCompile(`mux\.Handle(?:Func)?\("(GET|POST) ([^"]+)"`)
	anyRouteRe = regexp.MustCompile(`mux\.Handle(?:Func)?\(`)
	wildcardRe = regexp.MustCompile(`\{[^}]+\}`)
)

// registeredRoutes reads "METHOD /path" out of this package's source, because http.ServeMux can't list its
// patterns. A route registered in a way it can't read fails the test, so none goes untested.
func registeredRoutes(t *testing.T) []string {
	t.Helper()
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var routes []string
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".go") || strings.HasSuffix(f.Name(), "_test.go") {
			continue
		}
		src, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		found := routeRe.FindAllStringSubmatch(string(src), -1)
		if all := anyRouteRe.FindAll(src, -1); len(all) != len(found) {
			t.Errorf("%s registers %d routes, but only %d could be read", f.Name(), len(all), len(found))
		}
		for _, m := range found {
			routes = append(routes, m[1]+" "+m[2])
		}
	}
	if len(routes) == 0 {
		t.Fatal("no routes found")
	}
	return routes
}

// The rule that makes the lock hold (#180): a locked session counts as signed out on every route, except the
// ones that also work without a session and the ones the lock screen needs.
func TestLockedSession_ReachesNoRoute(t *testing.T) {
	open := []string{
		"GET /healthz", "GET /static/", "GET /login", "POST /login", "GET /signup", "POST /signup",
		"GET /reset-password", "POST /reset-password", "GET /lock", "POST /lock/unlock", "POST /logout/all",
	}
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	acc, sibling := newAccount(t, tx, a, "Acting"), newAccount(t, tx, a, "Sibling")
	sameBrowser(t, tx, acc, sibling)
	lockAccounts(t, tx, acc)
	state := func() (sum string) {
		t.Helper()
		if err := tx.QueryRow(context.Background(), `SELECT md5(concat(
			(SELECT string_agg(u::text, ',') FROM users u WHERE u.id = $1),
			(SELECT string_agg(s::text, ',' ORDER BY s.id) FROM sessions s WHERE s.user_id IN ($1, $2)),
			(SELECT string_agg(d::text, ',' ORDER BY d.id) FROM decks d WHERE d.owner_id = $1),
			(SELECT string_agg(n::text, ',' ORDER BY n.id) FROM note_types n WHERE n.owner_id = $1)))`,
			acc.id, sibling.id).Scan(&sum); err != nil {
			t.Fatalf("read state: %v", err)
		}
		return sum
	}
	before := state()

	routes := registeredRoutes(t)
	for _, route := range open {
		if !slices.Contains(routes, route) {
			t.Errorf("%s is an exception but not a route", route)
		}
	}
	for _, route := range routes {
		if slices.Contains(open, route) {
			continue
		}
		t.Run(route, func(t *testing.T) {
			method, path, _ := strings.Cut(route, " ")
			path = strings.ReplaceAll(strings.ReplaceAll(path, "{$}", ""), "{sha256}", testSHA)
			path = wildcardRe.ReplaceAllString(path, "00000000-0000-0000-0000-000000000000")
			body := ""
			if method == "POST" {
				body = "user_id=" + sibling.id + "&name=New&display_name=Renamed&timezone=UTC&day_start_hour=5&color_scheme=dark&accent=red&weekends_off=1"
			}
			w := doRequest(handler, method, path, body, acc.cookie, testOrigin)
			if strings.HasPrefix(path, "/api/") {
				if w.Code != http.StatusUnauthorized {
					t.Errorf("status = %d, want 401", w.Code)
				}
			} else {
				wantRedirect(t, w, "/lock")
			}
			if c := sessionCookieIn(w); c != nil {
				t.Errorf("set the session cookie to %v", c)
			}
		})
	}
	if state() != before {
		t.Error("a request from a locked session changed something")
	}
}

func TestLockedSession_NotRenewed(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	acc := newAccount(t, tx, a, "Ana")
	lockAccounts(t, tx, acc)
	if _, err := tx.Exec(context.Background(), `UPDATE sessions SET expires_at = now() + interval '1 day' WHERE id = `+sessionIDOf, acc.cookie.Value); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/decks", "/lock"} {
		if c := sessionCookieIn(doRequest(handler, "GET", path, "", acc.cookie, "")); c != nil {
			t.Errorf("GET %s set the session cookie to %v", path, c)
		}
	}
	if n := countRows(t, tx, `SELECT count(*) FROM sessions WHERE locked_at IS NOT NULL AND expires_at = now() + interval '1 day' AND id = `+sessionIDOf, acc.cookie.Value); n != 1 {
		t.Error("the locked session's expiry changed")
	}
}

// htmx follows a redirect, and would put the lock screen inside the page.
func TestLockedSession_HTMX(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	acc := newAccount(t, tx, a, "Ana")
	lockAccounts(t, tx, acc)
	r := httptest.NewRequest("GET", "/accounts/menu", nil)
	r.Header.Set("HX-Request", "true")
	r.AddCookie(acc.cookie)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized || w.Header().Get("HX-Redirect") != "/lock" || w.Body.Len() != 0 {
		t.Errorf("= %d, HX-Redirect %q, %d bytes; want an empty 401 that sends htmx to /lock", w.Code, w.Header().Get("HX-Redirect"), w.Body.Len())
	}
}

func TestReviewBatch_LockedSession(t *testing.T) {
	tx := beginTx(t)
	sc := newSharedCard(t, tx)
	student := account{id: sc.studentID, name: "Student", cookie: sc.student}
	lockAccounts(t, tx, student)
	body := fmt.Sprintf(`{"events":[{"id":%q,"cardId":%q,"rating":3,"reviewedAt":%q}]}`,
		newTestEventID(), sc.cardID, time.Now().UTC().Format(time.RFC3339Nano))

	if w := doJSON(sc.handler, "POST", "/api/reviews/batch?u="+sc.studentID, body, sc.student, testOrigin); w.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401: %s", w.Code, w.Body.String())
	}
	if got := countSchedulingRows(t, tx, sc.studentID); got != (schedulingRowCounts{}) {
		t.Errorf("a locked session wrote %+v", got)
	}

	// The same body is good once the account is unlocked, so only the lock refused it.
	if _, err := tx.Exec(context.Background(), `UPDATE sessions SET locked_at = NULL WHERE user_id = $1`, sc.studentID); err != nil {
		t.Fatal(err)
	}
	w := doJSON(sc.handler, "POST", "/api/reviews/batch?u="+sc.studentID, body, sc.student, testOrigin)
	got, want := countSchedulingRows(t, tx, sc.studentID), schedulingRowCounts{userCardState: 1, reviewLog: 1}
	if w.Code != http.StatusOK || got != want {
		t.Errorf("after unlocking = %d, %+v; want 200, %+v: %s", w.Code, got, want, w.Body.String())
	}
}

func TestLock_ThenUnlock(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	acting, sibling := newAccount(t, tx, a, "Acting"), newAccount(t, tx, a, "Sibling")
	sameBrowser(t, tx, acting, sibling)

	w := doRequest(handler, "POST", "/lock", "", acting.cookie, testOrigin)
	wantRedirect(t, w, "/lock")
	if c := sessionCookieIn(w); c != nil {
		t.Errorf("locking set the session cookie to %v", c)
	}
	wantRedirect(t, doRequest(handler, "GET", "/decks", "", acting.cookie, ""), "/lock")
	// Any locked account can be the one that comes back.
	w = doRequest(handler, "POST", "/lock/unlock", unlockForm(sibling.id, testPassword), acting.cookie, testOrigin)
	wantRedirect(t, w, "/decks")
	cookie := sessionCookieIn(w)
	if !actsAs(handler, cookie, sibling.name) {
		t.Fatal("the new cookie should act as the unlocked account")
	}
	if w := doRequest(handler, "POST", "/accounts/switch", userForm(acting.id), cookie, testOrigin); w.Code != http.StatusForbidden {
		t.Errorf("switching to the account that is still locked = %d, want 403", w.Code)
	}
}

func TestLockScreen(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	acting, sibling := newAccount(t, tx, a, "Ada <b> Lovelace"), newAccount(t, tx, a, "Grace Hopper")
	sameBrowser(t, tx, acting, sibling)
	const lockAttr = `data-lock="`
	get := func(t *testing.T) string {
		t.Helper()
		w := doRequest(handler, "GET", "/lock", "", acting.cookie, "")
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("GET /lock = %d, Cache-Control %q; want 200, no-store", w.Code, w.Header().Get("Cache-Control"))
		}
		for _, acc := range []account{acting, sibling} {
			if strings.Contains(w.Body.String(), acc.email) {
				t.Errorf("the page shows %s", acc.email)
			}
		}
		return w.Body.String()
	}
	want := func(t *testing.T, body string, yes bool, parts ...string) {
		t.Helper()
		for _, part := range parts {
			if strings.Contains(body, part) != yes {
				t.Errorf("contains %q = %v, want %v:\n%s", part, !yes, yes, body)
			}
		}
	}

	t.Run("nothing locked", func(t *testing.T) {
		wantRedirect(t, doRequest(handler, "GET", "/lock", "", acting.cookie, ""), "/decks")
	})
	t.Run("only another account locked", func(t *testing.T) {
		inSavepoint(t, tx, func() {
			lockAccounts(t, tx, sibling)
			body := get(t)
			want(t, body, true, "Grace Hopper", sibling.id, `href="/decks"`)
			want(t, body, false, "Lovelace", acting.id, lockAttr)
		})
	})
	t.Run("all locked", func(t *testing.T) {
		inSavepoint(t, tx, func() {
			lockAccounts(t, tx, acting, sibling)
			body := get(t)
			want(t, body, true, "Ada &lt;b&gt; Lovelace", ">AL<", "Grace Hopper", ">GH<", lockAttr,
				`action="/logout/all"`, `href="/login?add=1"`)
			want(t, body, false, `href="/decks"`, `class="account-bar"`)
		})
	})
	t.Run("all expired", func(t *testing.T) {
		inSavepoint(t, tx, func() {
			lockAccounts(t, tx, acting, sibling)
			expireAccounts(t, tx, acting, sibling)
			wantRedirect(t, doRequest(handler, "GET", "/lock", "", acting.cookie, ""), "/login")
		})
	})
	t.Run("no session", func(t *testing.T) {
		wantRedirect(t, doRequest(handler, "GET", "/lock", "", nil, ""), "/login")
	})
}

func TestUnlock_SameAnswer(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	acting, member := newAccount(t, tx, a, "Acting"), newAccount(t, tx, a, "Member")
	expired, stranger := newAccount(t, tx, a, "Expired"), newAccount(t, tx, a, "Stranger")
	sameBrowser(t, tx, acting, member)
	sameBrowser(t, tx, acting, expired)
	lockAccounts(t, tx, acting, member, expired)
	expireAccounts(t, tx, expired)

	message := regexp.MustCompile(`<p class="msg-error">([^<]+)</p>`)
	var first string
	for _, tt := range []struct{ name, id, password string }{
		{"wrong password", member.id, "wrong-password"},
		{"short password", member.id, "x"},
		{"stranger", stranger.id, testPassword},
		{"expired member", expired.id, testPassword},
		{"no such account", "00000000-0000-4000-8000-000000000000", testPassword},
	} {
		w := doRequest(handler, "POST", "/lock/unlock", unlockForm(tt.id, tt.password), acting.cookie, testOrigin)
		m := message.FindStringSubmatch(w.Body.String())
		if w.Code != http.StatusUnauthorized || m == nil {
			t.Errorf("%s = %d, message %q; want 401 with a message", tt.name, w.Code, m)
			continue
		}
		if first == "" {
			first = m[1]
		}
		if m[1] != first {
			t.Errorf("%s says %q, want %q as for the others", tt.name, m[1], first)
		}
		if strings.Contains(w.Body.String(), stranger.name) || sessionCookieIn(w) != nil {
			t.Errorf("%s shows the stranger or sets a cookie", tt.name)
		}
	}
}

func TestUnlock_RateLimited(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	acc := newAccount(t, tx, a, "Ana")
	lockAccounts(t, tx, acc)
	for i := range 5 {
		if w := doRequest(handler, "POST", "/lock/unlock", unlockForm(acc.id, "wrong-password"), acc.cookie, testOrigin); w.Code != http.StatusUnauthorized {
			t.Fatalf("try %d = %d, want 401", i+1, w.Code)
		}
	}
	w := doRequest(handler, "POST", "/lock/unlock", unlockForm(acc.id, testPassword), acc.cookie, testOrigin)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" || !strings.Contains(w.Body.String(), "DeckShare is locked") {
		t.Errorf("= %d, Retry-After %q; want 429 on the lock screen", w.Code, w.Header().Get("Retry-After"))
	}
}

func TestLock_AccessControl(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	acc := newAccount(t, tx, a, "Ana")
	for _, path := range []string{"/lock", "/lock/unlock"} {
		wantRedirect(t, doRequest(handler, "POST", path, unlockForm(acc.id, testPassword), nil, testOrigin), "/login")
		for _, origin := range []string{"", "http://evil.com"} {
			if w := doRequest(handler, "POST", path, unlockForm(acc.id, testPassword), acc.cookie, origin); w.Code != http.StatusForbidden {
				t.Errorf("POST %s from origin %q = %d, want 403", path, origin, w.Code)
			}
		}
	}
	if !actsAs(handler, acc.cookie, acc.name) {
		t.Error("a refused request locked the account")
	}
	lockAccounts(t, tx, acc)
	for _, id := range []string{"", "nope"} {
		if w := doRequest(handler, "POST", "/lock/unlock", unlockForm(id, testPassword), acc.cookie, testOrigin); w.Code != http.StatusBadRequest {
			t.Errorf("unlocking %q = %d, want 400", id, w.Code)
		}
	}
	if w := doRequest(handler, "GET", "/lock/unlock", "", acc.cookie, ""); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET /lock/unlock = %d, want 405", w.Code)
	}
}

func TestAccountsSwitch_LockedIs403(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	acting, member := newAccount(t, tx, a, "Acting"), newAccount(t, tx, a, "Member")
	sameBrowser(t, tx, acting, member)
	lockAccounts(t, tx, member)

	w := doRequest(handler, "POST", "/accounts/switch", userForm(member.id), acting.cookie, testOrigin)
	if w.Code != http.StatusForbidden || w.Body.String() != "forbidden\n" || sessionCookieIn(w) != nil {
		t.Errorf("= %d %q, cookie %v; want a plain 403", w.Code, w.Body.String(), sessionCookieIn(w))
	}
	if n := countRows(t, tx, `SELECT count(*) FROM sessions WHERE locked_at IS NOT NULL AND id = `+sessionIDOf, member.cookie.Value); n != 1 {
		t.Error("the member's session changed")
	}
}

func TestLogout_ToLockedAccount(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	acting, sibling := newAccount(t, tx, a, "Acting"), newAccount(t, tx, a, "Sibling")
	sameBrowser(t, tx, acting, sibling)
	lockAccounts(t, tx, sibling)
	for path, body := range map[string]string{"/logout": "", "/accounts/remove": userForm(acting.id)} {
		t.Run(path, func(t *testing.T) {
			inSavepoint(t, tx, func() {
				w := doRequest(handler, "POST", path, body, acting.cookie, testOrigin)
				wantRedirect(t, w, "/decks")
				cookie := sessionCookieIn(w)
				wantRedirect(t, doRequest(handler, "GET", "/decks", "", cookie, ""), "/lock")
				if page := doRequest(handler, "GET", "/lock", "", cookie, ""); !strings.Contains(page.Body.String(), sibling.id) {
					t.Errorf("the lock screen = %d without the sibling", page.Code)
				}
			})
		})
	}
}

// lock.js tells one lock from another by data-lock. Coming back to a lock by logging out must look new, or the
// tabs opened since stay readable.
func TestLockScreen_LogoutIsANewLock(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	acting, other := newAccount(t, tx, a, "Acting"), newAccount(t, tx, a, "Other")
	sameBrowser(t, tx, acting, other)
	lockName := func(cookie *http.Cookie) string {
		t.Helper()
		m := regexp.MustCompile(`data-lock="([^"]+)"`).FindStringSubmatch(doRequest(handler, "GET", "/lock", "", cookie, "").Body.String())
		if m == nil {
			t.Fatal("the lock screen has no data-lock")
		}
		return m[1]
	}

	wantRedirect(t, doRequest(handler, "POST", "/lock", "", acting.cookie, testOrigin), "/lock")
	first := lockName(acting.cookie)
	if again := lockName(acting.cookie); again != first {
		t.Errorf("reloading the lock screen changed the lock from %q to %q", first, again)
	}
	w := doRequest(handler, "POST", "/lock/unlock", unlockForm(other.id, testPassword), acting.cookie, testOrigin)
	wantRedirect(t, w, "/decks")
	w = doRequest(handler, "POST", "/logout", "", sessionCookieIn(w), testOrigin)
	wantRedirect(t, w, "/decks")
	if second := lockName(sessionCookieIn(w)); second == first {
		t.Errorf("logging out led back to the same lock %q", first)
	}
}

func TestLogoutAll_WhileLocked(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	acting, sibling := newAccount(t, tx, a, "Acting"), newAccount(t, tx, a, "Sibling")
	sameBrowser(t, tx, acting, sibling)
	lockAccounts(t, tx, acting, sibling)

	w := doRequest(handler, "POST", "/logout/all", "", acting.cookie, testOrigin)
	wantRedirect(t, w, "/login")
	if c := sessionCookieIn(w); c == nil || c.MaxAge >= 0 {
		t.Errorf("session cookie = %v, want it cleared", c)
	}
	if n := countRows(t, tx, `SELECT count(*) FROM sessions WHERE user_id IN ($1, $2)`, acting.id, sibling.id); n != 0 {
		t.Errorf("%d sessions left, want 0", n)
	}
}

func TestAccountsMenu_Locked(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	acting, member := newAccount(t, tx, a, "Acting"), newAccount(t, tx, a, "Member")
	const lock = `action="/lock"`
	if alone := doRequest(handler, "GET", "/accounts/menu", "", acting.cookie, "").Body.String(); !strings.Contains(alone, lock) {
		t.Errorf("a lone account can't lock:\n%s", alone)
	}
	sameBrowser(t, tx, acting, member)
	lockAccounts(t, tx, member)
	body := doRequest(handler, "GET", "/accounts/menu", "", acting.cookie, "").Body.String()
	wantContains(t, body, lock, `<a href="/lock">Unlock Member</a>`, "<small>(locked)</small>", `aria-label="Sign out Member"`)
	// Whoever logs in on a locked browser sees this menu, and the lock screen doesn't show the email either.
	if strings.Contains(body, member.email) {
		t.Errorf("menu shows a locked account's email:\n%s", body)
	}
	if strings.Contains(body, "Switch to") {
		t.Errorf("menu offers to switch to a locked account:\n%s", body)
	}
}

func TestLoginPage_WhileLocked(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	acc, other := newAccount(t, tx, a, "Ana"), newAccount(t, tx, a, "Other")
	lockAccounts(t, tx, acc)
	const back = `<a href="/lock">Back to the lock screen</a>`
	for _, path := range []string{"/login", "/login?add=1"} {
		if w := doRequest(handler, "GET", path, "", acc.cookie, ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), back) {
			t.Errorf("GET %s = %d, want 200 with a link back to the lock screen", path, w.Code)
		}
	}
	if w := doRequest(handler, "POST", "/login", loginBody(other.email, "wrong-password"), acc.cookie, testOrigin); w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), back) {
		t.Errorf("failed POST = %d, want 401 with a link back to the lock screen", w.Code)
	}
	if w := doRequest(handler, "GET", "/login", "", nil, ""); strings.Contains(w.Body.String(), back) {
		t.Error("the login page mentions a lock when nothing is locked")
	}
	w := doRequest(handler, "POST", "/login", loginBody(other.email, testPassword), acc.cookie, testOrigin)
	wantRedirect(t, w, "/decks")
	if !actsAs(handler, sessionCookieIn(w), other.name) {
		t.Error("someone else should be able to log in on a locked browser")
	}
}

func TestInitials(t *testing.T) {
	for name, want := range map[string]string{
		"Ada Lovelace": "AL", "ada": "A", "José María Ñandú": "JÑ", "  ada   lovelace ": "AL", "山田 太郎": "山太", "": "",
	} {
		if got := initials(name); got != want {
			t.Errorf("initials(%q) = %q, want %q", name, got, want)
		}
	}
}

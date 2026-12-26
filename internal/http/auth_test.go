package http

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Jolls/deckshare/internal/auth"
	"github.com/Jolls/deckshare/internal/db"
	"github.com/Jolls/deckshare/internal/media"
)

// DB-backed tests: skipped unless DATABASE_URL is set. Every test runs inside a pgx.Tx that is
// always rolled back, so tests neither pollute the dev database nor depend on each other.

var (
	poolOnce sync.Once
	pool     *pgxpool.Pool
	seq      atomic.Int64
)

func nextSeq() int64 {
	return seq.Add(1)
}

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping DB-backed test")
	}
	poolOnce.Do(func() {
		p, err := db.NewPool(context.Background(), dsn)
		if err != nil {
			t.Fatalf("open pool: %v", err)
		}
		pool = p
	})
	return pool
}

func beginTx(t *testing.T) pgx.Tx {
	t.Helper()
	p := testPool(t)
	tx, err := p.Begin(context.Background())
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	t.Cleanup(func() {
		_ = tx.Rollback(context.Background())
	})
	return tx
}

// inSavepoint runs f and undoes it. A statement Postgres refuses would otherwise abort the
// transaction the whole test runs in.
func inSavepoint(t *testing.T, tx pgx.Tx, f func()) {
	t.Helper()
	if _, err := tx.Exec(context.Background(), `SAVEPOINT in_savepoint`); err != nil {
		t.Fatalf("savepoint: %v", err)
	}
	f()
	if _, err := tx.Exec(context.Background(), `ROLLBACK TO SAVEPOINT in_savepoint`); err != nil {
		t.Fatalf("roll back to savepoint: %v", err)
	}
}

func testEmail() string {
	return fmt.Sprintf("test-%d@example.com", nextSeq())
}

func countRows(t *testing.T, tx pgx.Tx, query string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := tx.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count query %q: %v", query, err)
	}
	return n
}

// newTestHandler builds the same route+middleware stack as NewHandler, over a tx-backed auth
// service, without the DB pool (the /healthz route is not under test here). clocks is variadic so
// existing call sites are unaffected; pass one func to pin the clock for review-route tests.
// The securityHeaders wrap mirrors NewHandler's, so route tests exercise the same header stack
// production serves.
func newTestHandler(t *testing.T, tx pgx.Tx, cfg auth.Config, clocks ...func() time.Time) (http.Handler, *auth.Service) {
	t.Helper()
	return newTestHandlerWithSlots(t, tx, cfg, make(chan struct{}, packageConcurrency), clocks...)
}

// newTestHandlerWithSlots is newTestHandler with the import/export concurrency slots supplied by
// the test, so it can fill them and observe the 503 (#214).
func newTestHandlerWithSlots(t *testing.T, tx pgx.Tx, cfg auth.Config, slots chan struct{}, clocks ...func() time.Time) (http.Handler, *auth.Service) {
	t.Helper()
	a, err := auth.New(tx, cfg)
	if err != nil {
		t.Fatalf("auth.New: %v", err)
	}
	pages, err := parseTemplates()
	if err != nil {
		t.Fatalf("parseTemplates: %v", err)
	}
	fragments, err := parseFragments()
	if err != nil {
		t.Fatalf("parseFragments: %v", err)
	}
	clock := time.Now
	if len(clocks) > 0 {
		clock = clocks[0]
	}
	mux := http.NewServeMux()
	blobs := media.New(t.TempDir())
	registerStaticRoutes(mux)
	registerAuthRoutes(mux, a, pages, nil)
	registerAccountRoutes(mux, a, fragments)
	registerSettingsRoutes(mux, a, tx, pages, blobs)
	registerDeckRoutes(mux, tx, pages, clock)
	registerAccessRoutes(mux, tx, pages)
	registerProgressRoutes(mux, tx, pages, clock)
	registerStatsRoutes(mux, tx, pages, clock)
	registerReleaseNotesRoutes(mux, tx, pages)
	registerFlagRoutes(mux, tx, pages, fragments)
	registerCardStateRoutes(mux, tx, clock)
	registerNoteTypeRoutes(mux, tx, pages)
	registerNoteRoutes(mux, tx, pages, clock)
	registerNotePreviewRoutes(mux, tx, fragments)
	registerBrowseRoutes(mux, tx, pages)
	registerReviewRoutes(mux, tx, pages, fragments, clock)
	registerMediaRoutes(mux, tx, blobs)
	registerImportRoutes(mux, tx, pages, blobs, clock, slots)
	registerExportRoutes(mux, tx, pages, blobs, clock, slots)
	registerAIImportRoutes(mux, tx, pages)
	return requestLog(securityHeaders(a.Middleware(captureUser(refuseOtherAccount(pages, mux))))), a
}

func loginCookie(t *testing.T, tx pgx.Tx, a *auth.Service, email, password string) *http.Cookie {
	t.Helper()
	_, token, err := a.Signup(context.Background(), "9.9.9.9", email, password, "Test User")
	if err != nil {
		t.Fatalf("Signup fixture: %v", err)
	}
	return &http.Cookie{Name: auth.CookieName, Value: token}
}

func doRequest(handler http.Handler, method, path string, body string, cookie *http.Cookie, origin string) *httptest.ResponseRecorder {
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	r.Host = "example.com"
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func TestRoutes_NoSession(t *testing.T) {
	tx := beginTx(t)
	handler, _ := newTestHandler(t, tx, auth.Config{})

	tests := []struct {
		method, path string
		wantStatus   int
		wantLocation string
	}{
		{"GET", "/", 303, "/login"},
		{"GET", "/login", 200, ""},
		{"GET", "/signup", 200, ""},
		{"GET", "/settings", 303, "/login"},
		{"GET", "/reset-password", 200, ""},
		{"GET", "/media/" + testSHA, 303, "/login"},
		{"GET", "/import", 303, "/login"},
		{"GET", "/notes", 303, "/login"},
		{"GET", "/decks/00000000-0000-0000-0000-000000000000/export", 303, "/login"},
		{"GET", "/decks/export", 303, "/login"},
		{"GET", "/decks/export?shared=1", 303, "/login"},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			w := doRequest(handler, tt.method, tt.path, "", nil, "")
			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
			}
			if tt.wantLocation != "" && w.Header().Get("Location") != tt.wantLocation {
				t.Errorf("Location = %q, want %q", w.Header().Get("Location"), tt.wantLocation)
			}
		})
	}
}

func TestRoutes_ValidSession(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	tests := []struct {
		method, path string
		wantStatus   int
		wantLocation string
	}{
		{"GET", "/", 303, "/decks"},
		{"GET", "/login", 303, "/decks"},
		{"GET", "/signup", 303, "/decks"},
		{"GET", "/settings", 200, ""},
		{"GET", "/reset-password", 200, ""}, // no redirect-when-signed-in, unlike /login (#225)
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			w := doRequest(handler, tt.method, tt.path, "", cookie, "")
			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
			}
			if tt.wantLocation != "" && w.Header().Get("Location") != tt.wantLocation {
				t.Errorf("Location = %q, want %q", w.Header().Get("Location"), tt.wantLocation)
			}
		})
	}
}

func TestRoutes_ExpiredSession(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")

	if _, err := tx.Exec(context.Background(),
		`UPDATE sessions SET expires_at = now() - interval '1 hour'`,
	); err != nil {
		t.Fatalf("expire session: %v", err)
	}

	tests := []struct {
		method, path string
		wantStatus   int
		wantLocation string
	}{
		{"GET", "/", 303, "/login"},
		{"GET", "/login", 200, ""},
		{"GET", "/signup", 200, ""},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			w := doRequest(handler, tt.method, tt.path, "", cookie, "")
			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
			}
			if tt.wantLocation != "" && w.Header().Get("Location") != tt.wantLocation {
				t.Errorf("Location = %q, want %q", w.Header().Get("Location"), tt.wantLocation)
			}
		})
	}
}

func TestLogout_ValidSessionDeletesRow(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	email := testEmail()
	cookie := loginCookie(t, tx, a, email, "correct-horse-battery")

	w := doRequest(handler, "POST", "/logout", "", cookie, "http://example.com")
	if w.Code != 303 {
		t.Fatalf("status = %d, want 303", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != "/login" {
		t.Errorf("Location = %q, want /login", loc)
	}
	var userID string
	if err := tx.QueryRow(context.Background(), `SELECT id FROM users WHERE email = $1`, email).Scan(&userID); err != nil {
		t.Fatalf("lookup user: %v", err)
	}
	if n := countRows(t, tx, `SELECT count(*) FROM sessions WHERE user_id = $1`, userID); n != 0 {
		t.Errorf("session row count = %d, want 0", n)
	}
}

func TestLogout_NoSession(t *testing.T) {
	tx := beginTx(t)
	handler, _ := newTestHandler(t, tx, auth.Config{})

	w := doRequest(handler, "POST", "/logout", "", nil, "http://example.com")
	if w.Code != 303 {
		t.Fatalf("status = %d, want 303", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != "/login" {
		t.Errorf("Location = %q, want /login", loc)
	}
}

// signUpAs creates an account with its own display name and returns its cookie and email.
func signUpAs(t *testing.T, a *auth.Service, name string) (*http.Cookie, string) {
	t.Helper()
	email := testEmail()
	_, token, err := a.Signup(context.Background(), name, email, testPassword, name)
	if err != nil {
		t.Fatalf("Signup %s: %v", name, err)
	}
	return &http.Cookie{Name: auth.CookieName, Value: token}, email
}

const testPassword = "correct-horse-battery"

func loginBody(email, password string) string {
	return url.Values{"email": {email}, "password": {password}}.Encode()
}

// sessionCookieIn returns the last session cookie the response sets, which is the one a browser
// keeps, or nil.
func sessionCookieIn(w *httptest.ResponseRecorder) *http.Cookie {
	var last *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == auth.CookieName {
			last = c
		}
	}
	return last
}

// actsAs reports whether cookie is a live session for the account with that display name.
func actsAs(handler http.Handler, cookie *http.Cookie, name string) bool {
	w := doRequest(handler, "GET", "/settings", "", cookie, "")
	return w.Code == http.StatusOK && strings.Contains(w.Body.String(), `value="`+name+`"`)
}

func TestLogin_WithLiveCookieActsAsNewAccount(t *testing.T) {
	handler, a := newTestHandler(t, beginTx(t), auth.Config{})
	cookieA, _ := signUpAs(t, a, "Account A")
	_, emailB := signUpAs(t, a, "Account B")

	w := doRequest(handler, "POST", "/login", loginBody(emailB, testPassword), cookieA, "http://example.com")
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/decks" {
		t.Fatalf("status = %d to %q, want 303 to /decks", w.Code, w.Header().Get("Location"))
	}
	if !actsAs(handler, sessionCookieIn(w), "Account B") {
		t.Error("the new cookie should act as Account B")
	}
}

func TestLogin_FailureKeepsLiveSession(t *testing.T) {
	handler, a := newTestHandler(t, beginTx(t), auth.Config{})
	cookieA, _ := signUpAs(t, a, "Account A")
	_, emailB := signUpAs(t, a, "Account B")

	w := doRequest(handler, "POST", "/login", loginBody(emailB, "wrong-password"), cookieA, "http://example.com")
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
	if c := sessionCookieIn(w); c != nil {
		t.Errorf("a failed login set a session cookie: %v", c)
	}
	if !actsAs(handler, cookieA, "Account A") {
		t.Error("Account A's session should still work")
	}
}

func TestLogin_DeadCookieIsReplaced(t *testing.T) {
	handler, a := newTestHandler(t, beginTx(t), auth.Config{})
	_, email := signUpAs(t, a, "Account A")

	dead := &http.Cookie{Name: auth.CookieName, Value: "not-a-live-token"}
	w := doRequest(handler, "POST", "/login", loginBody(email, testPassword), dead, "http://example.com")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", w.Code)
	}
	if !actsAs(handler, sessionCookieIn(w), "Account A") {
		t.Error("the last session cookie in the response should be the new, live one")
	}
}

func TestLogout_OtherBrowserStaysSignedIn(t *testing.T) {
	handler, a := newTestHandler(t, beginTx(t), auth.Config{})
	first, email := signUpAs(t, a, "Account A")
	w := doRequest(handler, "POST", "/login", loginBody(email, testPassword), nil, "http://example.com")
	second := sessionCookieIn(w)

	if w := doRequest(handler, "POST", "/logout", "", first, "http://example.com"); w.Code != http.StatusSeeOther {
		t.Fatalf("logout status = %d, want 303", w.Code)
	}
	if actsAs(handler, first, "Account A") {
		t.Error("the signed-out session still works")
	}
	if !actsAs(handler, second, "Account A") {
		t.Error("the other browser's session should still work")
	}
}

func TestLoginPage_LoggedOut(t *testing.T) {
	handler, _ := newTestHandler(t, beginTx(t), auth.Config{})
	for _, path := range []string{"/login", "/login?add=1"} {
		w := doRequest(handler, "GET", path, "", nil, "")
		body := w.Body.String()
		if w.Code != http.StatusOK || !strings.Contains(body, "<h1>Log in</h1>") || !strings.Contains(body, `href="/signup"`) {
			t.Errorf("GET %s = %d, want 200 with the plain login form and the sign-up link", path, w.Code)
		}
	}
}

func TestPostWithoutOrigin_403(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	email := testEmail()
	cookie := loginCookie(t, tx, a, email, "correct-horse-battery")

	tests := []struct {
		name, path, body string
		cookie           *http.Cookie
	}{
		{"login", "/login", "email=" + email + "&password=correct-horse-battery", nil},
		{"signup", "/signup", "email=new-" + email + "&password=correct-horse-battery&display_name=New", nil},
		{"logout", "/logout", "", cookie},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := doRequest(handler, "POST", tt.path, tt.body, tt.cookie, "")
			if w.Code != 403 {
				t.Errorf("status = %d, want 403", w.Code)
			}
		})
	}

	if n := countRows(t, tx, `SELECT count(*) FROM users WHERE lower(email) LIKE 'new-%'`); n != 0 {
		t.Error("no new user should have been created")
	}
}

func TestPostWithForeignOrigin_403(t *testing.T) {
	tx := beginTx(t)
	handler, _ := newTestHandler(t, tx, auth.Config{})
	email := testEmail()

	w := doRequest(handler, "POST", "/signup",
		"email="+email+"&password=correct-horse-battery&display_name=New",
		nil, "http://evil.com")
	if w.Code != 403 {
		t.Errorf("status = %d, want 403", w.Code)
	}
	if n := countRows(t, tx, `SELECT count(*) FROM users WHERE lower(email) = lower($1)`, email); n != 0 {
		t.Error("no user should have been created")
	}
}

// TestPostWithForeignOrigin_403_IsLogged pins the requestLog/securityHeaders/a.Middleware wrap
// order (§3.1 of docs/plans/210-error-logging.md): requestLog must wrap OUTSIDE a.Middleware, so
// a CSRF rejection still produces a "request" log line, not just the "csrf rejected" one. If
// requestLog is ever moved inside a.Middleware, the "request" line disappears and this fails.
func TestPostWithForeignOrigin_403_IsLogged(t *testing.T) {
	tx := beginTx(t)
	handler, _ := newTestHandler(t, tx, auth.Config{})
	email := testEmail()

	buf := captureLogs(t)

	w := doRequest(handler, "POST", "/signup",
		"email="+email+"&password=correct-horse-battery&display_name=New",
		nil, "http://evil.com")
	if w.Code != 403 {
		t.Fatalf("status = %d, want 403", w.Code)
	}

	logged := buf.String()
	if !strings.Contains(logged, "csrf rejected") {
		t.Errorf("expected a csrf rejected log line, got: %s", logged)
	}
	if !strings.Contains(logged, "msg=request") || !strings.Contains(logged, "status=403") {
		t.Errorf("expected a request log line with status=403, got: %s", logged)
	}
}

func TestSignupMode_ClosedBlocksGetAndPost(t *testing.T) {
	tx := beginTx(t)
	handler, _ := newTestHandler(t, tx, auth.Config{SignupMode: "closed"})
	email := testEmail()

	if w := doRequest(handler, "GET", "/signup", "", nil, ""); w.Code != 404 {
		t.Errorf("GET /signup status = %d, want 404", w.Code)
	}

	w := doRequest(handler, "POST", "/signup",
		"email="+email+"&password=correct-horse-battery&display_name=New",
		nil, "http://example.com")
	if w.Code != 403 {
		t.Errorf("POST /signup status = %d, want 403", w.Code)
	}
	if n := countRows(t, tx, `SELECT count(*) FROM users WHERE lower(email) = lower($1)`, email); n != 0 {
		t.Error("no user should have been created")
	}
}

func TestSignupMode_OpenExplicitUnaffected(t *testing.T) {
	tx := beginTx(t)
	handler, _ := newTestHandler(t, tx, auth.Config{SignupMode: "open"})
	if w := doRequest(handler, "GET", "/signup", "", nil, ""); w.Code != 200 {
		t.Errorf("GET /signup status = %d, want 200", w.Code)
	}
}

func TestLoginRateLimited(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	email := testEmail()
	if _, _, err := a.Signup(context.Background(), "1.1.1.1", email, "correct-horse-battery", "Test"); err != nil {
		t.Fatalf("Signup fixture: %v", err)
	}

	body := "email=" + email + "&password=wrong-password"
	var last *httptest.ResponseRecorder
	for i := 0; i < 6; i++ {
		last = doRequest(handler, "POST", "/login", body, nil, "http://example.com")
	}
	if last.Code != 429 {
		t.Fatalf("6th attempt status = %d, want 429", last.Code)
	}
	if last.Header().Get("Retry-After") == "" {
		t.Error("Retry-After header should be set")
	}
}

func TestSignupRateLimited(t *testing.T) {
	tx := beginTx(t)
	handler, _ := newTestHandler(t, tx, auth.Config{})

	var last *httptest.ResponseRecorder
	for i := 0; i < 6; i++ {
		body := fmt.Sprintf("email=%s&password=correct-horse-battery&display_name=Test", testEmail())
		last = doRequest(handler, "POST", "/signup", body, nil, "http://example.com")
	}
	if last.Code != 429 {
		t.Fatalf("6th attempt status = %d, want 429", last.Code)
	}
}

// TestSignupRateLimit_PerForwardedClient proves the actual bug (#211) is fixed: behind a
// trusted proxy, distinct clients (distinguished by X-Forwarded-For) get distinct signup rate
// limit buckets instead of collapsing into one instance-wide bucket keyed on the proxy's own
// RemoteAddr. Contrast with TestSignupRateLimited, which keeps asserting the 429 for the
// shared-RemoteAddr (no trusted proxy) case.
func TestSignupRateLimit_PerForwardedClient(t *testing.T) {
	tx := beginTx(t)
	a, err := auth.New(tx, auth.Config{})
	if err != nil {
		t.Fatalf("auth.New: %v", err)
	}
	pages, err := parseTemplates()
	if err != nil {
		t.Fatalf("parseTemplates: %v", err)
	}
	trusted, err := parseTrustedProxies("10.0.0.0/8")
	if err != nil {
		t.Fatalf("parseTrustedProxies: %v", err)
	}
	mux := http.NewServeMux()
	registerAuthRoutes(mux, a, pages, trusted)
	handler := a.Middleware(mux)

	for i := 1; i <= 6; i++ {
		body := fmt.Sprintf("email=%s&password=correct-horse-battery&display_name=Test", testEmail())
		r := httptest.NewRequest("POST", "/signup", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", "http://example.com")
		r.Host = "example.com"
		r.RemoteAddr = "10.0.0.5:5555"
		r.Header.Set("X-Forwarded-For", fmt.Sprintf("203.0.113.%d", i))

		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != 303 {
			t.Fatalf("attempt %d: status = %d, want 303 (buckets still collapsed?)", i, w.Code)
		}
	}
}

func TestLoginRateLimited_CaseInsensitiveEmail(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	email := testEmail()
	if _, _, err := a.Signup(context.Background(), "1.1.1.1", email, "correct-horse-battery", "Test"); err != nil {
		t.Fatalf("Signup fixture: %v", err)
	}

	// Casing the email differently on every attempt must not reset the per-email limiter --
	// otherwise an attacker rotates case to get a fresh budget per variant.
	var last *httptest.ResponseRecorder
	for i := 0; i < 6; i++ {
		variant := email
		if i%2 == 0 {
			variant = strings.ToUpper(email)
		}
		last = doRequest(handler, "POST", "/login", "email="+variant+"&password=wrong-password", nil, "http://example.com")
	}
	if last.Code != 429 {
		t.Fatalf("6th attempt (case-varied) status = %d, want 429", last.Code)
	}
}

func TestSignupSetsCookieAndLandsHome(t *testing.T) {
	tx := beginTx(t)
	handler, _ := newTestHandler(t, tx, auth.Config{})
	email := testEmail()

	w := doRequest(handler, "POST", "/signup",
		"email="+email+"&password=correct-horse-battery&display_name=New User",
		nil, "http://example.com")
	if w.Code != 303 {
		t.Fatalf("status = %d, want 303", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != "/decks" {
		t.Errorf("Location = %q, want /decks", loc)
	}
	resp := w.Result()
	if len(resp.Cookies()) != 1 {
		t.Fatalf("len(cookies) = %d, want 1", len(resp.Cookies()))
	}
	c := resp.Cookies()[0]
	if c.Name != auth.CookieName || !c.Secure || !c.HttpOnly {
		t.Errorf("cookie = %+v, want __Host- session attributes", c)
	}
}

// mintResetLink signs up an account and issues it an operator reset link, returning the raw token
// -- what cmd/reset-password prints, minus the base URL.
func mintResetLink(t *testing.T, tx pgx.Tx, a *auth.Service) string {
	t.Helper()
	email := testEmail()
	loginCookie(t, tx, a, email, "correct-horse-battery")
	_, raw, err := a.CreatePasswordReset(context.Background(), email)
	if err != nil {
		t.Fatalf("CreatePasswordReset: %v", err)
	}
	return raw
}

func resetBody(token, newPassword, confirm string) string {
	return "token=" + token + "&new_password=" + newPassword + "&confirm_password=" + confirm
}

func TestGetResetPassword_ValidToken(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	raw := mintResetLink(t, tx, a)

	w := doRequest(handler, "GET", "/reset-password?token="+raw, "", nil, "")
	if w.Code != 200 {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if want := `name="token" value="` + raw + `"`; !strings.Contains(w.Body.String(), want) {
		t.Errorf("body should carry the token in the hidden form input %q", want)
	}
}

func TestGetResetPassword_InvalidOrMissingToken(t *testing.T) {
	tx := beginTx(t)
	handler, _ := newTestHandler(t, tx, auth.Config{})

	for _, path := range []string{"/reset-password", "/reset-password?token=not-a-real-reset-token"} {
		t.Run(path, func(t *testing.T) {
			w := doRequest(handler, "GET", path, "", nil, "")
			if w.Code != 200 {
				t.Errorf("status = %d, want 200", w.Code)
			}
			body := w.Body.String()
			if !strings.Contains(body, "invalid, expired, or has already been used") {
				t.Error("body should explain the link is unusable")
			}
			if strings.Contains(body, `action="/reset-password"`) {
				t.Error("body should not render the set-password form")
			}
		})
	}
}

// Proves the peek/consume split: a link preview or prefetch GETs the page, and must not burn it.
func TestGetResetPassword_DoesNotConsume(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	raw := mintResetLink(t, tx, a)

	for i := 0; i < 2; i++ {
		if w := doRequest(handler, "GET", "/reset-password?token="+raw, "", nil, ""); w.Code != 200 {
			t.Fatalf("GET %d status = %d, want 200", i+1, w.Code)
		}
	}
	w := doRequest(handler, "POST", "/reset-password",
		resetBody(raw, "brand-new-password", "brand-new-password"), nil, "http://example.com")
	if w.Code != 303 {
		t.Fatalf("POST after two GETs status = %d, want 303", w.Code)
	}
}

func TestPostResetPassword_Success(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	raw := mintResetLink(t, tx, a)

	w := doRequest(handler, "POST", "/reset-password",
		resetBody(raw, "brand-new-password", "brand-new-password"), nil, "http://example.com")
	if w.Code != 303 {
		t.Fatalf("status = %d, want 303", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != "/decks" {
		t.Errorf("Location = %q, want /decks", loc)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != auth.CookieName {
		t.Fatalf("cookies = %+v, want one %s cookie", cookies, auth.CookieName)
	}

	if w := doRequest(handler, "GET", "/decks", "", cookies[0], ""); w.Code != 200 {
		t.Errorf("GET /decks with the reset's session cookie status = %d, want 200", w.Code)
	}
}

func TestPostResetPassword_ConfirmMismatch(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	raw := mintResetLink(t, tx, a)

	w := doRequest(handler, "POST", "/reset-password",
		resetBody(raw, "brand-new-password", "different-password"), nil, "http://example.com")
	if w.Code != 400 {
		t.Fatalf("status = %d, want 400", w.Code)
	}
	if !strings.Contains(w.Body.String(), "Passwords do not match") {
		t.Error("body should say the passwords do not match")
	}
	if ok, err := a.PasswordResetValid(context.Background(), raw); err != nil || !ok {
		t.Errorf("a confirm mismatch must not consume the link: PasswordResetValid = %v, %v", ok, err)
	}
}

func TestPostResetPassword_UsedToken(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	raw := mintResetLink(t, tx, a)

	if w := doRequest(handler, "POST", "/reset-password",
		resetBody(raw, "brand-new-password", "brand-new-password"), nil, "http://example.com"); w.Code != 303 {
		t.Fatalf("first POST status = %d, want 303", w.Code)
	}
	w := doRequest(handler, "POST", "/reset-password",
		resetBody(raw, "another-new-password", "another-new-password"), nil, "http://example.com")
	if w.Code != 400 {
		t.Fatalf("second POST status = %d, want 400", w.Code)
	}
	if !strings.Contains(w.Body.String(), "invalid, expired, or already used") {
		t.Error("body should carry the invalid-link message")
	}
}

// The route is public but state-changing, so it inherits the central CSRF Origin check and must
// never be exempted from it.
func TestPostResetPassword_MissingOrigin(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	raw := mintResetLink(t, tx, a)

	w := doRequest(handler, "POST", "/reset-password",
		resetBody(raw, "brand-new-password", "brand-new-password"), nil, "")
	if w.Code != 403 {
		t.Fatalf("status = %d, want 403", w.Code)
	}
	if ok, err := a.PasswordResetValid(context.Background(), raw); err != nil || !ok {
		t.Errorf("a rejected request must not consume the link: PasswordResetValid = %v, %v", ok, err)
	}
}

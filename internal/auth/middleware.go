package auth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/db"
)

type ctxKey struct{}

// UserFromContext returns the authenticated user, if any.
func UserFromContext(ctx context.Context) (db.User, bool) {
	u, ok := ctx.Value(ctxKey{}).(db.User)
	return u, ok
}

type lockedKey struct{}

// Locked reports whether the request carries a live session that is locked (#180). UserFromContext is false
// for one, so every handler treats it as signed out.
func Locked(ctx context.Context) bool {
	locked, _ := ctx.Value(lockedKey{}).(bool)
	return locked
}

// Middleware enforces the Origin check on state-changing requests and populates the session for
// every request. Wrapping is central and unconditional (architecture.md §12) -- a new route
// cannot ship without it.
func (s *Service) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isStateChanging(r.Method) && !s.checkOrigin(r) {
			slog.Warn("csrf rejected", "method", r.Method, "path", r.URL.Path, "origin", r.Header.Get("Origin"), "host", r.Host)
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}

		cookie, err := r.Cookie(CookieName)
		if err != nil {
			next.ServeHTTP(w, r)
			return
		}

		ctx := r.Context()
		row, err := s.q.GetSessionUser(ctx, hashToken(cookie.Value))
		if err != nil {
			if !errors.Is(err, pgx.ErrNoRows) {
				slog.Error("session lookup failed", "method", r.Method, "path", r.URL.Path, "error", err)
				http.Error(w, "internal server error", http.StatusInternalServerError)
				return
			}
			// The cookie is left alone: another tab may have replaced it since this request was sent
			// (#179), and clearing it would sign that tab's accounts out. A dead one does no harm.
			next.ServeHTTP(w, r)
			return
		}

		if row.LockedAt.Valid {
			// No user, and no renewal: after it expires, the account needs a full login.
			next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, lockedKey{}, true)))
			return
		}

		ctx = context.WithValue(ctx, ctxKey{}, row.User)

		// Only on a GET: the answer to a slow upload could arrive after a switch in another tab and put
		// the browser back on this account (#179).
		if r.Method == http.MethodGet && time.Until(row.ExpiresAt.Time) < RenewThreshold {
			newExpiry := time.Now().Add(SessionLifetime)
			err := s.q.RenewSession(ctx, db.RenewSessionParams{
				ID:        hashToken(cookie.Value),
				ExpiresAt: pgtype.Timestamptz{Time: newExpiry, Valid: true},
			})
			// Sliding renewal is cosmetic: the session the caller presented is still valid
			// until its existing expires_at either way. A transient failure on this UPDATE
			// (lock contention from a duplicate request, a statement timeout) should not
			// fail an otherwise-successful authenticated request -- log and continue without
			// the refreshed cookie rather than returning 500.
			if err != nil {
				slog.Warn("session renewal failed", "error", err)
			} else {
				SetSessionCookie(w, cookie.Value)
			}
		}

		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequireUser rejects unauthenticated requests with a 303 to /login. This is a form-based HTML
// app, not a JSON API, so every route wrapped in RequireUser -- GET or POST alike -- sends an
// unauthenticated caller to the login page rather than a bare 401. A locked session goes to the lock
// screen instead (#180).
func RequireUser(next http.Handler) http.Handler {
	return RequireSession(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := UserFromContext(r.Context()); ok {
			next.ServeHTTP(w, r)
			return
		}
		if r.Header.Get("HX-Request") != "" {
			// htmx would follow a redirect and put the lock screen inside this page.
			w.Header().Set("HX-Redirect", "/lock")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		http.Redirect(w, r, "/lock", http.StatusSeeOther)
	}))
}

// RequireSession is RequireUser for the routes that also work while the browser is locked.
func RequireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := UserFromContext(r.Context()); !ok && !Locked(r.Context()) {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isStateChanging(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	default:
		return true
	}
}

func (s *Service) checkOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	parsed, err := url.Parse(origin)
	if err != nil {
		return false
	}

	if s.origins != nil {
		for _, o := range s.origins {
			if strings.EqualFold(parsed.Scheme, o.Scheme) && strings.EqualFold(parsed.Host, o.Host) {
				return true
			}
		}
		return false
	}
	return strings.EqualFold(parsed.Host, r.Host)
}

// sessionCookie is the single definition of the session cookie's attributes. Secure, Path=/ and
// the absence of Domain are the three things the __Host- prefix requires the browser to enforce
// (architecture.md §12) -- having one constructor is what stops the set and clear paths from
// drifting apart on any of them.
func sessionCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     CookieName,
		Value:    value,
		Path:     "/",
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
	}
}

// SetSessionCookie writes the __Host- session cookie with token as its value.
func SetSessionCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, sessionCookie(token, int(SessionLifetime.Seconds())))
}

// ClearSessionCookie removes the session cookie.
func ClearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, sessionCookie("", -1))
}

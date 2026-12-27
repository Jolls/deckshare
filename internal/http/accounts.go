package http

import (
	"errors"
	"html/template"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/auth"
)

// registerAccountRoutes wires the account switcher (#179): the accounts signed in on this browser,
// and moving between them without a password. Everything that writes is a POST, so auth.Middleware's
// Origin check covers it: a switch by GET would let any link change who the next review counts for.
func registerAccountRoutes(mux *http.ServeMux, a *auth.Service, fragments map[string]*template.Template) {
	// htmx fragment, fetched when the header menu first opens.
	mux.Handle("GET /accounts/menu", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		members, err := a.SetMembers(r.Context(), sessionToken(r))
		if err != nil {
			serverError(w, r, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		renderFragment(w, fragments["accounts_menu"], http.StatusOK, "accounts_menu", map[string]any{"Members": members})
	})))

	mux.Handle("POST /accounts/switch", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target, ok := formUserID(w, r)
		if !ok {
			return
		}
		token, err := a.SwitchUser(r.Context(), sessionToken(r), target)
		if errors.Is(err, auth.ErrNotInSet) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if err != nil {
			serverError(w, r, err)
			return
		}
		auth.SetSessionCookie(w, token)
		http.Redirect(w, r, "/decks", http.StatusSeeOther)
	})))

	mux.Handle("POST /accounts/remove", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target, ok := formUserID(w, r)
		if !ok {
			return
		}
		// A page from before a switch can offer to remove the account that is active now.
		if user, _ := auth.UserFromContext(r.Context()); target == user.ID {
			logout(w, r, a)
			return
		}
		if err := a.RemoveMember(r.Context(), sessionToken(r), target); err != nil {
			serverError(w, r, err)
			return
		}
		http.Redirect(w, r, "/decks", http.StatusSeeOther)
	})))

	mux.Handle("POST /logout", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		logout(w, r, a)
	})))

	mux.Handle("POST /logout/all", auth.RequireSession(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := a.LogoutSet(r.Context(), sessionToken(r)); err != nil {
			serverError(w, r, err)
			return
		}
		auth.ClearSessionCookie(w)
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	})))
}

// logout signs the active account out. The browser moves to its most recently used other account, or
// to the login page if there is none. If only locked accounts are left, /decks sends it on to the lock
// screen.
func logout(w http.ResponseWriter, r *http.Request, a *auth.Service) {
	token, err := a.Logout(r.Context(), sessionToken(r))
	if err != nil {
		serverError(w, r, err)
		return
	}
	if token == "" {
		auth.ClearSessionCookie(w)
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	auth.SetSessionCookie(w, token)
	http.Redirect(w, r, "/decks", http.StatusSeeOther)
}

// sessionToken is the raw session token from the request's cookie, or "".
func sessionToken(r *http.Request) string {
	cookie, err := r.Cookie(auth.CookieName)
	if err != nil {
		return ""
	}
	return cookie.Value
}

// formUserID parses the user_id form field, writing a 400 and reporting false if it is malformed.
func formUserID(w http.ResponseWriter, r *http.Request) (pgtype.UUID, bool) {
	var id pgtype.UUID
	if !parseForm(w, r) {
		return id, false
	}
	if err := id.Scan(r.PostForm.Get("user_id")); err != nil {
		badRequest(w)
		return id, false
	}
	return id, true
}

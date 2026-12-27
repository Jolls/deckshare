package http

import (
	"errors"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Jolls/deckshare/internal/auth"
)

// lockTile is one account on the lock screen. It has no email: anyone at the keyboard can see it.
type lockTile struct{ ID, Name, Initials string }

// registerLockRoutes wires the browser lock (#180). auth.Middleware makes it hold everywhere else: a locked
// session has no user.
func registerLockRoutes(mux *http.ServeMux, a *auth.Service, pages map[string]*template.Template, trusted proxySet) {
	// Shows the locked accounts, with openID's password field open.
	renderLock := func(w http.ResponseWriter, r *http.Request, status int, errMsg, openID string) {
		members, err := a.SetMembers(r.Context(), sessionToken(r))
		if err != nil {
			serverError(w, r, err)
			return
		}
		var tiles []lockTile
		// lock names this lock to the other tabs (lock.js). It is empty if the active account is not locked.
		var lock string
		for _, m := range members {
			if !m.LockedAt.Valid {
				continue
			}
			tiles = append(tiles, lockTile{ID: m.ID.String(), Name: m.DisplayName, Initials: initials(m.DisplayName)})
			if m.Active {
				lock = strconv.FormatInt(m.LockedAt.Time.UnixMicro(), 10)
			}
		}
		if len(tiles) == 0 {
			http.Redirect(w, r, "/decks", http.StatusSeeOther)
			return
		}
		if len(tiles) == 1 {
			openID = tiles[0].ID
		}
		w.Header().Set("Cache-Control", "no-store")
		render(w, pages["lock"], status, map[string]any{"Tiles": tiles, "Open": openID, "Lock": lock, "Error": errMsg})
	}

	mux.Handle("GET /lock", auth.RequireSession(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renderLock(w, r, http.StatusOK, "", "")
	})))

	mux.Handle("POST /lock", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := a.Lock(r.Context(), sessionToken(r)); err != nil {
			serverError(w, r, err)
			return
		}
		http.Redirect(w, r, "/lock", http.StatusSeeOther)
	})))

	mux.Handle("POST /lock/unlock", auth.RequireSession(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target, ok := formUserID(w, r)
		if !ok {
			return
		}
		token, err := a.Unlock(r.Context(), trusted.clientIP(r), sessionToken(r), target, r.PostForm.Get("password"))
		if err != nil {
			status, msg, retryAfter, ok := classifyFormError(err, func(e error) (int, string, bool) {
				if errors.Is(e, auth.ErrInvalidCredentials) {
					return http.StatusUnauthorized, "That didn't work. Check your password and try again.", true
				}
				return 0, "", false
			})
			if !ok {
				serverError(w, r, err)
				return
			}
			if retryAfter != "" {
				w.Header().Set("Retry-After", retryAfter)
			}
			renderLock(w, r, status, msg, target.String())
			return
		}
		auth.SetSessionCookie(w, token)
		http.Redirect(w, r, "/decks", http.StatusSeeOther)
	})))
}

// initials is the first letter of a name's first and last word, or of its only word.
func initials(name string) string {
	words := strings.Fields(name)
	if len(words) > 2 {
		words = []string{words[0], words[len(words)-1]}
	}
	var out strings.Builder
	for _, word := range words {
		first, _ := utf8.DecodeRuneInString(word)
		out.WriteRune(first)
	}
	return strings.ToUpper(out.String())
}

package http

import (
	"encoding/json"
	"html/template"
	"io"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/auth"
)

// refuseOtherAccount refuses a POST whose ?u= names an account other than the session's (#178, #358).
// The session cookie is browser-wide, so the active account can change under an open page; without
// this, what was filled in or graded there would be saved into the wrong account -- for grades,
// silent and unrecoverable (CLAUDE.md §2.5). A browser submitting a form gets a page that says so, a
// script gets sessionChangedJSON.
func refuseOtherAccount(pages map[string]*template.Template, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if r.Method != http.MethodPost || !ok || actingUserMatches(r, user.ID) {
			next.ServeHTTP(w, r)
			return
		}
		// Answering a big upload before it is in resets the connection, and the browser shows that
		// instead of the page. An error changes nothing: the answer is a refusal either way.
		_, _ = io.Copy(io.Discard, http.MaxBytesReader(w, r.Body, maxUploadBytes))
		if r.Header.Get("HX-Request") == "" && strings.Contains(r.Header.Get("Accept"), "text/html") {
			render(w, pages["switched_account"], http.StatusConflict, map[string]any{"User": user})
			return
		}
		sessionChangedJSON(w)
	})
}

// sessionChangedJSON tells the reviewer that its ?u= names an account other than the session's.
// 409 rather than 403: nothing about the request is unauthorised, it is stale, and review.js must
// not retry it.
func sessionChangedJSON(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusConflict)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": "session_changed"})
}

// actingUserMatches reports whether the optional ?u= query parameter names the session user. The
// forms that must work from a stale page (sign in, sign out, switch) leave it out, so absent is a
// match. An unparseable value is a mismatch, not a 400: this is a rejection-only staleness check and
// one failure mode is enough.
func actingUserMatches(r *http.Request, userID pgtype.UUID) bool {
	raw := r.URL.Query().Get("u")
	if raw == "" {
		return true
	}
	var claimed pgtype.UUID
	if err := claimed.Scan(raw); err != nil {
		return false
	}
	return claimed.Valid && claimed.Bytes == userID.Bytes
}

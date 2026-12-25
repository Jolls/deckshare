package http

import (
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/auth"
	"github.com/Jolls/deckshare/internal/db"
)

// maxSearchChars and maxSearchWords bound each of GET /notes's text inputs: every word is another
// pass over every note the user can view. 100 one-letter words over 50,000 notes took seconds.
const (
	maxSearchChars = 200
	maxSearchWords = 10
)

// likeEscaper makes a search word literal inside a LIKE pattern.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// registerBrowseRoutes wires GET /notes (#227): every note in every deck the user can view, newest
// first, narrowed by text, tag and deck.
func registerBrowseRoutes(mux *http.ServeMux, store db.Beginner, pages map[string]*template.Template) {
	mux.Handle("GET /notes", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())
		params := r.URL.Query()
		query, tag := params.Get("q"), params.Get("tag")
		deckID, deckOK := optionalUUIDParam(params.Get("deck_id"))
		before, beforeOK := optionalUUIDParam(params.Get("before"))
		if !validSearchText(query) || !validSearchText(tag) || !deckOK || !beforeOK {
			badRequest(w)
			return
		}

		words, tags := strings.Fields(query), parseTags(tag)
		if len(words) > maxSearchWords || len(tags) > maxSearchWords {
			http.Error(w, fmt.Sprintf("search for at most %d words or tags at a time", maxSearchWords), http.StatusBadRequest)
			return
		}
		patterns := make([]string, len(words))
		for i, word := range words {
			patterns[i] = "%" + likeEscaper.Replace(word) + "%"
		}
		q := db.New(store)
		notes, err := q.SearchNotes(r.Context(), db.SearchNotesParams{
			UserID: user.ID, DeckID: deckID, BeforeID: before,
			Tags: tags, Patterns: patterns,
			LimitCount: notesPageSize + 1, // +1 to detect a next page without a second query
		})
		if err != nil {
			serverError(w, r, err)
			return
		}
		decks, err := q.ListDecksForUser(r.Context(), user.ID)
		if err != nil {
			serverError(w, r, err)
			return
		}

		var nextURL string
		if len(notes) > notesPageSize {
			notes = notes[:notesPageSize]
			params.Set("before", notes[len(notes)-1].ID.String())
			nextURL = "/notes?" + params.Encode()
		}
		render(w, pages["browse"], http.StatusOK, map[string]any{
			"User": user, "Notes": notes, "Decks": decks, "NextURL": nextURL,
			"Query": query, "Tag": tag, "DeckID": deckID, "MaxChars": maxSearchChars,
			"Filtered": query != "" || tag != "" || deckID.Valid || before.Valid,
		})
	})))
}

// optionalUUIDParam is parseUUIDParam for a param that may be absent: "" is ok and invalid (NULL).
func optionalUUIDParam(s string) (id pgtype.UUID, ok bool) {
	if s == "" {
		return pgtype.UUID{}, true
	}
	return parseUUIDParam(s)
}

// validSearchText rejects what Postgres would refuse as text, as well as anything over the limit.
func validSearchText(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsRune(s, 0) && utf8.RuneCountInString(s) <= maxSearchChars
}

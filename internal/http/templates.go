package http

import (
	"bytes"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"

	"github.com/Jolls/deckshare/internal/db"
	noterender "github.com/Jolls/deckshare/internal/render"
	"github.com/Jolls/deckshare/web"
)

// pagePartials lists extra template files a page needs beyond layout.html + <name>.html --
// "review" pulls in the hidden-card partial shared with the refill fragment (§0.12 of
// docs/plans/56-reviewer-batch-grading.md), so the two can never draw different markup for the
// same card shape.
var pagePartials = map[string][]string{
	"review":         {"templates/review_cards.html", "templates/flag_control.html", "templates/review_controls.html", "templates/back_to_deck.html"},
	"study":          {"templates/review_cards.html", "templates/flag_control.html", "templates/review_controls.html", "templates/back_to_decks.html"},
	"deck_edit":      {"templates/back_to_deck.html"},
	"access":         {"templates/messages.html", "templates/back_to_deck.html"},
	"progress":       {"templates/back_to_deck.html"},
	"stats":          {"templates/back_to_decks.html"},
	"browse":         {"templates/back_to_decks.html"},
	"release_notes":  {"templates/back_to_decks.html"},
	"flags":          {"templates/back_to_deck.html"},
	"login":          {"templates/messages.html"},
	"signup":         {"templates/messages.html"},
	"reset_password": {"templates/messages.html"},
	"lock":           {"templates/messages.html"},
	"settings":       {"templates/messages.html", "templates/back_to_decks.html"},
	"deck_new":       {"templates/messages.html", "templates/back_to_decks.html"},
	"import":         {"templates/messages.html", "templates/back_to_decks.html"},
	"import_ai":      {"templates/back_to_decks.html", "templates/no_note_types.html"},
	"note_form":      {"templates/no_note_types.html"},
	"not_found":      {"templates/back_to_decks.html"},

	"switched_account": {"templates/back_to_decks.html"},
}

// pageFuncs feed the layout/header chrome (version footer, what's-new bar) from package state, so
// no handler's view struct has to carry them (#266). listText is how lists of notes and cards show a field (#351).
var pageFuncs = template.FuncMap{
	"appVersion":   func() string { return appVersion },
	"showWhatsNew": showWhatsNew,
	"listText":     noterender.ListText,
}

func parseTemplates() (map[string]*template.Template, error) {
	pages := map[string]*template.Template{}
	for _, name := range []string{
		"login", "signup", "reset_password", "lock", "settings",
		"decks", "deck_new", "deck", "deck_edit", "access", "progress", "stats", "flags", "browse",
		"notetypes", "notetype_form", "note_form", "release_notes",
		"review", "study", "import", "import_ai",
		"not_found", "switched_account",
	} {
		files := append([]string{"templates/layout.html", "templates/header.html", "templates/" + name + ".html"}, pagePartials[name]...)
		t, err := template.New("").Funcs(pageFuncs).ParseFS(web.Templates, files...)
		if err != nil {
			return nil, fmt.Errorf("parse %s template: %w", name, err)
		}
		pages[name] = t
	}
	return pages, nil
}

// parseFragments parses templates that render standalone, without the layout -- htmx refill
// responses (internal/http/review.go).
func parseFragments() (map[string]*template.Template, error) {
	fragments := map[string]*template.Template{}
	for _, name := range []string{"review_cards", "note_preview", "flag_status", "accounts_menu"} {
		t, err := template.ParseFS(web.Templates, "templates/"+name+".html")
		if err != nil {
			return nil, fmt.Errorf("parse %s fragment: %w", name, err)
		}
		fragments[name] = t
	}
	return fragments, nil
}

// notFoundPage renders the styled 404 page for a page route. Same collapsed absent-or-invisible
// semantics as every other deck route (CLAUDE.md §9, docs/architecture.md §6): the caller cannot
// distinguish "does not exist" from "exists but you lack the flag".
//
// Which of the two 404s a handler calls follows one rule -- what the response body is for:
//
//   - Renders an HTML page the user browsed to  -> notFoundPage / handleQueryErrPage.
//   - Returns JSON, an asset, or an htmx fragment swapped into part of a page
//     -> the bare-text notFound / handleQueryErr in pathparam.go and respond.go.
//
// A full styled page swapped into a fragment container would be wrong, which is why
// note_preview.go, media.go, and /api/reviews/* deliberately keep the bare pair. Anything else
// on the bare pair is an oversight -- three page routes were missed on the first pass
// (docs/plans/182-deck-edit-permission-gating.md) precisely because there was no stated rule.
func notFoundPage(w http.ResponseWriter, pages map[string]*template.Template, user db.User) {
	render(w, pages["not_found"], http.StatusNotFound, map[string]any{"User": user})
}

func render(w http.ResponseWriter, t *template.Template, status int, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, "layout", data); err != nil {
		slog.Error("render template failed", "error", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

// renderFragment executes a standalone fragment template (no layout) -- htmx refill responses.
func renderFragment(w http.ResponseWriter, t *template.Template, status int, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, name, data); err != nil {
		slog.Error("render fragment failed", "error", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

package http

import (
	"context"
	"html/template"
	"net/http"
	"time"

	"github.com/Jolls/deckshare/internal/apkg"
	"github.com/Jolls/deckshare/internal/auth"
	"github.com/Jolls/deckshare/internal/db"
	"github.com/Jolls/deckshare/internal/media"
)

// importTimeout bounds the DB-holding portion of /import (the transaction, not the multipart
// parse or the in-memory apkg.Read) -- see docs/plans/213-timeouts.md Decision 4.
const importTimeout = 90 * time.Second

// maxUploadBytes bounds the raw multipart request body -- ahead of apkg.DefaultArchiveLimits,
// which bounds decompressed member bytes, not the compressed upload itself.
const maxUploadBytes = 550 << 20

// importSessionChanged is the 409 for an import form opened under another account (#179). Importing it
// into this one would be permanent if the package carries review history (CLAUDE.md §2.5).
const importSessionChanged = "You switched accounts after opening that page, so nothing was imported."

// registerImportRoutes wires GET/POST /import (docs/routes.md): upload a .apkg/.colpkg, synchronous
// read -> IR -> db (CLAUDE.md §9's Simplicity First -- no job queue for MVP), redirect to the
// resulting deck.
func registerImportRoutes(mux *http.ServeMux, store db.Beginner, pages map[string]*template.Template, blobs *media.Store, now func() time.Time, slots chan struct{}) {
	mux.Handle("GET /import", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())
		render(w, pages["import"], http.StatusOK, map[string]any{"User": user})
	})))

	mux.Handle("POST /import", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())

		r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes)
		if err := r.ParseMultipartForm(32 << 20); err != nil { //nolint:gosec // body size is already capped by the http.MaxBytesReader wrap above
			render(w, pages["import"], http.StatusBadRequest, map[string]any{
				"User": user, "Error": "Upload too large or malformed",
			})
			return
		}
		// Only once the upload is in: answering a big one early resets the connection, and the browser
		// shows that instead of this page.
		if !actingUserMatches(r, user.ID) {
			render(w, pages["import"], http.StatusConflict, map[string]any{
				"User": user, "Error": importSessionChanged + " To import into " + user.DisplayName + "'s account, choose the file again.",
			})
			return
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			render(w, pages["import"], http.StatusBadRequest, map[string]any{
				"User": user, "Error": "Choose a .apkg or .colpkg file to import",
			})
			return
		}
		defer func() { _ = file.Close() }()

		// The slot bounds the in-memory package, so it is taken only now that the upload is in:
		// a client trickling its body (the server sets no ReadTimeout, so big uploads can finish)
		// must not hold one of the few slots while it does (#214).
		release, ok := acquireSlot(w, slots)
		if !ok {
			return
		}
		defer release()

		col, err := apkg.Read(file, header.Size, apkg.DefaultArchiveLimits())
		if err != nil {
			render(w, pages["import"], http.StatusBadRequest, map[string]any{
				"User": user, "Error": "Could not read package: " + err.Error(),
			})
			return
		}

		importCtx, cancel := context.WithTimeout(r.Context(), importTimeout)
		defer cancel()
		importReq := r.WithContext(importCtx)

		tx, ok := startTx(w, importReq, store)
		if !ok {
			return
		}
		defer func() { _ = tx.Rollback(importCtx) }()

		result, err := apkg.Import(importCtx, tx, user.ID, col, now(), blobs)
		if err != nil {
			serverError(w, importReq, err)
			return
		}
		if !commitTx(w, importReq, tx) {
			return
		}

		http.Redirect(w, r, resultingDeckPath(result.Decks), http.StatusSeeOther)
	})))
}

// resultingDeckPath picks the deck /import redirects to: whichever deck this import's cards
// actually landed in (the largest ImportedDeck.CardCount), since a package's own Decks list
// doesn't say that -- Anki collections routinely carry an untouched "Default" deck alongside the
// one actually exported. Falls back to the deck list if nothing resolved (e.g. an empty package).
// On a tie, the first in decks wins, which after apkg.Import's deterministic ordering
// (dbwrite.go) means the deck with the lowest Anki deck id -- an accepted, documented tie-break
// rather than a chosen one.
func resultingDeckPath(decks []apkg.ImportedDeck) string {
	var best *apkg.ImportedDeck
	for i := range decks {
		if best == nil || decks[i].CardCount > best.CardCount {
			best = &decks[i]
		}
	}
	if best == nil || best.CardCount == 0 {
		return "/decks"
	}
	return "/decks/" + best.ID.String()
}

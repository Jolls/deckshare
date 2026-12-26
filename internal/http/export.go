package http

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Jolls/deckshare/internal/apkg"
	"github.com/Jolls/deckshare/internal/auth"
	"github.com/Jolls/deckshare/internal/db"
	"github.com/Jolls/deckshare/internal/media"
)

// exportTimeout bounds the DB-holding portion of /decks/{id}/export (the transaction, not the
// header write or buffer send) -- see docs/plans/213-timeouts.md Decision 4.
const exportTimeout = 60 * time.Second

// maxExportBytes caps the size of the generated package, and so of the temp file it is built in.
// Members are stored uncompressed, so staying under it also keeps the package under
// apkg.DefaultArchiveLimits().MaxTotalBytes on the way back in. The other two import limits (5,000
// members, 100 MiB per member) are not enforced here: they are DeckShare's own, and Anki has no
// reason to share them.
const maxExportBytes = 500 << 20

// downloadTimeout is how long a client has to download a package before the temp file is deleted. The
// largest package needs about 1.2 Mbit/s.
const downloadTimeout = time.Hour

var errExportTooLarge = errors.New("export exceeds maxExportBytes")

// cappedWriter passes writes on to w and refuses any that would take the total past max, so an
// oversize export fails inside apkg.Write instead of filling the disk.
type cappedWriter struct {
	ctx    context.Context // stops the export once nobody is waiting for it
	w      io.Writer
	n, max int64
}

func (c *cappedWriter) Write(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	if c.n+int64(len(p)) > c.max {
		return 0, errExportTooLarge
	}
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// registerExportRoutes wires GET /decks/{id}/export (docs/routes.md): one deck's content plus the
// CALLER's own progress on it, serialised db -> IR -> .apkg and sent as a download; and
// GET /decks/export, the same for every deck the caller owns (#84), or with ?shared=1 every deck they can
// view (#355). can_view, not can_edit_* -- exporting reads the deck, it does not change it.
// Authorisation is enforced inside apkg's queries (export.sql's deck_access joins, CLAUDE.md §9); no
// access surfaces here as a wrapped pgx.ErrNoRows and collapses to 404, the same as every other deck route.
func registerExportRoutes(mux *http.ServeMux, store db.Beginner, pages map[string]*template.Template, blobs *media.Store, now func() time.Time, slots chan struct{}) {
	downloads := make(chan struct{}, maxDownloads)
	mux.Handle("GET /decks/{id}/export", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())
		deckID, ok := pathUUID(r, "id")
		if !ok {
			notFoundPage(w, pages, user)
			return
		}
		endDownload, ok := acquireSlot(w, downloads)
		if !ok {
			return
		}
		defer endDownload()
		var pkg *packageFile
		withSlot(w, slots, func() {
			col, ok := readExport(w, r, store, pages, func(ctx context.Context, tx db.DBTX) (*apkg.IrCollection, error) {
				return apkg.Export(ctx, tx, deckID, user.ID, now(), blobs)
			})
			if ok {
				pkg = buildPackage(w, r, col, exportFilename(col.Decks[0].Name), maxExportBytes, "")
			}
		})
		sendPackage(w, r, pkg)
	})))

	mux.Handle("GET /decks/export", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())
		endDownload, ok := acquireSlot(w, downloads)
		if !ok {
			return
		}
		defer endDownload()
		export, name := apkg.ExportOwned, "all-decks.apkg"
		tooBigHint := " Export your decks one at a time from their own pages instead."
		if r.URL.Query().Get("shared") == "1" {
			export, name = apkg.ExportViewable, "all-decks-with-shared.apkg"
			tooBigHint = " Export all decks without the shared ones, or export decks one at a time from their own pages."
		}
		var pkg *packageFile
		withSlot(w, slots, func() {
			col, ok := readExport(w, r, store, pages, func(ctx context.Context, tx db.DBTX) (*apkg.IrCollection, error) {
				return export(ctx, tx, user.ID, now(), blobs)
			})
			if !ok {
				return
			}
			if len(col.Decks) == 0 { // the buttons are hidden, so only a typed or stale URL gets here
				http.Redirect(w, r, "/decks", http.StatusSeeOther)
				return
			}
			pkg = buildPackage(w, r, col, name, maxExportBytes, tooBigHint)
		})
		sendPackage(w, r, pkg)
	})))
}

// readExport runs export in one snapshot, writing the error response and reporting false if it fails.
// The snapshot ends here: apkg.Write reads the media files, which can be hundreds of MB, and must not
// hold a transaction open while it does.
func readExport(w http.ResponseWriter, r *http.Request, store db.Beginner, pages map[string]*template.Template,
	export func(context.Context, db.DBTX) (*apkg.IrCollection, error)) (*apkg.IrCollection, bool) {
	user, _ := auth.UserFromContext(r.Context())
	ctx, cancel := context.WithTimeout(r.Context(), exportTimeout)
	defer cancel()
	var col *apkg.IrCollection
	err := db.ReadSnapshot(ctx, store, func(tx db.DBTX) error {
		var err error
		col, err = export(ctx, tx)
		return err
	})
	var clash *apkg.MediaClashError
	if errors.As(err, &clash) {
		http.Error(w, fmt.Sprintf("Two of these decks use different files named %q, and one of them can't be renamed. Export those decks one at a time from their own pages instead.", clash.Name),
			http.StatusUnprocessableEntity)
		return nil, false
	}
	if handleQueryErrPage(w, r, pages, user, err) {
		return nil, false
	}
	for _, warning := range col.Warnings {
		slog.Warn("export", "path", r.URL.Path, "user_id", user.ID.String(), "warning", warning)
	}
	return col, true
}

// packageFile is a finished package in a temp file, ready to send.
type packageFile struct {
	*os.File
	name string
	size int64
}

func (p *packageFile) remove() {
	_ = p.Close()
	_ = os.Remove(p.Name())
}

// buildPackage writes col as a .apkg to a temp file, or answers 422 if it would be over maxBytes, with
// tooBigHint added to the message. It returns nil once it has answered with an error. A temp file rather
// than straight into w: a Write failure partway through would otherwise land after the 200 and the
// Content-Disposition, leaving the browser a truncated .apkg it believes is complete.
func buildPackage(w http.ResponseWriter, r *http.Request, col *apkg.IrCollection, name string, maxBytes int64, tooBigHint string) *packageFile {
	f, err := os.CreateTemp("", "deckshare-export-*")
	if err != nil {
		serverError(w, r, fmt.Errorf("create export file: %w", err))
		return nil
	}
	// The open file outlives its name, so nothing is left behind if the server stops mid-download.
	// Windows refuses this; there, remove deletes it.
	_ = os.Remove(f.Name())
	pkg := &packageFile{File: f, name: name}
	done := false
	defer func() {
		if !done {
			pkg.remove()
		}
	}()

	out := cappedWriter{ctx: r.Context(), w: f, max: maxBytes}
	if err := apkg.Write(col, &out); err != nil {
		if errors.Is(err, errExportTooLarge) {
			user, _ := auth.UserFromContext(r.Context())
			slog.Warn("export over size ceiling", "path", r.URL.Path, "user_id", user.ID.String(), "limit_bytes", maxBytes)
			http.Error(w, fmt.Sprintf("Too big to export: with its images and audio the file would be over the %d MB limit.", maxBytes>>20)+tooBigHint,
				http.StatusUnprocessableEntity)
			return nil
		}
		serverError(w, r, err)
		return nil
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		serverError(w, r, fmt.Errorf("rewind export file: %w", err))
		return nil
	}
	pkg.size = out.n
	done = true
	return pkg
}

// sendPackage sends pkg as a download and deletes it. Nil means the request was already answered. Call it
// without a slot: a client that reads slowly would hold one of the few there are for as long as it takes.
func sendPackage(w http.ResponseWriter, r *http.Request, pkg *packageFile) {
	if pkg == nil {
		return
	}
	defer pkg.remove()
	if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(downloadTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		serverError(w, r, fmt.Errorf("set download deadline: %w", err))
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+pkg.name+`"`)
	w.Header().Set("Content-Length", strconv.FormatInt(pkg.size, 10))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, pkg)
}

// exportFilename turns a deck name into a Content-Disposition-safe ASCII filename. Deliberately
// minimal: anything outside [A-Za-z0-9._-] (quotes, backslashes, path separators, CR/LF, and every
// non-ASCII rune) becomes "_", runs collapse, and the result is capped -- there is no filename*
// RFC 5987 form and no transliteration, because the name is a convenience for the downloading user,
// not an identifier anything reads back.
func exportFilename(deckName string) string {
	var b strings.Builder
	lastUnderscore := false
	for _, r := range deckName {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-':
			b.WriteRune(r)
			lastUnderscore = false
		default:
			if !lastUnderscore {
				b.WriteByte('_')
				lastUnderscore = true
			}
		}
	}
	name := strings.Trim(b.String(), "_.")
	if len(name) > 80 {
		name = strings.Trim(name[:80], "_.")
	}
	if name == "" {
		name = "deck"
	}
	return name + ".apkg"
}

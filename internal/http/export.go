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
// CALLER's own progress on it, serialised db -> IR -> .apkg and sent as a download. can_view, not
// can_edit_* -- exporting reads the deck, it does not change it. Authorisation is enforced inside
// apkg.Export's queries (export.sql's deck_access joins, CLAUDE.md §9); no access surfaces here as
// a wrapped pgx.ErrNoRows and collapses to 404, the same as every other deck route.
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
			exportCtx, cancel := context.WithTimeout(r.Context(), exportTimeout)
			defer cancel()

			// The snapshot ends here: apkg.Write reads the media files, which can be hundreds of MB,
			// and must not hold a transaction open while it does.
			var col *apkg.IrCollection
			err := db.ReadSnapshot(exportCtx, store, func(tx db.DBTX) error {
				var err error
				col, err = apkg.Export(exportCtx, tx, deckID, user.ID, now(), blobs)
				return err
			})
			if handleQueryErrPage(w, r, pages, user, err) {
				return
			}
			for _, warning := range col.Warnings {
				slog.Warn("export", "deck_id", deckID.String(), "user_id", user.ID.String(), "warning", warning)
			}

			pkg = buildPackage(w, r, col, exportFilename(col.Decks[0].Name), maxExportBytes)
		})
		sendPackage(w, r, pkg)
	})))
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

// buildPackage writes col as a .apkg to a temp file, or answers 422 if it would be over maxBytes. It
// returns nil once it has answered with an error. A temp file rather than straight into w: a Write failure
// partway through would otherwise land after the 200 and the Content-Disposition, leaving the browser a
// truncated .apkg it believes is complete.
func buildPackage(w http.ResponseWriter, r *http.Request, col *apkg.IrCollection, name string, maxBytes int64) *packageFile {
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
			http.Error(w, fmt.Sprintf("Too big to export: with its images and audio the file would be over the %d MB limit.", maxBytes>>20),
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

// Package http holds HTTP handlers, one file per aggregate: decks, notes, review, media, access.
package http

import (
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Jolls/deckshare/internal/auth"
	"github.com/Jolls/deckshare/internal/media"
)

// NewHandler builds the application's top-level handler: the route mux wrapped in the auth
// middleware, so the CSRF check and session population run for every request
// (architecture.md §12), wrapped in turn by securityHeaders so the CSP is set on every
// response including the ones auth rejects (security.go). requestLog wraps outermost of all so
// every request is logged, including ones auth or securityHeaders rejects (logging.go).
// trustedProxy is the raw TRUSTED_PROXY env value; empty means the rate-limit key is
// r.RemoteAddr only and X-Forwarded-For is never read. refuseOtherAccount sits inside auth, which
// supplies the user it compares (account_guard.go).
func NewHandler(pool *pgxpool.Pool, a *auth.Service, blobs *media.Store, trustedProxy string) (http.Handler, error) {
	pages, err := parseTemplates()
	if err != nil {
		return nil, fmt.Errorf("parse templates: %w", err)
	}
	fragments, err := parseFragments()
	if err != nil {
		return nil, fmt.Errorf("parse fragments: %w", err)
	}
	trusted, err := parseTrustedProxies(trustedProxy)
	if err != nil {
		return nil, fmt.Errorf("parse TRUSTED_PROXY: %w", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", healthHandler(pool))
	registerStaticRoutes(mux)
	registerAuthRoutes(mux, a, pages, trusted)
	registerAccountRoutes(mux, a, fragments)
	registerSettingsRoutes(mux, a, pool, pages, blobs)
	registerDeckRoutes(mux, pool, pages, time.Now)
	registerAccessRoutes(mux, pool, pages)
	registerProgressRoutes(mux, pool, pages, time.Now)
	registerStatsRoutes(mux, pool, pages, time.Now)
	registerReleaseNotesRoutes(mux, pool, pages)
	registerFlagRoutes(mux, pool, pages, fragments)
	registerCardStateRoutes(mux, pool, time.Now)
	registerNoteTypeRoutes(mux, pool, pages)
	registerNoteRoutes(mux, pool, pages, time.Now)
	registerNotePreviewRoutes(mux, pool, fragments)
	registerBrowseRoutes(mux, pool, pages)
	registerReviewRoutes(mux, pool, pages, fragments, time.Now)
	registerMediaRoutes(mux, pool, blobs)
	packageSlots := make(chan struct{}, packageConcurrency)
	registerImportRoutes(mux, pool, pages, blobs, time.Now, packageSlots)
	registerExportRoutes(mux, pool, pages, blobs, time.Now, packageSlots)
	registerAIImportRoutes(mux, pool, pages)
	return requestLog(securityHeaders(a.Middleware(captureUser(refuseOtherAccount(pages, mux))))), nil
}

func healthHandler(pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := pool.Ping(r.Context()); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}
}

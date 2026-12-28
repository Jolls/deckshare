# Changelog

All notable changes to this project are documented here.
Format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

The minor number tracks the build-order milestone
([architecture.md §11](docs/architecture.md#11-build-order)): `0.1.x` was Milestone 1
(single-user core), `0.2.x` Milestone 2 (LAN multiuser), `0.3.x` Milestone 3 (classroom).
The patch number increments with every PR (CLAUDE.md §14).

## [0.3.46] - 2026-12-27

### Added
- The star on the Decks page has a tooltip: what each of its five points means, and which are still to
  earn today ([#336](https://github.com/Jolls/deckshare/issues/336)).

## [0.3.45] - 2026-12-26

### Added
- Lock: suspends every account signed in on the browser until each one enters its password
  ([#180](https://github.com/Jolls/deckshare/issues/180)).

## [0.3.44] - 2026-12-26

### Added
- Four real exports from Anki 26.11 as import/export test files: schema 11, schema 18 with and without
  scheduling, and a `.colpkg` ([#346](https://github.com/Jolls/deckshare/issues/346)).
- The import page says that cards suspended in Anki become active, and the deck page shows once how many
  there were ([#223](https://github.com/Jolls/deckshare/issues/223)).

### Changed
- A card suspended in Anki is imported active, with the same schedule and history
  ([#223](https://github.com/Jolls/deckshare/issues/223)).

### Fixed
- Importing a schema 18 package keeps right-to-left and sticky fields, browser-only templates and deck
  descriptions ([#346](https://github.com/Jolls/deckshare/issues/346)).
- The deck page shows a description imported from Anki as text, without its HTML tags
  ([#346](https://github.com/Jolls/deckshare/issues/346)).

### Removed
- Suspend, bury and private marks: the hidden buttons, `POST /decks/{id}/cards/state`,
  `POST /decks/{deckId}/notes/{id}/suspend-cards`, the Stats page's Suspended column, and
  `user_card_state.suspended` and `buried_until`. Cards that were suspended or buried become active
  ([#223](https://github.com/Jolls/deckshare/issues/223)).

## [0.3.43] - 2026-12-26

### Added
- "Export with shared decks" on the decks page: your own decks plus every deck shared with you, with your
  progress on each. A shared deck with the name of one of yours is numbered
  ([#355](https://github.com/Jolls/deckshare/issues/355)).

### Changed
- An import form sent from another account's page answers with the same page as every other form, instead
  of the import form ([#358](https://github.com/Jolls/deckshare/issues/358)).

### Fixed
- A cloze for the card's own number inside a link address or image description no longer breaks the tag, and
  one shown through `{{furigana:cloze:Field}}` no longer shows broken HTML
  ([#357](https://github.com/Jolls/deckshare/issues/357)).
- An unescaped `<` in or before a cloze, as in `x<y`, no longer hides the text around it
  ([#357](https://github.com/Jolls/deckshare/issues/357)).

### Security
- Every form sent from a page opened under another account is refused with 409, and nothing is saved
  ([#358](https://github.com/Jolls/deckshare/issues/358)).

## [0.3.42] - 2026-12-25

### Added
- Session sets: one browser can stay signed in to several accounts and switch between them without a
  password ([#179](https://github.com/Jolls/deckshare/issues/179)).

### Changed
- `POST /logout` switches to the browser's most recently used other account, if there is one
  ([#179](https://github.com/Jolls/deckshare/issues/179)).

### Security
- Importing, and suspending, burying, marking or reporting a card, from a tab opened under another
  account is refused with 409 ([#179](https://github.com/Jolls/deckshare/issues/179)).
- A login or password change that overlaps a password change or reset of the same account is refused,
  instead of going through with the old password
  ([#179](https://github.com/Jolls/deckshare/issues/179)).

## [0.3.41] - 2026-12-25

### Added
- "Export all decks" on the decks page: one `.apkg` with every deck you own, your progress and the media
  ([#84](https://github.com/Jolls/deckshare/issues/84)).

## [0.3.40] - 2026-12-25

### Changed
- An export over 500 MB answers 422 with a message instead of a 500
  ([#354](https://github.com/Jolls/deckshare/issues/354)).

### Fixed
- Deck export includes the images and audio the deck uses, and gives every note, card, review and note
  type its own id, so decks made by AI import can be exported
  ([#354](https://github.com/Jolls/deckshare/issues/354)).
- Re-importing your own export no longer logs your DeckShare reviews a second time
  ([#354](https://github.com/Jolls/deckshare/issues/354)).
- Moving a note to another deck takes along its audio and the files its note type's styling uses, not only
  its images
  ([#354](https://github.com/Jolls/deckshare/issues/354)).

## [0.3.39] - 2026-12-25

### Added
- The reviewer and Study All can undo the last grade while it is still unsent, with an Undo button,
  `Z` or `Ctrl`/`Cmd`+`Z` ([#343](https://github.com/Jolls/deckshare/issues/343)).

## [0.3.38] - 2026-12-25

### Changed
- Cloze cards wrap the other numbers' clozes in `cloze-inactive`, underlined on the answer side
  ([#257](https://github.com/Jolls/deckshare/issues/257)).

## [0.3.37] - 2026-12-25

### Fixed
- Importing keeps the suspension and flag of cards that have review history
  ([#356](https://github.com/Jolls/deckshare/issues/356)).

## [0.3.36] - 2026-12-25

### Changed
- The deck page's notes list, Browse notes, the flags page and the lapse hotspots show a note's text
  instead of its HTML, or its media filenames when it has no text
  ([#351](https://github.com/Jolls/deckshare/issues/351)).

### Fixed
- Two simultaneous `.apkg` imports by one user run one after another instead of one failing with a 500
  ([#347](https://github.com/Jolls/deckshare/issues/347)).
- AI import joins the words of a tag with underscores and enforces the tag limits. Migration `00029`
  rewrites tags already stored with spaces ([#349](https://github.com/Jolls/deckshare/issues/349)).
- A NUL character or invalid UTF-8 in form text returns 400 instead of a logged 500
  ([#350](https://github.com/Jolls/deckshare/issues/350)).

## [0.3.35] - 2026-12-24

### Added
- `GET /notes` browses and searches notes across every deck the user can view, by text, tag and deck
  ([#227](https://github.com/Jolls/deckshare/issues/227)).

## [0.3.34] - 2026-12-24

### Added
- The note-type edit page sets each field's right-to-left direction, which the note form's text boxes
  follow, and the field that notes are listed by ([#224](https://github.com/Jolls/deckshare/issues/224)).
- `{{type:ci:Field}}`, `{{type:nc:Field}}` and `{{type:cloze:Field}}` answer boxes, in any combination
  ([#342](https://github.com/Jolls/deckshare/issues/342)).
- Browser tests for import, deck sharing, the note editor and settings
  ([#236](https://github.com/Jolls/deckshare/issues/236)).

### Fixed
- Saving a note type no longer resets its sort field to the first field
  ([#224](https://github.com/Jolls/deckshare/issues/224)).

## [0.3.33] - 2026-12-24

### Changed
- `POST /import/ai` inserts a paste's notes and cards in two batches instead of about three round trips
  per note ([#221](https://github.com/Jolls/deckshare/issues/221)).
- `GET /decks/{id}` makes six queries instead of ten; the decks list and each study batch fetch make one
  fewer ([#220](https://github.com/Jolls/deckshare/issues/220)).
- Sorting uses the `slices` package throughout; nothing imports `sort`
  ([#139](https://github.com/Jolls/deckshare/issues/139)).

## [0.3.32] - 2026-12-24

### Added
- `{{type:Field}}` cards compare the typed answer with the expected one on reveal, and Enter in the
  answer box reveals it ([#226](https://github.com/Jolls/deckshare/issues/226)).
- The reviewer and Study All have an Edit note link and an `E` shortcut that open the card's note in a
  new tab, and a line listing the keyboard shortcuts ([#229](https://github.com/Jolls/deckshare/issues/229)).
- `docs/deploy.md` covers backing up and restoring the database and media together
  ([#235](https://github.com/Jolls/deckshare/issues/235)).

### Changed
- The decks list shows `Parent::Child` decks as an indented tree
  ([#230](https://github.com/Jolls/deckshare/issues/230)).

## [0.3.31] - 2026-12-24

### Fixed
- A deck's combined daily total holds for the whole session. Refills that ran before the grades
  arrived were each given the full total again, and learning cards used it up
  ([#337](https://github.com/Jolls/deckshare/issues/337)).
- A card buried, suspended or flagged before its first answer follows the new-card limit, order and
  release gate once it is back in the queue. The instructor dashboard counts it as New rather than
  Seen, and Recall on the dashboard and Stats page leaves it out
  ([#338](https://github.com/Jolls/deckshare/issues/338)).

## [0.3.30] - 2026-12-24

### Added
- Stats page: an Upcoming reviews chart (cards due per study day for the next 30, plus an Overdue
  bar) and a Cards table counting new, learning, review, relearning and suspended cards, overall and
  per deck ([#228](https://github.com/Jolls/deckshare/issues/228)).

## [0.3.29] - 2026-12-24

### Added
- Daily study streak with a five-point star on the Decks and Stats pages, up to two earned saves
  and a "Weekends off" setting ([#336](https://github.com/Jolls/deckshare/issues/336)).

### Fixed
- A card buried, suspended or flagged before its first answer is counted in New and "Left today"
  once it is back in the queue; it was served but not counted.

## [0.3.28] - 2026-12-23

### Added
- `docs/deploy.md`: steps for moving an existing install from Postgres 18 to 19 (dump and restore).

### Changed
- CI runs against `postgres:19`, matching the compose files.

## [0.3.27] - 2026-12-23

### Added
- "Report a problem" on Study All. Each queued card carries its own deck id, so a report is filed
  against the deck the card belongs to ([#330](https://github.com/Jolls/deckshare/issues/330)).
- Progress bar on the deck study page and Study All, sized by the deck's "left today" count and
  resized once per "Keep studying" round ([#331](https://github.com/Jolls/deckshare/issues/331)).

### Changed
- `review.js` is requested with the app version (`?v=`), so an upgrade is not left running the
  previous script from the hour-long static cache.

### Fixed
- "Keep studying" waits for outstanding grades to be delivered. Pressed sooner, the server offered
  the same cards again, the client dropped them as duplicates, and the page could stay blank.

### Removed
- The "N reviewed this session" counter, replaced by the progress bar
  ([#331](https://github.com/Jolls/deckshare/issues/331)).

## [0.3.26] - 2026-12-23

### Fixed
- Deck settings, class-calendar weekdays and study cursors reject numbers too large for 32 bits
  instead of wrapping them to a different value (CodeQL `go/incorrect-integer-conversion`).

### Security
- CI jobs declare a read-only `GITHUB_TOKEN` by default; only `publish` can write packages.

## [0.3.25] - 2026-12-23

### Changed
- The edit-note page loads its preview on open, so a note's images show without clicking Preview.

### Fixed
- Images whose filename contains a space, a literal `%` or non-ASCII characters resolve again: the
  sanitiser dropped or percent-encoded the `src`, so it never matched `media_refs`.
- Moving a note to another deck copies `media_refs` for the files its fields and templates use, so
  its images no longer break.
- Media URLs carry a serving version (`/media/{sha256}?v=2`), so browsers holding the pre-0.3.23
  immutable `application/octet-stream` response for an SVG fetch it again
  ([#309](https://github.com/Jolls/deckshare/issues/309)).

## [0.3.24] - 2026-11-18

### Changed
- Dependency bumps: `pgx/v5` 5.13.0, `klauspost/compress` 1.20.4, `goose/v3` 3.30.1,
  `golang.org/x/text` 0.44.0, `@playwright/test` 1.65.1, plus the transitive `x/sync`, `x/sys`,
  `modernc.org/libc` and `mfridman/interpolate` updates
  ([#310](https://github.com/Jolls/deckshare/pull/310),
  [#311](https://github.com/Jolls/deckshare/pull/311),
  [#312](https://github.com/Jolls/deckshare/pull/312),
  [#313](https://github.com/Jolls/deckshare/pull/313),
  [#314](https://github.com/Jolls/deckshare/pull/314))

## [0.3.23] - 2026-11-16

### Fixed
- Standalone `.svg` media (e.g. flag decks) renders again instead of showing a broken image:
  `GET /media/{sha256}` serves it as `image/svg+xml` with `Content-Disposition: attachment` and a
  sandboxing per-response CSP (also keeping `frame-ancestors 'none'`), so opening or framing the
  file directly downloads it instead of rendering script in the app's origin. `text/html` and every
  other non-allowlisted type stay forced to `application/octet-stream` ([#306](https://github.com/Jolls/deckshare/issues/306)).

## [0.3.22] - 2026-10-21

### Changed
- The study queue's new-card sentinel and `rev.order` sort key are SQL functions defined once in a
  migration (`deckshare_new_card_key`, `deckshare_rev_key`) instead of seven inline copies across
  `reviews.sql`'s sort and daily-cap sites ([#219](https://github.com/Jolls/deckshare/issues/219)).

### Fixed
- Cards created in DeckShare join the end of their deck's new-card queue (deck max position + 1)
  instead of staying position-less behind every imported card, and export with that position;
  existing position-less cards are backfilled per deck in creation order
  ([#240](https://github.com/Jolls/deckshare/issues/240)).

### Security
- `POST /import` and `GET /decks/{id}/export` share a two-slot concurrency limit (503 +
  `Retry-After` when full), bounding how many whole packages are held in memory at once, and
  export output is capped at 500 MiB ([#214](https://github.com/Jolls/deckshare/issues/214)).

## [0.3.21] - 2026-10-11

### Changed
- `render` and `renderFragment` set `Content-Type: text/html; charset=utf-8` explicitly instead of
  relying on sniffing, which gave `text/plain` for an empty refill fragment
  ([#222](https://github.com/Jolls/deckshare/issues/222)).
- `cmd/seed` refuses to run unless `DECKSHARE_ALLOW_SEED=1` is set, so it cannot be pointed at a
  non-development database by accident; `scripts/run-app` sets it
  ([#216](https://github.com/Jolls/deckshare/issues/216)).

## [0.3.20] - 2026-10-11

### Security
- Bump `golang.org/x/net` to v0.60.0 (GO-2026-6617) and make CI's `setup-go` resolve the latest
  Go 1.26 patch (`check-latest`), clearing the `govulncheck` failures for GO-2026-6617 and
  GO-2026-6613 (`net/http`, fixed in go1.26.9).

## [0.3.19] - 2026-10-07

### Added
- Containerised stack: the app runs as a compose service beside Postgres (`compose.yaml`);
  `deploy/compose.yaml` and `docs/deploy.md` cover servers; CI builds the multi-arch image on PRs
  and publishes `ghcr.io/jolls/deckshare` on `v*` tags
  ([#274](https://github.com/Jolls/deckshare/issues/274)).
- The server applies its embedded goose migrations at startup and refuses to start if one fails
  ([#274](https://github.com/Jolls/deckshare/issues/274)).

### Changed
- `BuildBatch` takes one parsed `review.DeckSettings` instead of six preset-derived parameters, and
  `GET /decks` parses each deck's preset once instead of five times
  ([#248](https://github.com/Jolls/deckshare/issues/248)).
- `docs/architecture.md` §5 records that input limits are enforced in the application layer only,
  with no DB `CHECK` constraints or count triggers, and why
  ([#260](https://github.com/Jolls/deckshare/issues/260)).
- `run-app` starts the app container instead of a host binary, and a `v*` tag is now pushed after
  merge rather than with the branch ([#274](https://github.com/Jolls/deckshare/issues/274)).
- Adds `github.com/pressly/goose/v3` as a dependency, which also raises `golang.org/x/net` and
  `golang.org/x/crypto` ([#274](https://github.com/Jolls/deckshare/issues/274)).

### Fixed
- `.dockerignore` no longer excludes the embedded `CHANGELOG.md` and `docs/release-notes.md`;
  `docker build` previously failed ([#274](https://github.com/Jolls/deckshare/issues/274)).

## [0.3.18] - 2026-10-07

### Added
- Dependabot version updates (`.github/dependabot.yml`): weekly PRs for Go modules, npm, Docker,
  Docker Compose and GitHub Actions.

## [0.3.17] - 2026-10-07

### Changed
- Cards now follow the colour scheme in dark mode instead of staying on a light surface. Note-type
  CSS colours get a `light-dark()` variant that flips near-greys (white page, black text) and leaves
  chromatic colours alone; light mode is unchanged. Done at render time in `SanitiseCSS`, so stored
  CSS and `.apkg` export are untouched ([#276](https://github.com/Jolls/deckshare/issues/276)).

## [0.3.16] - 2026-10-06

### Added
- Accent colour for the UI, chosen under Appearance on `/settings` from eight of Pico's stock palettes
  and stored per user (`users.accent`, migration 00025). Rendered server-side as `data-accent` on
  `<html>`, so first paint is correct; the default (azure) is unchanged. `web/static/accents.css`
  is generated by `scripts/gen-accents` from Pico's own colour files and leaves the light-surface
  card stage on Pico's defaults. The Appearance form previews the picked theme and accent live
  (`web/static/settings_appearance.js`) before it's saved ([#267](https://github.com/Jolls/deckshare/issues/267)).

### Changed
- `POST /settings/appearance` now takes `accent` alongside `color_scheme`; both are required
  ([#267](https://github.com/Jolls/deckshare/issues/267)).

## [0.3.15] - 2026-10-06

### Added
- User-facing release notes: `GET /release-notes` renders the embedded `docs/release-notes.md`;
  a dismissible what's-new bar (`POST /release-notes/dismiss`) appears on authenticated pages
  when a newer noted version exists; the footer shows the version and links to the notes.
  Seen-state is `users.last_seen_version` (migration 00024); new signups start at the running
  version ([#266](https://github.com/Jolls/deckshare/issues/266)).

## [0.3.14] - 2026-10-06

### Added
- Light / Dark / Auto colour scheme, chosen under Appearance on `/settings` and stored per user
  (`users.color_scheme`, migration 00023). Rendered server-side as `data-theme` on `<html>` so
  first paint is correct; Auto follows the OS. Cards stay a light surface in every mode so
  note-type CSS authored for a light page remains legible
  ([#268](https://github.com/Jolls/deckshare/issues/268)).

### Changed
- Pico CSS is vendored under `/static/` (pinned to 2.1.1) instead of loaded from jsDelivr
  ([#270](https://github.com/Jolls/deckshare/issues/270)).
- Form error/success messages use Pico's `del`/`ins` colour variables so they stay legible in
  dark mode ([#268](https://github.com/Jolls/deckshare/issues/268)).

### Security
- Removed the `https://cdn.jsdelivr.net` source from the CSP `style-src`; no page now loads an
  asset from a third-party host ([#270](https://github.com/Jolls/deckshare/issues/270)).

## [0.3.13] - 2026-10-06

### Added
- Learner stats page (`GET /stats`, linked from `/decks`): a user's own Recall now, pass rate
  (30d), reviews (30d) and due count, overall and per deck, plus server-rendered SVG charts of
  reviews and pass rate per day over the last 30 study days. Own data only, no new permission
  flag ([#261](https://github.com/Jolls/deckshare/issues/261)).

## [0.3.12] - 2026-09-24

### Added
- Operator password reset: `go run ./cmd/reset-password <email>` prints a single-use,
  24-hour reset link for the operator to relay out of band; `/reset-password` consumes it,
  sets the password, and purges every session. No HTTP route mints a link and nothing is
  emailed ([#225](https://github.com/Jolls/deckshare/issues/225)).
- CI runs `govulncheck`, `gosec` (via golangci-lint), and `go test -race`
  ([#233](https://github.com/Jolls/deckshare/issues/233)).

### Fixed
- `.apkg` import no longer lets out-of-range integers wrap: revlog rows with a rating outside
  1–4 or a type outside 0–4 are dropped with a warning (a rating of 65537 was stored as
  Again), a card type outside 0–3 imports without seeded state, and positions, intervals,
  sort-field index and font size saturate or read as absent
  ([#233](https://github.com/Jolls/deckshare/issues/233)).

### Security
- Note types, tags, and deck names are bounded: at most 64 fields and 64 templates per note
  type, 200-character names, 64 KiB CSS and template formats, and at most 64 tags of 100
  characters per note (bulk add included). Edits grandfather over-limit values an import
  left behind ([#231](https://github.com/Jolls/deckshare/issues/231)).
- Changing your password also revokes any outstanding reset link
  ([#225](https://github.com/Jolls/deckshare/issues/225)).
- `compose.yaml` publishes Postgres on `127.0.0.1` only, not every interface
  ([#234](https://github.com/Jolls/deckshare/issues/234)).

## [0.3.11] - 2026-09-11

### Added
- `SIGNUP_MODE=open|closed` env var to disable new-account registration on a closed instance
  ([#212](https://github.com/Jolls/deckshare/issues/212)).
- Suspend, bury, and flag controls: a route to write `user_card_state.suspended`/
  `.buried_until`/`.flag` (previously read-only dead columns), plus reviewer and note-list
  controls ([#223](https://github.com/Jolls/deckshare/issues/223))

### Fixed
- The login and signup per-IP rate limiters no longer collapse into one instance-wide bucket
  behind a reverse proxy: set `TRUSTED_PROXY` to the proxy's CIDRs and the limiter key comes
  from the rightmost untrusted `X-Forwarded-For` hop. Unset (the default) is unchanged --
  `X-Forwarded-For` is never read ([#211](https://github.com/Jolls/deckshare/issues/211)).
- The Settings page no longer renders `<no value>` for the desired-retention field after a
  profile or password change, or for the version line after an avatar upload -- every
  `/settings` render now goes through one `settingsView` struct instead of hand-built
  `map[string]any` literals that some branches forgot a key on
  ([#218](https://github.com/Jolls/deckshare/issues/218)).

## [0.3.10] - 2026-09-10

### Added
- Structured `log/slog` error and request logging: every `serverError` now logs the underlying
  cause (never sent to the client), and a new `requestLog` middleware logs every request's
  method, path, status, duration, and acting user ([#210](https://github.com/Jolls/deckshare/issues/210)).

### Fixed
- `http.Server`, DB pool, and `/import`/`/decks/{id}/export` now carry explicit timeouts
  (`ReadHeaderTimeout`, `IdleTimeout`, `MaxHeaderBytes`, `statement_timeout`, and per-handler
  request deadlines), closing the Slowloris/pool-exhaustion exposure `gosec` G112 flagged
  ([#213](https://github.com/Jolls/deckshare/issues/213)).

## [0.3.9] - 2026-09-08

### Fixed
- The Settings page version is now read from the top CHANGELOG.md entry at build time instead
  of a hand-maintained constant, which had silently drifted to `0.2.20` while the app moved on
  to `0.3.8` ([#255](https://github.com/Jolls/deckshare/issues/255)).

## [0.3.8] - 2026-09-07

### Fixed
- Bulk-editing notes on a deck page now returns to the page of the list the selection was made
  on, instead of jumping back to the first page. Pacing a large deck is many apply-to-many
  rounds deep into the notes list, so the two features were unusable together
  ([#241](https://github.com/Jolls/deckshare/issues/241)).
- A bulk note action with an unreadable request body now answers a single 400. It previously
  went on to run the query with an empty selection and append a second response body -- the
  full 404 page, for the delete and set-lesson routes -- to the one already sent
  ([#241](https://github.com/Jolls/deckshare/issues/241)).
- The "Lesson N unlocks ..." line on a deck page is now shown to a collaborator who can view
  the deck but not study it, matching the class-calendar table it sits beside -- that table
  listed locked lessons with nothing saying when they open
  ([#243](https://github.com/Jolls/deckshare/issues/243)).

### Changed
- `review.Calendar`'s class-day and meeting-date lookups are methods on the type rather than
  free functions taking one, and the deck page resolves its class day once instead of walking the
  calendar twice ([#242](https://github.com/Jolls/deckshare/issues/242)).

## [0.3.7] - 2026-09-07

### Fixed
- A reviewer page left open past the student's study-day rollover through the "No more cards
  due" state now reloads itself once that boundary passes, instead of continuing to show
  nothing to study until the student manually refreshes. The reload watches the user's own
  `day_start_hour` setting rather than calendar midnight, so it lines up with when the server
  actually unlocks new cards ([#246](https://github.com/Jolls/deckshare/issues/246)).

## [0.3.6] - 2026-09-07

### Added
- An "Add cloze deletion" button next to each field in the note editor wraps the field's
  current text selection in `{{cN::...}}`, numbered one past the highest cloze number already
  used anywhere in the note, so building a cloze note no longer requires typing the `{{c1::}}`
  markup by hand ([#247](https://github.com/Jolls/deckshare/issues/247)).

## [0.3.5] - 2026-09-06

### Added
- A paced deck now tells the student when its next lesson opens — "Lesson 4 unlocks Thursday,
  9 October 2026" — on the deck page and in the reviewer's empty state, so
  running out of unlocked material no longer reads the same as a finished or broken deck. Shown
  only when a class calendar is configured and material is genuinely still waiting; a deck with
  every lesson open, and an unpaced deck, keep the ordinary empty state
  ([#243](https://github.com/Jolls/deckshare/issues/243)).

## [0.3.4] - 2026-09-06

### Added
- Release-day pacing: a teacher assigns each note a class day (`notes.release_day`, set from the
  notes list's bulk-edit bar) and configures the deck's class calendar in deck settings (start
  date, meeting weekdays, no-class dates). The server then refuses to introduce a note's cards
  until that meeting has arrived on each student's own clock — cumulative, so falling behind
  produces a backlog rather than a closed door, and a card already in progress is never re-gated.
  The deck page gains a calendar view of the term: each meeting's date, the notes assigned to it,
  and whether it has unlocked. Orthogonal to the daily limits — the gate decides which cards are
  eligible, `new.perDay` how many are served — and "keep studying" (#172) still cannot reach a
  lesson that has not opened ([#242](https://github.com/Jolls/deckshare/issues/242)).

### Changed
- The "New" and "left to study" counts on `/decks` and the deck page now apply the release gate,
  so a paced deck can no longer advertise cards it would refuse to serve
  ([#242](https://github.com/Jolls/deckshare/issues/242)).

## [0.3.3] - 2026-09-06

### Added
- Bulk-edit surface on the deck notes list: per-row checkboxes, select-all-on-page, shift-click
  range select, and an apply-to-many action bar for bulk tag add, bulk tag remove, and bulk
  delete. The first operations on the selection surface #238's release-day pacing will reuse
  ([#241](https://github.com/Jolls/deckshare/issues/241)).

## [0.3.2] - 2026-09-05

### Changed
- The deck-detail notes list now pages through an opaque keyset cursor instead of a flat
  200-row cap, sorted in teaching order (`import_due_position`, the order cards are actually
  introduced in) rather than `modified_at DESC` — a hard dependency of #238's release-day
  pacing, which needs to bulk-assign lesson numbers across decks larger than 200 notes
  ([#90](https://github.com/Jolls/deckshare/issues/90)).

## [0.3.1] - 2026-09-05

### Added
- `cmd/seed` now seeds card flags on each side of the sharing seam — one open and one already
  resolved on the shared classroom deck (reported by students, read by either teacher) and the
  same pair on a student's own personal deck — so the flags list, both of its status tabs, and
  the deck-page badge have fixture data on a fresh seed
  ([#207](https://github.com/Jolls/deckshare/issues/207)).

### Fixed
- Three DB-backed tests asserted table-wide `count(*)` on `review_log` and `media_blobs`, so they
  failed against any database `cmd/seed` had populated; each is now scoped to the rows the test
  itself created (CLAUDE.md §16, same class as
  [#141](https://github.com/Jolls/deckshare/issues/141)).

## [0.3.0] - 2026-09-05

### Changed
- Development moves to Milestone 3 — classroom
  ([architecture.md §11](docs/architecture.md#11-build-order)). The instructor dashboard
  landed in 0.2.29 ([#87](https://github.com/Jolls/deckshare/issues/87)); cohorts
  ([#86](https://github.com/Jolls/deckshare/issues/86)) are what remains of the milestone.
  Three Milestone 2 items are still open and are not blockers for it: full-collection
  `.colpkg` export ([#84](https://github.com/Jolls/deckshare/issues/84)), configurable
  new-card gather order ([#197](https://github.com/Jolls/deckshare/issues/197)), and the
  paste-in LLM-card text format (no issue filed).

## [0.2.31] - 2026-09-05

### Added
- Flag a card with a comment while studying: a new `deck_access.can_view_flags` permission
  grants deck-scoped read/resolve access to `card_flags`, students can flag a card mid-review
  from the reviewer, and `GET /decks/{id}/flags` lists open/resolved feedback for holders of it
  ([#207](https://github.com/Jolls/deckshare/issues/207)).

## [0.2.30] - 2026-09-05

### Changed
- `cmd/seed` now seeds a "messy classroom": two teachers with overlapping student rosters
  co-owning a shared deck, plus decks owned outright by two students, replacing the prior
  single-owner/collaborator fixture set so multiuser access control has realistic test data
  ([#206](https://github.com/Jolls/deckshare/issues/206)).

## [0.2.29] - 2026-09-04

### Added
- Instructor dashboard: a new `deck_access.can_view_progress` permission grants deck-scoped,
  aggregate-only, read-only progress reporting, and `GET /decks/{id}/progress` shows per-student
  recall/pass-rate/due counts and cohort lapse hotspots for holders of it
  ([#87](https://github.com/Jolls/deckshare/issues/87)).

## [0.2.28] - 2026-09-03

### Changed
- Note-type read/write authority now derives from the decks whose notes use the note type
  (`can_view` on any for read, `can_view`+`can_edit_content` on every one for write) instead of
  `note_types.owner_id`, so a collaborator with edit access on a shared deck can edit its note
  types and a revoked creator no longer keeps exclusive edit rights over a note type they can't
  reach ([#192](https://github.com/Jolls/deckshare/issues/192)).

## [0.2.27] - 2026-09-03

### Changed
- Renamed the project from Enshu to DeckShare: Go module path, binary/build tooling, the
  session cookie name, the review-card CSS scope class, and user-facing/docs text. The GitHub
  repository itself has not been renamed yet — see
  [docs/plans/rename-enshu-to-deckshare.md](docs/plans/rename-enshu-to-deckshare.md).

## [0.2.26] - 2026-09-03

### Added
- Decks can be exported back out as `.apkg` from the deck page: one deck's notes and cards plus
  the exporting user's own scheduling state and review history, so a collaborator on a shared
  deck exports their progress rather than the owner's
  ([#140](https://github.com/Jolls/deckshare/issues/140)).

## [0.2.25] - 2026-09-03

### Added
- New signups' Basic and Cloze note types now seed with baseline CSS (matching Anki's stock
  defaults) instead of empty: a `.card` rule for font/size/alignment/colors, plus a bold
  `.cloze` rule so the revealed cloze deletion actually stands out from the surrounding text.

## [0.2.24] - 2026-09-03

### Fixed
- The reviewer's visible card never carried the CSS scope class, so a note type's custom CSS
  (cloze bold, colors, fonts — anything) silently never applied while actually studying, even
  though it rendered correctly in the note-type editor's preview
  ([#194](https://github.com/Jolls/deckshare/issues/194)).

## [0.2.23] - 2026-09-03

### Added
- Deck managers can reset a collaborator's scheduling progress on a deck from the access page;
  `review_log` is left untouched, so today's daily new/review limit still applies if they already
  studied today — the deck behaves like new starting the next study day
  ([#189](https://github.com/Jolls/deckshare/issues/189)).

## [0.2.22] - 2026-09-03

### Added
- The decks list shows a 1-person icon for private decks and a 2-person icon for decks shared
  with another user ([#190](https://github.com/Jolls/deckshare/issues/190)).

## [0.2.21] - 2026-09-02

### Added
- App version now displayed on the Settings page, read from a hardcoded constant bumped
  alongside this changelog on every release, making it easy to tell which version is running
  ([#102](https://github.com/Jolls/deckshare/issues/102))

## [0.2.20] - 2026-09-02

### Security
- Review grades are now refused when the browser's signed-in account changed after the reviewer
  page was opened: the grade POST carries the acting account id and the server answers 409 and
  writes nothing on a mismatch, instead of silently attributing the reviews to the new account
  ([#178](https://github.com/Jolls/deckshare/issues/178)).

### Added
- A `users.avatar_sha256` column referencing `media_blobs`, so a user's avatar is stored as a
  deduplicated content-addressed blob like any other media.
- An avatar upload control in account settings: the browser resizes and re-encodes the image to a
  JPEG no larger than 512px before sending it, the server independently caps upload size and
  decoded dimensions, and the account header shows the uploaded avatar next to the display name.
  Visible only to the account owner for now -- no cross-user visibility rule exists yet
  ([#176](https://github.com/Jolls/deckshare/issues/176)).
  
### Fixed
- Pressing Enter in a note field editor now inserts a `<br>` instead of a raw newline, so line
  breaks actually render on the card instead of silently collapsing to a space
  ([#185](https://github.com/Jolls/deckshare/issues/185)).

## [0.2.19] - 2026-09-02

### Fixed
- Deck- and note-editing controls (edit deck, delete deck, manage access, add note, import via
  AI, edit/delete note, change note type) are now hidden from collaborators who lack the
  underlying permission, instead of leading to a bare-text 404
  ([#182](https://github.com/Jolls/deckshare/issues/182)).
- The "Move to deck" and AI-import deck pickers no longer offer decks the caller can only view,
  which previously led to the same dead-end 404 on submit
  ([#182](https://github.com/Jolls/deckshare/issues/182)).

### Added
- A styled "not found" page for every HTML page route a caller can't reach -- decks, notes,
  note types, the reviewer, and the AI import picker -- replacing the bare-text 404 response.
  JSON, asset, and htmx-fragment endpoints keep the bare response
  ([#182](https://github.com/Jolls/deckshare/issues/182)).
- A "Back to decks" link on the account settings page.
- A "Preview" button on the note-editing forms (new note and edit note) that renders the note's
  card(s) from the currently-typed, unsaved field values in an inline panel, without saving
  anything ([#181](https://github.com/Jolls/deckshare/issues/181)).

## [0.2.18] - 2026-09-01

### Added
- A persistent header bar on every authenticated page showing the signed-in account's display
  name and a settings gear linking to `/settings`, so the active user is visible without opening
  the settings page. Hidden on the review and study screens
  ([#177](https://github.com/Jolls/deckshare/issues/177)).

## [0.2.17] - 2026-09-01

### Added
- A "Keep studying" button appears on the review-done screen once a deck's daily new/review cap
  is reached, granting one more round of the deck's own preset allowance each click (e.g. 5 more
  due cards if `rev.perDay` is 5) rather than an unlimited bypass
  ([#172](https://github.com/Jolls/deckshare/issues/172)).

### Changed
- The review-done screen's "Back to deck" link is now a white button, alongside a new blue "Back
  to home" button to its left ([#173](https://github.com/Jolls/deckshare/issues/173)).
- The deck list's per-deck Study button switches to the subtle white/outline style once that deck
  has 0 cards left to study today, instead of staying solid blue.

## [0.2.16] - 2026-09-01

### Changed
- The review/study screen's Show Answer button now toggles to "Hide Answer" once the answer is
  shown, and clicking it again hides the answer and re-blocks grading until it's revealed once
  more (also bound to Space, matching the reveal shortcut).
- The Again/Hard/Good/Easy grading buttons stay hidden until the answer is revealed, instead of
  being visible (but non-functional) up front.
- The deck list's per-deck Study button is now solid blue, matching Study All, instead of the
  more subtle outline style.

## [0.2.15] - 2026-08-31

### Added
- A "Study All" button on the deck list starts one mixed session drawing from every deck the
  user can study, each deck contributing up to its own daily review cap under its own
  priority/order settings, merged and shuffled into a single one-shot queue
  ([#169](https://github.com/Jolls/deckshare/issues/169)).

## [0.2.14] - 2026-08-30

### Changed
- Deck list and deck view get a quick "Study" button (deck list: leftmost column, before the
  name; deck view: a full-size button beside the note/card/queue stats) instead of requiring a
  trip through the deck page to start reviewing.
- The deck list and deck view's page-level action links (New deck/Note types/Import; Add
  note/Import via AI/Edit deck/Manage access/Back to decks) are now a horizontal row of small
  outline buttons instead of text links collapsing behind a "Menu" toggle on narrow screens.
- The deck view's notes table and retention-target form collapse behind `<details>`/`<summary>`,
  styled with a bordered header and rotating chevron so the section reads as clickable.
- The review screen's answer reveal now gets a brief fade/slide-in, its stage looks like an
  actual card (bordered, centered, larger text) rather than plain flowing text, and a small
  Alpine-driven "N reviewed this session" counter tracks progress.

## [0.2.13] - 2026-08-30

### Added
- Vendored Alpine.js and a small `web/static/app.css` to make the frontend responsive on
  narrow screens: action-link lists collapse behind a menu toggle, wide tables scroll instead
  of overflowing, and the review screen's four rating buttons wrap to two columns
  ([#166](https://github.com/Jolls/deckshare/issues/166)).

### Changed
- Destructive delete/revoke buttons (deck, note, note type, deck access) now ask for
  confirmation before submitting ([#166](https://github.com/Jolls/deckshare/issues/166)).

## [0.2.12] - 2026-08-30

### Changed
- Removing or reordering an existing field or template on a note type that already has notes no
  longer 409s. A field remap rewrites every affected note's `fields` array in bulk
  (`RemapNoteFields`); a template remap keeps a surviving card's identity fixed and only moves
  its `ordinal` to track the template's new position (`RemapNoteTypeCards`), hard-deleting cards
  backed by a removed template. Both are gated by a confirmation page (note/deck/other-user
  counts, what's discarded) while the note type has notes, applying immediately otherwise
  ([#89](https://github.com/Jolls/deckshare/issues/89)).

## [0.2.11] - 2026-08-29

### Added
- Orphaned media is now collected by an hourly in-process sweep (`internal/media/gc.go`, beside
  auth's existing session ticker): `media_blobs` rows left with no `media_refs` after a deck
  delete, and files a rolled-back import left under `MEDIA_ROOT` with no row at all — the latter
  found only by walking the store, and only past a 24-hour grace period so an import still in
  flight is never mistaken for an orphan. The sweep unlinks each file before deleting its row and
  treats the `RESTRICT` foreign key's violation as "re-referenced mid-sweep, skip"
  ([#91](https://github.com/Jolls/deckshare/issues/91)).

## [0.2.10] - 2026-08-29

### Fixed
- The "New" count on `/decks` and `/decks/{id}` is now capped to the deck's remaining daily
  new-card allowance instead of showing its total unseen-card count, matching what
  `LeftToStudy` already accounted for internally
  ([#106](https://github.com/Jolls/deckshare/issues/106)).

## [0.2.9] - 2026-08-29

### Added
- Playwright E2E suite (`tests/e2e/`): a real-browser spec drives signup, deck/note creation,
  and keyboard grading (`Space` to reveal, a digit to rate) on `/decks/{id}/review`, asserting
  the batched `POST /api/reviews/batch` fires within the client's flush debounce window and the
  server reports the event `applied` ([#100](https://github.com/Jolls/deckshare/issues/100)).
  Nothing prior exercised `web/static/review.js` against a live server — every existing test
  called Go functions or `/api/reviews/batch` directly, bypassing the browser (CLAUDE.md §10
  priority 6). CI runs it as a separate `e2e` job against a built-and-started server.

## [0.2.8] - 2026-08-29

### Added
- Review Deck Prioritization (`priority` deck setting: due cards first, new cards first, or no
  priority/mixed) decides which side of a deck's new/due split fills its daily total first when
  the total binds, the other side backfilling the remainder — the combined-cap-with-priority
  behavior [#118](https://github.com/Jolls/deckshare/issues/118) asked for and
  [#115](https://github.com/Jolls/deckshare/issues/115) had left unbuilt. Replaces the "New/review
  order" setting, which only ever reordered display, never allocated — a deck's prior choice
  there (`new.mix`) still reads back as the equivalent priority until the deck is next saved.

### Changed
- **Behavior change**: "Reviews per day" (`rev.perDay`) is now a deck's combined new+due daily
  total rather than an independent due-only cap. A deck that already has `rev.perDay` set to a
  value smaller than its new+due total may now serve fewer cards per day than before, since new
  cards count against the same budget.

## [0.2.7] - 2026-08-29

### Added
- `docs/review-flow.md`: a diagram and step tables walking a study session (login through the
  grading loop) split by user/client/server responsibility, linked from
  [architecture.md §6](docs/architecture.md#6-the-review-loop).

## [0.2.6] - 2026-08-29

### Fixed
- `.apkg` import now persists a new card's Anki queue position (`cards.import_due_position`) and
  uses it to order never-seen cards in the study queue, instead of discarding it and falling back
  to arbitrary import/creation order. Covers `ListDueCardsForStudy`'s single-query path and
  `ListNewCardsForStudy`'s mixed new/review interleave path (#116), including their daily new-card
  cap boundaries. Cards never imported (or imported without a queue position) keep sorting by
  `card_id`, after every real position, same as before. `.apkg` export now also writes a new
  card's persisted position back into `due`, instead of re-deriving one from export row order, so
  the position round-trips through export -> reimport. See
  [#82](https://github.com/Jolls/deckshare/issues/82).

## [0.2.5] - 2026-08-29

### Added
- Per-deck `due.lookAheadMinutes` preset setting (default 0, matching the `due<=now` tightening
  in [#155](https://github.com/Jolls/deckshare/issues/155)): an opt-in window, up to 24h, that widens
  a deck's due-card eligibility past "now" so a single sitting can clear the whole day's queue, at
  the cost of occasionally answering a card before its exact due instant. Editable from the deck
  settings page alongside the other queue-shaping knobs (new/perDay, rev/perDay, rev/order,
  new/mix). Threaded through `ListDueCardsForStudy`, `ListReviewCardsForStudy`,
  `CountQueueForDeck`, and `CountQueueForUser` (the last of these needed a per-deck array-join
  rewrite, since it groups counts across every deck a user can view in one query and can't bind a
  single scalar look-ahead the way the other three do) ([#154](https://github.com/Jolls/deckshare/issues/154)).

## [0.2.4] - 2026-08-29

### Fixed
- Study-queue eligibility (`ListDueCardsForStudy`, `ListReviewCardsForStudy`, `CountQueueForDeck`,
  `CountQueueForUser`) now filters `due <= now` instead of `due < study_day_end`, which pulled in
  everything due up to ~24h ahead depending on the time of day. That 24h look-ahead is what let a
  card graded Hard with a short FSRS learning step (e.g. ~6min) requeue itself indefinitely within
  a single session, then report "all cards tested" on the next session once the day-window had
  moved past it. See [#154](https://github.com/Jolls/deckshare/issues/154), filed for a future
  opt-in, per-user/deck look-ahead setting now that the default is zero.

## [0.2.3] - 2026-08-29

### Added
- Deck access management, the first thing that grants a second user a `deck_access` row: a
  `GET /decks/{id}/access` page listing a deck's collaborators and their six permission flags,
  plus `POST /decks/{id}/access` to grant access by email, and
  `POST /decks/{id}/access/{userId}/edit` / `.../delete` to change or revoke a collaborator's
  flags. All four require `can_manage_access` and collapse "deck absent / invisible / not
  permitted" into one 404; the existing last-holder guard surfaces as a 409, so a deck can never
  be left with nobody able to manage or delete it ([#83](https://github.com/Jolls/deckshare/issues/83)).
- `cmd/seed` (run via `go run ./scripts/run-app reset-db`) now also creates a second test user
  and a deck shared between the two test users, so the new access management page has a
  collaborator row to show on a freshly reset dev database
  ([#83](https://github.com/Jolls/deckshare/issues/83)).

## [0.2.2] - 2026-08-29

### Security
- `GET /media/{sha256}` now forces `Content-Type` to `application/octet-stream` for any stored
  MIME type outside a small allowlist of image/audio/video types a card can legitimately
  reference inline, instead of passing a media blob's filename-extension-derived MIME straight
  through. Closes the gap where an imported `.svg`/`.html` media file was served as
  same-origin active content, with only CSP's `script-src` (no other layer) stopping embedded
  script from running under a shared deck ([#133](https://github.com/Jolls/deckshare/issues/133)).

## [0.2.1] - 2026-08-28

### Fixed
- Fixed `.apkg`/`.colpkg` import discarding the parsed FSRS desired retention, which scheduled
  every imported card against Enshu's 0.9 default instead of whatever retention Anki was actually
  targeting: the majority `dr` value across a deck's cards is now seeded into that deck's
  `user_fsrs_params` row at import time (first-import-only, so a later re-import never overwrites
  a retention the user has since changed via `/settings`) ([#81](https://github.com/Jolls/deckshare/issues/81)).
## [0.2.0] - 2026-08-28

### Fixed
- Fixed a card requeued within a study session showing the interval labels computed for its
  state *before* it was graded: `POST /api/reviews/batch` now returns a `preview` object per
  result — the four rating outcomes recomputed server-side from the state the grade actually
  stored — and the reviewer swaps those into the requeued card's slot
  ([#142](https://github.com/Jolls/deckshare/issues/142)).

## [0.1.38] - 2026-08-28

### Changed
- Rewrote the run-app skill's `run.sh`/`reset-db.sh` bash scripts as a single Go program
  (`scripts/run-app`, `start`/`stop`/`status`/`reset-db`) per CLAUDE.md §9's shell-scripting
  rule; the port-3000 check now parses `netstat -ano` directly instead of through a
  grep/awk pipeline, which was the flakiest part of the old script on Windows/git-bash
  ([#109](https://github.com/Jolls/deckshare/issues/109)).

## [0.1.37] - 2026-08-28

### Fixed
- Fixed the reviewer's interval labels collapsing Again/Hard/Good/Easy to the same `<1d` text
  while a card is in a Learning/Relearning step (minute-scale intervals round to 0 scheduled
  days), most visible right after failing a card with a long-standing interval: labels now fall
  back to minute/hour granularity using each branch's `due` timestamp when `scheduledDays` is 0.

## [0.1.36] - 2026-08-28

### Added
- Added a "Left today" figure to the deck list and deck page, showing how many cards are
  actually left to study today after daily new/review caps are applied, alongside the existing
  New/Learning/Due breakdown ([#137](https://github.com/Jolls/deckshare/issues/137)).
- Added the ability to change a note's note type from the note edit page, for note types with
  the same field names and order (e.g. dropping the reverse card by switching "Basic (and
  reversed card)" to "Basic"); requires `can_manage_access` on the deck, since the change can
  delete cards and other users' scheduling progress on a shared deck
  ([#138](https://github.com/Jolls/deckshare/issues/138)).

### Fixed
- Fixed a new card's `Good` rating repeating in the same study session, which forced users
  toward `Easy`'s oversized ~8-day interval just to avoid the repeat: the client-side
  same-session requeue heuristic no longer requeues a card graded `Good`
  ([#136](https://github.com/Jolls/deckshare/issues/136)).

## [0.1.35] - 2026-08-28

### Fixed
- Fixed DB-backed tests in `internal/auth` and `internal/http` that failed against a seeded
  local Postgres database: scoped table-wide `count(*)` assertions and unscoped `LIMIT 1` row
  lookups (in `setupOneCard`/`setupSecondCard` and AI-import/note test helpers) to the rows each
  test itself created, instead of assuming the database starts empty
  ([#134](https://github.com/Jolls/deckshare/issues/134),
  [#119](https://github.com/Jolls/deckshare/issues/119),
  [#108](https://github.com/Jolls/deckshare/issues/108)).
- Fixed six `internal/http` review-batch/access-control tests spuriously returning `forbidden`
  for the test's own deck owner — root cause was the same unscoped card lookup as #108, not a
  bug in `GradeBatch` or `ListStudyableCards`
  ([#141](https://github.com/Jolls/deckshare/issues/141)).

### Changed
- Documented in `CLAUDE.md` §16 that DB-backed tests now tolerate a seeded database and don't
  need `reset-db.sh` run before every test session — propose a reset only when a failure looks
  stale-data-related, and don't run it unprompted.

## [0.1.34] - 2026-08-27

### Changed
- Simplified `internal/render`'s SVG-allowlist sanitisation: collapsed four duplicated
  `sanitisableElements`/`svgShapeElements` registrations behind one `allAllowedElements` var and
  gave `css.go`'s hex-colour grammar one shared definition instead of two independently-spelled
  copies — no behavior change ([#127](https://github.com/Jolls/deckshare/issues/127)).
- Simplified the `internal/http` CRUD/import surface plus `auth.go`/`review.go`: added
  `internal/http/respond.go` with shared `serverError`/`badRequest`/`handleQueryErr`/`parseForm`/
  `startTx`/`commitTx` helpers, and replaced ~120 duplicated error-handling, form-parsing, and
  transaction begin/commit sites across `decks.go`, `notes.go`, `notetypes.go`, `settings.go`,
  `media.go`, `import.go`, `aiimport.go`, `auth.go`, and `review.go` with calls to them — no
  behavior change ([#128](https://github.com/Jolls/deckshare/issues/128)).

## [0.1.33] - 2026-08-27

### Changed
- Simplified `internal/apkg`'s reader/writer: consolidated error wrapping, deduped zip-member and
  protobuf varint/fixed-width decoding onto `encoding/binary`, split an oversized schema-18 reader
  into per-table helpers, made deck/note-type/review import ordering deterministic instead of
  Go-map-order-dependent, and wrapped collection export writes in one transaction — no behavior
  change ([#124](https://github.com/Jolls/deckshare/issues/124)).
- Simplified `internal/fsrs`: named the supported parameter-count constant, deduped
  `CardState`-from-`Outcome` conversion into one `Outcome.CardStateAt` method (removing two
  duplicate copies in `internal/review` and its own tests), and sourced `MaximumInterval` from
  `go-fsrs`'s own default instead of a hardcoded literal ([#125](https://github.com/Jolls/deckshare/issues/125)).
- Simplified `internal/review` and `internal/http/review.go`: renamed `newlimit.go` to `preset.go`
  to match its actual contents, deduped `review_log` ordering/insertion logic and the two GET
  handlers' batch-fetch tail, removed the never-read `Card.Prior`/`Batch.StudyDayEnd` fields and
  the `data-study-day-end` attribute, and deduped `web/static/review.js`'s two "first pending card"
  scans and its dead `confirmedAfter`/`slot.unseen` writes — no behavior change
  ([#126](https://github.com/Jolls/deckshare/issues/126)).
- Introduced `review.ParamsCache`, a shared per-deck FSRS-params memoizer, and moved `GradeBatch`'s
  and `internal/apkg`'s import replay onto it instead of each maintaining its own copy of the same
  cache — no behavior change ([#124](https://github.com/Jolls/deckshare/issues/124),
  [#126](https://github.com/Jolls/deckshare/issues/126)).

### Fixed
- `internal/fsrs`'s `LearningSteps` conversion from the underlying library now saturates instead
  of silently wrapping on an out-of-range value ([#125](https://github.com/Jolls/deckshare/issues/125)).
- Corrected a misleading `resolveHomeDecks` warning message and the
  `UpsertUserCardStateFromReplay` SQL comment, which understated which callers may reach it
  ([#124](https://github.com/Jolls/deckshare/issues/124), [#126](https://github.com/Jolls/deckshare/issues/126)).

### Removed
- Deleted the orphaned `GetCard` query and the unused `takePending` export from
  `window.enshuReview` ([#124](https://github.com/Jolls/deckshare/issues/124),
  [#126](https://github.com/Jolls/deckshare/issues/126)).

## [0.1.32] - 2026-08-26

### Security
- Changing a password now invalidates every session for that account and reissues the acting
  browser's session cookie, so a stolen session no longer survives the one remedy a user has
  ([#123](https://github.com/Jolls/deckshare/issues/123)).
- Added `X-Content-Type-Options: nosniff` and `Referrer-Policy: same-origin` alongside the
  existing CSP ([#123](https://github.com/Jolls/deckshare/issues/123)).

### Fixed
- The reviewer now holds and retries a grade batch rejected with 401 instead of dropping it
  permanently, so an expired or invalidated session no longer silently discards buffered grades
  ([#123](https://github.com/Jolls/deckshare/issues/123)).

### Removed
- Deleted five never-called, unscoped `SELECT * WHERE id = $1` getters (`GetDeck`,
  `GetDeckAccess`, `GetField`, `GetNote`, `GetTemplate`) — the only queries in the data layer that
  read deck-owned content without a `deck_access` join
  ([#122](https://github.com/Jolls/deckshare/issues/122)).
- Turned off sqlc's `emit_interface` and `emit_json_tags`: the generated `Querier` interface had
  no consumer, and no `db.*` struct is ever marshalled
  ([#122](https://github.com/Jolls/deckshare/issues/122)).

### Changed
- Deduplicated `IsUniqueViolation`/`IsForeignKeyViolation` onto one SQLSTATE helper, made
  `SyncNoteCards`'s card-deletion list deterministic, and documented the two `deck_access`-join
  exceptions that lacked a stated reason — no behavior change
  ([#122](https://github.com/Jolls/deckshare/issues/122)).
- Gave the session cookie one constructor so the set and clear paths cannot drift apart on a
  security flag, and moved `formatRetryAfter` next to its only caller
  ([#123](https://github.com/Jolls/deckshare/issues/123)).

## [0.1.31] - 2026-08-20

### Changed
- Deduplicated repeated markup across templates into shared partials (`errorMsg`/`successMsg`,
  "no note types yet", "back to deck", "back to decks") and merged `cmd/seed`'s near-identical
  `seedBasicNotes`/`seedClozeNotes` into one `seedSampleNotes` — no behavior change
  ([#129](https://github.com/Jolls/deckshare/issues/129)).
- Removed the standalone `go vet ./...` step from CI; golangci-lint's `standard` preset already
  runs `govet` ([#129](https://github.com/Jolls/deckshare/issues/129)).

## [0.1.30] - 2026-08-20

### Added
- Card rendering now supports a safe, static-shape SVG subset (`<svg>`, `<g>`, `<path>`, `<rect>`,
  `<circle>`, `<ellipse>`, `<line>`, `<polyline>`, `<polygon>`, geometry plus fill/stroke/opacity
  attributes only), so decorative SVG baked directly into a note-type template — like the
  outline-map hint in the "[BetterVectorMaps] US States" shared deck — renders instead of
  disappearing. Excludes everything that scripts or references another resource (`<script>`,
  `<foreignObject>`, SMIL animation, `<use>`/`<image>`, gradients/patterns/masks); broader SVG
  support is tracked separately.

### Fixed
- `.apkg`/`.colpkg` import now decompresses individual media members that are themselves
  zstd-compressed (Anki's newer "meta" version 3 exports), rather than only the collection and
  media-index members. Previously the raw zstd frame was hashed and stored as the media blob,
  so images 404'd or failed to decode in the browser despite the 0.1.28 media-rendering fix.
  Decompression is only applied when a media member's bytes actually decode as a valid zstd
  frame, so a legitimate file whose leading bytes coincidentally match the zstd magic number is
  left untouched. A media member that genuinely is zstd but exceeds the archive's decompressed-
  size limit is now dropped with a warning instead of silently stored still-compressed.
- `{{#Field}}`/`{{^Field}}` sections and `{{hint:Field}}` no longer treat an image-only field as
  empty. Stripping HTML for the emptiness check turned `<img src="...">` into nothing, so a
  question side gated entirely on an image field (e.g. Ultimate Geography's `{{#Map}}...{{/Map}}`
  "Map - Country" template) rendered blank until "show answer" — the answer side isn't gated the
  same way, so it displayed fine, masking the question-side bug. A field's image `src` now counts
  as content for this check, matching Anki's own "media-only fields aren't empty" rule.

## [0.1.29] - 2026-08-19

### Added
- Per-deck daily review-card limit (`rev.perDay`, default 200), enforced independently of the
  existing `new.perDay` cap, editable from `/decks/{id}/edit`
  ([#115](https://github.com/Jolls/deckshare/issues/115)).
- Configurable per-deck review order (`rev.order`: due date, random, ascending/descending
  intervals) and new/review interleaving (`new.mix`: reviews first, new cards first, or mixed),
  editable from `/decks/{id}/edit`
  ([#116](https://github.com/Jolls/deckshare/issues/116)).

## [0.1.28] - 2026-08-19

### Fixed
- Imported `.apkg` images now render in the reviewer. Note fields keep Anki's raw
  `<img src="filename.jpg">` convention untouched on import; the reviewer's render path now
  resolves each filename against the deck's `media_refs` and rewrites it to `/media/{sha256}`
  before the card reaches the browser, where it previously 404'd against the app's own origin.
- `.apkg` media import now detects MIME type from the original filename's extension first,
  falling back to byte-sniffing only when the extension is unknown. Byte-sniffing alone
  misidentified SVG (XML, no fixed magic bytes) as `text/plain`, which browsers refuse to
  render inside `<img>`.

## [0.1.27] - 2026-08-18

### Fixed
- `.apkg` import no longer rejects `collection.anki21` files where `col.models`' or
  `col.decks`' own `"id"` field is written as a quoted string instead of a number (observed in
  a 2020-vintage AnkiWeb shared deck export) — a strict `int64` field rejected these outright
  even though the map key carrying the same id is always a string.

## [0.1.26] - 2026-08-18

### Fixed
- `ORIGIN` now accepts a comma-separated list of allowed origins, instead of exactly one. A
  single fixed origin couldn't be satisfied by deployments reachable at more than one address at
  once (StartOS exposing the same instance over LAN and Tor simultaneously), so every
  state-changing request — including signup — 403'd from any origin but the one configured
  ([#111](https://github.com/Jolls/deckshare/issues/111))

## [0.1.25] - 2026-08-16

### Added
- Per-deck daily new-card limit: the reviewer's queue now caps never-seen cards at the deck's
  `new cards/day` setting (default 20, Anki's own `new.perDay`), editable from the deck edit
  page, instead of serving every new card in the deck at once
  ([#101](https://github.com/Jolls/deckshare/issues/101))

## [0.1.23] - 2026-08-15

### Added
- One-command local test-DB reset: `.claude/skills/run-app/reset-db.sh` wipes the `pgdata`
  volume, brings Postgres back up, reapplies goose migrations, and seeds a test user with two
  empty decks (`cmd/seed`), replacing the manual `docker compose down -v` reset agents were
  improvising when DB-backed tests failed on stale state
  ([#95](https://github.com/Jolls/deckshare/issues/95))

## [0.1.22] - 2026-08-15

### Added
- New users are seeded with stock **Basic** and **Cloze** note types on signup, matching Anki's
  own out-of-the-box set, so a new user can create a note immediately instead of hand-building a
  note type (and its `qfmt`/`afmt`) from scratch. Best-effort: a seeding failure is logged, never
  blocks or fails signup itself ([#97](https://github.com/Jolls/deckshare/issues/97))
## [0.1.21] - 2026-08-15

### Fixed
- Grading a card in the reviewer never persisted: the batch POST was sent through htmx's
  `hx-vals`/`json-enc` mechanism, which re-evaluates the vals expression a second time to recover
  typed values and, for a 2+ event batch, merges repeated array entries by pushing the array into
  itself — a circular reference that made `JSON.stringify` throw inside htmx's extension, silently
  caught, and fell back to a malformed non-JSON body the server correctly rejected. The batch send
  is now a direct `fetch()` in `review.js`, bypassing htmx's parameter pipeline entirely; the
  now-unused `json-enc` vendored extension was removed. Also: review grading failures (a
  rejected/forbidden result, or the batch POST itself failing) are now shown to the user in the
  reviewer instead of only logged to the browser console, and CSRF/Origin rejections are now
  logged server-side — a session's worth of grades could previously be lost with no visible
  failure and no server-side trace to diagnose it from
  ([#99](https://github.com/Jolls/deckshare/issues/99))

## [0.1.20] - 2026-08-15

### Added
- `GET`/`POST /import/ai`: paste-in import for AI-generated cards — pick a deck + note type,
  copy a generated prompt (with a cloze-depth dial for how much text a cloze card blanks) into
  whatever AI you already use, and paste the reply back in. Parses NDJSON via a streaming JSON
  decoder rather than newline-splitting, so it's insensitive to how the reply is
  separated/wrapped; all-or-nothing per paste, using the same note/card-authoring pipeline as
  manual note creation — no model API call from Enshu itself
  ([#85](https://github.com/Jolls/deckshare/issues/85))

## [0.1.19] - 2026-08-15

### Added
- `/decks` and `/decks/{id}` show a New/Learning/Due queue summary, using the same eligibility
  rules and `can_study` access check as the review queue itself
  ([#80](https://github.com/Jolls/deckshare/issues/80))

## [0.1.18] - 2026-08-15

### Fixed
- Import page's file picker now accepts `.colpkg` as well as `.apkg` — the reader and handler
  already supported both containers, but `accept=".apkg"` hid `.colpkg` files from the OS file
  dialog ([#78](https://github.com/Jolls/deckshare/issues/78))

## [0.1.17] - 2026-08-15

### Added
- `GET`/`POST /settings/fsrs` and `POST /decks/{id}/settings/fsrs`: set the desired-retention
  target, globally or per deck, against FSRS's default parameters (no fitting required). The
  per-deck route is authorised in the upsert query itself — a caller without `can_study` on the
  deck matches no rows and gets a 404 ([#63](https://github.com/Jolls/deckshare/issues/63))

## [0.1.16] - 2026-08-15

### Added
- `GET`/`POST /import`: upload a `.apkg`, synchronous `read -> IR -> db`, redirect to the deck
  the package's cards actually landed in. `ImportResult` now reports a per-deck card tally so the
  handler can pick that deck over an untouched "Default" deck the package might also carry.
  Verified end to end against the real fixture via the actual route
  ([#62](https://github.com/Jolls/deckshare/issues/62))

## [0.1.15] - 2026-08-15

### Added
- `tests/fixtures/apkg/mathematics-schema18.apkg`: the first committed `.apkg` fixture, a real
  schema-18 export used to verify `internal/apkg`'s protobuf field numbers
  ([#61](https://github.com/Jolls/deckshare/issues/61))

### Fixed
- `.apkg` schema-18 import now reads real notetypes/fields/templates/decks/media instead of
  unconditionally failing: `ankischema.go`'s protobuf field numbers are verified against a real
  export, two of them (field font/size) corrected from earlier wrong guesses, `read.go` now
  registers the `unicase` collation the schema's tables require to open at all under
  `modernc.org/sqlite`, and a filtered deck is now detected correctly. RTL/sticky field flags,
  browser-format template overrides, and a deck description remain undecoded (default to zero
  value) pending a fixture that exercises them
  ([#61](https://github.com/Jolls/deckshare/issues/61))

## [0.1.14] - 2026-08-14

### Added
- `internal/media`: filesystem-backed, content-addressed blob store
  (`${MEDIA_ROOT}/<sha[0:2]>/<sha>`), written via temp-file-plus-rename so a concurrent reader
  never observes a partial write ([#60](https://github.com/Jolls/deckshare/issues/60))
- `.apkg` import now writes media into the blob store and records `media_blobs`/`media_refs`
  rows, refing every deck the import touches (the package format doesn't attribute individual
  files to individual decks) ([#60](https://github.com/Jolls/deckshare/issues/60))
- `GET /media/{sha256}`: serves a blob to any user with `can_view` on a deck that references it,
  with long-lived private cache headers ([#60](https://github.com/Jolls/deckshare/issues/60))

### Changed
- `MEDIA_ROOT` is now a required environment variable alongside `DATABASE_URL`
  ([#60](https://github.com/Jolls/deckshare/issues/60))

## [0.1.13] - 2026-08-14

### Added
- `internal/apkg/`: a database → IR → `.apkg` writer (`Export` + `Write`/`WriteFile`), completing
  architecture.md §11's build-order step 8. Always writes schema 11 (the only verified format —
  schema 18 stays reader-only and gated behind [#61](https://github.com/Jolls/deckshare/issues/61)),
  reusing each row's original `anki_id` when one was imported and synthesising one otherwise.
  Reconstructs the Anki `type`/`queue`/`due` triple from `user_card_state` + FSRS `State`, and
  synthesises `col.crt` from the earliest exported review-state due date since Enshu persists no
  package-wide creation instant ([#59](https://github.com/Jolls/deckshare/issues/59))

## [0.1.12] - 2026-08-14

### Added
- `internal/apkg/`: `.apkg`/`.colpkg` reader (legacy zip and modern zstd containers, schema-11
  fully working, schema-18 gated behind unverified protobuf field numbers pending
  [#61](https://github.com/Jolls/deckshare/issues/61)) and an IR → database writer, idempotent on
  `(owner_id, guid)`, filing each card's `deck_id` from that card's own home deck rather than the
  note's (architecture.md §20) ([#58](https://github.com/Jolls/deckshare/issues/58))
- `review.LockCards`, an exported per-`(user, card)` advisory-lock helper shared by the importer
  and `GradeBatch` ([#58](https://github.com/Jolls/deckshare/issues/58))
- Synthetic in-memory `.apkg` fixture builders (`internal/apkg/synthetic_test.go`) covering
  schema 11/18, the zstd container, out-of-order `ord` arrays, a filtered-deck card, and archive
  ceiling violations — no committed binary fixtures, per `tests/fixtures/apkg/README.md`
  ([#58](https://github.com/Jolls/deckshare/issues/58))

### Security
- `.apkg` reading enforces archive ceilings (member count, per-member and total decompressed
  size) and checks a zstd frame's declared size before decompressing, so an uploaded package
  cannot exhaust memory ([#58](https://github.com/Jolls/deckshare/issues/58))

## [0.1.11] - 2026-08-14

### Security
- A global `Content-Security-Policy` (`internal/http/security.go`), set by a middleware wrapping
  outside the auth middleware so it covers CSRF rejections and error responses too. Defence in
  depth behind `internal/render`'s sanitisation for card content that, under a shared deck,
  belongs to another user: `script-src` refuses inline and remote script, `img-src 'self'`
  refuses remote card images (a tracking beacon in the multiuser model — architecture.md §20),
  `frame-ancestors 'none'` refuses framing, and `base-uri 'none'` refuses a `<base>` rewrite of
  relative card media ([#57](https://github.com/Jolls/deckshare/issues/57))

## [0.1.10] - 2026-08-14

### Added
- The reviewer: `internal/review/` (batch precompute over `internal/fsrs`, server-authoritative
  grading, `review_log` replay) and `internal/http/review.go`'s three routes —
  `GET /decks/{id}/review`, `GET /api/reviews/next`, `POST /api/reviews/batch` — implementing
  architecture.md §6 in full: advisory locks acquired in ascending sorted-key order, events
  applied in `reviewed_at` order, idempotency via `review_log.id`, and out-of-order replay
  ([#56](https://github.com/Jolls/deckshare/issues/56))
- `POST /api/reviews/batch`'s route-level test asserting the client cannot write scheduling
  state — extra fields (`stability`, `due`, …) are silently ignored, never stored — the highest
  test-priority item in the repo (CLAUDE.md §10.1) ([#56](https://github.com/Jolls/deckshare/issues/56))
- The reviewer's client-side queue module (`web/static/review.js`, vanilla JS, no build step):
  synchronous grading with no network wait, a local learning-steps requeue heuristic, batched
  send with backoff retry, and htmx-driven refill/send wiring. First JS in the repo — vendored
  htmx + the json-enc extension under `web/static/`, served from a new `GET /static/{path...}`
  route, rather than a CDN ([#56](https://github.com/Jolls/deckshare/issues/56))

## [0.1.9] - 2026-08-14

### Added
- Deck / note-type / note / card CRUD: `internal/http/{decks,notetypes,notes}.go` handlers and
  server-rendered forms/list pages, following docs/routes.md's Decks/Note types/Notes tables
  ([#54](https://github.com/Jolls/deckshare/issues/54))
- Card generation on note create and diff-based card regeneration on note edit
  (`internal/db/cards.go`'s `SyncNoteCards`): one card per template for non-cloze note types, one
  per distinct cloze ordinal for cloze note types; a surviving ordinal's card keeps its id, and
  with it its `user_card_state`/`review_log` history, instead of the drop-and-recreate trap
  docs/schema.md warns against ([#54](https://github.com/Jolls/deckshare/issues/54))
- `internal/render.ClozeOrdinals`, a pure cloze-marker scanner shared by card generation and the
  future rendering engine (#55) ([#54](https://github.com/Jolls/deckshare/issues/54))
- DB-backed regression test for the card-regeneration trap (edit a 3-cloze note; assert a
  surviving card's id and `user_card_state` are untouched) and a composite-FK regression test
  for `notes.owner_id = decks.owner_id` ([#54](https://github.com/Jolls/deckshare/issues/54))
- `internal/render/`: note-type template rendering (§8) — `{{Field}}`, `{{#Field}}`/`{{^Field}}`
  sections, `{{FrontSide}}`, filters (`text`, `furigana`/`kanji`/`kana`, `hint`, `cloze`,
  `type`), special tags (`{{Tags}}`, `{{Type}}`, `{{Deck}}`, `{{Subdeck}}`, `{{Card}}`), and
  cloze fan-out with nested-marker support. `RenderCard(tmpl, note, ordinal, isCloze)` is the
  sole entry point ([#55](https://github.com/Jolls/deckshare/issues/55))
- Card-content HTML sanitisation on render, via a `bluemonday` allowlist policy: no
  non-HTML-parsing-mode elements (`svg`/`math`/`style`/`script`/`textarea`/`title`/…), a URL
  scheme allowlist (`http`/`https`/`mailto`), and a shared CSS value grammar banning any bare
  `(` outside the four colour functions, applied to both inline `style=""` and the note-type CSS
  blob ([#55](https://github.com/Jolls/deckshare/issues/55))
- `internal/render.SanitiseCSS`: note-type CSS-blob sanitisation via `douceur`'s parser —
  property/selector allowlists, the same value grammar as inline styles, all at-rules dropped,
  selectors scoped to `.enshu-card` ([#55](https://github.com/Jolls/deckshare/issues/55))
- `{{type:Field}}` answer-input boundary: rendering leaves an unguessable placeholder (never
  HTML) in `Rendered.HTML`; `TypeAnswerInput`/`TypeAnswerExpected` splice the real widget in
  *after* sanitisation, so the widget can never be sanitised as card content and never needs a
  hole in the allowlist ([#55](https://github.com/Jolls/deckshare/issues/55))

### Changed
- `notes.owner_id = decks.owner_id` is now enforced at the database level: `decks` carries
  `UNIQUE (id, owner_id)` and `notes` a composite `FOREIGN KEY (deck_id, owner_id)` (migration
  `00015`), replacing the query-layer-only convention
  ([#54](https://github.com/Jolls/deckshare/issues/54))
- `GET /` now redirects an authed user straight to `/decks` instead of rendering a placeholder
  home page; `web/templates/home.html` removed ([#54](https://github.com/Jolls/deckshare/issues/54))
- `internal/render.ClozeOrdinals`'s cloze-marker scanner now tracks brace depth, so a nested
  `{{c2::…}}` inside `{{c1::…}}` is recognised correctly instead of truncating at the inner
  marker's close; its exported signature and behaviour on every existing test case are unchanged
  ([#55](https://github.com/Jolls/deckshare/issues/55))

### Security
- Card-content and note-type-CSS sanitisation (see Added, above) is the first place untrusted
  HTML from a note reaches a page — required before any shared-deck rendering path exists, since
  a card's content is *other users'* HTML under the multiuser model
  ([#55](https://github.com/Jolls/deckshare/issues/55))

## [0.1.8] - 2026-08-13

### Added
- `internal/auth/`: signup, login, and logout with a `__Host-`-prefixed session cookie, sliding
  expiration, `argon2id` password hashing, an `Origin`-header CSRF check enforced centrally in
  the auth middleware, per-key rate limiting on login (IP + email) and signup (IP), and an
  in-process ticker that sweeps expired sessions and stale rate-limit buckets hourly
  ([#52](https://github.com/Jolls/deckshare/issues/52))
- `/settings` account routes: profile (display name, timezone, day-start hour) and password
  change ([#52](https://github.com/Jolls/deckshare/issues/52))
- First server-rendered HTML templates (`web/templates/`): login, signup, home, and settings
  pages over a shared layout, Pico CSS from CDN ([#52](https://github.com/Jolls/deckshare/issues/52))
- `internal/fsrs/`: pure wrapper over `go-fsrs` v4 (FSRS-6) with `Schedule` (grade-time recompute)
  and `PreviewAll` (batch-preview precompute over all four ratings), explicit `fsrs_version`/weight
  count/finite-weight/`desired_retention` validation ahead of the library, fuzz forced off for
  batch-preview/grade-time determinism, and an `ElapsedDays` helper matching go-fsrs's own
  calendar-day-boundary semantics ([#53](https://github.com/Jolls/deckshare/issues/53))
- Property-based batch-preview/grade-time consistency test (CLAUDE.md §10.2, this repo's
  second-highest testing priority) over 500 random review sequences, plus determinism tests for
  `Schedule` and full-sequence replay ([#53](https://github.com/Jolls/deckshare/issues/53))

### Security
- Timing-safe login (a fixed dummy `argon2id` hash for unknown accounts, compared unconditionally)
  and timing-safe signup (existence check and password hash run unconditionally and in parallel)
  ([#52](https://github.com/Jolls/deckshare/issues/52))
- Rate limiting on `POST /settings/password`, keyed per-user, closing a brute-force gap on
  `current_password` that the initial pass missed ([#52](https://github.com/Jolls/deckshare/issues/52))
- Login's per-email rate limit now keys on the lower-cased address, matching the case-insensitive
  account lookup -- previously an attacker could rotate email casing for a fresh 5-attempt budget
  per variant ([#52](https://github.com/Jolls/deckshare/issues/52))

## [0.1.7] - 2026-08-11

### Added
- Full schema as 14 `goose` migrations, one per table, and `sqlc`-generated models/queries
  ([#50](https://github.com/Jolls/deckshare/issues/50))
- CI Postgres service (`postgres:18`) that applies the migrations to a fresh database and
  verifies `sqlc generate` matches the committed `internal/db/` output on every push and PR
  ([#50](https://github.com/Jolls/deckshare/issues/50))
- Deletion policy: deck delete removes the deck's cards and any note left with no cards anywhere,
  re-homing notes whose cards survive in other decks; `internal/db/deletion.go` runs it as an
  ordered transaction ([#51](https://github.com/Jolls/deckshare/issues/51))
- Last-`can_manage_access`/`can_delete`-holder guard on `deck_access`, enforced in the query layer
  under a deck row lock ([#51](https://github.com/Jolls/deckshare/issues/51))
- DB-backed tests for the cascade graph, the deck-delete procedure, and the access guard
  ([#51](https://github.com/Jolls/deckshare/issues/51))

### Changed
- `compose.yaml`'s dev database bumped `postgres:16` → `postgres:18`, enabling native
  `uuidv7()` as a `DEFAULT` safety net on every `uuid` primary key alongside the
  application-generated id ([#50](https://github.com/Jolls/deckshare/issues/50))
- `internal/db/db.go` renamed to `internal/db/pool.go` so `sqlc generate` (which writes its own
  `db.go`) no longer overwrites the hand-written connection pool code
  ([#50](https://github.com/Jolls/deckshare/issues/50))
- Foreign keys carry their terminal `ON DELETE` behaviour instead of the blanket `RESTRICT`:
  sessions, fields, templates, `deck_access.deck_id`, `cards.note_id`/`deck_id`,
  `user_card_state.card_id`, per-deck `user_fsrs_params`, and `media_refs.deck_id` cascade;
  everything user-owned restricts ([#51](https://github.com/Jolls/deckshare/issues/51))
- `review_log.card_id` is no longer a foreign key — the column, its index, and the re-import dedup
  key are unchanged, and no `review_log` row is deletable by any path. This is what makes a studied
  deck deletable without a `DELETE` over training data, and it matches Anki's own `revlog.cid`
  ([#51](https://github.com/Jolls/deckshare/issues/51))

### Removed
- User deletion as a reachable operation: blocked at the FK level pending an account-closure
  design ([#51](https://github.com/Jolls/deckshare/issues/51))

## [0.1.6] - 2026-08-11

### Added
- Go module scaffold: `cmd/enshu/` entrypoint (config from env, DB pool, graceful shutdown) and
  the `internal/` package skeleton from architecture.md §4 ([#49](https://github.com/Jolls/deckshare/issues/49))
- `sqlc` wired to generate from `migrations/` + `internal/db/queries/`; `goose` wired to
  `migrations/` for schema migrations
- `golangci-lint` v2 config (`standard` linter set)
- Multi-arch `Dockerfile` (`GOOS`/`GOARCH` cross-compile, distroless runtime image)
- GitHub Actions CI: `go build`, `go vet`, `golangci-lint run`, `go test ./...` on push and PR

## [0.1.5] - 2026-08-10

Documentation only. Reconciles the docs with a ground-up stack re-evaluation
(`docs/plans/architecture-reconsidered.md`) that found FSRS never needs to run in the browser —
a card's outcome under each rating is a pure function of its state at batch-fetch time, so the
server can precompute all four and ship them as data — which removed the reasoning that
originally picked TypeScript end to end. No Go code has been written; the previously-merged
TypeScript/SvelteKit implementation is superseded, not migrated.

### Changed
- Server stack: TypeScript/SvelteKit/Drizzle → Go/`sqlc`, server-rendered HTML. PostgreSQL is
  unchanged — it was never a TypeScript-specific choice
- Scheduling: `ts-fsrs` (client + server) → `go-fsrs` (server-side only, via `Repeat()` for
  batch-preview and grading alike)
- CLAUDE.md invariants §2.6/§2.7 reworded: the client looks up a precomputed rating branch
  instead of computing FSRS locally, and asserts only `{id, cardId, rating, reviewedAt,
  durationMs}` — there is no `predicted` field to compare
- `docs/architecture.md` §6 rewritten around the precompute-once/look-up-and-grade contract;
  §1, §3, §4, §7, §8, §11, §12, §20 updated to match
- README's stack table and "why TypeScript" section replaced with the Go rationale; `enshu.md`
  follows
- CLAUDE.md §9/§10/§14/§16/§17 updated for Go tooling and the new testing surface
  (batch-preview/grade-time consistency replaces client/server FSRS parity)
- Deeper-reference docs (`docs/schema.md`, `docs/apkg-format.md`, `docs/anki-schema.md`) no
  longer cite `drizzle-kit`, `better-sqlite3`, or TypeScript file paths — pointed at the Go
  repo layout instead, and the `better-sqlite3` collation caveat is marked unverified under
  the new `modernc.org/sqlite` driver rather than restated as fact
- architecture.md §12's remaining scaffold-blocking open questions settled: `html/template`
  over `templ` (no runtime/UX difference — the reviewer's felt latency is a client-side JS
  property, not a rendering one; decided on dependency count and contributor accessibility
  instead), `goose` for migrations (plain SQL files fit CLAUDE.md §9's "committed, immutable,
  fix forward" convention more directly than `atlas`'s declarative-diff model), and
  `alexedwards/argon2id` for password hashing. Also newly recorded: Go 1.26, `golangci-lint`
  v2 with the `standard` linter set, and GitHub Actions for CI. §4's package layout confirmed
  as the scaffold target rather than illustrative
- Filed 15 Go-track issues (#49–#63) against architecture.md §11's Phase 1 build order, plus a
  tracking issue (#64), now that all TS-era issues are closed as superseded. `architecture.md`,
  `routes.md`, and `schema.md` repointed from the closed #15/#34 to their live replacements
  (#51, #60)
- `tests/fixtures/apkg/README.md`: replaced the vague "collect fixtures early" reminder with a
  concrete four-export plan covering every dimension `apkg-format.md`'s Fixtures section asks
  for from one small hand-built Anki collection, and reframed the synthetic-fixture builder as
  Go test-helper code belonging to #58, not a standalone script producing committed binaries —
  a synthetic schema-18 fixture built ahead of a real one would just bake today's unverified
  spec guesses into something that looks authoritative

### Removed
- The `predicted`-field / divergence-counter design (architecture.md §6, CLAUDE.md §17) — with
  a single server-side FSRS implementation there is nothing to diverge from

## [0.1.4] - 2026-08-10

### Changed
- Grading is server-authoritative in the code, not only in the docs (CLAUDE.md §2.7). A client now asserts `{ id, cardId, rating, reviewedAt, durationMs }` and nothing else; `applyReviewBatch` reads the stored `user_card_state`, schedules the grade itself through `$lib/fsrs`, and writes *its own* numbers to `review_log` and `user_card_state` ([#39](https://github.com/Jolls/deckshare/issues/39))
- The client's local FSRS result travels as `predicted` — compared against the server's answer, never stored, never authoritative. §2.6 is unchanged: grading is still synchronous and local, and the UI never awaits the network ([#39](https://github.com/Jolls/deckshare/issues/39))
- `/api/reviews/batch` responds with the server's post-review state per event, so a client can reconcile its queue ([#39](https://github.com/Jolls/deckshare/issues/39))
- `review_log`'s FSRS columns come off `ts-fsrs`' own review log rather than being projected from the client's `stateBefore`/`stateAfter` ([#39](https://github.com/Jolls/deckshare/issues/39))
- Write-queue batches are sorted by review time before scheduling, and an event already present in `review_log` is skipped outright — a retry no longer reschedules from the row it advanced ([#39](https://github.com/Jolls/deckshare/issues/39))
- A batch whose reviews predate the stored `last_review` is replayed from `review_log` rather than folded onto the stored row, so out-of-order arrival converges instead of recording a `*_before` the card was never in ([#39](https://github.com/Jolls/deckshare/issues/39))

### Security
- `applyReviewBatch` takes a per-`(user, card)` advisory lock for the transaction. Scheduling server-side makes each grade a read-modify-write, and two concurrent batches for one card (two tabs, a redelivered POST) would otherwise both schedule from the same state and silently drop a review ([#39](https://github.com/Jolls/deckshare/issues/39))
- `/api/reviews/batch` refuses a `reviewedAt` more than five minutes ahead of server time. Unbounded it both poisons the server's schedule and writes a `last_review` far enough ahead to freeze that card behind the §6 guard permanently ([#39](https://github.com/Jolls/deckshare/issues/39))
- The retry-skip lookup is global rather than scoped to `user_id`, matching `review_log.id`'s primary key. Scoped, a colliding id would have been dropped by `ON CONFLICT` while its `user_card_state` write still landed — state with no backing log row ([#39](https://github.com/Jolls/deckshare/issues/39))

### Added
- `src/lib/server/fsrs/divergence.ts`: the §6 comparison (`state`/`reps`/`lapses` exact, `stability`/`difficulty` within `1e-6`, `due` to the second), a structured log line naming both `fsrs_version`s, and a process-lifetime counter. No table — the expected rate is zero, so it is an alert condition ([#39](https://github.com/Jolls/deckshare/issues/39))
- CLAUDE.md §10.1 coverage, the repo's top testing priority: a grade whose `predicted` block is hostile rather than merely stale stores the server's value, keeps `review_log` clean, and raises one divergence per event ([#39](https://github.com/Jolls/deckshare/issues/39))

### Removed
- The write queue's `localStorage` durability. It existed to serve offline study, which architecture.md §11 rules out; the idempotent endpoint and client-generated event ids stay ([#39](https://github.com/Jolls/deckshare/issues/39))

## [0.1.3] - 2026-08-09

Documentation only. A fundamentals pass ahead of the code that implements it — see
`docs/architecture.md` §1 for what the code still contradicts and why that is deliberate.

### Changed
- Grading is server-authoritative. New invariant CLAUDE.md §2.7: a client asserts which card, which rating and when, and the server derives everything downstream of that, storing its own result and comparing the client's for divergence. §2.6 is unchanged — the client still schedules locally and the UI never waits on the network
- `docs/architecture.md` §6 rewritten around that contract: the wire payload, the recompute-compare-store server path, and a divergence policy (structured log plus counter, no table, since the expected rate is zero)
- CLAUDE.md §10 testing priorities reordered — "the client cannot write scheduling state" is now first, above FSRS wrapper parity, because a parity break is now a *caught* divergence rather than silent corruption
- No cross-user read is possible without a `deck_access` row, with no exceptions (CLAUDE.md §9). Replaces the `visibility = 'public'` carve-out with a single authorisation path
- README, `enshu.md`, `docs/schema.md`, and `docs/schema-diagram.md` follow the above; the stale "design doc only, no code yet" status line is replaced with the real one
- CLAUDE.md split in two: it keeps the working rules, the invariants, and the process, while the descriptive half — state, stack, layout, protocols, roadmap, glossary — moves to `docs/architecture.md`. Section numbers are one space shared across both files rather than restarted, so every existing `§N` reference still resolves; CLAUDE.md's preamble carries the map
- New invariant CLAUDE.md §2.10: follow Anki's model unless multiuser forces a change. Divergence is what needs justifying, not conformance, and the test is whether a difference traces back to the content/progress seam (§2.1). `docs/architecture.md` §20 is the register of where we differ and why — including one entry that does *not* pass the test, the importer flattening a note's cards to a single deck
- Recorded in architecture.md §20 that the importer's one-note-one-deck flattening has an expired justification: it was required by `UNIQUE (deck_id, guid)`, which #32 replaced with `UNIQUE (owner_id, guid)`. `IrCard.deckAnkiId` already carries per-card decks, so the resolution belongs to #33 and needs no migration
- §2.5 states explicitly that `review_log` mirrors Anki's `revlog`: append-only, one row per answer, never rolled up into a running total, which is what lets a years-old collection still be refitted
- `docs/anki-schema.md` and `docs/anki-schema-diagram.md` wired into the doc map — CLAUDE.md's reference list, architecture.md's §4 layout tree, and a routing table at the head of §7 that says which of the three Anki-facing docs answers which question
- §13's trademark rule redrawn along descriptive-versus-brand use rather than banning the word `AnkiWeb` outright, which as written forbade the README's own trademark section from naming its subject
- `docs/schema.md` no longer calls the media storage backend undecided; it is filesystem, content-addressed, and matches architecture.md §12
- architecture.md §12 no longer claims the media store is implemented in `src/lib/server/media/store.ts` — that path does not exist and [#34](https://github.com/Jolls/deckshare/issues/34) is open

### Removed
- Full offline study, as a roadmap item. Not deferred — not intended. Local grading is a latency property, not a step toward offline, and `review_log` plus the replay path keep the option open if it ever earns its keep
- Deck forking and the public deck directory. Sharing through `deck_access` covers co-authoring and the classroom. Recorded alongside them: export-then-reimport is *not* a substitute for forking, because reimport mints new `cards` rows and `user_card_state` is keyed by `card_id`
- `decks.visibility` and `decks.forked_from_deck_id` from the schema documentation (the columns themselves still need a migration)
- The deck-content licensing open question, closed by dropping the directory — Enshu never redistributes deck content, so there is no catalogue to attach per-deck licence metadata to

## [0.1.2] - 2026-08-08
### Added
- Isomorphic `lib/fsrs/` wrapper over `ts-fsrs` — pure functions, no DB, no `fetch`, no browser globals, so client and server schedule identically ([#5](https://github.com/Jolls/deckshare/issues/5))
- `lib/render/` note-type template engine: `{{Field}}`, `{{#Field}}`/`{{^Field}}` conditionals, `{{FrontSide}}`, filters, and cloze fan-out by ordinal ([#12](https://github.com/Jolls/deckshare/issues/12))
- Auth + accounts: `argon2id` password hashing, sessions keyed by the SHA-256 hash of the cookie token, `Origin`-header CSRF checks, and login rate limiting ([#7](https://github.com/Jolls/deckshare/issues/7))
- Deck / note-type / note / card CRUD query layer and JSON API routes, with `deck_access` authorisation enforced at the query layer ([#8](https://github.com/Jolls/deckshare/issues/8))
- `.apkg` / `.colpkg` reader: package → intermediate representation, covering collection schemas 11 and 18+, the legacy and zstd containers, and content-addressed media ([#9](https://github.com/Jolls/deckshare/issues/9))
- Synthetic `.apkg` fixtures built to `docs/apkg-format.md`, pending real Anki exports ([#9](https://github.com/Jolls/deckshare/issues/9))
- Collection-member preference regression test: a package carrying both `collection.anki21` and a one-note `collection.anki2` downgrade stub must read the former ([#9](https://github.com/Jolls/deckshare/issues/9))
- The reviewer and the write queue: one-request session start, synchronous local grading, a durable `localStorage` queue draining to an idempotent `POST /api/reviews/batch`, and the server-side `review_log` recompute path ([#13](https://github.com/Jolls/deckshare/issues/13))
- `defaultFsrsParams()` — the `ts-fsrs` defaults a user schedules with before their first optimiser fit ([#13](https://github.com/Jolls/deckshare/issues/13))
- Browser-facing signup, login, and logout pages wrapping the existing `/(auth)/*` JSON endpoints, with client-side validation mirroring the server's email/password rules ([#28](https://github.com/Jolls/deckshare/issues/28))
- Deck list/create, an auto-seeded default "Basic" note type, add-note form, and note list/delete pages under `src/routes/(app)/decks/` — the minimum UI to create study material without `curl` ([#29](https://github.com/Jolls/deckshare/issues/29))
- Re-import dedup keys: `UNIQUE (owner_id, name)` on `decks` and `note_types`, `notes.owner_id` with `UNIQUE (owner_id, guid)`, and `review_log.anki_id` with `UNIQUE (user_id, card_id, anki_id)` ([#32](https://github.com/Jolls/deckshare/issues/32))
- `decks.anki_id`, for `.apkg` round-trip export fidelity ([#32](https://github.com/Jolls/deckshare/issues/32))
- `DuplicateNameError` → HTTP 409 on the deck and note-type create/rename endpoints, now that a name is a uniqueness key ([#32](https://github.com/Jolls/deckshare/issues/32))

### Changed
- Note identity is per owner, not per deck: `notes (deck_id, guid)` → `notes (owner_id, guid)`, with a plain `notes (deck_id)` index kept for deck-scoped queries. Amends the CLAUDE.md §2.2 invariant — `guid` is globally unique in Anki, so a deck-scoped key made note idempotency depend on deck dedup landing first ([#32](https://github.com/Jolls/deckshare/issues/32))
- Deck and note-type re-import dedup on name rather than `anki_id`: Anki ids are per-collection (deck id 1 is `Default` in every collection), so an `anki_id` key would silently merge two unrelated imported decks and two different note types ([#32](https://github.com/Jolls/deckshare/issues/32))

### Fixed
- `docs/apkg-format.md`: `cards.due` has three meanings discriminated by `queue`, not two by `type`, and `cards.odue` shadows it entirely for cards in a filtered deck; the negative-`ivl` seconds encoding also applies to `revlog`; schema-18 configs are protobuf; deck-name separators and field ordering differ per schema; the modern media index is protobuf ([#9](https://github.com/Jolls/deckshare/issues/9))

### Security
- Card content is sanitised on render — note HTML is user-authored and, under shared decks, *other users'* HTML ([#6](https://github.com/Jolls/deckshare/issues/6))
- `.apkg` reading enforces archive ceilings (member count, per-member and total decompressed size) and checks a zstd frame's declared size before decompressing, so an uploaded package cannot exhaust memory ([#9](https://github.com/Jolls/deckshare/issues/9))

## [0.1.1] - 2026-08-07
### Added
- Full data model in Drizzle: content tables, `deck_access`, `user_card_state`, append-only `review_log`, `user_fsrs_params`, and content-addressed media ([#4](https://github.com/Jolls/deckshare/issues/4))
- `studyDayStart()` / `studyDayEnd()` — per-user 04:00-local study-day boundary computed in SQL ([#4](https://github.com/Jolls/deckshare/issues/4))
- Isomorphic `uuidv7()` for client-generated, time-ordered ids ([#4](https://github.com/Jolls/deckshare/issues/4))

### Removed
- The scaffold's placeholder `task` table ([#4](https://github.com/Jolls/deckshare/issues/4))

## [0.1.0] - 2026-08-07
### Added
- SvelteKit + TypeScript (strict) scaffold: ESLint, Prettier, Vitest, Playwright, Drizzle + PostgreSQL, CI ([#3](https://github.com/Jolls/deckshare/issues/3))

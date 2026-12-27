# HTTP routes

The planned route surface for `internal/http/` (architecture.md §4). **Nothing here is built** —
no Go code exists yet (architecture.md §1) — this is the target the scaffold session converges
on, not a description of running code. Update it in the same PR as any handler that adds,
renames, or removes a route.

Read [architecture.md §6](architecture.md#6-the-review-loop) first for the reviewer — the
contract for `POST /api/reviews/batch` is pinned down there in full and is not repeated here.

---

## Conventions

- **Pattern syntax is Go 1.22+ `net/http.ServeMux`**: `METHOD /path/{param}`. No router
  library (architecture.md §3: "no web framework required").
- **No client-side fetch except the reviewer's JS island** (§6). Every other route is a
  server-rendered page and a plain HTML form, and forms only speak GET/POST — so non-idempotent
  actions get their own POST path rather than a method override: `POST /x/{id}/edit`,
  `POST /x/{id}/delete`.
- **Auth**: every route requires a valid, unlocked session unless marked **public** or **locked too**
  ([#180](https://github.com/Jolls/deckshare/issues/180)).
- **Every POST form names the account that opened it**, as `?u=<user id>` on its `action` or
  `formaction`; the reviewer's requests do too. `internal/http/account_guard.go` answers **409** with
  nothing written when a POST's `u` is not the signed-in account: a page for a browser form, JSON for
  a script (architecture.md §6, [#358](https://github.com/Jolls/deckshare/issues/358)). The forms that
  must work from a stale page leave it out: `/login`, `/signup`, `/reset-password`, `/logout`,
  `/logout/all`, `/accounts/switch`, `/accounts/remove`, `/lock`, `/lock/unlock`.
- **Permission** lists the `deck_access` flag(s) the query layer must check (CLAUDE.md §9) —
  never a handler-level guard alone. `deck_access` grants seven independent booleans per
  `(user_id, deck_id)` — `can_view`, `can_study`, `can_edit_content`, `can_edit_settings`,
  `can_manage_access`, `can_delete`, `can_view_progress` — not a role enum; see
  [schema.md](schema.md) for what each one grants. A route can require more than one flag. Blank
  means not deck-scoped: session-only, or gated by row ownership instead (e.g. a note type's
  `owner_id`).
- **Phase / step** cites architecture.md §11's build order, so route work can be sequenced
  against it.
- **Response headers are global, not per-route.** `internal/http/security.go`'s `securityHeaders`
  middleware sets the `Content-Security-Policy` on every response, wrapping outside the auth
  middleware so rejected requests carry it too. A new route inherits it with no action; a route
  that needs a *different* policy does not exist and should be discussed before one is added.

---

## Auth — `auth.go` (Phase 1, step 3) -- built (#52)

| Method | Path | Auth | Purpose |
|---|---|---|---|
| GET | `/signup` | public | Signup form (404 when `SIGNUP_MODE=closed`) |
| POST | `/signup` | public | Create account, `argon2id`-hash password, start session (403 when `SIGNUP_MODE=closed`) |
| GET | `/login` | public | Login form. Redirects to `/decks` when signed in, unless `?add=1` (#179), which adds an account to this browser |
| POST | `/login` | public | Verify credentials, create session (cookie: hashed token, §12). With a live session cookie, the new session joins that browser's set (#179) |
| POST | `/logout` | session | Sign the active account out. Switches to the browser's most recently used unlocked account and redirects to `/decks`; with only locked ones left, that leads to the lock screen; with none, clears the cookie and redirects to `/login` |
| POST | `/logout/all` | locked too | Sign every account out of this browser |
| GET | `/accounts/menu` | session | htmx fragment: the accounts signed in on this browser. `no-store` |
| POST | `/accounts/switch` | session | Body `user_id`. Switch account with no password, 303 to `/decks`. 403 if it is locked or has no live session in this browser's set, with no hint whether it exists |
| POST | `/accounts/remove` | session | Body `user_id`. Sign one account out of this browser. Not signed in here is a no-op; the active account behaves as `POST /logout` |
| POST | `/lock` | session | Lock every account signed in on this browser, 303 to `/lock` (#180) |
| GET | `/lock` | locked too | The lock screen: name and password for each locked account, never the email. `no-store`. 303 to `/decks` if no account here is locked |
| POST | `/lock/unlock` | locked too | Body `user_id`, `password`. Unlock that account alone and switch to it, 303 to `/decks`. One flat 401 for a wrong password, an account not in this browser and an expired session; 429 after 5 failed tries per account or 20 per IP in 15 minutes |
| GET | `/reset-password` | public | Render the set-new-password form for a valid operator-issued token (#225). The token is never minted over HTTP — only by the operator CLI. Peeks, never consumes |
| POST | `/reset-password` | public | Consume the one-time token, set the password, purge every session for the account, start a fresh one (same transaction as `POST /settings/password`) |
| GET | `/` | session | Redirects to `/decks` (step 5, #54) |

---

## Decks — `decks.go` (Phase 1, step 5) -- built (#54)

| Method | Path | Permission | Purpose |
|---|---|---|---|
| GET | `/decks` | — | List decks reachable via `deck_access`, with the caller's streak and today's star (#336) |
| GET | `/decks/new` | — | New-deck form |
| POST | `/decks` | — | Create deck; creator gets a `deck_access` row with all seven flags true |
| GET | `/decks/{id}` | `can_view` | Detail: notes list (with each note's assigned lesson), note/card counts, and — on a deck with a class calendar (#242) — the calendar view: each meeting's date, how many notes it holds, and whether it has unlocked on the viewer's own clock, plus the next-unlock line ("Lesson 4 unlocks Thursday, 9 October 2026") when material is still waiting behind the gate ([#243](https://github.com/Jolls/deckshare/issues/243)). Due counts deferred to step 7 (the reviewer) — they need `StudyDayStart`/`StudyDayEnd`, which don't exist yet, and there are no `user_card_state` rows at all before step 7 regardless |
| GET | `/decks/{id}/edit` | `can_edit_settings` | Edit form: name, description, new-cards-per-day (#101), and the class calendar (#242) — start date, meeting weekdays, no-class dates |
| POST | `/decks/{id}/edit` | `can_edit_settings` | Update name, description, new-cards-per-day (#101), and the class calendar (#242). The calendar is the only preset key a form can **delete** rather than overwrite, so deletion is its own control (`calendar_clear`): an entirely empty calendar section leaves the setting untouched, and a start date missing while meeting days are ticked is an incomplete calendar (400), never a silent removal |
| POST | `/decks/{id}/delete` | `can_view`, `can_delete` | Delete deck, its cards, and any note left with no cards anywhere; notes with cards in other decks are re-homed. Query layer: `db.DeleteDeck` requires both flags — `can_view` is normally granted alongside every other flag by convention (schema.md), and requiring it here keeps a caller who somehow holds `can_delete` without `can_view` from learning the deck exists via a different error shape ([#51](https://github.com/Jolls/deckshare/issues/51)); handler is Phase 1 step 5 |

---

## Note types — `notetypes.go` (Phase 1, step 5) -- built (#54)

`note_types.owner_id` is a namespace key only (`UNIQUE (owner_id, name)`, re-import idempotence)
— it is never consulted for authorization. Authority instead derives from the decks whose notes
use the note type (docs/plans/192-note-type-authority.md), so a note type is reusable across
every deck that can reach it, not just its owner's:

- **READABLE** (read access below): owns it, or holds `can_view` on any deck holding a note that
  uses it.
- **WRITABLE** (write access below): holds `can_view`+`can_edit_content` on *every* deck holding
  a note that uses it, and (some note uses it, or the caller owns it) — a note type backing zero
  notes has no decks to check, so WRITABLE there falls through to ownership.

| Method | Path | Access | Purpose |
|---|---|---|---|
| GET | `/note-types` | READABLE | List note types: an editable section (WRITABLE) and a read-only section for the rest, each read-only row explaining why (a blocking deck named if visible, counted if not) |
| GET | `/note-types/new` | — | New note-type form (fields + templates builder) |
| POST | `/note-types` | — | Create |
| GET | `/note-types/{id}/edit` | READABLE | Edit form if WRITABLE, else a read-only view (fields/templates/CSS shown, no submit) |
| POST | `/note-types/{id}/edit` | WRITABLE | Update name/css, the sort field and each field's right-to-left setting (#224), and remap fields/templates: rename, reorder, remove, and add, in any combination (#89). **A removal or reorder while the note type has any notes shows a confirmation page** (note count, the affected decks by name — safe by construction, WRITABLE implies `can_view` on all of them — and other-user count, what's discarded) before applying — a field removal permanently discards that field's content from every note; a template removal hard-deletes its cards (`user_card_state` cascades, `review_log` survives orphaned). Applies immediately, no confirmation, for a pure rename/append or for any change while the note type has zero notes |
| POST | `/note-types/{id}/delete` | owns row | Delete — stays owner-scoped rather than WRITABLE (a note type with no notes has no decks, so WRITABLE would fall through to the owner anyway, and staying owner-scoped keeps the existing `notes.note_type_id ON DELETE RESTRICT` 23503 -> 409 error shape instead of a 404); `fields` and `templates` cascade |

**The frozen case** — a note type spanning two decks with no common editor, reachable via
`MoveNote` — denies WRITABLE to everyone, including the owner. Fail-closed and accepted for now;
the escape hatch ("make a copy for this deck") is tracked separately in
[#203](https://github.com/Jolls/deckshare/issues/203).

---

## Notes — `notes.go` (Phase 1, step 5) -- built (#54)

Cards have **no routes of their own** — they're generated from a note × its note type's
templates (one per template, N per cloze ordinal — architecture.md §8) and destroyed/regenerated
as a side effect of note writes.

| Method | Path | Permission | Purpose |
|---|---|---|---|
| GET | `/notes` | `can_view` per deck | Browse and search notes across decks ([#227](https://github.com/Jolls/deckshare/issues/227)), `browse.go`. Optional `q` (every word must be in some field's plain text), `tag` (a tag or its parent; every one must match; at most ten of each), `deck_id`, and `before` (paging: the last note id shown). A deck the user can't view gives the same empty result as one that doesn't exist |
| GET | `/decks/{deckId}/notes/new` | `can_edit_content` | New-note form (choose note type, fill fields) |
| POST | `/decks/{deckId}/notes` | `can_edit_content` | Create note; generates its cards |
| GET | `/notes/{id}/edit` | `can_edit_content` | Edit form |
| POST | `/notes/{id}/edit` | `can_edit_content` | Update fields/tags; regenerates cards if cloze ordinals changed |
| POST | `/notes/{id}/delete` | `can_edit_content` | Delete note and its cards — `cards.note_id ON DELETE CASCADE`, a single-statement delete; `review_log` rows for the deleted cards persist |
| POST | `/notes/{id}/move` | `can_edit_content` | Change `deck_id`; must also update denormalised `owner_id` (schema.md, "must not drift") |
| POST | `/notes/{id}/preview` | `can_edit_content` | Render the note's card(s) from the posted (possibly unsaved) field values; writes nothing |
| POST | `/decks/{deckId}/notes/preview` | `can_edit_content` | Same, for the new-note form before the note exists |
| POST | `/decks/{deckId}/notes/bulk-delete` | `can_edit_content` | Delete the checkbox selection from the notes list ([#241](https://github.com/Jolls/deckshare/issues/241)) |
| POST | `/decks/{deckId}/notes/bulk-tag-add` | `can_edit_content` | Add tags to the selection, idempotently (#241) |
| POST | `/decks/{deckId}/notes/bulk-tag-remove` | `can_edit_content` | Remove tags from the selection, idempotently (#241) |
| POST | `/decks/{deckId}/notes/bulk-release-day` | `can_edit_content` | Assign the selection to a class day ([#242](https://github.com/Jolls/deckshare/issues/242)); a blank `release_day` means lesson 0, i.e. un-assigned and available immediately. Content, not settings — the lesson map is content, the calendar it resolves against is a setting |

Every bulk route scopes to `n.deck_id = {deckId}` as well as joining `deck_access` per row, so a
note id smuggled in from another deck — even one the caller can legitimately edit — is silently
excluded rather than acted on, and a selection larger than one page is rejected outright (#241).

The deck-detail notes list (`GET /decks/{id}`, above) is paginated in teaching order —
`(import_due_position, id)`, the order new cards are actually introduced in, not
`modified_at DESC` — via an opaque keyset cursor, `?notesCursor=`
([#90](https://github.com/Jolls/deckshare/issues/90)). Keyset rather than offset: bulk-editing
the list mutates `modified_at`, which would reshuffle an offset page mid-edit, while
`import_due_position` is written only when a card is created or imported ([#240](https://github.com/Jolls/deckshare/issues/240)), never by a note edit.

---

## Review — `review.go` (Phase 1, step 7) -- built (#56)

The core loop — full contract in architecture.md §6. Table here is deliberately thin; don't
duplicate the pseudocode.

| Method | Path | Permission | Purpose |
|---|---|---|---|
| GET | `/decks/{id}/review` | `can_view` + `can_study` | Reviewer page. First batch (20 cards), the precomputed 4-rating outcome per card, and the user's FSRS params are rendered inline in the response — no separate request for card 1 (§6). On a paced deck with a locked lesson still pending, the empty state also names the date it opens (#243). Its batch carries the deck's "left today" count (`data-left`) for the progress bar (#331) |
| GET | `/study` | `can_view` + `can_study` per contributing deck | "Study All" (#169): a one-shot mix across every deck the user can study, each deck's slice built via the same per-deck batch path as `/decks/{id}/review` (own FSRS params, own priority/order, capped at its own `rev.perDay`), concatenated and shuffled. `Exhausted` is always `true` — no refill, no cursor, no `deck` query param |
| GET | `/api/reviews/next` | `can_view` + `can_study` | Refill batch, **HTML fragment** (the shared hidden-card partial, not JSON — §6: "not a client-side template driven by JSON"). The fetch that opens a "Keep studying" round (`extraRounds` > 0, empty `cursor`) also carries that round's card count for the progress bar (#331). Opaque keyset cursor + deck id, query params `deck`/`cursor`; the cursor's shape follows the
deck's `rev.order`/`priority` preset — `(group_bit, sort_key, cardId)` for the single-query
modes, a pair of independent sub-cursors for `mixed` (§6, `internal/review/types.go`'s `Cursor`);
server excludes cards already reviewed this study day (§6). **401 JSON**, not the usual `RequireUser` redirect, on no session — an XHR hitting a login-page redirect would silently lose the request. Optional query param `extraRounds` (int, default 0, clamped server-side to `maxExtraRounds` = 20, #172): grants that many additional full daily presets for this fetch ("Keep studying"), never changes what is stored. 409 when `?u=` names another account (#179) |
| POST | `/api/reviews/batch` | `can_view` + `can_study` | Grade. `{events:[{id,cardId,rating,reviewedAt,durationMs}]}` — exactly these fields, idempotent, returns `{results:[{id,cardId,status,after,preview}]}` per event (`status` ∈ `applied\|duplicate\|forbidden\|rejected`, always HTTP 200 once authenticated — a single bad event must not wedge the rest of the batch; `preview` = the four rating branches recomputed from `after`, display-only, so a card the client requeued in-session can be relabelled — absent on forbidden/rejected). Same 401-JSON auth posture as `/api/reviews/next`. See §6 for the full authorise/recompute/store sequence and the concurrency mechanisms. Optional query param `u` (uuid, #178): the acting account the client believes it is grading as — a mismatch against the session user answers **409** and writes nothing, an absent value is tolerated. Rejection-only; it can never cause or shape a write (§2.7) After the grades commit, records any star points 3–5 they earned today (`study_day_goals`, #336); the request and response are unchanged, and a failure there is only logged. |
| GET | `/static/{path...}` | public | Vendored htmx, Alpine, Pico CSS and the app's JS/CSS (`web/static/`, see its README for versions/licences) — no CDN dependency |

---

## Access — `access.go` (Milestone 2)

Schema (`deck_access`) exists from Milestone 1 step 2 even though nothing grants a second user
access until Milestone 2 (architecture.md §11).

| Method | Path | Permission | Purpose |
|---|---|---|---|
| GET | `/decks/{id}/access` | `can_manage_access` | List collaborators and their permission flags |
| POST | `/decks/{id}/access` | `can_manage_access` | Grant access (email + choice of the eight flags) |
| POST | `/decks/{id}/access/{userId}/edit` | `can_manage_access` | Change a collaborator's flags |
| POST | `/decks/{id}/access/{userId}/delete` | `can_manage_access` | Revoke access (delete the row) |
| POST | `/decks/{id}/access/{userId}/reset` | `can_manage_access` | Reset a collaborator's scheduling progress on this deck (deletes their `user_card_state` rows for it; `review_log` untouched — [#189](https://github.com/Jolls/deckshare/issues/189)) |

**Reset and the daily cap.** `rev.perDay`'s new/review allowance for the *current* study day is
computed from `review_log` (`CountStudiedToday`, reviews.sql), which a
reset cannot touch (§2.5). So if the target already spent today's allowance before being reset,
they stay capped for the remainder of today even though every card now shows as New — the deck
only behaves like a fresh, never-studied deck starting the next study day, once those `review_log`
rows fall outside the day window.

**Last-holder guard, enforced.** A deck must always retain at least one `can_manage_access`
holder and one `can_delete` holder. `db.RevokeDeckAccess` and `db.SetDeckAccess`
([#51](https://github.com/Jolls/deckshare/issues/51)) apply the mutation and re-count holders in the
same transaction, under a deck row lock, returning `ErrLastAccessHolder` when it would strand the
deck — the handler answers **409**. Two consequences: a deck's sole member cannot revoke their
own access (they delete the deck instead), and `decks.owner_id` is not a permission source and
exempts nobody from the guard.

---

## Progress — `progress.go` (Milestone 3, [#87](https://github.com/Jolls/deckshare/issues/87))

The instructor dashboard: per-student retention, due counts, and cohort lapse hotspots for one
deck. Full reasoning in docs/plans/87-instructor-dashboard.md.

| Method | Path | Permission | Purpose |
|---|---|---|---|
| GET | `/decks/{id}/progress` | `can_view`, `can_view_progress` | Per-student retention (Recall now, computed in Go from `user_card_state` via `fsrs.Retrievability`; Pass rate 30d / Reviews 30d, from `review_log`), per-student due counts (day-boundary computed per student, since `users.timezone`/`day_start_hour` vary across the roster), and cohort lapse hotspots (again-rate per card, floored at ≥5 reviews across ≥3 students). Roster = holders of `can_study` on this deck. `?sort=` and `?page=` are query params, no client-side JS; `?cohort=` is reserved for #86 and ignored until it lands |

Aggregates only, never a named student's individual `review_log` rows, and never another deck —
`can_view_progress` is deck-scoped exactly like every other flag (docs/schema.md's amendment to
"Access control at the query layer"). No write route exists here; resetting a student's progress
already exists behind `can_manage_access` (`POST /decks/{id}/access/{userId}/reset`, above).

---

## Stats — `stats.go` ([#261](https://github.com/Jolls/deckshare/issues/261))

The learner's own view of how they're doing — the counterpart to the instructor dashboard above.
Full reasoning in docs/plans/261-learner-stats-page.md.

| Method | Path | Permission | Purpose |
|---|---|---|---|
| GET | `/stats` | session | The caller's own Recall now (card-weighted mean over seen cards, `fsrs.Retrievability`, same fold as #87), Pass rate 30d / Reviews 30d (`review_log`, review-state answers) and Due (`CountQueueForUser`, so it equals the `/decks` Due column), overall and per deck, over the decks the caller holds `can_study` on. Two server-rendered inline-SVG charts, overall for the last 30 study days (the caller's `timezone` + `day_start_hour`): reviews per day (bars, empty days plot as 0) and pass rate per day (a day with no reviews has no point and breaks the line). Cards table (#228): New / Learning / Review / Relearning, overall and per deck, each card counted once (New includes a never-answered card that has a state-0 row). Third chart, Upcoming reviews (#228): cards in states 1 to 3 by the study day they are due for 30 study days from today, with everything due before today in one Overdue bar. Plus current and longest streak, saves held and a 30-day star history (#336) |

Adds no permission flag and no write route: every query takes the caller's `user_id`, joins
`deck_access` on `can_view AND can_study`, and reads only that user's `user_card_state` /
`review_log` rows. No client-side JS. The streak queries are the exception to the `deck_access`
join: they read the caller's own `review_log` alone, so losing a deck does not erase study days.

---

## Flags — `flags.go` ([#207](https://github.com/Jolls/deckshare/issues/207))

A student flags a card mid-review with a text comment; the deck owner (or anyone else holding
`can_view_flags`, deck_access's eighth independent permission) reviews and resolves it. Unlike
`can_view_progress`, this is a new table (`card_flags`), not a read of `user_card_state`/
`review_log`, so no invariant needed amending — the flag is simply orthogonal to the other seven.

| Method | Path | Permission | Purpose |
|---|---|---|---|
| POST | `/decks/{id}/cards/flags` | `can_view`, `can_study` | Create/replace the caller's open flag on one card. `cardId` rides as a form field, not a path segment — the reviewer only knows the current card client-side at request time (`#review-stage`'s dataset). Resubmitting while a flag is still open replaces the comment rather than creating a second row. Answers an htmx fragment ("Flagged ✓"), never a redirect — this is called from inside the reviewer and must not navigate the page away mid-session. |
| GET | `/decks/{id}/flags` | `can_view_flags` | List flags for the deck, `?status=open\|resolved` (default `open`) |
| POST | `/decks/{id}/flags/{flagId}/resolve` | `can_view_flags` | Mark one flag resolved |

No rendered-content snapshot is stored on the flag — the list page reads the note's *current*
first field as a label (same expression `ListLapseHotspotsForDeck`, progress.sql, already uses),
so if the owner has already fixed the note by the time they look, they see the fixed version.
`card_flags.card_id` cascades on card delete (migration `00019_card_flags.sql`) — unlike
`review_log.card_id`, which has no FK by decision (docs/schema.md) — because a flag carries no
protected-training-data status (§2.5 doesn't apply here): if editing the note regenerates its
cards, the simplest thing is for the flag to go with it. Every
queued card carries its own deck id, which is how `/study` (the cross-deck mixed session) files each
report against the right deck (#330).

---

## Settings — `settings.go` (Phase 1: account settings step 3 -- built (#52), FSRS default step 9 -- built (#63), appearance -- built (#268))

| Method | Path | Permission | Purpose |
|---|---|---|---|
| GET | `/settings` | session | Profile (display name, timezone, `day_start_hour`), appearance (colour scheme: Auto/Light/Dark; accent colour), password change, global FSRS default (`desired_retention` where `deck_id IS NULL`), streak setting |
| POST | `/settings` | session | Update profile |
| POST | `/settings/password` | session | Change password |
| POST | `/settings/fsrs` | session | Update the global `desired_retention` default |
| POST | `/settings/appearance` | session | Set the caller's colour scheme (`users.color_scheme`: `auto`/`light`/`dark`, #268) and accent colour (`users.accent`, one of the eight listed on the page, #267) in one form. Writes only the caller's own row (id from the session, never the form); an unknown value of either 400s with nothing written. Rendered server-side as `data-theme` / `data-accent` on `<html>`, none for `auto` / `azure` |
| POST | `/settings/streak` | session | Set "Weekends off" (`users.weekends_off`, #336). Writes only the caller's own row; an unchecked box posts nothing and means off |
| POST | `/decks/{id}/settings/fsrs` | `can_study` | Per-deck override. Scoped to the caller, not the deck — `user_fsrs_params` keys on `(user_id, deck_id)`, so this is "my retention target for this deck," not a deck-wide setting an admin sets for everyone |
| POST | `/settings/avatar` | session | Upload an avatar image (JPEG only, client resizes to ≤512px before sending; server independently caps size and decoded dimensions). Stored as a content-addressed blob (`media_blobs` + `users.avatar_sha256`, #176) — no `media_refs` row, since an avatar isn't deck-scoped media |
| GET | `/settings/avatar` | session, self only | Serve the caller's own avatar bytes; 404 if none set. No cross-user visibility rule exists yet, so this doesn't reuse `GetMediaBlobForUser`'s `deck_access` gate |

---

## Import / export — `apkg.go` (Phase 1, step 8)

| Method | Path | Permission | Purpose |
|---|---|---|---|
| GET | `/import` | session | Upload form |
| POST | `/import` | session | Upload `.apkg`; synchronous `read → IR → db`, redirects to the resulting deck, which says once how many of its new cards were suspended in Anki (#223). Idempotent on `(owner_id, guid)` (§7, invariant §2.2). |
| GET | `/decks/{id}/export` | `can_view` | Stream a `.apkg` (`db → IR → write`, `Content-Disposition: attachment`) — a read of the deck's content, not an edit. Includes the images and audio the deck's notes and note types use (#354). Scoped to the one deck (subdecks are separate decks and are not followed) and to the **caller's own** progress — a collaborator exports the deck's content with their own `user_card_state`, never the owner's |
| GET | `/decks/export` | session | One `.apkg` with every deck the caller **owns** and their own progress ([#84](https://github.com/Jolls/deckshare/issues/84)). `?shared=1` also includes every deck shared with them (`can_view`), still with only their own progress ([#355](https://github.com/Jolls/deckshare/issues/355)). Redirects to `/decks` if there is nothing to export. `422` if two decks use different files of one name and a reference can't be renamed (apkg-format.md, "Export") |

Synchronous upload is a Simplicity First choice for MVP — no job queue. Revisit if a large
collection makes the request time out; nothing here blocks adding an async path later.
`POST /import`, `GET /decks/{id}/export` and `GET /decks/export` share `packageConcurrency` (2)
slots; with every slot taken they answer `503` with `Retry-After: 30`. The slots bound whole-package memory use
([#214](https://github.com/Jolls/deckshare/issues/214)). An export is built in a temp file and
capped at `maxExportBytes` (500 MiB); over that it answers `422` with a message. It gives its slot back
before sending the file, and the client has `downloadTimeout` (an hour) to download it. At most `maxDownloads` (8) exports are
unfinished at once; past that it answers the same `503`.

---

## AI paste-in import — `aiimport.go` (Milestone 2 -- built (#85))

| Method | Path | Permission | Purpose |
|---|---|---|---|
| GET | `/import/ai` | session | No `deck_id`/`note_type_id` query params: pick a deck + note type. Both present (and owned): show the generated prompt for that note type |
| POST | `/import/ai` | session | Parse the pasted NDJSON reply (`internal/textimport.Parse`); on any parse, field-validation or tag-limit error, re-render the prompt step with every line's error and nothing written. The words of a tag are joined with underscores, since tags are space-separated everywhere else ([#349](https://github.com/Jolls/deckshare/issues/349)). Otherwise create all notes + cards in one transaction (`notes.go`'s `validateNoteFields`/`desiredCards`/`randomGuid`/`db.CreateNotesWithCards`, no `internal/apkg` involvement) and redirect to the deck. |

No API key, no model call from DeckShare itself (architecture.md §11) — the user runs the generated
prompt through whatever AI they already have and pastes the reply back in. All-or-nothing per
paste, synchronous, capped at `maxAIImportNotes` — the same "no job queue for MVP" call as
`/import` above.

---

## Media — `media.go` (Phase 1, step 8 — blob store itself is [#60](https://github.com/Jolls/deckshare/issues/60))

| Method | Path | Permission | Purpose |
|---|---|---|---|
| GET | `/media/{sha256}` | `can_view` (of a deck referencing it) | Serve a blob from the content-addressed filesystem store; long-lived cache headers, since the address is the hash. Rendered cards add `?v=N`, bumped when serving headers change so cached responses are refetched ([#309](https://github.com/Jolls/deckshare/issues/309)) |

---

## Explicitly not routed

Mirrors architecture.md §11 "Explicitly not doing":

- No sync-protocol endpoints (invariant §2.9).
- No filtered/custom-study deck routes.
- No plugin/add-on routes.
- No public-deck-directory / browse-other-users'-decks route — reachability is `deck_access`
  only, no exceptions (CLAUDE.md §9).
- No ops routes (health check, metrics) in this table — add when deploy tooling is scaffolded,
  not before.

---

## Open questions

None currently — the last one (note-type read access under sharing) was resolved by
docs/plans/192-note-type-authority.md; see the note-types section above.

**Explicitly not routed:** no account-deletion route. User deletion is blocked at the FK level
by design ([#51](https://github.com/Jolls/deckshare/issues/51)) — a user's decks, notes, note types,
access grants, scheduling state, and review history all restrict. Account closure needs an
ownership-transfer decision for shared decks and a written `review_log` decision first.

## Release notes � `releasenotes.go` ([#266](https://github.com/Jolls/deckshare/issues/266))

User-facing changelog from the embedded `docs/release-notes.md` (one `## [x.y.z]` section per
user-facing release, covering all patch releases since the last, its bullets grouped under
`### New features` / `### Bug fixes` / `### Security`).

| Method | Path | Permission | Purpose |
|---|---|---|---|
| GET | `/release-notes` | session | Release notes, newest first. Opening it marks the running version seen for the caller (`users.last_seen_version`) |
| POST | `/release-notes/dismiss` | session | Mark the running version seen and redirect to `/decks`. Writes only the caller's own row; the version comes from the binary, never the form |

The what's-new bar (every authenticated page except the reviewer) shows while the newest noted
version is greater than the caller's `last_seen_version`; the footer links the running version
to `/release-notes`.

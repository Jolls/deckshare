# Data model

Extracted from [architecture.md](architecture.md) §5. Read this before any schema change, new table,
or query that crosses the content/per-user-state boundary.

The committed migration SQL (`migrations/`, architecture.md §4) is the source of truth; the
SQL here is the intended shape and the reasoning behind it, not the literal file. When they
diverge, fix whichever one is wrong — but they should not diverge silently, so update this
file in the same PR as the migration.

**The invariant this whole file exists to protect:** scheduling state never lives on the
`cards` row. It lives in `user_card_state`, primary-keyed `(user_id, card_id)`. Every
multiuser feature is a consequence of that. See CLAUDE.md §2.

---

## Identifiers

**UUIDv7 for everything, generated client-side where possible.** Not `serial`, not Anki's
epoch-millis ints. Rationale:

- The client generates the *id* of a `review_log` row before it reaches the server, which
  makes retry idempotent (`ON CONFLICT (id) DO NOTHING`) with no dedup logic. Only the id: the
  row's contents are derived server-side (CLAUDE.md §2.7), so an id is the one part of a
  review a client is trusted with — and it is trusted with it precisely because a forged or
  repeated one can only cause the server to discard a duplicate.
- Time-ordered, so it indexes like a sequence rather than random UUIDv4.
- No enumeration of other users' resources from an integer id.

Anki's original numeric ids are preserved as `anki_id` columns on imported rows — needed for
round-trip export fidelity, never used as a key.

Every `uuid` PK also carries `DEFAULT uuidv7()` (Postgres 18) as a safety net: the application
still generates ids in Go (`uuid.NewV7()`) at insert time and supplies them explicitly wherever
the id needs to be known before the row exists — the DB default only fires on an insert that
forgot to supply one, and produces a valid, time-ordered id when it does. It is not a change to
"generated client-side where possible," just a belt-and-braces fallback.

**Re-import dedups on name, not on `anki_id`.** Anki ids are per-collection: deck id 1 is
`Default` in every collection that has ever existed, and note-type ids are creation
timestamps unique only within one profile. `UNIQUE (owner_id, anki_id)` would therefore
assert "one user can only ever own one deck with Anki id 1", and the second import would
silently upsert into the first import's deck — merging two unrelated collections
unrecoverably. It would also merge two genuinely different note types, which renders every
field into the wrong slot (`notes.fields` is positional, indexed by `fields.ordinal`).

So the keys are:

| Table | Key | Why |
|---|---|---|
| `decks` | `UNIQUE (owner_id, name)` | Names are unique by full path within a collection, so re-importing an updated export still matches. A cross-collection collision becomes "import into the deck of that name" — what Anki does and what a user expects. |
| `note_types` | `UNIQUE (owner_id, name)` | Matches Anki's own reconcile rule. |
| `notes` | `UNIQUE (owner_id, guid)` | `guid` is globally unique in Anki, so this doesn't need deck dedup to land first. |
| `review_log` | `UNIQUE (user_id, card_id, anki_id)` | The one `anki_id` worth keying on: `revlog.id` is epoch-millis and identifies the row within its collection. `user_id` leads because cards are shared content while reviews are per-user training data (§2.5) — one user's imported history must never block another's. |

`notes.owner_id` is denormalised from `decks.owner_id` because a unique index can't span a
join. It must not drift: moving a note between decks sets it to the new deck's owner. A no-op
in Phase 1, load-bearing once decks are shared. As of migration `00015` (#54), the equality is
enforced at the database level: `decks` carries `UNIQUE (id, owner_id)` and `notes` a composite
`FOREIGN KEY (deck_id, owner_id) REFERENCES decks (id, owner_id)`. A `CHECK` can't subquery
another table and a generated column can't reference another row, so a composite FK is the only
non-procedural mechanism Postgres offers for this shape — declarative, and referential-integrity
row locking makes it race-free against a concurrent deck move, which a trigger would need to
reimplement by hand.

`anki_id` is nullable everywhere and NULLs stay distinct, so rows authored here rather than
imported collide on nothing — including every row the live grading path (`internal/review/`,
architecture.md §4) writes, which never sets one.

Because `(owner_id, name)` is a real constraint, a user reusing a deck or note-type name is
an ordinary client error: the query layer (`internal/db/`, architecture.md §4) raises a
duplicate-name error and handlers answer 409, never a 500.

---

## Content (shared, one copy per deck)

```sql
note_types  id, owner_id, name, css, is_cloze, sort_field_idx, anki_id
            -- UNIQUE (owner_id, name)   <- re-import reuses the owner's note type
            -- sort_field_idx is the fields.ordinal the deck's note list shows
fields      id, note_type_id, ordinal, name, font, size, is_rtl, sticky
            -- is_rtl makes the note form's text box right to left; card display is up to the
            --   template
            -- font, size and sticky are import/export only: nothing in the UI reads or sets them
templates   id, note_type_id, ordinal, name, qfmt, afmt, browser_qfmt, browser_afmt

notes       id, guid, owner_id, note_type_id, deck_id, fields jsonb, tags text[],
            checksum bigint, release_day int NOT NULL DEFAULT 0,
            created_at, modified_at, anki_id
            -- UNIQUE (owner_id, guid)   <- makes re-import idempotent
            -- INDEX (deck_id)           <- deck-scoped queries + the deck-delete RI check
            -- owner_id is denormalised from decks.owner_id; a unique index can't span a join
            -- fields is an ordered array, indexed by fields.ordinal
            -- release_day is the class meeting this note's content belongs to (#242) --
            --   GATE-ONLY, never an ordering (that stays cards.import_due_position, #82).
            --   0 = no lesson assigned, available immediately; CHECK (BETWEEN 0 AND 999).
            --   NOT NULL because "unassigned" and "day 0" are one state, not two

card_release_days (view)  card_id, release_day
            -- cards JOIN notes (#242): which lesson each CARD belongs to, in one place, so the
            -- six query sites that gate on it share one definition and the deferred
            -- cards.release_day override is a one-line edit here touching no call site.
            -- A view, not a function: Postgres never inlines a SQL function whose body holds a
            -- subquery, so the obvious released(card_id, day) helper would be an opaque
            -- per-row call (~7.7us/row) instead of the hash join a view rewrites into

deckshare_new_card_key(import_due_position) -> float8                          (function)
deckshare_rev_key(rev_order, due, scheduled_days, card_id, seed) -> float8     (function)
            -- the study queue's sort keys (#219): one definition each, so reviews.sql's sort
            -- sites and daily-cap boundary sites cannot desync. Pure expressions over their own
            -- arguments, so the planner inlines them -- unlike card_release_days above, which
            -- needs a lookup and is a view for that reason

cards       id, note_id, template_id, ordinal, deck_id, anki_id, import_due_position
            -- content addressing ONLY. No due, no ivl, no factor, no state.
            -- UNIQUE (note_id, ordinal)
            -- import_due_position: the deck's new-card queue order (#82) -- Anki's position on
            --   import, deck max + 1 for a card created in DeckShare (#240), NULL only for a card
            --   that was not new when imported. Not unique: ties are possible, and every reader
            --   breaks them on card id

decks       id, owner_id, name, description,
            preset jsonb, created_at, modified_at, anki_id
            -- UNIQUE (owner_id, name)   <- re-import reuses the owner's deck of that name
deck_access deck_id, user_id, created_at,
            can_view bool, can_study bool, can_edit_content bool,
            can_edit_settings bool, can_manage_access bool, can_delete bool,
            can_view_progress bool, can_view_flags bool
            -- PRIMARY KEY (deck_id, user_id)
            -- the ONLY thing that makes a deck reachable by a second user
            -- eight independent per-(user, deck) permissions, not a role enum -- see below

card_flags  id, card_id, deck_id, flagged_by_user_id, comment, status,
            created_at, resolved_at, resolved_by_user_id
            -- a student's feedback on one card (#207), addressed to whoever holds
            -- can_view_flags on its deck; status is 'open' | 'resolved'
            -- UNIQUE (card_id, flagged_by_user_id) WHERE status = 'open'
            --   <- resubmitting while one is still open replaces it, no duplicates
            -- deck_id is denormalised from cards.deck_id for permission-scoped queries
```

`decks.preset` holds Anki's `dconf` shape, extended with fields of our own:
`{"new": {"perDay": 20}, "rev": {"perDay": 200, "order": "due"}, "priority": "due",
"due": {"lookAheadMinutes": 0}}` — the per-deck daily new-card ceiling (#101), the deck's combined
new+due daily total (`rev.perDay`, originally an independent due-only cap under #115, redefined
by [#118](https://github.com/Jolls/deckshare/issues/118) as the shared total), review order (#116),
review prioritization (`priority`, #118 — which side of the new/due split fills the shared total
first, the other side backfilling the remainder; top-level rather than nested under `new` since it
governs the whole day's split rather than describing new-card mixing the way its predecessor,
`new.mix`, did), and the due-date look-ahead window (#154, not an Anki `dconf` field). Each field
is independently optional; absent, malformed, or out-of-range reads as its default
(`new.perDay`/`rev.perDay`: Anki's own 0..9999 range, default 20/200; `rev.order`: `due`;
`priority`: `due`; `due.lookAheadMinutes`: 0..1440, default 0). Parsing happens in Go
(`internal/review.NewPerDay`/`RevPerDay`/`ParseRevOrder`/`ParsePriority`/`DueLookAheadMinutes`),
never in SQL, so a malformed value degrades to the default instead of failing a study fetch. The
new/due split itself is also Go-side: `FetchAllowances` decides it once, for both "Left today" and
the per-side position cutoffs that
`ListDueCardsForStudy`/`ListReviewCardsForStudy`/`ListNewCardsForStudy` apply at fetch time.
`CountQueueForDeck`/`CountQueueForUser` still report the deck's raw unseen-card count, uncapped
by `new.perDay`/`rev.perDay` ([#106](https://github.com/Jolls/deckshare/issues/106)), but do apply
`due.lookAheadMinutes` to their due-card filter same as the study queries — and, unlike the daily
caps, they *do* apply the release gate below, since that decides which cards exist for today at all
rather than how many of them may be served. `CountQueueForUser` groups counts across every deck a
user can view in one query, so it can't bind `look_ahead_minutes` or `current_class_day` as single
scalars the way the other three do — the caller passes parallel
`deck_ids`/`look_ahead_minutes`/`current_class_days` arrays (each value resolved in Go same as
everywhere else) and the query unnests them into a per-deck join.

**The class calendar** ([#242](https://github.com/Jolls/deckshare/issues/242), part of #238) is one
more `preset` key: `{"calendar": {"startDate": "2026-09-08", "weekdays": [2, 4],
"skip": ["2026-11-26"]}}` — the term's first meeting, its meeting weekdays (ISO 8601, Mon=1 ..
Sun=7), and the dates no class happens. With `notes.release_day` it forms three independent layers:
content → lesson (`release_day`), lesson → class day (identity, stored nowhere), class day → date
(this calendar), so a teacher never converts "week 6, Thursday" into a date by hand.
`internal/review.CurrentClassDay` counts meeting weekdays from `startDate` through the student's
own study day (`GetStudyDayWindow`'s `study_day_local_date` — each student's clock, no timezone
stored on the deck), minus skips; a never-seen card whose note's `release_day` exceeds that count
is not eligible to be introduced. Cumulative: once a lesson opens it stays open, so falling behind
produces a backlog rather than a closed door, and a card that already has a `user_card_state` row
is never re-gated. **The calendar's presence is the switch** — there is no enable flag, so there is
no state where a calendar is configured but inert; `ReleaseGateDay` resolves an unpaced deck to a
class day past every lesson that can exist (`math.MaxInt32`, the same "sentinel beyond every real
value" idiom `import_due_position` already uses), so the gate stays one comparison with no second
branch for the unpaced case. Same degrade-to-default parsing as the rest of `preset`: a malformed
calendar reads as no calendar, all-or-nothing rather than per-field, because half a calendar would
silently shift every meeting date. The comparison's left-hand side comes from the
`card_release_days` view above, so the six query sites that gate on it share one definition
([#219](https://github.com/Jolls/deckshare/issues/219) is open about exactly that kind of
duplication in `reviews.sql`).

`notes.fields` as `jsonb` (ordered array of strings) rather than a `note_fields` table:
fields are always read and written as a unit with the note, never queried individually, and
the row count would otherwise be 5–10× the note count.

**Editing a note's fields must not regenerate its cards by dropping and recreating them.** A
naive edit handler — delete every `cards` row for the note, reinsert from the new field
values — is the obvious first implementation and it is a trap: `user_card_state.card_id`
cascades on card delete (#51), so that delete silently discards a live card's progress, and a
re-created card gets a new id, stranding its `review_log` history from it. This is the
CLAUDE.md §15 "silently corrupts `user_card_state`" bucket — it earns `sev: critical` the day
it's reachable. Implemented in `internal/db/cards.go`'s `SyncNoteCards` (#54): it diffs the old
and new cloze ordinals (or template set, for non-cloze note types) and only adds/removes the
cards that actually changed, leaving every untouched card's row — and its scheduling state —
alone.

Changing a note's `note_type_id` (#138) reuses this same diff rather than a bespoke path: the
desired card set is computed from the *target* note type's templates, and any surviving ordinal
whose template differs from what its card currently points at has `cards.template_id` repointed
in place — needed because the study batch query reads `qfmt`/`afmt` from `cards.template_id`, not
from `notes.note_type_id`, so a stale pointer would render the old note type's template. An
ordinal that doesn't survive the change (e.g. dropping "Basic (and reversed card)" down to
"Basic") is hard-deleted the same way a shrunk cloze note's card already is today: `user_card_state`
cascades away with it, and any `review_log` rows are left in place, orphaned but intact, per the
no-FK decision below (Deletion policy).

Editing a note *type's* own fields/templates while it has notes (#89) extends the same
"diff, don't drop-and-recreate" principle one level up, in bulk rather than per-note. A field
remap rewrites every affected note's `fields` array in one `UPDATE` (`RemapNoteFields`), keyed by
an old-ordinal → new-position permutation, instead of looping per note. A template remap keeps a
surviving card's `template_id` fixed — a reorder must not change *which* template a card renders,
only *where* it sits — and moves `cards.ordinal` to track the template's new position instead
(`RemapNoteTypeCards`); letting `cards.ordinal` drift out of sync with `templates.ordinal` would
make the *next*, unrelated note edit's `SyncNoteCards` see a stale ordinal as "not desired" and
silently delete-then-recreate the card. A removed template's cards are hard-deleted the same way
an #138 note-type change already deletes a dropped-ordinal's card.

**Note search has no index**, on purpose ([#227](https://github.com/Jolls/deckshare/issues/227)).
`SearchNotes` reduces each note's HTML fields to plain text and matches that with `LIKE`; tags go
through `unnest`. On 50,000 synthetic notes a text search took about 0.4 s, or 0.04 s within one
5,000-note deck. A `tsvector` column was faster but finds whole words only, so it misses partial
words and Japanese text. If a real collection makes the scan too slow, a `pg_trgm` index can speed
up the same matching. It was about twice the size of the table, and it needs the plain-text
expression moved into an `IMMUTABLE` function first.

`notes.guid` is Anki's stable per-note identifier and, paired with `owner_id`, the
idempotency key for import. It must be present on every note from day one — retrofitting it
duplicates every early user's decks on their next import. One guid is one note per owner, not
per deck: re-importing the same collection into a second deck finds the existing note rather
than forking its identity.

`deck_access` grants eight independent permissions per `(user_id, deck_id)` — a row can hold any
combination, there is no role enum and no implied hierarchy:

| Flag | Grants |
|---|---|
| `can_view` | See the deck, its notes/cards, and rendered content |
| `can_study` | Fetch review batches, grade cards (writes only the caller's own `user_card_state`/`review_log`), set a personal per-deck FSRS retention override |
| `can_edit_content` | Create/edit/delete notes and their generated cards, move notes between decks, import `.apkg` into the deck |
| `can_edit_settings` | Edit deck metadata (name, description, preset), export the deck |
| `can_manage_access` | Grant/revoke/change other users' `deck_access` rows |
| `can_delete` | Delete the deck |
| `can_view_progress` | Read deck-scoped, aggregate-only, read-only rollups of other users' `user_card_state`/`review_log` on this one deck (#87) — the instructor dashboard, `GET /decks/{id}/progress`. The one exception to "no permission flag grants read of another user's `user_card_state`," below |
| `can_view_flags` | Read and resolve `card_flags` rows on this one deck (#207) — students' flagged-card comments, `GET /decks/{id}/flags`. Deliberately separate from `can_view_progress`: a named comment is individual-level disclosure, which that flag's scope (aggregate-only) was written to exclude |

`can_view` is a practical prerequisite for the other seven to mean anything, but that's an
application-level convention (a grant form defaults it on alongside any other flag) — nothing
at the database level enforces the nesting, by design. The full per-route mapping lives in
[routes.md](routes.md).

A deck's creator gets all eight flags on creation. A personal, single-user deck is just the
trivial case of this — one user, fully permissioned — not a separate code path.

**Last-holder guard — enforced in the query layer.** A deck must always retain at least one
`can_manage_access` holder and one `can_delete` holder, or it is stranded with nobody able to
manage access or delete it. `internal/db/deletion.go`'s `RevokeDeckAccess` and `SetDeckAccess`
apply the mutation and then re-count holders inside the same transaction, under a row lock on
the deck, and return `ErrLastAccessHolder` for the caller to roll back on. It is an
authorisation rule, so it lives where the others live (CLAUDE.md §9) rather than in a trigger
— and a trigger would need the same lock to be race-free anyway. Consequence: a deck's sole
member cannot revoke their own access; they delete the deck. `decks.owner_id` is not a
permission source and exempts nobody.

---

## Deletion policy

Settled in [#51](https://github.com/Jolls/deckshare/issues/51); full reasoning:
`docs/plans/51-deletion-policy.md`. Two organising principles decide every foreign key's
`ON DELETE` action: a row with no independent meaning without its parent cascades; a row
another user can reach, or that is training data, never cascades.

| FK | Action | Why |
|---|---|---|
| `sessions.user_id → users` | CASCADE | An auth artifact, not content. |
| `note_types.owner_id → users` | RESTRICT | User delete is not a supported operation (below). |
| `fields.note_type_id → note_types` | CASCADE | A field definition has no meaning without its note type. |
| `templates.note_type_id → note_types` | CASCADE | Same. |
| `decks.owner_id → users` | RESTRICT | See below. |
| `deck_access.deck_id → decks` | CASCADE | A grant on a deleted deck grants nothing. |
| `deck_access.user_id → users` | RESTRICT | See below. |
| `notes.owner_id → users` | RESTRICT | See below. |
| `notes.note_type_id → note_types` | RESTRICT | A note type cannot be deleted while notes reference it. |
| `notes.deck_id → decks` | RESTRICT | Deliberate tripwire — deck deletion goes through the transaction below, which clears these references first. |
| `notes.(deck_id, owner_id) → decks (id, owner_id)` | RESTRICT — `ON UPDATE RESTRICT ON DELETE RESTRICT` | Composite FK (#54, migration `00015`) enforcing `notes.owner_id = decks.owner_id`; see Identifiers, above. `decks.owner_id` is never updated (no ownership transfer), so `ON UPDATE` never fires in practice. |
| `cards.note_id → notes` | CASCADE | Cards are generated from a note. |
| `cards.template_id → templates` | RESTRICT | Never fires spuriously; kept as an assertion. |
| `cards.deck_id → decks` | CASCADE | Deleting a deck deletes its cards (architecture.md §20). |
| `user_card_state.user_id → users` | RESTRICT | See below. |
| `user_card_state.card_id → cards` | CASCADE | Scheduling state for a gone card is meaningless. |
| `review_log.user_id → users` | RESTRICT — permanent | A review belongs to a live user (CLAUDE.md §2.5). |
| `review_log.card_id → cards` | **no FK** | See below. |
| `user_fsrs_params.user_id → users` | RESTRICT | See below. |
| `user_fsrs_params.deck_id → decks` | CASCADE | A per-deck override for a deleted deck is dead configuration; the global row (`deck_id IS NULL`) is untouched. |
| `study_day_goals.user_id → users` | RESTRICT | See below. Earned points cannot be rebuilt from `review_log` (#336). |
| `media_refs.deck_id → decks` | CASCADE | `media_refs` is deck-scoped by its own PK. |
| `media_refs.sha256 → media_blobs` | RESTRICT | A referenced blob is never deletable — including by the GC sweep, which relies on this FK as its race check (see Media). |
| `users.avatar_sha256 → media_blobs` | RESTRICT | A referenced blob is never deletable, same as `media_refs` — and `SET NULL` would let the GC sweep silently strip a user's avatar (#176). |
| `card_flags.card_id → cards` | CASCADE | Unlike `review_log.card_id` (no FK, above), a flag carries no protected-training-data status (§2.5 doesn't apply) — if the card is deleted or regenerated by a note edit, the simplest thing is for the flag to go with it (#207). |
| `card_flags.deck_id → decks` | CASCADE | Deleting a deck deletes its cards' flags along with the cards themselves. |
| `card_flags.flagged_by_user_id → users` | RESTRICT | See below. |
| `card_flags.resolved_by_user_id → users` | SET NULL | Who resolved a flag is informational, not load-bearing — unlike `flagged_by_user_id`, losing it doesn't strand anything. |
| `password_reset_tokens.user_id → users` | CASCADE | An auth artifact, not content — same reasoning as `sessions.user_id`. |

**User deletion is not a supported operation in Phase 1.** No route deletes a user, and nine
FKs restrict on `users` so it is impossible rather than silently wrong: cascading
`decks.owner_id`, `notes.owner_id`, or `note_types.owner_id` would evaporate a shared or
co-authored resource for every other user holding a `deck_access` row the moment its creator
closes their account. `review_log.user_id` blocks permanently — a user who has ever answered a
card can never be deleted, which is CLAUDE.md §2.5 expressed as a constraint. The only user
delete the schema permits is a signup that never studied: `sessions.user_id` cascades, so
`DELETE FROM users` succeeds for an account with no decks, notes, access grants, scheduling
state, or reviews. Account closure needs an ownership-transfer decision for shared decks and a
written `review_log` decision (anonymise vs. delete) before it can be built — tracked in a
follow-up issue, not designed here.

**`review_log.card_id` has no foreign key, by decision.** RESTRICT there would make any deck
that had ever been studied permanently undeletable, colliding with architecture.md §20
("deleting a deck deletes its cards"). Dropping the FK is strictly stronger than RESTRICT
against the invariant it protects: no delete anywhere in this schema can remove a `review_log`
row, and none can be made to. `card_id` stays `NOT NULL` and a sound grouping key — UUIDv7 ids
are never reused — so history for a deleted card remains replayable. This is also Anki's own
shape: `revlog.cid` is not a foreign key there either (CLAUDE.md §2.10).

**Deck delete is an ordered transaction (`internal/db/deletion.go`), not a cascade.** Deleting
deck D deletes every card whose `deck_id` is D; a note is deleted only when it has no cards
left anywhere, not merely because D was its home deck — a note whose cards span decks survives
and is re-homed to the deck of its lowest-ordinal surviving card. No static FK expresses "delete
the note when its last card goes"; that is a predicate over sibling rows, not a per-reference
rewrite. The four steps, in one transaction:

1. Lock and authorise the deck row (`FOR UPDATE OF d`, joined against the caller's
   `deck_access`); no row → `pgx.ErrNoRows` → 404.
2. Delete every note this delete would leave with no cards at all.
3. Re-home every note still homed in D — by step 2's complement, each provably has a surviving
   card elsewhere.
4. `DELETE FROM decks`, which cascades to `cards`, `deck_access`, per-deck
   `user_fsrs_params`, and `media_refs`.

The post-condition — no note is ever left with zero cards — holds because step 4's cascade can
only delete cards in D, and every note whose cards were *all* in D was already removed in
step 2.

**Orphaned `media_blobs` rows are collected out of band.** A deck delete cascades its `media_refs`
rows away and can leave a `media_blobs` row with zero remaining references; the deck-delete
transaction does not touch it — a periodic sweep does, later. See Media, below.

---

## Per-user state

```sql
user_card_state  user_id, card_id,
                 due timestamptz, stability float8, difficulty float8,
                 state smallint,           -- FSRS State: 0 new,1 learning,2 review,3 relearning
                 reps int, lapses int, elapsed_days int, scheduled_days int,
                 learning_steps smallint,
                 last_review timestamptz,
                 flag smallint             -- Anki's colour flag, kept for export (#367)
                 -- PRIMARY KEY (user_id, card_id)
                 -- INDEX (user_id, due)   <- the queue query

review_log       id uuid,                  -- client-generated UUIDv7; every OTHER column is
                                           -- computed server-side (CLAUDE.md §2.7)
                 user_id, card_id, rating smallint,
                 reviewed_at timestamptz, duration_ms int,
                 state_before smallint, learning_steps_before smallint,
                 stability_before float8, difficulty_before float8,   -- NULL for imported history
                 elapsed_days_before int, scheduled_days_after int,
                 fsrs_version smallint,     -- NULL for imported history
                 review_kind smallint,
                 anki_id bigint             -- revlog.id; NULL for rows our reviewer produced
                 -- INDEX (user_id, reviewed_at)
                 -- UNIQUE (user_id, card_id, anki_id)   <- re-import dedup
                 -- append-only; the optimiser's training set
                 -- user_id is ON DELETE RESTRICT permanently; card_id has NO FK (#51) -- see Deletion policy.
                 -- Either way nothing ever cascades training data away, and now nothing can.

user_fsrs_params id, user_id, deck_id NULL,   -- deck_id NULL = the user's global default
                 fsrs_version smallint, params jsonb,
                 desired_retention float8, optimised_at, review_count_at_fit
                 -- UNIQUE (user_id, deck_id) with NULL treated as a value
                 -- surrogate `id` PK; the pair above is the real key

study_day_goals  user_id, study_day date,   -- the user's own local study day
                 deck_finished bool, all_decks_finished bool, extra_studied bool
                 -- PRIMARY KEY (user_id, study_day)
                 -- the daily star's points 3-5, recorded as earned and never unset (#336);
                 -- points 1-2 and the streak are derived from review_log

users            id, email, password_hash, display_name, timezone,
                 day_start_hour smallint DEFAULT 4, avatar_sha256 NULL,
                 color_scheme text DEFAULT 'auto', accent text DEFAULT 'azure',
                 last_seen_version text DEFAULT '', weekends_off bool DEFAULT false, created_at
                 -- UNIQUE on lower(email): one account per address, any casing
                 -- password_hash is argon2id (@node-rs/argon2), never a weaker algorithm
                 -- avatar_sha256 -> media_blobs, ON DELETE RESTRICT; NULL = no avatar (#176)
                 -- color_scheme: 'auto' | 'light' | 'dark' (users_color_scheme_check); 'auto' = follow prefers-color-scheme (#268)
                 -- accent: one of Pico's stock palettes (users_accent_check): 'azure' (Pico's default) | 'blue' | 'indigo' | 'purple' | 'pink' | 'red' | 'orange' | 'green'; 'azure' renders no attribute (#267)
                 -- last_seen_version: newest release-notes version the user has seen; '' = never (#266)
                 -- weekends_off: a missed Saturday/Sunday neither breaks the streak nor uses a save (#336)

sessions         id text pk,             -- SHA-256 hex of the session token; the raw token
                                          -- lives only in the cookie, never in the database
                 user_id, set_id, expires_at, created_at, locked_at
                 -- INDEX (user_id)      -- to invalidate all of a user's sessions
                 -- UNIQUE (set_id, user_id); set_id groups the accounts one browser is signed in to (#179)
                 -- locked_at: NULL = unlocked; set on the whole set, cleared per account (#180)

password_reset_tokens
                 id text pk,             -- SHA-256 hex of the reset token; the raw token
                                          -- exists only in the operator-relayed link
                 user_id, expires_at, created_at
                 -- INDEX (user_id)      -- purge a user's outstanding tokens
                 -- operator-minted only (#225); no HTTP route creates a row
```

**CHECK constraints.** A handful of columns produce wrong schedules rather than errors when
given a bad value, so the database rejects them: `users.day_start_hour` 0–23 (it is fed
straight into `make_interval`), `review_log.rating` 1–4, `review_log.review_kind` 0–4,
`review_log.state_before` and `user_card_state.state` 0–3, and
`user_fsrs_params.desired_retention` strictly between 0 and 1.
`users.color_scheme` (`auto`/`light`/`dark`, #268) and `users.accent` (#267) are also CHECKed: not a scheduling input, but
the layout renders it into an attribute, so the database holds it to the values the template
understands.

**Every foreign key carries its terminal `ON DELETE` action** — settled in
[#51](https://github.com/Jolls/deckshare/issues/51); the full table and reasoning are in
Deletion policy, above.

**Indexes backing `ON DELETE RESTRICT`.** A restricting foreign key makes Postgres run
`SELECT 1 FROM child WHERE fk = $1` on every parent delete, so the referencing column needs
to lead an index or that becomes a sequential scan. `cards.template_id` and
`notes.note_type_id` are indexed for this. `review_log`'s `(card_id, user_id, reviewed_at)`
index no longer backs an RI check — `card_id` has no FK — and exists purely for the per-card
replay path. The `CASCADE` FKs need the same index support and already have it:
`cards.deck_id`, `cards.note_id` (via `UNIQUE (note_id, ordinal)`), `user_card_state.card_id`,
`deck_access.deck_id` (via its PK), `user_fsrs_params.deck_id`, `media_refs.deck_id` (via its PK),
and `fields`/`templates` on `note_type_id`. No new index is required by this change.
`deck_access.user_id` is `RESTRICT`, not `CASCADE` — see the Deletion policy table above — and
is backed by `deck_access_user_id_idx`.
`users.avatar_sha256` is `RESTRICT` and is backed by the partial index
`users_avatar_sha256_idx` (`WHERE avatar_sha256 IS NOT NULL`) — partial because almost every row is
NULL, and the RI probe's `avatar_sha256 = $1` implies `IS NOT NULL` so it can still use it (#176).

**`stability` and `difficulty` are `double precision`, not `real`.** FSRS rounds them to
8 decimal places and clamps stability to 36500; `real` holds ~7 significant digits, so a
value round-tripped through it would not byte-match what the batch-preview and grade-time
`Repeat()` calls compute in memory (architecture.md §6, CLAUDE.md §10.2) — the consistency
check between them needs exact values to compare, not ones already degraded by storage.

`user_card_state.learning_steps` mirrors `go-fsrs`'s `Card.RemainingSteps` (v4's field name; the
column name follows the concept, not the library's current identifier). FSRS-6 short-term
scheduling reads it, so it has to survive a reload or a `review_log` replay.

`review_log` rows carry `*_before` values and `fsrs_version` so the log stays interpretable
after a parameter refit or an algorithm upgrade — without them, old rows can't be replayed.

`review_log` is **append-only**. It is the optimiser's training data, not bookkeeping. No
`DELETE` path without a written decision.

`user_fsrs_params.params` is a JSON array plus an explicit `fsrs_version` integer — never
fixed-width columns. Parameter count changes upstream: 17 in FSRS-4.5, 19 in FSRS-5, 21 in
FSRS-6. The version column also keeps old fitted parameters readable after an upgrade.

Parameters are per-user, optionally per `(user, deck)`. **Never fit one parameter set across
a cohort** — memory behaviour is individual, and a class-wide fit is wrong for every member
of it.

---

## Media

Content-addressed and deduplicated across all users:

```sql
media_blobs  sha256 pk, size_bytes, mime, created_at    -- metadata only; bytes live on disk
media_refs   deck_id, filename, sha256                  -- PRIMARY KEY (deck_id, filename)
```

Anki references media by filename inside note fields (`<img src="x.jpg">`), so the
`(deck_id, filename)` mapping is what rendering resolves against. Two decks shipping an
identical image store one blob. A user's avatar is the same mechanism reaching the same table
from a different direction: `users.avatar_sha256` references a blob directly rather than through
a deck-scoped filename, so an avatar shares storage with an identical image in any deck (#176).
Both references are `RESTRICT`, and the GC's `ListUnreferencedMediaBlobs` checks both — the sweep
unlinks bytes before deleting the row, so a referencing table it does not know about loses that
blob's file.

**A filename collision within one import — one name, two different contents — is survivable, not
fatal.** It happens honestly (two source decks that both happen to name a file `image1.jpg`) and
it also happens as a side effect of NFC-normalising filenames on read (§7): two names distinct
only in Unicode normalisation form collapse onto one. Aborting an import of several hundred files
over one colliding name is the wrong trade against the size of the problem, so the policy is
first-seen wins — the first file under that name (in the package's own media-index order, so it's
deterministic across re-imports of the same package) is kept, the rest are dropped, and the
import reports a warning naming the dropped files. Same bytes twice needs no warning at all; it's
only a genuine content disagreement that does.

**Storage backend is settled: the filesystem**, content-addressed, at
`${MEDIA_ROOT}/<sha[0:2]>/<sha>`. The database holds metadata rows only and never a `bytea`
column. S3-compatible stays a drop-in later — the metadata-row-plus-external-bytes shape is
identical, only "external" changes. See architecture.md §12; the store itself is not built yet
([#60](https://github.com/Jolls/deckshare/issues/60)).

**Orphaned media is collected by a periodic sweep** ([#91](https://github.com/Jolls/deckshare/issues/91),
`internal/media/gc.go`, hourly ticker in `cmd/deckshare/main.go`), covering two classes. A deck delete
cascades its `media_refs` rows away and can leave a `media_blobs` row with zero remaining
references; and `Put` writes bytes before the enclosing import transaction commits, so a
rolled-back import leaves a file on disk with no row at all. The first is found by SQL
(`ListUnreferencedMediaBlobs`), the second only by walking `MEDIA_ROOT`, and files younger than a
24-hour grace period are left alone because an import still in flight looks exactly like one.

There is no transaction spanning the row and the file, so ordering carries the correctness: the
sweep **unlinks the file first, then deletes the row**. A committed row delete would otherwise let
a concurrent import adopt the still-present file and re-reference it, and the unlink would then
strand a live row. This way round, that import's `CreateMediaRef` hits the missing parent and rolls
back instead. The mirror case — a ref committed just before the delete runs — is caught by the
`RESTRICT` FK as a `restrict_violation`, which the sweep treats as "re-referenced, skip", never as
an error. Full reasoning, including the residual window this does not close, is in
[docs/plans/91-orphaned-media-blob-gc.md](plans/91-orphaned-media-blob-gc.md).

---

## The day boundary

Anki's "due today" is not midnight UTC — it is a per-user rollover hour (default 04:00
local) so late-night study counts as the previous day. `users.timezone` +
`users.day_start_hour` drive it. Compute the queue window in the query, not in the client,
so a user crossing a timezone doesn't see a phantom empty queue.

The query layer (`internal/db/`, architecture.md §4) builds the two SQL expressions every
queue query needs: `StudyDayStart()` and `StudyDayEnd()`. A card counts as due when
`user_card_state.due < StudyDayEnd(...)`. The arithmetic runs on the local wall clock so a DST
transition makes the study day 23 or 25 hours long rather than silently shifting the rollover.

---

## Access control at the query layer

Every query touching a deck takes a `user_id` and joins `deck_access`. Handler-level guards are
not sufficient — a shared deck means "readable by some users" is the normal case, not the
exception.

**No cross-user reads without a `deck_access` row.** There is no visibility flag and no
public-deck carve-out: a deck is reachable by exactly the users holding a row, and no combination
of that row's permission flags ever grants read of another user's `user_card_state` **except
`can_view_progress`, which grants deck-scoped, aggregate-only, read-only reads** — never a named
student's individual `review_log` rows, never another deck ([#87](https://github.com/Jolls/deckshare/issues/87),
docs/plans/87-instructor-dashboard.md §0.3). One authorisation path means one thing to get right
and one thing to test; the exception is narrow enough to keep that true — it widens *what* one
flag on the one existing path can read, it does not add a second path.

**A deck that exists but the caller can't see should respond identically to a deck that doesn't
exist — 404, not 403.** Collapsing "not found" and "found but forbidden" into one outcome at the
query layer (rather than distinguishing them and letting a handler turn the distinction into two
different status codes) is what stops a 403 from becoming an existence oracle: a user who lacks
`can_view` on someone else's deck must not be able to learn the deck *exists* by getting a
different answer than they'd get for a deck id that was never valid at all.

`user_card_state` and `review_log` are per-user throughout. A deck's content is shared; nobody's
progress on it ever is.

**Access-management operations require `can_view` alongside `can_manage_access`.** Reading the
access page (`GetDeckForAccessManage`), granting a new collaborator (`GrantDeckAccess`), and
locking the deck for a revoke or flag edit (`LockDeckForAccessChange`, `internal/db/queries/`)
all query for both flags together, never `can_manage_access` alone. Otherwise a caller whose
`can_view` was stripped but who still holds `can_manage_access` would be 404'd off the access
page yet could still grant, revoke, or edit other collaborators' rows by posting to the mutation
routes directly ([#83](https://github.com/Jolls/deckshare/issues/83)).

---

## Migrations

Committed SQL, **immutable once merged**. Fix forward with a new migration; never edit an
applied one. Migration tool is `goose`, one migration per table, sequentially numbered
(`00001_users.sql`, `00002_sessions.sql`, …) via `goose -dir migrations create -s <name> sql` —
the `-s` flag is what forces sequential rather than timestamp-based numbering, which matters
because `sqlc` reads `migrations/` in filename order and 14 migrations authored in one sitting
would otherwise sort by accident rather than by intent. Apply with
`goose -dir migrations postgres "$DATABASE_URL" up` (the server also applies them itself at
startup).

Checklist for a new table:

1. Write the migration; commit the SQL unedited. **One exception, before merge only:** a
   `NOT NULL` column added to an existing table. A bare `ADD COLUMN ... NOT NULL` applies fine
   to an empty database and fails on every database that has rows. Split it into
   add-nullable → backfill → `SET NOT NULL` by hand and cover it with a test that migrates a
   *populated* database, since the fresh-database test cannot see the failure.
2. Verify it applies cleanly to a fresh database.
3. Update this file's table listing and, if it holds per-user state, confirm the
   `(user_id, …)` key and index shape.

FK actions are part of the table definition, so a change to a deletion policy after a
migration has merged is an `ALTER TABLE … DROP CONSTRAINT … ADD CONSTRAINT …` migration, not an
edit to the original.

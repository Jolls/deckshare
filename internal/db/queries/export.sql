-- Export (#59, #140, #84, #355). Every statement here is called only from internal/apkg/dbexport.go. The
-- first three decide which decks are in the package: one deck the caller can view, every deck they own, or
-- every deck they can view. The rest take those decks as deck_ids, and each is scoped two ways at once:
--
--   * by DECK. Card membership is the definition: a card is in the export iff its own cards.deck_id is
--     one of these decks (architecture.md §20 -- cards.deck_id is authoritative, notes.deck_id is only
--     the note's home deck), and a note is in iff it has such a card. Note types follow the notes,
--     because Anki's package format cannot carry a note without its note type.
--
--   * by CALLER -- deck_access, never owner_id alone (CLAUDE.md §9's "no cross-user reads without a
--     deck_access row", "authorisation is explicit at the query layer"). The deck_access join is
--     repeated on every statement rather than trusted to the first three; deck_access is primary-keyed
--     (deck_id, user_id), so the join is a guard, never a fan-out.
--
-- user_card_state/review_log are the caller's OWN rows on these decks' cards -- not the owner's. A
-- shared deck's other reviewers' progress is exactly what apkg-format.md's Export section says
-- cannot be represented in a single Anki collection.
--
-- Decks, note types and notes put the caller's own rows first: names and guids are unique only per owner,
-- and when two rows share one, the first keeps it (dbexport.go).

-- name: GetDeckForExport :one
SELECT d.* FROM decks d
JOIN deck_access da ON da.deck_id = d.id AND da.user_id = sqlc.arg(caller_id) AND da.can_view
WHERE d.id = sqlc.arg(deck_id);

-- name: ListOwnedDecksForExport :many
SELECT d.* FROM decks d
JOIN deck_access da ON da.deck_id = d.id AND da.user_id = sqlc.arg(caller_id) AND da.can_view
WHERE d.owner_id = sqlc.arg(caller_id)
ORDER BY d.id;

-- name: ListViewableDecksForExport :many
SELECT d.* FROM decks d
JOIN deck_access da ON da.deck_id = d.id AND da.user_id = sqlc.arg(caller_id) AND da.can_view
ORDER BY (d.owner_id <> sqlc.arg(caller_id)), d.id;

-- name: ListNoteTypesForExport :many
SELECT nt.* FROM note_types nt
WHERE EXISTS (
    SELECT 1 FROM notes n
    JOIN cards c ON c.note_id = n.id
    JOIN deck_access da ON da.deck_id = c.deck_id AND da.user_id = sqlc.arg(caller_id) AND da.can_view
    WHERE n.note_type_id = nt.id AND c.deck_id = ANY(sqlc.arg(deck_ids)::uuid[])
)
ORDER BY (nt.owner_id <> sqlc.arg(caller_id)), nt.id;

-- All the caller's note types, exported or not, with what tells two of one name apart.
-- name: ListOwnedNoteTypesForExport :many
SELECT nt.name, nt.is_cloze,
       ARRAY(SELECT f.name FROM fields f WHERE f.note_type_id = nt.id ORDER BY f.ordinal)::text[] AS fields,
       ARRAY(SELECT t.qfmt FROM templates t WHERE t.note_type_id = nt.id ORDER BY t.ordinal)::text[] AS qfmts,
       ARRAY(SELECT t.afmt FROM templates t WHERE t.note_type_id = nt.id ORDER BY t.ordinal)::text[] AS afmts
FROM note_types nt
WHERE nt.owner_id = sqlc.arg(caller_id);

-- name: ListFieldsForExport :many
SELECT f.* FROM fields f
WHERE EXISTS (
    SELECT 1 FROM notes n
    JOIN cards c ON c.note_id = n.id
    JOIN deck_access da ON da.deck_id = c.deck_id AND da.user_id = sqlc.arg(caller_id) AND da.can_view
    WHERE n.note_type_id = f.note_type_id AND c.deck_id = ANY(sqlc.arg(deck_ids)::uuid[])
)
ORDER BY f.note_type_id, f.ordinal;

-- name: ListTemplatesForExport :many
SELECT t.* FROM templates t
WHERE EXISTS (
    SELECT 1 FROM notes n
    JOIN cards c ON c.note_id = n.id
    JOIN deck_access da ON da.deck_id = c.deck_id AND da.user_id = sqlc.arg(caller_id) AND da.can_view
    WHERE n.note_type_id = t.note_type_id AND c.deck_id = ANY(sqlc.arg(deck_ids)::uuid[])
)
ORDER BY t.note_type_id, t.ordinal;

-- name: ListNotesForExport :many
SELECT n.* FROM notes n
WHERE EXISTS (
    SELECT 1 FROM cards c
    JOIN deck_access da ON da.deck_id = c.deck_id AND da.user_id = sqlc.arg(caller_id) AND da.can_view
    WHERE c.note_id = n.id AND c.deck_id = ANY(sqlc.arg(deck_ids)::uuid[])
)
ORDER BY (n.owner_id <> sqlc.arg(caller_id)), n.id;

-- name: ListCardsForExport :many
SELECT c.* FROM cards c
JOIN deck_access da ON da.deck_id = c.deck_id AND da.user_id = sqlc.arg(caller_id) AND da.can_view
WHERE c.deck_id = ANY(sqlc.arg(deck_ids)::uuid[])
ORDER BY c.id;

-- name: ListUserCardStateForExport :many
SELECT ucs.* FROM user_card_state ucs
JOIN cards c ON c.id = ucs.card_id
JOIN deck_access da ON da.deck_id = c.deck_id AND da.user_id = sqlc.arg(caller_id) AND da.can_view
WHERE c.deck_id = ANY(sqlc.arg(deck_ids)::uuid[]) AND ucs.user_id = sqlc.arg(caller_id);

-- name: ListReviewLogForExport :many
SELECT rl.* FROM review_log rl
JOIN cards c ON c.id = rl.card_id
JOIN deck_access da ON da.deck_id = c.deck_id AND da.user_id = sqlc.arg(caller_id) AND da.can_view
WHERE c.deck_id = ANY(sqlc.arg(deck_ids)::uuid[]) AND rl.user_id = sqlc.arg(caller_id)
ORDER BY rl.card_id, rl.reviewed_at, rl.id;

-- Every file the decks have a ref to; exportmedia.go keeps the ones the exported notes use.
-- name: ListMediaRefsForExport :many
SELECT mr.* FROM media_refs mr
JOIN deck_access da ON da.deck_id = mr.deck_id AND da.user_id = sqlc.arg(caller_id) AND da.can_view
WHERE mr.deck_id = ANY(sqlc.arg(deck_ids)::uuid[]);

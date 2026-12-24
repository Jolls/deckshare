-- name: GetMediaRef :one
SELECT * FROM media_refs WHERE deck_id = $1 AND filename = $2;

-- No deck_access join (CLAUDE.md §9): callers are internal/review's renderQueueRows, for a deck
-- the review handler has already authorised with GetDeckForStudy (can_view AND can_study), and
-- internal/http's note-preview handlers (note_preview.go), each of which has already authorised
-- the same deck via GetNoteForContentEdit / GetDeckForContentEdit before calling this.
-- name: ListMediaRefsForDeck :many
SELECT * FROM media_refs WHERE deck_id = $1;

-- First-seen-wins (docs/schema.md, Media): within one import collectMedia already resolves a
-- same-name collision before this is ever called; ON CONFLICT DO NOTHING extends the same policy
-- across re-imports -- the first ref a name ever got, on that deck, is the one kept.
-- name: CreateMediaRef :exec
INSERT INTO media_refs (deck_id, filename, sha256) VALUES ($1, $2, $3)
ON CONFLICT (deck_id, filename) DO NOTHING;

-- No deck_access join (CLAUDE.md §9): the caller (MoveNote) has already authorised content edit on
-- both decks in the same transaction. filenames must be only what the moved note references --
-- a ref makes its blob visible to everyone on the target deck, so copying all of the source deck's
-- refs would expose media the move never touched. A name the target deck already has keeps its
-- existing ref, the same first-seen-wins policy as CreateMediaRef.
-- name: CopyMediaRefs :exec
INSERT INTO media_refs (deck_id, filename, sha256)
SELECT sqlc.arg(target_deck_id)::uuid, mr.filename, mr.sha256
FROM media_refs mr
WHERE mr.deck_id = sqlc.arg(source_deck_id) AND mr.filename = ANY(sqlc.arg(filenames)::text[])
ON CONFLICT (deck_id, filename) DO NOTHING;

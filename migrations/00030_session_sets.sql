-- +goose Up
-- #179: a session set is the accounts one browser is signed in to. The cookie holds only the active
-- account's token; a live sibling row in the same set is the whole entitlement to switch to it.
-- The default is evaluated per existing row, so every session already signed in becomes its own set.
ALTER TABLE sessions ADD COLUMN set_id uuid NOT NULL DEFAULT gen_random_uuid();

-- One row per account per set; CreateSession's ON CONFLICT replaces it. Also serves lookups by set_id.
CREATE UNIQUE INDEX sessions_set_id_user_id_key ON sessions (set_id, user_id);

-- +goose Down
DROP INDEX sessions_set_id_user_id_key;
ALTER TABLE sessions DROP COLUMN set_id;

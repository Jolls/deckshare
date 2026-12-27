-- +goose Up
-- #180: set on every session of a browser at once, cleared one account at a time: unlocking A must not
-- unlock B. NULL = unlocked.
ALTER TABLE sessions ADD COLUMN locked_at timestamptz;

-- +goose Down
ALTER TABLE sessions DROP COLUMN locked_at;

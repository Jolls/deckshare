-- name: GetSession :one
SELECT * FROM sessions WHERE id = $1;

-- A NULL set_id starts a new set. In an existing set this replaces the account's row, expired or not,
-- by updating it in place: a concurrent DELETE that is waiting for the row then deletes the new
-- session too, where a delete-and-insert would leave it behind. The account's lock stays (#180).
-- name: CreateSession :exec
INSERT INTO sessions (id, user_id, expires_at, set_id, created_at)
VALUES (sqlc.arg(id), sqlc.arg(user_id), sqlc.arg(expires_at),
        COALESCE(sqlc.narg(set_id)::uuid, gen_random_uuid()), clock_timestamp())
ON CONFLICT (set_id, user_id) DO UPDATE
SET id = EXCLUDED.id, expires_at = EXCLUDED.expires_at, created_at = EXCLUDED.created_at;

-- name: GetSessionUser :one
SELECT sqlc.embed(u), s.expires_at, s.locked_at
FROM sessions s
JOIN users u ON u.id = s.user_id
WHERE s.id = $1 AND s.expires_at > now();

-- name: RenewSession :exec
UPDATE sessions SET expires_at = $2 WHERE id = $1 AND locked_at IS NULL;

-- name: DeleteSession :exec
DELETE FROM sessions WHERE id = $1;

-- name: DeleteExpiredSessions :execrows
DELETE FROM sessions WHERE expires_at < now();

-- name: DeleteSessionsForUser :execrows
DELETE FROM sessions WHERE user_id = $1;

-- Every live session in the set the token belongs to, locked. No rows when the token is not live.
-- ORDER BY is the lock order: two transactions on one set can't deadlock.
-- name: LockSessionSet :many
SELECT s.* FROM sessions s
WHERE s.set_id = (SELECT a.set_id FROM sessions a WHERE a.id = sqlc.arg(token_id) AND a.expires_at > now())
  AND s.expires_at > now()
ORDER BY s.user_id
FOR UPDATE;

-- Ends every token issued for the set while keeping its accounts signed in. A uuid is not a SHA-256
-- hex digest, so no token can match the new ids.
-- name: RotateSessionSet :exec
UPDATE sessions SET id = gen_random_uuid()::text WHERE set_id = $1;

-- name: ListSetMembers :many
SELECT u.id, u.display_name, u.email, (s.id = sqlc.arg(token_id))::bool AS active, s.locked_at
FROM sessions s
JOIN users u ON u.id = s.user_id
WHERE s.set_id = (SELECT a.set_id FROM sessions a WHERE a.id = sqlc.arg(token_id) AND a.expires_at > now())
  AND s.expires_at > now()
ORDER BY lower(u.display_name), u.id;

-- name: DeleteSetMember :exec
DELETE FROM sessions s
WHERE s.user_id = sqlc.arg(user_id)
  AND s.set_id = (SELECT a.set_id FROM sessions a WHERE a.id = sqlc.arg(token_id) AND a.expires_at > now());

-- name: DeleteSessionSet :exec
DELETE FROM sessions WHERE set_id = $1;

-- name: SetSessionSetLocked :exec
UPDATE sessions SET locked_at = clock_timestamp() WHERE set_id = $1;

-- Only for an account whose password was just checked.
-- name: ClearSessionLock :exec
UPDATE sessions SET locked_at = NULL WHERE id = $1;

-- Gives a locked session a new token and keeps it locked, with the same expiry. The new locked_at makes it a
-- new lock for the browser's other tabs (lock.js).
-- name: ReplaceLockedSessionID :exec
UPDATE sessions SET id = sqlc.arg(new_id), locked_at = clock_timestamp() WHERE id = sqlc.arg(id);

-- The password hash of an account in the token's set, locked or not. No rows if it isn't live there.
-- name: GetSetMemberPasswordHash :one
SELECT u.password_hash
FROM sessions s
JOIN users u ON u.id = s.user_id
WHERE s.user_id = sqlc.arg(user_id)
  AND s.expires_at > now()
  AND s.set_id = (SELECT a.set_id FROM sessions a WHERE a.id = sqlc.arg(token_id) AND a.expires_at > now());

-- name: CreateSession :exec
INSERT INTO sessions (id, user_id, token_hash, device_label, created_at, last_seen_at, expires_at)
VALUES (sqlc.arg(id), sqlc.arg(user_id), sqlc.arg(token_hash), sqlc.arg(device_label),
        sqlc.arg(now), sqlc.arg(now), sqlc.arg(expires_at));

-- name: GetLiveSession :one
-- A session that can still be used, with what the Principal needs.
SELECT s.id, s.user_id, s.last_seen_at, s.expires_at, u.verified_at
FROM sessions s
JOIN users u ON u.id = s.user_id
WHERE s.token_hash = sqlc.arg(token_hash)
  AND s.revoked_at IS NULL
  AND s.expires_at > sqlc.arg(now)
  AND u.banned_at IS NULL;

-- name: TouchSession :exec
-- Sliding expiry: each use (at most every few minutes) pushes it forward.
UPDATE sessions
SET last_seen_at = sqlc.arg(now), expires_at = sqlc.arg(expires_at)
WHERE id = sqlc.arg(id);

-- name: RevokeSession :exec
UPDATE sessions
SET revoked_at = sqlc.arg(now)::timestamptz
WHERE id = sqlc.arg(id) AND revoked_at IS NULL;

-- name: RevokeUserSessions :exec
UPDATE sessions
SET revoked_at = sqlc.arg(now)::timestamptz
WHERE user_id = sqlc.arg(user_id) AND revoked_at IS NULL;

-- name: CreateUser :exec
INSERT INTO users (id, verified_at)
VALUES (sqlc.arg(id), sqlc.narg(verified_at));

-- name: GetUser :one
SELECT id, display_name, verified_at, banned_at, created_at
FROM users
WHERE id = sqlc.arg(id);

-- name: MarkUserVerified :exec
-- Keeps the first verification time if already verified.
UPDATE users
SET verified_at = sqlc.arg(verified_at)::timestamptz
WHERE id = sqlc.arg(id) AND verified_at IS NULL;

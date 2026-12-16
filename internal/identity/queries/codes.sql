-- name: RetireCodes :exec
-- Only the newest code for an email and purpose is ever valid: issuing a new
-- one retires the rest.
UPDATE otp_codes
SET consumed_at = sqlc.arg(now)::timestamptz
WHERE email = sqlc.arg(email)
  AND purpose = sqlc.arg(purpose)
  AND consumed_at IS NULL;

-- name: InsertCode :exec
-- created_at comes from the app's clock, like every other time the service
-- compares (expiry, cleanup), so they can't disagree.
INSERT INTO otp_codes (id, email, purpose, user_id, code_hash, expires_at, created_at)
VALUES (sqlc.arg(id), sqlc.arg(email), sqlc.arg(purpose), sqlc.narg(user_id),
        sqlc.arg(code_hash), sqlc.arg(expires_at), sqlc.arg(now));

-- name: ClaimCodeAttempt :one
-- Counts an attempt on the live code *before* the caller compares it, in one
-- atomic statement that commits on its own. Returns no row when there's no
-- live code: none issued, expired, already used, or out of attempts.
UPDATE otp_codes
SET attempts = attempts + 1
WHERE id = (
        SELECT c.id
        FROM otp_codes c
        WHERE c.email = sqlc.arg(email)
          AND c.purpose = sqlc.arg(purpose)
          AND c.consumed_at IS NULL
          AND c.expires_at > sqlc.arg(now)
        ORDER BY c.created_at DESC
        LIMIT 1
    )
  AND attempts < sqlc.arg(max_attempts)::integer
RETURNING id, user_id, code_hash;

-- name: ConsumeCode :one
-- Marks the code used. Returns no row if it was used meanwhile, so the same
-- code can never sign in twice.
UPDATE otp_codes
SET consumed_at = sqlc.arg(now)::timestamptz
WHERE id = sqlc.arg(id) AND consumed_at IS NULL
RETURNING id;

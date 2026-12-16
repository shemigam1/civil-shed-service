-- Housekeeping, run by the nightly identity.cleanup job.

-- name: DeleteOldCodes :execrows
-- Codes are useless 10 minutes after they're issued; a day's grace keeps
-- recent ones around for debugging.
DELETE FROM otp_codes
WHERE created_at < sqlc.arg(before)::timestamptz;

-- name: DeleteOldSessions :execrows
-- Sessions that ended (revoked or expired) before the cutoff.
DELETE FROM sessions
WHERE revoked_at < sqlc.arg(before)::timestamptz
   OR expires_at < sqlc.arg(before)::timestamptz;

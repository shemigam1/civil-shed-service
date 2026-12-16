-- name: AddEmail :exec
INSERT INTO user_emails (id, user_id, email, kind, verified_at)
VALUES (sqlc.arg(id), sqlc.arg(user_id), sqlc.arg(email), sqlc.arg(kind), sqlc.arg(verified_at));

-- name: GetEmailOwner :one
-- Who owns this (verified) address, if anyone. Used to sign in with any
-- verified address and to stop an address being added to a second account.
SELECT user_id, kind
FROM user_emails
WHERE email = sqlc.arg(email);

-- name: ListUserEmails :many
SELECT email, kind, verified_at
FROM user_emails
WHERE user_id = sqlc.arg(user_id)
ORDER BY created_at;

-- name: IsStudentDomain :one
SELECT EXISTS (
    SELECT 1 FROM student_domains WHERE domain = sqlc.arg(domain)
);

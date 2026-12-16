-- Identity: users, their email addresses, one-time sign-in codes and sessions.
--
-- Conventions (follow these in every migration):
--   * uuid primary keys with no default: IDs are UUIDv7 from ids.New() in Go
--   * timestamptz for every time; created_at NOT NULL DEFAULT now()
--   * text + CHECK instead of Postgres enums, so adding a value is one line
--   * an index for each lookup the queries actually run, named <table>_<what>

-- +goose Up

CREATE TABLE users (
    id           uuid PRIMARY KEY,
    display_name text NOT NULL DEFAULT '',
    -- Set once the user verifies a student email; unlocks posting, status
    -- reports and voting.
    verified_at  timestamptz,
    -- Banned users can't sign in; banning also revokes every session.
    banned_at    timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now()
);

-- Only verified addresses are stored: an address is added when its one-time
-- code is confirmed, so pending addresses live in otp_codes, not here.
-- Any address here can be used to sign in.
CREATE TABLE user_emails (
    id          uuid PRIMARY KEY,
    user_id     uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    email       text NOT NULL CHECK (email = lower(email)),
    -- 'student' = on a student domain (proves enrolment); 'login' = any other.
    kind        text NOT NULL CHECK (kind IN ('login', 'student')),
    verified_at timestamptz NOT NULL DEFAULT now(),
    created_at  timestamptz NOT NULL DEFAULT now()
);
-- An address belongs to one account. Never moved automatically: real mix-ups
-- go through an admin merge.
CREATE UNIQUE INDEX user_emails_email ON user_emails (email);
-- One student email per user.
CREATE UNIQUE INDEX user_emails_one_student ON user_emails (user_id) WHERE kind = 'student';

CREATE TABLE otp_codes (
    id          uuid PRIMARY KEY,
    email       text NOT NULL CHECK (email = lower(email)),
    purpose     text NOT NULL CHECK (purpose IN ('login', 'verify_student')),
    -- The account adding a student email; NULL for sign-in codes.
    user_id     uuid REFERENCES users (id) ON DELETE CASCADE,
    -- HMAC-SHA256 of the code under OTP_SECRET; the code itself is never stored.
    code_hash   bytea NOT NULL,
    attempts    integer NOT NULL DEFAULT 0,
    expires_at  timestamptz NOT NULL,
    -- Set when used, or when a newer code for the same email and purpose
    -- replaces it.
    consumed_at timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now(),
    CHECK ((purpose = 'verify_student') = (user_id IS NOT NULL))
);
-- "The latest unused code for this email and purpose."
CREATE INDEX otp_codes_active ON otp_codes (email, purpose, created_at DESC)
    WHERE consumed_at IS NULL;

CREATE TABLE sessions (
    id           uuid PRIMARY KEY,
    user_id      uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    -- SHA-256 of the cs_sess_ token; the token itself is never stored.
    token_hash   bytea NOT NULL UNIQUE,
    device_label text NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    -- Refreshed at most every few minutes, together with the sliding expiry.
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    revoked_at   timestamptz
);
-- Logout-all and bans revoke every live session of a user.
CREATE INDEX sessions_user_live ON sessions (user_id) WHERE revoked_at IS NULL;

-- Email domains that prove someone is a student.
CREATE TABLE student_domains (
    domain      text PRIMARY KEY CHECK (domain = lower(domain)),
    institution text NOT NULL
);

INSERT INTO student_domains (domain, institution)
VALUES ('live.unilag.edu.ng', 'University of Lagos');

-- +goose Down

DROP TABLE student_domains;
DROP TABLE sessions;
DROP TABLE otp_codes;
DROP TABLE user_emails;
DROP TABLE users;

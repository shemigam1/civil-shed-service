// Package identity is the M1 module: sign-in by one-time email code, opaque
// sessions, and student verification by school email.
//
// It is also the template for every other module:
//
//	queries/*.sql   SQL, turned into store/ by `make sqlc`
//	store/          generated, never edited
//	service.go      the rules; takes a clock, returns domain errors (ErrXxx)
//	http.go         decode → validate → call service → map errors → JSON
//	*_test.go       pure functions unit-tested; service tested on a real
//	                database (dbtest) with a fake clock
package identity

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/shemigami/civil-shed-service/internal/auth"
	"github.com/shemigami/civil-shed-service/internal/clock"
	"github.com/shemigami/civil-shed-service/internal/database"
	"github.com/shemigami/civil-shed-service/internal/identity/store"
	"github.com/shemigami/civil-shed-service/internal/ids"
	"github.com/shemigami/civil-shed-service/internal/mail"
)

const (
	codeTTL         = 10 * time.Minute
	maxCodeAttempts = 5
	sessionTTL      = 60 * 24 * time.Hour
	// touchEvery limits session writes: last_seen_at and the sliding expiry
	// are updated at most this often per session.
	touchEvery = 5 * time.Minute
)

type codePurpose string

const (
	purposeLogin         codePurpose = "login"
	purposeVerifyStudent codePurpose = "verify_student"
)

const (
	kindLogin   = "login"
	kindStudent = "student"
)

// Domain errors. The HTTP layer maps each to a status and an error code.
var (
	ErrInvalidEmail     = errors.New("identity: invalid email address")
	ErrInvalidCode      = errors.New("identity: wrong code")
	ErrCodeExpired      = errors.New("identity: no live code (expired, used or out of attempts)")
	ErrNotStudentDomain = errors.New("identity: not a student email domain")
	ErrEmailTaken       = errors.New("identity: email belongs to another account")
	ErrAlreadyStudent   = errors.New("identity: account already has a student email")
	ErrBanned           = errors.New("identity: account is banned")
)

// User is what the rest of the app (and the HTTP layer) sees of an account.
type User struct {
	ID          uuid.UUID
	DisplayName string
	Verified    bool
	Emails      []Email
}

type Email struct {
	Address string
	Kind    string // "login" or "student"
}

// NewSession is the result of signing in. Token goes in the cookie and is
// never stored or logged.
type NewSession struct {
	Token     string
	ExpiresAt time.Time
	User      User
}

type Config struct {
	// OTPSecret keys the HMAC of one-time codes. At least 32 bytes.
	OTPSecret []byte
}

type Service struct {
	db     *database.DB
	q      *store.Queries
	clock  clock.Clock
	outbox mail.Outbox
	codes  codeHasher
}

func NewService(db *database.DB, clk clock.Clock, outbox mail.Outbox, cfg Config) (*Service, error) {
	if len(cfg.OTPSecret) < 32 {
		return nil, errors.New("identity: OTP secret must be at least 32 bytes")
	}
	return &Service{
		db:     db,
		q:      store.New(db),
		clock:  clk,
		outbox: outbox,
		codes:  codeHasher{secret: cfg.OTPSecret},
	}, nil
}

// Sign-in

// RequestLoginCode emails a sign-in code. It behaves the same whether or not
// the address has an account, so it can't be used to find out who's signed up.
func (s *Service) RequestLoginCode(ctx context.Context, rawEmail string) error {
	email, ok := normaliseEmail(rawEmail)
	if !ok {
		return ErrInvalidEmail
	}
	return s.issueCode(ctx, email, purposeLogin, nil)
}

// VerifyLoginCode checks a sign-in code and opens a session. Any verified
// address on an account signs into it; an unknown address creates an account,
// already verified when it's on a student domain.
func (s *Service) VerifyLoginCode(ctx context.Context, rawEmail, rawCode, deviceLabel string) (NewSession, error) {
	email, ok := normaliseEmail(rawEmail)
	if !ok {
		return NewSession{}, ErrInvalidEmail
	}
	code, err := s.checkCode(ctx, email, purposeLogin, rawCode)
	if err != nil {
		return NewSession{}, err
	}

	now := s.clock.Now()
	var out NewSession

	err = s.db.InTx(ctx, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)

		if err := consume(ctx, q, code.ID, now); err != nil {
			return err
		}

		userID, err := s.findOrCreateAccount(ctx, q, email, now)
		if err != nil {
			return err
		}

		user, err := q.GetUser(ctx, userID)
		if err != nil {
			return err
		}
		if user.BannedAt != nil {
			return ErrBanned
		}

		token, hash := newSessionToken()
		expiresAt := now.Add(sessionTTL)
		err = q.CreateSession(ctx, store.CreateSessionParams{
			ID:          ids.New(),
			UserID:      userID,
			TokenHash:   hash,
			DeviceLabel: deviceLabel,
			Now:         now,
			ExpiresAt:   expiresAt,
		})
		if err != nil {
			return err
		}

		out.Token, out.ExpiresAt = token, expiresAt
		out.User, err = loadUser(ctx, q, userID)
		return err
	})
	if err != nil {
		return NewSession{}, err
	}
	return out, nil
}

func (s *Service) findOrCreateAccount(ctx context.Context, q *store.Queries, email string, now time.Time) (uuid.UUID, error) {
	owner, err := q.GetEmailOwner(ctx, email)
	if err == nil {
		return owner.UserID, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, err
	}

	isStudent, err := q.IsStudentDomain(ctx, emailDomain(email))
	if err != nil {
		return uuid.Nil, err
	}

	userID := ids.New()
	kind := kindLogin
	var verifiedAt *time.Time
	if isStudent {
		kind, verifiedAt = kindStudent, &now
	}

	if err := q.CreateUser(ctx, store.CreateUserParams{ID: userID, VerifiedAt: verifiedAt}); err != nil {
		return uuid.Nil, err
	}
	err = q.AddEmail(ctx, store.AddEmailParams{
		ID: ids.New(), UserID: userID, Email: email, Kind: kind, VerifiedAt: now,
	})
	if isUniqueViolation(err) {
		// Someone else verified this address in the same instant.
		return uuid.Nil, ErrEmailTaken
	}
	return userID, err
}

// Student verification

// RequestStudentCode emails a code to a student address the signed-in user
// wants to add.
func (s *Service) RequestStudentCode(ctx context.Context, userID uuid.UUID, rawEmail string) error {
	email, ok := normaliseEmail(rawEmail)
	if !ok {
		return ErrInvalidEmail
	}

	isStudent, err := s.q.IsStudentDomain(ctx, emailDomain(email))
	if err != nil {
		return err
	}
	if !isStudent {
		return ErrNotStudentDomain
	}

	if err := s.checkCanAddStudentEmail(ctx, s.q, userID, email); err != nil {
		return err
	}
	return s.issueCode(ctx, email, purposeVerifyStudent, &userID)
}

// VerifyStudentCode adds the student address to the account and marks the
// user verified.
func (s *Service) VerifyStudentCode(ctx context.Context, userID uuid.UUID, rawEmail, rawCode string) (User, error) {
	email, ok := normaliseEmail(rawEmail)
	if !ok {
		return User{}, ErrInvalidEmail
	}
	code, err := s.checkCode(ctx, email, purposeVerifyStudent, rawCode)
	if err != nil {
		return User{}, err
	}
	// The code was requested by a specific account; another can't use it.
	if code.UserID == nil || *code.UserID != userID {
		return User{}, ErrCodeExpired
	}

	now := s.clock.Now()
	var out User

	err = s.db.InTx(ctx, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)

		if err := consume(ctx, q, code.ID, now); err != nil {
			return err
		}
		// Re-check inside the transaction: things may have changed since
		// the code was sent.
		if err := s.checkCanAddStudentEmail(ctx, q, userID, email); err != nil {
			return err
		}

		err := q.AddEmail(ctx, store.AddEmailParams{
			ID: ids.New(), UserID: userID, Email: email, Kind: kindStudent, VerifiedAt: now,
		})
		if isUniqueViolation(err) {
			return ErrEmailTaken
		}
		if err != nil {
			return err
		}

		if err := q.MarkUserVerified(ctx, store.MarkUserVerifiedParams{ID: userID, VerifiedAt: now}); err != nil {
			return err
		}

		out, err = loadUser(ctx, q, userID)
		return err
	})
	return out, err
}

func (s *Service) checkCanAddStudentEmail(ctx context.Context, q *store.Queries, userID uuid.UUID, email string) error {
	emails, err := q.ListUserEmails(ctx, userID)
	if err != nil {
		return err
	}
	for _, e := range emails {
		if e.Kind == kindStudent {
			return ErrAlreadyStudent
		}
	}

	owner, err := q.GetEmailOwner(ctx, email)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil
	case err != nil:
		return err
	case owner.UserID == userID:
		return ErrAlreadyStudent
	default:
		return ErrEmailTaken
	}
}

// Sessions (implements auth.Authenticator)

// Authenticate resolves a session token. It slides the expiry forward when
// the session hasn't been touched for touchEvery, and reports the new expiry
// so the middleware re-sends the cookie.
func (s *Service) Authenticate(ctx context.Context, token string) (auth.Session, error) {
	if !looksLikeSessionToken(token) {
		return auth.Session{}, auth.ErrInvalidSession
	}

	now := s.clock.Now()
	row, err := s.q.GetLiveSession(ctx, store.GetLiveSessionParams{
		TokenHash: hashSessionToken(token),
		Now:       now,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.Session{}, auth.ErrInvalidSession
	}
	if err != nil {
		return auth.Session{}, err
	}

	sess := auth.Session{Principal: auth.Principal{
		UserID:    row.UserID,
		SessionID: row.ID,
		Verified:  row.VerifiedAt != nil,
	}}

	if now.Sub(row.LastSeenAt) >= touchEvery {
		expiresAt := now.Add(sessionTTL)
		err := s.q.TouchSession(ctx, store.TouchSessionParams{ID: row.ID, Now: now, ExpiresAt: expiresAt})
		if err != nil {
			return auth.Session{}, err
		}
		sess.ExpiresAt = expiresAt
	}
	return sess, nil
}

// Logout revokes one session.
func (s *Service) Logout(ctx context.Context, sessionID uuid.UUID) error {
	return s.q.RevokeSession(ctx, store.RevokeSessionParams{ID: sessionID, Now: s.clock.Now()})
}

// LogoutAll revokes every session of the user, on every device.
func (s *Service) LogoutAll(ctx context.Context, userID uuid.UUID) error {
	return s.q.RevokeUserSessions(ctx, store.RevokeUserSessionsParams{UserID: userID, Now: s.clock.Now()})
}

// User returns the account with its addresses.
func (s *Service) User(ctx context.Context, userID uuid.UUID) (User, error) {
	return loadUser(ctx, s.q, userID)
}

// Codes

// issueCode retires older codes, stores the new one's hash and queues the
// email, all in one transaction: the email job exists if and only if the code
// does. A River worker sends it (with retries) after the commit, so the
// request doesn't wait on the email provider.
func (s *Service) issueCode(ctx context.Context, email string, purpose codePurpose, userID *uuid.UUID) error {
	code := newCode()
	now := s.clock.Now()

	return s.db.InTx(ctx, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if err := q.RetireCodes(ctx, store.RetireCodesParams{Now: now, Email: email, Purpose: string(purpose)}); err != nil {
			return err
		}
		err := q.InsertCode(ctx, store.InsertCodeParams{
			ID:        ids.New(),
			Email:     email,
			Purpose:   string(purpose),
			UserID:    userID,
			CodeHash:  s.codes.hash(email, purpose, code),
			ExpiresAt: now.Add(codeTTL),
			Now:       now,
		})
		if err != nil {
			return err
		}
		return s.outbox.EnqueueTx(ctx, tx, codeMessage(email, purpose, code))
	})
}

func codeMessage(email string, purpose codePurpose, code string) mail.Message {
	minutes := int(codeTTL.Minutes())
	if purpose == purposeVerifyStudent {
		return mail.Message{
			To:      email,
			Subject: fmt.Sprintf("%s is your Civil Shed student verification code", code),
			Text: fmt.Sprintf("Use %s to verify this student email on Civil Shed. "+
				"It expires in %d minutes.\n\nIf you didn't ask for this, you can ignore this email.", code, minutes),
		}
	}
	return mail.Message{
		To:      email,
		Subject: fmt.Sprintf("%s is your Civil Shed sign-in code", code),
		Text: fmt.Sprintf("Use %s to sign in to Civil Shed. It expires in %d minutes.\n\n"+
			"If you didn't ask for this, you can ignore this email.", code, minutes),
	}
}

// checkCode counts an attempt on the live code (committed straight away, so a
// failed guess still counts) and then compares.
func (s *Service) checkCode(ctx context.Context, email string, purpose codePurpose, rawCode string) (store.ClaimCodeAttemptRow, error) {
	code, ok := normaliseCode(rawCode)
	if !ok {
		return store.ClaimCodeAttemptRow{}, ErrInvalidCode
	}

	row, err := s.q.ClaimCodeAttempt(ctx, store.ClaimCodeAttemptParams{
		Email:       email,
		Purpose:     string(purpose),
		Now:         s.clock.Now(),
		MaxAttempts: maxCodeAttempts,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return store.ClaimCodeAttemptRow{}, ErrCodeExpired
	}
	if err != nil {
		return store.ClaimCodeAttemptRow{}, err
	}

	if !s.codes.matches(row.CodeHash, email, purpose, code) {
		return store.ClaimCodeAttemptRow{}, ErrInvalidCode
	}
	return row, nil
}

func consume(ctx context.Context, q *store.Queries, codeID uuid.UUID, now time.Time) error {
	_, err := q.ConsumeCode(ctx, store.ConsumeCodeParams{ID: codeID, Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrCodeExpired // used by a concurrent request
	}
	return err
}

func loadUser(ctx context.Context, q *store.Queries, userID uuid.UUID) (User, error) {
	u, err := q.GetUser(ctx, userID)
	if err != nil {
		return User{}, err
	}
	rows, err := q.ListUserEmails(ctx, userID)
	if err != nil {
		return User{}, err
	}

	user := User{
		ID:          u.ID,
		DisplayName: u.DisplayName,
		Verified:    u.VerifiedAt != nil,
		Emails:      make([]Email, 0, len(rows)),
	}
	for _, r := range rows {
		user.Emails = append(user.Emails, Email{Address: r.Email, Kind: r.Kind})
	}
	return user, nil
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

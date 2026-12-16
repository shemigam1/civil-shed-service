package identity

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/shemigami/civil-shed-service/internal/auth"
	"github.com/shemigami/civil-shed-service/internal/clock"
	"github.com/shemigami/civil-shed-service/internal/dbtest"
	"github.com/shemigami/civil-shed-service/internal/mail"
)

const (
	personal = "ada@example.com"
	student  = "190404001@live.unilag.edu.ng"
)

type fixture struct {
	svc   *Service
	mail  *mail.Recorder
	clock *clock.Fake
	ctx   context.Context
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := dbtest.New(t)
	rec := &mail.Recorder{}
	clk := clock.NewFake(time.Date(2026, 12, 16, 7, 42, 0, 0, time.UTC))

	svc, err := NewService(db, clk, rec, Config{OTPSecret: []byte("test-otp-secret-test-otp-secret!")})
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{svc: svc, mail: rec, clock: clk, ctx: context.Background()}
}

var sixDigits = regexp.MustCompile(`\b\d{6}\b`)

// lastCode returns the code in the latest email to addr.
func (f *fixture) lastCode(t *testing.T, addr string) string {
	t.Helper()
	msg, ok := f.mail.Last(addr)
	if !ok {
		t.Fatalf("no email sent to %s", addr)
	}
	code := sixDigits.FindString(msg.Text)
	if code == "" {
		t.Fatalf("no code in email: %q", msg.Text)
	}
	return code
}

// signIn runs the whole login flow and returns the new session.
func (f *fixture) signIn(t *testing.T, email string) NewSession {
	t.Helper()
	if err := f.svc.RequestLoginCode(f.ctx, email); err != nil {
		t.Fatalf("request code: %v", err)
	}
	sent, _ := normaliseEmail(email) // the code goes to the normalised address
	sess, err := f.svc.VerifyLoginCode(f.ctx, email, f.lastCode(t, sent), "test")
	if err != nil {
		t.Fatalf("verify code: %v", err)
	}
	return sess
}

func (f *fixture) addStudentEmail(t *testing.T, userID uuid.UUID, email string) User {
	t.Helper()
	if err := f.svc.RequestStudentCode(f.ctx, userID, email); err != nil {
		t.Fatalf("request student code: %v", err)
	}
	u, err := f.svc.VerifyStudentCode(f.ctx, userID, email, f.lastCode(t, email))
	if err != nil {
		t.Fatalf("verify student code: %v", err)
	}
	return u
}

func wantErr(t *testing.T, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("got error %v, want %v", got, want)
	}
}

// Sign-in

func TestSignInCreatesUnverifiedAccount(t *testing.T) {
	f := newFixture(t)
	sess := f.signIn(t, "  Ada@Example.com ")

	if sess.User.Verified {
		t.Fatal("a personal address must not verify the account")
	}
	if len(sess.User.Emails) != 1 || sess.User.Emails[0] != (Email{Address: personal, Kind: kindLogin}) {
		t.Fatalf("emails = %+v", sess.User.Emails)
	}
	if !looksLikeSessionToken(sess.Token) {
		t.Fatalf("token %q", sess.Token)
	}
	if want := f.clock.Now().Add(sessionTTL); !sess.ExpiresAt.Equal(want) {
		t.Fatalf("expires %v, want %v", sess.ExpiresAt, want)
	}
}

func TestSignInWithStudentEmailVerifiesStraightAway(t *testing.T) {
	f := newFixture(t)
	sess := f.signIn(t, student)

	if !sess.User.Verified {
		t.Fatal("signing up with a student address should verify the account")
	}
	if sess.User.Emails[0].Kind != kindStudent {
		t.Fatalf("kind = %q", sess.User.Emails[0].Kind)
	}
}

func TestAnyVerifiedAddressSignsIntoTheSameAccount(t *testing.T) {
	f := newFixture(t)
	first := f.signIn(t, personal)
	f.addStudentEmail(t, first.User.ID, student)

	again := f.signIn(t, student)
	if again.User.ID != first.User.ID {
		t.Fatal("the student address should sign into the existing account, not create one")
	}
	if !again.User.Verified || len(again.User.Emails) != 2 {
		t.Fatalf("user = %+v", again.User)
	}
}

func TestRequestCodeRejectsBadEmail(t *testing.T) {
	f := newFixture(t)
	wantErr(t, f.svc.RequestLoginCode(f.ctx, "not-an-email"), ErrInvalidEmail)
	if f.mail.Count() != 0 {
		t.Fatal("nothing should be sent")
	}
}

func TestWrongCodesRunOutOfAttempts(t *testing.T) {
	f := newFixture(t)
	if err := f.svc.RequestLoginCode(f.ctx, personal); err != nil {
		t.Fatal(err)
	}
	right := f.lastCode(t, personal)
	wrong := "000000"
	if right == wrong {
		wrong = "111111"
	}

	for i := range maxCodeAttempts {
		_, err := f.svc.VerifyLoginCode(f.ctx, personal, wrong, "")
		if !errors.Is(err, ErrInvalidCode) {
			t.Fatalf("attempt %d: got %v, want ErrInvalidCode", i+1, err)
		}
	}

	_, err := f.svc.VerifyLoginCode(f.ctx, personal, right, "")
	wantErr(t, err, ErrCodeExpired) // even the right code is refused now
}

func TestMalformedCodeDoesNotUseAnAttempt(t *testing.T) {
	f := newFixture(t)
	if err := f.svc.RequestLoginCode(f.ctx, personal); err != nil {
		t.Fatal(err)
	}
	for range maxCodeAttempts + 2 {
		_, err := f.svc.VerifyLoginCode(f.ctx, personal, "12ab", "")
		wantErr(t, err, ErrInvalidCode)
	}
	if _, err := f.svc.VerifyLoginCode(f.ctx, personal, f.lastCode(t, personal), ""); err != nil {
		t.Fatalf("typos shouldn't burn attempts: %v", err)
	}
}

func TestCodeExpires(t *testing.T) {
	f := newFixture(t)
	if err := f.svc.RequestLoginCode(f.ctx, personal); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(codeTTL + time.Second)

	_, err := f.svc.VerifyLoginCode(f.ctx, personal, f.lastCode(t, personal), "")
	wantErr(t, err, ErrCodeExpired)
}

func TestCodeWorksOnce(t *testing.T) {
	f := newFixture(t)
	f.signIn(t, personal)

	_, err := f.svc.VerifyLoginCode(f.ctx, personal, f.lastCode(t, personal), "")
	wantErr(t, err, ErrCodeExpired)
}

func TestNewCodeRetiresTheOldOne(t *testing.T) {
	f := newFixture(t)
	if err := f.svc.RequestLoginCode(f.ctx, personal); err != nil {
		t.Fatal(err)
	}
	old := f.lastCode(t, personal)
	if err := f.svc.RequestLoginCode(f.ctx, personal); err != nil {
		t.Fatal(err)
	}
	fresh := f.lastCode(t, personal)

	if old != fresh {
		_, err := f.svc.VerifyLoginCode(f.ctx, personal, old, "")
		wantErr(t, err, ErrInvalidCode)
	}
	if _, err := f.svc.VerifyLoginCode(f.ctx, personal, fresh, ""); err != nil {
		t.Fatalf("newest code should work: %v", err)
	}
}

func TestCodeIsBoundToItsEmail(t *testing.T) {
	f := newFixture(t)
	if err := f.svc.RequestLoginCode(f.ctx, personal); err != nil {
		t.Fatal(err)
	}
	_, err := f.svc.VerifyLoginCode(f.ctx, "bob@example.com", f.lastCode(t, personal), "")
	wantErr(t, err, ErrCodeExpired) // bob has no live code
}

func TestBannedUserCannotSignInAndLosesSessions(t *testing.T) {
	f := newFixture(t)
	sess := f.signIn(t, personal)

	_, err := f.svc.db.Exec(f.ctx, `UPDATE users SET banned_at = now() WHERE id = $1`, sess.User.ID)
	if err != nil {
		t.Fatal(err)
	}

	_, err = f.svc.Authenticate(f.ctx, sess.Token)
	wantErr(t, err, auth.ErrInvalidSession)

	if err := f.svc.RequestLoginCode(f.ctx, personal); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.VerifyLoginCode(f.ctx, personal, f.lastCode(t, personal), "")
	wantErr(t, err, ErrBanned)
}

// Student verification

func TestStudentVerification(t *testing.T) {
	f := newFixture(t)
	ada := f.signIn(t, personal)

	u := f.addStudentEmail(t, ada.User.ID, student)
	if !u.Verified {
		t.Fatal("adding a student email should verify the account")
	}

	// The session picks it up without signing in again.
	s, err := f.svc.Authenticate(f.ctx, ada.Token)
	if err != nil || !s.Principal.Verified {
		t.Fatalf("principal = %+v, err %v", s.Principal, err)
	}

	wantErr(t, f.svc.RequestStudentCode(f.ctx, ada.User.ID, "190404002@live.unilag.edu.ng"), ErrAlreadyStudent)
}

func TestStudentEmailRules(t *testing.T) {
	f := newFixture(t)
	ada := f.signIn(t, personal)
	bob := f.signIn(t, "bob@example.com")

	wantErr(t, f.svc.RequestStudentCode(f.ctx, ada.User.ID, "ada@gmail.com"), ErrNotStudentDomain)
	wantErr(t, f.svc.RequestStudentCode(f.ctx, ada.User.ID, "nope"), ErrInvalidEmail)

	f.addStudentEmail(t, ada.User.ID, student)
	wantErr(t, f.svc.RequestStudentCode(f.ctx, bob.User.ID, student), ErrEmailTaken)
}

func TestStudentCodeOnlyWorksForTheAccountThatAskedForIt(t *testing.T) {
	f := newFixture(t)
	ada := f.signIn(t, personal)
	bob := f.signIn(t, "bob@example.com")

	if err := f.svc.RequestStudentCode(f.ctx, ada.User.ID, student); err != nil {
		t.Fatal(err)
	}
	_, err := f.svc.VerifyStudentCode(f.ctx, bob.User.ID, student, f.lastCode(t, student))
	wantErr(t, err, ErrCodeExpired)
}

// Sessions

func TestAuthenticate(t *testing.T) {
	f := newFixture(t)
	sess := f.signIn(t, personal)

	s, err := f.svc.Authenticate(f.ctx, sess.Token)
	if err != nil {
		t.Fatal(err)
	}
	if s.Principal.UserID != sess.User.ID || s.Principal.Verified {
		t.Fatalf("principal = %+v", s.Principal)
	}

	for _, bad := range []string{"", "junk", sess.Token[:len(sess.Token)-1] + "A"} {
		_, err := f.svc.Authenticate(f.ctx, bad)
		wantErr(t, err, auth.ErrInvalidSession)
	}
}

func TestSessionExpirySlides(t *testing.T) {
	f := newFixture(t)
	sess := f.signIn(t, personal)

	f.clock.Advance(time.Minute)
	s, err := f.svc.Authenticate(f.ctx, sess.Token)
	if err != nil || !s.ExpiresAt.IsZero() {
		t.Fatalf("recent use shouldn't refresh: %+v, %v", s, err)
	}

	f.clock.Advance(touchEvery)
	s, err = f.svc.Authenticate(f.ctx, sess.Token)
	if err != nil {
		t.Fatal(err)
	}
	if want := f.clock.Now().Add(sessionTTL); !s.ExpiresAt.Equal(want) {
		t.Fatalf("refreshed expiry = %v, want %v", s.ExpiresAt, want)
	}

	// Used regularly, it outlives the original 60 days...
	for range 3 {
		f.clock.Advance(sessionTTL - time.Hour)
		if _, err := f.svc.Authenticate(f.ctx, sess.Token); err != nil {
			t.Fatalf("active session expired: %v", err)
		}
	}
	// ...but left alone past its expiry, it's gone.
	f.clock.Advance(sessionTTL + time.Second)
	_, err = f.svc.Authenticate(f.ctx, sess.Token)
	wantErr(t, err, auth.ErrInvalidSession)
}

func TestLogout(t *testing.T) {
	f := newFixture(t)
	phone := f.signIn(t, personal)
	laptop := f.signIn(t, personal)

	p, _ := f.svc.Authenticate(f.ctx, phone.Token)
	if err := f.svc.Logout(f.ctx, p.Principal.SessionID); err != nil {
		t.Fatal(err)
	}
	_, err := f.svc.Authenticate(f.ctx, phone.Token)
	wantErr(t, err, auth.ErrInvalidSession)
	if _, err := f.svc.Authenticate(f.ctx, laptop.Token); err != nil {
		t.Fatal("logout must only end the one session")
	}

	if err := f.svc.LogoutAll(f.ctx, laptop.User.ID); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.Authenticate(f.ctx, laptop.Token)
	wantErr(t, err, auth.ErrInvalidSession)
}

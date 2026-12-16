package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

type fakeAuthenticator struct {
	sessions map[string]Session
	err      error
}

func (f fakeAuthenticator) Authenticate(_ context.Context, token string) (Session, error) {
	if f.err != nil {
		return Session{}, f.err
	}
	s, ok := f.sessions[token]
	if !ok {
		return Session{}, ErrInvalidSession
	}
	return s, nil
}

func TestMiddleware(t *testing.T) {
	now := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	cookie := Cookie{Now: func() time.Time { return now }}
	user := Principal{UserID: uuid.New(), SessionID: uuid.New(), Verified: true}

	a := fakeAuthenticator{sessions: map[string]Session{
		"good":    {Principal: user},
		"sliding": {Principal: user, ExpiresAt: now.Add(60 * 24 * time.Hour)},
	}}

	var seen *Principal
	h := Middleware(a, cookie)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = FromContext(r.Context())
	}))

	serve := func(token string) *httptest.ResponseRecorder {
		seen = nil
		r := httptest.NewRequest("GET", "/", nil)
		if token != "" {
			r.AddCookie(&http.Cookie{Name: CookieName, Value: token})
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}

	if rec := serve(""); seen != nil || rec.Header().Get("Set-Cookie") != "" {
		t.Fatal("no cookie: anonymous, no Set-Cookie")
	}

	if rec := serve("good"); seen == nil || *seen != user || rec.Header().Get("Set-Cookie") != "" {
		t.Fatalf("valid session: principal %+v, Set-Cookie %q", seen, rec.Header().Get("Set-Cookie"))
	}

	rec := serve("sliding")
	if sc := rec.Header().Get("Set-Cookie"); !strings.Contains(sc, "Max-Age=5184000") {
		t.Fatalf("refreshed session should re-send the cookie with the new lifetime, got %q", sc)
	}

	rec = serve("stale")
	if seen != nil {
		t.Fatal("invalid session must be anonymous")
	}
	if sc := rec.Header().Get("Set-Cookie"); !strings.Contains(sc, "Max-Age=0") {
		t.Fatalf("invalid session should clear the cookie, got %q", sc)
	}
}

func TestMiddlewareFailsClosedOnErrors(t *testing.T) {
	a := fakeAuthenticator{err: errors.New("database down")}
	called := false
	h := Middleware(a, Cookie{})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))

	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(&http.Cookie{Name: CookieName, Value: "x"})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)

	if called || rec.Code != 500 {
		t.Fatalf("an authenticator failure must not fall through as anonymous: code %d, called %v", rec.Code, called)
	}
}

func TestRequireChecks(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })

	run := func(h http.Handler, p *Principal) int {
		r := httptest.NewRequest("POST", "/", nil)
		r = r.WithContext(WithPrincipal(r.Context(), p))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec.Code
	}

	unverified := &Principal{UserID: uuid.New()}
	verified := &Principal{UserID: uuid.New(), Verified: true}

	cases := []struct {
		name string
		h    http.Handler
		p    *Principal
		want int
	}{
		{"auth: anonymous", RequireAuth(ok), nil, 401},
		{"auth: signed in", RequireAuth(ok), unverified, 204},
		{"verified: anonymous", RequireVerified(ok), nil, 401},
		{"verified: unverified", RequireVerified(ok), unverified, 403},
		{"verified: verified", RequireVerified(ok), verified, 204},
	}
	for _, tc := range cases {
		if got := run(tc.h, tc.p); got != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, got, tc.want)
		}
	}
}

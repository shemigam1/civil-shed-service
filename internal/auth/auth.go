// Package auth is what every module uses to know who is calling: the
// Principal in the request context, the middleware that puts it there from the
// session cookie, and the RequireAuth / RequireVerified checks.
//
// Modules import this package, never identity. Course roles (member, rep) are
// not here: services check them against enrolments.
package auth

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/shemigami/civil-shed-service/internal/httpx"
)

// Principal is the signed-in caller. A nil *Principal means anonymous.
type Principal struct {
	UserID    uuid.UUID
	SessionID uuid.UUID
	// Verified is true once the user has verified a student email. It gates
	// posting, status reports and voting.
	Verified bool
}

// Session is what an Authenticator returns for a valid token.
type Session struct {
	Principal Principal
	// ExpiresAt is set when the session's sliding expiry moved forward, so
	// the cookie must be sent again with the new lifetime. Zero otherwise.
	ExpiresAt time.Time
}

// ErrInvalidSession means the token is unknown, expired or revoked. The
// middleware clears the cookie and treats the request as anonymous.
var ErrInvalidSession = errors.New("auth: invalid session")

// Authenticator resolves a session token. identity.Service implements it.
type Authenticator interface {
	Authenticate(ctx context.Context, token string) (Session, error)
}

type ctxKey struct{}

// FromContext returns the caller, or nil when anonymous.
func FromContext(ctx context.Context) *Principal {
	p, _ := ctx.Value(ctxKey{}).(*Principal)
	return p
}

// WithPrincipal stores p in ctx. Used by the middleware and by tests.
func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, ctxKey{}, p)
}

// Middleware reads the session cookie and puts the Principal (or nothing) in
// the context. It never rejects a request: routes that need a signed-in or
// verified user wrap their handler in RequireAuth or RequireVerified.
func Middleware(a Authenticator, c Cookie) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, ok := c.read(r)
			if !ok {
				next.ServeHTTP(w, r)
				return
			}

			sess, err := a.Authenticate(r.Context(), token)
			switch {
			case errors.Is(err, ErrInvalidSession):
				c.Clear(w)
				next.ServeHTTP(w, r)
				return
			case err != nil:
				httpx.WriteError(w, r, err)
				return
			}

			if !sess.ExpiresAt.IsZero() {
				c.Set(w, token, sess.ExpiresAt)
			}

			p := sess.Principal
			next.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), &p)))
		})
	}
}

// Error codes for this package's checks.
const (
	CodeNotVerified = "not_verified"
)

// RequireAuth lets only signed-in callers through.
func RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if FromContext(r.Context()) == nil {
			httpx.WriteError(w, r, httpx.Unauthorized())
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireVerified lets only signed-in callers with a verified student email
// through: the gate for posting, status reports and voting.
func RequireVerified(next http.Handler) http.Handler {
	return RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !FromContext(r.Context()).Verified {
			httpx.WriteError(w, r, httpx.NewError(http.StatusForbidden, CodeNotVerified,
				"Verify your student email to do that."))
			return
		}
		next.ServeHTTP(w, r)
	}))
}

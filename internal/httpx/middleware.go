package httpx

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"time"

	"github.com/shemigami/civil-shed-service/internal/ids"
	"github.com/shemigami/civil-shed-service/internal/request"
)

// Middleware wraps a handler.
type Middleware func(http.Handler) http.Handler

// Chain applies middleware so the first one listed is the outermost:
// Chain(h, a, b) == a(b(h)).
func Chain(h http.Handler, mw ...Middleware) http.Handler {
	for i := len(mw) - 1; i >= 0; i-- {
		h = mw[i](h)
	}
	return h
}

// AssignRequestID gives every request a fresh ID, stores it in the context and
// returns it in the X-Request-ID response header, so a user's bug report can
// be matched to the log lines.
func AssignRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := ids.New().String()
		w.Header().Set("X-Request-ID", id)
		next.ServeHTTP(w, r.WithContext(withRequestID(r.Context(), id)))
	})
}

// LogRequests puts a request-scoped logger (tagged with the request ID) in
// the context and logs one line per completed request. Must run inside
// AssignRequestID.
func LogRequests(base *slog.Logger, trustedProxies []netip.Prefix) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			logger := base.With("request_id", RequestID(r.Context()))
			r = r.WithContext(WithLogger(r.Context(), logger))

			mw := NewMetricsResponseWriter(w)
			next.ServeHTTP(mw, r)

			logger.Info("request completed",
				slog.Group("user", "ip", request.ClientIP(r, trustedProxies)),
				slog.Group("request", "method", r.Method, "path", r.URL.Path, "proto", r.Proto),
				slog.Group("response", "status", mw.StatusCode, "size", mw.BytesCount),
				"duration", time.Since(start),
			)
		})
	}
}

// RecoverPanic turns a panic in a handler into a logged 500 and closes the
// connection, since its state can't be trusted after a panic. Must run inside
// LogRequests so the panic is logged with the request ID.
func RecoverPanic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			pv := recover()
			if pv == nil {
				return
			}
			if pv == http.ErrAbortHandler {
				// Deliberate abort: let net/http handle it as designed.
				panic(pv)
			}
			w.Header().Set("Connection", "close")
			WriteError(w, r, fmt.Errorf("panic: %v", pv))
		}()

		next.ServeHTTP(w, r)
	})
}

// CrossOrigin rejects state-changing requests (POST, PUT, PATCH, DELETE) that
// a browser marks as cross-origin, using Sec-Fetch-Site with an Origin/Host
// fallback. This is the CSRF protection for the session cookie. Non-browser
// clients (no such headers) pass through.
func CrossOrigin(trustedOrigins ...string) (Middleware, error) {
	cop := http.NewCrossOriginProtection()
	for _, origin := range trustedOrigins {
		if err := cop.AddTrustedOrigin(origin); err != nil {
			return nil, fmt.Errorf("trusted origin %q: %w", origin, err)
		}
	}
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, r, NewError(http.StatusForbidden, CodeCrossOrigin,
			"Cross-origin requests are not allowed."))
	}))
	return cop.Handler, nil
}

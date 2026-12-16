package auth

import (
	"net/http"
	"time"
)

// CookieName is the session cookie. The __Host- prefix makes browsers
// require Secure, Path=/ and no Domain, so the cookie is bound to exactly this
// origin and can't be set by a subdomain. It needs HTTPS, locally too (mkcert).
const CookieName = "__Host-cs_sess"

// Cookie writes and reads the session cookie.
type Cookie struct {
	// Now is the clock used for Max-Age; defaults to time.Now.
	Now func() time.Time
}

func (c Cookie) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Set sends the session cookie, valid until expiresAt.
func (c Cookie) Set(w http.ResponseWriter, token string, expiresAt time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(expiresAt.Sub(c.now()).Seconds()),
		HttpOnly: true, // page scripts can't read it, so XSS can't steal it
		Secure:   true,
		SameSite: http.SameSiteLaxMode, // with httpx.CrossOrigin, the CSRF defence
	})
}

// Clear deletes the session cookie.
func (c Cookie) Clear(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

func (c Cookie) read(r *http.Request) (string, bool) {
	ck, err := r.Cookie(CookieName)
	if err != nil || ck.Value == "" {
		return "", false
	}
	return ck.Value, true
}

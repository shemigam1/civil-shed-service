package identity

import (
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/shemigami/civil-shed-service/internal/auth"
	"github.com/shemigami/civil-shed-service/internal/httpx"
)

// client drives the real handler + middleware stack over TLS with a cookie
// jar, the way the PWA does (the session cookie is Secure, so TLS matters).
type client struct {
	t    *testing.T
	f    *fixture
	srv  *httptest.Server
	http *http.Client
}

func newClient(t *testing.T) *client {
	f := newFixture(t)
	cookie := auth.Cookie{Now: f.clock.Now}
	h := NewHandler(f.svc, cookie, nil)

	rt := httpx.NewRouter()
	h.Routes(rt)
	srv := httptest.NewTLSServer(httpx.Chain(rt, auth.Middleware(f.svc, cookie)))
	t.Cleanup(srv.Close)

	jar, _ := cookiejar.New(nil)
	hc := srv.Client()
	hc.Jar = jar
	return &client{t: t, f: f, srv: srv, http: hc}
}

func (c *client) do(method, path, body string) (*http.Response, map[string]any) {
	c.t.Helper()
	req, _ := http.NewRequest(method, c.srv.URL+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			c.t.Fatalf("%s %s: body %q: %v", method, path, raw, err)
		}
	}
	return resp, out
}

func (c *client) expect(method, path, body string, status int) map[string]any {
	c.t.Helper()
	resp, out := c.do(method, path, body)
	if resp.StatusCode != status {
		c.t.Fatalf("%s %s: status %d, want %d (body %v)", method, path, resp.StatusCode, status, out)
	}
	return out
}

func errCode(body map[string]any) string {
	e, _ := body["error"].(map[string]any)
	code, _ := e["code"].(string)
	return code
}

func TestHTTPSignInFlow(t *testing.T) {
	c := newClient(t)

	// Not signed in yet.
	if got := errCode(c.expect("GET", "/me", "", 401)); got != httpx.CodeUnauthorized {
		t.Fatalf("code = %q", got)
	}

	// Ask for a code.
	sent := c.expect("POST", "/auth/code", `{"email":"Ada@Example.com"}`, 202)
	if sent["expires_in_seconds"] != float64(600) {
		t.Fatalf("response = %v", sent)
	}

	// A wrong code is a 422 with a specific code.
	if got := errCode(c.expect("POST", "/auth/verify", `{"email":"ada@example.com","code":"999999x"}`, 422)); got != CodeCodeInvalid {
		t.Fatalf("code = %q", got)
	}

	// The right code signs in and sets the session cookie.
	code := c.f.lastCode(t, personal)
	resp, user := c.do("POST", "/auth/verify", `{"email":"ada@example.com","code":"`+code+`"}`)
	if resp.StatusCode != 200 {
		t.Fatalf("verify: %d %v", resp.StatusCode, user)
	}
	var sessCookie *http.Cookie
	for _, ck := range resp.Cookies() {
		if ck.Name == auth.CookieName {
			sessCookie = ck
		}
	}
	if sessCookie == nil || !sessCookie.HttpOnly || !sessCookie.Secure ||
		sessCookie.SameSite != http.SameSiteLaxMode || sessCookie.Path != "/" || sessCookie.MaxAge <= 0 {
		t.Fatalf("session cookie = %+v", sessCookie)
	}
	if user["verified"] != false {
		t.Fatalf("user = %v", user)
	}

	// The cookie now identifies us.
	me := c.expect("GET", "/me", "", 200)
	if me["id"] != user["id"] {
		t.Fatalf("me = %v, want id %v", me, user["id"])
	}

	// Student email: wrong domain, then the real flow.
	if got := errCode(c.expect("POST", "/me/student-email", `{"email":"ada@gmail.com"}`, 422)); got != CodeNotStudentEmail {
		t.Fatalf("code = %q", got)
	}
	c.expect("POST", "/me/student-email", `{"email":"`+student+`"}`, 202)
	verified := c.expect("POST", "/me/student-email/verify",
		`{"email":"`+student+`","code":"`+c.f.lastCode(t, student)+`"}`, 200)
	if verified["verified"] != true {
		t.Fatalf("user = %v", verified)
	}

	// Logging out ends the session and clears the cookie.
	c.expect("POST", "/auth/logout", "", 204)
	c.expect("GET", "/me", "", 401)
}

func TestHTTPValidationAndDecoding(t *testing.T) {
	c := newClient(t)

	body := c.expect("POST", "/auth/code", `{"email":"nope"}`, 422)
	fields, _ := body["error"].(map[string]any)["fields"].(map[string]any)
	if errCode(body) != httpx.CodeValidationFailed || fields["email"] == nil {
		t.Fatalf("body = %v", body)
	}

	if got := errCode(c.expect("POST", "/auth/code", `{"email":"a@b.com","extra":1}`, 400)); got != httpx.CodeBadRequest {
		t.Fatalf("unknown field: code = %q", got)
	}
	if got := errCode(c.expect("POST", "/auth/code", ``, 400)); got != httpx.CodeBadRequest {
		t.Fatalf("empty body: code = %q", got)
	}
}

func TestHTTPCodeRequestsAreRateLimited(t *testing.T) {
	c := newClient(t)

	for range 3 {
		c.expect("POST", "/auth/code", `{"email":"ada@example.com"}`, 202)
	}
	resp, body := c.do("POST", "/auth/code", `{"email":"ada@example.com"}`)
	if resp.StatusCode != 429 || errCode(body) != httpx.CodeRateLimited {
		t.Fatalf("4th request: %d %v", resp.StatusCode, body)
	}
	if resp.Header.Get("Retry-After") == "" {
		t.Fatal("429 should say when to retry")
	}

	// Another address isn't affected.
	c.expect("POST", "/auth/code", `{"email":"bob@example.com"}`, 202)
}

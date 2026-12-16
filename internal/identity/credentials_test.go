package identity

import (
	"bytes"
	"testing"
)

func TestSessionToken(t *testing.T) {
	a, aHash := newSessionToken()
	b, _ := newSessionToken()

	if a == b {
		t.Fatal("tokens must be unique")
	}
	if !looksLikeSessionToken(a) {
		t.Fatalf("token %q should pass the shape check", a)
	}
	if !bytes.Equal(aHash, hashSessionToken(a)) {
		t.Fatal("returned hash must match hashSessionToken")
	}
	for _, junk := range []string{"", "cs_sess_", "cs_sess_short", "other_" + a[8:], a + "x"} {
		if looksLikeSessionToken(junk) {
			t.Errorf("%q should fail the shape check", junk)
		}
	}
}

func TestNewCode(t *testing.T) {
	seen := map[string]bool{}
	for range 200 {
		c := newCode()
		if _, ok := normaliseCode(c); !ok {
			t.Fatalf("code %q is not 6 digits", c)
		}
		seen[c] = true
	}
	if len(seen) < 190 {
		t.Fatalf("codes look non-random: only %d unique of 200", len(seen))
	}
}

func TestCodeHasher(t *testing.T) {
	h := codeHasher{secret: []byte("test-secret-test-secret-test-sec")}
	stored := h.hash("ada@example.com", purposeLogin, "123456")

	if !h.matches(stored, "ada@example.com", purposeLogin, "123456") {
		t.Fatal("same inputs must match")
	}
	cases := map[string]bool{
		"wrong code":    h.matches(stored, "ada@example.com", purposeLogin, "123457"),
		"other email":   h.matches(stored, "bob@example.com", purposeLogin, "123456"),
		"other purpose": h.matches(stored, "ada@example.com", purposeVerifyStudent, "123456"),
		"other secret": codeHasher{secret: []byte("another-secret-another-secret-12")}.
			matches(stored, "ada@example.com", purposeLogin, "123456"),
	}
	for name, matched := range cases {
		if matched {
			t.Errorf("%s must not match", name)
		}
	}
}

func TestNormaliseCode(t *testing.T) {
	ok := map[string]string{"123456": "123456", " 123 456 ": "123456", "123-456": "123456", "000001": "000001"}
	for in, want := range ok {
		if got, valid := normaliseCode(in); !valid || got != want {
			t.Errorf("normaliseCode(%q) = %q, %v; want %q", in, got, valid, want)
		}
	}
	for _, in := range []string{"", "12345", "1234567", "12a456", "١٢٣٤٥٦"} {
		if _, valid := normaliseCode(in); valid {
			t.Errorf("normaliseCode(%q) should be invalid", in)
		}
	}
}

func TestNormaliseEmail(t *testing.T) {
	if got, ok := normaliseEmail("  Ada.Obi@Live.UNILAG.edu.ng "); !ok || got != "ada.obi@live.unilag.edu.ng" {
		t.Fatalf("got %q, %v", got, ok)
	}
	for _, in := range []string{"", "not-an-email", "a@", "@b.com"} {
		if _, ok := normaliseEmail(in); ok {
			t.Errorf("%q should be invalid", in)
		}
	}
	if d := emailDomain("ada@live.unilag.edu.ng"); d != "live.unilag.edu.ng" {
		t.Fatalf("domain = %q", d)
	}
}

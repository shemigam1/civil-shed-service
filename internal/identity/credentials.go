package identity

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"math/big"
	"strings"
)

// Session tokens

// sessionTokenPrefix marks our tokens so they're recognisable in logs, bug
// reports and secret scanners.
const sessionTokenPrefix = "cs_sess_"

// newSessionToken returns a new opaque session token and the hash to store.
// Only the hash is ever stored, so a database leak can't be replayed as
// sessions.
func newSessionToken() (token string, hash []byte) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err)) // unrecoverable
	}
	token = sessionTokenPrefix + base64.RawURLEncoding.EncodeToString(b)
	return token, hashSessionToken(token)
}

// hashSessionToken is plain SHA-256: the token has 256 bits of entropy, so a
// slow or keyed hash would add nothing.
func hashSessionToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// looksLikeSessionToken rejects obvious junk before touching the database.
func looksLikeSessionToken(token string) bool {
	return strings.HasPrefix(token, sessionTokenPrefix) && len(token) == len(sessionTokenPrefix)+43
}

// One-time codes

const codeDigits = 6

// newCode returns a uniformly random 6-digit code, zero-padded.
func newCode() string {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return fmt.Sprintf("%0*d", codeDigits, n.Int64())
}

// codeHasher hashes one-time codes with HMAC-SHA256 under a server secret.
// A 6-digit code has only a million values, so a plain hash could be reversed
// instantly from a leaked database; with HMAC that needs the secret too.
// The email and purpose are bound into the hash so a code can't be replayed
// for another address or flow.
type codeHasher struct {
	secret []byte
}

func (h codeHasher) hash(email string, purpose codePurpose, code string) []byte {
	mac := hmac.New(sha256.New, h.secret)
	// NUL separators: none of the parts can contain one, so different
	// (email, purpose, code) triples can't produce the same input.
	mac.Write([]byte(email))
	mac.Write([]byte{0})
	mac.Write([]byte(purpose))
	mac.Write([]byte{0})
	mac.Write([]byte(code))
	return mac.Sum(nil)
}

// matches compares in constant time.
func (h codeHasher) matches(stored []byte, email string, purpose codePurpose, code string) bool {
	return hmac.Equal(stored, h.hash(email, purpose, code))
}

// normaliseCode accepts what people actually type: spaces or a dash in the
// middle ("123 456", "123-456").
func normaliseCode(s string) (string, bool) {
	s = strings.NewReplacer(" ", "", "-", "").Replace(strings.TrimSpace(s))
	if len(s) != codeDigits {
		return "", false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	return s, true
}

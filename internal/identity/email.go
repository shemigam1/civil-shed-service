package identity

import (
	"strings"

	"github.com/shemigami/civil-shed-service/internal/validator"
)

// normaliseEmail trims and lower-cases an address and checks its shape.
// Every lookup and insert goes through this, so "Ada@Live.Unilag.edu.ng " and
// "ada@live.unilag.edu.ng" are the same account. The database also enforces
// lower case with a CHECK constraint.
func normaliseEmail(s string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if !validator.IsEmail(s) {
		return "", false
	}
	return s, true
}

// emailDomain returns the part after the last @.
func emailDomain(email string) string {
	return email[strings.LastIndexByte(email, '@')+1:]
}

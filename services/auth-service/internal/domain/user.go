// Package domain holds the entities and rules of auth-service.
package domain

import (
	_ "embed"
	"errors"
	"net/mail"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Errors returned by repositories.
var (
	ErrNotFound   = errors.New("not found")
	ErrEmailTaken = errors.New("email is already registered")
)

// Role decides what a user may do.
type Role string

// Known roles.
const (
	RoleUser      Role = "user"
	RoleOrganizer Role = "organizer"
	RoleAdmin     Role = "admin"
)

// User is an account.
type User struct {
	ID           string
	Email        string
	PasswordHash string
	FullName     string
	Role         Role
	Active       bool
	CreatedAt    time.Time
}

const (
	maxEmailBytes = 254
	maxNameChars  = 100
	minPassword   = 12
	maxPassword   = 128
)

// Problem names an invalid field and the rule it breaks.
type Problem struct{ Field, Rule string }

// NormalizeEmail returns the form in which emails are stored and compared.
func NormalizeEmail(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

// newEmail leaves out characters that are legal but have a meaning in a shell,
// such as a backtick, because operators paste emails into commands.
var newEmail = regexp.MustCompile(`^[a-z0-9._%+'-]+@[a-z0-9.-]+$`)

// CheckNewEmail applies the rules for registering a normalized email.
func CheckNewEmail(email string) []Problem {
	if !newEmail.MatchString(email) {
		return []Problem{{"email", "email"}}
	}
	return CheckEmail(email)
}

// CheckEmail expects a normalized email. Only ASCII is accepted, because
// look-alike characters would allow confusing addresses.
func CheckEmail(email string) []Problem {
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || len(email) > maxEmailBytes ||
		strings.ContainsFunc(email, func(r rune) bool { return r > unicode.MaxASCII || r <= ' ' || r == '"' }) {
		return []Problem{{"email", "email"}}
	}
	return nil
}

// CheckFullName expects a trimmed name.
func CheckFullName(name string) []Problem {
	switch n := utf8.RuneCountInString(name); {
	case n == 0:
		return []Problem{{"full_name", "required"}}
	case n > maxNameChars:
		return []Problem{{"full_name", "max"}}
	case strings.ContainsFunc(name, unicode.IsControl):
		return []Problem{{"full_name", "control_characters"}}
	}
	return nil
}

// The passwords of at least 12 characters from two lists of leaked passwords, in
// lower case: the 100,000 of the NCSC, and the 10,000 most used in "10 million
// passwords" by Mark Burnett. Both come from github.com/danielmiessler/SecLists
// (MIT license).
//
//go:embed common_passwords.txt
var commonPasswordList string

var commonPasswords = sync.OnceValue(func() map[string]struct{} {
	set := make(map[string]struct{})
	for password := range strings.FieldsSeq(commonPasswordList) {
		set[password] = struct{}{}
	}
	return set
})

// CheckNewPassword applies the rules for choosing a password.
func CheckNewPassword(password string) []Problem {
	if utf8.RuneCountInString(password) < minPassword {
		return []Problem{{"password", "min"}}
	}
	if _, common := commonPasswords()[strings.ToLower(password)]; common {
		return []Problem{{"password", "common"}}
	}
	return CheckPassword(password)
}

// CheckPassword only rejects input that can never be right, so that a later
// change of the rules does not lock out existing users.
func CheckPassword(password string) []Problem {
	switch n := utf8.RuneCountInString(password); {
	case n == 0:
		return []Problem{{"password", "required"}}
	case n > maxPassword:
		return []Problem{{"password", "max"}}
	}
	return nil
}

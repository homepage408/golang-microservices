package domain

import (
	"strings"
	"testing"
)

func TestChecks(t *testing.T) {
	t.Parallel()
	long := func(n int) string { return strings.Repeat("é", n) }
	for _, tt := range []struct {
		name  string
		check func(string) []Problem
		input string
		rule  string
	}{
		{"email", CheckEmail, "budi@example.com", ""},
		{"email with tag", CheckEmail, "budi+tiket@example.co.id", ""},
		{"longest email", CheckEmail, "a@" + strings.Repeat("b", 248) + ".com", ""},
		{"too long email", CheckEmail, "a@" + strings.Repeat("b", 249) + ".com", "email"},
		{"empty email", CheckEmail, "", "email"},
		{"no domain", CheckEmail, "budi", "email"},
		{"display name", CheckEmail, "Budi <budi@example.com>", "email"},
		{"two emails", CheckEmail, "a@example.com, b@example.com", "email"},
		{"line break", CheckEmail, "a@example.com\r\nBcc: b@example.com", "email"},
		{"cyrillic a", CheckEmail, "а@example.com", "email"},

		{"name", CheckFullName, "Siti Nurhaliza-O'Neil 王", ""},
		{"longest name", CheckFullName, long(100), ""},
		{"too long name", CheckFullName, long(101), "max"},
		{"empty name", CheckFullName, "", "required"},
		{"NUL in name", CheckFullName, "a\x00b", "control_characters"},
		{"line break in name", CheckFullName, "a\nb", "control_characters"},

		{"shortest password", CheckNewPassword, long(12), ""},
		{"longest password", CheckNewPassword, long(128), ""},
		{"too short password", CheckNewPassword, long(11), "min"},
		{"too long password", CheckNewPassword, long(129), "max"},
		{"short password at login", CheckPassword, "a", ""},
		{"empty password at login", CheckPassword, "", "required"},
		{"too long password at login", CheckPassword, long(129), "max"},
	} {
		got := tt.check(tt.input)
		if tt.rule == "" && len(got) > 0 || tt.rule != "" && (len(got) != 1 || got[0].Rule != tt.rule) {
			t.Errorf("%s: problems = %v, want %q", tt.name, got, tt.rule)
		}
	}
	if got := NormalizeEmail("  Budi@Example.COM "); got != "budi@example.com" {
		t.Errorf("NormalizeEmail() = %q", got)
	}
}

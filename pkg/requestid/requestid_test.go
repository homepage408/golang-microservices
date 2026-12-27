package requestid

import (
	"strings"
	"testing"
)

func TestEnsure(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"a", "0193-abc_DEF", strings.Repeat("a", 64)} {
		if got := Ensure(id); got != id {
			t.Errorf("Ensure(%q) replaced a valid ID with %q", id, got)
		}
	}
	seen := map[string]bool{}
	for _, id := range []string{"", strings.Repeat("a", 65), "a b", "a\nlevel=ERROR", `a"`, "é"} {
		got := Ensure(id)
		if got == id || !valid(got) || seen[got] {
			t.Errorf("Ensure(%q) = %q, want a new valid ID", id, got)
		}
		seen[got] = true
	}
}

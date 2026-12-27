package buildinfo

import (
	"runtime/debug"
	"testing"
)

func TestResolve(t *testing.T) {
	t.Parallel()

	withRevision := func(rev string) func() (*debug.BuildInfo, bool) {
		return func() (*debug.BuildInfo, bool) {
			return &debug.BuildInfo{Settings: []debug.BuildSetting{
				{Key: "vcs", Value: "git"},
				{Key: "vcs.revision", Value: rev},
			}}, true
		}
	}
	unavailable := func() (*debug.BuildInfo, bool) { return nil, false }

	tests := []struct {
		name   string
		commit string
		read   func() (*debug.BuildInfo, bool)
		want   string
	}{
		{"commit set at build time wins", "abc123", withRevision("def456"), "abc123"},
		{"falls back to embedded revision", "", withRevision("def456"), "def456"},
		{"empty embedded revision", "", withRevision(""), unknown},
		{"no build info", "", unavailable, unknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := resolve("v1.2.3", tt.commit, tt.read)
			want := Info{Version: "v1.2.3", Commit: tt.want}
			if got != want {
				t.Errorf("resolve() = %+v, want %+v", got, want)
			}
		})
	}
}

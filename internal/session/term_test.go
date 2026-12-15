package session

import "testing"

func TestRemoteTerm(t *testing.T) {
	for _, c := range []struct {
		local      string
		configured bool
		want       string
	}{
		{"xterm-ghostty", false, FallbackTerm},
		{"xterm-kitty", false, FallbackTerm},
		{"alacritty", false, FallbackTerm},
		{"xterm-ghostty", true, ""}, // the stanza's SetEnv decides
		{"xterm-256color", false, ""},
		{"tmux-256color", false, ""},
		{"screen.xterm-256color", false, ""},
		{"", false, ""},
	} {
		if got := remoteTerm(c.local, c.configured); got != c.want {
			t.Errorf("remoteTerm(%q, %v) = %q, want %q", c.local, c.configured, got, c.want)
		}
	}
}

func TestSetsTerm(t *testing.T) {
	if !setsTerm("user root\nsetenv LANG=C TERM=xterm-ghostty\n") {
		t.Error("a SetEnv TERM= in ssh -G output should count")
	}
	if setsTerm("user root\nsetenv LANG=C\nsendenv TERM\n") {
		t.Error("no SetEnv TERM= here")
	}
}

func TestWithTerm(t *testing.T) {
	got := withTerm([]string{"A=1", "TERM=xterm-ghostty"}, FallbackTerm)
	if len(got) != 2 || got[1] != "TERM="+FallbackTerm {
		t.Errorf("got %v", got)
	}
}

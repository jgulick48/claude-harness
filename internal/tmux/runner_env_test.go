package tmux

import (
	"slices"
	"strings"
	"testing"
)

// A tmux command run with an inherited TMUX (core or tests started inside a
// tmux session) and no -L/-S would target the user's own server.
func TestTmuxEnvDropsTmuxVars(t *testing.T) {
	in := []string{"HOME=/h", "TMUX=/tmp/tmux-1000/default,123,0", "TMUX_PANE=%1", "TMUX_TMPDIR=/x", "PATH=/bin"}
	got := TmuxEnv(in)
	want := []string{"HOME=/h", "TMUX_TMPDIR=/x", "PATH=/bin"}
	if !slices.Equal(got, want) {
		t.Fatalf("TmuxEnv = %v, want %v", got, want)
	}
}

func TestRunnersPassUTF8Flag(t *testing.T) {
	bin, args := (&LocalRunner{Socket: "s", Config: "/dev/null"}).command([]string{"list-sessions"})
	if bin != "tmux" || strings.Join(args, " ") != "-u -L s -f /dev/null list-sessions" {
		t.Errorf("local: %s %v", bin, args)
	}
	if got := (&SSHRunner{Socket: "s"}).cmdline([]string{"list-sessions"}); got != "'tmux' -u -L 's' 'list-sessions'" {
		t.Errorf("ssh: %s", got)
	}
}

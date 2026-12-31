package tmuxbackend

import (
	"context"
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jgulick48/claude-harness/internal/session"
	"github.com/jgulick48/claude-harness/internal/tmux"
)

func TestSanitizeName(t *testing.T) {
	cases := map[string]string{
		"My Project":                   "My-Project",
		"  a  b  ":                     "a-b",
		"a/b.c:d":                      "a-b-c-d",
		"--x--":                        "x",
		"ok_name-1":                    "ok_name-1",
		"日本語":                          "",
		"é-x":                          "x",
		"a   ---   b":                  "a-b",
		strings.Repeat("a", 60):        strings.Repeat("a", 40),
		strings.Repeat("a", 39) + " b": strings.Repeat("a", 39),
	}
	for in, want := range cases {
		if got := sanitizeName(in); got != want {
			t.Errorf("sanitizeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDefaultName(t *testing.T) {
	cases := map[string]string{
		"/home/u/my proj": "h-my-proj",
		"/":               "h-home",
		"/tmp/日本":         "h-home",
		"/a/b/":           "h-b",
	}
	for in, want := range cases {
		if got := defaultName(in); got != want {
			t.Errorf("defaultName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestUniqueName(t *testing.T) {
	taken := map[string]bool{"a": true, "a-2": true, "a-3": true}
	if got := uniqueName("a", taken); got != "a-4" {
		t.Errorf("got %q", got)
	}
	if got := uniqueName("b", taken); got != "b" {
		t.Errorf("got %q", got)
	}
	long := strings.Repeat("x", 40)
	got := uniqueName(long, map[string]bool{long: true})
	if got != strings.Repeat("x", 38)+"-2" || len(got) != 40 {
		t.Errorf("long: %q", got)
	}
}

func TestSendKeysCommands(t *testing.T) {
	if got := sendKeysCommands("%3", nil); len(got) != 0 {
		t.Errorf("empty input: %v", got)
	}
	got := sendKeysCommands("%3", []byte("echo\r"))
	if !reflect.DeepEqual(got, []string{"send-keys -t '%3' -H 65 63 68 6f 0d"}) {
		t.Errorf("got %v", got)
	}
	data := make([]byte, 600)
	for i := range data {
		data[i] = byte(i)
	}
	got = sendKeysCommands("%0", data)
	if len(got) != 3 {
		t.Fatalf("chunks = %d", len(got))
	}
	var n int
	for i, c := range got {
		k := len(strings.Fields(c)) - 4 // send-keys -t %0 -H
		if k > 256 {
			t.Errorf("chunk %d has %d bytes", i, k)
		}
		n += k
	}
	if n != 600 || !strings.HasSuffix(got[2], " 57") {
		t.Errorf("total %d, last chunk %q", n, got[2])
	}
}

func TestBuildSeed(t *testing.T) {
	got := string(buildSeed([]string{"hist", "a", "b"}, false, "", 3, 1, 2))
	want := "hist\x1b[0m\r\na\x1b[0m\r\nb\x1b[0m\x1b[2;4H"
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
	// Padded up to rows; alternate screen prefix.
	got = string(buildSeed([]string{"x"}, true, "", 0, 0, 3))
	want = "\x1b[?1049hx\x1b[0m\r\n\x1b[0m\r\n\x1b[0m\x1b[1;1H"
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
	// Cursor row clamped to the screen.
	if got := string(buildSeed([]string{"x", "y"}, false, "", 0, 9, 2)); !strings.HasSuffix(got, "\x1b[2;1H") {
		t.Errorf("clamp: %q", got)
	}
}

func TestModeSeq(t *testing.T) {
	// Claude Code full-screen: any-event mouse with SGR encoding, cursor visible.
	got := modeSeq("00110001")
	want := "\x1b[?1000l\x1b[?1002l\x1b[?1003h\x1b[?1006h\x1b[?1005l\x1b[?1l\x1b>\x1b[?25h"
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
	if got := modeSeq("00000110"); !strings.Contains(got, "\x1b[?1h") || !strings.Contains(got, "\x1b=") || !strings.HasSuffix(got, "\x1b[?25l") {
		t.Errorf("keypad/cursor: %q", got)
	}
	for _, bad := range []string{"", "0011", "001100011", "0011000x"} {
		if got := modeSeq(bad); got != "" {
			t.Errorf("modeSeq(%q) = %q, want empty", bad, got)
		}
	}
	// The modes follow the cursor move at the end of the seed.
	if got := string(buildSeed([]string{"x"}, true, "\x1b[?1003h", 0, 0, 1)); !strings.HasSuffix(got, "\x1b[1;1H\x1b[?1003h") {
		t.Errorf("seed: %q", got)
	}
}

type fakeRunner struct {
	out string
	err error
}

func (f fakeRunner) Output(context.Context, ...string) ([]byte, error) { return []byte(f.out), f.err }
func (f fakeRunner) Start(context.Context, ...string) (tmux.Proc, error) {
	return nil, errors.New("unsupported")
}

func TestHostVersions(t *testing.T) {
	cases := []struct {
		out, state, errMsg, ver string
	}{
		{"tmux 3.2a\n", session.HostConnected, "", "3.2a"},
		{"tmux 3.4\n", session.HostConnected, "", "3.4"},
		{"tmux 3.10\n", session.HostConnected, "", "3.10"},
		{"tmux 4.0\n", session.HostConnected, "", "4.0"},
		{"tmux next-3.5\n", session.HostConnected, "", "next-3.5"},
		{"tmux master\n", session.HostConnected, "", "master"},
		{"tmux 3.1c\n", session.HostUnavailable, "tmux 3.2 or newer required (found 3.1c)", "3.1c"},
		{"tmux 2.9\n", session.HostUnavailable, "tmux 3.2 or newer required (found 2.9)", "2.9"},
	}
	for _, c := range cases {
		b := newBackend("local", "This computer", fakeRunner{out: c.out}, Options{Home: "/h"})
		h := b.Host(context.Background())
		if h.State != c.state || h.Error != c.errMsg || h.TmuxVersion != c.ver || h.Home != "/h" || h.ID != "local" {
			t.Errorf("%q: %+v", c.out, h)
		}
	}
}

func TestHostMissingBinaryAndCache(t *testing.T) {
	b := newBackend("local", "x", fakeRunner{err: &tmux.Error{Err: fs.ErrNotExist}}, Options{})
	h := b.Host(context.Background())
	if h.State != session.HostUnavailable || h.Error != "tmux not found" {
		t.Errorf("%+v", h)
	}

	r := &countingRunner{out: "tmux 3.3\n"}
	b = newBackend("local", "x", r, Options{})
	b.Host(context.Background())
	b.Host(context.Background())
	if r.n != 1 {
		t.Errorf("probe ran %d times, want 1 (cached)", r.n)
	}
	b.hostAt = time.Now().Add(-time.Minute)
	b.Host(context.Background())
	if r.n != 2 {
		t.Errorf("cache did not expire")
	}
}

type countingRunner struct {
	fakeRunner
	out string
	n   int
}

func (c *countingRunner) Output(context.Context, ...string) ([]byte, error) {
	c.n++
	return []byte(c.out), nil
}

func TestExpandDirAndBadCommand(t *testing.T) {
	b := newBackend("local", "x", fakeRunner{}, Options{Home: "/home/u"})
	for in, want := range map[string]string{"": "/home/u", "~": "/home/u", "~/a/b": "/home/u/a/b", "/etc": "/etc"} {
		if got := b.expandDir(in); got != want {
			t.Errorf("expandDir(%q) = %q, want %q", in, got, want)
		}
	}
	_, err := b.Create(context.Background(), session.CreateOptions{Dir: "/", Command: "rm"})
	if !errors.Is(err, session.ErrBadRequest) {
		t.Errorf("err = %v", err)
	}
}

func TestRunAsCommand(t *testing.T) {
	tests := []struct{ user, dir, cmd, want string }{
		{"bob", "", "shell", `sudo -iu 'bob' -- sh -c 'exec "$SHELL" -l'`},
		{"bob", "~", "claude", `sudo -iu 'bob' -- sh -c 'claude; exec "$SHELL" -l'`},
		{"bob", "~/src/app", "claude", `sudo -iu 'bob' -- sh -c 'cd "$HOME"/'\''src/app'\'' || echo '\''harness: directory not found: ~/src/app'\'' >&2; claude; exec "$SHELL" -l'`},
		{"bob", "~/sub dir", "shell", `sudo -iu 'bob' -- sh -c 'cd "$HOME"/'\''sub dir'\'' || echo '\''harness: directory not found: ~/sub dir'\'' >&2; exec "$SHELL" -l'`},
		{"bob", "/o'x", "shell", `sudo -iu 'bob' -- sh -c 'cd '\''/o'\''\'\'''\''x'\'' || echo '\''harness: directory not found: /o'\''\'\'''\''x'\'' >&2; exec "$SHELL" -l'`},
	}
	for _, tc := range tests {
		if got := runAsCommand("", tc.user, tc.dir, tc.cmd, "", false, "", ""); got != tc.want {
			t.Errorf("runAsCommand(%q,%q,%q)\n got  %s\n want %s", tc.user, tc.dir, tc.cmd, got, tc.want)
		}
	}
	if got, want := runAsCommand("/opt/my sudo", "bob", "", "shell", "", false, "", ""), `'/opt/my sudo' -iu 'bob' -- sh -c 'exec "$SHELL" -l'`; got != want {
		t.Errorf("custom sudo:\n got  %s\n want %s", got, want)
	}
}

func TestRunAsCommandStatus(t *testing.T) {
	file := "/tmp/claude-harness-status-1000/0123456789abcdef0123456789abcdef"
	settings := "/tmp/claude-harness-status-1000/settings-v3.json"
	tests := []struct{ sudo, dir, cmd, want string }{
		{"", "~/src/app", "claude", `sudo -iu 'bob' -- env HARNESS_STATUS_FILE='` + file + `' sh -c 'cd "$HOME"/'\''src/app'\'' || echo '\''harness: directory not found: ~/src/app'\'' >&2; claude --settings '\''` + settings + `'\''; exec "$SHELL" -l'`},
		{"", "", "shell", `sudo -iu 'bob' -- env HARNESS_STATUS_FILE='` + file + `' sh -c 'exec "$SHELL" -l'`},
		{"/opt/my sudo", "", "claude", `'/opt/my sudo' -iu 'bob' -- env HARNESS_STATUS_FILE='` + file + `' sh -c 'claude --settings '\''` + settings + `'\''; exec "$SHELL" -l'`},
	}
	for _, tc := range tests {
		if got := runAsCommand(tc.sudo, "bob", tc.dir, tc.cmd, "", false, file, settings); got != tc.want {
			t.Errorf("runAsCommand(%q,%q)\n got  %s\n want %s", tc.dir, tc.cmd, got, tc.want)
		}
	}
}

func TestStatusFileHelpers(t *testing.T) {
	d := "/tmp/claude-harness-status-1000"
	tok := "0123456789abcdef0123456789abcdef"
	for p, want := range map[string]bool{
		d + "/" + tok:                  true,
		d + "/" + tok + "0":            false,
		d + "/" + tok[:31]:             false,
		d + "/../" + tok:               false,
		d + "/x/" + tok:                false,
		"/etc/" + tok:                  false,
		d + "/" + strings.ToUpper(tok): false,
		d + "/hook-v3.sh":              false,
		"":                             false,
	} {
		if got := validStatusFile(d, p); got != want {
			t.Errorf("validStatusFile(%q) = %v", p, got)
		}
	}
	if validStatusFile("", "/"+tok) {
		t.Error("empty dir accepted")
	}
	for in, want := range map[string]struct {
		state string
		at    int64
		sid   string
		ok    bool
	}{
		"working 1794420400":   {"working", 1794420400, "", true},
		" idle 5 \n":           {"idle", 5, "", true},
		"idle 5 abc-DEF_123\n": {"idle", 5, "abc-DEF_123", true},
		"idle 5 a;b":           {"idle", 5, "", true},
		"":                     {},
		"working":              {},
		"working x":            {},
		"working 0":            {},
		"working 1 a b":        {},
	} {
		st, at, sid, ok := parseStatusFile(in)
		if st != want.state || at != want.at || ok != want.ok || sid != want.sid {
			t.Errorf("parseStatusFile(%q) = %q %d %q %v", in, st, at, sid, ok)
		}
	}
	if len(newStatusToken()) != 32 || !statusFileNameRe.MatchString(newStatusToken()) {
		t.Error("bad token")
	}
}

func TestUserNameValidation(t *testing.T) {
	for _, ok := range []string{"bob", "svc_app", "a.b-c", "_x", strings.Repeat("a", 32)} {
		if !userNameRe.MatchString(ok) {
			t.Errorf("%q should be valid", ok)
		}
	}
	for _, bad := range []string{"", "-rf", "bob;rm", "a b", "$(x)", strings.Repeat("a", 33), "1bob"} {
		if userNameRe.MatchString(bad) {
			t.Errorf("%q should be invalid", bad)
		}
	}
}

func TestClaudeCommand(t *testing.T) {
	for _, tc := range []struct {
		resume   string
		cont     bool
		settings string
		want     string
	}{
		{"", false, "", "claude"},
		{"", true, "", "claude --continue"},
		{"abc-123", false, "", "claude --resume 'abc-123'"},
		{"abc-123", true, "", "claude --resume 'abc-123'"},
		{"", false, "/s/x.json", "claude --settings '/s/x.json'"},
		{"abc", false, "/s/x.json", "claude --resume 'abc' --settings '/s/x.json'"},
	} {
		if got := claudeCommand(tc.resume, tc.cont, tc.settings); got != tc.want {
			t.Errorf("claudeCommand(%q,%v,%q) = %q, want %q", tc.resume, tc.cont, tc.settings, got, tc.want)
		}
	}
}

func TestRunAsCommandResume(t *testing.T) {
	file := "/tmp/s/0123456789abcdef0123456789abcdef"
	got := runAsCommand("", "bob", "", "claude", "abc-1", false, file, "/tmp/s/settings-v3.json")
	want := `sudo -iu 'bob' -- env HARNESS_STATUS_FILE='` + file + `' sh -c 'claude --resume '\''abc-1'\'' --settings '\''/tmp/s/settings-v3.json'\''; exec "$SHELL" -l'`
	if got != want {
		t.Errorf("resume:\n got  %s\n want %s", got, want)
	}
	got = runAsCommand("", "bob", "", "claude", "", true, "", "")
	want = `sudo -iu 'bob' -- sh -c 'claude --continue; exec "$SHELL" -l'`
	if got != want {
		t.Errorf("continue:\n got  %s\n want %s", got, want)
	}
	// Resume and continue are ignored for shells.
	got = runAsCommand("", "bob", "", "shell", "abc", true, "", "")
	want = `sudo -iu 'bob' -- sh -c 'exec "$SHELL" -l'`
	if got != want {
		t.Errorf("shell:\n got  %s\n want %s", got, want)
	}
}

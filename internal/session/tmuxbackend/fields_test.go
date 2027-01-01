package tmuxbackend

import (
	"bytes"
	"context"
	"log/slog"
	"reflect"
	"strings"
	"testing"
)

// The exact line from issue #55 (tmux 3.4/3.5 octal-escape the separator).
const escapedListLine = `$0\037h-root\037\0371\037/root\0371\0370\0371798660217\037\037\037bash\037\037\037\037\037`

func TestSplitFields(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"a\x1fb\x1f", []string{"a", "b", ""}},
		{`a\037b\037`, []string{"a", "b", ""}},
		// A raw separator wins: a literal `\037` is then field text.
		{"a\\037b\x1fc", []string{`a\037b`, "c"}},
		{"plain", []string{"plain"}},
		{"", []string{""}},
	}
	for _, c := range cases {
		if got := splitFields(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("splitFields(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestListOctalEscapedSeparator(t *testing.T) {
	raw := strings.ReplaceAll(escapedListLine, `\037`, fieldSep)
	raw = strings.Replace(raw, "$0", "$1", 1)
	raw = strings.Replace(raw, "h-root", "h-raw", 1)
	b := newBackend("h", "h", fakeRunner{out: escapedListLine + "\n" + raw + "\n"}, Options{Home: "/root"})
	got, err := b.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d sessions, want 2: %+v", len(got), got)
	}
	s := got[0]
	if s.ID != "$0" || s.Name != "h-root" || !s.Managed || s.Cwd != "/root" || s.Windows != 1 || s.Created != 1798660217 {
		t.Errorf("escaped line parsed as %+v", s)
	}
	if got[1].ID != "$1" || got[1].Name != "h-raw" {
		t.Errorf("raw line parsed as %+v", got[1])
	}
}

func TestListWarnsOncePerBadLine(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	b := newBackend("h", "h", fakeRunner{out: "garbage\n"}, Options{Home: "/root", Logger: log})
	for i := 0; i < 3; i++ {
		if _, err := b.List(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(buf.String(), "unparseable list-sessions line"); n != 1 {
		t.Errorf("warned %d times, want 1:\n%s", n, buf.String())
	}
}

func TestParseUsagePanesEscaped(t *testing.T) {
	got := parseUsagePanes(`10\037$1\037%3\0371\0371` + "\n")
	want := []usagePane{{10, "$1", 3, true}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}

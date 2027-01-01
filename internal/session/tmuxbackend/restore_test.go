package tmuxbackend

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jgulick48/claude-harness/internal/session"
)

func TestCreateColorAndStartDir(t *testing.T) {
	b := newTestBackend(t)
	ctx := context.Background()
	if _, err := b.Create(ctx, session.CreateOptions{Dir: t.TempDir(), Color: "nope"}); !errors.Is(err, session.ErrBadRequest) {
		t.Fatalf("bad color: %v", err)
	}
	dir := t.TempDir()
	s := mustCreate(t, b, session.CreateOptions{Dir: dir, Color: session.Colors[0]})
	if s.Color != session.Colors[0] || s.StartDir != dir {
		t.Fatalf("color/startDir: %+v", s)
	}
	// "~" paths are recorded as given.
	home := b.home
	if err := os.MkdirAll(home+"/app", 0o755); err != nil {
		t.Fatal(err)
	}
	s2 := mustCreate(t, b, session.CreateOptions{Dir: "~/app"})
	if s2.StartDir != "~/app" {
		t.Fatalf("startDir = %q", s2.StartDir)
	}
	// No dir given: nothing recorded.
	s3 := mustCreate(t, b, session.CreateOptions{})
	if s3.StartDir != "" {
		t.Fatalf("startDir = %q", s3.StartDir)
	}
}

func TestCreateClaudeResume(t *testing.T) {
	// Stub claude (never run the real binary) and print its arguments on a
	// short line of their own, so a long prompt wrapping the typed command
	// doesn't matter. Login shells reset PATH, hence a function in .profile.
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".profile"), []byte("claude() { echo \"stub-claude:$*:\"; }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	// Before the first Create: the tmux server keeps the environment it
	// started with, and every session inherits it.
	b := newTestBackend(t)
	ctx := context.Background()
	for _, id := range []string{"a b", "x;rm", "$(x)", strings.Repeat("a", 129)} {
		_, err := b.Create(ctx, session.CreateOptions{Dir: t.TempDir(), Command: session.CommandClaude, ClaudeResume: id})
		if !errors.Is(err, session.ErrBadRequest) {
			t.Errorf("id %q: %v", id, err)
		}
	}
	if l, _ := b.List(ctx); len(l) != 0 {
		t.Fatalf("sessions left behind: %v", l)
	}
	// A shell ignores the resume id (and its validation).
	mustCreate(t, b, session.CreateOptions{Dir: t.TempDir(), ClaudeResume: "a b"})

	s := mustCreate(t, b, session.CreateOptions{Dir: t.TempDir(), Command: session.CommandClaude, ClaudeResume: "abc-123"})
	waitFor(t, func() bool {
		return strings.Contains(tm(t, b, "capture-pane", "-p", "-J", "-t", s.ID), "stub-claude:--resume abc-123:")
	})
	c := mustCreate(t, b, session.CreateOptions{Dir: t.TempDir(), Command: session.CommandClaude, ClaudeContinue: true})
	waitFor(t, func() bool {
		return strings.Contains(tm(t, b, "capture-pane", "-p", "-J", "-t", c.ID), "stub-claude:--continue:")
	})
}

func TestListClaudeSessionID(t *testing.T) {
	b := newTestBackend(t)
	s := mustCreate(t, b, session.CreateOptions{Dir: t.TempDir()})
	tm(t, b, "set-option", "-t", s.ID, "@claude_status", "idle")
	tm(t, b, "set-option", "-t", s.ID, "@claude_status_at", "1794420400")
	tm(t, b, "set-option", "-t", s.ID, "@claude_session_id", "abc-123_X")
	// A shell in the pane: Claude is gone, so the stale id is not reported.
	if got := listOne(t, b); got.ClaudeSessionID != "" {
		t.Fatalf("shell guard: %+v", got)
	}
	tm(t, b, "send-keys", "-t", s.ID, "exec sleep 600", "Enter")
	waitPaneCmd(t, b, s.ID, "sleep")
	if got := listOne(t, b); got.ClaudeSessionID != "abc-123_X" {
		t.Fatalf("id: %+v", got)
	}
	tm(t, b, "set-option", "-t", s.ID, "@claude_session_id", "bad id;")
	if got := listOne(t, b); got.ClaudeSessionID != "" {
		t.Fatalf("invalid id reported: %+v", got)
	}
	tm(t, b, "set-option", "-u", "-t", s.ID, "@claude_session_id")
	if got := listOne(t, b); got.ClaudeSessionID != "" {
		t.Fatalf("cleared: %+v", got)
	}
}

func TestBootIDLocal(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	data, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		t.Skip(err)
	}
	b := NewLocal(Options{Socket: "harness-bootid-unused", Config: "/dev/null", Home: t.TempDir()})
	got, err := b.BootID(context.Background())
	if err != nil || got != strings.TrimSpace(string(data)) {
		t.Fatalf("BootID = %q, %v", got, err)
	}
}

func TestBootIDFixtures(t *testing.T) {
	ctx := context.Background()
	b := &Backend{ops: loadOps{out: " 1700000000 \n"}}
	if got, err := b.BootID(ctx); err != nil || got != "1700000000" {
		t.Fatalf("%q %v", got, err)
	}
	b.ops = loadOps{out: "\n"}
	if _, err := b.BootID(ctx); !errors.Is(err, session.ErrUnsupported) {
		t.Fatalf("empty: %v", err)
	}
	b.ops = loadOps{err: errors.New("boom")}
	if _, err := b.BootID(ctx); err == nil || errors.Is(err, session.ErrUnsupported) {
		t.Fatalf("transport error: %v", err)
	}
}

func TestSSHBootID(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	data, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		t.Skip(err)
	}
	r := newSSHRig(t)
	b := r.backend(r.dial(), Options{})
	got, err := b.BootID(context.Background())
	if err != nil || got != strings.TrimSpace(string(data)) {
		t.Fatalf("BootID = %q, %v", got, err)
	}
}

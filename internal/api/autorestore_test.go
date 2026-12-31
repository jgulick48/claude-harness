package api

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/coder/websocket"

	"github.com/jgulick48/claude-harness/internal/restore"
	"github.com/jgulick48/claude-harness/internal/session"
)

type fakeRestorer struct {
	mu      sync.Mutex
	enabled map[string]bool
	forgot  []string
	fn      func(restore.Report)
}

func (f *fakeRestorer) AutoRestore(h string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.enabled[h]
	return !ok || v
}
func (f *fakeRestorer) SetAutoRestore(h string, on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.enabled == nil {
		f.enabled = map[string]bool{}
	}
	f.enabled[h] = on
	return nil
}
func (f *fakeRestorer) Forget(h, n string) {
	f.mu.Lock()
	f.forgot = append(f.forgot, h+"|"+n)
	f.mu.Unlock()
}
func (f *fakeRestorer) Subscribe(fn func(restore.Report)) func() {
	f.mu.Lock()
	f.fn = fn
	f.mu.Unlock()
	return func() {}
}

func connectRestorer(t *testing.T, b *fakeBackend, r Restorer) (*websocket.Conn, context.Context, *fakeRestorer) {
	t.Helper()
	fr, _ := r.(*fakeRestorer)
	var opts []Option
	if r != nil {
		opts = append(opts, WithRestorer(r))
	}
	ts := httptest.NewServer(NewServer(tok, slog.New(slog.NewTextHandler(io.Discard, nil)), newFakeHM(b), nil, opts...))
	t.Cleanup(ts.Close)
	c, ctx := dial(t, ts)
	for _, want := range []string{"hello", "hosts.changed", "sessions.changed"} {
		m := readMsg(t, ctx, c)
		if m["type"] != want && m["event"] != want {
			t.Fatalf("want %s, got %v", want, m)
		}
	}
	return c, ctx, fr
}

func TestAutoRestoreRequests(t *testing.T) {
	c, ctx, fr := connectRestorer(t, newFakeBackend(), &fakeRestorer{})
	m := rpc(t, ctx, c, `{"type":"hosts.getAutoRestore","id":1,"host":"local"}`)
	if m["type"] != "result" || m["result"].(map[string]any)["enabled"] != true {
		t.Fatal(m)
	}
	m = rpc(t, ctx, c, `{"type":"hosts.setAutoRestore","id":2,"host":"local","enabled":false}`)
	if m["type"] != "result" || len(m["result"].(map[string]any)) != 0 {
		t.Fatal(m)
	}
	if fr.AutoRestore("local") {
		t.Fatal("not set")
	}
	m = rpc(t, ctx, c, `{"type":"hosts.getAutoRestore","id":3,"host":"local"}`)
	if m["result"].(map[string]any)["enabled"] != false {
		t.Fatal(m)
	}
	wantErr(t, rpc(t, ctx, c, `{"type":"hosts.getAutoRestore","id":4,"host":"nope"}`), "not_found")
	wantErr(t, rpc(t, ctx, c, `{"type":"hosts.getAutoRestore","id":5}`), "bad_request")
	wantErr(t, rpc(t, ctx, c, `{"type":"hosts.setAutoRestore","id":6,"host":"local"}`), "bad_request")
	wantErr(t, rpc(t, ctx, c, `{"type":"hosts.setAutoRestore","id":7,"host":"local","enabled":"yes"}`), "bad_request")
}

func TestAutoRestoreUnavailableWithoutRestorer(t *testing.T) {
	c, ctx, _ := connectRestorer(t, newFakeBackend(), nil)
	wantErr(t, rpc(t, ctx, c, `{"type":"hosts.getAutoRestore","id":1,"host":"local"}`), "unavailable")
	wantErr(t, rpc(t, ctx, c, `{"type":"hosts.setAutoRestore","id":2,"host":"local","enabled":true}`), "unavailable")
}

func TestSessionsRestoredEvent(t *testing.T) {
	c, ctx, fr := connectRestorer(t, newFakeBackend(), &fakeRestorer{})
	waitSub := func() func(restore.Report) {
		fr.mu.Lock()
		defer fr.mu.Unlock()
		return fr.fn
	}
	fn := waitSub()
	if fn == nil {
		t.Fatal("not subscribed")
	}
	fn(restore.Report{Host: "devbox",
		Restored: []restore.RestoredSession{{Name: "h-api-1", Label: "api"}},
		Failed:   []restore.FailedSession{{Label: "web", Error: "directory not found: /srv/web"}}})
	m := readMsg(t, ctx, c)
	if m["type"] != "event" || m["event"] != "sessions.restored" || m["host"] != "devbox" {
		t.Fatal(m)
	}
	r := m["restored"].([]any)[0].(map[string]any)
	f := m["failed"].([]any)[0].(map[string]any)
	if r["name"] != "h-api-1" || r["label"] != "api" || f["label"] != "web" || f["error"] != "directory not found: /srv/web" {
		t.Fatal(m)
	}
	fn(restore.Report{Host: "devbox"})
	m = readMsg(t, ctx, c)
	if len(m["restored"].([]any)) != 0 || len(m["failed"].([]any)) != 0 {
		t.Fatal(m)
	}
}

func TestKillForgetsSession(t *testing.T) {
	b := newFakeBackend() // List returns {ID:"$1", Name:"a"}
	c, ctx, fr := connectRestorer(t, b, &fakeRestorer{})
	m := rpc(t, ctx, c, `{"type":"sessions.kill","id":1,"host":"local","session":"$1"}`)
	if m["type"] != "result" {
		t.Fatal(m)
	}
	if fmt.Sprint(fr.forgot) != "[local|a]" {
		t.Fatal(fr.forgot)
	}
	b.mu.Lock()
	b.err = session.ErrNotFound
	b.mu.Unlock()
	wantErr(t, rpc(t, ctx, c, `{"type":"sessions.kill","id":2,"host":"local","session":"$1"}`), "not_found")
	if len(fr.forgot) != 1 {
		t.Fatalf("forgot after failed kill: %v", fr.forgot)
	}
}

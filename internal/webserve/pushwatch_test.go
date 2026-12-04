package webserve

import (
	"context"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jgulick48/claude-harness/internal/session"
)

func fstestMap(name, data string) fstest.MapFS {
	return fstest.MapFS{"index.html": {Data: []byte("<html>")}, name: {Data: []byte(data)}}
}

type fakeBackend struct {
	session.Backend
	id string
	mu sync.Mutex
	fn func([]session.Session)
	n  int
}

func (b *fakeBackend) ID() string { return b.id }
func (b *fakeBackend) Subscribe(fn func([]session.Session)) func() {
	b.mu.Lock()
	b.fn = fn
	b.mu.Unlock()
	return func() { b.mu.Lock(); b.fn = nil; b.mu.Unlock() }
}

type fakeHM struct {
	session.HostManager
	mu       sync.Mutex
	backends []session.Backend
	hosts    []session.Host
	fn       func([]session.Host)
}

func (h *fakeHM) Backends() []session.Backend {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]session.Backend(nil), h.backends...)
}
func (h *fakeHM) Subscribe(fn func([]session.Host)) func() {
	h.mu.Lock()
	h.fn = fn
	hosts := h.hosts
	h.mu.Unlock()
	fn(hosts)
	return func() {}
}

func sess(id, status string) session.Session {
	return session.Session{ID: id, Name: "n" + id, Cwd: "/home/u/proj", ClaudeStatus: status}
}

// harness drives a Watcher synchronously through step().
type wharness struct {
	w   *Watcher
	hm  *fakeHM
	got []PushPayload
	now time.Time
}

func newWHarness(backends ...*fakeBackend) *wharness {
	h := &wharness{hm: &fakeHM{hosts: []session.Host{{ID: "a", Name: "Box A", Home: "/home/u"}}}, now: time.Unix(1000, 0)}
	for _, b := range backends {
		h.hm.backends = append(h.hm.backends, b)
	}
	h.w = NewWatcher(h.hm, func(p PushPayload) { h.got = append(h.got, p) })
	h.w.Now = func() time.Time { return h.now }
	h.w.hosts = h.hm.hosts
	return h
}

func (h *wharness) feed(b *fakeBackend, list ...session.Session) {
	b.mu.Lock()
	fn := b.fn
	b.mu.Unlock()
	fn(list)
	h.w.step()
}

func TestWatcherBaselineTransitionCooldown(t *testing.T) {
	b := &fakeBackend{id: "a"}
	h := newWHarness(b)
	h.w.step() // subscribes

	// First list is a baseline, even if something is already waiting.
	h.feed(b, sess("$1", "working"), sess("$2", "waiting"))
	if len(h.got) != 0 {
		t.Fatalf("baseline notified: %+v", h.got)
	}
	// working -> waiting notifies, with the same text as the in-page notification.
	h.feed(b, sess("$1", "waiting"), sess("$2", "waiting"))
	if len(h.got) != 1 {
		t.Fatalf("want 1, got %+v", h.got)
	}
	p := h.got[0]
	if p.Title != "proj needs you" || p.Body != "Box A · ~/proj" || p.Tag != "a/$1" || p.Host != "a" || p.Session != "$1" {
		t.Errorf("payload %+v", p)
	}
	// Staying waiting doesn't repeat.
	h.feed(b, sess("$1", "waiting"), sess("$2", "waiting"))
	if len(h.got) != 1 {
		t.Errorf("repeat: %+v", h.got)
	}
	// Flap inside 30 s is suppressed...
	h.feed(b, sess("$1", "working"), sess("$2", "waiting"))
	h.now = h.now.Add(10 * time.Second)
	h.feed(b, sess("$1", "waiting"), sess("$2", "waiting"))
	if len(h.got) != 1 {
		t.Errorf("cooldown: %+v", h.got)
	}
	// ...but allowed after it.
	h.feed(b, sess("$1", "idle"), sess("$2", "waiting"))
	h.now = h.now.Add(31 * time.Second)
	h.feed(b, sess("$1", "waiting"), sess("$2", "waiting"))
	if len(h.got) != 2 {
		t.Errorf("after cooldown: %+v", h.got)
	}
	// A brand-new session already waiting isn't a transition (matches the UI).
	h.feed(b, sess("$1", "waiting"), sess("$2", "waiting"), sess("$3", "waiting"))
	if len(h.got) != 2 {
		t.Errorf("new session: %+v", h.got)
	}
}

func TestWatcherRemovedHostResetsBaseline(t *testing.T) {
	b := &fakeBackend{id: "a"}
	h := newWHarness(b)
	h.w.step()
	h.feed(b, sess("$1", "working"))

	// Host removed: unsubscribed, state dropped.
	h.hm.mu.Lock()
	h.hm.backends = nil
	h.hm.mu.Unlock()
	h.w.step()
	b.mu.Lock()
	if b.fn != nil {
		t.Error("still subscribed to removed host")
	}
	b.mu.Unlock()

	// Re-added (new backend): its first list is a fresh baseline.
	b2 := &fakeBackend{id: "a"}
	h.hm.mu.Lock()
	h.hm.backends = []session.Backend{b2}
	h.hm.mu.Unlock()
	h.w.step()
	h.feed(b2, sess("$1", "waiting"))
	if len(h.got) != 0 {
		t.Errorf("notified after re-add: %+v", h.got)
	}
	h.feed(b2, sess("$1", "working"))
	h.feed(b2, sess("$1", "waiting"))
	if len(h.got) != 1 {
		t.Errorf("want 1, got %+v", h.got)
	}
}

func TestWatcherHostFallbackNames(t *testing.T) {
	b := &fakeBackend{id: "zz"}
	h := newWHarness(b)
	h.w.step()
	h.feed(b, session.Session{ID: "$1", Name: "tmuxname", ClaudeStatus: "idle"})
	h.feed(b, session.Session{ID: "$1", Name: "tmuxname", ClaudeStatus: "waiting"})
	if len(h.got) != 1 || h.got[0].Title != "tmuxname needs you" || h.got[0].Body != "zz · " {
		t.Errorf("%+v", h.got)
	}
}

func TestWatcherRunEndToEnd(t *testing.T) {
	b := &fakeBackend{id: "a"}
	hm := &fakeHM{backends: []session.Backend{b}, hosts: []session.Host{{ID: "a", Name: "A"}}}
	got := make(chan PushPayload, 4)
	w := NewWatcher(hm, func(p PushPayload) { got <- p })
	ctx, cancel := ctxWithCancel()
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	deliver := func(list ...session.Session) {
		for i := 0; i < 200; i++ { // wait for Run to subscribe
			b.mu.Lock()
			fn := b.fn
			b.mu.Unlock()
			if fn != nil {
				fn(list)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("watcher never subscribed")
	}
	deliver(sess("$1", "working"))
	time.Sleep(300 * time.Millisecond) // lists delivered back to back are coalesced
	deliver(sess("$1", "waiting"))
	select {
	case p := <-got:
		if p.Session != "$1" {
			t.Errorf("%+v", p)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no notification")
	}
}

func TestSessionLabelAndDisplayPath(t *testing.T) {
	for _, c := range []struct {
		s    session.Session
		want string
	}{
		{session.Session{HarnessName: "Mine", Cwd: "/a/b", Name: "n"}, "Mine"},
		{session.Session{Cwd: "/a/b/", Name: "n"}, "b"},
		{session.Session{Cwd: "", Name: "n"}, "n"},
		{session.Session{Cwd: "/", Name: "n"}, "n"},
	} {
		if got := sessionLabel(c.s); got != c.want {
			t.Errorf("%+v = %q", c.s, got)
		}
	}
	for _, c := range [][3]string{
		{"/home/u", "/home/u", "~"}, {"/home/u/x", "/home/u/", "~/x"}, {"/srv/x", "/home/u", "/srv/x"},
		{"/home/ux", "/home/u", "/home/ux"}, {"/x", "/", "/x"}, {"", "/home/u", ""},
	} {
		if got := displayPath(c[0], c[1]); got != c[2] {
			t.Errorf("displayPath(%q,%q)=%q", c[0], c[1], got)
		}
	}
}

func ctxWithCancel() (context.Context, context.CancelFunc) {
	return context.WithCancel(context.Background())
}

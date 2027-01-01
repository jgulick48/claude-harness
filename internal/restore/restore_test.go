package restore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/jgulick48/claude-harness/internal/session"
)

type fakeBackend struct {
	id string

	mu       sync.Mutex
	sessions []session.Session
	bootID   string
	bootErr  error
	noBoot   bool // does not implement BootIDReader (via wrapper type)
	creates  []session.CreateOptions
	createFn func(session.CreateOptions) (session.Session, error)
	subFn    func([]session.Session)
	n        int
}

func (b *fakeBackend) ID() string                        { return b.id }
func (b *fakeBackend) Host(context.Context) session.Host { return session.Host{ID: b.id} }
func (b *fakeBackend) List(context.Context) ([]session.Session, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]session.Session(nil), b.sessions...), nil
}
func (b *fakeBackend) BootID(context.Context) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.bootID, b.bootErr
}
func (b *fakeBackend) Create(_ context.Context, o session.CreateOptions) (session.Session, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.creates = append(b.creates, o)
	if b.createFn != nil {
		if s, err := b.createFn(o); err != nil {
			return s, err
		}
	}
	b.n++
	s := session.Session{Name: fmt.Sprintf("new-%d", b.n), HarnessName: o.Name, Managed: true, Cwd: o.Dir, RunAs: o.RunAs, Color: o.Color, Created: int64(1000 + b.n)}
	b.sessions = append(b.sessions, s)
	return s, nil
}
func (b *fakeBackend) Kill(context.Context, string) error             { return nil }
func (b *fakeBackend) Rename(context.Context, string, string) error   { return nil }
func (b *fakeBackend) SetColor(context.Context, string, string) error { return nil }
func (b *fakeBackend) Attach(context.Context, string, int, int) (session.Terminal, error) {
	return nil, errors.New("no")
}
func (b *fakeBackend) Close() error { return nil }
func (b *fakeBackend) Subscribe(fn func([]session.Session)) func() {
	b.mu.Lock()
	b.subFn = fn
	l := append([]session.Session(nil), b.sessions...)
	b.mu.Unlock()
	fn(l)
	return func() {}
}

// push sets the sessions and delivers them to the subscriber.
func (b *fakeBackend) push(l []session.Session) {
	b.mu.Lock()
	b.sessions = l
	fn := b.subFn
	b.mu.Unlock()
	if fn != nil {
		fn(append([]session.Session(nil), l...))
	}
}

func (b *fakeBackend) setBoot(id string) { b.mu.Lock(); b.bootID = id; b.mu.Unlock() }
func (b *fakeBackend) createCalls() []session.CreateOptions {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]session.CreateOptions(nil), b.creates...)
}

// plainBackend hides BootID.
type plainBackend struct{ *fakeBackend }

func (plainBackend) BootID() {} // different signature: not a BootIDReader

type fakeHM struct {
	mu       sync.Mutex
	backends map[string]session.Backend
	states   map[string]string
	order    []string
	fn       func([]session.Host)
}

func newHM() *fakeHM {
	return &fakeHM{backends: map[string]session.Backend{}, states: map[string]string{}}
}
func (h *fakeHM) add(id, state string, b session.Backend) {
	h.mu.Lock()
	h.backends[id], h.states[id] = b, state
	h.order = append(h.order, id)
	h.mu.Unlock()
	h.notify()
}
func (h *fakeHM) setState(id, state string) {
	h.mu.Lock()
	h.states[id] = state
	h.mu.Unlock()
	h.notify()
}
func (h *fakeHM) remove(id string) {
	h.mu.Lock()
	delete(h.backends, id)
	delete(h.states, id)
	for i, o := range h.order {
		if o == id {
			h.order = append(h.order[:i], h.order[i+1:]...)
			break
		}
	}
	h.mu.Unlock()
	h.notify()
}
func (h *fakeHM) notify() {
	h.mu.Lock()
	fn := h.fn
	var hosts []session.Host
	for _, id := range h.order {
		hosts = append(hosts, session.Host{ID: id, State: h.states[id]})
	}
	h.mu.Unlock()
	if fn != nil {
		fn(hosts)
	}
}
func (h *fakeHM) Backends() []session.Backend { return nil }
func (h *fakeHM) Backend(id string) (session.Backend, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	b, ok := h.backends[id]
	return b, ok
}
func (h *fakeHM) Add(context.Context, string, string) (session.Host, error) {
	return session.Host{}, nil
}
func (h *fakeHM) Remove(context.Context, string) error               { return nil }
func (h *fakeHM) Connect(context.Context, string) error              { return nil }
func (h *fakeHM) TrustHostKey(context.Context, string, string) error { return nil }
func (h *fakeHM) Subscribe(fn func([]session.Host)) func() {
	h.mu.Lock()
	h.fn = fn
	h.mu.Unlock()
	h.notify()
	return func() {}
}
func (h *fakeHM) Close() error { return nil }

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type env struct {
	t    *testing.T
	hm   *fakeHM
	b    *fakeBackend
	clk  *clock
	path string
	k    *Keeper
	reps chan Report
}

func ms(name, hname string, created int64) session.Session {
	return session.Session{Name: name, HarnessName: hname, Managed: true, Cwd: "/srv/" + hname, Created: created}
}

func newEnv(t *testing.T, boot string, initial ...session.Session) *env {
	t.Helper()
	e := &env{t: t, hm: newHM(), clk: &clock{t: time.Unix(10_000, 0)}, path: filepath.Join(t.TempDir(), "sub", "sessions.json"), reps: make(chan Report, 8)}
	e.b = &fakeBackend{id: "h", bootID: boot, sessions: initial}
	e.hm.add("h", session.HostConnected, e.b)
	e.open()
	return e
}

func (e *env) open() {
	e.t.Helper()
	k, err := New(Options{Path: e.path, HM: e.hm, Now: e.clk.now, Grace: 30 * time.Second, Tick: 10 * time.Millisecond})
	if err != nil {
		e.t.Fatal(err)
	}
	k.Subscribe(func(r Report) { e.reps <- r })
	k.Start()
	e.k = k
	e.t.Cleanup(func() { k.Close() })
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func (e *env) snapshot() hostEntry {
	e.k.mu.Lock()
	defer e.k.mu.Unlock()
	h := e.k.reg["h"]
	if h == nil {
		return hostEntry{}
	}
	c := *h
	c.Sessions = append([]entry(nil), h.Sessions...)
	return c
}

func (e *env) names() []string {
	var out []string
	for _, s := range e.snapshot().Sessions {
		out = append(out, s.Name)
	}
	return out
}

func (e *env) reconciled() bool {
	e.k.mu.Lock()
	defer e.k.mu.Unlock()
	st := e.k.hs["h"]
	return st != nil && st.reconciled
}

func (e *env) waitReady() { waitFor(e.t, "reconcile", e.reconciled) }

func (e *env) report() Report {
	e.t.Helper()
	select {
	case r := <-e.reps:
		return r
	case <-time.After(3 * time.Second):
		e.t.Fatal("no report")
		return Report{}
	}
}

func (e *env) noReport() {
	e.t.Helper()
	select {
	case r := <-e.reps:
		e.t.Fatalf("unexpected report %+v", r)
	case <-time.After(100 * time.Millisecond):
	}
}

// reboot simulates a host reboot: tmux empty, ssh drop, new boot id, reconnect.
func (e *env) reboot(newBoot string) {
	e.b.push(nil)
	e.hm.setState("h", session.HostDisconnected)
	e.b.setBoot(newBoot)
	e.hm.setState("h", session.HostConnected)
}

func TestFirstSightRecords(t *testing.T) {
	e := newEnv(t, "boot1", ms("h-a", "a", 1), session.Session{Name: "other", Cwd: "/x"})
	e.waitReady()
	h := e.snapshot()
	if h.BootID != "boot1" || len(h.Sessions) != 1 || h.Sessions[0].Name != "h-a" {
		t.Fatalf("%+v", h)
	}
	waitFor(t, "file", func() bool { _, err := os.Stat(e.path); return err == nil })
	st, _ := os.Stat(e.path)
	if runtime.GOOS == "windows" {
		return // no Unix permission bits
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
	if d, _ := os.Stat(filepath.Dir(e.path)); d.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", d.Mode())
	}
}

func TestRebootRestores(t *testing.T) {
	list := []session.Session{
		{Name: "h-late", HarnessName: "late", Managed: true, Cwd: "/srv/late", Created: 30, ClaudeStatus: session.ClaudeIdle},
		{Name: "h-resume", HarnessName: "web", Managed: true, Cwd: "/srv/web", Created: 20, ClaudeStatus: session.ClaudeIdle, ClaudeSessionID: "abc-123", Color: "red"},
		{Name: "h-runas", Managed: true, RunAs: "bob", Cwd: "/home/bob", StartDir: "~/proj", Created: 10},
		{Name: "h-bad", HarnessName: "bad", Managed: true, Cwd: "/gone", Created: 40},
	}
	e := newEnv(t, "boot1", list...)
	e.waitReady()
	e.b.createFn = func(o session.CreateOptions) (session.Session, error) {
		if o.Name == "bad" {
			return session.Session{}, fmt.Errorf("%w: directory not found: /gone", session.ErrBadRequest)
		}
		return session.Session{}, nil
	}
	e.reboot("boot2")
	r := e.report()
	if r.Host != "h" || len(r.Restored) != 3 || len(r.Failed) != 1 {
		t.Fatalf("%+v", r)
	}
	if r.Failed[0].Label != "bad" || r.Failed[0].Error == "" {
		t.Fatalf("%+v", r.Failed)
	}
	// created order: runas (10), web (20), late (30), bad (40)
	want := []session.CreateOptions{
		{Dir: "~/proj", Command: session.CommandShell, RunAs: "bob"},
		{Dir: "/srv/web", Name: "web", Command: session.CommandClaude, ClaudeResume: "abc-123", Color: "red"},
		{Dir: "/srv/late", Name: "late", Command: session.CommandClaude, ClaudeContinue: true},
		{Dir: "/srv/bad", Name: "bad", Command: session.CommandShell},
	}
	want[3].Dir = "/gone"
	got := e.b.createCalls()
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("create %d: got %+v want %+v", i, got[i], want[i])
		}
	}
	if r.Restored[0].Label != "proj" || r.Restored[1].Label != "web" || r.Restored[0].Name != "new-1" {
		t.Fatalf("%+v", r.Restored)
	}
	e.waitReady()
	if h := e.snapshot(); h.BootID != "boot2" || len(h.Sessions) != 3 {
		t.Fatalf("%+v", h)
	}
}

func TestInvalidResumeIDContinues(t *testing.T) {
	s := ms("h-a", "a", 1)
	s.ClaudeStatus, s.ClaudeSessionID = session.ClaudeIdle, "bad id;rm"
	e := newEnv(t, "b1", s)
	e.waitReady()
	e.reboot("b2")
	e.report()
	if c := e.b.createCalls()[0]; c.ClaudeResume != "" || !c.ClaudeContinue {
		t.Fatalf("%+v", c)
	}
}

func TestSameBootDropsMissing(t *testing.T) {
	e := newEnv(t, "b1", ms("h-a", "a", 1), ms("h-b", "b", 2))
	e.waitReady()
	e.b.push([]session.Session{ms("h-a", "a", 1)})
	e.hm.setState("h", session.HostDisconnected)
	e.hm.setState("h", session.HostConnected) // same boot id
	waitFor(t, "drop", func() bool { return e.reconciled() && len(e.names()) == 1 })
	e.noReport()
	if len(e.b.createCalls()) != 0 {
		t.Fatal("created")
	}
}

func TestEmptyListBeforeDisconnectSurvives(t *testing.T) {
	e := newEnv(t, "b1", ms("h-a", "a", 1))
	e.waitReady()
	e.b.push(nil) // tmux died before ssh dropped
	waitFor(t, "missing", func() bool { s := e.snapshot().Sessions; return len(s) == 1 && s[0].MissingSince > 0 })
	e.hm.setState("h", session.HostDisconnected)
	e.b.setBoot("b2")
	e.hm.setState("h", session.HostConnected)
	r := e.report()
	if len(r.Restored) != 1 || r.Restored[0].Label != "a" {
		t.Fatalf("%+v", r)
	}
}

func TestGraceDrop(t *testing.T) {
	e := newEnv(t, "b1", ms("h-a", "a", 1), ms("h-b", "b", 2))
	e.waitReady()
	e.b.push([]session.Session{ms("h-a", "a", 1)})
	waitFor(t, "missing", func() bool { return e.snapshot().Sessions[1].MissingSince > 0 })
	time.Sleep(60 * time.Millisecond) // several ticks: still within grace
	if len(e.names()) != 2 {
		t.Fatal("dropped early")
	}
	// Reappearing clears the mark.
	e.b.push([]session.Session{ms("h-a", "a", 1), ms("h-b", "b", 2)})
	waitFor(t, "cleared", func() bool { return e.snapshot().Sessions[1].MissingSince == 0 })
	e.b.push([]session.Session{ms("h-a", "a", 1)})
	waitFor(t, "missing again", func() bool { return e.snapshot().Sessions[1].MissingSince > 0 })
	e.clk.add(31 * time.Second)
	waitFor(t, "grace drop", func() bool { return len(e.names()) == 1 })
}

func TestGraceDoesNotDropWhileDisconnected(t *testing.T) {
	e := newEnv(t, "b1", ms("h-a", "a", 1))
	e.waitReady()
	e.b.push(nil)
	waitFor(t, "missing", func() bool { return e.snapshot().Sessions[0].MissingSince > 0 })
	e.hm.setState("h", session.HostDisconnected)
	e.clk.add(5 * time.Minute)
	time.Sleep(60 * time.Millisecond)
	if len(e.names()) != 1 {
		t.Fatal("dropped while disconnected")
	}
	// Lists while disconnected are ignored.
	e.b.push([]session.Session{ms("h-z", "z", 9)})
	if len(e.names()) != 1 || e.names()[0] != "h-a" {
		t.Fatalf("%v", e.names())
	}
}

func TestAutoRestoreOff(t *testing.T) {
	e := newEnv(t, "b1", ms("h-a", "a", 1))
	e.waitReady()
	if !e.k.AutoRestore("h") {
		t.Fatal("default should be on")
	}
	if err := e.k.SetAutoRestore("h", false); err != nil {
		t.Fatal(err)
	}
	if e.k.AutoRestore("h") {
		t.Fatal("still on")
	}
	if err := e.k.SetAutoRestore("nope", false); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("%v", err)
	}
	e.reboot("b2")
	waitFor(t, "booted", func() bool { return e.snapshot().BootID == "b2" && e.reconciled() })
	e.noReport()
	if len(e.b.createCalls()) != 0 || len(e.names()) != 0 {
		t.Fatalf("restored with autoRestore off: %v", e.names())
	}
	// Persisted as autoRestore:false; on is omitted.
	if err := e.k.Close(); err != nil {
		t.Fatal(err)
	}
	var f fileFormat
	data, _ := os.ReadFile(e.path)
	if err := json.Unmarshal(data, &f); err != nil || f.Hosts["h"].AutoRestore == nil || *f.Hosts["h"].AutoRestore {
		t.Fatalf("%s %v", data, err)
	}
}

func TestForget(t *testing.T) {
	e := newEnv(t, "b1", ms("h-a", "a", 1), ms("h-b", "b", 2))
	e.waitReady()
	e.k.Forget("h", "h-a")
	if n := e.names(); len(n) != 1 || n[0] != "h-b" {
		t.Fatalf("%v", n)
	}
	e.k.Forget("h", "nope")
	e.k.Forget("nohost", "x")
}

func TestHostRemoved(t *testing.T) {
	e := newEnv(t, "b1", ms("h-a", "a", 1))
	e.waitReady()
	e.hm.remove("h")
	waitFor(t, "forgotten", func() bool { return len(e.snapshot().Sessions) == 0 && e.snapshot().BootID == "" })
	if err := e.k.SetAutoRestore("h", false); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("%v", err)
	}
	e.k.Close()
	var f fileFormat
	data, _ := os.ReadFile(e.path)
	json.Unmarshal(data, &f)
	if _, ok := f.Hosts["h"]; ok {
		t.Fatalf("%s", data)
	}
}

func TestPersistenceRoundTrip(t *testing.T) {
	s := ms("h-a", "a", 1)
	s.ClaudeStatus, s.ClaudeSessionID, s.Color = session.ClaudeIdle, "sid-1", "blue"
	e := newEnv(t, "b1", s)
	e.waitReady()
	if err := e.k.Close(); err != nil {
		t.Fatal(err)
	}
	// New process; the host rebooted while the core was down.
	e.b.mu.Lock()
	e.b.sessions = nil
	e.b.bootID = "b2"
	e.b.mu.Unlock()
	e.open()
	r := e.report()
	if len(r.Restored) != 1 {
		t.Fatalf("%+v", r)
	}
	c := e.b.createCalls()[0]
	if c.ClaudeResume != "sid-1" || c.Color != "blue" || c.Name != "a" || c.Dir != "/srv/a" {
		t.Fatalf("%+v", c)
	}
}

func TestCorruptFileMovedAside(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.json")
	os.WriteFile(p, []byte("{nope"), 0o600)
	k, err := New(Options{Path: p, HM: newHM()})
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	if _, err := os.Stat(p + ".corrupt"); err != nil {
		t.Fatal(err)
	}
}

func TestBootIDUnsupportedNeverRestores(t *testing.T) {
	for name, mk := range map[string]func(*fakeBackend) session.Backend{
		"error": func(b *fakeBackend) session.Backend {
			b.bootErr = fmt.Errorf("%w: os", session.ErrUnsupported)
			return b
		},
		"no-iface": func(b *fakeBackend) session.Backend { return plainBackend{b} },
	} {
		t.Run(name, func(t *testing.T) {
			fb := &fakeBackend{id: "h", sessions: []session.Session{ms("h-a", "a", 1)}}
			hm := newHM()
			hm.add("h", session.HostConnected, mk(fb))
			e := &env{t: t, hm: hm, b: fb, clk: &clock{t: time.Unix(10_000, 0)}, path: filepath.Join(t.TempDir(), "s.json"), reps: make(chan Report, 8)}
			e.open()
			e.waitReady()
			fb.push(nil)
			hm.setState("h", session.HostDisconnected)
			hm.setState("h", session.HostConnected)
			waitFor(t, "dropped", func() bool { return e.reconciled() && len(e.names()) == 0 })
			e.noReport()
			if len(fb.createCalls()) != 0 {
				t.Fatal("restored")
			}
		})
	}
}

func TestBootIDErrorRetried(t *testing.T) {
	fb := &fakeBackend{id: "h", bootID: "b1", bootErr: fmt.Errorf("%w: down", session.ErrUnavailable), sessions: []session.Session{ms("h-a", "a", 1)}}
	hm := newHM()
	hm.add("h", session.HostConnected, fb)
	e := &env{t: t, hm: hm, b: fb, clk: &clock{t: time.Unix(10_000, 0)}, path: filepath.Join(t.TempDir(), "s.json"), reps: make(chan Report, 8)}
	e.open()
	time.Sleep(50 * time.Millisecond)
	if e.reconciled() {
		t.Fatal("reconciled despite error")
	}
	fb.mu.Lock()
	fb.bootErr = nil
	fb.mu.Unlock()
	e.waitReady()
	if e.snapshot().BootID != "b1" {
		t.Fatal(e.snapshot())
	}
}

func TestExistingSessionsNotDuplicated(t *testing.T) {
	e := newEnv(t, "b1", ms("h-a", "a", 1), ms("h-b", "b", 2))
	e.waitReady()
	// tmux-resurrect already brought h-a back; h-b is gone.
	e.b.push([]session.Session{ms("h-a", "a", 1)})
	e.hm.setState("h", session.HostDisconnected)
	e.b.setBoot("b2")
	e.hm.setState("h", session.HostConnected)
	r := e.report()
	if len(r.Restored) != 1 || r.Restored[0].Label != "b" {
		t.Fatalf("%+v", r)
	}
	if c := e.b.createCalls(); len(c) != 1 || c[0].Name != "b" {
		t.Fatalf("%+v", c)
	}
}

func TestListsIgnoredUntilReconciled(t *testing.T) {
	e := newEnv(t, "b1", ms("h-a", "a", 1))
	e.waitReady()
	e.hm.setState("h", session.HostDisconnected)
	e.hm.setState("h", session.HostConnected)
	// Epoch bumped; before reconcile finishes any list is ignored, afterwards applied.
	e.waitReady()
	e.b.push([]session.Session{ms("h-a", "a", 1), ms("h-c", "c", 3)})
	waitFor(t, "applied", func() bool { return len(e.names()) == 2 })
}

// During a shutdown Claude can be killed a moment before tmux: the session
// must still be restored with Claude (and its conversation id).
func TestClaudeStoppingJustBeforeRebootStillResumes(t *testing.T) {
	withClaude := ms("h-a", "a", 1)
	withClaude.ClaudeStatus, withClaude.ClaudeSessionID = session.ClaudeIdle, "sid-1"
	e := newEnv(t, "b1", withClaude)
	e.waitReady()
	e.b.push([]session.Session{ms("h-a", "a", 1)}) // Claude gone, session still there
	waitFor(t, "claude end marked", func() bool { return e.snapshot().Sessions[0].ClaudeEndedAt > 0 })
	if s := e.snapshot().Sessions[0]; !s.Claude || s.ClaudeSessionID != "sid-1" {
		t.Fatalf("claude flag dropped too early: %+v", s)
	}
	e.b.push(nil) // then tmux dies
	e.reboot("b2")
	r := e.report()
	if len(r.Restored) != 1 {
		t.Fatalf("report %+v", r)
	}
	calls := e.b.createCalls()
	if len(calls) != 1 || calls[0].Command != session.CommandClaude || calls[0].ClaudeResume != "sid-1" {
		t.Fatalf("create %+v", calls)
	}
}

// Quitting Claude for good sticks once the grace period passes.
func TestClaudeStoppedSticksAfterGrace(t *testing.T) {
	withClaude := ms("h-a", "a", 1)
	withClaude.ClaudeStatus, withClaude.ClaudeSessionID = session.ClaudeIdle, "sid-1"
	e := newEnv(t, "b1", withClaude)
	e.waitReady()
	e.b.push([]session.Session{ms("h-a", "a", 1)})
	waitFor(t, "claude end marked", func() bool { return e.snapshot().Sessions[0].ClaudeEndedAt > 0 })
	e.clk.add(31 * time.Second)
	waitFor(t, "claude cleared", func() bool {
		s := e.snapshot().Sessions[0]
		return !s.Claude && s.ClaudeSessionID == "" && s.ClaudeEndedAt == 0
	})
}

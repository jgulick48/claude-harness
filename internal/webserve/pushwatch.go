package webserve

import (
	"context"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/jgulick48/claude-harness/internal/session"
)

const notifyCooldown = 30 * time.Second

// newlyWaiting returns the sessions that switched to "waiting" between prev
// and next. Same semantics as newlyWaiting in ui/src/renderer/src/claudeStatus.ts:
// no previous list means a baseline (nothing is new), and a session that
// wasn't in prev (just created) doesn't count.
func newlyWaiting(prev []session.Session, havePrev bool, next []session.Session) []session.Session {
	if !havePrev {
		return nil
	}
	before := make(map[string]string, len(prev))
	for _, s := range prev {
		before[s.ID] = s.ClaudeStatus
	}
	var out []session.Session
	for _, s := range next {
		if s.ClaudeStatus != session.ClaudeWaiting {
			continue
		}
		if was, ok := before[s.ID]; ok && was != session.ClaudeWaiting {
			out = append(out, s)
		}
	}
	return out
}

// sessionLabel mirrors sessionLabel in sessions.ts.
func sessionLabel(s session.Session) string {
	if s.HarnessName != "" {
		return s.HarnessName
	}
	cwd := strings.TrimRight(strings.ReplaceAll(s.Cwd, "\\", "/"), "/")
	if b := path.Base(cwd); cwd != "" && b != "." && b != "/" {
		return b
	}
	return s.Name
}

// displayPath mirrors displayPath in sessions.ts ("~" for the home directory).
func displayPath(cwd, home string) string {
	if cwd == "" {
		return ""
	}
	h := home
	if len(h) > 1 {
		h = strings.TrimRight(h, "/\\")
	}
	if h == "" || h == "/" {
		return cwd
	}
	if cwd == h {
		return "~"
	}
	if strings.HasPrefix(cwd, h+"/") || strings.HasPrefix(cwd, h+"\\") {
		return "~" + cwd[len(h):]
	}
	return cwd
}

// Watcher turns Claude "waiting" transitions on any host into push payloads,
// independent of any browser connection.
type Watcher struct {
	HM     session.HostManager
	Notify func(PushPayload) // called from the watcher goroutine; may block briefly
	Now    func() time.Time

	mu      sync.Mutex
	hosts   []session.Host
	hostsOK bool
	pending map[string][]session.Session
	order   []string
	wake    chan struct{}

	// owned by the run goroutine
	subs map[string]*watchSub
	prev map[string][]session.Session
	last map[string]time.Time
}

type watchSub struct {
	b     session.Backend
	unsub func()
}

// NewWatcher returns a Watcher; call Run to start it.
func NewWatcher(hm session.HostManager, notify func(PushPayload)) *Watcher {
	return &Watcher{
		HM: hm, Notify: notify, Now: time.Now,
		pending: map[string][]session.Session{}, wake: make(chan struct{}, 1),
		subs: map[string]*watchSub{}, prev: map[string][]session.Session{}, last: map[string]time.Time{},
	}
}

func (w *Watcher) poke() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Run blocks until ctx is done.
func (w *Watcher) Run(ctx context.Context) {
	unsub := w.HM.Subscribe(func(hosts []session.Host) {
		w.mu.Lock()
		w.hosts, w.hostsOK = hosts, true
		w.mu.Unlock()
		w.poke()
	})
	defer func() {
		unsub()
		for _, s := range w.subs {
			s.unsub()
		}
	}()
	for {
		w.step()
		select {
		case <-ctx.Done():
			return
		case <-w.wake:
		}
	}
}

// step reconciles subscriptions with the host manager's backends, then
// handles the session lists recorded since the last step.
func (w *Watcher) step() {
	want := map[string]session.Backend{}
	for _, b := range w.HM.Backends() {
		want[b.ID()] = b
	}
	for id, s := range w.subs {
		if b, ok := want[id]; !ok || b != s.b {
			s.unsub()
			delete(w.subs, id)
			delete(w.prev, id) // a re-added host starts from a fresh baseline
			w.mu.Lock()
			delete(w.pending, id)
			w.mu.Unlock()
		}
	}
	for id, b := range want {
		if _, ok := w.subs[id]; ok {
			continue
		}
		ws := &watchSub{b: b}
		w.subs[id] = ws
		// Subscribe calls back immediately; the callback only records.
		ws.unsub = b.Subscribe(func(list []session.Session) {
			w.mu.Lock()
			if _, queued := w.pending[id]; !queued {
				w.order = append(w.order, id)
			}
			w.pending[id] = list
			w.mu.Unlock()
			w.poke()
		})
	}
	w.mu.Lock()
	order, pending := w.order, w.pending
	w.order, w.pending = nil, map[string][]session.Session{}
	hosts := w.hosts
	w.mu.Unlock()
	for _, id := range order {
		if _, ok := w.subs[id]; !ok {
			continue // removed since the list was recorded
		}
		w.handle(id, pending[id], hosts)
	}
}

// handle processes one host's new list.
func (w *Watcher) handle(host string, list []session.Session, hosts []session.Host) {
	prev, have := w.prev[host]
	w.prev[host] = list
	fresh := newlyWaiting(prev, have, list)
	if len(fresh) == 0 {
		return
	}
	name, home := host, ""
	for _, h := range hosts {
		if h.ID == host {
			if h.Name != "" {
				name = h.Name
			}
			home = h.Home
		}
	}
	now := w.Now()
	for _, s := range fresh {
		key := host + "/" + s.ID
		if t, ok := w.last[key]; ok && now.Sub(t) < notifyCooldown {
			continue
		}
		w.last[key] = now
		w.Notify(PushPayload{
			Title:   sessionLabel(s) + " needs you",
			Body:    name + " · " + displayPath(s.Cwd, home),
			Tag:     key,
			Host:    host,
			Session: s.ID,
		})
	}
	for k, t := range w.last { // forget expired entries
		if now.Sub(t) >= notifyCooldown {
			delete(w.last, k)
		}
	}
}

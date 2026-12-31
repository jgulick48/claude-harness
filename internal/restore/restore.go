// Package restore remembers each host's managed tmux sessions and, when a host
// has rebooted (its boot id changed), recreates the ones that are gone, so a
// reboot costs the user nothing but the running processes.
//
// A Keeper follows the host manager (which hosts exist, which are connected)
// and every backend's session list, and keeps a registry of the managed
// sessions persisted as JSON. See docs/CORE_PROTOCOL.md §5.6.
package restore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/jgulick48/claude-harness/internal/session"
)

// Defaults for Options.
const (
	DefaultGrace = 60 * time.Second
	DefaultTick  = 15 * time.Second
)

const (
	fileVersion  = 1
	saveDelay    = 300 * time.Millisecond
	probeTimeout = 30 * time.Second
	createTimout = 90 * time.Second
)

// Options configures New.
type Options struct {
	Path   string // registry file (required)
	HM     session.HostManager
	Logger *slog.Logger
	Now    func() time.Time // default time.Now
	// Grace is how long a session may be missing from its host's list, while
	// the host stays connected, before it is forgotten. Default 60s.
	Grace time.Duration
	// Tick is the housekeeping interval (grace expiry, retrying hosts whose
	// boot id could not be read). Default 15s.
	Tick time.Duration
}

// RestoredSession is a session that was recreated.
type RestoredSession struct {
	Name  string `json:"name"` // tmux session name of the new session
	Label string `json:"label"`
}

// FailedSession is a session that could not be recreated.
type FailedSession struct {
	Label string `json:"label"`
	Error string `json:"error"`
}

// Report is the outcome of restoring one host's sessions after a reboot.
type Report struct {
	Host     string            `json:"host"`
	Restored []RestoredSession `json:"restored"`
	Failed   []FailedSession   `json:"failed"`
}

type entry struct {
	Name            string `json:"name"`
	HarnessName     string `json:"harnessName"`
	Color           string `json:"color"`
	Dir             string `json:"dir"`
	RunAs           string `json:"runAs"`
	Claude          bool   `json:"claude"`
	ClaudeSessionID string `json:"claudeSessionId"`
	Created         int64  `json:"created"`
	MissingSince    int64  `json:"missingSince,omitempty"`
	MissingEpoch    int    `json:"missingEpoch"`
	// ClaudeEndedAt (unix seconds) is set when Claude stopped running in a
	// session that still exists. Like MissingSince, the change only sticks
	// after the grace period on the same connection: during a shutdown Claude
	// can be killed a moment before tmux, and the session must still come
	// back with Claude.
	ClaudeEndedAt    int64 `json:"claudeEndedAt,omitempty"`
	ClaudeEndedEpoch int   `json:"claudeEndedEpoch,omitempty"`
}

type hostEntry struct {
	BootID      string  `json:"bootId"`
	AutoRestore *bool   `json:"autoRestore,omitempty"` // nil = on
	Sessions    []entry `json:"sessions"`
}

func (h *hostEntry) autoRestore() bool { return h.AutoRestore == nil || *h.AutoRestore }

type fileFormat struct {
	Version int                   `json:"version"`
	Hosts   map[string]*hostEntry `json:"hosts"`
}

// hostState is the runtime (unpersisted) state of one host.
type hostState struct {
	connected   bool
	epoch       int // incremented on every transition into connected
	backend     session.Backend
	unsub       func()
	reconciled  bool // reconcile done for the current epoch: lists are applied
	reconciling bool
}

// Keeper keeps the registry. Create with New, then Start.
type Keeper struct {
	path  string
	hm    session.HostManager
	log   *slog.Logger
	now   func() time.Time
	grace time.Duration
	tick  time.Duration

	ctx    context.Context
	cancel context.CancelFunc
	wake   chan struct{}
	saveCh chan struct{}
	wg     sync.WaitGroup

	saveMu sync.Mutex // serializes file writes

	mu      sync.Mutex
	reg     map[string]*hostEntry
	hs      map[string]*hostState
	dirty   bool
	subs    map[int]func(Report)
	nextSub int
	started bool
	closed  bool
	unsubHM func()
}

// New loads the registry at opts.Path. A missing file starts empty; an
// unreadable or newer-version one is moved to <path>.corrupt and ignored.
func New(opts Options) (*Keeper, error) {
	if opts.Path == "" {
		return nil, errors.New("restore: Path is required")
	}
	if opts.HM == nil {
		return nil, errors.New("restore: HM is required")
	}
	k := &Keeper{
		path: opts.Path, hm: opts.HM, log: opts.Logger, now: opts.Now,
		grace: opts.Grace, tick: opts.Tick,
		wake: make(chan struct{}, 1), saveCh: make(chan struct{}, 1),
		reg: map[string]*hostEntry{}, hs: map[string]*hostState{}, subs: map[int]func(Report){},
	}
	if k.log == nil {
		k.log = slog.New(slog.DiscardHandler)
	}
	if k.now == nil {
		k.now = time.Now
	}
	if k.grace <= 0 {
		k.grace = DefaultGrace
	}
	if k.tick <= 0 {
		k.tick = DefaultTick
	}
	k.ctx, k.cancel = context.WithCancel(context.Background())

	data, err := os.ReadFile(k.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		var f fileFormat
		if err := json.Unmarshal(data, &f); err != nil || f.Version != fileVersion {
			if err == nil {
				err = fmt.Errorf("unsupported version %d", f.Version)
			}
			k.log.Error("sessions registry is unusable; starting empty", "path", k.path, "err", err)
			if err := os.Rename(k.path, k.path+".corrupt"); err != nil {
				k.log.Error("moving the sessions registry aside failed", "err", err)
			}
		} else {
			for id, h := range f.Hosts {
				if h != nil {
					k.reg[id] = h
				}
			}
		}
	}
	return k, nil
}

// Start begins following the host manager. It returns immediately.
func (k *Keeper) Start() {
	k.mu.Lock()
	if k.started || k.closed {
		k.mu.Unlock()
		return
	}
	k.started = true
	k.mu.Unlock()
	k.wg.Add(2)
	go k.loop()
	go k.saver()
	unsub := k.hm.Subscribe(k.onHosts)
	k.mu.Lock()
	if k.closed {
		k.mu.Unlock()
		unsub()
		return
	}
	k.unsubHM = unsub
	k.mu.Unlock()
}

// Close stops the keeper and flushes the registry.
func (k *Keeper) Close() error {
	k.mu.Lock()
	if k.closed {
		k.mu.Unlock()
		return nil
	}
	k.closed = true
	unsubHM := k.unsubHM
	var unsubs []func()
	for _, h := range k.hs {
		if h.unsub != nil {
			unsubs = append(unsubs, h.unsub)
		}
	}
	k.mu.Unlock()
	k.cancel()
	if unsubHM != nil {
		unsubHM()
	}
	for _, u := range unsubs {
		u()
	}
	k.wg.Wait()
	return k.flush()
}

func (k *Keeper) poke() {
	select {
	case k.wake <- struct{}{}:
	default:
	}
}

// markDirty records that the registry changed. Caller holds k.mu.
func (k *Keeper) markDirtyLocked() {
	k.dirty = true
	select {
	case k.saveCh <- struct{}{}:
	default:
	}
}

func (k *Keeper) saver() {
	defer k.wg.Done()
	for {
		select {
		case <-k.ctx.Done():
			return
		case <-k.saveCh:
		}
		select {
		case <-k.ctx.Done():
			return
		case <-time.After(saveDelay):
		}
		if err := k.flush(); err != nil {
			k.log.Error("saving sessions registry failed", "path", k.path, "err", err)
		}
	}
}

// flush writes the registry if it changed since the last write.
func (k *Keeper) flush() error {
	k.saveMu.Lock()
	defer k.saveMu.Unlock()
	k.mu.Lock()
	if !k.dirty {
		k.mu.Unlock()
		return nil
	}
	k.dirty = false
	data, err := json.MarshalIndent(fileFormat{Version: fileVersion, Hosts: k.reg}, "", "  ")
	k.mu.Unlock()
	if err == nil {
		err = writeAtomic(k.path, data)
	}
	if err != nil {
		k.mu.Lock()
		k.dirty = true
		k.mu.Unlock()
	}
	return err
}

func writeAtomic(p string, data []byte) error {
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".sessions-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p)
}

// entryLocked returns host's registry entry, creating it. Caller holds k.mu.
func (k *Keeper) entryLocked(host string) *hostEntry {
	h := k.reg[host]
	if h == nil {
		h = &hostEntry{}
		k.reg[host] = h
	}
	return h
}

// AutoRestore reports whether host's sessions are restored after a reboot
// (the default).
func (k *Keeper) AutoRestore(host string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	h := k.reg[host]
	return h == nil || h.autoRestore()
}

// SetAutoRestore turns restoring on or off for host. An unknown host wraps
// session.ErrNotFound.
func (k *Keeper) SetAutoRestore(host string, on bool) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, ok := k.hs[host]; !ok {
		if _, ok := k.reg[host]; !ok {
			return fmt.Errorf("%w: unknown host: %s", session.ErrNotFound, host)
		}
	}
	h := k.entryLocked(host)
	if h.autoRestore() == on {
		return nil
	}
	if on {
		h.AutoRestore = nil
	} else {
		off := false
		h.AutoRestore = &off
	}
	k.markDirtyLocked()
	return nil
}

// Forget drops one session from the registry (it was ended on purpose).
func (k *Keeper) Forget(host, name string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	h := k.reg[host]
	if h == nil {
		return
	}
	for i, e := range h.Sessions {
		if e.Name == name {
			h.Sessions = append(h.Sessions[:i:i], h.Sessions[i+1:]...)
			k.markDirtyLocked()
			return
		}
	}
}

// Subscribe calls fn after each restore that recreated or failed to recreate
// sessions. fn runs on a keeper goroutine; it must not block for long.
func (k *Keeper) Subscribe(fn func(Report)) (unsubscribe func()) {
	k.mu.Lock()
	n := k.nextSub
	k.nextSub++
	k.subs[n] = fn
	k.mu.Unlock()
	return func() {
		k.mu.Lock()
		delete(k.subs, n)
		k.mu.Unlock()
	}
}

func (k *Keeper) publish(r Report) {
	k.mu.Lock()
	fns := make([]func(Report), 0, len(k.subs))
	for _, fn := range k.subs {
		fns = append(fns, fn)
	}
	k.mu.Unlock()
	for _, fn := range fns {
		fn(r)
	}
}

// onHosts is the host manager callback: it only records state transitions.
func (k *Keeper) onHosts(hosts []session.Host) {
	k.mu.Lock()
	if k.closed {
		k.mu.Unlock()
		return
	}
	present := map[string]bool{}
	for _, h := range hosts {
		present[h.ID] = true
		st := k.hs[h.ID]
		if st == nil {
			st = &hostState{}
			k.hs[h.ID] = st
		}
		if h.State == session.HostConnected {
			if !st.connected {
				st.connected = true
				st.epoch++
				st.reconciled = false
			}
		} else {
			st.connected = false
		}
	}
	var unsubs []func()
	for id, st := range k.hs {
		if present[id] {
			continue
		}
		// A host seen before and now gone was removed: forget everything.
		if st.unsub != nil {
			unsubs = append(unsubs, st.unsub)
		}
		delete(k.hs, id)
		if _, ok := k.reg[id]; ok {
			delete(k.reg, id)
			k.markDirtyLocked()
		}
	}
	k.mu.Unlock()
	// The host manager may be holding locks; unsubscribe off its goroutine.
	if len(unsubs) > 0 {
		go func() {
			for _, u := range unsubs {
				u()
			}
		}()
	}
	k.poke()
}

func (k *Keeper) loop() {
	defer k.wg.Done()
	t := time.NewTicker(k.tick)
	defer t.Stop()
	for {
		k.process()
		select {
		case <-k.ctx.Done():
			return
		case <-k.wake:
		case <-t.C:
		}
	}
}

// process subscribes to new backends, starts reconciles and expires entries.
func (k *Keeper) process() {
	k.mu.Lock()
	ids := make([]string, 0, len(k.hs))
	for id := range k.hs {
		ids = append(ids, id)
	}
	k.mu.Unlock()

	for _, id := range ids {
		b, ok := k.hm.Backend(id)
		if !ok {
			continue
		}
		k.mu.Lock()
		st := k.hs[id]
		if st == nil || k.closed || st.backend == b {
			k.mu.Unlock()
			continue
		}
		k.mu.Unlock()
		// Subscribe calls back immediately; the callback takes k.mu.
		unsub := b.Subscribe(func(list []session.Session) { k.onList(id, b, list) })
		k.mu.Lock()
		st = k.hs[id]
		if st == nil || k.closed {
			k.mu.Unlock()
			unsub()
			continue
		}
		old := st.unsub
		if st.backend != nil {
			st.reconciled = false // a different backend: start over
		}
		st.backend, st.unsub = b, unsub
		k.mu.Unlock()
		if old != nil {
			old()
		}
	}

	now := k.now().Unix()
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return
	}
	for id, st := range k.hs {
		if !st.connected || st.backend == nil {
			continue
		}
		if !st.reconciled && !st.reconciling {
			st.reconciling = true
			k.wg.Add(1)
			go k.reconcile(id, st, st.epoch, st.backend)
			continue
		}
		if !st.reconciled {
			continue
		}
		h := k.reg[id]
		if h == nil {
			continue
		}
		kept := h.Sessions[:0:0]
		edited := false
		for _, e := range h.Sessions {
			if e.MissingSince > 0 && e.MissingEpoch == st.epoch && now-e.MissingSince >= int64(k.grace/time.Second) {
				k.log.Info("forgetting session that ended", "host", id, "session", e.Name)
				continue
			}
			claudeEnded := false
			if e.ClaudeEndedAt > 0 && e.ClaudeEndedEpoch == st.epoch && now-e.ClaudeEndedAt >= int64(k.grace/time.Second) {
				e.Claude, e.ClaudeSessionID, e.ClaudeEndedAt, e.ClaudeEndedEpoch = false, "", 0, 0
				claudeEnded = true
			}
			kept = append(kept, e)
			edited = edited || claudeEnded
		}
		if edited || len(kept) != len(h.Sessions) {
			h.Sessions = kept
			k.markDirtyLocked()
		}
	}
}

func toEntry(s session.Session) entry {
	e := entry{
		Name: s.Name, HarnessName: s.HarnessName, Color: s.Color, RunAs: s.RunAs,
		Claude: s.ClaudeStatus != "", ClaudeSessionID: s.ClaudeSessionID, Created: s.Created,
	}
	if s.RunAs != "" {
		e.Dir = s.StartDir
		if e.Dir == "" {
			e.Dir = "~"
		}
	} else {
		e.Dir = s.Cwd
		if e.Dir == "" {
			e.Dir = s.StartDir
		}
	}
	return e
}

func managedEntries(list []session.Session) []entry {
	out := []entry{}
	for _, s := range list {
		if s.Managed {
			out = append(out, toEntry(s))
		}
	}
	return out
}

// onList applies a backend's session list to the registry.
func (k *Keeper) onList(id string, b session.Backend, list []session.Session) {
	k.mu.Lock()
	defer k.mu.Unlock()
	st := k.hs[id]
	if k.closed || st == nil || st.backend != b || !st.connected || !st.reconciled {
		return
	}
	h := k.entryLocked(id)
	now := k.now().Unix()
	present := map[string]bool{}
	changed := false
	for _, s := range list {
		if !s.Managed {
			continue
		}
		present[s.Name] = true
		ne := toEntry(s)
		found := false
		for i := range h.Sessions {
			if h.Sessions[i].Name != s.Name {
				continue
			}
			found = true
			old := h.Sessions[i]
			if ne.ClaudeSessionID == "" && ne.Claude {
				ne.ClaudeSessionID = old.ClaudeSessionID
			}
			if old.Claude && !ne.Claude {
				// Claude stopped: keep restoring it with Claude until the
				// grace period has passed on this connection (see entry).
				ne.Claude, ne.ClaudeSessionID = true, old.ClaudeSessionID
				ne.ClaudeEndedAt, ne.ClaudeEndedEpoch = old.ClaudeEndedAt, old.ClaudeEndedEpoch
				if ne.ClaudeEndedAt == 0 || ne.ClaudeEndedEpoch != st.epoch {
					ne.ClaudeEndedAt, ne.ClaudeEndedEpoch = now, st.epoch
				}
			}
			if h.Sessions[i] != ne {
				h.Sessions[i] = ne
				changed = true
			}
			break
		}
		if !found {
			h.Sessions = append(h.Sessions, ne)
			changed = true
		}
	}
	for i := range h.Sessions {
		e := &h.Sessions[i]
		if present[e.Name] || e.MissingSince > 0 && e.MissingEpoch == st.epoch {
			continue
		}
		e.MissingSince, e.MissingEpoch = now, st.epoch
		changed = true
	}
	if changed {
		k.markDirtyLocked()
	}
}

func label(e entry) string {
	if e.HarnessName != "" {
		return e.HarnessName
	}
	if e.Dir != "" {
		return path.Base(e.Dir)
	}
	return e.Name
}

// reconcile brings a freshly connected host's registry in line with the host
// and, after a reboot, restores the sessions that are gone.
func (k *Keeper) reconcile(id string, st *hostState, epoch int, b session.Backend) {
	defer k.wg.Done()
	finish := func() { // k.mu held
		st.reconciling = false
	}
	retry := func(why string, err error) {
		k.log.Debug("restore: host not ready; will retry", "host", id, "step", why, "err", err)
		k.mu.Lock()
		finish()
		k.mu.Unlock()
	}

	ctx, cancel := context.WithTimeout(k.ctx, probeTimeout)
	bid, unsupported := "", false
	if r, ok := b.(session.BootIDReader); ok {
		v, err := r.BootID(ctx)
		switch {
		case err == nil && v != "":
			bid = v
		case err == nil || errors.Is(err, session.ErrUnsupported):
			unsupported = true
		default:
			cancel()
			retry("boot id", err)
			return
		}
	} else {
		unsupported = true
	}
	list, err := b.List(ctx)
	cancel()
	if err != nil {
		retry("list", err)
		return
	}

	k.mu.Lock()
	if k.closed || k.hs[id] != st || st.epoch != epoch || !st.connected {
		finish()
		k.mu.Unlock()
		k.poke()
		return
	}
	he := k.entryLocked(id)
	cur := managedEntries(list)
	if unsupported || he.BootID == "" || he.BootID == bid || !he.autoRestore() {
		if !unsupported {
			he.BootID = bid
		}
		he.Sessions = cur
		st.reconciled = true
		finish()
		k.markDirtyLocked()
		k.mu.Unlock()
		return
	}

	// The host rebooted: recreate what is gone.
	names := map[string]bool{}
	for _, s := range list {
		names[s.Name] = true
	}
	var missing []entry
	for _, e := range he.Sessions {
		if !names[e.Name] {
			missing = append(missing, e)
		}
	}
	sort.SliceStable(missing, func(i, j int) bool { return missing[i].Created < missing[j].Created })
	k.mu.Unlock()

	rep := Report{Host: id, Restored: []RestoredSession{}, Failed: []FailedSession{}}
	var created []entry
	for _, e := range missing {
		if k.ctx.Err() != nil {
			break
		}
		cctx, ccancel := context.WithTimeout(k.ctx, createTimout)
		opts := session.CreateOptions{
			Dir: e.Dir, Name: e.HarnessName, Command: session.CommandShell, RunAs: e.RunAs, Color: e.Color,
		}
		if e.Claude {
			opts.Command = session.CommandClaude
			if session.ValidClaudeSessionID(e.ClaudeSessionID) {
				opts.ClaudeResume = e.ClaudeSessionID
			} else {
				opts.ClaudeContinue = true
			}
		}
		s, err := b.Create(cctx, opts)
		ccancel()
		if err != nil {
			k.log.Warn("restoring session failed", "host", id, "session", label(e), "err", err)
			rep.Failed = append(rep.Failed, FailedSession{Label: label(e), Error: err.Error()})
			continue
		}
		name := s.Name
		if name == "" {
			name = e.Name
		}
		rep.Restored = append(rep.Restored, RestoredSession{Name: name, Label: label(e)})
		ne := e
		ne.Name, ne.MissingSince, ne.MissingEpoch = name, 0, 0
		created = append(created, ne)
	}

	lctx, lcancel := context.WithTimeout(k.ctx, probeTimeout)
	list2, err := b.List(lctx)
	lcancel()

	k.mu.Lock()
	if k.closed {
		finish()
		k.mu.Unlock()
		return
	}
	if k.hs[id] == st {
		he := k.entryLocked(id)
		he.BootID = bid
		if err == nil {
			he.Sessions = managedEntries(list2)
		} else {
			// Keep what we know: the sessions that were there plus the new ones.
			he.Sessions = append(cur, created...)
		}
		k.markDirtyLocked()
		if st.epoch == epoch && st.connected {
			st.reconciled = true
		}
	}
	finish()
	k.mu.Unlock()
	k.poke()
	if len(rep.Restored)+len(rep.Failed) > 0 {
		k.log.Info("restored sessions after reboot", "host", id, "restored", len(rep.Restored), "failed", len(rep.Failed))
		k.publish(rep)
	}
}

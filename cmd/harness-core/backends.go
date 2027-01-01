package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/jgulick48/claude-harness/internal/api"
	"github.com/jgulick48/claude-harness/internal/hosts"
	"github.com/jgulick48/claude-harness/internal/recent"
	"github.com/jgulick48/claude-harness/internal/restore"
	"github.com/jgulick48/claude-harness/internal/session"
	"github.com/jgulick48/claude-harness/internal/session/tmuxbackend"
	"github.com/jgulick48/claude-harness/internal/sshconn"
	"github.com/jgulick48/claude-harness/internal/usagehist"
)

// newHostManager builds the host manager served by the API: the local
// machine's tmux plus the persisted SSH hosts.
//
// Environment overrides (mainly for tests and development):
//
//	HARNESS_TMUX_BIN     tmux binary (default "tmux" on PATH); local host only
//	HARNESS_TMUX_SOCKET  tmux socket name, passed as -L (default: tmux's default
//	                     server); applies to the local host and to SSH hosts
//	HARNESS_TMUX_CONFIG  tmux config file, passed as -f (e.g. /dev/null to skip
//	                     ~/.tmux.conf); applies to the local host and SSH hosts
//	HARNESS_SUDO         sudo command typed into run-as sessions (default "sudo"
//	                     on the session shell's PATH); local and SSH hosts
//	HARNESS_STATUS_DIR   directory for run-as sessions' Claude status files (default
//	                     /tmp/claude-harness-status-<uid>); tests point it at a temp dir
//	HARNESS_HOSTS_FILE   saved SSH hosts (default <user config dir>/claude-harness/hosts.json)
//	HARNESS_STATE_FILE   recent directories per host (default <user config dir>/claude-harness/state.json)
//	HARNESS_SESSIONS_FILE  managed sessions to restore after a host reboot (default <user config dir>/claude-harness/sessions.json);
//	                     session restore is off when HARNESS_TMUX_SOCKET is set without this
//	HARNESS_USAGE_HISTORY_DIR  cached usage history per host (default <user config dir>/claude-harness/usage-history)
//	HARNESS_SSH_CONFIG   ssh config file (default ~/.ssh/config)
//	HARNESS_KNOWN_HOSTS  known_hosts file (default ~/.ssh/known_hosts)
//
// The SSH agent comes from SSH_AUTH_SOCK (sshconn's default).
//
// If the hosts file can't be loaded (e.g. it is corrupt) the error is logged
// and the core runs with the local host only; the file is left untouched.
func newHostManager(logger *slog.Logger, getenv func(string) string) session.HostManager {
	hm, err := newHostManagerOpts(logger, getenv, true)
	if err != nil {
		panic(err) // unreachable: with the local host, errors fall back to localOnly
	}
	return hm
}

// newHostManagerOpts is newHostManager with the local host optional. Without
// it (serve mode) a hosts-file error is returned instead of falling back.
func newHostManagerOpts(logger *slog.Logger, getenv func(string) string, withLocal bool) (session.HostManager, error) {
	tmuxOpts := tmuxbackend.Options{
		Socket:    getenv("HARNESS_TMUX_SOCKET"),
		Config:    getenv("HARNESS_TMUX_CONFIG"),
		Sudo:      getenv("HARNESS_SUDO"),
		StatusDir: getenv("HARNESS_STATUS_DIR"),
	}
	localOpts := tmuxOpts
	localOpts.Bin = getenv("HARNESS_TMUX_BIN")
	localOpts.Logger = logger.With("host", "local")
	var local session.Backend
	if withLocal {
		local = tmuxbackend.NewLocal(localOpts)
	}

	sshTmux := tmuxOpts
	sshTmux.Logger = logger
	hm, err := hosts.New(hosts.Options{
		File:  getenv("HARNESS_HOSTS_FILE"),
		Local: local,
		SSH: sshconn.Options{
			ConfigFile:     getenv("HARNESS_SSH_CONFIG"),
			KnownHostsFile: getenv("HARNESS_KNOWN_HOSTS"),
			Logger:         logger,
		},
		TmuxOptions: sshTmux,
		Logger:      logger,
	})
	if err != nil {
		if !withLocal {
			return nil, err
		}
		logger.Error("SSH hosts unavailable; running with the local host only", "err", err)
		return localOnly{local}, nil
	}
	return hm, nil
}

// localOnly is the fallback HostManager when the hosts file can't be used.
type localOnly struct{ local session.Backend }

var errNoSSH = fmt.Errorf("%w: SSH hosts are unavailable (hosts file could not be loaded; see core log)", session.ErrUnavailable)

func (l localOnly) Backends() []session.Backend { return []session.Backend{l.local} }
func (l localOnly) Backend(id string) (session.Backend, bool) {
	return l.local, id == l.local.ID()
}
func (l localOnly) Add(context.Context, string, string) (session.Host, error) {
	return session.Host{}, errNoSSH
}
func (l localOnly) Remove(_ context.Context, id string) error {
	if id == l.local.ID() {
		return fmt.Errorf("%w: the local host can't be removed", session.ErrBadRequest)
	}
	return fmt.Errorf("%w: unknown host: %s", session.ErrNotFound, id)
}
func (l localOnly) Connect(context.Context, string) error              { return errNoSSH }
func (l localOnly) TrustHostKey(context.Context, string, string) error { return errNoSSH }
func (l localOnly) Subscribe(fn func([]session.Host)) func() {
	fn([]session.Host{l.local.Host(context.Background())})
	return func() {}
}
func (l localOnly) Close() error { return l.local.Close() }

// newRecentStore opens the recent-directories store (HARNESS_STATE_FILE, or the
// default path). If it can't be opened the error is logged and recording is
// disabled (nil).
func newRecentStore(logger *slog.Logger, getenv func(string) string) session.RecentDirs {
	st, err := recent.New(getenv("HARNESS_STATE_FILE"), logger)
	if err != nil {
		logger.Error("recent directories unavailable", "err", err)
		return nil
	}
	return st
}

// newUsageHistory opens the usage history store (HARNESS_USAGE_HISTORY_DIR, or
// the default directory). If it can't be set up the error is logged and
// usage.history answers with an empty history (nil).
func newUsageHistory(logger *slog.Logger, getenv func(string) string) api.UsageHistory {
	st, err := usagehist.New(getenv("HARNESS_USAGE_HISTORY_DIR"), logger)
	if err != nil {
		logger.Error("usage history unavailable", "err", err)
		return nil
	}
	return st
}

// newKeeper starts the session keeper that restores sessions after a host
// reboot (HARNESS_SESSIONS_FILE, or the default path). It returns nil, and
// restore is off, when the registry can't be opened or when the core runs on a
// private tmux socket (HARNESS_TMUX_SOCKET) without its own registry file, so a
// dev or test core never touches the user's real registry or recreates
// sessions. The caller closes a non-nil keeper before the host manager.
func newKeeper(logger *slog.Logger, getenv func(string) string, hm session.HostManager) *restore.Keeper {
	path := getenv("HARNESS_SESSIONS_FILE")
	if path == "" {
		if getenv("HARNESS_TMUX_SOCKET") != "" {
			logger.Info("session restore is off: HARNESS_TMUX_SOCKET is set without HARNESS_SESSIONS_FILE")
			return nil
		}
		dir, err := os.UserConfigDir()
		if err != nil {
			logger.Error("session restore unavailable", "err", err)
			return nil
		}
		path = filepath.Join(dir, "claude-harness", "sessions.json")
	}
	k, err := restore.New(restore.Options{Path: path, HM: hm, Logger: logger.With("component", "restore")})
	if err != nil {
		logger.Error("session restore unavailable", "err", err)
		return nil
	}
	k.Start()
	return k
}

// apiOptions returns the API options shared by both modes: usage history and,
// when there is a keeper, session restore.
func apiOptions(logger *slog.Logger, getenv func(string) string, k *restore.Keeper) []api.Option {
	opts := []api.Option{api.WithUsageHistory(newUsageHistory(logger, getenv))}
	if k != nil {
		opts = append(opts, api.WithRestorer(k))
	}
	return opts
}

// closeKeeper flushes and stops k (nil is fine). It runs before the host
// manager closes so the keeper's last writes see live backends.
func closeKeeper(k *restore.Keeper) {
	if k != nil {
		_ = k.Close()
	}
}

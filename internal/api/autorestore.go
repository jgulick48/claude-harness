package api

import (
	"encoding/json"
	"fmt"

	"github.com/jgulick48/claude-harness/internal/session"
)

// handleAutoRestore serves hosts.getAutoRestore and hosts.setAutoRestore.
func (cn *conn) handleAutoRestore(method string, p *params) (any, error) {
	if err := need("host", p.Host); err != nil {
		return nil, err
	}
	var enabled bool
	if method == "hosts.setAutoRestore" {
		if len(p.Enabled) == 0 || json.Unmarshal(p.Enabled, &enabled) != nil {
			return nil, badReq("enabled must be a boolean")
		}
	}
	r := cn.s.restr
	if r == nil {
		return nil, fmt.Errorf("%w: session restore is not available", session.ErrUnavailable)
	}
	if _, ok := cn.s.hm.Backend(p.Host); !ok {
		return nil, notFound("unknown host: " + p.Host)
	}
	if method == "hosts.getAutoRestore" {
		return map[string]any{"enabled": r.AutoRestore(p.Host)}, nil
	}
	if err := r.SetAutoRestore(p.Host, enabled); err != nil {
		return nil, err
	}
	return map[string]any{}, nil
}

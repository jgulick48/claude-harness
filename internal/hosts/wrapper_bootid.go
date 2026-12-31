package hosts

import (
	"context"
	"fmt"

	"github.com/jgulick48/claude-harness/internal/session"
)

var _ session.BootIDReader = (*sshHost)(nil)

// BootID delegates to the current inner backend. A host that is not connected
// is ErrUnavailable; an inner backend that can't read it is ErrUnsupported.
func (h *sshHost) BootID(ctx context.Context) (string, error) {
	b, err := h.current()
	if err != nil {
		return "", err
	}
	r, ok := b.(session.BootIDReader)
	if !ok {
		return "", fmt.Errorf("%w: host %s cannot report its boot id", session.ErrUnsupported, h.id)
	}
	return r.BootID(ctx)
}

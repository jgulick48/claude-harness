package tmuxbackend

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jgulick48/claude-harness/internal/session"
	"github.com/jgulick48/claude-harness/internal/tmux"
)

var _ session.BootIDReader = (*Backend)(nil)

// bootIDScript prints the host's boot id: Linux's random boot_id, else
// macOS's kern.boottime.
const bootIDScript = `cat /proc/sys/kernel/random/boot_id 2>/dev/null || sysctl -n kern.boottime 2>/dev/null`

// BootID implements session.BootIDReader.
func (b *Backend) BootID(ctx context.Context) (string, error) {
	if err := b.gate(); err != nil {
		return "", err
	}
	sh, ok := b.ops.(shellOps)
	if !ok {
		return "", fmt.Errorf("%w: host cannot report its boot id", session.ErrUnsupported)
	}
	out, err := sh.shell(ctx, bootIDScript)
	if err != nil {
		var te *tmux.Error
		if errors.As(err, &te) {
			// Both commands failed: an OS we can't identify the boot of.
			return "", fmt.Errorf("%w: host cannot report its boot id", session.ErrUnsupported)
		}
		return "", b.mapError(err, "")
	}
	id := strings.TrimSpace(string(out))
	if id == "" {
		return "", fmt.Errorf("%w: host cannot report its boot id", session.ErrUnsupported)
	}
	return id, nil
}

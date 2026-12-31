package hosts

import (
	"context"
	"errors"
	"testing"

	"github.com/jgulick48/claude-harness/internal/session"
)

type bootInner struct{ stubInner }

func (bootInner) BootID(context.Context) (string, error) { return "boot-1", nil }

func TestSSHHostDelegatesBootID(t *testing.T) {
	var b session.Backend = newSSHHost(nil, "devbox", "devbox", "devbox")
	if _, ok := b.(session.BootIDReader); !ok {
		t.Fatal("sshHost is not a session.BootIDReader")
	}
	h := newSSHHost(nil, "devbox", "devbox", "devbox")
	ctx := context.Background()
	if _, err := h.BootID(ctx); !errors.Is(err, session.ErrUnavailable) {
		t.Fatalf("disconnected: %v", err)
	}
	h.state = session.HostConnected
	h.inner = stubInner{}
	if _, err := h.BootID(ctx); !errors.Is(err, session.ErrUnsupported) {
		t.Fatalf("inner without capability: %v", err)
	}
	h.inner = bootInner{}
	if id, err := h.BootID(ctx); err != nil || id != "boot-1" {
		t.Fatalf("delegation: %q %v", id, err)
	}
}

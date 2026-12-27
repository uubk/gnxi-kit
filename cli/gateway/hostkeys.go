package gateway

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"

	"github.com/uubk/gnxi-kit/v2/store"
)

// hostKeyPrefix starts the name of the host key a switch presented first,
// as the settings hold it: host-key.<target>.
const hostKeyPrefix = "host-key."

// hostKeys are the host keys kept of the switches, by target, which the
// status model tells; nil holds none.
type hostKeys struct {
	mu   sync.Mutex
	keys map[string]string
}

func (h *hostKeys) set(name string, key ssh.PublicKey) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.keys[name] = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
}

func (h *hostKeys) get(name string) string {
	if h == nil {
		return ""
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.keys[name]
}

// writtenPrefix starts the name of what the switch printed for the
// secrets the gateway wrote (device.Written), as the settings hold it:
// written.<target>.
const writtenPrefix = "written."

// keptWritten keeps device.Written of one target in the settings.
type keptWritten struct {
	settings store.Store
	name     string
}

func (k keptWritten) Load(ctx context.Context) ([]byte, error) {
	return k.settings.Load(ctx, writtenPrefix+k.name)
}

func (k keptWritten) Save(ctx context.Context, data []byte) error {
	return k.settings.Save(ctx, map[string][]byte{writtenPrefix + k.name: data})
}

// forget removes the keys of names, and what their switches printed of the
// secrets written, from the settings and from h.
func (h *hostKeys) forget(ctx context.Context, settings store.Store, names []string) error {
	if h == nil {
		return nil
	}
	removed := map[string][]byte{}
	h.mu.Lock()
	for _, n := range names {
		delete(h.keys, n)
		removed[hostKeyPrefix+n] = nil
		removed[writtenPrefix+n] = nil
	}
	h.mu.Unlock()
	if len(removed) == 0 {
		return nil
	}
	return settings.Save(ctx, removed)
}

// keptKey keeps the host key of one target in the settings.
type keptKey struct {
	settings store.Store
	name     string
	seen     *hostKeys
	fresh    bool
}

func (k keptKey) Kept(ctx context.Context) (ssh.PublicKey, error) {
	if k.fresh {
		return nil, nil
	}
	raw, err := k.settings.Load(ctx, hostKeyPrefix+k.name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s%s: %w", hostKeyPrefix, k.name, err)
	}
	key, _, _, _, err := ssh.ParseAuthorizedKey(raw)
	if err != nil {
		return nil, fmt.Errorf("%s%s: %w", hostKeyPrefix, k.name, err)
	}
	k.seen.set(k.name, key)
	return key, nil
}

func (k keptKey) Keep(ctx context.Context, key ssh.PublicKey) error {
	if err := k.settings.Save(ctx, map[string][]byte{hostKeyPrefix + k.name: ssh.MarshalAuthorizedKey(key)}); err != nil {
		return fmt.Errorf("%s%s: %w", hostKeyPrefix, k.name, err)
	}
	k.seen.set(k.name, key)
	return nil
}

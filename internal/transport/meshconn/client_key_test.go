package meshconn

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestClientKeyIsNotReplacedWhenItCannotBeRead(t *testing.T) {
	dir := t.TempDir()
	first, err := LoadOrCreateClientIrohSecretKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, ClientIrohSecretKeyFile)
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(path); err == nil {
		t.Skip("this user reads files without permission")
	}
	if got, err := LoadOrCreateClientIrohSecretKey(dir); err == nil {
		t.Fatalf("a locked key must be an error, got a key (same as before: %v)", got == first)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadOrCreateClientIrohSecretKey(dir); err != nil || got != first {
		t.Fatalf("the unlocked key must be the one from before: same=%v err=%v", got == first, err)
	}
}

func TestClientEndpointNeedsTheDeviceKey(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	o := &clientLinkOwner{
		cfg:     clientLinkConfig{disableDiscovery: true, disableDefaultRelays: true},
		devices: map[string]Device{}, pinned: map[string]bool{}, refs: map[string]int{}, swapped: make(chan struct{}),
	}
	if _, err := o.manager(ctx); !errors.Is(err, errNoDeviceKey) {
		t.Fatalf("an endpoint without a key must not start, got %v", err)
	}
	key := strings.Repeat("ab", 32)
	o.update(func(c *clientLinkConfig) { c.secretHex = key })
	if _, err := o.manager(ctx); err != nil {
		t.Fatalf("the endpoint must start once the key is known: %v", err)
	}
	o.mu.Lock()
	ep, mgr := o.takeLocked()
	o.mu.Unlock()
	closeClientLinks(ep, mgr)
}

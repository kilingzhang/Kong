package gateway

import (
	"strings"
	"sync"

	"kong/internal/transport/meshconn"
)

var clientIrohKeyOnce sync.Once

// EnsureClientIrohIdentity loads or creates this app's device key in
// stateDir, once per process, and hands it to the app's link owner.
func EnsureClientIrohIdentity(stateDir string) {
	clientIrohKeyOnce.Do(func() {
		dir := strings.TrimSpace(stateDir)
		if dir == "" {
			return
		}
		if secretHex, err := meshconn.LoadOrCreateClientIrohSecretKey(dir); err == nil && secretHex != "" {
			meshconn.SetClientLinkKey(secretHex)
		}
	})
}

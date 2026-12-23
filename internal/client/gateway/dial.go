package gateway

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"kong/internal/transport/meshconn"
)

var (
	clientIrohKeyMu sync.Mutex
	clientDeviceKey atomic.Value // string
)

// EnsureClientIrohIdentity loads or creates this app's device key in
// stateDir and hands it to the app's link owner. The first key loaded stays
// for the life of the process; a failed load is tried again by the next call.
func EnsureClientIrohIdentity(stateDir string) {
	clientIrohKeyMu.Lock()
	defer clientIrohKeyMu.Unlock()
	dir := strings.TrimSpace(stateDir)
	if dir == "" || ClientDeviceKey() != "" {
		return
	}
	secretHex, err := meshconn.LoadOrCreateClientIrohSecretKey(dir)
	if err != nil {
		log.Printf("device key: %v", err)
		return
	}
	meshconn.SetClientLinkKey(secretHex)
	clientDeviceKey.Store(kongproto.DeviceKeyFromSecretHex(secretHex))
}

// ClientDataLocked reports whether the system still keeps this device's Kong
// files locked. An iPhone or iPad does so from a restart until it is first
// unlocked, and iOS may start Kong in the background meanwhile. The files are
// there, but reading them fails, and what the app would do without them (a
// new key, no computers, default settings) must not replace them.
func ClientDataLocked() bool {
	return !isDesktopOS() && clientFilesLocked(ClientDataDir())
}

func clientFilesLocked(dir string) bool {
	if dir == "" {
		return false
	}
	for _, name := range []string{meshconn.ClientIrohSecretKeyFile, BootstrapGatewaysFileName, ClientPreferencesFileName} {
		if _, err := os.ReadFile(filepath.Join(dir, name)); errors.Is(err, os.ErrPermission) {
			return true
		}
	}
	return false
}

// ClientDeviceKey is this app's device key; on a phone it is the phone's key
// among the user's devices. It is "" until EnsureClientIrohIdentity ran.
func ClientDeviceKey() string {
	key, _ := clientDeviceKey.Load().(string)
	return key
}

// ClientNodeCard is the card a phone introduces itself with: its device key,
// its name and its kind. Nothing dials a phone, so it names no road.
func ClientNodeCard(name string) (kongproto.NodeCard, bool) {
	key := ClientDeviceKey()
	if !kongproto.IsIrohEndpointID(key) {
		return kongproto.NodeCard{}, false
	}
	return kongproto.NodeCard{
		Version:  kongproto.NodeCardVersion,
		HostID:   "hostid:" + key[:32],
		Label:    pathfmt.DisplayHostLabel(name),
		Platform: runtime.GOOS,
		Channels: kongproto.NodeChannelManifest{P2P: kongproto.P2PChannelInfo{EndpointID: key}},
	}.Normalized(), true
}

package gateway

import (
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"kong/internal/transport/meshconn"
)

var (
	clientIrohKeyOnce sync.Once
	clientDeviceKey   atomic.Value // string
)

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
			clientDeviceKey.Store(kongproto.DeviceKeyFromSecretHex(secretHex))
		}
	})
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

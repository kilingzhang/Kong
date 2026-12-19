//go:build !ios && !android

package kongd

import (
	"os"
	"testing"

	"kong/internal/kongproto"
)

// localTestPrincipal is the user at this computer, on the local socket.
func localTestPrincipal() kongproto.Principal {
	uid := os.Getuid()
	return kongproto.Principal{Kind: "peer", Transport: "unix", UID: &uid}
}

// deviceTestPrincipal is a request from one of the user's devices, as the
// link names it once the key is found in the list.
func deviceTestPrincipal(key string) kongproto.Principal {
	return kongproto.Principal{
		Kind:       kongproto.PrincipalKindExternal,
		Admission:  kongproto.AdmissionDevice,
		DeviceKey:  key,
		Transport:  "link",
		Path:       "lan",
		RemoteAddr: "p2p://" + key,
	}
}

// makeTestDevices makes every server one of the others' devices, as a code
// join does.
func makeTestDevices(t *testing.T, servers ...*Server) {
	t.Helper()
	for _, s := range servers {
		for _, other := range servers {
			if s == other {
				continue
			}
			key := other.selfDeviceKey()
			if key == "" {
				t.Fatal("test server has no device key")
			}
			s.devicesList().add(key, other.hostID, selfDeviceKind(), kongproto.DeviceAddedNearby)
		}
	}
}

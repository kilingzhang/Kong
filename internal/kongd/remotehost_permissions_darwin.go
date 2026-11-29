//go:build darwin && !ios && !android

package kongd

import (
	"context"
	"errors"
	"os"

	"github.com/egoist/mygo/plugins/permissionflow"
	"kong/internal/kongrpc"
)

// remoteHostDefaultPermissions is the only permission owner: the Kong Server
// process. Every check, request and guide goes through permissionflow.
type remoteHostPermissions struct{}

func remoteHostDefaultPermissions() kongrpc.RemoteHostPermissionChecker {
	return remoteHostPermissions{}
}

func remoteHostPermissionflow(p kongrpc.RemoteHostPermission) permissionflow.Permission {
	if p == kongrpc.RemoteHostPermissionScreenRecording {
		return permissionflow.ScreenRecording
	}
	return permissionflow.Accessibility
}

func remoteHostPermissionFlowState(st permissionflow.Status) kongrpc.RemoteHostPermissionState {
	switch st {
	case permissionflow.Granted:
		return kongrpc.RemoteHostPermissionGranted
	case permissionflow.Denied, permissionflow.NotDetermined:
		return kongrpc.RemoteHostPermissionDenied
	default:
		return kongrpc.RemoteHostPermissionUnknown
	}
}

func (remoteHostPermissions) Check(p kongrpc.RemoteHostPermission) (kongrpc.RemoteHostPermissionState, error) {
	st, err := permissionflow.Check(remoteHostPermissionflow(p))
	if errors.Is(err, errors.ErrUnsupported) {
		return kongrpc.RemoteHostPermissionUnsupported, nil
	}
	if err != nil {
		return kongrpc.RemoteHostPermissionUnknown, err
	}
	return remoteHostPermissionFlowState(st), nil
}

func (remoteHostPermissions) Request(ctx context.Context, p kongrpc.RemoteHostPermission) (kongrpc.RemoteHostPermissionState, error) {
	st, err := permissionflow.Request(ctx, remoteHostPermissionflow(p))
	if err != nil {
		return kongrpc.RemoteHostPermissionUnknown, err
	}
	return remoteHostPermissionFlowState(st), nil
}

func (remoteHostPermissions) Guide(ctx context.Context, p kongrpc.RemoteHostPermission) (kongrpc.RemoteHostPermissionState, error) {
	st, err := permissionflow.Guide(ctx, remoteHostPermissionflow(p), permissionflow.GuideOptions{
		App:  stableServerAppPath(),
		Name: "Kong Server",
	})
	if err != nil {
		return kongrpc.RemoteHostPermissionUnknown, err
	}
	return remoteHostPermissionFlowState(st), nil
}

func (remoteHostPermissions) OpenSettings(p kongrpc.RemoteHostPermission) error {
	return permissionflow.OpenSettings(remoteHostPermissionflow(p))
}

// stableServerAppPath is the immutable Kong Server.app the user drags into the
// privacy list, not the running version inside Versions/<tag>.
func stableServerAppPath() string {
	if v := os.Getenv("KONG_SERVER_APP_PATH"); v != "" {
		return v
	}
	if exe, err := os.Executable(); err == nil {
		if app := enclosingAppBundle(exe); app != "" {
			return app
		}
	}
	return ""
}

func enclosingAppBundle(path string) string {
	cur := path
	for i := 0; i < 6; i++ {
		parent := filepathDir(cur)
		if parent == "" || parent == cur {
			return ""
		}
		if len(parent) > 4 && parent[len(parent)-4:] == ".app" {
			return parent
		}
		cur = parent
	}
	return ""
}

func filepathDir(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			return p[:i]
		}
	}
	return ""
}

// remoteHostDefaultIndicator has no UI until serverui installs one.
func remoteHostDefaultIndicator(serverUI bool) kongrpc.RemoteHostIndicator {
	return remoteHostNoopIndicator{}
}

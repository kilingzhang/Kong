//go:build darwin && !ios && !android

package kongd

import (
	"context"
	"errors"
	"os"

	"github.com/egoist/mygo/plugins/permissionflow"
)

// hostCapDefaultPermissions is the only permission owner: the Kong Server
// process. Every check, request and guide goes through permissionflow.
type hostCapPermissions struct{}

func hostCapDefaultPermissions() HostCapPermissionChecker { return hostCapPermissions{} }

func hostCapPermissionflow(p HostCapPermission) permissionflow.Permission {
	if p == HostCapPermissionScreenRecording {
		return permissionflow.ScreenRecording
	}
	return permissionflow.Accessibility
}

func hostCapPermissionFlowState(st permissionflow.Status) HostCapPermissionState {
	switch st {
	case permissionflow.Granted:
		return HostCapPermissionGranted
	case permissionflow.Denied, permissionflow.NotDetermined:
		return HostCapPermissionDenied
	default:
		return HostCapPermissionUnknown
	}
}

func (hostCapPermissions) Check(p HostCapPermission) (HostCapPermissionState, error) {
	st, err := permissionflow.Check(hostCapPermissionflow(p))
	if errors.Is(err, errors.ErrUnsupported) {
		return HostCapPermissionUnsupported, nil
	}
	if err != nil {
		return HostCapPermissionUnknown, err
	}
	return hostCapPermissionFlowState(st), nil
}

func (hostCapPermissions) Request(ctx context.Context, p HostCapPermission) (HostCapPermissionState, error) {
	st, err := permissionflow.Request(ctx, hostCapPermissionflow(p))
	if err != nil {
		return HostCapPermissionUnknown, err
	}
	return hostCapPermissionFlowState(st), nil
}

func (hostCapPermissions) Guide(ctx context.Context, p HostCapPermission) (HostCapPermissionState, error) {
	st, err := permissionflow.Guide(ctx, hostCapPermissionflow(p), permissionflow.GuideOptions{
		App:  stableServerAppPath(),
		Name: "Kong Server",
	})
	if err != nil {
		return HostCapPermissionUnknown, err
	}
	return hostCapPermissionFlowState(st), nil
}

func (hostCapPermissions) OpenSettings(p HostCapPermission) error {
	return permissionflow.OpenSettings(hostCapPermissionflow(p))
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

// hostCapDefaultIndicator has no UI until serverui installs one.
func hostCapDefaultIndicator(serverUI bool) HostCapIndicator {
	return hostCapNoopIndicator{}
}

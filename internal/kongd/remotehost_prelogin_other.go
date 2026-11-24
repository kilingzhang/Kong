//go:build !darwin || ios || android

package kongd

import (
	"context"
	"errors"
)

func isPreLoginAgentInstalled() bool {
	return false
}

func ensureSystemUnlockReady(context.Context, string, string, string) error {
	return nil
}

func installPreLoginLaunchAgent(context.Context, string, string, string) error {
	return errors.ErrUnsupported
}

func uninstallPreLoginLaunchAgent(context.Context) error {
	return errors.ErrUnsupported
}

func openScreenSharingSettings() error {
	return errors.ErrUnsupported
}

func RenderPreLoginLaunchAgentPlist(string, string, string) ([]byte, error) {
	return nil, errors.ErrUnsupported
}

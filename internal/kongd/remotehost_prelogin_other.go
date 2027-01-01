//go:build !darwin || ios || android

package kongd

import (
	"context"
	"errors"
)

func isPreLoginAgentInstalled() bool {
	return false
}

func installPreLoginLaunchAgent(context.Context, string, string, string) error {
	return errors.ErrUnsupported
}

func uninstallPreLoginLaunchAgent(context.Context) error {
	return errors.ErrUnsupported
}

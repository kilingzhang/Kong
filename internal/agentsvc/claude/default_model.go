//go:build !ios && !android

package claude

import (
	"context"
	"errors"

	"github.com/kilingzhang/claude-sdk-go/settings"
)

// ConfiguredDefaultModel returns the model the user's Claude settings name for
// cwd. Claude Code runs on it when it is started without a model, while its
// model list calls the account's own default the default.
func (d *Driver) ConfiguredDefaultModel(_ context.Context, providerInstanceID, cwd string) (string, error) {
	env := d.envForSession(providerInstanceID, cwd, nil, nil)
	cfgDir := settings.ResolveConfigDir(d.configDirForInstance(providerInstanceID), env)
	launch := settings.ParseLaunchArgs(d.currentConfigForInstance(providerInstanceID).LaunchArgs, cwd)
	model := settings.ConfiguredModel(cfgDir, cwd, env, launch)
	if model == "" {
		return "", errors.New("claude settings name no model")
	}
	return model, nil
}

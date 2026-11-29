//go:build !ios && !android

package claude

import (
	"kong/internal/agentsvc"

	"github.com/kilingzhang/claude-sdk-go/settings"
)

// ClaudeEntrypointValue is exported as CLAUDE_CODE_ENTRYPOINT for every Claude process launched by Kong
// unless settings.json / managed-settings.json explicitly configures env.CLAUDE_CODE_ENTRYPOINT.
const ClaudeEntrypointValue = "kong"

func claudeRuntimeModeDisabledReason(mode, source string) string {
	modeLabel := "auto mode"
	if mode == agentsvc.RuntimeModeFullAccess {
		modeLabel = "full access"
	}
	switch source {
	case agentsvc.RuntimeModeLimitManagedSettings:
		return "Your organization's Claude settings turn " + modeLabel + " off."
	case agentsvc.RuntimeModeLimitUserSettings:
		return "Your Claude settings turn " + modeLabel + " off."
	case agentsvc.RuntimeModeLimitProjectSettings:
		return "This project's Claude settings turn " + modeLabel + " off."
	default:
		return "Claude's settings turn " + modeLabel + " off."
	}
}

// ResolveRuntimeModeLimits inspects Claude settings files and `--settings` launch arguments for cwd
// and returns disabled runtime mode entries with the broadest restricting settings source.
func ResolveRuntimeModeLimits(configDir, cwd, launchArgs string) []agentsvc.RuntimeModeLimit {
	extra := settings.ParseLaunchArgs(launchArgs, cwd)
	var avail settings.BypassAvailability
	if len(extra.SettingsMap) > 0 {
		avail = settings.ResolveBypassAvailability(configDir, cwd, extra.SettingsMap)
	} else {
		avail = settings.ResolveBypassAvailability(configDir, cwd)
	}
	var limits []agentsvc.RuntimeModeLimit
	if avail.BypassExplicitDisabled {
		src := avail.BypassSource
		if src == "" {
			src = agentsvc.RuntimeModeLimitSettings
		}
		limits = append(limits, agentsvc.RuntimeModeLimit{
			Mode:     agentsvc.RuntimeModeFullAccess,
			Disabled: true,
			Reason:   claudeRuntimeModeDisabledReason(agentsvc.RuntimeModeFullAccess, src),
			Source:   src,
		})
	}
	if avail.AutoDisabled {
		src := avail.AutoSource
		if src == "" {
			src = agentsvc.RuntimeModeLimitSettings
		}
		limits = append(limits, agentsvc.RuntimeModeLimit{
			Mode:     agentsvc.RuntimeModeAuto,
			Disabled: true,
			Reason:   claudeRuntimeModeDisabledReason(agentsvc.RuntimeModeAuto, src),
			Source:   src,
		})
	}
	return limits
}

func claudeAutoModeFallbackNotice(source string) string {
	switch source {
	case agentsvc.RuntimeModeLimitManagedSettings:
		return "Asking before running actions: your organization's Claude settings turn auto mode off. Switch permission mode or update settings to avoid repeated prompts."
	case agentsvc.RuntimeModeLimitUserSettings:
		return "Asking before running actions: your Claude settings turn auto mode off. Switch permission mode or update settings to avoid repeated prompts."
	case agentsvc.RuntimeModeLimitProjectSettings:
		return "Asking before running actions: this project's Claude settings turn auto mode off. Switch permission mode or update settings to avoid repeated prompts."
	case agentsvc.RuntimeModeLimitSettings:
		return "Asking before running actions: Claude's settings turn auto mode off. Switch permission mode or update settings to avoid repeated prompts."
	default:
		return "Asking before running actions: Claude's auto mode is unavailable here. Switch permission mode or try another model."
	}
}

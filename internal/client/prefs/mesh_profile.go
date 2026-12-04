package prefs

import (
	"bytes"
	"encoding/json"
	"maps"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// ApplyMeshInterfaceToPrefs projects the account-wide MeshInterfaceConfig
// fields onto dst. Device-local layout, input, and window fields keep the
// values this installation already holds.
func ApplyMeshInterfaceToPrefs(dst *Preferences, src kongproto.MeshInterfaceConfig) {
	onboardingCompleted := dst.Interface.OnboardingCompleted
	favoriteModels := append([]string(nil), dst.Interface.FavoriteModels...)

	dst.Interface.Language = src.Language
	dst.Interface.Scheme = src.Scheme
	dst.Interface.Material = src.Material
	dst.Interface.Motion = src.Motion
	dst.Interface.Tint = src.Tint
	dst.Interface.GlassPanes = src.GlassPanes
	dst.Interface.FontFamily = src.FontFamily
	dst.Interface.MonoFontFamily = src.MonoFontFamily
	dst.Interface.FontSize = src.FontSize
	dst.Interface.LineHeight = src.LineHeight
	dst.Interface.TabColor = src.TabColor
	dst.Interface.ShellTheme = src.ShellTheme
	dst.Interface.FavoriteModels = favoriteModels
	dst.Interface.FastMode = src.FastMode
	dst.Interface.OnboardingCompleted = onboardingCompleted
	dst.Interface.HideModelServiceTierWarnings = src.HideModelServiceTierWarnings
	dst.Interface.AutoContinueRestartedSessions = src.AutoContinueRestartedSessions
	dst.Interface.DefaultGitAction = src.DefaultGitAction
	dst.Interface.FollowUpBehavior = src.FollowUpBehavior
	dst.Interface.ThreadDetailsOpen = src.ThreadDetailsOpen
	dst.Interface.ThreadDetailsItems = maps.Clone(src.ThreadDetailsItems)
	dst.Interface.PreferredScriptByProject = maps.Clone(src.PreferredScriptByProject)
	dst.Interface.SidebarSessionGroups = maps.Clone(src.SidebarSessionGroups)
}

// ApplyMeshAuxiliaryToPrefs projects the account-wide non-interface
// MeshProfile sections onto dst and leaves device-local settings untouched.
func ApplyMeshAuxiliaryToPrefs(dst *Preferences, mp kongproto.MeshProfile) {
	dst.Terminal.FontFamily = mp.Terminal.FontFamily
	dst.Terminal.FontSize = mp.Terminal.FontSize
	dst.Terminal.LineHeight = mp.Terminal.LineHeight
	dst.Terminal.CellWidth = mp.Terminal.CellWidth
	dst.Terminal.FontThicken = mp.Terminal.FontThicken
	dst.Terminal.CursorStyle = mp.Terminal.CursorStyle
	dst.Terminal.CursorBlink = mp.Terminal.CursorBlink
	dst.Terminal.MinContrast = mp.Terminal.MinContrast

	dst.Developer.Enabled = mp.Developer.Enabled
	dst.Developer.PromptSuggestions = mp.Developer.PromptSuggestions

	dst.Usage = UsagePreferences{
		Metric:          mp.Usage.Metric,
		WindowDays:      mp.Usage.WindowDays,
		BreakdownTab:    mp.Usage.BreakdownTab,
		HiddenProviders: append([]string(nil), mp.Usage.HiddenProviders...),
	}

	dst.Archive.AutoArchiveSettledAfter = mp.Archive.AutoArchiveSettledAfter

	if len(mp.Composer.Projects) > 0 {
		dst.Composer.Projects = make(map[string]ComposerProjectSelection, len(mp.Composer.Projects))
		for pid, sel := range mp.Composer.Projects {
			dst.Composer.Projects[pid] = ComposerProjectSelection{
				Engine:             sel.Engine,
				Model:              sel.Model,
				Effort:             sel.Effort,
				ContextWindow:      sel.ContextWindow,
				AlwaysThinking:     CloneBoolPtr(sel.AlwaysThinking),
				Ultracode:          sel.Ultracode,
				ProviderInstanceID: sel.ProviderInstanceID,
			}
		}
	} else {
		dst.Composer.Projects = nil
	}

	if mp.Network.IrohRelaysUpdatedAtUnix > 0 || len(mp.Network.IrohRelays) > 0 || mp.Network.IrohDisableDefaultRelays {
		dst.Network.IrohRelays = append([]kongproto.CustomIrohRelay(nil), mp.Network.IrohRelays...)
		dst.Network.IrohDisableDefaultRelays = mp.Network.IrohDisableDefaultRelays
		dst.Network.IrohRelaysUpdatedAtUnix = mp.Network.IrohRelaysUpdatedAtUnix
	}
}

// ApplyMeshProfileToPrefs projects the authoritative server-owned MeshProfile
// onto Kong's in-memory Preferences struct without touching device-local
// settings or local disk.
func ApplyMeshProfileToPrefs(dst *Preferences, mp kongproto.MeshProfile) {
	if dst == nil {
		return
	}
	kongrpc.NormalizeMeshProfile(&mp)
	ApplyMeshInterfaceToPrefs(dst, mp.Interface)

	customThemes := make([]AppTheme, 0, len(mp.Themes.Custom))
	for _, ct := range mp.Themes.Custom {
		var th AppTheme
		if len(ct.Data) > 0 && json.Unmarshal(ct.Data, &th) == nil {
			if th.ID == "" {
				th.ID = ct.ID
			}
			customThemes = append(customThemes, th)
		}
	}
	dst.Themes = ThemePreferences{
		LightExtended: mp.Themes.LightExtended,
		DarkExtended:  mp.Themes.DarkExtended,
		LightID:       mp.Themes.LightID,
		DarkID:        mp.Themes.DarkID,
		Custom:        customThemes,
		DeletedIDs:    maps.Clone(mp.Themes.DeletedIDs),
	}

	ApplyMeshAuxiliaryToPrefs(dst, mp)
	NormalizeAll(dst)
}

func interfacePrefsToMeshConfig(src InterfacePreferences) kongproto.MeshInterfaceConfig {
	return kongproto.MeshInterfaceConfig{
		Language:                      src.Language,
		Scheme:                        src.Scheme,
		Material:                      src.Material,
		Motion:                        src.Motion,
		Tint:                          src.Tint,
		GlassPanes:                    src.GlassPanes,
		FontFamily:                    src.FontFamily,
		MonoFontFamily:                src.MonoFontFamily,
		FontSize:                      src.FontSize,
		LineHeight:                    src.LineHeight,
		TabColor:                      src.TabColor,
		ShellTheme:                    src.ShellTheme,
		FastMode:                      src.FastMode,
		HideModelServiceTierWarnings:  src.HideModelServiceTierWarnings,
		AutoContinueRestartedSessions: src.AutoContinueRestartedSessions,
		DefaultGitAction:              src.DefaultGitAction,
		FollowUpBehavior:              src.FollowUpBehavior,
		ThreadDetailsOpen:             src.ThreadDetailsOpen,
		ThreadDetailsItems:            maps.Clone(src.ThreadDetailsItems),
		PreferredScriptByProject:      maps.Clone(src.PreferredScriptByProject),
		SidebarSessionGroups:          maps.Clone(src.SidebarSessionGroups),
	}
}

func auxiliaryPrefsToMeshProfile(p Preferences, out *kongproto.MeshProfile) {
	out.Terminal = kongproto.MeshTerminalConfig{
		FontFamily:  p.Terminal.FontFamily,
		FontSize:    p.Terminal.FontSize,
		LineHeight:  p.Terminal.LineHeight,
		CellWidth:   p.Terminal.CellWidth,
		FontThicken: p.Terminal.FontThicken,
		CursorStyle: p.Terminal.CursorStyle,
		CursorBlink: p.Terminal.CursorBlink,
		MinContrast: p.Terminal.MinContrast,
	}
	out.Developer = kongproto.MeshDeveloperConfig{
		Enabled:           p.Developer.Enabled,
		PromptSuggestions: p.Developer.PromptSuggestions,
	}
	out.Usage = kongproto.MeshUsageConfig{
		Metric:          p.Usage.Metric,
		WindowDays:      p.Usage.WindowDays,
		BreakdownTab:    p.Usage.BreakdownTab,
		HiddenProviders: append([]string(nil), p.Usage.HiddenProviders...),
	}
	out.Archive = kongproto.MeshArchiveConfig{
		AutoArchiveSettledAfter: p.Archive.AutoArchiveSettledAfter,
	}
	if len(p.Composer.Projects) > 0 {
		out.Composer.Projects = make(map[string]kongproto.MeshComposerProjectSelection, len(p.Composer.Projects))
		for pid, sel := range p.Composer.Projects {
			out.Composer.Projects[pid] = kongproto.MeshComposerProjectSelection{
				Engine:             sel.Engine,
				Model:              sel.Model,
				Effort:             sel.Effort,
				ContextWindow:      sel.ContextWindow,
				AlwaysThinking:     CloneBoolPtr(sel.AlwaysThinking),
				Ultracode:          sel.Ultracode,
				ProviderInstanceID: sel.ProviderInstanceID,
			}
		}
	}
	out.Network = kongproto.MeshNetworkConfig{
		IrohRelays:               append([]kongproto.CustomIrohRelay(nil), p.Network.IrohRelays...),
		IrohDisableDefaultRelays: p.Network.IrohDisableDefaultRelays,
		IrohRelaysUpdatedAtUnix:  p.Network.IrohRelaysUpdatedAtUnix,
	}
}

// PrefsToMeshProfile extracts account-wide fields from Preferences into a
// kongproto.MeshProfile for config.mesh.set. Device-local settings never leave
// the installation.
func PrefsToMeshProfile(p Preferences, base kongproto.MeshProfile) kongproto.MeshProfile {
	NormalizeAll(&p)
	out := base
	if out.Version == 0 {
		out.Version = 2
	}
	out.Interface = interfacePrefsToMeshConfig(p.Interface)
	out.Interface.SidebarSessionGroupsUpdatedAtMs = base.Interface.SidebarSessionGroupsUpdatedAtMs

	custom := make([]kongproto.MeshCustomTheme, 0, len(p.Themes.Custom))
	presentCustom := make(map[string]bool, len(p.Themes.Custom))
	for _, th := range p.Themes.Custom {
		if th.ID != "" {
			presentCustom[th.ID] = true
		}
		if raw, err := json.Marshal(th); err == nil {
			custom = append(custom, kongproto.MeshCustomTheme{ID: th.ID, Data: raw})
		}
	}
	mergedDeleted := maps.Clone(base.Themes.DeletedIDs)
	for id, ts := range p.Themes.DeletedIDs {
		if ts > 0 && ts > mergedDeleted[id] {
			if mergedDeleted == nil {
				mergedDeleted = make(map[string]int64)
			}
			mergedDeleted[id] = ts
		}
	}
	for id := range presentCustom {
		delete(mergedDeleted, id)
	}
	if len(mergedDeleted) == 0 {
		mergedDeleted = nil
	}
	out.Themes = kongproto.MeshThemesConfig{
		LightExtended: p.Themes.LightExtended,
		DarkExtended:  p.Themes.DarkExtended,
		LightID:       p.Themes.LightID,
		DarkID:        p.Themes.DarkID,
		Custom:        custom,
		DeletedIDs:    mergedDeleted,
	}

	auxiliaryPrefsToMeshProfile(p, &out)
	kongrpc.NormalizeMeshProfile(&out)
	return out
}

// MeshProfilesVisuallyEqual reports whether two MeshProfiles match ignoring sync metadata.
func MeshProfilesVisuallyEqual(a, b kongproto.MeshProfile) bool {
	a.Revision, b.Revision = 0, 0
	a.UpdatedAtUnixMs, b.UpdatedAtUnixMs = 0, 0
	a.OriginHostID, b.OriginHostID = "", ""
	a.Interface.SidebarSessionGroupsUpdatedAtMs, b.Interface.SidebarSessionGroupsUpdatedAtMs = 0, 0
	ab, errA := json.Marshal(a)
	bb, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(ab, bb)
}

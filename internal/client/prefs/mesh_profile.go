package prefs

import (
	"bytes"
	"encoding/json"
	"maps"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func meshStatusNotifToPref(m kongproto.MeshStatusNotificationConfig) StatusNotificationPreferences {
	return StatusNotificationPreferences{
		Enabled:   m.Enabled,
		Tabs:      m.Tabs,
		System:    m.System,
		Dock:      m.Dock,
		Sound:     m.Sound,
		SoundName: m.SoundName,
	}
}

func prefStatusNotifToMesh(p StatusNotificationPreferences) kongproto.MeshStatusNotificationConfig {
	return kongproto.MeshStatusNotificationConfig{
		Enabled:   p.Enabled,
		Tabs:      p.Tabs,
		System:    p.System,
		Dock:      p.Dock,
		Sound:     p.Sound,
		SoundName: p.SoundName,
	}
}

// ApplyMeshInterfaceToPrefs projects MeshInterfaceConfig fields onto dst.
func ApplyMeshInterfaceToPrefs(dst *Preferences, src kongproto.MeshInterfaceConfig) {
	onboardingCompleted := dst.Interface.OnboardingCompleted
	favoriteModels := append([]string(nil), dst.Interface.FavoriteModels...)

	dst.Interface = InterfacePreferences{
		Language:                      src.Language,
		Scheme:                        src.Scheme,
		Material:                      src.Material,
		MobileMaterial:                CloneIntPtr(src.MobileMaterial),
		Density:                       src.Density,
		Motion:                        src.Motion,
		StreamHaptics:                 src.StreamHaptics,
		Tint:                          src.Tint,
		GlassPanes:                    src.GlassPanes,
		Layout:                        src.Layout,
		ToolbarBehavior:               src.ToolbarBehavior,
		HeaderBehavior:                src.HeaderBehavior,
		FontFamily:                    src.FontFamily,
		MonoFontFamily:                src.MonoFontFamily,
		FontSize:                      src.FontSize,
		LineHeight:                    src.LineHeight,
		UIScale:                       src.UIScale,
		ContentMaxWidth:               src.ContentMaxWidth,
		SidebarText:                   src.SidebarText,
		SidebarWidth:                  src.SidebarWidth,
		PreserveWidth:                 src.PreserveWidth,
		Gesture:                       src.Gesture,
		Trackpad:                      src.Trackpad,
		IconLocation:                  src.IconLocation,
		ShowOnLaunch:                  src.ShowOnLaunch,
		TabIcons:                      src.TabIcons,
		TabColor:                      src.TabColor,
		ShellTheme:                    src.ShellTheme,
		PaddingX:                      src.PaddingX,
		PaddingY:                      src.PaddingY,
		FillProgram:                   src.FillProgram,
		IncludeHeader:                 src.IncludeHeader,
		HighlightActive:               src.HighlightActive,
		FadeInactive:                  src.FadeInactive,
		AutoBalance:                   src.AutoBalance,
		GoldenSplits:                  src.GoldenSplits,
		FocusMouse:                    src.FocusMouse,
		FavoriteModels:                favoriteModels,
		FastMode:                      src.FastMode,
		OnboardingCompleted:           onboardingCompleted,
		ScreensaverIdle:               src.ScreensaverIdle,
		ScreensaverShowHUD:            src.ScreensaverShowHUD,
		HideModelServiceTierWarnings:  src.HideModelServiceTierWarnings,
		AutoContinueRestartedSessions: src.AutoContinueRestartedSessions,
		AutoShowFloatingDevicePreview: CloneBoolPtr(src.AutoShowFloatingDevicePreview),
		DefaultOpenInApp:              src.DefaultOpenInApp,
		DefaultGitAction:              src.DefaultGitAction,
		FollowUpBehavior:              src.FollowUpBehavior,
		VoicePreferBuiltInMic:         src.VoicePreferBuiltInMic,
		ThreadDetailsOpen:             src.ThreadDetailsOpen,
		ThreadDetailsItems:            maps.Clone(src.ThreadDetailsItems),
		PreferredScriptByProject:      maps.Clone(src.PreferredScriptByProject),
		SidebarSessionGroups:          maps.Clone(src.SidebarSessionGroups),
	}
}

// ApplyMeshAuxiliaryToPrefs projects non-interface MeshProfile sections onto dst.
func ApplyMeshAuxiliaryToPrefs(dst *Preferences, mp kongproto.MeshProfile) {
	// Preserve machine-local ShellMode/CustomShell (sourced from NodeConfig).
	dst.Terminal.ExitBehavior = mp.Terminal.ExitBehavior
	dst.Terminal.FontFamily = mp.Terminal.FontFamily
	dst.Terminal.FontSize = mp.Terminal.FontSize
	dst.Terminal.LineHeight = mp.Terminal.LineHeight
	dst.Terminal.CellWidth = mp.Terminal.CellWidth
	dst.Terminal.FontThicken = mp.Terminal.FontThicken
	dst.Terminal.CursorStyle = mp.Terminal.CursorStyle
	dst.Terminal.CursorBlink = mp.Terminal.CursorBlink
	dst.Terminal.OptionAsAlt = mp.Terminal.OptionAsAlt
	dst.Terminal.CopyOnSelect = mp.Terminal.CopyOnSelect
	dst.Terminal.RightClick = mp.Terminal.RightClick
	dst.Terminal.ScrollbackMB = mp.Terminal.ScrollbackMB
	dst.Terminal.ScrollSpeed = mp.Terminal.ScrollSpeed
	dst.Terminal.MinContrast = mp.Terminal.MinContrast

	dst.Updates.Automation = mp.Updates.Automation
	dst.Updates.Channel = mp.Updates.Channel
	dst.Updates.IntervalHours = mp.Updates.IntervalHours

	dst.Developer.Enabled = mp.Developer.Enabled
	dst.Developer.FakeAgentSandbox = mp.Developer.FakeAgentSandbox
	dst.Developer.PromptSuggestions = mp.Developer.PromptSuggestions
	dst.Developer.MinimalStream = mp.Developer.MinimalStream
	dst.Developer.LayoutGuides = mp.Developer.LayoutGuides
	dst.Developer.MetalHUD = mp.Developer.MetalHUD
	dst.Developer.MetalHUDLayout = mp.Developer.MetalHUDLayout
	dst.Developer.MetalHUDScale = mp.Developer.MetalHUDScale

	dst.Usage = UsagePreferences{
		Metric:          mp.Usage.Metric,
		WindowDays:      mp.Usage.WindowDays,
		BreakdownTab:    mp.Usage.BreakdownTab,
		HiddenProviders: append([]string(nil), mp.Usage.HiddenProviders...),
	}

	qis := make([]RDQuickInput, 0, len(mp.RemoteDesktop.QuickInputs))
	for _, qi := range mp.RemoteDesktop.QuickInputs {
		qis = append(qis, RDQuickInput{ID: qi.ID, Label: qi.Label, Text: qi.Text})
	}
	dst.RemoteDesktop = RemoteDesktopPreferences{
		QuickInputs:   qis,
		HiddenToolbar:         append([]string(nil), mp.RemoteDesktop.HiddenToolbar...),
		MaxFPS:                mp.RemoteDesktop.MaxFPS,
		CloseWindowAction:     mp.RemoteDesktop.CloseWindowAction,
		KeepBackgroundFullFPS: mp.RemoteDesktop.KeepBackgroundFullFPS,
		AutoPiPOnMinimize:     mp.RemoteDesktop.AutoPiPOnMinimize,
	}

	dst.Archive.AutoArchiveSettledAfter = mp.Archive.AutoArchiveSettledAfter

	dst.Translation.Enabled = mp.Translation.Enabled
	dst.Translation.DefaultEnabled = mp.Translation.DefaultEnabled
	dst.Translation.SourceLang = mp.Translation.SourceLang
	dst.Translation.TargetLang = mp.Translation.TargetLang
	dst.Translation.ReadingMode = mp.Translation.ReadingMode
	dst.Translation.LearningEnabled = mp.Translation.LearningEnabled
	dst.Translation.LearningExpanded = mp.Translation.LearningExpanded
	dst.Translation.AgentOverrides = maps.Clone(mp.Translation.AgentOverrides)
	dst.Translation.SessionOverrides = maps.Clone(mp.Translation.SessionOverrides)

	dst.Composer.LastProjectID = mp.Composer.LastProjectID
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
// onto Kong's in-memory Preferences struct without touching local disk.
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

	var fileBindings []ShortcutBinding
	if len(mp.Shortcuts.FileBindings) > 0 {
		fileBindings = make([]ShortcutBinding, 0, len(mp.Shortcuts.FileBindings))
		for _, fb := range mp.Shortcuts.FileBindings {
			fileBindings = append(fileBindings, ShortcutBinding{Action: fb.Action, Key: fb.Key})
		}
	}
	var recorded map[string]string
	if len(mp.Shortcuts.Recorded) > 0 {
		recorded = maps.Clone(mp.Shortcuts.Recorded)
	}
	dst.Shortcuts = ShortcutPreferences{
		Recorded:     recorded,
		Order:        append([]string(nil), mp.Shortcuts.Order...),
		FileBindings: fileBindings,
	}

	dst.Notifications = NotificationPreferences{
		Position:          mp.Notifications.Position,
		Tabs:              mp.Notifications.Tabs,
		System:            mp.Notifications.System,
		Dock:              mp.Notifications.Dock,
		Sounds:            mp.Notifications.Sounds,
		Terminal:          mp.Notifications.Terminal,
		TailscaleSignIn:   mp.Notifications.TailscaleSignIn,
		TailscaleApproval: mp.Notifications.TailscaleApproval,
		TailscaleFailures: mp.Notifications.TailscaleFailures,
		Volume:            mp.Notifications.Volume,
		Working:           meshStatusNotifToPref(mp.Notifications.Working),
		Blocked:           meshStatusNotifToPref(mp.Notifications.Blocked),
		Error:             meshStatusNotifToPref(mp.Notifications.Error),
		Done:              meshStatusNotifToPref(mp.Notifications.Done),
	}

	ApplyMeshAuxiliaryToPrefs(dst, mp)
	NormalizeAll(dst)
}

func interfacePrefsToMeshConfig(src InterfacePreferences) kongproto.MeshInterfaceConfig {
	return kongproto.MeshInterfaceConfig{
		Language:                      src.Language,
		Scheme:                        src.Scheme,
		Material:                      src.Material,
		MobileMaterial:                CloneIntPtr(src.MobileMaterial),
		Density:                       src.Density,
		Motion:                        src.Motion,
		StreamHaptics:                 src.StreamHaptics,
		Tint:                          src.Tint,
		GlassPanes:                    src.GlassPanes,
		Layout:                        src.Layout,
		ToolbarBehavior:               src.ToolbarBehavior,
		HeaderBehavior:                src.HeaderBehavior,
		FontFamily:                    src.FontFamily,
		MonoFontFamily:                src.MonoFontFamily,
		FontSize:                      src.FontSize,
		LineHeight:                    src.LineHeight,
		UIScale:                       src.UIScale,
		ContentMaxWidth:               src.ContentMaxWidth,
		SidebarText:                   src.SidebarText,
		SidebarWidth:                  src.SidebarWidth,
		PreserveWidth:                 src.PreserveWidth,
		Gesture:                       src.Gesture,
		Trackpad:                      src.Trackpad,
		IconLocation:                  src.IconLocation,
		ShowOnLaunch:                  src.ShowOnLaunch,
		TabIcons:                      src.TabIcons,
		TabColor:                      src.TabColor,
		ShellTheme:                    src.ShellTheme,
		PaddingX:                      src.PaddingX,
		PaddingY:                      src.PaddingY,
		FillProgram:                   src.FillProgram,
		IncludeHeader:                 src.IncludeHeader,
		HighlightActive:               src.HighlightActive,
		FadeInactive:                  src.FadeInactive,
		AutoBalance:                   src.AutoBalance,
		GoldenSplits:                  src.GoldenSplits,
		FocusMouse:                    src.FocusMouse,
		FastMode:                      src.FastMode,
		ScreensaverIdle:               src.ScreensaverIdle,
		ScreensaverShowHUD:            src.ScreensaverShowHUD,
		HideModelServiceTierWarnings:  src.HideModelServiceTierWarnings,
		AutoContinueRestartedSessions: src.AutoContinueRestartedSessions,
		AutoShowFloatingDevicePreview: CloneBoolPtr(src.AutoShowFloatingDevicePreview),
		DefaultOpenInApp:              src.DefaultOpenInApp,
		DefaultGitAction:              src.DefaultGitAction,
		FollowUpBehavior:              src.FollowUpBehavior,
		VoicePreferBuiltInMic:         src.VoicePreferBuiltInMic,
		ThreadDetailsOpen:             src.ThreadDetailsOpen,
		ThreadDetailsItems:            maps.Clone(src.ThreadDetailsItems),
		PreferredScriptByProject:      maps.Clone(src.PreferredScriptByProject),
		SidebarSessionGroups:          maps.Clone(src.SidebarSessionGroups),
	}
}

func auxiliaryPrefsToMeshProfile(p Preferences, out *kongproto.MeshProfile) {
	out.Terminal = kongproto.MeshTerminalConfig{
		ExitBehavior: p.Terminal.ExitBehavior,
		FontFamily:   p.Terminal.FontFamily,
		FontSize:     p.Terminal.FontSize,
		LineHeight:   p.Terminal.LineHeight,
		CellWidth:    p.Terminal.CellWidth,
		FontThicken:  p.Terminal.FontThicken,
		CursorStyle:  p.Terminal.CursorStyle,
		CursorBlink:  p.Terminal.CursorBlink,
		OptionAsAlt:  p.Terminal.OptionAsAlt,
		CopyOnSelect: p.Terminal.CopyOnSelect,
		RightClick:   p.Terminal.RightClick,
		ScrollbackMB: p.Terminal.ScrollbackMB,
		ScrollSpeed:  p.Terminal.ScrollSpeed,
		MinContrast:  p.Terminal.MinContrast,
	}
	out.Updates = kongproto.MeshUpdatesConfig{
		Automation:    p.Updates.Automation,
		Channel:       p.Updates.Channel,
		IntervalHours: p.Updates.IntervalHours,
	}
	out.Developer = kongproto.MeshDeveloperConfig{
		Enabled:           p.Developer.Enabled,
		FakeAgentSandbox:  p.Developer.FakeAgentSandbox,
		PromptSuggestions: p.Developer.PromptSuggestions,
		MinimalStream:     p.Developer.MinimalStream,
		LayoutGuides:      p.Developer.LayoutGuides,
		MetalHUD:          p.Developer.MetalHUD,
		MetalHUDLayout:    p.Developer.MetalHUDLayout,
		MetalHUDScale:     p.Developer.MetalHUDScale,
	}
	out.Usage = kongproto.MeshUsageConfig{
		Metric:          p.Usage.Metric,
		WindowDays:      p.Usage.WindowDays,
		BreakdownTab:    p.Usage.BreakdownTab,
		HiddenProviders: append([]string(nil), p.Usage.HiddenProviders...),
	}
	qis := make([]kongproto.MeshRDQuickInput, 0, len(p.RemoteDesktop.QuickInputs))
	for _, qi := range p.RemoteDesktop.QuickInputs {
		qis = append(qis, kongproto.MeshRDQuickInput{ID: qi.ID, Label: qi.Label, Text: qi.Text})
	}
	out.RemoteDesktop = kongproto.MeshRemoteDesktopConfig{
		QuickInputs:   qis,
		HiddenToolbar:         append([]string(nil), p.RemoteDesktop.HiddenToolbar...),
		MaxFPS:                p.RemoteDesktop.MaxFPS,
		CloseWindowAction:     p.RemoteDesktop.CloseWindowAction,
		KeepBackgroundFullFPS: p.RemoteDesktop.KeepBackgroundFullFPS,
		AutoPiPOnMinimize:     p.RemoteDesktop.AutoPiPOnMinimize,
	}
	out.Archive = kongproto.MeshArchiveConfig{
		AutoArchiveSettledAfter: p.Archive.AutoArchiveSettledAfter,
	}
	out.Translation = kongproto.MeshTranslationPrefs{
		Enabled:          p.Translation.Enabled,
		DefaultEnabled:   p.Translation.DefaultEnabled,
		SourceLang:       p.Translation.SourceLang,
		TargetLang:       p.Translation.TargetLang,
		ReadingMode:      p.Translation.ReadingMode,
		LearningEnabled:  p.Translation.LearningEnabled,
		LearningExpanded: p.Translation.LearningExpanded,
		AgentOverrides:   maps.Clone(p.Translation.AgentOverrides),
		SessionOverrides: maps.Clone(p.Translation.SessionOverrides),
	}
	out.Composer = kongproto.MeshComposerPrefs{
		LastProjectID: p.Composer.LastProjectID,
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

// PrefsToMeshProfile extracts personal, machine-independent fields from
// Preferences into a kongproto.MeshProfile for config.mesh.set.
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

	fb := make([]kongproto.MeshShortcutBinding, 0, len(p.Shortcuts.FileBindings))
	for _, b := range p.Shortcuts.FileBindings {
		fb = append(fb, kongproto.MeshShortcutBinding{Action: b.Action, Key: b.Key})
	}
	out.Shortcuts = kongproto.MeshShortcutsConfig{
		Recorded:     maps.Clone(p.Shortcuts.Recorded),
		Order:        append([]string(nil), p.Shortcuts.Order...),
		FileBindings: fb,
	}

	out.Notifications = kongproto.MeshNotificationsConfig{
		Position:          p.Notifications.Position,
		Tabs:              p.Notifications.Tabs,
		System:            p.Notifications.System,
		Dock:              p.Notifications.Dock,
		Sounds:            p.Notifications.Sounds,
		Terminal:          p.Notifications.Terminal,
		TailscaleSignIn:   p.Notifications.TailscaleSignIn,
		TailscaleApproval: p.Notifications.TailscaleApproval,
		TailscaleFailures: p.Notifications.TailscaleFailures,
		Volume:            p.Notifications.Volume,
		Working:           prefStatusNotifToMesh(p.Notifications.Working),
		Blocked:           prefStatusNotifToMesh(p.Notifications.Blocked),
		Error:             prefStatusNotifToMesh(p.Notifications.Error),
		Done:              prefStatusNotifToMesh(p.Notifications.Done),
	}

	auxiliaryPrefsToMeshProfile(p, &out)
	out.Translation.UpdatedAtMs = base.Translation.UpdatedAtMs
	out.RemoteDesktop.UpdatedAtMs = base.RemoteDesktop.UpdatedAtMs
	kongrpc.NormalizeMeshProfile(&out)
	return out
}

// MeshProfilesVisuallyEqual reports whether two MeshProfiles match ignoring sync metadata.
func MeshProfilesVisuallyEqual(a, b kongproto.MeshProfile) bool {
	a.Revision, b.Revision = 0, 0
	a.UpdatedAtUnixMs, b.UpdatedAtUnixMs = 0, 0
	a.OriginHostID, b.OriginHostID = "", ""
	a.Interface.SidebarSessionGroupsUpdatedAtMs, b.Interface.SidebarSessionGroupsUpdatedAtMs = 0, 0
	a.Translation.UpdatedAtMs, b.Translation.UpdatedAtMs = 0, 0
	a.RemoteDesktop.UpdatedAtMs, b.RemoteDesktop.UpdatedAtMs = 0, 0
	ab, errA := json.Marshal(a)
	bb, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(ab, bb)
}

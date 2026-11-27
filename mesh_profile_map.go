package main

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"kong/internal/kongd"
)

func normalizeAllPreferences(p *Preferences) {
	if p == nil {
		return
	}
	if p.Version == 0 {
		p.Version = 1
	}
	p.Interface.normalize()
	p.Network.normalize()
	p.Integrations.normalize()
	p.Updates.normalize()
	p.Terminal.normalize()
	p.Composer.normalize()
	p.Usage.normalize()
	p.Developer.normalize()
	p.RemoteDesktop.normalize()
	p.Archive.normalize()
	p.Translation.normalize()
}

func meshStatusNotifToPref(m kongd.MeshStatusNotificationConfig) statusNotificationPreferences {
	return statusNotificationPreferences{
		Enabled:   m.Enabled,
		Tabs:      m.Tabs,
		System:    m.System,
		Dock:      m.Dock,
		Sound:     m.Sound,
		SoundName: m.SoundName,
	}
}

func prefStatusNotifToMesh(p statusNotificationPreferences) kongd.MeshStatusNotificationConfig {
	return kongd.MeshStatusNotificationConfig{
		Enabled:   p.Enabled,
		Tabs:      p.Tabs,
		System:    p.System,
		Dock:      p.Dock,
		Sound:     p.Sound,
		SoundName: p.SoundName,
	}
}

// applyMeshProfileToPrefs projects the authoritative server-owned MeshProfile
// onto Kong's in-memory UI Preferences struct without touching local disk.
func applyMeshProfileToPrefs(dst *Preferences, mp kongd.MeshProfile) {
	if dst == nil {
		return
	}
	kongd.NormalizeMeshProfile(&mp)

	// Preserve per-device OnboardingCompleted and FavoriteModels (sourced from
	// local NodeConfig; never overwritten by replicated MeshProfile).
	onboardingCompleted := dst.Interface.OnboardingCompleted
	favoriteModels := append([]string(nil), dst.Interface.FavoriteModels...)

	dst.Interface = interfacePreferences{
		Language:                      mp.Interface.Language,
		Scheme:                        mp.Interface.Scheme,
		Material:                      mp.Interface.Material,
		Density:                       mp.Interface.Density,
		Motion:                        mp.Interface.Motion,
		StreamHaptics:                 mp.Interface.StreamHaptics,
		Tint:                          mp.Interface.Tint,
		GlassPanes:                    mp.Interface.GlassPanes,
		Layout:                        mp.Interface.Layout,
		ToolbarBehavior:               mp.Interface.ToolbarBehavior,
		HeaderBehavior:                mp.Interface.HeaderBehavior,
		FontFamily:                    mp.Interface.FontFamily,
		MonoFontFamily:                mp.Interface.MonoFontFamily,
		FontSize:                      mp.Interface.FontSize,
		LineHeight:                    mp.Interface.LineHeight,
		UIScale:                       mp.Interface.UIScale,
		ContentMaxWidth:               mp.Interface.ContentMaxWidth,
		SidebarText:                   mp.Interface.SidebarText,
		SidebarWidth:                  mp.Interface.SidebarWidth,
		PreserveWidth:                 mp.Interface.PreserveWidth,
		Gesture:                       mp.Interface.Gesture,
		Trackpad:                      mp.Interface.Trackpad,
		IconLocation:                  mp.Interface.IconLocation,
		ShowOnLaunch:                  mp.Interface.ShowOnLaunch,
		TabIcons:                      mp.Interface.TabIcons,
		TabColor:                      mp.Interface.TabColor,
		ShellTheme:                    mp.Interface.ShellTheme,
		PaddingX:                      mp.Interface.PaddingX,
		PaddingY:                      mp.Interface.PaddingY,
		FillProgram:                   mp.Interface.FillProgram,
		IncludeHeader:                 mp.Interface.IncludeHeader,
		HighlightActive:               mp.Interface.HighlightActive,
		FadeInactive:                  mp.Interface.FadeInactive,
		AutoBalance:                   mp.Interface.AutoBalance,
		GoldenSplits:                  mp.Interface.GoldenSplits,
		FocusMouse:                    mp.Interface.FocusMouse,
		FavoriteModels:                favoriteModels,
		FastMode:                      mp.Interface.FastMode,
		OnboardingCompleted:           onboardingCompleted,
		ScreensaverIdle:               mp.Interface.ScreensaverIdle,
		ScreensaverShowHUD:            mp.Interface.ScreensaverShowHUD,
		HideModelServiceTierWarnings:  mp.Interface.HideModelServiceTierWarnings,
		AutoContinueRestartedSessions: mp.Interface.AutoContinueRestartedSessions,
		AutoShowFloatingDevicePreview: cloneBoolPtr(mp.Interface.AutoShowFloatingDevicePreview),
		DefaultOpenInApp:              mp.Interface.DefaultOpenInApp,
		DefaultGitAction:              mp.Interface.DefaultGitAction,
		FollowUpBehavior:              mp.Interface.FollowUpBehavior,
		VoicePreferBuiltInMic:         mp.Interface.VoicePreferBuiltInMic,
		ThreadDetailsOpen:             mp.Interface.ThreadDetailsOpen,
		ThreadDetailsItems:            maps.Clone(mp.Interface.ThreadDetailsItems),
		PreferredScriptByProject:      maps.Clone(mp.Interface.PreferredScriptByProject),
	}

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
	dst.Themes = themePreferences{
		LightExtended: mp.Themes.LightExtended,
		DarkExtended:  mp.Themes.DarkExtended,
		LightID:       mp.Themes.LightID,
		DarkID:        mp.Themes.DarkID,
		Custom:        customThemes,
	}

	var fileBindings []shortcutBinding
	if len(mp.Shortcuts.FileBindings) > 0 {
		fileBindings = make([]shortcutBinding, 0, len(mp.Shortcuts.FileBindings))
		for _, fb := range mp.Shortcuts.FileBindings {
			fileBindings = append(fileBindings, shortcutBinding{Action: fb.Action, Key: fb.Key})
		}
	}
	var recorded map[string]string
	if len(mp.Shortcuts.Recorded) > 0 {
		recorded = maps.Clone(mp.Shortcuts.Recorded)
	}
	dst.Shortcuts = shortcutPreferences{
		Recorded:     recorded,
		Order:        append([]string(nil), mp.Shortcuts.Order...),
		FileBindings: fileBindings,
	}

	dst.Notifications = notificationPreferences{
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
	dst.Developer.PromptSuggestions = mp.Developer.PromptSuggestions
	dst.Developer.MinimalStream = mp.Developer.MinimalStream
	dst.Developer.LayoutGuides = mp.Developer.LayoutGuides
	dst.Developer.MetalHUD = mp.Developer.MetalHUD
	dst.Developer.MetalHUDLayout = mp.Developer.MetalHUDLayout
	dst.Developer.MetalHUDScale = mp.Developer.MetalHUDScale

	dst.Usage = usagePreferences{
		Metric:          mp.Usage.Metric,
		WindowDays:      mp.Usage.WindowDays,
		BreakdownTab:    mp.Usage.BreakdownTab,
		HiddenProviders: append([]string(nil), mp.Usage.HiddenProviders...),
	}

	qis := make([]RDQuickInput, 0, len(mp.RemoteDesktop.QuickInputs))
	for _, qi := range mp.RemoteDesktop.QuickInputs {
		qis = append(qis, RDQuickInput{ID: qi.ID, Label: qi.Label, Text: qi.Text})
	}
	dst.RemoteDesktop = remoteDesktopPreferences{
		QuickInputs:   qis,
		HiddenToolbar: append([]string(nil), mp.RemoteDesktop.HiddenToolbar...),
		MaxFPS:        mp.RemoteDesktop.MaxFPS,
	}

	dst.Archive.AutoArchiveSettledAfter = mp.Archive.AutoArchiveSettledAfter

	// Preserve machine-local BaseURL/Model (sourced from NodeConfig).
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
		dst.Composer.Projects = make(map[string]composerProjectSelection, len(mp.Composer.Projects))
		for pid, sel := range mp.Composer.Projects {
			dst.Composer.Projects[pid] = composerProjectSelection{
				Engine:             sel.Engine,
				Model:              sel.Model,
				Effort:             sel.Effort,
				ContextWindow:      sel.ContextWindow,
				AlwaysThinking:     cloneBoolPtr(sel.AlwaysThinking),
				Ultracode:          sel.Ultracode,
				ProviderInstanceID: sel.ProviderInstanceID,
			}
		}
	} else {
		dst.Composer.Projects = nil
	}

	if mp.Network.IrohRelaysUpdatedAtUnix > 0 || len(mp.Network.IrohRelays) > 0 || mp.Network.IrohDisableDefaultRelays {
		dst.Network.IrohRelays = append([]kongd.CustomIrohRelay(nil), mp.Network.IrohRelays...)
		dst.Network.IrohDisableDefaultRelays = mp.Network.IrohDisableDefaultRelays
		dst.Network.IrohRelaysUpdatedAtUnix = mp.Network.IrohRelaysUpdatedAtUnix
	}

	normalizeAllPreferences(dst)
}

// prefsToMeshProfile extracts ONLY personal, machine-independent fields from
// Preferences into a kongd.MeshProfile for config.mesh.set.
func prefsToMeshProfile(p Preferences, base kongd.MeshProfile) kongd.MeshProfile {
	normalizeAllPreferences(&p)
	out := base
	if out.Version == 0 {
		out.Version = 2
	}

	out.Interface = kongd.MeshInterfaceConfig{
		Language:                      p.Interface.Language,
		Scheme:                        p.Interface.Scheme,
		Material:                      p.Interface.Material,
		Density:                       p.Interface.Density,
		Motion:                        p.Interface.Motion,
		StreamHaptics:                 p.Interface.StreamHaptics,
		Tint:                          p.Interface.Tint,
		GlassPanes:                    p.Interface.GlassPanes,
		Layout:                        p.Interface.Layout,
		ToolbarBehavior:               p.Interface.ToolbarBehavior,
		HeaderBehavior:                p.Interface.HeaderBehavior,
		FontFamily:                    p.Interface.FontFamily,
		MonoFontFamily:                p.Interface.MonoFontFamily,
		FontSize:                      p.Interface.FontSize,
		LineHeight:                    p.Interface.LineHeight,
		UIScale:                       p.Interface.UIScale,
		ContentMaxWidth:               p.Interface.ContentMaxWidth,
		SidebarText:                   p.Interface.SidebarText,
		SidebarWidth:                  p.Interface.SidebarWidth,
		PreserveWidth:                 p.Interface.PreserveWidth,
		Gesture:                       p.Interface.Gesture,
		Trackpad:                      p.Interface.Trackpad,
		IconLocation:                  p.Interface.IconLocation,
		ShowOnLaunch:                  p.Interface.ShowOnLaunch,
		TabIcons:                      p.Interface.TabIcons,
		TabColor:                      p.Interface.TabColor,
		ShellTheme:                    p.Interface.ShellTheme,
		PaddingX:                      p.Interface.PaddingX,
		PaddingY:                      p.Interface.PaddingY,
		FillProgram:                   p.Interface.FillProgram,
		IncludeHeader:                 p.Interface.IncludeHeader,
		HighlightActive:               p.Interface.HighlightActive,
		FadeInactive:                  p.Interface.FadeInactive,
		AutoBalance:                   p.Interface.AutoBalance,
		GoldenSplits:                  p.Interface.GoldenSplits,
		FocusMouse:                    p.Interface.FocusMouse,
		FastMode:                      p.Interface.FastMode,
		ScreensaverIdle:               p.Interface.ScreensaverIdle,
		ScreensaverShowHUD:            p.Interface.ScreensaverShowHUD,
		HideModelServiceTierWarnings:  p.Interface.HideModelServiceTierWarnings,
		AutoContinueRestartedSessions: p.Interface.AutoContinueRestartedSessions,
		AutoShowFloatingDevicePreview: cloneBoolPtr(p.Interface.AutoShowFloatingDevicePreview),
		DefaultOpenInApp:              p.Interface.DefaultOpenInApp,
		DefaultGitAction:              p.Interface.DefaultGitAction,
		FollowUpBehavior:              p.Interface.FollowUpBehavior,
		VoicePreferBuiltInMic:         p.Interface.VoicePreferBuiltInMic,
		ThreadDetailsOpen:             p.Interface.ThreadDetailsOpen,
		ThreadDetailsItems:            maps.Clone(p.Interface.ThreadDetailsItems),
		PreferredScriptByProject:      maps.Clone(p.Interface.PreferredScriptByProject),
	}

	custom := make([]kongd.MeshCustomTheme, 0, len(p.Themes.Custom))
	for _, th := range p.Themes.Custom {
		if raw, err := json.Marshal(th); err == nil {
			custom = append(custom, kongd.MeshCustomTheme{ID: th.ID, Data: raw})
		}
	}
	out.Themes = kongd.MeshThemesConfig{
		LightExtended: p.Themes.LightExtended,
		DarkExtended:  p.Themes.DarkExtended,
		LightID:       p.Themes.LightID,
		DarkID:        p.Themes.DarkID,
		Custom:        custom,
		DeletedIDs:    maps.Clone(base.Themes.DeletedIDs),
	}

	fb := make([]kongd.MeshShortcutBinding, 0, len(p.Shortcuts.FileBindings))
	for _, b := range p.Shortcuts.FileBindings {
		fb = append(fb, kongd.MeshShortcutBinding{Action: b.Action, Key: b.Key})
	}
	out.Shortcuts = kongd.MeshShortcutsConfig{
		Recorded:     maps.Clone(p.Shortcuts.Recorded),
		Order:        append([]string(nil), p.Shortcuts.Order...),
		FileBindings: fb,
	}

	out.Notifications = kongd.MeshNotificationsConfig{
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

	out.Terminal = kongd.MeshTerminalConfig{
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

	out.Updates = kongd.MeshUpdatesConfig{
		Automation:    p.Updates.Automation,
		Channel:       p.Updates.Channel,
		IntervalHours: p.Updates.IntervalHours,
	}

	out.Developer = kongd.MeshDeveloperConfig{
		Enabled:           p.Developer.Enabled,
		PromptSuggestions: p.Developer.PromptSuggestions,
		MinimalStream:     p.Developer.MinimalStream,
		LayoutGuides:      p.Developer.LayoutGuides,
		MetalHUD:          p.Developer.MetalHUD,
		MetalHUDLayout:    p.Developer.MetalHUDLayout,
		MetalHUDScale:     p.Developer.MetalHUDScale,
	}

	out.Usage = kongd.MeshUsageConfig{
		Metric:          p.Usage.Metric,
		WindowDays:      p.Usage.WindowDays,
		BreakdownTab:    p.Usage.BreakdownTab,
		HiddenProviders: append([]string(nil), p.Usage.HiddenProviders...),
	}

	qis := make([]kongd.MeshRDQuickInput, 0, len(p.RemoteDesktop.QuickInputs))
	for _, qi := range p.RemoteDesktop.QuickInputs {
		qis = append(qis, kongd.MeshRDQuickInput{ID: qi.ID, Label: qi.Label, Text: qi.Text})
	}
	out.RemoteDesktop = kongd.MeshRemoteDesktopConfig{
		QuickInputs:   qis,
		HiddenToolbar: append([]string(nil), p.RemoteDesktop.HiddenToolbar...),
		MaxFPS:        p.RemoteDesktop.MaxFPS,
	}

	out.Archive = kongd.MeshArchiveConfig{
		AutoArchiveSettledAfter: p.Archive.AutoArchiveSettledAfter,
	}

	out.Translation = kongd.MeshTranslationPrefs{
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

	out.Composer = kongd.MeshComposerPrefs{
		LastProjectID: p.Composer.LastProjectID,
	}
	if len(p.Composer.Projects) > 0 {
		out.Composer.Projects = make(map[string]kongd.MeshComposerProjectSelection, len(p.Composer.Projects))
		for pid, sel := range p.Composer.Projects {
			out.Composer.Projects[pid] = kongd.MeshComposerProjectSelection{
				Engine:             sel.Engine,
				Model:              sel.Model,
				Effort:             sel.Effort,
				ContextWindow:      sel.ContextWindow,
				AlwaysThinking:     cloneBoolPtr(sel.AlwaysThinking),
				Ultracode:          sel.Ultracode,
				ProviderInstanceID: sel.ProviderInstanceID,
			}
		}
	}
	out.Network = kongd.MeshNetworkConfig{
		IrohRelays:               append([]kongd.CustomIrohRelay(nil), p.Network.IrohRelays...),
		IrohDisableDefaultRelays: p.Network.IrohDisableDefaultRelays,
		IrohRelaysUpdatedAtUnix:  p.Network.IrohRelaysUpdatedAtUnix,
	}
	kongd.NormalizeMeshProfile(&out)
	return out
}

func meshProfilesVisuallyEqual(a, b kongd.MeshProfile) bool {
	a.Revision, b.Revision = 0, 0
	a.UpdatedAtUnixMs, b.UpdatedAtUnixMs = 0, 0
	a.OriginHostID, b.OriginHostID = "", ""
	ab, errA := json.Marshal(a)
	bb, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(ab, bb)
}

// pushMeshProfileToGatewayAsync persists personal preference changes to the
// ingress server via config.mesh.set (dirty-checked; zero local disk writes).
func (a *app) pushMeshProfileToGatewayAsync() {
	if a == nil {
		return
	}
	gw := a.gateway()
	if gw == nil {
		return
	}
	a.gw.mu.RLock()
	loaded := a.gw.meshProfileLoaded
	base := a.gw.meshProfile
	serverBase := a.gw.serverMeshProfile
	a.gw.mu.RUnlock()
	if !loaded {
		// Never push unbootstrapped client defaults before the server's
		// MeshProfile has been loaded; doing so would wipe persisted favorites,
		// composer selections, and other personal preferences.
		return
	}
	if serverBase.Version == 0 {
		serverBase = base
	}

	next := prefsToMeshProfile(a.prefs, base)
	if meshProfilesVisuallyEqual(base, next) {
		return
	}
	inline := a.isInlineTestGateway()
	a.gw.mu.Lock()
	a.gw.meshProfile = next
	if a.gw.serverMeshProfile.Version == 0 {
		a.gw.serverMeshProfile = base
	}
	a.gw.meshProfileLoaded = true
	if inline {
		reqBase := a.gw.serverMeshProfile
		a.gw.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var out kongd.MeshProfile
		if _, err := gw.CallNode(ctx, "", "config.mesh.set", map[string]any{"profile": next, "base": reqBase}, &out); err != nil {
			return
		}
		a.gw.mu.Lock()
		if out.Revision >= a.gw.serverMeshProfile.Revision {
			a.gw.serverMeshProfile = out
		}
		reconciledOther := !meshProfilesVisuallyEqual(next, out)
		if meshProfilesVisuallyEqual(next, a.gw.meshProfile) && out.Revision >= a.gw.meshProfile.Revision {
			a.gw.meshProfile = out
			a.gw.meshProfileLoaded = true
		}
		a.gw.mu.Unlock()
		if reconciledOther {
			a.applyServerMeshProfileLive(out)
		}
		return
	}
	if a.gw.meshProfilePushing {
		a.gw.meshProfilePending = true
		a.gw.mu.Unlock()
		return
	}
	a.gw.meshProfilePushing = true
	a.gw.meshProfilePending = false
	a.gw.mu.Unlock()

	a.runAgentRPC(func() {
		for {
			curGW := a.gateway()
			a.gw.mu.Lock()
			if curGW == nil || !a.gw.meshProfileLoaded {
				a.gw.meshProfilePushing = false
				a.gw.meshProfilePending = false
				a.gw.mu.Unlock()
				return
			}
			profile := a.gw.meshProfile
			reqBase := a.gw.serverMeshProfile
			if reqBase.Version == 0 {
				reqBase = profile
			}
			a.gw.meshProfilePending = false
			a.gw.mu.Unlock()

			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			var out kongd.MeshProfile
			_, err := curGW.CallNode(ctx, "", "config.mesh.set", map[string]any{"profile": profile, "base": reqBase}, &out)
			cancel()

			var syncOut *kongd.MeshProfile
			a.gw.mu.Lock()
			if err == nil {
				if out.Revision >= a.gw.serverMeshProfile.Revision {
					a.gw.serverMeshProfile = out
				}
				if !a.gw.meshProfilePending {
					if out.Revision >= a.gw.meshProfile.Revision {
						a.gw.meshProfile = out
						a.gw.meshProfileLoaded = true
					}
					if !meshProfilesVisuallyEqual(profile, out) {
						copied := out
						syncOut = &copied
					}
				}
			}
			if !a.gw.meshProfilePending {
				a.gw.meshProfilePushing = false
				a.gw.mu.Unlock()
				if syncOut != nil {
					a.postHubUIUpdate(func() {
						a.applyServerMeshProfileLive(*syncOut)
					})
				}
				return
			}
			a.gw.mu.Unlock()
		}
	})
}

// pushNodeConfigToGatewayAsync updates machine-local NodeConfig on target nodeID.
func (a *app) pushNodeConfigToGatewayAsync(nodeID string, nc kongd.NodeConfig, apiKey *string, clearAPIKey bool, onDone func(kongd.NodeConfig, error)) {
	if a == nil {
		return
	}
	gw := a.gateway()
	if gw == nil {
		if onDone != nil {
			onDone(nc, context.Canceled)
		}
		return
	}
	target := a.targetNodeID(nodeID)
	payload := map[string]any{"config": nc}
	if apiKey != nil && strings.TrimSpace(*apiKey) != "" {
		payload["translation_api_key"] = strings.TrimSpace(*apiKey)
	}
	if clearAPIKey {
		payload["clear_translation_api_key"] = true
	}
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var out kongd.NodeConfig
		_, err := gw.CallNode(ctx, target, "config.node.set", payload, &out)
		if err == nil {
			if len(nc.Integrations.FavoriteModels) > 0 && len(out.Integrations.FavoriteModels) == 0 {
				out.Integrations.FavoriteModels = append([]string(nil), nc.Integrations.FavoriteModels...)
			}
			a.storeNodeConfig(nodeID, out)
		}
		if err == nil && target == "" {
			favs := append([]string(nil), out.Integrations.FavoriteModels...)
			a.postHubUIUpdate(func() {
				a.prefs.Interface.FavoriteModels = favs
				if onDone != nil {
					onDone(out, nil)
				}
			})
			return
		}
		if onDone != nil {
			a.postHubUIUpdate(func() {
				onDone(out, err)
			})
		}
	})
}

// fetchNodeConfigAsync fetches authoritative NodeConfig for target nodeID via config.node.get.
func (a *app) fetchNodeConfigAsync(nodeID string, onDone func(kongd.NodeConfig, error)) {
	if a == nil {
		return
	}
	gw := a.gateway()
	if gw == nil {
		return
	}
	target := a.targetNodeID(nodeID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var out kongd.NodeConfig
		_, err := gw.CallNode(ctx, target, "config.node.get", struct{}{}, &out)
		if err == nil {
			a.storeNodeConfig(nodeID, out)
		}
		if err == nil && target == "" {
			favs := append([]string(nil), out.Integrations.FavoriteModels...)
			a.postHubUIUpdate(func() {
				a.prefs.Interface.FavoriteModels = favs
				if onDone != nil {
					onDone(out, nil)
				}
			})
			return
		}
		if onDone != nil {
			a.postHubUIUpdate(func() {
				onDone(out, err)
			})
		}
	}()
}

// applyServerMeshProfileLive projects an authoritative MeshProfile pushed by
// the server (via server.bootstrap or mesh_profile_changed) onto live UI state
// without echoing another config.mesh.set back to the server.
func (a *app) applyServerMeshProfileLive(mp kongd.MeshProfile) {
	if a == nil {
		return
	}
	kongd.NormalizeMeshProfile(&mp)
	a.gw.mu.Lock()
	if mp.Revision > a.gw.serverMeshProfile.Revision || !a.gw.meshProfileLoaded {
		a.gw.serverMeshProfile = mp
	}
	if a.gw.meshProfileLoaded && meshProfilesVisuallyEqual(a.gw.meshProfile, mp) && mp.Revision <= a.gw.meshProfile.Revision {
		a.gw.mu.Unlock()
		return
	}
	a.gw.meshProfile = mp
	a.gw.meshProfileLoaded = true
	a.gw.mu.Unlock()

	applyMeshProfileToPrefs(&a.prefs, mp)
	a.material = a.prefs.Interface.Material
	a.density = a.prefs.Interface.Density
	a.paneStyle = 1 - a.density
	a.motion = a.prefs.Interface.Motion
	a.metalPerf.motionSeg = motionToSegmentIndex(motionMode(a.motion))
	a.sidebarWidth = a.prefs.Interface.SidebarWidth
	a.invalidateThemeCache()
	if a.winLifecycle.runtimeReady && mygo.App.IsReady() {
		a.syncNativeAppearance()
	}
	a.applyTerminalSettingsLive()
	a.applyPersonalIrohRelaysToClient()
	a.syncDiagnosticsCollection()
	a.syncMetalHUDWindows()
	a.invalidateAllWindows()
}

func (a *app) invalidateSettingsViews() {
	if a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed() {
		a.winLifecycle.settingsWin.Invalidate()
	}
	if a.win != nil && !a.win.IsDestroyed() {
		a.win.Invalidate()
	}
}

func (a *app) ensureNodeConfigLoadedAsync(serverID string, force bool) {
	sid := normalizeServerID(serverID)
	if !a.hasControlBackendFor(sid) {
		return
	}
	if !force {
		if _, ok := a.nodeConfigFor(sid); ok {
			return
		}
	}
	a.fetchNodeConfigAsync(sid, func(_ kongd.NodeConfig, err error) {
		if err != nil {
			return
		}
		a.invalidateSettingsViews()
		a.invalidateAllWindows()
	})
}

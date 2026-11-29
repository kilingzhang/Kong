package settings

import (
	"context"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
)

type fakeHost struct {
	prefs         prefs.Preferences
	material      int
	density       int
	paneStyle     int
	motion        int
	motionSeg     int
	desktop       bool
	touch         bool
	viewport      kit.ViewportProfile
	backOffset    ui.Point
	errorText     string
	targetID      string
	numTargets    int
	remoteHosts   bool
	localConn     bool
	controlOK     bool
	resourceProt  bool
	creationOK    bool
	projects      []agentproto.Project
	archived      []agentproto.Session
	active        []agentproto.Session
	wtSettings    agentproto.WorktreeSettings
	notifPerm     string
	notifProblem  string
	notifErr      error
	resetCalled   int
	appIconCalled int
	openedSession string
	deletedIDs    []string
	unarchivedIDs []string
	detailScroll  ui.ScrollState
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		prefs:      prefs.Default(),
		material:   1,
		density:    0,
		paneStyle:  1,
		desktop:    true,
		targetID:   kit.LocalServerID,
		numTargets: 1,
		controlOK:  true,
		viewport:   kit.ViewportProfile{WindowW: 900, WindowH: 640, UsableW: 900},
		wtSettings: agentproto.DefaultWorktreeSettings(),
	}
}

func (f *fakeHost) Prefs() *prefs.Preferences { return &f.prefs }
func (f *fakeHost) AppearanceMirrors() (*int, *int, *int, *int, *int) {
	return &f.material, &f.density, &f.paneStyle, &f.motion, &f.motionSeg
}
func (f *fakeHost) PreferencesChanged()            {}
func (f *fakeHost) UpdatePreferencesChanged()      {}
func (f *fakeHost) FollowUpBehavior() string       { return f.prefs.Interface.FollowUpBehavior }
func (f *fakeHost) AppVersion() string             { return "1.0.0-test" }
func (f *fakeHost) PlatformDesktop() bool          { return f.desktop }
func (f *fakeHost) UsesTouchUI(_ *ui.Context) bool { return f.touch }
func (f *fakeHost) Viewport() kit.ViewportProfile  { return f.viewport }
func (f *fakeHost) EnsureViewport(_ *ui.Context) kit.ViewportProfile {
	return f.viewport
}
func (f *fakeHost) TouchControlSize(_ *ui.Context, base float32) float32 { return base }
func (f *fakeHost) MotionDisabled(_ *ui.Context) bool                    { return f.motion == int(kit.MotionOff) }
func (f *fakeHost) PillMotionDisabled(_ *ui.Context) bool                { return f.motion == int(kit.MotionOff) }
func (f *fakeHost) GestureNavAnim(_ *ui.Context) ui.Animation            { return ui.Animation{} }
func (f *fakeHost) ScrollGlideAnim() ui.Animation                        { return ui.Animation{} }
func (f *fakeHost) TouchHapticSelection(_ *ui.Context)                   {}
func (f *fakeHost) TouchHapticLight(_ *ui.Context)                       {}
func (f *fakeHost) EffectiveLocale(_ *ui.Context) string {
	if f.prefs.Interface.Language != "" {
		return f.prefs.Interface.Language
	}
	return "en"
}
func (f *fakeHost) Tx(c *ui.Context) locales.Messages {
	return locales.In(f.EffectiveLocale(c))
}
func (f *fakeHost) PaletteFor(dark bool) kit.Palette { return kit.Colors(dark) }
func (f *fakeHost) ApplyTheme(c *ui.Context) (*ui.Theme, kit.Palette, kit.UIMetrics) {
	t := c.Theme()
	return t, kit.Colors(t.Dark), kit.Metrics(f.density == 1)
}
func (f *fakeHost) RegisterShortcuts(_ *ui.Context)                        {}
func (f *fakeHost) ShortcutSettingsDidNavigate()                           {}
func (f *fakeHost) CancelShortcutRecording()                               {}
func (f *fakeHost) ShortcutConfigurationMenu(_ *ui.Context)                {}
func (f *fakeHost) ConfigureAdaptiveDialog(_ *ui.Context, _, _ ui.Element, _ float32) (bool, float32) {
	return false, 0
}
func (f *fakeHost) StyleAdaptiveDialogPanel(_ *ui.Context, _ ui.Element, _ AdaptiveDialogPanelOpts) {
}
func (f *fakeHost) BindAdaptiveSheetGesture(_ *ui.Context, _, _ ui.Element, _ AdaptiveSheetGestureOpts) bool {
	return false
}
func (f *fakeHost) InvalidateAllWindows()                                           {}
func (f *fakeHost) RefreshMain()                                                    {}
func (f *fakeHost) MarkVisibleActiveSessionRead()                                   {}
func (f *fakeHost) CloseSettingsWindow()                                            {}
func (f *fakeHost) ShowMainWindow()                                                 {}
func (f *fakeHost) BindActivePaneToSession(_ string)                                {}
func (f *fakeHost) BackOffset() *ui.Point                                           { return &f.backOffset }
func (f *fakeHost) RenderSettingsOverlaysExtra(_ *ui.Context, _ kit.Palette, _ bool) {}
func (f *fakeHost) RenderStandaloneChromeOverlays(_ *ui.Context, _ *ui.Theme, _ kit.Palette) {
}
func (f *fakeHost) SettingsErrorText(_ locales.Messages) string                    { return f.errorText }
func (f *fakeHost) ClearSettingsError()                                            { f.errorText = "" }
func (f *fakeHost) EffectiveSettingsTarget() string                                { return f.targetID }
func (f *fakeHost) SettingsPreviewServerID() string                                { return f.targetID }
func (f *fakeHost) RefreshActiveSettingsTargetData(_ bool)                         {}
func (f *fakeHost) RenderSettingsTargetHeaderPill(_ *ui.Context, _ kit.Palette, _ locales.Messages) {
}
func (f *fakeHost) RenderSettingsTargetBanner(_ *ui.Context, _ kit.Palette, _ ui.Color, _ locales.Messages) {
}
func (f *fakeHost) HasRemoteHosts() bool                                  { return f.remoteHosts }
func (f *fakeHost) HasIngressGatewayTarget() bool                         { return false }
func (f *fakeHost) LocalServerConnStatus() (bool, bool)                   { return f.localConn, false }
func (f *fakeHost) RemoteConnStatus(_ string) (bool, bool, bool)          { return false, false, false }
func (f *fakeHost) AutoCheckCLIRuntimesForServerAsync(_ string)           {}
func (f *fakeHost) CategoryScrollState(_ string) *ui.ScrollState          { return &f.detailScroll }
func (f *fakeHost) TargetSupportsResourceProtection(_ string) bool        { return f.resourceProt }
func (f *fakeHost) TargetSupportsCreationMode(_ string) bool              { return f.creationOK }
func (f *fakeHost) NumDeviceTargets(_ locales.Messages) int               { return f.numTargets }
func (f *fakeHost) RenderScheduledTasksCategory(_ *ui.Context, _ kit.Palette, _ ui.Color) {}
func (f *fakeHost) RenderDevicesCategory(_ *ui.Context, _ kit.Palette, _ ui.Color)        {}
func (f *fakeHost) RenderCreationSettings(_ *ui.Context, _ kit.Palette, _ ui.Color)       {}
func (f *fakeHost) RenderCreationWorkshopSubpage(_ *ui.Context, _ kit.Palette, _ ui.Color) {}
func (f *fakeHost) RenderSystemDebugAdvancedSection(_ *ui.Context, _ kit.Palette, _ ui.Color) {
}
func (f *fakeHost) RenderPendingCrashBanner(_ *ui.Context, _ kit.Palette)             {}
func (f *fakeHost) RenderLogsSummaryRows(_ *ui.Context, _ kit.Palette)                {}
func (f *fakeHost) RenderUpdatesSubpage(_ *ui.Context, _ kit.Palette, _ ui.Color)     {}
func (f *fakeHost) RenderUpdatesSettingsCard(_ *ui.Context, _ kit.Palette, _ ui.Color, _ bool) {
}
func (f *fakeHost) UpdateStatusDetail(_ locales.Messages) string { return "Up to date" }
func (f *fakeHost) UpdatePhase() (bool, bool)                    { return false, false }
func (f *fakeHost) CheckForUpdatesInteractive()                  {}
func (f *fakeHost) UpdateAutomationOptions(_ locales.Messages) []kit.SelectOption {
	return nil
}
func (f *fakeHost) RenderShortcutSettings(_ *ui.Context, _ kit.Palette, _ ui.Color)          {}
func (f *fakeHost) RenderThemesSingleStripSection(_ *ui.Context, _ kit.Palette, _ ui.Color)  {}
func (f *fakeHost) RenderCustomThemesAdvancedCard(_ *ui.Context, _ kit.Palette, _ ui.Color)  {}
func (f *fakeHost) RenderCLIRuntimesMainSection(_ *ui.Context, _ kit.Palette, _ ui.Color)    {}
func (f *fakeHost) RenderCLIRuntimeSingleSubpage(_ *ui.Context, _ kit.Palette, _ ui.Color, _ string) {
}
func (f *fakeHost) RenderCLIRuntimesUpdatePolicyRow(_ *ui.Context, _ kit.Palette)            {}
func (f *fakeHost) RenderClaudeAccountMainSection(_ *ui.Context, _ kit.Palette, _ ui.Color)  {}
func (f *fakeHost) RenderClaudeAccountAdvancedSection(_ *ui.Context, _ kit.Palette, _ ui.Color) {
}
func (f *fakeHost) RenderAntigravityAccountSettingsSection(_ *ui.Context, _ kit.Palette, _ ui.Color) {
}
func (f *fakeHost) RenderExecutionProfilesSettingsSection(_ *ui.Context, _ kit.Palette, _ ui.Color, _ bool) {
}
func (f *fakeHost) RefreshRemoteDeviceIntegrationsAsync(_ string, _ bool)                     {}
func (f *fakeHost) RenderArtideckPluginSubpage(_ *ui.Context, _ kit.Palette, _ ui.Color)     {}
func (f *fakeHost) RenderTranslationSettingsMainCard(_ *ui.Context, _ kit.Palette, _ ui.Color) {
}
func (f *fakeHost) RenderTranslationSettingsAdvancedCard(_ *ui.Context, _ kit.Palette, _ ui.Color) {
}
func (f *fakeHost) EnsureTranslationSettingsDrafts(_ string, _ *prefs.Preferences)            {}
func (f *fakeHost) RenderExtensionBundlesSummaryRows(_ *ui.Context, _ kit.Palette)            {}
func (f *fakeHost) RenderMobileDevicesMainSection(_ *ui.Context, _ kit.Palette, _ ui.Color, _ bool) {
}
func (f *fakeHost) RenderMobileDeviceSourcesSection(_ *ui.Context, _ kit.Palette, _ ui.Color, _ bool) {
}
func (f *fakeHost) RenderMobileDevicesSummaryRow(_ *ui.Context, _ kit.Palette)                {}
func (f *fakeHost) RenderTranslationSummaryRow(_ *ui.Context, _ kit.Palette)                  {}
func (f *fakeHost) RenderKongCLISettingsRow(_ *ui.Context, _ kit.Palette) bool                { return false }
func (f *fakeHost) RenderTerminalMainSection(_ *ui.Context, _ kit.Palette, _ ui.Color, _ bool) {
}
func (f *fakeHost) RenderTerminalAdvancedSection(_ *ui.Context, _ kit.Palette, _ ui.Color, _ bool) {
}
func (f *fakeHost) TerminalSummaryText(_ locales.Messages) string { return "System" }
func (f *fakeHost) SetLanguage(lang string)                       { f.prefs.Interface.Language = lang }
func (f *fakeHost) UpdateAppIcon()                                { f.appIconCalled++ }
func (f *fakeHost) ContentFontSizeFloat() float32                 { return float32(f.prefs.Interface.FontSize) }
func (f *fakeHost) ResolvedUIZoom() float32                       { return 1 }
func (f *fakeHost) ContentMaxWidthSetting() float64               { return 840 }
func (f *fakeHost) ContentMaxWidthBounds() (float64, float64, float64) {
	return 640, 1400, 20
}
func (f *fakeHost) ContentWidthDisplay(_ locales.Messages) string { return "840" }
func (f *fakeHost) HasCustomTypography() bool                     { return false }
func (f *fakeHost) ResetTypography()                              {}
func (f *fakeHost) ResetAllSettingsForTarget(_ string, _ time.Time) {
	f.resetCalled++
}
func (f *fakeHost) CodexBinaryStateForTarget(_ string) agentproto.ProviderBinaryState {
	return agentproto.ProviderBinaryState{}
}
func (f *fakeHost) SyncAgentExperimentalSettings()  {}
func (f *fakeHost) SyncAgentArchivePolicySettings() {}
func (f *fakeHost) NotificationPermission() (string, string, error) {
	return f.notifPerm, f.notifProblem, f.notifErr
}
func (f *fakeHost) RunNotificationPermissionAction(_ *ui.Context)                   {}
func (f *fakeHost) NotificationPreferencesChanged()                                 {}
func (f *fakeHost) PreviewNotificationSound(_ *ui.Context, _ *prefs.NotificationPreferences, _ string) {
}
func (f *fakeHost) SetNotificationPositionPreview(_ int, _, _ string)               {}
func (f *fakeHost) RenderNotificationStatusGlyph(_ *ui.Context, _ kit.Palette, _ string) {
}
func (f *fakeHost) EnsureArchivedSessionsLoadedAsync(_ string)                      {}
func (f *fakeHost) ArchivedSessionsIndex() (uint64, []agentproto.Session, int) {
	return 1, f.archived, len(f.projects)
}
func (f *fakeHost) FindProject(projectID string) (agentproto.Project, bool) {
	for _, p := range f.projects {
		if p.ID == projectID {
			return p, true
		}
	}
	return agentproto.Project{}, false
}
func (f *fakeHost) FindSessionAny(sessionID string) (agentproto.Session, bool) {
	for _, s := range f.archived {
		if s.ID == sessionID {
			return s, true
		}
	}
	return agentproto.Session{}, false
}
func (f *fakeHost) ProjectDisplayName(_ locales.Messages, proj agentproto.Project) string {
	return proj.Name
}
func (f *fakeHost) ServerLabel(serverID string) string                    { return serverID }
func (f *fakeHost) SessionCopyID(sess agentproto.Session) string          { return sess.ID }
func (f *fakeHost) AttachContextMenuLazy(_ *ui.Context, _ kit.Palette, _ ui.Element, _, _ string, _ func() []ContextActionItem) {
}
func (f *fakeHost) RenderProjectMonogram(_ *ui.Context, _ ProjectMonogramOpts) {}
func (f *fakeHost) UnarchiveSessions(ids []string)                             { f.unarchivedIDs = append(f.unarchivedIDs, ids...) }
func (f *fakeHost) OpenArchivedSession(sessionID string, afterDone func()) {
	f.openedSession = sessionID
	if afterDone != nil {
		afterDone()
	}
}
func (f *fakeHost) SessionNeedsOrphanWorktreeConfirm(_ string) bool          { return false }
func (f *fakeHost) RequestDeleteSessionWithWorktreeCheck(_ string)           {}
func (f *fakeHost) DeleteSessions(ids []string)                              { f.deletedIDs = append(f.deletedIDs, ids...) }
func (f *fakeHost) HasControlBackendFor(_ string) bool                       { return f.controlOK }
func (f *fakeHost) ServerGenFor(_ string) uint64                             { return 1 }
func (f *fakeHost) ProjectsOnServer(_ string) []agentproto.Project           { return f.projects }
func (f *fakeHost) SelectedProjectID() string                                { return "" }
func (f *fakeHost) ProviderListExternalThreads(_, _ string, _ func([]agentproto.ExternalThreadCandidate, error)) {
}
func (f *fakeHost) IsSyncExternalThreadsActive(_ string) bool                { return false }
func (f *fakeHost) ProviderSyncExternalThreads(_, _ string, _ []string, _ func(int, error)) {
}
func (f *fakeHost) GatewayKey() any                                          { return "gw" }
func (f *fakeHost) RunServerMain(fn func())                                  { fn() }
func (f *fakeHost) CallResourceProtection(_ context.Context, _, _ string, _, _ any) error {
	return nil
}
func (f *fakeHost) AllSessionsIndex() ([]agentproto.Session, []agentproto.Session) {
	return f.active, f.archived
}
func (f *fakeHost) MonoFontFamily() string                              { return "SF Mono" }
func (f *fakeHost) AgentUserProjects() []agentproto.Project             { return f.projects }
func (f *fakeHost) ResolvedWorktreeSettingsForProject(_ string) agentproto.ResolvedWorktreeSettings {
	return agentproto.ResolvedWorktreeSettings{}
}
func (f *fakeHost) CurrentWorktreeSettingsForServer(_ string) agentproto.WorktreeSettings {
	return f.wtSettings
}
func (f *fakeHost) SaveWorktreeSettingsChangeForServer(_ string, next agentproto.WorktreeSettings) {
	f.wtSettings = next
}
func (f *fakeHost) FetchWorktreeSettingsForServer(_ string)                  {}
func (f *fakeHost) HasWorktreeSettingsSaveHook() bool                        { return false }
func (f *fakeHost) RunWorktreeCleanupNow(_, _ string, _ func(agentproto.WorktreeCleanupReport)) {
}

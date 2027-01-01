package settings

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

type fakeHost struct {
	taskRuns                 []agentproto.Session
	keptFiles                int64
	devices                  []kit.DeviceSummary
	confirmTitle             string // the last question asked before something is deleted
	confirmYes               func()
	botAlerts, alertsRefused bool
	alertSettingsOpened      int
	modelPopover             *ModelEffortPopoverOpts // the last one drawn
	prefs                    prefs.Preferences
	material                 int
	density                  int
	paneStyle                int
	motion                   int
	motionSeg                int
	sidebarWidth             float32
	desktop                  bool
	viewport                 kit.ViewportProfile
	errorText                string
	targetID                 string
	remoteHosts              bool
	localConn                bool
	controlOK                bool
	resourceProt             bool
	creationOK               bool
	projects                 []agentproto.Project
	archived                 []agentproto.Session
	active                   []agentproto.Session
	groups                   map[string]string
	wtSettings               agentproto.WorktreeSettings
	notifPerm                string
	notifProblem             string
	notifErr                 error
	appIconCalled            int
	openedSession            string
	bots                     *agentchat.BotsController
	sentToPrimary            []string
	introOpened              int
	deletedIDs               []string
	unarchivedIDs            []string
	detailScroll             ui.ScrollState

	nodeOS        string
	nodeConfigs   map[string]kongproto.NodeConfig
	callNodeFn    func(ctx context.Context, serverID, method string, params, out any) error
	themes        []prefs.AppTheme
	selectedTheme prefs.AppTheme
	deletedThemes []string
	schedAway     []string
	schedPage     bool
	schedTasks    map[string]ScheduledTasksServerSnapshot
	kongCLI       map[string]KongCLIStatusSnapshot
	serverRT      gateway.ServerRuntime
	providerStat  agentchat.ProviderStatusState
	claude        agentproto.ClaudeStatus
	agyStatus     agentproto.AntigravityStatus
	agyLoaded     bool
	codexBin      agentchat.CodexBinUIState
	codexStatus   agentproto.DaemonStatus
	codexLoaded   bool
	agyBinary     agentproto.ProviderBinaryState
	agyBin        agentchat.AgyBinUIState
	extBin        gateway.ExtCLIBinState
	toasts        []string
	openedURLs    []string
	rateLimits    []struct {
		serverID string
		lim      kongproto.ProviderAccountLimits
	}
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		prefs:        prefs.Default(),
		material:     1,
		density:      0,
		paneStyle:    1,
		sidebarWidth: kit.Metrics(false).SidebarWidth,
		desktop:      true,
		targetID:     kit.LocalServerID,
		controlOK:    true,
		viewport:     kit.ViewportProfile{WindowW: 900, WindowH: 640, UsableW: 900},
		wtSettings:   agentproto.DefaultWorktreeSettings(),
		extBin:       gateway.NewExtCLIBinState(),
	}
}

func (f *fakeHost) GWMgr() *gateway.Manager { return nil }
func (f *fakeHost) KeptFilesUse() (int64, bool) {
	return f.keptFiles, true
}
func (f *fakeHost) ClearKeptFiles() { f.keptFiles = 0 }
func (f *fakeHost) ProviderRuntime() ProviderRuntime {
	return ProviderRuntime{
		Server:       &f.serverRT,
		ProviderStat: &f.providerStat,
		Claude:       &f.claude,
		CodexBin:     &f.codexBin,
		AgyBinary:    &f.agyBinary,
		AgyBin:       &f.agyBin,
		ExtBin:       &f.extBin,
		SidebarWidth: &f.sidebarWidth,
	}
}

func (f *fakeHost) Prefs() *prefs.Preferences { return &f.prefs }
func (f *fakeHost) AppearanceMirrors() (*int, *int, *int, *int, *int) {
	return &f.material, &f.density, &f.paneStyle, &f.motion, &f.motionSeg
}
func (f *fakeHost) PreferencesChanged()           {}
func (f *fakeHost) UpdatePreferencesChanged()     {}
func (f *fakeHost) FollowUpBehavior() string      { return f.prefs.Interface.FollowUpBehavior }
func (f *fakeHost) AppVersion() string            { return "1.0.0-test" }
func (f *fakeHost) PlatformDesktop() bool         { return f.desktop }
func (f *fakeHost) Viewport() kit.ViewportProfile { return f.viewport }
func (f *fakeHost) EffectiveLocale() string {
	if f.prefs.Interface.Language != "" {
		return f.prefs.Interface.Language
	}
	return "en"
}
func (f *fakeHost) Msg() locales.Messages {
	loc := f.prefs.Interface.Language
	if loc == "" {
		loc = "en"
	}
	return locales.In(loc)
}
func (f *fakeHost) Tx() locales.Messages {
	return locales.In(f.EffectiveLocale())
}
func (f *fakeHost) PaletteFor(dark bool) kit.Palette { return kit.Colors(dark) }
func (f *fakeHost) WindowTheme() (*ui.Theme, kit.Palette, kit.UIMetrics) {
	c := ui.Current()
	t := c.Theme()
	return t, kit.Colors(t.Dark), kit.Metrics(f.density == 1)
}
func (f *fakeHost) RegisterShortcuts()            {}
func (f *fakeHost) ShortcutSettingsDidNavigate()  {}
func (f *fakeHost) CancelShortcutRecording()      {}
func (f *fakeHost) SyncShortcutsMenu()            {}
func (f *fakeHost) ShortcutConfigurationMenu()    {}
func (f *fakeHost) InvalidateAllWindows()         {}
func (f *fakeHost) InvalidateSettingsWindow()     {}
func (f *fakeHost) PostHubUIUpdate(fn func())     { fn() }
func (f *fakeHost) MarkVisibleActiveSessionRead() {}
func (f *fakeHost) OpenSettings()                 {}
func (f *fakeHost) CloseSettingsWindow()          {}
func (f *fakeHost) Bots() *agentchat.BotsController {
	if f.bots == nil {
		f.bots = agentchat.NewBotsController(&fakeBotsHost{})
	}
	return f.bots
}
func (f *fakeHost) SendToPrimaryBot(text string) bool {
	f.sentToPrimary = append(f.sentToPrimary, text)
	return true
}
func (f *fakeHost) MeetBot()                         { f.introOpened++ }
func (f *fakeHost) FormatBotError(err error) string  { return err.Error() }
func (f *fakeHost) BotAlerts() (shown, refused bool) { return f.botAlerts, f.alertsRefused }
func (f *fakeHost) OpenBotAlertSettings()            { f.alertSettingsOpened++ }
func (f *fakeHost) SetBotAlertsOff(off bool)         { f.prefs.Notifications.BotAlertsOff = off }
func (f *fakeHost) ShowMainWindow()                  {}
func (f *fakeHost) BindActivePaneToSession(_ string) {}
func (f *fakeHost) QueueToast(kind, title, body string) {
	f.toasts = append(f.toasts, kind+":"+title+":"+body)
}
func (f *fakeHost) OpenInternalBrowserURL(serverID, rawURL string) {
	f.openedURLs = append(f.openedURLs, serverID+"|"+rawURL)
}
func (f *fakeHost) RenderSettingsOverlaysExtra(_ kit.Palette, _ bool) {}
func (f *fakeHost) RenderStandaloneChromeOverlays(_ *ui.Theme, _ kit.Palette) {
}
func (f *fakeHost) SettingsErrorText(_ locales.Messages) string  { return f.errorText }
func (f *fakeHost) ClearSettingsError()                          { f.errorText = "" }
func (f *fakeHost) HasRemoteHosts() bool                         { return f.remoteHosts }
func (f *fakeHost) HasIngressGatewayTarget() bool                { return false }
func (f *fakeHost) LocalServerConnStatus() (bool, bool)          { return f.localConn, false }
func (f *fakeHost) RemoteConnStatus(_ string) (bool, bool, bool) { return false, false, false }

func (f *fakeHost) CategoryScrollState(_ string) *ui.ScrollState                 { return &f.detailScroll }
func (f *fakeHost) TargetSupportsResourceProtection(_ string) bool               { return f.resourceProt }
func (f *fakeHost) TargetSupportsCreationMode(_ string) bool                     { return f.creationOK }
func (f *fakeHost) RenderDevicesCategory(_ kit.Palette, _ style.Color, _ string) {}
func (f *fakeHost) DevicesPageTitle(_ locales.Messages, subpage string) string {
	return "title of " + subpage
}
func (f *fakeHost) ReachableDevices(_ locales.Messages, _ kit.Palette) []kit.DeviceSummary {
	return f.devices
}
func (f *fakeHost) DiscoverRemoteHostsAsync()     {}
func (f *fakeHost) EnsureRemoteHostStatus(_ bool) {}
func (f *fakeHost) OpenDeviceConfirmModal(title, _, _ string, yes func()) {
	f.confirmTitle, f.confirmYes = title, yes
}
func (f *fakeHost) ApplyServerMeshProfileLive(_ kongproto.MeshProfile) {}
func (f *fakeHost) ApplyRemoteWorktreeSettings(_ string, _ agentproto.WorktreeSettings) {
}
func (f *fakeHost) RenderCreationSettings(_ kit.Palette, _ style.Color)        {}
func (f *fakeHost) RenderCreationWorkshopSubpage(_ kit.Palette, _ style.Color) {}
func (f *fakeHost) RenderSystemDebugAdvancedSection(_ kit.Palette, _ style.Color) {
}
func (f *fakeHost) RenderPendingCrashBanner(_ kit.Palette)            {}
func (f *fakeHost) RenderLogsSummaryRows(_ kit.Palette)               {}
func (f *fakeHost) RenderUpdatesSubpage(_ kit.Palette, _ style.Color) {}
func (f *fakeHost) RenderUpdatesSettingsCard(_ kit.Palette, _ style.Color, _ bool) {
}
func (f *fakeHost) UpdateStatusDetail(_ locales.Messages) string { return "Up to date" }
func (f *fakeHost) UpdatePhase() (bool, bool)                    { return false, false }
func (f *fakeHost) CheckForUpdatesInteractive()                  {}
func (f *fakeHost) UpdateAutomationOptions(_ locales.Messages) []kit.SelectOption {
	return nil
}
func (f *fakeHost) RenderShortcutSettings(_ kit.Palette, _ style.Color) {}
func (f *fakeHost) RenderTranslationSettingsMainCard(_ kit.Palette, _ style.Color) {
}
func (f *fakeHost) RenderTranslationSettingsAdvancedCard(_ kit.Palette, _ style.Color) {
}
func (f *fakeHost) EnsureTranslationSettingsDrafts(_ string) {}
func (f *fakeHost) TranslationPluginEnabled(_ string) bool   { return false }
func (f *fakeHost) RenderMobileDevicesMainSection(_ kit.Palette, _ style.Color, _ bool) {
}
func (f *fakeHost) RenderMobileDeviceSourcesSection(_ kit.Palette, _ style.Color, _ bool) {
}
func (f *fakeHost) RenderMobileDevicesSummaryRow(_ kit.Palette) {}
func (f *fakeHost) RenderTranslationSummaryRow(_ kit.Palette)   {}
func (f *fakeHost) SetLanguage(lang string)                     { f.prefs.Interface.Language = lang }
func (f *fakeHost) UpdateAppIcon()                              { f.appIconCalled++ }
func (f *fakeHost) ContentFontSizeFloat() float32               { return float32(f.prefs.Interface.FontSize) }
func (f *fakeHost) ResolvedUIZoom() float32                     { return 1 }
func (f *fakeHost) ContentMaxWidthSetting() float64             { return 840 }
func (f *fakeHost) ContentMaxWidthBounds() (float64, float64, float64) {
	return 640, 1400, 20
}
func (f *fakeHost) ContentWidthDisplay(_ locales.Messages) string { return "840" }
func (f *fakeHost) HasCustomTypography() bool                     { return false }
func (f *fakeHost) ResetTypography()                              {}
func (f *fakeHost) SyncAgentExperimentalSettings()                {}
func (f *fakeHost) SyncAgentArchivePolicySettings()               {}
func (f *fakeHost) RefreshAgentArchivePolicyAsync()               {}
func (f *fakeHost) RefreshAgentExperimentalStatusAsync()          {}
func (f *fakeHost) EnsureNodeConfigLoadedAsync(_ string, _ bool)  {}
func (f *fakeHost) MutateNodeConfigAsync(serverID string, mutate func(*kongproto.NodeConfig)) {
	f.MutateNodeConfigWithCallback(serverID, mutate, nil)
}
func (f *fakeHost) MutateNodeConfigWithCallback(serverID string, mutate func(*kongproto.NodeConfig), onDone func(kongproto.NodeConfig, error)) {
	if f.nodeConfigs == nil {
		f.nodeConfigs = make(map[string]kongproto.NodeConfig)
	}
	sid := kit.NormalizeServerID(serverID)
	nc, ok := f.nodeConfigs[sid]
	if !ok {
		nc = kongproto.DefaultNodeConfig(kongproto.ServerSettings{})
	}
	nc = kongproto.CloneNodeConfig(nc)
	if mutate != nil {
		mutate(&nc)
	}
	for i := range nc.AI.Providers {
		if nc.AI.Providers[i].ClearAPIKey {
			nc.AI.Providers[i].HasAPIKey = false
		} else if nc.AI.Providers[i].APIKey != "" {
			nc.AI.Providers[i].HasAPIKey = true
		}
	}
	if nc.AI.SystemOne.ClearToken {
		nc.AI.SystemOne.HasToken = false
	} else if nc.AI.SystemOne.Token != "" {
		nc.AI.SystemOne.HasToken = true
	}
	kongproto.StripNodeConfigSecrets(&nc)
	kongrpc.NormalizeNodeConfig(&nc)
	f.nodeConfigs[sid] = nc
	if onDone != nil {
		onDone(kongproto.CloneNodeConfig(nc), nil)
	}
}
func (f *fakeHost) CallServerNode(ctx context.Context, serverID, method string, params, out any) error {
	if f.callNodeFn != nil {
		return f.callNodeFn(ctx, serverID, method, params, out)
	}
	return nil
}
func (f *fakeHost) CodexStatusForServer(_ string) (agentproto.DaemonStatus, bool) {
	return f.codexStatus, f.codexLoaded
}
func (f *fakeHost) CodexLoadingForServer(_ string) bool       { return false }
func (f *fakeHost) RefreshCodexStatusForServerAsync(_ string) {}
func (f *fakeHost) ApplyCodexStatus(_ string, _ agentproto.DaemonStatus) {
}
func (f *fakeHost) AntigravityStatusForServer(_ string) (agentproto.AntigravityStatus, bool) {
	return f.agyStatus, f.agyLoaded
}
func (f *fakeHost) AntigravityLoadingForServer(_ string) bool                       { return false }
func (f *fakeHost) ApplyAntigravityStatus(_ string, _ agentproto.AntigravityStatus) {}
func (f *fakeHost) RefreshAntigravityStatusForServerAsync(_ string)                 {}
func (f *fakeHost) ApplyUsageRateLimitsEvent(serverID string, lim kongproto.ProviderAccountLimits) {
	f.rateLimits = append(f.rateLimits, struct {
		serverID string
		lim      kongproto.ProviderAccountLimits
	}{serverID: serverID, lim: lim})
}
func (f *fakeHost) NodeConfigFor(serverID string) (kongproto.NodeConfig, bool) {
	if f.nodeConfigs == nil {
		return kongproto.NodeConfig{}, false
	}
	nc, ok := f.nodeConfigs[serverID]
	return nc, ok
}
func (f *fakeHost) SaveTerminalNodeShell(serverID, shellMode, customShell string) {
	if f.nodeConfigs == nil {
		f.nodeConfigs = make(map[string]kongproto.NodeConfig)
	}
	nc := f.nodeConfigs[serverID]
	nc.Terminal.ShellMode = shellMode
	nc.Terminal.CustomShell = customShell
	f.nodeConfigs[serverID] = nc
	if serverID == kit.LocalServerID {
		f.prefs.Terminal.ShellMode = shellMode
		f.prefs.Terminal.CustomShell = customShell
	}
}
func (f *fakeHost) TargetNodeOS(_ string) string { return f.nodeOS }
func (f *fakeHost) TerminalPreviewTheme(tp *prefs.TerminalPreferences, previewDark bool) TerminalPreviewTheme {
	size := float32(13)
	lh := float32(1.15)
	family := "SF Mono"
	if tp != nil {
		if tp.FontSize > 0 {
			size = float32(tp.FontSize)
		}
		if tp.LineHeight > 0 {
			lh = float32(tp.LineHeight)
		}
		if tp.FontFamily != "" {
			family = tp.FontFamily
		}
	}
	return TerminalPreviewTheme{
		Background: style.Hex("#10131e"),
		Foreground: style.Hex("#eef0f8"),
		Cursor:     style.Hex("#e07a5f"),
		ShellDark:  previewDark,
		FontFamily: family,
		FontSize:   size,
		LineHeight: lh,
	}
}
func (f *fakeHost) SortedThemesForAppearance(dark bool) []prefs.AppTheme {
	want := "light"
	if dark {
		want = "dark"
	}
	var out []prefs.AppTheme
	for _, th := range f.themes {
		if th.Appearance == want {
			out = append(out, th)
		}
	}
	for _, th := range f.prefs.Themes.Custom {
		if th.Appearance == want {
			out = append(out, th)
		}
	}
	return out
}
func (f *fakeHost) FindTheme(id string) (prefs.AppTheme, bool) {
	for _, th := range f.themes {
		if th.ID == id {
			return th, true
		}
	}
	for _, th := range f.prefs.Themes.Custom {
		if th.ID == id {
			return th, true
		}
	}
	return prefs.AppTheme{}, false
}
func (f *fakeHost) SelectTheme(t prefs.AppTheme) {
	f.selectedTheme = t
	if t.Appearance == "dark" {
		f.prefs.Themes.DarkID = t.ID
	} else {
		f.prefs.Themes.LightID = t.ID
	}
}
func (f *fakeHost) DeleteTheme(id string) {
	f.deletedThemes = append(f.deletedThemes, id)
	out := f.prefs.Themes.Custom[:0]
	for _, th := range f.prefs.Themes.Custom {
		if th.ID != id {
			out = append(out, th)
		}
	}
	f.prefs.Themes.Custom = out
}
func (f *fakeHost) ImportThemeFile() (prefs.AppTheme, bool) { return prefs.AppTheme{}, false }
func (f *fakeHost) OpenThemeEditorWindow(_ func(), _ func(w *mygo.Window)) *mygo.Window {
	return nil
}
func (f *fakeHost) AgentChatTones(_ *ui.Theme, p kit.Palette) (style.Color, style.Color) {
	return p.Muted, p.Tertiary
}
func (f *fakeHost) RenderModelEffortPopover(_ ui.Element, opts ModelEffortPopoverOpts) {
	f.modelPopover = &opts
}
func (f *fakeHost) RenderSandboxSelect(key string, _ SandboxSelectOpts) ui.Element {
	return ui.Box().Key(key)
}
func (f *fakeHost) LeaveSettings()                                 {}
func (f *fakeHost) EnsureScheduledTaskModelCatalogsAsync(_ string) {}
func (f *fakeHost) ScheduledTasksSnapshot(serverID string) ScheduledTasksServerSnapshot {
	if f.schedTasks == nil {
		return ScheduledTasksServerSnapshot{Loaded: true, TimeZone: "UTC"}
	}
	if snap, ok := f.schedTasks[serverID]; ok {
		return snap
	}
	return ScheduledTasksServerSnapshot{Loaded: true, TimeZone: "UTC"}
}
func (f *fakeHost) ScheduledTasksServerIDs() []string {
	ids := []string{kit.NormalizeServerID(f.targetID)}
	for _, id := range slices.Sorted(maps.Keys(f.schedTasks)) {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}
func (f *fakeHost) ScheduledTasksAway() []string  { return f.schedAway }
func (f *fakeHost) ScheduledTasksPageShows() bool { return f.schedPage }
func (f *fakeHost) DestinationSessionsForProject(_, _ string) []agentproto.Session {
	return f.active
}
func (f *fakeHost) ScheduledTaskEntityID(serverID, device, rawID string) string {
	if device != "" {
		serverID = device
	}
	return kit.QualifyServerEntityID(serverID, rawID)
}
func (f *fakeHost) RefreshScheduledTasksAsync(_ string) {}
func (f *fakeHost) UpsertScheduledTaskAsync(_ string, in agentproto.ScheduledTaskUpsertInput, onDone func(agentproto.ScheduledTask, error)) {
	if onDone != nil {
		onDone(agentproto.ScheduledTask{ID: in.ID, Title: in.Title, Prompt: in.Prompt}, nil)
	}
}
func (f *fakeHost) SetScheduledTaskEnabledAsync(_ string, id string, enabled bool, onDone func(agentproto.ScheduledTask, error)) {
	if onDone != nil {
		onDone(agentproto.ScheduledTask{ID: id, Enabled: enabled}, nil)
	}
}
func (f *fakeHost) DeleteScheduledTaskAsync(_, _ string, onDone func(error)) {
	if onDone != nil {
		onDone(nil)
	}
}
func (f *fakeHost) RunScheduledTaskNowAsync(_, _ string, onDone func(agentproto.ScheduledTaskRunNowResult, error)) {
	if onDone != nil {
		onDone(agentproto.ScheduledTaskRunNowResult{}, nil)
	}
}
func (f *fakeHost) RenderScheduleIssueField(*ui.Theme, kit.Palette, ScheduleIssueField) {
}
func (f *fakeHost) RenderScheduleIssueTag(*ui.Theme, kit.Palette, agentproto.IssueRef) {}
func (f *fakeHost) RenderScheduleFlowField(*ui.Theme, kit.Palette, ScheduleFlowField)  {}
func (f *fakeHost) RenderScheduleFlowTag(*ui.Theme, kit.Palette, string, agentproto.ScheduledFlow) {
}
func (f *fakeHost) ScheduleFlowRun(*ui.Theme, kit.Palette, string) (ScheduleFlowRun, bool) {
	return ScheduleFlowRun{}, false
}
func (f *fakeHost) OpenFlowRun(string) {}
func (f *fakeHost) ScheduledTaskRuns(_ string, limit int) ([]agentproto.Session, int) {
	return f.taskRuns[:min(limit, len(f.taskRuns))], len(f.taskRuns)
}
func (f *fakeHost) RotateScheduledTaskWebhookTokenAsync(_, id string, onDone func(agentproto.ScheduledTask, error)) {
	if onDone != nil {
		onDone(agentproto.ScheduledTask{ID: id}, nil)
	}
}
func (f *fakeHost) ListScheduledTaskWebhookDeliveriesAsync(_, _ string, onDone func(agentproto.ScheduledTaskListWebhookDeliveriesResult, error)) {
	if onDone != nil {
		onDone(agentproto.ScheduledTaskListWebhookDeliveriesResult{}, nil)
	}
}
func (f *fakeHost) GetScheduledTaskWebhookDeliveryAsync(_, _, _ string, onDone func(agentproto.ScheduledTaskGetWebhookDeliveryResult, error)) {
	if onDone != nil {
		onDone(agentproto.ScheduledTaskGetWebhookDeliveryResult{}, nil)
	}
}
func (f *fakeHost) DeleteScheduledTaskWebhookDeliveriesAsync(_ string, _ agentproto.ScheduledTaskDeleteWebhookDeliveriesInput, onDone func(agentproto.ScheduledTaskDeleteWebhookDeliveriesResult, error)) {
	if onDone != nil {
		onDone(agentproto.ScheduledTaskDeleteWebhookDeliveriesResult{}, nil)
	}
}
func (f *fakeHost) KongCLIStatusForServer(serverID string) KongCLIStatusSnapshot {
	if f.kongCLI != nil {
		if snap, ok := f.kongCLI[serverID]; ok {
			return snap
		}
	}
	return KongCLIStatusSnapshot{}
}
func (f *fakeHost) RefreshKongCLIStatusAsync(_ string, _ bool) {}
func (f *fakeHost) RunKongCLIRPC(_, _ string)                  {}
func (f *fakeHost) NotificationPermission() (string, string, error) {
	return f.notifPerm, f.notifProblem, f.notifErr
}
func (f *fakeHost) RunNotificationPermissionAction() {}
func (f *fakeHost) NotificationPreferencesChanged()  {}
func (f *fakeHost) PreviewNotificationSound(_ *prefs.NotificationPreferences, _ string) {
}
func (f *fakeHost) SetNotificationPositionPreview(_ int, _, _ string) {}
func (f *fakeHost) RenderNotificationStatusGlyph(_ kit.Palette, _ string) {
}
func (f *fakeHost) SystemPermissionsForTarget(targetServerID string) SystemPermissionsSnapshot {
	return SystemPermissionsSnapshot{TargetServerID: targetServerID}
}
func (f *fakeHost) RefreshSystemPermissionsAsync(_ string) {}
func (f *fakeHost) TriggerSystemPermission(_, _, _ string) {}
func (f *fakeHost) InspectFileExtensionDefault(ext string) (FileAssociationStatus, error) {
	return FileAssociationStatus{
		Extension:     strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ext)), "."),
		CanSetDefault: true,
	}, nil
}
func (f *fakeHost) SetKongDefaultForExtension(ext string) (FileAssociationStatus, error) {
	return FileAssociationStatus{
		Extension:     strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ext)), "."),
		IsKongDefault: true,
		CanSetDefault: true,
	}, nil
}
func (f *fakeHost) EnsureArchivedSessionsLoadedAsync(_ string) {}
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
func (f *fakeHost) ServerLabel(serverID string) string           { return serverID }
func (f *fakeHost) SessionCopyID(sess agentproto.Session) string { return sess.ID }
func (f *fakeHost) AttachAdaptiveContextMenuLazy(_ kit.Palette, _ ui.Element, _, _ string, _ func() []kit.ActionSheetItem) {
}
func (f *fakeHost) AttachAdaptiveMenuButtonLazy(_ kit.Palette, button ui.Element, _, _ string, build func() []kit.ActionSheetItem) {
	button.Menu(func(m *ui.Menu) {
		for _, item := range build() {
			if item.Separator {
				m.Separator()
			} else {
				m.Item(item.Label).Checked(item.Checked).Disabled(item.Disabled).OnClick(item.Run)
			}
		}
	})
}
func (f *fakeHost) ActiveSessionsAndGroups() ([]agentproto.Session, map[string]string) {
	return f.active, f.groups
}
func (f *fakeHost) UnarchiveSessions(ids []string) { f.unarchivedIDs = append(f.unarchivedIDs, ids...) }
func (f *fakeHost) OpenArchivedSession(sessionID string, afterDone func()) {
	f.openedSession = sessionID
	if afterDone != nil {
		afterDone()
	}
}
func (f *fakeHost) SessionNeedsOrphanWorktreeConfirm(_ string) bool { return false }
func (f *fakeHost) RequestDeleteSessionWithWorktreeCheck(_ string)  {}
func (f *fakeHost) DeleteSessions(ids []string)                     { f.deletedIDs = append(f.deletedIDs, ids...) }
func (f *fakeHost) HasControlBackendFor(_ string) bool              { return f.controlOK }
func (f *fakeHost) ServerGenFor(_ string) uint64                    { return 1 }
func (f *fakeHost) ProjectsOnServer(_ string) []agentproto.Project  { return f.projects }
func (f *fakeHost) SelectedProjectID() string                       { return "" }
func (f *fakeHost) ProviderListExternalThreads(_, _ string, _ func([]agentproto.ExternalThreadCandidate, error)) {
}
func (f *fakeHost) IsSyncExternalThreadsActive(_ string) bool { return false }
func (f *fakeHost) ProviderSyncExternalThreads(_, _ string, _ []string, _ func(int, error)) {
}
func (f *fakeHost) GatewayKey() any         { return "gw" }
func (f *fakeHost) RunServerMain(fn func()) { fn() }
func (f *fakeHost) CallResourceProtection(_ context.Context, _, _ string, _, _ any) error {
	return nil
}
func (f *fakeHost) AllSessionsIndex() ([]agentproto.Session, []agentproto.Session) {
	return f.active, f.archived
}
func (f *fakeHost) MonoFontFamily() string                  { return "SF Mono" }
func (f *fakeHost) AgentUserProjects() []agentproto.Project { return f.projects }
func (f *fakeHost) ResolvedWorktreeSettingsForProject(_ string) agentproto.ResolvedWorktreeSettings {
	return agentproto.ResolvedWorktreeSettings{}
}
func (f *fakeHost) CurrentWorktreeSettingsForServer(_ string) agentproto.WorktreeSettings {
	return f.wtSettings
}
func (f *fakeHost) SaveWorktreeSettingsChangeForServer(_ string, next agentproto.WorktreeSettings) {
	f.wtSettings = next
}
func (f *fakeHost) FetchWorktreeSettingsForServer(_ string) {}
func (f *fakeHost) HasWorktreeSettingsSaveHook() bool       { return false }
func (f *fakeHost) RunWorktreeCleanupNow(_, _ string, _ func(agentproto.WorktreeCleanupReport)) {
}

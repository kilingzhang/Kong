package sidebar

import (
	"image/png"
	"iter"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/workbench"
	"kong/locales"
)

type testSessionDragRef struct {
	rawID    string
	serverID string
}

func (r testSessionDragRef) SidebarDragIdentity() (string, string) {
	return r.rawID, r.serverID
}

type testHost struct {
	Host
	cards           []string
	tasks           []PaletteTask
	openedTask      string
	bots            *agentchat.BotsController
	botCalls        []string
	botPlaces       agentchat.BotPlaces
	sessions        []agentproto.Session
	projects        []agentproto.Project
	offline         map[string]bool
	deviceSummaries map[string]kit.DeviceSummary
	pending         map[string]int
	groups          map[string]string
	unpinnedIDs     []string
	showInSess      []struct {
		id   string
		show bool
	}
	botSources  map[string]BotSourceInfo
	unreadCalls []struct {
		id     string
		unread bool
	}
	unreadToggles     []string
	menuBuilders      map[string]func() []kit.ActionSheetItem
	shelvesRef        *ShelfState
	rdItems           []ResidentRemoteDesktopItem
	focused           []string
	pipped            []string
	disced            []string
	activeID          string
	boundIDs          []string
	onBind            func(string)
	previews          map[string]SessionPreview
	selections        map[string]SessionSelectionDisplay
	batchSettled      [][]string
	hasRemoteHosts    bool
	serverLabels      map[string]string
	executedShortcuts []string
	shortcutDisplays  map[string]string
	motion            int
	material          int
	localeTag         string
	quickResponds     []QuickRespondRequest
	quickRetries      []struct {
		id     string
		engine string
		model  string
		prompt string
	}
	quickReplies []struct {
		id     string
		prompt string
	}
	altModels    map[string][]RetryModelOption
	rooms        []RoomRow
	removedRules []struct {
		projectID string
		ruleID    string
	}
	settledCalls []struct {
		id      string
		settled bool
	}
	searchScope             agentproto.SessionSearchScope
	searchOpenedBy          string
	searchSemanticEnabled   bool
	searchSemanticAvailable bool
	searchRev               uint64
	searchHits              map[string]agentproto.SessionSearchHit
	searchSessions          []agentproto.Session
	matchingSessions        []agentproto.Session
	archivedSessions        []agentproto.Session
	onRespondPending        func(QuickRespondRequest)
}

func (h *testHost) Tx(*ui.Context) locales.Messages {
	if h.localeTag != "" {
		return locales.In(h.localeTag)
	}
	return locales.In("zh-Hans")
}
func (h *testHost) IsDesktopPlatform() bool                           { return true }
func (h *testHost) UseTouchUI(*ui.Context) bool                       { return false }
func (h *testHost) UsesPhoneSessionRoot() bool                        { return false }
func (h *testHost) PhoneWorkspace() bool                              { return false }
func (h *testHost) CreationModeEnabled() bool                         { return false }
func (h *testHost) TouchControlSize(_ *ui.Context, d float32) float32 { return d }
func (h *testHost) TouchHapticSelection(*ui.Context)                  {}
func (h *testHost) Material() int                                     { return h.material }
func (h *testHost) Motion() int                                       { return h.motion }
func (h *testHost) EffectiveSidebarWidth(winW float32) float32 {
	return min(winW, kit.Metrics(false).SidebarWidth)
}
func (h *testHost) AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return kit.AgentSurfaces(h.material, t, p)
}
func (h *testHost) IndexRevision() uint64                       { return 1 }
func (h *testHost) IndexMutationSeq() uint64                    { return 0 }
func (h *testHost) GatewayStateRev() uint64                     { return 0 }
func (h *testHost) PendingRequestsRev() uint64                  { return 0 }
func (h *testHost) IndexSessions() []agentproto.Session         { return h.sessions }
func (h *testHost) IndexArchivedSessions() []agentproto.Session { return h.archivedSessions }
func (h *testHost) SessionRows() *agentproto.SessionRows        { return agentproto.RowsOf(h.sessions) }
func (h *testHost) SessionSearchOpenedBy() string {
	return agentproto.NormalizeOpenedBy(h.searchOpenedBy)
}
func (h *testHost) CycleSessionSearchOpenedBy(string) string {
	h.searchOpenedBy = agentproto.NextOpenedBy(h.searchOpenedBy)
	h.searchRev++
	return h.searchOpenedBy
}
func (h *testHost) SearchedSessions(archived bool) iter.Seq[*agentproto.Session] {
	list := h.sessions
	if archived {
		list = h.archivedSessions
	}
	return func(yield func(*agentproto.Session) bool) {
		for i := range list {
			if !list[i].IsHiddenChild() && !list[i].IsBotChat() && !yield(&list[i]) {
				return
			}
		}
	}
}
func (h *testHost) SessionOwnerName(_ locales.Messages, sess agentproto.Session) string {
	if owner, ok := h.FindSession(agentproto.OwnerOf(&sess).ID); ok && sess.IsHelper() {
		return owner.Title
	}
	return ""
}
func (h *testHost) IndexProjects() []agentproto.Project     { return h.projects }
func (h *testHost) ConfirmedOfflineRemoteHostsHash() uint64 { return 0 }
func (h *testHost) FindSession(id string) (agentproto.Session, bool) {
	return findSessionByID(h.sessions, id)
}
func (h *testHost) SidebarRooms() []RoomRow                 { return h.rooms }
func (h *testHost) RoomsRev() uint64                        { return 0 }
func (h *testHost) OpenRoom(string)                         {}
func (h *testHost) DeleteRoom(string)                       {}
func (h *testHost) EndRoom(string)                          {}
func (h *testHost) SidebarSessionGroups() map[string]string { return h.groups }
func (h *testHost) SetSidebarSessionGroup(childSessionID, parentSessionID string) {
	m, ok := ResolveSidebarSessionGroupMutation(h.sessions, h.groups, childSessionID, parentSessionID)
	if !ok {
		return
	}
	if m.UnpinChild {
		for i := range h.sessions {
			if h.sessions[i].ID == m.ChildID {
				h.sessions[i].PinnedAt = nil
				h.sessions[i].PinOrderKey = ""
				h.unpinnedIDs = append(h.unpinnedIDs, m.ChildID)
				break
			}
		}
	}
	if m.OverrideValue == "" {
		delete(h.groups, m.RawChildID)
		if len(h.groups) == 0 {
			h.groups = nil
		}
	} else {
		if h.groups == nil {
			h.groups = make(map[string]string)
		}
		h.groups[m.RawChildID] = m.OverrideValue
	}
	if m.TargetID != "" && h.shelvesRef != nil {
		if h.shelvesRef.FamilyExpanded == nil {
			h.shelvesRef.FamilyExpanded = make(map[string]bool)
		}
		h.shelvesRef.FamilyExpanded[m.TargetID] = true
	}
}
func (h *testHost) ResolveSessionDragTarget(rawID, serverOrHostID string) string {
	cand := kit.QualifyServerEntityID(serverOrHostID, rawID)
	if _, ok := findSessionByID(h.sessions, cand); ok {
		return cand
	}
	for i := range h.sessions {
		if rawSessionID(h.sessions[i].ID) == rawID {
			return h.sessions[i].ID
		}
	}
	return cand
}
func (h *testHost) FindProject(id string) (agentproto.Project, bool) {
	for _, p := range h.projects {
		if p.ID == id {
			return p, true
		}
	}
	return agentproto.Project{}, false
}
func (h *testHost) ScopedFilterProjects() []agentproto.Project { return nil }
func (h *testHost) IsSessionInScope(sess agentproto.Session) bool {
	return !h.offline[kit.AgentSessionServerID(sess)]
}
func (h *testHost) SingleMachineFilterID() string                               { return "" }
func (h *testHost) CachedGitBranchForProject(agentproto.Project) (string, bool) { return "", false }
func (h *testHost) ActiveGitBranchForProject(agentproto.Project) (string, bool) { return "", false }
func (h *testHost) GitBranchCacheRev() uint64                                   { return 0 }
func (h *testHost) SyncPending(*ui.Context, string) bool                        { return false }
func (h *testHost) EngineDisplayLabel(_ locales.Messages, e string) string {
	if e == "" {
		return "Codex"
	}
	return e
}
func (h *testHost) EffectiveSessionEngine(sess agentproto.Session) string {
	if h.selections != nil {
		if sel, ok := h.selections[sess.ID]; ok && strings.TrimSpace(sel.Engine) != "" {
			return strings.TrimSpace(sel.Engine)
		}
	}
	return sess.EffectiveEngine()
}
func (h *testHost) SessionSelectionDisplay(_ locales.Messages, sess agentproto.Session) SessionSelectionDisplay {
	if h.selections != nil {
		if sel, ok := h.selections[sess.ID]; ok {
			return sel
		}
	}
	return SessionSelectionDisplay{
		Engine:     sess.EffectiveEngine(),
		ModelLabel: strings.TrimSpace(sess.UserSelection.Model),
		Effort:     strings.TrimSpace(sess.UserSelection.Effort),
	}
}
func (h *testHost) SessionTitleText(title string) string            { return strings.TrimSpace(title) }
func (h *testHost) IsUntouchedEmptySession(agentproto.Session) bool { return false }
func (h *testHost) SessionCopyID(sess agentproto.Session) string    { return sess.ID }
func (h *testHost) BuildSessionReference(sess agentproto.Session, _ string) any {
	sid, raw := kit.SplitServerEntityID(sess.ID)
	return testSessionDragRef{rawID: raw, serverID: sid}
}
func (h *testHost) HasRemoteHosts() bool          { return h.hasRemoteHosts }
func (h *testHost) HasIngressGatewayTarget() bool { return false }
func (h *testHost) RemoteHosts() []RemoteHostInfo { return nil }
func (h *testHost) SessionDevices(_ locales.Messages, sess agentproto.Session) kit.SessionDevices {
	if sid := kit.AgentSessionServerID(sess); sid != kit.LocalServerID {
		return kit.SessionDevices{Files: h.ServerLabel(sid), Engine: sess.EffectiveEngine()}
	}
	return kit.SessionDevices{}
}

func (h *testHost) ServerLabel(id string) string {
	if h.serverLabels != nil {
		if lbl, ok := h.serverLabels[id]; ok {
			return lbl
		}
	}
	return id
}
func (h *testHost) ActiveSidebarSessionID() string { return h.activeID }
func (h *testHost) PaletteCacheKey() (int, int, string, string, string) {
	return 0, 0, "", "", h.activeID
}
func (h *testHost) PaletteWorkspaceState() PaletteWorkspaceState {
	sess, ok := findSessionByID(h.sessions, h.activeID)
	return PaletteWorkspaceState{
		HasActiveSession: ok,
		ActiveSession:    sess,
	}
}
func (h *testHost) BindActivePaneToSession(id string) {
	h.activeID = id
	h.boundIDs = append(h.boundIDs, id)
	if h.onBind != nil {
		h.onBind(id)
	}
}
func (h *testHost) OpenSessionFromSearch(id string) {
	h.BindActivePaneToSession(id)
}
func (h *testHost) BotSourceForSession(sess agentproto.Session) (BotSourceInfo, bool) {
	if h.botSources != nil {
		if info, ok := h.botSources[sess.BotID]; ok {
			return info, true
		}
	}
	return BotSourceInfo{}, false
}
func (h *testHost) SetSessionShowInSessions(id string, show bool) {
	h.showInSess = append(h.showInSess, struct {
		id   string
		show bool
	}{id: id, show: show})
}
func (h *testHost) SessionSearchScope() agentproto.SessionSearchScope {
	return agentproto.NormalizeSessionSearchScope(string(h.searchScope))
}
func (h *testHost) CycleSessionSearchScope(string, bool) agentproto.SessionSearchScope {
	h.searchScope = agentproto.NextSessionSearchScope(h.SessionSearchScope())
	h.searchRev++
	return h.searchScope
}
func (h *testHost) SessionSearchSemanticEnabled() bool   { return h.searchSemanticEnabled }
func (h *testHost) SessionSearchSemanticAvailable() bool { return h.searchSemanticAvailable }
func (h *testHost) ToggleSessionSearchSemantic(string) bool {
	h.searchSemanticEnabled = !h.searchSemanticEnabled
	h.searchRev++
	return h.searchSemanticEnabled
}
func (h *testHost) SessionSearchQueryChanged(string, bool) {}
func (h *testHost) SessionSearchWarmUp()                   {}
func (h *testHost) SessionSearchHit(_, sessionID string) (agentproto.SessionSearchHit, bool) {
	hit, ok := h.searchHits[sessionID]
	return hit, ok
}
func (h *testHost) SessionSearchSessions(string) []agentproto.Session { return h.searchSessions }
func (h *testHost) SessionSearchRev() uint64                          { return h.searchRev }
func (h *testHost) SessionSearchBusy() bool                           { return false }
func (h *testHost) SessionSearchNotice() string                       { return "" }
func (h *testHost) MatchingSessions(query string) []agentproto.Session {
	if h.matchingSessions != nil {
		return h.matchingSessions
	}
	q := strings.ToLower(strings.TrimSpace(query))
	var out []agentproto.Session
	for _, sess := range h.sessions {
		if q == "" || strings.Contains(strings.ToLower(sess.Title), q) {
			out = append(out, sess)
		}
	}
	return out
}
func (h *testHost) SessionMatchesQuery(sess agentproto.Session, _ agentproto.Project, query string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	return q == "" || strings.Contains(strings.ToLower(sess.Title), q)
}
func (h *testHost) DeviceSummary(_ locales.Messages, p kit.Palette, serverID string) (kit.DeviceSummary, bool) {
	if h.deviceSummaries == nil {
		return kit.DeviceSummary{}, false
	}
	sum, ok := h.deviceSummaries[serverID]
	return sum, ok
}

func (h *testHost) IsRemoteHostConfirmedOffline(serverID string) bool {
	return h.offline[serverID]
}
func (h *testHost) FilteredProjects(query string) []agentproto.Project {
	q := strings.ToLower(strings.TrimSpace(query))
	var out []agentproto.Project
	for _, proj := range h.projects {
		if q == "" || strings.Contains(strings.ToLower(proj.Name), q) {
			out = append(out, proj)
		}
	}
	return out
}
func (h *testHost) SetCompactSidebarOpen(bool) {}
func (h *testHost) EnterPhoneThreadView()      {}
func (h *testHost) ShortcutDisplayFor(id string) string {
	if h.shortcutDisplays != nil {
		return h.shortcutDisplays[id]
	}
	return ""
}
func (h *testHost) ExecuteShortcut(id string) bool {
	h.executedShortcuts = append(h.executedShortcuts, id)
	return true
}
func (h *testHost) UsageOpen() bool { return false }
func (h *testHost) ConnectionsMonitorIndicator() ConnectionsIndicator {
	return ConnectionsIndicator{}
}
func (h *testHost) RenderDevicesStatusPopover(*ui.Context, kit.Palette, ui.Element, *bool)          {}
func (h *testHost) FeedbackState() (bool, bool)                                                     { return false, false }
func (h *testHost) DrainCreationMain()                                                              {}
func (h *testHost) RenderSidebarUpdateButton(*ui.Context, *ui.Theme, kit.Palette, locales.Messages) {}
func (h *testHost) AttachAdaptiveContextMenu(*ui.Context, kit.Palette, ui.Element, string, string, []kit.ActionSheetItem) {
}
func (h *testHost) AttachAdaptiveContextMenuLazy(_ *ui.Context, _ kit.Palette, _ ui.Element, key, _ string, build func() []kit.ActionSheetItem) {
	if h.menuBuilders == nil {
		h.menuBuilders = make(map[string]func() []kit.ActionSheetItem)
	}
	h.menuBuilders[key] = build
}
func (h *testHost) SetSessionUnread(sessionID string, unread bool) {
	h.unreadCalls = append(h.unreadCalls, struct {
		id     string
		unread bool
	}{id: sessionID, unread: unread})
	for i := range h.sessions {
		if h.sessions[i].ID == sessionID {
			h.sessions[i].HasUnread = unread
		}
	}
}
func (h *testHost) ToggleSessionUnread(sessionID string) {
	h.unreadToggles = append(h.unreadToggles, sessionID)
}
func (h *testHost) SetSessionSettled(sessionID string, settled bool) {
	h.settledCalls = append(h.settledCalls, struct {
		id      string
		settled bool
	}{id: sessionID, settled: settled})
	var ts *int64
	if settled {
		now := time.Now().UnixMilli()
		ts = &now
	}
	for i := range h.sessions {
		if h.sessions[i].ID == sessionID {
			h.sessions[i].SettledAt = ts
		}
	}
}
func (h *testHost) SessionViewInfo(sessionID string) SessionViewInfo {
	return SessionViewInfo{PendingRequests: h.pending[sessionID]}
}
func (h *testHost) SessionPreviewInfo(sessionID string) SessionPreview {
	if h.previews != nil {
		if pv, ok := h.previews[sessionID]; ok {
			return pv
		}
	}
	return SessionPreview{}
}

func (h *testHost) RenderSessionPreviewMarkdown(c *ui.Context, _ *ui.Theme, _ agentproto.Session, src string, maxLines int, textColor ui.Color) ui.Element {
	const fontSize, lineHeight = 11.5, 1.42
	opts := &markdown.Options{Theme: &markdown.Theme{FontSize: fontSize, LineHeight: lineHeight, Text: textColor, Strong: textColor}}
	opts.Theme.BlockSpacing = 0.01
	opts.Theme.ItemSpacing = 0.01
	for i := range opts.Theme.Headings {
		opts.Theme.Headings[i].Size = 1
	}
	opts.Reveal = &markdown.Reveal{Unit: markdown.AtOnce, Fade: -1}
	return workbench.RenderMarkdown(c, src, opts, true).
		FillWidth().MinWidth(0).MaxHeight(float32(maxLines) * fontSize * (lineHeight + 0.01)).Clip()
}

func (h *testHost) RenderSessionTitleMarkdown(c *ui.Context, opts SessionTitleMarkdownOpts) ui.Element {
	src := opts.Source
	fontSize := opts.FontSize
	fontWeight := opts.FontWeight
	maxLines := opts.MaxLines
	textColor := opts.TextColor
	if fontSize <= 0 {
		fontSize = 13
	}
	if fontWeight <= 0 {
		fontWeight = 600
	}
	if maxLines <= 0 {
		maxLines = 1
	}
	const lineHeight = 1.25
	mdOpts := &markdown.Options{Theme: &markdown.Theme{
		FontSize: fontSize, LineHeight: lineHeight, Text: textColor, Strong: textColor, StrongWeight: fontWeight,
	}}
	mdOpts.Theme.BlockSpacing = 0.01
	mdOpts.Theme.ItemSpacing = 0.01
	mdOpts.Theme.Headings[0].Size = 1
	mdOpts.Theme.Headings[0].Weight = fontWeight
	mdOpts.Theme.Headings[0].Color = textColor
	mdOpts.Theme.Headings[0].Top = 0.01
	mdOpts.Theme.Headings[0].Bottom = 0.01
	mdOpts.Reveal = &markdown.Reveal{Unit: markdown.AtOnce, Fade: -1}
	el := workbench.RenderMarkdown(c, "# "+src, mdOpts, true).
		FillWidth().MinWidth(0).MaxHeight(float32(maxLines) * fontSize * lineHeight).Clip()
	if maxLines == 1 {
		el = el.IgnoreInput(true)
	}
	return el
}

func (h *testHost) BatchSettleSessions(sessionIDs []string) {
	h.batchSettled = append(h.batchSettled, append([]string(nil), sessionIDs...))
}
func (h *testHost) ResidentRemoteDesktops() []ResidentRemoteDesktopItem { return h.rdItems }
func (h *testHost) FocusRemoteDesktopSession(key string)                { h.focused = append(h.focused, key) }
func (h *testHost) ToggleRemoteDesktopPiP(key string)                   { h.pipped = append(h.pipped, key) }
func (h *testHost) DisconnectRemoteDesktopSession(key string)           { h.disced = append(h.disced, key) }
func (h *testHost) OpenWorkbenches() []WorkbenchEntry                   { return nil }
func (h *testHost) FocusWorkbench(string)                               {}
func (h *testHost) CloseWorkbench(string)                               {}
func (h *testHost) OpenDirWorkbench(string, string, string)             {}
func (h *testHost) OpenHostWorkbench(string, string)                    {}
func (h *testHost) OpenFolderForWorkbench(string)                       {}
func (h *testHost) ConnectedRemoteHostsForWorkbench() []WorkbenchHostChoice {
	return nil
}
func (h *testHost) PhoneBottomDockActive() bool                       { return false }
func (h *testHost) IngressPresenceState() kongproto.NodePresenceState { return "" }
func (h *testHost) RespondPendingQuick(req QuickRespondRequest) {
	h.quickResponds = append(h.quickResponds, req)
	if h.onRespondPending != nil {
		h.onRespondPending(req)
	}
}
func (h *testHost) RetrySessionQuick(sessionID, engine, model, prompt string) {
	h.quickRetries = append(h.quickRetries, struct {
		id     string
		engine string
		model  string
		prompt string
	}{id: sessionID, engine: engine, model: model, prompt: prompt})
}
func (h *testHost) SendQuickReply(sessionID, prompt string) {
	h.quickReplies = append(h.quickReplies, struct {
		id     string
		prompt string
	}{id: sessionID, prompt: prompt})
}
func (h *testHost) AlternateModelsForSession(sess agentproto.Session) []RetryModelOption {
	if h.altModels != nil {
		return h.altModels[sess.ID]
	}
	return nil
}
func (h *testHost) RemoveProjectApprovalRule(projectID, ruleID string) {
	h.removedRules = append(h.removedRules, struct {
		projectID string
		ruleID    string
	}{projectID: projectID, ruleID: ruleID})
	for pi := range h.projects {
		if h.projects[pi].ID != projectID {
			continue
		}
		var kept []agentproto.ProjectApprovalRule
		for _, r := range h.projects[pi].ApprovalRules {
			if r.ID != ruleID {
				kept = append(kept, r)
			}
		}
		h.projects[pi].ApprovalRules = kept
	}
}
func (h *testHost) Viewport() kit.ViewportProfile {
	return kit.ViewportProfile{WindowW: 1120, WindowH: 820, UsableW: 1120, UsableH: 820}
}
func (h *testHost) ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxDesktopW float32) (bool, float32) {
	winW, winH := c.Size()
	backdrop.Padding(20, 16, 16, 16).AlignItems(ui.Center).Justify(ui.Center)
	targetW := min(maxDesktopW, max(float32(280), winW-32))
	availH := max(float32(240), winH-36)
	panel.Width(targetW).MaxHeight(availH)
	return false, max(float32(160), availH-136)
}
func (h *testHost) StyleAdaptiveDialogPanel(_ *ui.Context, panel ui.Element, opts kit.AdaptiveDialogPanelOpts) {
	if opts.DesktopRadius > 0 {
		panel.Radius(opts.DesktopRadius)
	}
	panel.Border(1, opts.BorderColor).Padding(opts.TopPad, opts.HorizPad, opts.BottomPad, opts.HorizPad)
}
func (h *testHost) BindAdaptiveSheetGesture(_ *ui.Context, _, _ ui.Element, _ kit.AdaptiveSheetGestureOpts) bool {
	return false
}
func (h *testHost) Bots() *agentchat.BotsController { return h.bots }
func (h *testHost) OpenBotIntro()                   { h.botCalls = append(h.botCalls, "intro") }
func (h *testHost) OpenCreateBot()                  { h.botCalls = append(h.botCalls, "create") }
func (h *testHost) BotMenuItems(_ agentchat.BotEntry, rename func()) []kit.ActionSheetItem {
	return []kit.ActionSheetItem{{Label: "Rename Bot", Run: rename}}
}
func (h *testHost) BotSectionMenuItems(string) []kit.ActionSheetItem { return nil }
func (h *testHost) RenameBot(e agentchat.BotEntry, name string) {
	h.botCalls = append(h.botCalls, "rename:"+e.ID+":"+name)
}
func (h *testHost) ArrangeBots(places agentchat.BotPlaces) { h.botPlaces = places }

func TestBucketsSplitsAndCachesSessions(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	recentMs := now.Add(-2 * time.Hour).UnixMilli()
	olderMs := now.Add(-48 * time.Hour).UnixMilli()
	pinnedAt := now.Add(-1 * time.Hour).UnixMilli()
	settledAt := now.Add(-3 * time.Hour).UnixMilli()

	host := &testHost{
		sessions: []agentproto.Session{
			{ID: "s-run", Status: "running", UpdatedAt: recentMs},
			{ID: "s-pin", Status: "idle", PinnedAt: &pinnedAt, PinOrderKey: "a", UpdatedAt: recentMs},
			{ID: "s-recent", Status: "idle", UpdatedAt: recentMs},
			{ID: "s-older", Status: "idle", UpdatedAt: olderMs},
			{ID: "s-settled", Status: "idle", SettledAt: &settledAt, UpdatedAt: recentMs},
			{ID: "s-sched", Status: "idle", ScheduledTaskID: "task-1", UpdatedAt: recentMs},
			{ID: "s-child", Status: "running", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSubagent}, UpdatedAt: recentMs},
		},
	}
	var q string
	search := SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}
	shelves := ShelfState{}
	palette := PaletteState{}
	ctrl := New(host, &search, &shelves, &palette, &q)

	working, pinned, recents, scheduled, older, settled, anyRunning := ctrl.Buckets(now)
	if !anyRunning || len(working) != 1 || working[0].ID != "s-run" {
		t.Fatalf("unexpected working bucket: %+v anyRunning=%v", working, anyRunning)
	}
	if len(pinned) != 1 || pinned[0].ID != "s-pin" {
		t.Fatalf("unexpected pinned bucket: %+v", pinned)
	}
	if len(recents) != 1 || recents[0].ID != "s-recent" {
		t.Fatalf("unexpected recents bucket: %+v", recents)
	}
	if len(older) != 1 || older[0].ID != "s-older" {
		t.Fatalf("unexpected older bucket: %+v", older)
	}
	if len(settled) != 1 || settled[0].ID != "s-settled" {
		t.Fatalf("unexpected settled bucket: %+v", settled)
	}
	if len(scheduled) != 1 || scheduled[0].ID != "s-sched" {
		t.Fatalf("unexpected scheduled bucket: %+v", scheduled)
	}
	if !ctrl.AnySessionRunning() {
		t.Fatalf("expected AnySessionRunning true")
	}

	ctrl.OpenQuickPalette(true)
	if !palette.PaletteOpen || !palette.PalettePreferCommands {
		t.Fatalf("expected palette opened with preferCommands")
	}
	ctrl.ToggleQuickPalette(true)
	if palette.PaletteOpen {
		t.Fatalf("expected matching ToggleQuickPalette to close palette")
	}
}

func TestSidebarResidentRemoteDesktopStrip(t *testing.T) {
	host := &testHost{}
	ctrl := New(host, &SearchState{}, &ShelfState{}, &PaletteState{}, new(string))

	render := func(c *ui.Context) {
		dark := false
		tTheme := &ui.Theme{Dark: dark}
		p := kit.Colors(dark)
		tx := locales.In("zh-Hans")
		ui.Column(c).Fill().Padding(12).Background(p.Canvas).Children(func() {
			ui.Spacer(c)
			ctrl.renderSidebarRemoteDesktopStrip(c, tTheme, p, tx)
		})
	}

	tt := ui.NewTester(render, 240, 220)
	tt.Frame()
	if tt.HasText("远程操控") {
		t.Fatalf("expected no resident strip when 0 sessions, got texts=%v", tt.Texts())
	}

	host.rdItems = []ResidentRemoteDesktopItem{
		{Key: "mac-studio", Label: "Mac Studio M4", Phase: "live", Tier: "background", Active: false},
		{Key: "mac-mini", Label: "Mac mini", Phase: "reconnecting", Tier: "pip", ReconnectAttempt: 2, PiP: true},
	}
	tt.Frame()
	for _, want := range []string{"远程操控", "Mac Studio M4", "后台", "Mac mini", "重连中 #2"} {
		if !tt.HasText(want) {
			t.Fatalf("sidebar strip missing %q; texts=%v", want, tt.Texts())
		}
	}
	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		if f, err := os.Create(filepath.Join(dir, "sidebar-resident-rd-strip.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
	}

	_ = tt.Click("Mac Studio M4")
	if len(host.focused) != 1 || host.focused[0] != "mac-studio" {
		t.Fatalf("expected focus callback for mac-studio, got %v", host.focused)
	}
	tt.Frame()
	btn, ok := tt.AccessByRole(ui.RoleButton, "断开连接")
	if ok {
		tt.Move(btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2)
		tt.ClickAt(btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2)
		if len(host.disced) != 1 {
			t.Fatalf("expected disconnect click to invoke host, got %v", host.disced)
		}
	}
}

func TestShelfFamilyBucketsGroupingAndHoisting(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	recentMs := now.Add(-15 * time.Minute).UnixMilli()
	olderMs := now.Add(-48 * time.Hour).UnixMilli()
	pinnedAt := now.Add(-1 * time.Hour).UnixMilli()
	settledAt := now.Add(-2 * time.Hour).UnixMilli()

	host := &testHost{
		sessions: []agentproto.Session{
			// Family A: idle parent + two running forks + transitive grandchild + child forked from fleeting sidechat.
			{ID: "a-parent", Title: "Mobile Design", Status: "idle", CreatedAt: recentMs - 5000, UpdatedAt: recentMs - 4000},
			{ID: "a-wt1", Title: "WT1", Status: "running", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "a-parent"}, CreatedAt: recentMs - 3000, UpdatedAt: recentMs - 2000},
			{ID: "a-wt2", Title: "WT2", Status: "running", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "a-parent"}, CreatedAt: recentMs - 2000, UpdatedAt: recentMs - 1000},
			{ID: "a-grand", Title: "Grandchild", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "a-wt1"}, CreatedAt: recentMs - 1000, UpdatedAt: recentMs - 500},
			{ID: "a-side", Title: "Hidden Sidechat", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSideChatFleeting, ParentSessionID: "a-parent"}, CreatedAt: recentMs - 900, UpdatedAt: recentMs - 900},
			{ID: "a-from-side", Title: "Promoted Fork", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "a-side"}, CreatedAt: recentMs - 800, UpdatedAt: recentMs - 800},
			// Pinned child of A detaches to Pinned and keeps its unpinned grandchild under it.
			{ID: "a-pinned-child", Title: "Pinned Child", Status: "idle", PinnedAt: &pinnedAt, PinOrderKey: "b", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "a-parent"}, CreatedAt: recentMs, UpdatedAt: recentMs},
			{ID: "a-pinned-grandchild", Title: "Pinned Grandchild", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "a-pinned-child"}, CreatedAt: recentMs, UpdatedAt: recentMs},
			// Settled child of A moves to Settled.
			{ID: "a-settled-child", Title: "Settled Child", Status: "idle", SettledAt: &settledAt, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "a-parent"}, CreatedAt: recentMs, UpdatedAt: recentMs},

			// Family P: pinned parent + running child stay together in Pinned.
			{ID: "p-parent", Title: "Pinned Parent", Status: "idle", PinnedAt: &pinnedAt, PinOrderKey: "a", CreatedAt: recentMs, UpdatedAt: recentMs},
			{ID: "p-child", Title: "Pinned Active Child", Status: "running", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "p-parent"}, CreatedAt: recentMs, UpdatedAt: recentMs},

			// Family S: settled parent + unsettled child -> child stays visible in Recents!
			{ID: "s-parent", Title: "Settled Parent", Status: "idle", SettledAt: &settledAt, CreatedAt: recentMs, UpdatedAt: recentMs},
			{ID: "s-active-child", Title: "Active Child of Settled", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "s-parent"}, CreatedAt: recentMs, UpdatedAt: recentMs},

			// Family O: old parent + old child -> Older; Family O2: old parent + recent child -> Recents.
			{ID: "o-parent", Title: "Old Parent", Status: "idle", CreatedAt: olderMs - 1000, UpdatedAt: olderMs},
			{ID: "o-child", Title: "Old Fork", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "o-parent"}, CreatedAt: olderMs, UpdatedAt: olderMs},
			{ID: "o2-parent", Title: "Old Parent Fresh Child", Status: "idle", CreatedAt: olderMs, UpdatedAt: olderMs},
			{ID: "o2-child", Title: "Fresh Fork", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "o2-parent"}, CreatedAt: recentMs, UpdatedAt: recentMs},

			// Cycle safety check: two sessions referencing each other must not hang.
			{ID: "cyc-1", Title: "Cycle 1", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "cyc-2"}, CreatedAt: recentMs, UpdatedAt: recentMs},
			{ID: "cyc-2", Title: "Cycle 2", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "cyc-1"}, CreatedAt: recentMs, UpdatedAt: recentMs},
		},
	}
	ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &ShelfState{}, &PaletteState{}, new(string))

	working, pinned, recents, _, older, settled, anyRunning := ctrl.FamilyBuckets(now)
	if !anyRunning || len(working) != 1 || working[0].Parent.ID != "a-parent" {
		t.Fatalf("expected only a-parent family hoisted to working, got %+v", working)
	}
	if len(working[0].Children) != 4 || working[0].Children[0].ID != "a-wt1" || working[0].Children[1].ID != "a-wt2" {
		t.Fatalf("expected 4 children sorted with running WT1, WT2 first under a-parent, got %+v", working[0].Children)
	}
	for _, ch := range working[0].Children {
		if ch.ID == "a-side" || ch.ID == "a-pinned-child" || ch.ID == "a-pinned-grandchild" || ch.ID == "a-settled-child" {
			t.Fatalf("unexpected child %q in a-parent working family", ch.ID)
		}
	}
	if len(pinned) != 2 || pinned[0].Parent.ID != "p-parent" || len(pinned[0].Children) != 1 || pinned[0].Children[0].ID != "p-child" {
		t.Fatalf("expected p-parent+p-child grouped in pinned, got %+v", pinned)
	}
	if pinned[1].Parent.ID != "a-pinned-child" || len(pinned[1].Children) != 1 || pinned[1].Children[0].ID != "a-pinned-grandchild" {
		t.Fatalf("expected pinned child detached with grandchild in pinned, got %+v", pinned[1])
	}
	if len(older) != 1 || older[0].Parent.ID != "o-parent" || len(older[0].Children) != 1 {
		t.Fatalf("expected o-parent+o-child in older, got %+v", older)
	}
	hasO2 := false
	hasSActive := false
	for _, fam := range recents {
		if fam.Parent.ID == "o2-parent" && len(fam.Children) == 1 && fam.Children[0].ID == "o2-child" {
			hasO2 = true
		}
		if fam.Parent.ID == "s-active-child" && len(fam.Children) == 0 {
			hasSActive = true
		}
	}
	if !hasO2 || !hasSActive {
		t.Fatalf("expected o2-parent family and s-active-child in recents, got %+v", recents)
	}
	if len(settled) != 2 {
		t.Fatalf("expected 2 settled entries (s-parent and a-settled-child), got %+v", settled)
	}

	// Once a-wt1 and a-wt2 settle to idle+unread, the entire family returns together to Recents.
	host.sessions[1].Status = "idle"
	host.sessions[1].HasUnread = true
	host.sessions[2].Status = "idle"
	host.sessions[2].HasUnread = true
	working, _, recents, _, _, _, _ = ctrl.FamilyBuckets(now)
	if len(working) != 0 {
		t.Fatalf("expected working empty once children finish, got %+v", working)
	}
	foundAInRecents := false
	for _, fam := range recents {
		if fam.Parent.ID == "a-parent" && len(fam.Children) == 4 {
			foundAInRecents = true
		}
	}
	if !foundAInRecents {
		t.Fatalf("expected a-parent family back in recents once children settled, got %+v", recents)
	}
}

func TestSettledShelfRendersSessionsWithoutFolders(t *testing.T) {
	now := time.Now()
	baseMs := now.Add(-30 * time.Minute).UnixMilli()
	settledAt := now.Add(-5 * time.Minute).UnixMilli()
	proj := agentproto.Project{ID: "proj-1", Name: "P1", RootPath: "/tmp/p1"}
	host := &testHost{
		projects: []agentproto.Project{proj},
		motion:   int(kit.MotionOff),
		sessions: []agentproto.Session{
			{ID: "settled-parent", ProjectID: proj.ID, Title: "已完结父会话", Status: "idle", SettledAt: &settledAt, CreatedAt: baseMs - 60000, UpdatedAt: baseMs - 50000},
			{ID: "settled-child", ProjectID: proj.ID, Title: "已完结子会话", Status: "idle", SettledAt: &settledAt, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "settled-parent"}, CreatedAt: baseMs - 40000, UpdatedAt: baseMs - 30000},
		},
	}
	shelves := ShelfState{SettledExpanded: true}
	ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &shelves, &PaletteState{}, new(string))

	_, _, _, _, _, settled, _ := ctrl.FamilyBuckets(now)
	if len(settled) != 2 {
		t.Fatalf("expected settled sessions to stay flat, got %+v", settled)
	}
	for _, fam := range settled {
		if len(fam.Children) != 0 {
			t.Fatalf("expected no settled folder grouping, got %+v", fam)
		}
	}

	tt := ui.NewTester(func(c *ui.Context) {
		tTheme := &ui.Theme{Dark: false}
		p := kit.Colors(false)
		m := kit.Metrics(false)
		ui.Box(c).Fill().Background(p.SurfaceSubtle).Children(func() {
			ctrl.RenderBody(c, tTheme, p, m, 10)
		})
	}, 288, 600)
	tt.Frame()
	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		if f, err := os.Create(filepath.Join(dir, "sidebar-settled-flat.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
	}
	for _, want := range []string{"已完结父会话", "已完结子会话"} {
		if !tt.HasText(want) {
			t.Fatalf("expected settled row %q to render, texts=%v", want, tt.Texts())
		}
	}
	if tt.HasText("1 个子会话") {
		t.Fatalf("expected no settled folder toggle, texts=%v", tt.Texts())
	}
}

func TestSidebarFamilyFolderRenderInteractionAndSnapshots(t *testing.T) {
	now := time.Now()
	baseMs := now.Add(-20 * time.Second).UnixMilli()
	proj := agentproto.Project{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}
	host := &testHost{
		projects: []agentproto.Project{proj},
		pending:  map[string]int{"wt3": 1},
		motion:   int(kit.MotionOff),
		sessions: []agentproto.Session{
			{ID: "parent-mob", ProjectID: proj.ID, Title: "移动端功能设计与优化", Branch: "main", Status: "idle", CreatedAt: baseMs - 60000, UpdatedAt: baseMs - 10000},
			{ID: "wt1", ProjectID: proj.ID, Title: "Mobile WT1: 3-Tab Home Dock", Branch: "feat/wt1", Status: "running", TurnStartedAt: &baseMs, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "parent-mob"}, CreatedAt: baseMs - 28000, UpdatedAt: baseMs},
			{ID: "wt2", ProjectID: proj.ID, Title: "Mobile WT2: Thread Nav & Split", Branch: "feat/wt2", Status: "running", TurnStartedAt: &baseMs, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "parent-mob"}, CreatedAt: baseMs - 27000, UpdatedAt: baseMs},
			{ID: "wt3", ProjectID: proj.ID, Title: "Mobile WT3: In-Thread PiP", Branch: "feat/wt3", Status: "running", TurnStartedAt: &baseMs, PendingCount: 1, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "parent-mob"}, CreatedAt: baseMs - 25000, UpdatedAt: baseMs},
			{ID: "wt4", ProjectID: proj.ID, Title: "Mobile WT4: Theme Cards & Specs", Branch: "feat/wt4", Status: "idle", HasUnread: true, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "parent-mob"}, CreatedAt: baseMs - 23000, UpdatedAt: baseMs},

			{ID: "hist-parent", ProjectID: proj.ID, Title: "重构计划", Branch: "main", Status: "idle", CreatedAt: baseMs - 120000, UpdatedAt: baseMs - 90000},
			{ID: "hist-fork", ProjectID: proj.ID, Title: "重构计划 · 分支方案", Branch: "feat/alt", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "hist-parent"}, CreatedAt: baseMs - 110000, UpdatedAt: baseMs - 100000},
		},
		activeID: "parent-mob",
	}

	shelves := ShelfState{WorkingExpanded: true}
	ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &shelves, &PaletteState{}, new(string))

	dark := false
	width := float32(288)
	render := func(c *ui.Context) {
		tTheme := &ui.Theme{Dark: dark}
		p := kit.Colors(dark)
		m := kit.Metrics(false)
		ui.Box(c).Fill().Background(p.SurfaceSubtle).Children(func() {
			ctrl.RenderBody(c, tTheme, p, m, 10)
		})
	}

	tt := ui.NewTester(render, int(width), 680)
	tt.Frame()

	for _, want := range []string{"4 个子会话", "1 待确认", "2 运行中", "1 个子会话", "Mobile WT1: 3-Tab Home Dock"} {
		if !tt.HasText(want) {
			t.Fatalf("expected sidebar folder text %q; got texts=%v", want, tt.Texts())
		}
	}
	if tt.HasText("重构计划 · 分支方案") {
		t.Fatalf("expected collapsed historical fork child hidden by default; got texts=%v", tt.Texts())
	}

	saveShot := func(name string) {
		if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
			_ = os.MkdirAll(dir, 0o755)
			if f, err := os.Create(filepath.Join(dir, name)); err == nil {
				_ = png.Encode(f, tt.Image())
				_ = f.Close()
			}
		}
	}
	saveShot("sidebar-family-light-288.png")

	// Toggle historical fork folder open by clicking its bar.
	_ = tt.Click("1 个子会话")
	tt.Frame()
	if !tt.HasText("重构计划 · 分支方案") {
		t.Fatalf("expected clicking collapsed folder bar to reveal fork child; texts=%v", tt.Texts())
	}

	// Clicking child row selects child session; clicking parent row selects parent session.
	_ = tt.Click("Mobile WT1: 3-Tab Home Dock")
	tt.Frame()
	if host.activeID != "wt1" {
		t.Fatalf("expected activeID wt1 after child click, got %q", host.activeID)
	}
	_ = tt.Click("移动端功能设计与优化")
	tt.Frame()
	if host.activeID != "parent-mob" {
		t.Fatalf("expected activeID parent-mob after parent click, got %q", host.activeID)
	}

	// Collapsing active Working folder hides children cleanly.
	_ = tt.Click("4 个子会话")
	tt.Frame()
	if tt.HasText("Mobile WT1: 3-Tab Home Dock") {
		t.Fatalf("expected WT1 hidden after collapsing folder; texts=%v", tt.Texts())
	}

	// Navigating externally to a collapsed child auto-expands its folder.
	host.activeID = "wt2"
	tt.Frame()
	if !tt.HasText("Mobile WT1: 3-Tab Home Dock") {
		t.Fatalf("expected navigating to child wt2 to auto-expand parent folder; texts=%v", tt.Texts())
	}

	// Also render dark mode & 230pt narrow width snapshots when requested.
	dark = true
	tt.Frame()
	saveShot("sidebar-family-dark-288.png")

	dark = false
	ttNarrow := ui.NewTester(render, 230, 680)
	ttNarrow.Frame()
	for _, want := range []string{"1 个子会话", "4", "1 待确认", "2 运行中"} {
		if !ttNarrow.HasText(want) {
			t.Fatalf("expected narrow 230pt sidebar to render %q cleanly, got %v", want, ttNarrow.Texts())
		}
	}
	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		if f, err := os.Create(filepath.Join(dir, "sidebar-family-light-230.png")); err == nil {
			_ = png.Encode(f, ttNarrow.Image())
			_ = f.Close()
		}
	}
}

func TestSidebarRecentsChildClickAnchorsFamilyAndPhoneRunningFilter(t *testing.T) {
	now := time.Now()
	baseMs := now.Add(-20 * time.Second).UnixMilli()
	proj := agentproto.Project{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}
	host := &testHost{
		projects: []agentproto.Project{proj},
		motion:   int(kit.MotionOff),
		sessions: []agentproto.Session{
			{ID: "fam-a", ProjectID: proj.ID, Title: "Parent A", Status: "idle", CreatedAt: baseMs - 60000, UpdatedAt: baseMs - 50000},
			{ID: "fam-a-ch", ProjectID: proj.ID, Title: "Unread Child", Status: "idle", HasUnread: true, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "fam-a"}, CreatedAt: baseMs - 45000, UpdatedAt: baseMs - 40000},
			{ID: "fam-b", ProjectID: proj.ID, Title: "Parent B", Status: "idle", CreatedAt: baseMs - 10000, UpdatedAt: baseMs - 10000},
		},
	}
	host.onBind = func(id string) {
		for i := range host.sessions {
			if host.sessions[i].ID == id {
				host.sessions[i].HasUnread = false
			}
		}
	}
	ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &ShelfState{}, &PaletteState{}, new(string))
	tt := ui.NewTester(func(c *ui.Context) {
		tTheme := &ui.Theme{Dark: false}
		p := kit.Colors(false)
		m := kit.Metrics(false)
		ui.Box(c).Fill().Background(p.SurfaceSubtle).Children(func() {
			ctrl.RenderBody(c, tTheme, p, m, 10)
		})
	}, 288, 600)
	tt.Frame()

	if err := tt.Click("1 个子会话"); err != nil {
		t.Fatalf("expand folder: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Unread Child"); err != nil {
		t.Fatalf("click Unread Child: %v", err)
	}
	tt.Frame()
	if host.activeID != "fam-a-ch" {
		t.Fatalf("expected activeID fam-a-ch, got %q", host.activeID)
	}
	_, _, rawRecents, _, _, _, _ := ctrl.FamilyBuckets(now)
	if len(rawRecents) < 2 || rawRecents[0].Parent.ID != "fam-b" {
		t.Fatalf("expected natural sort to place fam-b first after reading fam-a-ch, got %+v", rawRecents)
	}
	anchored := ctrl.KeepActiveSidebarRecentFamilies(host.activeID, rawRecents)
	if len(anchored) < 2 || anchored[0].Parent.ID != "fam-a" || ctrl.shelves.SidebarRecentPosition != 0 {
		t.Fatalf("expected fam-a anchored at position 0 on child click, got pos=%d top=%q", ctrl.shelves.SidebarRecentPosition, anchored[0].Parent.ID)
	}
}

func TestSidebarDragSessionGroupingAndRemoval(t *testing.T) {
	now := time.Now()
	baseMs := now.Add(-20 * time.Second).UnixMilli()
	pinnedAt := now.Add(-2 * time.Minute).UnixMilli()
	projLocal := agentproto.Project{ID: "proj-local", Name: "P1", RootPath: "/tmp/p1"}
	projRemote := agentproto.Project{ID: "@host:game/proj-remote", Name: "07", RootPath: "/srv/07"}
	host := &testHost{
		projects: []agentproto.Project{projLocal, projRemote},
		motion:   int(kit.MotionOff),
		sessions: []agentproto.Session{
			{ID: "pin-1", ProjectID: projLocal.ID, Title: "置顶任务", Branch: "main", Status: "idle", PinnedAt: &pinnedAt, PinOrderKey: "a", CreatedAt: baseMs - 1000, UpdatedAt: baseMs - 1000},
			{ID: "root-a", ProjectID: projLocal.ID, Title: "主会话", Branch: "main", Status: "idle", CreatedAt: baseMs - 50000, UpdatedAt: baseMs - 5000},
			{ID: "auto-child", ProjectID: projLocal.ID, Title: "自动子会话", Branch: "feat/auto", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "root-a", SpawnedBySessionID: "root-a", WakeParentSessionID: "root-a"}, CreatedAt: baseMs - 45000, UpdatedAt: baseMs - 6000},
			{ID: "stand-1", ProjectID: projLocal.ID, Title: "独立任务一", Branch: "main", Status: "idle", CreatedAt: baseMs - 40000, UpdatedAt: baseMs - 10000},
			{ID: "stand-2", ProjectID: projLocal.ID, Title: "独立任务二", Branch: "main", Status: "idle", CreatedAt: baseMs - 35000, UpdatedAt: baseMs - 15000},
			{ID: "@host:game/sess-remote", ProjectID: projRemote.ID, Title: "远程游戏会话", Branch: "game", Status: "idle", CreatedAt: baseMs - 30000, UpdatedAt: baseMs - 20000},
			{ID: "root-b", ProjectID: projLocal.ID, Title: "目标文件夹", Branch: "main", Status: "idle", CreatedAt: baseMs - 60000, UpdatedAt: baseMs - 25000},
			{ID: "b-child", ProjectID: projLocal.ID, Title: "已有子项", Branch: "feat/b", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "root-b"}, CreatedAt: baseMs - 55000, UpdatedAt: baseMs - 26000},
		},
	}
	shelves := ShelfState{}
	host.shelvesRef = &shelves
	ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &shelves, &PaletteState{}, new(string))

	dark := false
	render := func(c *ui.Context) {
		tTheme := &ui.Theme{Dark: dark}
		p := kit.Colors(dark)
		m := kit.Metrics(false)
		ui.Box(c).Fill().Background(p.SurfaceSubtle).Children(func() {
			ctrl.RenderBody(c, tTheme, p, m, 10)
		})
	}
	tt := ui.NewTester(render, 288, 760)
	tt.Frame()

	saveShot := func(name string) {
		if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
			_ = os.MkdirAll(dir, 0o755)
			if f, err := os.Create(filepath.Join(dir, name)); err == nil {
				_ = png.Encode(f, tt.Image())
				_ = f.Close()
			}
		}
	}

	requireBtn := func(name string) ui.Rect {
		t.Helper()
		info, ok := tt.AccessByRole(ui.RoleButton, name)
		if !ok || info.Bounds.H <= 0 {
			t.Fatalf("missing button %q; texts=%v", name, tt.Texts())
		}
		return info.Bounds
	}
	requireTextBox := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok || r.H <= 0 {
			t.Fatalf("missing text %q; texts=%v", label, tt.Texts())
		}
		return r
	}
	dragMoveTo := func(from, to ui.Rect) (float32, float32) {
		fx, fy := from.X+from.W/2, from.Y+from.H/2
		tx, ty := to.X+to.W/2, to.Y+to.H/2
		tt.Press(fx, fy)
		tt.Move(fx+8, fy+2)
		tt.Move(tx, ty)
		return tx, ty
	}

	// 1. Standalone -> standalone (without existing folder): hover shows badge, drop forms folder.
	tx, ty := dragMoveTo(requireBtn("独立任务一"), requireBtn("独立任务二"))
	if !tt.HasText("移入子会话") {
		t.Fatalf("expected standalone hover badge 移入子会话, got texts=%v", tt.Texts())
	}
	saveShot("sidebar-drag-over-standalone-light.png")
	tt.Release(tx, ty)
	tt.Frame()
	if host.groups["stand-1"] != "stand-2" || !shelves.FamilyExpanded["stand-2"] {
		t.Fatalf("expected stand-1 grouped under stand-2 and auto-expanded, groups=%+v", host.groups)
	}

	// 2. Drag grouped child back out onto shelf header (listWrap detach fallback).
	tx, ty = dragMoveTo(requireBtn("独立任务一"), requireTextBox("最近会话"))
	if !tt.HasText("松开移出子会话") {
		t.Fatalf("expected listWrap hover to highlight detach pill, texts=%v", tt.Texts())
	}
	tt.Release(tx, ty)
	tt.Frame()
	if _, exists := host.groups["stand-1"]; exists {
		t.Fatalf("expected stand-1 detached cleanly, groups=%+v", host.groups)
	}

	// 3. Drag standalone onto existing folder card (root-a + auto-child) -> auto-expands and captures snapshots.
	tx, ty = dragMoveTo(requireBtn("独立任务一"), requireBtn("主会话"))
	if !tt.HasText("松开移入") {
		t.Fatalf("expected folder card hover label 松开移入, texts=%v", tt.Texts())
	}
	saveShot("sidebar-drag-over-folder-light.png")
	dark = true
	tt.Frame()
	saveShot("sidebar-drag-over-folder-dark.png")
	dark = false
	tt.Release(tx, ty)
	tt.Frame()
	if host.groups["stand-1"] != "root-a" || !tt.HasText("2 个子会话") {
		t.Fatalf("expected stand-1 added to root-a (2 children), groups=%+v texts=%v", host.groups, tt.Texts())
	}

	// 4. Cross-host drag: remote @host:game/sess-remote into local root-a.
	tx, ty = dragMoveTo(requireBtn("远程游戏会话"), requireBtn("主会话"))
	tt.Release(tx, ty)
	tt.Frame()
	if host.groups["sess-remote"] != "root-a" || !tt.HasText("3 个子会话") {
		t.Fatalf("expected remote session grouped under root-a, groups=%+v texts=%v", host.groups, tt.Texts())
	}

	// 5. Same-folder drag is a quiet no-op (must NOT fall through to listWrap detach).
	tx, ty = dragMoveTo(requireBtn("独立任务一"), requireBtn("主会话"))
	tt.Release(tx, ty)
	tt.Frame()
	if host.groups["stand-1"] != "root-a" {
		t.Fatalf("same-folder drag unexpectedly changed group: %+v", host.groups)
	}

	// 6. Reparent child from root-a into collapsed root-b via 450ms spring-loaded expand + drop.
	fx, fy := requireBtn("独立任务一").X+requireBtn("独立任务一").W/2, requireBtn("独立任务一").Y+requireBtn("独立任务一").H/2
	bRect := requireBtn("目标文件夹")
	tt.Press(fx, fy)
	tt.Move(fx+8, fy+2)
	tt.Move(bRect.X+bRect.W/2, bRect.Y+bRect.H/2)
	tt.Advance(250 * time.Millisecond)
	if shelves.FamilyExpanded["root-b"] {
		t.Fatal("folder should not spring-expand before 450ms")
	}
	tt.Advance(250 * time.Millisecond)
	if !shelves.FamilyExpanded["root-b"] || !tt.HasText("已有子项") {
		t.Fatalf("expected collapsed folder root-b to spring-expand after 450ms; texts=%v", tt.Texts())
	}
	tt.Release(bRect.X+bRect.W/2, bRect.Y+bRect.H/2)
	tt.Frame()
	if host.groups["stand-1"] != "root-b" {
		t.Fatalf("expected stand-1 reparented to root-b, groups=%+v", host.groups)
	}

	// 7. Drag grouped child onto floating bottom detach drop zone (and capture snapshot).
	fx = requireBtn("独立任务一").X + requireBtn("独立任务一").W/2
	fy = requireBtn("独立任务一").Y + requireBtn("独立任务一").H/2
	tt.Press(fx, fy)
	tt.Move(fx+8, fy+2)
	pill := requireTextBox("拖到此处移出子会话")
	tt.Move(pill.X+pill.W/2, pill.Y+pill.H/2)
	if !tt.HasText("松开移出子会话") {
		t.Fatalf("expected floating detach pill to switch to 松开移出子会话, texts=%v", tt.Texts())
	}
	saveShot("sidebar-drag-detach-pill-light.png")
	tt.Release(pill.X+pill.W/2, pill.Y+pill.H/2)
	tt.Frame()
	if _, exists := host.groups["stand-1"]; exists {
		t.Fatalf("expected drop on floating detach pill to clear stand-1 override, groups=%+v", host.groups)
	}

	// 8. Detach auto-lineage child -> stores "-" without mutating Lineage; re-drag back -> deletes override.
	fx = requireBtn("自动子会话").X + requireBtn("自动子会话").W/2
	fy = requireBtn("自动子会话").Y + requireBtn("自动子会话").H/2
	tt.Press(fx, fy)
	tt.Move(fx+8, fy+2)
	pill = requireTextBox("拖到此处移出子会话")
	tt.Move(pill.X+pill.W/2, pill.Y+pill.H/2)
	tt.Release(pill.X+pill.W/2, pill.Y+pill.H/2)
	tt.Frame()
	if host.groups["auto-child"] != kongproto.SidebarSessionGroupDetached {
		t.Fatalf("expected detached auto-lineage child to persist '-', got %+v", host.groups)
	}
	autoSess, _ := host.FindSession("auto-child")
	if autoSess.Lineage.ForkedFromID != "root-a" || autoSess.Lineage.SpawnedBySessionID != "root-a" || autoSess.Lineage.WakeParentSessionID != "root-a" {
		t.Fatalf("detaching mutated underlying SessionLineage: %+v", autoSess.Lineage)
	}
	tx, ty = dragMoveTo(requireBtn("自动子会话"), requireBtn("主会话"))
	tt.Release(tx, ty)
	tt.Frame()
	if _, exists := host.groups["auto-child"]; exists {
		t.Fatalf("re-dragging auto-child onto original auto-parent should delete override, got %+v", host.groups)
	}

	// 9. Pinned session dragged into unpinned folder unpins automatically so it stays inside the folder.
	tx, ty = dragMoveTo(requireBtn("置顶任务"), requireBtn("主会话"))
	tt.Release(tx, ty)
	tt.Frame()
	if host.groups["pin-1"] != "root-a" || !slices.Contains(host.unpinnedIDs, "pin-1") {
		t.Fatalf("expected pinned session unpinned and grouped under root-a, groups=%+v unpinned=%v", host.groups, host.unpinnedIDs)
	}

	// 10. Cycle prevention: parent cannot be dropped onto its own child (or via mutation resolver).
	if SidebarGroupCreatesCycle(host.sessions, host.groups, "root-a", "sess-remote") != true {
		t.Fatal("expected cycle check to reject moving parent root-a under its child sess-remote")
	}
	if _, ok := ResolveSidebarSessionGroupMutation(host.sessions, host.groups, "root-a", "@host:game/sess-remote"); ok {
		t.Fatal("ResolveSidebarSessionGroupMutation must reject cycle")
	}

	// 11. Context menu "移出子会话" appears on grouped child and detaches cleanly, absent on standalone.
	childMenuBuilder := host.menuBuilders["session-actions-sess-child-@host:game/sess-remote"]
	if childMenuBuilder == nil {
		t.Fatalf("missing context menu builder for grouped remote child; keys=%v", maps.Keys(host.menuBuilders))
	}
	var removeAction func()
	for _, it := range childMenuBuilder() {
		if it.Label == "移出子会话" {
			removeAction = it.Run
			break
		}
	}
	if removeAction == nil {
		t.Fatal("expected grouped child context menu to include 移出子会话")
	}
	standaloneMenuBuilder := host.menuBuilders["session-actions-sess-stand-1"]
	if standaloneMenuBuilder == nil {
		t.Fatalf("missing standalone context menu builder")
	}
	for _, it := range standaloneMenuBuilder() {
		if it.Label == "移出子会话" {
			t.Fatal("standalone session menu must not include 移出子会话")
		}
	}
	removeAction()
	tt.Frame()
	if _, exists := host.groups["sess-remote"]; exists {
		t.Fatalf("expected context menu removal to clear sess-remote group, got %+v", host.groups)
	}
}

func TestSidebarFamilyMenuMarkAllRead(t *testing.T) {
	now := time.Now()
	recentMs := now.Add(-10 * time.Minute).UnixMilli()
	host := &testHost{
		projects: []agentproto.Project{{ID: "proj-1", Name: "Kong"}},
		sessions: []agentproto.Session{
			{ID: "p-read", ProjectID: "proj-1", Title: "Read Parent", Status: "idle", UpdatedAt: recentMs},
			{ID: "c-unread", ProjectID: "proj-1", Title: "Unread Child", Status: "idle", HasUnread: true, UpdatedAt: recentMs, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "p-read"}},
			{ID: "p-run", ProjectID: "proj-1", Title: "Running Parent", Status: "running", UpdatedAt: recentMs},
			{ID: "c-run-unread", ProjectID: "proj-1", Title: "Running Child Unread", Status: "idle", HasUnread: true, UpdatedAt: recentMs, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "p-run"}},
			{ID: "stand-read", ProjectID: "proj-1", Title: "Standalone Read", Status: "idle", UpdatedAt: recentMs},
		},
	}
	ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &ShelfState{
		WorkingExpanded: true,
		FamilyExpanded:  map[string]bool{"p-read": true, "p-run": true},
	}, &PaletteState{}, new(string))

	tt := ui.NewTester(func(c *ui.Context) {
		tTheme := &ui.Theme{Dark: false}
		p := kit.Colors(false)
		m := kit.Metrics(false)
		ui.Box(c).Fill().Background(p.SurfaceSubtle).Children(func() {
			ctrl.RenderBody(c, tTheme, p, m, 10)
		})
	}, 288, 760)
	tt.Frame()

	tx := locales.In("zh-Hans")
	findMenuFor := func(suffix string, wantChild bool) []kit.ActionSheetItem {
		for k, b := range host.menuBuilders {
			if strings.HasSuffix(k, suffix) && strings.Contains(k, "child-") == wantChild {
				return b()
			}
		}
		t.Fatalf("missing menu builder for %s (child=%v); keys=%v", suffix, wantChild, slices.Collect(maps.Keys(host.menuBuilders)))
		return nil
	}
	findItem := func(items []kit.ActionSheetItem, label string) (kit.ActionSheetItem, bool) {
		for _, it := range items {
			if it.Label == label {
				return it, true
			}
		}
		return kit.ActionSheetItem{}, false
	}

	readParentMenu := findMenuFor("-p-read", false)
	markAllItem, ok := findItem(readParentMenu, tx.AgentMarkFamilyRead())
	if !ok {
		t.Fatalf("expected %q on read parent with unread child, got %v", tx.AgentMarkFamilyRead(), readParentMenu)
	}
	if _, hasUnreadSelf := findItem(readParentMenu, tx.AgentMarkSessionUnread()); !hasUnreadSelf {
		t.Fatalf("expected %q alongside Mark Family Read for read parent", tx.AgentMarkSessionUnread())
	}
	markAllItem.Run()
	if len(host.unreadCalls) != 1 || host.unreadCalls[0].id != "p-read" || host.unreadCalls[0].unread {
		t.Fatalf("unexpected unreadCalls after Mark Family Read: %+v", host.unreadCalls)
	}

	runParentMenu := findMenuFor("-p-run", false)
	if _, ok := findItem(runParentMenu, tx.AgentMarkFamilyRead()); !ok {
		t.Fatalf("expected %q on running parent with unread grouped child, got %v", tx.AgentMarkFamilyRead(), runParentMenu)
	}
	if _, ok := findItem(runParentMenu, tx.AgentSettleSession()); ok {
		t.Fatal("running parent menu must not offer settle")
	}

	childMenu := findMenuFor("-c-unread", true)
	if _, ok := findItem(childMenu, tx.AgentMarkFamilyRead()); ok {
		t.Fatalf("child menu must not offer %q", tx.AgentMarkFamilyRead())
	}
	standaloneMenu := findMenuFor("-stand-read", false)
	if _, ok := findItem(standaloneMenu, tx.AgentMarkFamilyRead()); ok {
		t.Fatalf("standalone menu must not offer %q", tx.AgentMarkFamilyRead())
	}
}

func (h *testHost) PulseApprovals(*ui.Context) []string                      { return h.cards }
func (h *testHost) RenderPulseApprovals(*ui.Context, *ui.Theme, kit.Palette) {}
func (h *testHost) PulseScreens() int                                        { return 0 }
func (h *testHost) RenderPulseScreens(*ui.Context, *ui.Theme, kit.Palette)   {}
func (h *testHost) PulseBots() (int, int)                                    { return 0, 0 }
func (h *testHost) RenderPulseBots(*ui.Context, kit.Palette)                 {}
func (h *testHost) PaletteTasks(string, int) []PaletteTask                   { return h.tasks }
func (h *testHost) TasksRev() uint64                                         { return 0 }
func (h *testHost) OpenTask(id string)                                       { h.openedTask = id }

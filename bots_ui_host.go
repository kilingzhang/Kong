package main

import (
	"cmp"
	"errors"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	botsui "kong/internal/ui/bots"
	chat "kong/internal/ui/chat"
	"kong/internal/ui/kit"
	workflowsui "kong/internal/ui/workflows"
	"kong/locales"
)

func (a *app) botsUI() *botsui.Controller {
	if a.subsystems.bots == nil {
		a.subsystems.bots = botsui.New(&botsUIHost{a: a})
	}
	return a.subsystems.bots
}

// openBotChat shows a bot's chat: in the current pane on desktop, full screen
// on the phone.
func (a *app) openBotChat(chatSessionID string) {
	if chatSessionID == "" {
		return
	}
	ws := a.wsCtrl()
	ws.NavA.CompactSidebarOpen = false
	ws.EnterPhoneThreadView()
	// A Bot's room may show in place of its chat; picking the Bot brings
	// the chat back.
	if blk := ws.EnsureLayout().BotChatBlock(); blk != nil {
		blk.RoomID = ""
	}
	a.chatCtrl().BindActivePaneToSession(chatSessionID)
}

// openBotApps opens Connect apps.
func (a *app) openBotApps() {
	a.wsCtrl().NavA.CompactSidebarOpen = false
	a.botsUI().OpenApps()
	a.invalidateAllWindows()
}

// openSignInBrowser opens an app's sign-in page in the browser.
func (a *app) openSignInBrowser(url string) {
	go func() {
		if err := (&gatewayHost{a: a}).OpenExternalURL(url); err != nil {
			a.postHubUIUpdate(func() { a.shell().QueueToast("error", a.msg().BotsApps(), a.gwMgr().FormatAppError(err)) })
		}
	}()
}

type botsUIHost struct {
	a *app
}

func (h *botsUIHost) Tx(c *ui.Context) locales.Messages  { return h.a.tx(c) }
func (h *botsUIHost) Bots() *agentchat.BotsController    { return h.a.bots() }
func (h *botsUIHost) Motion() int                        { return h.a.motion }
func (h *botsUIHost) TouchHapticSelection(c *ui.Context) { h.a.wsCtrl().TouchHapticSelection(c) }
func (h *botsUIHost) TouchControlSize(c *ui.Context, d float32) float32 {
	return h.a.wsCtrl().TouchControlSize(c, d)
}
func (h *botsUIHost) ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxW float32) (bool, float32) {
	return h.a.wsCtrl().ConfigureAdaptiveDialog(c, backdrop, panel, maxW)
}
func (h *botsUIHost) StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts kit.AdaptiveDialogPanelOpts) {
	h.a.wsCtrl().StyleAdaptiveDialogPanel(c, panel, opts)
}
func (h *botsUIHost) BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts kit.AdaptiveSheetGestureOpts) bool {
	return h.a.wsCtrl().BindAdaptiveSheetGesture(c, backdrop, panel, opts)
}
func (h *botsUIHost) AttachAdaptiveMenuButtonLazy(c *ui.Context, p kit.Palette, btn ui.Element, key, title string, build func() []kit.ActionSheetItem) {
	h.a.wsCtrl().AttachAdaptiveMenuButtonLazy(c, p, btn, key, title, build)
}
func (h *botsUIHost) AttachAdaptiveContextMenuLazy(c *ui.Context, p kit.Palette, el ui.Element, key, title string, build func() []kit.ActionSheetItem) {
	h.a.wsCtrl().AttachAdaptiveContextMenuLazy(c, p, el, key, title, build)
}
func (h *botsUIHost) DefaultEngine(serverID string) string {
	return h.a.chatCtrl().DefaultEngineForServer(normalizeServerID(serverID))
}
func (h *botsUIHost) LoadAgents(serverID string) {
	h.a.scheduledTasks().EnsureModelCatalogsAsync(normalizeServerID(serverID))
}
func (h *botsUIHost) RenderAgentFields(c *ui.Context, p kit.Palette, o kit.ModelRuntimeFieldsOpts) {
	h.a.settingsCtrl().RenderAgentChoice(c, p, h.a.tx(c), o)
}
func (h *botsUIHost) MonoFontFamily() string { return h.a.monoFontFamily() }
func (h *botsUIHost) UILanguage() string     { return h.a.currentLocale() }

// sortRemoteServerIDs sorts the hosts after a leading local one by name.
// Connected hosts come from a map, so without it pickers and the "first
// connected host" default would change from frame to frame.
func sortRemoteServerIDs(ids []string, label func(string) string) {
	remote := ids
	if len(ids) > 0 && ids[0] == localServerID {
		remote = ids[1:]
	}
	labels := make(map[string]string, len(remote))
	for _, sid := range remote {
		labels[sid] = strings.ToLower(label(sid))
	}
	slices.SortFunc(remote, func(a, b string) int {
		return cmp.Or(strings.Compare(labels[a], labels[b]), strings.Compare(a, b))
	})
}

func (h *botsUIHost) ConnectedServerIDs() []string {
	ids := h.a.scheduledTasks().ServerIDs()
	if i := slices.Index(ids, localServerID); i > 0 {
		ids = append([]string{localServerID}, append(ids[:i:i], ids[i+1:]...)...)
	}
	return ids
}
func (h *botsUIHost) ServerLabel(serverID string) string {
	label := h.a.gwMgr().ServerLabelOrEmpty(serverID)
	if label == "" && kit.NormalizeServerID(serverID) == localServerID {
		return h.a.msg().BotsYourComputer() // not connected yet, so its name is unknown
	}
	return kit.FirstNonEmptyString(label, h.a.gwMgr().ServerLabel(serverID))
}
func (h *botsUIHost) OpenSession(sessionID string) { h.a.openBotChat(sessionID) }

func (h *botsUIHost) BotWorkSessions(serverID, botID string) []botsui.WorkSession {
	if botID == "" {
		return nil
	}
	var out []botsui.WorkSession
	for _, sess := range h.a.chatCtrl().State.Index.Sessions {
		if sess.IsBotWork() && sess.BotID == botID && sess.ArchivedAt == nil && !sess.IsHiddenChild() && h.isOn(serverID, sess) {
			out = append(out, h.workSession(sess))
		}
	}
	slices.SortFunc(out, func(a, b botsui.WorkSession) int {
		if c := cmp.Compare(b.UpdatedAt, a.UpdatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func (h *botsUIHost) isOn(serverID string, sess agentproto.Session) bool {
	return normalizeServerID(kit.AgentSessionServerID(sess)) == normalizeServerID(serverID)
}

func (h *botsUIHost) workSession(sess agentproto.Session) botsui.WorkSession {
	cc := h.a.chatCtrl()
	projName := ""
	if proj, ok := cc.AgentFindProject(sess.ProjectID); ok && !proj.IsBotWorkspace() {
		projName = strings.TrimSpace(kit.ProjectDisplayName(h.a.msg(), proj))
	}
	running := sess.Status == "running" || sess.HasActiveWork()
	at := max(sess.UpdatedAt, sess.CreatedAt)
	if running {
		at = sess.CreatedAt
	}
	return botsui.WorkSession{
		ID:             sess.ID,
		Title:          strings.TrimSpace(chat.AgentSessionTitleText(sess.Title)),
		ProjectName:    projName,
		Running:        running,
		Waiting:        !running && (sess.PendingCount > 0 || sess.AwaitingInput),
		Failed:         !running && sess.Status == "error",
		ShowInSessions: sess.ShowInSessions,
		MayShowInList:  cc.AgentMayShowInList(sess),
		Archived:       sess.ArchivedAt != nil,
		UpdatedAt:      at,
	}
}

func (h *botsUIHost) ArchivedBotWork(serverID, botID string, limit int) ([]botsui.WorkSession, int) {
	chats := h.a.chatCtrl().AgentOwnedChats(agentproto.SessionOwner{Kind: agentproto.OwnerBot, ID: botID}, limit)
	var out []botsui.WorkSession
	for _, sess := range chats.Archived {
		if h.isOn(serverID, sess) {
			out = append(out, h.workSession(sess))
		}
	}
	return out, chats.ArchivedTotal
}

func (h *botsUIHost) workflowArgs(c *ui.Context, p kit.Palette) workflowsui.Args {
	return workflowsui.Args{Theme: c.Theme(), Palette: p, Tx: h.a.tx(c)}
}

func (h *botsUIHost) RenderFlowField(c *ui.Context, p kit.Palette, f botsui.FlowField) {
	h.a.workflowsUI().RenderRoutineField(c, workflowsui.RoutineArgs{
		Args: h.workflowArgs(c, p), ServerID: normalizeServerID(f.ServerID), Flow: f.Flow, Disabled: f.Disabled, Set: f.Set,
	})
}

func (h *botsUIHost) RenderFlowTag(c *ui.Context, p kit.Palette, serverID string, f agentproto.BotRoutineFlow) {
	h.a.workflowsUI().RenderScheduleTag(c, h.workflowArgs(c, p), normalizeServerID(serverID), f.Template, f.Name, func() {})
}

func (h *botsUIHost) FlowRunAt(c *ui.Context, p kit.Palette, flowID string) string {
	run, ok := h.a.workflowsUI().ScheduleRun(c, h.workflowArgs(c, p), flowID)
	if !ok {
		return ""
	}
	if run.At == "" {
		return run.State
	}
	return run.State + " · " + run.At
}

func (h *botsUIHost) OpenFlowRun(flowID string) {
	h.a.workflowsUI().LeadToRun(flowID)
	h.a.invalidateAllWindows()
}

func (h *botsUIHost) OpenWorkSession(sessionID string) {
	h.a.chatCtrl().AgentOpenSessionFromSearch(sessionID)
}

func (h *botsUIHost) OpenSessionAnywhere(rawID string) bool {
	cc := h.a.chatCtrl()
	for _, sess := range cc.State.Index.Sessions {
		if _, raw := splitServerEntityID(sess.ID); raw == rawID || sess.ID == rawID {
			cc.BindActivePaneToSession(sess.ID)
			return true
		}
	}
	return false
}

func (h *botsUIHost) StopWorkSession(sessionID string) {
	h.a.chatCtrl().AgentInterruptTurn(sessionID)
}

func (h *botsUIHost) SetWorkSessionShowInSessions(sessionID string, show bool) {
	h.a.chatCtrl().AgentSetSessionShowInSessions(sessionID, show)
}

func (h *botsUIHost) RenderWorkSessionTranscript(c *ui.Context, p kit.Palette, sessionID string, width, height float32) bool {
	cc := h.a.chatCtrl()
	sess, ok := cc.AgentFindSessionAny(sessionID)
	if !ok {
		return false
	}
	cc.RenderWorkSessionTranscriptPreview(c, chat.SessionTranscriptPreviewArgs{
		Theme:    c.Theme(),
		Palette:  p,
		Messages: h.a.tx(c),
		Session:  sess,
		Width:    width,
		Height:   height,
	})
	return true
}

func (h *botsUIHost) SetWorkSessionPreview(sessionID string) {
	h.a.chatCtrl().SetWorkSessionPreview(sessionID)
}

func (h *botsUIHost) SendWorkSessionMessage(sessionID, text string) {
	h.a.chatCtrl().AgentQuickSendTurn(sessionID, text, "", "")
}

func (h *botsUIHost) RenderMarkdown(c *ui.Context, source string) {
	style := chat.AgentMarkdownCardStyle
	if kit.IsPhoneWorkspace(c) {
		style = chat.AgentMarkdownChatStyle
	}
	h.a.chatCtrl().RenderAgentMarkdown(c, chat.AgentMarkdownRenderOpts{Source: source, Style: style, Tx: h.a.tx(c)})
}
func (h *botsUIHost) PickPicture(onPick func(data []byte)) { h.a.pickBotPicture(onPick) }
func (h *botsUIHost) QueueToast(kind, title, detail string) {
	h.a.shell().QueueToast(kind, title, detail)
}
func (h *botsUIHost) SetSessionUnread(sessionID string, unread bool) {
	h.a.chatCtrl().AgentSetSessionUnread(sessionID, unread)
}
func (h *botsUIHost) AskForAlerts()                { h.a.askForPhoneAlerts() }
func (h *botsUIHost) AlertsRefused() bool          { return h.a.phoneAlertsRefused() }
func (h *botsUIHost) OpenAlertSettings()           { h.a.openPhoneAlertSettings() }
func (h *botsUIHost) FormatError(err error) string { return h.a.formatBotError(err) }

// formatBotError says in the user's language what went wrong with a Bot.
func (a *app) formatBotError(err error) string {
	if errors.Is(err, agentchat.ErrBotHostOffline) {
		return a.msg().BotsComputerOffline()
	}
	return a.gwMgr().FormatAppError(err)
}

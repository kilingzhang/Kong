package main

import (
	"cmp"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	botsui "kong/internal/ui/bots"
	chat "kong/internal/ui/chat"
	"kong/internal/ui/kit"
	"kong/internal/ui/workspace"
	"kong/locales"
)

func (a *app) botsUI() *botsui.Controller {
	if a.subsystems.bots == nil {
		a.subsystems.bots = botsui.New(&botsUIHost{a: a})
	}
	return a.subsystems.bots
}

// openBotPage shows a bot's page: a right panel tab of its chat on desktop.
func (a *app) openBotPage(chatSessionID string) {
	if chatSessionID == "" {
		return
	}
	ws := a.wsCtrl()
	ws.NavA.CompactSidebarOpen = false
	ws.EnterPhoneThreadView()
	blk := a.chatCtrl().BindWorkspaceChat(chatSessionID, "")
	if blk == nil {
		a.chatCtrl().BindActivePaneToSession(chatSessionID)
		return
	}
	ws.OpenRightPanelSurface(blk.ID, workspace.RPKindBot, "")
}

type botsUIHost struct {
	a *app
}

func (h *botsUIHost) Tx(c *ui.Context) locales.Messages  { return h.a.tx(c) }
func (h *botsUIHost) Bots() *agentchat.BotsController    { return h.a.bots() }
func (h *botsUIHost) Motion() int                        { return h.a.motion }
func (h *botsUIHost) Material() int                      { return h.a.material }
func (h *botsUIHost) UseTouchUI(c *ui.Context) bool      { return h.a.wsCtrl().UseTouchUI(c) }
func (h *botsUIHost) TouchHapticSelection(c *ui.Context) { h.a.wsCtrl().TouchHapticSelection(c) }
func (h *botsUIHost) MonoFontFamily() string             { return h.a.monoFontFamily() }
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
func (h *botsUIHost) RenderModelRuntimeFields(c *ui.Context, p kit.Palette, tx locales.Messages, o kit.ModelRuntimeFieldsOpts) {
	h.a.settingsCtrl().RenderModelRuntimeFields(c, p, tx, o)
}
func (h *botsUIHost) ConnectedServerIDs() []string {
	ids := h.a.scheduledTasks().ServerIDs()
	if i := slices.Index(ids, localServerID); i > 0 {
		ids = append([]string{localServerID}, append(ids[:i:i], ids[i+1:]...)...)
	}
	return ids
}
func (h *botsUIHost) ServerLabel(serverID string) string { return h.a.gwMgr().ServerLabel(serverID) }
func (h *botsUIHost) UserProjectsOnServer(serverID string) []agentproto.Project {
	return h.a.scheduledTasks().ProjectsOnServer(serverID)
}
func (h *botsUIHost) OpenSession(sessionID string) {
	ws := h.a.wsCtrl()
	ws.NavA.CompactSidebarOpen = false
	ws.EnterPhoneThreadView()
	h.a.chatCtrl().BindActivePaneToSession(sessionID)
}
func (h *botsUIHost) BotWorkSessions(serverID, botID string) []agentproto.Session {
	sid := normalizeServerID(serverID)
	var out []agentproto.Session
	for _, sess := range h.a.chatCtrl().AgentVisibleSessions() {
		if sess.BotID != botID || sess.IsBotChat() || sess.ArchivedAt != nil {
			continue
		}
		if normalizeServerID(kit.AgentSessionServerID(sess)) != sid {
			continue
		}
		out = append(out, sess)
	}
	slices.SortStableFunc(out, func(x, y agentproto.Session) int {
		return cmp.Compare(max(y.UpdatedAt, y.CreatedAt), max(x.UpdatedAt, x.CreatedAt))
	})
	return out
}
func (h *botsUIHost) SessionTitleText(title string) string { return chat.AgentSessionTitleText(title) }
func (h *botsUIHost) SessionMeta(tx locales.Messages, sess agentproto.Session) string {
	parts := make([]string, 0, 2)
	if proj, ok := h.a.chatCtrl().AgentFindProject(sess.ProjectID); ok {
		parts = append(parts, kit.ProjectDisplayName(tx, proj))
	}
	if eng := sess.EffectiveEngine(); eng != "" {
		parts = append(parts, h.a.settingsCtrl().EngineDisplayLabel(tx, eng))
	}
	return strings.Join(parts, " · ")
}
func (h *botsUIHost) QueueToast(kind, title, detail string) {
	h.a.shell().QueueToast(kind, title, detail)
}
func (h *botsUIHost) FormatError(err error) string { return h.a.gwMgr().FormatAppError(err) }
func (h *botsUIHost) BotRoutines(serverID, botID string) ([]agentproto.ScheduledTask, string) {
	ctl := h.a.scheduledTasks()
	st := ctl.StateForServer(serverID)
	if !st.Loaded && !st.Loading {
		ctl.RefreshForServerAsync(serverID)
	}
	var out []agentproto.ScheduledTask
	for _, task := range st.Tasks {
		if task.BotID == botID {
			out = append(out, task)
		}
	}
	slices.SortStableFunc(out, func(x, y agentproto.ScheduledTask) int {
		return cmp.Compare(x.CreatedAt, y.CreatedAt)
	})
	return out, st.TimeZone
}
func (h *botsUIHost) OpenRoutineEditor(serverID, botID string, task *agentproto.ScheduledTask) {
	h.a.settingsCtrl().OpenRoutineEditor(serverID, botID, task)
}
func (h *botsUIHost) SetRoutineEnabledAsync(serverID, taskID string, enabled bool, onDone func(error)) {
	h.a.scheduledTasks().SetEnabledAsync(serverID, taskID, enabled, func(_ agentproto.ScheduledTask, err error) { onDone(err) })
}
func (h *botsUIHost) DeleteRoutineAsync(serverID, taskID string, onDone func(error)) {
	h.a.scheduledTasks().DeleteAsync(serverID, taskID, onDone)
}
func (h *botsUIHost) RunRoutineNowAsync(serverID, taskID string, onDone func(error)) {
	h.a.scheduledTasks().RunNowAsync(serverID, taskID, func(_ agentproto.ScheduledTaskRunNowResult, err error) { onDone(err) })
}

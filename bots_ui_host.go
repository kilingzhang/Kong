package main

import (
	"cmp"
	"math"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/client/agentchat"
	botsui "kong/internal/ui/bots"
	chat "kong/internal/ui/chat"
	"kong/internal/ui/kit"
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
	h.a.settingsCtrl().RenderModelRuntimeFields(c, p, h.a.tx(c), o)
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
func (h *botsUIHost) ServerLabel(serverID string) string { return h.a.gwMgr().ServerLabel(serverID) }
func (h *botsUIHost) OpenSession(sessionID string)       { h.a.openBotChat(sessionID) }

// DraftInChat leaves the bot's details on the phone, where they cover the
// chat: opening the chat puts it in front again.
func (h *botsUIHost) DraftInChat(chatSessionID, text string) {
	ws := h.a.wsCtrl()
	ws.NavA.CompactSidebarOpen = false
	ws.EnterPhoneThreadView()
	blk := h.a.chatCtrl().BindWorkspaceChat(chatSessionID, "")
	if blk == nil {
		return
	}
	pv := h.a.chatCtrl().State.EnsurePaneView(blk.ID)
	if draft := strings.TrimRight(pv.Draft, " \n"); strings.HasSuffix(draft, strings.TrimSpace(text)) {
		text = pv.Draft
	} else if draft != "" {
		text = draft + "\n\n" + text
	}
	// The composer makes the edit itself, which leaves the caret after it.
	pv.TriggerUI.PendingTextReplace = &chat.AgentPendingReplace{Start: 0, End: math.MaxInt, Text: text}
	pv.CompFocus.ComposerFocused = true
	pv.CompFocus.ComposerFocusBind = true
	h.a.invalidateAllWindows()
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
func (h *botsUIHost) FormatError(err error) string { return h.a.gwMgr().FormatAppError(err) }

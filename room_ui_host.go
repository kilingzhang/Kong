package main

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/kongproto"
	chat "kong/internal/ui/chat"
	"kong/internal/ui/kit"
	overviewui "kong/internal/ui/overview"
	roomui "kong/internal/ui/room"
	"kong/locales"
)

func (a *app) roomUI() *roomui.Controller {
	if a.subsystems.room == nil {
		a.subsystems.room = roomui.New(&roomUIHost{a: a})
	}
	return a.subsystems.room
}

// openRoom shows a room in the active pane, full screen on the phone.
func (a *app) openRoom(roomKey string) {
	if roomKey == "" {
		return
	}
	a.wsCtrl().NavA.CompactSidebarOpen = false
	a.chatCtrl().BindActivePaneToRoom(roomKey)
}

type roomUIHost struct {
	a *app
}

func (h *roomUIHost) Rooms() *agentchat.RoomsController { return h.a.rooms() }
func (h *roomUIHost) FindSession(id string) (agentproto.Session, bool) {
	return h.a.chatCtrl().AgentFindSession(id)
}
func (h *roomUIHost) FindProject(id string) (agentproto.Project, bool) {
	return h.a.chatCtrl().AgentFindProject(id)
}
func (h *roomUIHost) ServerLabel(serverID string) string {
	return (&botsUIHost{a: h.a}).ServerLabel(serverID)
}

// Computers lists the computers in reach with what keeps a member off each,
// as Run on Another Device does. The room's own needs nothing.
func (h *roomUIHost) Computers(tx locales.Messages, roomServer string) []roomui.Computer {
	gw := h.a.gwMgr()
	cards := map[string]kongproto.NodeCard{}
	for _, card := range gw.DeviceNodeCards() {
		if id := strings.TrimSpace(card.HostID); id != "" {
			cards[normalizeServerID(gw.ServerIDForDevice(id))] = card
		}
	}
	room := normalizeServerID(roomServer)
	ids := h.a.scheduledTasks().ServerIDs()
	sortRemoteServerIDs(ids, h.ServerLabel)
	if i := slices.Index(ids, room); i > 0 {
		ids = slices.Insert(slices.Delete(ids, i, i+1), 0, room)
	}
	var out []roomui.Computer
	for _, sid := range ids {
		pc := roomui.Computer{ServerID: sid, Label: h.ServerLabel(sid)}
		pc.Ref = pc.Label
		if card, ok := cards[sid]; ok {
			pc.Ref = card.HostID
			if sid != room {
				pc.Why, pc.CanSetUp = kit.FileAccessNeed(tx, &card)
			}
		}
		out = append(out, pc)
	}
	return out
}
func (h *roomUIHost) SetUpFileAccess(tx locales.Messages, serverID string, done func(string)) {
	h.a.chatCtrl().SetUpFileAccess(tx, serverID, done)
}
func (h *roomUIHost) RenderMarkdown(c *ui.Context, o roomui.MarkdownOpts) ui.Element {
	style := chat.AgentMarkdownChatStyle
	if o.FontSize > 0 && o.FontSize < 14 {
		style = chat.AgentMarkdownCardStyle
	}
	return h.a.chatCtrl().RenderAgentMarkdown(c, chat.AgentMarkdownRenderOpts{
		BlockID: o.BlockID, Source: o.Source, Style: style, Tone: o.Tone, MaxLines: o.MaxLines, Tx: h.a.tx(c),
	})
}
func (h *roomUIHost) OpenSession(sessionID string) {
	if sessionID == "" {
		return
	}
	h.a.wsCtrl().NavA.CompactSidebarOpen = false
	h.a.chatCtrl().OpenFullChat(sessionID)
}
func (h *roomUIHost) OpenRoom(roomKey string) { h.a.openRoom(roomKey) }
func (h *roomUIHost) MarkRead(sessionID string) {
	h.a.chatCtrl().AgentSetSessionUnread(sessionID, false)
}
func (h *roomUIHost) NewChat(projectID, blockID string) {
	h.a.chatCtrl().AgentCreateSession(projectID, blockID)
}

// ShowDiff opens what the room changed as a tab of the right panel, beside
// the room. The tab is named by the path's last part, so a slash in the
// title ("high/normal/low") becomes a look-alike that does not split it.
func (h *roomUIHost) ShowDiff(blockID, title string, diff agentproto.RoomDiff) {
	h.a.explorer().OpenFilePreviewFromBlock(blockID, "", kit.FilePreviewTarget{
		Path: strings.ReplaceAll(title, "/", "\u2215"), Diff: diff.Patch, DiffKind: "update", PreferDiff: true,
	})
}
func (h *roomUIHost) QueueToast(kind, title, detail string) {
	h.a.shell().QueueToast(kind, title, detail)
}
func (h *roomUIHost) FormatError(err error) string { return h.a.gwMgr().FormatAppError(err) }
func (h *roomUIHost) AgentTones(t *ui.Theme, p kit.Palette) kit.AgentTones {
	return h.a.agentChatTones(t, p)
}
func (h *roomUIHost) Motion() int   { return h.a.motion }
func (h *roomUIHost) Material() int { return h.a.material }
func (h *roomUIHost) TouchControlSize(c *ui.Context, d float32) float32 {
	return h.a.wsCtrl().TouchControlSize(c, d)
}
func (h *roomUIHost) ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxW float32) (bool, float32) {
	return h.a.wsCtrl().ConfigureAdaptiveDialog(c, backdrop, panel, maxW)
}
func (h *roomUIHost) StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts kit.AdaptiveDialogPanelOpts) {
	h.a.wsCtrl().StyleAdaptiveDialogPanel(c, panel, opts)
}
func (h *roomUIHost) BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts kit.AdaptiveSheetGestureOpts) bool {
	return h.a.wsCtrl().BindAdaptiveSheetGesture(c, backdrop, panel, opts)
}
func (h *roomUIHost) AttachMenu(c *ui.Context, p kit.Palette, btn ui.Element, key, title string, build func() []kit.ActionSheetItem) {
	h.a.wsCtrl().AttachAdaptiveMenuButtonLazy(c, p, btn, key, title, build)
}
func (h *roomUIHost) LoadAgents(serverID string) {
	h.a.scheduledTasks().EnsureModelCatalogsAsync(normalizeServerID(serverID))
}
func (h *roomUIHost) RenderAgentFields(c *ui.Context, p kit.Palette, o kit.ModelRuntimeFieldsOpts) {
	h.a.settingsCtrl().RenderModelRuntimeFields(c, p, h.a.tx(c), o)
}
func (h *roomUIHost) DefaultEngine(serverID string) string {
	return h.a.chatCtrl().DefaultEngineForServer(normalizeServerID(serverID))
}
func (h *roomUIHost) Installed(serverID, engine string) (bool, bool) {
	return h.a.settingsCtrl().EngineInstalledStatusForServer(serverID, engine)
}
func (h *roomUIHost) SignedOut(serverID, engine string) bool {
	return h.a.settingsCtrl().EngineSignedOutForServer(serverID, engine)
}
func (h *roomUIHost) HasModel(serverID, engine, model string) (bool, bool) {
	if !h.a.settingsCtrl().ModelCatalogLoadedForEngine(serverID, engine) {
		return false, false
	}
	_, has := h.a.settingsCtrl().ModelOptionForEngine(serverID, engine, model)
	return has, true
}

func (h *chatHost) OpenRoomSheet(projectID, sessionID, goal string) {
	h.a.roomUI().OpenNew(projectID, sessionID, goal)
	h.a.invalidateAllWindows()
}
func (h *chatHost) OpenRoom(roomKey string) { h.a.openRoom(roomKey) }

// RenderRoomMemberLine names the room a session is a member of.
func (h *chatHost) RenderRoomMemberLine(c *ui.Context, o chat.RoomMemberLineOpts) {
	h.a.roomUI().RenderMemberLine(c, roomui.MemberLineArgs{
		Palette: o.Palette, Tones: o.Tones, Tx: o.Tx, BlockID: o.BlockID, SessionID: o.SessionID,
	})
}

// RoomMemberName is the name a session has in its room, or empty.
func (h *chatHost) RoomMemberName(sessionID string) string {
	_, m, _ := h.a.rooms().ForSession(sessionID)
	return m.Name
}

// RenderRoomWakeRow shows who woke a room member and why.
func (h *chatHost) RenderRoomWakeRow(c *ui.Context, o chat.RoomWakeRowOpts) {
	h.a.roomUI().RenderWakeRow(c, roomui.WakeRowArgs{
		Palette: o.Palette, Tones: o.Tones, Tx: o.Tx, Dark: o.Dark, SessionID: o.SessionID,
		Key: o.Key, Detail: o.Detail, Time: o.Time, AtMs: o.AtMs, Plain: o.Plain,
	})
}

// RenderBotRoomCard draws a room a bot opened as a card in its chat.
func (h *chatHost) RenderBotRoomCard(c *ui.Context, o chat.BotRoomCardOpts) {
	h.a.roomUI().RenderBotCard(c, roomui.BotCardArgs{
		Theme: o.Theme, Palette: o.Palette, Tones: o.Tones, Tx: o.Tx, RoomKey: o.RoomKey, Title: o.Title, FontSize: o.FontSize, Fade: o.Fade,
	})
}

// RenderRoomPane draws a room in a chat block.
func (h *chatHost) RenderRoomPane(c *ui.Context, o chat.RoomPaneOpts) {
	args := roomui.Args{
		Theme: o.Theme, Palette: o.Palette, Metrics: o.Metrics, Tx: o.Tx,
		BlockID: o.Block.ID, RoomKey: o.Block.RoomID, PaneW: o.PaneW, Phone: kit.IsPhoneWorkspace(c),
	}
	// A Bot's room shows in place of the Bot's chat, which it goes back to.
	if blk := o.Block; blk == h.a.wsCtrl().EnsureLayout().BotChatBlock() {
		args.Back = func() {
			blk.RoomID = ""
			h.a.invalidateAllWindows()
		}
	}
	h.a.roomUI().Render(c, args)
}

// roomBusy reports whether any member of a room has a turn going.
func (a *app) roomBusy(e *agentchat.RoomEntry) bool {
	for _, m := range e.Members {
		if m.Left || m.SessionID == "" {
			continue
		}
		if sess, ok := a.chatCtrl().AgentFindSession(m.SessionID); ok && sess.HasActiveWork() {
			return true
		}
	}
	return false
}

// roomOverviewCard is a room's card in the session overview; the card's
// body comes from RenderOverview (docs/specs/hive.md 7.5).
func (a *app) roomOverviewCard(tx locales.Messages, e *agentchat.RoomEntry, activeID string) overviewui.SessionCard {
	project := tx.AgentProjectFolder()
	if proj, ok := a.chatCtrl().AgentFindProject(e.ProjectID); ok {
		project = kit.ProjectDisplayName(tx, proj)
	}
	members := 0
	for _, m := range e.Members {
		if !m.Left {
			members++
		}
	}
	busy := a.roomBusy(e)
	waiting := a.roomUI().NeedsYou(e, tx)
	card := overviewui.SessionCard{
		ID: e.Key, Title: kit.FirstNonEmptyString(e.Title, tx.RoomOpenTitle()), Project: project,
		Host:   kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), a.gwMgr().ServerLabel(e.ServerID)),
		Engine: tx.RoomSidebarMetaFmt(members), Active: e.Key == activeID,
	}
	if len(e.Tasks) > 0 {
		card.Elapsed = tx.RoomTasksProgressFmt(strconv.Itoa(e.DoneCount()), strconv.Itoa(len(e.Tasks)))
	}
	if waiting > 0 {
		card.PendingLabel = tx.RoomSidebarWaitingFmt(waiting)
	}
	switch {
	case e.State == agentproto.RoomStateEnded:
		card.StatusLabel, card.StatusKind = tx.RoomStateEnded(), overviewui.StatusIdle
	case e.State == agentproto.RoomStateFinished:
		card.StatusLabel, card.StatusKind = tx.RoomStateFinished(), overviewui.StatusIdle
	case waiting > 0:
		card.StatusLabel, card.StatusKind = tx.OverviewWaiting(), overviewui.StatusWaiting
	case busy:
		card.StatusLabel, card.StatusKind = tx.OverviewRunning(), overviewui.StatusRunning
	default:
		card.StatusLabel, card.StatusKind = tx.RoomStateWorking(), overviewui.StatusIdle
	}
	if busy {
		// Each busy member's line counts its time.
		card.RefreshAfter = time.Second
	}
	return card
}

// roomsByMemberSession maps each member session to the room it shows under
// in the overview: the live one, or else the one that changed last. A room
// that finished or ended keeps its members, as the sidebar does.
func (a *app) roomsByMemberSession() map[string]*agentchat.RoomEntry {
	out := map[string]*agentchat.RoomEntry{}
	for _, e := range a.rooms().Rooms() {
		if e.Bot != "" {
			continue
		}
		for _, m := range e.Members {
			if m.SessionID == "" {
				continue
			}
			if cur := out[m.SessionID]; cur == nil || (e.Live() && !cur.Live()) || (e.Live() == cur.Live() && e.ChangedMs > cur.ChangedMs) {
				out[m.SessionID] = e
			}
		}
	}
	return out
}

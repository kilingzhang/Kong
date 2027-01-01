package main

import (
	"cmp"
	"context"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	chat "kong/internal/ui/chat"
	mediaui "kong/internal/ui/chat/media"
	"kong/internal/ui/chat/sidebar"
	issuesui "kong/internal/ui/issues"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/internal/ui/workspace"
)

// The Tasks page in the window, and what a chat shows of the tasks it works on
// (docs/specs/tasks.md 10).

func (a *app) issuesUI() *issuesui.Controller {
	if a.subsystems.issues == nil {
		a.subsystems.issues = issuesui.New(&issuesUIHost{a: a})
	}
	return a.subsystems.issues
}

// showTasks turns to the Tasks page with a task, or with the list for "".
func (a *app) showTasks(issueID string) {
	a.leads(func() {
		a.issuesUI().Show(issueID)
		a.showSide(kit.WindowKindTasks)
	})
}

func (h *issuesUIHost) UserPicture() kit.UserPicture { return h.a.userPicture() }

func (h *chatHost) ShownIssue() string { return h.a.issuesUI().Shown() }

// ShowTasksPage goes back to a place in the Tasks page.
func (h *chatHost) ShowTasksPage(issueID string) {
	h.a.issuesUI().Show(issueID)
	h.a.showSide(kit.WindowKindTasks)
}

func (h *workspaceHost) RenderTasksPane(a workspace.PageArgs) {
	live.Sync(func() {
		if ws := h.a.wsCtrl(); ws.UsesPhoneSessionRoot() && !ws.NavA.PhoneOnSessionList && h.a.issuesUI().Shown() == "" {
			// The phone's screen is a task's, and the task is gone.
			h.a.agentRunOnMain(func() {
				if !ws.NavA.PhoneOnSessionList && ws.EnsureLayout().InTasks() && h.a.issuesUI().Shown() == "" {
					h.a.showSide(kit.WindowKindTasks)
				}
			})
		}
	})
	h.a.issuesUI().RenderPage(issuesui.PageArgs{
		Args:    issuesui.Args{Theme: a.Theme, Palette: a.Palette, Tx: h.a.tx(), W: a.W, H: a.H},
		HeaderH: a.HeaderH, Left: a.Left, Right: a.Right, Lead: a.Lead, Tail: a.Tail, Drag: h.a.wsCtrl().IsDesktopPlatform(), Back: a.Back,
	})
}

// MobileRenderTasks draws the phone's Tasks tab.
func (h *workspaceHost) MobileRenderTasks(t *ui.Theme, p kit.Palette, a workspace.PhoneTasksArgs) {
	h.a.issuesUI().RenderPhoneTab(issuesui.PhoneArgs{
		Args: issuesui.Args{Theme: t, Palette: p, Tx: h.a.tx(), W: a.Width}, Left: a.Left, Right: a.Right, Bottom: a.Bottom,
		Scroll: a.Scroll, Refresh: a.Refresh,
	})
}

func (h *workspaceHost) MobileNewTask() { h.a.issuesUI().NewTask() }

func (h *workspaceHost) RenderTaskPhoneBar(t *ui.Theme, p kit.Palette) {
	h.a.issuesUI().RenderPhoneBar(issuesui.Args{Theme: t, Palette: p, Tx: h.a.tx()})
}

func (h *workspaceHost) RenderTaskTab(t *ui.Theme, p kit.Palette, a workspace.TaskTabArgs) {
	tx := h.a.tx()
	live.Show(func() bool { _, ok := h.a.issues().Get(a.IssueID); return ok }, func() {
		h.a.issuesUI().RenderTask(issuesui.TaskArgs{
			Args:    issuesui.Args{Theme: t, Palette: p, Tx: tx, W: a.W, H: a.H},
			IssueID: a.IssueID, Place: a.Place, Here: a.ChatSessionID, Back: a.Back,
		}, func() {})
	}, func() { h.a.tabNote(t, p, tx.IssueGone()) })
}

// tabNote says in a tab of the Right Panel why it has nothing to show.
func (a *app) tabNote(t *ui.Theme, p kit.Palette, text string) {
	ui.Text(text).Style(s.FontSize(kit.FontBody), s.TextColor(a.agentChatTones(t, p).Tertiary), s.Margin(24, 16))
}

func (h *workspaceHost) RenderLinkTasks(t *ui.Theme, p kit.Palette, a workspace.TaskTabArgs) {
	tx, host := h.a.tx(), &issuesUIHost{a: h.a}
	chatHere := func() (agentproto.Session, bool) {
		sess, ok := h.a.chatCtrl().AgentFindSession(a.ChatSessionID())
		return sess, ok && sess.MayWorkOnIssue()
	}
	live.Show(func() bool { _, ok := chatHere(); return ok }, func() {
		h.a.issuesUI().RenderAutomatic(issuesui.ChatArgs{
			Args: issuesui.Args{Theme: t, Palette: p, Tx: tx, W: a.W, H: a.H}, Place: a.Place,
			Now: func() issuesui.Chat { sess, _ := chatHere(); return host.chat(sess) },
		})
	}, func() { h.a.tabNote(t, p, tx.IssueAutoNoChat()) })
}

func (h *workspaceHost) MobileTasksFilter(t *ui.Theme, p kit.Palette) kit.PhoneTopBarUtilityItem {
	return h.a.issuesUI().PhoneFilter(issuesui.Args{Theme: t, Palette: p, Tx: h.a.tx()})
}

func (h *sidebarHost) PaletteTasks(query string, limit int) (out []sidebar.PaletteTask) {
	for _, o := range h.a.issuesUI().Found(h.a.tx(), query, limit) {
		out = append(out, sidebar.PaletteTask{ID: o.ID, Name: o.Name, Title: o.Title, Standing: o.Standing})
	}
	return out
}

func (h *sidebarHost) TasksRev() uint64   { return h.a.issuesUI().Rev() }
func (h *sidebarHost) OpenTask(id string) { h.a.showTasks(id) }

func (h *workspaceHost) RenderTaskChip(t *ui.Theme, p kit.Palette, blk *kit.UIBlock, paneW func() float32, height float32) {
	(&issuesUIHost{a: h.a}).renderChip(t, p, blk, paneW, height)
}

func (h *chatHost) TasksCalled(word, projectID string, limit int) (out []chat.TaskOffer) {
	project := (&issuesUIHost{a: h.a}).project(projectID)
	for _, o := range h.a.issuesUI().Called(h.a.tx(), word, project, limit) {
		out = append(out, chat.TaskOffer(o))
	}
	return out
}

func (h *chatHost) TaskNamed(text string) (string, bool) {
	ref, ok := h.a.issuesUI().Named(text)
	if !ok {
		return "", false
	}
	return agentproto.IssueURI(ref), true
}

func (h *chatHost) TaskAt(address string) (chat.TaskOffer, bool) {
	ref, ok := agentproto.ParseIssueURI(address)
	if !ok {
		return chat.TaskOffer{}, false
	}
	o, ok := h.a.issuesUI().Known(h.a.tx(), ref.ID)
	return chat.TaskOffer(o), ok
}

func (h *chatHost) OpenTask(blockID, address string) { h.a.openTaskLink(blockID, address) }

// openTaskLink shows a task that a text names: beside the chat it was read in,
// or on the page of the tasks when that shows or there is no chat.
func (a *app) openTaskLink(blockID, address string) {
	ref, _ := agentproto.ParseIssueURI(address)
	if _, ok := a.issuesUI().Known(a.tx(), ref.ID); !ok {
		gw, word := a.gwMgr(), a.tx().IssueGone()
		if a.issues().Loading() || !gw.HasControlBackendFor(normalizeServerID(gw.ServerIDForDevice(ref.Device))) {
			word = a.tx().IssueCannotOpen()
		}
		a.shell().QueueToast("info", word, "")
		return
	}
	ws := a.wsCtrl()
	if ws.EnsureLayout().InTasks() || ws.OpenRightPanelSurface(blockID, workspace.RPKindTask, ref.ID) == "" {
		a.showTasks(ref.ID)
	}
}

func (h *chatHost) TaskStepActs(sessionID string, step chat.TaskStep) (open, undo func()) {
	sess, ok := h.a.chatCtrl().AgentFindSessionAny(sessionID)
	if !ok {
		return nil, nil
	}
	return h.a.issuesUI().StepActs(h.a.tx(), sess, issuesui.Step(step))
}

func (h *chatHost) RenderDraftTask(t *ui.Theme, p kit.Palette, blk *kit.UIBlock, height float32) {
	ws := h.a.wsCtrl()
	live.Show(func() bool { return ws.UsesPhoneSessionRoot() || ws.DraftBesideTasks() == blk.ID }, func() {
		(&issuesUIHost{a: h.a}).renderChip(t, p, blk, nil, height)
	})
}

func (h *threadDetailsHost) RenderChatTasks(t *ui.Theme, p kit.Palette, blockID string, sess agentproto.Session, width float32) {
	h.a.issuesUI().RenderChatTasks(issuesui.ChatArgs{
		Args: issuesui.Args{Theme: t, Palette: p, Tx: h.a.tx(), W: live.Just(width)}, Place: blockID, Block: blockID,
		Now: live.Just((&issuesUIHost{a: h.a}).chat(sess)),
	})
}

// chat is a chat as its tasks need it.
func (h *issuesUIHost) chat(sess agentproto.Session) issuesui.Chat {
	return issuesui.Chat{Session: sess, Project: h.project(sess.ProjectID)}
}

// chatIn is the chat in blk: of a hive, the one it lives in. A chat that is part
// of another has no tasks of its own, which ok tells.
func (h *issuesUIHost) chatIn(blk *kit.UIBlock) (at issuesui.Chat, ok bool) {
	cc, chatID := h.a.chatCtrl(), blk.SessionID
	if blk.RoomID != "" {
		e, ok := h.a.rooms().Room(blk.RoomID)
		if !ok || e.Home == "" || e.Bot != "" {
			return at, false
		}
		chatID = e.Home
	}
	if chatID != "" {
		sess, ok := cc.AgentFindSession(chatID)
		return h.chat(sess), ok && (sess.MayWorkOnIssue() || sess.Issue != nil)
	}
	proj, ok := cc.AgentPaneProject(blk)
	if !ok || proj.IsCreation() {
		return at, false
	}
	at = h.chat(agentproto.Session{ProjectID: proj.ID})
	at.Draft = cc.State.EnsurePaneView(blk.ID).Issue
	return at, true
}

// renderChip draws the task of the chat in blk.
func (h *issuesUIHost) renderChip(t *ui.Theme, p kit.Palette, blk *kit.UIBlock, paneW func() float32, height float32) {
	if blk == nil || blk.Kind != kit.BlockKindAgentChat {
		return
	}
	live.Show(func() bool { _, ok := h.chatIn(blk); return ok }, func() {
		h.a.issuesUI().RenderChip(issuesui.ChatArgs{
			Args: issuesui.Args{Theme: t, Palette: p, Tx: h.a.tx(), W: paneW, H: live.Just(height)}, Place: blk.ID, Block: blk.ID,
			Now: func() issuesui.Chat { at, _ := h.chatIn(blk); return at },
		})
	})
}

// project names a project of the app as a task does, nil for one that no task
// belongs to.
func (h *issuesUIHost) project(id string) *agentproto.IssueProject {
	proj, ok := h.a.chatCtrl().AgentFindProject(id)
	if !ok || proj.IsSystem() || proj.IsElsewhere() {
		return nil
	}
	sid, raw := splitServerEntityID(proj.ID)
	device := h.a.gwMgr().DeviceForServer(sid)
	if device == "" {
		return nil
	}
	return &agentproto.IssueProject{Device: device, ID: raw, Name: kit.ProjectDisplayName(h.a.tx(), proj)}
}

func (h *workspaceHost) TaskName(issueID string) string {
	e, ok := h.a.issues().Get(issueID)
	if !ok {
		return ""
	}
	return agentproto.TaskName(e.Number, (&issuesUIHost{a: h.a}).DeviceLabel(e.Home))
}

// issuesUIHost adapts the app to issuesui.Host.
type issuesUIHost struct {
	a *app
	// chats and projects are what the lists of the page offer, worked out again
	// once something changed.
	rev      uint64
	chats    []agentproto.Session
	projects []issuesui.Project
	// pictures are those of comments that were shown last.
	pictures map[string]*issuePicture
}

func (h *issuesUIHost) Issues() *agentchat.IssuesController { return h.a.issues() }

func (h *issuesUIHost) Rev() uint64 {
	cc := h.a.chatCtrl()
	return cc.State.Index.Revision + cc.IndexMutationSeq() + cc.GatewayStateRev() + h.a.rooms().Rev() + h.a.flows().Rev()
}

func (h *issuesUIHost) Prefs() *prefs.TaskPreferences { return &h.a.prefs.Tasks }
func (h *issuesUIHost) PrefsChanged() {
	h.a.persistDevicePreferences()
	h.a.invalidateAllWindows()
}

func (h *issuesUIHost) serverID(hostID string) string {
	return normalizeServerID(h.a.gwMgr().ServerIDForDevice(hostID))
}

func (h *issuesUIHost) label(sid string) string {
	gw := h.a.gwMgr()
	if sid == localServerID && h.a.wsCtrl().IsDesktopPlatform() {
		// The name the user's other computers and the agents know this one by, so
		// that a task is called the same everywhere.
		return kit.FirstDisplayHostLabelOr(h.a.tx().DevicesUnnamed(), h.a.server.Status.HostLabel, gw.LocalDeviceName())
	}
	return kit.FirstDisplayHostLabelOr(h.a.tx().DevicesUnnamed(), gw.ServerLabelOrEmpty(sid))
}

func (h *issuesUIHost) DeviceLabel(hostID string) string { return h.label(h.serverID(hostID)) }

func (h *issuesUIHost) Devices() []issuesui.Device {
	gw := h.a.gwMgr()
	var out []issuesui.Device
	if host := gw.DeviceForServer(localServerID); host != "" {
		out = append(out, issuesui.Device{
			Host: host, ServerID: localServerID, Label: h.label(localServerID),
			Online: gw.HasControlBackendFor(localServerID), Here: h.a.wsCtrl().IsDesktopPlatform(),
		})
	}
	for _, rec := range gw.RemoteHostsSnapshot() {
		if rec.HostID == "" || rec.Disabled || slices.ContainsFunc(out, func(d issuesui.Device) bool { return strings.EqualFold(d.Host, rec.HostID) }) {
			continue
		}
		sid := h.serverID(rec.HostID)
		d := issuesui.Device{
			Host: rec.HostID, ServerID: sid, Online: gw.HasControlBackendFor(sid),
			Label: kit.FirstDisplayHostLabelOr(h.a.tx().DevicesUnnamed(), kit.HostRecordDisplayLabel(rec), gw.ServerLabelOrEmpty(sid)),
		}
		if conn, ok := gw.RemoteConnSnapshot(sid); ok && !d.Online {
			d.SeenMs = conn.Presence.LastSeenMs
		}
		out = append(out, d)
	}
	return out
}

// reread works out the chats and the projects again after a change.
func (h *issuesUIHost) reread() {
	rev := h.Rev()
	if h.rev == rev && h.projects != nil {
		return
	}
	h.rev = rev
	cc, gw := h.a.chatCtrl(), h.a.gwMgr()
	h.chats = h.chats[:0]
	for sess := range cc.AgentRowSessions() {
		if !chat.IsUntouchedEmptySession(*sess) {
			h.chats = append(h.chats, *sess)
		}
	}
	slices.SortStableFunc(h.chats, func(x, y agentproto.Session) int { return cmp.Compare(y.UpdatedAt, x.UpdatedAt) })
	h.projects = []issuesui.Project{}
	used := map[string]int64{}
	for _, proj := range cc.State.Index.Projects {
		if proj.IsSystem() || proj.IsElsewhere() {
			continue
		}
		sid, raw := splitServerEntityID(proj.ID)
		device := gw.DeviceForServer(sid)
		if device == "" {
			continue
		}
		used[device+"\x00"+raw] = max(h.a.prefs.Composer.ProjectUsedAt[proj.ID], proj.UpdatedAt)
		h.projects = append(h.projects, issuesui.Project{
			IssueProject: agentproto.IssueProject{Device: device, ID: raw, Name: kit.ProjectDisplayName(h.a.tx(), proj)}, Stages: proj.IssueStages,
		})
	}
	slices.SortStableFunc(h.projects, func(x, y issuesui.Project) int {
		return cmp.Compare(used[y.Device+"\x00"+y.ID], used[x.Device+"\x00"+x.ID])
	})
}

func (h *issuesUIHost) SetStages(p agentproto.IssueProject, stages []string, done func(error)) {
	gw, sid := h.a.gwMgr(), h.serverID(p.Device)
	gw.RunAgentRPC(func() {
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := gw.CallAgentRPC(context.Background(), sid, "agent.project.issue_stages.set", map[string]any{
			"project_id": qualifyServerEntityID(sid, p.ID), "stages": stages,
		}, &out)
		h.a.agentRunOnMain(func() {
			if err == nil {
				gw.RecordMutationAgentIndex(sid, out.Index)
			}
			done(err)
			h.a.invalidateAllWindows()
		})
	})
}

func (h *issuesUIHost) Projects() []issuesui.Project {
	h.reread()
	return h.projects
}

func (h *issuesUIHost) NewProject() *agentproto.IssueProject {
	proj, ok := h.a.chatCtrl().AgentPreferredNewSessionProject()
	if !ok {
		return nil
	}
	return h.project(proj.ID)
}

func (h *issuesUIHost) Chats() []agentproto.Session {
	h.reread()
	return h.chats
}

func (h *issuesUIHost) Chat(device, id string) (agentproto.Session, bool) {
	return h.a.chatCtrl().AgentFindSessionAny(qualifyServerEntityID(h.serverID(device), id))
}

func (h *issuesUIHost) ChatLink(sess agentproto.Session) agentproto.ResourceLink {
	sid, raw := splitServerEntityID(sess.ID)
	return agentproto.ResourceLink{
		Resource: agentproto.Resource{Kind: agentproto.ResourceSession, Device: h.a.gwMgr().DeviceForServer(sid), ID: raw},
		Relation: agentproto.RelationWorksOn, From: agentproto.LinkFromRequest, ResourceSeen: agentproto.SessionSeen(sess, time.Now().UnixMilli()),
	}
}

func (h *issuesUIHost) ChatPlace(sess agentproto.Session) (project, device string) {
	if proj, ok := h.a.chatCtrl().AgentFindProject(sess.ProjectID); ok {
		project = kit.ProjectDisplayName(h.a.tx(), proj)
	}
	if sid, _ := splitServerEntityID(sess.ID); normalizeServerID(sid) != localServerID {
		device = h.label(normalizeServerID(sid))
	}
	return project, device
}

func (h *issuesUIHost) ChatBeside() string { return h.a.wsCtrl().ChatBesideTasks() }

func (h *issuesUIHost) ShowTasks() { h.a.showSide(kit.WindowKindTasks) }

func (h *issuesUIHost) Moved() {
	if ws := h.a.wsCtrl(); ws.UsesPhoneSessionRoot() && (ws.NavA.PhoneOnSessionList || ws.EnsureLayout().InTasks()) {
		// The phone's list and a task are two screens.
		h.ShowTasks()
		return
	}
	h.a.chatCtrl().RecordWorkspaceNav()
	h.a.invalidateAllWindows()
}

// beside is the block of the Tasks page while that shows, for things to open
// next to it. In a narrow window they slide over it, and on a phone they are the
// next screen, with the way back to the task.
func (h *issuesUIHost) beside() (*kit.UIBlock, bool) {
	ws := h.a.wsCtrl()
	wl := ws.EnsureLayout()
	if !wl.InTasks() || ws.UsesPhoneSessionRoot() && ws.NavA.PhoneOnSessionList {
		return nil, false
	}
	blk := wl.TasksBlock()
	return blk, blk != nil
}

func (h *issuesUIHost) OpenChat(sessionID string) {
	h.a.chatCtrl().AgentReachSession(sessionID, func(sess agentproto.Session) {
		blk, room := h.beside()
		if !room || sess.IsBotChat() {
			h.a.chatCtrl().BindActivePaneToSession(sessionID)
			return
		}
		h.a.wsCtrl().OpenRightPanelSurface(blk.ID, workspace.RPKindChat, sessionID)
		h.a.chatCtrl().AgentMarkSessionRead(sessionID)
	}, func() { h.QueueToast("info", h.a.tx().IssueCannotOpen(), "") })
}

// StartChat opens a new chat for a task, in the task's project when that is in
// reach and otherwise in the one new chats go to.
func (h *issuesUIHost) StartChat(e *agentchat.IssueEntry, first string) { h.startChat(e, first, false) }

func (h *issuesUIHost) StartWorkflow(e *agentchat.IssueEntry) { h.startChat(e, e.Title, true) }

// startChat opens it, and with workflow has its first message start a Workflow.
func (h *issuesUIHost) startChat(e *agentchat.IssueEntry, first string, workflow bool) {
	cc := h.a.chatCtrl()
	projectID := ""
	if e.Project != nil {
		id := qualifyServerEntityID(h.serverID(e.Project.Device), e.Project.ID)
		if _, ok := cc.AgentFindProject(id); ok {
			projectID = id
		}
	}
	known := projectID != ""
	if !known {
		if proj, ok := cc.AgentPreferredNewSessionProject(); ok {
			projectID = proj.ID
		}
	}
	block := ""
	if blk, room := h.beside(); room {
		ws := h.a.wsCtrl()
		ws.OpenRightPanelSurface(blk.ID, workspace.RPKindChat, "")
		block = ws.DraftBesideTasks()
	}
	cc.StartIssueChat(e.Ref(), projectID, block, first, known && !workflow, workflow)
}

// SetDraftTask names the task of the new chat in a pane. One that has begun by
// now takes it up.
func (h *issuesUIHost) SetDraftTask(blockID string, ref *agentproto.IssueRef) {
	blk := h.a.wsCtrl().EnsureLayout().Blocks[blockID]
	if blk == nil {
		return
	}
	if blk.SessionID != "" {
		if ref != nil {
			h.a.issues().Bind(blk.SessionID, *ref, func(err error) {
				if err != nil {
					h.QueueToast("error", h.a.tx().IssueChangeFailed(), h.FormatError(err))
				}
			})
		}
		return
	}
	h.a.chatCtrl().State.EnsurePaneView(blockID).Issue = ref
	h.a.invalidateAllWindows()
}

// chatPane is the pane that shows a chat in front, for things to open next to it.
func (h *issuesUIHost) chatPane(sessionID string) (*kit.UIBlock, bool) {
	wl := h.a.wsCtrl().EnsureLayout()
	if wl.InTasks() {
		return nil, false
	}
	for _, blk := range wl.Blocks {
		if blk != nil && blk.Kind == kit.BlockKindAgentChat && blk.SessionID == sessionID && wl.WindowContainingBlock(blk.ID) == wl.ActiveWindow() {
			return blk, true
		}
	}
	return nil, false
}

// OpenBeside shows a task as a tab of the Right Panel of the chat that shows
// sessionID, or on the page when no such chat is in front.
func (h *issuesUIHost) OpenBeside(sessionID, issueID string) {
	if blk, ok := h.chatPane(sessionID); ok {
		h.a.wsCtrl().OpenRightPanelSurface(blk.ID, workspace.RPKindTask, issueID)
		return
	}
	h.a.showTasks(issueID)
}

func (h *issuesUIHost) OpenAutomatic(sessionID string) {
	if blk, ok := h.chatPane(sessionID); ok {
		h.a.wsCtrl().OpenRightPanelSurface(blk.ID, workspace.RPKindLinkTasks, "")
	}
}

func (h *issuesUIHost) CloseAutomatic(sessionID string) {
	if blk, ok := h.chatPane(sessionID); ok {
		h.a.wsCtrl().CloseLinkTasks(blk.ID)
	}
}

func (h *issuesUIHost) OpenAddress(address string) bool {
	anchor := ""
	if blk, room := h.beside(); room {
		anchor = blk.ID
	}
	return h.a.openInternalBrowserURL(anchor, localServerID, address)
}

func (h *issuesUIHost) OpenLink(l agentproto.ResourceLink) (ok bool) {
	h.a.leads(func() { ok = h.openLink(l) })
	return ok
}

func (h *issuesUIHost) openLink(l agentproto.ResourceLink) bool {
	sid := localServerID
	if l.Device != "" {
		sid = h.serverID(l.Device)
	}
	id := qualifyServerEntityID(sid, l.ID)
	switch l.Kind {
	case agentproto.ResourceSession:
		if _, ok := h.a.chatCtrl().AgentFindSession(id); !ok {
			return false
		}
		h.OpenChat(id)
	case agentproto.ResourceHive:
		e, ok := h.a.rooms().Room(id)
		if !ok {
			return false
		}
		h.a.openRoom(e.Key)
	case agentproto.ResourceBot:
		e, ok := h.a.bots().Find(sid, l.ID)
		if !ok || e.ChatSessionID == "" {
			return false
		}
		h.a.openBotChat(e.ChatSessionID)
	case agentproto.ResourceSchedule:
		if !h.a.gwMgr().HasControlBackendFor(sid) {
			return false
		}
		h.a.scheduledTasks().Open(sid, l.ID)
	case agentproto.ResourceFlow:
		if _, ok := h.a.flows().Get(l.ID); !ok {
			return false
		}
		h.a.workflowsUI().ShowRun(l.ID)
		h.a.showSide(kit.WindowKindWorkflows)
	case agentproto.ResourceProject:
		proj, ok := h.a.chatCtrl().AgentFindProject(id)
		if !ok {
			return false
		}
		return h.openPath(sid, proj.RootPath, true)
	case agentproto.ResourceWorktree:
		return h.openPath(sid, l.ID, true)
	case agentproto.ResourceFile:
		return h.openPath(sid, l.ID, false)
	default:
		return false
	}
	return true
}

// openPath shows a file or a folder of a computer next to the page.
func (h *issuesUIHost) openPath(sid, at string, dir bool) bool {
	if at == "" || !h.a.gwMgr().HasControlBackendFor(sid) {
		return false
	}
	anchor, base := "", at
	if blk, room := h.beside(); room {
		anchor = blk.ID
	}
	if !dir {
		base = path.Dir(strings.ReplaceAll(at, `\`, "/"))
	}
	h.a.explorer().OpenFilePreviewFromBlock(anchor, base, kit.FilePreviewTarget{ServerID: sid, Path: at, IsDir: dir})
	return true
}

func (h *issuesUIHost) OpenPalette() { h.a.sidebarUI().OpenQuickPalette(false) }

func (h *issuesUIHost) CopyText(text string) { mygo.Clipboard.WriteText(text) }
func (h *issuesUIHost) QueueToast(kind, title, detail string) {
	h.a.shell().QueueToast(kind, title, detail)
}
func (h *issuesUIHost) FormatError(err error) string { return h.a.gwMgr().FormatAppError(err) }

// OpenIssueFile shows a file a comment carries: a picture as a picture, and any
// other as a copy on this device.
func (h *issuesUIHost) OpenIssueFile(e *agentchat.IssueEntry, f agentproto.IssueFile) {
	fail := func(err error) { h.QueueToast("error", h.a.tx().IssueCannotOpen(), h.FormatError(err)) }
	h.a.issues().ReadFile(e, f.Path, func(data []byte, err error) {
		if err != nil {
			fail(err)
			return
		}
		if src, err := ui.DecodeImage(data); err == nil {
			w, ht := ui.ImageSize(src)
			h.a.media().OpenImagePreview(mediaui.ImagePreviewOpenOpts{Label: f.Name, Src: src, Width: int(w + .5), Height: int(ht + .5), Size: int64(len(data)),
				File: kit.FileToSave{Name: f.Name, Read: func() ([]byte, error) { return data, nil }}})
			return
		}
		dir := filepath.Join(os.TempDir(), "kong-task-files", e.ID)
		at := filepath.Join(dir, filepath.Base(f.Path))
		if err = os.MkdirAll(dir, 0o700); err == nil {
			err = os.WriteFile(at, data, 0o600)
		}
		if err != nil {
			fail(err)
			return
		}
		anchor := ""
		if blk, room := h.beside(); room {
			anchor = blk.ID
		}
		h.a.explorer().OpenFilePreviewFromBlock(anchor, dir, kit.FilePreviewTarget{ServerID: localServerID, Path: at})
	})
}

func (h *issuesUIHost) OpenProviders(hostID string) {
	h.a.settingsCtrl().OpenDeviceSettingsSubpage(h.serverID(hostID), "agents", "agent_ai_providers")
}

func (h *issuesUIHost) AgentTones(t *ui.Theme, p kit.Palette) kit.AgentTones {
	return h.a.agentChatTones(t, p)
}
func (h *issuesUIHost) Material() int                       { return h.a.material }
func (h *issuesUIHost) Motion() int                         { return h.a.motion }
func (h *issuesUIHost) ShortcutDisplayFor(id string) string { return h.a.shortcutDisplayFor(id) }

func (h *issuesUIHost) RenderMarkdown(o issuesui.MarkdownOpts) ui.Element {
	cc := h.a.chatCtrl()
	opts := cc.AgentMarkdownOptions(nil, "", "", chat.AgentMarkdownChatStyle)
	opts.OnTask = o.OnTask
	if o.Press != nil {
		o.Press.Options(opts)
	}
	return ui.Column().Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
		cc.RenderAgentMarkdown(chat.AgentMarkdownRenderOpts{Source: o.Source, Style: chat.AgentMarkdownChatStyle, Tone: o.Tone, MarkdownOpts: opts})
	})
}

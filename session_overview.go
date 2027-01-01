package main

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	chat "kong/internal/ui/chat"
	"kong/internal/ui/kit"
	overviewui "kong/internal/ui/overview"
	roomui "kong/internal/ui/room"
	shortcutsui "kong/internal/ui/shortcuts"
	"kong/locales"
)

func (a *app) overviewCtrl() *overviewui.Controller {
	if a.overview == nil {
		a.overview = overviewui.New()
	}
	return a.overview
}

func (a *app) sessionOverviewOpen() bool {
	return a != nil && a.overview != nil && a.overview.Open
}

// ToggleSessionOverview opens or closes the desktop-only live session overview.
func (a *app) ToggleSessionOverview() {
	if a == nil || !a.wsCtrl().IsDesktopPlatform() {
		return
	}
	if a.sessionOverviewOpen() {
		a.closeSessionOverview()
		return
	}
	if a.shell().Onboarding.Open {
		return
	}
	if a.winLifecycle.runtimeReady {
		a.wsCtrl().OpenMainWindow()
	}
	if a.shell().Screensaver.Open {
		a.shell().StopScreensaver(time.Time{})
	}
	a.sidebarUI().CloseQuickPalette()
	a.sidebarUI().CloseDecisionDeck()
	a.overviewFocusBlock = a.sessionOverviewFocusedChatBlock()
	a.overviewCtrl().Start(time.Now())
	a.chatCtrl().SetSessionOverviewActive(true)
	a.shortcuts().SetNativeMenuChecked("session-overview", true)
	a.refreshMain()
}

func (a *app) closeSessionOverview() {
	if a == nil || !a.sessionOverviewOpen() {
		return
	}
	a.overviewCtrl().Stop(time.Now())
	a.chatCtrl().SetSessionOverviewActive(false)
	a.shortcuts().SetNativeMenuChecked("session-overview", false)
	a.refreshMain()
}

func (a *app) sessionOverviewArgs(c *ui.Context, t *ui.Theme, p kit.Palette, windowW, windowH float32, bar ui.TitleBar) overviewui.RenderArgs {
	shortcut := func(action string) overviewui.Shortcut {
		mods, key, ok := shortcutsui.Parse(shortcutsui.Key(a.prefs.Shortcuts, action))
		return overviewui.Shortcut{Mods: mods, Key: key, Set: ok}
	}
	return overviewui.RenderArgs{
		Theme:          t,
		Palette:        p,
		Tones:          a.agentChatTones(t, p),
		Messages:       a.tx(c),
		Sessions:       a.sessionOverviewCards(c),
		WindowW:        windowW,
		WindowH:        windowH,
		TitleBar:       bar,
		MotionDisabled: a.agentMotionDisabled(c),
		Toggle:         shortcut("session.overview"),
		Sidebar:        shortcut("client.sidebar.toggle"),
		OnClose:        a.closeSessionOverview,
		OnSelect: func(sessionID string) {
			a.closeSessionOverview()
			if _, ok := a.rooms().Room(sessionID); ok {
				a.openRoom(sessionID)
			} else {
				a.chatCtrl().BindActivePaneToSession(sessionID)
			}
			if blockID := a.sessionOverviewFocusedChatBlock(); blockID != "" {
				a.overviewFocusBlock = blockID
			}
		},
		OnFilterChange: func(filter overviewui.StatusFilter) {
			ctrl := a.overviewCtrl()
			ctrl.SetFilter(filter)
			a.refreshMain()
		},
		OnQuickSend: func(sessionID, prompt string) {
			if _, ok := a.rooms().Room(sessionID); ok {
				return
			}
			a.chatCtrl().SubmitOverviewPrompt(sessionID, prompt)
			a.refreshMain()
		},
		OnAnswer: func(sessionID, requestID string, allow bool) {
			action := "decline"
			if allow {
				action = "accept"
			}
			a.chatCtrl().AgentRespondRequest(sessionID, requestID, agentproto.RequestDecision{Action: action, HandlerAttribution: "user"})
		},
		RenderTranscript: func(previewCtx *ui.Context, sessionID string, width, height float32) {
			if _, ok := a.rooms().Room(sessionID); ok {
				a.roomUI().RenderOverview(previewCtx, roomui.OverviewArgs{
					Theme: t, Palette: p, Tones: a.agentChatTones(t, p), Tx: a.tx(previewCtx), RoomKey: sessionID, Width: width, Height: height,
				})
				return
			}
			sess, ok := a.chatCtrl().AgentFindSession(sessionID)
			if !ok {
				return
			}
			a.chatCtrl().RenderSessionTranscriptPreview(previewCtx, chat.SessionTranscriptPreviewArgs{
				Theme:    t,
				Palette:  p,
				Messages: a.tx(previewCtx),
				Session:  sess,
				Width:    width,
				Height:   height,
			})
		},
	}
}

func (a *app) renderSessionOverview(c *ui.Context, t *ui.Theme, p kit.Palette, windowW, windowH float32, bar ui.TitleBar) {
	a.overviewCtrl().Render(c, a.sessionOverviewArgs(c, t, p, windowW, windowH, bar))
}

func (a *app) sessionOverviewCards(c *ui.Context) []overviewui.SessionCard {
	if a == nil {
		return nil
	}
	tx := a.tx(c)
	now := c.Now()
	chatCtrl := a.chatCtrl()
	activeID := chatCtrl.ActiveSidebarSessionID(nil)
	cards := make([]overviewui.SessionCard, 0)
	// A room stands for its members: it gets one card while any of their
	// sessions would get one.
	rooms := a.roomsByMemberSession()
	shownRooms := map[string]bool{}
	for row := range chatCtrl.AgentRowSessions() {
		sess := *row
		if sess.SettledAt != nil || chat.IsUntouchedEmptySession(sess) {
			continue
		}
		if e := rooms[sess.ID]; e != nil {
			if !shownRooms[e.Key] {
				shownRooms[e.Key] = true
				cards = append(cards, a.roomOverviewCard(tx, e, activeID))
			}
			continue
		}
		sv := chatCtrl.State.Sessions[sess.ID]
		cards = append(cards, a.sessionOverviewCard(tx, sess, sv, activeID, now))
	}
	overviewui.SortSessions(cards)
	return cards
}

func (a *app) sessionOverviewCard(tx locales.Messages, sess agentproto.Session, sv *chat.SessionView, activeID string, now time.Time) overviewui.SessionCard {
	title := strings.TrimSpace(chat.AgentSessionTitleText(sess.Title))
	if title == "" {
		title = tx.AgentUntitledSession()
	}
	project := tx.AgentProjectFolder()
	if proj, ok := a.chatCtrl().AgentFindProject(sess.ProjectID); ok {
		project = kit.ProjectDisplayName(tx, proj)
	}
	serverID, _ := kit.SplitServerEntityID(sess.ID)
	host := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), a.gwMgr().ServerLabel(serverID))
	devices := a.chatCtrl().SessionDevices(tx, sess)
	if devices.Files == "" {
		engine := sess.ActiveEngine()
		devices = kit.SessionDevices{Files: host, Engine: engine, EngineLabel: a.chatCtrl().Host.EngineDisplayLabel(tx, engine)}
	}
	pending := sess.PendingCount
	if sv != nil && len(sv.PendingRequests) > pending {
		pending = len(sv.PendingRequests)
	}
	pending += sess.FlowsWaiting
	// Those that work for the chat have no tile of their own.
	sidebar, asks := a.sidebarUI(), sess.ID
	if helper := sidebar.AsksInRow(sess); helper != "" {
		asks, pending = helper, sidebar.SessionPendingCount(sess)
	}
	statusLabel, statusKind := overviewStatus(tx, sess, pending)
	help := sidebar.RowHelp(tx, sess)
	if help != "" && statusKind == overviewui.StatusIdle {
		statusLabel, statusKind = tx.OverviewBackground(), overviewui.StatusBackground
	}
	startedAt := overviewTurnStartedAt(sess, sv)
	elapsed := ""
	if sess.Status == "running" && startedAt > 0 {
		elapsed = kit.FormatSidebarDuration(tx, now.Sub(time.UnixMilli(startedAt)))
	}
	backgroundLabel := help
	if help == "" && sess.BackgroundTaskCount > 0 {
		backgroundLabel = tx.AgentBackgroundTasksRunning(sess.BackgroundTaskCount)
	}
	ask, askID := "", ""
	if statusKind == overviewui.StatusWaiting {
		preview := a.chatCtrl().AgentSessionPreviewInfo(asks)
		ask = preview.Snippet
		if preview.CanQuickApprove && pending <= 1 && !a.chatCtrl().State.ReqInFlight[preview.PendingRequestID] {
			askID = preview.PendingRequestID
		}
	}
	return overviewui.SessionCard{
		ID:              sess.ID,
		Title:           title,
		Project:         project,
		Devices:         devices,
		StatusLabel:     statusLabel,
		StatusKind:      statusKind,
		Elapsed:         elapsed,
		BackgroundLabel: backgroundLabel,
		Ask:             ask,
		AskID:           askID,
		AskedBy:         asks,
		Active:          sess.ID == activeID,
		HasUnread:       sess.HasUnread,
		CanQuickSend:    !sess.IsProviderNativeSubagent(),
		Quiet:           !chat.SessionOverviewPreviewHasActivity(sess, sv),
		RefreshAfter:    overviewRefreshAfter(sess, sv, now),
	}
}

func overviewStatus(tx locales.Messages, sess agentproto.Session, pending int) (string, overviewui.StatusKind) {
	if (sess.BackgroundTaskCount > 0 && sess.BackgroundTaskStalledSinceMs > 0) ||
		kit.SessionHasActiveTurnStall(sess) {
		return tx.OverviewStalled(), overviewui.StatusStalled
	}
	if sess.AwaitingInput || pending > 0 {
		return tx.OverviewWaiting(), overviewui.StatusWaiting
	}
	if sess.Status == "running" {
		return tx.OverviewRunning(), overviewui.StatusRunning
	}
	if sess.HasActiveWork() {
		return tx.OverviewBackground(), overviewui.StatusBackground
	}
	if sess.Status == "error" {
		return tx.OverviewFailed(), overviewui.StatusFailed
	}
	if sess.Status == "interrupted" {
		return tx.OverviewInterrupted(), overviewui.StatusInterrupted
	}
	return tx.OverviewIdle(), overviewui.StatusIdle
}

// overviewRefreshAfter returns when the card next changes with time alone:
// its elapsed label, or a stalled or unstarted active session that the
// overview re-reads once a minute. Zero means only a session event changes it.
func overviewRefreshAfter(sess agentproto.Session, sv *chat.SessionView, now time.Time) time.Duration {
	const minute = time.Minute
	stalled := (sess.BackgroundTaskCount > 0 && sess.BackgroundTaskStalledSinceMs > 0) ||
		kit.SessionHasActiveTurnStall(sess)
	startedAt := overviewTurnStartedAt(sess, sv)
	if sess.Status != "running" || startedAt <= 0 {
		if stalled || sess.HasActiveWork() {
			return minute
		}
		return 0
	}
	elapsed := now.Sub(time.UnixMilli(startedAt))
	if elapsed < minute {
		return time.Second
	}
	return minute - elapsed%minute
}

func overviewTurnStartedAt(sess agentproto.Session, sv *chat.SessionView) int64 {
	if sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 {
		return *sess.TurnStartedAt
	}
	if sv == nil {
		return 0
	}
	started := int64(0)
	for _, item := range sv.Items {
		if item == nil || item.StartedAtMs <= 0 {
			continue
		}
		if item.Completed && !agentchat.ItemBackgroundRunning(item) {
			continue
		}
		if started == 0 || item.StartedAtMs < started {
			started = item.StartedAtMs
		}
	}
	return started
}

// sessionOverviewFocusedChatBlock returns the chat pane that owns the
// keyboard focus, so typing can continue there once the overview closes. A
// focused composer wins over the window's focused block because the keyboard
// may sit in a pane whose block is not the last one selected.
func (a *app) sessionOverviewFocusedChatBlock() string {
	wl := a.wsCtrl().EnsureLayout()
	active := wl.ActiveWindow()
	fallback := ""
	for blockID, pv := range a.chatCtrl().State.Panes {
		if pv == nil || !pv.CompFocus.ComposerFocused {
			continue
		}
		if blk := wl.Blocks[blockID]; blk == nil || blk.Kind != kit.BlockKindAgentChat {
			continue
		}
		if active != nil && wl.WindowContainingBlock(blockID) == active {
			return blockID
		}
		if fallback == "" {
			fallback = blockID
		}
	}
	if fallback != "" {
		return fallback
	}
	if active != nil {
		if blk := wl.Blocks[active.FocusedBlockID]; blk != nil && blk.Kind == kit.BlockKindAgentChat {
			return blk.ID
		}
	}
	return ""
}

// focusComposerAfterSessionOverview gives the keyboard back to the composer
// of the pane the overview was opened from, or of the session the user
// picked in the overview.
func (a *app) focusComposerAfterSessionOverview(c *ui.Context) {
	if a == nil || c == nil {
		return
	}
	wl := a.wsCtrl().EnsureLayout()
	blockID := a.overviewFocusBlock
	if blk := wl.Blocks[blockID]; blk == nil || blk.Kind != kit.BlockKindAgentChat {
		blockID = ""
	}
	if blockID == "" {
		if active := wl.ActiveWindow(); active != nil {
			blockID = active.FocusedBlockID
		}
		if blk := wl.Blocks[blockID]; blk == nil || blk.Kind != kit.BlockKindAgentChat {
			return
		}
	}
	pv := a.chatCtrl().State.Panes[blockID]
	if pv == nil || !c.Resolve(pv.CompFocus.ComposerHandle).Valid() {
		return
	}
	pv.CompFocus.ComposerHandle.Focus(c)
}

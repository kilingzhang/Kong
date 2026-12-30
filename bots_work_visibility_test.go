//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

func TestBotWorkVisibilityFlowDesktopAndPhone(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	now := time.Now().UnixMilli()
	bot := testAssistant()

	userProj := agentproto.Project{ID: "proj-kong", Name: "Kong", RootPath: "/Users/dev/Kong"}
	botsProj := agentproto.Project{ID: "proj-bots", Name: "Bots", RootPath: "/tmp/bots", Meta: map[string]string{"system": "bot"}}
	botChat := agentproto.Session{
		ID: "chat-b1", ProjectID: botsProj.ID, Title: bot.Name, Status: "idle",
		BotID: bot.ID, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindBot},
		CreatedAt: now - 60000, UpdatedAt: now - 1000,
	}
	workUserProj := agentproto.Session{
		ID: "work-health", ProjectID: userProj.ID, Title: "Implement health sync", Status: "running",
		BotID: bot.ID, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: botChat.ID},
		CreatedAt: now - 30000, UpdatedAt: now - 500,
	}
	workBotWS := agentproto.Session{
		ID: "work-scratch", ProjectID: botsProj.ID, Title: "Scratch check", Status: "idle",
		BotID: bot.ID, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: botChat.ID},
		CreatedAt: now - 40000, UpdatedAt: now - 2000,
	}
	normalSess := agentproto.Session{
		ID: "sess-regular", ProjectID: userProj.ID, Title: "Regular workspace task", Status: "idle",
		CreatedAt: now - 50000, UpdatedAt: now - 3000,
	}

	snap := agentproto.IndexSnapshot{
		Revision: 2,
		Projects: []agentproto.Project{userProj, botsProj},
		Sessions: []agentproto.Session{botChat, workUserProj, workBotWS, normalSess},
	}
	gw.Handle("agent.index", func(context.Context, string, json.RawMessage) (any, error) { return snap, nil })
	gw.Handle("agent.bots.list", func(context.Context, string, json.RawMessage) (any, error) {
		return agentproto.BotListResult{Bots: []agentproto.BotView{bot}, TimeZone: "UTC"}, nil
	})
	gw.Handle("agent.bots.screens.list", func(context.Context, string, json.RawMessage) (any, error) {
		return agentproto.BotScreensResult{}, nil
	})
	var showCalls []bool
	gw.Handle("agent.session.show_in_sessions", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct {
			SessionID      string `json:"session_id"`
			ShowInSessions bool   `json:"show_in_sessions"`
		}
		_ = json.Unmarshal(raw, &in)
		showCalls = append(showCalls, in.ShowInSessions)
		var updated agentproto.Session
		for i := range snap.Sessions {
			if snap.Sessions[i].ID == in.SessionID {
				snap.Sessions[i].ShowInSessions = in.ShowInSessions
				snap.Revision++
				updated = snap.Sessions[i]
			}
		}
		return map[string]any{"session": updated, "index": snap}, nil
	})
	var sentTurns []struct{ SessionID, Prompt string }
	var interrupts []string
	gw.Handle("agent.turn.start", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct {
			SessionID string `json:"session_id"`
			Prompt    string `json:"prompt"`
		}
		_ = json.Unmarshal(raw, &in)
		sentTurns = append(sentTurns, struct{ SessionID, Prompt string }{in.SessionID, in.Prompt})
		return map[string]any{"turn_id": "t-peek-send"}, nil
	})
	gw.Handle("agent.turn.enqueue", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct {
			SessionID string `json:"session_id"`
			Prompt    string `json:"prompt"`
		}
		_ = json.Unmarshal(raw, &in)
		sentTurns = append(sentTurns, struct{ SessionID, Prompt string }{in.SessionID, in.Prompt})
		return agentproto.EnqueueTurnResult{Queued: &agentproto.QueuedTurn{ID: "queued-sidebar", CreatedAtMs: now, Prompt: in.Prompt}}, nil
	})
	gw.Handle("agent.turn.interrupt", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(raw, &in)
		interrupts = append(interrupts, in.SessionID)
		return map[string]any{"ok": true}, nil
	})

	a.gwMgr().RecordMutationAgentIndex(localServerID, &snap)
	a.bots().ApplyList(localServerID, agentproto.BotListResult{Bots: []agentproto.BotView{bot}, TimeZone: "UTC"})

	// 1. Before moving: unmoved bot work is hidden from Sessions lists, overview, and session notifications.
	hasVisible := func(rawID string) bool {
		qid := kit.QualifyServerEntityID(localServerID, rawID)
		return slices.ContainsFunc(a.chatCtrl().AgentVisibleSessions(), func(s agentproto.Session) bool { return s.ID == qid })
	}
	if hasVisible("work-health") || hasVisible("work-scratch") || hasVisible("chat-b1") {
		t.Fatalf("bot sessions should stay hidden initially: %+v", a.chatCtrl().AgentVisibleSessions())
	}
	if !hasVisible("sess-regular") {
		t.Fatal("normal session must be visible")
	}
	sh := &shellHost{a: a}
	if _, ok := sh.SessionNotifyTarget(kit.QualifyServerEntityID(localServerID, "work-health")); ok {
		t.Fatal("unmoved bot work must not notify as a normal session")
	}
	if got := sh.ScreensaverSessionSummary(); got.RunningCount != 0 {
		t.Fatalf("the screensaver counts unmoved bot work: %+v", got)
	}
	if got := (&mobileRuntimeHost{a: a}).LiveActivitySessionsSnapshot(); len(got) != 1 || !strings.HasSuffix(got[0].ID, "sess-regular") {
		t.Fatalf("the Live Activity lists unmoved bot work: %+v", got)
	}

	// 2. Open Bot chat containing a session_start step; verify clickable task row and Profile Tasks section.
	botTurn := agentproto.HydrateTurn{
		TurnID: "t-bot-1", Status: "completed",
		Items: []agentproto.TurnItem{
			{ID: "u1", Kind: "user", Text: "Help me implement health sync in Kong", Status: "completed", StartedAtMs: now - 30000},
			{
				ID: "m1", Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "session_start",
				Query:  `{"title":"Implement health sync","prompt":"Build it"}`,
				Output: `{"session_id":"work-health"}`,
				Status: "completed", StartedAtMs: now - 29000, CompletedAtMs: now - 28000,
			},
			{ID: "a1", Kind: "assistant", Text: "Started a session to implement health sync.", Status: "completed", CompletedAtMs: now - 25000},
		},
	}
	openDesktopBotChat(a, gw, tt, "", botTurn)
	a.botsUI().SetProfileOpen(true)
	tt.Frame()
	tt.Frame()

	// The profile opens on the Bot's info with the switch to its sessions.
	if !tt.HasText(tx.BotsProfileTabProfile()) || !tt.HasText(tx.BotsProfileTabSessions()) || !tt.HasText(bot.Name) {
		t.Fatalf("expected profile tabs and bot info, texts=%v", tt.Texts())
	}
	clickRightmostNamed(t, tt, ui.RoleRadio, tx.BotsProfileTabSessions())
	for range 2 {
		tt.Frame()
	}
	if !tt.HasText("Implement health sync") || !tt.HasText("Scratch check") || !tt.HasText(tx.BotsWorkStatusRunning()) ||
		!tt.HasText(tx.BotWorkBannerInBotWorkspace()) || !tt.HasText(tx.BotsSessionsOver()) {
		t.Fatalf("expected bot chat task card and profile sessions list, texts=%v", tt.Texts())
	}
	snapshotBothSchemes(t, a, tt, "bot-work-chat-and-profile")

	// Live detail in the sidebar hydrates the session's transcript.
	workTurn := agentproto.HydrateTurn{
		TurnID: "t-work-1", Status: "in_progress",
		Items: []agentproto.TurnItem{
			{ID: "wu1", Kind: "user", Text: "Build it", Status: "completed", StartedAtMs: now - 20000},
			{ID: "wa1", Kind: "assistant", Text: "Wiring the Health app sync now.", Status: "completed", StartedAtMs: now - 16000},
		},
	}
	var attached []string
	gw.Handle("agent.session.attach", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var req struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(raw, &req)
		attached = append(attached, req.SessionID)
		sess, _ := a.chatCtrl().AgentFindSessionAny(kit.QualifyServerEntityID(localServerID, req.SessionID))
		if strings.Contains(req.SessionID, "work-health") {
			sess.Status = "running"
			return agentproto.HydrateResult{Session: sess, LastSeq: 3, Turns: []agentproto.HydrateTurn{workTurn}, ActiveTurnID: workTurn.TurnID}, nil
		}
		return agentproto.HydrateResult{Session: sess, LastSeq: 9, Turns: []agentproto.HydrateTurn{botTurn}}, nil
	})
	clickRightmostNamed(t, tt, ui.RoleButton, "Implement health sync")
	for range 8 {
		tt.Frame()
	}
	if !tt.HasText("Wiring the Health app sync now.") || !onScreen(tt, tx.BotsWorkOpenWide()) ||
		!onScreen(tt, tx.BotsWorkBackToSessions()) || !tt.HasText(tx.BotsWorkSayPlaceholder()) {
		t.Fatalf("expected live session detail in sidebar, texts=%v", tt.Texts())
	}
	if !slices.ContainsFunc(attached, func(id string) bool { return strings.Contains(id, "work-health") }) {
		t.Fatalf("detail should hydrate the work session, attached=%v", attached)
	}
	snapshotBothSchemes(t, a, tt, "bot-work-detail")

	// Interjecting in the sidebar messages the session without moving it.
	field, ok := tt.AccessByRole(ui.RoleTextField, tx.BotsWorkSayPlaceholder())
	if !ok {
		t.Fatalf("missing sidebar composer, texts=%v", tt.Texts())
	}
	tt.ClickAt(field.Bounds.X+field.Bounds.W/2, field.Bounds.Y+field.Bounds.H/2)
	tt.Frame()
	tt.Type("Also check sleep data")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	for range 6 {
		tt.Frame()
	}
	if len(sentTurns) != 1 || !strings.Contains(sentTurns[0].SessionID, "work-health") || !strings.Contains(sentTurns[0].Prompt, "Also check sleep data") {
		t.Fatalf("sidebar message should reach work-health, sentTurns=%+v", sentTurns)
	}
	if len(showCalls) != 0 {
		t.Fatalf("interjecting must not move the session into Sessions, showCalls=%v", showCalls)
	}
	if !a.wsCtrl().EnsureLayout().InBots() {
		t.Fatal("sidebar detail should leave the window on the Bots side")
	}

	// Stop and moving between Sessions and the Bot work from the detail.
	clickNamed(t, tt, ui.RoleButton, tx.BotsWorkStop())
	if len(interrupts) != 1 || !strings.Contains(interrupts[0], "work-health") {
		t.Fatalf("Stop should interrupt work-health, interrupts=%v", interrupts)
	}
	clickNamed(t, tt, ui.RoleButton, tx.BotsWorkMoveToSessions())
	for range 4 {
		tt.Frame()
	}
	if !slices.Equal(showCalls, []bool{true}) || !hasVisible("work-health") {
		t.Fatalf("Move to Sessions should show the session, showCalls=%v visible=%v", showCalls, hasVisible("work-health"))
	}
	if !onScreen(tt, tx.BotsWorkMoveToBot()) || !tt.HasText(tx.BotsWorkInSessions()) {
		t.Fatalf("detail should update to the moved state, texts=%v", tt.Texts())
	}
	clickNamed(t, tt, ui.RoleButton, tx.BotsWorkMoveToBot())
	for range 4 {
		tt.Frame()
	}
	if !slices.Equal(showCalls, []bool{true, false}) || hasVisible("work-health") || !onScreen(tt, tx.BotsWorkMoveToSessions()) {
		t.Fatalf("Move back to Bot should hide the session, showCalls=%v visible=%v texts=%v", showCalls, hasVisible("work-health"), tt.Texts())
	}

	// Leaving the Bots side releases the live preview; coming back resumes it.
	delta := agentproto.SessionEvent{SessionID: "work-health", Type: "agent_delta"}
	if !a.chatCtrl().AgentSessionEventRequiresRedraw(delta) {
		t.Fatal("open sidebar detail should keep its session live")
	}
	a.showSide("")
	for range 4 {
		tt.Frame()
	}
	if a.chatCtrl().AgentSessionEventRequiresRedraw(delta) {
		t.Fatal("leaving the Bots side should release the sidebar live preview")
	}
	a.showSide(kit.WindowKindBots)
	for range 6 {
		tt.Frame()
	}
	if !a.chatCtrl().AgentSessionEventRequiresRedraw(delta) || !tt.HasText("Wiring the Health app sync now.") || !onScreen(tt, tx.BotsWorkOpenWide()) {
		t.Fatalf("returning to the sidebar detail should resume live preview, texts=%v", tt.Texts())
	}
	clickNamed(t, tt, ui.RoleButton, tx.BotsWorkBackToSessions())
	if !tt.HasText("Scratch check") || !tt.HasText(tx.BotsSessionsOver()) {
		t.Fatalf("Back to sessions should show the list, texts=%v", tt.Texts())
	}
	movesBeforePeek := len(showCalls)

	// Writing to an idle session from the sidebar starts its turn there and
	// leaves the Bot's chat and ownership alone.
	clickNamed(t, tt, ui.RoleButton, "Scratch check")
	field, ok = tt.AccessByRole(ui.RoleTextField, tx.BotsWorkSayPlaceholder())
	if !ok {
		t.Fatalf("missing sidebar composer for idle session, texts=%v", tt.Texts())
	}
	tt.ClickAt(field.Bounds.X+field.Bounds.W/2, field.Bounds.Y+field.Bounds.H/2)
	tt.Frame()
	tt.Type("Add a quick task")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	for range 6 {
		tt.Frame()
	}
	if len(sentTurns) != 2 || !strings.Contains(sentTurns[1].SessionID, "work-scratch") || !strings.Contains(sentTurns[1].Prompt, "Add a quick task") {
		t.Fatalf("idle session message should start a turn, sentTurns=%+v", sentTurns)
	}
	scratchDelta := agentproto.SessionEvent{SessionID: "work-scratch", Type: "agent_delta"}
	if len(showCalls) != movesBeforePeek || !a.wsCtrl().EnsureLayout().InBots() || !a.chatCtrl().AgentSessionEventRequiresRedraw(scratchDelta) {
		t.Fatalf("idle session message should not move or switch: showCalls=%v inBots=%v", showCalls, a.wsCtrl().EnsureLayout().InBots())
	}
	clickNamed(t, tt, ui.RoleButton, tx.BotsWorkBackToSessions())
	movesBeforePeek = len(showCalls)

	// 3. Click the task row in Bot chat to peek at it in Sessions workbench.
	a.botsUI().SetProfileOpen(false)
	tt.Frame()
	clickNamed(t, tt, ui.RoleButton, "Implement health sync")

	if a.wsCtrl().EnsureLayout().InBots() {
		t.Fatal("opening a bot work session should switch to the Sessions side")
	}
	if !tt.HasText(tx.BotWorkBannerFrom(bot.Name)) || !tt.HasText(tx.BotWorkBannerBack(bot.Name)) || !tt.HasText(tx.BotsWorkMoveToSessions()) {
		t.Fatalf("expected Peek banner with Back and Move to Sessions, texts=%v", tt.Texts())
	}
	// Session must still be absent from the Sessions sidebar while peeking.
	if hasVisible("work-health") {
		t.Fatal("peeking at a bot work session must not automatically add it to Sessions list")
	}
	snapshotBothSchemes(t, a, tt, "bot-work-peek-banner")

	// 4. Sending a message while peeking must NOT auto-move it into Sessions.
	if len(showCalls) != movesBeforePeek {
		t.Fatalf("unexpected show_in_sessions calls before explicit click: %v", showCalls)
	}

	// 5. Clicking "Back to Assistant" returns cleanly to the Bot's chat.
	clickNamed(t, tt, ui.RoleButton, tx.BotWorkBannerBack(bot.Name))
	if !a.wsCtrl().EnsureLayout().InBots() {
		t.Fatal("Back button in Peek banner should return to Bots side")
	}

	// 6. Peek at a Bots-workspace task: shows "Stays in Bots" instead of "Move to Sessions".
	a.chatCtrl().BindActivePaneToSession(kit.QualifyServerEntityID(localServerID, "work-scratch"))
	tt.Frame()
	tt.Frame()
	if !tt.HasText(tx.BotWorkBannerInBotWorkspace()) {
		t.Fatalf("expected Stays in Bots badge for Bots-workspace task, texts=%v", tt.Texts())
	}

	// 7. Re-open the user-project task and explicitly click "Move to Sessions".
	a.chatCtrl().BindActivePaneToSession(kit.QualifyServerEntityID(localServerID, "work-health"))
	tt.Frame()
	tt.Frame()
	clickNamed(t, tt, ui.RoleButton, tx.BotsWorkMoveToSessions())
	for range 4 {
		tt.Frame()
	}

	if !slices.Equal(showCalls, []bool{true, false, true}) {
		t.Fatalf("showCalls = %v, want [true false true]", showCalls)
	}
	if !hasVisible("work-health") {
		t.Fatal("moved bot work session should now appear in AgentVisibleSessions")
	}
	if tt.HasText(tx.BotWorkBannerFrom(bot.Name)) {
		t.Fatal("Peek banner should disappear once moved into Sessions")
	}
	if _, ok := sh.SessionNotifyTarget(kit.QualifyServerEntityID(localServerID, "work-health")); !ok {
		t.Fatal("moved bot work session should notify like a normal session")
	}
	if !tt.HasText(bot.Name) {
		t.Fatalf("sidebar row should show Bot source badge %q, texts=%v", bot.Name, tt.Texts())
	}
	snapshotBothSchemes(t, a, tt, "bot-work-moved-in-sessions")

	// 8. Check phone layout (393x844) of the Peek banner too.
	a.chatCtrl().AgentSetSessionShowInSessions(kit.QualifyServerEntityID(localServerID, "work-health"), false)
	for range 4 {
		tt.Frame()
	}
	phone := false
	a.wsCtrl().NavB.PlatformDesktopOverride = &phone
	ttPhone := ui.NewTesterWith(func(c *ui.Context) {
		a.wsCtrl().UpdateViewportProfile(c)
		a.view(c)
	}, 393, 844, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	ttPhone.SetWindowActive(true)
	a.wsCtrl().NavA.PhoneOnSessionList = false
	a.chatCtrl().BindActivePaneToSession(kit.QualifyServerEntityID(localServerID, "work-health"))
	for range 4 {
		ttPhone.Frame()
	}
	if !ttPhone.HasText(tx.BotWorkBannerFrom(bot.Name)) || !ttPhone.HasText(tx.BotsWorkMoveToSessions()) {
		t.Fatalf("phone Peek banner missing expected controls, texts=%v", ttPhone.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "bot-work-peek-phone", ttPhone)

	// 9. Check the phone's profile sessions list and live detail too.
	a.openBotChat(kit.QualifyServerEntityID(localServerID, "chat-b1"))
	for range 6 {
		ttPhone.Frame()
	}
	a.botsUI().SetProfileOpen(true)
	for range 4 {
		ttPhone.Frame()
	}
	clickRightmostNamed(t, ttPhone, ui.RoleRadio, tx.BotsProfileTabSessions())
	if !ttPhone.HasText("Implement health sync") || !ttPhone.HasText("Scratch check") || !onScreen(ttPhone, tx.BotsMoreActions("Scratch check")) {
		t.Fatalf("phone profile should list work sessions, texts=%v", ttPhone.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "bot-work-phone-list", ttPhone)
	clickNamed(t, ttPhone, ui.RoleButton, "Scratch check")
	for range 8 {
		ttPhone.Frame()
	}
	if !onScreen(ttPhone, tx.BotsWorkOpenWide()) || !ttPhone.HasText(tx.BotsWorkSayPlaceholder()) || !ttPhone.HasText("Started a session to implement health sync.") {
		t.Fatalf("phone detail should show real live transcript, texts=%v", ttPhone.Texts())
	}
	phoneDelta := agentproto.SessionEvent{SessionID: "work-scratch", Type: "agent_delta"}
	if !a.chatCtrl().AgentSessionEventRequiresRedraw(phoneDelta) {
		t.Fatal("phone detail should keep its session live")
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "bot-work-phone-detail", ttPhone)
	a.showSide("")
	for range 4 {
		ttPhone.Frame()
	}
	if a.chatCtrl().AgentSessionEventRequiresRedraw(phoneDelta) {
		t.Fatal("leaving the phone's Bots chat should release its sidebar preview")
	}
}

// Running sessions keep their places however often they do something; the others
// stand with the latest first.
func TestBotWorkSessionsKeepTheirPlaces(t *testing.T) {
	a, _, _, _ := newBotsDesktopTestApp(t)
	bot := testAssistant()
	work := func(id, status string, created, updated int64) agentproto.Session {
		return agentproto.Session{
			ID: id, ProjectID: "p", Title: id, Status: status, BotID: bot.ID, CreatedAt: created, UpdatedAt: updated,
			Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "chat-b1"},
		}
	}
	a.gwMgr().RecordMutationAgentIndex(localServerID, &agentproto.IndexSnapshot{
		Revision: 2, Projects: []agentproto.Project{{ID: "p", Name: "Kong", RootPath: "/tmp/kong"}},
		Sessions: []agentproto.Session{
			work("run-old", "running", 100, 900), work("run-new", "running", 200, 800), work("done-old", "idle", 50, 60), work("done-late", "idle", 10, 700),
		},
	})
	var got []string
	for _, w := range (&botsUIHost{a: a}).BotWorkSessions(localServerID, bot.ID) {
		got = append(got, w.Title)
	}
	if want := []string{"done-late", "run-new", "run-old", "done-old"}; !slices.Equal(got, want) {
		t.Fatalf("sessions stand as %v, want %v", got, want)
	}
}

// onScreen reports whether something has this name, such as a button with an
// icon alone.
func onScreen(tt *ui.Tester, name string) bool {
	_, ok := tt.Access(name)
	return ok
}

// clickRightmostNamed clicks the rightmost control role and name, which is the
// one in the right sidebar when the chat shows the same title.
func clickRightmostNamed(t *testing.T, tt *ui.Tester, role ui.Role, name string) {
	t.Helper()
	var best ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == role && info.Name == name && info.Bounds.W > 0 && info.Bounds.X >= best.Bounds.X {
			best = info
		}
	}
	if best.Bounds.W <= 0 {
		t.Fatalf("missing rightmost accessibility node role=%v label=%q; texts=%v", role, name, tt.Texts())
	}
	tt.ClickAt(best.Bounds.X+best.Bounds.W/2, best.Bounds.Y+best.Bounds.H/2)
	for range 4 {
		tt.Frame()
	}
}

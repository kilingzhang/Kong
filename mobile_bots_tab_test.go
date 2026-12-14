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
	"kong/internal/ui/workspace"
)

func phoneTestBot(id, name, role, state, headline string, seed uint64, created int64) agentproto.BotView {
	return agentproto.BotView{
		Bot: agentproto.Bot{
			ID: id, Name: name, Role: role, AvatarSeed: seed, ChatSessionID: "chat-" + id,
			ProjectID: "proj-" + id, OwnProject: true, Enabled: true, CreatedAt: created,
			RuntimeMode: agentproto.RuntimeModeWorkspaceWrite, DecidesFor: agentproto.BotDecidesOwnWork,
			Profile: agentproto.ExecutionProfile{Driver: agentproto.EngineCodex},
		},
		State:          state,
		LatestHeadline: headline,
	}
}

// seedPhoneBots serves views from agent.bots.list and puts each bot's chat
// and folder in the local index.
func seedPhoneBots(a *app, gw *FakeGateway, views ...agentproto.BotView) {
	seedBotsWithWork(a, gw, nil, views...)
}

// seedBotsWithWork is seedPhoneBots with extra sessions, such as bot work.
func seedBotsWithWork(a *app, gw *FakeGateway, work []agentproto.Session, views ...agentproto.BotView) {
	projects := []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}}
	sessions := []agentproto.Session{{
		ID: "sess-1", ProjectID: "proj-1", Title: "Fix the release script", Status: "idle",
		UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineCodex}, UpdatedAt: time.Now().UnixMilli() - 1000,
	}}
	seedBotHost(a, gw, projects, append(sessions, work...), views...)
}

// seedBotHost serves a host's bots and records its index: the given projects
// and sessions plus every bot's own folder and chat.
func seedBotHost(a *app, gw *FakeGateway, projects []agentproto.Project, sessions []agentproto.Session, views ...agentproto.BotView) {
	nowMs := time.Now().UnixMilli()
	list := agentproto.BotListResult{Bots: views}
	gw.Handle("agent.bots.list", func(context.Context, string, json.RawMessage) (any, error) {
		return list, nil
	})
	// The first frame may have asked already; the server then broadcasts.
	a.bots().ApplyList(localServerID, list)
	for _, v := range views {
		projects = append(projects, agentproto.Project{
			ID: v.ProjectID, Name: v.Name, RootPath: "/tmp/bots/" + v.ID,
			Meta: map[string]string{agentproto.ProjectMetaSystemKey: agentproto.SessionRoleBot, agentproto.ProjectMetaBotIDKey: v.ID},
		})
		sessions = append(sessions, agentproto.Session{
			ID: v.ChatSessionID, ProjectID: v.ProjectID, Title: v.Name, Status: "idle", BotID: v.ID, RuntimeMode: v.RuntimeMode,
			Lineage:       agentproto.SessionLineage{Kind: agentproto.LineageKindBot},
			UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineCodex}, UpdatedAt: nowMs,
		})
	}
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{Revision: 1, Projects: projects, Sessions: sessions})
	byID := make(map[string]agentproto.Session, len(sessions))
	for _, sess := range sessions {
		byID[sess.ID] = sess
	}
	gw.Handle("agent.session.attach", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var req struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, err
		}
		return agentproto.HydrateResult{
			Session: byID[req.SessionID],
			LastSeq: 2,
			Turns: []agentproto.HydrateTurn{{
				TurnID: "turn-" + req.SessionID, Status: "completed",
				Items: []agentproto.TurnItem{
					{ID: "user-" + req.SessionID, Kind: "user", Status: "completed", Text: "What needs me today?"},
					{ID: "asst-" + req.SessionID, Kind: "assistant", Status: "completed", Text: "Two PRs are ready for review. Nothing else needs you."},
				},
			}},
		}, nil
	})
}

func phoneFocusedChatSession(a *app) string {
	ws := a.wsCtrl()
	win := ws.EnsureLayout().ActiveWindow()
	if win == nil {
		return ""
	}
	if blk := ws.ResolveWorkspaceChatBlock(win, win.FocusedBlockID); blk != nil {
		return blk.SessionID
	}
	return ""
}

// TestMobileAssistantTabIntroStartsTheAssistant follows the first run on the
// phone: the Assistant tab is the introduction until the assistant exists.
func TestMobileAssistantTabIntroStartsTheAssistant(t *testing.T) {
	a, gw, tt, tx := newMobileHomeTestApp(t)
	seedPhoneBots(a, gw)
	var upserts []agentproto.BotUpsertInput
	gw.Handle("agent.bots.upsert", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in agentproto.BotUpsertInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, err
		}
		upserts = append(upserts, in)
		v := phoneTestBot("b9", in.Name, "", agentproto.BotStateWorking, "", in.AvatarSeed, 9)
		v.Main = in.Main
		return v, nil
	})
	a.wsCtrl().PhoneShell.TabAutoSeeded = true
	tt.Frame()
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileTabBots())
	tt.Frame()
	tt.Frame()
	if got := a.wsCtrl().PhoneShell.Tab; got != kit.PhoneTabBots || !a.wsCtrl().NavA.PhoneOnSessionList {
		t.Fatalf("expected the Assistant tab page, tab=%v onList=%v", got, a.wsCtrl().NavA.PhoneOnSessionList)
	}
	for _, want := range []string{tx.BotsIntroTitle(), tx.BotsIntroWatch(), tx.BotsIntroBrief(), tx.BotsIntroNeedsYou(), tx.BotsIntroStart()} {
		if !tt.HasText(want) {
			t.Fatalf("the tab misses %q; texts=%v", want, tt.Texts())
		}
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.BotsNewBot()); ok {
		t.Fatal("New bot waits for the assistant")
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "phone-assistant-intro", tt)
	a.prefs.Interface.Scheme = 2
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "phone-assistant-intro-dark", tt)
	a.prefs.Interface.Scheme = 1
	tt.Frame()

	clickAccessCenter(t, tt, ui.RoleButton, tx.BotsIntroStart())
	tt.Frame()
	tt.Frame()
	if len(upserts) != 1 || !upserts[0].Main || upserts[0].Name != tx.BotsAssistantName() || upserts[0].Language != a.currentLocale() ||
		upserts[0].RuntimeMode != agentproto.RuntimeModeFullAccess || upserts[0].DecidesFor != agentproto.BotDecidesAll {
		t.Fatalf("unexpected assistant input %+v", upserts)
	}
	if a.wsCtrl().NavA.PhoneOnSessionList || phoneFocusedChatSession(a) != "chat-b9" {
		t.Fatalf("Start should open the assistant chat; onList=%v focused=%q", a.wsCtrl().NavA.PhoneOnSessionList, phoneFocusedChatSession(a))
	}
}

// TestMobileAssistantTabOpensTheChat checks that the tab opens the assistant
// chat, that its menu reaches Activity, and that going back shows the tab's
// home: the assistant card, its Activity, and the other bots.
func TestMobileAssistantTabOpensTheChat(t *testing.T) {
	a, gw, tt, tx := newMobileHomeTestApp(t)
	assistant := testAssistant(agentproto.BotStateQuiet, "Two PRs are ready for review")
	assistant.UnreadCount = 1
	assistant.LatestReportStatus, assistant.LatestReportAt = agentproto.BotReportUpdate, time.Now().Add(-time.Hour).UnixMilli()
	assistant.RecentReports = []agentproto.BotReportSummary{
		{ID: "t1", TurnID: "t1", Status: agentproto.BotReportUpdate, Headline: "Two PRs are ready for review", RoutineTitle: "Morning brief", AtMs: assistant.LatestReportAt, Unread: true},
	}
	reviewer := phoneTestBot("b2", "Reviewer", "Reviews every PR", agentproto.BotStateWorking, "", 0x5eed02, 2)
	reviewer.NextRoutineAt = time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339)
	triage := phoneTestBot("b3", "Triage", "", agentproto.BotStateNeedsYou, "Deploy is waiting for your approval", 0x5eed03, 3)
	triage.AttentionCount = 2
	paused := phoneTestBot("b4", "Night watch", "Checks CI overnight", agentproto.BotStateQuiet, "", 0x5eed04, 4)
	paused.Enabled = false
	seedPhoneBots(a, gw, reviewer, assistant, triage, paused)
	tasks := assistantRoutines()
	gw.Handle("agent.scheduled_tasks.list", func(context.Context, string, json.RawMessage) (any, error) {
		return agentproto.ScheduledTaskListResult{Tasks: tasks, TimeZone: "UTC"}, nil
	})
	var newChats []string
	gw.Handle("agent.bots.new_chat", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in agentproto.BotIDInput
		_ = json.Unmarshal(params, &in)
		newChats = append(newChats, in.ID)
		return map[string]any{}, nil
	})

	a.wsCtrl().PhoneShell.TabAutoSeeded = true
	tt.Frame()
	tt.Frame()
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileTabBots())
	tt.Frame()
	tt.Frame()
	if a.wsCtrl().PhoneShell.Tab != kit.PhoneTabBots || a.wsCtrl().NavA.PhoneOnSessionList || phoneFocusedChatSession(a) != "chat-b1" {
		t.Fatalf("the tab should open the assistant chat; tab=%v onList=%v focused=%q",
			a.wsCtrl().PhoneShell.Tab, a.wsCtrl().NavA.PhoneOnSessionList, phoneFocusedChatSession(a))
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Assistant"); !ok {
		t.Fatalf("expected the bot name as the thread title; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "phone-assistant-chat", tt)

	// The thread menu offers bot actions, not rename or archive.
	clickAccessCenter(t, tt, ui.RoleButton, tx.LayoutPaneActions())
	tt.Frame()
	if !tt.HasText(tx.BotsActivity()) || !tt.HasText(tx.BotsNewChat()) {
		t.Fatalf("expected bot actions in the thread menu; texts=%v", tt.Texts())
	}
	for _, banned := range []string{tx.AgentRenameSession(), tx.AgentArchiveSession(), tx.AgentPinSession(), tx.AgentRegenerateTitle()} {
		if tt.HasText(banned) {
			t.Fatalf("bot chat menu must not offer %q; texts=%v", banned, tt.Texts())
		}
	}
	clickAccessCenter(t, tt, ui.RoleButton, tx.BotsActivity())
	tt.Frame()
	tt.Frame()
	wl := a.wsCtrl().EnsureLayout()
	focused := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	if focused == nil || focused.Kind != kit.BlockKindRightPanel {
		t.Fatalf("expected Activity as the focused phone page, got %+v", focused)
	}
	if rp := a.wsCtrl().RightPanels[focused.ID]; rp == nil || len(rp.Surfaces) == 0 || rp.Surfaces[len(rp.Surfaces)-1].Kind != workspace.RPKindBot {
		t.Fatalf("expected a bot surface in the phone page, got %+v", rp)
	}
	if !tt.HasText(tx.BotsActivityScheduled()) || !tt.HasText("Morning brief") {
		t.Fatalf("expected Activity pushed over the chat; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "phone-assistant-activity", tt)

	// Leaving the thread shows the tab's home instead of opening the chat again.
	a.wsCtrl().ReturnToPhoneSessionList(nil)
	tt.Frame()
	tt.Frame()
	if a.wsCtrl().PhoneShell.Tab != kit.PhoneTabBots || !a.wsCtrl().NavA.PhoneOnSessionList {
		t.Fatalf("expected the Assistant tab home, tab=%v onList=%v", a.wsCtrl().PhoneShell.Tab, a.wsCtrl().NavA.PhoneOnSessionList)
	}
	head, ok := tt.AccessByRole(ui.RoleButton, "Assistant")
	if !ok || head.Description != "Two PRs are ready for review" {
		t.Fatalf("expected the assistant card with its headline, got %+v", head)
	}
	if !tt.HasText(tx.BotsOtherBots()) || !tt.HasText(tx.BotsActivityScheduled()) || !tt.HasText(tx.BotsMessagePlaceholder("Assistant")) {
		t.Fatalf("expected Activity, the message field, and the other bots; texts=%v", tt.Texts())
	}
	var cardYs []float32
	for _, name := range []string{"Reviewer", "Triage", "Night watch"} {
		node, ok := tt.AccessByRole(ui.RoleButton, name)
		if !ok {
			t.Fatalf("missing bot card %q; texts=%v", name, tt.Texts())
		}
		if node.Bounds.H < kit.MinTouchTarget || node.Bounds.Y <= head.Bounds.Y {
			t.Fatalf("bot card %q must be a touch target under the assistant: %+v", name, node.Bounds)
		}
		cardYs = append(cardYs, node.Bounds.Y)
	}
	if !slices.IsSorted(cardYs) {
		t.Fatalf("expected the other bots in creation order, got ys=%v", cardYs)
	}
	if node, _ := tt.AccessByRole(ui.RoleButton, "Triage"); !strings.Contains(node.Description, tx.BotsAttentionCount(2)) {
		t.Fatalf("expected the attention mark on the Triage card, got %q", node.Description)
	}
	if node, _ := tt.AccessByRole(ui.RoleButton, "Night watch"); !strings.Contains(node.Description, tx.BotsStatePaused()) {
		t.Fatalf("a paused bot must read as paused, got %q", node.Description)
	}
	if tt.HasText("Fix the release script") {
		t.Fatalf("expected only bots on the Assistant tab; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "phone-assistant-home", tt)
	a.prefs.Interface.Scheme = 2
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "phone-assistant-home-dark", tt)
	a.prefs.Interface.Scheme = 1
	tt.Frame()

	// New bot, at the end of the page, opens the create sheet.
	dock, _ := tt.AccessByRole(ui.RoleTab, tx.MobileTabBots())
	for i := 0; i < 6; i++ {
		if btn, ok := tt.AccessByRole(ui.RoleButton, tx.BotsNewBot()); ok && btn.Bounds.Y+btn.Bounds.H < dock.Bounds.Y {
			break
		}
		tt.FingerDown(201, 600)
		for y := float32(580); y >= 300; y -= 20 {
			tt.FingerMove(201, y)
			tt.Frame()
		}
		tt.FingerUp(201, 300)
		tt.Advance(2 * time.Second)
		tt.Frame()
	}
	if btn, _ := tt.AccessByRole(ui.RoleButton, tx.BotsNewBot()); btn.Bounds.Y+btn.Bounds.H >= dock.Bounds.Y {
		t.Fatalf("New bot must scroll clear of the dock, got %+v dock %+v", btn.Bounds, dock.Bounds)
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "phone-assistant-home-end", tt)
	clickAccessCenter(t, tt, ui.RoleButton, tx.BotsNewBot())
	tt.Frame()
	if !a.botsUI().Create.Open {
		t.Fatal("expected New bot to open the create sheet")
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "phone-bots-create", tt)
	a.botsUI().Create.Open = false
	tt.Frame()

	// A long press on a card offers Activity and New chat.
	card, _ := tt.AccessByRole(ui.RoleButton, "Reviewer")
	tt.RightClickAt(card.Bounds.X+card.Bounds.W/2, card.Bounds.Y+card.Bounds.H/2)
	tt.Frame()
	tt.Frame()
	if !tt.HasText(tx.BotsActivity()) || !tt.HasText(tx.BotsNewChat()) {
		t.Fatalf("expected Activity and New chat in the card sheet; texts=%v", tt.Texts())
	}
	clickAccessCenter(t, tt, ui.RoleButton, tx.BotsNewChat())
	if len(newChats) != 1 || newChats[0] != "b2" || a.wsCtrl().NavA.PhoneOnSessionList || phoneFocusedChatSession(a) != "chat-b2" {
		t.Fatalf("expected New chat for b2 to open its chat; newChats=%v focused=%q", newChats, phoneFocusedChatSession(a))
	}
	a.wsCtrl().ReturnToPhoneSessionList(nil)
	tt.Frame()
	clickAccessCenter(t, tt, ui.RoleButton, "Triage")
	if a.wsCtrl().NavA.PhoneOnSessionList || phoneFocusedChatSession(a) != "chat-b3" {
		t.Fatalf("expected a tap to open the Triage chat; onList=%v focused=%q", a.wsCtrl().NavA.PhoneOnSessionList, phoneFocusedChatSession(a))
	}

	// Bot chats never show on the Sessions tab.
	a.wsCtrl().ReturnToPhoneSessionList(nil)
	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabSessions
	tt.Frame()
	if !tt.HasText("Fix the release script") {
		t.Fatalf("expected the user session on the Sessions tab; texts=%v", tt.Texts())
	}
	for _, name := range []string{"Assistant", "Reviewer", "Triage", "Night watch"} {
		if tt.HasText(name) {
			t.Fatalf("bot chat %q leaked into the Sessions tab; texts=%v", name, tt.Texts())
		}
	}
}

// TestMobileDockDropsLabelsTogetherWithFiveTabs checks the five-tab dock: at
// normal text every label fits, and at large text every label drops at once.
func TestMobileDockDropsLabelsTogetherWithFiveTabs(t *testing.T) {
	a, gw, tt, _ := newMobileHomeTestApp(t)
	seedPhoneBots(a, gw)
	a.prefs.Interface.Language = "en"
	tx := a.msg()
	a.wsCtrl().PhoneShell.TabAutoSeeded = true
	// The Assistant tab hides the New Task orb, so measure on Sessions.
	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabSessions
	labels := []string{tx.MobileTabPulse(), tx.MobileTabSessions(), tx.MobileTabBots(), tx.MobileTabNodes(), tx.MobileTabUsage()}

	// A tab names itself through its label and, while the label shows, its
	// visible text, so each shown label adds one occurrence to Texts.
	counts := func() map[string]int {
		out := make(map[string]int, len(labels))
		for _, lbl := range labels {
			if _, ok := tt.AccessByRole(ui.RoleTab, lbl); !ok {
				t.Fatalf("missing dock tab %q", lbl)
			}
			out[lbl] = countTestText(tt, lbl)
		}
		return out
	}

	tt.SetSize(375, 667)
	tt.SetInsets(20, 0, 0, 0)
	tt.Frame()
	var prev ui.Rect
	for i, lbl := range labels {
		node, _ := tt.AccessByRole(ui.RoleTab, lbl)
		if node.Bounds.W < kit.MinTouchTarget || node.Bounds.H < kit.MinTouchTarget {
			t.Fatalf("dock tab %q below touch target: %+v", lbl, node.Bounds)
		}
		if i > 0 && prev.X+prev.W > node.Bounds.X+0.5 {
			t.Fatalf("dock tab %q overlaps the previous tab: prev=%+v cur=%+v", lbl, prev, node.Bounds)
		}
		prev = node.Bounds
	}
	normal := counts()
	for _, lbl := range labels {
		if normal[lbl] < 2 {
			t.Fatalf("expected the %q label to show at normal text on 375pt; texts=%v", lbl, tt.Texts())
		}
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "phone-dock-five-375", tt)

	// The largest interface scale leaves no room for labels on a small phone.
	a.prefs.Interface.UIScale = 150
	tt.Frame()
	large := counts()
	for _, lbl := range labels {
		if large[lbl] != normal[lbl]-1 {
			t.Fatalf("expected every label to drop together at large text; %q went %d -> %d; texts=%v", lbl, normal[lbl], large[lbl], tt.Texts())
		}
	}
	pill, okPill := tt.Access(tx.MobileNewTaskOrb())
	if !okPill {
		t.Fatal("missing the New Task orb at the largest scale")
	}
	prev = ui.Rect{}
	for i, lbl := range labels {
		node, _ := tt.AccessByRole(ui.RoleTab, lbl)
		if i > 0 && prev.X+prev.W > node.Bounds.X+0.5 {
			t.Fatalf("dock tab %q overlaps the previous tab at the largest scale: prev=%+v cur=%+v", lbl, prev, node.Bounds)
		}
		if node.Bounds.X+node.Bounds.W > pill.Bounds.X {
			t.Fatalf("dock tab %q runs under the New Task orb at the largest scale: tab=%+v orb=%+v", lbl, node.Bounds, pill.Bounds)
		}
		prev = node.Bounds
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "phone-dock-five-375-large", tt)

	// Landscape keeps the icon beside each label.
	a.prefs.Interface.UIScale = 100
	tt.SetSize(844, 390)
	tt.SetInsets(0, 47, 21, 47)
	tt.Frame()
	for lbl, n := range counts() {
		if n < normal[lbl] {
			t.Fatalf("expected the %q label in landscape; texts=%v", lbl, tt.Texts())
		}
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "phone-dock-five-landscape", tt)
}

// TestMobilePulseShowsBotReports checks that Pulse lists bots with unread
// reports, the ones that need the user first, and that their chats leave the
// Unread list while other unread sessions stay.
func TestMobilePulseShowsBotReports(t *testing.T) {
	a, gw, tt, tx := newMobileHomeTestApp(t)
	triage := phoneTestBot("b1", "Triage", "", agentproto.BotStateNeedsYou, "Deploy is waiting for your approval", 0x5eed03, 1)
	triage.AttentionCount = 1
	triage.UnreadCount = 1
	assistant := phoneTestBot("b2", "Assistant", "Keeps watch", agentproto.BotStateQuiet, "Two PRs merged overnight", 0x5eed01, 2)
	assistant.UnreadCount = 1
	quiet := phoneTestBot("b3", "Night watch", "Checks CI overnight", agentproto.BotStateQuiet, "", 0x5eed04, 3)
	off := phoneTestBot("b4", "Paused", "", agentproto.BotStateQuiet, "Old news", 0x5eed05, 4)
	off.UnreadCount = 1
	off.Enabled = false
	seedPhoneBots(a, gw, triage, assistant, quiet, off)
	// Every chat and one ordinary session have unread results.
	idx := a.chatCtrl().State.Index
	for i := range idx.Sessions {
		idx.Sessions[i].HasUnread = true
	}
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{Revision: 2, Projects: idx.Projects, Sessions: idx.Sessions})

	a.wsCtrl().PhoneShell.TabAutoSeeded = true
	tt.Frame()
	clickAccessCenter(t, tt, ui.RoleTab, tx.MobileTabPulse())
	tt.Frame()
	tt.Frame()
	if !tt.HasText(tx.MobilePulseBotsHeading()) {
		t.Fatalf("expected the Bots section; texts=%v", tt.Texts())
	}
	triageCard, ok := tt.AccessByRole(ui.RoleButton, "Triage")
	if !ok {
		t.Fatalf("missing the Triage card; texts=%v", tt.Texts())
	}
	assistantCard, ok := tt.AccessByRole(ui.RoleButton, "Assistant")
	if !ok || assistantCard.Bounds.Y <= triageCard.Bounds.Y {
		t.Fatalf("the bot that needs you comes first: triage=%+v assistant=%+v", triageCard.Bounds, assistantCard.Bounds)
	}
	for _, absent := range []string{"Night watch", "Paused"} {
		if _, ok := tt.AccessByRole(ui.RoleButton, absent); ok {
			t.Fatalf("%q has nothing unread or is off, so Pulse leaves it out", absent)
		}
	}
	if countTestText(tt, "Deploy is waiting for your approval") != 1 {
		t.Fatalf("a bot chat must not also show as an unread session; texts=%v", tt.Texts())
	}
	if !tt.HasText("Fix the release script") {
		t.Fatalf("ordinary unread sessions stay in Unread; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "phone-pulse-bots", tt)
	a.prefs.Interface.Scheme = 2
	tt.Frame()
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "phone-pulse-bots-dark", tt)
	a.prefs.Interface.Scheme = 1
	tt.Frame()

	// A card opens the bot chat.
	clickAccessCenter(t, tt, ui.RoleButton, "Triage")
	tt.Frame()
	tt.Frame()
	if got := phoneFocusedChatSession(a); got != "chat-b1" {
		t.Fatalf("expected the Triage chat, got %q", got)
	}
}

// TestMobileBotRoutineEditorSheet checks that Edit in a routine's menu on
// the phone Activity page opens the routine editor as a sheet.
func TestMobileBotRoutineEditorSheet(t *testing.T) {
	a, gw, tt, tx := newMobileHomeTestApp(t)
	seedPhoneBots(a, gw, testAssistant(agentproto.BotStateQuiet, ""))
	tasks := assistantRoutines()
	gw.Handle("agent.scheduled_tasks.list", func(context.Context, string, json.RawMessage) (any, error) {
		return agentproto.ScheduledTaskListResult{Tasks: tasks, TimeZone: "UTC"}, nil
	})
	gw.Handle("provider.status", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct {
			Driver string `json:"driver"`
		}
		_ = json.Unmarshal(raw, &in)
		return agentproto.ProviderStatusSnapshot{Driver: in.Driver, Installed: true}, nil
	})
	a.wsCtrl().PhoneShell.TabAutoSeeded = true
	tt.Frame()
	a.openBotActivity("chat-b1")
	tt.Frame()
	tt.Frame()
	if !tt.HasText("Morning brief") {
		t.Fatalf("expected the routines on the Activity page; texts=%v", tt.Texts())
	}
	clickAccessCenter(t, tt, ui.RoleButton, tx.BotsRoutineActions("Morning brief"))
	tt.Frame()
	tt.Frame()
	clickAccessCenter(t, tt, ui.RoleButton, tx.SchedTaskEditAction())
	tt.Frame()
	tt.Frame()
	if !tt.HasText(tx.BotsRoutineEditorTitle("Assistant")) || !tt.HasText(tx.BotsRoutineWhere()) {
		t.Fatalf("expected the routine editor sheet; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "phone-bot-routine-editor", tt)
}

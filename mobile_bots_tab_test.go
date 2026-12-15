//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

func testBot(id, name string, created int64, change func(*agentproto.BotView)) agentproto.BotView {
	v := agentproto.BotView{
		Bot: agentproto.Bot{
			ID: id, Name: name, Avatar: agentproto.BotAvatarFor(uint64(created) * 13), Language: "en",
			ChatSessionID: "chat-" + id, CreatedAt: created,
		},
		Profile: agentproto.ExecutionProfile{Driver: agentproto.EngineCodex},
		State:   agentproto.BotStateQuiet,
	}
	if change != nil {
		change(&v)
	}
	return v
}

// seedPhoneBots serves views from agent.bots.list and puts each bot's chat
// and folder in the local index.
func seedPhoneBots(a *app, gw *FakeGateway, views ...agentproto.BotView) {
	projects := []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}}
	sessions := []agentproto.Session{{
		ID: "sess-1", ProjectID: "proj-1", Title: "Fix the release script", Status: "idle",
		UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineCodex}, UpdatedAt: time.Now().UnixMilli() - 1000,
	}}
	seedBotHost(a, gw, projects, sessions, views...)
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
			ID: "proj-" + v.ID, Name: v.Name, RootPath: "/tmp/bots/" + v.ID,
			Meta: map[string]string{agentproto.ProjectMetaSystemKey: agentproto.SessionRoleBot},
		})
		sessions = append(sessions, agentproto.Session{
			ID: v.ChatSessionID, ProjectID: "proj-" + v.ID, Title: v.Name, Status: "idle", BotID: v.ID,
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

// openPhoneBotsTab shows the Bots tab of the phone's home.
func openPhoneBotsTab(t *testing.T, a *app, tt *ui.Tester) {
	t.Helper()
	a.wsCtrl().PhoneShell.TabAutoSeeded = true
	tt.Frame()
	clickNamed(t, tt, ui.RoleTab, a.msg().MobileTabBots())
	if a.wsCtrl().PhoneShell.Tab != kit.PhoneTabBots || !a.wsCtrl().NavA.PhoneOnSessionList {
		t.Fatalf("expected the Bots tab, tab=%v onList=%v", a.wsCtrl().PhoneShell.Tab, a.wsCtrl().NavA.PhoneOnSessionList)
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
	// The Bots tab hides the New Task orb, so measure on Sessions.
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

// TestMobilePulseShowsWaitingBots checks that Pulse lists the bots with
// something new, the ones that need the user first, and that their chats leave
// the Unread list while other unread sessions stay.
func TestMobilePulseShowsWaitingBots(t *testing.T) {
	a, gw, tt, tx := newMobileHomeTestApp(t)
	assistant := testAssistant()
	assistant.UnreadCount, assistant.LatestText = 1, "Two PRs merged overnight"
	seedPhoneBots(a, gw, assistant,
		testBot("b2", "Triage", 2, func(v *agentproto.BotView) {
			v.AttentionCount, v.UnreadCount, v.LatestText = 1, 1, "Deploy is waiting for your approval"
		}),
		testBot("b3", "Night watch", 3, nil),
	)
	// Every chat and one ordinary session have unread results.
	idx := a.chatCtrl().State.Index
	for i := range idx.Sessions {
		idx.Sessions[i].HasUnread = true
	}
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{Revision: 2, Projects: idx.Projects, Sessions: idx.Sessions})

	a.wsCtrl().PhoneShell.TabAutoSeeded = true
	tt.Frame()
	clickNamed(t, tt, ui.RoleTab, tx.MobileTabPulse())
	triage, ok := tt.AccessByRole(ui.RoleButton, "Triage")
	primary, ok2 := tt.AccessByRole(ui.RoleButton, "Assistant")
	if !ok || !ok2 || !tt.HasText(tx.MobilePulseBotsHeading()) || primary.Bounds.Y <= triage.Bounds.Y {
		t.Fatalf("the bot that needs you comes first: triage=%+v assistant=%+v texts=%v", triage.Bounds, primary.Bounds, tt.Texts())
	}
	if tt.HasText("Night watch") {
		t.Fatal("Pulse leaves out a bot with nothing new")
	}
	if countTestText(tt, "Deploy is waiting for your approval") != 1 || !tt.HasText("Fix the release script") {
		t.Fatalf("a bot chat must not also show as an unread session; texts=%v", tt.Texts())
	}
	snapshotBothSchemes(t, a, tt, "phone-pulse-bots")
	clickNamed(t, tt, ui.RoleButton, "Triage")
	if got := phoneFocusedChatSession(a); got != "chat-b2" {
		t.Fatalf("expected the Triage chat, got %q", got)
	}
}

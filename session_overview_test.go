package main

import (
	"fmt"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/testpreview"
	chat "kong/internal/ui/chat"
	"kong/internal/ui/kit"
	overviewui "kong/internal/ui/overview"
)

func overviewTestApp(t *testing.T) (*app, string, string) {
	t.Helper()
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	started := time.Now().Add(-2 * time.Minute).UnixMilli()
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{
			ID: "proj-kong", Name: "Kong", RootPath: "/tmp/kong",
		}},
		Sessions: []agentproto.Session{
			{
				ID: "sess-running", ProjectID: "proj-kong", Title: "Running Alpha",
				Status: "running", TurnStartedAt: &started, UpdatedAt: started + 1000,
			},
			{
				ID: "sess-background", ProjectID: "proj-kong", Title: "Background Beta",
				Status: "idle", BackgroundTaskCount: 2, UpdatedAt: started + 2000,
			},
			{
				ID: "sess-waiting", ProjectID: "proj-kong", Title: "Waiting Delta",
				Status: "running", AwaitingInput: true, PendingCount: 1,
				TurnStartedAt: &started, UpdatedAt: started + 2500,
			},
			{
				ID: "sess-idle", ProjectID: "proj-kong", Title: "Idle Gamma",
				Status: "idle", UpdatedAt: started + 3000,
			},
		},
	})
	sv := a.chatCtrl().State.EnsureSessionView("sess-running")
	sv.Status = "running"
	sv.ActiveTurnID = "turn-running"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "turn-running", Kind: "user", Text: "Implement it", Completed: true},
		{
			ID: "c1", TurnID: "turn-running", Kind: "command",
			Command: "go test ./internal/ui/overview", Output: "running tests\nPASS overview",
			Status: "running", StartedAtMs: started + 500,
		},
		{
			ID: "t1", TurnID: "turn-running", Kind: "thought",
			ThoughtSummary: "Checking the live subscription path",
			Status:         "running", StartedAtMs: started + 700,
		},
	}
	bgView := a.chatCtrl().State.EnsureSessionView("sess-background")
	bgView.Status = "idle"
	bgView.Items = []*chat.AgentRenderItem{{
		ID: "a2", TurnID: "turn-bg", Kind: "assistant",
		Text:   "The background task is still collecting results.",
		Status: "completed", Completed: true,
	}}
	waitingView := a.chatCtrl().State.EnsureSessionView("sess-waiting")
	waitingView.Status = "running"
	waitingView.ActiveTurnID = "turn-waiting"
	waitingView.Items = []*chat.AgentRenderItem{
		{
			ID: "c3", TurnID: "turn-waiting", Kind: "command",
			Command: "npm run build", Output: "vite v7.2.4 building for production\n✓ built in 2.31s",
			Status: "running", StartedAtMs: started + 800,
		},
		{
			ID: "t3", TurnID: "turn-waiting", Kind: "thought",
			ThoughtSummary: "Preparing the release notes and verification summary",
			Status:         "running", StartedAtMs: started + 900,
		},
		{
			ID: "r3", TurnID: "turn-waiting", Kind: "assistant",
			Text:   "The build passed. I need your approval before publishing.",
			Status: "running", StartedAtMs: started + 1000,
		},
	}
	return a, "sess-running", "sess-background"
}

func TestSessionOverviewShowsAllSessionsWithLiveTranscripts(t *testing.T) {
	a, runningID, _ := overviewTestApp(t)
	a.ToggleSessionOverview()
	if !a.sessionOverviewOpen() {
		t.Fatal("overview did not open")
	}

	tt := testpreview.NewTester(t, a.view, 1440, 900)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	tx := a.msg()
	previewBlockID := "session-overview:" + runningID
	previewBlock := a.chatCtrl().SessionOverviewPreviewBlock(previewBlockID)
	if previewBlock == nil {
		t.Fatal("session overview did not render a chat transcript block")
	}
	if !tt.HasText(tx.OverviewTitle()) {
		t.Fatalf("missing overview title %q", tx.OverviewTitle())
	}
	if !tt.HasText(tx.OverviewSessionsCountFmt(4)) {
		t.Fatalf("missing session count %q", tx.OverviewSessionsCountFmt(4))
	}
	for _, want := range []string{
		"Running Alpha",
		"Background Beta",
		"Waiting Delta",
		"Idle Gamma",
		"Implement it",
		tx.OverviewWaiting(),
		"go test ./internal/ui/overview",
		"Checking the live subscription path",
		"npm run build",
		"Preparing the release notes and verification summary",
		"The build passed. I need your approval before publishing.",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing live overview text %q", want)
		}
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Running Alpha"); !ok {
		t.Fatal("session card is not an accessible button")
	}
	runningCard, _ := tt.AccessByRole(ui.RoleButton, "Running Alpha")
	backgroundCard, _ := tt.AccessByRole(ui.RoleButton, "Background Beta")
	waitingCard, _ := tt.AccessByRole(ui.RoleButton, "Waiting Delta")
	idleCard, _ := tt.AccessByRole(ui.RoleButton, "Idle Gamma")
	if math.Abs(float64(runningCard.Bounds.Y-backgroundCard.Bounds.Y)) > 1 ||
		math.Abs(float64(runningCard.Bounds.Y-waitingCard.Bounds.Y)) > 1 ||
		math.Abs(float64(runningCard.Bounds.Y-idleCard.Bounds.Y)) > 1 {
		t.Fatalf("four cards did not render in one row: running=%v background=%v waiting=%v idle=%v",
			runningCard.Bounds, backgroundCard.Bounds, waitingCard.Bounds, idleCard.Bounds)
	}
	if !(waitingCard.Bounds.X < runningCard.Bounds.X &&
		runningCard.Bounds.X < backgroundCard.Bounds.X &&
		backgroundCard.Bounds.X < idleCard.Bounds.X) {
		t.Fatalf("needs-you session was not first: waiting=%v running=%v background=%v idle=%v",
			waitingCard.Bounds, runningCard.Bounds, backgroundCard.Bounds, idleCard.Bounds)
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "session-overview.png", tt)
	}

	if !a.chatCtrl().SessionOverviewActive() {
		t.Fatal("chat live overview visibility was not enabled")
	}
	if !a.chatCtrl().AgentSessionEventRequiresRedraw(agentproto.SessionEvent{
		SessionID: runningID, Type: "agent_delta",
	}) {
		t.Fatal("overview session stream still suppresses redraws")
	}

	sv := a.chatCtrl().State.EnsureSessionView(runningID)
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID: "r1", TurnID: "turn-running", Kind: "assistant",
		Text: "The live preview now includes the newest reply.", Status: "running",
	})
	tt.Frame()
	if got := a.chatCtrl().SessionOverviewPreviewBlock(previewBlockID); got != previewBlock {
		t.Fatal("overview transcript preview rebuilt its pane between live frames")
	}
	if !tt.HasText("The live preview now includes the newest reply.") {
		t.Fatal("live timeline update was not reflected in the overview card")
	}

	a.chatCtrl().State.Index.Sessions = nil
	tt.Frame()
	if !tt.HasText(tx.OverviewEmptyTitle()) || tt.HasText("Running Alpha") {
		t.Fatal("overview did not remove cards after sessions were removed")
	}
}

func TestSessionOverviewFiltersByStatus(t *testing.T) {
	a, _, _ := overviewTestApp(t)
	started := time.Now().Add(-time.Minute).UnixMilli()
	a.chatCtrl().State.Index.Sessions = append(a.chatCtrl().State.Index.Sessions,
		agentproto.Session{
			ID: "sess-stalled", ProjectID: "proj-kong", Title: "Stalled Zeta",
			Status: "idle", UpdatedAt: started + 5000,
			SessionBackgroundState: agentproto.SessionBackgroundState{
				BackgroundTaskCount: 1, BackgroundTaskStalledSinceMs: started,
			},
		},
		agentproto.Session{
			ID: "sess-failed", ProjectID: "proj-kong", Title: "Failed Eta",
			Status: "error", UpdatedAt: started + 6000,
			SessionUnreadState: agentproto.SessionUnreadState{HasUnread: true},
			SessionErrorState:  agentproto.SessionErrorState{LastError: "provider stopped"},
		},
		agentproto.Session{
			ID: "sess-unread", ProjectID: "proj-kong", Title: "Unread Theta",
			Status: "idle", UpdatedAt: started + 7000,
			SessionUnreadState: agentproto.SessionUnreadState{HasUnread: true},
		},
		agentproto.Session{
			ID: "sess-interrupted", ProjectID: "proj-kong", Title: "Interrupted Iota",
			Status: "interrupted", UpdatedAt: started + 8000,
		},
	)
	a.ToggleSessionOverview()

	tt := testpreview.NewTester(t, a.view, 1440, 1000)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	tx := a.msg()
	filterAccessLabel := func(filter overviewui.StatusFilter) string {
		return tx.OverviewFilter() + ": " + filter.Label(tx)
	}
	clickFilter := func(filter overviewui.StatusFilter) {
		t.Helper()
		tab, ok := tt.AccessByRole(ui.RoleTab, filterAccessLabel(filter))
		if !ok {
			t.Fatalf("missing overview filter %q", filterAccessLabel(filter))
		}
		tt.ClickAt(tab.Bounds.X+tab.Bounds.W/2, tab.Bounds.Y+tab.Bounds.H/2)
		tt.Frame()
		tab, ok = tt.AccessByRole(ui.RoleTab, filterAccessLabel(filter))
		if !ok || !tab.Selected {
			t.Fatalf("overview filter %q was not selected", filterAccessLabel(filter))
		}
	}
	titles := []string{
		"Background Beta",
		"Failed Eta",
		"Idle Gamma",
		"Interrupted Iota",
		"Running Alpha",
		"Stalled Zeta",
		"Unread Theta",
		"Waiting Delta",
	}
	assertShown := func(want ...string) {
		t.Helper()
		shown := make(map[string]bool, len(want))
		for _, title := range want {
			if !tt.HasText(title) {
				t.Fatalf("filtered overview is missing %q", title)
			}
			shown[title] = true
		}
		for _, title := range titles {
			if !shown[title] && tt.HasText(title) {
				t.Fatalf("filtered overview leaked %q while showing %v", title, want)
			}
		}
		if !tt.HasText(tx.OverviewSessionsCountFmt(len(want))) {
			t.Fatalf("filtered overview is missing its %d-session count", len(want))
		}
	}

	for _, title := range titles {
		if !tt.HasText(title) {
			t.Fatalf("all-sessions overview is missing %q", title)
		}
	}
	if !tt.HasText(tx.OverviewSessionsCountFmt(len(titles))) {
		t.Fatalf("all-sessions overview is missing count %q",
			tx.OverviewSessionsCountFmt(len(titles)))
	}
	if tab, ok := tt.AccessByRole(ui.RoleTab, filterAccessLabel(overviewui.FilterAll)); !ok || !tab.Selected {
		t.Fatal("All filter was not selected by default")
	}
	saveSnapshot(t, tt, "session-overview-filter-all")

	cases := []struct {
		filter overviewui.StatusFilter
		titles []string
		snap   string
	}{
		{overviewui.FilterNeedsYou, []string{"Waiting Delta"}, "session-overview-filter-needs-you"},
		{overviewui.FilterStalled, []string{"Stalled Zeta"}, "session-overview-filter-stalled"},
		{overviewui.FilterFailed, []string{"Failed Eta"}, "session-overview-filter-failed"},
		{overviewui.FilterInterrupted, []string{"Interrupted Iota"}, "session-overview-filter-interrupted"},
		{overviewui.FilterUnread, []string{"Failed Eta", "Unread Theta"}, "session-overview-filter-unread"},
		{overviewui.FilterWorking, []string{"Running Alpha"}, "session-overview-filter-working"},
		{overviewui.FilterBackground, []string{"Background Beta"}, "session-overview-filter-background"},
		{overviewui.FilterIdle, []string{"Idle Gamma", "Unread Theta"}, "session-overview-filter-idle"},
	}
	for _, tc := range cases {
		clickFilter(tc.filter)
		assertShown(tc.titles...)
		saveSnapshot(t, tt, tc.snap)
	}

	a.prefs.Interface.Scheme = 2
	tt.Advance(300 * time.Millisecond)
	clickFilter(overviewui.FilterAll)
	saveSnapshot(t, tt, "session-overview-filter-all-dark")
	a.prefs.Interface.Scheme = 0
	tt.Advance(300 * time.Millisecond)

	remaining := a.chatCtrl().State.Index.Sessions[:0]
	for _, sess := range a.chatCtrl().State.Index.Sessions {
		if sess.ID == "sess-unread" {
			continue
		}
		if sess.ID == "sess-failed" {
			sess.HasUnread = false
		}
		remaining = append(remaining, sess)
	}
	a.chatCtrl().State.Index.Sessions = remaining
	tt.Frame()
	clickFilter(overviewui.FilterUnread)
	if !tt.HasText(tx.OverviewFilterEmptyTitle()) || !tt.HasText(tx.OverviewShowAll()) {
		t.Fatal("empty filter state did not explain the filter or offer a reset")
	}
	saveSnapshot(t, tt, "session-overview-filter-empty")
	reset, ok := tt.AccessByRole(ui.RoleButton, tx.OverviewShowAll())
	if !ok {
		t.Fatal("empty filter state has no show-all button")
	}
	tt.ClickAt(reset.Bounds.X+reset.Bounds.W/2, reset.Bounds.Y+reset.Bounds.H/2)
	tt.Frame()
	if !tt.HasText("Running Alpha") {
		t.Fatal("show-all did not restore the unfiltered overview")
	}
	if tab, ok := tt.AccessByRole(ui.RoleTab, filterAccessLabel(overviewui.FilterAll)); !ok || !tab.Selected {
		t.Fatal("show-all did not select the All filter")
	}

	a.prefs.Interface.Language = "zh-Hans"
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	zh := a.msg()
	if !tt.HasText(zh.OverviewTitle()) || !tt.HasText(zh.OverviewFilterAll()) {
		t.Fatal("Chinese overview is missing its localized title or filters")
	}
	saveSnapshot(t, tt, "session-overview-filter-all-zh")
}

func TestSessionOverviewRendersCompleteTranscript(t *testing.T) {
	a, runningID, _ := overviewTestApp(t)
	sv := a.chatCtrl().State.EnsureSessionView(runningID)
	sv.Items = nil
	for i := 0; i < 10; i++ {
		sv.Items = append(sv.Items, &chat.AgentRenderItem{
			ID:        fmt.Sprintf("event-%02d", i),
			TurnID:    fmt.Sprintf("turn-%02d", i),
			Kind:      "assistant",
			Text:      fmt.Sprintf("Transcript event %02d", i),
			Status:    "completed",
			Completed: true,
		})
	}
	sv.ActiveTurnID = "turn-09"
	a.ToggleSessionOverview()

	tt := testpreview.NewTester(t, a.view, 1440, 1000)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	for _, want := range []string{"Transcript event 00", "Transcript event 09"} {
		if !tt.HasText(want) {
			t.Fatalf("complete transcript is missing %q", want)
		}
	}
}

func TestSessionOverviewLongTranscriptShowsNewestEvents(t *testing.T) {
	a, runningID, _ := overviewTestApp(t)
	sv := a.chatCtrl().State.EnsureSessionView(runningID)
	sv.Items = nil
	for i := 0; i < 30; i++ {
		sv.Items = append(sv.Items, &chat.AgentRenderItem{
			ID:     fmt.Sprintf("long-%02d", i),
			TurnID: fmt.Sprintf("long-turn-%02d", i),
			Kind:   "assistant",
			Text: fmt.Sprintf(
				"Transcript event %02d with enough text to wrap across several lines in a four-column live pane.",
				i,
			),
			Status:    "completed",
			Completed: true,
		})
	}
	sv.ActiveTurnID = "long-turn-29"
	a.ToggleSessionOverview()

	tt := testpreview.NewTester(t, a.view, 1440, 1000)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	card, ok := tt.AccessByRole(ui.RoleButton, "Running Alpha")
	if !ok {
		t.Fatal("long transcript card is missing")
	}
	idle, ok := tt.AccessByRole(ui.RoleButton, "Idle Gamma")
	if !ok {
		t.Fatal("short transcript card is missing")
	}
	if math.Abs(float64(card.Bounds.W-idle.Bounds.W)) > 0.5 ||
		math.Abs(float64(card.Bounds.H-idle.Bounds.H)) > 0.5 {
		t.Fatalf("transcript length changed the fixed card size: long=%v short=%v",
			card.Bounds, idle.Bounds)
	}
	if !tt.HasText("Transcript event 29") {
		t.Fatal("long transcript card is missing its newest event")
	}
	saveSnapshot(t, tt, "session-overview-long-transcript")

	a.prefs.Interface.Scheme = 2
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	saveSnapshot(t, tt, "session-overview-long-transcript-dark")
}

func TestSessionOverviewTranscriptScrollsThroughHistory(t *testing.T) {
	a, runningID, _ := overviewTestApp(t)
	sv := a.chatCtrl().State.EnsureSessionView(runningID)
	sv.Items = nil
	for i := 0; i < 30; i++ {
		sv.Items = append(sv.Items, &chat.AgentRenderItem{
			ID:     fmt.Sprintf("history-%02d", i),
			TurnID: fmt.Sprintf("history-turn-%02d", i),
			Kind:   "assistant",
			Text: fmt.Sprintf(
				"History event %02d with enough text to wrap across several lines in a live overview pane.",
				i,
			),
			Status:    "completed",
			Completed: true,
		})
	}
	sv.ActiveTurnID = "history-turn-29"
	a.ToggleSessionOverview()

	tt := testpreview.NewTester(t, a.view, 1440, 1000)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	card, ok := tt.AccessByRole(ui.RoleButton, "Running Alpha")
	if !ok {
		t.Fatal("history transcript card is missing")
	}
	tt.Scroll(card.Bounds.X+card.Bounds.W/2, card.Bounds.Y+card.Bounds.H/2, 0, -2400)
	tt.Frame()
	if !tt.HasText("History event 00") {
		t.Fatal("scrolling the overview card did not reveal earlier transcript events")
	}
	saveSnapshot(t, tt, "session-overview-scrolled-history")
}

func TestSessionOverviewClickClosesAndBindsSession(t *testing.T) {
	a, runningID, _ := overviewTestApp(t)
	a.ToggleSessionOverview()
	tt := testpreview.NewTester(t, a.view, 1100, 760)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	card := requireButtonByAccessOrText(t, tt, "Running Alpha")
	tt.ClickAt(card.X+card.W/2, card.Y+card.H/2)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	if a.sessionOverviewOpen() {
		t.Fatal("clicking a card did not close the overview")
	}
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		t.Fatal("workspace has no active window")
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk == nil || blk.SessionID != runningID {
		t.Fatalf("clicked session was not bound: block=%+v want=%s", blk, runningID)
	}
}

// While the overview fades in or out, the window draws a chat twice: in its card
// and in its pane. Each has to scroll its boxes on its own, for one scroll
// handle on two controls ends the app.
func TestSessionOverviewFadeDrawsAnOpenChatTwice(t *testing.T) {
	long := strings.Repeat("Checking the live subscription path.\n\n", 40)
	cases := map[string]func(sv *chat.SessionView){
		"live thought": func(sv *chat.SessionView) {
			sv.Items[2].ThoughtSummary, sv.Items[2].ThoughtText = "", long
		},
		"open tool": func(sv *chat.SessionView) {
			sv.Items = sv.Items[:2]
			sv.Items[1].Output = strings.Repeat("PASS overview\n", 80)
			sv.Disclosures.ExpandedTools = map[string]bool{"c1": true}
			sv.Disclosures.ExpandedToolFull = map[string]bool{"c1": true}
		},
		"chart": func(sv *chat.SessionView) {
			sv.Items = append(sv.Items[:1], &chat.AgentRenderItem{
				ID: "a1", TurnID: "turn-running", Kind: "assistant", Phase: "final_answer", Status: "completed", Completed: true,
				Text: "```kong-ui\n<Chart kind=\"bar\" labels={[\"Mon\", \"Tue\"]} series={[{name: \"Cookies\", values: [12, 18]}]} />\n```",
			})
		},
	}
	for name, prepare := range cases {
		t.Run(name, func(t *testing.T) {
			a, runningID, _ := overviewTestApp(t)
			a.motion = int(kit.MotionNatural)
			sv := a.chatCtrl().State.EnsureSessionView(runningID)
			prepare(sv)
			sv.RebuildItemIndexes()
			sv.ContentSeq++
			tt := testpreview.NewTester(t, a.view, 1440, 900)
			tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
			fade := func() {
				for _, step := range []time.Duration{16, 100, 300} {
					tt.Advance(step * time.Millisecond)
					tt.Frame()
				}
			}
			a.chatCtrl().BindActivePaneToSession(runningID)
			fade()
			a.ToggleSessionOverview()
			fade()
			card := requireButtonByAccessOrText(t, tt, "Running Alpha")
			tt.ClickAt(card.X+card.W/2, card.Y+card.H/2)
			fade()
			if a.sessionOverviewOpen() {
				t.Fatal("clicking a card did not close the overview")
			}
		})
	}
}

func TestSessionOverviewKeepsServerUpdatePromptVisible(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	now := time.Now().Add(-time.Minute).UnixMilli()
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{
			ID: "proj-kong", Name: "Kong", RootPath: "/tmp/kong",
		}},
		Sessions: []agentproto.Session{{
			ID: "sess-idle", ProjectID: "proj-kong", Title: "Idle Gamma",
			Status: "idle", UpdatedAt: now,
		}},
	})
	a.shell().ServerUpdate.UpdatePending = true
	a.shell().ServerUpdate.UpdatePromptOpen = true
	a.ToggleSessionOverview()
	if !a.sessionOverviewOpen() {
		t.Fatal("overview did not open")
	}

	tt := testpreview.NewTester(t, a.view, 1440, 900)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	tx := a.msg()
	if !tt.HasText(tx.OverviewTitle()) {
		t.Fatal("overview is not visible behind the update prompt")
	}
	if !tt.HasText(tx.ServerUpdatePendingDetail()) {
		t.Fatalf("server update prompt was hidden by the overview, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.ServerUpdateLater()); !ok {
		t.Fatal("server update prompt buttons were not reachable over the overview")
	}
}

func TestSessionOverviewEscapeRestoresComposerFocus(t *testing.T) {
	a, runningID, _ := overviewTestApp(t)
	tt := testpreview.NewTester(t, a.view, 1100, 760)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	a.chatCtrl().BindActivePaneToSession(runningID)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if err := tt.Click(a.msg().AgentComposerPlaceholder()); err != nil {
		t.Fatalf("focus composer: %v", err)
	}
	tt.Frame()

	win := a.wsCtrl().EnsureLayout().ActiveWindow()
	if win == nil {
		t.Fatal("workspace has no active window")
	}
	pv := a.chatCtrl().State.EnsurePaneView(win.FocusedBlockID)
	pv.CompFocus.ComposerFocused = true
	pv.Draft = ""
	tt.Frame()

	a.ToggleSessionOverview()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !a.sessionOverviewOpen() {
		t.Fatal("overview did not open")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if a.sessionOverviewOpen() {
		t.Fatal("Escape did not close the overview")
	}

	tt.Type("after-escape")
	tt.Frame()
	if pv.Draft != "after-escape" {
		t.Fatalf("typing after Escape did not reach the composer: draft=%q", pv.Draft)
	}
	if !pv.CompFocus.ComposerFocused {
		t.Fatal("Escape did not restore composer focus")
	}
}

func TestSessionOverviewCardSelectionRestoresComposerFocus(t *testing.T) {
	a, runningID, backgroundID := overviewTestApp(t)
	tt := testpreview.NewTester(t, a.view, 1100, 760)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	a.chatCtrl().BindActivePaneToSession(runningID)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if err := tt.Click(a.msg().AgentComposerPlaceholder()); err != nil {
		t.Fatalf("focus composer: %v", err)
	}
	tt.Frame()
	win := a.wsCtrl().EnsureLayout().ActiveWindow()
	if win == nil {
		t.Fatal("workspace has no active window")
	}
	fromBlockID := win.FocusedBlockID
	a.chatCtrl().State.EnsurePaneView(fromBlockID).CompFocus.ComposerFocused = true
	tt.Frame()

	a.ToggleSessionOverview()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	card := requireButtonByAccessOrText(t, tt, "Background Beta")
	tt.ClickAt(card.X+card.W/2, card.Y+card.H/2)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	if a.sessionOverviewOpen() {
		t.Fatal("clicking a card did not close the overview")
	}
	wl := a.wsCtrl().EnsureLayout()
	win = wl.ActiveWindow()
	if win == nil {
		t.Fatal("workspace has no active window")
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk == nil || blk.SessionID != backgroundID {
		t.Fatalf("clicked session was not bound: block=%+v want=%s", blk, backgroundID)
	}
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.Draft = ""
	tt.Frame()

	tt.Type("after-card")
	tt.Frame()
	if pv.Draft != "after-card" {
		t.Fatalf("typing after card selection did not reach the target composer: draft=%q", pv.Draft)
	}
	if !pv.CompFocus.ComposerFocused {
		t.Fatal("card selection did not restore composer focus")
	}
}

func TestSessionOverviewKeyboardToggleAndEscape(t *testing.T) {
	a, _, _ := overviewTestApp(t)
	a.ToggleSessionOverview()
	tt := testpreview.NewTester(t, a.view, 1100, 760)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	tt.Key(ui.Ctrl|ui.Super, ui.KeyM)
	tt.Advance(300 * time.Millisecond)
	if a.sessionOverviewOpen() {
		t.Fatal("overview shortcut did not close the overlay")
	}
	tt.Key(ui.Ctrl|ui.Super, ui.KeyM)
	tt.Advance(300 * time.Millisecond)
	if !a.sessionOverviewOpen() {
		t.Fatal("overview shortcut did not reopen the overlay")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(300 * time.Millisecond)
	if a.sessionOverviewOpen() {
		t.Fatal("Escape did not close the overview")
	}
}

func TestSessionOverviewDesktopOnly(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	desktop := false
	a.wsCtrl().NavB.PlatformDesktopOverride = &desktop
	a.ToggleSessionOverview()
	if a.sessionOverviewOpen() {
		t.Fatal("overview opened on a non-desktop platform")
	}
}

func TestOverviewRefreshAfter(t *testing.T) {
	now := time.UnixMilli(10_000_000)
	started := now.Add(-30 * time.Second).UnixMilli()
	if got := overviewRefreshAfter(agentproto.Session{
		Status: "running", TurnStartedAt: &started,
	}, nil, now); got != time.Second {
		t.Fatalf("sub-minute running refresh = %v, want 1s", got)
	}

	started = now.Add(-2*time.Minute - 30*time.Second).UnixMilli()
	if got := overviewRefreshAfter(agentproto.Session{
		Status: "running", TurnStartedAt: &started,
	}, nil, now); got != 30*time.Second {
		t.Fatalf("running refresh at the next minute boundary = %v, want 30s", got)
	}

	if got := overviewRefreshAfter(agentproto.Session{Status: "idle"}, nil, now); got != 0 {
		t.Fatalf("idle refresh = %v, want none", got)
	}
	if got := overviewRefreshAfter(agentproto.Session{
		Status: "idle", BackgroundTaskCount: 1,
	}, nil, now); got != time.Minute {
		t.Fatalf("background refresh = %v, want 1m", got)
	}
	stalled := agentproto.Session{
		Status: "idle", BackgroundTaskCount: 1,
		BackgroundTaskStalledSinceMs: started,
	}
	if got := overviewRefreshAfter(stalled, nil, now); got != time.Minute {
		t.Fatalf("stalled refresh = %v, want 1m", got)
	}

	sv := &chat.SessionView{Items: []*chat.AgentRenderItem{{
		Kind: "command", Status: "running",
		StartedAtMs: now.Add(-10 * time.Second).UnixMilli(),
	}}}
	if got := overviewRefreshAfter(agentproto.Session{Status: "running"}, sv, now); got != time.Second {
		t.Fatalf("session-view running refresh = %v, want 1s", got)
	}
}

func TestSessionOverviewResponsiveAndDarkLayouts(t *testing.T) {
	a, _, _ := overviewTestApp(t)
	tx := a.msg()
	a.ToggleSessionOverview()
	tt := testpreview.NewTester(t, a.view, 1100, 760)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	saveSnapshot(t, tt, "session-overview-three-columns")

	tt.SetSize(680, 760)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	background, okBackground := tt.AccessByRole(ui.RoleButton, "Background Beta")
	running, okRunning := tt.AccessByRole(ui.RoleButton, "Running Alpha")
	waiting, okWaiting := tt.AccessByRole(ui.RoleButton, "Waiting Delta")
	if !okBackground || !okRunning || !okWaiting {
		t.Fatal("narrow overview did not render session cards")
	}
	if math.Abs(float64(running.Bounds.X-waiting.Bounds.X)) > 1 ||
		math.Abs(float64(background.Bounds.X-waiting.Bounds.X)) > 1 ||
		waiting.Bounds.Y >= running.Bounds.Y || running.Bounds.Y >= background.Bounds.Y {
		t.Fatalf("narrow overview was not a single column: running=%v waiting=%v",
			running.Bounds, waiting.Bounds)
	}
	if waiting.Bounds.W < 400 || waiting.Bounds.W > 480.5 || waiting.Bounds.H < 200 {
		t.Fatalf("narrow overview cards were too small: waiting=%v", waiting.Bounds)
	}
	for _, filter := range []overviewui.StatusFilter{
		overviewui.FilterAll,
		overviewui.FilterNeedsYou,
		overviewui.FilterStalled,
		overviewui.FilterFailed,
		overviewui.FilterInterrupted,
		overviewui.FilterUnread,
		overviewui.FilterWorking,
		overviewui.FilterBackground,
		overviewui.FilterIdle,
	} {
		label := tx.OverviewFilter() + ": " + filter.Label(tx)
		tab, ok := tt.AccessByRole(ui.RoleTab, label)
		if !ok {
			t.Fatalf("narrow overview lost status filter %q", label)
		}
		if tab.Bounds.X < 0 || tab.Bounds.Y < 0 ||
			tab.Bounds.X+tab.Bounds.W > 680 || tab.Bounds.Y+tab.Bounds.H > 760 {
			t.Fatalf("narrow overview clipped status filter %q: %v", label, tab.Bounds)
		}
	}
	saveSnapshot(t, tt, "session-overview-one-column")

	a.prefs.Interface.Scheme = 2
	tt.SetSize(1100, 760)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	saveSnapshot(t, tt, "session-overview-three-columns-dark")
}

func TestSessionOverviewFourColumnsAtWideWidth(t *testing.T) {
	a, _, _ := overviewTestApp(t)
	started := time.Now().Add(-time.Minute).UnixMilli()
	a.chatCtrl().State.Index.Sessions = append(a.chatCtrl().State.Index.Sessions, agentproto.Session{
		ID: "sess-review", ProjectID: "proj-kong", Title: "Review Epsilon",
		Status: "running", TurnStartedAt: &started, UpdatedAt: started + 4000,
	})
	sv := a.chatCtrl().State.EnsureSessionView("sess-review")
	sv.Status = "running"
	sv.ActiveTurnID = "turn-review"
	sv.Items = []*chat.AgentRenderItem{{
		ID: "r4", TurnID: "turn-review", Kind: "assistant",
		Text:   "Reviewing the final diff before handoff.",
		Status: "running", StartedAtMs: started + 100,
	}}
	a.ToggleSessionOverview()

	tt := testpreview.NewTester(t, a.view, 1440, 900)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	cards := make([]ui.AccessInfo, 0, 4)
	for _, title := range []string{"Waiting Delta", "Review Epsilon", "Running Alpha", "Background Beta"} {
		card, ok := tt.AccessByRole(ui.RoleButton, title)
		if !ok {
			t.Fatalf("missing four-column card %q", title)
		}
		cards = append(cards, card)
	}
	for i := 1; i < len(cards); i++ {
		if math.Abs(float64(cards[0].Bounds.Y-cards[i].Bounds.Y)) > 1 || cards[i].Bounds.X <= cards[i-1].Bounds.X {
			t.Fatalf("wide overview did not render four columns: %+v", cards)
		}
	}
	saveSnapshot(t, tt, "session-overview-four-columns")

	tt.SetSize(1280, 900)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	running, okRunning := tt.AccessByRole(ui.RoleButton, "Running Alpha")
	background, okBackground := tt.AccessByRole(ui.RoleButton, "Background Beta")
	if !okRunning || !okBackground || math.Abs(float64(running.Bounds.Y-background.Bounds.Y)) > 1 ||
		running.Bounds.W < 280 {
		t.Fatalf("four-column breakpoint is too cramped: running=%v background=%v",
			running.Bounds, background.Bounds)
	}
	saveSnapshot(t, tt, "session-overview-four-columns-1280")
}

func TestSessionOverviewRichWorkingStreams(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	started := time.Now().Add(-3 * time.Minute).UnixMilli()
	projects := []agentproto.Project{
		{ID: "proj-kong", Name: "Kong", RootPath: "/tmp/kong"},
		{ID: "proj-ctxora", Name: "Ctxora", RootPath: "/tmp/ctxora"},
		{ID: "proj-keel", Name: "Keel", RootPath: "/tmp/keel"},
		{ID: "proj-magpie", Name: "Magpie", RootPath: "/tmp/magpie"},
	}
	sessions := []agentproto.Session{
		{ID: "rich-auth", ProjectID: "proj-kong", Title: "Refactor auth flow", Status: "running", TurnStartedAt: &started, UpdatedAt: started + 1000},
		{ID: "rich-upload", ProjectID: "proj-ctxora", Title: "Fix upload race", Status: "running", TurnStartedAt: &started, UpdatedAt: started + 2000},
		{ID: "rich-release", ProjectID: "proj-keel", Title: "Review release", Status: "running", AwaitingInput: true, PendingCount: 1, TurnStartedAt: &started, UpdatedAt: started + 3000},
		{ID: "rich-index", ProjectID: "proj-magpie", Title: "Index media library", Status: "idle", BackgroundTaskCount: 1, UpdatedAt: started + 4000},
	}
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{Projects: projects, Sessions: sessions})

	fill := func(id, activeTurn string, items []*chat.AgentRenderItem) {
		sv := a.chatCtrl().State.EnsureSessionView(id)
		sv.ActiveTurnID = activeTurn
		sv.Items = items
		sv.ContentSeq++
	}
	fill("rich-auth", "auth-turn-2", []*chat.AgentRenderItem{
		{ID: "auth-u1", TurnID: "auth-turn-1", Kind: "user", Text: "Refactor the auth flow and keep the session cookie compatible.", Completed: true},
		{ID: "auth-t1", TurnID: "auth-turn-1", Kind: "thought", ThoughtSummary: "Tracing the current cookie write path and the refresh handoff.", Status: "completed", Completed: true},
		{ID: "auth-c1", TurnID: "auth-turn-1", Kind: "command", Command: `rg -n "session cookie" internal/auth`, Output: "internal/auth/session.go:42: setSessionCookie\ninternal/auth/refresh.go:18: rotateSession", Status: "completed", Completed: true},
		{ID: "auth-a1", TurnID: "auth-turn-1", Kind: "assistant", Text: "I found the write path in `session.go`. I will split cookie encoding from request handling so refresh reuses the same encoder.", Status: "completed", Completed: true},
		{ID: "auth-u2", TurnID: "auth-turn-2", Kind: "user", Text: "Also add a regression test for refresh.", Completed: true},
		{ID: "auth-c2", TurnID: "auth-turn-2", Kind: "command", Command: "go test ./internal/auth -run TestSessionRefresh", Output: "ok  \tkong/internal/auth\t0.42s", Status: "completed", Completed: true},
		{ID: "auth-a2", TurnID: "auth-turn-2", Kind: "assistant", Text: "Done. The refresh path now reuses the same encoder, and the new test covers a rotated token.\n\n- Cookie format stays compatible\n- Refresh reuses `encodeSession`\n- Regression test covers rotation", Status: "completed", Completed: true},
	})
	fill("rich-upload", "upload-turn-2", []*chat.AgentRenderItem{
		{ID: "up-u1", TurnID: "upload-turn-1", Kind: "user", Text: "The upload panel sometimes drops the last chunk.", Completed: true},
		{ID: "up-t1", TurnID: "upload-turn-1", Kind: "thought", ThoughtSummary: "Checking whether the writer closes before the final flush.", Status: "completed", Completed: true},
		{ID: "up-c1", TurnID: "upload-turn-1", Kind: "command", Command: "go test ./internal/upload -race -count=20", Output: "WARNING: DATA RACE\nWrite at 0x00c0001 by goroutine 42:\n  kong/internal/upload.(*Writer).Close()\nRead at 0x00c0001 by goroutine 37:\n  kong/internal/upload.(*Reader).Read()", Status: "completed", Completed: true},
		{ID: "up-a1", TurnID: "upload-turn-1", Kind: "assistant", Text: "The race is in the close path: the reader can observe the closed flag before the final flush. I will move the flush under the same lock.", Status: "completed", Completed: true},
		{ID: "up-u2", TurnID: "upload-turn-2", Kind: "user", Text: "Run the race test again after the fix.", Completed: true},
		{ID: "up-c2", TurnID: "upload-turn-2", Kind: "command", Command: "go test ./internal/upload -race -count=20", Output: "ok  \tkong/internal/upload\t8.91s", Status: "running", StartedAtMs: started + 2200},
	})
	fill("rich-release", "release-turn-1", []*chat.AgentRenderItem{
		{ID: "rel-u1", TurnID: "release-turn-1", Kind: "user", Text: "Review the release diff before I publish.", Completed: true},
		{ID: "rel-c1", TurnID: "release-turn-1", Kind: "command", Command: "git diff --stat", Output: " internal/kongd/pairing.go   | 42 +++++++---\n internal/ui/overview/view.go | 96 ++++++++++++++----\n 2 files changed, 104 insertions(+), 34 deletions(-)", Status: "completed", Completed: true},
		{ID: "rel-a1", TurnID: "release-turn-1", Kind: "assistant", Text: "The diff is clean. One migration is missing a rollback note. I need your approval before I change it.", Status: "completed", Completed: true},
	})
	fill("rich-index", "index-turn-1", []*chat.AgentRenderItem{
		{ID: "idx-u1", TurnID: "index-turn-1", Kind: "user", Text: "Index the new DJI clips in the background.", Completed: true},
		{ID: "idx-c1", TurnID: "index-turn-1", Kind: "command", Command: "dji-index scan ~/Movies/DJI", Output: "queued 48 clips\nthumbnail worker started", Status: "completed", Completed: true},
		{ID: "idx-t1", TurnID: "index-turn-1", Kind: "thought", ThoughtSummary: "The scan is running in the background; I will report when the thumbnails finish.", Status: "running", StartedAtMs: started + 2600},
		{ID: "idx-a1", TurnID: "index-turn-1", Kind: "assistant", Text: "Indexing is running in the background. 48 clips are queued, and this session will update when thumbnails finish.", Status: "running", StartedAtMs: started + 2700},
	})
	a.ToggleSessionOverview()

	tt := testpreview.NewTester(t, a.view, 1440, 1000)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	saveSnapshot(t, tt, "session-overview-rich-streams")

	a.prefs.Interface.Scheme = 2
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	saveSnapshot(t, tt, "session-overview-rich-streams-dark")
}

func TestSessionOverviewMenuItemTracksBindingAndCheckedState(t *testing.T) {
	a, _, _ := overviewTestApp(t)
	menu := a.applicationMenu()
	item := menu.ItemByID("session-overview")
	if item == nil {
		t.Fatal("application menu is missing the session overview item")
	}

	a.prefs.Shortcuts.Set("session.overview", "alt+shift+o")
	a.shortcuts().SyncMenu()
	if item.Accelerator != "Alt+Shift+O" {
		t.Fatalf("overview menu accelerator = %q, want Alt+Shift+O", item.Accelerator)
	}

	a.prefs.Shortcuts.Set("session.overview", "")
	menu = a.applicationMenu()
	item = menu.ItemByID("session-overview")
	if item == nil || item.Accelerator != "" {
		t.Fatalf("unbound overview menu item = %+v", item)
	}
	a.ToggleSessionOverview()
	if !item.IsChecked() {
		t.Fatal("open overview did not check its menu item")
	}
	a.ToggleSessionOverview()
	if item.IsChecked() {
		t.Fatal("closed overview left its menu item checked")
	}
}

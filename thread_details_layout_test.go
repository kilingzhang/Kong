package main

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	chat "kong/internal/ui/chat"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	threaddetails "kong/internal/ui/threaddetails"
)

func TestResolveThreadDetailsCardLayoutMatchesT3Code(t *testing.T) {
	// With Kong's 16px lane padding, 640px minChatWidth, 32px clearance, 280px card, 12px gap:
	// minimum inline pane width = 640 + 16 + 32 + 280 + 12 = 980px.
	for _, w := range []float32{0, 420, 760, 800, 900, 979} {
		if _, ok := threaddetails.ResolveCardLayout(w, 800, threaddetails.ChatLanePadding, threaddetails.MinChatWidth, 0); ok {
			t.Fatalf("paneW=%.0f should fall back to popover mode, not inline", w)
		}
	}
	for _, w := range []float32{980, 1072, 1152, 1440, 1800} {
		pl, ok := threaddetails.ResolveCardLayout(w, 800, threaddetails.ChatLanePadding, threaddetails.MinChatWidth, 0)
		if !ok {
			t.Fatalf("paneW=%.0f should allow inline mode", w)
		}
		if pl.Width != threaddetails.CardWidth || pl.Right != threaddetails.CardGap || pl.X != w-threaddetails.CardWidth-threaddetails.CardGap {
			t.Fatalf("paneW=%.0f unexpected placement: %+v", w, pl)
		}
		if pl.Y != threaddetails.CardGap || pl.Height != 800-threaddetails.CardGap*2 {
			t.Fatalf("paneW=%.0f unexpected vertical placement: %+v", w, pl)
		}
	}

	// Short viewport below 160px card height falls back to popover.
	if _, ok := threaddetails.ResolveCardLayout(1200, 180, threaddetails.ChatLanePadding, threaddetails.MinChatWidth, 0); ok {
		t.Fatal("expected short pane (height 180 -> card height 156 < 160) to fall back to popover")
	}
}

func TestResolveChatCanvasLayoutClearsInlineDetailsCardAcrossWidths(t *testing.T) {
	const maxChatW = float32(840)
	var prevLeft float32
	hasPrev := false
	for w := 980; w <= 2000; w++ {
		wf := float32(w)
		card, ok := threaddetails.ResolveCardLayout(wf, 900, threaddetails.ChatLanePadding, threaddetails.MinChatWidth, 0)
		if !ok {
			t.Fatalf("width=%d should fit inline card", w)
		}
		lane := threaddetails.ResolveChatCanvasLayout(wf, threaddetails.ChatLanePadding, maxChatW, &card)
		if lane.Left < threaddetails.ChatLanePadding-0.01 {
			t.Fatalf("width=%d left=%.2f < padding", w, lane.Left)
		}
		if lane.Width < threaddetails.MinChatWidth-0.01 {
			t.Fatalf("width=%d chat width=%.2f < minChatWidth", w, lane.Width)
		}
		if gap := card.X - (lane.Left + lane.Width); gap < threaddetails.CardClearance-0.01 {
			t.Fatalf("width=%d chat right=%.2f crowds card left=%.2f (gap=%.2f < %.2f)", w, lane.Left+lane.Width, card.X, gap, threaddetails.CardClearance)
		}
		if hasPrev && math.Abs(float64(lane.Left-prevLeft)) > 1.01 {
			t.Fatalf("width=%d chat left jumped from %.2f to %.2f", w, prevLeft, lane.Left)
		}
		prevLeft = lane.Left
		hasPrev = true
	}

	// Ultra-wide canvas keeps chat centered with zero right inset when it already clears the card.
	wideCard, _ := threaddetails.ResolveCardLayout(2000, 900, threaddetails.ChatLanePadding, threaddetails.MinChatWidth, 0)
	wideLane := threaddetails.ResolveChatCanvasLayout(2000, threaddetails.ChatLanePadding, maxChatW, &wideCard)
	if wideLane.InsetEnd != 0 || math.Abs(float64(wideLane.Left-(2000-maxChatW)/2)) > 0.01 {
		t.Fatalf("expected centered chat on ultra-wide canvas, got %+v", wideLane)
	}
}

func TestResolveThreadDetailsCardDensity(t *testing.T) {
	if got := threaddetails.ResolveCardDensity(400, 320, 180); got != threaddetails.DensityFull {
		t.Fatalf("got %q, want full", got)
	}
	if got := threaddetails.ResolveCardDensity(260, 320, 180); got != threaddetails.DensityCompact {
		t.Fatalf("got %q, want compact", got)
	}
	if got := threaddetails.ResolveCardDensity(160, 320, 180); got != threaddetails.DensityEssential {
		t.Fatalf("got %q, want essential", got)
	}
}

func TestThreadDetailsServicesFollowTheServersSwitch(t *testing.T) {
	a := newApp()
	defer a.term.Shutdown()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.ThreadDetailsOpen = true

	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	gw := a.setTestAgentService(svc)
	service := agentproto.SessionService{
		ID: "svc-1", Name: "web", Command: "npm run dev", Port: 3000, State: agentproto.SessionServiceRunning,
	}
	gw.Handle("agent.services.list", func(context.Context, string, json.RawMessage) (any, error) {
		return kongrpc.SessionServicesListOutput{Services: []agentproto.SessionService{service}}, nil
	})
	gw.Handle("agent.services.logs", func(context.Context, string, json.RawMessage) (any, error) {
		return kongrpc.SessionServiceLogsOutput{Log: "ready on 3000\n"}, nil
	})
	gw.Handle("agent.services.stop", func(context.Context, string, json.RawMessage) (any, error) {
		stopped := service
		stopped.State = agentproto.SessionServiceStopped
		return kongrpc.SessionServiceStopOutput{Service: stopped}, nil
	})
	proj, _, err := svc.AddProject("demo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := svc.CreateSession(proj.ID, "Services Test", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for i := range snap.Sessions {
		if snap.Sessions[i].ID == sess.ID {
			snap.Sessions[i].ActiveServiceCount = 1
			snap.Sessions[i].PinnedByService = true
		}
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	for _, id := range []string{
		"runContext", "openIn", "scripts", "branch", "gitActions", "diff", "tasks", "servers",
		"automations", "lineage", "sideChats", "usageLimits", "contextWindow",
	} {
		a.gwMgr().SetThreadDetailsItemVisible(id, false)
	}

	tt := testpreview.NewTester(t, a.view, 1360, 840)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Frame()
	tt.Frame()

	tx := a.msg()
	waitText := func(want string) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if tt.HasText(want) {
				return
			}
			tt.Frame()
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %q, texts=%v", want, tt.Texts())
	}
	for _, banned := range []string{tx.TdItemServers(), fmt.Sprintf("%s · 1", tx.TdItemServers()), tx.TdServicePinnedTitle(), "web"} {
		if tt.HasText(banned) {
			t.Fatalf("Servers are off, but the card shows %q, texts=%v", banned, tt.Texts())
		}
	}
	if got := gw.CallCount("agent.services.list"); got != 0 {
		t.Fatalf("Servers are off, but the services were asked for %d times", got)
	}

	a.gwMgr().SetThreadDetailsItemVisible("servers", true)
	waitText(tx.TdItemServers())
	if !tt.HasText(tx.TdServicePinnedTitle()) || !tt.HasText(tx.TdServicePinnedBody()) {
		t.Fatalf("expected pinned service notice, texts=%v", tt.Texts())
	}
	waitText("web")
	if !tt.HasText(":3000 · npm run dev") || !tt.HasText(tx.TdServiceStateRunning()) {
		t.Fatalf("expected service row details, texts=%v", tt.Texts())
	}
	saveWorkspaceSnapshot(t, tt, "td-services")
	click(t, tt, tx.TdServiceLogs())
	waitText("ready on 3000")
	click(t, tt, tx.TdServiceStop())
	deadline := time.Now().Add(2 * time.Second)
	for gw.CallCount("agent.services.stop") != 1 && time.Now().Before(deadline) {
		tt.Frame()
		time.Sleep(10 * time.Millisecond)
	}
	if got := gw.CallCount("agent.services.stop"); got != 1 {
		t.Fatalf("stop RPC calls = %d, want 1", got)
	}
}

func TestThreadDetailsServersAreTheOnesOfTheChat(t *testing.T) {
	a := newApp()
	defer a.term.Shutdown()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.ThreadDetailsOpen = true

	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	gw := a.setTestAgentService(svc)
	proj, _, err := svc.AddProject("demo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := svc.CreateSession(proj.ID, "Servers Test", "", "")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var stopped kongrpc.WorkspacePortStopInput
	gw.Handle("workspace.ports.list", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		var in kongrpc.WorkspacePortsListInput
		if err := json.Unmarshal(raw, &in); err != nil || in.SessionID != sess.ID || in.RootPath == "" {
			return nil, fmt.Errorf("asked for the servers of %+v", in)
		}
		ports := []kongrpc.WorkspacePortEntry{
			{PID: 11, Port: 5173, Command: "node", SessionID: sess.ID},
			{PID: 12, Port: 8765, Command: "Python", SessionID: sess.ID, ServiceID: "svc-1"},
		}
		if stopped.PID == 11 {
			ports = ports[1:]
		}
		return kongrpc.WorkspacePortsListOutput{Ports: ports}, nil
	})
	gw.Handle("agent.services.list", func(context.Context, string, json.RawMessage) (any, error) {
		return kongrpc.SessionServicesListOutput{Services: []agentproto.SessionService{{
			ID: "svc-1", Name: "docs", Command: "python -m http.server 8765", Port: 8765, State: agentproto.SessionServiceRunning,
		}}}, nil
	})
	gw.Handle("workspace.ports.stop", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		return map[string]any{"stopped": true}, json.Unmarshal(raw, &stopped)
	})
	for i := range snap.Sessions {
		if snap.Sessions[i].ID == sess.ID {
			snap.Sessions[i].ActiveServiceCount = 1
		}
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	tt := testpreview.NewTester(t, a.view, 1360, 840)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	wait := func(what string, cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(2 * time.Second); !cond(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s, texts=%v", what, tt.Texts())
			}
			tt.Frame()
		}
	}
	tt.Frame()
	tt.Frame()
	saveWorkspaceSnapshot(t, tt, "td-defaults")
	device := (&threadDetailsHost{a: a}).LocalDeviceLabel()
	if !tt.HasText(device) {
		t.Fatalf("the card does not name the computer %q, texts=%v", device, tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, device); ok {
		t.Fatal("the computer is a button, but there is nothing to choose")
	}
	if got := gw.CallCount("workspace.ports.list"); got != 0 {
		t.Fatalf("Servers are off by default, but were asked for %d times", got)
	}

	a.gwMgr().SetThreadDetailsItemVisible("servers", true)
	wait("the server", func() bool { return tt.HasText(":5173 · node") })
	wait("the service", func() bool { return tt.HasText(":8765 · python -m http.server 8765") })
	if tt.HasText(":8765 · Python") {
		t.Fatal("a managed service is listed a second time")
	}
	saveWorkspaceSnapshot(t, tt, "td-servers")
	click(t, tt, a.msg().TdServerStop())
	wait("the stopped server to leave", func() bool { return !tt.HasText(":5173 · node") })
	mu.Lock()
	defer mu.Unlock()
	if stopped.PID != 11 || stopped.SessionID != sess.ID {
		t.Fatalf("stopped %+v", stopped)
	}
}

func TestRawSessionServiceEntityID(t *testing.T) {
	cases := map[string]string{
		"":                 "",
		"sess-1":           "sess-1",
		"@remote-1/sess-1": "sess-1",
	}
	for input, want := range cases {
		if got := rawSessionServiceEntityID(input); got != want {
			t.Fatalf("rawSessionServiceEntityID(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestDesktopChatGuttersOnResize(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a, _, _, _, blk, sv := newMobileAdaptiveTestApp(t, true)
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.ThreadDetailsOpen = false
	a.prefs.Interface.ContentMaxWidth = 840
	exitCode := int32(1)
	sv.Items[0].Text = "Check why the preview build failed."
	sv.Items[1].Command = "pnpm --filter web exec vite build --config config/preview.ts --mode preview --outDir build/preview --emptyOutDir"
	sv.Items[1].ExitCode = &exitCode
	sv.Items[1].Status = "failed"
	sv.Items[1].Output = "Missing config/preview.ts"
	sv.Items[2].Text = "The preview build is missing its configuration file."
	delete(sv.Disclosures.ExpandedTools, sv.Items[1].ID)
	sv.RebuildItemIndexes()
	sv.ContentSeq++

	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	var window *ui.Context
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		window = c
		a.view(c)
	}, 1360, 720)
	tt.SetPreferences(ui.Preferences{Pointer: ui.PointerFine, ReduceMotion: true})
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Frame()
	column, input := pv.MdLayout.ChatColHandle.Bounds(window), pv.CompFocus.ComposerHandle.Bounds(window)
	if column.W != 840 || input.W <= 0 {
		t.Fatalf("wide window reading column and input: %+v, %+v", column, input)
	}
	inputInset := input.X - column.X
	for _, width := range []int{1080, 800} {
		tt.SetSize(width, 720)
		tt.Frame()
		pane := blk.LeafHandle.Bounds(window)
		column, input := pv.MdLayout.ChatColHandle.Bounds(window), pv.CompFocus.ComposerHandle.Bounds(window)
		left, right := column.X-pane.X, pane.X+pane.W-column.X-column.W
		want := min(float32(34), pane.W*0.05)
		if math.Abs(float64(left-want)) > 1 || math.Abs(float64(right-want)) > 1 {
			t.Errorf("window %d, pane %.1f: left/right gutters %.1f/%.1f, want %.1f", width, pane.W, left, right, want)
		}
		if math.Abs(float64(input.X-column.X-inputInset)) > 1 || math.Abs(float64(column.X+column.W-input.X-input.W-inputInset)) > 1 {
			t.Errorf("window %d: composer input %+v no longer aligns with column %+v (inside padding %.1f)", width, input, column, inputInset)
		}
		saveWorkspaceSnapshot(t, tt, fmt.Sprintf("chat-gutters-%d", width))
	}
}

func TestThreadDetailsFloatNeverOccludesComposerAndCollapsesPreviousSubagents(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("ZDOTDIR", t.TempDir())
	repoDir, _ := setupWorkspaceTestGitRepo(t)

	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	proj, _, err := svc.AddProject("Utility-X", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	parent, snap, err := svc.CreateSession(proj.ID, "Deploy & Release", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}

	// Add 1 active subagent + 18 finished subagents (mix of failed/completed/interrupted),
	// reproducing the exact crowded ThreadDetails scenario from production.
	sessions := append([]agentproto.Session(nil), snap.Sessions...)
	sessions = append(sessions, agentproto.Session{
		ID:        "ses_sub_active_0",
		ProjectID: proj.ID,
		Title:     "Live Verifier",
		Lineage:   agentproto.SessionLineage{Kind: agentproto.LineageKindSubagent, ParentSessionID: parent.ID},
		ProviderSubagent: &agentproto.ProviderSubagentMeta{
			Origin:    agentproto.SubagentOriginAppOwned,
			AgentPath: "/root/Live Verifier",
			Status:    agentproto.SubagentStatusRunning,
		},
	})
	statuses := []string{agentproto.SubagentStatusFailed, agentproto.SubagentStatusCompleted, agentproto.SubagentStatusInterrupted}
	for i := 1; i <= 18; i++ {
		sessions = append(sessions, agentproto.Session{
			ID:        fmt.Sprintf("ses_sub_prev_%02d", i),
			ProjectID: proj.ID,
			Title:     fmt.Sprintf("Review Agent %02d", i),
			Lineage:   agentproto.SessionLineage{Kind: agentproto.LineageKindSubagent, ParentSessionID: parent.ID},
			ProviderSubagent: &agentproto.ProviderSubagentMeta{
				Origin:    agentproto.SubagentOriginAppOwned,
				AgentPath: fmt.Sprintf("/root/Review Agent %02d", i),
				Status:    statuses[(i-1)%len(statuses)],
			},
		})
	}
	snap.Sessions = sessions

	a := newApp()
	defer a.term.Shutdown()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.ThreadDetailsOpen = true
	a.setTestAgentService(svc)
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().State.SidebarSearch.SelectedProjectID = proj.ID

	sv := a.chatCtrl().State.EnsureSessionView(parent.ID)
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Text: "Deploy cluster update"},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Text: "Done deploying cluster update."},
	}

	// 1. Wide window (1360x840 -> chat pane ~1072px >= 980px):
	//    Inline card opens AND shifts composer left so composer and card have >= 32px clearance!
	tt := testpreview.NewTester(t, a.view, 1360, 840)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	a.chatCtrl().BindActivePaneToSession(parent.ID)
	tt.Frame()
	tt.Frame()

	tx := a.msg()
	if !tt.HasText("Live Verifier") {
		t.Fatal("expected active subagent to stay visible in Lineage")
	}
	if !tt.HasText(tx.TdLineagePreviousAgents()) {
		t.Fatal("expected finished subagents to group under Previous agents disclosure")
	}
	if tt.HasText("Review Agent 01") {
		t.Fatal("expected Previous agents to start collapsed by default (T3 Code parity)")
	}
	if !tt.HasText(tx.TdLineageFailedCount(6)) {
		t.Fatalf("expected failed count badge %q on collapsed Previous agents row", tx.TdLineageFailedCount(6))
	}

	// Verify composer input and inline details card do NOT overlap horizontally!
	composerField, ok := tt.AccessByRole(ui.RoleTextField, tx.AgentComposerPlaceholder())
	if !ok {
		t.Fatal("missing composer text field")
	}
	prevToggle, ok := tt.AccessByRole(ui.RoleButton, tx.TdLineagePreviousAgents())
	if !ok {
		t.Fatal("missing Previous agents toggle button")
	}
	if composerField.Bounds.X+composerField.Bounds.W > prevToggle.Bounds.X-16 {
		t.Fatalf("composer overlaps inline ThreadDetailsCard: composer=%+v cardRow=%+v", composerField.Bounds, prevToggle.Bounds)
	}
	saveWorkspaceSnapshot(t, tt, "td-float-01-wide-inline-collapsed")

	// Expand Previous agents -> shows first 6 rows + "Show 12 more" pagination button (T3 Code parity).
	click(t, tt, tx.TdLineagePreviousAgents())
	tt.Frame()
	if !tt.HasText("Review Agent 01") || !tt.HasText("Review Agent 06") {
		t.Fatal("expected first 6 previous agents after expanding")
	}
	if tt.HasText("Review Agent 07") {
		t.Fatal("expected previous agents to paginate at 6 initially")
	}
	showMoreLabel := tx.TdLineageShowMore(12)
	if !tt.HasText(showMoreLabel) {
		t.Fatalf("expected pagination button %q", showMoreLabel)
	}
	saveWorkspaceSnapshot(t, tt, "td-float-02-wide-inline-expanded-6")
	click(t, tt, showMoreLabel)
	tt.Frame()
	if !tt.HasText("Review Agent 18") {
		t.Fatal("expected clicking Show 12 more to reveal remaining previous agents")
	}

	// 2. Narrow window (1080x840 -> chat pane ~792px < 980px, matching user's screenshot):
	//    Inline card must NOT overlap composer; it falls back to popover mode!
	tt.SetSize(1080, 840)
	tt.Frame()
	tt.Frame()
	if tt.HasText("Live Verifier") {
		t.Fatal("expected inline ThreadDetailsCard to hide automatically on narrow pane (< 980px)")
	}

	// Clicking [=] opens the popover cleanly in narrow mode, and widening back to inline clears popoverOpen.
	click(t, tt, tx.WorkspaceMenuTooltip())
	tt.Frame()
	if !tt.HasText("Live Verifier") || !tt.HasText(tx.TdLineagePreviousAgents()) {
		t.Fatal("expected clicking Toggle thread details on narrow pane to open popover with Lineage")
	}
	saveWorkspaceSnapshot(t, tt, "td-float-03-narrow-popover-over-composer")
	tt.SetSize(1360, 840)
	tt.Frame()
	tt.Frame()
	// Returning to narrow width must NOT reopen the popover unasked (T3 Code ThreadDetailsCard invariant).
	tt.SetSize(1080, 840)
	tt.Frame()
	tt.Frame()
	if tt.HasText("Live Verifier") {
		t.Fatal("expected popover flag to stay closed after returning from inline mode to narrow mode")
	}
}

func TestThreadDetailsMobilePhoneSheetAndIPadKeyboardAdaptation(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("ZDOTDIR", t.TempDir())
	repoDir, _ := setupWorkspaceTestGitRepo(t)

	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	proj, _, err := svc.AddProject("KongMobile", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	parent, snap, err := svc.CreateSession(proj.ID, "Mobile Thread Details", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	sessions := append([]agentproto.Session(nil), snap.Sessions...)
	sessions = append(sessions, agentproto.Session{
		ID:        "ses_mob_active",
		ProjectID: proj.ID,
		Title:     "Mobile Verifier",
		Lineage:   agentproto.SessionLineage{Kind: agentproto.LineageKindSubagent, ParentSessionID: parent.ID},
		ProviderSubagent: &agentproto.ProviderSubagentMeta{
			Origin:    agentproto.SubagentOriginAppOwned,
			AgentPath: "/root/Mobile Verifier",
			Status:    agentproto.SubagentStatusRunning,
		},
	})
	for i := 1; i <= 10; i++ {
		st := agentproto.SubagentStatusCompleted
		if i%2 == 1 {
			st = agentproto.SubagentStatusFailed
		}
		sessions = append(sessions, agentproto.Session{
			ID:        fmt.Sprintf("ses_mob_prev_%02d", i),
			ProjectID: proj.ID,
			Title:     fmt.Sprintf("Past Check %02d", i),
			Lineage:   agentproto.SessionLineage{Kind: agentproto.LineageKindSubagent, ParentSessionID: parent.ID},
			ProviderSubagent: &agentproto.ProviderSubagentMeta{
				Origin:    agentproto.SubagentOriginAppOwned,
				AgentPath: fmt.Sprintf("/root/Past Check %02d", i),
				Status:    st,
			},
		})
	}
	snap.Sessions = sessions

	a := newApp()
	defer a.term.Shutdown()
	desktopFalse := false
	a.wsCtrl().NavB.PlatformDesktopOverride = &desktopFalse
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.ThreadDetailsOpen = true
	a.setTestAgentService(svc)
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().State.SidebarSearch.SelectedProjectID = proj.ID

	sv := a.chatCtrl().State.EnsureSessionView(parent.ID)
	sv.Items = []*chat.AgentRenderItem{
		{ID: "m-u1", TurnID: "m-t1", Kind: "user", Text: "Ship mobile build"},
		{ID: "m-a1", TurnID: "m-t1", Kind: "assistant", Text: "Ready for verification."},
	}

	phonePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.view, 390, 844, ui.TesterOptions{Preferences: phonePrefs, Dark: false})
	tt.SetInsets(59, 0, 34, 0)
	a.chatCtrl().BindActivePaneToSession(parent.ID)
	tt.Frame()
	tt.Frame()

	tx := a.msg()
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	chatBlk := a.chatCtrl().PrimaryChatBlockInWindow(win)
	_ = a.chatCtrl().State.EnsurePaneView(chatBlk.ID)

	// 1. iPhone (390x844): inline card MUST NOT render even though ThreadDetailsOpen=true.
	if !a.wsCtrl().NavA.PhoneWorkspace || !a.wsCtrl().NavA.CompactWorkspace {
		t.Fatalf("expected phone compact mode on 390x844, got phone=%v compact=%v", a.wsCtrl().NavA.PhoneWorkspace, a.wsCtrl().NavA.CompactWorkspace)
	}
	if tt.HasText("Mobile Verifier") {
		t.Fatal("inline ThreadDetailsCard must never render on iPhone")
	}

	// Open ThreadDetails bottom sheet on iPhone.
	a.threadDetails().OpenWorkspacePopover(nil, chatBlk.ID, "")
	tt.Frame()
	tt.Frame()
	td := a.paneTD(chatBlk.ID, true)
	if !td.wsGitA.WorkspacePopoverOpen {
		t.Fatal("expected WorkspacePopoverOpen=true on iPhone")
	}
	if !tt.HasText("Mobile Verifier") || !tt.HasText(tx.TdLineagePreviousAgents()) {
		t.Fatal("expected ThreadDetails bottom sheet to show active subagent and collapsed Previous agents")
	}
	if tt.HasText("Past Check 01") {
		t.Fatal("expected Previous agents collapsed by default inside mobile bottom sheet")
	}

	// Verify Apple HIG >= 44pt touch targets on mobile sheet controls.
	for _, label := range []string{
		tx.TdShowInThreadDetails(),
		tx.LayoutClosePane(),
		tx.TdLineagePreviousAgents(),
		"Mobile Verifier",
	} {
		info, ok := tt.AccessByRole(ui.RoleButton, label)
		if !ok {
			t.Fatalf("missing mobile sheet button %q", label)
		}
		if info.Bounds.H < kit.MinTouchTarget {
			t.Fatalf("mobile sheet button %q height=%.1f < %dpt minimum touch target", label, info.Bounds.H, kit.MinTouchTarget)
		}
	}
	renderDir := os.Getenv("KONG_RENDER_DIR")
	savePhoneSnapshotPNG(t, renderDir, "td-mobile-01-iphone-sheet", tt)

	// Expand Previous agents inside mobile sheet -> shows first 6 + Show 4 more.
	prevBtn, _ := tt.AccessByRole(ui.RoleButton, tx.TdLineagePreviousAgents())
	tt.ClickAt(prevBtn.Bounds.X+prevBtn.Bounds.W/2, prevBtn.Bounds.Y+prevBtn.Bounds.H/2)
	tt.Frame()
	if !tt.HasText("Past Check 01") || !tt.HasText("Past Check 06") || tt.HasText("Past Check 07") {
		t.Fatal("expected mobile sheet Previous agents to paginate at 6 items")
	}
	if !tt.HasText(tx.TdLineageShowMore(4)) {
		t.Fatalf("expected %q button in mobile sheet", tx.TdLineageShowMore(4))
	}
	savePhoneSnapshotPNG(t, renderDir, "td-mobile-02-iphone-sheet-expanded", tt)

	// Tapping Commit & push inside the mobile sheet MUST dismiss the sheet AND open the Commit modal
	// even though a.compactWorkspace == true!
	commitBtn, ok := tt.AccessByRole(ui.RoleButton, tx.WorkspaceGitActionCommitPush())
	if !ok {
		t.Fatal("missing Commit & push button in mobile bottom sheet")
	}
	if commitBtn.Bounds.H < kit.MinTouchTarget {
		t.Fatalf("Commit & push split button height=%.1f < %dpt on mobile", commitBtn.Bounds.H, kit.MinTouchTarget)
	}
	tt.ClickAt(commitBtn.Bounds.X+commitBtn.Bounds.W/2, commitBtn.Bounds.Y+commitBtn.Bounds.H/2)
	tt.Frame()
	if td.wsGitA.WorkspacePopoverOpen {
		t.Fatal("expected opening Commit modal from mobile sheet to dismiss the sheet")
	}
	if !td.tdLayout.CommitDialogOpen || !tt.HasText(tx.TdCommitDialogTitle()) {
		t.Fatal("expected Commit modal to render on mobile compactWorkspace")
	}
	td.tdLayout.CommitDialogOpen = false
	tt.Frame()

	// Tapping a subagent row inside the mobile sheet dismisses the sheet and opens the subagent pane.
	a.threadDetails().OpenWorkspacePopover(nil, chatBlk.ID, "")
	tt.Frame()
	subBtn, ok := tt.AccessByRole(ui.RoleButton, "Mobile Verifier")
	if !ok {
		t.Fatal("missing Mobile Verifier button in reopened mobile sheet")
	}
	tt.ClickAt(subBtn.Bounds.X+subBtn.Bounds.W/2, subBtn.Bounds.Y+subBtn.Bounds.H/2)
	tt.Frame()
	if td.wsGitA.WorkspacePopoverOpen {
		t.Fatal("expected tapping subagent row in mobile sheet to dismiss sheet")
	}
	compID := a.companion().FindCompanionSplitInWindow(win.ID, chatBlk.ID, parent.ID)
	if comp := wl.Blocks[compID]; comp == nil || comp.SessionID != "ses_mob_active" {
		t.Fatalf("expected subagent companion pane to open on mobile, got %+v", comp)
	}
	a.companion().CloseSideChatPaneBlock(compID)
	tt.Frame()

	// 2. iPad Pro Landscape (1366x1024, SafeTop=24, SafeBottom=20):
	//    Sidebar (288) leaves 1078pt >= 980pt -> inline card renders side-by-side with >=32pt clearance,
	//    and automatically yields when the software keyboard opens (SafeBottom=360)!
	tt.SetSize(1366, 1024)
	tt.SetInsets(24, 0, 20, 0)
	tt.Frame()
	tt.Frame()
	if a.wsCtrl().NavA.CompactWorkspace {
		t.Fatal("expected 1366x1024 iPad Pro landscape to use expanded workspace")
	}
	if !tt.HasText("Mobile Verifier") {
		t.Fatal("expected inline ThreadDetailsCard on 1366x1024 iPad Pro landscape when keyboard is closed")
	}
	composerField, ok := tt.AccessByRole(ui.RoleTextField, tx.AgentComposerPlaceholder())
	if !ok {
		t.Fatal("missing composer on iPad landscape")
	}
	prevInline, ok := tt.AccessByRole(ui.RoleButton, tx.TdLineagePreviousAgents())
	if !ok {
		t.Fatal("missing Previous agents button on iPad inline card")
	}
	if composerField.Bounds.X+composerField.Bounds.W > prevInline.Bounds.X-16 {
		t.Fatalf("iPad docked composer overlaps inline card: composer=%+v card=%+v", composerField.Bounds, prevInline.Bounds)
	}
	if prevInline.Bounds.H < kit.MinTouchTarget {
		t.Fatalf("expected >=44pt touch row on iPad inline card, got %.1f", prevInline.Bounds.H)
	}

	// Open iPad software keyboard (IME height = 360pt) -> inline card yields cleanly!
	tt.SetInsets(24, 0, 360, 0)
	tt.Frame()
	tt.Frame()
	if !a.viewport.KeyboardOpen {
		t.Fatal("expected KeyboardOpen=true with 360pt bottom inset")
	}
	if tt.HasText("Mobile Verifier") {
		t.Fatal("expected inline ThreadDetailsCard to yield while iPad software keyboard is open")
	}
	savePhoneSnapshotPNG(t, renderDir, "td-mobile-03-ipad-keyboard-yield", tt)

	// Dismiss keyboard -> inline card returns automatically!
	tt.SetInsets(24, 0, 20, 0)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("Mobile Verifier") {
		t.Fatal("expected inline ThreadDetailsCard to restore once iPad keyboard dismisses")
	}
}

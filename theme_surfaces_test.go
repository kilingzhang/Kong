package main

import (
	chat "kong/internal/ui/chat"
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func TestThemeSurfacesThemeAndClassicDefaults(t *testing.T) {
	a := newApp()
	if a.prefs.Interface.Scheme != 0 {
		t.Fatalf("expected default Scheme=0 (follow system), got %d", a.prefs.Interface.Scheme)
	}
	if a.prefs.Interface.Material != 1 || a.material != 1 {
		t.Fatalf("expected default Classic material=1, got pref=%d app=%d", a.prefs.Interface.Material, a.material)
	}

	h := newAgentTestHarness(t, nil)
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	tt := newTester(t, a)
	tt.SetDark(true)
	tt.SetVibrancy(false)
	tt.Frame()

	// Minimalist titlebar: only sidebar toggle button, zero Back/Forward buttons.
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().NavBack()); ok {
		t.Fatal("expected minimalist titlebar without NavBack button")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().NavForward()); ok {
		t.Fatal("expected minimalist titlebar without NavForward button")
	}

	// Default Obsidian Dusk canvas (#10131e) and Starlight Mist canvas (#f6f7fb).
	paneRect, hasPane := tt.Find(a.msg().ContentPaneLabel())
	if !hasPane {
		t.Fatal("missing Content Pane")
	}
	sampleCanvas := func() (uint8, uint8, uint8) {
		c := tt.Image().RGBAAt(int(paneRect.X+paneRect.W-20), int(paneRect.Y+paneRect.H-20))
		return c.R, c.G, c.B
	}
	dr, dg, db := sampleCanvas()
	if dr < 0x0C || dr > 0x16 || dg < 0x0F || dg > 0x19 || db < 0x18 || db > 0x24 {
		t.Fatalf("expected Obsidian Dusk Classic canvas near #10131e, got #%02X%02X%02X", dr, dg, db)
	}

	// Footer "Toggle Appearance" switches Dark <-> Light Classic live.
	click(t, tt, a.msg().SidebarToggleAppearance())
	tt.SetDark(false)
	tt.Frame()
	if a.prefs.Interface.Scheme != 1 {
		t.Fatalf("expected Scheme=1 (Light) after clicking Toggle Appearance from Dark, got %d", a.prefs.Interface.Scheme)
	}
	lr, lg, lb := sampleCanvas()
	if lr < 0xF0 || lg < 0xF1 || lb < 0xF6 {
		t.Fatalf("expected Starlight Mist Classic canvas near #f6f7fb, got #%02X%02X%02X", lr, lg, lb)
	}

	// Built-in Warm Clay theme pair remains selectable with its original #FAF9F5 / #191919 palette.
	a.prefs.Themes.DarkID = "warm-clay-dark"
	a.prefs.Themes.LightID = "warm-clay-light"
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	wdr, wdg, wdb := sampleCanvas()
	if wdr < 0x15 || wdr > 0x1E || wdg < 0x15 || wdg > 0x1E || wdb < 0x15 || wdb > 0x1E {
		t.Fatalf("expected Warm Clay Dark Classic canvas near #191919, got #%02X%02X%02X", wdr, wdg, wdb)
	}
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.Frame()
	wlr, wlg, wlb := sampleCanvas()
	if wlr < 0xF5 || wlg < 0xF4 || wlb < 0xEF {
		t.Fatalf("expected Warm Clay Light Classic canvas near #FAF9F5, got #%02X%02X%02X", wlr, wlg, wlb)
	}
	a.prefs.Themes = prefs.DefaultThemePreferences()
	a.prefs.Interface.Scheme = 0
	tt.Frame()

	// Switch back to Glass material and verify vibrancy toggles cleanly.
	a.material = 0
	a.prefs.Interface.Material = 0
	tt.SetVibrancy(true)
	tt.Frame()
	if a.material != 0 {
		t.Fatalf("expected Material=0 (Glass), got %d", a.material)
	}

	// Verify ⌘/ hides and restores sidebar cleanly even under MotionOff.
	a.motion = int(kit.MotionOff)
	tt.Frame()
	tt.Key(ui.Super, ui.KeySlash)
	tt.Frame()
	if !a.collapsed {
		t.Fatal("expected ⌘/ to collapse sidebar immediately in MotionOff")
	}
	tt.Key(ui.Super, ui.KeySlash)
	tt.Frame()
	if a.collapsed {
		t.Fatal("expected second ⌘/ to restore sidebar immediately in MotionOff")
	}
}

func TestThemeSurfacesUnifiedComposerModelEffortPopover(t *testing.T) {
	if err := os.MkdirAll(filepath.Join(t.TempDir(), ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	var (
		mu        sync.Mutex
		gotModel  string
		gotEffort string
	)
	var h *agentTestHarness
	h = newAgentTestHarness(t, func(tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               h.repoDir,
				"model":             "gpt-6.1-sol",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            mockThreadPayload("thr-wc", h.repoDir),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			var p struct {
				Model  string `json:"model"`
				Effort string `json:"effort"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			gotModel = p.Model
			gotEffort = p.Effort
			mu.Unlock()
			go func() {
				tr.emitNotify(context.Background(), "turn/started", map[string]any{
					"threadId": "thr-wc",
					"turn":     map[string]any{"id": "turn-wc", "status": "inProgress", "items": []any{}},
				})
				tr.emitNotify(context.Background(), "item/completed", map[string]any{
					"threadId":      "thr-wc",
					"turnId":        "turn-wc",
					"completedAtMs": 1200,
					"item": map[string]any{
						"type":          "agentMessage",
						"id":            "msg-wc",
						"text":          "Done.",
						"startedAtMs":   1000,
						"completedAtMs": 1200,
					},
				})
				tr.emitNotify(context.Background(), "turn/completed", map[string]any{
					"threadId": "thr-wc",
					"turn":     map[string]any{"id": "turn-wc", "status": "completed", "durationMs": 200, "items": []any{}},
				})
			}()
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-wc", "status": "inProgress", "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})
	if err := os.MkdirAll(filepath.Join(h.repoDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.repoDir, ".git", "HEAD"), []byte("ref: refs/heads/feat/warm-clay\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/opt/homebrew/bin/codex",
		Models: []agentproto.ModelOption{
			{Model: "gpt-5.4", DisplayName: "GPT-5.4", IsDefault: true, DefaultReasoningEffort: "low", SupportedEfforts: []string{"low", "medium", "high"}},
			{Model: "gpt-6.1-sol", DisplayName: "GPT-6.1-Sol", DefaultReasoningEffort: "medium", SupportedEfforts: []string{"low", "medium", "high"}},
			{Model: "o4-mini", DisplayName: "o4-mini", DefaultReasoningEffort: "high", SupportedEfforts: []string{"low", "medium", "high"}},
		},
	}

	proj, snap, err := h.svc.AddProject("Kong-Main", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetDark(true)
	tt.Frame()

	// Draft mode: unified Model·Effort trigger + circular Send + bottom strip Project / Branch / Sandbox.
	if tt.HasText("or switch or add project") {
		t.Fatal("unexpected legacy project subtitle in pure minimalist Draft pane")
	}
	draftProj, hasProj := tt.AccessByRole(ui.RolePopUpButton, proj.Name)
	draftBranch, hasBr := tt.AccessByRole(ui.RoleButton, a.msg().WtModeLocal())
	draftSand, hasSand := tt.AccessByRole(ui.RolePopUpButton, a.msg().AgentSandboxFullAccess())
	draftME, hasME := tt.AccessByRole(ui.RoleButton, "Default Model · Low")
	draftSend, hasSend := tt.AccessByRole(ui.RoleButton, a.msg().AgentSend())
	if !hasProj || !hasBr || !hasSand || !hasME || !hasSend {
		t.Fatalf("missing Draft composer controls: proj=%v br=%v sand=%v me=%v send=%v", hasProj, hasBr, hasSand, hasME, hasSend)
	}
	if draftProj.Bounds.Y != draftSand.Bounds.Y || draftBranch.Bounds.Y != draftProj.Bounds.Y ||
		math.Abs(float64(draftME.Bounds.Y-draftSand.Bounds.Y)) > 0.5 ||
		draftME.Bounds.X+draftME.Bounds.W > draftSand.Bounds.X+1 {
		t.Fatalf("expected Draft bottom context strip aligned on single row with Model·Effort left of Sandbox: proj=%+v br=%+v me=%+v sand=%+v",
			draftProj.Bounds, draftBranch.Bounds, draftME.Bounds, draftSand.Bounds)
	}
	if math.Abs(float64(draftSend.Bounds.W-30)) > 0.5 || math.Abs(float64(draftSend.Bounds.H-30)) > 0.5 {
		t.Fatalf("expected 30x30 circular Send button in Draft, got %+v", draftSend.Bounds)
	}

	// Open unified Model·Effort popover: Stage 1 shows Pixel Effort Slider; drill down to Stage 2 search & Escape.
	tt.ClickAt(draftME.Bounds.X+draftME.Bounds.W/2, draftME.Bounds.Y+draftME.Bounds.H/2)
	tt.Frame()

	drillBtn, hasDrill := tt.AccessByRole(ui.RoleButton, "Default Model")
	if !hasDrill {
		t.Fatal("missing model drill-down button in Effort popover")
	}
	tt.ClickAt(drillBtn.Bounds.X+drillBtn.Bounds.W/2, drillBtn.Bounds.Y+drillBtn.Bounds.H/2)
	tt.Frame()

	searchIn, ok := tt.AccessByRole(ui.RoleTextField, a.msg().AgentModelSearchPlaceholder())
	if !ok {
		t.Fatal("missing searchable input in Model list drill-down")
	}
	tt.ClickAt(searchIn.Bounds.X+12, searchIn.Bounds.Y+12)
	tt.Type("sol")
	tt.Frame()
	if !tt.HasText("GPT-6.1-Sol") || tt.HasText("o4-mini") {
		t.Fatalf("expected model search filter 'sol' to show only GPT-6.1-Sol, texts=%v", tt.Texts())
	}
	// Query with zero matches shows empty message.
	tt.Type("zzzzz")
	tt.Frame()
	if !tt.HasText(a.msg().AgentModelNoMatches()) {
		t.Fatal("expected empty search state message for unmatched model query")
	}

	// Close with Escape (resets query & drill-down on next open), reopen, click Effort="High" on slider (stays open), then ⌘3 selects GPT-6.1-Sol.
	tt.Key(0, ui.KeyEscape)
	tt.Advance(220 * time.Millisecond)
	tt.Frame()
	if a.chatCtrl().State.EnsurePaneView(a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID).PickerUI.ModelPickerOpen {
		t.Fatal("expected Escape to close Model·Effort popover")
	}
	draftME, ok = tt.AccessByRole(ui.RoleButton, "Default Model · Low")
	if !ok {
		t.Fatal("missing Default Model · Low trigger after Escape")
	}
	tt.ClickAt(draftME.Bounds.X+draftME.Bounds.W/2, draftME.Bounds.Y+draftME.Bounds.H/2)
	tt.Frame()
	sliderInfo, hasSlider := tt.AccessByRole(ui.RoleSlider, a.msg().AgentEffortGroupLabel())
	if !hasSlider {
		t.Fatal("expected Stage 1 RoleSlider upon reopening Model·Effort popover")
	}
	// Step slider from Low (0) to High (2 of 2: low=0, medium=1, high=2).
	highX := sliderInfo.Bounds.X + sliderInfo.Bounds.W - chat.EffortStopInset
	tt.ClickAt(highX, sliderInfo.Bounds.Y+sliderInfo.Bounds.H/2)
	tt.Advance(450 * time.Millisecond)
	tt.Frame()
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	if !a.chatCtrl().State.EnsurePaneView(blkID).PickerUI.ModelPickerOpen {
		t.Fatal("expected interacting with Effort slider to keep Model·Effort popover open")
	}
	// Select 3rd item (GPT-6.1-Sol, after Default Model=⌘1 and GPT-5.4=⌘2) with ⌘3 -> closes popover.
	tt.Key(ui.Super, ui.Key3)
	tt.Frame()
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	if pv.PickerUI.ModelPickerOpen || pv.PickerUI.ModelOverride != "gpt-6.1-sol" || pv.PickerUI.EffortOverride != "high" {
		t.Fatalf("unexpected state after Effort slider + ⌘3: open=%v model=%q effort=%q", pv.PickerUI.ModelPickerOpen, pv.PickerUI.ModelOverride, pv.PickerUI.EffortOverride)
	}

	// Switch to an Active Chat session and verify unified composer/strip matches Draft geometry & dispatches model+effort.
	sess, snap2, err := h.svc.CreateSession(proj.ID, "Active Thread", "gpt-6.1-sol", "high")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap2)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Text: "Hello Warm Clay"},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 420, Text: "Ready."},
	}
	sv.ContentSeq++
	tt.Frame()

	actProj, ok1 := tt.AccessByRole(ui.RolePopUpButton, proj.Name)
	actBr, ok2 := tt.AccessByRole(ui.RoleButton, a.msg().WtModeLocal())
	actSand, ok3 := tt.AccessByRole(ui.RolePopUpButton, a.msg().AgentSandboxFullAccess())
	actME, ok4 := tt.AccessByRole(ui.RoleButton, "GPT-6.1-Sol · High")
	actSend, ok5 := tt.AccessByRole(ui.RoleButton, a.msg().AgentSend())
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 {
		t.Fatalf("missing Active composer controls: proj=%v br=%v sand=%v me=%v send=%v", ok1, ok2, ok3, ok4, ok5)
	}
	if math.Abs(float64(actSend.Bounds.H-draftSend.Bounds.H)) > 0.5 ||
		math.Abs(float64(actME.Bounds.H-draftME.Bounds.H)) > 0.5 ||
		math.Abs(float64(actProj.Bounds.H-draftProj.Bounds.H)) > 0.5 ||
		actBr.Bounds.H != draftBranch.Bounds.H || actSand.Bounds.H != draftSand.Bounds.H ||
		actProj.Bounds.Y != actSand.Bounds.Y || actBr.Bounds.Y != actProj.Bounds.Y ||
		math.Abs(float64(actME.Bounds.Y-actSand.Bounds.Y)) > 0.5 {
		t.Fatalf("expected 100%% unified Draft/Active composer metrics: draftME=%+v actME=%+v draftSend=%+v actSend=%+v actProj=%+v actBr=%+v actSand=%+v",
			draftME.Bounds, actME.Bounds, draftSend.Bounds, actSend.Bounds, actProj.Bounds, actBr.Bounds, actSand.Bounds)
	}

	inputBounds, ok := tt.Find(a.msg().AgentComposerPlaceholder())
	if !ok {
		t.Fatal("missing Active composer input")
	}
	tt.ClickAt(inputBounds.X+16, inputBounds.Y+14)
	tt.Type("Ship Warm Clay")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	h.waitForEvent(t, a, tt, "turn_completed")
	tt.Frame()

	mu.Lock()
	mGot, eGot := gotModel, gotEffort
	mu.Unlock()
	if mGot != "gpt-6.1-sol" || eGot != "high" {
		t.Fatalf("expected unified popover model+effort delivered to turn/start, got model=%q effort=%q", mGot, eGot)
	}
}

func TestThemeSurfacesSettleReopenWorkingTimerAndDrawer(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Kong", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sWork, _, err := h.svc.CreateSession(proj.ID, "Live Indexing", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sSettle, _, err := h.svc.CreateSession(proj.ID, "Completed Refactor", "", "")
	if err != nil {
		t.Fatal(err)
	}
	_, snap, err := h.svc.SetSessionPinned(sSettle.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetDark(true)
	a.chatCtrl().BindActivePaneToSession(sSettle.ID)
	tt.Frame()

	// Settling a pinned active session from its context menu clears Pin (mutual exclusion),
	// returns the content area to the New Session screen, and grows the Settled drawer counter.
	findSidebarCard := func(name string) (ui.Rect, bool) {
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && info.Name == name && info.Bounds.X+info.Bounds.W <= a.sidebarWidth {
				return info.Bounds, true
			}
		}
		return ui.Rect{}, false
	}
	chooseSidebarSessionMenu := func(name, item string) {
		t.Helper()
		rect, ok := findSidebarCard(name)
		if !ok {
			t.Fatalf("missing sidebar session card %q", name)
		}
		tt.RightClickAt(rect.X+rect.W/2, rect.Y+rect.H/2)
		tt.Frame()
		if err := tt.ChooseMenuItem(item); err != nil {
			t.Fatalf("session menu %q failed: %v", item, err)
		}
		tt.Frame()
	}
	sessRow, ok := findSidebarCard("Completed Refactor")
	if !ok {
		t.Fatal("missing Completed Refactor session card in sidebar")
	}
	tt.Move(sessRow.X+sessRow.W/2, sessRow.Y+sessRow.H/2)
	tt.Frame()
	chooseSidebarSessionMenu("Completed Refactor", a.msg().AgentSettleSession())
	settledHdr, ok := tt.AccessByRole(ui.RoleButton, a.msg().SidebarSettledShelf())
	if !ok {
		t.Fatal("missing Settled drawer header button")
	}
	for _, s := range a.chatCtrl().State.Index.Sessions {
		if s.ID == sSettle.ID {
			if s.SettledAt == nil || s.PinnedAt != nil {
				t.Fatalf("expected sSettle settled & unpinned, got %+v", s)
			}
		}
	}
	blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	if blk == nil || blk.SessionID != "" {
		t.Fatalf("expected settling the open session to release its pane, got %+v", blk)
	}
	if !tt.HasText(a.msg().AgentEmptySessionReady()) {
		t.Fatalf("expected content area back on New Session hero after settling, texts=%v", tt.Texts())
	}

	// A compact Settled row opens the chat and offers a separate Reopen action.
	tt.ClickAt(settledHdr.Bounds.X+settledHdr.Bounds.W/2, settledHdr.Bounds.Y+settledHdr.Bounds.H/2)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("Completed Refactor") {
		t.Fatal("expected settled session visible inside expanded Settled drawer")
	}
	compactRow, ok := findSidebarCard("Completed Refactor")
	if !ok || compactRow.H > 32 || compactRow.H >= sessRow.H {
		t.Fatalf("expected compact Settled row, settled=%+v recent=%+v", compactRow, sessRow)
	}
	click(t, tt, "Completed Refactor")
	tt.Frame()
	if active := a.chatCtrl().ActiveSidebarSessionID(a.wsCtrl().EnsureLayout()); active != sSettle.ID {
		t.Fatalf("clicking the settled row opened %q, want %q", active, sSettle.ID)
	}
	click(t, tt, a.msg().AgentReopenSession())
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(a.msg().AgentSettledEmpty()) {
		t.Fatal("expected empty Settled drawer notice after reopening")
	}

	// Settle again, then verify starting a new turn auto-reopens the session.
	sessRow, ok = findSidebarCard("Completed Refactor")
	if !ok {
		t.Fatal("missing reopened session card in sidebar")
	}
	tt.Move(sessRow.X+sessRow.W/2, sessRow.Y+sessRow.H/2)
	tt.Frame()
	chooseSidebarSessionMenu("Completed Refactor", a.msg().AgentSettleSession())
	startMs := tt.Now().UnixMilli()
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: sSettle.ID, TurnID: "tr-auto"})
	tt.Frame()
	for _, s := range a.chatCtrl().State.Index.Sessions {
		if s.ID == sSettle.ID && s.SettledAt != nil {
			t.Fatal("expected new turn_started to auto-reopen settled session")
		}
	}
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_completed", SessionID: sSettle.ID, TurnID: "tr-auto", Status: "completed"})
	tt.Frame()

	// Running session moves to Working shelf without a "Working" badge text on row and ticks live tnum timer.
	runSnap := a.chatCtrl().State.Index
	runSnap.Sessions = append([]agentproto.Session(nil), a.chatCtrl().State.Index.Sessions...)
	for i := range runSnap.Sessions {
		if runSnap.Sessions[i].ID == sWork.ID {
			runSnap.Sessions[i].Status = "running"
			ts := startMs - 2000
			runSnap.Sessions[i].TurnStartedAt = &ts
		}
	}
	a.chatCtrl().ApplyAgentIndex(runSnap)
	tt.Frame()

	if !tt.HasText(a.msg().SidebarWorkingShelf()) {
		t.Fatal("expected Working shelf header when a session is running")
	}
	click(t, tt, a.msg().SidebarWorkingShelf())
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	hasTimerInitially := false
	for _, txt := range tt.Texts() {
		if strings.HasSuffix(txt, "s") && len(txt) <= 4 {
			if _, err := strconv.Atoi(strings.TrimSuffix(txt, "s")); err == nil {
				hasTimerInitially = true
				break
			}
		}
	}
	if !hasTimerInitially {
		t.Fatalf("expected live seconds timer in Working card, texts=%v", tt.Texts())
	}
	// Advance simulated time by 6s and verify timer advances cleanly without spinner text.
	tt.Advance(6 * time.Second)
	tt.Frame()
	advancedTimer := ""
	for _, txt := range tt.Texts() {
		if strings.HasSuffix(txt, "s") && len(txt) <= 4 {
			if n, err := strconv.Atoi(strings.TrimSuffix(txt, "s")); err == nil && n >= 7 {
				advancedTimer = txt
				break
			}
		}
	}
	if advancedTimer == "" {
		t.Fatalf("expected Working timer to advance >= 7s after 6s advance, texts=%v", tt.Texts())
	}
}

func TestThemeSurfacesQuickPaletteNavigationAndShortcuts(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)

	proj1, _, err := h.svc.AddProject("Alpha", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	proj2, _, err := h.svc.AddProject("Beta", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s1, _, err := h.svc.CreateSession(proj1.ID, "Audit Latency", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s2, snap, err := h.svc.CreateSession(proj2.ID, "Refine Palette", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetDark(true)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()

	// Verify ⌘⌥P pins active session cleanly without conflicting with ⇧⌘P command palette.
	tt.Key(ui.Super|ui.Alt, ui.KeyP)
	tt.Frame()
	isPinned := false
	for _, s := range a.chatCtrl().State.Index.Sessions {
		if s.ID == s1.ID && s.PinnedAt != nil {
			isPinned = true
		}
	}
	if !isPinned {
		t.Fatal("expected ⌘⌥P to pin active session")
	}

	// Verify ⌘K opens unified Quick Switcher (Sessions + Projects + Commands).
	tt.Key(ui.Super, ui.KeyK)
	tt.Frame()
	if !a.chatCtrl().State.PaletteNav.PaletteOpen || a.chatCtrl().State.PaletteNav.PalettePreferCommands {
		t.Fatal("expected ⌘K to open Quick Switcher with sessions prioritized")
	}
	if !tt.HasText(a.msg().PaletteSectionSessions()) || !tt.HasText(a.msg().PaletteSectionProjects()) || !tt.HasText(a.msg().PaletteSectionCommands()) {
		t.Fatalf("expected Sessions, Projects, and Commands sections inside ⌘K palette, texts=%v", tt.Texts())
	}

	// Type '>' to restrict to Commands only (check RoleOption items so background sidebar text does not count).
	tt.Type(">")
	tt.Frame()
	if _, hasSess1 := tt.AccessByRole(ui.RoleOption, "Audit Latency"); hasSess1 {
		t.Fatal("expected '>' prefix to filter out session Audit Latency from palette options")
	}
	if _, hasSess2 := tt.AccessByRole(ui.RoleOption, "Refine Palette"); hasSess2 {
		t.Fatal("expected '>' prefix to filter out session Refine Palette from palette options")
	}
	if _, hasProj := tt.AccessByRole(ui.RoleOption, "Alpha"); hasProj {
		t.Fatal("expected '>' prefix to filter out project Alpha from palette options")
	}
	for _, txt := range tt.Texts() {
		if txt == a.msg().PaletteSectionSessions() {
			t.Fatalf("expected '>' prefix to remove Sessions section header, texts=%v", tt.Texts())
		}
	}
	if _, hasCmd := tt.AccessByRole(ui.RoleOption, a.msg().PaletteCmdNewChat()); !hasCmd {
		t.Fatal("expected command New Chat option present under '>' prefix")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.chatCtrl().State.PaletteNav.PaletteOpen {
		t.Fatal("expected Escape to close Quick Palette")
	}

	// Verify ⇧⌘P opens palette prioritizing Commands first.
	tt.Key(ui.Super|ui.Shift, ui.KeyP)
	tt.Frame()
	if !a.chatCtrl().State.PaletteNav.PaletteOpen || !a.chatCtrl().State.PaletteNav.PalettePreferCommands {
		t.Fatal("expected ⇧⌘P to open palette with palettePreferCommands=true")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Open ⌘K, filter to "Refine Palette", and press Enter to switch active pane to s2.
	tt.Key(ui.Super, ui.KeyK)
	tt.Frame()
	tt.Type("Refine")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if a.chatCtrl().State.PaletteNav.PaletteOpen {
		t.Fatal("expected Enter on palette item to close palette")
	}
	if blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]; blk == nil || blk.SessionID != s2.ID {
		t.Fatalf("expected ⌘K selection to switch pane to s2 (%q), got %+v", s2.ID, blk)
	}

	// Narrow 720x480 zh-Hans + MotionOff render check with Quick Palette open.
	a.setLanguage("zh-Hans")
	a.motion = int(kit.MotionOff)
	tt.SetSize(720, 480)
	tt.Frame()
	tt.Key(ui.Super, ui.KeyK)
	tt.Frame()
	if !tt.HasText(a.msg().PaletteTitle()) || !tt.HasText(a.msg().PaletteHintNavigate()) {
		t.Fatal("expected localized zh-Hans Quick Palette title and keyboard hints")
	}
}

func TestThemeSurfacesRedesignRenderSnapshots(t *testing.T) {
	renderDir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if renderDir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(renderDir, 0o755); err != nil {
		t.Fatal(err)
	}
	save := func(tt *testpreview.Tester, name string) {
		t.Helper()
		tt.Frame()
		f, err := os.Create(filepath.Join(renderDir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}

	h := newAgentTestHarness(t, nil)
	if err := os.MkdirAll(filepath.Join(h.repoDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.repoDir, ".git", "HEAD"), []byte("ref: refs/heads/feat/warm-clay\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/opt/homebrew/bin/codex",
		Models: []agentproto.ModelOption{
			{Model: "gpt-5.4", DisplayName: "GPT-5.4", IsDefault: true, DefaultReasoningEffort: "medium", SupportedEfforts: []string{"low", "medium", "high"}},
			{Model: "gpt-6.1-sol", DisplayName: "GPT-6.1-Sol", DefaultReasoningEffort: "high", SupportedEfforts: []string{"low", "medium", "high"}},
			{Model: "o4-mini", DisplayName: "o4-mini", DefaultReasoningEffort: "medium", SupportedEfforts: []string{"low", "medium", "high"}},
			{Model: "o3-pro", DisplayName: "o3-pro", DefaultReasoningEffort: "high", SupportedEfforts: []string{"low", "medium", "high"}},
			{Model: "gpt-5-mini", DisplayName: "GPT-5-Mini", DefaultReasoningEffort: "low", SupportedEfforts: []string{"low", "medium", "high"}},
		},
	}

	proj, _, err := h.svc.AddProject("Kong-Repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sRun, _, err := h.svc.CreateSession(proj.ID, "Streaming Audit", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sDone, _, err := h.svc.CreateSession(proj.ID, "Warm Clay Surface Pass", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sSettled, snap, err := h.svc.CreateSession(proj.ID, "Archive Candidate", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().AgentSetSessionSettled(sSettled.ID, true)
	a.chatCtrl().SetAgentSessionStatus(sRun.ID, "running", "")

	tt := newTester(t, a)
	tt.SetDark(true)
	tt.SetVibrancy(false)
	tt.Frame()
	save(tt, "wc-01-draft-dark-classic.png")

	// Open signature 1-column Model Picker over Dark Classic Draft pane.
	a.toggleFavoriteModel("gpt-6.1-sol")
	a.prefs.Interface.FastMode = true
	tt.Frame()
	if meBtn, ok := tt.AccessByRole(ui.RoleButton, "Default Model · Medium"); ok {
		tt.ClickAt(meBtn.Bounds.X+meBtn.Bounds.W/2, meBtn.Bounds.Y+meBtn.Bounds.H/2)
		tt.Frame()
		save(tt, "wc-02-model-effort-popover.png")
		if drillBtn, ok := tt.AccessByRole(ui.RoleButton, "Default Model"); ok {
			tt.ClickAt(drillBtn.Bounds.X+drillBtn.Bounds.W/2, drillBtn.Bounds.Y+drillBtn.Bounds.H/2)
			tt.Frame()
			save(tt, "wc-02b-model-list-popover.png")
		}
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
	}

	// Active chat reading surface in Warm Clay Light Classic + >_ Read 1, edited 1 + Settled drawer expanded.
	a.chatCtrl().BindActivePaneToSession(sDone.ID)
	sv := a.chatCtrl().State.EnsureSessionView(sDone.ID)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Text: "Review the Warm Clay typography scale, Classic surface contrast, and Settle drawer spacing."},
		{ID: "th1", TurnID: "t1", Kind: "thought", Completed: true, Status: "completed", DurationMs: 1800, ThoughtSummary: "Checked line height, user bubble width cap, and muted trace opacity.", ThoughtText: "Checked line height, user bubble width cap, and muted trace opacity."},
		{ID: "cmd1", TurnID: "t1", Kind: "command", Completed: true, Status: "completed", DurationMs: 320, Command: "sed -n '1,40p' design_tokens.go", Actions: []agentproto.CommandActionMeta{{Kind: "read", Path: "design_tokens.go"}}},
		{ID: "fc1", TurnID: "t1", Kind: "file_change", Completed: true, Status: "completed", DurationMs: 240, Changes: []agentproto.FileChangeMeta{{Path: "design_tokens.go", Kind: "update", Additions: 4, Deletions: 2}}},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 1150, Text: fmt.Sprintf("## Calibration Notes\n\n- Canvas `#FAF9F5` / `#191919` with subtle warm borders.\n- Draft & Active share one composer card and one bottom context strip.\n- `Settle` keeps completed work accessible in the footer drawer.\n")},
	}
	sv.ContentSeq++
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.Frame()
	if settledBtn, ok := tt.AccessByRole(ui.RoleButton, a.msg().SidebarSettledShelf()); ok {
		tt.ClickAt(settledBtn.Bounds.X+settledBtn.Bounds.W/2, settledBtn.Bounds.Y+settledBtn.Bounds.H/2)
		tt.Advance(300 * time.Millisecond)
		tt.Frame()
	}
	save(tt, "wc-03-chat-light-classic-settled-open.png")

	// Quick Palette open over Warm Clay Dark Classic.
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Key(ui.Super, ui.KeyK)
	tt.Frame()
	save(tt, "wc-04-quick-palette-dark.png")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Narrow 720x480 zh-Hans layout check.
	a.setLanguage("zh-Hans")
	tt.SetSize(720, 480)
	tt.Frame()
	save(tt, "wc-05-narrow-720x480-zh.png")
}

func TestThemeSurfacesModelPickerFavoritesFastAttachmentsAndTrace(t *testing.T) {
	type capturedInput struct {
		Type string `json:"type"`
		Path string `json:"path"`
	}
	var (
		mu             sync.Mutex
		gotServiceTier string
		gotInputs      []capturedInput
	)
	var h *agentTestHarness
	h = newAgentTestHarness(t, func(tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               h.repoDir,
				"model":             "gpt-6.1-sol",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            mockThreadPayload("thr-full", h.repoDir),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			var p struct {
				ServiceTier string          `json:"serviceTier"`
				Input       []capturedInput `json:"input"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			gotServiceTier = p.ServiceTier
			gotInputs = append([]capturedInput(nil), p.Input...)
			mu.Unlock()
			go func() {
				tr.emitNotify(context.Background(), "turn/started", map[string]any{
					"threadId": "thr-full",
					"turn":     map[string]any{"id": "turn-full", "status": "inProgress", "items": []any{}},
				})
				tr.emitNotify(context.Background(), "item/completed", map[string]any{
					"threadId":      "thr-full",
					"turnId":        "turn-full",
					"completedAtMs": 1100,
					"item": map[string]any{
						"type":     "commandExecution",
						"id":       "cmd-full",
						"command":  "sed -n '1,10p' main.go",
						"cwd":      h.repoDir,
						"status":   "completed",
						"exitCode": 0,
						"commandActions": []map[string]any{
							{"type": "read", "path": "main.go", "name": "main.go", "command": "sed"},
						},
					},
				})
				tr.emitNotify(context.Background(), "item/completed", map[string]any{
					"threadId":      "thr-full",
					"turnId":        "turn-full",
					"completedAtMs": 1200,
					"item": map[string]any{
						"type":   "fileChange",
						"id":     "fc-full",
						"status": "completed",
						"changes": []map[string]any{
							{"path": filepath.Join(h.repoDir, "main.go"), "kind": map[string]any{"type": "update"}, "diff": "+// ok"},
						},
					},
				})
				tr.emitNotify(context.Background(), "item/completed", map[string]any{
					"threadId":      "thr-full",
					"turnId":        "turn-full",
					"completedAtMs": 1350,
					"item": map[string]any{
						"type": "agentMessage",
						"id":   "msg-full",
						"text": "Verified fast tier & attachments.",
					},
				})
				tr.emitNotify(context.Background(), "turn/completed", map[string]any{
					"threadId": "thr-full",
					"turn":     map[string]any{"id": "turn-full", "status": "completed", "durationMs": 350, "items": []any{}},
				})
			}()
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-full", "status": "inProgress", "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/opt/homebrew/bin/codex",
		Models: []agentproto.ModelOption{
			{Model: "gpt-5.4", DisplayName: "GPT-5.4", IsDefault: true, DefaultReasoningEffort: "medium", SupportedEfforts: []string{"low", "medium", "high"}},
			{Model: "gpt-6.1-sol", DisplayName: "GPT-6.1-Sol", DefaultReasoningEffort: "high", SupportedEfforts: []string{"low", "medium", "high"}},
			{Model: "o4-mini", DisplayName: "o4-mini", DefaultReasoningEffort: "medium", SupportedEfforts: []string{"low", "medium", "high"}},
			{Model: "o3-pro", DisplayName: "o3-pro", DefaultReasoningEffort: "high", SupportedEfforts: []string{"low", "medium", "high"}},
			{Model: "gpt-5-mini", DisplayName: "GPT-5-Mini", DefaultReasoningEffort: "low", SupportedEfforts: []string{"low", "medium", "high"}},
		},
	}

	proj, snap, err := h.svc.AddProject("Kong-Main", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetDark(true)
	tt.SetVibrancy(false)
	tt.Frame()

	// Verify brand row, Draft hero, Paperclip button, and Obsidian Dusk sidebar (#161a28) vs canvas (#10131e).
	if !tt.HasText("Kong") || !tt.HasText(a.msg().AgentEmptySessionReady()) {
		t.Fatalf("expected Kong sidebar brand and neutral greeting hero, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentAttachFiles()); !ok {
		t.Fatal("missing paperclip attach button in composer bar")
	}
	sidePx := tt.Image().RGBAAt(int(a.sidebarWidth/2), 500)
	if sidePx.R < 0x12 || sidePx.R > 0x1C || sidePx.G < 0x16 || sidePx.G > 0x20 || sidePx.B < 0x22 || sidePx.B > 0x30 {
		t.Fatalf("expected Obsidian Dusk Classic Dark sidebar near #161a28, got #%02X%02X%02X", sidePx.R, sidePx.G, sidePx.B)
	}

	// Open Effort Popover: toggle Fast mode, drill down to Model list (>4 collapses with Show more ›, expands, Favorites star & filter),
	// then close popover and switch Sandbox mode via bottom-right strip.
	click(t, tt, "Default Model · Medium")
	click(t, tt, a.msg().AgentFastMode())
	drillBtn, hasDrill := tt.AccessByRole(ui.RoleButton, "Default Model")
	if !hasDrill {
		t.Fatal("missing model drill-down button inside Effort popover")
	}
	tt.ClickAt(drillBtn.Bounds.X+drillBtn.Bounds.W/2, drillBtn.Bounds.Y+drillBtn.Bounds.H/2)
	tt.Frame()
	if !tt.HasText(a.msg().AgentModelShowMore()+" ›") || tt.HasText("o3-pro") {
		t.Fatalf("expected model list collapsed to 4 with Show more ›, texts=%v", tt.Texts())
	}
	click(t, tt, a.msg().AgentModelShowMore()+" ›")
	if !tt.HasText("o3-pro") || !tt.HasText("‹ "+a.msg().AgentModelShowLess()) {
		t.Fatalf("expected expanded model list with o3-pro and Show fewer, texts=%v", tt.Texts())
	}
	click(t, tt, a.msg().AgentModelFavorites())
	if !tt.HasText(a.msg().AgentModelFavoritesEmpty()) {
		t.Fatalf("expected empty favorites message when no models starred, texts=%v", tt.Texts())
	}
	click(t, tt, a.msg().ComposerEngineCodex())
	var favButtons []ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == a.msg().AgentModelFavoriteAdd() {
			favButtons = append(favButtons, info)
		}
	}
	if len(favButtons) < 3 {
		t.Fatalf("expected star toggle buttons per model row, got %d", len(favButtons))
	}
	// Star 3rd row (GPT-6.1-Sol).
	tt.ClickAt(favButtons[2].Bounds.X+favButtons[2].Bounds.W/2, favButtons[2].Bounds.Y+favButtons[2].Bounds.H/2)
	tt.Frame()
	click(t, tt, a.msg().AgentModelFavorites())
	if !tt.HasText("GPT-6.1-Sol") || tt.HasText("o4-mini") {
		t.Fatalf("expected Favorites tab to filter strictly to starred GPT-6.1-Sol, texts=%v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	click(t, tt, a.msg().AgentSandboxFullAccess())
	click(t, tt, a.msg().AgentSandboxReadOnly())
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	if !a.prefs.Interface.FastMode || pv.PickerUI.SandboxOverride != agentproto.RuntimeModeReadOnly {
		t.Fatalf("expected FastMode=true and sandboxOverride=read-only, got fast=%v sandbox=%q", a.prefs.Interface.FastMode, pv.PickerUI.SandboxOverride)
	}

	// Stage attachments, remove one chip, and submit turn -> verify serviceTier=="fast" and localImage+mention inputs.
	imgPath := filepath.Join(t.TempDir(), "wireframe.png")
	goPath := filepath.Join(h.repoDir, "main.go")
	_ = os.WriteFile(imgPath, []byte("png"), 0o644)
	_ = os.WriteFile(goPath, []byte("package main\n"), 0o644)
	a.chatCtrl().AgentAttachFiles(blkID, imgPath, goPath)
	tt.Frame()
	if !tt.HasText("wireframe.png") || !tt.HasText("main.go") {
		t.Fatalf("expected attached filename chips rendered inside composer, texts=%v", tt.Texts())
	}
	click(t, tt, a.msg().AgentRemoveAttachment()+" main.go")
	if tt.HasText("main.go") {
		t.Fatal("expected removing main.go chip to remove it from composer")
	}
	a.chatCtrl().AgentAttachFiles(blkID, goPath)
	tt.Frame()

	inputBounds, ok := tt.Find(a.msg().AgentComposerPlaceholder())
	if !ok {
		t.Fatal("missing Draft composer input")
	}
	tt.ClickAt(inputBounds.X+16, inputBounds.Y+14)
	tt.Type("Ship attachments and fast mode")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	h.waitForEvent(t, a, tt, "turn_completed")
	tt.Frame()

	mu.Lock()
	tier := gotServiceTier
	inputs := append([]capturedInput(nil), gotInputs...)
	mu.Unlock()
	if tier != "fast" {
		t.Fatalf("expected serviceTier='fast' delivered on turn/start, got %q", tier)
	}
	hasImg, hasMention := false, false
	for _, in := range inputs {
		if in.Type == "localImage" && in.Path == imgPath {
			hasImg = true
		}
		if in.Type == "mention" && in.Path == goPath {
			hasMention = true
		}
	}
	if !hasImg || !hasMention {
		t.Fatalf("expected localImage (%q) and mention (%q) inputs on turn/start, got %+v", imgPath, goPath, inputs)
	}

	// Settled trace shows humanized Read 1, edited 1 summary.
	if !tt.HasText("Read 1, edited 1") {
		t.Fatalf("expected humanized 'Read 1, edited 1' trace summary, texts=%v", tt.Texts())
	}

	// Quick Palette shows Local tag on project and ⌘1 executes first entry.
	tt.Key(ui.Super, ui.KeyK)
	tt.Frame()
	if !tt.HasText(a.msg().PaletteTagLocal()) {
		t.Fatalf("expected Local tag in Quick Switcher projects section, texts=%v", tt.Texts())
	}
	tt.Key(ui.Super, ui.Key1)
	tt.Frame()
	if a.chatCtrl().State.PaletteNav.PaletteOpen {
		t.Fatal("expected ⌘1 in Quick Switcher to execute first entry and close palette")
	}
	_ = proj
}

func TestThemeCarouselFirstSelectedTileOutlineNotClipped(t *testing.T) {
	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	a, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 2 // Dark (Obsidian Dusk selected)
	a.openSettings()
	tx := a.msg()

	// Match the TestFlight feedback screenshot viewport (iPhone Pro Max: 440x956pt, SafeTop=62, SafeBottom=34).
	tt := ui.NewTesterWith(a.view, 440, 956, ui.TesterOptions{Preferences: coarsePrefs, Dark: true})
	tt.SetScale(2)
	tt.SetInsets(62, 0, 34, 0)
	tt.Frame()
	tt.Frame()
	if err := tt.Click(tx.CatAppearance()); err != nil {
		t.Fatalf("open Appearance settings: %v", err)
	}
	tt.Frame()
	tt.Frame()

	// Find the first selected Dark & Light theme buttons (single-strip switcher) and
	// verify their X sits inside the card with >= 3.5px horizontal clearance beyond
	// the section heading's left edge, so the -2px outset accent ring is never clipped.
	darkBtn, okDark := tt.AccessByRole(ui.RoleButton, tx.ThemesSelectLabel("Obsidian Dusk"))
	if !okDark || darkBtn.Bounds.W != 120 {
		t.Fatalf("expected Obsidian Dusk theme tile width=120, ok=%v bounds=%+v", okDark, darkBtn.Bounds)
	}
	themeHeading, okHeading := tt.Find(tx.AppearanceThemeHeading())
	if !okHeading {
		t.Fatalf("expected %q heading above theme strip", tx.AppearanceThemeHeading())
	}
	if darkBtn.Bounds.X-themeHeading.X < 3.5 {
		t.Fatalf("expected Obsidian Dusk tile inset >= 3.5px inside ScrollHorizontal to avoid clipping -2px accent ring: tile.X=%.1f heading.X=%.1f", darkBtn.Bounds.X, themeHeading.X)
	}

	// Switch theme strip mode to Light and verify Starlight Mist tile clearance too.
	a.settings.Window.ThemeStripMode = "light"
	tt.Frame()
	tt.Frame()
	lightBtn, okLight := tt.AccessByRole(ui.RoleButton, tx.ThemesSelectLabel("Starlight Mist"))
	if !okLight || lightBtn.Bounds.W != 120 {
		t.Fatalf("expected Starlight Mist theme tile width=120, ok=%v bounds=%+v", okLight, lightBtn.Bounds)
	}
	if lightBtn.Bounds.X-themeHeading.X < 3.5 {
		t.Fatalf("expected Starlight Mist tile inset >= 3.5px inside ScrollHorizontal to avoid clipping -2px accent ring: tile.X=%.1f heading.X=%.1f", lightBtn.Bounds.X, themeHeading.X)
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		img := tt.Image()
		f, err := os.Create(filepath.Join(dir, "mobile-appearance-themes-fix.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		_ = f.Close()
	}
}

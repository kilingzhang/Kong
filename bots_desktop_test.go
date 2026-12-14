//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/workspace"
	"kong/locales"
)

func newBotsDesktopTestApp(t *testing.T) (*app, *FakeGateway, *ui.Tester, locales.Messages) {
	t.Helper()
	scrubMobileHomeTestEnv(t)
	a := newApp()
	gw := newFakeGateway(localServerID)
	a.setTestGateway(gw)
	// Editors that pick a model refresh provider catalogs.
	gw.Handle("provider.status", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct {
			Driver string `json:"driver"`
		}
		_ = json.Unmarshal(raw, &in)
		if agentproto.NormalizeEngine(in.Driver) == agentproto.EngineCodex {
			return agentproto.BuildCodexProviderStatusSnapshot(agentproto.DaemonStatus{
				Running: true, CodexPath: "/usr/local/bin/codex", Account: agentproto.AccountStatus{SignedIn: true},
			}), nil
		}
		return agentproto.ProviderStatusSnapshot{Driver: in.Driver, Installed: true, BinaryPath: "/usr/local/bin/" + in.Driver}, nil
	})
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	desktop := true
	a.wsCtrl().NavB.PlatformDesktopOverride = &desktop
	a.wsCtrl().EnsureLayout()
	tt := ui.NewTesterWith(func(c *ui.Context) {
		a.wsCtrl().UpdateViewportProfile(c)
		a.view(c)
	}, 1280, 820, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.SetWindowActive(true)
	return a, gw, tt, a.msg()
}

// clickRightmostNamed clicks the rightmost element named label, which is the
// one in the right panel when the pane shows the same name.
func clickRightmostNamed(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	var best ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Name == label && info.Bounds.W > 0 && info.Bounds.X >= best.Bounds.X {
			best = info
		}
	}
	if best.Bounds.W == 0 {
		t.Fatalf("missing %q; texts=%v", label, tt.Texts())
	}
	tt.ClickAt(best.Bounds.X+best.Bounds.W/2, best.Bounds.Y+best.Bounds.H/2)
	tt.Frame()
}

func TestDesktopBotPageAndActions(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	chief := phoneTestBot("b1", "Chief of staff", "Keeps watch over all your work", agentproto.BotStateQuiet, "Two PRs are ready for review", 0x5eed01, 1)
	chief.Template = agentproto.BotTemplateChiefOfStaff
	chief.DecidesFor = agentproto.BotDecidesAll
	chief.UsageTokens7d = 182_400
	reviewer := phoneTestBot("b2", "Reviewer", "Reviews every PR", agentproto.BotStateWorking, "", 0x5eed02, 2)
	// One piece of work the Chief of staff started.
	seedBotsWithWork(a, gw, []agentproto.Session{{
		ID: "work-1", ProjectID: "proj-1", Title: "Triage flaky upload test", Status: "idle", BotID: "b1",
		UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineCodex}, UpdatedAt: time.Now().UnixMilli(),
	}}, chief, reviewer)

	var upserts []agentproto.BotUpsertInput
	gw.Handle("agent.bots.upsert", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in agentproto.BotUpsertInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, err
		}
		upserts = append(upserts, in)
		v := chief
		v.Name, v.Role, v.DecidesFor = in.Name, in.Role, in.DecidesFor
		return v, nil
	})
	var deletes []string
	gw.Handle("agent.bots.delete", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in agentproto.BotIDInput
		_ = json.Unmarshal(params, &in)
		deletes = append(deletes, in.ID)
		return map[string]any{"ok": true}, nil
	})
	gw.Handle("agent.bots.instructions.get", func(context.Context, string, json.RawMessage) (any, error) {
		return agentproto.BotInstructionsResult{Text: "# Chief of staff\n\nTell me only what needs me.\n", Revision: 3}, nil
	})
	var saved []agentproto.BotFileSaveInput
	gw.Handle("agent.bots.instructions.save", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in agentproto.BotFileSaveInput
		_ = json.Unmarshal(params, &in)
		saved = append(saved, in)
		return agentproto.BotRevisionResult{Revision: in.BaseRevision + 1}, nil
	})

	tt.Frame()
	tt.Frame()

	// The sidebar row opens the bot chat, whose header names the bot.
	var row ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if strings.HasPrefix(info.Name, "Chief of staff") && info.Role == ui.RoleButton {
			row = info
			break
		}
	}
	if row.Bounds.W == 0 {
		t.Fatalf("missing the Chief of staff row; texts=%v", tt.Texts())
	}
	tt.ClickAt(row.Bounds.X+row.Bounds.W/2, row.Bounds.Y+row.Bounds.H/2)
	tt.Frame()
	tt.Frame()
	if got := phoneFocusedChatSession(a); got != "chat-b1" {
		t.Fatalf("expected the bot chat in the pane, got %q", got)
	}
	for _, mode := range []string{tx.AgentSandboxWorkspaceWrite(), tx.AgentSandboxFullAccess()} {
		if tt.HasText(mode) {
			t.Fatalf("a bot chat's composer must not offer permissions (%q); texts=%v", mode, tt.Texts())
		}
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-chat", tt)

	// The header's Bot page action opens the bot page as a right panel tab.
	clickAccessCenter(t, tt, ui.RoleButton, tx.BotsPage())
	tt.Frame()
	tt.Frame()
	if !tt.HasText(tx.BotsTabInstructions()) || !tt.HasText(tx.BotsTabWork()) || !tt.HasText(tx.BotsTabSettings()) {
		t.Fatalf("expected the bot page tabs; texts=%v", tt.Texts())
	}
	if ed, ok := tt.AccessByRole(ui.RoleTextField, tx.BotsTabInstructions()); !ok || !strings.Contains(ed.Value, "Tell me only what needs me.") {
		t.Fatalf("expected BOT.md in the editor, got %q", ed.Value)
	}
	var botSurface bool
	for _, rp := range a.wsCtrl().RightPanels {
		for _, s := range rp.Surfaces {
			if s.Kind == workspace.RPKindBot {
				botSurface = true
			}
		}
	}
	if !botSurface {
		t.Fatal("expected a bot right panel surface")
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-page-instructions", tt)

	// Editing and saving BOT.md sends the base revision.
	editor, ok := tt.AccessByRole(ui.RoleTextField, tx.BotsTabInstructions())
	if !ok {
		t.Fatalf("missing the instructions editor; access=%v", tt.AccessAll())
	}
	tt.ClickAt(editor.Bounds.X+editor.Bounds.W/2, editor.Bounds.Y+editor.Bounds.H-12)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyDown)
	tt.Type("\nCheck CI every morning.")
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyS)
	tt.Frame()
	if len(saved) != 1 || saved[0].BaseRevision != 3 || !strings.Contains(saved[0].Text, "Check CI every morning.") {
		t.Fatalf("expected one instructions save on revision 3, got %+v", saved)
	}

	// The Work tab lists what the bot started.
	clickRightmostNamed(t, tt, tx.BotsTabWork())
	tt.Frame()
	if !tt.HasText("Triage flaky upload test") {
		t.Fatalf("expected the bot's work on the Work tab; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-page-work", tt)

	// Settings: rename and save.
	clickRightmostNamed(t, tt, tx.BotsTabSettings())
	tt.Frame()
	if !tt.HasText(tx.BotsUsageTokens(kit.FormatCompactTokenCount(182_400))) {
		t.Fatalf("expected 7-day usage on the Settings tab; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-page-settings", tt)
	nameField, ok := tt.AccessByRole(ui.RoleTextField, tx.BotsFieldName())
	if !ok {
		t.Fatalf("missing the name field; access=%v", tt.AccessAll())
	}
	tt.ClickAt(nameField.Bounds.X+nameField.Bounds.W/2, nameField.Bounds.Y+nameField.Bounds.H/2)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("Chief")
	tt.Frame()
	clickAccessCenter(t, tt, ui.RoleButton, tx.BotsSave())
	tt.Frame()
	if len(upserts) != 1 || upserts[0].ID != "b1" || upserts[0].Name != "Chief" {
		t.Fatalf("expected one rename upsert for b1, got %+v", upserts)
	}
	if upserts[0].DecidesFor != agentproto.BotDecidesAll || upserts[0].Confirmed {
		t.Fatalf("a rename must keep coverage and need no confirmation, got %+v", upserts[0])
	}

	// Delete asks first, then deletes.
	clickAccessCenter(t, tt, ui.RoleButton, tx.BotsDelete())
	tt.Frame()
	if !tt.HasText(tx.BotsDeleteConfirmTitle("Chief")) {
		t.Fatalf("expected the delete confirmation; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-delete-confirm", tt)
	if len(deletes) != 0 {
		t.Fatal("delete must wait for confirmation")
	}
	clickAccessCenter(t, tt, ui.RoleButton, tx.BotsDeleteAction())
	tt.Frame()
	if len(deletes) != 1 || deletes[0] != "b1" {
		t.Fatalf("expected agent.bots.delete for b1, got %v", deletes)
	}
}

func TestDesktopCreateBotDialog(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	seedPhoneBots(a, gw)
	var upserts []agentproto.BotUpsertInput
	gw.Handle("agent.bots.upsert", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in agentproto.BotUpsertInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, err
		}
		upserts = append(upserts, in)
		v := phoneTestBot("b9", in.Name, in.Role, agentproto.BotStateQuiet, "", in.AvatarSeed, 9)
		v.Template = in.Template
		return v, nil
	})
	tt.Frame()
	tt.Frame()

	// The empty sidebar section offers Create a bot.
	if !tt.HasText(tx.BotsEmptyHint()) {
		t.Fatalf("expected the empty Bots hint in the sidebar; texts=%v", tt.Texts())
	}
	clickAccessCenter(t, tt, ui.RoleButton, tx.BotsNewBotTooltip())
	tt.Frame()
	if !a.botsUI().Create.Open {
		t.Fatal("expected the sidebar + to open the create dialog")
	}
	if !tt.HasText(tx.BotsCreateDialogTitle()) || !tt.HasText(tx.BotsTemplateChief()) || !tt.HasText(tx.BotsTemplateBlank()) {
		t.Fatalf("expected the dialog title and both templates; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-create", tt)
	prev := a.prefs.Interface.Scheme
	a.prefs.Interface.Scheme = 2
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-create-dark", tt)
	a.prefs.Interface.Scheme = prev
	tt.Frame()

	// Chief of staff is the default for a first bot; switching to Blank
	// clears the name it filled in.
	if a.botsUI().Create.Template != agentproto.BotTemplateChiefOfStaff || a.botsUI().Create.Name != tx.BotsTemplateChief() {
		t.Fatalf("expected the Chief of staff template first, got %q %q", a.botsUI().Create.Template, a.botsUI().Create.Name)
	}
	clickAccessCenter(t, tt, ui.RoleButton, tx.BotsTemplateBlank())
	if a.botsUI().Create.Template != agentproto.BotTemplateBlank || a.botsUI().Create.Name != "" {
		t.Fatalf("expected Blank to clear the template name, got %q %q", a.botsUI().Create.Template, a.botsUI().Create.Name)
	}
	if btn, _ := tt.AccessByRole(ui.RoleButton, tx.BotsCreateAction()); !btn.Disabled {
		t.Fatal("Create must stay disabled without a name")
	}
	clickAccessCenter(t, tt, ui.RoleButton, tx.BotsTemplateChief())
	clickAccessCenter(t, tt, ui.RoleButton, tx.BotsCreateAction())
	tt.Frame()
	if len(upserts) != 1 {
		t.Fatalf("expected one upsert, got %d", len(upserts))
	}
	in := upserts[0]
	if in.Name != tx.BotsTemplateChief() || in.Template != agentproto.BotTemplateChiefOfStaff || in.DecidesFor != agentproto.BotDecidesAll ||
		in.RuntimeMode != agentproto.RuntimeModeWorkspaceWrite || !in.Enabled || in.AvatarSeed == 0 {
		t.Fatalf("unexpected create input %+v", in)
	}
	if agentproto.EngineForProfile(in.Profile) != agentproto.EngineCodex {
		t.Fatalf("expected codex as the default engine, got %+v", in.Profile)
	}
	if a.botsUI().Create.Open {
		t.Fatal("expected the dialog to close after create")
	}
	if got := phoneFocusedChatSession(a); got != "chat-b9" {
		t.Fatalf("expected the new bot chat to open, got %q", got)
	}
}

// botRoutineHistoryTurn is one routine run in a bot chat's history: the
// routine row, the work, the reply, and the report the turn ended with.
func botRoutineHistoryTurn(turnID string, at time.Time, status, headline, details string, sessionIDs ...string) agentproto.HydrateTurn {
	ms := at.UnixMilli()
	return agentproto.HydrateTurn{
		TurnID: turnID, Status: "completed",
		Items: []agentproto.TurnItem{
			{ID: turnID + "-routine", Kind: agentproto.TurnItemKindNotification, Source: agentproto.TurnItemSourceBotRoutine,
				Status: "completed", Text: "Morning brief", Output: "Look at my sessions and tell me what changed.", StartedAtMs: ms},
			{ID: turnID + "-cmd", Kind: "command", Status: "completed", Command: "git log --oneline -5", StartedAtMs: ms, CompletedAtMs: ms + 800},
			{ID: turnID + "-tool", Kind: "mcp_tool", Status: "completed", ToolServer: "kong-ctrlmcp", ToolName: "bot_report", StartedAtMs: ms + 900},
			{ID: turnID + "-reply", Kind: "assistant", Status: "completed", Text: "Reply for " + headline, CompletedAtMs: ms + 1000},
			{ID: turnID + "-report", Kind: "scheduler_event", Status: "completed", SchedulerEvent: &agentproto.SchedulerEventMeta{
				Module: agentproto.SchedulerModuleBot, EventKind: agentproto.BotEventReport, Title: headline, Detail: details,
				TargetTurnID: turnID, CreatedAtMs: ms + 1100,
				Bot: &agentproto.BotEventDetail{BotID: "b1", Status: status, Headline: headline, Details: details,
					SessionIDs: sessionIDs, RoutineID: "routine-1", RoutineTitle: "Morning brief"},
			}},
		},
	}
}

func TestDesktopBotChatFoldsRoutineWorkUnderReports(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	chief := phoneTestBot("b1", "Chief of staff", "Keeps watch over all your work", agentproto.BotStateNeedsYou, "Release is blocked on your review", 0x5eed01, 1)
	chief.AttentionCount = 1
	seedBotsWithWork(a, gw, nil, chief)
	day := time.Now()
	at := func(h int) time.Time { return time.Date(day.Year(), day.Month(), day.Day(), h, 0, 0, 0, time.Local) }
	history := []agentproto.HydrateTurn{
		{TurnID: "t0", Status: "completed", Items: []agentproto.TurnItem{
			{ID: "t0-user", Kind: "user", Status: "completed", Text: "Check on the release every hour.", StartedAtMs: at(7).UnixMilli()},
			{ID: "t0-reply", Kind: "assistant", Status: "completed", Text: "I added an hourly routine and will tell you when something needs you."},
		}},
		botRoutineHistoryTurn("t1", at(8), agentproto.BotReportNothing, "Nothing new since 7:00", ""),
		botRoutineHistoryTurn("t2", at(9), agentproto.BotReportNothing, "Still quiet", ""),
		botRoutineHistoryTurn("t3", at(10), agentproto.BotReportNeedsYou, "Release is blocked on your review",
			"The release script fix is ready.\n\n- Tests pass\n- One question about the changelog", "sess-1"),
		botRoutineHistoryTurn("t4", at(11), agentproto.BotReportUpdate, "Two PRs merged overnight", ""),
	}
	gw.Handle("agent.session.attach", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var req struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(params, &req)
		sess, _ := a.chatCtrl().AgentFindSessionAny(kit.QualifyServerEntityID(localServerID, req.SessionID))
		return agentproto.HydrateResult{Session: sess, LastSeq: 9, Turns: history}, nil
	})
	tt.Frame()
	tt.Frame()
	a.chatCtrl().BindWorkspaceSession(kit.QualifyServerEntityID(localServerID, "chat-b1"), "")
	for i := 0; i < 6; i++ {
		tt.Frame()
	}
	if !tt.HasText(tx.BotQuietManyFmt("2", agentSentClock(at(8).Add(1100*time.Millisecond)), agentSentClock(at(9).Add(1100*time.Millisecond)))) {
		t.Fatalf("expected one quiet row for the two quiet runs; texts=%v", tt.Texts())
	}
	for _, want := range []string{"Release is blocked on your review", "Two PRs merged overnight", tx.BotReportNeedsYou() + " · Morning brief", "Fix the release script"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q; texts=%v", want, tt.Texts())
		}
	}
	for _, hidden := range []string{"Reply for Release is blocked on your review", "Routine: Morning brief", "bot_report", "Still quiet"} {
		if tt.HasText(hidden) {
			t.Fatalf("folded content %q is visible; texts=%v", hidden, tt.Texts())
		}
	}
	if !tt.HasText("I added an hourly routine and will tell you when something needs you.") {
		t.Fatalf("a user turn must render as usual; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-chat-reports", tt)
	a.prefs.Interface.Scheme = 2
	tt.Frame()
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-chat-reports-dark", tt)
	a.prefs.Interface.Scheme = 1
	tt.Frame()

	// Show work on the needs_you card brings back that turn's work only.
	var showWork []ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Name == tx.BotReportShowWork() && info.Bounds.W > 0 {
			showWork = append(showWork, info)
		}
	}
	if len(showWork) != 2 {
		t.Fatalf("expected Show work on the two visible cards, got %d", len(showWork))
	}
	tt.ClickAt(showWork[0].Bounds.X+showWork[0].Bounds.W/2, showWork[0].Bounds.Y+showWork[0].Bounds.H/2)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("Reply for Release is blocked on your review") || tt.HasText("Reply for Two PRs merged overnight") {
		t.Fatalf("Show work must open only its own turn; texts=%v", tt.Texts())
	}
	if !tt.HasText(tx.BotReportHideWork()) {
		t.Fatalf("expected Hide work on the open card; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-chat-report-open", tt)

	// Show each lists the quiet reports.
	clickAccessCenter(t, tt, ui.RoleButton, tx.BotQuietShowEach())
	tt.Frame()
	tt.Frame()
	if !tt.HasText("Still quiet") || !tt.HasText("Nothing new since 7:00") || !tt.HasText(tx.BotQuietCollapse()) {
		t.Fatalf("expected the quiet reports one by one; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-chat-quiet-open", tt)

	// A linked session chip opens that session.
	clickAccessCenter(t, tt, ui.RoleButton, "Fix the release script")
	tt.Frame()
	tt.Frame()
	if got := phoneFocusedChatSession(a); got != kit.QualifyServerEntityID(localServerID, "sess-1") && got != "sess-1" {
		t.Fatalf("the session chip opened %q", got)
	}
}

// agentSentClock formats a timeline time the way report rows show it today.
func agentSentClock(at time.Time) string { return at.Local().Format("15:04") }

func TestDesktopBotRoutinesTab(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	chief := phoneTestBot("b1", "Chief of staff", "Keeps watch over all your work", agentproto.BotStateQuiet, "", 0x5eed01, 1)
	seedBotsWithWork(a, gw, nil, chief)
	var tasks []agentproto.ScheduledTask
	gw.Handle("agent.scheduled_tasks.list", func(context.Context, string, json.RawMessage) (any, error) {
		return agentproto.ScheduledTaskListResult{Tasks: tasks, TimeZone: "UTC"}, nil
	})
	var upserts []agentproto.ScheduledTaskUpsertInput
	gw.Handle("agent.scheduled_tasks.upsert", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in agentproto.ScheduledTaskUpsertInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, err
		}
		upserts = append(upserts, in)
		task := agentproto.ScheduledTask{
			ID: "task-1", BotID: in.BotID, Title: in.Title, Prompt: in.Prompt, Enabled: in.Enabled,
			ProjectID: "proj-b1", SessionID: "chat-b1", ThreadMode: agentproto.ScheduledThreadModeContinue,
			Schedule:  agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeFixedTime, TimeOfDay: "09:00"},
			NextRunAt: agentproto.FormatScheduledISO(time.Now().Add(3 * time.Hour)), CreatedAt: agentproto.FormatScheduledISO(time.Now()),
		}
		tasks = []agentproto.ScheduledTask{task}
		return map[string]any{"task": task}, nil
	})
	var toggles []agentproto.ScheduledTaskSetEnabledInput
	gw.Handle("agent.scheduled_tasks.set_enabled", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in agentproto.ScheduledTaskSetEnabledInput
		_ = json.Unmarshal(params, &in)
		toggles = append(toggles, in)
		tasks[0].Enabled = in.Enabled
		return map[string]any{"task": tasks[0]}, nil
	})
	tt.Frame()
	tt.Frame()
	a.openBotPage(kit.QualifyServerEntityID(localServerID, "chat-b1"))
	tt.Frame()
	tt.Frame()
	clickRightmostNamed(t, tt, tx.BotsTabRoutines())
	tt.Frame()
	tt.Frame()
	if !tt.HasText(tx.BotsRoutinesEmpty()) {
		t.Fatalf("expected the empty routines note; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-routines-empty", tt)

	// Add routine opens the editor over the bot page, preset for the bot.
	clickRightmostNamed(t, tt, tx.BotsAddRoutine())
	tt.Frame()
	tt.Frame()
	if !tt.HasText(tx.BotsRoutineEditorTitle("Chief of staff")) || !tt.HasText(tx.BotsRoutineWhere()) || !tt.HasText(tx.BotsRoutineChatModelHint()) {
		t.Fatalf("expected the routine editor; texts=%v", tt.Texts())
	}
	for _, hidden := range []string{tx.SchedTaskFieldProject(), tx.SchedTaskFieldThread(), tx.SchedTaskFieldDestination(), tx.DevicePlacementTitle()} {
		if tt.HasText(hidden) {
			t.Fatalf("a routine's bot fixes %q; texts=%v", hidden, tt.Texts())
		}
	}
	if !tt.HasText(tx.BotsTabRoutines()) {
		t.Fatal("the editor must open over the bot page, not in Settings")
	}
	name, ok := tt.AccessByRole(ui.RoleTextField, tx.SchedTaskFieldName())
	if !ok {
		t.Fatalf("missing the name field; access=%v", tt.AccessAll())
	}
	tt.ClickAt(name.Bounds.X+name.Bounds.W/2, name.Bounds.Y+name.Bounds.H/2)
	tt.Frame()
	tt.Type("Morning brief")
	prompt, ok := tt.AccessByRole(ui.RoleTextField, tx.SchedTaskFieldPrompt())
	if !ok {
		t.Fatalf("missing the prompt field; access=%v", tt.AccessAll())
	}
	tt.ClickAt(prompt.Bounds.X+prompt.Bounds.W/2, prompt.Bounds.Y+prompt.Bounds.H/2)
	tt.Frame()
	tt.Type("Write my morning brief.")
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-routine-editor", tt)
	a.prefs.Interface.Scheme = 2
	tt.Frame()
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-routine-editor-dark", tt)
	a.prefs.Interface.Scheme = 1
	tt.Frame()

	// Starts new work shows the model fields with the bot model hint.
	clickRightmostNamed(t, tt, tx.BotsRoutineAsWork())
	tt.Frame()
	tt.Frame()
	if !tt.HasText(tx.BotsRoutineEngineHint()) || tt.HasText(tx.BotsRoutineChatModelHint()) {
		t.Fatalf("expected model fields for new work; texts=%v", tt.Texts())
	}
	clickRightmostNamed(t, tt, tx.BotsRoutineInChat())
	tt.Frame()
	clickRightmostNamed(t, tt, tx.BotsAddRoutine())
	for i := 0; i < 6; i++ {
		tt.Frame()
	}
	if len(upserts) != 1 {
		t.Fatalf("expected one upsert, got %+v", upserts)
	}
	in := upserts[0]
	if in.BotID != "b1" || in.Title != "Morning brief" || in.ThreadMode != agentproto.ScheduledThreadModeContinue ||
		in.ProjectID != "" || in.Engine != "" || in.DeviceRequirements != nil || !in.UseDefaultDevice {
		t.Fatalf("routine upsert = %+v, want b1 in the chat on the bot's model", in)
	}
	if tt.HasText(tx.BotsRoutineEditorTitle("Chief of staff")) {
		t.Fatalf("the editor must close after saving; texts=%v", tt.Texts())
	}

	// The new routine is listed with where it runs and its schedule.
	if !tt.HasText("Morning brief") || !tt.HasText(tx.BotsRoutineInChat()) {
		t.Fatalf("expected the routine row; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-routines-list", tt)
	clickAccessCenter(t, tt, ui.RoleSwitch, tx.SchedTaskEnableLabelFmt("Morning brief"))
	for i := 0; i < 4; i++ {
		tt.Frame()
	}
	if len(toggles) != 1 || toggles[0].ID != "task-1" || toggles[0].Enabled {
		t.Fatalf("expected the switch to pause task-1, got %+v", toggles)
	}
	if !tt.HasText(tx.SchedTaskStatusPaused()) {
		t.Fatalf("a paused routine says so; texts=%v", tt.Texts())
	}

	// Delete asks first, then removes the routine.
	var deletes []string
	gw.Handle("agent.scheduled_tasks.delete", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in agentproto.ScheduledTaskDeleteInput
		_ = json.Unmarshal(params, &in)
		deletes = append(deletes, in.ID)
		tasks = nil
		return map[string]any{"ok": true}, nil
	})
	clickAccessCenter(t, tt, ui.RoleButton, tx.SchedTaskDeleteAction())
	tt.Frame()
	if !tt.HasText(tx.SchedTaskDeleteConfirmTitleFmt("Morning brief")) || len(deletes) != 0 {
		t.Fatalf("delete must ask first; deletes=%v texts=%v", deletes, tt.Texts())
	}
	clickRightmostNamed(t, tt, tx.SchedTaskDeleteAction())
	for i := 0; i < 6; i++ {
		tt.Frame()
	}
	if len(deletes) != 1 || deletes[0] != "task-1" {
		t.Fatalf("expected task-1 deleted, got %v", deletes)
	}
	if !tt.HasText(tx.BotsRoutinesEmpty()) || tt.HasText(tx.SchedTaskDeleteConfirmTitleFmt("Morning brief")) {
		t.Fatalf("expected the empty list with the dialog closed; texts=%v", tt.Texts())
	}
}

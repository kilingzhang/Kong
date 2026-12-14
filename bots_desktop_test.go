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

// testAssistant is the assistant the desktop and phone tests seed.
func testAssistant(state, headline string) agentproto.BotView {
	v := phoneTestBot("b1", "Assistant", "", state, headline, 0x5eed01, 1)
	v.Main = true
	v.DecidesFor = agentproto.BotDecidesAll
	v.RuntimeMode = agentproto.RuntimeModeFullAccess
	v.Language = "en"
	v.HeartbeatTaskID = "task-heartbeat"
	return v
}

// assistantRoutines are the brief and the heartbeat a new assistant gets.
func assistantRoutines() []agentproto.ScheduledTask {
	now := time.Now()
	return []agentproto.ScheduledTask{
		{ID: "task-brief", BotID: "b1", Title: "Morning brief", Prompt: "Write my morning brief.", Enabled: true,
			ProjectID: "proj-b1", SessionID: "chat-b1", ThreadMode: agentproto.ScheduledThreadModeContinue,
			Schedule:  agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeFixedTime, TimeOfDay: "08:30"},
			NextRunAt: agentproto.FormatScheduledISO(now.Add(20 * time.Hour)), CreatedAt: agentproto.FormatScheduledISO(now.Add(-time.Hour))},
		{ID: "task-heartbeat", BotID: "b1", Title: "Heartbeat", Prompt: "Heartbeat. Go over what changed.", Enabled: true,
			ProjectID: "proj-b1", SessionID: "chat-b1", ThreadMode: agentproto.ScheduledThreadModeContinue,
			Schedule:  agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeInterval, EveryMs: agentproto.DefaultBotHeartbeatEveryMs},
			NextRunAt: agentproto.FormatScheduledISO(now.Add(12 * time.Minute)), CreatedAt: agentproto.FormatScheduledISO(now.Add(-time.Hour + time.Second))},
	}
}

// rightmostAccess finds the rightmost element named label, which is the one
// in the right panel when the sidebar shows the same words.
func rightmostAccess(tt *ui.Tester, label string) ui.AccessInfo {
	var best ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Name == label && info.Bounds.W > 0 && info.Bounds.X >= best.Bounds.X {
			best = info
		}
	}
	return best
}

func clickNamed(t *testing.T, tt *ui.Tester, role ui.Role, name string) {
	t.Helper()
	clickAccessCenter(t, tt, role, name)
	tt.Frame()
	tt.Frame()
}

// TestDesktopAssistantIntroStartsTheAssistant follows the first run: the Get
// started row, the introduction, and Start, which creates the assistant with
// its defaults and opens its chat.
func TestDesktopAssistantIntroStartsTheAssistant(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	seedPhoneBots(a, gw)
	var upserts []agentproto.BotUpsertInput
	gw.Handle("agent.bots.upsert", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in agentproto.BotUpsertInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, err
		}
		upserts = append(upserts, in)
		v := phoneTestBot("b9", in.Name, in.Role, agentproto.BotStateWorking, "", in.AvatarSeed, 9)
		v.Main = in.Main
		return v, nil
	})
	tt.Frame()
	tt.Frame()

	var row ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == tx.BotsAssistantName() && info.Description == tx.BotsAssistantGetStarted() {
			row = info
		}
	}
	if row.Bounds.W == 0 {
		t.Fatalf("missing the Get started row; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-assistant-get-started", tt)
	tt.ClickAt(row.Bounds.X+row.Bounds.W/2, row.Bounds.Y+row.Bounds.H/2)
	tt.Frame()
	tt.Frame()
	if !a.botsUI().Intro.Open {
		t.Fatal("Get started should open the introduction")
	}
	for _, want := range []string{tx.BotsIntroTitle(), tx.BotsIntroWatch(), tx.BotsIntroBrief(), tx.BotsIntroNeedsYou(), tx.BotsIntroStart()} {
		if !tt.HasText(want) {
			t.Fatalf("introduction misses %q; texts=%v", want, tt.Texts())
		}
	}
	if !tt.HasText(tx.BotsIntroFootnote(a.gwMgr().ServerLabel(localServerID), "Codex")) {
		t.Fatalf("introduction should say where it runs; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-assistant-intro", tt)
	a.prefs.Interface.Scheme = 2
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-assistant-intro-dark", tt)
	a.prefs.Interface.Scheme = 1
	tt.Frame()

	clickNamed(t, tt, ui.RoleButton, tx.BotsIntroStart())
	if len(upserts) != 1 {
		t.Fatalf("expected one upsert, got %d", len(upserts))
	}
	in := upserts[0]
	if !in.Main || in.Name != tx.BotsAssistantName() || in.Language != "en" || in.RuntimeMode != agentproto.RuntimeModeFullAccess ||
		in.DecidesFor != agentproto.BotDecidesAll || !in.Enabled || in.AvatarSeed == 0 || in.QuietHours != agentproto.DefaultBotQuietHours() {
		t.Fatalf("unexpected assistant input %+v", in)
	}
	if agentproto.EngineForProfile(in.Profile) != agentproto.EngineCodex {
		t.Fatalf("expected the default engine, got %+v", in.Profile)
	}
	if a.botsUI().Intro.Open {
		t.Fatal("the introduction should close after Start")
	}
	if got := phoneFocusedChatSession(a); got != "chat-b9" {
		t.Fatalf("expected the assistant chat to open, got %q", got)
	}
}

// TestDesktopAssistantStartsWithoutAnyProject covers a fresh install: the
// assistant needs no project, so its row shows before one is added, and its
// chat opens in the pane that otherwise asks for a folder.
func TestDesktopAssistantStartsWithoutAnyProject(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	seedBotHost(a, gw, nil, nil)
	gw.Handle("agent.bots.upsert", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in agentproto.BotUpsertInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, err
		}
		v := testAssistant(agentproto.BotStateWorking, "")
		v.AvatarSeed = in.AvatarSeed
		seedBotHost(a, gw, nil, nil, v)
		return v, nil
	})
	tt.Frame()
	tt.Frame()

	if !tt.HasText(tx.AgentNoProjectsHint()) || !tt.HasText(tx.AgentEmptyNoProjectTitle()) {
		t.Fatalf("expected the fresh install screen; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-assistant-fresh-install", tt)
	clickNamed(t, tt, ui.RoleButton, tx.BotsAssistantName())
	clickNamed(t, tt, ui.RoleButton, tx.BotsIntroStart())
	if got := phoneFocusedChatSession(a); got != "chat-b1" {
		t.Fatalf("expected the assistant chat to open, got %q", got)
	}
	tt.Frame()
	if tt.HasText(tx.AgentEmptyNoProjectTitle()) {
		t.Fatalf("the assistant chat should replace the folder prompt; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-assistant-fresh-install-chat", tt)
}

// TestDesktopAssistantActivityAndSettings covers the Activity panel and the
// settings behind its gear.
func TestDesktopAssistantActivityAndSettings(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	now := time.Now()
	assistant := testAssistant(agentproto.BotStateNeedsYou, "Release waits on you")
	assistant.AttentionCount, assistant.UnreadCount = 1, 1
	assistant.LatestReportStatus, assistant.LatestReportAt = agentproto.BotReportNeedsYou, now.Add(-10*time.Minute).UnixMilli()
	assistant.UsageTokens7d = 182_400
	assistant.Heartbeat = agentproto.BotHeartbeatStatus{LastAtMs: now.Add(-4 * time.Minute).UnixMilli(), ChecksToday: 18, WakesToday: 2}
	assistant.Watch = []agentproto.BotWatchItem{
		{ID: "w_pr", Text: "Check whether PR 12 merged", EveryMinutes: 60, AddedAtMs: now.Add(-2 * time.Hour).UnixMilli()},
		{ID: "w_rel", Text: "Tell me when the release session finishes", AddedAtMs: now.Add(-time.Hour).UnixMilli()},
	}
	assistant.RecentReports = []agentproto.BotReportSummary{
		{ID: "t3", TurnID: "t3", Status: agentproto.BotReportNeedsYou, Headline: "Release waits on you", RoutineTitle: "Heartbeat", AtMs: now.Add(-10 * time.Minute).UnixMilli(), Unread: true},
		{ID: "t2", TurnID: "t2", Status: agentproto.BotReportNothing, Headline: "Quiet", RoutineTitle: "Heartbeat", AtMs: now.Add(-3 * time.Hour).UnixMilli()},
		{ID: "t1", TurnID: "t1", Status: agentproto.BotReportUpdate, Headline: "Two PRs merged overnight", RoutineTitle: "Morning brief", AtMs: now.Add(-5 * time.Hour).UnixMilli()},
	}
	reviewer := phoneTestBot("b2", "Reviewer", "Reviews every PR", agentproto.BotStateQuiet, "", 0x5eed02, 2)
	seedBotsWithWork(a, gw, []agentproto.Session{
		{ID: "work-1", ProjectID: "proj-1", Title: "Triage flaky upload test", Status: "idle", BotID: "b1",
			UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineCodex}, UpdatedAt: now.Add(-time.Hour).UnixMilli()},
		{ID: "work-2", ProjectID: "proj-1", Title: "Bump the release notes", Status: "running", BotID: "b1",
			UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineCodex}, UpdatedAt: now.UnixMilli()},
	}, assistant, reviewer)
	tasks := assistantRoutines()
	gw.Handle("agent.scheduled_tasks.list", func(context.Context, string, json.RawMessage) (any, error) {
		return agentproto.ScheduledTaskListResult{Tasks: tasks, TimeZone: "UTC"}, nil
	})
	var toggles []agentproto.ScheduledTaskSetEnabledInput
	gw.Handle("agent.scheduled_tasks.set_enabled", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in agentproto.ScheduledTaskSetEnabledInput
		_ = json.Unmarshal(params, &in)
		toggles = append(toggles, in)
		for i := range tasks {
			if tasks[i].ID == in.ID {
				tasks[i].Enabled = in.Enabled
				return map[string]any{"task": tasks[i]}, nil
			}
		}
		return nil, nil
	})
	var routineUpserts []agentproto.ScheduledTaskUpsertInput
	gw.Handle("agent.scheduled_tasks.upsert", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in agentproto.ScheduledTaskUpsertInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, err
		}
		routineUpserts = append(routineUpserts, in)
		for i := range tasks {
			if tasks[i].ID == in.ID {
				tasks[i].Enabled = in.Enabled
				tasks[i].Schedule.TimeOfDay = in.Schedule.TimeOfDay
				tasks[i].UpdatedAt = agentproto.FormatScheduledISO(time.Now())
				return map[string]any{"task": tasks[i]}, nil
			}
		}
		return nil, nil
	})
	var upserts []agentproto.BotUpsertInput
	gw.Handle("agent.bots.upsert", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in agentproto.BotUpsertInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, err
		}
		upserts = append(upserts, in)
		v := assistant
		v.Name, v.Role, v.DecidesFor, v.UpdatedAt = in.Name, in.Role, in.DecidesFor, time.Now().UnixMilli()
		return v, nil
	})
	var watchRemovals []agentproto.BotWatchRemoveInput
	gw.Handle("agent.bots.watch.remove", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in agentproto.BotWatchRemoveInput
		_ = json.Unmarshal(params, &in)
		watchRemovals = append(watchRemovals, in)
		return map[string]any{"ok": true}, nil
	})
	var deletes []string
	gw.Handle("agent.bots.delete", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in agentproto.BotIDInput
		_ = json.Unmarshal(params, &in)
		deletes = append(deletes, in.ID)
		return map[string]any{"ok": true}, nil
	})
	gw.Handle("agent.bots.instructions.get", func(context.Context, string, json.RawMessage) (any, error) {
		return agentproto.BotInstructionsResult{Text: "# Assistant\n\nTell me only what needs me.\n", Revision: 3}, nil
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

	// The assistant row leads the list and opens the chat.
	clickNamed(t, tt, ui.RoleButton, "Assistant")
	if got := phoneFocusedChatSession(a); got != "chat-b1" {
		t.Fatalf("expected the assistant chat in the pane, got %q", got)
	}
	for _, mode := range []string{tx.AgentSandboxWorkspaceWrite(), tx.AgentSandboxFullAccess()} {
		if tt.HasText(mode) {
			t.Fatalf("a bot chat's composer must not offer permissions (%q); texts=%v", mode, tt.Texts())
		}
	}

	// The header's Activity action opens Activity as a right panel tab.
	clickNamed(t, tt, ui.RoleButton, tx.BotsActivity())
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
	for _, want := range []string{
		tx.BotsActivityNeedsYou(), tx.BotsActivityRunning(), tx.BotsHeartbeat(), tx.BotsWatching(), tx.BotsActivityScheduled(), tx.BotsActivityDone(),
		"Release waits on you", "Bump the release notes", "Morning brief",
		tx.BotsHeartbeatLastQuiet(tx.SchedTaskRelativeAgo("4m")), tx.BotsHeartbeatToday(18, 2),
		tx.BotsIntervalScheduleLabel(tx.BotsEveryMinutes(15)) + " · " + tx.SchedTaskNextRunFmt(tx.SchedTaskRelativeIn("12m")),
		"Check whether PR 12 merged", tx.BotsEveryHours(1), "Tell me when the release session finishes", tx.BotsWatchOnChange(),
		"Two PRs merged overnight", "Triage flaky upload test", tx.BotsActivityAskToSchedule("Assistant"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("Activity misses %q; texts=%v", want, tt.Texts())
		}
	}
	hbMeta := tx.BotsIntervalScheduleLabel(tx.BotsEveryMinutes(15)) + " · " + tx.SchedTaskNextRunFmt(tx.SchedTaskRelativeIn("12m"))
	if countTestText(tt, hbMeta) != 1 || countTestText(tt, tx.BotsHeartbeat()) != 1 {
		t.Fatalf("the heartbeat must not repeat as a routine; texts=%v", tt.Texts())
	}
	needs := rightmostAccess(tt, tx.BotsActivityNeedsYou()).Bounds
	running := rightmostAccess(tt, tx.BotsActivityRunning()).Bounds
	heartbeat := rightmostAccess(tt, tx.BotsHeartbeat()).Bounds
	watching := rightmostAccess(tt, tx.BotsWatching()).Bounds
	scheduled := rightmostAccess(tt, tx.BotsActivityScheduled()).Bounds
	done := rightmostAccess(tt, tx.BotsActivityDone()).Bounds
	if !(needs.Y < running.Y && running.Y < heartbeat.Y && heartbeat.Y < watching.Y && watching.Y < scheduled.Y && scheduled.Y < done.Y) {
		t.Fatalf("Activity sections out of order: needs=%v running=%v heartbeat=%v watching=%v scheduled=%v done=%v",
			needs.Y, running.Y, heartbeat.Y, watching.Y, scheduled.Y, done.Y)
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-activity", tt)
	a.prefs.Interface.Scheme = 2
	tt.Frame()
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-activity-dark", tt)
	a.prefs.Interface.Scheme = 1
	tt.Frame()

	// The heartbeat's switch pauses it, and its menu only runs it now.
	clickNamed(t, tt, ui.RoleSwitch, tx.SchedTaskEnableLabelFmt(tx.BotsHeartbeat()))
	if len(toggles) != 1 || toggles[0].ID != "task-heartbeat" || toggles[0].Enabled {
		t.Fatalf("expected the switch to pause the heartbeat, got %+v", toggles)
	}
	hbMenu := rightmostAccess(tt, tx.BotsRoutineActions(tx.BotsHeartbeat()))
	tt.ClickAt(hbMenu.Bounds.X+hbMenu.Bounds.W/2, hbMenu.Bounds.Y+hbMenu.Bounds.H/2)
	tt.Frame()
	if got := tt.Menu(); len(got) != 1 || got[0] != tx.SchedTaskRunNowAction() {
		t.Fatalf("heartbeat menu = %q, want only Run now", got)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	// A watch item's button removes it.
	clickNamed(t, tt, ui.RoleButton, tx.BotsWatchRemoveItem("Tell me when the release session finishes"))
	if len(watchRemovals) != 1 || watchRemovals[0].ID != "b1" || watchRemovals[0].ItemID != "w_rel" {
		t.Fatalf("expected the release item removed, got %+v", watchRemovals)
	}

	// A routine's menu runs, edits, or deletes it.
	menuBtn := rightmostAccess(tt, tx.BotsRoutineActions("Morning brief"))
	if menuBtn.Bounds.W == 0 {
		t.Fatalf("missing the routine menu button; texts=%v", tt.Texts())
	}
	tt.ClickAt(menuBtn.Bounds.X+menuBtn.Bounds.W/2, menuBtn.Bounds.Y+menuBtn.Bounds.H/2)
	tt.Frame()
	if got := strings.Join(tt.Menu(), "|"); !strings.Contains(got, tx.SchedTaskRunNowAction()) || !strings.Contains(got, tx.SchedTaskEditAction()) || !strings.Contains(got, tx.SchedTaskDeleteAction()) {
		t.Fatalf("routine menu = %q", got)
	}
	if err := tt.ChooseMenuItem(tx.SchedTaskEditAction()); err != nil {
		t.Fatalf("choose Edit: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if !tt.HasText(tx.BotsRoutineEditorTitle("Assistant")) {
		t.Fatalf("Edit should open the routine editor; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-routine-editor", tt)
	clickNamed(t, tt, ui.RoleButton, tx.SchedTaskCancelAction())
	if tt.HasText(tx.BotsRoutineEditorTitle("Assistant")) {
		t.Fatal("Cancel should close the routine editor")
	}

	// The gear opens settings: brief, heartbeat, quiet hours, and pause.
	clickNamed(t, tt, ui.RoleButton, tx.BotsSettings())
	for _, want := range []string{tx.BotsSettingsBrief(), tx.BotsHeartbeat(), tx.BotsSettingsHeartbeatDesc(), tx.BotsQuietHours(), tx.BotsQuietHoursDesc(), tx.BotsPause(), tx.BotsSettingsAdvanced()} {
		if !tt.HasText(want) {
			t.Fatalf("settings miss %q; texts=%v", want, tt.Texts())
		}
	}
	if tt.HasText(tx.BotsFieldRole()) || tt.HasText(tx.BotsInstructions()) {
		t.Fatalf("role and instructions wait under Advanced; texts=%v", tt.Texts())
	}
	// The heartbeat was paused above, so its interval waits until it is on again.
	if tt.HasText(tx.BotsEveryMinutes(15)) {
		t.Fatalf("a paused heartbeat hides its interval; texts=%v", tt.Texts())
	}
	clickNamed(t, tt, ui.RoleSwitch, tx.BotsHeartbeat())
	if !tt.HasText(tx.BotsEveryMinutes(15)) {
		t.Fatalf("the heartbeat's interval should show once it is on; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-settings", tt)
	a.prefs.Interface.Scheme = 2
	tt.Frame()
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-settings-dark", tt)
	a.prefs.Interface.Scheme = 1
	tt.Frame()

	// Rename, turn the brief off and the heartbeat back on, then save: the bot first, then the routines.
	nameField, ok := tt.AccessByRole(ui.RoleTextField, tx.BotsFieldName())
	if !ok {
		t.Fatalf("missing the name field; access=%v", tt.AccessAll())
	}
	tt.ClickAt(nameField.Bounds.X+nameField.Bounds.W/2, nameField.Bounds.Y+nameField.Bounds.H/2)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("Helper")
	tt.Frame()
	clickNamed(t, tt, ui.RoleSwitch, tx.BotsSettingsBrief())
	clickNamed(t, tt, ui.RoleButton, tx.BotsSave())
	for i := 0; i < 4; i++ {
		tt.Frame()
	}
	if len(upserts) != 1 || upserts[0].ID != "b1" || upserts[0].Name != "Helper" || upserts[0].DecidesFor != agentproto.BotDecidesAll || upserts[0].Confirmed {
		t.Fatalf("expected one rename upsert for b1 that keeps coverage, got %+v", upserts)
	}
	if len(routineUpserts) != 2 || routineUpserts[0].ID != "task-brief" || routineUpserts[0].Enabled ||
		routineUpserts[0].Schedule.TimeOfDay != "08:30" || !routineUpserts[0].RequireExisting || routineUpserts[0].BotID != "b1" {
		t.Fatalf("expected the brief turned off and kept otherwise, got %+v", routineUpserts)
	}
	if hb := routineUpserts[1]; hb.ID != "task-heartbeat" || !hb.Enabled || hb.Schedule.EveryMs != agentproto.DefaultBotHeartbeatEveryMs ||
		hb.Schedule.Type != agentproto.ScheduleTypeInterval || !hb.RequireExisting || hb.BotID != "b1" {
		t.Fatalf("expected the heartbeat back on its default interval, got %+v", hb)
	}

	// Back returns to Activity, and the gear opens settings again. The
	// pane header's action and the panel tab share its name, higher up.
	var back ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == tx.BotsActivity() && info.Bounds.Y > back.Bounds.Y {
			back = info
		}
	}
	tt.ClickAt(back.Bounds.X+back.Bounds.W/2, back.Bounds.Y+back.Bounds.H/2)
	tt.Frame()
	if !tt.HasText(tx.BotsActivityScheduled()) || tt.HasText(tx.BotsSettingsAdvanced()) {
		t.Fatalf("Back should return to Activity; texts=%v", tt.Texts())
	}
	clickNamed(t, tt, ui.RoleButton, tx.BotsSettings())

	// Advanced holds the role, the model, BOT.md, usage, and Delete.
	clickNamed(t, tt, ui.RoleButton, tx.BotsSettingsAdvanced())
	if ed, ok := tt.AccessByRole(ui.RoleTextField, tx.BotsInstructions()); !ok || !strings.Contains(ed.Value, "Tell me only what needs me.") {
		t.Fatalf("expected BOT.md under Advanced, got %q", ed.Value)
	}
	if !tt.HasText(tx.BotsUsageTokens(kit.FormatCompactTokenCount(182_400))) {
		t.Fatalf("expected 7-day usage under Advanced; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-settings-advanced", tt)
	editor, _ := tt.AccessByRole(ui.RoleTextField, tx.BotsInstructions())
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

	// Delete, at the end of Advanced, asks first, then deletes.
	for i := 0; i < 10; i++ {
		if btn := rightmostAccess(tt, tx.BotsDelete()); btn.Bounds.W > 0 && btn.Bounds.Y+btn.Bounds.H < 800 {
			break
		}
		// The right panel holds the right edge of the window.
		tt.Move(1180, 400)
		tt.Scroll(1180, 400, 0, 200)
		tt.Frame()
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-settings-advanced-end", tt)
	clickNamed(t, tt, ui.RoleButton, tx.BotsDelete())
	if len(deletes) != 0 || !tt.HasText(tx.BotsDeleteConfirmTitle("Helper")) {
		t.Fatalf("delete must ask first; deletes=%v texts=%v", deletes, tt.Texts())
	}
	clickNamed(t, tt, ui.RoleButton, tx.BotsDeleteAction())
	if len(deletes) != 1 || deletes[0] != "b1" {
		t.Fatalf("expected agent.bots.delete for b1, got %v", deletes)
	}

}

// TestDesktopNewBotFromTheAssistantMenu adds an extra bot from the assistant
// row's menu.
func TestDesktopNewBotFromTheAssistantMenu(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	seedPhoneBots(a, gw, testAssistant(agentproto.BotStateQuiet, ""))
	var upserts []agentproto.BotUpsertInput
	gw.Handle("agent.bots.upsert", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in agentproto.BotUpsertInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, err
		}
		upserts = append(upserts, in)
		return phoneTestBot("b9", in.Name, in.Role, agentproto.BotStateQuiet, "", in.AvatarSeed, 9), nil
	})
	tt.Frame()
	tt.Frame()
	row, ok := tt.AccessByRole(ui.RoleButton, "Assistant")
	if !ok {
		t.Fatalf("missing the assistant row; texts=%v", tt.Texts())
	}
	tt.RightClickAt(row.Bounds.X+row.Bounds.W/2, row.Bounds.Y+row.Bounds.H/2)
	tt.Frame()
	if got := strings.Join(tt.Menu(), "|"); strings.Contains(got, tx.BotsDelete()) || !strings.Contains(got, tx.BotsNewBot()) {
		t.Fatalf("assistant menu = %q, want New bot and no Delete", got)
	}
	if err := tt.ChooseMenuItem(tx.BotsNewBot()); err != nil {
		t.Fatalf("choose New bot: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if !a.botsUI().Create.Open || !tt.HasText(tx.BotsCreateDialogTitle()) {
		t.Fatalf("New bot should open the dialog; texts=%v", tt.Texts())
	}
	if btn, _ := tt.AccessByRole(ui.RoleButton, tx.BotsCreateAction()); !btn.Disabled {
		t.Fatal("Create must stay disabled without a name")
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-create", tt)
	a.prefs.Interface.Scheme = 2
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-create-dark", tt)
	a.prefs.Interface.Scheme = 1
	tt.Frame()
	name, ok := tt.AccessByRole(ui.RoleTextField, tx.BotsFieldName())
	if !ok {
		t.Fatalf("missing the name field; access=%v", tt.AccessAll())
	}
	tt.ClickAt(name.Bounds.X+name.Bounds.W/2, name.Bounds.Y+name.Bounds.H/2)
	tt.Frame()
	tt.Type("Reviewer")
	tt.Frame()
	clickNamed(t, tt, ui.RoleButton, tx.BotsCreateAction())
	if len(upserts) != 1 {
		t.Fatalf("expected one upsert, got %d", len(upserts))
	}
	in := upserts[0]
	if in.Main || in.Name != "Reviewer" || in.DecidesFor != agentproto.BotDecidesOwnWork || in.RuntimeMode != agentproto.RuntimeModeFullAccess ||
		in.Language != "en" || !in.Enabled || in.AvatarSeed == 0 || agentproto.EngineForProfile(in.Profile) != agentproto.EngineCodex {
		t.Fatalf("unexpected extra bot input %+v", in)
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
	assistant := testAssistant(agentproto.BotStateNeedsYou, "Release is blocked on your review")
	assistant.AttentionCount = 1
	seedBotsWithWork(a, gw, nil, assistant)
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

// TestDesktopBotChatSuggestions checks the empty assistant chat's
// suggestions and that one sends its prompt.
func TestDesktopBotChatSuggestions(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	seedBotsWithWork(a, gw, nil, testAssistant(agentproto.BotStateQuiet, ""))
	gw.Handle("agent.session.attach", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var req struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(params, &req)
		sess, _ := a.chatCtrl().AgentFindSessionAny(kit.QualifyServerEntityID(localServerID, req.SessionID))
		return agentproto.HydrateResult{Session: sess, LastSeq: 9}, nil
	})
	var sent []string
	gw.Handle("agent.turn.start", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in struct {
			Prompt string `json:"prompt"`
		}
		_ = json.Unmarshal(params, &in)
		sent = append(sent, in.Prompt)
		return map[string]any{"turn_id": "t-user"}, nil
	})
	tt.Frame()
	tt.Frame()
	a.chatCtrl().BindWorkspaceSession(kit.QualifyServerEntityID(localServerID, "chat-b1"), "")
	for i := 0; i < 6; i++ {
		tt.Frame()
	}
	for _, want := range []string{tx.BotsEmptyChatHint(), tx.BotsSuggestNeedsMe(), tx.BotsSuggestCI(), tx.BotsSuggestTests()} {
		if !tt.HasText(want) {
			t.Fatalf("empty bot chat misses %q; texts=%v", want, tt.Texts())
		}
	}
	if tt.HasText(tx.AgentEmptySessionReady()) {
		t.Fatalf("a bot chat must not show the plain empty label; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-chat-empty", tt)
	a.prefs.Interface.Scheme = 2
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-chat-empty-dark", tt)
	a.prefs.Interface.Scheme = 1
	tt.Frame()
	clickNamed(t, tt, ui.RoleButton, tx.BotsSuggestNeedsMe())
	for i := 0; i < 4; i++ {
		tt.Frame()
	}
	if len(sent) != 1 || !strings.Contains(sent[0], tx.BotsSuggestNeedsMe()) {
		t.Fatalf("a suggestion should send its prompt, sent=%q", sent)
	}

}

// TestDesktopBotChatLiveRun checks the one row a running routine shows in
// place of its steps, and Show work on it.
func TestDesktopBotChatLiveRun(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	assistant := testAssistant(agentproto.BotStateWorking, "")
	seedBotsWithWork(a, gw, nil, assistant)
	start := time.Now().Add(-90 * time.Second).UnixMilli()
	history := []agentproto.HydrateTurn{
		botRoutineHistoryTurn("t1", time.Now().Add(-3*time.Hour), agentproto.BotReportUpdate, "Two PRs merged overnight", ""),
		{TurnID: "t2", Status: "in_progress", Items: []agentproto.TurnItem{
			{ID: "t2-routine", Kind: agentproto.TurnItemKindNotification, Source: agentproto.TurnItemSourceBotRoutine,
				Status: "completed", Text: "Heartbeat", Output: "Heartbeat. Go over what changed.", StartedAtMs: start},
			{ID: "t2-cmd", Kind: "command", Status: "in_progress", Command: "gh run list --limit 5", StartedAtMs: start + 1000},
		}},
	}
	gw.Handle("agent.session.attach", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var req struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(params, &req)
		sess, _ := a.chatCtrl().AgentFindSessionAny(kit.QualifyServerEntityID(localServerID, req.SessionID))
		sess.Status = "running"
		return agentproto.HydrateResult{Session: sess, LastSeq: 9, Turns: history, ActiveTurnID: "t2"}, nil
	})
	tt.Frame()
	tt.Frame()
	a.chatCtrl().BindWorkspaceSession(kit.QualifyServerEntityID(localServerID, "chat-b1"), "")
	for i := 0; i < 6; i++ {
		tt.Frame()
	}
	live := "Heartbeat · " + tx.BotsLiveCommand()
	if !tt.HasText(live) {
		t.Fatalf("expected the live row %q; texts=%v", live, tt.Texts())
	}
	// The sidebar row says Working, once as its label and once as text; the
	// chat itself must not say it again.
	if tt.HasText("gh run list --limit 5") || countTestText(tt, tx.AgentWorkingLive()) > 2 || tt.HasText(tx.BotsSuggestNeedsMe()) || !tt.HasText("Two PRs merged overnight") {
		t.Fatalf("a running routine hides its steps and the suggestions; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-chat-live", tt)
	a.prefs.Interface.Scheme = 2
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-chat-live-dark", tt)
	a.prefs.Interface.Scheme = 1
	tt.Frame()
	var showWork ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Name == tx.BotReportShowWork() && info.Bounds.Y > showWork.Bounds.Y {
			showWork = info
		}
	}
	if showWork.Bounds.W == 0 {
		t.Fatalf("expected Show work on the live row; texts=%v", tt.Texts())
	}
	tt.ClickAt(showWork.Bounds.X+showWork.Bounds.W/2, showWork.Bounds.Y+showWork.Bounds.H/2)
	tt.Frame()
	tt.Frame()
	// Show work brings back the turn's work group, as any session shows it.
	if !tt.HasText(tx.BotReportHideWork()) || !tt.HasText(tx.AgentWorkingLive()) {
		t.Fatalf("Show work should bring back the running work; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-chat-live-open", tt)
}

// TestBotChatRaisesNoWorkingNotice checks that a bot chat starting a turn
// raises no "working" notice (pop-up, sound, system notification, Dock
// badge), while an ordinary session still does.
func TestBotChatRaisesNoWorkingNotice(t *testing.T) {
	a, gw, _, _ := newBotsDesktopTestApp(t)
	seedBotsWithWork(a, gw, nil, testAssistant(agentproto.BotStateWorking, ""))
	host := &shellHost{a: a}
	if _, ok := host.SessionNotifyTarget(kit.QualifyServerEntityID(localServerID, "chat-b1")); ok {
		t.Fatal("the assistant's chat must not raise a working notice")
	}
	if body, ok := host.SessionNotifyTarget(kit.QualifyServerEntityID(localServerID, "sess-1")); !ok || body != "Fix the release script" {
		t.Fatalf("an ordinary session's working notice = (%q, %v), want its title", body, ok)
	}
}

// botHelloTurn is a new assistant's first turn: the hidden hello prompt, a
// look at the sessions, and, once done, the hello itself.
func botHelloTurn(at time.Time, reply string) agentproto.HydrateTurn {
	ms := at.UnixMilli()
	turn := agentproto.HydrateTurn{TurnID: "t-hello", Status: "in_progress", Items: []agentproto.TurnItem{
		{ID: "t-hello-prompt", Kind: agentproto.TurnItemKindNotification, Source: agentproto.TurnItemSourceBotHello,
			Status: "completed", Text: "Hello", Output: "You were just started, and the user is looking at this chat. Say hello.", StartedAtMs: ms},
		{ID: "t-hello-tool", Kind: "mcp_tool", Status: "completed", ToolServer: "kong-ctrlmcp", ToolName: "session_list",
			StartedAtMs: ms + 400, CompletedAtMs: ms + 900},
	}}
	if reply != "" {
		turn.Status = "completed"
		turn.Items = append(turn.Items, agentproto.TurnItem{ID: "t-hello-reply", Kind: "assistant", Status: "completed", Text: reply, CompletedAtMs: ms + 6000})
	}
	return turn
}

// TestDesktopBotChatHello checks a new assistant's first turn: the hidden
// prompt never shows, the chat shows the bot at work, and the hello lands as
// a plain message with no report card.
func TestDesktopBotChatHello(t *testing.T) {
	const hello = "Hi, I'm Assistant. I keep an eye on your sessions on all your computers and tell you only what needs you. " +
		"I check in every 15 minutes and send a morning brief at 08:30.\n\nNothing needs you right now. What should I keep an eye on?"
	for _, tc := range []struct {
		name  string
		reply string
	}{{"running", ""}, {"done", hello}} {
		t.Run(tc.name, func(t *testing.T) {
			a, gw, tt, tx := newBotsDesktopTestApp(t)
			assistant := testAssistant(agentproto.BotStateQuiet, "")
			if tc.reply == "" {
				assistant.State = agentproto.BotStateWorking
			}
			seedBotsWithWork(a, gw, nil, assistant)
			turn := botHelloTurn(time.Now().Add(-8*time.Second), tc.reply)
			gw.Handle("agent.session.attach", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
				var req struct {
					SessionID string `json:"session_id"`
				}
				_ = json.Unmarshal(params, &req)
				sess, _ := a.chatCtrl().AgentFindSessionAny(kit.QualifyServerEntityID(localServerID, req.SessionID))
				res := agentproto.HydrateResult{Session: sess, LastSeq: 9, Turns: []agentproto.HydrateTurn{turn}}
				if tc.reply == "" {
					res.Session.Status = "running"
					res.ActiveTurnID = turn.TurnID
				}
				return res, nil
			})
			tt.Frame()
			tt.Frame()
			a.chatCtrl().BindWorkspaceSession(kit.QualifyServerEntityID(localServerID, "chat-b1"), "")
			for i := 0; i < 6; i++ {
				tt.Frame()
			}
			for _, hidden := range []string{"Hello", "You were just started, and the user is looking at this chat. Say hello.", tx.BotReportShowWork()} {
				if tt.HasText(hidden) {
					t.Fatalf("the hello turn shows %q; texts=%v", hidden, tt.Texts())
				}
			}
			if tc.reply == "" && !tt.HasText(tx.AgentWorkingLive()) {
				t.Fatalf("the chat should show the bot at work; texts=%v", tt.Texts())
			}
			if tc.reply != "" {
				if !tt.HasText("Nothing needs you right now. What should I keep an eye on?") {
					t.Fatalf("the hello should show as a message; texts=%v", tt.Texts())
				}
				// A settled hello is only its message: no steps or work row.
				if tt.HasText(tx.AgentWorkingLive()) || countTestText(tt, "session_list") > 0 || hasVisibleAccess(tt, "Listed sessions") {
					t.Fatalf("the settled hello shows its work; texts=%v", tt.Texts())
				}
			}
			savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-chat-hello-"+tc.name, tt)
			a.prefs.Interface.Language = "zh-Hans"
			tt.Frame()
			tt.Frame()
			savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-chat-hello-"+tc.name+"-zh", tt)
			a.prefs.Interface.Language = "en"
			a.prefs.Interface.Scheme = 2
			tt.Frame()
			tt.Frame()
			savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-chat-hello-"+tc.name+"-dark", tt)
		})
	}
}

// hasVisibleAccess reports whether an on-screen element is named name.
func hasVisibleAccess(tt *ui.Tester, name string) bool {
	for _, info := range tt.AccessAll() {
		if info.Name == name && info.Bounds.W > 0 {
			return true
		}
	}
	return false
}

// TestDesktopBotChatIsOnlyAConversation checks that a bot chat shows a plain
// conversation: no model, folder, or workspace tools, a placeholder that
// names the bot, and a message sent while the bot works steers that work.
func TestDesktopBotChatIsOnlyAConversation(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	seedBotsWithWork(a, gw, nil, testAssistant(agentproto.BotStateWorking, ""))
	start := time.Now().Add(-40 * time.Second).UnixMilli()
	history := []agentproto.HydrateTurn{
		botRoutineHistoryTurn("t1", time.Now().Add(-3*time.Hour), agentproto.BotReportUpdate, "Two PRs merged overnight", ""),
		{TurnID: "t2", Status: "in_progress", Items: []agentproto.TurnItem{
			{ID: "t2-routine", Kind: agentproto.TurnItemKindNotification, Source: agentproto.TurnItemSourceBotRoutine,
				Status: "completed", Text: "Morning brief", Output: "Write my morning brief.", StartedAtMs: start},
			{ID: "t2-cmd", Kind: "command", Status: "completed", Command: "kong session list", StartedAtMs: start + 1000},
			{ID: "t2-steer", Kind: "user", Phase: "steer", Text: "Move the brief to 9 from tomorrow", StartedAtMs: start + 20000},
			{ID: "t2-answer", Kind: "assistant", Status: "completed", Text: "Done. The brief runs at 09:00 from tomorrow.", StartedAtMs: start + 30000},
		}},
	}
	gw.Handle("agent.session.attach", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var req struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(params, &req)
		sess, _ := a.chatCtrl().AgentFindSessionAny(kit.QualifyServerEntityID(localServerID, req.SessionID))
		sess.Status = "running"
		return agentproto.HydrateResult{Session: sess, LastSeq: 9, Turns: history, ActiveTurnID: "t2"}, nil
	})
	var steered []string
	gw.Handle("agent.turn.steer", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in struct {
			Prompt string `json:"prompt"`
		}
		_ = json.Unmarshal(params, &in)
		steered = append(steered, in.Prompt)
		return map[string]any{"turn_id": "t2", "steered": true}, nil
	})
	tt.Frame()
	tt.Frame()
	a.chatCtrl().BindWorkspaceSession(kit.QualifyServerEntityID(localServerID, "chat-b1"), "")
	for i := 0; i < 6; i++ {
		tt.Frame()
	}
	placeholder := tx.BotsMessagePlaceholder("Assistant")
	if !tt.HasText(placeholder) || tt.HasText(tx.AgentComposerPlaceholder()) {
		t.Fatalf("the composer should invite a message to the bot; texts=%v", tt.Texts())
	}
	if tt.HasText("Default Model") {
		t.Fatalf("a bot chat shows no model picker; texts=%v", tt.Texts())
	}
	for _, tool := range []string{tx.WorkspaceForceRefreshTooltip(), tx.WorkspaceMenuTooltip(), tx.WorkspaceToggleTerminalTooltip(), tx.WorkspaceToggleChangesTooltip()} {
		if hasVisibleAccess(tt, tool) {
			t.Fatalf("a bot chat header shows the workspace tool %q", tool)
		}
	}
	for _, want := range []string{tx.BotsNewChat(), tx.BotsActivity()} {
		if !hasVisibleAccess(tt, want) {
			t.Fatalf("the bot chat header misses %q", want)
		}
	}
	// A message the user steered into the routine, and the reply, stay in
	// the conversation while the routine's own steps stay folded.
	for _, want := range []string{"Move the brief to 9 from tomorrow", "Done. The brief runs at 09:00 from tomorrow."} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in the running routine; texts=%v", want, tt.Texts())
		}
	}
	if tt.HasText("kong session list") {
		t.Fatalf("the routine's steps should stay folded; texts=%v", tt.Texts())
	}
	// Every message in a bot chat steers, so none is marked as one.
	if tt.HasText(tx.AgentSteeredBadge()) {
		t.Fatalf("a bot chat marks no message as steered; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-chat-steered", tt)

	inBounds, ok := tt.Find(placeholder)
	if !ok {
		t.Fatalf("missing the composer placeholder; texts=%v", tt.Texts())
	}
	tt.ClickAt(inBounds.X+16, inBounds.Y+inBounds.H/2)
	tt.Frame()
	tt.Type("Also skip weekends")
	tt.Frame()
	if hasVisibleAccess(tt, tx.AgentQueueButton()) {
		t.Fatalf("a bot chat offers no queue")
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-bot-chat-typing-while-working", tt)
	tt.Key(0, ui.KeyEnter)
	for i := 0; i < 4; i++ {
		tt.Frame()
	}
	if len(steered) != 1 || !strings.Contains(steered[0], "Also skip weekends") || gw.CallCount("agent.turn.enqueue") != 0 {
		t.Fatalf("a message sent while the bot works should steer it: steered=%q enqueued=%d", steered, gw.CallCount("agent.turn.enqueue"))
	}
}

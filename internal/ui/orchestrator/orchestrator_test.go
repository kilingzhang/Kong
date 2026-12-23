package orchestrator

import (
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/locales"
)

func TestParseOrchestratorCommands(t *testing.T) {
	act, pl, ex, ok := ParseOrchestratorCommand("/orc on auditor executor")
	if !ok || act != "enable" || pl != "auditor" || ex != "executor" {
		t.Fatalf("ParseOrchestratorCommand got (%q, %q, %q, %v)", act, pl, ex, ok)
	}
	act, _, _, ok = ParseOrchestratorCommand("/orchestrator off")
	if !ok || act != "disable" {
		t.Fatalf("ParseOrchestratorCommand disable got (%q, %v)", act, ok)
	}
	act, _, _, ok = ParseOrchestratorCommand("hello world")
	if ok {
		t.Fatalf("expected non-slash prompt to return ok=false, got (%q, %v)", act, ok)
	}
}

func TestResolveSchedulerEventCopyAndHelpers(t *testing.T) {
	tx := locales.In("en")
	title, detail := ResolveSchedulerEventCopy(tx, &agentproto.SchedulerEventMeta{
		EventKind:  "phase_handoff",
		ReasonCode: "plan_to_execute",
		Detail:     "# Headline Plan\nMore lines",
	}, "", "")
	if title != tx.SchedOrcEventPlanToExecTitle() || detail != "Headline Plan" {
		t.Fatalf("expected localized plan_to_execute copy, got title=%q detail=%q", title, detail)
	}
	swTitle, swDetail := ResolveSchedulerEventCopy(tx, &agentproto.SchedulerEventMeta{
		EventKind:  agentproto.EventKindProviderSwitch,
		FromPhase:  agentproto.EngineClaude,
		ToPhase:    agentproto.EngineCodex,
		ReasonCode: "user_switch",
	}, "", "")
	if swTitle == "" || swDetail == "" {
		t.Fatalf("expected localized provider switch copy, got title=%q detail=%q", swTitle, swDetail)
	}
	if ResourceMemoryLabel(2048) != "2.0 KiB" {
		t.Fatalf("ResourceMemoryLabel(2048) = %q", ResourceMemoryLabel(2048))
	}
	if got := HumanizeSoftGateNotice(tx, "Reached review cadence [plan review due]"); got != tx.SchedOrcSoftGateBanner() {
		t.Fatalf("HumanizeSoftGateNotice did not scrub leak: %q", got)
	}
	if !IsSchedulerHandoffPromptPrefix("[plan review due] 30 invocations") {
		t.Fatalf("expected IsSchedulerHandoffPromptPrefix to match")
	}
}

func TestResolveSchedulerEventCopyShowsDisplayText(t *testing.T) {
	tx := locales.In("en")
	wire := `<session_reference>{"session_id":"s-0","thread_id":"t-0","agent_type":"codex","server_id":"local","title":"排查设备卡死"}</session_reference>`
	title, detail := ResolveSchedulerEventCopy(tx, &agentproto.SchedulerEventMeta{
		EventKind: "goal_cleared",
		Title:     "Goal cleared",
		Detail:    "Goal removed for " + wire,
	}, wire, "")
	if title != tx.SchedGoalEventClearedTitle() || detail != "Goal removed for 排查设备卡死" {
		t.Fatalf("expected display text, got title=%q detail=%q", title, detail)
	}
	fallbackTitle, fallbackDetail := ResolveSchedulerEventCopy(tx, nil, wire, "Paused "+wire)
	if fallbackTitle != "排查设备卡死" || fallbackDetail != "Paused 排查设备卡死" {
		t.Fatalf("expected display text without meta, got title=%q detail=%q", fallbackTitle, fallbackDetail)
	}
	if strings.Contains(title+detail, "<session_reference>") {
		t.Fatalf("wire payload leaked: title=%q detail=%q", title, detail)
	}
}

func TestBotChatEventsReadInTheUsersLanguage(t *testing.T) {
	tx := locales.In("zh-Hans")
	for _, c := range []struct {
		kind, stored, want string
	}{
		{agentproto.BotEventNewChat, "New chat", tx.BotsStartedOver()},
		{agentproto.BotEventChatRecreated, "This chat was recreated after its session was lost", tx.BotsChatRecreated()},
	} {
		title, detail := ResolveSchedulerEventCopy(tx, &agentproto.SchedulerEventMeta{
			Module: agentproto.SchedulerModuleBot, EventKind: c.kind, Title: c.stored,
		}, c.stored, "")
		if title != c.want || detail != "" || title == c.stored {
			t.Fatalf("%s: title=%q detail=%q, want %q", c.kind, title, detail, c.want)
		}
	}
}

func TestAGoalPausedByItsHiveSaysSoInTheUsersLanguage(t *testing.T) {
	tx := locales.In("zh-Hans")
	_, detail := ResolveSchedulerEventCopy(tx, &agentproto.SchedulerEventMeta{EventKind: "goal_paused", Detail: agentproto.GoalPausedHiveEnded}, "", "")
	if detail != tx.RoomEndedLine() {
		t.Fatalf("detail = %q", detail)
	}
}

func TestSessionStatusLabel(t *testing.T) {
	tx := locales.In("en")
	if got := SessionStatusLabel(tx, "", "idle", false, 0, nil); got != tx.SchedOrcPhaseInactive() {
		t.Fatalf("inactive label = %q", got)
	}
	orc := &agentproto.OrchestratorState{Enabled: true, Phase: "execute"}
	if got := SessionStatusLabel(tx, "running", "running", true, 2, orc); got != tx.SchedOrcPhaseExecute() {
		t.Fatalf("execute label = %q", got)
	}
	if got := SessionStatusLabel(tx, "idle", "idle", true, 2, orc); got != tx.SchedOrcPhaseFinished() {
		t.Fatalf("finished label = %q", got)
	}
}

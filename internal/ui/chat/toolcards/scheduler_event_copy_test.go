package toolcards

import (
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/locales"
)

func TestAnAgentSwitchReadsInTheUsersLanguage(t *testing.T) {
	tx := locales.In("en")
	title, detail := ResolveSchedulerEventCopy(tx, &agentproto.SchedulerEventMeta{
		EventKind:  agentproto.EventKindProviderSwitch,
		FromPhase:  agentproto.EngineClaude,
		ToPhase:    agentproto.EngineCodex,
		ReasonCode: "user_switch",
	}, "", "")
	if title != tx.AgentProviderSwitchedFromToFmt(tx.ComposerEngineClaude(), tx.ComposerEngineCodex()) || detail != tx.AgentProviderSwitchHandoffFull() {
		t.Fatalf("title=%q detail=%q", title, detail)
	}
}

func TestMemoryLabelUsesBinaryUnits(t *testing.T) {
	if got := memoryLabel(2048); got != "2.0 KiB" {
		t.Fatalf("memoryLabel(2048) = %q", got)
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

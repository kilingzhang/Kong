package chat

import (
	"testing"

	"kong/internal/agentproto"
)

func botRoutineTurn(turnID, status, headline string, atMs int64) []*AgentRenderItem {
	return []*AgentRenderItem{
		{ID: turnID + "-routine", TurnID: turnID, Kind: agentproto.TurnItemKindNotification, Source: agentproto.TurnItemSourceBotRoutine, Text: "Morning brief"},
		{ID: turnID + "-cmd", TurnID: turnID, Kind: "command", Command: "git status", Status: "completed"},
		{ID: turnID + "-tool", TurnID: turnID, Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "bot_report", Status: "completed"},
		{ID: turnID + "-reply", TurnID: turnID, Kind: "assistant", Text: headline, Completed: true, Status: "completed"},
		{ID: turnID + "-report", TurnID: turnID, Kind: "scheduler_event", SchedulerEvent: &agentproto.SchedulerEventMeta{
			Module: agentproto.SchedulerModuleBot, EventKind: agentproto.BotEventReport, TargetTurnID: turnID, CreatedAtMs: atMs,
			Bot: &agentproto.BotEventDetail{BotID: "b1", Status: status, Headline: headline, RoutineTitle: "Morning brief"},
		}},
	}
}

func sources(items []*AgentRenderItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Kind + ":" + it.Source
	}
	return out
}

func TestProjectBotReportsFoldsWorkAndMergesQuietRuns(t *testing.T) {
	var items []*AgentRenderItem
	items = append(items, &AgentRenderItem{ID: "u1", TurnID: "t0", Kind: "user", Text: "What needs me?"})
	items = append(items, &AgentRenderItem{ID: "a1", TurnID: "t0", Kind: "assistant", Text: "Nothing yet.", Completed: true})
	items = append(items, botRoutineTurn("t1", agentproto.BotReportNothing, "Nothing new", 1000)...)
	items = append(items, botRoutineTurn("t2", agentproto.BotReportNothing, "Still nothing", 2000)...)
	items = append(items, botRoutineTurn("t3", agentproto.BotReportNeedsYou, "Release blocked", 3000)...)
	items = append(items, botRoutineTurn("t4", agentproto.BotReportNothing, "Quiet again", 4000)...)

	got := projectBotReports(items, nil, "")
	want := []string{"user:", "assistant:", "notification:" + botQuietRunSource, "notification:" + botReportCardSource, "notification:" + botQuietRunSource}
	if len(got) != len(want) {
		t.Fatalf("projection = %v, want %v", sources(got), want)
	}
	for i := range want {
		if sources(got)[i] != want[i] {
			t.Fatalf("projection = %v, want %v", sources(got), want)
		}
	}
	if run := got[2]; len(run.Folded) != 2 || run.StartedAtMs != 1000 || run.CompletedAtMs != 2000 {
		t.Fatalf("quiet run = %+v, want two reports from 1000 to 2000", run)
	}
	if card := got[3]; card.TurnID != "t3" || card.SchedulerEvent.Bot.Headline != "Release blocked" {
		t.Fatalf("card = %+v", card)
	}

	// Show work on the needs_you card brings its work back without the routine
	// row, the raw tool call, or the report event.
	open := map[string]bool{"t3": true}
	got = projectBotReports(items, open, "")
	var t3 []string
	for _, it := range got {
		if it.TurnID == "t3" {
			t3 = append(t3, it.ID)
		}
	}
	if len(t3) != 3 || t3[0] != "bot-report-t3-report" || t3[1] != "t3-cmd" || t3[2] != "t3-reply" {
		t.Fatalf("open turn rows = %v, want card, command, reply", t3)
	}

	// Showing a quiet run one by one keeps the row and lists its cards.
	open = map[string]bool{"quiet:t1": true}
	got = projectBotReports(items, open, "")
	if sources(got)[2] != "notification:"+botQuietRunSource || got[3].ID != "bot-report-t1-report" || got[4].ID != "bot-report-t2-report" {
		t.Fatalf("open quiet run = %v", sources(got))
	}
	if got[3].Source != botQuietCardSource || isBotTimelineRow(got[3]) {
		t.Fatalf("a listed quiet card must stay in the row's display turn: %+v", got[3])
	}

	// Opening one quiet card's work keeps the run whole and lists the work
	// under that card.
	open = map[string]bool{"quiet:t1": true, "t1": true}
	got = projectBotReports(items, open, "")
	runs := 0
	for _, it := range got {
		if it.Source == botQuietRunSource {
			runs++
			if it.TurnID == "t1" && len(it.Folded) != 2 {
				t.Fatalf("the run split when its work opened: %d cards", len(it.Folded))
			}
		}
	}
	if runs != 2 || got[3].ID != "bot-report-t1-report" || got[4].TurnID != "t1" || got[4].Source == botQuietCardSource {
		t.Fatalf("open quiet card work = %v", sources(got))
	}
	open = map[string]bool{"t1": true}
	if got = projectBotReports(items, open, ""); sources(got)[2] != "notification:"+botQuietRunSource || got[3].Source != botReportCardSource || got[3].TurnID != "t3" {
		t.Fatalf("a folded run must hide its opened work too: %v", sources(got))
	}

	// The active turn has no report yet and renders as usual.
	running := append(items[:2:2], botRoutineTurn("t9", agentproto.BotReportUpdate, "x", 9000)[:2]...)
	got = projectBotReports(running, nil, "t9")
	if len(got) != len(running) {
		t.Fatalf("active turn was folded: %v", sources(got))
	}
}

func TestProjectBotReportsLeavesOtherChatsAlone(t *testing.T) {
	items := []*AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Text: "hi"},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Text: "hello", Completed: true},
	}
	got := projectBotReports(items, nil, "")
	if len(got) != 2 || &got[0] != &items[0] {
		t.Fatalf("projection changed a chat without reports: %v", sources(got))
	}
}

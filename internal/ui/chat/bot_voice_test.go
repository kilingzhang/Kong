package chat

import (
	"testing"

	"kong/internal/agentproto"
)

func voiceEvent(id, turnID, text, path string) *AgentRenderItem {
	return &AgentRenderItem{ID: id, TurnID: turnID, Kind: "scheduler_event", SchedulerEvent: &agentproto.SchedulerEventMeta{
		Module: agentproto.SchedulerModuleBot, EventKind: agentproto.BotEventVoice, TargetTurnID: turnID, CreatedAtMs: 1000,
		Bot: &agentproto.BotEventDetail{BotID: "b1", Text: text, Voice: &agentproto.BotSpoken{Path: path, DurationMs: 2000}},
	}}
}

func TestARecordingStandsUnderTheReplyItReads(t *testing.T) {
	say := func(id, turnID, text string) *AgentRenderItem {
		return &AgentRenderItem{ID: id, TurnID: turnID, Kind: "assistant", Text: text, Completed: true, Status: "completed"}
	}
	items := []*AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Text: "hi"}, say("a1", "t1", "Hey you"),
		{ID: "u2", TurnID: "t2", Kind: "user", Text: "still there?"}, say("a2", "t2", "Yes!"),
		voiceEvent("v1", "t1", "Hey you", "/v/1.m4a"), voiceEvent("v2", "t2", "Yes!", "/v/2.m4a"),
		voiceEvent("v0", "gone", "older", "/v/0.m4a"), voiceEvent("v3", "t2", "no file", ""),
	}
	var got []string
	for _, it := range projectBotTurns(items, "") {
		switch {
		case it.Source == botVoiceSource:
			got = append(got, it.SchedulerEvent.Bot.Voice.Path)
		case it.Text != "":
			got = append(got, it.Text)
		}
	}
	want := []string{"hi", "Hey you", "/v/1.m4a", "still there?", "Yes!", "/v/2.m4a"}
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
}

func TestAStepThatSpoke(t *testing.T) {
	step := func(server, status, result string) *AgentRenderItem {
		return &AgentRenderItem{Kind: "mcp_tool", ToolServer: server, ToolName: agentproto.CtrlMCPToolBotVoice, Status: status, Completed: true, Output: result}
	}
	ok := `{"path":"/v/1.m4a","words":"Good night","duration_ms":1800,"levels":[1,9]}`
	s := botSpoken(step("kong-ctrlmcp-direct", "completed", ok))
	if s == nil || s.Path != "/v/1.m4a" || s.Words != "Good night" || s.DurationMs != 1800 || len(s.Levels) != 2 {
		t.Fatalf("spoken = %+v", s)
	}
	if got := botReaction([]AgentTurnSegment{{TraceItems: []*AgentRenderItem{step("kong-ctrlmcp-direct", "completed", ok)}}}, ""); got != "" {
		t.Errorf("speaking counts as work: %q", got)
	}
	felt := step("kong-ctrlmcp-direct", "completed", "{}")
	felt.ToolName = agentproto.CtrlMCPToolBotLife
	if got := botReaction([]AgentTurnSegment{{TraceItems: []*AgentRenderItem{felt}}}, ""); got != "" {
		t.Errorf("a feeling counts as work: %q", got)
	}
	for name, it := range map[string]*AgentRenderItem{
		"failed":         step("kong-ctrlmcp-direct", "failed", ok),
		"changed a mode": step("kong-ctrlmcp-direct", "completed", `{"when":"always"}`),
		"not Kong's":     step("somebody", "completed", ok),
	} {
		if s := botSpoken(it); s != nil {
			t.Errorf("%s: %+v", name, s)
		}
	}
}

func TestTheLanguageANoteIsHeardIn(t *testing.T) {
	user := func(texts ...string) (out []*AgentRenderItem) {
		for _, s := range texts {
			out = append(out, &AgentRenderItem{Kind: "user", Text: s}, &AgentRenderItem{Kind: "assistant", Text: "你好"})
		}
		return out
	}
	for _, tc := range []struct {
		items []*AgentRenderItem
		app   string
		want  string
	}{
		{nil, "en", ""},
		{nil, "zh-Hans", "zh-CN"},
		{user("到家了", "ok"), "en", "zh-CN"},
		{user("今日は疲れた"), "zh-Hans", "ja-JP"},
		{user("안녕"), "en", "ko-KR"},
		{user("到家了", "a", "b", "c", "d", "e", "f"), "en", ""},
	} {
		if got := noteLocale(tc.items, tc.app); got != tc.want {
			t.Errorf("%d messages, app %s: got %q, want %q", len(tc.items), tc.app, got, tc.want)
		}
	}
}

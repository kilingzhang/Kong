//go:build !ios && !android

package room

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

func opts(names ...string) []agentproto.ModelOption {
	var out []agentproto.ModelOption
	for _, n := range names {
		out = append(out, agentproto.ModelOption{Model: n, SupportedEfforts: []string{"low", "high"}, ServiceTiers: []string{"standard"}})
	}
	return out
}

// TestAMemberIsAnAgentOfItsComputer: agents and models come from the
// member's own computer; what is not there is refused with what is, before
// any member starts (docs/specs/hive.md 4.1, 4.9).
func TestAMemberIsAnAgentOfItsComputer(t *testing.T) {
	h := newFakeHost(t, "lead")
	lead := h.sessions["lead"]
	lead.ProjectID = "p1"
	lead.UserSelection = agentproto.NewUserSelectionProfile("codex", "house-model", "xhigh", "fast")
	pcs := &fakeComputers{
		reach:   map[string]bool{"win": true, "mac": true},
		blocked: map[string]string{"mac": "Kong's file access is switched off there"},
		agents:  map[string][]string{"": {"codex", "claude"}, "win": {"codex", "kimi"}},
		models:  map[string][]agentproto.ModelOption{"/claude": opts("opus", "sonnet"), "/codex": opts("gpt-5.5"), "win/kimi": opts("k2")},
	}
	m := moduleWith(t, h, Options{Computers: pcs})
	st := &starts{h: h}
	m.startMember = st.start
	try := func(with string) error {
		t.Helper()
		_, err := m.HandleTool(context.Background(), "lead", ToolOpen, json.RawMessage(`{"title":"x","goal":"y","files":"shared","with":[{"agent":"codex"},`+with+`]}`))
		return err
	}
	for with, says := range map[string]string{
		`{"agent":"kimi"}`:                                               "which has codex, claude",
		`{"agent":"claude","computer":"win"}`:                            "claude is not installed on win, which has codex, kimi",
		`{"agent":"claude","model":"k2"}`:                                "it has opus, sonnet",
		`{"agent":"kimi","model":"opus","computer":"win"}`:               "it has k2",
		`{"agent":"claude","model":"opus","reasoning_effort":"extreme"}`: "low, high",
		`{"agent":"claude","model":"opus","service_tier":"fast"}`:        "no fast speed",
		`{"agent":"codex","computer":"mac"}`:                             "mac cannot hold a member: Kong's file access",
		`{"agent":"codex","computer":"away"}`:                            "out of reach",
	} {
		if err := try(with); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s gives %v, want it to say %q", with, err, says)
		}
	}
	if len(st.calls) != 0 {
		t.Fatalf("refused rooms started %+v", st.calls)
	}

	call(t, m, "lead", ToolOpen, `{"title":"x","goal":"y","files":"shared","with":[{},{"computer":"win"},{"agent":"kimi","model":"k2","reasoning_effort":"high","computer":"win"}]}`)
	want := []With{
		// The opener's own agent, just as it runs, listed or not.
		{Agent: "codex", Model: "house-model", ReasoningEffort: "xhigh", ServiceTier: "fast"},
		// Elsewhere its model may not be there, so the default runs.
		{Agent: "codex", Computer: "win"},
		{Agent: "kimi", Model: "k2", ReasoningEffort: "high", Computer: "win"},
	}
	if len(st.calls) != len(want) {
		t.Fatalf("started %+v", st.calls)
	}
	for i, w := range want {
		if st.calls[i].with != w {
			t.Errorf("member %d started as %+v, want %+v", i, st.calls[i].with, w)
		}
	}
}

// TestARoomStoredWithAKindOfWorkStillOpens: rooms from before Group 12 kept
// the kind of work Kong filled a member for.
func TestARoomStoredWithAKindOfWorkStillOpens(t *testing.T) {
	rec, err := DecodeRecord(kongdb.RoomRecordRow{Seq: 2, Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordMember,
		BodyJSON: `{"id":"m1","name":"Jade","session_id":"s1","agent":"codex","work":"researcher"}`})
	if err != nil || rec.Member == nil || rec.Member.Name != "Jade" {
		t.Fatalf("record %+v: %v", rec, err)
	}
}

package approvals

import (
	"slices"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func TestCardInputs(t *testing.T) {
	got, ok := cardInputs(`{"to":["a@b.c","d@e.f"],"tags":["x\ny"],"body":"Hi\nsubject: x","n":3,"o":{"k":"v"},"z":null}`)
	want := []cardInput{{"to", "a@b.c\nd@e.f"}, {"tags", `["x\ny"]`}, {"body", "Hi\nsubject: x"}, {"n", "3"}, {"o", `{"k":"v"}`}, {"z", "null"}}
	if !ok || !slices.Equal(got, want) {
		t.Fatalf("inputs = %+v, %v", got, ok)
	}
	for _, raw := range []string{"", "plain words", `["a"]`, `{"a":1`, `{"a":1} {"b":2}`} {
		if got, ok := cardInputs(raw); ok {
			t.Errorf("%q gives %+v, want it shown as it is", raw, got)
		}
	}
}

// TestRemoteCommand shows a command for another computer as one command.
func TestRemoteCommand(t *testing.T) {
	req := agentproto.PendingRequest{ServerName: "kong-ctrlmcp", ToolName: "remote_exec", ToolArguments: `{"host":"laptop","command":["rm","-r","old notes","it's"],"cwd":"/tmp","timeout_ms":9,"stdin":"y"}`}
	got, rest, ok := remoteCommand(req)
	if !ok || got.Command != `rm -r 'old notes' 'it'\''s'` || got.Cwd != "/tmp" || !slices.Equal(rest, []cardInput{{"host", "laptop"}, {"stdin", "y"}}) {
		t.Fatalf("command = %q in %q, rest %+v, %v", got.Command, got.Cwd, rest, ok)
	}
	req.Card = &agentproto.RequestCard{Computer: &agentproto.CardComputer{ID: "laptop"}}
	if _, rest, _ := remoteCommand(req); len(rest) != 1 {
		t.Fatalf("the computer is in the title already: %+v", rest)
	}
	for _, other := range []agentproto.PendingRequest{{ServerName: "Gmail", ToolName: "remote_exec", ToolArguments: req.ToolArguments}, {ServerName: "kong-ctrlmcp", ToolName: "remote_exec", ToolArguments: `{"command":"df"}`}} {
		if _, _, ok := remoteCommand(other); ok {
			t.Errorf("%+v reads as a command", other)
		}
	}
}

// TestRequestDetails shows a call with a row for each thing it gets.
func TestRequestDetails(t *testing.T) {
	mail := agentproto.PendingRequest{ID: "mail", Kind: agentproto.PendingRequestDynamicToolCall, ServerName: "Gmail", ToolName: "send_mail", ToolArguments: `{"to":["a@b.c","d@e.f"],"body":"Hi there"}`}
	remote := agentproto.PendingRequest{ID: "ssh", Kind: agentproto.PendingRequestDynamicToolCall, ServerName: "kong-ctrlmcp", ToolName: "remote_exec", ToolArguments: `{"host":"laptop","command":["df","-h"],"cwd":"/tmp"}`}
	pn := scene(t, options{locale: "en", w: 620, h: 420}, func(pn *pane, ctrl *Controller, p kit.Palette, tones kit.AgentTones) {
		for _, req := range []agentproto.PendingRequest{mail, remote} {
			ctrl.RenderRequestDetails(DeckRenderArgs{
				Palette: p, Tones: tones, Tx: pn.tx, BlockID: "blk", SessionID: live.Just("sess"), Draft: pn.draft.state,
			}, req)
		}
	})
	pn.shows("Gmail · "+agentproto.PlainName("send_mail"), "Hi there", "df -h", "laptop")
	picture(t, pn.Tester, "request-details")
}

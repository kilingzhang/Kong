package approvals

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

type cardDetailsHost struct{ ctrlMCPConfirmTestHost }

func (*cardDetailsHost) DeckState(string, bool) *DeckState                 { return &DeckState{} }
func (*cardDetailsHost) FolderIcon() kit.IconRef                           { return kit.FileDocIcon }
func (*cardDetailsHost) ToolFileIcon(string) kit.IconRef                   { return kit.FileDocIcon }
func (*cardDetailsHost) PaneProjectRoot(string) string                     { return "" }
func (*cardDetailsHost) TouchControlSize(_ *ui.Context, v float32) float32 { return v }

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

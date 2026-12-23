package room

import (
	"testing"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// agentsHost knows which agents each computer has.
type agentsHost struct {
	Host
	has       map[string]bool
	unknown   string
	signedOut bool
	computers []Computer
}

func (h agentsHost) Computers(locales.Messages, string) []Computer { return h.computers }
func (h agentsHost) Installed(_, engine string) (bool, bool) {
	return h.has[engine], engine != h.unknown
}
func (h agentsHost) SignedOut(string, string) bool { return h.signedOut }

// TestThePlusAddsAtOnceWhenOnlyOneCanJoin: with one agent on one computer there
// is nothing to pick. With more of either, or while the computer has not said
// what it has, the plus shows the list.
func TestThePlusAddsAtOnceWhenOnlyOneCanJoin(t *testing.T) {
	here := Computer{ServerID: kit.LocalServerID}
	codex := map[string]bool{agentproto.EngineCodex: true}
	for name, tc := range map[string]struct {
		host agentsHost
		want bool
	}{
		"one agent":            {agentsHost{has: codex, computers: []Computer{here}}, true},
		"two agents":           {agentsHost{has: map[string]bool{agentproto.EngineCodex: true, agentproto.EngineClaude: true}, computers: []Computer{here}}, false},
		"another computer":     {agentsHost{has: codex, computers: []Computer{here, {ServerID: "host:studio"}}}, false},
		"signed out":           {agentsHost{has: codex, signedOut: true, computers: []Computer{here}}, false},
		"not all known so far": {agentsHost{has: codex, unknown: agentproto.EngineClaude, computers: []Computer{here}}, false},
	} {
		only, one := (&Controller{host: tc.host}).onlyChoice(tx, &starter{})
		if one != tc.want || one && only.Engine != agentproto.EngineCodex {
			t.Errorf("%s: %v %v, want %v", name, only, one, tc.want)
		}
	}
}

package chat

import (
	"testing"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/ui/kit"
)

type paneExecutionHost struct {
	*fakeChatHost
}

func (h paneExecutionHost) BlockWorkspaceServerID(blk *kit.UIBlock) string {
	sid, _ := kit.SplitServerEntityID(blk.SessionID)
	return sid
}

// A chat lives with its agent, so the controls it offers are those of the agent
// there, wherever its project is (docs/specs/chat-home.md, 4 and 10).
func TestTheComputerOfTheChatSaysWhatItsAgentCanDo(t *testing.T) {
	const box, laptop = "host:peer-box", "host:peer-laptop"
	ctrl, _ := newTestChatController(newFakeChatHost())
	ctrl.Host = paneExecutionHost{newFakeChatHost()}
	ctrl.State.Index.Projects = []agentproto.Project{
		{ID: "proj-here", Name: "Here"},
		{ID: "@" + laptop + "/proj-far", Name: "Far"},
	}
	chat := func(id, projectID, projectHost string) agentproto.Session {
		return agentproto.Session{ID: id, ProjectID: projectID, ProjectHost: projectHost, UserSelection: agentproto.ExecutionProfile{Driver: agentproto.DriverCodex}}
	}
	ctrl.State.Index.Sessions = []agentproto.Session{
		chat("plain", "proj-here", ""),
		chat("here", "@"+laptop+"/proj-far", laptop),
		chat("@"+box+"/there", "@"+laptop+"/proj-far", laptop),
	}
	for _, tc := range []struct{ session, computer string }{
		{"plain", gateway.LocalServerID},
		{"here", gateway.LocalServerID},
		{"@" + box + "/there", box},
	} {
		blk, pv := &kit.UIBlock{ID: "b", Kind: kit.BlockKindAgentChat, SessionID: tc.session}, &PaneView{}
		asked := ""
		offered := ctrl.paneSupports(blk, pv, agentproto.EngineCodex, func(serverID, _ string) bool {
			asked = serverID
			return true
		})
		if !offered || asked != tc.computer {
			t.Errorf("%s: offered = %v, asked %q, want %q", tc.session, offered, asked, tc.computer)
		}
		if got := ctrl.paneExecutionServerID(blk, pv); got != tc.computer {
			t.Errorf("%s: its agent runs on %q, want %q", tc.session, got, tc.computer)
		}
		sess, _ := ctrl.AgentFindSession(tc.session)
		if got := kit.AgentSessionServerID(sess); got != tc.computer {
			t.Errorf("%s: kept by %q, want %q", tc.session, got, tc.computer)
		}
	}
}

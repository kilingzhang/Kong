package chat

import (
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func (h *fakeChatHost) ThemePalette(_ bool, p kit.Palette) kit.Palette { return p }

// window is that of the last pane made by testPane.
var window *ui.Context

// tells has the window look at the state again, as what comes from a computer
// does.
func tells() { window.Do(live.Changed) }

// testPane is the pane of blk as the parts of a chat are drawn with it, in the
// view being made.
func testPane(ctrl *Controller, blk *kit.UIBlock, width float32) chatPane {
	window = ui.Current()
	root := ""
	if proj, ok := ctrl.AgentFindProject(blk.ProjectID); ok {
		root = proj.RootPath
	}
	sess := live.Memo(func() agentproto.Session {
		sess, ok := ctrl.AgentFindSession(blk.SessionID)
		if !ok {
			sess = agentproto.Session{ID: blk.SessionID, ProjectID: blk.ProjectID}
		}
		return sess
	})
	return chatPane{
		look: ctrl.lookHere(), Blk: blk, Pv: ctrl.State.EnsurePaneView(blk.ID), Sv: ctrl.State.EnsureSessionView(blk.SessionID),
		Sess: sess, Root: root, Bot: sess().IsBotChat(), PaneW: live.Just(width),
	}
}

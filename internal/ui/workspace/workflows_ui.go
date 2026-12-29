package workspace

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// WorkflowsHost draws the Workflow side inside the frame: the list of runs
// and Workflows, and the canvas of the one that is picked.
type WorkflowsHost interface {
	RenderWorkflowsPane(c *ui.Context, t *ui.Theme, p kit.Palette, args WorkflowsPaneArgs)
	// MobileRenderWorkflows draws the Workflow page of the phone's Tasks tab,
	// and MobileStartWorkflow opens the message box that starts a run.
	MobileRenderWorkflows(c *ui.Context, t *ui.Theme, p kit.Palette, args PhoneTasksArgs)
	MobileStartWorkflow()
	// PhoneScreen names what a phone shows over its list, and KeepsPhoneScreen
	// says whether the side of a screen that is not in front still shows it.
	PhoneScreen() PhoneScreen
	KeepsPhoneScreen(s PhoneScreen) bool
	// WorkflowTalkShut hears that the user put the chat beside the canvas away.
	WorkflowTalkShut()
}

// WorkflowsPaneArgs describe the pane of the Workflow page, as TasksPaneArgs
// do for the tasks. HeaderH is 0 without a strip.
type WorkflowsPaneArgs struct {
	Width, Height        float32
	HeaderH, Left, Right float32
	Lead                 func()
	// Back is the color under the page.
	Back ui.Color
}

func (w *Controller) renderWorkflowsLeaf(c *ui.Context, spec leafPaneRenderSpec, blk *kit.UIBlock, leafW float32, back ui.Color) {
	args := WorkflowsPaneArgs{HeaderH: max(spec.h, spec.m.PaneHeaderHeight)}
	args.Left, args.Right, args.Lead = w.paneHeaderRoom(c, spec, blk)
	if w.UsesPhoneSessionRoot() {
		args = WorkflowsPaneArgs{} // the bar above has the title
	}
	args.Width, args.Height, args.Back = leafW, blk.LeafHandle.Bounds(c).H, back
	if spec.availW > 0 {
		args.Width = spec.availW
	}
	if args.Height <= 0 {
		args.Height = w.host.Viewport().UsableH
	}
	w.host.RenderWorkflowsPane(c, spec.t, spec.p, args)
}

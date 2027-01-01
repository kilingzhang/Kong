package workspace

import (
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

// WorkflowsHost draws the Workflow side inside the frame: the list of runs
// and Workflows, and the canvas of the one that is picked.
type WorkflowsHost interface {
	RenderWorkflowsPane(args PageArgs)
	// MobileRenderWorkflows draws the Workflow page of the phone's Tasks tab,
	// and MobileStartWorkflow opens the message box that starts a run.
	MobileRenderWorkflows(t *ui.Theme, p kit.Palette, args PhoneTasksArgs)
	MobileStartWorkflow()
	// PhoneScreen names what a phone shows over its list, and KeepsPhoneScreen
	// says whether the side of a screen that is not in front still shows it.
	PhoneScreen() PhoneScreen
	KeepsPhoneScreen(s PhoneScreen) bool
	// WorkflowTalkShut hears that the user put the chat beside the canvas away.
	WorkflowTalkShut()
}

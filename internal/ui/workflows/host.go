// Package workflows draws the Workflow side of the app (docs/specs/workflows.md
// 4.6): the list of runs and Workflows, a Workflow as nodes and wires on a
// canvas, and a run followed and steered on that canvas.
package workflows

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// Host supplies the runs and Workflows, what is known of the computers that
// keep them, and the app's shared surfaces, without importing the root or
// sibling UI packages.
type Host interface {
	Flows() *agentchat.FlowsController
	// Rev changes whenever a computer or a project does.
	Rev() uint64
	// Devices are the user's computers in reach, the one the app runs on first.
	Devices() []Device
	// Computer finds one of the user's computers by its ID or its name, in
	// reach or not. One that is not known is called so.
	Computer(ref string) (Device, bool)
	// ServerLabel names the computer the app calls serverID.
	ServerLabel(serverID string) string
	// Projects are the projects of a computer, the last used first.
	Projects(serverID string) []Project
	// LacksGit reports whether a project of a computer is known to have no
	// Git: a run of it works in the project's folder.
	LacksGit(serverID, projectID string) bool
	// ProjectAgent is the agent the chats of a project used last, which a
	// run starts with until the user picks another.
	ProjectAgent(serverID, projectID string) agentproto.FlowAgent
	// UserPicture is how the user looks.
	UserPicture() kit.UserPicture

	Starter
	Actions
	Surfaces
}

// Starter is the message box under the canvas, which starts a run: the box of a
// new chat. The app draws it and sends what is written in it.
type Starter interface {
	RenderStart(c *ui.Context, a StartArgs)
	// FocusStart puts the caret into it.
	FocusStart()
	// StartsIn is the project it stands on, and StartIn turns it to one.
	StartsIn() (serverID string, p Project)
	StartIn(serverID, projectID string)
	// ScheduleWorkflow opens a new schedule in a project whose runs start a
	// Workflow.
	ScheduleWorkflow(serverID, projectID string, f agentproto.ScheduledFlow)
}

// Actions are what the app does when something of a Workflow is pressed.
type Actions interface {
	// Moved says that the page shows something else, so that going back leads
	// here again.
	Moved()
	// Settled says that the page chose by itself what it shows, as it does
	// when it opens and when what it showed is gone: the place the way back
	// is at takes that name.
	Settled()
	// ShowSide turns the app to the Workflow side, as when something
	// elsewhere in the app leads to a run.
	ShowSide()
	// OpenChat shows the session that does a node, and reports whether it can.
	OpenChat(serverID string, ref agentproto.SessionRef) bool
	// OpenOwner shows what a run of serverID belongs to: a task, a chat, or a
	// schedule. HasOwner reports whether that is still there.
	OpenOwner(serverID string, owner agentproto.FlowOwner)
	HasOwner(serverID string, owner agentproto.FlowOwner) bool
	QueueToast(kind, title, detail string)
	FormatError(err error) string
	// LoadAgents reads which agents a computer has, and RenderAgentFields
	// draws the fields that pick one of them.
	LoadAgents(serverID string)
	// Agents are the agents that are installed on a computer.
	Agents(serverID string) []string
	RenderAgentFields(c *ui.Context, p kit.Palette, o kit.ModelRuntimeFieldsOpts)
	// AttachMenu opens a menu under a button, and AttachContextMenu one for a
	// press with the other button, or a long one with a finger.
	AttachMenu(c *ui.Context, p kit.Palette, btn ui.Element, key, title string, build func() []kit.ActionSheetItem)
	AttachContextMenu(c *ui.Context, p kit.Palette, el ui.Element, key, title string, build func() []kit.ActionSheetItem)
}

// Surfaces are the app's look and its shared parts.
type Surfaces interface {
	AgentTones(t *ui.Theme, p kit.Palette) kit.AgentTones
	Material() int
	Motion() int
	MonoFontFamily() string
	ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxW float32) (sheet bool, width float32)
	StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts kit.AdaptiveDialogPanelOpts)
	BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts kit.AdaptiveSheetGestureOpts) bool
}

// Device is a computer that keeps runs and Workflows.
type Device struct {
	ServerID string
	// ID is what the user's computers call it among each other.
	ID    string
	Label string
	// Here is the one the app runs on, and Away one that is out of reach.
	Here, Away bool
}

// Project is a project a run can work in.
type Project struct {
	// ID is what its computer calls it.
	ID   string
	Name string
}

// Args are what every part is drawn with.
type Args struct {
	Theme   *ui.Theme
	Palette kit.Palette
	Tx      locales.Messages
	// W and H are the room the part has.
	W, H float32
}

// PageArgs describe the page in the window.
type PageArgs struct {
	Args
	// HeaderH is the height of the strip at the top. The window's own buttons
	// take Left and Right of it. Lead draws the button that opens the sidebar
	// of a narrow window, where there is one.
	HeaderH, Left, Right float32
	Lead                 func()
	// Drag lets the strip move the window.
	Drag bool
	// Surface is the colour under the list, Back the one under the page.
	Surface, Back ui.Color
	// Phone says the page is a screen of a phone: one run or one Workflow, as
	// its small map and its nodes in a list. The list is a page of the Tasks
	// tab there.
	Phone bool
}

// shown names what the page shows: a run, or a Workflow of a computer.
type shown struct {
	run      string
	server   string
	template string
}

// Controller draws the Workflow side and keeps what it shows.
type Controller struct {
	host Host
	now  func() time.Time
	// at is what the page shows.
	at shown
	// board is the canvas of what the page shows, made again when that is
	// another thing.
	board *board
	// asides are the canvases that were left with a change whose place the
	// user has not said, and next is what shows once what shows is gone.
	asides map[shown]*board
	next   shown
	list   listState
	begin  beginState
	// own is the sheet in which a node of the user's own is written.
	own ownState
	// asked is the run that is about to be removed, once the user says yes,
	// and dropping the Workflow of the user's own that is about to be.
	asked    string
	dropping shown
	// openMenu is the menu of the page that is open, menuAt the line of it that
	// the keys or the pointer are on, and menuOf what the page showed when the
	// list opened as one. alone says that the list has no room
	// beside the canvas, and phone that the page is a screen of a phone.
	openMenu     string
	menuAt       int
	menuOf       shown
	alone, phone bool
	// name is the field with the name of the Workflow that shows, and naming
	// asks for the caret in it.
	name   ui.Handle
	naming bool
	// warmed says the layout library was told to load, and screen that a
	// phone shows a run or a Workflow as a screen of its own.
	warmed, screen bool
	// fields are the texts under the fields of the page, and frame counts
	// how often the page was drawn.
	// agents are the agents of nodes in their pickers.
	fields map[string]*field
	agents map[string]*agentDraft
	frame  uint64
	// parts are the canvases of the runs that their owners show as a small
	// map and a list, by run. back is the node of the shown run that asked
	// and heard "change it" elsewhere: the canvas asks where the work goes
	// back to. handed is the Workflow an owner was handed to last.
	parts  map[string]*board
	back   string
	handed string
	// offers are the Workflows that message boxes can start, by place, and
	// carries those read from the computers that keep them.
	offers  map[agentchat.FlowPlace]*offerList
	carries map[shown]*carried
	// unfolded are the lines over message boxes that the user opened.
	unfolded map[string]bool
	// copied is the address the user took last, at copiedAt.
	copied   string
	copiedAt time.Time
}

// New returns a Controller backed by host.
func New(host Host) *Controller {
	return &Controller{host: host, now: time.Now, fields: map[string]*field{}, agents: map[string]*agentDraft{}, offers: map[agentchat.FlowPlace]*offerList{}, carries: map[shown]*carried{}}
}

func (ctl *Controller) flows() *agentchat.FlowsController { return ctl.host.Flows() }

// ShowRun has the page show a run.
func (ctl *Controller) ShowRun(id string) {
	if id == "" || ctl.at.run == id && ctl.screen {
		return
	}
	ctl.open(shown{run: id})
}

// ShowWorkflow has the page show a Workflow that a computer keeps.
func (ctl *Controller) ShowWorkflow(serverID, id string) {
	next := shown{server: serverID, template: id}
	if id == "" || ctl.at == next && ctl.screen {
		return
	}
	ctl.open(next)
}

// Place names what the page shows in a word of its own, for the way back and
// forward: a run, or a Workflow and its computer.
func (ctl *Controller) Place() string {
	switch at := ctl.at; {
	case at.run != "":
		return "run\n" + at.run
	case at.template != "":
		return "workflow\n" + at.server + "\n" + at.template
	}
	return ""
}

// Show has the page show what a word of Place names. Any other word leaves
// the page as it is, and a phone on its list.
func (ctl *Controller) Show(place string) {
	switch parts := strings.Split(place, "\n"); {
	case len(parts) == 2 && parts[0] == "run":
		ctl.ShowRun(parts[1])
	case len(parts) == 3 && parts[0] == "workflow":
		ctl.ShowWorkflow(parts[1], parts[2])
	default:
		ctl.screen = false
	}
}

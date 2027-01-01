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
	// UserPicture is how the user looks.
	UserPicture() kit.UserPicture
	// Doing is what the agent in the session that does a node says it is doing
	// now, "" when that is not known.
	Doing(serverID string, ref agentproto.SessionRef) string

	Starter
	Talker
	Actions
	Surfaces
}

// Starter opens the message box that starts a run, which is that of a chat
// (docs/specs/workflows.md 4.7).
type Starter interface {
	// StartRun opens a new chat whose first message starts the picked
	// Workflow, in a project or in the one new chats go to.
	StartRun(serverID, projectID string, pick agentchat.FlowPick)
	// StartTask opens one that works on a task, with what the task is called
	// in the box and a Workflow on.
	StartTask(issueID string)
	// StartsIn is the project new chats go to.
	StartsIn() (serverID string, p Project)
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
	// OpenChat shows the session that does a node, out of the archive if it is
	// there, or says that it is gone.
	OpenChat(serverID string, ref agentproto.SessionRef)
	// OpenOwner shows what a run of serverID belongs to: a task, a chat, or a
	// schedule. HasOwner reports whether that is still there.
	OpenOwner(serverID string, owner agentproto.FlowOwner)
	HasOwner(serverID string, owner agentproto.FlowOwner) bool
	// TaskNamed is what the user calls a task, as T-12 · dev-remote, with its
	// title while the task is in reach. Both are "" for one nobody knows.
	TaskNamed(ref agentproto.IssueRef) (name, title string)
	// TaskHome is the computer that keeps a new task unless the user says
	// another, by the ID it has among the user's computers.
	TaskHome() string
	QueueToast(kind, title, detail string)
	FormatError(err error) string
	// LoadAgents reads which agents a computer has, and RenderAgentFields
	// draws the fields that pick one of them.
	LoadAgents(serverID string)
	// Agents are the agents that are installed on a computer.
	Agents(serverID string) []string
	RenderAgentFields(c *ui.Context, p kit.Palette, o kit.ModelRuntimeFieldsOpts)
	// ModelWords are the model and the effort of an agent on a computer, as
	// the user knows them.
	ModelWords(serverID string, a agentproto.FlowAgent) string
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
	// RenderText draws what an agent wrote, in Markdown.
	RenderText(c *ui.Context, source string, tone ui.Color)
	// Picture reads a picture on one of the user's computers, and
	// OpenPictures shows it large among those it was shown with.
	Picture(ref PictureRef) kit.Picture
	OpenPictures(refs []PictureRef, index int)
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

// shown names what the page shows: a run, a Workflow of a computer, or for
// fresh the empty canvas of one that is about to be said.
type shown struct {
	run      string
	server   string
	template string
	fresh    bool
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
	// own is the sheet in which a node of the user's own is written.
	own ownState
	// asked is the run that is about to be removed, once the user says yes,
	// and dropping the Workflow of the user's own that is about to be.
	asked    string
	dropping shown
	// openMenu is the menu of the page that is open, innerMenu the one of the
	// list while that is open as a menu, and rightMenu the one of a row at the
	// pointer. menuAt is the line that the keys or the pointer are on, and
	// menuOf what the page showed when the list opened as a menu. alone says
	// that the list has no room beside the canvas, and phone that the page is a
	// screen of a phone.
	openMenu     string
	innerMenu    string
	rightMenu    string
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
	// map and a list, and asks what the user did with the questions of runs
	// and has not sent, both by run. handed is the Workflow that was started
	// last.
	parts  map[string]*board
	asks   map[string]*asking
	handed string
	// filing are the findings that are being made tasks, by run.
	filing map[string][]agentproto.FlowFindingRef
	// offers are the Workflows that message boxes can start, by place, and
	// carries those read from the computers that keep them.
	offers  map[agentchat.FlowPlace]*offerList
	autos   map[string]*autoPick // by the pane of the message box
	carries map[shown]*carried
	// newsSeen is the last change of an agent that the user put away.
	newsSeen string
	// along is what the chat beside the canvas was last turned to.
	along shown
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
	case at.fresh:
		return "new\n" + at.server
	}
	return ""
}

// Run is the run that the page shows, "" for anything else.
func (ctl *Controller) Run() string { return ctl.at.run }

// Show has the page show what a word of Place names. Any other word leaves
// the page as it is, and a phone on its list.
func (ctl *Controller) Show(place string) {
	switch parts := strings.Split(place, "\n"); {
	case len(parts) == 2 && parts[0] == "run":
		ctl.ShowRun(parts[1])
	case len(parts) == 3 && parts[0] == "workflow":
		ctl.ShowWorkflow(parts[1], parts[2])
	case len(parts) == 2 && parts[0] == "new":
		if next := (shown{server: parts[1], fresh: true}); ctl.at != next {
			ctl.open(next)
		}
	default:
		ctl.screen = false
	}
}

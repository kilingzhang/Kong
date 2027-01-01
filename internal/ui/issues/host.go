// Package issues draws what the app calls tasks (docs/specs/tasks.md 10): the
// Tasks page with its list and its board, one task as a page or a tab, and what
// a chat shows of the tasks it works on.
package issues

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
)

// Host supplies the tasks, what is known of the things they link, and the app's
// shared surfaces, without importing the root or sibling UI packages.
type Host interface {
	Issues() *agentchat.IssuesController
	// Rev changes whenever a chat, a hive, or a project does.
	Rev() uint64
	// Prefs are this device's choices for the page, and PrefsChanged keeps them.
	Prefs() *prefs.TaskPreferences
	PrefsChanged()

	// DeviceLabel names a device by its host ID, in reach or not.
	DeviceLabel(hostID string) string
	// Devices are the user's computers, the one the app runs on first.
	Devices() []Device
	// Projects are the projects of the computers in reach, the last used first.
	Projects() []Project
	// NewProject is the project a new chat would go to now, nil for none.
	NewProject() *agentproto.IssueProject
	// Chat finds a chat as a link names it, by its device and its ID there.
	// ChatLink is the other way round.
	Chat(device, id string) (agentproto.Session, bool)
	ChatLink(sess agentproto.Session) agentproto.ResourceLink
	// Chats are the chats a task can link, the last changed first, and ChatPlace
	// names the project of one, and its computer when that is another one than
	// the app runs on.
	Chats() []agentproto.Session
	ChatPlace(sess agentproto.Session) (project, device string)
	// UserPicture is how the user looks.
	UserPicture() kit.UserPicture
	// ChatBeside is the chat that shows beside the Tasks page, "" for none.
	ChatBeside() string
	// Flows are the runs of Workflows that tasks can be handed to.
	Flows() *agentchat.FlowsController
	// FlowWord is a name of a Workflow, of a run, or of one of its ends as
	// the user reads it: those that come with Kong are kept in English.
	FlowWord(tx locales.Messages, text string) string

	Actions
	Surfaces
}

// Actions are what the app does when something of a task is pressed.
type Actions interface {
	// ShowTasks turns the app to the Tasks page, and Moved says that the page
	// shows something else, so that going back leads here again.
	ShowTasks()
	Moved()
	// OpenChat shows a chat beside the page, or alone where there is no room
	// for both.
	OpenChat(sessionID string)
	// OpenLink shows what a link names, and OpenAddress a page of the web. They
	// report whether they can.
	OpenLink(l agentproto.ResourceLink) bool
	OpenAddress(address string) bool
	// StartChat opens a chat that works on a task. first is its first message, or
	// "" for the user to write it. It goes off by itself when the task has a
	// project here, and otherwise waits for the user to choose one.
	StartChat(e *agentchat.IssueEntry, first string)
	// StartWorkflow opens the message box of a chat for a task, with a
	// Workflow on and the task's title in it.
	StartWorkflow(e *agentchat.IssueEntry)
	// SetDraftTask names the task that the new chat in a pane will work on, nil
	// for none. One that began in the meantime takes it up.
	SetDraftTask(blockID string, ref *agentproto.IssueRef)
	// OpenBeside shows a task as a tab beside a chat, and OpenAutomatic what Kong
	// found of the tasks a chat belongs to, until CloseAutomatic.
	OpenBeside(sessionID, issueID string)
	OpenAutomatic(sessionID string)
	CloseAutomatic(sessionID string)
	// SetStages gives a project its own stages, or the usual ones for those.
	SetStages(p agentproto.IssueProject, stages []string, done func(error))
	// OpenPalette opens the app's commands.
	OpenPalette()
	CopyText(text string)
	QueueToast(kind, title, detail string)
	FormatError(err error) string
	// OpenIssueFile shows a file of a task, which its home keeps.
	OpenIssueFile(e *agentchat.IssueEntry, f agentproto.IssueFile)
	// IssuePicture reads a picture of a task, and OpenIssuePictures shows one
	// large among those it was shown with.
	IssuePicture(e *agentchat.IssueEntry, f agentproto.IssueFile) kit.Picture
	OpenIssuePictures(e *agentchat.IssueEntry, files []agentproto.IssueFile, index int)
	// OpenProviders shows where the AI provider of a device is set up.
	OpenProviders(hostID string)
}

// Surfaces are the app's look and its shared parts.
type Surfaces interface {
	AgentTones(t *ui.Theme, p kit.Palette) kit.AgentTones
	Material() int
	Motion() int
	ShortcutDisplayFor(id string) string
	RenderMarkdown(o MarkdownOpts) ui.Element
	// RenderWorkflow draws the part of a task that shows the Workflow it is
	// handed to, and what hands it to one.
	RenderWorkflow(o WorkflowOpts)
}

// Device is a computer that keeps tasks.
type Device struct {
	// Host is its permanent ID, and ServerID what the app calls it now.
	Host     string
	ServerID string
	Label    string
	Online   bool
	// Here is the one the app runs on, and SeenMs when one that is away was in
	// reach last, 0 when that is not known.
	Here   bool
	SeenMs int64
}

// Project is a project a task can belong to.
type Project struct {
	agentproto.IssueProject
	// Stages are its own, none for the usual ones.
	Stages []string
}

// MarkdownOpts selects how a text is drawn.
type MarkdownOpts struct {
	Key      string
	Source   func() string
	FontSize float32
	Tone     s.Color
	// OnTask ticks the check box on a line of the text, from 1. Nil leaves the
	// boxes as they are.
	OnTask func(line int, on bool)
	// Press notes a click on the text, for the field it is changed in.
	Press *kit.MarkdownPress
}

// WorkflowOpts describe the Workflow part of a task.
type WorkflowOpts struct {
	Args
	Task func() *agentchat.IssueEntry
	// Place tells the surfaces that show the same task apart.
	Place string
	// Fixed says that the task cannot be handed to a Workflow here, and
	// Compact that the room is narrow.
	Fixed, Compact func() bool
}

// Args are what every part is drawn with.
type Args struct {
	Theme   *ui.Theme
	Palette kit.Palette
	Tx      locales.Messages
	// W and H are the room the part has.
	W, H func() float32
}

// Controller draws the tasks and keeps what each place shows of them.
type Controller struct {
	host  Host
	now   func() time.Time
	look  look
	list  listState
	pages map[string]*pageState
	// open is the task the page shows in place of the list, and walk the list
	// it was opened from.
	open string
	walk []string
	make makeState
	move moveState
	// along asks about the Workflows of tasks that were moved or closed.
	along alongState
	undo  undoState
	// stages is a project's list of stages being changed.
	stages stagesState
	// menus are the menus that are open, by the place they belong to, and
	// lastMenus the two that opened last.
	menus     map[string]*menuState
	lastMenus [2]string
	links     linkState
	// autos is what Kong found for each chat.
	autos map[string]*autoState
}

// Shown is the task the page shows in place of the list, "" for the list.
func (ctl *Controller) Shown() string { return ctl.open }

// Show has the page show a task, or the list for "".
func (ctl *Controller) Show(issueID string) {
	if _, ok := ctl.issues().Get(issueID); !ok {
		issueID = ""
	}
	if issueID != ctl.open {
		ctl.show(issueID)
	}
}

func (ctl *Controller) show(issueID string) {
	if issueID != "" {
		ctl.list.at = issueID
	}
	ctl.open = issueID
	ctl.host.Moved()
}

// settle goes back to the list once the task that shows is gone.
func (ctl *Controller) settle() {
	if _, ok := ctl.issues().Get(ctl.open); !ok && !ctl.issues().Loading() {
		ctl.open = ""
	}
}

// entry is a task as the client holds it.
type entry = agentchat.IssueEntry

// New returns a Controller backed by host.
func New(host Host) *Controller {
	ctl := &Controller{
		host: host, now: time.Now, pages: map[string]*pageState{}, menus: map[string]*menuState{}, autos: map[string]*autoState{},
	}
	ctl.list.scroll = ui.NewScrollState()
	return ctl
}

func (ctl *Controller) issues() *agentchat.IssuesController { return ctl.host.Issues() }

// prefs are the choices of this device for the page.
func (ctl *Controller) prefs() *prefs.TaskPreferences { return ctl.host.Prefs() }

// choose changes a choice and keeps it.
func (ctl *Controller) choose(change func(*prefs.TaskPreferences)) {
	change(ctl.host.Prefs())
	ctl.look.valid = false
	ctl.host.PrefsChanged()
}

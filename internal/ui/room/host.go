// Package room draws a room (docs/specs/hive.md 7): the conversation of the
// person and the agents working together, what each is doing, the task list,
// what waits on the person, and the room's details.
package room

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// Host supplies the rooms store, sessions, and the app's shared surfaces
// without importing the root or sibling UI packages.
type Host interface {
	Rooms() *agentchat.RoomsController
	FindSession(id string) (agentproto.Session, bool)
	FindProject(id string) (agentproto.Project, bool)
	// ServerLabel names a connected computer by its server id.
	ServerLabel(serverID string) string
	// Computers lists the user's computers in reach that a member of a room
	// on roomServer could run on, roomServer first.
	Computers(tx locales.Messages, roomServer string) []Computer
	// SetUpFileAccess asks serverID to let Kong open another computer's
	// files there; done gets why nothing happened, or "".
	SetUpFileAccess(tx locales.Messages, serverID string, done func(problem string))
	RenderMarkdown(c *ui.Context, opts MarkdownOpts) ui.Element
	// OpenSession shows a member's session in the active pane.
	OpenSession(sessionID string)
	// OpenRoom shows a room in the active pane.
	OpenRoom(roomKey string)
	// MarkRead clears a session's unread marker.
	MarkRead(sessionID string)
	// NewChat turns a room's pane into a new chat in projectID.
	NewChat(projectID, blockID string)
	// ShowDiff shows what the room changed beside the room's block.
	ShowDiff(blockID, title string, diff agentproto.RoomDiff)
	QueueToast(kind, title, detail string)
	FormatError(err error) string
	AgentTones(t *ui.Theme, p kit.Palette) kit.AgentTones
	Motion() int
	Material() int
	TouchControlSize(c *ui.Context, desktop float32) float32
	ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxDesktopW float32) (bool, float32)
	StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts kit.AdaptiveDialogPanelOpts)
	BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts kit.AdaptiveSheetGestureOpts) bool
	// AttachMenu gives btn a popup menu on desktop and an action sheet on the phone.
	AttachMenu(c *ui.Context, p kit.Palette, btn ui.Element, key, title string, build func() []kit.ActionSheetItem)
	// LoadAgents gets the agents and models serverID has, for RenderAgentFields.
	LoadAgents(serverID string)
	RenderAgentFields(c *ui.Context, p kit.Palette, o kit.ModelRuntimeFieldsOpts)
	// DefaultEngine is the engine a new session on serverID starts with.
	DefaultEngine(serverID string) string
	// Installed reports whether serverID has engine; known is false until
	// that computer has said.
	Installed(serverID, engine string) (installed, known bool)
	// SignedOut reports an agent on serverID that is known to have no account.
	SignedOut(serverID, engine string) bool
	// HasModel reports whether engine lists model on serverID; known is
	// false until that computer has said.
	HasModel(serverID, engine, model string) (has, known bool)
}

// Computer is a computer a member could run on.
type Computer struct {
	ServerID string
	Label    string
	// Ref names the computer to another one: its host id, or its name.
	Ref string
	// Why keeps a member off the computer, "" when nothing does; CanSetUp
	// says that Set Up can fix it there.
	Why      string
	CanSetUp bool
}

// MarkdownOpts selects how a message's Markdown is drawn.
type MarkdownOpts struct {
	BlockID  string
	Source   string
	Tone     ui.Color
	FontSize float32
	MaxLines int
}

// Args describe one room pane.
type Args struct {
	Theme   *ui.Theme
	Palette kit.Palette
	Metrics kit.UIMetrics
	Tx      locales.Messages
	BlockID string
	RoomKey string
	PaneW   float32
	// Phone is a full-width phone page: the details open over the room.
	Phone bool
	// Back, when set, returns the pane to the chat it showed before: a
	// Bot's room opens in place of the Bot's chat (docs/specs/hive.md 7.6).
	Back func()
}

// Controller draws rooms and keeps each room pane's state.
type Controller struct {
	host  Host
	panes map[string]*paneState
	sheet OpenSheet
	now   func() time.Time
	// askDelete and askEnd mark rooms whose pane asks to delete or end them
	// when it next shows, as Delete hive and End hive in the sidebar do.
	askDelete, askEnd map[string]bool
	// wakeOpen marks the wake rows in members' chats opened to their whole line.
	wakeOpen map[string]bool
	// jumps are the records panes are asked to go to, by room.
	jumps map[string]func(*agentchat.RoomEntry) int64
	// drafts are messages started outside a room, which go into its
	// composer when it next shows, by room.
	drafts map[string]string
}

// AskDelete has the pane that shows roomKey ask whether to delete it.
func (ctrl *Controller) AskDelete(roomKey string) {
	if ctrl.askDelete == nil {
		ctrl.askDelete = map[string]bool{}
	}
	ctrl.askDelete[roomKey] = true
}

// AskEnd has the pane that shows roomKey ask whether to end it.
func (ctrl *Controller) AskEnd(roomKey string) {
	if ctrl.askEnd == nil {
		ctrl.askEnd = map[string]bool{}
	}
	ctrl.askEnd[roomKey] = true
}

// New returns a room Controller backed by host.
func New(host Host) *Controller {
	return &Controller{host: host, panes: map[string]*paneState{}, now: time.Now}
}

// paneState is what one room pane keeps between frames.
type paneState struct {
	feed     feedState
	composer composerState
	shown    shownState
	// bringConflict says why the last Bring into my branch did not go in.
	bringConflict string
	// confirmEnd, confirmDelete and confirmBring ask before ending the
	// room, before deleting it, and before bringing its work into the
	// person's branch.
	confirmEnd    bool
	confirmDelete bool
	confirmBring  bool
	taskDraft     string
	// openTask is the task of the list that shows everything about it.
	openTask string
	// timeline is the details' timeline as of timelineRev.
	timeline    []feedRow
	timelineRev uint64
	// answers are the answers typed to members' questions, by task.
	answers map[string]*string
	// busy marks the actions on their way, so each runs once at a time.
	busy map[string]bool
}

// feedState is the conversation: where it is scrolled, whether it follows
// its end, and its rows as of the store's rev, in tx's words.
type feedState struct {
	scroll ui.ScrollState
	pinned bool
	// following is the feed's own glide to its end: the end may grow while
	// it glides, so the feed lands on the end there is once it stops.
	following bool
	lastSeq   int64
	// lastMaxY and lastY are the scroll as the last frame left it, which
	// tells the person's scrolling from the conversation's growing.
	lastMaxY, lastY float32
	rows            []feedRow
	rev             uint64
	tx              locales.Messages
	expanded        map[int64]bool
	// open marks the folds of the conversation the person opened: earlier
	// rounds, a conclusion's answers, and the rest of a round.
	open map[string]bool
	// seen is the last record that came while the person was at the end.
	seen int64
	// reveal is the row the person was taken to, since revealAt; it is
	// scrolled to once, while revealScroll.
	reveal       int64
	revealAt     time.Time
	revealScroll bool
}

// composerState is the person's message being written. sendNow sends it:
// Enter in the composer asked for it.
type composerState struct {
	draft   string
	sending bool
	sendNow bool
	// input is the text area; put is a message started elsewhere in the room,
	// which goes into it with the caret after it on the next frame, and
	// clear empties it then. focus puts the caret in it on the next frame.
	input ui.Handle
	put   string
	clear bool
	focus bool
	// to is who the message goes to: a member id, toEveryone, or "" for
	// the lead (docs/specs/hive.md 4.3).
	to string
	// card says the @ card is open from the To chip; an @ typed at the start
	// of a word opens it too. pick is its line the keys are on, dismissed
	// the draft the person closed it for, and adding a member on its way
	// in from it.
	card      bool
	pick      int
	dismissed string
	adding    bool
}

// shownState says which of the pane's parts are open.
type shownState struct {
	details bool
	who     bool
	tasks   bool
	// member is the member whose work the panel shows instead of the
	// details.
	member string
}

func (ctrl *Controller) pane(blockID, roomKey string) *paneState {
	key := blockID + "\x00" + roomKey
	st := ctrl.panes[key]
	if st == nil {
		if len(ctrl.panes) > 32 {
			// Panes come and go with the layout: keep the state of the ones
			// that may still show, not of every room ever opened.
			clear(ctrl.panes)
		}
		st = &paneState{feed: feedState{pinned: true, expanded: map[int64]bool{}}, answers: map[string]*string{}, busy: map[string]bool{}}
		ctrl.panes[key] = st
	}
	return st
}

// fail reports a failed action next to where the person acted.
func (ctrl *Controller) fail(tx locales.Messages, err error) {
	if err != nil {
		ctrl.host.QueueToast("error", tx.RoomActionFailed(), ctrl.host.FormatError(err))
	}
}

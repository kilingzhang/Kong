// Package bots draws the Bots side of the app: the list of the user's Bots,
// the meeting with a new one, a Bot's profile with its screen and routines, the
// full view of that screen, and the apps Bots use. The chats themselves are
// drawn by the chat package.
package bots

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// WorkSession describes one session a Bot started for its work.
type WorkSession struct {
	ID             string
	Title          string
	ProjectName    string
	Running        bool
	Waiting        bool
	Failed         bool
	ShowInSessions bool
	MayShowInList  bool
	// Archived is one that comes back from the archive when it is opened.
	Archived bool
	// UpdatedAt is when it last did something. While it runs, when it was
	// created, so that running sessions keep their places.
	UpdatedAt int64
}

// FlowField is the Workflow of a routine being edited, on the computer of its
// Bot.
type FlowField struct {
	ServerID string
	Flow     *agentproto.BotRoutineFlow
	Disabled bool
	Set      func(*agentproto.BotRoutineFlow)
}

// Host gives the bots UI what it needs from the app.
type Host interface {
	Tx(c *ui.Context) locales.Messages
	Bots() *agentchat.BotsController
	Motion() int
	Material() int
	Viewport() kit.ViewportProfile
	ShortcutDisplayFor(id string) string
	TouchControlSize(c *ui.Context, desktop float32) float32
	TouchHapticSelection(c *ui.Context)
	ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxDesktopW float32) (bool, float32)
	StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts kit.AdaptiveDialogPanelOpts)
	BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts kit.AdaptiveSheetGestureOpts) bool
	// AttachAdaptiveMenuButtonLazy gives btn a popup menu on desktop and an action sheet on the phone.
	AttachAdaptiveMenuButtonLazy(c *ui.Context, p kit.Palette, btn ui.Element, key, title string, buildItems func() []kit.ActionSheetItem)
	// AttachAdaptiveContextMenuLazy opens the same menus on a right click or a long press.
	AttachAdaptiveContextMenuLazy(c *ui.Context, p kit.Palette, el ui.Element, key, title string, buildItems func() []kit.ActionSheetItem)
	// ConnectedServerIDs lists hosts a bot can live on, the local host first.
	ConnectedServerIDs() []string
	ServerLabel(serverID string) string
	// DefaultEngine is the engine a new session on serverID starts with.
	DefaultEngine(serverID string) string
	// LoadAgents gets the agents and models serverID has, for RenderAgentFields,
	// which draws the field that picks one of them.
	LoadAgents(serverID string)
	RenderAgentFields(c *ui.Context, p kit.Palette, o kit.ModelRuntimeFieldsOpts)
	// RenderFlowField draws the field that picks the Workflow of a routine, and
	// RenderFlowTag the one a routine has, which leads to it.
	RenderFlowField(c *ui.Context, p kit.Palette, f FlowField)
	RenderFlowTag(c *ui.Context, p kit.Palette, serverID string, f agentproto.BotRoutineFlow)
	// FlowRunAt says where the Workflow run of a routine's run stands, "" for
	// one the app does not know, and OpenFlowRun shows it.
	FlowRunAt(c *ui.Context, p kit.Palette, flowID string) string
	OpenFlowRun(flowID string)
	MonoFontFamily() string
	// UILanguage is the app's current language tag, such as "en" or "zh-Hans".
	UILanguage() string
	// OpenSession shows a Bot's chat, full screen on the phone.
	OpenSession(qualifiedSessionID string)
	// BotWorkSessions lists the sessions botID started on serverID, the latest first.
	BotWorkSessions(serverID, botID string) []WorkSession
	// ArchivedBotWork lists what a Bot started that is in the archive, limit at
	// most and the newest first, and tells how many there are.
	ArchivedBotWork(serverID, botID string, limit int) ([]WorkSession, int)
	// OpenWorkSession opens one of a Bot's work sessions in the Sessions workbench.
	OpenWorkSession(qualifiedSessionID string)
	// OpenSessionAnywhere opens the user's session with this ID, whichever
	// computer it is on. It reports false when none of them has it any more.
	OpenSessionAnywhere(rawSessionID string) bool
	// StopWorkSession interrupts the running turn of a Bot's work session.
	StopWorkSession(qualifiedSessionID string)
	// SetWorkSessionShowInSessions moves a Bot's work session into or back out of Sessions.
	SetWorkSessionShowInSessions(qualifiedSessionID string, show bool)
	// RenderWorkSessionTranscript draws the live transcript of a work session at
	// the given size. It reports false when the session is no longer available.
	RenderWorkSessionTranscript(c *ui.Context, p kit.Palette, qualifiedSessionID string, width, height float32) bool
	// SetWorkSessionPreview keeps a work session live while its detail shows, or
	// releases it when empty.
	SetWorkSessionPreview(qualifiedSessionID string)
	// SendWorkSessionMessage sends a message into a work session without moving it.
	SendWorkSessionMessage(qualifiedSessionID, text string)
	// OpenMeeting shows the chat without a Bot, where a Bot to be says hello.
	OpenMeeting()
	// InMeeting reports whether that shows now.
	InMeeting() bool
	// ShownChat is the Bot's chat the user looks at, "" for none.
	ShownChat() string
	// BotNow says what goes on in a Bot's chat.
	BotNow(chatSessionID string) kit.BotNow
	// RenderMarkdown draws text the way the chats show it.
	RenderMarkdown(c *ui.Context, source string)
	// OpenFile shows a Bot's file beside its chat, where the user can edit it.
	// folder is the Bot's, on serverID.
	OpenFile(serverID, folder, name string)
	// Photo is a picture at path on serverID, nil until it is loaded, and
	// OpenPhotos shows such pictures large.
	Photo(serverID, path string) ui.ImageSource
	OpenPhotos(serverID string, paths []string, index int)
	// PickPicture asks the user for one image file and returns its bytes.
	PickPicture(onPick func(data []byte))
	QueueToast(kind, title, detail string)
	// SetSessionUnread marks a chat read or unread by hand.
	SetSessionUnread(qualifiedSessionID string, unread bool)
	// AskForAlerts asks, once, to let bots alert this phone. The desktop asks
	// when a bot first has something to say.
	AskForAlerts()
	// AlertsRefused says that the system keeps bots' alerts from this phone,
	// which OpenAlertSettings can change.
	AlertsRefused() bool
	OpenAlertSettings()
	FormatError(err error) string
}

// Controller owns what the Bots side shows beside the chats.
type Controller struct {
	host Host
	// roster is the list of Bots, and moods what each of them acts out.
	roster rosterState
	moods  map[string]*moodState
	// meet is a Bot the user is about to get.
	meet       *meeting
	meetScroll ui.ScrollState
	// profileOpen shows the profile beside the chats. pages keep what each
	// Bot's shows, and workPreview is the work session kept live there.
	profileOpen bool
	pull        phonePull
	pages       map[string]*pageState
	workPreview string
	// profileSwipe is how far a finger has taken the profile's page on the
	// phone, and screenSwipe the full view of a screen.
	profileSwipe, screenSwipe ui.Point
	// screen is the full view of a Bot's screen, previewBox the small one it
	// grows out of, and bitmaps the pictures in both.
	screen     screenView
	previewBox ui.Handle
	bitmaps    map[string]*screenBitmap

	choose  chooseState
	agent   agentState
	checkIn checkInState
	voice   voiceState
	confirm confirmState
	prompt  promptState
	// care is the interest being added or changed, and careTurn counts the
	// changes of the list, which every Bot's page shows.
	care     careEdit
	careTurn int
	apps     appsState
	// copied is the value a Copy button took last.
	copied   string
	copiedAt time.Time
}

// New creates the bots UI controller.
func New(h Host) *Controller { return &Controller{host: h, pages: map[string]*pageState{}} }

// RenderOverlays draws what lies over the window: the full view of a screen,
// and whichever dialog is open.
func (ctl *Controller) RenderOverlays(c *ui.Context, p kit.Palette) {
	if kit.IsPhoneWorkspace(c) {
		ctl.renderPhoneProfile(c, p)
	}
	if ctl.screen.open {
		ctl.renderScreen(c, p)
	}
	if ctl.choose.open {
		ctl.renderChoose(c, p)
	}
	if ctl.agent.open {
		ctl.renderAgent(c, p)
	}
	if ctl.voice.open {
		ctl.renderVoice(c, p)
	}
	if ctl.checkIn.open {
		ctl.renderCheckIn(c, p)
	}
	if ctl.apps.open {
		ctl.renderApps(c, p)
	}
	if ctl.prompt.open {
		ctl.renderPrompt(c, p)
	}
	if ctl.care.open {
		ctl.renderCareEdit(c, p)
	}
	if ctl.confirm.open {
		ctl.renderConfirm(c, p)
	}
}

// glass reports that the window's material shows behind the chats. The phone's
// pages are solid.
func (ctl *Controller) glass(c *ui.Context) bool {
	return ctl.host.Material() == 0 && !kit.IsPhoneWorkspace(c)
}

// botError puts a failed save in the user's words.
func (ctl *Controller) botError(tx locales.Messages, err error) string {
	if agentchat.IsNameTaken(err) {
		return tx.BotsNameTaken()
	}
	return ctl.host.FormatError(err)
}

// toastError says that something about a bot failed.
func (ctl *Controller) toastError(title string, err error) {
	ctl.host.QueueToast("error", title, ctl.host.FormatError(err))
}

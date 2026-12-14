// Package bots renders the assistant's introduction, the Activity panel with
// its settings, the extra bot dialog, and the bot confirmations.
package bots

import (
	"math/rand/v2"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// Host gives the bots UI what it needs from the app.
type Host interface {
	Tx(c *ui.Context) locales.Messages
	Bots() *agentchat.BotsController
	Motion() int
	Material() int
	UseTouchUI(c *ui.Context) bool
	TouchControlSize(c *ui.Context, desktop float32) float32
	TouchHapticSelection(c *ui.Context)
	MonoFontFamily() string
	ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxDesktopW float32) (bool, float32)
	StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts kit.AdaptiveDialogPanelOpts)
	// AttachAdaptiveMenuButtonLazy gives btn a popup menu on desktop and an action sheet on the phone.
	AttachAdaptiveMenuButtonLazy(c *ui.Context, p kit.Palette, btn ui.Element, key, title string, buildItems func() []kit.ActionSheetItem)
	BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts kit.AdaptiveSheetGestureOpts) bool
	// RenderModelRuntimeFields draws the shared Model and Runtime mode fields.
	RenderModelRuntimeFields(c *ui.Context, p kit.Palette, tx locales.Messages, o kit.ModelRuntimeFieldsOpts)
	// ConnectedServerIDs lists hosts a bot can live on, the local host first.
	ConnectedServerIDs() []string
	ServerLabel(serverID string) string
	// DefaultEngine is the engine a new session on serverID starts with.
	DefaultEngine(serverID string) string
	EngineLabel(tx locales.Messages, engine string) string
	// UILanguage is the app's current language tag, such as "en" or "zh-Hans".
	UILanguage() string
	// UserProjectsOnServer lists a host's user projects with qualified IDs.
	UserProjectsOnServer(serverID string) []agentproto.Project
	// OpenSession shows a session: in the current pane on desktop, full screen on the phone.
	OpenSession(qualifiedSessionID string)
	// SessionHasActiveWork reports whether a session, by qualified ID, is
	// running a turn or about to.
	SessionHasActiveWork(qualifiedSessionID string) bool
	// BotChatLiveLabel is what the bot chat's live row says while a routine
	// runs there; ok is false otherwise.
	BotChatLiveLabel(tx locales.Messages, qualifiedSessionID string) (label string, ok bool)
	// BotWorkSessions lists sessions with this BotID, newest first, with qualified IDs.
	BotWorkSessions(serverID, botID string) []agentproto.Session
	SessionTitleText(title string) string
	// SessionMeta names where a session runs: its project and engine.
	SessionMeta(tx locales.Messages, sess agentproto.Session) string
	QueueToast(kind, title, detail string)
	FormatError(err error) string
	// BotRoutines lists the bot's routines from the scheduled task cache,
	// oldest first, and the host's time zone for their schedules.
	BotRoutines(serverID, botID string) (tasks []agentproto.ScheduledTask, timeZone string)
	// OpenRoutineEditor opens the scheduled task editor for one of the bot's
	// routines over the workspace.
	OpenRoutineEditor(serverID, botID string, task agentproto.ScheduledTask)
	UpsertRoutineAsync(serverID string, in agentproto.ScheduledTaskUpsertInput, onDone func(error))
	SetRoutineEnabledAsync(serverID, taskID string, enabled bool, onDone func(error))
	RunRoutineNowAsync(serverID, taskID string, onDone func(error))
	DeleteRoutineAsync(serverID, taskID string, onDone func(error))
}

// Controller owns the bot dialogs and the per-bot Activity state.
type Controller struct {
	host   Host
	Intro  IntroState
	Create CreateState
	Delete DeleteState
	Raise  RaiseState
	pages  map[string]*PageState
}

// New creates the bots UI controller.
func New(h Host) *Controller {
	return &Controller{host: h, pages: map[string]*PageState{}}
}

// DeleteState is the delete confirmation.
type DeleteState struct {
	Open     bool
	ServerID string
	BotID    string
	Name     string
	Deleting bool
}

// RaiseState confirms giving an existing bot a broader runtime mode.
type RaiseState struct {
	Open     bool
	ServerID string
	Input    agentproto.BotUpsertInput
	onDone   func(error)
}

// Activity panel views.
const (
	ViewActivity = "activity"
	ViewSettings = "settings"
)

// PageState is one bot's Activity panel: which view shows, and its editors.
type PageState struct {
	View         string
	AdvancedOpen bool
	Instr        InstructionsState
	Routines     RoutinesState
	Settings     SettingsDraft
	Scroll       ui.ScrollState
}

// InstructionsState edits BOT.md under Advanced.
type InstructionsState struct {
	Loaded   bool
	Loading  bool
	Text     string
	Base     string
	Revision int64
	Saving   bool
	Err      string
	Conflict bool
	SavedAt  time.Time
}

// Dirty reports unsaved edits.
func (s *InstructionsState) Dirty() bool { return s.Loaded && s.Text != s.Base }

// RoutinesState tracks routine rows waiting on the host and the delete
// confirmation.
type RoutinesState struct {
	Busy        map[string]bool
	DeleteOpen  bool
	DeleteID    string
	DeleteTitle string
	Deleting    bool
}

func (st *RoutinesState) setBusy(taskID string, busy bool) {
	if st.Busy == nil {
		st.Busy = make(map[string]bool)
	}
	if busy {
		st.Busy[taskID] = true
	} else {
		delete(st.Busy, taskID)
	}
}

func pageKey(serverID, botID string) string { return serverID + "/" + botID }

func (ctl *Controller) page(e agentchat.BotEntry) *PageState {
	k := pageKey(e.ServerID, e.ID)
	st := ctl.pages[k]
	if st == nil {
		st = &PageState{View: ViewActivity}
		ctl.pages[k] = st
	}
	return st
}

// ShowActivity resets a bot's panel to its Activity view, so opening it from
// the chat header or a menu never lands on a settings page left open earlier.
func (ctl *Controller) ShowActivity(chatSessionID string) {
	e, ok := ctl.host.Bots().FindByChat(chatSessionID)
	if !ok {
		return
	}
	st := ctl.page(e)
	st.View = ViewActivity
	st.Scroll = ui.ScrollState{}
}

// newAvatarSeed picks a non-zero seed; zero asks the server to pick.
func newAvatarSeed() uint64 {
	for {
		if v := rand.Uint64(); v != 0 {
			return v
		}
	}
}

func runtimeModeLabel(tx locales.Messages, mode string) string {
	switch agentproto.NormalizeRuntimeMode(mode) {
	case agentproto.RuntimeModeReadOnly:
		return tx.AgentSandboxReadOnly()
	case agentproto.RuntimeModeAuto:
		return tx.AgentSandboxAuto()
	case agentproto.RuntimeModeFullAccess:
		return tx.AgentSandboxFullAccess()
	}
	return tx.AgentSandboxWorkspaceWrite()
}

// projectOptions lists "Its own folder" and the host's user projects with raw IDs.
func (ctl *Controller) projectOptions(tx locales.Messages, serverID string) []kit.SelectOption {
	opts := []kit.SelectOption{{Value: "", Label: tx.BotsOwnFolder()}}
	for _, proj := range ctl.host.UserProjectsOnServer(serverID) {
		_, raw := kit.SplitServerEntityID(proj.ID)
		opts = append(opts, kit.SelectOption{Value: raw, Label: kit.ProjectDisplayName(tx, proj)})
	}
	return opts
}

// entryInput is the bot's current settings as an update, for one-field changes.
func entryInput(e agentchat.BotEntry) agentproto.BotUpsertInput {
	projectID := ""
	if !e.OwnProject {
		_, projectID = kit.SplitServerEntityID(e.ProjectID)
	}
	return agentproto.BotUpsertInput{
		ID:          e.ID,
		Name:        e.Name,
		Role:        e.Role,
		AvatarSeed:  e.AvatarSeed,
		Profile:     agentproto.NormalizeExecutionProfile(e.Profile),
		ProjectID:   projectID,
		RuntimeMode: agentproto.NormalizeRuntimeMode(e.RuntimeMode),
		DecidesFor:  e.DecidesFor,
		QuietHours:  e.QuietHours,
		Enabled:     e.Enabled,
	}
}

// SetEnabled pauses or resumes a bot.
func (ctl *Controller) SetEnabled(serverID, botID string, enabled bool) {
	e, ok := ctl.host.Bots().Find(serverID, botID)
	if !ok {
		return
	}
	in := entryInput(e)
	in.Enabled = enabled
	ctl.host.Bots().UpsertAsync(e.ServerID, in, func(_ agentproto.BotView, err error) {
		if err != nil {
			ctl.host.QueueToast("error", e.Name, ctl.host.FormatError(err))
		}
	})
}

// save sends an update and asks first when it raises the runtime mode.
func (ctl *Controller) save(e agentchat.BotEntry, in agentproto.BotUpsertInput, onDone func(error)) {
	if agentproto.RuntimeModeRank(in.RuntimeMode) > agentproto.RuntimeModeRank(e.RuntimeMode) && !in.Confirmed {
		ctl.Raise = RaiseState{Open: true, ServerID: e.ServerID, Input: in, onDone: onDone}
		return
	}
	ctl.host.Bots().UpsertAsync(e.ServerID, in, func(_ agentproto.BotView, err error) {
		if onDone != nil {
			onDone(err)
		}
	})
}

// RenderOverlays draws the introduction, extra bot, delete, and runtime mode dialogs.
func (ctl *Controller) RenderOverlays(c *ui.Context, p kit.Palette) {
	if ctl.Intro.Open {
		ctl.renderIntroDialog(c, p)
	}
	if ctl.Create.Open {
		ctl.renderCreateDialog(c, p)
	}
	if ctl.Delete.Open {
		ctl.renderDeleteDialog(c, p)
	}
	if ctl.Raise.Open {
		ctl.renderRaiseDialog(c, p)
	}
}

func dialogChrome(t *ui.Theme) (scrim, shadow, border float32) {
	scrim, shadow, border = .30, .26, .12
	if t.Dark {
		scrim, shadow, border = .58, .54, .16
	}
	return
}

func formField(c *ui.Context, p kit.Palette, label string, content func()) {
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(p.Text)
		content()
	})
}

func formNote(c *ui.Context, p kit.Palette, text string) {
	ui.Text(c, text).FontSize(11.5).TextColor(p.Muted)
}

// normalizedName trims a typed name the way the server does.
func normalizedName(s string) string { return agentproto.NormalizeBotName(strings.TrimSpace(s)) }

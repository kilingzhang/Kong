// Package bots renders the bot create dialog, the bot page, and the phone Bots tab.
package bots

import (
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
	BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts kit.AdaptiveSheetGestureOpts) bool
	// RenderModelRuntimeFields draws the shared Model and Runtime mode fields.
	RenderModelRuntimeFields(c *ui.Context, p kit.Palette, tx locales.Messages, o kit.ModelRuntimeFieldsOpts)
	// ConnectedServerIDs lists hosts a bot can live on, the local host first.
	ConnectedServerIDs() []string
	ServerLabel(serverID string) string
	// UserProjectsOnServer lists a host's user projects with qualified IDs.
	UserProjectsOnServer(serverID string) []agentproto.Project
	// OpenSession shows a session: in the current pane on desktop, full screen on the phone.
	OpenSession(qualifiedSessionID string)
	// BotWorkSessions lists sessions with this BotID, newest first, with qualified IDs.
	BotWorkSessions(serverID, botID string) []agentproto.Session
	SessionTitleText(title string) string
	// SessionMeta names where a session runs: its project and engine.
	SessionMeta(tx locales.Messages, sess agentproto.Session) string
	QueueToast(kind, title, detail string)
	FormatError(err error) string
	// BotRoutines lists the bot's routines from the scheduled task cache, and
	// the host's time zone for their schedules.
	BotRoutines(serverID, botID string) (tasks []agentproto.ScheduledTask, timeZone string)
	// OpenRoutineEditor opens the scheduled task editor for one of the bot's
	// routines over the workspace; a new routine when task is nil.
	OpenRoutineEditor(serverID, botID string, task *agentproto.ScheduledTask)
	SetRoutineEnabledAsync(serverID, taskID string, enabled bool, onDone func(error))
	RunRoutineNowAsync(serverID, taskID string, onDone func(error))
	DeleteRoutineAsync(serverID, taskID string, onDone func(error))
}

// Controller owns the bot dialogs and the per-bot page state.
type Controller struct {
	host   Host
	Create CreateState
	Delete DeleteState
	Raise  RaiseState
	pages  map[string]*PageState
}

// New creates the bots UI controller.
func New(h Host) *Controller {
	return &Controller{host: h, pages: map[string]*PageState{}}
}

// CreateState is the create dialog's draft.
type CreateState struct {
	Open        bool
	ServerID    string
	Template    string
	Name        string
	Role        string
	AvatarSeed  uint64
	Engine      string
	Model       string
	Effort      string
	ServiceTier string
	// ProjectID is raw on ServerID. Empty means the bot's own folder.
	ProjectID  string
	DecidesFor string
	Picker     kit.ModelPickerUI
	Saving     bool
	Err        string
	Scroll     ui.ScrollState
	// autoName and autoRole hold the template defaults, so switching the
	// template replaces them only while the user has not typed their own.
	autoName string
	autoRole string
	// pendingTemplate is applied on the first render, which has the strings
	// the template fills in. The blank template's value is empty, so the
	// flag, not the value, says whether it still needs applying.
	pendingTemplate      string
	pendingTemplateApply bool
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

// PageState is one bot page's tab and editors.
type PageState struct {
	Tab        string
	Instr      InstructionsState
	Routines   RoutinesState
	Settings   SettingsDraft
	Scroll     ui.ScrollState
	TabsScroll ui.ScrollState
}

// InstructionsState edits BOT.md.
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

// SettingsDraft edits a bot's settings.
type SettingsDraft struct {
	Loaded       bool
	FromUpdated  int64
	Name         string
	Role         string
	AvatarSeed   uint64
	Engine       string
	Model        string
	Effort       string
	ServiceTier  string
	RuntimeMode  string
	ProjectID    string
	DecidesFor   string
	QuietEnabled bool
	QuietStart   string
	QuietEnd     string
	Enabled      bool
	Picker       kit.ModelPickerUI
	Saving       bool
	Err          string
}

// Page tabs, in display order.
const (
	TabInstructions = "instructions"
	TabRoutines     = "routines"
	TabMemory       = "memory"
	TabDecisions    = "decisions"
	TabWork         = "work"
	TabSettings     = "settings"
)

func pageKey(serverID, botID string) string { return serverID + "/" + botID }

func (ctl *Controller) page(e agentchat.BotEntry) *PageState {
	k := pageKey(e.ServerID, e.ID)
	st := ctl.pages[k]
	if st == nil {
		st = &PageState{Tab: TabInstructions}
		ctl.pages[k] = st
	}
	return st
}

// draftFromEntry fills the settings draft from the bot's current state.
func draftFromEntry(e agentchat.BotEntry) SettingsDraft {
	p := agentproto.NormalizeExecutionProfile(e.Profile)
	d := SettingsDraft{
		Loaded:       true,
		FromUpdated:  e.UpdatedAt,
		Name:         e.Name,
		Role:         e.Role,
		AvatarSeed:   e.AvatarSeed,
		Engine:       agentproto.EngineForProfile(p),
		Model:        p.Model,
		Effort:       p.Effort,
		ServiceTier:  p.ServiceTier,
		RuntimeMode:  agentproto.NormalizeRuntimeMode(e.RuntimeMode),
		DecidesFor:   agentproto.NormalizeBotDecidesFor(e.DecidesFor),
		QuietEnabled: e.QuietHours.Enabled,
		QuietStart:   e.QuietHours.Start,
		QuietEnd:     e.QuietHours.End,
		Enabled:      e.Enabled,
	}
	if !e.OwnProject {
		_, d.ProjectID = kit.SplitServerEntityID(e.ProjectID)
	}
	if d.QuietStart == "" || d.QuietEnd == "" {
		def := agentproto.DefaultBotQuietHours()
		d.QuietStart, d.QuietEnd = def.Start, def.End
	}
	return d
}

// dirty reports whether the draft differs from the bot.
func (d *SettingsDraft) dirty(e agentchat.BotEntry) bool {
	base := draftFromEntry(e)
	return d.Name != base.Name || d.Role != base.Role || d.AvatarSeed != base.AvatarSeed ||
		agentproto.NormalizeEngine(d.Engine) != agentproto.NormalizeEngine(base.Engine) ||
		strings.TrimSpace(d.Model) != strings.TrimSpace(base.Model) ||
		d.Effort != base.Effort || d.ServiceTier != base.ServiceTier ||
		agentproto.NormalizeRuntimeMode(d.RuntimeMode) != base.RuntimeMode ||
		d.ProjectID != base.ProjectID || d.DecidesFor != base.DecidesFor ||
		d.QuietEnabled != base.QuietEnabled || d.QuietStart != base.QuietStart || d.QuietEnd != base.QuietEnd ||
		d.Enabled != base.Enabled
}

// upsertInput turns the draft into an update for bot e.
func (d *SettingsDraft) upsertInput(e agentchat.BotEntry) agentproto.BotUpsertInput {
	return agentproto.BotUpsertInput{
		ID:          e.ID,
		Name:        strings.TrimSpace(d.Name),
		Role:        strings.TrimSpace(d.Role),
		AvatarSeed:  d.AvatarSeed,
		Profile:     agentproto.NewUserSelectionProfile(d.Engine, d.Model, d.Effort, d.ServiceTier),
		ProjectID:   d.ProjectID,
		RuntimeMode: agentproto.NormalizeRuntimeMode(d.RuntimeMode),
		DecidesFor:  d.DecidesFor,
		QuietHours:  agentproto.BotQuietHours{Enabled: d.QuietEnabled, Start: d.QuietStart, End: d.QuietEnd},
		Enabled:     d.Enabled,
	}
}

// entryInput is the bot's current settings as an update, for one-field changes.
func entryInput(e agentchat.BotEntry) agentproto.BotUpsertInput {
	d := draftFromEntry(e)
	return d.upsertInput(e)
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

func decidesForOptions(tx locales.Messages) []kit.SelectOption {
	return []kit.SelectOption{
		{Value: agentproto.BotDecidesNone, Label: tx.BotsDecidesNone()},
		{Value: agentproto.BotDecidesOwnWork, Label: tx.BotsDecidesOwn()},
		{Value: agentproto.BotDecidesAll, Label: tx.BotsDecidesAll()},
	}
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

// SetEnabled turns a bot on or off.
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

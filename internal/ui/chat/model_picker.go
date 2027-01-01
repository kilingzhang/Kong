package chat

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// ModelPicked is the agent that is picked, its model and how it is to work.
type ModelPicked struct {
	Server, Agent, Model, Effort string
	Fast                         bool
	// CanSwitch says that another agent may be picked.
	CanSwitch bool
	// Own says that there is something picked to put back.
	Own bool
	// Ultrathink is where the message itself asks for all thought there is, see
	// ReadPromptUltrathink.
	Ultrathink string
	// Window is how much the agent keeps in mind, Thinks whether it always
	// thinks first, and Instance the account it runs with.
	Window    string
	Thinks    bool
	Ultracode bool
	Instance  string
}

// ModelPicker is the popover of a button that picks a model and its effort.
type ModelPicker struct {
	Key    string
	UI     *kit.ModelPickerUI
	Slider *AgentEffortSliderState
	// Place is where it stands beside its button on a computer.
	Place ui.Placement
	// Unlisted offers the agent that is picked also where the computer does not
	// have it, as in a form that was filled in before.
	Unlisted bool
	Now      func() ModelPicked

	// Pick takes a model. With closes the popover has done its work.
	Pick       func(agent, model string, closes bool)
	PickEffort func(value string)
	PickFast   func(on bool)
	Reset      func()
	// These are for what not every agent can, and nil where it is not offered.
	PickWindow    func(window string)
	PickThinks    func(on bool)
	PickUltracode func(on bool)
	PickInstance  func(instance string)
}

// modelPicker is an open ModelPicker.
type modelPicker struct {
	look
	ModelPicker
	now  func() ModelPicked
	list func() modelList
	// sheet says that it is the sheet of a phone, and typing that the user
	// writes in its search.
	sheet  bool
	typing *ui.Signal[bool]
	// shows is how far the models have come in after the user chose others.
	shows *ui.Animated
}

// modelList is what the picker offers.
type modelList struct {
	// Scope is the agent whose models show, or the favorites, and Query what is
	// searched for.
	Scope, Query string
	// Name is that of the agent that is picked.
	Name      string
	Agents    []ComposerAgentSpec
	Favorites []composerModelRowItem
	// Usable is how many of the favorites can be picked now.
	Usable int
	Rows   []composerModelRowItem
	// Folds says that the list is long, and has a button for the rest of it.
	Folds bool
}

// modelListShort is how many models of a long list show at first.
const modelListShort = 4

// offers finds what there is to pick from.
func (m modelPicker) offers() modelList {
	now, st := m.Now(), m.UI
	l := modelList{Agents: m.agents(now), Query: strings.ToLower(strings.TrimSpace(st.Query)), Name: m.Host.EngineDisplayLabel(m.Tx, now.Agent)}
	l.Favorites = m.FavoriteComposerModelRows(m.Tx, now.Server, now.CanSwitch, now.Agent)
	for _, row := range l.Favorites {
		if !row.LockedOther {
			l.Usable++
		}
	}
	l.Scope = strings.TrimSpace(st.Scope)
	known := slices.ContainsFunc(l.Agents, func(a ComposerAgentSpec) bool { return a.ID == l.Scope && (now.CanSwitch || a.ID == now.Agent) })
	if l.Scope != ComposerScopeFavorites && !known {
		l.Scope = now.Agent
	}
	switch {
	case l.Query != "":
		l.Rows = m.searchComposerModelRows(m.Tx, now.Server, l.Query, l.Scope, now.Agent, now.CanSwitch)
	case l.Scope == ComposerScopeFavorites:
		l.Rows = l.Favorites
	default:
		l.Rows = m.agentComposerModelRows(m.Tx, now.Server, l.Scope)
	}
	l.Folds = !m.sheet && l.Query == "" && l.Scope != ComposerScopeFavorites && len(l.Rows) > modelListShort
	if l.Folds && !st.Expanded {
		l.Rows = l.Rows[:modelListShort]
	}
	if !m.sheet {
		l.Rows = withHotkeys(l.Rows, l.hotkeys())
	}
	return l
}

// agents are those the computer has, and the one that is picked.
func (m modelPicker) agents(now ModelPicked) []ComposerAgentSpec {
	agents := m.AvailableComposerAgents(m.Tx, now.Server)
	if now.Agent == "" || slices.ContainsFunc(agents, func(a ComposerAgentSpec) bool { return a.ID == now.Agent }) {
		return agents
	}
	if now.CanSwitch && !m.Unlisted {
		has, known := m.Host.EngineInstalledStatusForServer(now.Server, now.Agent)
		if !has && (known || kit.IsSecondaryOptionalCLIDriver(now.Agent)) {
			return agents
		}
	}
	return append(agents, ComposerAgentSpec{
		ID: now.Agent, Label: m.Host.EngineDisplayLabel(m.Tx, now.Agent), Icon: kit.EngineBrandIcon(now.Agent), Installed: true,
	})
}

// hotkeys is how many of the rows have a key of their own.
func (l modelList) hotkeys() int {
	if l.Scope == ComposerScopeFavorites || l.Query != "" {
		return 9
	}
	return modelListShort
}

// withHotkeys numbers the first rows that can be picked.
func withHotkeys(rows []composerModelRowItem, most int) []composerModelRowItem {
	rows = slices.Clone(rows)
	n := 0
	for i := range rows {
		if !rows[i].LockedOther && n < most {
			n++
			rows[i].Hotkey = n
		}
	}
	return rows
}

// keyed are the rows Command and a number take: those that show, or while the
// effort shows, the favorites or else the first models of the agent.
func (m modelPicker) keyed() []composerModelRowItem {
	l := m.list()
	switch {
	case m.sheet || m.UI.ListOpen:
		return withHotkeys(l.Rows, l.hotkeys())
	case l.Usable > 0:
		return withHotkeys(l.Favorites, 9)
	}
	now := m.now()
	return withHotkeys(m.agentComposerModelRows(m.Tx, now.Server, now.Agent), modelListShort)
}

// pickKey takes the nth row, and cycle goes to the models of the next agent.
func (m modelPicker) pickKey(n int) {
	if i := slices.IndexFunc(m.keyed(), func(r composerModelRowItem) bool { return r.Hotkey == n }); i >= 0 {
		row := m.keyed()[i]
		m.Pick(row.Engine, row.Value, true)
	}
}

func (m modelPicker) cycle(by int) {
	if !m.sheet && !m.UI.ListOpen {
		return
	}
	now, l, scopes := m.now(), m.list(), []string{ComposerScopeFavorites}
	for _, a := range l.Agents {
		if now.CanSwitch || a.ID == now.Agent {
			scopes = append(scopes, a.ID)
		}
	}
	at := max(0, slices.Index(scopes, l.Scope))
	m.show(scopes[(at+by+len(scopes))%len(scopes)])
}

// show shows the models of an agent, or the favorites.
func (m modelPicker) show(scope string) {
	m.EnsureModelCatalogForScopeAsync(m.now().Server, scope)
	if m.list().Scope == scope && m.UI.Scope == scope {
		return
	}
	m.UI.Scope, m.UI.Expanded = scope, false
}

// turnTo is show for a click: what comes comes in softly.
func (m modelPicker) turnTo(scope string) {
	before := m.list().Scope
	m.UI.Query = ""
	m.show(scope)
	if before != scope {
		m.comesIn()
	}
}

func (m modelPicker) comesIn() {
	if !kit.MotionContextDisabled() {
		m.shows.Jump(.76)
		m.shows.Animate(1, modelsComeIn)
	}
}

// modelName is the name of the model that is picked.
func (m modelPicker) modelName() string {
	now := m.now()
	if now.Model == "" {
		return m.Tx.AgentModelDefault()
	}
	return m.agentComposerModelDisplayLabel(m.Tx, now.Server, now.Agent, now.Model)
}

// slider is the one for the effort.
func (m modelPicker) slider() effortSlider {
	return effortSlider{
		look: m.look, State: m.Slider,
		Model: func() string { now := m.now(); return now.Agent + "|" + now.Model },
		Options: func() []kit.SelectOption {
			now := m.now()
			return m.Host.EffortSelectOptionsForEngine(m.Tx, now.Server, now.Agent, now.Model)
		},
		Value: func() string { return m.now().Effort },
		Usual: func() string {
			now := m.now()
			return m.Host.DefaultEffortForEngineModel(now.Server, now.Agent, now.Model)
		},
		Locked: m.locked, Pick: m.PickEffort,
	}
}

// locked reports whether the message itself says how hard to think.
func (m modelPicker) locked() bool {
	now := m.now()
	return now.Ultrathink == "body" && m.Host.ProviderCapabilitiesForServer(now.Server, now.Agent).SupportsPromptUltrathink
}

// fastMode is what the button for the fast mode can do: known is for an agent
// that has one, and why says what keeps it from being used.
func (m modelPicker) fastMode() (known bool, why string) {
	now := m.now()
	if !m.Host.ProviderCapabilitiesForServer(now.Server, now.Agent).SupportsFastMode || kit.IsSecondaryOptionalCLIDriver(now.Agent) {
		return false, ""
	}
	if now.Agent == agentproto.EngineClaude {
		if st, ok := m.Host.ClaudeStatusForServer(now.Server); ok && strings.EqualFold(strings.TrimSpace(st.FastModeState), "cooldown") {
			return true, m.Tx.AgentFastModeCooldown()
		}
	}
	if !m.Host.ModelSupportsFastForEngine(now.Server, now.Agent, now.Model) {
		return true, m.Tx.AgentFastModeUnsupported()
	}
	return true, ""
}

// modelSwitch turns one of the things on that only some models can.
type modelSwitch struct {
	Key, Label string
	On         bool
	Run        func()
}

func (m modelPicker) switches() []modelSwitch {
	now := m.now()
	var out []modelSwitch
	if opt, ok := m.Host.ModelOptionForEngine(now.Server, now.Agent, now.Model); ok {
		if slices.Contains(opt.ContextWindows, "1m") && m.PickWindow != nil {
			on, next := strings.EqualFold(strings.TrimSpace(now.Window), "1m"), "1m"
			if on {
				next = "200k"
			}
			out = append(out, modelSwitch{"1m", m.Tx.ClaudeOption1MContext(), on, func() { m.PickWindow(next) }})
		}
		if opt.SupportsThinkingToggle && m.PickThinks != nil {
			out = append(out, modelSwitch{"think", m.Tx.ClaudeOptionThinking(), now.Thinks, func() { m.PickThinks(!now.Thinks) }})
		}
		if opt.SupportsUltracodeMode() && m.PickUltracode != nil {
			out = append(out, modelSwitch{"ultra", m.Tx.ClaudeOptionUltracode(), now.Ultracode, func() { m.PickUltracode(!now.Ultracode) }})
		}
	}
	if now.Agent != agentproto.EngineClaude || m.PickInstance == nil {
		return out
	}
	st, _ := m.Host.ClaudeStatusForServer(now.Server)
	if len(st.Config.Instances) < 2 {
		return out
	}
	current := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(now.Instance)), "claude:")
	if current == "" {
		current = strings.TrimSpace(st.Config.ActiveInstanceID)
	}
	for _, one := range st.Config.Instances {
		out = append(out, modelSwitch{
			"account-" + one.ID, kit.FirstNonEmptyString(strings.TrimSpace(one.Name), one.ID), strings.EqualFold(current, one.ID),
			func() { m.PickInstance("claude:" + one.ID) },
		})
	}
	return out
}

// modelPickerCanRefresh reports the agent whose models can be read anew while
// they show. The favorites and what a search finds are of several.
func modelPickerCanRefresh(scope, query string) (string, bool) {
	agent, ok := agentproto.ParseEngine(scope)
	if !ok || strings.TrimSpace(query) != "" {
		return "", false
	}
	switch agent {
	case agentproto.EngineCodex, agentproto.EngineClaude, agentproto.EngineAntigravity:
		return agent, true
	}
	return agent, kit.IsSecondaryOptionalCLIDriver(agent)
}

func (a *Controller) refreshModels(server, agent string) {
	switch agent {
	case agentproto.EngineCodex:
		a.RefreshCodexStatusForServerAsync(server)
	case agentproto.EngineClaude:
		a.Host.RefreshClaudeStatusForServerAsync(server, true)
	case agentproto.EngineAntigravity:
		a.RefreshAntigravityModelsForServerAsync(server)
	default:
		if kit.IsSecondaryOptionalCLIDriver(agent) {
			a.gwMgr.RefreshExternalEngineModelsAsync(server, agent, true)
		}
	}
}

// RenderModelPicker is o for anchor, the button that opens it.
func (a *Controller) RenderModelPicker(anchor ui.Element, o ModelPicker) {
	l := a.lookHere()
	live.Sync(func() {
		if !o.UI.Open {
			o.UI.Close()
		}
	})
	typing := ui.NewSignal(false).OwnedWrite()
	surf := l.surf()
	kit.PhonePopoverOrSheet(anchor, kit.PhonePopoverSheetOpts{
		Key: "model-effort-sheet-" + o.Key, Open: live.Field(func() *bool { return &o.UI.Open }), Title: l.Tx.AgentModelPickerLabel(),
		SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder, Place: o.Place, OnOpenSheet: a.Host.BlurFocusedInputs,
		DragHeader: func() float32 {
			if typing.Peek() || strings.TrimSpace(o.UI.Query) != "" {
				return 72
			}
			return 156
		},
	}, func(panel ui.Element, sheet bool) {
		typing.Set(false)
		m := modelPicker{look: l, ModelPicker: o, now: live.Of(o.Now), sheet: sheet, typing: typing, shows: ui.NewAnimated(1, modelsComeIn)}
		m.list = live.Of(m.offers)
		for n := range 9 {
			panel.OverlayShortcut(ui.Cmd, ui.Key1+ui.Key(n), func() { m.pickKey(n + 1) })
		}
		panel.OverlayShortcut(ui.Cmd, ui.KeyBracketLeft, func() { m.cycle(-1) })
		panel.OverlayShortcut(ui.Cmd, ui.KeyBracketRight, func() { m.cycle(1) })
		if sheet {
			m.onPhone()
			return
		}
		m.onComputer(panel)
	})
}

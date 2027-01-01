package bots

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// agentState changes what a Bot runs on and its mode. It sits in the Bot's
// menu: the chat and the profile do not show either. Every change counts at
// once.
type agentState struct {
	open bool
	busy bool
	err  string
	bot  agentchat.BotEntry
	// The draft, as the fields edit it. An empty one means the default.
	engine, model, effort, tier string
	// saved is the agent part of the draft as the Bot has it.
	saved [4]string
	// mode is the Bot's runtime mode, or empty when the Bot's computer runs an
	// older Kong.
	mode   string
	picker kit.ModelPickerUI
}

func (st *agentState) agentDraft() [4]string {
	return [4]string{st.engine, st.model, st.effort, st.tier}
}

// putBack takes the draft back to what the Bot has.
func (st *agentState) putBack() {
	st.engine, st.model, st.effort, st.tier = st.saved[0], st.saved[1], st.saved[2], st.saved[3]
	st.mode = st.bot.RuntimeMode
}

// OpenAgent shows the agent, model, effort and runtime mode of a Bot.
func (ctl *Controller) OpenAgent(e agentchat.BotEntry) {
	st := agentState{open: true, bot: e, engine: agentproto.EngineForProfile(e.Profile), model: e.Profile.Model, effort: e.Profile.Effort, mode: e.RuntimeMode}
	if strings.EqualFold(e.Profile.ServiceTier, "fast") {
		st.tier = "fast"
	}
	st.picker.Reset(st.engine)
	st.saved = st.agentDraft()
	ctl.agent = st
	ctl.host.LoadAgents(e.ServerID)
}

// closeAgent closes the list of models first, then the dialog.
func (ctl *Controller) closeAgent() {
	if st := &ctl.agent; st.picker.Open {
		st.picker.Close()
		return
	}
	ctl.saveAgent()
	ctl.agent = agentState{}
}

// profile is what the draft makes of the Bot's agent.
func (st *agentState) profile() agentproto.ExecutionProfile {
	was := st.bot.Profile
	tier := st.tier
	if tier == "" {
		tier = "default" // an empty one would leave fast mode as it was
	}
	next := agentproto.NewUserSelectionProfile(st.engine, st.model, st.effort, tier)
	if was.ProviderInstanceID != "" && st.engine == agentproto.EngineForProfile(was) {
		next.ProviderInstanceID = was.ProviderInstanceID
	}
	return next
}

// saveAgent keeps what changed. While the list of models is open the user is
// still choosing.
func (ctl *Controller) saveAgent() {
	st := &ctl.agent
	if st.busy || st.picker.Open {
		return
	}
	in, draft, bot, mode := agentproto.BotUpsertInput{ID: st.bot.ID}, st.agentDraft(), st.bot, st.mode
	// Only what changed: a new mode must not wait on an agent that is signed out.
	if draft != st.saved {
		next := st.profile()
		in.Profile = &next
	}
	if mode != bot.RuntimeMode {
		in.RuntimeMode = &mode
	}
	if in.Profile == nil && in.RuntimeMode == nil {
		return
	}
	st.busy, st.err = true, ""
	ctl.host.Bots().UpsertAsync(bot.ServerID, in, func(_ agentproto.BotView, err error) {
		st := &ctl.agent
		if !st.open || st.bot.ServerID != bot.ServerID || st.bot.ID != bot.ID {
			if err != nil { // the dialog is gone, so it says so elsewhere
				ctl.host.QueueToast("error", bot.Name, ctl.host.FormatError(err))
			}
			return
		}
		st.busy = false
		if err != nil {
			st.err = ctl.host.FormatError(err)
			st.putBack()
			return
		}
		if in.Profile != nil {
			st.bot.Profile = *in.Profile
		}
		st.saved, st.bot.RuntimeMode = draft, mode
	})
}

func (ctl *Controller) renderAgent(p kit.Palette, tx locales.Messages) {
	st := &ctl.agent
	bot := func() agentchat.BotEntry { return st.bot }
	ctl.dialog(dialogSpec{key: "bots-agent", open: func() *bool { return &st.open }, width: 380, close: ctl.closeAgent, body: func(func() float32) {
		live.Sync(ctl.saveAgent)
		// The parts have room of their own at the sides, as in the card of any
		// agent.
		ui.Column().Key("bots-agent-body").Style(s.AlignSelf(s.Stretch), s.Margin(-6, -8, -4, -8), s.Gap(3)).Children(func() {
			live.From(func() string { return st.bot.Name }, func(name string) {
				ctl.ShowFace(bot, func(f kit.BotFace) { kit.RenderWhoHead(p, kit.WhoLook{Face: &f}, name, tx.BotsAgentDesc(name)) })
			})
			live.From(func() bool { return st.mode != "" }, func(hasMode bool) {
				fields := kit.ModelRuntimeFieldsOpts{
					Key: "bots-agent", ServerID: st.bot.ServerID, Engine: &st.engine, Model: &st.model, Effort: &st.effort, ServiceTier: &st.tier,
					Picker: &st.picker,
				}
				if hasMode {
					fields.RuntimeMode = &st.mode
				}
				ctl.host.RenderAgentFields(p, fields)
			})
		})
		dialogError(p, "bots-agent-err", func() string { return st.err })
	}})
}

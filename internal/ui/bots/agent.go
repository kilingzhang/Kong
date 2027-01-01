package bots

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

// agentState changes what a Bot runs on and its mode. It sits in the Bot's
// menu: the chat and the profile do not show either. Every change counts at
// once.
type agentState struct {
	open bool
	// shown is what the dialog itself says: Escape and a press beside it take
	// it away, and closeAgent has a say in that.
	shown bool
	busy  bool
	err   string
	bot   agentchat.BotEntry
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
	st := agentState{open: true, shown: true, bot: e, engine: agentproto.EngineForProfile(e.Profile), model: e.Profile.Model, effort: e.Profile.Effort, mode: e.RuntimeMode}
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

func (ctl *Controller) renderAgent(c *ui.Context, p kit.Palette) {
	tx := ctl.host.Tx(c)
	st := &ctl.agent
	if !st.shown {
		if ctl.closeAgent(); !st.open {
			return
		}
		st.shown = true
	}
	face := ctl.Face(c, st.bot)
	ctl.dialog(c, dialogSpec{key: "bots-agent", open: &st.shown, width: 380, close: ctl.closeAgent, body: func(float32) {
		// The parts have room of their own at the sides, as in the card of any
		// agent.
		ui.Column(c.Key("bots-agent-body")).AlignSelf(ui.Stretch).Margin(-6, -8, -4, -8).Gap(3).Children(func() {
			kit.RenderWhoHead(c, p, kit.WhoLook{Face: &face}, st.bot.Name, tx.BotsAgentDesc(st.bot.Name))
			fields := kit.ModelRuntimeFieldsOpts{
				Key: "bots-agent", ServerID: st.bot.ServerID, Engine: &st.engine, Model: &st.model, Effort: &st.effort, ServiceTier: &st.tier,
				Picker: &st.picker,
			}
			if st.mode != "" {
				fields.RuntimeMode = &st.mode
			}
			ctl.host.RenderAgentFields(c, p, fields)
		})
		dialogError(c, p, "bots-agent-err", st.err)
		ctl.saveAgent()
	}})
}

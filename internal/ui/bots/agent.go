package bots

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

// agentState changes what a Bot runs on and its mode. It sits in the Bot's
// menu: the chat and the profile do not show either.
type agentState struct {
	open bool
	busy bool
	err  string
	bot  agentchat.BotEntry
	// The draft, as the model field edits it. An empty one means the default.
	engine, model, effort, tier string
	// opened is the agent part of the draft as the dialog opened.
	opened [4]string
	// mode is the Bot's runtime mode, or empty when the Bot's computer runs an
	// older Kong.
	mode   string
	picker kit.ModelPickerUI
}

func (st *agentState) agentDraft() [4]string {
	return [4]string{st.engine, st.model, st.effort, st.tier}
}

// OpenAgent shows the agent, model, effort and runtime mode of a Bot.
func (ctl *Controller) OpenAgent(e agentchat.BotEntry) {
	st := agentState{open: true, bot: e, engine: agentproto.EngineForProfile(e.Profile), model: e.Profile.Model, effort: e.Profile.Effort, mode: e.RuntimeMode}
	if strings.EqualFold(e.Profile.ServiceTier, "fast") {
		st.tier = "fast"
	}
	st.picker.Reset(st.engine)
	st.opened = st.agentDraft()
	ctl.agent = st
	ctl.host.LoadAgents(e.ServerID)
}

// closeAgent closes the list of models first, then the dialog.
func (ctl *Controller) closeAgent() {
	switch st := &ctl.agent; {
	case st.busy:
	case st.picker.Open:
		st.picker.Close()
	default:
		ctl.agent = agentState{}
	}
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

func (ctl *Controller) saveAgent() {
	st := &ctl.agent
	if st.busy {
		return
	}
	st.picker.Close()
	in := agentproto.BotUpsertInput{ID: st.bot.ID}
	// Only what changed: a new mode must not wait on an agent that is signed out.
	if st.agentDraft() != st.opened {
		next := st.profile()
		in.Profile = &next
	}
	if st.mode != st.bot.RuntimeMode {
		mode := st.mode
		in.RuntimeMode = &mode
	}
	if in.Profile == nil && in.RuntimeMode == nil {
		ctl.agent = agentState{}
		return
	}
	st.busy, st.err = true, ""
	ctl.host.Bots().UpsertAsync(st.bot.ServerID, in, func(_ agentproto.BotView, err error) {
		st.busy = false
		if err != nil {
			st.err = ctl.host.FormatError(err)
			return
		}
		ctl.agent = agentState{}
	})
}

func (ctl *Controller) renderAgent(c *ui.Context, p kit.Palette) {
	tx := ctl.host.Tx(c)
	st := &ctl.agent
	ctl.dialog(c, dialogSpec{key: "bots-agent", open: &st.open, width: 380, close: ctl.closeAgent, body: func(float32) {
		dialogTitle(c, p, tx.BotsAgent(), tx.BotsAgentDesc(st.bot.Name))
		fields := kit.ModelRuntimeFieldsOpts{
			Key: "bots-agent", ServerID: st.bot.ServerID, Engine: &st.engine, Model: &st.model, Effort: &st.effort, ServiceTier: &st.tier,
			Picker: &st.picker, Disabled: st.busy, NameAgent: true,
		}
		if st.mode != "" {
			fields.RuntimeMode = &st.mode
		}
		ctl.host.RenderAgentFields(c, p, fields)
		dialogError(c, p, "bots-agent-err", st.err)
		ui.Row(c).Gap(8).FillWidth().Children(func() {
			ctl.dialogButtons(c,
				kit.SettingsButton(c, "bots-agent-cancel", p, tx.BotsCancel()).Disabled(st.busy).OnClick(func() {
					st.picker.Close()
					ctl.closeAgent()
				}),
				kit.SettingsPrimaryButton(c, "bots-agent-ok", p, tx.BotsSave()).Disabled(st.busy).OnClick(ctl.saveAgent))
		})
	}})
}

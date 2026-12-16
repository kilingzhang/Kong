package bots

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

// agentState changes what a Bot runs on. It sits in the Bot's menu: the chat
// and the profile do not say which agent is at work.
type agentState struct {
	open bool
	busy bool
	err  string
	bot  agentchat.BotEntry
	// The draft, as the model field edits it. An empty one means the default.
	engine, model, effort, tier string
	picker                      kit.ModelPickerUI
}

// OpenAgent shows the agent, model and effort of a Bot.
func (ctl *Controller) OpenAgent(e agentchat.BotEntry) {
	st := agentState{open: true, bot: e, engine: agentproto.EngineForProfile(e.Profile), model: e.Profile.Model, effort: e.Profile.Effort}
	if strings.EqualFold(e.Profile.ServiceTier, "fast") {
		st.tier = "fast"
	}
	st.picker.Reset(st.engine)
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
	st.busy, st.err = true, ""
	next := st.profile()
	ctl.host.Bots().UpsertAsync(st.bot.ServerID, agentproto.BotUpsertInput{ID: st.bot.ID, Profile: &next}, func(_ agentproto.BotView, err error) {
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
		ctl.host.RenderAgentFields(c, p, kit.ModelRuntimeFieldsOpts{
			Key: "bots-agent", ServerID: st.bot.ServerID, Engine: &st.engine, Model: &st.model, Effort: &st.effort, ServiceTier: &st.tier,
			Picker: &st.picker, Disabled: st.busy, NameAgent: true,
		})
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

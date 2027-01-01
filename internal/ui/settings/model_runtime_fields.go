package settings

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// modelFields are the fields for a model and the way it runs, over the draft of
// a form.
type modelFields struct {
	s  *Controller
	p  kit.Palette
	tx locales.Messages
	kit.ModelRuntimeFieldsOpts
}

func (f *modelFields) engine() string { return agentproto.NormalizeEngine(*f.Engine) }
func (f *modelFields) model() string  { return strings.TrimSpace(*f.Model) }

// effort is how much the model thinks: what was chosen, or what suits it.
func (f *modelFields) effort() string {
	if chosen := strings.TrimSpace(*f.Effort); chosen != "" {
		return chosen
	}
	return f.s.DefaultEffortForEngineModel(f.ServerID, f.engine(), f.model())
}

func (f *modelFields) fast() bool {
	return strings.EqualFold(strings.TrimSpace(*f.ServiceTier), "fast") && f.s.ModelSupportsFastForEngine(f.ServerID, f.engine(), f.model())
}

func (f *modelFields) modelName() string {
	engine, model := f.engine(), f.model()
	if model != "" {
		for _, opt := range f.s.ModelSelectOptionsForEngine(f.tx, f.ServerID, engine) {
			if opt.Value == model {
				return opt.Label
			}
		}
		return model
	}
	if engine == agentproto.EngineAntigravity || engine == agentproto.EngineClaude {
		if usual, ok := f.s.ModelOptionForEngine(f.ServerID, engine, ""); ok && strings.TrimSpace(usual.DisplayName) != "" {
			return strings.TrimSpace(usual.DisplayName)
		}
	}
	return f.tx.AgentModelDefault()
}

// RenderModelRuntimeFields draws the Model and Runtime mode fields that the
// scheduled task editor and a Bot's dialog share.
func (s *Controller) RenderModelRuntimeFields(p kit.Palette, tx locales.Messages, o kit.ModelRuntimeFieldsOpts) {
	f := &modelFields{s, p, tx, o}
	picker := o.Picker
	live.Sync(func() {
		if o.Disabled || !picker.Open {
			picker.Close()
		}
	})
	ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(10), style.Align(style.Start)).Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(220)).Children(func() {
			labeledBy(4, p, tx.SchedTaskFieldModel(), f.modelPill)
		})
		if o.RuntimeMode != nil {
			ui.Column().Style(style.NoShrink(true)).Children(f.runtimeMode)
		}
	})
}

func (f *modelFields) modelPill() {
	secondary, tertiary := f.s.host.AgentChatTones(kit.Theme(), f.p)
	picker := f.Picker
	pill := kit.RenderSettingsModelEffortPill(f.p, tertiary, secondary, f.tx, kit.SettingsModelEffortPillOpts{
		Key: f.Key + "-model-effort",
		Now: func() kit.ModelEffort {
			return kit.ModelEffort{Engine: f.engine(), ModelName: f.modelName(), EffortLabel: kit.AgentEffortLabel(f.tx, f.effort()), IsFast: f.fast()}
		},
		IsOpen:    func() bool { return picker.Open },
		Disabled:  func() bool { return f.Disabled },
		FillWidth: true,
	}).OnClick(func() {
		kit.PlayTouchHapticSelection()
		if picker.Open {
			picker.Close()
			return
		}
		picker.Open, picker.ListOpen, picker.Query, picker.Scope = true, false, "", f.engine()
		f.s.host.EnsureScheduledTaskModelCatalogsAsync(f.ServerID)
	})
	f.s.host.RenderModelEffortPopover(pill, ModelEffortPopoverOpts{
		KeyID: f.Key, ServerID: f.ServerID, Picker: picker,
		Now: func() ModelChoice {
			return ModelChoice{Engine: f.engine(), Model: f.model(), Effort: f.effort(), Fast: f.fast(), Own: *f.Effort != "" || *f.ServiceTier != ""}
		},
		OnSelectModel:  f.takeModel,
		OnSelectEffort: func(effort string) { *f.Effort = strings.TrimSpace(effort) },
		OnToggleFast: func(fast bool) {
			if *f.ServiceTier = ""; fast {
				*f.ServiceTier = "fast"
			}
		},
		OnReset: func() { *f.Effort, *f.ServiceTier = "", "" },
	})
}

// takeModel chooses a model, and drops the ways to run it which it does not
// know.
func (f *modelFields) takeModel(engine, model string, closePopover bool) {
	engine = agentproto.NormalizeEngine(engine)
	*f.Engine, *f.Model = engine, strings.TrimSpace(model)
	if !f.s.ModelSupportsFastForEngine(f.ServerID, engine, *f.Model) {
		*f.ServiceTier = ""
	}
	if !slices.ContainsFunc(f.s.EffortSelectOptionsForEngine(f.tx, f.ServerID, engine, *f.Model), func(o kit.SelectOption) bool { return o.Value == *f.Effort }) {
		*f.Effort = ""
	}
	f.Picker.ListOpen, f.Picker.Query = false, ""
	if closePopover {
		f.Picker.Open = false
	}
}

// runtimeMode is the Runtime mode field, by itself where the agent is picked in
// a card.
func (f *modelFields) runtimeMode() {
	labeledBy(4, f.p, f.tx.SchedTaskFieldRuntimeMode(), func() {
		sandbox := f.s.host.RenderSandboxSelect(f.Key+"-runtime-mode", SandboxSelectOpts{
			ServerID: f.ServerID, Cwd: f.Cwd, Engine: f.engine, Selected: f.RuntimeMode,
		}).Disabled(f.Disabled).Style(style.AlignSelf(style.Start), style.Disabled(style.Opacity(.275)))
		if kit.UsesTouchControls() {
			kit.SoftFill(sandbox, kit.Theme()).Style(style.Height(34), style.Padding(0, 12), style.Radius(9))
			return
		}
		kit.SettingsControlFill(sandbox).Style(style.Height(28), style.Padding(0, 10), style.Radius(8), style.BorderWidth(1), style.BorderColor(style.Palette.Text.Alpha(.12)))
	})
}

// RenderAgentChoice has, in the card or the dialog about an agent, which one it
// is, side by side, and its model under them. The agents are those that the
// computer has, and the one that is picked now.
func (s *Controller) RenderAgentChoice(p kit.Palette, tx locales.Messages, o kit.ModelRuntimeFieldsOpts) {
	type agent struct {
		engine    string
		signedOut bool
	}
	now := func() string { return agentproto.NormalizeEngine(*o.Engine) }
	live.From(func() (agents []agent) {
		for _, engine := range agentproto.AgentEngines {
			if has, _ := s.EngineInstalledStatusForServer(o.ServerID, engine); has || engine == now() {
				agents = append(agents, agent{engine, engine != now() && s.EngineSignedOutForServer(o.ServerID, engine)})
			}
		}
		return agents
	}, func(agents []agent) {
		picks := make([]kit.WhoPick, len(agents))
		for i, a := range agents {
			picks[i] = kit.WhoPick{
				Key: "agent-" + a.engine, Label: kit.EngineName(a.engine),
				On:  func() bool { return a.engine == now() },
				Off: func() bool { return a.signedOut || o.Disabled },
				Run: func() {
					*o.Engine, *o.Model, *o.Effort, *o.ServiceTier = a.engine, "", "", ""
					o.Picker.Reset(a.engine)
				},
			}
			if a.signedOut {
				picks[i].Label += " · " + tx.RoomStartSignedOut()
			}
		}
		kit.RenderWhoPicks(p, tx.RoomStartAgent(), picks)
	})
	kit.RenderWhoPart("model", func() { s.RenderModelRuntimeFields(p, tx, o) })
}

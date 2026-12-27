package settings

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// RenderModelRuntimeFields draws the Model and Runtime mode fields that the
// scheduled task editor and a Bot's dialog share.
func (s *Controller) RenderModelRuntimeFields(c *ui.Context, p kit.Palette, tx locales.Messages, o kit.ModelRuntimeFieldsOpts) {
	t := c.Theme()
	secondary, tertiary := s.host.AgentChatTones(t, p)
	_, _, _, _, _, _, segmentColor, _ := kit.SettingsSurfacesFor(t)
	pk := o.Picker
	if o.Disabled && pk.Open {
		pk.Close()
	}
	effEngine := agentproto.NormalizeEngine(*o.Engine)
	effModel := strings.TrimSpace(*o.Model)
	modelName := tx.AgentModelDefault()
	if effModel != "" {
		modelName = effModel
		for _, opt := range s.ModelSelectOptionsForEngine(tx, o.ServerID, effEngine) {
			if opt.Value == effModel {
				modelName = opt.Label
				break
			}
		}
	} else if effEngine == agentproto.EngineAntigravity || effEngine == agentproto.EngineClaude {
		if defMod, ok := s.ModelOptionForEngine(o.ServerID, effEngine, ""); ok && strings.TrimSpace(defMod.DisplayName) != "" {
			modelName = strings.TrimSpace(defMod.DisplayName)
		}
	}
	recEffort := s.DefaultEffortForEngineModel(o.ServerID, effEngine, effModel)
	shownEffort := strings.TrimSpace(*o.Effort)
	if shownEffort == "" {
		shownEffort = recEffort
	}
	effortLbl := kit.AgentEffortLabel(tx, shownEffort)
	isFast := s.ModelSupportsFastForEngine(o.ServerID, effEngine, effModel) && strings.EqualFold(strings.TrimSpace(*o.ServiceTier), "fast")

	label := tx.SchedTaskFieldModel()
	if o.NameAgent {
		label = s.EngineDisplayLabel(tx, effEngine)
	}
	ui.Row(c).FillWidth().Wrap().Gap(10).Children(func() {
		ui.Column(c).Grow(1).MinWidth(220).Children(func() {
			field := func(content func()) { s.schedEditorField(c, p, label, content) }
			if o.Bare {
				field = func(content func()) { content() }
			}
			field(func() {
				pill := kit.RenderSettingsModelEffortPill(c, t, p, tertiary, secondary, tx, kit.SettingsModelEffortPillOpts{
					Key:         o.Key + "-model-effort",
					Engine:      effEngine,
					ModelName:   modelName,
					EffortLabel: effortLbl,
					IsFast:      isFast,
					IsOpen:      pk.Open,
					Disabled:    o.Disabled,
					FillWidth:   true,
				})
				pill.OnClick(func() {
					if o.Disabled {
						return
					}
					s.host.TouchHapticSelection(c)
					if pk.Open {
						pk.Close()
					} else {
						pk.Open = true
						pk.ListOpen = false
						pk.Query = ""
						pk.Scope = effEngine
						pk.OpenedAt = c.Now()
						s.host.EnsureScheduledTaskModelCatalogsAsync(o.ServerID)
					}
				})
				if pk.Open && !o.Disabled {
					s.renderModelRuntimePopover(c, pill, tx, o, modelPopoverShown{engine: effEngine, model: effModel, effort: shownEffort, fast: isFast})
				}
			})
		})
		if o.RuntimeMode == nil {
			return
		}
		ui.Column(c).Shrink(0).Children(func() {
			s.schedEditorField(c, p, tx.SchedTaskFieldRuntimeMode(), func() {
				sandbox := s.host.RenderSandboxSelect(c, o.Key+"-runtime-mode", SandboxSelectOpts{
					ServerID:  o.ServerID,
					Engine:    effEngine,
					Cwd:       o.Cwd,
					Selected:  o.RuntimeMode,
					Effective: *o.RuntimeMode,
				})
				if kit.UsesTouchControls(c) {
					sandbox.Height(34).Padding(0, 12).Radius(9).Disabled(o.Disabled)
					if o.Disabled {
						sandbox.Opacity(0.55)
					} else if !sandbox.Pressed() && !kit.TouchHover(c, sandbox) {
						bg := t.Text.Alpha(.06)
						if t.Dark {
							bg = t.Text.Alpha(.09)
						}
						sandbox.Background(bg)
					}
				} else {
					sandbox.Height(28).Padding(0, 10).Radius(8).Border(1, t.Text.Alpha(0.12)).
						Disabled(o.Disabled)
					if o.Disabled {
						sandbox.Opacity(0.55)
					} else if !sandbox.Pressed() && !kit.TouchHover(c, sandbox) {
						sandbox.Background(kit.SettingsButtonFill(t, segmentColor, false, false))
					}
				}
			})
		})
	})
}

// modelPopoverShown is what the model pill currently shows.
type modelPopoverShown struct {
	engine, model, effort string
	fast                  bool
}

func (s *Controller) renderModelRuntimePopover(
	c *ui.Context, anchor ui.Element, tx locales.Messages, o kit.ModelRuntimeFieldsOpts, shown modelPopoverShown,
) {
	effEngine, effModel, shownEffort, isFast := shown.engine, shown.model, shown.effort, shown.fast
	pk := o.Picker
	s.host.RenderModelEffortPopover(c, anchor, ModelEffortPopoverOpts{
		KeyID:           o.Key,
		AttachFrom:      ui.AnchorBottomStart,
		AttachTo:        ui.AnchorTopStart,
		ServerID:        o.ServerID,
		Engine:          effEngine,
		CanSwitchEngine: true,
		Model:           effModel,
		ShownEffort:     shownEffort,
		FastMode:        isFast,
		HasOverride:     *o.Effort != "" || *o.ServiceTier != "",
		State: ModelEffortPickerState{
			Open:           &pk.Open, // clicks run after this frame, so no copy
			ListOpen:       &pk.ListOpen,
			Query:          &pk.Query,
			Scope:          &pk.Scope,
			FavOnly:        &pk.FavOnly,
			Expanded:       &pk.Expanded,
			OpenedAt:       &pk.OpenedAt,
			StageChangedAt: &pk.StageChangedAt,
		},
		OnSelectModel: func(engine, model string, closePopover bool) {
			normEngine := agentproto.NormalizeEngine(engine)
			*o.Engine = normEngine
			*o.Model = strings.TrimSpace(model)
			if !s.ModelSupportsFastForEngine(o.ServerID, normEngine, *o.Model) {
				*o.ServiceTier = ""
			}
			if *o.Effort != "" {
				valid := false
				for _, opt := range s.EffortSelectOptionsForEngine(tx, o.ServerID, normEngine, *o.Model) {
					if opt.Value == *o.Effort {
						valid = true
						break
					}
				}
				if !valid {
					*o.Effort = ""
				}
			}
			pk.ListOpen = false
			pk.Query = ""
			if closePopover {
				pk.Open = false
			}
		},
		OnSelectEffort: func(val string) {
			*o.Effort = strings.TrimSpace(val)
		},
		OnToggleFast: func(nextFast bool) {
			if nextFast {
				*o.ServiceTier = "fast"
			} else {
				*o.ServiceTier = ""
			}
		},
		OnReset: func() {
			*o.Effort = ""
			*o.ServiceTier = ""
		},
	})
	if !pk.Open {
		pk.Close()
	}
}

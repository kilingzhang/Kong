package settings

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func scheduledTaskResolvedCwd(st *ScheduledTasksState, projs []agentproto.Project) string {
	d := &st.EditorUI.Draft
	taskCwd := ""
	for _, proj := range projs {
		_, rawPID := kit.SplitServerEntityID(proj.ID)
		if rawPID == d.ProjectID {
			taskCwd = proj.RootPath
			break
		}
	}
	if d.WorkspaceMode == agentproto.ScheduledWorkspaceExistingWorktree && strings.TrimSpace(d.CheckoutPath) != "" {
		taskCwd = strings.TrimSpace(d.CheckoutPath)
	}
	return taskCwd
}

func (s *Controller) renderScheduledTaskModelAndRuntimeRow(
	c *ui.Context, p kit.Palette, tx locales.Messages,
	st *ScheduledTasksState,
	projs []agentproto.Project, controlsDisabled bool,
) {
	d := &st.EditorUI.Draft
	t := c.Theme()
	secondary, tertiary := s.host.AgentChatTones(t, p)
	_, _, _, _, _, _, segmentColor, _ := kit.SettingsSurfacesFor(t)
	effEngine := agentproto.NormalizeEngine(d.Engine)
	effModel := strings.TrimSpace(d.Model)
	modelName := tx.AgentModelDefault()
	if effModel != "" {
		modelName = effModel
		for _, opt := range s.ModelSelectOptionsForEngine(tx, d.ServerID, effEngine) {
			if opt.Value == effModel {
				modelName = opt.Label
				break
			}
		}
	} else if effEngine == agentproto.EngineAntigravity || effEngine == agentproto.EngineClaude {
		if defMod, ok := s.ModelOptionForEngine(d.ServerID, effEngine, ""); ok && strings.TrimSpace(defMod.DisplayName) != "" {
			modelName = strings.TrimSpace(defMod.DisplayName)
		}
	}
	recEffort := s.DefaultEffortForEngineModel(d.ServerID, effEngine, effModel)
	shownEffort := strings.TrimSpace(d.Effort)
	if shownEffort == "" {
		shownEffort = recEffort
	}
	effortLbl := kit.AgentEffortLabel(tx, shownEffort)
	isFast := s.ModelSupportsFastForEngine(d.ServerID, effEngine, effModel) && strings.EqualFold(strings.TrimSpace(d.ServiceTier), "fast")
	taskCwd := scheduledTaskResolvedCwd(st, projs)

	ui.Row(c).FillWidth().Wrap().Gap(10).Children(func() {
		ui.Column(c).Grow(1).MinWidth(220).Children(func() {
			s.schedEditorField(c, p, tx.SchedTaskFieldModel(), func() {
				pill := kit.RenderSettingsModelEffortPill(c, t, p, tertiary, secondary, tx, kit.SettingsModelEffortPillOpts{
					Key:         "sched-ed-model-effort",
					Engine:      effEngine,
					ModelName:   modelName,
					EffortLabel: effortLbl,
					IsFast:      isFast,
					IsOpen:      st.EditorUI.PickerOpen,
					Disabled:    controlsDisabled,
					FillWidth:   true,
				})
				pill.OnClick(func() {
					if controlsDisabled {
						return
					}
					s.host.TouchHapticSelection(c)
					if st.EditorUI.PickerOpen {
						st.ClosePicker()
					} else {
						st.EditorUI.PickerOpen = true
						st.EditorUI.PickerListOpen = false
						st.EditorUI.PickerQuery = ""
						st.EditorUI.PickerScope = effEngine
						st.EditorUI.PickerOpenedAt = c.Now()
						s.host.EnsureScheduledTaskModelCatalogsAsync(d.ServerID)
					}
				})
				if st.EditorUI.PickerOpen && !controlsDisabled {
					s.renderScheduledTaskModelEffortPopover(c, pill, tx, effEngine, effModel, shownEffort, isFast)
				}
			})
		})
		ui.Column(c).Shrink(0).Children(func() {
			s.schedEditorField(c, p, tx.SchedTaskFieldRuntimeMode(), func() {
				sandbox := s.host.RenderSandboxSelect(c, "sched-ed-runtime-mode", SandboxSelectOpts{
					ServerID:  d.ServerID,
					Engine:    effEngine,
					Cwd:       taskCwd,
					Selected:  &d.RuntimeMode,
					Effective: d.RuntimeMode,
				})
				touch := kit.UsesTouchControls(c)
				if touch {
					sandbox.Height(34).Padding(0, 12).Radius(9).Disabled(controlsDisabled)
					if controlsDisabled {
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
						Disabled(controlsDisabled)
					if controlsDisabled {
						sandbox.Opacity(0.55)
					} else if !sandbox.Pressed() && !kit.TouchHover(c, sandbox) {
						sandbox.Background(kit.SettingsButtonFill(t, segmentColor, false, false))
					}
				}
			})
		})
	})
}

func (s *Controller) scheduledTaskEditorDialog(c *ui.Context, p kit.Palette) {
	tx := s.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	st := &s.SchedTasks
	d := &st.EditorUI.Draft

	cancel := func() {
		if st.EditorUI.EditorSaving {
			return
		}
		if st.EditorUI.PickerOpen {
			st.ClosePicker()
			return
		}
		st.ClosePicker()
		st.EditorUI.EditorOpen = false
		st.EditorUI.EditorErr = ""
	}

	ui.DialogBase(c.Key("sched-task-editor-dialog"), &st.EditorUI.EditorOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.12)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, maxBodyH := s.host.ConfigureAdaptiveDialog(c, backdrop, panel, 580)
		panel.Column().Background(popupColor).
			Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(0).Clip()
		s.host.StyleAdaptiveDialogPanel(c, panel, AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha)})
		if !sheet {
			_, winH := c.Size()
			maxBodyH = max(float32(220), min(float32(430), winH-170))
		}

		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, cancel)
			ui.Column(c).FillWidth().Padding(14, 20, 10, 20).Gap(3).Shrink(0).Children(func() {
				title := tx.SchedTaskEditorNewTitle()
				if d.EditingID != "" {
					title = tx.SchedTaskEditorEditTitle()
				}
				ui.Text(c, title).FontSize(15).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.SchedTaskEditorDesc()).FontSize(12).TextColor(p.Muted)
			})
			kit.SettingsRule(c, p)

			ui.Scroll(c.Key("sched-task-editor-scroll")).TrackScroll(&st.EditorUI.EditorScroll).MaxHeight(maxBodyH).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Padding(12, 20, 14, 20).Gap(10).Children(func() {
					if st.EditorUI.EditorErr != "" {
						ui.Box(c).FillWidth().Padding(8, 10).Radius(8).
							Background(p.Danger.Alpha(.10)).Border(1, p.Danger.Alpha(.30)).Children(func() {
							ui.Text(c, st.EditorUI.EditorErr).FontSize(12).TextColor(p.Danger).Selectable()
						})
					}
					projs := s.renderSchedEditorTargetAndWorkspaceFields(c, t, p, tx)
					s.renderSchedEditorModelAndRuntimeRow(c, t, p, tx, projs)
					kit.SettingsRule(c, p)
					s.renderSchedEditorCadenceFields(c, p, tx)
					kit.SettingsRule(c, p)
					ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Text(c, tx.SchedTaskFieldEnabled()).FontSize(12.5).FontWeight(500).TextColor(p.Text)
							ui.Text(c, tx.SchedTaskFieldEnabledDesc()).FontSize(11.5).TextColor(p.Muted)
						})
						kit.SettingsSwitchKeyed(c.Key("sched-ed-enabled"), &d.Enabled).
							Label(tx.SchedTaskFieldEnabled()).Disabled(st.EditorUI.EditorSaving)
					})
				})
			})

			kit.SettingsRule(c, p)
			ui.Row(c).FillWidth().Padding(12, 20).Gap(8).Justify(ui.End).AlignItems(ui.Center).Shrink(0).Children(func() {
				kit.SettingsButton(c, "sched-ed-cancel", p, tx.SchedTaskCancelAction()).
					Disabled(st.EditorUI.EditorSaving).OnClick(cancel)
				saveLabel := tx.SchedTaskCreateAction()
				if d.EditingID != "" {
					saveLabel = tx.SchedTaskSaveAction()
				}
				if st.EditorUI.EditorSaving {
					saveLabel = tx.SchedTaskSavingAction()
				}
				kit.SettingsPrimaryButton(c, "sched-ed-save", p, saveLabel).
					Disabled(st.EditorUI.EditorSaving).OnClick(func() {
					s.submitScheduledTaskEditor(tx)
				})
			})
		})
	})
}

func (s *Controller) schedEditorField(c *ui.Context, p kit.Palette, label string, content func()) {
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(p.Text)
		content()
	})
}

func (s *Controller) renderScheduledTaskModelEffortPopover(
	c *ui.Context, anchor ui.Element, tx locales.Messages,
	effEngine, effModel, shownEffort string, isFast bool,
) {
	st := &s.SchedTasks
	d := &st.EditorUI.Draft
	open := st.EditorUI.PickerOpen
	if !open {
		return
	}
	s.host.RenderModelEffortPopover(c, anchor, ModelEffortPopoverOpts{
		KeyID:           "sched-task",
		AttachFrom:      ui.AnchorBottomStart,
		AttachTo:        ui.AnchorTopStart,
		ServerID:        d.ServerID,
		Engine:          effEngine,
		CanSwitchEngine: true,
		Model:           effModel,
		ShownEffort:     shownEffort,
		FastMode:        isFast,
		HasOverride:     d.Effort != "" || d.ServiceTier != "",
		State: ModelEffortPickerState{
			Open:           &open,
			ListOpen:       &st.EditorUI.PickerListOpen,
			Query:          &st.EditorUI.PickerQuery,
			Scope:          &st.EditorUI.PickerScope,
			FavOnly:        &st.EditorUI.PickerFavOnly,
			Expanded:       &st.EditorUI.PickerExpanded,
			OpenedAt:       &st.EditorUI.PickerOpenedAt,
			StageChangedAt: &st.EditorUI.PickerStageChangedAt,
		},
		OnSelectModel: func(engine, model string, closePopover bool) {
			normEngine := agentproto.NormalizeEngine(engine)
			d.Engine = normEngine
			d.Model = strings.TrimSpace(model)
			if !s.ModelSupportsFastForEngine(d.ServerID, normEngine, d.Model) {
				d.ServiceTier = ""
			}
			if d.Effort != "" {
				valid := false
				for _, opt := range s.EffortSelectOptionsForEngine(tx, d.ServerID, normEngine, d.Model) {
					if opt.Value == d.Effort {
						valid = true
						break
					}
				}
				if !valid {
					d.Effort = ""
				}
			}
			st.EditorUI.PickerListOpen = false
			st.EditorUI.PickerQuery = ""
			if closePopover {
				open = false
			}
		},
		OnSelectEffort: func(val string) {
			d.Effort = strings.TrimSpace(val)
		},
		OnToggleFast: func(nextFast bool) {
			if nextFast {
				d.ServiceTier = "fast"
			} else {
				d.ServiceTier = ""
			}
		},
		OnReset: func() {
			d.Effort = ""
			d.ServiceTier = ""
		},
	})
	if !open {
		st.ClosePicker()
	}
}

func (s *Controller) renderWebhookEditorFields(c *ui.Context, p kit.Palette, tx locales.Messages, d *ScheduledTaskDraft, disabled bool) {
	st := &s.SchedTasks
	ui.Column(c).FillWidth().Gap(10).Children(func() {
		s.schedEditorField(c, p, tx.SchedTaskWebhookURL(), func() {
			addr := d.WebhookURL
			if addr == "" {
				addr = d.WebhookPath
			}
			if addr == "" {
				ui.Text(c, tx.SchedTaskWebhookURLAfterSave()).FontSize(12).TextColor(p.Muted)
				return
			}
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				readOnly := addr
				kit.SettingsTextField(c, "sched-ed-wh-url", &readOnly, tx.SchedTaskWebhookURL(), "", 0).
					Grow(1).MinWidth(0).Disabled(true)
				now := time.Now()
				copied := now.Before(d.WebhookCopiedEnd)
				copyLabel := tx.SchedTaskWebhookCopyAction()
				if copied {
					copyLabel = tx.SchedTaskWebhookCopiedAction()
					c.After(d.WebhookCopiedEnd.Sub(now))
				}
				services := c.Services()
				kit.SettingsButton(c, "sched-ed-wh-copy", p, copyLabel).OnClick(func() {
					services.WriteClipboard(addr)
					d.WebhookCopiedEnd = time.Now().Add(2 * time.Second)
					s.host.QueueToast("success", tx.ServerCopied(), "")
					c.Invalidate()
				})
				if d.EditingID != "" {
					kit.SettingsButton(c, "sched-ed-wh-rotate", p, tx.SchedTaskWebhookRotateAction()).
						Disabled(disabled).OnClick(func() {
						st.RotateServerID = d.ServerID
						st.RotateTaskID = d.EditingID
						st.RotateOpen = true
						s.host.InvalidateAllWindows()
					})
				}
			})
		})

		ui.Text(c, tx.SchedTaskWebhookPlaceholderHint()).FontSize(11.5).TextColor(p.Muted)

		s.schedEditorField(c, p, tx.SchedTaskWebhookMaxAge(), func() {
			kit.SettingsTextField(c, "sched-ed-wh-max-age", &d.MaxAgeMinutes, tx.SchedTaskWebhookMaxAge(), tx.SchedTaskWebhookMaxAgePlaceholder(), 0).
				FillWidth().Disabled(disabled)
		})

		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, tx.SchedTaskWebhookFilters()).FontSize(12).FontWeight(500).TextColor(p.Text)
					ui.Text(c, tx.SchedTaskWebhookFiltersHint()).FontSize(11).TextColor(p.Muted)
				})
				kit.SettingsButton(c, "sched-ed-wh-add-filter", p, tx.SchedTaskWebhookAddFilter()).
					Disabled(disabled || len(d.Filters) >= agentproto.MaxWebhookFilters).OnClick(func() {
					d.Filters = append(d.Filters, WebhookFilterDraft{Op: agentproto.WebhookFilterOpEquals})
				})
			})
			opOpts := []kit.SelectOption{
				{Value: agentproto.WebhookFilterOpEquals, Label: tx.SchedTaskWebhookFilterOpEquals()},
				{Value: agentproto.WebhookFilterOpNotEquals, Label: tx.SchedTaskWebhookFilterOpNotEquals()},
				{Value: agentproto.WebhookFilterOpStartsWith, Label: tx.SchedTaskWebhookFilterOpStartsWith()},
				{Value: agentproto.WebhookFilterOpIn, Label: tx.SchedTaskWebhookFilterOpIn()},
				{Value: agentproto.WebhookFilterOpExists, Label: tx.SchedTaskWebhookFilterOpExists()},
			}
			removeIdx := -1
			for i := range d.Filters {
				i := i
				ui.Row(c.Key(fmt.Sprintf("sched-ed-wh-filter-%d", i))).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					kit.SettingsTextField(c, fmt.Sprintf("sched-ed-wh-fpath-%d", i), &d.Filters[i].Path, "Path", tx.SchedTaskWebhookFilterPathPlaceholder(), 0).
						Grow(1).MinWidth(100).Disabled(disabled)
					kit.SettingsSelect(c.Key(fmt.Sprintf("sched-ed-wh-fop-%d", i)), &d.Filters[i].Op, opOpts).
						Label("Op").MinWidth(108).Disabled(disabled)
					if d.Filters[i].Op != agentproto.WebhookFilterOpExists {
						kit.SettingsTextField(c, fmt.Sprintf("sched-ed-wh-fval-%d", i), &d.Filters[i].Value, "Value", tx.SchedTaskWebhookFilterValuePlaceholder(), 0).
							Grow(1).MinWidth(90).Disabled(disabled)
					}
					kit.SettingsIconButton(c, fmt.Sprintf("sched-ed-wh-frem-%d", i), p, tx.SchedTaskWebhookRemoveFilter(), kit.CloseIcon).
						Disabled(disabled).OnClick(func() {
						removeIdx = i
					})
				})
			}
			if removeIdx >= 0 && removeIdx < len(d.Filters) {
				d.Filters = append(d.Filters[:removeIdx], d.Filters[removeIdx+1:]...)
			}
		})

		s.schedEditorField(c, p, tx.SchedTaskWebhookReplayKey(), func() {
			kit.SettingsTextField(c, "sched-ed-wh-replay", &d.ReplayKey, tx.SchedTaskWebhookReplayKey(), "{{headers.x-delivery-id}}", 0).
				FillWidth().Disabled(disabled)
			ui.Text(c, tx.SchedTaskWebhookReplayKeyHint()).FontSize(11).TextColor(p.Muted)
		})
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.End).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				s.schedEditorField(c, p, tx.SchedTaskWebhookCoalesceKey(), func() {
					kit.SettingsTextField(c, "sched-ed-wh-coalesce-key", &d.CoalesceKey, tx.SchedTaskWebhookCoalesceKey(), "{{body.id}}", 0).
						FillWidth().Disabled(disabled)
				})
			})
			ui.Column(c).Width(180).Shrink(0).Children(func() {
				s.schedEditorField(c, p, tx.SchedTaskWebhookCoalesceWindow(), func() {
					kit.SettingsTextField(c, "sched-ed-wh-coalesce-win", &d.CoalesceWindow, tx.SchedTaskWebhookCoalesceWindow(), "120", 0).
						FillWidth().Disabled(disabled)
				})
			})
		})
		ui.Text(c, tx.SchedTaskWebhookCoalesceHint()).FontSize(11).TextColor(p.Muted)

		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.SchedTaskWebhookRequireSig()).FontSize(12).FontWeight(500).TextColor(p.Text)
				ui.Text(c, tx.SchedTaskWebhookRequireSigDesc()).FontSize(11).TextColor(p.Muted)
			})
			kit.SettingsSwitchKeyed(c.Key("sched-ed-wh-sig"), &d.SigEnabled).
				Label(tx.SchedTaskWebhookRequireSig()).Disabled(disabled)
		})
		if d.SigEnabled {
			encOpts := []kit.SelectOption{
				{Value: "hex", Label: "hex"},
				{Value: "base64", Label: "base64"},
			}
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					s.schedEditorField(c, p, tx.SchedTaskWebhookSigHeader(), func() {
						kit.SettingsTextField(c, "sched-ed-wh-sig-hdr", &d.SigHeader, tx.SchedTaskWebhookSigHeader(), "x-hub-signature-256", 0).
							FillWidth().Disabled(disabled)
					})
				})
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					s.schedEditorField(c, p, tx.SchedTaskWebhookSigPrefix(), func() {
						kit.SettingsTextField(c, "sched-ed-wh-sig-pfx", &d.SigPrefix, tx.SchedTaskWebhookSigPrefix(), "sha256=", 0).
							FillWidth().Disabled(disabled)
					})
				})
			})
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				ui.Column(c).Width(130).Shrink(0).Children(func() {
					s.schedEditorField(c, p, tx.SchedTaskWebhookSigEncoding(), func() {
						kit.SettingsSelect(c.Key("sched-ed-wh-sig-enc"), &d.SigEncoding, encOpts).
							Label(tx.SchedTaskWebhookSigEncoding()).FillWidth().Disabled(disabled)
					})
				})
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					secPlaceholder := tx.SchedTaskWebhookSigSecretPlaceholder()
					if d.HasExistingSig {
						secPlaceholder = tx.SchedTaskWebhookSigSecretUnchanged()
					}
					s.schedEditorField(c, p, tx.SchedTaskWebhookSigSecret(), func() {
						kit.SettingsTextField(c, "sched-ed-wh-sig-sec", &d.SigSecret, tx.SchedTaskWebhookSigSecret(), secPlaceholder, 0).
							Password().FillWidth().Disabled(disabled)
					})
				})
			})
		}
	})
}

func (s *Controller) submitScheduledTaskEditor(tx locales.Messages) {
	st := &s.SchedTasks
	d := &st.EditorUI.Draft
	st.EditorUI.EditorErr = ""
	fail := func(msg string) {
		st.EditorUI.EditorErr = msg
		st.EditorUI.EditorScroll.Y = 0
		s.host.InvalidateAllWindows()
	}

	title := strings.TrimSpace(d.Title)
	if title == "" {
		fail(tx.SchedTaskErrTitleRequired())
		return
	}
	prompt := strings.TrimSpace(d.Prompt)
	if prompt == "" {
		fail(tx.SchedTaskErrPromptRequired())
		return
	}
	if strings.TrimSpace(d.ProjectID) == "" {
		fail(tx.SchedTaskErrProjectRequired())
		return
	}

	ws, ok := s.buildScheduledTaskWorkspaceStrategy(tx, d)
	if !ok {
		st.EditorUI.EditorScroll.Y = 0
		s.host.InvalidateAllWindows()
		return
	}

	var sched agentproto.ScheduledTaskUpsertSchedule
	switch scheduleTypeFromIndex(d.ScheduleModeIdx) {
	case agentproto.ScheduleTypeFixedTime:
		h, minute, ok := agentproto.ParseTimeOfDay(d.TimeOfDay)
		if !ok {
			fail(tx.SchedTaskErrTimeInvalid())
			return
		}
		var days []int
		for day, on := range d.Weekdays {
			if on {
				days = append(days, day)
			}
		}
		sched = agentproto.ScheduledTaskUpsertSchedule{
			Type:      agentproto.ScheduleTypeFixedTime,
			TimeOfDay: agentproto.FormatTimeOfDay(h, minute),
			Weekdays:  agentproto.NormalizeWeekdays(days),
		}

	case agentproto.ScheduleTypeOnce:
		raw := strings.TrimSpace(d.OnceRunAtLocal)
		var runAt time.Time
		var err error
		for _, layout := range []string{"2006-01-02 15:04", "2006-01-02T15:04", time.RFC3339} {
			if layout == time.RFC3339 {
				runAt, err = time.Parse(layout, raw)
			} else {
				runAt, err = time.ParseInLocation(layout, raw, time.Local)
			}
			if err == nil {
				break
			}
		}
		if err != nil {
			fail(tx.SchedTaskErrOnceInvalid())
			return
		}
		runAtISO := agentproto.FormatScheduledISO(runAt)
		if d.SavedOnceRunAtISO != "" {
			if savedParsed, ok := agentproto.ParseScheduledISO(d.SavedOnceRunAtISO); ok && savedParsed.Local().Format("2006-01-02 15:04") == raw {
				runAtISO = d.SavedOnceRunAtISO
			}
		}
		sched = agentproto.ScheduledTaskUpsertSchedule{
			Type:  agentproto.ScheduleTypeOnce,
			RunAt: runAtISO,
		}

	case agentproto.ScheduleTypeInterval:
		mins, err := strconv.ParseFloat(strings.TrimSpace(d.IntervalMinutes), 64)
		if err != nil || math.IsNaN(mins) || mins < 1 {
			fail(tx.SchedTaskErrIntervalInvalid())
			return
		}
		sched = agentproto.ScheduledTaskUpsertSchedule{
			Type:    agentproto.ScheduleTypeInterval,
			EveryMs: int64(math.Round(mins * 60_000)),
		}

	case agentproto.ScheduleTypeWebhook:
		sched = agentproto.ScheduledTaskUpsertSchedule{
			Type:       agentproto.ScheduleTypeWebhook,
			HasFilters: true,
		}
		if sv := strings.TrimSpace(d.MaxAgeMinutes); sv != "" {
			v, err := strconv.Atoi(sv)
			if err != nil || v < 1 || v > agentproto.MaxWebhookDeliveryAgeMinutes {
				fail(tx.SchedTaskErrMaxAgeInvalid())
				return
			}
			sched.MaxDeliveryAgeMinutes = &v
		}
		if d.SigEnabled {
			sched.Signature = &agentproto.ScheduledTaskWebhookSignatureInput{
				Header:   strings.TrimSpace(d.SigHeader),
				Encoding: d.SigEncoding,
				Prefix:   d.SigPrefix,
				Secret:   strings.TrimSpace(d.SigSecret),
			}
		} else {
			sched.ClearSignature = true
		}
		rk := strings.TrimSpace(d.ReplayKey)
		ck := strings.TrimSpace(d.CoalesceKey)
		var win int
		if sv := strings.TrimSpace(d.CoalesceWindow); sv != "" {
			v, err := strconv.Atoi(sv)
			if err != nil || v < agentproto.MinWebhookCoalesceWindowSeconds || v > agentproto.MaxWebhookCoalesceWindowSeconds {
				fail(tx.SchedTaskErrCoalesceWinInvalid())
				return
			}
			win = v
		}
		if rk != "" || ck != "" {
			sched.Dedupe = &agentproto.ScheduledTaskWebhookDedupe{
				ReplayKey:             rk,
				CoalesceKey:           ck,
				CoalesceWindowSeconds: win,
			}
		}
		for _, fd := range d.Filters {
			path := strings.TrimSpace(fd.Path)
			if path == "" {
				continue
			}
			f := agentproto.ScheduledTaskWebhookFilter{
				Path: path,
				Op:   fd.Op,
			}
			switch fd.Op {
			case agentproto.WebhookFilterOpExists:
			case agentproto.WebhookFilterOpIn:
				for _, item := range strings.Split(fd.Value, ",") {
					trimmed := strings.TrimSpace(item)
					if trimmed != "" {
						f.Values = append(f.Values, trimmed)
					}
				}
			default:
				f.Value = fd.Value
			}
			sched.Filters = append(sched.Filters, f)
		}
	}

	s.saveScheduledTaskUpsert(title, prompt, ws, sched)
}

func (s *Controller) buildScheduledTaskWorkspaceStrategy(tx locales.Messages, d *ScheduledTaskDraft) (agentproto.ScheduledTaskWorkspaceStrategy, bool) {
	st := &s.SchedTasks
	ws := agentproto.ScheduledTaskWorkspaceStrategy{Type: d.WorkspaceMode}
	switch d.WorkspaceMode {
	case agentproto.ScheduledWorkspaceWorktree:
		ws.BaseRef = strings.TrimSpace(d.BaseRef)
		ws.StartFromOrigin = d.StartFromOrigin
	case agentproto.ScheduledWorkspaceExistingWorktree:
		ws.WorktreePath = strings.TrimSpace(d.CheckoutPath)
		if ws.WorktreePath == "" {
			st.EditorUI.EditorErr = tx.SchedTaskErrCheckoutRequired()
			return ws, false
		}
	default:
		ws.Type = agentproto.ScheduledWorkspaceRoot
	}
	return ws, true
}

func (s *Controller) saveScheduledTaskUpsert(title, prompt string, ws agentproto.ScheduledTaskWorkspaceStrategy, sched agentproto.ScheduledTaskUpsertSchedule) {
	st := &s.SchedTasks
	d := &st.EditorUI.Draft
	input := agentproto.ScheduledTaskUpsertInput{
		UseDefaultDevice:   d.EditingID != "" && d.DevicePlacement.Requirements == nil,
		DeviceRequirements: agentproto.CloneDeviceRequirements(d.DevicePlacement.Requirements),
		ID:                 d.EditingID,
		RequireExisting:    d.EditingID != "",
		Title:              title,
		Prompt:             prompt,
		Enabled:            d.Enabled,
		Schedule:           sched,
		ProjectID:          d.ProjectID,
		SessionID:          d.SessionID,
		UnbindSession:      d.SessionID == "" && d.SavedSessionID != "",
		ThreadMode:         d.ThreadMode,
		WorkspaceStrategy:  ws,
		Engine:             d.Engine,
		Model:              d.Model,
		ReasoningEffort:    d.Effort,
		ServiceTier:        d.ServiceTier,
		RuntimeMode:        d.RuntimeMode,
		CreationSource:     "desktop",
	}
	if !s.host.PlatformDesktop() {
		input.CreationSource = "mobile"
	}

	st.EditorUI.EditorSaving = true
	st.EditorUI.EditorSaveSeq++
	saveSeq := st.EditorUI.EditorSaveSeq
	saveSID := kit.NormalizeServerID(d.ServerID)
	s.host.UpsertScheduledTaskAsync(d.ServerID, input, func(saved agentproto.ScheduledTask, err error) {
		if st.EditorUI.EditorSaveSeq != saveSeq {
			return
		}
		st.EditorUI.EditorSaving = false
		if err != nil {
			if st.EditorUI.EditorOpen && kit.NormalizeServerID(st.EditorUI.Draft.ServerID) == saveSID {
				st.EditorUI.EditorErr = err.Error()
			}
			return
		}
		st.EditorUI.EditorOpen = false
		st.EditorUI.EditorErr = ""
		_ = saved
	})
}

package main

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"strconv"
	"strings"
	"time"
)

func scheduledTaskResolvedCwd(st *scheduledTasksSettingsState, projs []agentproto.Project) string {
	d := &st.editorUI.draft
	taskCwd := ""
	for _, proj := range projs {
		_, rawPID := splitServerEntityID(proj.ID)
		if rawPID == d.projectID {
			taskCwd = proj.RootPath
			break
		}
	}
	if d.workspaceMode == agentproto.ScheduledWorkspaceExistingWorktree && strings.TrimSpace(d.checkoutPath) != "" {
		taskCwd = strings.TrimSpace(d.checkoutPath)
	}
	return taskCwd
}

func (a *app) renderScheduledTaskModelAndRuntimeRow(
	c *ui.Context, p kit.Palette, tx locales.Messages,
	st *scheduledTasksSettingsState,
	projs []agentproto.Project, controlsDisabled bool,
) {
	d := &st.editorUI.draft
	t := c.Theme()
	tones := a.agentChatTones(t, p)
	_, _, _, _, _, _, segmentColor, _ := kit.SettingsSurfacesFor(t)
	effEngine := agentproto.NormalizeEngine(d.engine)
	effModel := strings.TrimSpace(d.model)
	modelName := tx.AgentModelDefault()
	if effModel != "" {
		modelName = effModel
		for _, opt := range a.modelSelectOptionsForEngine(tx, d.serverID, effEngine) {
			if opt.Value == effModel {
				modelName = opt.Label
				break
			}
		}
	} else if effEngine == agentproto.EngineAntigravity || effEngine == agentproto.EngineClaude {
		if defMod, ok := a.modelOptionForEngine(d.serverID, effEngine, ""); ok && strings.TrimSpace(defMod.DisplayName) != "" {
			modelName = strings.TrimSpace(defMod.DisplayName)
		}
	}
	recEffort := a.defaultEffortForEngineModel(d.serverID, effEngine, effModel)
	shownEffort := strings.TrimSpace(d.effort)
	if shownEffort == "" {
		shownEffort = recEffort
	}
	effortLbl := agentEffortLabel(tx, shownEffort)
	isFast := a.modelSupportsFastForEngine(d.serverID, effEngine, effModel) && strings.EqualFold(strings.TrimSpace(d.serviceTier), "fast")
	taskCwd := scheduledTaskResolvedCwd(st, projs)

	ui.Row(c).FillWidth().Wrap().Gap(10).Children(func() {
		ui.Column(c).Grow(1).MinWidth(220).Children(func() {
			a.schedEditorField(c, p, tx.SchedTaskFieldModel(), func() {
				pill := kit.RenderSettingsModelEffortPill(c, t, p, tones.Tertiary, tones.Secondary, tx, kit.SettingsModelEffortPillOpts{
					Key:         "sched-ed-model-effort",
					Engine:      effEngine,
					ModelName:   modelName,
					EffortLabel: effortLbl,
					IsFast:      isFast,
					IsOpen:      st.editorUI.pickerOpen,
					Disabled:    controlsDisabled,
					FillWidth:   true,
				})
				pill.OnClick(func() {
					if controlsDisabled {
						return
					}
					a.touchHapticSelection(c)
					if st.editorUI.pickerOpen {
						st.closePicker()
					} else {
						st.editorUI.pickerOpen = true
						st.editorUI.pickerListOpen = false
						st.editorUI.pickerQuery = ""
						st.editorUI.pickerScope = effEngine
						st.editorUI.pickerOpenedAt = c.Now()
						a.ensureScheduledTaskModelCatalogsAsync(d.serverID)
					}
				})
				if st.editorUI.pickerOpen && !controlsDisabled {
					a.renderScheduledTaskModelEffortPopover(c, pill, agentComposerDeckArgs{
						t: t, p: p, tones: tones, tx: tx,
						effEngine: effEngine, effModel: effModel, shownEffort: shownEffort, isFast: isFast,
					})
				}
			})
		})
		ui.Column(c).Shrink(0).Children(func() {
			a.schedEditorField(c, p, tx.SchedTaskFieldRuntimeMode(), func() {
				sandbox := a.agentSandboxSelect(c.Key("sched-ed-runtime-mode"), t, p, tones, tx, agentSandboxSelectProps{
					ServerID:  d.serverID,
					Engine:    effEngine,
					Cwd:       taskCwd,
					Selected:  &d.runtimeMode,
					Effective: d.runtimeMode,
				})
				sandbox.Height(28).Padding(0, 10).Radius(8).Border(1, t.Text.Alpha(0.12)).
					Disabled(controlsDisabled)
				if controlsDisabled {
					sandbox.Opacity(0.55)
				} else if !sandbox.Pressed() && !kit.TouchHover(c, sandbox) {
					sandbox.Background(kit.SettingsButtonFill(t, segmentColor, false, false))
				}
			})
		})
	})
}

func (a *app) scheduledTaskEditorDialog(c *ui.Context, p kit.Palette) {
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	st := &a.settingsDeferred.schedTasks
	d := &st.editorUI.draft

	cancel := func() {
		if st.editorUI.editorSaving {
			return
		}
		if st.editorUI.pickerOpen {
			st.closePicker()
			return
		}
		st.closePicker()
		st.editorUI.editorOpen = false
		st.editorUI.editorErr = ""
	}

	ui.DialogBase(c.Key("sched-task-editor-dialog"), &st.editorUI.editorOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.12)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, maxBodyH := a.configureAdaptiveDialog(c, backdrop, panel, 580)
		panel.Column().Background(popupColor).
			Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(0).Clip()
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: t.Text.Alpha(borderAlpha)})
		if !sheet {
			_, winH := c.Size()
			maxBodyH = max(float32(220), min(float32(430), winH-170))
		}

		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, cancel)
			ui.Column(c).FillWidth().Padding(14, 20, 10, 20).Gap(3).Shrink(0).Children(func() {
				title := tx.SchedTaskEditorNewTitle()
				if d.editingID != "" {
					title = tx.SchedTaskEditorEditTitle()
				}
				ui.Text(c, title).FontSize(15).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.SchedTaskEditorDesc()).FontSize(12).TextColor(p.Muted)
			})
			kit.SettingsRule(c, p)

			ui.Scroll(c.Key("sched-task-editor-scroll")).TrackScroll(&st.editorUI.editorScroll).MaxHeight(maxBodyH).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Padding(12, 20, 14, 20).Gap(10).Children(func() {
					if st.editorUI.editorErr != "" {
						ui.Box(c).FillWidth().Padding(8, 10).Radius(8).
							Background(p.Danger.Alpha(.10)).Border(1, p.Danger.Alpha(.30)).Children(func() {
							ui.Text(c, st.editorUI.editorErr).FontSize(12).TextColor(p.Danger).Selectable()
						})
					}
					projs := a.renderSchedEditorTargetAndWorkspaceFields(c, t, p, tx)
					a.renderSchedEditorModelAndRuntimeRow(c, t, p, tx, projs)
					kit.SettingsRule(c, p)
					a.renderSchedEditorCadenceFields(c, p, tx)
					kit.SettingsRule(c, p)
					ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Text(c, tx.SchedTaskFieldEnabled()).FontSize(12.5).FontWeight(500).TextColor(p.Text)
							ui.Text(c, tx.SchedTaskFieldEnabledDesc()).FontSize(11.5).TextColor(p.Muted)
						})
						kit.SettingsSwitchKeyed(c.Key("sched-ed-enabled"), &d.enabled).
							Label(tx.SchedTaskFieldEnabled()).Disabled(st.editorUI.editorSaving)
					})
				})
			})

			kit.SettingsRule(c, p)
			ui.Row(c).FillWidth().Padding(12, 20).Gap(8).Justify(ui.End).AlignItems(ui.Center).Shrink(0).Children(func() {
				kit.SettingsButton(c, "sched-ed-cancel", p, tx.SchedTaskCancelAction()).
					Disabled(st.editorUI.editorSaving).OnClick(cancel)
				saveLabel := tx.SchedTaskCreateAction()
				if d.editingID != "" {
					saveLabel = tx.SchedTaskSaveAction()
				}
				if st.editorUI.editorSaving {
					saveLabel = tx.SchedTaskSavingAction()
				}
				kit.SettingsPrimaryButton(c, "sched-ed-save", p, saveLabel).
					Disabled(st.editorUI.editorSaving).OnClick(func() {
					a.submitScheduledTaskEditor(tx)
				})
			})
		})
	})
}

func (a *app) schedEditorField(c *ui.Context, p kit.Palette, label string, content func()) {
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(p.Text)
		content()
	})
}

func (a *app) renderScheduledTaskModelEffortPopover(c *ui.Context, anchor ui.Element, args agentComposerDeckArgs) {
	t, p, tones, tx, effEngine, effModel, shownEffort, isFast :=
		args.t, args.p, args.tones, args.tx, args.effEngine, args.effModel, args.shownEffort, args.isFast
	st := &a.settingsDeferred.schedTasks
	d := &st.editorUI.draft
	open := st.editorUI.pickerOpen
	if !open {
		return
	}
	a.renderModelEffortPopoverCore(c, t, p, tones, tx, anchor, modelEffortPickerProps{
		keyID:           "sched-task",
		attachFrom:      ui.AnchorBottomStart,
		attachTo:        ui.AnchorTopStart,
		serverID:        d.serverID,
		engine:          effEngine,
		canSwitchEngine: true,
		model:           effModel,
		shownEffort:     shownEffort,
		fastMode:        isFast,
		hasOverride:     d.effort != "" || d.serviceTier != "",
		state: modelEffortPickerState{
			open:           &open,
			listOpen:       &st.editorUI.pickerListOpen,
			query:          &st.editorUI.pickerQuery,
			scope:          &st.editorUI.pickerScope,
			favOnly:        &st.editorUI.pickerFavOnly,
			expanded:       &st.editorUI.pickerExpanded,
			openedAt:       &st.editorUI.pickerOpenedAt,
			stageChangedAt: &st.editorUI.pickerStageChangedAt,
			effortSlider:   &st.editorUI.pickerSlider,
		},
		onSelectModel: func(engine, model string, closePopover bool) {
			normEngine := agentproto.NormalizeEngine(engine)
			d.engine = normEngine
			d.model = strings.TrimSpace(model)
			if !a.modelSupportsFastForEngine(d.serverID, normEngine, d.model) {
				d.serviceTier = ""
			}
			if d.effort != "" {
				valid := false
				for _, opt := range a.effortSelectOptionsForEngine(tx, d.serverID, normEngine, d.model) {
					if opt.Value == d.effort {
						valid = true
						break
					}
				}
				if !valid {
					d.effort = ""
				}
			}
			st.editorUI.pickerListOpen = false
			st.editorUI.pickerQuery = ""
			if closePopover {
				open = false
			}
		},
		onSelectEffort: func(val string) {
			d.effort = strings.TrimSpace(val)
		},
		onToggleFast: func(nextFast bool) {
			if nextFast {
				d.serviceTier = "fast"
			} else {
				d.serviceTier = ""
			}
		},
		onReset: func() {
			d.effort = ""
			d.serviceTier = ""
		},
	})
	if !open {
		st.closePicker()
	}
}

func (a *app) renderWebhookEditorFields(c *ui.Context, p kit.Palette, tx locales.Messages, d *scheduledTaskDraft, disabled bool) {
	st := &a.settingsDeferred.schedTasks
	ui.Column(c).FillWidth().Gap(10).Children(func() {
		// Endpoint URL + Copy + Rotate
		a.schedEditorField(c, p, tx.SchedTaskWebhookURL(), func() {
			addr := d.webhookURL
			if addr == "" {
				addr = d.webhookPath
			}
			if addr == "" {
				ui.Text(c, tx.SchedTaskWebhookURLAfterSave()).FontSize(12).TextColor(p.Muted)
				return
			}
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				readOnly := addr
				kit.SettingsTextField(c, "sched-ed-wh-url", &readOnly, tx.SchedTaskWebhookURL(), "", 0).
					Grow(1).MinWidth(0).Disabled(true)
				copied := time.Now().Before(d.webhookCopiedEnd)
				copyLabel := tx.SchedTaskWebhookCopyAction()
				if copied {
					copyLabel = tx.SchedTaskWebhookCopiedAction()
				}
				services := c.Services()
				kit.SettingsButton(c, "sched-ed-wh-copy", p, copyLabel).OnClick(func() {
					services.WriteClipboard(addr)
					d.webhookCopiedEnd = time.Now().Add(2 * time.Second)
				})
				if d.editingID != "" {
					kit.SettingsButton(c, "sched-ed-wh-rotate", p, tx.SchedTaskWebhookRotateAction()).
						Disabled(disabled).OnClick(func() {
						st.rotateServerID = d.serverID
						st.rotateTaskID = d.editingID
						st.rotateOpen = true
						a.invalidateAllWindows()
					})
				}
			})
		})

		ui.Text(c, tx.SchedTaskWebhookPlaceholderHint()).FontSize(11.5).TextColor(p.Muted)

		// Max delivery age
		a.schedEditorField(c, p, tx.SchedTaskWebhookMaxAge(), func() {
			kit.SettingsTextField(c, "sched-ed-wh-max-age", &d.maxAgeMinutes, tx.SchedTaskWebhookMaxAge(), tx.SchedTaskWebhookMaxAgePlaceholder(), 0).
				FillWidth().Disabled(disabled)
		})

		// Filters
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, tx.SchedTaskWebhookFilters()).FontSize(12).FontWeight(500).TextColor(p.Text)
					ui.Text(c, tx.SchedTaskWebhookFiltersHint()).FontSize(11).TextColor(p.Muted)
				})
				kit.SettingsButton(c, "sched-ed-wh-add-filter", p, tx.SchedTaskWebhookAddFilter()).
					Disabled(disabled || len(d.filters) >= agentproto.MaxWebhookFilters).OnClick(func() {
					d.filters = append(d.filters, webhookFilterDraft{op: agentproto.WebhookFilterOpEquals})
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
			for i := range d.filters {
				i := i
				ui.Row(c.Key(fmt.Sprintf("sched-ed-wh-filter-%d", i))).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					kit.SettingsTextField(c, fmt.Sprintf("sched-ed-wh-fpath-%d", i), &d.filters[i].path, "Path", tx.SchedTaskWebhookFilterPathPlaceholder(), 0).
						Grow(1).MinWidth(100).Disabled(disabled)
					kit.SettingsSelect(c.Key(fmt.Sprintf("sched-ed-wh-fop-%d", i)), &d.filters[i].op, opOpts).
						Label("Op").MinWidth(108).Disabled(disabled)
					if d.filters[i].op != agentproto.WebhookFilterOpExists {
						kit.SettingsTextField(c, fmt.Sprintf("sched-ed-wh-fval-%d", i), &d.filters[i].value, "Value", tx.SchedTaskWebhookFilterValuePlaceholder(), 0).
							Grow(1).MinWidth(90).Disabled(disabled)
					}
					kit.SettingsIconButton(c, fmt.Sprintf("sched-ed-wh-frem-%d", i), p, tx.SchedTaskWebhookRemoveFilter(), kit.CloseIcon).
						Disabled(disabled).OnClick(func() {
						removeIdx = i
					})
				})
			}
			if removeIdx >= 0 && removeIdx < len(d.filters) {
				d.filters = append(d.filters[:removeIdx], d.filters[removeIdx+1:]...)
			}
		})

		// Replay key & Coalesce key / window
		a.schedEditorField(c, p, tx.SchedTaskWebhookReplayKey(), func() {
			kit.SettingsTextField(c, "sched-ed-wh-replay", &d.replayKey, tx.SchedTaskWebhookReplayKey(), "{{headers.x-delivery-id}}", 0).
				FillWidth().Disabled(disabled)
			ui.Text(c, tx.SchedTaskWebhookReplayKeyHint()).FontSize(11).TextColor(p.Muted)
		})
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.End).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				a.schedEditorField(c, p, tx.SchedTaskWebhookCoalesceKey(), func() {
					kit.SettingsTextField(c, "sched-ed-wh-coalesce-key", &d.coalesceKey, tx.SchedTaskWebhookCoalesceKey(), "{{body.id}}", 0).
						FillWidth().Disabled(disabled)
				})
			})
			ui.Column(c).Width(180).Shrink(0).Children(func() {
				a.schedEditorField(c, p, tx.SchedTaskWebhookCoalesceWindow(), func() {
					kit.SettingsTextField(c, "sched-ed-wh-coalesce-win", &d.coalesceWindow, tx.SchedTaskWebhookCoalesceWindow(), "120", 0).
						FillWidth().Disabled(disabled)
				})
			})
		})
		ui.Text(c, tx.SchedTaskWebhookCoalesceHint()).FontSize(11).TextColor(p.Muted)

		// HMAC-SHA256 signature verification
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.SchedTaskWebhookRequireSig()).FontSize(12).FontWeight(500).TextColor(p.Text)
				ui.Text(c, tx.SchedTaskWebhookRequireSigDesc()).FontSize(11).TextColor(p.Muted)
			})
			kit.SettingsSwitchKeyed(c.Key("sched-ed-wh-sig"), &d.sigEnabled).
				Label(tx.SchedTaskWebhookRequireSig()).Disabled(disabled)
		})
		if d.sigEnabled {
			encOpts := []kit.SelectOption{
				{Value: "hex", Label: "hex"},
				{Value: "base64", Label: "base64"},
			}
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					a.schedEditorField(c, p, tx.SchedTaskWebhookSigHeader(), func() {
						kit.SettingsTextField(c, "sched-ed-wh-sig-hdr", &d.sigHeader, tx.SchedTaskWebhookSigHeader(), "x-hub-signature-256", 0).
							FillWidth().Disabled(disabled)
					})
				})
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					a.schedEditorField(c, p, tx.SchedTaskWebhookSigPrefix(), func() {
						kit.SettingsTextField(c, "sched-ed-wh-sig-pfx", &d.sigPrefix, tx.SchedTaskWebhookSigPrefix(), "sha256=", 0).
							FillWidth().Disabled(disabled)
					})
				})
			})
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				ui.Column(c).Width(130).Shrink(0).Children(func() {
					a.schedEditorField(c, p, tx.SchedTaskWebhookSigEncoding(), func() {
						kit.SettingsSelect(c.Key("sched-ed-wh-sig-enc"), &d.sigEncoding, encOpts).
							Label(tx.SchedTaskWebhookSigEncoding()).FillWidth().Disabled(disabled)
					})
				})
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					secPlaceholder := tx.SchedTaskWebhookSigSecretPlaceholder()
					if d.hasExistingSig {
						secPlaceholder = tx.SchedTaskWebhookSigSecretUnchanged()
					}
					a.schedEditorField(c, p, tx.SchedTaskWebhookSigSecret(), func() {
						kit.SettingsTextField(c, "sched-ed-wh-sig-sec", &d.sigSecret, tx.SchedTaskWebhookSigSecret(), secPlaceholder, 0).
							Password().FillWidth().Disabled(disabled)
					})
				})
			})
		}
	})
}

func (a *app) submitScheduledTaskEditor(tx locales.Messages) {
	st := &a.settingsDeferred.schedTasks
	d := &st.editorUI.draft
	st.editorUI.editorErr = ""

	title := strings.TrimSpace(d.title)
	if title == "" {
		st.editorUI.editorErr = tx.SchedTaskErrTitleRequired()
		return
	}
	prompt := strings.TrimSpace(d.prompt)
	if prompt == "" {
		st.editorUI.editorErr = tx.SchedTaskErrPromptRequired()
		return
	}
	if strings.TrimSpace(d.projectID) == "" {
		st.editorUI.editorErr = tx.SchedTaskErrProjectRequired()
		return
	}

	ws, ok := a.buildScheduledTaskWorkspaceStrategy(tx, d)
	if !ok {
		return
	}

	var sched agentproto.ScheduledTaskUpsertSchedule
	switch scheduleTypeFromIndex(d.scheduleModeIdx) {
	case agentproto.ScheduleTypeFixedTime:
		h, min, ok := agentproto.ParseTimeOfDay(d.timeOfDay)
		if !ok {
			st.editorUI.editorErr = tx.SchedTaskErrTimeInvalid()
			return
		}
		var days []int
		for day, on := range d.weekdays {
			if on {
				days = append(days, day)
			}
		}
		sched = agentproto.ScheduledTaskUpsertSchedule{
			Type:      agentproto.ScheduleTypeFixedTime,
			TimeOfDay: agentproto.FormatTimeOfDay(h, min),
			Weekdays:  agentproto.NormalizeWeekdays(days),
		}

	case agentproto.ScheduleTypeOnce:
		raw := strings.TrimSpace(d.onceRunAtLocal)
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
			st.editorUI.editorErr = tx.SchedTaskErrOnceInvalid()
			return
		}
		runAtISO := agentproto.FormatScheduledISO(runAt)
		if d.savedOnceRunAtISO != "" {
			if savedParsed, ok := agentproto.ParseScheduledISO(d.savedOnceRunAtISO); ok && savedParsed.Local().Format("2006-01-02 15:04") == raw {
				runAtISO = d.savedOnceRunAtISO
			}
		}
		sched = agentproto.ScheduledTaskUpsertSchedule{
			Type:  agentproto.ScheduleTypeOnce,
			RunAt: runAtISO,
		}

	case agentproto.ScheduleTypeInterval:
		mins, err := strconv.ParseFloat(strings.TrimSpace(d.intervalMinutes), 64)
		if err != nil || math.IsNaN(mins) || mins < 1 {
			st.editorUI.editorErr = tx.SchedTaskErrIntervalInvalid()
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
		if s := strings.TrimSpace(d.maxAgeMinutes); s != "" {
			v, err := strconv.Atoi(s)
			if err != nil || v < 1 || v > agentproto.MaxWebhookDeliveryAgeMinutes {
				st.editorUI.editorErr = tx.SchedTaskErrMaxAgeInvalid()
				return
			}
			sched.MaxDeliveryAgeMinutes = &v
		}
		if d.sigEnabled {
			sched.Signature = &agentproto.ScheduledTaskWebhookSignatureInput{
				Header:   strings.TrimSpace(d.sigHeader),
				Encoding: d.sigEncoding,
				Prefix:   d.sigPrefix,
				Secret:   strings.TrimSpace(d.sigSecret),
			}
		} else {
			sched.ClearSignature = true
		}
		rk := strings.TrimSpace(d.replayKey)
		ck := strings.TrimSpace(d.coalesceKey)
		var win int
		if s := strings.TrimSpace(d.coalesceWindow); s != "" {
			v, err := strconv.Atoi(s)
			if err != nil || v < agentproto.MinWebhookCoalesceWindowSeconds || v > agentproto.MaxWebhookCoalesceWindowSeconds {
				st.editorUI.editorErr = tx.SchedTaskErrCoalesceWinInvalid()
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
		for _, fd := range d.filters {
			path := strings.TrimSpace(fd.path)
			if path == "" {
				continue
			}
			f := agentproto.ScheduledTaskWebhookFilter{
				Path: path,
				Op:   fd.op,
			}
			switch fd.op {
			case agentproto.WebhookFilterOpExists:
			case agentproto.WebhookFilterOpIn:
				for _, item := range strings.Split(fd.value, ",") {
					trimmed := strings.TrimSpace(item)
					if trimmed != "" {
						f.Values = append(f.Values, trimmed)
					}
				}
			default:
				f.Value = fd.value
			}
			sched.Filters = append(sched.Filters, f)
		}
	}

	a.saveScheduledTaskUpsert(title, prompt, ws, sched)
}

func (a *app) buildScheduledTaskWorkspaceStrategy(tx locales.Messages, d *scheduledTaskDraft) (agentproto.ScheduledTaskWorkspaceStrategy, bool) {
	st := &a.settingsDeferred.schedTasks
	ws := agentproto.ScheduledTaskWorkspaceStrategy{Type: d.workspaceMode}
	switch d.workspaceMode {
	case agentproto.ScheduledWorkspaceWorktree:
		ws.BaseRef = strings.TrimSpace(d.baseRef)
		ws.StartFromOrigin = d.startFromOrigin
	case agentproto.ScheduledWorkspaceExistingWorktree:
		ws.WorktreePath = strings.TrimSpace(d.checkoutPath)
		if ws.WorktreePath == "" {
			st.editorUI.editorErr = tx.SchedTaskErrCheckoutRequired()
			return ws, false
		}
	default:
		ws.Type = agentproto.ScheduledWorkspaceRoot
	}
	return ws, true
}

func (a *app) saveScheduledTaskUpsert(title, prompt string, ws agentproto.ScheduledTaskWorkspaceStrategy, sched agentproto.ScheduledTaskUpsertSchedule) {
	st := &a.settingsDeferred.schedTasks
	d := &st.editorUI.draft
	input := agentproto.ScheduledTaskUpsertInput{
		ID:                d.editingID,
		RequireExisting:   d.editingID != "",
		Title:             title,
		Prompt:            prompt,
		Enabled:           d.enabled,
		Schedule:          sched,
		ProjectID:         d.projectID,
		SessionID:         d.sessionID,
		UnbindSession:     d.sessionID == "" && d.savedSessionID != "",
		ThreadMode:        d.threadMode,
		WorkspaceStrategy: ws,
		Engine:            d.engine,
		Model:             d.model,
		ReasoningEffort:   d.effort,
		ServiceTier:       d.serviceTier,
		RuntimeMode:       d.runtimeMode,
		CreationSource:    "desktop",
	}
	if !a.isDesktopPlatform() {
		input.CreationSource = "mobile"
	}

	st.editorUI.editorSaving = true
	st.editorUI.editorSaveSeq++
	saveSeq := st.editorUI.editorSaveSeq
	saveSID := normalizeServerID(d.serverID)
	a.upsertScheduledTaskAsync(d.serverID, input, func(saved agentproto.ScheduledTask, err error) {
		if st.editorUI.editorSaveSeq != saveSeq {
			return
		}
		st.editorUI.editorSaving = false
		if err != nil {
			if st.editorUI.editorOpen && normalizeServerID(st.editorUI.draft.serverID) == saveSID {
				st.editorUI.editorErr = err.Error()
			}
			return
		}
		st.editorUI.editorOpen = false
		st.editorUI.editorErr = ""
		_ = saved
	})
}

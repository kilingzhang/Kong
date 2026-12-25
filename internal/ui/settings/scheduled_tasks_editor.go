package settings

import (
	"cmp"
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

// scheduledTaskAgentServerID returns the computer that runs the task's agent,
// whose agents and models the editor offers.
func (s *Controller) scheduledTaskAgentServerID(d *ScheduledTaskDraft) string {
	if gw, target := s.host.GWMgr(), d.DevicePlacement.Target(); gw != nil && target != "" {
		return gw.ServerIDForDevice(target)
	}
	return kit.NormalizeServerID(d.ServerID)
}

// syncScheduledTaskModelDevice starts over with the models of a newly picked
// device: it may not have the one that was chosen.
func (s *Controller) syncScheduledTaskModelDevice(d *ScheduledTaskDraft) {
	target := d.DevicePlacement.Target()
	if target == d.modelDevice {
		return
	}
	d.modelDevice = target
	d.Model, d.Effort, d.ServiceTier = "", "", ""
	s.SchedTasks.EditorUI.Picker.Close()
	s.host.EnsureScheduledTaskModelCatalogsAsync(s.scheduledTaskAgentServerID(d))
}

// scheduledTaskDeviceSelection names the device picked for the task.
func scheduledTaskDeviceSelection(d *ScheduledTaskDraft) *agentproto.ExecutionProfile {
	target := d.DevicePlacement.Target()
	if target == "" {
		return nil
	}
	return &agentproto.ExecutionProfile{ServerID: target}
}

func (s *Controller) renderScheduledTaskModelAndRuntimeRow(
	c *ui.Context, p kit.Palette, tx locales.Messages,
	st *ScheduledTasksState,
	projs []agentproto.Project, controlsDisabled bool,
) {
	d := &st.EditorUI.Draft
	serverID, cwd := s.scheduledTaskAgentServerID(d), scheduledTaskResolvedCwd(st, projs)
	if folder, _ := kit.SplitServerEntityID(s.scheduledTaskProjectID(d)); serverID != kit.NormalizeServerID(folder) {
		// The folder is on the project's computer.
		cwd = ""
	}
	s.RenderModelRuntimeFields(c, p, tx, kit.ModelRuntimeFieldsOpts{
		Key:         "sched-ed",
		ServerID:    serverID,
		Cwd:         cwd,
		Engine:      &d.Engine,
		Model:       &d.Model,
		Effort:      &d.Effort,
		ServiceTier: &d.ServiceTier,
		RuntimeMode: &d.RuntimeMode,
		Picker:      &st.EditorUI.Picker,
		Disabled:    controlsDisabled,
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
		if st.EditorUI.Picker.Open {
			st.EditorUI.Picker.Close()
			return
		}
		st.EditorUI.Picker.Close()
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
		s.host.StyleAdaptiveDialogPanel(c, panel, AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 10})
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
				ui.Text(c, title).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text)
				ui.Text(c, tx.SchedTaskEditorDesc()).FontSize(kit.FontLabel).TextColor(p.Muted)
			})
			kit.SettingsRule(c, p)

			ui.Scroll(c.Key("sched-task-editor-scroll")).TrackScroll(&st.EditorUI.EditorScroll).MaxHeight(maxBodyH).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Padding(12, 20, 14, 20).Gap(10).Children(func() {
					if st.EditorUI.EditorErr != "" {
						ui.Box(c).FillWidth().Padding(8, 10).Radius(8).
							Background(p.Danger.Alpha(.10)).Border(1, p.Danger.Alpha(.30)).Children(func() {
							ui.Text(c, st.EditorUI.EditorErr).FontSize(kit.FontLabel).TextColor(p.Danger).Selectable()
						})
					}
					projs := s.renderSchedEditorTargetAndWorkspaceFields(c, t, p, tx)
					s.renderSchedEditorModelAndRuntimeRow(c, t, p, tx, projs)
					kit.SettingsRule(c, p)
					s.renderSchedEditorCadenceFields(c, p, tx)
					kit.SettingsRule(c, p)
					ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Text(c, tx.SchedTaskFieldEnabled()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text)
							ui.Text(c, tx.SchedTaskFieldEnabledDesc()).FontSize(kit.FontLabel).TextColor(p.Muted)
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
		ui.Text(c, label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text)
		content()
	})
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
				ui.Text(c, tx.SchedTaskWebhookURLAfterSave()).FontSize(kit.FontLabel).TextColor(p.Muted)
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

		ui.Text(c, tx.SchedTaskWebhookPlaceholderHint()).FontSize(kit.FontLabel).TextColor(p.Muted)

		s.schedEditorField(c, p, tx.SchedTaskWebhookMaxAge(), func() {
			kit.SettingsTextField(c, "sched-ed-wh-max-age", &d.MaxAgeMinutes, tx.SchedTaskWebhookMaxAge(), tx.SchedTaskWebhookMaxAgePlaceholder(), 0).
				FillWidth().Disabled(disabled)
		})

		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, tx.SchedTaskWebhookFilters()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text)
					ui.Text(c, tx.SchedTaskWebhookFiltersHint()).FontSize(kit.FontCaption).TextColor(p.Muted)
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
			ui.Text(c, tx.SchedTaskWebhookReplayKeyHint()).FontSize(kit.FontCaption).TextColor(p.Muted)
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
		ui.Text(c, tx.SchedTaskWebhookCoalesceHint()).FontSize(kit.FontCaption).TextColor(p.Muted)

		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.SchedTaskWebhookRequireSig()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text)
				ui.Text(c, tx.SchedTaskWebhookRequireSigDesc()).FontSize(kit.FontCaption).TextColor(p.Muted)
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
	switch d.scheduleType() {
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

	case agentproto.ScheduleTypeMonthly, agentproto.ScheduleTypeYearly:
		h, minute, ok := agentproto.ParseTimeOfDay(d.TimeOfDay)
		if !ok {
			fail(tx.SchedTaskErrTimeInvalid())
			return
		}
		_, month, day := d.On.Numbers()
		sched = agentproto.ScheduledTaskUpsertSchedule{Type: d.Repeat, TimeOfDay: agentproto.FormatTimeOfDay(h, minute), Day: day}
		if d.Repeat == agentproto.ScheduleTypeYearly {
			sched.Month = int(month)
		}

	case agentproto.ScheduleTypeOnce:
		h, minute, ok := agentproto.ParseTimeOfDay(d.OnceTime)
		if !ok {
			fail(tx.SchedTaskErrTimeInvalid())
			return
		}
		year, month, day := d.Once.Numbers()
		runAt := time.Date(year, month, day, h, minute, 0, 0, time.Local)
		runAtISO := agentproto.FormatScheduledISO(runAt)
		saved, ok := agentproto.ParseScheduledISO(d.saved.runAtISO)
		unchanged := ok && saved.Truncate(time.Minute).Equal(runAt)
		if unchanged {
			runAtISO = d.saved.runAtISO
		}
		// One that ran can be renamed as it is, but not switched on again.
		if d.Enabled && !(unchanged && d.saved.enabled) && !runAt.After(time.Now()) {
			fail(tx.SchedTaskErrOnceInvalid())
			return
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
		UseDefaultDevice:   d.EditingID != "" && d.DevicePlacement.Requirements == nil && d.DevicePlacement.Target() == "",
		DeviceRequirements: agentproto.CloneDeviceRequirements(d.DevicePlacement.Requirements),
		UserSelection:      scheduledTaskDeviceSelection(d),
		ID:                 d.EditingID,
		RequireExisting:    d.EditingID != "",
		Title:              title,
		Prompt:             prompt,
		Enabled:            d.Enabled,
		Schedule:           sched,
		ProjectID:          d.ProjectID,
		ProjectHost:        scheduledTaskProjectHost(d),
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
		Issue:              cmp.Or(d.Issue.Clone(), &agentproto.ScheduledIssue{}),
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

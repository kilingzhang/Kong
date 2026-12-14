package bots

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

const savedNoticeFor = 2 * time.Second

// timeNow is replaced in tests.
var timeNow = time.Now

// Heartbeat intervals Settings offers.
var heartbeatIntervals = []time.Duration{15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour}

// SettingsDraft edits a bot, its heartbeat, and for the assistant its brief.
type SettingsDraft struct {
	Loaded         bool
	FromUpdated    int64
	FromRoutines   string
	Name           string
	AvatarSeed     uint64
	BriefOn        bool
	BriefTime      string
	HeartbeatOn    bool
	HeartbeatEvery string // milliseconds
	QuietEnabled   bool
	QuietStart     string
	QuietEnd       string
	Paused         bool
	// Advanced.
	Role        string
	Engine      string
	Model       string
	Effort      string
	ServiceTier string
	RuntimeMode string
	ProjectID   string
	Picker      kit.ModelPickerUI
	Saving      bool
	Err         string
}

// settingsRoutines finds the routines Settings edits: the assistant's brief
// (its first daily routine) and any bot's heartbeat.
func settingsRoutines(e agentchat.BotEntry, tasks []agentproto.ScheduledTask) (brief, heartbeat *agentproto.ScheduledTask) {
	heartbeat, rest := splitHeartbeat(tasks, e.HeartbeatTaskID)
	if !e.Assistant {
		return nil, heartbeat
	}
	for i := range rest {
		if t := &rest[i]; t.Schedule.Type == agentproto.ScheduleTypeFixedTime && len(t.Schedule.Weekdays) == 0 {
			return t, heartbeat
		}
	}
	return nil, heartbeat
}

func routinesSignature(brief, heartbeat *agentproto.ScheduledTask) string {
	sig := ""
	if brief != nil {
		sig += brief.ID + brief.UpdatedAt
	}
	if heartbeat != nil {
		sig += "|" + heartbeat.ID + heartbeat.UpdatedAt
	}
	return sig
}

func draftFromEntry(e agentchat.BotEntry, brief, heartbeat *agentproto.ScheduledTask) SettingsDraft {
	p := agentproto.NormalizeExecutionProfile(e.Profile)
	d := SettingsDraft{
		Loaded:       true,
		FromUpdated:  e.UpdatedAt,
		FromRoutines: routinesSignature(brief, heartbeat),
		Name:         e.Name,
		AvatarSeed:   e.AvatarSeed,
		QuietEnabled: e.QuietHours.Enabled,
		QuietStart:   e.QuietHours.Start,
		QuietEnd:     e.QuietHours.End,
		Paused:       !e.Enabled,
		Role:         e.Role,
		Engine:       agentproto.EngineForProfile(p),
		Model:        p.Model,
		Effort:       p.Effort,
		ServiceTier:  p.ServiceTier,
		RuntimeMode:  agentproto.NormalizeRuntimeMode(e.RuntimeMode),
	}
	if !e.OwnProject {
		_, d.ProjectID = kit.SplitServerEntityID(e.ProjectID)
	}
	if d.QuietStart == "" || d.QuietEnd == "" {
		def := agentproto.DefaultBotQuietHours()
		d.QuietStart, d.QuietEnd = def.Start, def.End
	}
	if brief != nil {
		d.BriefOn, d.BriefTime = brief.Enabled, brief.Schedule.TimeOfDay
	}
	if heartbeat != nil {
		d.HeartbeatOn, d.HeartbeatEvery = heartbeat.Enabled, strconv.FormatInt(heartbeat.Schedule.EveryMs, 10)
	}
	return d
}

func (d *SettingsDraft) botDirty(base SettingsDraft) bool {
	return d.Name != base.Name || d.AvatarSeed != base.AvatarSeed || d.Role != base.Role ||
		d.QuietEnabled != base.QuietEnabled || d.QuietStart != base.QuietStart || d.QuietEnd != base.QuietEnd ||
		d.Paused != base.Paused ||
		agentproto.NormalizeEngine(d.Engine) != agentproto.NormalizeEngine(base.Engine) ||
		strings.TrimSpace(d.Model) != strings.TrimSpace(base.Model) ||
		d.Effort != base.Effort || d.ServiceTier != base.ServiceTier ||
		agentproto.NormalizeRuntimeMode(d.RuntimeMode) != base.RuntimeMode || d.ProjectID != base.ProjectID
}

func (d *SettingsDraft) briefDirty(base SettingsDraft) bool {
	return d.BriefOn != base.BriefOn || d.BriefTime != base.BriefTime
}

func (d *SettingsDraft) heartbeatDirty(base SettingsDraft) bool {
	return d.HeartbeatOn != base.HeartbeatOn || d.HeartbeatEvery != base.HeartbeatEvery
}

func (d *SettingsDraft) upsertInput(e agentchat.BotEntry) agentproto.BotUpsertInput {
	return agentproto.BotUpsertInput{
		ID:          e.ID,
		Name:        strings.TrimSpace(d.Name),
		Role:        strings.TrimSpace(d.Role),
		AvatarSeed:  d.AvatarSeed,
		Profile:     agentproto.NewUserSelectionProfile(d.Engine, d.Model, d.Effort, d.ServiceTier),
		ProjectID:   d.ProjectID,
		RuntimeMode: agentproto.NormalizeRuntimeMode(d.RuntimeMode),
		DecidesFor:  e.DecidesFor,
		QuietHours:  agentproto.BotQuietHours{Enabled: d.QuietEnabled, Start: d.QuietStart, End: d.QuietEnd},
		Enabled:     !d.Paused,
	}
}

// routineUpdate turns an existing routine into an update that keeps
// everything but what the caller changes.
func routineUpdate(task agentproto.ScheduledTask) agentproto.ScheduledTaskUpsertInput {
	return agentproto.ScheduledTaskUpsertInput{
		ID:              task.ID,
		RequireExisting: true,
		UserSelection:   task.UserSelection,
		Title:           task.Title,
		Prompt:          task.Prompt,
		Enabled:         task.Enabled,
		Schedule: agentproto.ScheduledTaskUpsertSchedule{
			Type:      task.Schedule.Type,
			EveryMs:   task.Schedule.EveryMs,
			TimeOfDay: task.Schedule.TimeOfDay,
			Weekdays:  slices.Clone(task.Schedule.Weekdays),
			RunAt:     task.Schedule.RunAt,
		},
		ProjectID:         task.ProjectID,
		SessionID:         task.SessionID,
		ThreadMode:        task.ThreadMode,
		WorkspaceStrategy: task.WorkspaceStrategy,
		Engine:            task.Engine,
		Model:             task.Model,
		ReasoningEffort:   task.ReasoningEffort,
		ServiceTier:       task.ServiceTier,
		RuntimeMode:       task.RuntimeMode,
		BotID:             task.BotID,
	}
}

func (ctl *Controller) syncSettingsDraft(e agentchat.BotEntry, st *PageState, brief, heartbeat *agentproto.ScheduledTask) SettingsDraft {
	base := draftFromEntry(e, brief, heartbeat)
	d := &st.Settings
	if d.Saving {
		return base
	}
	stale := d.FromUpdated != e.UpdatedAt || d.FromRoutines != base.FromRoutines
	if !d.Loaded || (stale && !d.botDirty(base) && !d.briefDirty(base) && !d.heartbeatDirty(base)) {
		picker := d.Picker
		*d = base
		d.Picker = picker
	}
	return base
}

func (ctl *Controller) renderSettingsHeader(c *ui.Context, p kit.Palette, tx locales.Messages, st *PageState) {
	ui.Row(c.Key("bot-settings-header")).FillWidth().Padding(12, 16, 10, 8).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
		back := kit.SettingsIconButton(c, "bot-settings-back", p, tx.BotsActivity(), kit.BackIcon).Tooltip(tx.BotsActivity())
		back.OnClick(func() {
			ctl.host.TouchHapticSelection(c)
			st.View = ViewActivity
			st.Scroll = ui.ScrollState{}
		})
		ui.Text(c, tx.BotsSettings()).FontSize(15).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine()
	})
}

func settingsRow(c *ui.Context, p kit.Palette, key, title, desc string, control func()) {
	ui.Row(c.Key(key)).FillWidth().MinHeight(36).Padding(6, 0).Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(p.Text)
			if desc != "" {
				ui.Text(c, desc).FontSize(11.5).TextColor(p.Muted)
			}
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(control)
	})
}

// toggleSetting is one switchable setting: its name and switch, what it does,
// and below them whatever belongs to it while it is on. Stacking keeps the
// text readable in the narrow right panel.
type toggleSetting struct {
	key, title, desc string
	on               *bool
	disabled         bool
	body             func()
}

func renderToggleSetting(c *ui.Context, p kit.Palette, row toggleSetting) {
	ui.Column(c.Key(row.key)).FillWidth().Padding(6, 0).Gap(4).Children(func() {
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Text(c, row.title).FontSize(12.5).FontWeight(500).TextColor(p.Text).Grow(1).MinWidth(0)
			kit.SettingsSwitchKeyed(c.Key(row.key+"-on"), row.on).Label(row.title).Disabled(row.disabled)
		})
		ui.Text(c, row.desc).FontSize(11.5).TextColor(p.Muted)
		if row.body != nil && *row.on {
			row.body()
		}
	})
}

func timeOfDayOptions() []kit.SelectOption {
	opts := make([]kit.SelectOption, 0, 48)
	for m := 0; m < 24*60; m += 30 {
		v := agentproto.FormatTimeOfDay(m/60, m%60)
		opts = append(opts, kit.SelectOption{Value: v, Label: v})
	}
	return opts
}

// withValue keeps a current value the fixed options do not list, so a time
// the bot set to 08:45 still shows.
func withValue(opts []kit.SelectOption, value string) []kit.SelectOption {
	if value == "" || slices.ContainsFunc(opts, func(o kit.SelectOption) bool { return o.Value == value }) {
		return opts
	}
	return append([]kit.SelectOption{{Value: value, Label: value}}, opts...)
}

func heartbeatOptions(tx locales.Messages, current string) []kit.SelectOption {
	opts := make([]kit.SelectOption, 0, len(heartbeatIntervals))
	for _, d := range heartbeatIntervals {
		opts = append(opts, kit.SelectOption{Value: strconv.FormatInt(d.Milliseconds(), 10), Label: everyLabel(tx, d.Milliseconds())})
	}
	if ms, err := strconv.ParseInt(current, 10, 64); err == nil && ms > 0 {
		if !slices.ContainsFunc(opts, func(o kit.SelectOption) bool { return o.Value == current }) {
			opts = append([]kit.SelectOption{{Value: current, Label: everyLabel(tx, ms)}}, opts...)
		}
	}
	return opts
}

// renderSettings draws the settings people change: name, look, brief,
// heartbeat, quiet hours, and pause, with everything else under Advanced.
func (ctl *Controller) renderSettings(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *PageState) {
	t := c.Theme()
	tasks, _ := ctl.host.BotRoutines(e.ServerID, e.ID)
	brief, heartbeat := settingsRoutines(e, tasks)
	base := ctl.syncSettingsDraft(e, st, brief, heartbeat)
	d := &st.Settings
	disabled := d.Saving || e.Offline
	if d.Err != "" {
		ui.Box(c.Key("bot-settings-err")).FillWidth().Padding(8, 10).Radius(8).Margin(4, 0).
			Background(p.Danger.Alpha(.10)).Border(1, p.Danger.Alpha(.30)).Children(func() {
			ui.Text(c, d.Err).FontSize(12).TextColor(p.Danger).Selectable()
		})
	}
	formField(c, p, tx.BotsFieldName(), func() {
		kit.SettingsTextField(c, "bot-settings-name", &d.Name, tx.BotsFieldName(), tx.BotsAssistantName(), 0).
			FillWidth().Disabled(disabled)
	})
	settingsRow(c, p, "bot-settings-look", tx.BotsAvatar(), "", func() {
		ui.Box(c).Size(34, 34).Radius(8).Center().Shrink(0).Background(t.Text.Alpha(.045)).Border(1, t.Text.Alpha(.08)).Children(func() {
			kit.RenderPixelBotAvatar(c, d.AvatarSeed, 24, t.Dark, p, false)
		})
		kit.SettingsButton(c, "bot-settings-randomize", p, tx.BotsRandomize()).Disabled(disabled).OnClick(func() {
			ctl.host.TouchHapticSelection(c)
			d.AvatarSeed = newAvatarSeed()
		})
	})
	kit.SettingsRule(c, p)
	if brief != nil {
		renderToggleSetting(c, p, toggleSetting{
			key: "bot-settings-brief", title: tx.BotsSettingsBrief(), desc: tx.BotsSettingsBriefDesc(),
			on: &d.BriefOn, disabled: disabled,
			body: func() {
				kit.SettingsSelect(c.Key("bot-settings-brief-time"), &d.BriefTime, withValue(timeOfDayOptions(), d.BriefTime)).
					Label(tx.BotsSettingsBrief()).FillWidth().Disabled(disabled)
			},
		})
	}
	if heartbeat != nil {
		renderToggleSetting(c, p, toggleSetting{
			key: "bot-settings-heartbeat", title: tx.BotsHeartbeat(), desc: tx.BotsSettingsHeartbeatDesc(),
			on: &d.HeartbeatOn, disabled: disabled,
			body: func() {
				kit.SettingsSelect(c.Key("bot-settings-heartbeat-every"), &d.HeartbeatEvery, heartbeatOptions(tx, d.HeartbeatEvery)).
					Label(tx.BotsHeartbeat()).FillWidth().Disabled(disabled)
			},
		})
	}
	renderToggleSetting(c, p, toggleSetting{
		key: "bot-settings-quiet", title: tx.BotsQuietHours(), desc: tx.BotsQuietHoursDesc(),
		on: &d.QuietEnabled, disabled: disabled,
		body: func() {
			ui.Row(c.Key("bot-settings-quiet-window")).FillWidth().Gap(10).Padding(2, 0, 0, 0).Children(func() {
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
					formField(c, p, tx.BotsQuietFrom(), func() {
						kit.SettingsSelect(c.Key("bot-settings-quiet-start"), &d.QuietStart, withValue(timeOfDayOptions(), d.QuietStart)).
							Label(tx.BotsQuietFrom()).FillWidth().MinWidth(0).Disabled(disabled)
					})
				})
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
					formField(c, p, tx.BotsQuietUntil(), func() {
						kit.SettingsSelect(c.Key("bot-settings-quiet-end"), &d.QuietEnd, withValue(timeOfDayOptions(), d.QuietEnd)).
							Label(tx.BotsQuietUntil()).FillWidth().MinWidth(0).Disabled(disabled)
					})
				})
			})
		},
	})
	renderToggleSetting(c, p, toggleSetting{
		key: "bot-settings-pause", title: tx.BotsPause(), desc: tx.BotsPauseDesc(),
		on: &d.Paused, disabled: disabled,
	})
	kit.SettingsRule(c, p)
	ctl.renderAdvanced(c, p, tx, e, st, disabled)

	dirty := d.botDirty(base) || d.briefDirty(base) || d.heartbeatDirty(base)
	ui.Row(c.Key("bot-settings-actions")).FillWidth().Gap(8).Padding(12, 0, 0, 0).Justify(ui.End).AlignItems(ui.Center).Children(func() {
		if dirty {
			kit.SettingsButton(c, "bot-settings-revert", p, tx.BotsCancel()).Disabled(d.Saving).OnClick(func() {
				picker := d.Picker
				*d = base
				d.Picker = picker
			})
		}
		label := tx.BotsSave()
		if d.Saving {
			label = tx.BotsSaving()
		}
		kit.SettingsPrimaryButton(c, "bot-settings-save", p, label).
			Disabled(!dirty || disabled || normalizedName(d.Name) == "").
			OnClick(func() { ctl.saveSettings(tx, e, st, base, brief, heartbeat) })
	})
}

func (ctl *Controller) renderAdvanced(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *PageState, disabled bool) {
	d := &st.Settings
	hdr := ui.ButtonBase(c.Key("bot-settings-advanced")).FillWidth().Height(ctl.host.TouchControlSize(c, 32)).Radius(7).
		Padding(0, 4).Gap(6).AlignItems(ui.Center).Label(tx.BotsSettingsAdvanced())
	if hdr.Pressed() {
		hdr.Background(p.Pressed)
	} else if kit.TouchHover(c, hdr) {
		hdr.Background(p.Hover)
	}
	prog := kit.Progress(hdr, "advanced-open", st.AdvancedOpen, ctl.host.Motion(), c)
	hdr.Children(func() {
		ui.Text(c, tx.BotsSettingsAdvanced()).FontSize(12.5).FontWeight(500).TextColor(p.Text).Grow(1)
		kit.RenderDisclosureChevron(c, 16, 0.78, prog*90, p.Muted)
	})
	hdr.OnClick(func() {
		ctl.host.TouchHapticSelection(c)
		st.AdvancedOpen = !st.AdvancedOpen
	})
	if !st.AdvancedOpen {
		return
	}
	ui.Column(c.Key("bot-settings-advanced-body")).FillWidth().Gap(12).Padding(8, 0, 4, 0).Children(func() {
		formField(c, p, tx.BotsFieldRole(), func() {
			kit.SettingsTextField(c, "bot-settings-role", &d.Role, tx.BotsFieldRole(), tx.BotsFieldRolePlaceholder(), 0).
				FillWidth().Disabled(disabled)
		})
		ctl.host.RenderModelRuntimeFields(c, p, tx, kit.ModelRuntimeFieldsOpts{
			Key:         "bot-settings-" + e.ID,
			ServerID:    e.ServerID,
			Engine:      &d.Engine,
			Model:       &d.Model,
			Effort:      &d.Effort,
			ServiceTier: &d.ServiceTier,
			RuntimeMode: &d.RuntimeMode,
			Picker:      &d.Picker,
			Disabled:    disabled,
		})
		formField(c, p, tx.BotsFieldProject(), func() {
			kit.SettingsSelect(c.Key("bot-settings-project"), &d.ProjectID, ctl.projectOptions(tx, e.ServerID)).
				Label(tx.BotsFieldProject()).FillWidth().Disabled(disabled)
		})
		ctl.renderInstructions(c, p, tx, e, st)
		settingsRow(c, p, "bot-settings-usage", tx.BotsUsage7d(), "", func() {
			ui.Text(c, tx.BotsUsageTokens(kit.FormatCompactTokenCount(e.UsageTokens7d))).
				FontSize(12).FontFeatures("tnum").TextColor(p.Muted).SingleLine()
		})
		ui.Row(c).FillWidth().Children(func() {
			kit.SettingsDangerButton(c, "bot-settings-delete", p, tx.BotsDelete()).Disabled(d.Saving || e.Offline).OnClick(func() {
				ctl.ConfirmDelete(e.ServerID, e.ID)
			})
		})
	})
}

// saveSettings saves the bot, then the brief and heartbeat routines it owns.
func (ctl *Controller) saveSettings(tx locales.Messages, e agentchat.BotEntry, st *PageState, base SettingsDraft, brief, heartbeat *agentproto.ScheduledTask) {
	d := &st.Settings
	if normalizedName(d.Name) == "" {
		d.Err = tx.BotsNameRequired()
		return
	}
	if _, err := agentproto.ValidateBotQuietHours(agentproto.BotQuietHours{Enabled: d.QuietEnabled, Start: d.QuietStart, End: d.QuietEnd}); err != nil {
		d.Err = ctl.host.FormatError(err)
		return
	}
	var updates []agentproto.ScheduledTaskUpsertInput
	if brief != nil && d.briefDirty(base) {
		in := routineUpdate(*brief)
		in.Enabled = d.BriefOn
		in.Schedule.TimeOfDay = d.BriefTime
		updates = append(updates, in)
	}
	if heartbeat != nil && d.heartbeatDirty(base) {
		in := routineUpdate(*heartbeat)
		in.Enabled = d.HeartbeatOn
		if ms, err := strconv.ParseInt(d.HeartbeatEvery, 10, 64); err == nil && ms > 0 {
			in.Schedule.EveryMs = ms
		}
		updates = append(updates, in)
	}
	d.Err = ""
	d.Saving = true
	finish := func(err error) {
		d.Saving = false
		switch {
		case err == nil:
			d.Loaded = false
		case err == errRaiseCancelled:
		case agentchat.IsNameTaken(err):
			d.Err = tx.BotsNameTaken()
		default:
			d.Err = ctl.host.FormatError(err)
		}
	}
	saveRoutines := func() {
		if len(updates) == 0 {
			finish(nil)
			return
		}
		left := len(updates)
		var firstErr error
		for _, in := range updates {
			ctl.host.UpsertRoutineAsync(e.ServerID, in, func(err error) {
				if err != nil && firstErr == nil {
					firstErr = err
				}
				if left--; left == 0 {
					finish(firstErr)
				}
			})
		}
	}
	if !d.botDirty(base) {
		saveRoutines()
		return
	}
	ctl.save(e, d.upsertInput(e), func(err error) {
		if err != nil {
			finish(err)
			return
		}
		saveRoutines()
	})
}

func (ctl *Controller) loadInstructions(e agentchat.BotEntry, st *PageState, replace bool) {
	in := &st.Instr
	if in.Loading {
		return
	}
	in.Loading = true
	ctl.host.Bots().InstructionsAsync(e.ServerID, e.ID, func(res agentproto.BotInstructionsResult, err error) {
		in.Loading = false
		if err != nil {
			in.Err = ctl.host.FormatError(err)
			return
		}
		in.Err = ""
		if replace || !in.Loaded || !in.Dirty() {
			in.Text = res.Text
		}
		in.Base = res.Text
		in.Revision = res.Revision
		in.Loaded = true
	})
}

func (ctl *Controller) saveInstructions(e agentchat.BotEntry, st *PageState, baseRevision int64) {
	in := &st.Instr
	if in.Saving {
		return
	}
	in.Saving = true
	text := in.Text
	ctl.host.Bots().SaveInstructionsAsync(e.ServerID, agentproto.BotFileSaveInput{ID: e.ID, Text: text, BaseRevision: baseRevision},
		func(res agentproto.BotRevisionResult, err error) {
			in.Saving = false
			if err != nil {
				if agentchat.IsRevisionConflict(err) {
					in.Conflict = true
					return
				}
				in.Err = ctl.host.FormatError(err)
				return
			}
			in.Err = ""
			in.Base = text
			in.Revision = res.Revision
			in.SavedAt = timeNow()
		})
}

// renderInstructions edits BOT.md under Advanced. Most people change how the
// bot works by telling it in the chat instead.
func (ctl *Controller) renderInstructions(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *PageState) {
	t := c.Theme()
	in := &st.Instr
	if !in.Loaded && !in.Loading && in.Err == "" {
		ctl.loadInstructions(e, st, false)
	}
	formField(c, p, tx.BotsInstructions(), func() {
		formNote(c, p, tx.BotsInstructionsDesc())
		_, _, cardColor, searchBg, _, _, _, _ := kit.SettingsSurfacesFor(t)
		areaBg, areaBorder := searchBg, t.Text.Alpha(.18)
		if !t.Dark {
			areaBg, areaBorder = cardColor.Mix(t.Text, .028), t.Text.Alpha(.20)
		}
		ta := ui.TextAreaBase(c.Key("bot-instructions-editor"), &in.Text).
			Label(tx.BotsInstructions()).Placeholder(tx.BotsInstructionsPlaceholder()).
			FillWidth().MinHeight(180).Padding(10, 12).Radius(8).
			Font(ctl.host.MonoFontFamily()).FontSize(12).TextColor(p.Text).
			Background(areaBg).Border(1, areaBorder).Disabled(!in.Loaded || in.Saving || e.Offline)
		if ta.Focused() {
			ta.Border(1.25, t.Accent.Alpha(.65))
			c.OnShortcut(ui.Cmd, ui.KeyS, func() {
				if in.Dirty() {
					ctl.saveInstructions(e, st, in.Revision)
				}
			})
		}
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			status, tone := "", p.Muted
			switch {
			case in.Err != "":
				status, tone = in.Err, p.Danger
			case in.Dirty():
				status = tx.BotsUnsaved()
			case !in.SavedAt.IsZero() && timeNow().Sub(in.SavedAt) < savedNoticeFor:
				status = tx.BotsSaved()
				c.After(savedNoticeFor - timeNow().Sub(in.SavedAt))
			}
			ui.Text(c, status).FontSize(11.5).TextColor(tone).Grow(1).MinWidth(0).SingleLine()
			label := tx.BotsSaveInstructions()
			if in.Saving {
				label = tx.BotsSaving()
			}
			kit.SettingsButton(c, "bot-instructions-save", p, label).
				Disabled(!in.Dirty() || in.Saving || e.Offline).
				OnClick(func() { ctl.saveInstructions(e, st, in.Revision) })
		})
	})
	if in.Conflict {
		ctl.renderConfirm(c, p, confirmSpec{
			key:         "bot-instructions-conflict",
			open:        &in.Conflict,
			title:       tx.BotsInstructionsConflictTitle(),
			desc:        tx.BotsInstructionsConflictDesc(),
			cancelLabel: tx.BotsLoadLatest(),
			okLabel:     tx.BotsKeepMine(),
			onCancel: func() {
				in.Conflict = false
				ctl.loadInstructions(e, st, true)
			},
			onConfirm: func() {
				in.Conflict = false
				// Keep mine: read the newest revision, then save over it.
				in.Loading = true
				ctl.host.Bots().InstructionsAsync(e.ServerID, e.ID, func(res agentproto.BotInstructionsResult, err error) {
					in.Loading = false
					if err != nil {
						in.Err = ctl.host.FormatError(err)
						return
					}
					in.Base = res.Text
					in.Revision = res.Revision
					ctl.saveInstructions(e, st, res.Revision)
				})
			},
		})
	}
}

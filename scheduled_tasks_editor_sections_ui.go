package main

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"slices"
	"strings"
	"time"
)

func (a *app) renderSchedEditorTargetAndWorkspaceFields(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages) []agentproto.Project {
	_, _, cardColor, searchBg, _, _, _, _ := kit.SettingsSurfacesFor(t)
	st := &a.settingsDeferred.schedTasks
	d := &st.editorUI.draft
	// Server selector when multiple servers are connected.
	serverIDs := a.scheduledTasksServerIDs()
	if curSID := normalizeServerID(d.serverID); curSID != "" && !slices.Contains(serverIDs, curSID) {
		serverIDs = append(serverIDs, curSID)
	}
	if len(serverIDs) > 1 {
		var srvOpts []kit.SelectOption
		for _, sid := range serverIDs {
			srvOpts = append(srvOpts, kit.SelectOption{Value: sid, Label: a.settingsTargetLabel(tx, sid)})
		}
		a.schedEditorField(c, p, tx.SchedTaskFieldServer(), func() {
			sel := kit.SettingsSelect(c.Key("sched-ed-server"), &d.serverID, srvOpts).
				Label(tx.SchedTaskFieldServer()).FillWidth().Disabled(d.editingID != "" || st.editorUI.editorSaving)
			sel.OnChange(func() {
				projs := a.projectsOnServer(d.serverID)
				d.projectID = ""
				if len(projs) > 0 {
					_, d.projectID = splitServerEntityID(projs[0].ID)
				}
				d.sessionID = ""
				d.model = ""
				d.effort = ""
				d.serviceTier = ""
				st.closePicker()
				a.ensureScheduledTaskModelCatalogsAsync(d.serverID)
			})
		})
	}

	// Task name
	a.schedEditorField(c, p, tx.SchedTaskFieldName(), func() {
		kit.SettingsTextField(c, "sched-ed-title", &d.title, tx.SchedTaskFieldName(), tx.SchedTaskFieldNamePlaceholder(), 0).
			FillWidth().Disabled(st.editorUI.editorSaving)
	})

	// Destination thread mode
	threadModeOpts := []kit.SelectOption{
		{Value: agentproto.ScheduledThreadModeNewThread, Label: tx.SchedTaskThreadModeNew()},
		{Value: agentproto.ScheduledThreadModeContinue, Label: tx.SchedTaskThreadModeContinue()},
		{Value: agentproto.ScheduledThreadModeFreshSession, Label: tx.SchedTaskThreadModeFresh()},
	}
	a.schedEditorField(c, p, tx.SchedTaskFieldDestination(), func() {
		sel := kit.SettingsSelect(c.Key("sched-ed-thread-mode"), &d.threadMode, threadModeOpts).
			Label(tx.SchedTaskFieldDestination()).FillWidth().Disabled(st.editorUI.editorSaving)
		sel.OnChange(func() {
			if d.threadMode == agentproto.ScheduledThreadModeNewThread {
				d.sessionID = ""
			}
		})
	})

	// Destination thread picker (for continue / fresh_session)
	if d.threadMode != agentproto.ScheduledThreadModeNewThread {
		sessList := a.destinationSessionsForProject(d.serverID, d.projectID)
		sessOpts := make([]kit.SelectOption, 0, len(sessList)+1)
		sessOpts = append(sessOpts, kit.SelectOption{Value: "", Label: tx.SchedTaskThreadCreateOnFirstRun()})
		for _, sess := range sessList {
			_, rawSID := splitServerEntityID(sess.ID)
			lbl := strings.TrimSpace(sess.Title)
			if lbl == "" {
				lbl = tx.AgentUntitledSession()
			}
			sessOpts = append(sessOpts, kit.SelectOption{Value: rawSID, Label: lbl})
		}
		a.schedEditorField(c, p, tx.SchedTaskFieldThread(), func() {
			kit.SettingsSelect(c.Key("sched-ed-thread"), &d.sessionID, sessOpts).
				Label(tx.SchedTaskFieldThread()).FillWidth().Disabled(st.editorUI.editorSaving)
		})
	}

	// Project + Workspace row
	projs := a.projectsOnServer(d.serverID)
	var projOpts []kit.SelectOption
	for _, proj := range projs {
		_, rawPID := splitServerEntityID(proj.ID)
		projOpts = append(projOpts, kit.SelectOption{Value: rawPID, Label: a.projectDisplayName(tx, proj)})
	}
	wsOpts := []kit.SelectOption{
		{Value: agentproto.ScheduledWorkspaceWorktree, Label: tx.SchedTaskWorkspaceWorktree()},
		{Value: agentproto.ScheduledWorkspaceRoot, Label: tx.SchedTaskWorkspaceRoot()},
		{Value: agentproto.ScheduledWorkspaceExistingWorktree, Label: tx.SchedTaskWorkspaceExisting()},
	}
	ui.Row(c).FillWidth().Gap(10).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			a.schedEditorField(c, p, tx.SchedTaskFieldProject(), func() {
				if len(projOpts) == 0 {
					ui.Text(c, tx.SchedTaskErrNoProjects()).FontSize(12).TextColor(p.Danger).Selectable()
				} else {
					sel := kit.SettingsSelect(c.Key("sched-ed-project"), &d.projectID, projOpts).
						Label(tx.SchedTaskFieldProject()).FillWidth().Disabled(st.editorUI.editorSaving)
					sel.OnChange(func() {
						d.sessionID = ""
					})
				}
			})
		})
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			a.schedEditorField(c, p, tx.SchedTaskFieldWorkspace(), func() {
				kit.SettingsSelect(c.Key("sched-ed-workspace"), &d.workspaceMode, wsOpts).
					Label(tx.SchedTaskFieldWorkspace()).FillWidth().Disabled(st.editorUI.editorSaving)
			})
		})
	})

	// Workspace details (Base branch or Checkout path)
	if d.workspaceMode == agentproto.ScheduledWorkspaceWorktree {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.End).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				a.schedEditorField(c, p, tx.SchedTaskFieldBaseBranch(), func() {
					kit.SettingsTextField(c, "sched-ed-base-ref", &d.baseRef, tx.SchedTaskFieldBaseBranch(), tx.SchedTaskFieldBaseBranchPlaceholder(), 0).
						FillWidth().Disabled(st.editorUI.editorSaving)
				})
			})
			ui.Row(c).Gap(8).AlignItems(ui.Center).Height(28).Shrink(0).Children(func() {
				ui.Text(c, tx.SchedTaskFieldStartFromOrigin()).FontSize(12).TextColor(p.Text)
				kit.SettingsSwitchKeyed(c.Key("sched-ed-start-origin"), &d.startFromOrigin).
					Label(tx.SchedTaskFieldStartFromOrigin()).Disabled(st.editorUI.editorSaving)
			})
		})
	} else if d.workspaceMode == agentproto.ScheduledWorkspaceExistingWorktree {
		a.schedEditorField(c, p, tx.SchedTaskFieldCheckoutPath(), func() {
			kit.SettingsTextField(c, "sched-ed-checkout-path", &d.checkoutPath, tx.SchedTaskFieldCheckoutPath(), tx.SchedTaskFieldCheckoutPathPlaceholder(), 0).
				FillWidth().Disabled(st.editorUI.editorSaving)
		})
	}

	// Prompt multiline textarea
	a.schedEditorField(c, p, tx.SchedTaskFieldPrompt(), func() {
		areaBg := searchBg
		areaBorder := t.Text.Alpha(.18)
		if !t.Dark {
			areaBg = cardColor.Mix(t.Text, .028)
			areaBorder = t.Text.Alpha(.20)
		}
		ta := ui.TextAreaBase(c.Key("sched-ed-prompt"), &d.prompt).
			Label(tx.SchedTaskFieldPrompt()).
			Placeholder(tx.SchedTaskFieldPromptPlaceholder()).
			FillWidth().MinHeight(86).MaxHeight(170).Padding(8, 10).Radius(8).
			FontSize(12.5).TextColor(p.Text).Background(areaBg).Border(1, areaBorder).
			Disabled(st.editorUI.editorSaving)
		if ta.Focused() {
			ta.Border(1.25, t.Accent.Alpha(.65))
		}
	})

	return projs
}

func (a *app) renderSchedEditorModelAndRuntimeRow(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, projs []agentproto.Project) {
	st := &a.settingsDeferred.schedTasks
	d := &st.editorUI.draft
	// Shared Agent · Model · Effort + Runtime Mode row (disabled when bound to an existing thread)
	boundToExisting := d.threadMode != agentproto.ScheduledThreadModeNewThread && d.sessionID != ""
	controlsDisabled := st.editorUI.editorSaving || boundToExisting
	if controlsDisabled && st.editorUI.pickerOpen {
		st.closePicker()
	}
	a.renderScheduledTaskModelAndRuntimeRow(c, p, tx, st, projs, controlsDisabled)
	if boundToExisting {
		ui.Text(c, tx.SchedTaskBoundModelHint()).FontSize(11).TextColor(p.Muted)
	}

}

func (a *app) renderSchedEditorCadenceFields(c *ui.Context, p kit.Palette, tx locales.Messages) {
	st := &a.settingsDeferred.schedTasks
	d := &st.editorUI.draft
	// Schedule type 4-way segmented selector
	ui.Column(c).FillWidth().Gap(10).Children(func() {
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, tx.SchedTaskFieldSchedule()).FontSize(12).FontWeight(500).TextColor(p.Text)
			prevMode := d.scheduleModeIdx
			seg := kit.SettingsSegmented(c, "sched-ed-mode-seg", kit.MotionMode(a.motion), &d.scheduleModeIdx,
				tx.SchedTaskModeFixed(),
				tx.SchedTaskModeOnce(),
				tx.SchedTaskModeInterval(),
				tx.SchedTaskModeWebhook(),
			).Label(tx.SchedTaskFieldSchedule()).FillWidth()
			seg.OnChange(func() {
				if d.scheduleModeIdx == 1 && strings.TrimSpace(d.onceRunAtLocal) == "" {
					suggested := time.Now().Truncate(time.Hour).Add(time.Hour)
					d.onceRunAtLocal = suggested.Format("2006-01-02 15:04")
					d.savedOnceRunAtISO = agentproto.FormatScheduledISO(suggested)
				}
				if d.scheduleModeIdx == 3 && strings.TrimSpace(d.prompt) == "" && prevMode != 3 {
					d.prompt = agentproto.DefaultWebhookPrompt
				}
			})
		})

		switch d.scheduleModeIdx {
		case 0: // Fixed time
			tzLabel := scheduledTaskShortZone(a.scheduledTasksStateForServer(d.serverID).timeZone)
			ui.Row(c).FillWidth().Wrap().GapX(10).GapY(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.SchedTaskFieldRunAt()).FontSize(12).TextColor(p.Muted)
				kit.SettingsTextField(c, "sched-ed-time", &d.timeOfDay, tx.SchedTaskFieldRunAt(), "09:00", 88).
					Disabled(st.editorUI.editorSaving)
				if tzLabel != "" {
					ui.Text(c, tzLabel).FontSize(11.5).TextColor(p.Muted)
				}
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					for _, day := range scheduledTaskWeekdayOrder {
						day := day
						active := d.weekdays[day]
						lbl := scheduledTaskWeekdayLabel(tx, day)
						dayBtn := ui.ButtonBase(c.Key(fmt.Sprintf("sched-ed-day-%d", day))).
							Label(lbl).Size(30, 26).Radius(6).Center().Disabled(st.editorUI.editorSaving)
						if active {
							dayBtn.Background(p.Accent).Border(1, p.Accent)
						} else if kit.TouchHover(c, dayBtn) {
							dayBtn.Background(p.Hover).Border(1, p.Text.Alpha(.14))
						} else {
							dayBtn.Background(p.Text.Alpha(.04)).Border(1, p.Text.Alpha(.12))
						}
						dayBtn.Children(func() {
							fg := p.Text
							if active {
								fg = p.AccentOnSolid
							}
							ui.Text(c, lbl).FontSize(11.5).FontWeight(500).TextColor(fg)
						})
						dayBtn.OnClick(func() {
							if d.weekdays == nil {
								d.weekdays = map[int]bool{}
							}
							if d.weekdays[day] {
								// Keep at least one weekday selected.
								count := 0
								for _, on := range d.weekdays {
									if on {
										count++
									}
								}
								if count <= 1 {
									return
								}
								delete(d.weekdays, day)
							} else {
								d.weekdays[day] = true
							}
						})
					}
				})
			})

		case 1: // Once
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.SchedTaskFieldRunOn()).FontSize(12).TextColor(p.Muted)
				kit.SettingsTextField(c, "sched-ed-once-at", &d.onceRunAtLocal, tx.SchedTaskFieldRunOn(), tx.SchedTaskFieldRunOnPlaceholder(), 200).
					Disabled(st.editorUI.editorSaving)
			})

		case 2: // Interval
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.SchedTaskFieldRunEvery()).FontSize(12).TextColor(p.Muted)
				kit.SettingsTextField(c, "sched-ed-interval", &d.intervalMinutes, tx.SchedTaskFieldRunEvery(), "15", 84).
					Disabled(st.editorUI.editorSaving)
				ui.Text(c, tx.SchedTaskMinutesUnit()).FontSize(12).TextColor(p.Muted)
			})

		case 3: // Webhook
			a.renderWebhookEditorFields(c, p, tx, d, st.editorUI.editorSaving)
		}
	})

}

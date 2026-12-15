package settings

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (s *Controller) renderSchedEditorTargetAndWorkspaceFields(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages) []agentproto.Project {
	st := &s.SchedTasks
	d := &st.EditorUI.Draft
	d.DevicePlacement.SelectHost(d.ServerID)
	hostLabel := ""
	if kit.NormalizeServerID(d.ServerID) != kit.LocalServerID {
		hostLabel = s.SettingsTargetLabel(tx, d.ServerID)
	}
	kit.RenderDevicePlacement(c, "sched-ed-placement", p, tx, &d.DevicePlacement, kit.DevicePlacementOptions{
		HostLabel: hostLabel, Cards: s.host.GWMgr().DeviceNodeCards, Disabled: st.EditorUI.EditorSaving,
	})
	s.syncScheduledTaskModelDevice(d)
	serverIDs := s.host.ScheduledTasksServerIDs()
	if curSID := kit.NormalizeServerID(d.ServerID); curSID != "" && !slices.Contains(serverIDs, curSID) {
		serverIDs = append(serverIDs, curSID)
	}
	if len(serverIDs) > 1 {
		var srvOpts []kit.SelectOption
		for _, sid := range serverIDs {
			srvOpts = append(srvOpts, kit.SelectOption{Value: sid, Label: s.SettingsTargetLabel(tx, sid)})
		}
		s.schedEditorField(c, p, tx.SchedTaskFieldServer(), func() {
			sel := kit.SettingsSelect(c.Key("sched-ed-server"), &d.ServerID, srvOpts).
				Label(tx.SchedTaskFieldServer()).FillWidth().Disabled(d.EditingID != "" || st.EditorUI.EditorSaving)
			sel.OnChange(func() {
				d.DevicePlacement.SelectHost(d.ServerID)
				projs := s.host.ProjectsOnServer(d.ServerID)
				d.ProjectID = ""
				if len(projs) > 0 {
					_, d.ProjectID = kit.SplitServerEntityID(projs[0].ID)
				}
				d.SessionID = ""
				d.Model = ""
				d.Effort = ""
				d.ServiceTier = ""
				st.EditorUI.Picker.Close()
				s.host.EnsureScheduledTaskModelCatalogsAsync(d.ServerID)
			})
		})
	}

	s.schedEditorField(c, p, tx.SchedTaskFieldName(), func() {
		kit.SettingsTextField(c, "sched-ed-title", &d.Title, tx.SchedTaskFieldName(), tx.SchedTaskFieldNamePlaceholder(), 0).
			FillWidth().Disabled(st.EditorUI.EditorSaving)
	})

	threadModeOpts := []kit.SelectOption{
		{Value: agentproto.ScheduledThreadModeNewThread, Label: tx.SchedTaskThreadModeNew()},
		{Value: agentproto.ScheduledThreadModeContinue, Label: tx.SchedTaskThreadModeContinue()},
		{Value: agentproto.ScheduledThreadModeFreshSession, Label: tx.SchedTaskThreadModeFresh()},
	}
	s.schedEditorField(c, p, tx.SchedTaskFieldDestination(), func() {
		sel := kit.SettingsSelect(c.Key("sched-ed-thread-mode"), &d.ThreadMode, threadModeOpts).
			Label(tx.SchedTaskFieldDestination()).FillWidth().Disabled(st.EditorUI.EditorSaving)
		sel.OnChange(func() {
			if d.ThreadMode == agentproto.ScheduledThreadModeNewThread {
				d.SessionID = ""
			}
		})
	})

	if d.ThreadMode != agentproto.ScheduledThreadModeNewThread {
		sessList := s.host.DestinationSessionsForProject(d.ServerID, d.ProjectID)
		sessOpts := make([]kit.SelectOption, 0, len(sessList)+1)
		sessOpts = append(sessOpts, kit.SelectOption{Value: "", Label: tx.SchedTaskThreadCreateOnFirstRun()})
		for _, sess := range sessList {
			_, rawSID := kit.SplitServerEntityID(sess.ID)
			lbl := strings.TrimSpace(sess.Title)
			if lbl == "" {
				lbl = tx.AgentUntitledSession()
			} else {
				lbl = cleanAgentLabel(lbl)
			}
			sessOpts = append(sessOpts, kit.SelectOption{Value: rawSID, Label: lbl})
		}
		s.schedEditorField(c, p, tx.SchedTaskFieldThread(), func() {
			kit.SettingsSelect(c.Key("sched-ed-thread"), &d.SessionID, sessOpts).
				Label(tx.SchedTaskFieldThread()).FillWidth().Disabled(st.EditorUI.EditorSaving)
		})
	}

	projs := s.host.ProjectsOnServer(d.ServerID)
	var projOpts []kit.SelectOption
	for _, proj := range projs {
		_, rawPID := kit.SplitServerEntityID(proj.ID)
		projOpts = append(projOpts, kit.SelectOption{Value: rawPID, Label: s.host.ProjectDisplayName(tx, proj)})
	}
	wsOpts := schedEditorWorkspaceOptions(tx)
	ui.Row(c).FillWidth().Gap(10).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			s.schedEditorField(c, p, tx.SchedTaskFieldProject(), func() {
				if len(projOpts) == 0 {
					ui.Text(c, tx.SchedTaskErrNoProjects()).FontSize(12).TextColor(p.Danger).Selectable()
				} else {
					sel := kit.SettingsSelect(c.Key("sched-ed-project"), &d.ProjectID, projOpts).
						Label(tx.SchedTaskFieldProject()).FillWidth().Disabled(st.EditorUI.EditorSaving)
					sel.OnChange(func() {
						d.SessionID = ""
					})
				}
			})
		})
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			s.schedEditorField(c, p, tx.SchedTaskFieldWorkspace(), func() {
				kit.SettingsSelect(c.Key("sched-ed-workspace"), &d.WorkspaceMode, wsOpts).
					Label(tx.SchedTaskFieldWorkspace()).FillWidth().Disabled(st.EditorUI.EditorSaving)
			})
		})
	})

	s.renderSchedEditorWorkspaceDetails(c, p, tx)
	s.renderSchedEditorPromptField(c, t, p, tx)
	return projs
}

func schedEditorWorkspaceOptions(tx locales.Messages) []kit.SelectOption {
	return []kit.SelectOption{
		{Value: agentproto.ScheduledWorkspaceWorktree, Label: tx.SchedTaskWorkspaceWorktree()},
		{Value: agentproto.ScheduledWorkspaceRoot, Label: tx.SchedTaskWorkspaceRoot()},
		{Value: agentproto.ScheduledWorkspaceExistingWorktree, Label: tx.SchedTaskWorkspaceExisting()},
	}
}

// renderSchedEditorWorkspaceDetails asks for the base branch of a new
// worktree or the path of an existing checkout.
func (s *Controller) renderSchedEditorWorkspaceDetails(c *ui.Context, p kit.Palette, tx locales.Messages) {
	st := &s.SchedTasks
	d := &st.EditorUI.Draft
	if d.WorkspaceMode == agentproto.ScheduledWorkspaceWorktree {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.End).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				s.schedEditorField(c, p, tx.SchedTaskFieldBaseBranch(), func() {
					kit.SettingsTextField(c, "sched-ed-base-ref", &d.BaseRef, tx.SchedTaskFieldBaseBranch(), tx.SchedTaskFieldBaseBranchPlaceholder(), 0).
						FillWidth().Disabled(st.EditorUI.EditorSaving)
				})
			})
			ui.Row(c).Gap(8).AlignItems(ui.Center).Height(28).Shrink(0).Children(func() {
				ui.Text(c, tx.SchedTaskFieldStartFromOrigin()).FontSize(12).TextColor(p.Text)
				kit.SettingsSwitchKeyed(c.Key("sched-ed-start-origin"), &d.StartFromOrigin).
					Label(tx.SchedTaskFieldStartFromOrigin()).Disabled(st.EditorUI.EditorSaving)
			})
		})
	} else if d.WorkspaceMode == agentproto.ScheduledWorkspaceExistingWorktree {
		s.schedEditorField(c, p, tx.SchedTaskFieldCheckoutPath(), func() {
			kit.SettingsTextField(c, "sched-ed-checkout-path", &d.CheckoutPath, tx.SchedTaskFieldCheckoutPath(), tx.SchedTaskFieldCheckoutPathPlaceholder(), 0).
				FillWidth().Disabled(st.EditorUI.EditorSaving)
		})
	}
}

func (s *Controller) renderSchedEditorPromptField(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages) {
	_, _, cardColor, searchBg, _, _, _, _ := kit.SettingsSurfacesFor(t)
	st := &s.SchedTasks
	d := &st.EditorUI.Draft
	s.schedEditorField(c, p, tx.SchedTaskFieldPrompt(), func() {
		areaBg := searchBg
		areaBorder := t.Text.Alpha(.18)
		if !t.Dark {
			areaBg = cardColor.Mix(t.Text, .028)
			areaBorder = t.Text.Alpha(.20)
		}
		ta := ui.TextAreaBase(c.Key("sched-ed-prompt"), &d.Prompt).
			Label(tx.SchedTaskFieldPrompt()).
			Placeholder(tx.SchedTaskFieldPromptPlaceholder()).
			FillWidth().MinHeight(86).MaxHeight(170).Padding(8, 10).Radius(8).
			FontSize(12.5).TextColor(p.Text).Background(areaBg).Border(1, areaBorder).
			Disabled(st.EditorUI.EditorSaving)
		if ta.Focused() {
			ta.Border(1.25, t.Accent.Alpha(.65))
		}
	})
}

func (s *Controller) renderSchedEditorModelAndRuntimeRow(c *ui.Context, _ *ui.Theme, p kit.Palette, tx locales.Messages, projs []agentproto.Project) {
	st := &s.SchedTasks
	d := &st.EditorUI.Draft
	boundToExisting := d.ThreadMode != agentproto.ScheduledThreadModeNewThread && d.SessionID != ""
	controlsDisabled := st.EditorUI.EditorSaving || boundToExisting
	if controlsDisabled && st.EditorUI.Picker.Open {
		st.EditorUI.Picker.Close()
	}
	s.renderScheduledTaskModelAndRuntimeRow(c, p, tx, st, projs, controlsDisabled)
	if boundToExisting {
		ui.Text(c, tx.SchedTaskBoundModelHint()).FontSize(11).TextColor(p.Muted)
	}
}

func (s *Controller) renderSchedEditorCadenceFields(c *ui.Context, p kit.Palette, tx locales.Messages) {
	st := &s.SchedTasks
	d := &st.EditorUI.Draft
	_, _, _, mMotion, _ := s.host.AppearanceMirrors()
	ui.Column(c).FillWidth().Gap(10).Children(func() {
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, tx.SchedTaskFieldSchedule()).FontSize(12).FontWeight(500).TextColor(p.Text)
			prevMode := d.ScheduleModeIdx
			seg := kit.SettingsSegmented(c, "sched-ed-mode-seg", kit.MotionMode(*mMotion), &d.ScheduleModeIdx,
				tx.SchedTaskModeFixed(),
				tx.SchedTaskModeOnce(),
				tx.SchedTaskModeInterval(),
				tx.SchedTaskModeWebhook(),
			).Label(tx.SchedTaskFieldSchedule()).FillWidth()
			seg.OnChange(func() {
				if d.ScheduleModeIdx == 1 && strings.TrimSpace(d.OnceRunAtLocal) == "" {
					suggested := time.Now().Truncate(time.Hour).Add(time.Hour)
					d.OnceRunAtLocal = suggested.Format("2006-01-02 15:04")
					d.SavedOnceRunAtISO = agentproto.FormatScheduledISO(suggested)
				}
				if d.ScheduleModeIdx == 3 && strings.TrimSpace(d.Prompt) == "" && prevMode != 3 {
					d.Prompt = agentproto.DefaultWebhookPrompt
				}
			})
		})

		switch d.ScheduleModeIdx {
		case 0:
			tzLabel := kit.ScheduledTaskShortZone(s.host.ScheduledTasksSnapshot(d.ServerID).TimeZone)
			ui.Row(c).FillWidth().Wrap().GapX(10).GapY(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.SchedTaskFieldRunAt()).FontSize(12).TextColor(p.Muted)
				kit.SettingsTextField(c, "sched-ed-time", &d.TimeOfDay, tx.SchedTaskFieldRunAt(), "09:00", 88).
					Disabled(st.EditorUI.EditorSaving)
				if tzLabel != "" {
					ui.Text(c, tzLabel).FontSize(11.5).TextColor(p.Muted)
				}
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					for _, day := range scheduledTaskWeekdayOrder {
						day := day
						active := d.Weekdays[day]
						lbl := scheduledTaskWeekdayLabel(tx, day)
						daySize := float32(30)
						dayH := float32(26)
						dayR := float32(6)
						touch := kit.UsesTouchControls(c)
						if touch {
							daySize = 34
							dayH = 32
							dayR = 8
						}
						dayBtn := ui.ButtonBase(c.Key(fmt.Sprintf("sched-ed-day-%d", day))).
							Label(lbl).Size(daySize, dayH).Radius(dayR).Center().Disabled(st.EditorUI.EditorSaving)
						if active {
							dayBtn.Background(p.Accent)
						} else if kit.TouchHover(c, dayBtn) {
							dayBtn.Background(p.Hover)
						} else {
							dayBtn.Background(p.Text.Alpha(.06))
						}
						if !touch {
							if active {
								dayBtn.Border(1, p.Accent)
							} else {
								dayBtn.Border(1, p.Text.Alpha(.12))
							}
						}
						kit.ApplyTouchPressScale(c, dayBtn, 0.93, s.host.MotionDisabled(c))
						dayBtn.Children(func() {
							fg := p.Text
							if active {
								fg = p.AccentOnSolid
							}
							ui.Text(c, lbl).FontSize(11.5).FontWeight(500).TextColor(fg)
						})
						dayBtn.OnClick(func() {
							if d.Weekdays == nil {
								d.Weekdays = map[int]bool{}
							}
							if d.Weekdays[day] {
								count := 0
								for _, on := range d.Weekdays {
									if on {
										count++
									}
								}
								if count <= 1 {
									return
								}
								delete(d.Weekdays, day)
							} else {
								d.Weekdays[day] = true
							}
						})
					}
				})
			})

		case 1:
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.SchedTaskFieldRunOn()).FontSize(12).TextColor(p.Muted)
				kit.SettingsTextField(c, "sched-ed-once-at", &d.OnceRunAtLocal, tx.SchedTaskFieldRunOn(), tx.SchedTaskFieldRunOnPlaceholder(), 200).
					Disabled(st.EditorUI.EditorSaving)
			})

		case 2:
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.SchedTaskFieldRunEvery()).FontSize(12).TextColor(p.Muted)
				kit.SettingsTextField(c, "sched-ed-interval", &d.IntervalMinutes, tx.SchedTaskFieldRunEvery(), "15", 84).
					Disabled(st.EditorUI.EditorSaving)
				ui.Text(c, tx.SchedTaskMinutesUnit()).FontSize(12).TextColor(p.Muted)
			})

		case 3:
			s.renderWebhookEditorFields(c, p, tx, d, st.EditorUI.EditorSaving)
		}
	})
}

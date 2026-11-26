package main

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/devicesvc"
	"kong/locales"
)

func (a *app) renderRightPanelDeviceSurfaceV2(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, rpID string, rp *rightPanelPane, activeSurf *rightPanelSurface,
	ownerChat *UIBlock, serverID string,
) {
	sid := normalizeServerID(serverID)
	threadID := ""
	if ownerChat != nil {
		threadID = strings.TrimSpace(ownerChat.SessionID)
	}
	a.ensureDeviceStateLoaded(sid, false)
	st := a.ensureDeviceUIState(sid)

	if !st.loaded && st.loading {
		ui.Column(c.Key("dev-loading-" + activeSurf.ID)).Fill().Center().Gap(10).Padding(24).Children(func() {
			renderPixelOrbitSpinner(c, 18, t.Dark, p, a.agentMotionDisabled(c))
			ui.Text(c, tx.DevFindingDevices()).FontSize(12.5).TextColor(tones.Secondary)
		})
		return
	}

	if !st.loaded && st.loadErr != "" {
		ui.Column(c.Key("dev-loaderr-" + activeSurf.ID)).Fill().Center().Gap(10).Padding(24).Children(func() {
			statusErrorIcon.standardView(c, p.Danger)
			ui.Text(c, st.loadErr).FontSize(12).TextColor(p.Danger).TextAlign(ui.Center).Selectable()
			retryBtn := settingsPrimaryButton(c, "dev-load-retry-"+activeSurf.ID, p, tx.DevRetry())
			retryBtn.OnClick(func() {
				a.ensureDeviceStateLoaded(sid, true)
			})
		})
		return
	}

	if !st.loaded && !a.hasControlBackendFor(sid) {
		ui.Column(c.Key("dev-noserver-" + activeSurf.ID)).Fill().Center().Gap(10).Padding(24).Children(func() {
			rpDeviceIcon.standardView(c, tones.Tertiary)
			ui.Text(c, tx.DevServerUnavailable()).FontSize(12.5).TextColor(tones.Secondary).TextAlign(ui.Center)
		})
		return
	}

	if st.loaded && (!st.state.OnboardingCompleted || st.state.HostStatus == devicesvc.HostStatusDisabled) {
		a.renderDeviceSetupWizard(c, t, p, tones, surf, tx, activeSurf, sid, st)
		return
	}

	if activeSurf.DeviceTarget != nil {
		a.renderDeviceWorkspace(c, t, p, tones, surf, tx, rpID, rp, activeSurf, ownerChat, sid, threadID, st)
		return
	}

	a.renderDevicePicker(c, t, p, tones, surf, tx, rpID, rp, activeSurf, sid, threadID, st)
}

func (a *app) renderDeviceSetupWizard(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, activeSurf *rightPanelSurface, sid string, st *serverDeviceClientState,
) {
	if st.wizardStep < 0 || st.wizardStep > 2 {
		st.wizardStep = 0
	}
	hubEnabled := st.state.HostStatus != devicesvc.HostStatusDisabled
	hubReady, hubBusy := deviceHubReadiness(st.state)
	stepLabels := []string{tx.DevStepHub(), tx.DevStepSimulators(), tx.DevStepAgent()}

	ui.Scroll(c.Key("dev-wizard-scroll-"+activeSurf.ID)).Fill().TrackScroll(&activeSurf.DevicePickerScroll).ScrollbarAxes(false, true).Children(func() {
		ui.Column(c).FillWidth().Padding(20, 18).Gap(16).AlignItems(ui.Center).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(460).Gap(14).Children(func() {
				// Header
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					rpDeviceIcon.standardView(c, p.Accent).Shrink(0)
					ui.Text(c, tx.DevSetupTitle()).FontSize(15).FontWeight(600).TextColor(p.Text).Grow(1)
				})

				// Step indicator pills
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
					for i, lbl := range stepLabels {
						idx := i
						active := st.wizardStep == idx
						done := idx < st.wizardStep || (idx == 0 && hubReady)
						canClick := idx == 0 || hubReady
						bg := surf.SegmentTrackBg.Alpha(0.6)
						fg := tones.Secondary
						if active {
							bg = p.AccentContainer
							fg = p.AccentOnContainer
						} else if done {
							bg = p.SuccessContainer.Alpha(0.75)
							fg = p.SuccessOnContainer
						}
						pill := ui.ButtonBase(c.Key(fmt.Sprintf("dev-wiz-step-%s-%d", activeSurf.ID, idx))).
							Height(24).Padding(0, 9).Radius(12).Gap(5).AlignItems(ui.Center).
							Label(lbl).Background(bg).Disabled(!canClick)
						pill.Children(func() {
							ui.Text(c, fmt.Sprintf("%d. %s", idx+1, lbl)).FontSize(11.5).FontWeight(500).TextColor(fg).SingleLine()
						})
						pill.OnClick(func() {
							st.wizardStep = idx
							a.invalidateAllWindows()
						})
					}
				})

				// Host installing / starting / failed status banners
				a.renderDeviceHostUpdatesBanner(c, t, p, tones, surf, tx, activeSurf.ID, sid, st)

				// Step card
				ui.Column(c).FillWidth().Radius(13).Padding(16).Gap(12).
					Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder).Children(func() {
					switch st.wizardStep {
					case 0:
						ui.Text(c, tx.DevSetupHubTitle()).FontSize(14).FontWeight(600).TextColor(p.Text)
						ui.Text(c, tx.DevSetupHubDesc()).FontSize(12).TextColor(tones.Secondary)

						ui.Box(c).FillWidth().Height(0.5).Background(surf.HeaderHairline)

						swVal := hubEnabled
						ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
							ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
								ui.Text(c, tx.DevHubEnableLabel()).FontSize(13).FontWeight(500).TextColor(p.Text)
								ui.Text(c, tx.DevHubEnableDesc()).FontSize(11.5).TextColor(tones.Tertiary)
							})
							sw := settingsSwitchKeyed(c.Key("dev-wiz-hub-sw-"+activeSurf.ID), &swVal).
								Label(tx.DevHubEnableLabel()).Disabled(st.pendingOp == "hub")
							sw.OnChange(func() {
								v := swVal
								a.configureDeviceAsync(sid, "hub", devicesvc.ConfigureInput{Enabled: &v}, nil)
							})
						})

						// Live host status readout
						a.renderDeviceWizardHubStatus(c, t, p, tones, surf, tx, activeSurf.ID, sid, st, hubEnabled, hubReady, hubBusy)

						// Inline simulator platform check when local machine has no available platforms
						localPlatformsUnavailable := false
						for _, h := range st.state.Hosts {
							if h.Kind != devicesvc.HostKindLocal {
								continue
							}
							anyLocal := false
							for _, pa := range h.Platforms {
								if pa.Available {
									anyLocal = true
									break
								}
							}
							if !anyLocal {
								localPlatformsUnavailable = true
							}
						}
						if hubEnabled && localPlatformsUnavailable {
							ui.Box(c).FillWidth().Height(0.5).Background(surf.HeaderHairline)
							ui.Text(c, tx.DevSetupSimulatorsTitle()).FontSize(13).FontWeight(600).TextColor(p.Text)
							iosAvail, iosReason := aggregatePlatformAvailability(st.state.Hosts, devicesvc.PlatformIOS)
							andAvail, andReason := aggregatePlatformAvailability(st.state.Hosts, devicesvc.PlatformAndroid)
							a.renderDevicePlatformCard(c, p, tones, surf, tx, "step0-ios", tx.DevGroupIOS(), iosAvail, iosReason)
							a.renderDevicePlatformCard(c, p, tones, surf, tx, "step0-android", tx.DevGroupAndroid(), andAvail, andReason)
							ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
								chkBtn := settingsButton(c, "dev-wiz-recheck-step0-"+activeSurf.ID, p, tx.DevCheckAgain()).
									Disabled(st.pendingOp == "list")
								chkBtn.OnClick(func() {
									a.refreshDeviceListAsync(sid, devicesvc.ListInput{})
								})
								if st.pendingOp == "list" {
									renderPixelOrbitSpinner(c, 13, t.Dark, p, a.agentMotionDisabled(c))
								}
							})
						}

					case 1:
						ui.Text(c, tx.DevSetupSimulatorsTitle()).FontSize(14).FontWeight(600).TextColor(p.Text)
						ui.Text(c, tx.DevSetupSimulatorsDesc()).FontSize(12).TextColor(tones.Secondary)

						iosAvail, iosReason := aggregatePlatformAvailability(st.state.Hosts, devicesvc.PlatformIOS)
						andAvail, andReason := aggregatePlatformAvailability(st.state.Hosts, devicesvc.PlatformAndroid)

						a.renderDevicePlatformCard(c, p, tones, surf, tx, "ios", tx.DevGroupIOS(), iosAvail, iosReason)
						a.renderDevicePlatformCard(c, p, tones, surf, tx, "android", tx.DevGroupAndroid(), andAvail, andReason)

						if !iosAvail && !andAvail {
							ui.Text(c, tx.DevNoLocalPlatformHint()).FontSize(11.5).TextColor(tones.Tertiary)
						}

						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							chkBtn := settingsButton(c, "dev-wiz-recheck-"+activeSurf.ID, p, tx.DevCheckAgain()).
								Disabled(st.pendingOp == "list")
							chkBtn.OnClick(func() {
								a.refreshDeviceListAsync(sid, devicesvc.ListInput{})
							})
							if st.pendingOp == "list" {
								renderPixelOrbitSpinner(c, 13, t.Dark, p, a.agentMotionDisabled(c))
							}
						})

					case 2:
						ui.Text(c, tx.DevSetupAgentTitle()).FontSize(14).FontWeight(600).TextColor(p.Text)
						ui.Text(c, tx.DevSetupAgentDesc()).FontSize(12).TextColor(tones.Secondary)

						ui.Box(c).FillWidth().Height(0.5).Background(surf.HeaderHairline)

						agVal := st.state.AgentAccessEnabled
						ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
							ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
								ui.Text(c, tx.DevAgentAccessLabel()).FontSize(13).FontWeight(500).TextColor(p.Text)
								ui.Text(c, tx.DevAgentAccessDesc()).FontSize(11.5).TextColor(tones.Tertiary)
							})
							sw := settingsSwitchKeyed(c.Key("dev-wiz-agent-sw-"+activeSurf.ID), &agVal).
								Label(tx.DevAgentAccessLabel()).Disabled(st.pendingOp == "agent" || !hubEnabled)
							sw.OnChange(func() {
								v := agVal
								a.configureDeviceAsync(sid, "agent", devicesvc.ConfigureInput{AgentAccessEnabled: &v}, nil)
							})
						})

						if st.pendingOp == "agent" {
							ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
								renderPixelOrbitSpinner(c, 13, t.Dark, p, a.agentMotionDisabled(c))
								ui.Text(c, tx.DevAgentInstalling()).FontSize(12).TextColor(tones.Secondary)
							})
						} else if st.state.AgentAccessEnabled {
							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								statusDoneIcon.standardView(c, p.Success)
								ui.Text(c, tx.DevAgentReady()).FontSize(12).TextColor(p.Success)
							})
						}
					}

					if st.opErr != "" {
						ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(p.DangerContainer).Children(func() {
							ui.Text(c, st.opErr).FontSize(11.5).TextColor(p.DangerOnContainer).Selectable()
						})
					}
				})

				// Wizard footer navigation
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					if st.wizardStep > 0 {
						backBtn := settingsButton(c, "dev-wiz-back-"+activeSurf.ID, p, tx.DevBack())
						backBtn.OnClick(func() {
							st.wizardStep--
							a.invalidateAllWindows()
						})
					}
					ui.Box(c).Grow(1)
					if st.wizardStep < 2 {
						nextDisabled := st.wizardStep == 0 && (!hubReady || hubBusy || st.pendingOp == "hub")
						nextBtn := settingsPrimaryButton(c, "dev-wiz-next-"+activeSurf.ID, p, tx.DevContinue()).Disabled(nextDisabled)
						nextBtn.OnClick(func() {
							st.wizardStep++
							if st.wizardStep == 1 {
								a.refreshDeviceListAsync(sid, devicesvc.ListInput{})
							}
							a.invalidateAllWindows()
						})
					} else {
						doneBtn := settingsPrimaryButton(c, "dev-wiz-done-"+activeSurf.ID, p, tx.DevFinish()).
							Disabled(st.pendingOp == "complete" || st.pendingOp == "agent" || !hubEnabled)
						doneBtn.OnClick(func() {
							done := true
							a.configureDeviceAsync(sid, "complete", devicesvc.ConfigureInput{OnboardingCompleted: &done}, func(ok bool) {
								if ok {
									a.refreshDeviceListAsync(sid, devicesvc.ListInput{})
								}
							})
						})
					}
				})
			})
		})
	})
}

func (a *app) renderDeviceWizardHubStatus(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, surfID, sid string, st *serverDeviceClientState,
	hubEnabled, hubReady, hubBusy bool,
) {
	if !hubEnabled {
		return
	}
	if hubBusy || st.pendingOp == "hub" {
		detail := strings.TrimSpace(st.state.HostStatusDetail)
		if detail == "" {
			if st.state.HostStatus == devicesvc.HostStatusInstalling {
				detail = tx.DevStatusInstalling()
			} else {
				detail = tx.DevStatusStarting()
			}
		}
		ui.Row(c).FillWidth().Padding(8, 10).Radius(8).Gap(8).AlignItems(ui.Center).Background(surf.SegmentTrackBg).Children(func() {
			renderPixelOrbitSpinner(c, 13, t.Dark, p, a.agentMotionDisabled(c))
			ui.Text(c, detail).FontSize(12).TextColor(tones.Secondary).Grow(1)
		})
		return
	}
	if hubReady {
		ui.Row(c).FillWidth().Padding(8, 10).Radius(8).Gap(8).AlignItems(ui.Center).Background(p.SuccessContainer.Alpha(0.55)).Children(func() {
			statusDoneIcon.standardView(c, p.SuccessOnContainer).Shrink(0)
			ui.Text(c, tx.DevStatusReady()).FontSize(12).FontWeight(500).TextColor(p.SuccessOnContainer)
		})
		return
	}
	if st.state.HostStatus == devicesvc.HostStatusFailed {
		ui.Column(c).FillWidth().Padding(10).Radius(8).Gap(8).Background(p.DangerContainer).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				statusErrorIcon.standardView(c, p.DangerOnContainer).Shrink(0)
				ui.Text(c, tx.DevStatusFailed()).FontSize(12).FontWeight(600).TextColor(p.DangerOnContainer)
			})
			if strings.TrimSpace(st.state.HostStatusDetail) != "" {
				ui.Text(c, st.state.HostStatusDetail).FontSize(11.5).TextColor(p.DangerOnContainer).Selectable()
			}
			retryBtn := settingsButton(c, "dev-wiz-hub-retry-"+surfID, p, tx.DevRetry())
			retryBtn.OnClick(func() {
				a.refreshDeviceListAsync(sid, devicesvc.ListInput{RetryHostID: devicesvc.LocalHostID})
			})
		})
	}
}

func (a *app) renderDeviceHostUpdatesBanner(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, surfID, sid string, st *serverDeviceClientState,
) {
	if st.state.HostStatus == devicesvc.HostStatusDisabled {
		return
	}
	for _, h := range st.state.Hosts {
		hs, ok := st.state.HostStatuses[h.ID]
		if !ok {
			continue
		}
		if hs.Status != devicesvc.HostStatusInstalling && hs.Status != devicesvc.HostStatusStarting && hs.Status != devicesvc.HostStatusFailed {
			continue
		}
		hostID := h.ID
		hostLbl := strings.TrimSpace(h.Label)
		if hostID == devicesvc.LocalHostID || hostLbl == "" {
			hostLbl = tx.DevHostLocal()
		}
		failed := hs.Status == devicesvc.HostStatusFailed
		detail := strings.TrimSpace(hs.Detail)
		if detail == "" {
			switch hs.Status {
			case devicesvc.HostStatusInstalling:
				detail = tx.DevHostToolsInstalling()
			case devicesvc.HostStatusStarting:
				detail = tx.DevHostToolsStarting()
			default:
				detail = tx.DevHostStartFailed()
			}
		}
		bg := surf.SegmentTrackBg.Alpha(0.7)
		border := surf.PopoverBorder.Alpha(0.6)
		titleFg := p.Text
		bodyFg := tones.Secondary
		if failed {
			bg = p.DangerContainer
			border = p.Danger.Alpha(0.35)
			titleFg = p.DangerOnContainer
			bodyFg = p.DangerOnContainer.Alpha(0.92)
		}
		ui.Row(c.Key("dev-hostupd-"+surfID+"-"+hostID)).FillWidth().Padding(10).Radius(9).Gap(9).
			AlignItems(ui.Start).Background(bg).Border(0.5, border).Children(func() {
			if failed {
				statusErrorIcon.standardView(c, p.DangerOnContainer).Shrink(0)
			} else {
				renderPixelOrbitSpinner(c, 13, t.Dark, p, a.agentMotionDisabled(c))
			}
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, hostLbl).FontSize(12).FontWeight(600).TextColor(titleFg)
				ui.Text(c, detail).FontSize(11.5).TextColor(bodyFg).Selectable()
				if failed {
					ui.Text(c, tx.DevHostRetryHint()).FontSize(11).TextColor(bodyFg.Alpha(0.85))
				}
			})
			if failed && st.state.SupportsHostRetry {
				lbl := tx.DevRetry()
				if st.pendingOp == "list" {
					lbl = tx.DevRetrying()
				}
				retBtn := settingsButton(c, "dev-hostupd-retry-"+surfID+"-"+hostID, p, lbl).
					Disabled(st.pendingOp == "list")
				retBtn.OnClick(func() {
					a.refreshDeviceListAsync(sid, devicesvc.ListInput{RetryHostID: hostID})
				})
			}
		})
	}
}

func (a *app) renderDevicePlatformCard(
	c *ui.Context, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, key, title string, available bool, reason string,
) {
	ui.Column(c.Key("dev-plat-"+key)).FillWidth().Padding(10, 12).Radius(9).Gap(4).
		Background(surf.SegmentTrackBg.Alpha(0.55)).Border(0.5, surf.PopoverBorder.Alpha(0.6)).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			rpDeviceIcon.standardView(c, func() ui.Color {
				if available {
					return p.Success
				}
				return tones.Tertiary
			}()).Shrink(0)
			ui.Text(c, title).FontSize(12.5).FontWeight(600).TextColor(p.Text).Grow(1)
			if available {
				agentReqPillBadge(c, p.SuccessContainer, ui.Color{}, p.SuccessOnContainer, tx.DevPlatformReady(), false)
			} else {
				agentReqPillBadge(c, surf.SegmentTrackBg, ui.Color{}, tones.Tertiary, tx.DevPlatformUnavailable(), false)
			}
		})
		if !available && strings.TrimSpace(reason) != "" {
			ui.Text(c, reason).FontSize(11.5).TextColor(tones.Secondary).Selectable()
		}
	})
}

func aggregatePlatformAvailability(hosts []devicesvc.HostSummary, platform devicesvc.Platform) (bool, string) {
	var firstReason string
	for _, h := range hosts {
		for _, pa := range h.Platforms {
			if pa.Platform != platform {
				continue
			}
			if pa.Available {
				return true, ""
			}
			if firstReason == "" && strings.TrimSpace(pa.Reason) != "" {
				firstReason = strings.TrimSpace(pa.Reason)
			}
		}
	}
	return false, firstReason
}

func (a *app) renderDevicePicker(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, rpID string, rp *rightPanelPane, activeSurf *rightPanelSurface,
	sid, threadID string, st *serverDeviceClientState,
) {
	// Header bar
	ui.Row(c.Key("dev-picker-bar-"+activeSurf.ID)).FillWidth().Height(34).Shrink(0).Padding(0, 12).Gap(8).AlignItems(ui.Center).Children(func() {
		rpDeviceIcon.standardView(c, p.Accent).Shrink(0)
		ui.Text(c, tx.RpSurfaceDevice()).FontSize(12).FontWeight(600).TextColor(p.Text).Grow(1).SingleLine()

		setBtn := ui.ButtonBase(c.Key("dev-picker-settings-"+activeSurf.ID)).Size(24, 24).Radius(5).Center().
			Label(tx.DevOpenSettings()).Tooltip(tx.DevOpenSettings())
		if setBtn.Hovered() {
			setBtn.Background(p.Hover)
		}
		setBtn.Children(func() { settingsIcon.actionView(c, tones.Secondary) })
		setBtn.OnClick(func() {
			a.openSettingsCategory("tools")
		})

		refBtn := ui.ButtonBase(c.Key("dev-picker-refresh-"+activeSurf.ID)).Size(24, 24).Radius(5).Center().
			Label(tx.DevRefreshDevices()).Tooltip(tx.DevRefreshDevices()).Disabled(st.pendingOp == "list")
		if refBtn.Hovered() {
			refBtn.Background(p.Hover)
		}
		refBtn.Children(func() {
			if st.pendingOp == "list" {
				renderPixelOrbitSpinner(c, 12, t.Dark, p, a.agentMotionDisabled(c))
			} else {
				refreshIcon.actionView(c, tones.Secondary)
			}
		})
		refBtn.OnClick(func() {
			a.refreshDeviceListAsync(sid, devicesvc.ListInput{})
		})
	})
	if surf.HeaderHairline.A > 0 {
		ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(surf.HeaderHairline)
	}

	hostLabelByID := make(map[string]string, len(st.state.Hosts))
	for _, h := range st.state.Hosts {
		lbl := strings.TrimSpace(h.Label)
		if h.ID == devicesvc.LocalHostID || lbl == "" {
			lbl = tx.DevHostLocal()
		}
		hostLabelByID[h.ID] = lbl
	}

	ui.Scroll(c.Key("dev-picker-scroll-"+activeSurf.ID)).Grow(1).FillWidth().MinHeight(0).
		TrackScroll(&activeSurf.DevicePickerScroll).ScrollbarAxes(false, true).Children(func() {
		ui.Column(c).FillWidth().Padding(12).Gap(10).Children(func() {
			// Host installing / starting / failed status banners (DeviceHostUpdates parity)
			a.renderDeviceHostUpdatesBanner(c, t, p, tones, surf, tx, activeSurf.ID, sid, st)

			// Incomplete platform discovery warnings
			for _, h := range st.state.Hosts {
				hs := st.state.HostStatuses[h.ID]
				inc := deviceIncompletePlatforms(hs)
				if len(inc) > 0 && st.dismissedWarn[h.ID] != hs.Detail {
					hostID := h.ID
					hostLbl := hostLabelByID[h.ID]
					detail := hs.Detail
					var names []string
					for _, pl := range inc {
						if pl == devicesvc.PlatformIOS {
							names = append(names, "iOS")
						} else {
							names = append(names, "Android")
						}
					}
					ui.Column(c.Key("dev-warn-"+hostID)).FillWidth().Padding(10).Radius(9).Gap(6).
						Background(p.WarningContainer).Border(0.5, p.Warning.Alpha(0.35)).Children(func() {
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							statusErrorIcon.standardView(c, p.WarningOnContainer).Shrink(0)
							ui.Text(c, tx.DevDiscoveryIncompleteFmt(hostLbl, strings.Join(names, ", "))).
								FontSize(12).FontWeight(500).TextColor(p.WarningOnContainer).Grow(1)
							if detail != "" {
								detBtn := ui.ButtonBase(c.Key("dev-warn-det-"+hostID)).Height(22).Padding(0, 7).Radius(5).Center().
									Label(tx.DevWarningDetails()).Background(p.WarningOnContainer.Alpha(0.12))
								detBtn.Children(func() {
									ui.Text(c, tx.DevWarningDetails()).FontSize(11).TextColor(p.WarningOnContainer).SingleLine()
								})
								detBtn.OnClick(func() {
									if st.warnPopoverID == hostID {
										st.warnPopoverID = ""
									} else {
										st.warnPopoverID = hostID
									}
									a.invalidateAllWindows()
								})
							}
							retBtn := ui.ButtonBase(c.Key("dev-warn-retry-"+hostID)).Height(22).Padding(0, 7).Radius(5).Center().
								Label(tx.DevRetry()).Background(p.WarningOnContainer.Alpha(0.14))
							retBtn.Children(func() {
								ui.Text(c, tx.DevRetry()).FontSize(11).FontWeight(500).TextColor(p.WarningOnContainer).SingleLine()
							})
							retBtn.OnClick(func() {
								a.refreshDeviceListAsync(sid, devicesvc.ListInput{RetryHostID: hostID})
							})
							disBtn := ui.ButtonBase(c.Key("dev-warn-dismiss-"+hostID)).Size(20, 20).Radius(5).Center().
								Label(tx.DevDismiss())
							disBtn.Children(func() { closeIcon.actionView(c, p.WarningOnContainer) })
							disBtn.OnClick(func() {
								st.dismissedWarn[hostID] = detail
								a.invalidateAllWindows()
							})
						})
						if st.warnPopoverID == hostID && detail != "" {
							ui.Text(c, detail).FontSize(11).TextColor(p.WarningOnContainer.Alpha(0.9)).Selectable()
						}
					})
				}
			}

			// Booting devices banners
			for _, bd := range st.state.BootingDevices {
				ui.Row(c.Key("dev-booting-"+bd.HostID+"-"+bd.ID)).FillWidth().Padding(9, 12).Radius(9).Gap(8).
					AlignItems(ui.Center).Background(p.AccentContainer.Alpha(0.65)).Children(func() {
					renderPixelOrbitSpinner(c, 13, t.Dark, p, a.agentMotionDisabled(c))
					ui.Text(c, tx.DevBootingFmt(bd.Name)).FontSize(12).TextColor(p.AccentOnContainer).Grow(1)
				})
			}

			// Operation error notice
			if st.opErr != "" {
				ui.Row(c.Key("dev-operr-"+activeSurf.ID)).FillWidth().Padding(9, 11).Radius(9).Gap(8).
					AlignItems(ui.Center).Background(p.DangerContainer).Children(func() {
					statusErrorIcon.standardView(c, p.DangerOnContainer).Shrink(0)
					ui.Text(c, st.opErr).FontSize(11.5).TextColor(p.DangerOnContainer).Grow(1).Selectable()
					disBtn := ui.ButtonBase(c.Key("dev-operr-close-"+activeSurf.ID)).Size(20, 20).Radius(5).Center().Label(tx.DevDismiss())
					disBtn.Children(func() { closeIcon.actionView(c, p.DangerOnContainer) })
					disBtn.OnClick(func() {
						st.opErr = ""
						a.invalidateAllWindows()
					})
				})
			}

			// Split devices into iOS and Android groups
			var iosDevs, andDevs []devicesvc.DeviceSummary
			for _, d := range st.state.Devices {
				if d.Platform == devicesvc.PlatformIOS {
					iosDevs = append(iosDevs, d)
				} else {
					andDevs = append(andDevs, d)
				}
			}
			sortDeviceGroup := func(list []devicesvc.DeviceSummary) {
				sort.Slice(list, func(i, j int) bool {
					if list[i].Booted != list[j].Booted {
						return list[i].Booted
					}
					return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name)
				})
			}
			sortDeviceGroup(iosDevs)
			sortDeviceGroup(andDevs)

			renderGroup := func(groupKey, title string, list []devicesvc.DeviceSummary) {
				if len(list) == 0 {
					return
				}
				ui.Text(c, title).FontSize(11.5).FontWeight(600).TextColor(tones.Secondary).Padding(2, 2)
				ui.Column(c.Key("dev-grp-" + groupKey)).FillWidth().Gap(4).Children(func() {
					for _, item := range list {
						dev := item
						devKey := dev.HostID + "\x00" + dev.ID
						pending := st.pendingDeviceID == devKey
						hostLbl := hostLabelByID[dev.HostID]
						if hostLbl == "" {
							hostLbl = dev.HostID
						}
						stateLbl := tx.DevStateStopped()
						if dev.Booted {
							stateLbl = tx.DevStateRunning()
						}
						meta := hostLbl
						if strings.TrimSpace(dev.Version) != "" {
							meta += " · " + dev.Version
						}
						meta += " · " + stateLbl

						ui.Row(c.Key("dev-row-"+dev.HostID+"-"+dev.ID)).FillWidth().MinHeight(44).Padding(6, 10).Radius(9).Gap(9).
							AlignItems(ui.Center).Background(surf.SegmentTrackBg.Alpha(0.5)).Border(0.5, surf.PopoverBorder.Alpha(0.35)).Children(func() {
							dotColor := tones.Tertiary.Alpha(0.45)
							if dev.Booted {
								dotColor = p.Success
							}
							ui.Box(c).Size(7, 7).Radius(3.5).Shrink(0).Background(dotColor)
							rpDeviceIcon.standardView(c, func() ui.Color {
								if dev.Booted {
									return p.Accent
								}
								return tones.Secondary
							}()).Shrink(0)
							ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
								ui.Text(c, dev.Name).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
								ui.Text(c, meta).FontSize(11).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
							})

							actLabel := tx.DevStart()
							btnBg := surf.SegmentTrackBg
							btnFg := p.Text
							if dev.Booted {
								actLabel = tx.DevOpen()
								btnBg = p.AccentContainer
								btnFg = p.AccentOnContainer
							}
							actBtn := ui.ButtonBase(c.Key("dev-open-"+dev.HostID+"-"+dev.ID)).
								Height(26).Padding(0, 10).Radius(6).Center().Gap(5).Shrink(0).
								Label(actLabel + " " + dev.Name).Background(btnBg).Disabled(st.pendingDeviceID != "")
							actBtn.Children(func() {
								if pending {
									renderPixelOrbitSpinner(c, 12, t.Dark, p, a.agentMotionDisabled(c))
								}
								ui.Text(c, actLabel).FontSize(11.5).FontWeight(500).TextColor(btnFg).SingleLine()
							})
							actBtn.OnClick(func() {
								a.openDeviceForSurfaceAsync(rpID, activeSurf, sid, threadID, dev)
							})
						})
					}
				})
			}

			renderGroup("ios", tx.DevGroupIOS(), iosDevs)
			renderGroup("android", tx.DevGroupAndroid(), andDevs)

			// Hint if Android SDK is available but no AVDs exist
			andAvail, _ := aggregatePlatformAvailability(st.state.Hosts, devicesvc.PlatformAndroid)
			if andAvail && len(andDevs) == 0 && len(iosDevs) > 0 {
				ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(surf.SegmentTrackBg.Alpha(0.45)).Children(func() {
					ui.Text(c, tx.DevNoAndroidAVDHint()).FontSize(11.5).TextColor(tones.Secondary)
				})
			}

			// Empty state
			if len(iosDevs) == 0 && len(andDevs) == 0 && len(st.state.BootingDevices) == 0 {
				ui.Column(c).FillWidth().Center().Padding(32, 16).Gap(10).Children(func() {
					rpDeviceIcon.standardView(c, tones.Tertiary)
					ui.Text(c, tx.DevNoDevicesFound()).FontSize(13).FontWeight(500).TextColor(tones.Secondary).TextAlign(ui.Center)
					ui.Text(c, tx.DevNoDevicesDesc()).FontSize(11.5).TextColor(tones.Tertiary).TextAlign(ui.Center)
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ref := settingsPrimaryButton(c, "dev-empty-refresh-"+activeSurf.ID, p, tx.DevRefreshDevices()).
							Disabled(st.pendingOp == "list")
						ref.OnClick(func() {
							a.refreshDeviceListAsync(sid, devicesvc.ListInput{})
						})
						set := settingsButton(c, "dev-empty-settings-"+activeSurf.ID, p, tx.DevOpenSettings())
						set.OnClick(func() {
							a.openSettingsCategory("tools")
						})
					})
				})
			}
		})
	})
}

func (a *app) renderDeviceWorkspace(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, rpID string, rp *rightPanelPane, activeSurf *rightPanelSurface,
	ownerChat *UIBlock, sid, threadID string, st *serverDeviceClientState,
) {
	target := *activeSurf.DeviceTarget
	if activeSurf.DeviceViewID == "" {
		a.deviceUI.nextViewSeq++
		activeSurf.DeviceViewID = fmt.Sprintf("dev-rp-%s-%d", activeSurf.ID, a.deviceUI.nextViewSeq)
	}
	if activeSurf.DevicePresentation == "" {
		activeSurf.DevicePresentation = "phone"
	}
	if target.Name != "" && activeSurf.Title != target.Name {
		activeSurf.Title = target.Name
	}
	devKey := target.HostID + "\x00" + target.DeviceID
	a.refreshDeviceDetailAsync(sid, target.HostID, target.DeviceID, false)

	detail := st.details[devKey]
	fgApp := st.foregrounds[devKey]
	if fgApp == nil && detail != nil {
		fgApp = detail.ForegroundApp
	}
	live := a.deviceUI.viewerState[activeSurf.DeviceViewID]

	anchorID := rpID
	if ownerChat != nil {
		anchorID = ownerChat.ID
	}

	ui.Row(c.Key("dev-ws-" + activeSurf.ID)).Fill().MinWidth(0).MinHeight(0).Children(func() {
		// Main live stream viewport + floating controls rail
		ui.Box(c.Key("dev-stage-" + activeSurf.ID)).Grow(1).FillHeight().MinWidth(0).MinHeight(0).Clip().Children(func() {
			wv := a.ensureDeviceWebView(
				a.win,
				&activeSurf.DeviceView,
				&activeSurf.DeviceViewURL,
				&activeSurf.DeviceViewTheme,
				activeSurf.DeviceViewID,
				target,
				t.Dark,
				uiColorHex(p.Accent),
				false,
			)
			// Reserve 48pt on the right for the floating Controls Rail so the phone never sits underneath it.
			ui.Box(c.Key("dev-stage-canvas-"+activeSurf.ID)).Fill().Padding(0, 48, 0, 0).Children(func() {
				if wv != nil {
					ui.WebView(c, wv).Fill()
				} else {
					// Headless / preview fallback stage
					ui.Column(c.Key("dev-stage-fallback-" + activeSurf.ID)).Fill().Center().Padding(24).Gap(8).
						Background(p.SurfaceSubtle).Children(func() {
						rpDeviceIcon.standardView(c, p.Accent)
						ui.Text(c, target.Name).FontSize(14).FontWeight(600).TextColor(p.Text)
						platLbl := "iOS"
						if target.Platform == devicesvc.PlatformAndroid {
							platLbl = "Android"
						}
						modeLbl := tx.DevView3D()
						if activeSurf.DevicePresentation == "flat" {
							modeLbl = tx.DevViewFlat()
						}
						ui.Text(c, fmt.Sprintf("%s · %s", platLbl, modeLbl)).FontSize(11.5).TextColor(tones.Secondary)
						if live.Detail != "" {
							ui.Text(c, live.Detail).FontSize(11).TextColor(tones.Tertiary)
						}
					})
				}
			})

			// Compact status pill in top-left when error or connecting (when WebView is running)
			if wv != nil && (live.Status == "error" || (live.Status != "" && live.Status != "streaming")) {
				bg := surf.PopoverBg
				fg := tones.Secondary
				msg := tx.DevStreamConnecting()
				if live.Status == "error" {
					bg = p.DangerContainer
					fg = p.DangerOnContainer
					msg = firstNonEmptyString(live.Detail, tx.DevStreamError())
				}
				ui.Row(c).Absolute().Left(10).Top(10).Padding(4, 9).Radius(8).Gap(6).AlignItems(ui.Center).
					Background(bg).Border(0.5, surf.PopoverBorder).Children(func() {
					if live.Status != "error" {
						renderPixelOrbitSpinner(c, 11, t.Dark, p, a.agentMotionDisabled(c))
					}
					ui.Text(c, msg).FontSize(11).TextColor(fg).SingleLine()
				})
			}

			// Floating right-side controls rail
			a.renderDeviceControlsRail(c, t, p, tones, surf, tx, rpID, rp, activeSurf, anchorID, sid, threadID, target, detail, live, st)
		})

		// Collapsible Device Tools Drawer
		if activeSurf.DeviceToolsOpen {
			if surf.HeaderHairline.A > 0 {
				ui.Box(c).Width(0.5).FillHeight().Shrink(0).Background(surf.HeaderHairline)
			}
			a.renderDeviceToolsDrawer(c, t, p, tones, surf, tx, activeSurf, sid, target, detail, fgApp, st)
		}
	})
}

func (a *app) renderDeviceControlsRail(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, rpID string, rp *rightPanelPane, activeSurf *rightPanelSurface,
	anchorID, sid, threadID string, target deviceTargetRef, detail *devicesvc.DeviceDetail,
	live deviceViewerLiveState, st *serverDeviceClientState,
) {
	isAndroid := target.Platform == devicesvc.PlatformAndroid
	isDarkDevice := detail != nil && detail.Settings.Appearance == "dark"
	phoneDisabledReason := ""
	if live.MjpegMode {
		phoneDisabledReason = tx.Dev3DDisabledMJPEG()
	} else if activeSurf.DeviceAxOverlay {
		phoneDisabledReason = tx.Dev3DDisabledAX()
	}
	is3D := activeSurf.DevicePresentation != "flat" && phoneDisabledReason == ""

	closeAllRailMenus := func() {
		activeSurf.DeviceMoreMenuOpen = false
		activeSurf.DeviceTextSizeMenuOpen = false
		activeSurf.DeviceRotateMenuOpen = false
	}

	railBtn := func(key, label, tip string, icon iconRef, active bool, disabled bool, onClick func()) {
		if tip == "" {
			tip = label
		}
		b := ui.ButtonBase(c.Key("dev-rail-"+activeSurf.ID+"-"+key)).
			Size(30, 30).Radius(8).Center().Label(label).Tooltip(tip).Disabled(disabled)
		fg := tones.Secondary
		if disabled {
			fg = tones.Tertiary.Alpha(0.45)
		} else if active {
			b.Background(p.AccentContainer)
			fg = p.AccentOnContainer
		} else if b.Hovered() {
			b.Background(p.Hover)
			fg = p.Text
		}
		b.Children(func() {
			icon.actionView(c, fg)
		})
		b.OnClick(onClick)
	}

	// Floating vertical pill anchored on the right side
	ui.Column(c.Key("dev-rail-"+activeSurf.ID)).Absolute().Right(10).Top(14).
		Padding(5).Gap(3).Radius(12).AlignItems(ui.Center).
		Background(surf.PopoverBg).Border(0.5, surf.PopoverBorder).Children(func() {
		// Home
		railBtn("home", tx.DevActHome(), "", devHomeIcon, false, false, func() {
			closeAllRailMenus()
			a.evalDeviceWebView(activeSurf.DeviceView, `window.__kongDevice && window.__kongDevice.sendAction("home")`)
		})

		if isAndroid {
			railBtn("back", tx.DevActBack(), "", backIcon, false, false, func() {
				closeAllRailMenus()
				a.evalDeviceWebView(activeSurf.DeviceView, `window.__kongDevice && window.__kongDevice.sendAction("back")`)
			})
			railBtn("recents", tx.DevActRecents(), "", devRecentsIcon, false, false, func() {
				closeAllRailMenus()
				a.evalDeviceWebView(activeSurf.DeviceView, `window.__kongDevice && window.__kongDevice.sendAction("recents")`)
			})
		}

		// Rotate (iOS rotates via viewer; Android opens 4-way orientation popover)
		railBtn("rotate", tx.DevActRotate(), "", devRotateIcon, activeSurf.DeviceRotateMenuOpen, false, func() {
			if !isAndroid {
				closeAllRailMenus()
				a.evalDeviceWebView(activeSurf.DeviceView, `window.__kongDevice && window.__kongDevice.sendAction("rotate")`)
				return
			}
			was := activeSurf.DeviceRotateMenuOpen
			closeAllRailMenus()
			activeSurf.DeviceRotateMenuOpen = !was
			a.invalidateAllWindows()
		})

		ui.Box(c).Width(20).Height(0.5).Margin(2, 0).Background(surf.HeaderHairline)

		// Appearance light/dark toggle
		appIcon := devMoonIcon
		appTip := tx.DevActDarkAppearance()
		nextApp := "dark"
		if isDarkDevice {
			appIcon = rdHDRIcon
			appTip = tx.DevActLightAppearance()
			nextApp = "light"
		}
		railBtn("appearance", appTip, "", appIcon, isDarkDevice, false, func() {
			closeAllRailMenus()
			a.runDeviceActionAsync(sid, target.HostID, target.DeviceID, devicesvc.ActionInput{
				Type:  "setAppearance",
				Value: nextApp,
			})
		})

		// Text size popover toggle
		railBtn("textsize", tx.DevActTextSize(), "", devTextSizeIcon, activeSurf.DeviceTextSizeMenuOpen, false, func() {
			was := activeSurf.DeviceTextSizeMenuOpen
			closeAllRailMenus()
			activeSurf.DeviceTextSizeMenuOpen = !was
			a.invalidateAllWindows()
		})

		// Tools drawer toggle
		railBtn("tools", tx.DevToolsTitle(), "", settingsIcon, activeSurf.DeviceToolsOpen, false, func() {
			closeAllRailMenus()
			activeSurf.DeviceToolsOpen = !activeSurf.DeviceToolsOpen
			if activeSurf.DeviceToolsOpen {
				a.refreshDeviceDetailAsync(sid, target.HostID, target.DeviceID, true)
			}
			a.invalidateAllWindows()
		})

		// Screenshot
		railBtn("screenshot", tx.DevActScreenshot(), "", rdCameraIcon, false, activeSurf.DeviceScreenshotBusy, func() {
			closeAllRailMenus()
			activeSurf.DeviceScreenshotBusy = true
			a.invalidateAllWindows()
			a.saveDeviceScreenshotAsync(sid, target.HostID, target.DeviceID, target.Name, func() {
				activeSurf.DeviceScreenshotBusy = false
			})
		})

		// More menu
		railBtn("more", tx.DevActMore(), "", rdMoreIcon, activeSurf.DeviceMoreMenuOpen, false, func() {
			was := activeSurf.DeviceMoreMenuOpen
			closeAllRailMenus()
			activeSurf.DeviceMoreMenuOpen = !was
			a.invalidateAllWindows()
		})

		ui.Box(c).Width(20).Height(0.5).Margin(2, 0).Background(surf.HeaderHairline)

		// 3D view (disabled while AX overlay or MJPEG fallback is active)
		view3DTip := firstNonEmptyString(phoneDisabledReason, tx.DevView3D())
		railBtn("view3d", tx.DevView3D(), view3DTip, devCube3DIcon, is3D, phoneDisabledReason != "", func() {
			closeAllRailMenus()
			activeSurf.DevicePresentation = "phone"
			a.evalDeviceWebView(activeSurf.DeviceView, `window.__kongDevice && window.__kongDevice.setPresentation("phone")`)
			a.invalidateAllWindows()
		})

		// Flat view
		railBtn("viewflat", tx.DevViewFlat(), "", rdResolutionIcon, !is3D, false, func() {
			closeAllRailMenus()
			activeSurf.DevicePresentation = "flat"
			a.evalDeviceWebView(activeSurf.DeviceView, `window.__kongDevice && window.__kongDevice.setPresentation("flat")`)
			a.invalidateAllWindows()
		})

		// Reset 3D view
		if is3D {
			railBtn("reset3d", tx.DevReset3DView(), "", imgEditResetIcon, false, false, func() {
				closeAllRailMenus()
				a.evalDeviceWebView(activeSurf.DeviceView, `window.__kongDevice && window.__kongDevice.resetView()`)
			})
		}
	})

	// Popover menus positioned to the left of the rail
	if activeSurf.DeviceRotateMenuOpen {
		orients := []struct{ val, lbl string }{
			{"portrait", tx.DevOrientPortrait()},
			{"landscape_left", tx.DevOrientLandscapeLeft()},
			{"landscape_right", tx.DevOrientLandscapeRight()},
			{"portrait_upside_down", tx.DevOrientUpsideDown()},
		}
		ui.Column(c.Key("dev-pop-rot-"+activeSurf.ID)).Absolute().Right(54).Top(44).Width(164).
			Padding(5).Gap(2).Radius(11).Background(surf.PopoverBg).Border(0.5, surf.PopoverBorder).Children(func() {
			for _, item := range orients {
				o := item
				row := ui.ButtonBase(c.Key("dev-rot-"+activeSurf.ID+"-"+o.val)).FillWidth().Height(28).
					Padding(0, 9).Radius(7).AlignItems(ui.Center).Justify(ui.Start).Label(o.lbl)
				if row.Hovered() {
					row.Background(surf.RowHover)
				}
				row.Children(func() {
					ui.Text(c, o.lbl).FontSize(12).TextColor(p.Text).SingleLine()
				})
				row.OnClick(func() {
					activeSurf.DeviceRotateMenuOpen = false
					a.runDeviceActionAsync(sid, target.HostID, target.DeviceID, devicesvc.ActionInput{
						Type:  "setOrientation",
						Value: o.val,
					})
				})
			}
		})
	}

	if activeSurf.DeviceTextSizeMenuOpen {
		curTS := "default"
		if detail != nil && detail.Settings.TextSize != "" {
			curTS = detail.Settings.TextSize
		}
		sizes := []struct{ val, lbl string }{
			{"small", tx.DevTextSizeSmall()},
			{"default", tx.DevTextSizeDefault()},
			{"large", tx.DevTextSizeLarge()},
			{"extra-large", tx.DevTextSizeExtraLarge()},
		}
		ui.Column(c.Key("dev-pop-ts-"+activeSurf.ID)).Absolute().Right(54).Top(120).Width(148).
			Padding(5).Gap(2).Radius(11).Background(surf.PopoverBg).Border(0.5, surf.PopoverBorder).Children(func() {
			for _, item := range sizes {
				sz := item
				sel := curTS == sz.val
				row := ui.ButtonBase(c.Key("dev-ts-"+activeSurf.ID+"-"+sz.val)).FillWidth().Height(28).
					Padding(0, 9).Radius(7).Gap(6).AlignItems(ui.Center).Justify(ui.Start).Label(sz.lbl)
				if sel {
					row.Background(p.AccentContainer.Alpha(0.6))
				} else if row.Hovered() {
					row.Background(surf.RowHover)
				}
				row.Children(func() {
					ui.Text(c, sz.lbl).FontSize(12).TextColor(p.Text).Grow(1).SingleLine()
					if sel {
						checkIcon.actionView(c, p.Accent)
					}
				})
				row.OnClick(func() {
					activeSurf.DeviceTextSizeMenuOpen = false
					a.runDeviceActionAsync(sid, target.HostID, target.DeviceID, devicesvc.ActionInput{
						Type:  "setTextSize",
						Value: sz.val,
					})
				})
			}
		})
	}

	if activeSurf.DeviceMoreMenuOpen {
		ui.Column(c.Key("dev-pop-more-"+activeSurf.ID)).Absolute().Right(54).Top(200).Width(196).
			Padding(5).Gap(2).Radius(11).Background(surf.PopoverBg).Border(0.5, surf.PopoverBorder).Children(func() {
			menuItem := func(key, lbl string, icon iconRef, danger bool, onClick func()) {
				fg := p.Text
				icFg := tones.Secondary
				if danger {
					fg = p.Danger
					icFg = p.Danger
				}
				row := ui.ButtonBase(c.Key("dev-more-"+activeSurf.ID+"-"+key)).FillWidth().Height(28).
					Padding(0, 9).Radius(7).Gap(7).AlignItems(ui.Center).Justify(ui.Start).Label(lbl)
				if row.Hovered() {
					row.Background(surf.RowHover)
				}
				row.Children(func() {
					icon.actionView(c, icFg).Shrink(0)
					ui.Text(c, lbl).FontSize(12).TextColor(fg).SingleLine()
				})
				row.OnClick(onClick)
			}

			if a.isDesktopPlatform() {
				menuItem("float", tx.DevFloatOverChat(), rdPiPIcon, false, func() {
					activeSurf.DeviceMoreMenuOpen = false
					a.openFloatingDevice(target, threadID, anchorID)
					// Hand off the stream cleanly to the floating mini-player without closing the simulator session.
					a.closeRightPanelSurface(rpID, rp, activeSurf.ID)
					if len(rp.surfaces) == 0 && a.layout != nil {
						a.layout.closeBlockWithReplacement(rpID, true)
					}
				})
			}
			menuItem("picker", tx.DevSwitchDevice(), backIcon, false, func() {
				activeSurf.DeviceMoreMenuOpen = false
				a.detachSurfaceDeviceView(activeSurf)
				activeSurf.DeviceTarget = nil
				activeSurf.Title = tx.RpSurfaceDevice()
				a.invalidateAllWindows()
			})
			menuItem("close-panel", tx.DevClosePanel(), closeIcon, false, func() {
				activeSurf.DeviceMoreMenuOpen = false
				a.closeDeviceSessionAsync(sid, threadID, target.HostID, target.DeviceID, false, nil)
				a.closeRightPanelSurface(rpID, rp, activeSurf.ID)
			})
			ui.Box(c).FillWidth().Height(0.5).Margin(2, 4).Background(surf.HeaderHairline)
			menuItem("poweroff", tx.DevPowerOff(), devPowerIcon, true, func() {
				activeSurf.DeviceMoreMenuOpen = false
				a.detachSurfaceDeviceView(activeSurf)
				activeSurf.DeviceTarget = nil
				activeSurf.Title = tx.RpSurfaceDevice()
				a.closeDeviceSessionAsync(sid, threadID, target.HostID, target.DeviceID, true, func() {
					a.refreshDeviceListAsync(sid, devicesvc.ListInput{})
				})
				a.invalidateAllWindows()
			})
		})
	}
}

func (a *app) detachSurfaceDeviceView(s *rightPanelSurface) {
	if s == nil {
		return
	}
	if s.DeviceView != nil && !s.DeviceView.IsDestroyed() {
		s.DeviceView.Destroy()
	}
	s.DeviceView = nil
	s.DeviceViewURL = ""
	s.DeviceViewPaused = false
	if s.DeviceViewID != "" {
		delete(a.deviceUI.viewerState, s.DeviceViewID)
		delete(a.deviceUI.viewerTargetByID, s.DeviceViewID)
		s.DeviceViewID = ""
	}
}

func (a *app) renderDeviceToolsDrawer(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, activeSurf *rightPanelSurface, sid string,
	target deviceTargetRef, detail *devicesvc.DeviceDetail, fgApp *devicesvc.ForegroundApp,
	st *serverDeviceClientState,
) {
	devKey := target.HostID + "\x00" + target.DeviceID
	isIOS := target.Platform == devicesvc.PlatformIOS
	busy := st.actionBusy[devKey]

	runAct := func(in devicesvc.ActionInput) {
		a.runDeviceActionAsync(sid, target.HostID, target.DeviceID, in)
	}

	sectionTitle := func(lbl string) {
		ui.Text(c, lbl).FontSize(11).FontWeight(600).TextColor(tones.Secondary).Margin(4, 0, 0, 0)
	}

	pillBtn := func(key, lbl string, selected, disabled bool, onClick func()) {
		bg := surf.SegmentTrackBg
		fg := p.Text
		if selected {
			bg = p.AccentContainer
			fg = p.AccentOnContainer
		}
		b := ui.ButtonBase(c.Key("dev-tool-"+activeSurf.ID+"-"+key)).Height(24).Padding(0, 8).Radius(6).
			Center().Label(lbl).Background(bg).Disabled(disabled)
		b.Children(func() {
			ui.Text(c, lbl).FontSize(11).FontWeight(500).TextColor(fg).SingleLine()
		})
		b.OnClick(onClick)
	}

	toggleRow := func(key, lbl string, val bool, onChange func(bool)) {
		v := val
		ui.Row(c.Key("dev-togrow-" + activeSurf.ID + "-" + key)).FillWidth().MinHeight(28).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, lbl).FontSize(12).TextColor(p.Text).Grow(1).SingleLine().Ellipsis("…")
			sw := settingsSwitchKeyed(c.Key("dev-tog-"+activeSurf.ID+"-"+key), &v).Label(lbl).Disabled(busy)
			sw.OnChange(func() { onChange(v) })
		})
	}

	ui.Column(c.Key("dev-tools-" + activeSurf.ID)).Width(272).FillHeight().Shrink(0).Background(p.Canvas).Children(func() {
		// Drawer header
		ui.Row(c).FillWidth().Height(34).Shrink(0).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.DevToolsTitle()).FontSize(12).FontWeight(600).TextColor(p.Text).Grow(1).SingleLine()
			if busy || st.detailLoading[devKey] {
				renderPixelOrbitSpinner(c, 12, t.Dark, p, a.agentMotionDisabled(c))
			}
			refBtn := ui.ButtonBase(c.Key("dev-tools-ref-"+activeSurf.ID)).Size(22, 22).Radius(5).Center().
				Label(tx.ExplorerRefresh()).Tooltip(tx.ExplorerRefresh())
			if refBtn.Hovered() {
				refBtn.Background(p.Hover)
			}
			refBtn.Children(func() { refreshIcon.actionView(c, tones.Secondary) })
			refBtn.OnClick(func() {
				a.refreshDeviceDetailAsync(sid, target.HostID, target.DeviceID, true)
			})
			clsBtn := ui.ButtonBase(c.Key("dev-tools-cls-"+activeSurf.ID)).Size(22, 22).Radius(5).Center().
				Label(tx.RpTabClose()).Tooltip(tx.RpTabClose())
			if clsBtn.Hovered() {
				clsBtn.Background(p.Hover)
			}
			clsBtn.Children(func() { closeIcon.actionView(c, tones.Secondary) })
			clsBtn.OnClick(func() {
				activeSurf.DeviceToolsOpen = false
				a.invalidateAllWindows()
			})
		})
		if surf.HeaderHairline.A > 0 {
			ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(surf.HeaderHairline)
		}

		ui.Scroll(c.Key("dev-tools-scroll-"+activeSurf.ID)).Grow(1).FillWidth().MinHeight(0).
			TrackScroll(&activeSurf.DeviceToolsScroll).ScrollbarAxes(false, true).Children(func() {
			ui.Column(c).FillWidth().Padding(10).Gap(10).Children(func() {
				if errMsg := st.actionErr[devKey]; errMsg != "" {
					ui.Box(c).FillWidth().Padding(7, 9).Radius(7).Background(p.DangerContainer).Children(func() {
						ui.Text(c, errMsg).FontSize(11).TextColor(p.DangerOnContainer).Selectable()
					})
				} else if detail == nil {
					ui.Row(c).FillWidth().Padding(4, 2).Gap(7).AlignItems(ui.Center).Children(func() {
						renderPixelOrbitSpinner(c, 12, t.Dark, p, a.agentMotionDisabled(c))
						ui.Text(c, tx.DevReadingSettings()).FontSize(11.5).TextColor(tones.Tertiary)
					})
				}

				// 0. Host diagnostics (when active host reports a diagnostic note)
				if hostDiag := strings.TrimSpace(st.state.HostStatuses[target.HostID].Detail); hostDiag != "" {
					sectionTitle(tx.DevSectionHostDiagnostics())
					ui.Box(c).FillWidth().Padding(9).Radius(9).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder.Alpha(0.5)).Children(func() {
						ui.Text(c, hostDiag).FontSize(11.5).TextColor(tones.Secondary).Selectable()
					})
				}

				// 1. App section
				sectionTitle(tx.DevSectionApp())
				ui.Column(c).FillWidth().Padding(9).Radius(9).Gap(7).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder.Alpha(0.5)).Children(func() {
					if fgApp != nil && fgApp.ID != "" {
						fgTitle := firstNonEmptyString(fgApp.Name, fgApp.ID)
						ui.Text(c, fgTitle).FontSize(12).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
						if fgApp.ID != fgTitle {
							ui.Text(c, fgApp.ID).Font(a.monoFontFamily()).FontSize(10.5).TextColor(tones.Tertiary).SingleLine().Ellipsis("…").Selectable()
						}
						ui.Row(c).Gap(6).Children(func() {
							pillBtn("relaunch", tx.DevRelaunchApp(), false, busy, func() {
								runAct(devicesvc.ActionInput{Type: "relaunchApp", AppID: fgApp.ID})
							})
							pillBtn("terminate", tx.DevTerminateApp(), false, busy, func() {
								runAct(devicesvc.ActionInput{Type: "terminateApp", AppID: fgApp.ID})
							})
						})
					} else {
						ui.Text(c, tx.DevNoForegroundApp()).FontSize(11.5).TextColor(tones.Tertiary)
					}

					// Open URL
					ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
						inp := ui.TextInputBase(c.Key("dev-url-in-"+activeSurf.ID), &activeSurf.DeviceURLDraft).
							Placeholder(tx.DevOpenURLPlaceholder()).PlaceholderColor(tones.Tertiary).
							Grow(1).MinWidth(0).Height(25).Padding(0, 7).Radius(6).
							FontSize(11.5).TextColor(p.Text).Background(p.Canvas).Border(0.5, surf.PopoverBorder)
						submitURL := func() {
							if u := strings.TrimSpace(activeSurf.DeviceURLDraft); u != "" {
								runAct(devicesvc.ActionInput{Type: "openUrl", URL: u})
							}
						}
						inp.OnSubmit(submitURL)
						pillBtn("open-url", tx.DevOpen(), false, busy || strings.TrimSpace(activeSurf.DeviceURLDraft) == "", submitURL)
					})

					// Launch App
					ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
						inp := ui.TextInputBase(c.Key("dev-launch-in-"+activeSurf.ID), &activeSurf.DeviceLaunchAppDraft).
							Placeholder(tx.DevAppIDPlaceholder()).PlaceholderColor(tones.Tertiary).
							Grow(1).MinWidth(0).Height(25).Padding(0, 7).Radius(6).
							FontSize(11.5).TextColor(p.Text).Background(p.Canvas).Border(0.5, surf.PopoverBorder)
						submitApp := func() {
							if id := strings.TrimSpace(activeSurf.DeviceLaunchAppDraft); id != "" {
								runAct(devicesvc.ActionInput{Type: "launchApp", AppID: id})
							}
						}
						inp.OnSubmit(submitApp)
						pillBtn("launch-app", tx.DevLaunchApp(), false, busy || strings.TrimSpace(activeSurf.DeviceLaunchAppDraft) == "", submitApp)
					})
				})

				// 2. Simulator / Emulator Settings
				if isIOS {
					sectionTitle(tx.DevSectionSimulator())
				} else {
					sectionTitle(tx.DevSectionEmulator())
				}
				ui.Column(c).FillWidth().Padding(9).Radius(9).Gap(8).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder.Alpha(0.5)).Children(func() {
					curApp := ""
					curTS := "default"
					curLG := ""
					curCF := "none"
					var s devicesvc.DeviceSettings
					if detail != nil {
						s = detail.Settings
						curApp = s.Appearance
						if s.TextSize != "" {
							curTS = s.TextSize
						}
						curLG = s.LiquidGlass
						if s.ColorFilter != "" {
							curCF = s.ColorFilter
						}
					}

					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tx.DevAppearanceLabel()).FontSize(11.5).TextColor(tones.Secondary).Grow(1)
						pillBtn("app-light", tx.SchemeLight(), curApp == "light", busy, func() {
							runAct(devicesvc.ActionInput{Type: "setAppearance", Value: "light"})
						})
						pillBtn("app-dark", tx.SchemeDark(), curApp == "dark", busy, func() {
							runAct(devicesvc.ActionInput{Type: "setAppearance", Value: "dark"})
						})
					})

					ui.Column(c).FillWidth().Gap(4).Children(func() {
						ui.Text(c, tx.DevActTextSize()).FontSize(11.5).TextColor(tones.Secondary)
						ui.Row(c).FillWidth().Gap(4).Wrap().Children(func() {
							for _, ts := range []struct{ v, l string }{
								{"small", tx.DevTextSizeSmall()},
								{"default", tx.DevTextSizeDefault()},
								{"large", tx.DevTextSizeLarge()},
								{"extra-large", tx.DevTextSizeExtraLarge()},
							} {
								item := ts
								pillBtn("ts-"+item.v, item.l, curTS == item.v, busy, func() {
									runAct(devicesvc.ActionInput{Type: "setTextSize", Value: item.v})
								})
							}
						})
					})

					if isIOS {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, tx.DevLiquidGlassLabel()).FontSize(11.5).TextColor(tones.Secondary).Grow(1)
							pillBtn("lg-clear", tx.DevLiquidGlassClear(), curLG == "clear", busy, func() {
								runAct(devicesvc.ActionInput{Type: "setLiquidGlass", Value: "clear"})
							})
							pillBtn("lg-tinted", tx.DevLiquidGlassTinted(), curLG == "tinted", busy, func() {
								runAct(devicesvc.ActionInput{Type: "setLiquidGlass", Value: "tinted"})
							})
						})

						ui.Column(c).FillWidth().Gap(4).Children(func() {
							ui.Text(c, tx.DevColorFilterLabel()).FontSize(11.5).TextColor(tones.Secondary)
							ui.Row(c).FillWidth().Gap(4).Wrap().Children(func() {
								for _, cf := range []struct{ v, l string }{
									{"none", tx.DevColorFilterNone()},
									{"grayscale", tx.DevColorFilterGrayscale()},
									{"red-green", tx.DevColorFilterRedGreen()},
									{"green-red", tx.DevColorFilterGreenRed()},
									{"blue-yellow", tx.DevColorFilterBlueYellow()},
								} {
									item := cf
									pillBtn("cf-"+item.v, item.l, curCF == item.v, busy, func() {
										runAct(devicesvc.ActionInput{Type: "setColorFilter", Value: item.v})
									})
								}
							})
						})

						toggleRow("reduce-motion", tx.DevOptReduceMotion(), boolPtrVal(s.ReduceMotion), func(v bool) {
							runAct(devicesvc.ActionInput{Type: "setToggle", Setting: "reduceMotion", BoolValue: &v})
						})
						toggleRow("inc-contrast", tx.DevOptIncreaseContrast(), boolPtrVal(s.IncreaseContrast), func(v bool) {
							runAct(devicesvc.ActionInput{Type: "setToggle", Setting: "increaseContrast", BoolValue: &v})
						})
						toggleRow("red-transp", tx.DevOptReduceTransparency(), boolPtrVal(s.ReduceTransparency), func(v bool) {
							runAct(devicesvc.ActionInput{Type: "setToggle", Setting: "reduceTransparency", BoolValue: &v})
						})
						toggleRow("show-borders", tx.DevOptShowBorders(), boolPtrVal(s.ShowBorders), func(v bool) {
							runAct(devicesvc.ActionInput{Type: "setToggle", Setting: "showBorders", BoolValue: &v})
						})
						toggleRow("voiceover", tx.DevOptVoiceOver(), boolPtrVal(s.VoiceOver), func(v bool) {
							runAct(devicesvc.ActionInput{Type: "setToggle", Setting: "voiceOver", BoolValue: &v})
						})
					} else {
						ui.Column(c).FillWidth().Gap(4).Children(func() {
							ui.Text(c, tx.DevOrientationLabel()).FontSize(11.5).TextColor(tones.Secondary)
							ui.Row(c).FillWidth().Gap(4).Wrap().Children(func() {
								for _, orient := range []struct{ v, l string }{
									{"portrait", tx.DevOrientPortrait()},
									{"landscape_left", tx.DevOrientLandscapeLeft()},
									{"portrait_upside_down", tx.DevOrientUpsideDown()},
									{"landscape_right", tx.DevOrientLandscapeRight()},
								} {
									item := orient
									pillBtn("orient-"+item.v, item.l, false, busy, func() {
										runAct(devicesvc.ActionInput{Type: "setOrientation", Value: item.v})
									})
								}
							})
						})

						toggleRow("reduce-motion", tx.DevOptReduceMotion(), boolPtrVal(s.ReduceMotion), func(v bool) {
							runAct(devicesvc.ActionInput{Type: "setToggle", Setting: "reduceMotion", BoolValue: &v})
						})
						netOn := true
						if s.NetworkEnabled != nil {
							netOn = *s.NetworkEnabled
						}
						toggleRow("network", tx.DevOptNetwork(), netOn, func(v bool) {
							runAct(devicesvc.ActionInput{Type: "setToggle", Setting: "networkEnabled", BoolValue: &v})
						})
					}
				})

				// 3. Accessibility Overlay
				sectionTitle(tx.DevSectionAccessibility())
				ui.Column(c).FillWidth().Padding(9).Radius(9).Gap(6).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder.Alpha(0.5)).Children(func() {
					axVal := activeSurf.DeviceAxOverlay
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tx.DevAxOverlayLabel()).FontSize(12).TextColor(p.Text).Grow(1)
						sw := settingsSwitchKeyed(c.Key("dev-ax-sw-"+activeSurf.ID), &axVal).Label(tx.DevAxOverlayLabel())
						sw.OnChange(func() {
							activeSurf.DeviceAxOverlay = axVal
							a.evalDeviceWebView(activeSurf.DeviceView, fmt.Sprintf("window.__kongDevice && window.__kongDevice.setAxOverlay(%v)", axVal))
							a.invalidateAllWindows()
						})
					})
				})

				// 4. Location
				sectionTitle(tx.DevSectionLocation())
				ui.Column(c).FillWidth().Padding(9).Radius(9).Gap(7).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder.Alpha(0.5)).Children(func() {
					presets := []struct {
						key      string
						label    string
						lat, lng float64
					}{
						{"sf", "SF", 37.7749, -122.4194},
						{"nyc", "NYC", 40.7128, -74.0060},
						{"lon", "London", 51.5074, -0.1278},
						{"sto", "Stockholm", 59.3293, 18.0686},
						{"tyo", "Tokyo", 35.6762, 139.6503},
					}
					ui.Row(c).FillWidth().Gap(4).Wrap().Children(func() {
						for _, pr := range presets {
							item := pr
							pillBtn("loc-"+item.key, item.label, false, busy, func() {
								activeSurf.DeviceLatDraft = strconv.FormatFloat(item.lat, 'f', 4, 64)
								activeSurf.DeviceLngDraft = strconv.FormatFloat(item.lng, 'f', 4, 64)
								runAct(devicesvc.ActionInput{Type: "setLocation", Latitude: item.lat, Longitude: item.lng})
							})
						}
					})
					ui.Row(c).FillWidth().Gap(5).Children(func() {
						ui.TextInputBase(c.Key("dev-lat-in-"+activeSurf.ID), &activeSurf.DeviceLatDraft).
							Placeholder("Lat").PlaceholderColor(tones.Tertiary).
							Grow(1).MinWidth(0).Height(25).Padding(0, 7).Radius(6).
							FontSize(11.5).TextColor(p.Text).Background(p.Canvas).Border(0.5, surf.PopoverBorder)
						ui.TextInputBase(c.Key("dev-lng-in-"+activeSurf.ID), &activeSurf.DeviceLngDraft).
							Placeholder("Lng").PlaceholderColor(tones.Tertiary).
							Grow(1).MinWidth(0).Height(25).Padding(0, 7).Radius(6).
							FontSize(11.5).TextColor(p.Text).Background(p.Canvas).Border(0.5, surf.PopoverBorder)
					})
					parsedLat, errLat := strconv.ParseFloat(strings.TrimSpace(activeSurf.DeviceLatDraft), 64)
					parsedLng, errLng := strconv.ParseFloat(strings.TrimSpace(activeSurf.DeviceLngDraft), 64)
					validLoc := errLat == nil && errLng == nil && parsedLat >= -90 && parsedLat <= 90 && parsedLng >= -180 && parsedLng <= 180
					ui.Row(c).FillWidth().Gap(6).Children(func() {
						pillBtn("loc-set", tx.DevSetLocation(), false, busy || !validLoc, func() {
							if validLoc {
								runAct(devicesvc.ActionInput{Type: "setLocation", Latitude: parsedLat, Longitude: parsedLng})
							}
						})
						if isIOS {
							pillBtn("loc-clear", tx.DevClearLocation(), false, busy, func() {
								activeSurf.DeviceLatDraft = ""
								activeSurf.DeviceLngDraft = ""
								runAct(devicesvc.ActionInput{Type: "clearLocation"})
							})
						}
					})
				})

				// 5. Permissions
				sectionTitle(tx.DevSectionPermissions())
				ui.Column(c).FillWidth().Padding(9).Radius(9).Gap(7).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder.Alpha(0.5)).Children(func() {
					if activeSurf.DevicePermAppDraft == "" && fgApp != nil && fgApp.ID != "" {
						activeSurf.DevicePermAppDraft = fgApp.ID
					}
					type permOpt struct{ val, lbl string }
					var perms []permOpt
					if isIOS {
						perms = []permOpt{
							{"camera", tx.DevPermCamera()},
							{"microphone", tx.DevPermMicrophone()},
							{"photos", tx.DevPermPhotos()},
							{"contacts", tx.DevPermContacts()},
							{"calendar", tx.DevPermCalendar()},
							{"reminders", tx.DevPermReminders()},
							{"location", tx.DevPermLocation()},
							{"notifications", tx.DevPermNotifications()},
							{"motion", tx.DevPermMotion()},
							{"media-library", tx.DevPermMediaLibrary()},
							{"faceid", tx.DevPermFaceID()},
						}
					} else {
						perms = []permOpt{
							{"camera", tx.DevPermCamera()},
							{"microphone", tx.DevPermMicrophone()},
							{"photos", tx.DevPermPhotos()},
							{"contacts", tx.DevPermContacts()},
							{"calendar", tx.DevPermCalendar()},
							{"location", tx.DevPermLocation()},
							{"notifications", tx.DevPermNotifications()},
							{"motion", tx.DevPermPhysicalActivity()},
						}
					}
					validPerm := false
					for _, po := range perms {
						if po.val == activeSurf.DevicePermSelected {
							validPerm = true
							break
						}
					}
					if !validPerm {
						activeSurf.DevicePermSelected = "camera"
					}
					ui.TextInputBase(c.Key("dev-perm-app-"+activeSurf.ID), &activeSurf.DevicePermAppDraft).
						Placeholder(tx.DevAppIDPlaceholder()).PlaceholderColor(tones.Tertiary).
						FillWidth().Height(25).Padding(0, 7).Radius(6).
						FontSize(11.5).TextColor(p.Text).Background(p.Canvas).Border(0.5, surf.PopoverBorder)

					ui.Row(c).FillWidth().Gap(4).Wrap().Children(func() {
						for _, perm := range perms {
							pm := perm
							pillBtn("pm-"+pm.val, pm.lbl, activeSurf.DevicePermSelected == pm.val, false, func() {
								activeSurf.DevicePermSelected = pm.val
								a.invalidateAllWindows()
							})
						}
					})
					appID := strings.TrimSpace(activeSurf.DevicePermAppDraft)
					ui.Row(c).FillWidth().Gap(5).Children(func() {
						pillBtn("pm-grant", tx.DevPermGrant(), false, busy || appID == "", func() {
							runAct(devicesvc.ActionInput{Type: "setPermission", AppID: appID, Permission: activeSurf.DevicePermSelected, Decision: "grant"})
						})
						pillBtn("pm-revoke", tx.DevPermRevoke(), false, busy || appID == "", func() {
							runAct(devicesvc.ActionInput{Type: "setPermission", AppID: appID, Permission: activeSurf.DevicePermSelected, Decision: "revoke"})
						})
						if isIOS {
							pillBtn("pm-reset", tx.DevPermReset(), false, busy || appID == "", func() {
								runAct(devicesvc.ActionInput{Type: "setPermission", AppID: appID, Permission: activeSurf.DevicePermSelected, Decision: "reset"})
							})
						}
					})
				})

				// 6. Push Notification (iOS only)
				if isIOS {
					sectionTitle(tx.DevSectionPush())
					ui.Column(c).FillWidth().Padding(9).Radius(9).Gap(7).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder.Alpha(0.5)).Children(func() {
						hasFgApp := fgApp != nil && strings.TrimSpace(fgApp.ID) != ""
						ui.TextInputBase(c.Key("dev-push-in-"+activeSurf.ID), &activeSurf.DevicePushDraft).
							Placeholder(tx.DevPushPlaceholder()).PlaceholderColor(tones.Tertiary).
							FillWidth().Height(25).Padding(0, 7).Radius(6).
							FontSize(11.5).TextColor(p.Text).Background(p.Canvas).Border(0.5, surf.PopoverBorder)
						pillBtn("push-send", tx.DevSendPush(), false, busy || !hasFgApp || strings.TrimSpace(activeSurf.DevicePushDraft) == "", func() {
							if !hasFgApp {
								return
							}
							alert := strings.TrimSpace(activeSurf.DevicePushDraft)
							runAct(devicesvc.ActionInput{
								Type:  "sendPush",
								AppID: strings.TrimSpace(fgApp.ID),
								Payload: map[string]any{
									"aps": map[string]any{"alert": alert, "sound": "default"},
								},
							})
						})
						if !hasFgApp {
							ui.Text(c, tx.DevPushOpenAppFirst()).FontSize(11).TextColor(tones.Tertiary)
						}
					})

					// 7. Collapsible Event Log (iOS)
					evBtn := ui.ButtonBase(c.Key("dev-evlog-tog-"+activeSurf.ID)).FillWidth().Height(26).Padding(0, 4).
						Gap(5).AlignItems(ui.Center).Justify(ui.Start).Label(tx.DevSectionEventLog())
					evBtn.Children(func() {
						if activeSurf.DeviceEventLogOpen {
							wsChevronDownIcon.actionView(c, tones.Secondary)
						} else {
							wsChevronRightIcon.actionView(c, tones.Secondary)
						}
						ui.Text(c, tx.DevSectionEventLog()).FontSize(11).FontWeight(600).TextColor(tones.Secondary)
					})
					evBtn.OnClick(func() {
						activeSurf.DeviceEventLogOpen = !activeSurf.DeviceEventLogOpen
						a.evalDeviceWebView(activeSurf.DeviceView, fmt.Sprintf("window.__kongDevice && window.__kongDevice.setEventLogOpen(%v)", activeSurf.DeviceEventLogOpen))
						a.invalidateAllWindows()
					})

					if activeSurf.DeviceEventLogOpen {
						logs := st.eventLogs[devKey]
						ui.Column(c).FillWidth().Padding(8).Radius(8).Gap(4).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder.Alpha(0.5)).Children(func() {
							if len(logs) == 0 {
								ui.Text(c, tx.DevEventLogEmpty()).FontSize(11).TextColor(tones.Tertiary)
							} else {
								start := 0
								if len(logs) > 25 {
									start = len(logs) - 25
								}
								for i := len(logs) - 1; i >= start; i-- {
									entry := logs[i]
									line := entry.Kind
									if entry.Summary != "" {
										line += " · " + entry.Summary
									}
									ui.Text(c, line).Font(a.monoFontFamily()).FontSize(10.5).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
								}
							}
						})
					}
				}
			})
		})
	})
}

func boolPtrVal(b *bool) bool {
	return b != nil && *b
}

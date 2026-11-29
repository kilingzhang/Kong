package main

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"sort"
	"strings"
)

type rightPanelDeviceSurfaceCtx struct {
	theme      *ui.Theme
	palette    kit.Palette
	tones      agentTones
	surfaces   kit.AgentSurfaceSpec
	tx         locales.Messages
	rpID       string
	pane       *rightPanelPane
	activeSurf *rightPanelSurface
	ownerChat  *UIBlock
	serverID   string
}

type devicePanelArgs struct {
	t          *ui.Theme
	p          kit.Palette
	tones      agentTones
	surf       kit.AgentSurfaceSpec
	tx         locales.Messages
	rpID       string
	rp         *rightPanelPane
	activeSurf *rightPanelSurface
	ownerChat  *UIBlock
	sid        string
	surfID     string
	threadID   string
	target     deviceTargetRef
	detail     *kongproto.DeviceDetail
	fgApp      *kongproto.ForegroundApp
	st         *serverDeviceClientState
	key        string
	title      string
	available  bool
	reason     string
	hubEnabled bool
	hubReady   bool
	hubBusy    bool
}

func (a *app) renderRightPanelDeviceSurface(c *ui.Context, dc rightPanelDeviceSurfaceCtx) {
	t, p, tones, surf, tx := dc.theme, dc.palette, dc.tones, dc.surfaces, dc.tx
	rpID, rp, activeSurf, ownerChat, serverID := dc.rpID, dc.pane, dc.activeSurf, dc.ownerChat, dc.serverID
	_, _ = surf, rpID
	sid := normalizeServerID(serverID)
	threadID := ""
	if ownerChat != nil {
		threadID = strings.TrimSpace(ownerChat.SessionID)
	}
	a.ensureDeviceStateLoaded(sid, false)
	st := a.ensureDeviceUIState(sid)

	if !st.loaded && st.loading {
		ui.Column(c.Key("dev-loading-" + activeSurf.ID)).Fill().Center().Gap(10).Padding(24).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 18, t.Dark, p, a.agentMotionDisabled(c))
			ui.Text(c, tx.DevFindingDevices()).FontSize(12.5).TextColor(tones.Secondary)
		})
		return
	}

	if !st.loaded && st.loadErr != "" {
		ui.Column(c.Key("dev-loaderr-" + activeSurf.ID)).Fill().Center().Gap(10).Padding(24).Children(func() {
			kit.StatusErrorIcon.StandardView(c, p.Danger)
			ui.Text(c, st.loadErr).FontSize(12).TextColor(p.Danger).TextAlign(ui.Center).Selectable()
			retryBtn := kit.SettingsPrimaryButton(c, "dev-load-retry-"+activeSurf.ID, p, tx.DevRetry())
			retryBtn.OnClick(func() {
				a.ensureDeviceStateLoaded(sid, true)
			})
		})
		return
	}

	if !st.loaded && !a.hasControlBackendFor(sid) {
		ui.Column(c.Key("dev-noserver-" + activeSurf.ID)).Fill().Center().Gap(10).Padding(24).Children(func() {
			kit.RpDeviceIcon.StandardView(c, tones.Tertiary)
			ui.Text(c, tx.DevServerUnavailable()).FontSize(12.5).TextColor(tones.Secondary).TextAlign(ui.Center)
		})
		return
	}

	args := devicePanelArgs{
		t: t, p: p, tones: tones, surf: surf, tx: tx,
		rpID: rpID, rp: rp, activeSurf: activeSurf, ownerChat: ownerChat,
		sid: sid, surfID: activeSurf.ID, threadID: threadID, st: st,
	}
	if st.loaded && (!st.state.OnboardingCompleted || st.state.HostStatus == kongproto.HostStatusDisabled) {
		a.renderDeviceSetupWizard(c, args)
		return
	}

	if activeSurf.devView.DeviceTarget != nil {
		a.renderDeviceWorkspace(c, args)
		return
	}

	a.renderDevicePicker(c, args)
}

func (a *app) renderDeviceWizardStep0(c *ui.Context, args devicePanelArgs) {
	t, p, tones, surf, tx, activeSurf, sid, st := args.t, args.p, args.tones, args.surf, args.tx, args.activeSurf, args.sid, args.st
	ui.Text(c, tx.DevSetupHubTitle()).FontSize(14).FontWeight(600).TextColor(p.Text)
	ui.Text(c, tx.DevSetupHubDesc()).FontSize(12).TextColor(tones.Secondary)

	ui.Box(c).FillWidth().Height(0.5).Background(surf.HeaderHairline)

	swVal := args.hubEnabled
	ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, tx.DevHubEnableLabel()).FontSize(13).FontWeight(500).TextColor(p.Text)
			ui.Text(c, tx.DevHubEnableDesc()).FontSize(11.5).TextColor(tones.Tertiary)
		})
		sw := kit.SettingsSwitchKeyed(c.Key("dev-wiz-hub-sw-"+activeSurf.ID), &swVal).
			Label(tx.DevHubEnableLabel()).Disabled(st.pendingOp == "hub")
		sw.OnChange(func() {
			v := swVal
			a.configureDeviceAsync(sid, "hub", kongproto.ConfigureInput{Enabled: &v}, nil)
		})
	})

	a.renderDeviceWizardHubStatus(c, args)

	localPlatformsUnavailable := false
	for _, h := range st.state.Hosts {
		if h.Kind != kongproto.HostKindLocal {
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
	if args.hubEnabled && localPlatformsUnavailable {
		ui.Box(c).FillWidth().Height(0.5).Background(surf.HeaderHairline)
		ui.Text(c, tx.DevSetupSimulatorsTitle()).FontSize(13).FontWeight(600).TextColor(p.Text)
		iosAvail, iosReason := aggregatePlatformAvailability(st.state.Hosts, kongproto.PlatformIOS)
		andAvail, andReason := aggregatePlatformAvailability(st.state.Hosts, kongproto.PlatformAndroid)
		a.renderDevicePlatformCard(c, devicePanelArgs{p: p, tones: tones, surf: surf, tx: tx, key: "step0-ios", title: tx.DevGroupIOS(), available: iosAvail, reason: iosReason})
		a.renderDevicePlatformCard(c, devicePanelArgs{p: p, tones: tones, surf: surf, tx: tx, key: "step0-android", title: tx.DevGroupAndroid(), available: andAvail, reason: andReason})
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			chkBtn := kit.SettingsButton(c, "dev-wiz-recheck-step0-"+activeSurf.ID, p, tx.DevCheckAgain()).
				Disabled(st.pendingOp == "list")
			chkBtn.OnClick(func() {
				a.refreshDeviceListAsync(sid, kongproto.ListInput{})
			})
			if st.pendingOp == "list" {
				kit.RenderPixelOrbitSpinner(c, 13, t.Dark, p, a.agentMotionDisabled(c))
			}
		})
	}
}

func (a *app) renderDeviceWizardStep1(c *ui.Context, args devicePanelArgs) {
	t, p, tones, surf, tx, activeSurf, sid, st := args.t, args.p, args.tones, args.surf, args.tx, args.activeSurf, args.sid, args.st
	ui.Text(c, tx.DevSetupSimulatorsTitle()).FontSize(14).FontWeight(600).TextColor(p.Text)
	ui.Text(c, tx.DevSetupSimulatorsDesc()).FontSize(12).TextColor(tones.Secondary)

	iosAvail, iosReason := aggregatePlatformAvailability(st.state.Hosts, kongproto.PlatformIOS)
	andAvail, andReason := aggregatePlatformAvailability(st.state.Hosts, kongproto.PlatformAndroid)

	a.renderDevicePlatformCard(c, devicePanelArgs{p: p, tones: tones, surf: surf, tx: tx, key: "ios", title: tx.DevGroupIOS(), available: iosAvail, reason: iosReason})
	a.renderDevicePlatformCard(c, devicePanelArgs{p: p, tones: tones, surf: surf, tx: tx, key: "android", title: tx.DevGroupAndroid(), available: andAvail, reason: andReason})

	if !iosAvail && !andAvail {
		ui.Text(c, tx.DevNoLocalPlatformHint()).FontSize(11.5).TextColor(tones.Tertiary)
	}

	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		chkBtn := kit.SettingsButton(c, "dev-wiz-recheck-"+activeSurf.ID, p, tx.DevCheckAgain()).
			Disabled(st.pendingOp == "list")
		chkBtn.OnClick(func() {
			a.refreshDeviceListAsync(sid, kongproto.ListInput{})
		})
		if st.pendingOp == "list" {
			kit.RenderPixelOrbitSpinner(c, 13, t.Dark, p, a.agentMotionDisabled(c))
		}
	})
}

func (a *app) renderDeviceWizardStep2(c *ui.Context, args devicePanelArgs) {
	t, p, tones, surf, tx, activeSurf, sid, st := args.t, args.p, args.tones, args.surf, args.tx, args.activeSurf, args.sid, args.st
	ui.Text(c, tx.DevSetupAgentTitle()).FontSize(14).FontWeight(600).TextColor(p.Text)
	ui.Text(c, tx.DevSetupAgentDesc()).FontSize(12).TextColor(tones.Secondary)

	ui.Box(c).FillWidth().Height(0.5).Background(surf.HeaderHairline)

	agVal := st.state.AgentAccessEnabled
	ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, tx.DevAgentAccessLabel()).FontSize(13).FontWeight(500).TextColor(p.Text)
			ui.Text(c, tx.DevAgentAccessDesc()).FontSize(11.5).TextColor(tones.Tertiary)
		})
		sw := kit.SettingsSwitchKeyed(c.Key("dev-wiz-agent-sw-"+activeSurf.ID), &agVal).
			Label(tx.DevAgentAccessLabel()).Disabled(st.pendingOp == "agent" || !args.hubEnabled)
		sw.OnChange(func() {
			v := agVal
			a.configureDeviceAsync(sid, "agent", kongproto.ConfigureInput{AgentAccessEnabled: &v}, nil)
		})
	})

	if st.pendingOp == "agent" {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 13, t.Dark, p, a.agentMotionDisabled(c))
			ui.Text(c, tx.DevAgentInstalling()).FontSize(12).TextColor(tones.Secondary)
		})
	} else if st.state.AgentAccessEnabled {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			kit.StatusDoneIcon.StandardView(c, p.Success)
			ui.Text(c, tx.DevAgentReady()).FontSize(12).TextColor(p.Success)
		})
	}
}

func (a *app) renderDeviceSetupWizard(c *ui.Context, args devicePanelArgs) {
	p, tones, surf, tx, activeSurf, sid, st := args.p, args.tones, args.surf, args.tx, args.activeSurf, args.sid, args.st
	if st.wizardStep < 0 || st.wizardStep > 2 {
		st.wizardStep = 0
	}
	hubEnabled := st.state.HostStatus != kongproto.HostStatusDisabled
	hubReady, hubBusy := deviceHubReadiness(st.state)
	args.hubEnabled, args.hubReady, args.hubBusy = hubEnabled, hubReady, hubBusy
	stepLabels := []string{tx.DevStepHub(), tx.DevStepSimulators(), tx.DevStepAgent()}

	ui.Scroll(c.Key("dev-wizard-scroll-"+activeSurf.ID)).Fill().TrackScroll(&activeSurf.devMenus.DevicePickerScroll).ScrollbarAxes(false, true).Children(func() {
		ui.Column(c).FillWidth().Padding(20, 18).Gap(16).AlignItems(ui.Center).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(460).Gap(14).Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					kit.RpDeviceIcon.StandardView(c, p.Accent).Shrink(0)
					ui.Text(c, tx.DevSetupTitle()).FontSize(15).FontWeight(600).TextColor(p.Text).Grow(1)
				})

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

				a.renderDeviceHostUpdatesBanner(c, args)

				ui.Column(c).FillWidth().Radius(13).Padding(16).Gap(12).
					Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder).Children(func() {
					switch st.wizardStep {
					case 0:
						a.renderDeviceWizardStep0(c, args)
					case 1:
						a.renderDeviceWizardStep1(c, args)
					case 2:
						a.renderDeviceWizardStep2(c, args)
					}

					if st.opErr != "" {
						ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(p.DangerContainer).Children(func() {
							ui.Text(c, st.opErr).FontSize(11.5).TextColor(p.DangerOnContainer).Selectable()
						})
					}
				})

				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					if st.wizardStep > 0 {
						backBtn := kit.SettingsButton(c, "dev-wiz-back-"+activeSurf.ID, p, tx.DevBack())
						backBtn.OnClick(func() {
							st.wizardStep--
							a.invalidateAllWindows()
						})
					}
					ui.Box(c).Grow(1)
					if st.wizardStep < 2 {
						nextDisabled := st.wizardStep == 0 && (!hubReady || hubBusy || st.pendingOp == "hub")
						nextBtn := kit.SettingsPrimaryButton(c, "dev-wiz-next-"+activeSurf.ID, p, tx.DevContinue()).Disabled(nextDisabled)
						nextBtn.OnClick(func() {
							st.wizardStep++
							if st.wizardStep == 1 {
								a.refreshDeviceListAsync(sid, kongproto.ListInput{})
							}
							a.invalidateAllWindows()
						})
					} else {
						doneBtn := kit.SettingsPrimaryButton(c, "dev-wiz-done-"+activeSurf.ID, p, tx.DevFinish()).
							Disabled(st.pendingOp == "complete" || st.pendingOp == "agent" || !hubEnabled)
						doneBtn.OnClick(func() {
							done := true
							a.configureDeviceAsync(sid, "complete", kongproto.ConfigureInput{OnboardingCompleted: &done}, func(ok bool) {
								if ok {
									a.refreshDeviceListAsync(sid, kongproto.ListInput{})
								}
							})
						})
					}
				})
			})
		})
	})
}

func (a *app) renderDeviceWizardHubStatus(c *ui.Context, args devicePanelArgs) {
	t, p, tones, surf, tx, surfID, sid, st := args.t, args.p, args.tones, args.surf, args.tx, args.surfID, args.sid, args.st
	if !args.hubEnabled {
		return
	}
	if args.hubBusy || st.pendingOp == "hub" {
		detail := strings.TrimSpace(st.state.HostStatusDetail)
		if detail == "" {
			if st.state.HostStatus == kongproto.HostStatusInstalling {
				detail = tx.DevStatusInstalling()
			} else {
				detail = tx.DevStatusStarting()
			}
		}
		ui.Row(c).FillWidth().Padding(8, 10).Radius(8).Gap(8).AlignItems(ui.Center).Background(surf.SegmentTrackBg).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 13, t.Dark, p, a.agentMotionDisabled(c))
			ui.Text(c, detail).FontSize(12).TextColor(tones.Secondary).Grow(1)
		})
		return
	}
	if args.hubReady {
		ui.Row(c).FillWidth().Padding(8, 10).Radius(8).Gap(8).AlignItems(ui.Center).Background(p.SuccessContainer.Alpha(0.55)).Children(func() {
			kit.StatusDoneIcon.StandardView(c, p.SuccessOnContainer).Shrink(0)
			ui.Text(c, tx.DevStatusReady()).FontSize(12).FontWeight(500).TextColor(p.SuccessOnContainer)
		})
		return
	}
	if st.state.HostStatus == kongproto.HostStatusFailed {
		ui.Column(c).FillWidth().Padding(10).Radius(8).Gap(8).Background(p.DangerContainer).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				kit.StatusErrorIcon.StandardView(c, p.DangerOnContainer).Shrink(0)
				ui.Text(c, tx.DevStatusFailed()).FontSize(12).FontWeight(600).TextColor(p.DangerOnContainer)
			})
			if strings.TrimSpace(st.state.HostStatusDetail) != "" {
				ui.Text(c, st.state.HostStatusDetail).FontSize(11.5).TextColor(p.DangerOnContainer).Selectable()
			}
			retryBtn := kit.SettingsButton(c, "dev-wiz-hub-retry-"+surfID, p, tx.DevRetry())
			retryBtn.OnClick(func() {
				a.refreshDeviceListAsync(sid, kongproto.ListInput{RetryHostID: kongproto.LocalHostID})
			})
		})
	}
}

func (a *app) renderDeviceHostUpdatesBanner(c *ui.Context, args devicePanelArgs) {
	t, p, tones, surf, tx, surfID, sid, st := args.t, args.p, args.tones, args.surf, args.tx, args.surfID, args.sid, args.st
	if st.state.HostStatus == kongproto.HostStatusDisabled {
		return
	}
	for _, h := range st.state.Hosts {
		hs, ok := st.state.HostStatuses[h.ID]
		if !ok {
			continue
		}
		if hs.Status != kongproto.HostStatusInstalling && hs.Status != kongproto.HostStatusStarting && hs.Status != kongproto.HostStatusFailed {
			continue
		}
		hostID := h.ID
		hostLbl := strings.TrimSpace(h.Label)
		if hostID == kongproto.LocalHostID || hostLbl == "" {
			hostLbl = tx.DevHostLocal()
		}
		failed := hs.Status == kongproto.HostStatusFailed
		detail := strings.TrimSpace(hs.Detail)
		if detail == "" {
			switch hs.Status {
			case kongproto.HostStatusInstalling:
				detail = tx.DevHostToolsInstalling()
			case kongproto.HostStatusStarting:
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
				kit.StatusErrorIcon.StandardView(c, p.DangerOnContainer).Shrink(0)
			} else {
				kit.RenderPixelOrbitSpinner(c, 13, t.Dark, p, a.agentMotionDisabled(c))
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
				retBtn := kit.SettingsButton(c, "dev-hostupd-retry-"+surfID+"-"+hostID, p, lbl).
					Disabled(st.pendingOp == "list")
				retBtn.OnClick(func() {
					a.refreshDeviceListAsync(sid, kongproto.ListInput{RetryHostID: hostID})
				})
			}
		})
	}
}

func (a *app) renderDevicePlatformCard(c *ui.Context, args devicePanelArgs) {
	p, tones, surf, tx, key, title, available, reason :=
		args.p, args.tones, args.surf, args.tx, args.key, args.title, args.available, args.reason
	ui.Column(c.Key("dev-plat-"+key)).FillWidth().Padding(10, 12).Radius(9).Gap(4).
		Background(surf.SegmentTrackBg.Alpha(0.55)).Border(0.5, surf.PopoverBorder.Alpha(0.6)).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			kit.RpDeviceIcon.StandardView(c, func() ui.Color {
				if available {
					return p.Success
				}
				return tones.Tertiary
			}()).Shrink(0)
			ui.Text(c, title).FontSize(12.5).FontWeight(600).TextColor(p.Text).Grow(1)
			if available {
				kit.AgentReqPillBadge(c, p.SuccessContainer, ui.Color{}, p.SuccessOnContainer, tx.DevPlatformReady(), false)
			} else {
				kit.AgentReqPillBadge(c, surf.SegmentTrackBg, ui.Color{}, tones.Tertiary, tx.DevPlatformUnavailable(), false)
			}
		})
		if !available && strings.TrimSpace(reason) != "" {
			ui.Text(c, reason).FontSize(11.5).TextColor(tones.Secondary).Selectable()
		}
	})
}

func aggregatePlatformAvailability(hosts []kongproto.HostSummary, platform kongproto.Platform) (bool, string) {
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

func (a *app) renderDevicePickerWarnings(c *ui.Context, args devicePanelArgs, hostLabelByID map[string]string) {
	t, p, tx, activeSurf, sid, st := args.t, args.p, args.tx, args.activeSurf, args.sid, args.st
	for _, h := range st.state.Hosts {
		hs := st.state.HostStatuses[h.ID]
		inc := deviceIncompletePlatforms(hs)
		if len(inc) == 0 || st.dismissedWarn[h.ID] == hs.Detail {
			continue
		}
		hostID := h.ID
		hostLbl := hostLabelByID[h.ID]
		detail := hs.Detail
		var names []string
		for _, pl := range inc {
			if pl == kongproto.PlatformIOS {
				names = append(names, "iOS")
			} else {
				names = append(names, "Android")
			}
		}
		ui.Column(c.Key("dev-warn-"+hostID)).FillWidth().Padding(10).Radius(9).Gap(6).
			Background(p.WarningContainer).Border(0.5, p.Warning.Alpha(0.35)).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				kit.StatusErrorIcon.StandardView(c, p.WarningOnContainer).Shrink(0)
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
					a.refreshDeviceListAsync(sid, kongproto.ListInput{RetryHostID: hostID})
				})
				disBtn := ui.ButtonBase(c.Key("dev-warn-dismiss-"+hostID)).Size(20, 20).Radius(5).Center().
					Label(tx.DevDismiss())
				disBtn.Children(func() { kit.CloseIcon.ActionView(c, p.WarningOnContainer) })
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

	for _, bd := range st.state.BootingDevices {
		ui.Row(c.Key("dev-booting-"+bd.HostID+"-"+bd.ID)).FillWidth().Padding(9, 12).Radius(9).Gap(8).
			AlignItems(ui.Center).Background(p.AccentContainer.Alpha(0.65)).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 13, t.Dark, p, a.agentMotionDisabled(c))
			ui.Text(c, tx.DevBootingFmt(bd.Name)).FontSize(12).TextColor(p.AccentOnContainer).Grow(1)
		})
	}

	if st.opErr != "" {
		ui.Row(c.Key("dev-operr-"+activeSurf.ID)).FillWidth().Padding(9, 11).Radius(9).Gap(8).
			AlignItems(ui.Center).Background(p.DangerContainer).Children(func() {
			kit.StatusErrorIcon.StandardView(c, p.DangerOnContainer).Shrink(0)
			ui.Text(c, st.opErr).FontSize(11.5).TextColor(p.DangerOnContainer).Grow(1).Selectable()
			disBtn := ui.ButtonBase(c.Key("dev-operr-close-"+activeSurf.ID)).Size(20, 20).Radius(5).Center().Label(tx.DevDismiss())
			disBtn.Children(func() { kit.CloseIcon.ActionView(c, p.DangerOnContainer) })
			disBtn.OnClick(func() {
				st.opErr = ""
				a.invalidateAllWindows()
			})
		})
	}
}

func (a *app) renderDevicePickerGroup(
	c *ui.Context, args devicePanelArgs, hostLabelByID map[string]string, groupKey, title string, list []kongproto.DeviceSummary,
) {
	if len(list) == 0 {
		return
	}
	t, p, tones, surf, tx, rpID, activeSurf, sid, threadID, st :=
		args.t, args.p, args.tones, args.surf, args.tx, args.rpID, args.activeSurf, args.sid, args.threadID, args.st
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
				kit.RpDeviceIcon.StandardView(c, func() ui.Color {
					if dev.Booted {
						return p.Accent
					}
					return tones.Secondary
				}()).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, dev.Name).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
					ui.Text(c, meta).FontSize(11).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
				})

				actLabel, btnBg, btnFg := tx.DevStart(), surf.SegmentTrackBg, p.Text
				if dev.Booted {
					actLabel, btnBg, btnFg = tx.DevOpen(), p.AccentContainer, p.AccentOnContainer
				}
				actBtn := ui.ButtonBase(c.Key("dev-open-"+dev.HostID+"-"+dev.ID)).
					Height(26).Padding(0, 10).Radius(6).Center().Gap(5).Shrink(0).
					Label(actLabel + " " + dev.Name).Background(btnBg).Disabled(st.pendingDeviceID != "")
				actBtn.Children(func() {
					if pending {
						kit.RenderPixelOrbitSpinner(c, 12, t.Dark, p, a.agentMotionDisabled(c))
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

func (a *app) renderDevicePicker(c *ui.Context, args devicePanelArgs) {
	t, p, tones, surf, tx, activeSurf, sid, st := args.t, args.p, args.tones, args.surf, args.tx, args.activeSurf, args.sid, args.st
	ui.Row(c.Key("dev-picker-bar-"+activeSurf.ID)).FillWidth().Height(34).Shrink(0).Padding(0, 12).Gap(8).AlignItems(ui.Center).Children(func() {
		kit.RpDeviceIcon.StandardView(c, p.Accent).Shrink(0)
		ui.Text(c, tx.RpSurfaceDevice()).FontSize(12).FontWeight(600).TextColor(p.Text).Grow(1).SingleLine()

		setBtn := ui.ButtonBase(c.Key("dev-picker-settings-"+activeSurf.ID)).Size(24, 24).Radius(5).Center().
			Label(tx.DevOpenSettings()).Tooltip(tx.DevOpenSettings())
		if setBtn.Hovered() {
			setBtn.Background(p.Hover)
		}
		setBtn.Children(func() { kit.SettingsIcon.ActionView(c, tones.Secondary) })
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
				kit.RenderPixelOrbitSpinner(c, 12, t.Dark, p, a.agentMotionDisabled(c))
			} else {
				kit.RefreshIcon.ActionView(c, tones.Secondary)
			}
		})
		refBtn.OnClick(func() {
			a.refreshDeviceListAsync(sid, kongproto.ListInput{})
		})
	})
	if surf.HeaderHairline.A > 0 {
		ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(surf.HeaderHairline)
	}

	hostLabelByID := make(map[string]string, len(st.state.Hosts))
	for _, h := range st.state.Hosts {
		lbl := strings.TrimSpace(h.Label)
		if h.ID == kongproto.LocalHostID || lbl == "" {
			lbl = tx.DevHostLocal()
		}
		hostLabelByID[h.ID] = lbl
	}

	ui.Scroll(c.Key("dev-picker-scroll-"+activeSurf.ID)).Grow(1).FillWidth().MinHeight(0).
		TrackScroll(&activeSurf.devMenus.DevicePickerScroll).ScrollbarAxes(false, true).Children(func() {
		ui.Column(c).FillWidth().Padding(12).Gap(10).Children(func() {
			a.renderDeviceHostUpdatesBanner(c, args)
			a.renderDevicePickerWarnings(c, args, hostLabelByID)

			var iosDevs, andDevs []kongproto.DeviceSummary
			for _, d := range st.state.Devices {
				if d.Platform == kongproto.PlatformIOS {
					iosDevs = append(iosDevs, d)
				} else {
					andDevs = append(andDevs, d)
				}
			}
			sortDeviceGroup := func(list []kongproto.DeviceSummary) {
				sort.Slice(list, func(i, j int) bool {
					if list[i].Booted != list[j].Booted {
						return list[i].Booted
					}
					return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name)
				})
			}
			sortDeviceGroup(iosDevs)
			sortDeviceGroup(andDevs)

			a.renderDevicePickerGroup(c, args, hostLabelByID, "ios", tx.DevGroupIOS(), iosDevs)
			a.renderDevicePickerGroup(c, args, hostLabelByID, "android", tx.DevGroupAndroid(), andDevs)

			andAvail, _ := aggregatePlatformAvailability(st.state.Hosts, kongproto.PlatformAndroid)
			if andAvail && len(andDevs) == 0 && len(iosDevs) > 0 {
				ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(surf.SegmentTrackBg.Alpha(0.45)).Children(func() {
					ui.Text(c, tx.DevNoAndroidAVDHint()).FontSize(11.5).TextColor(tones.Secondary)
				})
			}

			if len(iosDevs) == 0 && len(andDevs) == 0 && len(st.state.BootingDevices) == 0 {
				ui.Column(c).FillWidth().Center().Padding(32, 16).Gap(10).Children(func() {
					kit.RpDeviceIcon.StandardView(c, tones.Tertiary)
					ui.Text(c, tx.DevNoDevicesFound()).FontSize(13).FontWeight(500).TextColor(tones.Secondary).TextAlign(ui.Center)
					ui.Text(c, tx.DevNoDevicesDesc()).FontSize(11.5).TextColor(tones.Tertiary).TextAlign(ui.Center)
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ref := kit.SettingsPrimaryButton(c, "dev-empty-refresh-"+activeSurf.ID, p, tx.DevRefreshDevices()).
							Disabled(st.pendingOp == "list")
						ref.OnClick(func() {
							a.refreshDeviceListAsync(sid, kongproto.ListInput{})
						})
						set := kit.SettingsButton(c, "dev-empty-settings-"+activeSurf.ID, p, tx.DevOpenSettings())
						set.OnClick(func() {
							a.openSettingsCategory("tools")
						})
					})
				})
			}
		})
	})
}

func (a *app) renderDeviceWorkspace(c *ui.Context, args devicePanelArgs) {
	t, p, tones, surf, tx, rpID, rp, activeSurf, ownerChat, sid, threadID, st :=
		args.t, args.p, args.tones, args.surf, args.tx, args.rpID, args.rp, args.activeSurf, args.ownerChat, args.sid, args.threadID, args.st
	target := *activeSurf.devView.DeviceTarget
	if activeSurf.devView.DeviceViewID == "" {
		a.subsystems.deviceUI.nextViewSeq++
		activeSurf.devView.DeviceViewID = fmt.Sprintf("dev-rp-%s-%d", activeSurf.ID, a.subsystems.deviceUI.nextViewSeq)
	}
	if activeSurf.devView.DevicePresentation == "" {
		activeSurf.devView.DevicePresentation = "phone"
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
	live := a.subsystems.deviceUI.viewerState[activeSurf.devView.DeviceViewID]

	anchorID := rpID
	if ownerChat != nil {
		anchorID = ownerChat.ID
	}

	ui.Row(c.Key("dev-ws-" + activeSurf.ID)).Fill().MinWidth(0).MinHeight(0).Children(func() {
		ui.Box(c.Key("dev-stage-" + activeSurf.ID)).Grow(1).FillHeight().MinWidth(0).MinHeight(0).Clip().Children(func() {
			wv := a.ensureDeviceWebView(a.win, ensureDeviceWebViewOpts{
				cur: &activeSurf.devView.DeviceView, curURL: &activeSurf.devView.DeviceViewURL, curTheme: &activeSurf.devView.DeviceViewTheme,
				viewID: activeSurf.devView.DeviceViewID, target: target, dark: t.Dark, accentHex: uiColorHex(p.Accent),
			})
			ui.Box(c.Key("dev-stage-canvas-"+activeSurf.ID)).Fill().Padding(0, 48, 0, 0).Children(func() {
				if wv != nil {
					ui.WebView(c, wv).Fill()
				} else {
					ui.Column(c.Key("dev-stage-fallback-" + activeSurf.ID)).Fill().Center().Padding(24).Gap(8).
						Background(p.SurfaceSubtle).Children(func() {
						kit.RpDeviceIcon.StandardView(c, p.Accent)
						ui.Text(c, target.Name).FontSize(14).FontWeight(600).TextColor(p.Text)
						platLbl := "iOS"
						if target.Platform == kongproto.PlatformAndroid {
							platLbl = "Android"
						}
						modeLbl := tx.DevView3D()
						if activeSurf.devView.DevicePresentation == "flat" {
							modeLbl = tx.DevViewFlat()
						}
						ui.Text(c, fmt.Sprintf("%s · %s", platLbl, modeLbl)).FontSize(11.5).TextColor(tones.Secondary)
						if live.Detail != "" {
							ui.Text(c, live.Detail).FontSize(11).TextColor(tones.Tertiary)
						}
					})
				}
			})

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
						kit.RenderPixelOrbitSpinner(c, 11, t.Dark, p, a.agentMotionDisabled(c))
					}
					ui.Text(c, msg).FontSize(11).TextColor(fg).SingleLine()
				})
			}

			a.renderDeviceControlsRail(c, deviceControlsRailArgs{t: t, p: p, tones: tones, surf: surf, tx: tx, rpID: rpID, rp: rp, activeSurf: activeSurf, anchorID: anchorID, sid: sid, threadID: threadID, target: target, detail: detail, live: live, st: st})
		})

		if activeSurf.devView.DeviceToolsOpen {
			if surf.HeaderHairline.A > 0 {
				ui.Box(c).Width(0.5).FillHeight().Shrink(0).Background(surf.HeaderHairline)
			}
			a.renderDeviceToolsDrawer(c, devicePanelArgs{
				t: t, p: p, tones: tones, surf: surf, tx: tx, activeSurf: activeSurf,
				sid: sid, target: target, detail: detail, fgApp: fgApp, st: st,
			})
		}
	})
}

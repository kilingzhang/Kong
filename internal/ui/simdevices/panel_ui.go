package simdevices

import (
	"fmt"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type panelArgs struct {
	t          *ui.Theme
	p          kit.Palette
	tones      ChatTones
	surf       kit.AgentSurfaceSpec
	tx         locales.Messages
	rpID       string
	surfID     string
	title      *string
	view       *SurfaceViewerState
	menus      *SurfaceToolsDraftState
	anchorID   string
	sid        string
	threadID   string
	target     TargetRef
	detail     *kongproto.DeviceDetail
	fgApp      *kongproto.ForegroundApp
	st         *ServerClientState
	key        string
	label      string
	available  bool
	reason     string
	hubEnabled bool
	hubReady   bool
	hubBusy    bool
}

// RenderPanelSurface renders the setup wizard, device picker, or live device
// workspace inside one right-panel tab.
func (ctrl *Controller) RenderPanelSurface(c *ui.Context, dc PanelSurfaceCtx) {
	if ctrl == nil || ctrl.host == nil || dc.View == nil || dc.Menus == nil {
		return
	}
	t, p, tones, surf, tx := dc.Theme, dc.Palette, dc.Tones, dc.Surfaces, dc.Tx
	sid := kit.NormalizeServerID(dc.ServerID)
	ctrl.EnsureStateLoaded(sid, false)
	st := ctrl.ensureServerState(sid)

	if !st.loaded && st.loading {
		ui.Column(c.Key("dev-loading-" + dc.SurfaceID)).Fill().Center().Gap(10).Padding(24).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 18, t.Dark, p, ctrl.host.MotionDisabled(c))
			ui.Text(c, tx.DevFindingDevices()).FontSize(kit.FontBody).TextColor(tones.Secondary)
		})
		return
	}

	if !st.loaded && st.loadErr != "" {
		ui.Column(c.Key("dev-loaderr-" + dc.SurfaceID)).Fill().Center().Gap(10).Padding(24).Children(func() {
			kit.StatusErrorIcon.StandardView(c, p.Danger)
			ui.Text(c, st.loadErr).FontSize(kit.FontLabel).TextColor(p.Danger).TextAlign(ui.Center).Selectable()
			retryBtn := kit.SettingsPrimaryButton(c, "dev-load-retry-"+dc.SurfaceID, p, tx.DevRetry())
			retryBtn.OnClick(func() {
				ctrl.EnsureStateLoaded(sid, true)
			})
		})
		return
	}

	if !st.loaded && !ctrl.host.HasControlBackendFor(sid) {
		ui.Column(c.Key("dev-noserver-" + dc.SurfaceID)).Fill().Center().Gap(10).Padding(24).Children(func() {
			kit.RpDeviceIcon.StandardView(c, tones.Tertiary)
			ui.Text(c, tx.DevServerUnavailable()).FontSize(kit.FontBody).TextColor(tones.Secondary).TextAlign(ui.Center)
		})
		return
	}

	anchorID := dc.AnchorID
	if anchorID == "" {
		anchorID = dc.RPID
	}
	args := panelArgs{
		t: t, p: p, tones: tones, surf: surf, tx: tx,
		rpID: dc.RPID, surfID: dc.SurfaceID, title: dc.Title,
		view: dc.View, menus: dc.Menus, anchorID: anchorID,
		sid: sid, threadID: dc.ThreadID, st: st,
	}
	if st.loaded && (!st.state.OnboardingCompleted || st.state.HostStatus == kongproto.HostStatusDisabled) {
		ctrl.renderSetupWizard(c, args)
		return
	}

	if dc.View.DeviceTarget != nil {
		ctrl.renderWorkspace(c, args)
		return
	}

	ctrl.renderPicker(c, args)
}

func (ctrl *Controller) renderWizardStep0(c *ui.Context, args panelArgs) {
	t, p, tones, surf, tx, surfID, sid, st := args.t, args.p, args.tones, args.surf, args.tx, args.surfID, args.sid, args.st
	ui.Text(c, tx.DevSetupHubTitle()).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text)
	ui.Text(c, tx.DevSetupHubDesc()).FontSize(kit.FontLabel).TextColor(tones.Secondary)

	ui.Box(c).FillWidth().Height(0.5).Background(surf.HeaderHairline)

	swVal := args.hubEnabled
	ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, tx.DevHubEnableLabel()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text)
			ui.Text(c, tx.DevHubEnableDesc()).FontSize(kit.FontLabel).TextColor(tones.Tertiary)
		})
		sw := kit.SettingsSwitchKeyed(c.Key("dev-wiz-hub-sw-"+surfID), &swVal).
			Label(tx.DevHubEnableLabel()).Disabled(st.pendingOp == "hub")
		sw.OnChange(func() {
			v := swVal
			ctrl.configureAsync(sid, "hub", kongproto.ConfigureInput{Enabled: &v}, nil)
		})
	})

	ctrl.renderWizardHubStatus(c, args)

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
		ui.Text(c, tx.DevSetupSimulatorsTitle()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text)
		iosAvail, iosReason := aggregatePlatformAvailability(st.state.Hosts, kongproto.PlatformIOS)
		andAvail, andReason := aggregatePlatformAvailability(st.state.Hosts, kongproto.PlatformAndroid)
		ctrl.renderPlatformCard(c, panelArgs{p: p, tones: tones, surf: surf, tx: tx, key: "step0-ios", label: tx.DevGroupIOS(), available: iosAvail, reason: iosReason})
		ctrl.renderPlatformCard(c, panelArgs{p: p, tones: tones, surf: surf, tx: tx, key: "step0-android", label: tx.DevGroupAndroid(), available: andAvail, reason: andReason})
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			chkBtn := kit.SettingsButton(c, "dev-wiz-recheck-step0-"+surfID, p, tx.DevCheckAgain()).
				Disabled(st.pendingOp == "list")
			chkBtn.OnClick(func() {
				ctrl.refreshListAsync(sid, kongproto.ListInput{})
			})
			if st.pendingOp == "list" {
				kit.RenderPixelOrbitSpinner(c, 13, t.Dark, p, ctrl.host.MotionDisabled(c))
			}
		})
	}
}

func (ctrl *Controller) renderWizardStep1(c *ui.Context, args panelArgs) {
	t, p, tones, surf, tx, surfID, sid, st := args.t, args.p, args.tones, args.surf, args.tx, args.surfID, args.sid, args.st
	ui.Text(c, tx.DevSetupSimulatorsTitle()).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text)
	ui.Text(c, tx.DevSetupSimulatorsDesc()).FontSize(kit.FontLabel).TextColor(tones.Secondary)

	iosAvail, iosReason := aggregatePlatformAvailability(st.state.Hosts, kongproto.PlatformIOS)
	andAvail, andReason := aggregatePlatformAvailability(st.state.Hosts, kongproto.PlatformAndroid)

	ctrl.renderPlatformCard(c, panelArgs{p: p, tones: tones, surf: surf, tx: tx, key: "ios", label: tx.DevGroupIOS(), available: iosAvail, reason: iosReason})
	ctrl.renderPlatformCard(c, panelArgs{p: p, tones: tones, surf: surf, tx: tx, key: "android", label: tx.DevGroupAndroid(), available: andAvail, reason: andReason})

	if !iosAvail && !andAvail {
		ui.Text(c, tx.DevNoLocalPlatformHint()).FontSize(kit.FontLabel).TextColor(tones.Tertiary)
	}

	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		chkBtn := kit.SettingsButton(c, "dev-wiz-recheck-"+surfID, p, tx.DevCheckAgain()).
			Disabled(st.pendingOp == "list")
		chkBtn.OnClick(func() {
			ctrl.refreshListAsync(sid, kongproto.ListInput{})
		})
		if st.pendingOp == "list" {
			kit.RenderPixelOrbitSpinner(c, 13, t.Dark, p, ctrl.host.MotionDisabled(c))
		}
	})
}

func (ctrl *Controller) renderWizardStep2(c *ui.Context, args panelArgs) {
	t, p, tones, surf, tx, surfID, sid, st := args.t, args.p, args.tones, args.surf, args.tx, args.surfID, args.sid, args.st
	ui.Text(c, tx.DevSetupAgentTitle()).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text)
	ui.Text(c, tx.DevSetupAgentDesc()).FontSize(kit.FontLabel).TextColor(tones.Secondary)

	ui.Box(c).FillWidth().Height(0.5).Background(surf.HeaderHairline)

	agVal := st.state.AgentAccessEnabled
	ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, tx.DevAgentAccessLabel()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text)
			ui.Text(c, tx.DevAgentAccessDesc()).FontSize(kit.FontLabel).TextColor(tones.Tertiary)
		})
		sw := kit.SettingsSwitchKeyed(c.Key("dev-wiz-agent-sw-"+surfID), &agVal).
			Label(tx.DevAgentAccessLabel()).Disabled(st.pendingOp == "agent" || !args.hubEnabled)
		sw.OnChange(func() {
			v := agVal
			ctrl.configureAsync(sid, "agent", kongproto.ConfigureInput{AgentAccessEnabled: &v}, nil)
		})
	})

	if st.pendingOp == "agent" {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 13, t.Dark, p, ctrl.host.MotionDisabled(c))
			ui.Text(c, tx.DevAgentInstalling()).FontSize(kit.FontLabel).TextColor(tones.Secondary)
		})
	} else if st.state.AgentAccessEnabled {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			kit.StatusDoneIcon.StandardView(c, p.Success)
			ui.Text(c, tx.DevAgentReady()).FontSize(kit.FontLabel).TextColor(p.Success)
		})
	}
}

func (ctrl *Controller) renderSetupWizard(c *ui.Context, args panelArgs) {
	p, tones, surf, tx, surfID, menus, sid, st := args.p, args.tones, args.surf, args.tx, args.surfID, args.menus, args.sid, args.st
	if st.WizardStep < 0 || st.WizardStep > 2 {
		st.WizardStep = 0
	}
	hubEnabled := st.state.HostStatus != kongproto.HostStatusDisabled
	hubReady, hubBusy := hubReadiness(st.state)
	args.hubEnabled, args.hubReady, args.hubBusy = hubEnabled, hubReady, hubBusy
	stepLabels := []string{tx.DevStepHub(), tx.DevStepSimulators(), tx.DevStepAgent()}

	ui.Scroll(c.Key("dev-wizard-scroll-"+surfID)).Fill().TrackScroll(&menus.DevicePickerScroll).ScrollbarAxes(false, true).Children(func() {
		ui.Column(c).FillWidth().Padding(20, 18).Gap(16).AlignItems(ui.Center).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(460).Gap(14).Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					kit.RpDeviceIcon.StandardView(c, p.Accent).Shrink(0)
					ui.Text(c, tx.DevSetupTitle()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).Grow(1)
				})

				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
					for i, lbl := range stepLabels {
						idx := i
						active := st.WizardStep == idx
						done := idx < st.WizardStep || (idx == 0 && hubReady)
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
						pill := ui.ButtonBase(c.Key(fmt.Sprintf("dev-wiz-step-%s-%d", surfID, idx))).
							Height(24).Padding(0, 9).Radius(12).Gap(5).AlignItems(ui.Center).
							Label(lbl).Background(bg).Disabled(!canClick)
						pill.Children(func() {
							ui.Text(c, fmt.Sprintf("%d. %s", idx+1, lbl)).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
						})
						pill.OnClick(func() {
							st.WizardStep = idx
							ctrl.host.InvalidateAllWindows()
						})
					}
				})

				ctrl.renderHostUpdatesBanner(c, args)

				ui.Column(c).FillWidth().Radius(13).Padding(16).Gap(12).
					Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder).Children(func() {
					switch st.WizardStep {
					case 0:
						ctrl.renderWizardStep0(c, args)
					case 1:
						ctrl.renderWizardStep1(c, args)
					case 2:
						ctrl.renderWizardStep2(c, args)
					}

					if st.opErr != "" {
						ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(p.DangerContainer).Children(func() {
							ui.Text(c, st.opErr).FontSize(kit.FontLabel).TextColor(p.DangerOnContainer).Selectable()
						})
					}
				})

				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					if st.WizardStep > 0 {
						backBtn := kit.SettingsButton(c, "dev-wiz-back-"+surfID, p, tx.DevBack())
						backBtn.OnClick(func() {
							st.WizardStep--
							ctrl.host.InvalidateAllWindows()
						})
					}
					ui.Box(c).Grow(1)
					if st.WizardStep < 2 {
						nextDisabled := st.WizardStep == 0 && (!hubReady || hubBusy || st.pendingOp == "hub")
						nextBtn := kit.SettingsPrimaryButton(c, "dev-wiz-next-"+surfID, p, tx.DevContinue()).Disabled(nextDisabled)
						nextBtn.OnClick(func() {
							st.WizardStep++
							if st.WizardStep == 1 {
								ctrl.refreshListAsync(sid, kongproto.ListInput{})
							}
							ctrl.host.InvalidateAllWindows()
						})
					} else {
						doneBtn := kit.SettingsPrimaryButton(c, "dev-wiz-done-"+surfID, p, tx.DevFinish()).
							Disabled(st.pendingOp == "complete" || st.pendingOp == "agent" || !hubEnabled)
						doneBtn.OnClick(func() {
							done := true
							ctrl.configureAsync(sid, "complete", kongproto.ConfigureInput{OnboardingCompleted: &done}, func(ok bool) {
								if ok {
									ctrl.refreshListAsync(sid, kongproto.ListInput{})
								}
							})
						})
					}
				})
			})
		})
	})
}

func (ctrl *Controller) renderWizardHubStatus(c *ui.Context, args panelArgs) {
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
			kit.RenderPixelOrbitSpinner(c, 13, t.Dark, p, ctrl.host.MotionDisabled(c))
			ui.Text(c, detail).FontSize(kit.FontLabel).TextColor(tones.Secondary).Grow(1)
		})
		return
	}
	if args.hubReady {
		ui.Row(c).FillWidth().Padding(8, 10).Radius(8).Gap(8).AlignItems(ui.Center).Background(p.SuccessContainer.Alpha(0.55)).Children(func() {
			kit.StatusDoneIcon.StandardView(c, p.SuccessOnContainer).Shrink(0)
			ui.Text(c, tx.DevStatusReady()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.SuccessOnContainer)
		})
		return
	}
	if st.state.HostStatus == kongproto.HostStatusFailed {
		ui.Column(c).FillWidth().Padding(10).Radius(8).Gap(8).Background(p.DangerContainer).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				kit.StatusErrorIcon.StandardView(c, p.DangerOnContainer).Shrink(0)
				ui.Text(c, tx.DevStatusFailed()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.DangerOnContainer)
			})
			if strings.TrimSpace(st.state.HostStatusDetail) != "" {
				ui.Text(c, st.state.HostStatusDetail).FontSize(kit.FontLabel).TextColor(p.DangerOnContainer).Selectable()
			}
			retryBtn := kit.SettingsButton(c, "dev-wiz-hub-retry-"+surfID, p, tx.DevRetry())
			retryBtn.OnClick(func() {
				ctrl.refreshListAsync(sid, kongproto.ListInput{RetryHostID: kongproto.LocalHostID})
			})
		})
	}
}

func (ctrl *Controller) renderHostUpdatesBanner(c *ui.Context, args panelArgs) {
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
		hostLbl := strings.TrimSpace(kit.FirstDisplayHostLabel(h.Label))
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
				kit.RenderPixelOrbitSpinner(c, 13, t.Dark, p, ctrl.host.MotionDisabled(c))
			}
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, hostLbl).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(titleFg)
				ui.Text(c, detail).FontSize(kit.FontLabel).TextColor(bodyFg).Selectable()
				if failed {
					ui.Text(c, tx.DevHostRetryHint()).FontSize(kit.FontCaption).TextColor(bodyFg.Alpha(0.85))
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
					ctrl.refreshListAsync(sid, kongproto.ListInput{RetryHostID: hostID})
				})
			}
		})
	}
}

func (ctrl *Controller) renderPlatformCard(c *ui.Context, args panelArgs) {
	p, tones, surf, tx, key, title, available, reason :=
		args.p, args.tones, args.surf, args.tx, args.key, args.label, args.available, args.reason
	ui.Column(c.Key("dev-plat-"+key)).FillWidth().Padding(10, 12).Radius(9).Gap(4).
		Background(surf.SegmentTrackBg.Alpha(0.55)).Border(0.5, surf.PopoverBorder.Alpha(0.6)).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			kit.RpDeviceIcon.StandardView(c, func() ui.Color {
				if available {
					return p.Success
				}
				return tones.Tertiary
			}()).Shrink(0)
			ui.Text(c, title).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).Grow(1)
			if available {
				kit.AgentReqPillBadge(c, p.SuccessContainer, ui.Color{}, p.SuccessOnContainer, tx.DevPlatformReady(), false)
			} else {
				kit.AgentReqPillBadge(c, surf.SegmentTrackBg, ui.Color{}, tones.Tertiary, tx.DevPlatformUnavailable(), false)
			}
		})
		if !available && strings.TrimSpace(reason) != "" {
			ui.Text(c, reason).FontSize(kit.FontLabel).TextColor(tones.Secondary).Selectable()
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

func (ctrl *Controller) renderPickerWarnings(c *ui.Context, args panelArgs, hostLabelByID map[string]string) {
	t, p, tones, surf, tx, surfID, sid, st := args.t, args.p, args.tones, args.surf, args.tx, args.surfID, args.sid, args.st
	for _, h := range st.state.Hosts {
		hs := st.state.HostStatuses[h.ID]
		inc := incompletePlatforms(hs)
		if len(inc) == 0 || st.dismissedWarn[h.ID] == hs.Detail {
			continue
		}
		hostID := h.ID
		hostLbl := hostLabelByID[h.ID]
		if hostLbl == "" {
			hostLbl = tx.DevicesUnnamed()
		}
		detail := hs.Detail
		var names []string
		for _, pl := range inc {
			if pl == kongproto.PlatformIOS {
				names = append(names, "iOS")
			} else {
				names = append(names, "Android")
			}
		}
		disableMotion := ctrl.host.MotionDisabled(c)
		warnCard := ui.Column(c.Key("dev-warn-"+hostID)).FillWidth().Padding(7, 8, 7, 10).Gap(6)
		warnStyle := kit.ApplyNoticeSurface(warnCard, c, kit.NoticeSurfaceOpts{
			Palette:    p,
			CardBorder: surf.PopoverBorder,
			BaseBg:     surf.PopoverBg,
			Tone:       kit.NoticeToneWarning,
			Radius:     12,
			Flat:       true,
		})
		warnCard.Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
				kit.StatusErrorIcon.StandardView(c, p.WarningOnContainer).Shrink(0)
				ui.Text(c, tx.DevDiscoveryIncompleteFmt(hostLbl, strings.Join(names, ", "))).
					FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(warnStyle.Text).Grow(1).MinWidth(0)
				kit.NoticeCloseButton(c, p, tx.DevDismiss(), tones.Secondary, func() {
					st.dismissedWarn[hostID] = detail
					ctrl.host.InvalidateAllWindows()
				})
			})
			ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Justify(ui.End).Wrap().Children(func() {
				if detail != "" {
					kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
						Palette:       p,
						CardBorder:    surf.PopoverBorder,
						Key:           "dev-warn-det-" + hostID,
						Label:         tx.DevWarningDetails(),
						Variant:       kit.NoticeActionNeutral,
						DisableMotion: disableMotion,
						OnClick: func() {
							if st.warnPopoverID == hostID {
								st.warnPopoverID = ""
							} else {
								st.warnPopoverID = hostID
							}
							ctrl.host.InvalidateAllWindows()
						},
					})
				}
				kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
					Palette:       p,
					CardBorder:    surf.PopoverBorder,
					Key:           "dev-warn-retry-" + hostID,
					Label:         tx.DevRetry(),
					Variant:       kit.NoticeActionWarningTint,
					DisableMotion: disableMotion,
					OnClick: func() {
						ctrl.refreshListAsync(sid, kongproto.ListInput{RetryHostID: hostID})
					},
				})
			})
			if st.warnPopoverID == hostID && detail != "" {
				ui.Text(c, detail).FontSize(kit.FontCaption).TextColor(warnStyle.Text.Alpha(0.9)).Selectable()
			}
		})
	}

	for _, bd := range st.state.BootingDevices {
		bootRow := ui.Row(c.Key("dev-booting-"+bd.HostID+"-"+bd.ID)).FillWidth().Padding(7, 10).Gap(8).AlignItems(ui.Center)
		bootStyle := kit.ApplyNoticeSurface(bootRow, c, kit.NoticeSurfaceOpts{
			Palette:    p,
			CardBorder: surf.PopoverBorder,
			BaseBg:     surf.PopoverBg,
			Tone:       kit.NoticeToneAccent,
			Radius:     12,
			Flat:       true,
		})
		bootRow.Children(func() {
			kit.RenderPixelOrbitSpinner(c, 12, t.Dark, p, ctrl.host.MotionDisabled(c))
			ui.Text(c, tx.DevBootingFmt(bd.Name)).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(bootStyle.Text).Grow(1).MinWidth(0)
		})
	}

	if st.opErr != "" {
		errRow := ui.Row(c.Key("dev-operr-"+surfID)).FillWidth().Padding(7, 8, 7, 10).Gap(8).AlignItems(ui.Center)
		errStyle := kit.ApplyNoticeSurface(errRow, c, kit.NoticeSurfaceOpts{
			Palette:    p,
			CardBorder: surf.PopoverBorder,
			BaseBg:     surf.PopoverBg,
			Tone:       kit.NoticeToneDanger,
			Radius:     12,
			Flat:       true,
		})
		errRow.Children(func() {
			kit.StatusErrorIcon.StandardView(c, p.DangerOnContainer).Shrink(0)
			ui.Text(c, st.opErr).FontSize(kit.FontLabel).TextColor(errStyle.Text).Grow(1).MinWidth(0).Selectable()
			kit.NoticeCloseButton(c, p, tx.DevDismiss(), tones.Secondary, func() {
				st.opErr = ""
				ctrl.host.InvalidateAllWindows()
			})
		})
	}
}

func (ctrl *Controller) renderPickerGroup(
	c *ui.Context, args panelArgs, hostLabelByID map[string]string, groupKey, title string, list []kongproto.DeviceSummary,
) {
	if len(list) == 0 {
		return
	}
	p, tones, surf, tx, sid, threadID, st :=
		args.p, args.tones, args.surf, args.tx, args.sid, args.threadID, args.st
	ui.Text(c, title).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(tones.Secondary).Padding(2, 2)
	ui.Column(c.Key("dev-grp-" + groupKey)).FillWidth().Gap(4).Children(func() {
		for _, item := range list {
			dev := item
			devKey := dev.HostID + "\x00" + dev.ID
			pending := st.pendingDeviceID == devKey
			hostLbl := hostLabelByID[dev.HostID]
			if hostLbl == "" {
				hostLbl = tx.DevicesUnnamed()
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
					ui.Text(c, dev.Name).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…")
					ui.Text(c, meta).FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
				})

				actLabel, btnBg, btnFg := tx.DevStart(), surf.SegmentTrackBg, p.Text
				if dev.Booted {
					actLabel, btnBg, btnFg = tx.DevOpen(), p.AccentContainer, p.AccentOnContainer
				}
				actBtn := ui.ButtonBase(c.Key("dev-open-"+dev.HostID+"-"+dev.ID)).
					Height(26).Padding(0, 10).Radius(6).Center().Gap(5).Shrink(0).
					Label(actLabel + " " + dev.Name).Background(btnBg).Disabled(st.pendingDeviceID != "")
				actBtn.Children(func() {
					label := ui.Text(c, actLabel).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(btnFg).SingleLine()
					if pending {
						kit.SpinnerOverLabel(c, label, 12, p, ctrl.host.MotionDisabled(c))
					}
				})
				actBtn.OnClick(func() {
					ctrl.openForSurfaceAsync(args.title, args.view, sid, threadID, dev)
				})
			})
		}
	})
}

func (ctrl *Controller) renderPicker(c *ui.Context, args panelArgs) {
	t, p, tones, surf, tx, surfID, menus, sid, st := args.t, args.p, args.tones, args.surf, args.tx, args.surfID, args.menus, args.sid, args.st
	ui.Row(c.Key("dev-picker-bar-"+surfID)).FillWidth().Height(34).Shrink(0).Padding(0, 12).Gap(8).AlignItems(ui.Center).Children(func() {
		kit.RpDeviceIcon.StandardView(c, p.Accent).Shrink(0)
		ui.Text(c, tx.RpSurfaceDevice()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Text).Grow(1).SingleLine()

		setBtn := ui.ButtonBase(c.Key("dev-picker-settings-"+surfID)).Size(24, 24).Radius(5).Center().
			Label(tx.DevOpenSettings()).Tooltip(tx.DevOpenSettings())
		if setBtn.Hovered() {
			setBtn.Background(p.Hover)
		}
		setBtn.Children(func() { kit.SettingsIcon.ActionView(c, tones.Secondary) })
		setBtn.OnClick(func() {
			ctrl.host.OpenMobileDevicesOn(sid)
		})

		refBtn := ui.ButtonBase(c.Key("dev-picker-refresh-"+surfID)).Size(24, 24).Radius(5).Center().
			Label(tx.DevRefreshDevices()).Tooltip(tx.DevRefreshDevices()).Disabled(st.pendingOp == "list")
		if refBtn.Hovered() {
			refBtn.Background(p.Hover)
		}
		refBtn.Children(func() {
			if st.pendingOp == "list" {
				kit.RenderPixelOrbitSpinner(c, 12, t.Dark, p, ctrl.host.MotionDisabled(c))
			} else {
				kit.RefreshIcon.ActionView(c, tones.Secondary)
			}
		})
		refBtn.OnClick(func() {
			ctrl.refreshListAsync(sid, kongproto.ListInput{})
		})
	})
	if surf.HeaderHairline.A > 0 {
		ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(surf.HeaderHairline)
	}

	hostLabelByID := make(map[string]string, len(st.state.Hosts))
	for _, h := range st.state.Hosts {
		lbl := strings.TrimSpace(kit.FirstDisplayHostLabel(h.Label))
		if h.ID == kongproto.LocalHostID || lbl == "" {
			lbl = tx.DevHostLocal()
		}
		hostLabelByID[h.ID] = lbl
	}

	ui.Scroll(c.Key("dev-picker-scroll-"+surfID)).Grow(1).FillWidth().MinHeight(0).
		TrackScroll(&menus.DevicePickerScroll).ScrollbarAxes(false, true).Children(func() {
		ui.Column(c).FillWidth().Padding(12).Gap(10).Children(func() {
			ctrl.renderHostUpdatesBanner(c, args)
			ctrl.renderPickerWarnings(c, args, hostLabelByID)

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

			ctrl.renderPickerGroup(c, args, hostLabelByID, "ios", tx.DevGroupIOS(), iosDevs)
			ctrl.renderPickerGroup(c, args, hostLabelByID, "android", tx.DevGroupAndroid(), andDevs)

			andAvail, _ := aggregatePlatformAvailability(st.state.Hosts, kongproto.PlatformAndroid)
			if andAvail && len(andDevs) == 0 && len(iosDevs) > 0 {
				ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(surf.SegmentTrackBg.Alpha(0.45)).Children(func() {
					ui.Text(c, tx.DevNoAndroidAVDHint()).FontSize(kit.FontLabel).TextColor(tones.Secondary)
				})
			}

			if len(iosDevs) == 0 && len(andDevs) == 0 && len(st.state.BootingDevices) == 0 {
				ui.Column(c).FillWidth().Center().Padding(32, 16).Gap(10).Children(func() {
					kit.RpDeviceIcon.StandardView(c, tones.Tertiary)
					ui.Text(c, tx.DevNoDevicesFound()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).TextAlign(ui.Center)
					ui.Text(c, tx.DevNoDevicesDesc()).FontSize(kit.FontLabel).TextColor(tones.Tertiary).TextAlign(ui.Center)
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ref := kit.SettingsPrimaryButton(c, "dev-empty-refresh-"+surfID, p, tx.DevRefreshDevices()).
							Disabled(st.pendingOp == "list")
						ref.OnClick(func() {
							ctrl.refreshListAsync(sid, kongproto.ListInput{})
						})
						set := kit.SettingsButton(c, "dev-empty-settings-"+surfID, p, tx.DevOpenSettings())
						set.OnClick(func() {
							ctrl.host.OpenMobileDevicesOn(sid)
						})
					})
				})
			}
		})
	})
}

func (ctrl *Controller) renderWorkspace(c *ui.Context, args panelArgs) {
	t, p, tones, surf, tx, rpID, surfID, title, view, menus, anchorID, sid, threadID, st :=
		args.t, args.p, args.tones, args.surf, args.tx, args.rpID, args.surfID, args.title, args.view, args.menus, args.anchorID, args.sid, args.threadID, args.st
	target := *view.DeviceTarget
	if view.DeviceViewID == "" {
		ctrl.nextViewSeq++
		view.DeviceViewID = fmt.Sprintf("dev-rp-%s-%d", surfID, ctrl.nextViewSeq)
	}
	if view.DevicePresentation == "" {
		view.DevicePresentation = "phone"
	}
	if target.Name != "" && title != nil && *title != target.Name {
		*title = target.Name
	}
	devKey := target.HostID + "\x00" + target.DeviceID
	ctrl.RefreshDetailAsync(sid, target.HostID, target.DeviceID, false)

	detail := st.Details[devKey]
	fgApp := st.foregrounds[devKey]
	if fgApp == nil && detail != nil {
		fgApp = detail.ForegroundApp
	}
	live := ctrl.viewerState[view.DeviceViewID]

	ui.Row(c.Key("dev-ws-" + surfID)).Fill().MinWidth(0).MinHeight(0).Children(func() {
		ui.Box(c.Key("dev-stage-" + surfID)).Grow(1).FillHeight().MinWidth(0).MinHeight(0).Clip().Children(func() {
			wv := ctrl.ensureWebView(ctrl.host.MainWindow(), ensureWebViewOpts{
				cur: &view.DeviceView, curURL: &view.DeviceViewURL, curTheme: &view.DeviceViewTheme,
				viewID: view.DeviceViewID, target: target, dark: t.Dark, accentHex: uiColorHex(p.Accent),
			})
			ui.Box(c.Key("dev-stage-canvas-"+surfID)).Fill().Padding(0, 48, 0, 0).Children(func() {
				if wv != nil {
					kit.RenderResizeSmoothWebView(c, "dev-stage-wv-"+surfID, wv, kit.ResizeSmoothWebViewOpts{
						Background: p.SurfaceSubtle,
						BackSwipe:  true,
					}).Fill()
				} else {
					ui.Column(c.Key("dev-stage-fallback-" + surfID)).Fill().Center().Padding(24).Gap(8).
						Background(p.SurfaceSubtle).Children(func() {
						kit.RpDeviceIcon.StandardView(c, p.Accent)
						ui.Text(c, target.Name).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text)
						platLbl := "iOS"
						if target.Platform == kongproto.PlatformAndroid {
							platLbl = "Android"
						}
						modeLbl := tx.DevView3D()
						if view.DevicePresentation == "flat" {
							modeLbl = tx.DevViewFlat()
						}
						ui.Text(c, fmt.Sprintf("%s · %s", platLbl, modeLbl)).FontSize(kit.FontLabel).TextColor(tones.Secondary)
						if live.Detail != "" {
							ui.Text(c, live.Detail).FontSize(kit.FontCaption).TextColor(tones.Tertiary)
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
					msg = firstNonEmpty(live.Detail, tx.DevStreamError())
				}
				ui.Row(c).Absolute().Left(10).Top(10).Padding(4, 9).Radius(8).Gap(6).AlignItems(ui.Center).
					Background(bg).Border(0.5, surf.PopoverBorder).Children(func() {
					if live.Status != "error" {
						kit.RenderPixelOrbitSpinner(c, 11, t.Dark, p, ctrl.host.MotionDisabled(c))
					}
					ui.Text(c, msg).FontSize(kit.FontCaption).TextColor(fg).SingleLine()
				})
			}

			ctrl.renderControlsRail(c, controlsRailArgs{
				t: t, p: p, tones: tones, surf: surf, tx: tx, rpID: rpID,
				surfID: surfID, title: title, view: view, menus: menus,
				anchorID: anchorID, sid: sid, threadID: threadID,
				target: target, detail: detail, live: live, st: st,
			})
		})

		if view.DeviceToolsOpen {
			if surf.HeaderHairline.A > 0 {
				ui.Box(c).Width(0.5).FillHeight().Shrink(0).Background(surf.HeaderHairline)
			}
			ctrl.renderToolsDrawer(c, panelArgs{
				t: t, p: p, tones: tones, surf: surf, tx: tx,
				surfID: surfID, title: title, view: view, menus: menus,
				sid: sid, target: target, detail: detail, fgApp: fgApp, st: st,
			})
		}
	})
}

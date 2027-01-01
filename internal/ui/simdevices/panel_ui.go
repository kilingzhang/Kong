package simdevices

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"

	"github.com/egoist/mygo"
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
	target     func() TargetRef
	detail     func() *kongproto.DeviceDetail
	fgApp      func() *kongproto.ForegroundApp
	st         func() *ServerClientState
	key        string
	label      string
	available  func() bool
	reason     func() string
	hubEnabled bool
	hubReady   bool
	hubBusy    bool
}

// RenderPanelSurface renders the setup wizard, device picker, or live device
// workspace inside one right-panel tab.
func (ctrl *Controller) RenderPanelSurface(dc PanelSurfaceCtx) {
	if ctrl == nil || ctrl.host == nil || dc.View == nil || dc.Menus == nil {
		return
	}
	t, p, tones, surf, tx := dc.Theme, dc.Palette, dc.Tones, dc.Surfaces, dc.Tx
	sid := kit.NormalizeServerID(dc.ServerID)
	live.Sync(func() {
		ctrl.EnsureStateLoaded(sid, false)
	})
	st := live.Of(func() *ServerClientState { return ctrl.ensureServerState(sid) })

	live.Show(func() bool { return !st().loaded && st().loading }, func() {
		ui.Column().Key("dev-loading-"+dc.SurfaceID).Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(10), s.Padding(24)).Children(func() {
			kit.RenderPixelOrbitSpinner(18, t.Dark, p, kit.MotionContextDisabled())
			ui.Text(tx.DevFindingDevices()).Style(s.FontSize(kit.FontBody), s.TextColor(tones.Secondary))
		})
	}, func() {

		if live.Read(func() bool { return !st().loaded && st().loadErr != "" }) {
			ui.Column().Key("dev-loaderr-"+dc.SurfaceID).Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(10), s.Padding(24)).Children(func() {
				kit.StatusErrorIcon.StandardView(p.Danger)
				ui.Text(live.Of(func() string { return st().loadErr })).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Danger), s.TextAlign(s.Center)).Selectable()
				retryBtn := kit.SettingsPrimaryButton("dev-load-retry-"+dc.SurfaceID, p, tx.DevRetry())
				retryBtn.OnClick(func() {
					ctrl.EnsureStateLoaded(sid, true)
				})
			})
			return
		}

		if live.Read(func() bool { return !st().loaded && !ctrl.host.HasControlBackendFor(sid) }) {
			ui.Column().Key("dev-noserver-"+dc.SurfaceID).Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(10), s.Padding(24)).Children(func() {
				kit.RpDeviceIcon.StandardView(tones.Tertiary)
				ui.Text(tx.DevServerUnavailable()).Style(s.FontSize(kit.FontBody), s.TextColor(tones.Secondary), s.TextAlign(s.Center))
			})
			return
		}

		anchorID := dc.AnchorID
		if anchorID == "" {
			anchorID = dc.RPID
		}
		args := panelArgs{
			target:    live.Just(TargetRef{}),
			detail:    live.Just((*kongproto.DeviceDetail)(nil)),
			fgApp:     live.Just((*kongproto.ForegroundApp)(nil)),
			available: live.Just(false),
			reason:    live.Just(""),
			t:         t, p: p, tones: tones, surf: surf, tx: tx,
			rpID: dc.RPID, surfID: dc.SurfaceID, title: dc.Title,
			view: dc.View, menus: dc.Menus, anchorID: anchorID,
			sid: sid, threadID: dc.ThreadID, st: st,
		}
		if live.Read(func() bool {
			return st().loaded && (!st().state.OnboardingCompleted || st().state.HostStatus == kongproto.HostStatusDisabled)
		}) {
			ctrl.renderSetupWizard(args)
			return
		}

		if live.Read(func() bool { return dc.View.DeviceTarget != nil }) {
			ctrl.renderWorkspace(args)
			return
		}

		ctrl.renderPicker(args)
	})
}

func (ctrl *Controller) renderWizardStep0(args panelArgs) {
	t := args.t
	p := args.p
	tones := args.tones
	surf := args.surf
	tx := args.tx
	surfID := args.surfID
	sid := args.sid
	st := live.Of(args.st)
	ui.Text(tx.DevSetupHubTitle()).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
	ui.Text(tx.DevSetupHubDesc()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary))

	ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Background(surf.HeaderHairline))

	swVal := live.Copy(func() bool { return args.hubEnabled })
	ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Center)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(tx.DevHubEnableLabel()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text))
			ui.Text(tx.DevHubEnableDesc()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Tertiary))
		})
		sw := kit.SettingsSwitch(swVal).Key("dev-wiz-hub-sw-" + surfID).
			Label(tx.DevHubEnableLabel()).Disabled(live.Of(func() bool { return st().pendingOp == "hub" }))
		sw.OnChange(func() {
			v := swVal.Get()
			ctrl.configureAsync(sid, "hub", kongproto.ConfigureInput{Enabled: &v}, nil)
		})
	})

	ctrl.renderWizardHubStatus(args)

	localPlatformsUnavailable := live.Of(func() bool {
		localPlatformsUnavailable := false
		for _, h := range st().state.Hosts {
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
		return localPlatformsUnavailable
	})
	live.Show(func() bool { return args.hubEnabled && localPlatformsUnavailable() }, func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Background(surf.HeaderHairline))
		ui.Text(tx.DevSetupSimulatorsTitle()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
		iosAvail, iosReason := live.Two(func() (bool, string) { return aggregatePlatformAvailability(st().state.Hosts, kongproto.PlatformIOS) })
		andAvail, andReason := live.Two(func() (bool, string) {
			return aggregatePlatformAvailability(st().state.Hosts, kongproto.PlatformAndroid)
		})
		ctrl.renderPlatformCard(panelArgs{target: live.Just(TargetRef{}), detail: live.Just((*kongproto.DeviceDetail)(nil)), fgApp: live.Just((*kongproto.ForegroundApp)(nil)), st: live.Just((*ServerClientState)(nil)), p: p, tones: tones, surf: surf, tx: tx, key: "step0-ios", label: tx.DevGroupIOS(), available: iosAvail, reason: iosReason})
		ctrl.renderPlatformCard(panelArgs{target: live.Just(TargetRef{}), detail: live.Just((*kongproto.DeviceDetail)(nil)), fgApp: live.Just((*kongproto.ForegroundApp)(nil)), st: live.Just((*ServerClientState)(nil)), p: p, tones: tones, surf: surf, tx: tx, key: "step0-android", label: tx.DevGroupAndroid(), available: andAvail, reason: andReason})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			chkBtn := kit.SettingsButton("dev-wiz-recheck-step0-"+surfID, p, tx.DevCheckAgain()).
				Disabled(live.Of(func() bool { return st().pendingOp == "list" }))
			chkBtn.OnClick(func() {
				ctrl.refreshListAsync(sid, kongproto.ListInput{})
			})
			live.Show(func() bool { return st().pendingOp == "list" }, func() {
				kit.RenderPixelOrbitSpinner(13, t.Dark, p, kit.MotionContextDisabled())
			})
		})
	})
}

func (ctrl *Controller) renderWizardStep1(args panelArgs) {
	t := args.t
	p := args.p
	tones := args.tones
	surf := args.surf
	tx := args.tx
	surfID := args.surfID
	sid := args.sid
	st := live.Of(args.st)
	ui.Text(tx.DevSetupSimulatorsTitle()).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
	ui.Text(tx.DevSetupSimulatorsDesc()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary))

	iosAvail, iosReason := live.Two(func() (bool, string) { return aggregatePlatformAvailability(st().state.Hosts, kongproto.PlatformIOS) })
	andAvail, andReason := live.Two(func() (bool, string) {
		return aggregatePlatformAvailability(st().state.Hosts, kongproto.PlatformAndroid)
	})

	ctrl.renderPlatformCard(panelArgs{target: live.Just(TargetRef{}), detail: live.Just((*kongproto.DeviceDetail)(nil)), fgApp: live.Just((*kongproto.ForegroundApp)(nil)), st: live.Just((*ServerClientState)(nil)), p: p, tones: tones, surf: surf, tx: tx, key: "ios", label: tx.DevGroupIOS(), available: iosAvail, reason: iosReason})
	ctrl.renderPlatformCard(panelArgs{target: live.Just(TargetRef{}), detail: live.Just((*kongproto.DeviceDetail)(nil)), fgApp: live.Just((*kongproto.ForegroundApp)(nil)), st: live.Just((*ServerClientState)(nil)), p: p, tones: tones, surf: surf, tx: tx, key: "android", label: tx.DevGroupAndroid(), available: andAvail, reason: andReason})

	live.Show(func() bool { return !iosAvail() && !andAvail() }, func() {
		ui.Text(tx.DevNoLocalPlatformHint()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Tertiary))
	})

	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
		chkBtn := kit.SettingsButton("dev-wiz-recheck-"+surfID, p, tx.DevCheckAgain()).
			Disabled(live.Of(func() bool { return st().pendingOp == "list" }))
		chkBtn.OnClick(func() {
			ctrl.refreshListAsync(sid, kongproto.ListInput{})
		})
		live.Show(func() bool { return st().pendingOp == "list" }, func() {
			kit.RenderPixelOrbitSpinner(13, t.Dark, p, kit.MotionContextDisabled())
		})
	})
}

func (ctrl *Controller) renderWizardStep2(args panelArgs) {
	t := args.t
	p := args.p
	tones := args.tones
	surf := args.surf
	tx := args.tx
	surfID := args.surfID
	sid := args.sid
	st := live.Of(args.st)
	ui.Text(tx.DevSetupAgentTitle()).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
	ui.Text(tx.DevSetupAgentDesc()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary))

	ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Background(surf.HeaderHairline))

	agVal := live.Copy(func() bool { return st().state.AgentAccessEnabled })
	ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Center)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(tx.DevAgentAccessLabel()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text))
			ui.Text(tx.DevAgentAccessDesc()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Tertiary))
		})
		sw := kit.SettingsSwitch(agVal).Key("dev-wiz-agent-sw-" + surfID).
			Label(tx.DevAgentAccessLabel()).Disabled(live.Of(func() bool { return st().pendingOp == "agent" || !args.hubEnabled }))
		sw.OnChange(func() {
			v := agVal.Get()
			ctrl.configureAsync(sid, "agent", kongproto.ConfigureInput{AgentAccessEnabled: &v}, nil)
		})
	})

	live.Show(func() bool { return st().pendingOp == "agent" }, func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			kit.RenderPixelOrbitSpinner(13, t.Dark, p, kit.MotionContextDisabled())
			ui.Text(tx.DevAgentInstalling()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary))
		})
	}, func() {
		live.Show(func() bool { return st().state.AgentAccessEnabled }, func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				kit.StatusDoneIcon.StandardView(p.Success)
				ui.Text(tx.DevAgentReady()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Success))
			})
		})
	})
}

func (ctrl *Controller) renderSetupWizard(args panelArgs) {
	live.View(func() {
		p, tones, surf, tx, surfID, menus, sid, st := args.p, args.tones, args.surf, args.tx, args.surfID, args.menus, args.sid, live.Read(args.st)
		live.Sync(func() {
			if st.WizardStep < 0 || st.WizardStep > 2 {
				st.WizardStep = 0
			}
		})
		hubEnabled := live.Of(func() bool { return st.state.HostStatus != kongproto.HostStatusDisabled })
		hubReady, hubBusy := live.Two(func() (bool, bool) { return hubReadiness(st.state) })
		live.Sync(func() {
			args.hubEnabled, args.hubReady, args.hubBusy = hubEnabled(), hubReady(), hubBusy()
		})
		stepLabels := []string{tx.DevStepHub(), tx.DevStepSimulators(), tx.DevStepAgent()}

		ui.ScrollView().Key("dev-wizard-scroll-"+surfID).Style(s.Width(s.Fill), s.Height(s.Fill)).TrackScroll(&menus.DevicePickerScroll).ScrollbarAxes(false, true).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(20, 18), s.Gap(16), s.Align(s.Center)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.MaxWidth(460), s.Gap(14)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
						kit.RpDeviceIcon.StandardView(p.Accent).Style(s.NoShrink(true))
						ui.Text(tx.DevSetupTitle()).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.Grow(1))
					})

					ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
						for i, lbl := range stepLabels {
							idx := i
							active := live.Of(func() bool { return st.WizardStep == idx })
							done := live.Of(func() bool { return idx < st.WizardStep || (idx == 0 && hubReady()) })
							canClick := live.Of(func() bool { return idx == 0 || hubReady() })
							bg := live.Of(func() s.Color {
								switch {
								case active():
									return p.AccentContainer
								case done():
									return p.SuccessContainer.Alpha(0.75)
								}
								return surf.SegmentTrackBg.Alpha(0.6)
							})
							fg := live.Of(func() s.Color {
								switch {
								case active():
									return p.AccentOnContainer
								case done():
									return p.SuccessOnContainer
								}
								return tones.Secondary
							})
							pill := ui.ButtonBase().Key(fmt.Sprintf("dev-wiz-step-%s-%d", surfID, idx)).
								Style(s.Height(24), s.Padding(0, 9), s.Radius(12), s.Gap(5), s.Align(s.Center), s.Background(bg)).Label(lbl).Disabled(live.Of(func() bool { return !canClick() }))
							pill.Children(func() {
								ui.Textf("%d. %s", idx+1, lbl).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(fg), s.SingleLine(true))
							})
							pill.OnClick(func() {
								st.WizardStep = idx
								ctrl.host.InvalidateAllWindows()
							})
						}
					})

					ctrl.renderHostUpdatesBanner(args)

					ui.Column().Style(s.Width(s.Fill), s.Radius(13), s.Padding(16), s.Gap(12), s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(surf.PopoverBorder)).Children(func() {
						live.View(func() {
							switch live.Read(func() int { return st.WizardStep }) {
							case 0:
								ctrl.renderWizardStep0(args)
							case 1:
								ctrl.renderWizardStep1(args)
							case 2:
								ctrl.renderWizardStep2(args)
							}
						})

						live.Show(func() bool { return st.opErr != "" }, func() {
							ui.Box().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(8), s.Background(p.DangerContainer)).Children(func() {
								ui.Text(live.Of(func() string { return st.opErr })).Style(s.FontSize(kit.FontLabel), s.TextColor(p.DangerOnContainer)).Selectable()
							})
						})
					})

					ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
						live.Show(func() bool { return st.WizardStep > 0 }, func() {
							backBtn := kit.SettingsButton("dev-wiz-back-"+surfID, p, tx.DevBack())
							backBtn.OnClick(func() {
								st.WizardStep--
								ctrl.host.InvalidateAllWindows()
							})
						})
						ui.Box().Style(s.Grow(1))
						live.Show(func() bool { return st.WizardStep < 2 }, func() {
							nextDisabled := live.Of(func() bool { return st.WizardStep == 0 && (!hubReady() || hubBusy() || st.pendingOp == "hub") })
							nextBtn := kit.SettingsPrimaryButton("dev-wiz-next-"+surfID, p, tx.DevContinue()).Disabled(nextDisabled)
							nextBtn.OnClick(func() {
								st.WizardStep++
								if st.WizardStep == 1 {
									ctrl.refreshListAsync(sid, kongproto.ListInput{})
								}
								ctrl.host.InvalidateAllWindows()
							})
						}, func() {
							doneBtn := kit.SettingsPrimaryButton("dev-wiz-done-"+surfID, p, tx.DevFinish()).
								Disabled(live.Of(func() bool { return st.pendingOp == "complete" || st.pendingOp == "agent" || !hubEnabled() }))
							doneBtn.OnClick(func() {
								done := true
								ctrl.configureAsync(sid, "complete", kongproto.ConfigureInput{OnboardingCompleted: &done}, func(ok bool) {
									if ok {
										ctrl.refreshListAsync(sid, kongproto.ListInput{})
									}
								})
							})
						})
					})
				})
			})
		})
	})
}

func (ctrl *Controller) renderWizardHubStatus(args panelArgs) {
	t := args.t
	p := args.p
	tones := args.tones
	surf := args.surf
	tx := args.tx
	surfID := args.surfID
	sid := args.sid
	st := live.Of(args.st)
	if !args.hubEnabled {
		return
	}
	live.Show(func() bool { return args.hubBusy || st().pendingOp == "hub" }, func() {
		detail := live.Of(func() string {
			detail := strings.TrimSpace(st().state.HostStatusDetail)
			if detail == "" {
				if st().state.HostStatus == kongproto.HostStatusInstalling {
					detail = tx.DevStatusInstalling()
				} else {
					detail = tx.DevStatusStarting()
				}
			}
			return detail
		})
		ui.Row().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(8), s.Gap(8), s.Align(s.Center), s.Background(surf.SegmentTrackBg)).Children(func() {
			kit.RenderPixelOrbitSpinner(13, t.Dark, p, kit.MotionContextDisabled())
			ui.Text(detail).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary), s.Grow(1))
		})
	}, func() {
		if args.hubReady {
			ui.Row().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(8), s.Gap(8), s.Align(s.Center), s.Background(p.SuccessContainer.Alpha(0.55))).Children(func() {
				kit.StatusDoneIcon.StandardView(p.SuccessOnContainer).Style(s.NoShrink(true))
				ui.Text(tx.DevStatusReady()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.SuccessOnContainer))
			})
			return
		}
		if live.Read(func() bool { return st().state.HostStatus == kongproto.HostStatusFailed }) {
			ui.Column().Style(s.Width(s.Fill), s.Padding(10), s.Radius(8), s.Gap(8), s.Background(p.DangerContainer)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					kit.StatusErrorIcon.StandardView(p.DangerOnContainer).Style(s.NoShrink(true))
					ui.Text(tx.DevStatusFailed()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.DangerOnContainer))
				})
				live.Show(func() bool { return strings.TrimSpace(st().state.HostStatusDetail) != "" }, func() {
					ui.Text(live.Of(func() string { return st().state.HostStatusDetail })).Style(s.FontSize(kit.FontLabel), s.TextColor(p.DangerOnContainer)).Selectable()
				})
				retryBtn := kit.SettingsButton("dev-wiz-hub-retry-"+surfID, p, tx.DevRetry())
				retryBtn.OnClick(func() {
					ctrl.refreshListAsync(sid, kongproto.ListInput{RetryHostID: kongproto.LocalHostID})
				})
			})
		}
	})
}

func (ctrl *Controller) renderHostUpdatesBanner(args panelArgs) {
	t := args.t
	p := args.p
	tones := args.tones
	surf := args.surf
	tx := args.tx
	surfID := args.surfID
	sid := args.sid
	st := live.Of(args.st)
	live.Show(func() bool { return st().state.HostStatus != kongproto.HostStatusDisabled }, func() {
		for _, h := range live.Read(func() []kongproto.HostSummary { return st().state.Hosts }) {
			hs := live.Of(func() kongproto.HostStatusEntry { return st().state.HostStatuses[h.ID] })
			if live.Read(func() bool {
				return hs().Status != kongproto.HostStatusInstalling && hs().Status != kongproto.HostStatusStarting && hs().Status != kongproto.HostStatusFailed
			}) {
				continue
			}
			hostID := h.ID
			hostLbl := strings.TrimSpace(kit.FirstDisplayHostLabel(h.Label))
			if hostID == kongproto.LocalHostID || hostLbl == "" {
				hostLbl = tx.DevHostLocal()
			}
			failed := live.Of(func() bool { return hs().Status == kongproto.HostStatusFailed })
			detail := live.Of(func() string {
				detail := strings.TrimSpace(hs().Detail)
				if detail == "" {
					switch hs().Status {
					case kongproto.HostStatusInstalling:
						detail = tx.DevHostToolsInstalling()
					case kongproto.HostStatusStarting:
						detail = tx.DevHostToolsStarting()
					default:
						detail = tx.DevHostStartFailed()
					}
				}
				return detail
			})
			bg := live.Of(func() s.Color {
				if failed() {
					return p.DangerContainer
				}
				return surf.SegmentTrackBg.Alpha(0.7)
			})
			border := live.Of(func() s.Color {
				if failed() {
					return p.Danger.Alpha(0.35)
				}
				return surf.PopoverBorder.Alpha(0.6)
			})
			titleFg := live.Of(func() s.Color {
				if failed() {
					return p.DangerOnContainer
				}
				return p.Text
			})
			bodyFg := live.Of(func() s.Color {
				if failed() {
					return p.DangerOnContainer.Alpha(0.92)
				}
				return tones.Secondary
			})
			ui.Row().Key("dev-hostupd-"+surfID+"-"+hostID).Style(s.Width(s.Fill), s.Padding(10), s.Radius(9), s.Gap(9), s.Align(s.Start), s.Background(bg), s.BorderWidth(0.5), s.BorderColor(border)).Children(func() {
				live.Show(failed, func() {
					kit.StatusErrorIcon.StandardView(p.DangerOnContainer).Style(s.NoShrink(true))
				}, func() {
					kit.RenderPixelOrbitSpinner(13, t.Dark, p, kit.MotionContextDisabled())
				})
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
					ui.Text(hostLbl).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(titleFg))
					ui.Text(detail).Style(s.FontSize(kit.FontLabel), s.TextColor(bodyFg)).Selectable()
					live.Show(failed, func() {
						ui.Text(tx.DevHostRetryHint()).Style(s.FontSize(kit.FontCaption), live.Style(func() s.Attr { return s.TextColor(bodyFg().Alpha(0.85)) }))
					})
				})
				live.Show(func() bool { return failed() && st().state.SupportsHostRetry }, func() {
					lbl := live.Of(func() string {
						if st().pendingOp == "list" {
							return tx.DevRetrying()
						}
						return tx.DevRetry()
					})
					retBtn := kit.SettingsButton("dev-hostupd-retry-"+surfID+"-"+hostID, p, live.Read(lbl)).
						Disabled(live.Of(func() bool { return st().pendingOp == "list" }))
					retBtn.OnClick(func() {
						ctrl.refreshListAsync(sid, kongproto.ListInput{RetryHostID: hostID})
					})
				})
			})
		}
	})
}

func (ctrl *Controller) renderWorkspace(args panelArgs) {
	t := args.t
	p := args.p
	tones := args.tones
	surf := args.surf
	tx := args.tx
	rpID := args.rpID
	surfID := args.surfID
	title := args.title
	view := args.view
	menus := args.menus
	anchorID := args.anchorID
	sid := args.sid
	threadID := args.threadID
	st := live.Of(args.st)
	target := live.Of(func() TargetRef { return *view.DeviceTarget })
	live.Sync(func() {
		if view.DeviceViewID == "" {
			ctrl.nextViewSeq++
			view.DeviceViewID = fmt.Sprintf("dev-rp-%s-%d", surfID, ctrl.nextViewSeq)
		}
		if view.DevicePresentation == "" {
			view.DevicePresentation = "phone"
		}
		if target().Name != "" && title != nil && *title != target().Name {
			*title = target().Name
		}
	})
	devKey := live.Of(func() string { return target().HostID + "\x00" + target().DeviceID })
	type device struct{ host, id string }
	live.Ask(func() device {
		if !ctrl.host.HasControlBackendFor(sid) {
			return device{}
		}
		return device{target().HostID, target().DeviceID}
	}, func(dev device) { ctrl.RefreshDetailAsync(sid, dev.host, dev.id, false) })

	detail := live.Of(func() *kongproto.DeviceDetail { return st().Details[devKey()] })
	fgApp := live.Of(func() *kongproto.ForegroundApp {
		fgApp := st().foregrounds[devKey()]
		if fgApp == nil && detail() != nil {
			fgApp = detail().ForegroundApp
		}
		return fgApp
	})
	now := live.Of(func() ViewerLiveState { return ctrl.viewerState[view.DeviceViewID] })

	ui.Row().Key("dev-ws-"+surfID).Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0)).Children(func() {
		ui.Box().Key("dev-stage-"+surfID).Style(s.Grow(1), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
			wv := live.Read(func() *mygo.WebView {
				return ctrl.ensureWebView(ctrl.host.MainWindow(), ensureWebViewOpts{
					cur: &view.DeviceView, curURL: &view.DeviceViewURL, curTheme: &view.DeviceViewTheme,
					viewID: view.DeviceViewID, target: target, dark: t.Dark, accentHex: uiColorHex(p.Accent),
				})
			})
			ui.Box().Key("dev-stage-canvas-"+surfID).Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 48, 0, 0)).Children(func() {
				live.Show(func() bool { return wv != nil }, func() {
					kit.RenderResizeSmoothWebView("dev-stage-wv-"+surfID, wv, kit.ResizeSmoothWebViewOpts{
						Background: p.SurfaceSubtle,
						BackSwipe:  true,
					}).Style(s.Width(s.Fill), s.Height(s.Fill))
				}, func() {
					ui.Column().Key("dev-stage-fallback-"+surfID).Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(24), s.Gap(8), s.Background(p.SurfaceSubtle)).Children(func() {
						kit.RpDeviceIcon.StandardView(p.Accent)
						ui.Text(live.Of(func() string { return target().Name })).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
						platLbl := live.Of(func() string {
							if target().Platform == kongproto.PlatformAndroid {
								return "Android"
							}
							return "iOS"
						})
						modeLbl := live.Of(func() string {
							if view.DevicePresentation == "flat" {
								return tx.DevViewFlat()
							}
							return tx.DevView3D()
						})
						ui.Textf("%s · %s", platLbl(), modeLbl()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary))
						live.Show(func() bool { return now().Detail != "" }, func() {
							ui.Text(live.Of(func() string { return now().Detail })).Style(s.FontSize(kit.FontCaption), s.TextColor(tones.Tertiary))
						})
					})
				})
			})

			live.Show(func() bool {
				return wv != nil && (now().Status == "error" || (now().Status != "" && now().Status != "streaming"))
			}, func() {
				bg := live.Of(func() s.Color {
					if now().Status == "error" {
						return p.DangerContainer
					}
					return surf.PopoverBg
				})
				fg := live.Of(func() s.Color {
					if now().Status == "error" {
						return p.DangerOnContainer
					}
					return tones.Secondary
				})
				msg := live.Of(func() string {
					if now().Status == "error" {
						return firstNonEmpty(now().Detail, tx.DevStreamError())
					}
					return tx.DevStreamConnecting()
				})
				ui.Row().Style(s.Position(s.Absolute), s.Left(10), s.Top(10), s.Padding(4, 9), s.Radius(8), s.Gap(6), s.Align(s.Center), s.Background(bg), s.BorderWidth(0.5), s.BorderColor(surf.PopoverBorder)).Children(func() {
					live.Show(func() bool { return now().Status != "error" }, func() {
						kit.RenderPixelOrbitSpinner(11, t.Dark, p, kit.MotionContextDisabled())
					})
					ui.Text(msg).Style(s.FontSize(kit.FontCaption), s.TextColor(fg), s.SingleLine(true))
				})
			})

			ctrl.renderControlsRail(controlsRailArgs{
				t: t, p: p, tones: tones, surf: surf, tx: tx, rpID: rpID,
				surfID: surfID, title: title, view: view, menus: menus,
				anchorID: anchorID, sid: sid, threadID: threadID,
				target: target, detail: detail, live: now, st: st,
			})
		})

		live.Show(func() bool { return view.DeviceToolsOpen }, func() {
			if surf.HeaderHairline.A > 0 {
				ui.Box().Style(s.Width(0.5), s.Height(s.Fill), s.NoShrink(true), s.Background(surf.HeaderHairline))
			}
			ctrl.renderToolsDrawer(panelArgs{
				available: live.Just(false),
				reason:    live.Just(""),
				t:         t, p: p, tones: tones, surf: surf, tx: tx,
				surfID: surfID, title: title, view: view, menus: menus,
				sid: sid, target: target, detail: detail, fgApp: fgApp, st: st,
			})
		})
	})
}

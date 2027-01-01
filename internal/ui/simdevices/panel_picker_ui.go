package simdevices

import (
	"sort"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func (ctrl *Controller) renderPlatformCard(args panelArgs) {
	p := args.p
	tones := args.tones
	surf := args.surf
	tx := args.tx
	key := args.key
	title := args.label
	available := live.Of(args.available)
	reason := live.Of(args.reason)
	ui.Column().Key("dev-plat-"+key).Style(s.Width(s.Fill), s.Padding(10, 12), s.Radius(9), s.Gap(4), s.Background(surf.SegmentTrackBg.Alpha(0.55)), s.BorderWidth(0.5), s.BorderColor(surf.PopoverBorder.Alpha(0.6))).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			kit.RpDeviceIcon.StandardView(func() s.Color {
				if available() {
					return p.Success
				}
				return tones.Tertiary
			}()).Style(s.NoShrink(true))
			ui.Text(title).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.Grow(1))
			live.Show(available, func() {
				kit.AgentReqPillBadge(p.SuccessContainer, s.Color{}, p.SuccessOnContainer, tx.DevPlatformReady(), false)
			}, func() {
				kit.AgentReqPillBadge(surf.SegmentTrackBg, s.Color{}, tones.Tertiary, tx.DevPlatformUnavailable(), false)
			})
		})
		live.Show(func() bool { return !available() && strings.TrimSpace(reason()) != "" }, func() {
			ui.Text(reason).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary)).Selectable()
		})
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

func (ctrl *Controller) renderPickerWarnings(args panelArgs, hostLabelByID map[string]string) {
	t := args.t
	p := args.p
	tones := args.tones
	surf := args.surf
	tx := args.tx
	surfID := args.surfID
	sid := args.sid
	st := live.Of(args.st)
	live.View(func() {
		for _, h := range live.Read(func() []kongproto.HostSummary { return st().state.Hosts }) {
			hs := live.Of(func() kongproto.HostStatusEntry { return st().state.HostStatuses[h.ID] })
			inc := live.Of(func() []kongproto.Platform { return incompletePlatforms(hs()) })
			if live.Read(func() bool { return len(inc()) == 0 || st().dismissedWarn[h.ID] == hs().Detail }) {
				return
			}
			hostID := h.ID
			hostLbl := hostLabelByID[h.ID]
			if hostLbl == "" {
				hostLbl = tx.DevicesUnnamed()
			}
			detail := live.Of(func() string { return hs().Detail })
			names := live.Of(func() []string {
				var names []string
				for _, pl := range inc() {
					if pl == kongproto.PlatformIOS {
						names = append(names, "iOS")
					} else {
						names = append(names, "Android")
					}
				}
				return names
			})
			warnCard := ui.Column().Key("dev-warn-"+hostID).Style(s.Width(s.Fill), s.Padding(7, 8, 7, 10), s.Gap(6))
			warnStyle := kit.ApplyNoticeSurface(warnCard, kit.NoticeSurfaceOpts{
				Palette:    p,
				CardBorder: surf.PopoverBorder,
				BaseBg:     surf.PopoverBg,
				Tone:       kit.NoticeToneWarning,
				Radius:     12,
				Flat:       true,
			})
			warnCard.Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(7), s.Align(s.Center)).Children(func() {
					kit.StatusErrorIcon.StandardView(p.WarningOnContainer).Style(s.NoShrink(true))
					ui.Text(live.Of(func() string { return tx.DevDiscoveryIncompleteFmt(hostLbl, strings.Join(names(), ", ")) })).
						Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(warnStyle.Text), s.Grow(1), s.MinWidth(0))
					kit.NoticeCloseButton(p, tx.DevDismiss(), tones.Secondary, func() {
						st().dismissedWarn[hostID] = detail()
						ctrl.host.InvalidateAllWindows()
					})
				})
				ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6), s.Align(s.Center), s.Justify(s.End), s.Wrap(true)).Children(func() {
					live.Show(func() bool { return detail() != "" }, func() {
						kit.NoticeActionButton(kit.NoticeActionButtonOpts{
							Palette:    p,
							CardBorder: surf.PopoverBorder,
							Key:        "dev-warn-det-" + hostID,
							Label:      tx.DevWarningDetails(),
							Variant:    kit.NoticeActionNeutral,
							OnClick: func() {
								if st().warnPopoverID == hostID {
									st().warnPopoverID = ""
								} else {
									st().warnPopoverID = hostID
								}
								ctrl.host.InvalidateAllWindows()
							},
						})
					})
					kit.NoticeActionButton(kit.NoticeActionButtonOpts{
						Palette:    p,
						CardBorder: surf.PopoverBorder,
						Key:        "dev-warn-retry-" + hostID,
						Label:      tx.DevRetry(),
						Variant:    kit.NoticeActionWarningTint,
						OnClick: func() {
							ctrl.refreshListAsync(sid, kongproto.ListInput{RetryHostID: hostID})
						},
					})
				})
				live.Show(func() bool { return st().warnPopoverID == hostID && detail() != "" }, func() {
					ui.Text(detail).Style(s.FontSize(kit.FontCaption), s.TextColor(warnStyle.Text.Alpha(0.9))).Selectable()
				})
			})
		}
	})

	ui.For(live.Of(func() []kongproto.BootingDevice { return st().state.BootingDevices }), func(bd kongproto.BootingDevice) string { return "dev-booting-" + bd.HostID + "-" + bd.ID }, func(bd kongproto.BootingDevice) {
		bootRow := ui.Row().Key("dev-booting-"+bd.HostID+"-"+bd.ID).Style(s.Width(s.Fill), s.Padding(7, 10), s.Gap(8), s.Align(s.Center))
		bootStyle := kit.ApplyNoticeSurface(bootRow, kit.NoticeSurfaceOpts{
			Palette:    p,
			CardBorder: surf.PopoverBorder,
			BaseBg:     surf.PopoverBg,
			Tone:       kit.NoticeToneAccent,
			Radius:     12,
			Flat:       true,
		})
		bootRow.Children(func() {
			kit.RenderPixelOrbitSpinner(12, t.Dark, p, kit.MotionContextDisabled())
			ui.Text(tx.DevBootingFmt(bd.Name)).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(bootStyle.Text), s.Grow(1), s.MinWidth(0))
		})
	})

	live.Show(func() bool { return st().opErr != "" }, func() {
		errRow := ui.Row().Key("dev-operr-"+surfID).Style(s.Width(s.Fill), s.Padding(7, 8, 7, 10), s.Gap(8), s.Align(s.Center))
		errStyle := kit.ApplyNoticeSurface(errRow, kit.NoticeSurfaceOpts{
			Palette:    p,
			CardBorder: surf.PopoverBorder,
			BaseBg:     surf.PopoverBg,
			Tone:       kit.NoticeToneDanger,
			Radius:     12,
			Flat:       true,
		})
		errRow.Children(func() {
			kit.StatusErrorIcon.StandardView(p.DangerOnContainer).Style(s.NoShrink(true))
			ui.Text(live.Of(func() string { return st().opErr })).Style(s.FontSize(kit.FontLabel), s.TextColor(errStyle.Text), s.Grow(1), s.MinWidth(0)).Selectable()
			kit.NoticeCloseButton(p, tx.DevDismiss(), tones.Secondary, func() {
				st().opErr = ""
				ctrl.host.InvalidateAllWindows()
			})
		})
	})
}

func (ctrl *Controller) renderPickerGroup(
	args panelArgs, hostLabelByID map[string]string, groupKey, title string, list []kongproto.DeviceSummary,
) {
	if len(list) == 0 {
		return
	}
	p := args.p
	tones := args.tones
	surf := args.surf
	tx := args.tx
	sid := args.sid
	threadID := args.threadID
	st := live.Of(args.st)
	ui.Text(title).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(tones.Secondary), s.Padding(2, 2))
	ui.Column().Key("dev-grp-"+groupKey).Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		for _, item := range list {
			dev := item
			devKey := dev.HostID + "\x00" + dev.ID
			pending := live.Of(func() bool { return st().pendingDeviceID == devKey })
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

			ui.Row().Key("dev-row-"+dev.HostID+"-"+dev.ID).Style(s.Width(s.Fill), s.MinHeight(44), s.Padding(6, 10), s.Radius(9), s.Gap(9), s.Align(s.Center), s.Background(surf.SegmentTrackBg.Alpha(0.5)), s.BorderWidth(0.5), s.BorderColor(surf.PopoverBorder.Alpha(0.35))).Children(func() {
				dotColor := tones.Tertiary.Alpha(0.45)
				if dev.Booted {
					dotColor = p.Success
				}
				kit.RenderStatusDot(7, dotColor)
				kit.RpDeviceIcon.StandardView(func() s.Color {
					if dev.Booted {
						return p.Accent
					}
					return tones.Secondary
				}()).Style(s.NoShrink(true))
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Text(dev.Name).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"))
					ui.Text(meta).Style(s.FontSize(kit.FontCaption), s.TextColor(tones.Tertiary), s.SingleLine(true), s.Ellipsis("…"))
				})

				actLabel, btnBg, btnFg := tx.DevStart(), surf.SegmentTrackBg, p.Text
				if dev.Booted {
					actLabel, btnBg, btnFg = tx.DevOpen(), p.AccentContainer, p.AccentOnContainer
				}
				actBtn := ui.ButtonBase().Key("dev-open-"+dev.HostID+"-"+dev.ID).
					Style(s.Height(26), s.Padding(0, 10), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.Gap(5), s.NoShrink(true), s.Background(btnBg)).Label(actLabel + " " + dev.Name).Disabled(live.Of(func() bool { return st().pendingDeviceID != "" }))
				actBtn.Children(func() {
					label := ui.Text(actLabel).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(btnFg), s.SingleLine(true))
					live.Show(pending, func() {
						kit.SpinnerOverLabel(label, 12, p, func() bool { return kit.MotionContextDisabled() })
					})
				})
				actBtn.OnClick(func() {
					ctrl.openForSurfaceAsync(args.title, args.view, sid, threadID, dev)
				})
			})
		}
	})
}

func (ctrl *Controller) renderPicker(args panelArgs) {
	t := args.t
	p := args.p
	tones := args.tones
	surf := args.surf
	tx := args.tx
	surfID := args.surfID
	menus := args.menus
	sid := args.sid
	st := live.Of(args.st)
	ui.Row().Key("dev-picker-bar-"+surfID).Style(s.Width(s.Fill), s.Height(34), s.NoShrink(true), s.Padding(0, 12), s.Gap(8), s.Align(s.Center)).Children(func() {
		kit.RpDeviceIcon.StandardView(p.Accent).Style(s.NoShrink(true))
		ui.Text(tx.RpSurfaceDevice()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))

		setBtn := ui.ButtonBase().Key("dev-picker-settings-"+surfID).Style(s.Width(24), s.Height(24), s.Radius(5), s.Align(s.Center), s.Justify(s.Center)).
			Label(tx.DevOpenSettings()).Tooltip(tx.DevOpenSettings())
		setBtn.Style(s.Hover(s.Background(p.Hover)))
		setBtn.Children(func() { kit.SettingsIcon.ActionView(tones.Secondary) })
		setBtn.OnClick(func() {
			ctrl.host.OpenMobileDevicesOn(sid)
		})

		refBtn := ui.ButtonBase().Key("dev-picker-refresh-"+surfID).Style(s.Width(24), s.Height(24), s.Radius(5), s.Align(s.Center), s.Justify(s.Center)).
			Label(tx.DevRefreshDevices()).Tooltip(tx.DevRefreshDevices()).Disabled(live.Of(func() bool { return st().pendingOp == "list" }))
		refBtn.Style(s.Hover(s.Background(p.Hover)))
		refBtn.Children(func() {
			live.Show(func() bool { return st().pendingOp == "list" }, func() {
				kit.RenderPixelOrbitSpinner(12, t.Dark, p, kit.MotionContextDisabled())
			}, func() {
				kit.RefreshIcon.ActionView(tones.Secondary)
			})
		})
		refBtn.OnClick(func() {
			ctrl.refreshListAsync(sid, kongproto.ListInput{})
		})
	})
	if surf.HeaderHairline.A > 0 {
		ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.NoShrink(true), s.Background(surf.HeaderHairline))
	}

	hostLabelByID := live.Of(func() map[string]string {
		hostLabelByID := make(map[string]string, len(st().state.Hosts))
		for _, h := range st().state.Hosts {
			lbl := strings.TrimSpace(kit.FirstDisplayHostLabel(h.Label))
			if h.ID == kongproto.LocalHostID || lbl == "" {
				lbl = tx.DevHostLocal()
			}
			hostLabelByID[h.ID] = lbl
		}
		return hostLabelByID
	})

	ui.ScrollView().Key("dev-picker-scroll-"+surfID).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).
		TrackScroll(&menus.DevicePickerScroll).ScrollbarAxes(false, true).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(12), s.Gap(10)).Children(func() {
			ctrl.renderHostUpdatesBanner(args)
			live.View(func() {
				ctrl.renderPickerWarnings(args, live.Read(hostLabelByID))
			})

			iosDevs, andDevs := live.Two(func() ([]kongproto.DeviceSummary, []kongproto.DeviceSummary) {
				var iosDevs, andDevs []kongproto.DeviceSummary
				for _, d := range st().state.Devices {
					if d.Platform == kongproto.PlatformIOS {
						iosDevs = append(iosDevs, d)
					} else {
						andDevs = append(andDevs, d)
					}
				}
				return iosDevs, andDevs
			})
			sortDeviceGroup := func(list []kongproto.DeviceSummary) {
				sort.Slice(list, func(i, j int) bool {
					if list[i].Booted != list[j].Booted {
						return list[i].Booted
					}
					return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name)
				})
			}
			live.Sync(func() {
				sortDeviceGroup(iosDevs())
				sortDeviceGroup(andDevs())
			})

			live.View(func() {
				ctrl.renderPickerGroup(args, live.Read(hostLabelByID), "ios", tx.DevGroupIOS(), live.Read(iosDevs))
				ctrl.renderPickerGroup(args, live.Read(hostLabelByID), "android", tx.DevGroupAndroid(), live.Read(andDevs))
			})

			andAvail := live.Of(func() bool {
				andAvail, _ := aggregatePlatformAvailability(st().state.Hosts, kongproto.PlatformAndroid)
				return andAvail
			})
			live.Show(func() bool { return andAvail() && len(andDevs()) == 0 && len(iosDevs()) > 0 }, func() {
				ui.Box().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(8), s.Background(surf.SegmentTrackBg.Alpha(0.45))).Children(func() {
					ui.Text(tx.DevNoAndroidAVDHint()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary))
				})
			})

			live.Show(func() bool { return len(iosDevs()) == 0 && len(andDevs()) == 0 && len(st().state.BootingDevices) == 0 }, func() {
				ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(32, 16), s.Gap(10)).Children(func() {
					kit.RenderEmptyMark(p)
					ui.Text(tx.DevNoDevicesFound()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(tones.Secondary), s.TextAlign(s.Center))
					ui.Text(tx.DevNoDevicesDesc()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Tertiary), s.TextAlign(s.Center))
					ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
						ref := kit.SettingsPrimaryButton("dev-empty-refresh-"+surfID, p, tx.DevRefreshDevices()).
							Disabled(live.Of(func() bool { return st().pendingOp == "list" }))
						ref.OnClick(func() {
							ctrl.refreshListAsync(sid, kongproto.ListInput{})
						})
						set := kit.SettingsButton("dev-empty-settings-"+surfID, p, tx.DevOpenSettings())
						set.OnClick(func() {
							ctrl.host.OpenMobileDevicesOn(sid)
						})
					})
				})
			})
		})
	})
}

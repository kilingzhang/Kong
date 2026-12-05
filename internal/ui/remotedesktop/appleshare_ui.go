package remotedesktop

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (r *Controller) renderRDAppleShareAuthStage(c *ui.Context, p kit.Palette, ch rdChromePalette, tx locales.Messages, closePanel func()) {
	st := r.remoteDesktopState()
	as := st.ensureApple()
	c.OnShortcut(0, ui.KeyEscape, func() {
		if closePanel != nil {
			closePanel()
		}
	})
	ui.Box(c.Key("rd-appleshare-auth-stage")).Grow(1).FillWidth().Center().Padding(24).Children(func() {
		ui.Column(c).Width(420).MaxWidth(420).Padding(22).Gap(14).Radius(16).
			Background(ch.popBg).Border(1, ch.popBorder).
			Shadow(0, 18, 42, 0, ui.RGBA(0, 0, 0, 0.45)).Children(func() {
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, tx.RemoteDesktopAppleShareAuthTitle()).FontSize(16).FontWeight(600).TextColor(ch.fgPrimary)
				ui.Text(c, tx.RemoteDesktopAppleShareAuthDetail()).FontSize(12.5).TextColor(ch.fgMuted).MaxLines(3)
			})

			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, tx.RemoteDesktopAppleShareAddrLabel()).FontSize(12).FontWeight(500).TextColor(ch.fgMuted)
				kit.SettingsTextField(c, "rd-as-addr", &as.addr, tx.RemoteDesktopAppleShareAddrLabel(), "mac-studio.local:5900", 0).
					FillWidth()
			})

			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, tx.RemoteDesktopAppleShareUserLabel()).FontSize(12).FontWeight(500).TextColor(ch.fgMuted)
				kit.SettingsTextField(c, "rd-as-user", &as.user, tx.RemoteDesktopAppleShareUserLabel(), tx.RemoteDesktopAppleShareUserPlaceholder(), 0).
					FillWidth()
			})

			submitAuth := func() {
				r.startAppleShareConnect(st, false)
			}
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, tx.RemoteDesktopAppleSharePasswordLabel()).FontSize(12).FontWeight(500).TextColor(ch.fgMuted)
				kit.SettingsTextField(c, "rd-as-pass", &as.password, tx.RemoteDesktopAppleSharePasswordLabel(), tx.RemoteDesktopAppleSharePasswordPlaceholder(), 0).
					FillWidth().Password().AutoFocus().OnSubmit(submitAuth)
			})

			ui.Column(c).FillWidth().Gap(8).Children(func() {
				saveKC := as.saveInKeychain
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.RemoteDesktopAppleShareSaveKeychain()).Grow(1).FontSize(12).TextColor(ch.fgMuted).SingleLine().Ellipsis("…")
					kit.SettingsSwitchKeyed(c.Key("rd-as-keychain"), &saveKC).OnChange(func() {
						as.saveInKeychain = saveKC
						r.host.InvalidateAllWindows()
					})
				})
				hpEnabled := !as.highPerfDisabled
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.RemoteDesktopAppleShareHighPerf()).Grow(1).FontSize(12).TextColor(ch.fgMuted).SingleLine().Ellipsis("…")
					kit.SettingsSwitchKeyed(c.Key("rd-as-hp"), &hpEnabled).OnChange(func() {
						as.highPerfDisabled = !hpEnabled
						r.host.InvalidateAllWindows()
					})
				})
				vDisp := as.virtualDisplay
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.RemoteDesktopVirtualDisplay()).Grow(1).FontSize(12).TextColor(ch.fgMuted).SingleLine().Ellipsis("…")
					kit.SettingsSwitchKeyed(c.Key("rd-as-vdisplay"), &vDisp).OnChange(func() {
						as.virtualDisplay = vDisp
						r.host.InvalidateAllWindows()
					})
				})
			})

			if as.authErr != "" {
				ui.Box(c).FillWidth().Padding(8, 10).Radius(8).
					Background(ch.dangerBg).Border(0.5, ch.dangerBorder).Children(func() {
					ui.Text(c, as.authErr).FontSize(12).TextColor(ch.danger).MaxLines(3).Selectable()
				})
			}

			canSubmit := strings.TrimSpace(as.addr) != "" && strings.TrimSpace(as.user) != "" && as.password != "" && !as.connecting
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				if rec := r.remoteHostRecord(st.recordID); len(rec.Endpoints) > 0 {
					swBtn := ui.ButtonBase(c.Key("rd-as-switch-kong")).Height(32).Padding(0, 12).Radius(8).Center().
						Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(tx.RemoteDesktopSwitchToKong())
					if swBtn.Hovered() {
						swBtn.Background(ch.pillHover)
					}
					swBtn.Children(func() {
						ui.Text(c, tx.RemoteDesktopSwitchToKong()).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
					})
					swBtn.OnClick(func() {
						r.switchRemoteDesktopMode(kongproto.RemoteDesktopModeKong)
					})
				}
				ui.Spacer(c)
				if closePanel != nil {
					clsBtn := ui.ButtonBase(c.Key("rd-as-close")).Height(32).Padding(0, 12).Radius(8).Center().
						Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(tx.RemoteDesktopClose())
					if clsBtn.Hovered() {
						clsBtn.Background(ch.pillHover)
					}
					clsBtn.Children(func() {
						ui.Text(c, tx.RemoteDesktopClose()).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
					})
					clsBtn.OnClick(closePanel)
				}
				conBtn := kit.SettingsPrimaryButton(c, "rd-as-connect", p, tx.RemoteDesktopAppleShareConnect()).
					MinHeight(32).Disabled(!canSubmit).OnClick(submitAuth)
				_ = conBtn
			})
		})
	})
}

func (r *Controller) renderRDConnectionModeSwitch(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, mobile bool) {
	pref := st.applePreferredMode()
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Text(c, tx.RemoteDesktopConnModeLabel()).FontSize(11).FontWeight(500).TextColor(ch.fgMuted)
		ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(9).Background(ch.pillBg).Children(func() {
			items := []struct {
				key    string
				label  string
				mode   kongproto.RemoteDesktopMode
				active bool
			}{
				{"rd-cm-auto", tx.RemoteDesktopConnModeAuto(), kongproto.RemoteDesktopModeAuto, pref == kongproto.RemoteDesktopModeAuto},
				{"rd-cm-kong", tx.RemoteDesktopConnModeKong(), kongproto.RemoteDesktopModeKong, pref == kongproto.RemoteDesktopModeKong},
				{"rd-cm-apple", tx.RemoteDesktopConnModeAppleShare(), kongproto.RemoteDesktopModeAppleShare, pref == kongproto.RemoteDesktopModeAppleShare},
			}
			for _, it := range items {
				h := float32(26)
				fs := float32(11)
				if mobile {
					h = 34
					fs = 12
				}
				btn := ui.ButtonBase(c.Key(it.key)).Grow(1).Height(h).Radius(7).Center().
					Label(it.label).AccessSelected(it.active)
				fg := ch.fgMuted
				if it.active {
					btn.Background(ch.accent)
					fg = ui.Hex("#FFFFFF")
				} else if btn.Hovered() {
					btn.Background(ch.pillHover)
					fg = ch.fgPrimary
				}
				btn.Children(func() {
					ui.Text(c, it.label).FontSize(fs).FontWeight(500).TextColor(fg).SingleLine().Ellipsis("…")
				})
				targetMode := it.mode
				btn.OnClick(func() {
					r.switchRemoteDesktopMode(targetMode)
				})
			}
		})
	})
}

func (r *Controller) renderRDAppleShareInfoControls(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	as := st.ensureApple()
	ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)
	hpEnabled := !as.highPerfDisabled
	hpRow := ui.ButtonBase(c.Key("rd-as-info-hp")).FillWidth().Height(28).Padding(0, 6).Radius(7).
		AlignItems(ui.Center).Label(tx.RemoteDesktopAppleShareHighPerf()).AccessSelected(hpEnabled)
	if hpRow.Hovered() {
		hpRow.Background(ch.pillHover)
	}
	hpRow.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.RemoteDesktopAppleShareHighPerf()).Grow(1).FontSize(12).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
			trackCol := ch.pillBg
			knobAlign := ui.Start
			if hpEnabled {
				trackCol = ch.emerald
				knobAlign = ui.End
			}
			ui.Row(c).Size(28, 16).Padding(2).Radius(8).Background(trackCol).AlignItems(ui.Center).Justify(knobAlign).Shrink(0).Children(func() {
				ui.Box(c).Size(12, 12).Radius(6).Background(ui.Hex("#FFFFFF"))
			})
		})
	})
	hpRow.OnClick(func() {
		as.highPerfDisabled = !as.highPerfDisabled
		st.menusA.infoMenuOpen = false
		st.menusA.mobileSheetOpen = false
		r.startAppleShareConnect(st, false)
	})
	vdRow := ui.ButtonBase(c.Key("rd-as-info-vdisplay")).FillWidth().Height(28).Padding(0, 6).Radius(7).
		AlignItems(ui.Center).Label(tx.RemoteDesktopVirtualDisplay()).AccessSelected(as.virtualDisplay)
	if vdRow.Hovered() {
		vdRow.Background(ch.pillHover)
	}
	vdRow.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.RemoteDesktopVirtualDisplay()).Grow(1).FontSize(12).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
			trackCol := ch.pillBg
			knobAlign := ui.Start
			if as.virtualDisplay {
				trackCol = ch.emerald
				knobAlign = ui.End
			}
			ui.Row(c).Size(28, 16).Padding(2).Radius(8).Background(trackCol).AlignItems(ui.Center).Justify(knobAlign).Shrink(0).Children(func() {
				ui.Box(c).Size(12, 12).Radius(6).Background(ui.Hex("#FFFFFF"))
			})
		})
	})
	vdRow.OnClick(func() {
		r.toggleAppleShareVirtualDisplay(st)
	})

	ui.Row(c).FillWidth().Gap(6).Children(func() {
		r.rdPopActionBtn(c, "rd-as-full-refresh", ch, tx.RemoteDesktopAppleShareRefresh(), as.session == nil, func() {
			st.menusA.infoMenuOpen = false
			st.menusA.mobileSheetOpen = false
			r.requestAppleShareFullUpdate(st)
		})
		r.rdPopActionBtn(c, "rd-as-edit-creds", ch, tx.RemoteDesktopAppleShareCredentials(), false, func() {
			st.menusA.infoMenuOpen = false
			st.menusA.mobileSheetOpen = false
			r.openAppleShareAuthStage(st, "")
		})
	})
}

func (r *Controller) renderRDNoticeModeSwitchButton(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	if st == nil {
		return
	}
	if st.isAppleShare() {
		if rec := r.remoteHostRecord(st.recordID); len(rec.Endpoints) == 0 {
			return
		}
		btn := ui.ButtonBase(c.Key("rd-notice-switch-kong")).Height(32).Padding(0, 14).Radius(8).Center().
			Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(tx.RemoteDesktopSwitchToKong())
		if btn.Hovered() || btn.Pressed() {
			btn.Background(ch.pillHover)
		}
		btn.Children(func() {
			ui.Text(c, tx.RemoteDesktopSwitchToKong()).FontSize(12.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
		})
		btn.OnClick(func() {
			r.switchRemoteDesktopMode(kongproto.RemoteDesktopModeKong)
		})
		return
	}
	btn := ui.ButtonBase(c.Key("rd-notice-switch-appleshare")).Height(32).Padding(0, 14).Radius(8).Center().
		Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(tx.RemoteDesktopTryAppleShare())
	if btn.Hovered() || btn.Pressed() {
		btn.Background(ch.pillHover)
	}
	btn.Children(func() {
		ui.Text(c, tx.RemoteDesktopTryAppleShare()).FontSize(12.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
	})
	btn.OnClick(func() {
		r.switchRemoteDesktopMode(kongproto.RemoteDesktopModeAppleShare)
	})
}

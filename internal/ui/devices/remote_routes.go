package devices

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/transport/sshconfig"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

func (d *Controller) renderRemoteHostEndpointsSection(p kit.Palette, tx locales.Messages, st *RemoteHostsUIState) {
	live.View(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
				ui.Column().Style(s.Grow(1), s.Gap(2)).Children(func() {
					ui.Text(tx.RemoteFieldEndpoints()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text))
					supportsTargetSSH := live.Of(func() bool { return d.host.TargetSupportsSSHOutbound(d.host.EffectiveSettingsTarget()) })
					hint := live.Of(func() string {
						if !supportsTargetSSH() {
							return tx.RemoteMobileEndpointsHint()
						}
						return tx.RemoteFieldEndpointsHint()
					})
					ui.Text(hint).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Muted))
				})
				kit.SettingsButton("remote-editor-add-ep", p, tx.RemoteAddEndpoint()).
					Style(s.MinHeight(kit.WorkspaceControlSize(24))).Disabled(live.Of(func() bool { return len(st.DraftEndpoints) >= 8 })).
					OnClick(func() {
						st.DraftEndpoints = append(st.DraftEndpoints, "")
					})
			})

			endpointExample := "ssh://user@host"
			epBtnSize := kit.WorkspaceControlSize(24)
			for idx := range live.Read(func() []string { return st.DraftEndpoints }) {
				epIdx := idx
				ui.Row().Key(fmt.Sprintf("remote-ep-row-%d", epIdx)).Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Textf("%d.", epIdx+1).Style(s.Width(18), s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.NoShrink(true))
					kit.SettingsTextField(fmt.Sprintf("remote-ep-input-%d", epIdx), live.Field(func() *string { return &st.DraftEndpoints[epIdx] }),
						tx.RemoteFieldEndpoints(), endpointExample, 0).
						Style(s.Grow(1), s.MinWidth(0), live.Style(func() s.Attr { return s.Font(d.host.MonoFontFamily()) }))

					if epIdx > 0 {
						upBtn := ui.ButtonBase().Key(fmt.Sprintf("remote-ep-up-%d", epIdx)).Style(s.Width(epBtnSize), s.Height(epBtnSize), s.Radius(6), s.Align(s.Center), s.Justify(s.Center)).
							Label(tx.RemoteMoveUp()).Tooltip(tx.RemoteMoveUp())
						upBtn.Style(s.Hover(s.Background(p.Hover)))
						upBtn.Children(func() { ui.Text("↑").Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted)) })
						upBtn.OnClick(func() {
							st.DraftEndpoints[epIdx-1], st.DraftEndpoints[epIdx] = st.DraftEndpoints[epIdx], st.DraftEndpoints[epIdx-1]
						})
					}
					live.Show(func() bool { return len(st.DraftEndpoints) > 1 }, func() {
						delBtn := ui.ButtonBase().Key(fmt.Sprintf("remote-ep-del-%d", epIdx)).Style(s.Width(epBtnSize), s.Height(epBtnSize), s.Radius(6), s.Align(s.Center), s.Justify(s.Center)).
							Label(tx.RemoteRemove())
						delBtn.Style(s.Hover(s.Background(p.Hover)))
						delBtn.Children(func() { kit.CloseIcon.StandardView(p.Muted) })
						delBtn.OnClick(func() {
							st.DraftEndpoints = append(st.DraftEndpoints[:epIdx], st.DraftEndpoints[epIdx+1:]...)
						})
					})
				})
			}

		})
	})
}

func (d *Controller) renderRemoteHostAuthSection(p kit.Palette, tx locales.Messages, st *RemoteHostsUIState) {
	live.Show(func() bool { return d.host.TargetSupportsSSHOutbound(d.host.EffectiveSettingsTarget()) }, func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.Text(tx.RemoteFieldSSHAgent()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text))
			opts := live.Of(func() []kit.SelectOption {
				opts := []kit.SelectOption{
					{Value: "", Label: tx.RemoteSSHAgentDefault()},
				}
				for _, ag := range st.Agents {
					if !ag.Available && ag.SocketPath != st.DraftAgentChoice {
						continue
					}
					lbl := ag.Label
					if ag.KeyCount > 0 {
						lbl = fmt.Sprintf("%s (%d)", ag.Label, ag.KeyCount)
					}
					opts = append(opts, kit.SelectOption{Value: ag.SocketPath, Label: lbl})
				}
				opts = append(opts, kit.SelectOption{Value: sshAgentCustomOption, Label: tx.RemoteSSHAgentCustom()})
				return opts
			})
			kit.SettingsSelect(live.Field(func() *string { return &st.DraftAgentChoice }), opts).Key("remote-editor-agent").Style(s.Width(s.Fill))

			live.Show(func() bool { return st.DraftAgentChoice == sshAgentCustomOption }, func() {
				kit.SettingsTextField("remote-editor-custom-sock", live.Field(func() *string { return &st.DraftCustomSock }), tx.RemoteSSHAgentCustom(), "~/.1password/agent.sock", 0).
					Style(s.Width(s.Fill), live.Style(func() s.Attr { return s.Font(d.host.MonoFontFamily()) }))
			})
		})
	})

	d.renderRemoteHostAppleShareSection(p, tx, st)
}

func (d *Controller) renderRemoteHostAppleShareSection(p kit.Palette, tx locales.Messages, st *RemoteHostsUIState) {
	live.View(func() {
		mode := live.Read(func() string { return string(kongproto.NormalizeRemoteDesktopMode(st.AppleShare.Mode)) })
		ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			ui.Text(tx.RemoteDesktopConnModeLabel()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text))
			kit.SettingsSelect(live.Field(func() *string { return &mode }), func() []kit.SelectOption {
				return []kit.SelectOption{
					{Value: string(kongproto.RemoteDesktopModeAuto), Label: tx.RemoteDesktopConnModeAuto()},
					{Value: string(kongproto.RemoteDesktopModeKong), Label: tx.RemoteDesktopConnModeKong()},
					{Value: string(kongproto.RemoteDesktopModeAppleShare), Label: tx.RemoteDesktopConnModeAppleShare()},
				}
			}).Key("remote-editor-rd-mode").
				Style(s.Width(s.Fill)).OnChange(func() {
				st.AppleShare.Mode = kongproto.NormalizeRemoteDesktopMode(kongproto.RemoteDesktopMode(mode))
				d.host.InvalidateAllWindows()
			})
		})
		ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			ui.Text(tx.RemoteFieldAppleShareAddr()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text))
			kit.SettingsTextField("remote-editor-as-addr", live.Field(func() *string { return &st.AppleShare.Addr }), tx.RemoteFieldAppleShareAddr(), tx.RemoteFieldAppleShareAddrPlaceholder(), 0).
				Style(s.Width(s.Fill))
		})
		ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			ui.Text(tx.RemoteFieldAppleShareUser()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text))
			kit.SettingsTextField("remote-editor-as-user", live.Field(func() *string { return &st.AppleShare.User }), tx.RemoteFieldAppleShareUser(), tx.RemoteFieldAppleShareUserPlaceholder(), 0).
				Style(s.Width(s.Fill))
		})
	})
}

// RenderRemoteHostEditorDialog renders the add/edit remote host dialog when open.
func (d *Controller) RenderRemoteHostEditorDialog(p kit.Palette) {
	c := ui.Current()
	st := &d.RemoteHosts
	tx := d.host.Tx()
	t := kit.Theme()
	_, _, _, _, _, trackColor, _, popupColor := kit.SettingsSurfacesFor(t)

	closeEditor := func() {
		st.EditorOpen = false
		st.EditorErr = ""
		d.host.InvalidateAllWindows()
	}

	scrimAlpha := float32(.30)
	shadowAlpha := float32(.26)
	borderAlpha := float32(.13)
	if t.Dark {
		scrimAlpha = .58
		shadowAlpha = .54
		borderAlpha = .18
	}
	kit.Dialog(live.Field(func() *bool { return &st.EditorOpen }), kit.DialogOpts{
		Key:   "remote-host-editor",
		Width: 490, Radius: 12, Top: 18, Side: 18, Bottom: 18, Gap: 12,
		Ground: popupColor, Edge: s.Palette.Text.Alpha(borderAlpha), Shade: scrimAlpha, Shadow: s.BoxShadow{X: 0, Y: 20, Blur: 52, Spread: 0, Color: s.Hex("#000000").Alpha(shadowAlpha)},
		Shut: closeEditor,
	}, func(_ ui.Element, room kit.DialogRoom) {
		ui.Shortcut(0, ui.KeyEscape, closeEditor)

		title := live.Of(func() string {
			if st.EditingID != "" {
				return tx.RemoteEditHostTitle()
			}
			return tx.RemoteAddHostTitle()
		})
		ui.Text(title).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.NoShrink(true))
		live.Show(func() bool { return !d.host.IsDesktopPlatform() && st.EditingID == "" }, func() {
			services := c
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.NoShrink(true)).Children(func() {
				kit.SettingsButton("remote-editor-scan-qr", p, tx.RemoteScanQR()).
					Style(s.Grow(1), s.MinWidth(0), s.MinHeight(kit.WorkspaceControlSize(38))).OnClick(func() {
					st.EditorOpen = false
					d.host.OpenMobileQRScanner()
				})
				kit.SettingsButton("remote-editor-paste-link", p, tx.DevicesJoinPasteLink()).
					Style(s.Grow(1), s.MinWidth(0), s.MinHeight(kit.WorkspaceControlSize(38))).OnClick(func() {
					d.JoinWithLink(services.Clipboard().Text())
				})
			})
		})

		formMaxH := live.Of(func() float32 {
			if !d.host.IsDesktopPlatform() && st.EditingID == "" {
				return max(float32(100), room.Height()-56)
			}
			return room.Height()
		})
		ui.ScrollView().Key("remote-editor-form-scroll").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.MaxHeight(formMaxH)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
					ui.Text(tx.RemoteFieldLabel()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text))
					kit.SettingsTextField("remote-editor-label", live.Field(func() *string { return &st.DraftLabel }), tx.RemoteFieldLabel(), "gpu-box", 0).
						Style(s.Width(s.Fill)).AutoFocus()
				})
				d.renderRemoteHostEndpointsSection(p, tx, st)
				d.renderRemoteHostAuthSection(p, tx, st)
				live.Show(func() bool { return st.EditorErr != "" }, func() {
					live.View(func() {
						kit.ServerErrorRow("remote-editor-error", p, tx, live.Read(func() string { return st.EditorErr }), func() {
							st.EditorErr = ""
							d.host.InvalidateAllWindows()
						})
					})
				})
			})
		})

		live.Sync(func() {
			_ = trackColor
		})
		btnH := kit.WorkspaceControlSize(30)
		footerRow := ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.NoShrink(true))
		if !room.Sheet {
			footerRow.Style(s.Justify(s.End))
		}
		footerRow.Children(func() {
			cancelBtn := kit.SettingsButton("remote-editor-cancel", p, tx.ServerCancel()).Style(s.MinHeight(btnH)).OnClick(closeEditor)
			saveBtn := kit.SettingsPrimaryButton("remote-editor-save", p, tx.RemoteSaveHost()).
				Style(s.MinHeight(btnH)).Disabled(live.Of(func() bool { return st.EditorSaving || strings.TrimSpace(st.DraftLabel) == "" })).
				OnClick(d.SaveRemoteHostDraft)
			if room.Sheet {
				cancelBtn.Style(s.Grow(1), s.MinWidth(0))
				saveBtn.Style(s.Grow(1), s.MinWidth(0))
			}
		})
	})

}

// RenderRemoteSSHImportDialog renders the SSH config import dialog when open.
func (d *Controller) RenderRemoteSSHImportDialog(p kit.Palette) {
	st := &d.RemoteHosts
	tx := d.host.Tx()
	t := kit.Theme()
	_, _, cardColor, _, selectedColor, trackColor, _, popupColor := kit.SettingsSurfacesFor(t)

	existingEndpoints := live.Of(func() map[string]bool {
		existingEndpoints := make(map[string]bool)
		for _, h := range d.host.RemoteHostsSnapshot() {
			for _, ep := range h.Endpoints {
				existingEndpoints[strings.TrimSpace(ep)] = true
			}
		}
		return existingEndpoints
	})

	closeImport := func() {
		st.SSHImport.ImportOpen = false
		st.SSHImport.ImportErr = ""
		d.host.InvalidateAllWindows()
	}

	scrimAlpha := float32(.30)
	shadowAlpha := float32(.26)
	borderAlpha := float32(.13)
	if t.Dark {
		scrimAlpha = .58
		shadowAlpha = .54
		borderAlpha = .18
	}
	kit.Dialog(live.Field(func() *bool { return &st.SSHImport.ImportOpen }), kit.DialogOpts{
		Key:   "remote-ssh-import-dialog",
		Width: 520, Radius: 12, Top: 18, Side: 18, Bottom: 18, Gap: 12,
		Ground: popupColor, Edge: s.Palette.Text.Alpha(borderAlpha), Shade: scrimAlpha, Shadow: s.BoxShadow{X: 0, Y: 20, Blur: 52, Spread: 0, Color: s.Hex("#000000").Alpha(shadowAlpha)},
		Shut: closeImport,
	}, func(_ ui.Element, room kit.DialogRoom) {
		listH := live.Of(func() float32 { return min(float32(250), max(float32(140), room.Height()-70)) })
		ui.Shortcut(0, ui.KeyEscape, closeImport)

		ui.Column().Style(s.Gap(4), s.NoShrink(true)).Children(func() {
			ui.Text(tx.RemoteSSHImportTitle()).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
			ui.Text(tx.RemoteSSHImportDetail()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
		})

		ui.Row().Style(s.Width(s.Fill), s.Height(kit.WorkspaceControlSize(28)), s.Padding(0, 9), s.Gap(6), s.Align(s.Center), s.Radius(7), s.NoShrink(true), s.Background(cardColor), s.BorderWidth(1), s.BorderColor(s.Palette.
			Text.Alpha(.10))).Children(func() {
			kit.SearchIcon.StandardView(p.Muted)
			ui.TextInput(live.Field(func() *string { return &st.SSHImport.ImportFilter })).
				Placeholder(tx.SettingsSearchPlaceholder()).Key("remote-ssh-import-filter").
				Label(tx.SettingsSearchPlaceholder()).
				Style(s.Grow(1), s.MinWidth(0), s.Background(s.Transparent), s.BorderWidth(0), s.BorderColor(s.Transparent), s.Padding(0), s.FontSize(kit.FontBody))
		})

		filterLower := live.Of(func() string { return strings.ToLower(strings.TrimSpace(st.SSHImport.ImportFilter)) })
		ui.Box().Style(s.Width(s.Fill), s.Height(listH), s.Shrink(1), s.Radius(8), s.Background(cardColor), s.BorderWidth(1), s.BorderColor(s.Palette.Text.Alpha(.09)), s.Overflow(s.Clip)).Children(func() {
			live.Show(func() bool { return st.SSHImport.ImportLoading }, func() {
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text(tx.RemotePickerLoading()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted))
				})
			}, func() {
				var visible []sshconfig.DiscoveredHost
				for _, h := range live.Read(func() []sshconfig.DiscoveredHost { return st.SSHImport.DiscoveredSSH }) {
					if live.Read(func() bool {
						return filterLower() != "" &&
							!strings.Contains(strings.ToLower(h.Alias), filterLower()) &&
							!strings.Contains(strings.ToLower(h.HostName), filterLower())
					}) {
						continue
					}
					visible = append(visible, h)
				}
				if len(visible) == 0 {
					ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						ui.Text(tx.RemoteSSHImportEmpty()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted))
					})
					return
				}
				ui.ScrollView().Key("remote-ssh-import-scroll").Style(s.Width(s.Fill), s.Height(s.Fill)).TrackScroll(&st.SSHImport.ImportScroll).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(4), s.Gap(2)).Children(func() {
						for _, item := range visible {
							h := item
							alreadyAdded := live.Of(func() bool { return existingEndpoints()[h.Endpoint] })
							checked := live.Of(func() bool { return st.SSHImport.ImportSelected[h.Alias] })
							row := ui.ButtonBase().Key("ssh-import-item-"+h.Alias).Style(s.Width(s.Fill), s.MinHeight(36), s.Padding(6, 10), s.Radius(6), s.Gap(10), s.Align(s.Center), s.Justify(s.Start)).
								Label(h.Alias).Disabled(alreadyAdded)
							row.Style(s.When(checked, s.Background(selectedColor)))
							row.Style(s.When(live.Of(func() bool { return !checked() && !alreadyAdded() }), s.Hover(s.Background(p.Hover))))
							row.Children(func() {
								box := ui.Box().Style(s.Width(16), s.Height(16), s.Radius(4), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.BorderWidth(1), s.BorderColor(s.Palette.Text.Alpha(.22)))
								if live.Read(func() bool { return checked() || alreadyAdded() }) {
									box.Style(s.Background(p.Accent), s.BorderWidth(1), s.BorderColor(p.Accent))
									box.Children(func() { kit.CheckIcon.StandardView(p.AccentOnSolid) })
								}
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
									ui.Text(h.Alias).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true))
									target := h.HostName
									if h.User != "" && target != "" {
										target = h.User + "@" + target
									}
									if h.Port > 0 && h.Port != 22 {
										target = fmt.Sprintf("%s:%d", target, h.Port)
									}
									if h.ProxyJump != "" {
										target += " · via " + h.ProxyJump
									}
									if target != "" {
										ui.Text(target).Style(s.FontSize(kit.FontCaption), live.Style(func() s.Attr { return s.Font(d.host.MonoFontFamily()) }), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
									}
								})
								live.Show(alreadyAdded, func() {
									ui.Box().Style(s.Height(20), s.Padding(0, 7), s.Radius(5), s.Background(trackColor), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
										ui.Text(tx.RemoteAlreadyAdded()).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Muted))
									})
								})
							})
							row.OnClick(func() {
								if !alreadyAdded() {
									st.SSHImport.ImportSelected[h.Alias] = !st.SSHImport.ImportSelected[h.Alias]
								}
							})
						}
					})
				})
			})
		})

		live.Show(func() bool { return st.SSHImport.ImportErr != "" }, func() {
			live.View(func() {
				kit.ServerErrorRow("remote-ssh-import-err", p, tx, live.Read(func() string { return st.SSHImport.ImportErr }), func() {
					st.SSHImport.ImportErr = ""
					d.host.InvalidateAllWindows()
				})
			})
		})

		selectedCount := live.Of(func() int {
			selectedCount := 0
			for _, v := range st.SSHImport.ImportSelected {
				if v {
					selectedCount++
				}
			}
			return selectedCount
		})
		btnH := kit.WorkspaceControlSize(30)
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Justify(s.End), s.NoShrink(true)).Children(func() {
			kit.SettingsButton("remote-ssh-import-cancel", p, tx.ServerCancel()).Style(s.MinHeight(btnH)).OnClick(closeImport)
			live.View(func() {
				kit.SettingsPrimaryButton("remote-ssh-import-confirm", p, live.Read(func() string { return tx.RemoteImportSelected(selectedCount()) })).
					Style(s.MinHeight(btnH)).Disabled(live.Of(func() bool { return selectedCount() == 0 || st.SSHImport.ImportSaving })).
					OnClick(d.ImportSelectedSSHHosts)
			})
		})
	})

}

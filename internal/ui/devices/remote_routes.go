package devices

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/transport/sshconfig"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (d *Controller) renderRemoteHostRoutes(c *ui.Context, p kit.Palette, card ui.Color, hostRec kongproto.HostRecord, conn RemoteConnInfo) {
	tx := d.host.Tx(c)
	t := c.Theme()
	st := &d.RemoteHosts
	_, _, _, _, _, _, segmentColor, _ := kit.SettingsSurfacesFor(t)
	disableMotion := d.host.MotionDisabled(c)
	desktop := d.host.IsDesktopPlatform()
	touch := kit.UsesTouchControls(c)

	expanded := st.Disc.RoutesExpanded != nil && st.Disc.RoutesExpanded[hostRec.ID]
	routeList, extraChannels := d.mergeRemoteHostRouteList(hostRec, conn)

	toggleLbl := tx.RemoteRoutesToggle(len(routeList) + len(extraChannels))
	anyProbing := false
	allProbing := len(routeList) > 0
	for _, r := range routeList {
		if r.Probing {
			anyProbing = true
		} else {
			allProbing = false
		}
	}
	toggleH := float32(24)
	if touch {
		toggleH = 32
	}

	ui.Column(c.Key("remote-routes-section-" + hostRec.ID)).FillWidth().Gap(4).Children(func() {
		d.renderRemoteRoutesToggleBar(c, remoteRoutesToggleBarArgs{
			t: t, p: p, tx: tx, hostID: hostRec.ID, hostRec: hostRec, conn: conn, toggleLbl: toggleLbl,
			toggleH: toggleH, routeCount: len(routeList),
			expanded: expanded, anyProbing: anyProbing, allProbing: allProbing, disableMotion: disableMotion,
		})
		if !expanded {
			return
		}

		routePanelBg := card.Mix(p.Text, .024)
		routePanelBorder := t.Text.Alpha(.08)
		routeDivider := t.Text.Alpha(.065)
		activeRowWash := p.Success.Alpha(.042)
		if t.Dark {
			routePanelBg = card.Mix(ui.Hex("#000000"), .16)
			routePanelBorder = t.Text.Alpha(.095)
			routeDivider = t.Text.Alpha(.08)
			activeRowWash = p.Success.Alpha(.065)
		}
		if c.Preferences().HighContrast {
			routePanelBorder = t.Border
			routeDivider = t.Border
		}
		actH := float32(24)
		if touch {
			actH = 34
		}
		rc := &remoteHostRoutesCtx{
			t: t, p: p, tx: tx, hostRec: hostRec, conn: conn,
			segmentColor: segmentColor, activeRowWash: activeRowWash, routeDivider: routeDivider,
			actH: actH, routeCount: len(routeList),
			desktop: desktop, canReorder: !hostRec.RegistryManaged && len(routeList) > 1,
			disableMotion: disableMotion,
		}

		ui.Column(c.Key("remote-routes-list-"+hostRec.ID)).FillWidth().Radius(10).
			Background(routePanelBg).Border(1, routePanelBorder).Clip().Children(func() {
			for rIdx, rState := range routeList {
				if rIdx > 0 {
					ui.Box(c).Height(1).FillWidth().Shrink(0).Background(routeDivider)
				}
				d.renderRemoteRouteEndpointRow(c, rc, rIdx, rState)
			}
			for eIdx, cs := range extraChannels {
				if len(routeList) > 0 || eIdx > 0 {
					ui.Box(c).Height(1).FillWidth().Shrink(0).Background(routeDivider)
				}
				d.renderRemoteExtraChannelRow(c, rc, cs)
			}
		})
	})
}

func (d *Controller) renderRemoteHostEndpointsSection(c *ui.Context, p kit.Palette, tx locales.Messages, st *RemoteHostsUIState) {
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, tx.RemoteFieldEndpoints()).FontSize(12).FontWeight(500).TextColor(p.Text)
				supportsTargetSSH := d.host.TargetSupportsSSHOutbound(d.host.EffectiveSettingsTarget())
				hint := tx.RemoteFieldEndpointsHint()
				if !supportsTargetSSH {
					hint = tx.RemoteMobileEndpointsHint()
				}
				ui.Text(c, hint).FontSize(11).TextColor(p.Muted)
			})
			kit.SettingsButton(c, "remote-editor-add-ep", p, tx.RemoteAddEndpoint()).
				MinHeight(d.host.TouchControlSize(c, 24)).Disabled(len(st.DraftEndpoints) >= 8).
				OnClick(func() {
					st.DraftEndpoints = append(st.DraftEndpoints, "")
				})
		})

		endpointExample := "https://host.ts.net"
		if d.host.TargetSupportsSSHOutbound(d.host.EffectiveSettingsTarget()) {
			endpointExample = "ssh://user@host or https://host.ts.net"
		}
		hasInsecure := false
		epBtnSize := d.host.TouchControlSize(c, 24)
		for idx := range st.DraftEndpoints {
			epIdx := idx
			if d.host.IsInsecureRemoteEndpoint(st.DraftEndpoints[epIdx]) {
				hasInsecure = true
			}
			ui.Row(c.Key(fmt.Sprintf("remote-ep-row-%d", epIdx))).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, fmt.Sprintf("%d.", epIdx+1)).Width(18).FontSize(11.5).TextColor(p.Muted).Shrink(0)
				kit.SettingsTextField(c, fmt.Sprintf("remote-ep-input-%d", epIdx), &st.DraftEndpoints[epIdx],
					tx.RemoteFieldEndpoints(), endpointExample, 0).
					Grow(1).MinWidth(0).Font(d.host.MonoFontFamily())

				if epIdx > 0 {
					upBtn := ui.ButtonBase(c.Key(fmt.Sprintf("remote-ep-up-%d", epIdx))).Size(epBtnSize, epBtnSize).Radius(6).Center().
						Label(tx.RemoteMoveUp()).Tooltip(tx.RemoteMoveUp())
					if upBtn.Hovered() {
						upBtn.Background(p.Hover)
					}
					upBtn.Children(func() { ui.Text(c, "↑").FontSize(12).TextColor(p.Muted) })
					upBtn.OnClick(func() {
						st.DraftEndpoints[epIdx-1], st.DraftEndpoints[epIdx] = st.DraftEndpoints[epIdx], st.DraftEndpoints[epIdx-1]
					})
				}
				if len(st.DraftEndpoints) > 1 {
					delBtn := ui.ButtonBase(c.Key(fmt.Sprintf("remote-ep-del-%d", epIdx))).Size(epBtnSize, epBtnSize).Radius(6).Center().
						Label(tx.RemoteRemove())
					if delBtn.Hovered() {
						delBtn.Background(p.Hover)
					}
					delBtn.Children(func() { kit.CloseIcon.StandardView(c, p.Muted) })
					delBtn.OnClick(func() {
						st.DraftEndpoints = append(st.DraftEndpoints[:epIdx], st.DraftEndpoints[epIdx+1:]...)
					})
				}
			})
		}

		if hasInsecure {
			ui.Row(c.Key("remote-ep-insecure-warn")).FillWidth().Padding(8, 10).Radius(8).Gap(8).
				Background(p.Warning.Alpha(.12)).Border(1, p.Warning.Alpha(.34)).AlignItems(ui.Center).Children(func() {
				kit.StatusErrorIcon.StandardView(c, p.Warning)
				warning := tx.RemoteInsecureEndpointWarning()
				if !d.host.TargetSupportsSSHOutbound(d.host.EffectiveSettingsTarget()) {
					warning = tx.RemoteMobileInsecureEndpointWarning()
				}
				ui.Text(c, warning).FontSize(11.5).TextColor(p.Text).Grow(1).MinWidth(0).Selectable()
			})
		}
	})
}

func (d *Controller) renderRemoteHostAuthSection(c *ui.Context, p kit.Palette, tx locales.Messages, st *RemoteHostsUIState) {
	if d.host.TargetSupportsSSHOutbound(d.host.EffectiveSettingsTarget()) {
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, tx.RemoteFieldSSHAgent()).FontSize(12).FontWeight(500).TextColor(p.Text)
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
			kit.SettingsSelect(c.Key("remote-editor-agent"), &st.DraftAgentChoice, opts).FillWidth()

			if st.DraftAgentChoice == sshAgentCustomOption {
				kit.SettingsTextField(c, "remote-editor-custom-sock", &st.DraftCustomSock, tx.RemoteSSHAgentCustom(), "~/.1password/agent.sock", 0).
					FillWidth().Font(d.host.MonoFontFamily())
			}
		})
	}

	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Text(c, tx.RemoteFieldToken()).FontSize(12).FontWeight(500).TextColor(p.Text)
		kit.SettingsTextField(c, "remote-editor-token", &st.DraftToken, tx.RemoteFieldToken(), tx.RemoteFieldTokenPlaceholder(), 0).
			FillWidth().Password()
	})
	d.renderRemoteHostAppleShareSection(c, p, tx, st)
}

func (d *Controller) renderRemoteHostAppleShareSection(c *ui.Context, p kit.Palette, tx locales.Messages, st *RemoteHostsUIState) {
	mode := string(kongproto.NormalizeRemoteDesktopMode(st.AppleShare.Mode))
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Text(c, tx.RemoteDesktopConnModeLabel()).FontSize(12).FontWeight(500).TextColor(p.Text)
		kit.SettingsSelect(c.Key("remote-editor-rd-mode"), &mode, []kit.SelectOption{
			{Value: string(kongproto.RemoteDesktopModeAuto), Label: tx.RemoteDesktopConnModeAuto()},
			{Value: string(kongproto.RemoteDesktopModeKong), Label: tx.RemoteDesktopConnModeKong()},
			{Value: string(kongproto.RemoteDesktopModeAppleShare), Label: tx.RemoteDesktopConnModeAppleShare()},
		}).FillWidth().OnChange(func() {
			st.AppleShare.Mode = kongproto.NormalizeRemoteDesktopMode(kongproto.RemoteDesktopMode(mode))
			d.host.InvalidateAllWindows()
		})
	})
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Text(c, tx.RemoteFieldAppleShareAddr()).FontSize(12).FontWeight(500).TextColor(p.Text)
		kit.SettingsTextField(c, "remote-editor-as-addr", &st.AppleShare.Addr, tx.RemoteFieldAppleShareAddr(), tx.RemoteFieldAppleShareAddrPlaceholder(), 0).
			FillWidth()
	})
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Text(c, tx.RemoteFieldAppleShareUser()).FontSize(12).FontWeight(500).TextColor(p.Text)
		kit.SettingsTextField(c, "remote-editor-as-user", &st.AppleShare.User, tx.RemoteFieldAppleShareUser(), tx.RemoteFieldAppleShareUserPlaceholder(), 0).
			FillWidth()
	})
}

// RenderRemoteHostEditorDialog renders the add/edit remote host dialog when open.
func (d *Controller) RenderRemoteHostEditorDialog(c *ui.Context, p kit.Palette) {
	st := &d.RemoteHosts
	if !st.EditorOpen {
		return
	}
	tx := d.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, popupColor := kit.SettingsSurfacesFor(t)

	closeEditor := func() {
		st.EditorOpen = false
		st.EditorErr = ""
		d.host.InvalidateAllWindows()
	}

	ui.DialogBase(c.Key("remote-host-editor"), &st.EditorOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, bodyMaxH := d.host.ConfigureAdaptiveDialog(c, backdrop, panel, 490)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(12).Clip()
		d.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 12, TopPad: 18, HorizPad: 18, BottomPad: 18})
		if d.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{Key: "remote-host-editor", Sheet: sheet, Open: &st.EditorOpen, OnDismiss: closeEditor, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closeEditor)

			title := tx.RemoteAddHostTitle()
			if st.EditingID != "" {
				title = tx.RemoteEditHostTitle()
			}
			ui.Text(c, title).FontSize(14.5).FontWeight(600).TextColor(p.Text).Shrink(0)
			if !d.host.IsDesktopPlatform() && st.EditingID == "" {
				services := c.Services()
				ui.Row(c).FillWidth().Gap(8).Shrink(0).Children(func() {
					kit.SettingsButton(c, "remote-editor-scan-qr", p, tx.RemoteScanQR()).
						Grow(1).MinWidth(0).MinHeight(d.host.TouchControlSize(c, 38)).OnClick(func() {
						st.EditorOpen = false
						d.host.OpenMobileQRScanner()
					})
					kit.SettingsButton(c, "remote-editor-paste-pair", p, tx.RemotePastePairing()).
						Grow(1).MinWidth(0).MinHeight(d.host.TouchControlSize(c, 38)).OnClick(func() {
						d.PairRemoteHostFromInput(services.ReadClipboard())
					})
				})
			}

			formMaxH := bodyMaxH
			if !d.host.IsDesktopPlatform() && st.EditingID == "" {
				formMaxH = max(float32(100), bodyMaxH-56)
			}
			ui.Scroll(c.Key("remote-editor-form-scroll")).FillWidth().Grow(1).MinHeight(0).MaxHeight(formMaxH).Children(func() {
				ui.Column(c).FillWidth().Gap(12).Children(func() {
					ui.Column(c).FillWidth().Gap(5).Children(func() {
						ui.Text(c, tx.RemoteFieldLabel()).FontSize(12).FontWeight(500).TextColor(p.Text)
						kit.SettingsTextField(c, "remote-editor-label", &st.DraftLabel, tx.RemoteFieldLabel(), "gpu-box", 0).
							FillWidth().AutoFocus()
					})
					d.renderRemoteHostEndpointsSection(c, p, tx, st)
					d.renderRemoteHostAuthSection(c, p, tx, st)
					if st.EditorErr != "" {
						kit.ServerErrorRow(c, "remote-editor-error", p, tx, st.EditorErr, func() {
							st.EditorErr = ""
							d.host.InvalidateAllWindows()
						})
					}
				})
			})

			_ = trackColor
			btnH := d.host.TouchControlSize(c, 30)
			footerRow := ui.Row(c).FillWidth().Gap(8).Shrink(0)
			if !sheet {
				footerRow.Justify(ui.End)
			}
			footerRow.Children(func() {
				cancelBtn := kit.SettingsButton(c, "remote-editor-cancel", p, tx.ServerCancel()).MinHeight(btnH).OnClick(closeEditor)
				saveBtn := kit.SettingsPrimaryButton(c, "remote-editor-save", p, tx.RemoteSaveHost()).
					MinHeight(btnH).Disabled(st.EditorSaving || strings.TrimSpace(st.DraftLabel) == "").
					OnClick(d.SaveRemoteHostDraft)
				if sheet {
					cancelBtn.Grow(1).MinWidth(0)
					saveBtn.Grow(1).MinWidth(0)
				}
			})
		})
	})
}

// RenderRemoteSSHImportDialog renders the SSH config import dialog when open.
func (d *Controller) RenderRemoteSSHImportDialog(c *ui.Context, p kit.Palette) {
	st := &d.RemoteHosts
	if !st.SSHImport.ImportOpen {
		return
	}
	tx := d.host.Tx(c)
	t := c.Theme()
	_, _, cardColor, _, selectedColor, trackColor, _, popupColor := kit.SettingsSurfacesFor(t)

	existingEndpoints := make(map[string]bool)
	for _, h := range d.host.RemoteHostsSnapshot() {
		for _, ep := range h.Endpoints {
			existingEndpoints[strings.TrimSpace(ep)] = true
		}
	}

	closeImport := func() {
		st.SSHImport.ImportOpen = false
		st.SSHImport.ImportErr = ""
		d.host.InvalidateAllWindows()
	}

	ui.DialogBase(c.Key("remote-ssh-import-dialog"), &st.SSHImport.ImportOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, bodyMaxH := d.host.ConfigureAdaptiveDialog(c, backdrop, panel, 520)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(12).Clip()
		d.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 12, TopPad: 18, HorizPad: 18, BottomPad: 18})
		if d.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{Key: "remote-ssh-import-dialog", Sheet: sheet, Open: &st.SSHImport.ImportOpen, OnDismiss: closeImport, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		listH := min(float32(250), max(float32(140), bodyMaxH-70))
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closeImport)

			ui.Column(c).Gap(4).Shrink(0).Children(func() {
				ui.Text(c, tx.RemoteSSHImportTitle()).FontSize(14.5).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.RemoteSSHImportDetail()).FontSize(12).TextColor(p.Muted)
			})

			ui.Row(c).FillWidth().Height(d.host.TouchControlSize(c, 28)).Padding(0, 9).Gap(6).AlignItems(ui.Center).Radius(7).Shrink(0).
				Background(cardColor).Border(1, t.Text.Alpha(.10)).Children(func() {
				kit.SearchIcon.StandardView(c, p.Muted)
				ui.TextInput(c.Key("remote-ssh-import-filter"), &st.SSHImport.ImportFilter).
					Label(tx.SettingsSearchPlaceholder()).Placeholder(tx.SettingsSearchPlaceholder()).
					Grow(1).MinWidth(0).Background(ui.Color{}).Border(0, ui.Color{}).Padding(0).FontSize(12.5)
			})

			filterLower := strings.ToLower(strings.TrimSpace(st.SSHImport.ImportFilter))
			ui.Box(c).FillWidth().Height(listH).Shrink(1).Radius(8).Background(cardColor).Border(1, t.Text.Alpha(.09)).Clip().Children(func() {
				if st.SSHImport.ImportLoading {
					ui.Box(c).Fill().Center().Children(func() {
						ui.Text(c, tx.RemotePickerLoading()).FontSize(12.5).TextColor(p.Muted)
					})
					return
				}
				var visible []sshconfig.DiscoveredHost
				for _, h := range st.SSHImport.DiscoveredSSH {
					if filterLower != "" &&
						!strings.Contains(strings.ToLower(h.Alias), filterLower) &&
						!strings.Contains(strings.ToLower(h.HostName), filterLower) {
						continue
					}
					visible = append(visible, h)
				}
				if len(visible) == 0 {
					ui.Box(c).Fill().Center().Children(func() {
						ui.Text(c, tx.RemoteSSHImportEmpty()).FontSize(12.5).TextColor(p.Muted)
					})
					return
				}
				ui.Scroll(c.Key("remote-ssh-import-scroll")).Fill().TrackScroll(&st.SSHImport.ImportScroll).Children(func() {
					ui.Column(c).FillWidth().Padding(4).Gap(2).Children(func() {
						for _, item := range visible {
							h := item
							alreadyAdded := existingEndpoints[h.Endpoint]
							checked := st.SSHImport.ImportSelected[h.Alias]
							row := ui.ButtonBase(c.Key("ssh-import-item-"+h.Alias)).FillWidth().MinHeight(36).
								Padding(6, 10).Radius(6).Gap(10).AlignItems(ui.Center).Justify(ui.Start).
								Label(h.Alias).Disabled(alreadyAdded)
							if checked {
								row.Background(selectedColor)
							} else if row.Hovered() && !alreadyAdded {
								row.Background(p.Hover)
							}
							row.Children(func() {
								box := ui.Box(c).Size(16, 16).Radius(4).Shrink(0).Center().Border(1, t.Text.Alpha(.22))
								if checked || alreadyAdded {
									box.Background(p.Accent).Border(1, p.Accent)
									box.Children(func() { kit.CheckIcon.StandardView(c, p.AccentOnSolid) })
								}
								ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
									ui.Text(c, h.Alias).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine()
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
										ui.Text(c, target).FontSize(11).Font(d.host.MonoFontFamily()).TextColor(p.Muted).SingleLine().Ellipsis("…")
									}
								})
								if alreadyAdded {
									ui.Box(c).Height(20).Padding(0, 7).Radius(5).Background(trackColor).Center().Children(func() {
										ui.Text(c, tx.RemoteAlreadyAdded()).FontSize(10.5).TextColor(p.Muted)
									})
								}
							})
							row.OnClick(func() {
								if !alreadyAdded {
									st.SSHImport.ImportSelected[h.Alias] = !st.SSHImport.ImportSelected[h.Alias]
								}
							})
						}
					})
				})
			})

			if st.SSHImport.ImportErr != "" {
				kit.ServerErrorRow(c, "remote-ssh-import-err", p, tx, st.SSHImport.ImportErr, func() {
					st.SSHImport.ImportErr = ""
					d.host.InvalidateAllWindows()
				})
			}

			selectedCount := 0
			for _, v := range st.SSHImport.ImportSelected {
				if v {
					selectedCount++
				}
			}
			btnH := d.host.TouchControlSize(c, 30)
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Shrink(0).Children(func() {
				kit.SettingsButton(c, "remote-ssh-import-cancel", p, tx.ServerCancel()).MinHeight(btnH).OnClick(closeImport)
				kit.SettingsPrimaryButton(c, "remote-ssh-import-confirm", p, tx.RemoteImportSelected(selectedCount)).
					MinHeight(btnH).Disabled(selectedCount == 0 || st.SSHImport.ImportSaving).
					OnClick(d.ImportSelectedSSHHosts)
			})
		})
	})
}

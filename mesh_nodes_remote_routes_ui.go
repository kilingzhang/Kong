package main

import (
	"context"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/previewfs"
	"kong/internal/kongproto"
	"kong/internal/transport/sshconfig"
	"kong/internal/ui/kit"
	"kong/locales"
	"strings"
	"time"
)

func (a *app) renderRemoteHostRoutes(c *ui.Context, p kit.Palette, card ui.Color, hostRec kongproto.HostRecord, conn serverConnState) {
	tx := a.tx(c)
	t := c.Theme()
	st := &a.subsystems.remoteHostsUI
	_, _, _, _, _, _, segmentColor, _ := kit.SettingsSurfacesFor(t)
	disableMotion := a.agentMotionDisabled(c)
	desktop := a.isDesktopPlatform()
	touch := kit.UsesTouchControls(c)

	expanded := st.disc.routesExpanded != nil && st.disc.routesExpanded[hostRec.ID]
	routeList, extraChannels := a.mergeRemoteHostRouteList(hostRec, conn)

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
		a.renderRemoteRoutesToggleBar(c, remoteRoutesToggleBarArgs{
			t: t, p: p, tx: tx, hostID: hostRec.ID, toggleLbl: toggleLbl,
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
			t: t, p: p, tx: tx, hostRec: hostRec,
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
				a.renderRemoteRouteEndpointRow(c, rc, rIdx, rState)
			}
			for eIdx, cs := range extraChannels {
				if len(routeList) > 0 || eIdx > 0 {
					ui.Box(c).Height(1).FillWidth().Shrink(0).Background(routeDivider)
				}
				a.renderRemoteExtraChannelRow(c, rc, cs)
			}
		})
	})
}

func (a *app) renderRemoteHostEndpointsSection(c *ui.Context, p kit.Palette, tx locales.Messages, st *remoteHostsUIState) {
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, tx.RemoteFieldEndpoints()).FontSize(12).FontWeight(500).TextColor(p.Text)
				supportsTargetSSH := a.targetSupportsSSHOutbound(a.effectiveSettingsTarget())
				hint := tx.RemoteFieldEndpointsHint()
				if !supportsTargetSSH {
					hint = tx.RemoteMobileEndpointsHint()
				}
				ui.Text(c, hint).FontSize(11).TextColor(p.Muted)
			})
			kit.SettingsButton(c, "remote-editor-add-ep", p, tx.RemoteAddEndpoint()).
				MinHeight(a.touchControlSize(c, 24)).Disabled(len(st.draftEndpoints) >= 8).
				OnClick(func() {
					st.draftEndpoints = append(st.draftEndpoints, "")
				})
		})

		endpointExample := "https://host.ts.net"
		if a.targetSupportsSSHOutbound(a.effectiveSettingsTarget()) {
			endpointExample = "ssh://user@host or https://host.ts.net"
		}
		hasInsecure := false
		epBtnSize := a.touchControlSize(c, 24)
		for idx := range st.draftEndpoints {
			epIdx := idx
			if isInsecureRemoteEndpoint(st.draftEndpoints[epIdx]) {
				hasInsecure = true
			}
			ui.Row(c.Key(fmt.Sprintf("remote-ep-row-%d", epIdx))).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, fmt.Sprintf("%d.", epIdx+1)).Width(18).FontSize(11.5).TextColor(p.Muted).Shrink(0)
				kit.SettingsTextField(c, fmt.Sprintf("remote-ep-input-%d", epIdx), &st.draftEndpoints[epIdx],
					tx.RemoteFieldEndpoints(), endpointExample, 0).
					Grow(1).MinWidth(0).Font(a.monoFontFamily())

				if epIdx > 0 {
					upBtn := ui.ButtonBase(c.Key(fmt.Sprintf("remote-ep-up-%d", epIdx))).Size(epBtnSize, epBtnSize).Radius(6).Center().
						Label(tx.RemoteMoveUp()).Tooltip(tx.RemoteMoveUp())
					if upBtn.Hovered() {
						upBtn.Background(p.Hover)
					}
					upBtn.Children(func() { ui.Text(c, "↑").FontSize(12).TextColor(p.Muted) })
					upBtn.OnClick(func() {
						st.draftEndpoints[epIdx-1], st.draftEndpoints[epIdx] = st.draftEndpoints[epIdx], st.draftEndpoints[epIdx-1]
					})
				}
				if len(st.draftEndpoints) > 1 {
					delBtn := ui.ButtonBase(c.Key(fmt.Sprintf("remote-ep-del-%d", epIdx))).Size(epBtnSize, epBtnSize).Radius(6).Center().
						Label(tx.RemoteRemove())
					if delBtn.Hovered() {
						delBtn.Background(p.Hover)
					}
					delBtn.Children(func() { kit.CloseIcon.StandardView(c, p.Muted) })
					delBtn.OnClick(func() {
						st.draftEndpoints = append(st.draftEndpoints[:epIdx], st.draftEndpoints[epIdx+1:]...)
					})
				}
			})
		}

		if hasInsecure {
			ui.Row(c.Key("remote-ep-insecure-warn")).FillWidth().Padding(8, 10).Radius(8).Gap(8).
				Background(p.Warning.Alpha(.12)).Border(1, p.Warning.Alpha(.34)).AlignItems(ui.Center).Children(func() {
				kit.StatusErrorIcon.StandardView(c, p.Warning)
				warning := tx.RemoteInsecureEndpointWarning()
				if !a.targetSupportsSSHOutbound(a.effectiveSettingsTarget()) {
					warning = tx.RemoteMobileInsecureEndpointWarning()
				}
				ui.Text(c, warning).FontSize(11.5).TextColor(p.Text).Grow(1).MinWidth(0).Selectable()
			})
		}
	})
}

func (a *app) renderRemoteHostAuthSection(c *ui.Context, p kit.Palette, tx locales.Messages, st *remoteHostsUIState) {
	if a.targetSupportsSSHOutbound(a.effectiveSettingsTarget()) {
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, tx.RemoteFieldSSHAgent()).FontSize(12).FontWeight(500).TextColor(p.Text)
			opts := []kit.SelectOption{
				{Value: "", Label: tx.RemoteSSHAgentDefault()},
			}
			for _, ag := range st.agents {
				if !ag.Available && ag.SocketPath != st.draftAgentChoice {
					continue
				}
				lbl := ag.Label
				if ag.KeyCount > 0 {
					lbl = fmt.Sprintf("%s (%d)", ag.Label, ag.KeyCount)
				}
				opts = append(opts, kit.SelectOption{Value: ag.SocketPath, Label: lbl})
			}
			opts = append(opts, kit.SelectOption{Value: sshAgentCustomOption, Label: tx.RemoteSSHAgentCustom()})
			kit.SettingsSelect(c.Key("remote-editor-agent"), &st.draftAgentChoice, opts).FillWidth()

			if st.draftAgentChoice == sshAgentCustomOption {
				kit.SettingsTextField(c, "remote-editor-custom-sock", &st.draftCustomSock, tx.RemoteSSHAgentCustom(), "~/.1password/agent.sock", 0).
					FillWidth().Font(a.monoFontFamily())
			}
		})
	}

	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Text(c, tx.RemoteFieldToken()).FontSize(12).FontWeight(500).TextColor(p.Text)
		kit.SettingsTextField(c, "remote-editor-token", &st.draftToken, tx.RemoteFieldToken(), tx.RemoteFieldTokenPlaceholder(), 0).
			FillWidth().Password()
	})
}

func (a *app) remoteHostEditorDialog(c *ui.Context, p kit.Palette) {
	st := &a.subsystems.remoteHostsUI
	if !st.editorOpen {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, popupColor := kit.SettingsSurfacesFor(t)

	closeEditor := func() {
		st.editorOpen = false
		st.editorErr = ""
		a.invalidateAllWindows()
	}

	ui.DialogBase(c.Key("remote-host-editor"), &st.editorOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, bodyMaxH := a.configureAdaptiveDialog(c, backdrop, panel, 490)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(12).Clip()
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: t.Text.Alpha(borderAlpha), desktopRadius: 12, topPad: 18, horizPad: 18, bottomPad: 18})
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "remote-host-editor", sheet: sheet, open: &st.editorOpen, onDismiss: closeEditor, baseAlpha: scrimAlpha, borderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closeEditor)

			title := tx.RemoteAddHostTitle()
			if st.editingID != "" {
				title = tx.RemoteEditHostTitle()
			}
			ui.Text(c, title).FontSize(14.5).FontWeight(600).TextColor(p.Text).Shrink(0)
			if !a.isDesktopPlatform() && st.editingID == "" {
				services := c.Services()
				ui.Row(c).FillWidth().Gap(8).Shrink(0).Children(func() {
					kit.SettingsButton(c, "remote-editor-scan-qr", p, tx.RemoteScanQR()).
						Grow(1).MinWidth(0).MinHeight(a.touchControlSize(c, 38)).OnClick(func() {
						st.editorOpen = false
						a.openMobileQRScanner()
					})
					kit.SettingsButton(c, "remote-editor-paste-pair", p, tx.RemotePastePairing()).
						Grow(1).MinWidth(0).MinHeight(a.touchControlSize(c, 38)).OnClick(func() {
						a.pairRemoteHostFromInput(services.ReadClipboard())
					})
				})
			}

			formMaxH := bodyMaxH
			if !a.isDesktopPlatform() && st.editingID == "" {
				formMaxH = max(float32(100), bodyMaxH-56)
			}
			ui.Scroll(c.Key("remote-editor-form-scroll")).FillWidth().Grow(1).MinHeight(0).MaxHeight(formMaxH).Children(func() {
				ui.Column(c).FillWidth().Gap(12).Children(func() {
					ui.Column(c).FillWidth().Gap(5).Children(func() {
						ui.Text(c, tx.RemoteFieldLabel()).FontSize(12).FontWeight(500).TextColor(p.Text)
						kit.SettingsTextField(c, "remote-editor-label", &st.draftLabel, tx.RemoteFieldLabel(), "gpu-box", 0).
							FillWidth().AutoFocus()
					})
					a.renderRemoteHostEndpointsSection(c, p, tx, st)
					a.renderRemoteHostAuthSection(c, p, tx, st)
					if st.editorErr != "" {
						serverErrorRow(c, "remote-editor-error", p, tx, st.editorErr, func() {
							st.editorErr = ""
							a.invalidateAllWindows()
						})
					}
				})
			})

			_ = trackColor
			btnH := a.touchControlSize(c, 30)
			footerRow := ui.Row(c).FillWidth().Gap(8).Shrink(0)
			if !sheet {
				footerRow.Justify(ui.End)
			}
			footerRow.Children(func() {
				cancelBtn := kit.SettingsButton(c, "remote-editor-cancel", p, tx.ServerCancel()).MinHeight(btnH).OnClick(closeEditor)
				saveBtn := kit.SettingsPrimaryButton(c, "remote-editor-save", p, tx.RemoteSaveHost()).
					MinHeight(btnH).Disabled(st.editorSaving || strings.TrimSpace(st.draftLabel) == "").
					OnClick(a.saveRemoteHostDraft)
				if sheet {
					cancelBtn.Grow(1).MinWidth(0)
					saveBtn.Grow(1).MinWidth(0)
				}
			})
		})
	})
}

func (a *app) remoteSSHImportDialog(c *ui.Context, p kit.Palette) {
	st := &a.subsystems.remoteHostsUI
	if !st.sshImport.importOpen {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, cardColor, _, selectedColor, trackColor, _, popupColor := kit.SettingsSurfacesFor(t)

	existingEndpoints := make(map[string]bool)
	for _, h := range a.remoteHostsSnapshot() {
		for _, ep := range h.Endpoints {
			existingEndpoints[strings.TrimSpace(ep)] = true
		}
	}

	closeImport := func() {
		st.sshImport.importOpen = false
		st.sshImport.importErr = ""
		a.invalidateAllWindows()
	}

	ui.DialogBase(c.Key("remote-ssh-import-dialog"), &st.sshImport.importOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, bodyMaxH := a.configureAdaptiveDialog(c, backdrop, panel, 520)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(12).Clip()
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: t.Text.Alpha(borderAlpha), desktopRadius: 12, topPad: 18, horizPad: 18, bottomPad: 18})
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "remote-ssh-import-dialog", sheet: sheet, open: &st.sshImport.importOpen, onDismiss: closeImport, baseAlpha: scrimAlpha, borderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		listH := min(float32(250), max(float32(140), bodyMaxH-70))
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closeImport)

			ui.Column(c).Gap(4).Shrink(0).Children(func() {
				ui.Text(c, tx.RemoteSSHImportTitle()).FontSize(14.5).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.RemoteSSHImportDetail()).FontSize(12).TextColor(p.Muted)
			})

			ui.Row(c).FillWidth().Height(a.touchControlSize(c, 28)).Padding(0, 9).Gap(6).AlignItems(ui.Center).Radius(7).Shrink(0).
				Background(cardColor).Border(1, t.Text.Alpha(.10)).Children(func() {
				kit.SearchIcon.StandardView(c, p.Muted)
				ui.TextInput(c.Key("remote-ssh-import-filter"), &st.sshImport.importFilter).
					Label(tx.SettingsSearchPlaceholder()).Placeholder(tx.SettingsSearchPlaceholder()).
					Grow(1).MinWidth(0).Background(ui.Color{}).Border(0, ui.Color{}).Padding(0).FontSize(12.5)
			})

			filterLower := strings.ToLower(strings.TrimSpace(st.sshImport.importFilter))
			ui.Box(c).FillWidth().Height(listH).Shrink(1).Radius(8).Background(cardColor).Border(1, t.Text.Alpha(.09)).Clip().Children(func() {
				if st.sshImport.importLoading {
					ui.Box(c).Fill().Center().Children(func() {
						ui.Text(c, tx.RemotePickerLoading()).FontSize(12.5).TextColor(p.Muted)
					})
					return
				}
				var visible []sshconfig.DiscoveredHost
				for _, h := range st.sshImport.discoveredSSH {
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
				ui.Scroll(c.Key("remote-ssh-import-scroll")).Fill().TrackScroll(&st.sshImport.importScroll).Children(func() {
					ui.Column(c).FillWidth().Padding(4).Gap(2).Children(func() {
						for _, item := range visible {
							h := item
							alreadyAdded := existingEndpoints[h.Endpoint]
							checked := st.sshImport.importSelected[h.Alias]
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
										ui.Text(c, target).FontSize(11).Font(a.monoFontFamily()).TextColor(p.Muted).SingleLine().Ellipsis("…")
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
									st.sshImport.importSelected[h.Alias] = !st.sshImport.importSelected[h.Alias]
								}
							})
						}
					})
				})
			})

			if st.sshImport.importErr != "" {
				serverErrorRow(c, "remote-ssh-import-err", p, tx, st.sshImport.importErr, func() {
					st.sshImport.importErr = ""
					a.invalidateAllWindows()
				})
			}

			selectedCount := 0
			for _, v := range st.sshImport.importSelected {
				if v {
					selectedCount++
				}
			}
			btnH := a.touchControlSize(c, 30)
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Shrink(0).Children(func() {
				kit.SettingsButton(c, "remote-ssh-import-cancel", p, tx.ServerCancel()).MinHeight(btnH).OnClick(closeImport)
				kit.SettingsPrimaryButton(c, "remote-ssh-import-confirm", p, tx.RemoteImportSelected(selectedCount)).
					MinHeight(btnH).Disabled(selectedCount == 0 || st.sshImport.importSaving).
					OnClick(a.importSelectedSSHHosts)
			})
		})
	})
}

func (a *app) openRemoteProjectPicker(serverID, bindBlockID string) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		a.agentOpenProjectPicker(bindBlockID)
		return
	}
	a.openRemoteFolderPicker(sid, func(chosenSID, chosenPath string) {
		a.addRemoteProjectForBlock(chosenSID, chosenPath, bindBlockID)
	})
}

func (a *app) addRemoteProjectAndOpen(serverID, remotePath string) {
	a.addRemoteProjectForBlock(serverID, remotePath, "")
}

func (a *app) addRemoteProjectForBlock(serverID, remotePath, bindBlockID string) {
	sid := normalizeServerID(serverID)
	cleanPath := strings.TrimSpace(remotePath)
	if cleanPath == "" {
		return
	}
	if !a.hasControlBackendFor(sid) {
		return
	}
	baseName := previewfs.RemotePathBase(cleanPath)
	if baseName == "" || baseName == "." || baseName == "/" {
		baseName = cleanPath
	}
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		raw, _, err := a.callNodeRaw(ctx, sid, "agent.project.add", map[string]any{
			"name":      baseName,
			"root_path": cleanPath,
		})
		apply := func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.subsystems.remoteHostsUI.pageErr = err.Error()
				a.queueErrorToast(err)
				a.invalidateAllWindows()
				return
			}
			qualified := qualifyAgentRawPayload(sid, raw)
			a.onRemoteProjectAddedForBlock(sid, qualified, bindBlockID)
		}
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

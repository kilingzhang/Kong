package settings

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	translationPluginID        = "translation"
	extensionCheckUpdateAction = "check_update"
	extensionForceUpdateAction = "force_update"
)

func (s *Controller) extensionBundlesSummaryRows(c *ui.Context, p kit.Palette) {
	tx := s.host.Tx(c)
	t := c.Theme()
	snap := s.extensionCatalogSnapshot()
	findInstalled := func(id string) (kongrpc.ExtensionStatusInfo, bool) {
		for _, ext := range snap.Installed {
			if ext.Record.ID == id {
				return ext, true
			}
		}
		return kongrpc.ExtensionStatusInfo{}, false
	}

	for idx, entry := range snap.Catalog {
		if idx > 0 {
			kit.SettingsRule(c, p)
		}
		if entry.ID == translationPluginID {
			s.host.RenderTranslationSummaryRow(c, p)
			continue
		}
		installed, isInstalled := findInstalled(entry.ID)
		busy := snap.BusyID == entry.ID
		isOfficialArtideck := entry.ID == "artideck" && installed.Record.Source == "official_catalog"
		forceUpdateAction := busy && snap.BusyAction == extensionForceUpdateAction
		manualUpdateCheck := busy && (snap.BusyAction == extensionCheckUpdateAction || forceUpdateAction)

		ui.Column(c.Key("ext-bundle-card-"+entry.ID)).FillWidth().MinHeight(kit.Metrics(false).SettingsRowHeight).Padding(9, 0).Gap(8).Justify(ui.Center).Children(func() {
			ui.Row(c.Key("ext-bundle-hdr-" + entry.ID)).FillWidth().Gap(16).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
						ui.Text(c, entry.Name).FontSize(13).TextColor(p.Text).SingleLine()
						version := entry.RecommendedVersion
						if isInstalled && installed.Record.CurrentVersion != "" {
							version = installed.Record.CurrentVersion
							if isOfficialArtideck {
								version, _, _ = strings.Cut(version, "+artifacts.")
							}
						}
						if version != "" {
							kit.SettingsTagBadge(c, p, "v"+version, s.host.MonoFontFamily())
						}
					})
					ui.Text(c, tx.ExtArtideckSummary()).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
				})

				ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
					if busy && !manualUpdateCheck {
						ui.Row(c.Key("ext-busy-" + entry.ID)).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
							kit.RenderPixelOrbitSpinner(c, 14, t.Dark, p, s.host.MotionDisabled(c))
							ui.Text(c, tx.ExtPluginWorking()).FontSize(12).TextColor(p.Muted).SingleLine()
						})
					} else if !isInstalled {
						instBtn := kit.SettingsPrimaryButton(c, "ext-install-btn-"+entry.ID, p, tx.ExtPluginInstall())
						instBtn.OnClick(func() {
							id := entry.ID
							s.runTargetExtensionAction(id, "install", 120*time.Second, "plugin.install", kongrpc.PluginInstallInput{
								ID:        id,
								Source:    id,
								AutoGrant: true,
							})
						})
					} else {
						enabledVal := installed.Record.Enabled
						sw := kit.SettingsSwitchKeyed(c.Key("ext-enable-sw-"+entry.ID), &enabledVal).Label(tx.ExtPluginEnable()).Disabled(manualUpdateCheck)
						sw.OnChange(func() {
							id := entry.ID
							method := "plugin.disable"
							if enabledVal {
								method = "plugin.enable"
							}
							s.runTargetExtensionAction(id, method, 20*time.Second, method, map[string]string{"id": id})
						})
						manageBtn := kit.SettingsButton(c, "ext-manage-btn-"+entry.ID, p, tx.AgentsManageAction())
						manageBtn.OnClick(func() {
							s.NavigateSubpage("plugin_" + entry.ID)
						})
					}
				})
			})

			if snap.ErrPluginID == entry.ID && snap.ErrText != "" {
				ui.Row(c.Key("ext-err-"+entry.ID)).FillWidth().Padding(8, 10).Radius(8).
					Background(p.Danger.Alpha(.10)).Border(0.5, p.Danger.Alpha(.30)).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, snap.ErrText).FontSize(12).TextColor(p.Danger).Grow(1).MinWidth(0).Selectable()
				})
			}
		})
	}
}

func (s *Controller) artideckPluginSubpage(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	t := c.Theme()
	snap := s.extensionCatalogSnapshot()
	findInstalled := func(id string) (kongrpc.ExtensionStatusInfo, bool) {
		for _, ext := range snap.Installed {
			if ext.Record.ID == id {
				return ext, true
			}
		}
		return kongrpc.ExtensionStatusInfo{}, false
	}

	var entry kongrpc.OfficialCatalogEntry
	found := false
	for _, cat := range snap.Catalog {
		if cat.ID == "artideck" {
			entry = cat
			found = true
			break
		}
	}
	if !found {
		return
	}

	installed, isInstalled := findInstalled(entry.ID)
	busy := snap.BusyID == entry.ID
	isOfficialArtideck := installed.Record.Source == "official_catalog"
	forceUpdateAction := busy && snap.BusyAction == extensionForceUpdateAction
	manualUpdateCheck := busy && (snap.BusyAction == extensionCheckUpdateAction || forceUpdateAction)

	kit.SettingsCard(c, card, func() {
		ui.Column(c.Key("ext-bundle-card-"+entry.ID)).FillWidth().Padding(12, 0).Gap(10).Children(func() {
			ui.Row(c.Key("ext-bundle-hdr-" + entry.ID)).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
						ui.Text(c, entry.Name).FontSize(13.5).FontWeight(600).TextColor(p.Text).SingleLine()
						version := entry.RecommendedVersion
						if isInstalled && installed.Record.CurrentVersion != "" {
							version = installed.Record.CurrentVersion
							if isOfficialArtideck {
								version, _, _ = strings.Cut(version, "+artifacts.")
							}
						}
						if version != "" {
							ui.Box(c).Padding(2, 6).Radius(5).Background(p.SurfaceSubtle).Border(0.5, t.Text.Alpha(.10)).Children(func() {
								ui.Text(c, "v"+version).Font(s.host.MonoFontFamily()).FontSize(11).TextColor(p.Muted).SingleLine()
							})
						}
						ui.Text(c, tx.ExtPluginByAuthor(entry.UpstreamAuthor)).FontSize(11.5).TextColor(p.Muted).SingleLine()
					})
					ui.Text(c, tx.ExtArtideckSummary()).FontSize(12).TextColor(p.Muted)
				})

				if busy && !manualUpdateCheck {
					ui.Row(c.Key("ext-busy-" + entry.ID)).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
						kit.RenderPixelOrbitSpinner(c, 14, t.Dark, p, s.host.MotionDisabled(c))
						ui.Text(c, tx.ExtPluginWorking()).FontSize(12).TextColor(p.Muted).SingleLine()
					})
				} else if !isInstalled {
					instBtn := kit.SettingsPrimaryButton(c, "ext-install-btn-"+entry.ID, p, tx.ExtPluginInstall())
					instBtn.OnClick(func() {
						id := entry.ID
						s.runTargetExtensionAction(id, "install", 120*time.Second, "plugin.install", kongrpc.PluginInstallInput{
							ID:        id,
							Source:    id,
							AutoGrant: true,
						})
					})
				} else {
					enabledVal := installed.Record.Enabled
					sw := kit.SettingsSwitchKeyed(c.Key("ext-enable-sw-"+entry.ID), &enabledVal).Label(tx.ExtPluginEnable()).Disabled(manualUpdateCheck)
					sw.OnChange(func() {
						id := entry.ID
						method := "plugin.disable"
						if enabledVal {
							method = "plugin.enable"
						}
						s.runTargetExtensionAction(id, method, 20*time.Second, method, map[string]string{"id": id})
					})
				}
			})

			if snap.ErrPluginID == entry.ID && snap.ErrText != "" {
				ui.Row(c.Key("ext-err-"+entry.ID)).FillWidth().Padding(8, 10).Radius(8).
					Background(p.Danger.Alpha(.10)).Border(0.5, p.Danger.Alpha(.30)).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, snap.ErrText).FontSize(12).TextColor(p.Danger).Grow(1).MinWidth(0).Selectable()
				})
			}

			if isInstalled {
				ui.Box(c).FillWidth().Height(0.5).Background(t.Text.Alpha(.08))
				if isOfficialArtideck {
					s.artideckUpdateSettingsRow(c, p, installed, snap.BusyID != "", manualUpdateCheck, forceUpdateAction)
				}
				ui.Row(c.Key("ext-main-actions-"+entry.ID)).FillWidth().Padding(2, 0, 0, 0).Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(func() {
					if s.ConfirmExtUninstallID == entry.ID {
						cancelBtn := kit.SettingsButton(c, "ext-uninst-cancel-"+entry.ID, p, tx.ServerCancel())
						cancelBtn.OnClick(func() {
							s.ConfirmExtUninstallID = ""
							c.Services().Invalidate()
						})
						confirmBtn := kit.SettingsDangerButton(c, "ext-uninst-confirm-"+entry.ID, p, tx.ExtConfirmFullUninstall())
						confirmBtn.OnClick(func() {
							if snap.BusyID != "" {
								return
							}
							id := entry.ID
							s.ConfirmExtUninstallID = ""
							s.runTargetExtensionAction(id, "uninstall", 30*time.Second, "plugin.uninstall", kongrpc.PluginUninstallInput{
								ID:    id,
								Purge: true,
							})
						})
					} else {
						unBtn := kit.SettingsDangerButton(c, "ext-uninst-btn-"+entry.ID, p, tx.ExtUninstall())
						unBtn.OnClick(func() {
							s.ConfirmExtUninstallID = entry.ID
							c.Services().Invalidate()
						})
					}
				})
			}
		})
	})

	if !isInstalled {
		return
	}

	kit.SettingsHeading(c, p, tx.SettingsAdvancedOptions())
	s.artideckPluginAdvancedCard(c, p, card, artideckAdvancedCardState{
		entry:          entry,
		installed:      installed,
		previewSID:     snap.PreviewSID,
		busy:           snap.BusyID != "",
		doctorPluginID: snap.DoctorPluginID,
		doctorChecks:   snap.DoctorChecks,
	})
}

type artideckAdvancedCardState struct {
	entry          kongrpc.OfficialCatalogEntry
	installed      kongrpc.ExtensionStatusInfo
	previewSID     string
	busy           bool
	doctorPluginID string
	doctorChecks   []kongrpc.PluginDoctorCheck
}

func (s *Controller) artideckPluginAdvancedCard(c *ui.Context, p kit.Palette, card ui.Color, st artideckAdvancedCardState) {
	tx := s.host.Tx(c)
	t := c.Theme()
	entry := st.entry
	installed := st.installed
	previewSID := st.previewSID
	doctorPluginID := st.doctorPluginID
	doctorChecks := st.doctorChecks

	kit.SettingsCard(c, card, func() {
		ui.Column(c.Key("ext-adv-card-"+entry.ID)).FillWidth().Padding(10, 0).Gap(10).Children(func() {
			curProfile := installed.Record.EffectiveSetting("", "skills_profile", "full_workflow")
			ui.Row(c.Key("ext-prof-row-" + entry.ID)).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, tx.ExtWorkflowModeLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
					ui.Text(c, tx.ExtWorkflowModeDesc()).FontSize(11.5).TextColor(p.Muted)
				})
				profSel := curProfile
				sel := kit.SettingsSelect(c.Key("ext-prof-sel-"+entry.ID), &profSel, []kit.SelectOption{
					{Value: "full_workflow", Label: tx.ExtWorkflowFull()},
					{Value: "artifacts_only", Label: tx.ExtWorkflowArtifactsOnly()},
				})
				sel.OnChange(func() {
					s.host.ConfigureTargetExtensionSetting(entry.ID, "skills_profile", profSel)
				})
			})

			curOpenMode := installed.Record.EffectiveSetting("", "open_mode", "timeline_card_only")
			ui.Row(c.Key("ext-open-row-" + entry.ID)).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, tx.ExtOpenModeLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
					ui.Text(c, tx.ExtOpenModeDesc()).FontSize(11.5).TextColor(p.Muted)
				})
				openSel := curOpenMode
				sel := kit.SettingsSelect(c.Key("ext-open-sel-"+entry.ID), &openSel, []kit.SelectOption{
					{Value: "timeline_card_only", Label: tx.ExtOpenModeCardOnly()},
					{Value: "right_panel", Label: tx.ExtOpenModeRightPanel()},
					{Value: "external_browser", Label: tx.ExtOpenModeExternalBrowser()},
				})
				sel.OnChange(func() {
					s.host.ConfigureTargetExtensionSetting(entry.ID, "open_mode", openSel)
				})
			})

			s.artideckLANSettings(c, p, previewSID, installed.ArtideckLAN, st.busy)

			ui.Row(c.Key("ext-actions-"+entry.ID)).FillWidth().Padding(4, 0, 0, 0).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				srcBtn := kit.SettingsButton(c, "ext-src-btn-"+entry.ID, p, tx.ExtOpenUpstreamRepo())
				srcBtn.OnClick(func() {
					s.host.OpenInternalBrowserURL(previewSID, entry.UpstreamRepo)
				})

				docBtn := kit.SettingsButton(c, "ext-doctor-btn-"+entry.ID, p, tx.ExtRunDiagnostics())
				docBtn.OnClick(func() {
					s.runTargetExtensionDoctor(previewSID, entry.ID)
				})
			})

			if doctorPluginID == entry.ID && len(doctorChecks) > 0 {
				ui.Column(c.Key("ext-doc-results-"+entry.ID)).FillWidth().Padding(8, 10).Radius(8).
					Background(p.SurfaceSubtle).Border(0.5, t.Text.Alpha(.09)).Gap(4).Children(func() {
					for _, chk := range doctorChecks {
						mark := "✓ "
						col := p.Success
						if !chk.OK {
							mark = "✕ "
							col = p.Danger
						}
						ui.Text(c, fmt.Sprintf("%s%s — %s", mark, chk.Name, chk.Detail)).
							Font(s.host.MonoFontFamily()).FontSize(11).TextColor(col)
					}
				})
			}
		})
	})
}

type artideckLANPickerState struct {
	serverID  string
	serverGen uint64
	open      bool
}

type artideckLANQRState struct {
	serverID string
	baseURL  string
	linkURL  string
	bitmap   *ui.Bitmap
	open     bool
}

func (s *Controller) artideckLANSettings(c *ui.Context, p kit.Palette, serverID string, lan *kongrpc.ArtideckLANStatus, extensionBusy bool) {
	pending := s.host.ArtideckLANActionPending(serverID)
	busy := extensionBusy || pending
	picker := &s.artideckLANPicker
	if picker.open && (lan == nil || lan.Enabled || len(lan.Networks) < 2 || busy ||
		picker.serverID != serverID || picker.serverGen != s.host.ServerGenFor(serverID)) {
		*picker = artideckLANPickerState{}
	}
	if lan == nil {
		return
	}

	tx := s.host.Tx(c)
	kit.SettingsRule(c, p)
	ui.Column(c.Key("ext-artideck-lan-" + serverID)).FillWidth().Gap(4).Children(func() {
		drafting := picker.open
		kit.SettingsRow(c, p, tx.ExtArtideckLANAccess(), tx.ExtArtideckLANDescription(), func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
				if pending {
					kit.RenderPixelOrbitSpinner(c, 13, c.Theme().Dark, p, s.host.MotionDisabled(c))
				}
				checked := lan.Enabled
				kit.SettingsSwitchKeyed(c.Key("ext-artideck-lan-switch"), &checked).
					Label(tx.ExtArtideckLANAccess()).Busy(pending).Disabled(busy).OnChange(func() {
					switch {
					case !checked:
						s.host.ConfigureTargetArtideckLAN(false, "")
					case len(lan.Networks) == 0:
						s.host.QueueToast("info", tx.ExtArtideckLANAccess(), tx.ExtArtideckLANNoNetwork())
					case len(lan.Networks) == 1:
						s.host.ConfigureTargetArtideckLAN(true, lan.Networks[0].ID)
					case drafting:
						*picker = artideckLANPickerState{}
					default:
						*picker = artideckLANPickerState{serverID: serverID, serverGen: s.host.ServerGenFor(serverID), open: true}
					}
				})
			})
		})
		if drafting || (lan.Enabled && len(lan.Networks) != 0) {
			s.artideckLANNetworkPicker(c, p, lan, busy, drafting)
		}
		s.artideckLANResult(c, p, serverID, lan, busy)
	})
	kit.SettingsRule(c, p)
}

func (s *Controller) artideckLANNetworkPicker(c *ui.Context, p kit.Palette, lan *kongrpc.ArtideckLANStatus, busy, drafting bool) {
	tx := s.host.Tx(c)
	kit.SettingsRow(c, p, tx.ExtArtideckLANNetwork(), "", func() {
		options := make([]kit.SelectOption, 0, len(lan.Networks))
		selected := ""
		chosenLabel := tx.ExtArtideckLANChooseNetwork()
		for _, network := range lan.Networks {
			label := tx.ExtArtideckLANNetworkOption(network.Interface, network.IP, network.Subnet)
			options = append(options, kit.SelectOption{Value: network.ID, Label: label})
			if lan.Enabled && network.ID == lan.Selection {
				selected, chosenLabel = network.ID, label
			}
		}
		cfg := kit.SettingsSelectOptions{Placeholder: tx.ExtArtideckLANChooseNetwork()}
		if drafting {
			cfg.Open = &s.artideckLANPicker.open
		}
		sel := kit.SettingsSelect(c.Key("ext-artideck-lan-network"), &selected, options, cfg).
			Label(tx.ExtArtideckLANNetwork()).Value(chosenLabel).MinWidth(192).Disabled(busy)
		if drafting {
			sel.AutoFocus()
		}
		sel.OnChange(func() {
			if selected != "" {
				s.artideckLANPicker = artideckLANPickerState{}
				s.host.ConfigureTargetArtideckLAN(true, selected)
			}
		})
	})
}

func (s *Controller) artideckLANResult(c *ui.Context, p kit.Palette, serverID string, lan *kongrpc.ArtideckLANStatus, busy bool) {
	tx := s.host.Tx(c)
	qr := &s.artideckLANQR
	if qr.open && (!lan.Enabled || lan.State != kongrpc.ArtideckLANReady || lan.URL == "" || qr.serverID != serverID || qr.baseURL != lan.URL) {
		*qr = artideckLANQRState{}
	}
	if lan.Enabled && lan.State == kongrpc.ArtideckLANReady && lan.URL != "" {
		issueQR := func() {
			s.host.IssueTargetArtideckLANLink(func(link string, err error) {
				if err != nil || link == "" {
					return
				}
				code, qErr := qrcode.New(link, qrcode.Medium)
				if qErr != nil {
					return
				}
				*qr = artideckLANQRState{
					serverID: serverID,
					baseURL:  lan.URL,
					linkURL:  link,
					bitmap:   ui.NewBitmap(code.Image(320)),
					open:     true,
				}
				s.host.InvalidateAllWindows()
			})
		}
		kit.SettingsRow(c, p, tx.ExtArtideckLANAddress(), lan.URL, func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				qrBtn := kit.SettingsButton(c, "ext-artideck-lan-qr", p, tx.ExtArtideckLANQRCode()).
					Tooltip(tx.ExtArtideckLANLinkExpires()).Disabled(busy).OnClick(func() {
					if qr.open {
						qr.open = false
						s.host.InvalidateAllWindows()
						return
					}
					issueQR()
				})
				t := c.Theme()
				_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
				kit.PhonePopoverOrSheet(c, qrBtn, kit.PhonePopoverSheetOpts{
					Key:              "artideck-lan-qr-sheet",
					Open:             &qr.open,
					Title:            tx.ExtArtideckLANQRCode(),
					SheetBg:          popupColor,
					BorderCol:        p.Border,
					DragHeaderHeight: 56,
				}, func(panel ui.Element, sheet bool) {
					if qr.bitmap == nil {
						return
					}
					if !sheet {
						panel.Label(tx.ExtArtideckLANQRCode()).Width(224).Padding(12).Radius(10).
							Background(popupColor).Border(1, t.Text.Alpha(.12)).
							Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.22)).
							AttachTo(qrBtn, ui.AnchorTop, ui.AnchorBottom).AttachEdgeMargin(0).Margin(0, 0, 8, 0)
					} else {
						ui.Text(c, tx.ExtArtideckLANQRCode()).FontSize(15).FontWeight(600).
							TextColor(p.Text).Padding(2, 4, 6, 4).SingleLine()
					}
					ui.Column(c).FillWidth().AlignItems(ui.Center).Gap(10).Padding(4, 0, 8, 0).Children(func() {
						ui.Box(c).Padding(8).Radius(8).Background(ui.Hex("#ffffff")).Children(func() {
							ui.Image(c, qr.bitmap).Size(172, 172)
						})
						ui.Text(c, tx.ExtArtideckLANQRHint()).FontSize(11.5).TextColor(p.Muted).TextAlign(ui.Center)
						kit.SettingsButton(c, "ext-artideck-lan-qr-refresh", p, tx.ExtArtideckLANQRRefresh()).
							Disabled(busy).OnClick(issueQR)
					})
				})
				kit.SettingsButton(c, "ext-artideck-lan-copy", p, tx.ExtArtideckLANCopyLink()).
					Tooltip(tx.ExtArtideckLANLinkExpires()).Disabled(busy).OnClick(s.host.CopyTargetArtideckLANLink)
			})
		})
		ui.Text(c, tx.ExtArtideckLANAddressHint()).FontSize(11.5).TextColor(p.Muted)
		return
	}
	var note string
	color := p.Muted
	switch {
	case lan.State == kongrpc.ArtideckLANUnavailable, lan.State == kongrpc.ArtideckLANNoNetwork && lan.Enabled && lan.Selection != "":
		note, color = tx.ExtArtideckLANUnavailable(), p.Warning
	case !lan.Enabled && len(lan.Networks) == 0, lan.State == kongrpc.ArtideckLANNoNetwork:
		note = tx.ExtArtideckLANNoNetwork()
	case lan.State == kongrpc.ArtideckLANBindFailed:
		note, color = tx.ExtArtideckLANBindFailed(), p.Warning
	case lan.State == kongrpc.ArtideckLANInactive:
		note = tx.ExtArtideckLANInactive()
	case lan.State == kongrpc.ArtideckLANReady:
		note = tx.ExtArtideckLANNotReady()
	}
	if note != "" {
		ui.Text(c, note).FontSize(11.5).TextColor(color)
	}
}

func (s *Controller) artideckUpdateSettingsRow(c *ui.Context, p kit.Palette, installed kongrpc.ExtensionStatusInfo, busy, manualCheck, forceUpdating bool) {
	tx := s.host.Tx(c)
	state := installed.UpdateState
	if forceUpdating && state != "applying" {
		state = "applying"
	} else if manualCheck && state != "applying" {
		state = "checking"
	}
	if !installed.Record.Enabled {
		state = ""
	}
	status := tx.ExtArtideckUpdateIdle()
	if !installed.Record.Enabled {
		status = tx.ExtArtideckUpdateDisabled()
	}
	statusColor := p.Muted
	switch state {
	case "checking":
		status = tx.UpdatesStatusChecking()
	case "applying":
		status = artideckApplyingStatusText(tx, installed)
	case "current":
		status = tx.UpdatesStatusUpToDate()
	case "waiting_for_idle":
		status = tx.ExtArtideckUpdateWaiting()
	case "updated":
		status = tx.ExtArtideckUpdateInstalled()
	case "failed":
		status = tx.ExtArtideckUpdateFailed()
		statusColor = p.Danger
	}
	triggerUpdate := func(action string, force bool) {
		s.runTargetExtensionAction(installed.Record.ID, action, 120*time.Second, "plugin.check_update", kongrpc.PluginCheckUpdateInput{
			ID:    installed.Record.ID,
			Force: force,
		})
	}
	inFlight := state == "checking" || state == "applying"
	disabled := !installed.Record.Enabled || busy || inFlight
	row := ui.Row(c.Key("ext-artideck-updates")).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center)
	labelMinW := float32(0)
	if kit.IsPhoneWorkspace(c) || state == "failed" {
		row.Wrap().GapX(12).GapY(8)
		labelMinW = 176
	}
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(labelMinW).Gap(2).Children(func() {
			if installed.RuntimeVersion != "" {
				ui.Text(c, tx.ExtArtideckRuntimeVersion(installed.RuntimeVersion)).FontSize(12.5).FontWeight(500).TextColor(p.Text)
			}
			ui.Text(c, status).FontSize(11.5).TextColor(statusColor)
			if state == "failed" && installed.UpdateError != "" {
				ui.Text(c, installed.UpdateError).FontSize(11.5).TextColor(statusColor).Selectable()
			}
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			switch state {
			case "checking", "applying":
				kit.RenderPixelOrbitSpinner(c, 13, c.Theme().Dark, p, s.host.MotionDisabled(c))
				kit.SettingsButton(c, "ext-check-update-btn-artideck", p, tx.UpdatesActionCheck()).Disabled(true)
			case "waiting_for_idle":
				kit.SettingsPrimaryButton(c, "ext-force-update-btn-artideck", p, tx.ExtArtideckForceRestartUpdate()).
					Tooltip(tx.ExtArtideckForceRestartUpdateTooltip()).
					Disabled(disabled).
					OnClick(func() { triggerUpdate(extensionForceUpdateAction, true) })
			case "failed":
				kit.SettingsButton(c, "ext-check-update-btn-artideck", p, tx.UpdatesActionCheck()).
					Disabled(disabled).
					OnClick(func() { triggerUpdate(extensionCheckUpdateAction, false) })
				kit.SettingsButton(c, "ext-force-update-btn-artideck", p, tx.ExtArtideckForceRestartUpdate()).
					Tooltip(tx.ExtArtideckForceRestartUpdateTooltip()).
					Disabled(disabled).
					OnClick(func() { triggerUpdate(extensionForceUpdateAction, true) })
			default:
				kit.SettingsButton(c, "ext-check-update-btn-artideck", p, tx.UpdatesActionCheck()).
					Disabled(disabled).
					OnClick(func() { triggerUpdate(extensionCheckUpdateAction, false) })
			}
		})
	})
}

func artideckApplyingStatusText(tx locales.Messages, installed kongrpc.ExtensionStatusInfo) string {
	var base string
	switch installed.UpdatePhase {
	case "downloading_bundle":
		base = tx.ExtArtideckUpdateDownloadingBundle()
	case "downloading_runtime":
		base = tx.ExtArtideckUpdateDownloadingRuntime()
	case "verifying":
		base = tx.ExtArtideckUpdateVerifying()
	case "activating":
		base = tx.ExtArtideckUpdateActivating()
	default:
		base = tx.ExtArtideckUpdateApplying()
	}
	target := strings.TrimSpace(installed.UpdateTargetVersion)
	if target == "" {
		return base
	}
	cur := strings.TrimSpace(installed.RuntimeVersion)
	if cur != "" && cur != target {
		return fmt.Sprintf("%s (v%s → v%s)", base, cur, target)
	}
	return fmt.Sprintf("%s (v%s)", base, target)
}

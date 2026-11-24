package main

import (
	"context"
	"fmt"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"
	"kong/internal/kongd"
	"kong/locales"
)

func (a *app) devicesSettings(c *ui.Context, p uiPalette, card ui.Color) {
	target := a.effectiveSettingsTarget()
	if target != localServerID {
		a.remoteDeviceDevicesSettings(c, p, card, target)
		return
	}
	if !a.isDesktopPlatform() {
		a.mobileDeviceStatusSection(c, p, card)
		a.discoveredHostsSection(c, p, card)
		a.remoteHostsSettings(c, p, card)
		settingsCardGap(c)
		a.mobileAdvancedNetworkSection(c, p, card)
		ui.Box(c).Height(8)
		return
	}
	t := c.Theme()
	tx := a.tx(c)
	_, _, _, _, _, trackColor, _, _ := settingsSurfacesFor(t)
	text := func(key string) string { return locales.Catalog.Format(a.effectiveLocale(c), "server"+key, nil) }
	s := &a.server
	if !s.clientSyncedKnown {
		s.clientSynced = a.prefs.Server
		s.clientSyncedKnown = true
	}
	disabled := !s.connected || s.busy || s.stopping
	n := s.status.Network

	thisDeviceHeading := tx.ServerThisMacHeading()
	if runtime.GOOS != "darwin" {
		thisDeviceHeading = tx.ServerThisDeviceHeading()
	}
	settingsHeading(c, p, thisDeviceHeading, true)
	settingsCard(c, card, func() {
		ui.Row(c).Padding(12, 0).Gap(12).AlignItems(ui.Center).Children(func() {
			settingsCategoryIcon(c, settingsCategories[0], 34)
			ui.Column(c).Grow(1).Gap(3).Children(func() {
				ui.Text(c, "Kong Server").FontSize(13.5).FontWeight(600).TextColor(p.Text)
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					dotColor := p.Muted.Alpha(.6)
					subtitle := text("Stopped")
					if s.status.Running && !s.connected {
						subtitle = text("Disconnected")
						dotColor = p.Warning
					}
					if s.stopping {
						subtitle = text("Stopping")
						dotColor = p.Warning
					} else if s.connecting {
						subtitle = text("Starting")
						dotColor = p.Warning
					} else if s.connected {
						subtitle = fmt.Sprintf("%s %s", text("RunningFor"), serverUptime(s.status.StartedAt))
						dotColor = p.Success
					}
					renderPixelStateDot(c, 8, dotColor, dotColor.Mix(ui.Hex("#ffffff"), 0.28), s.stopping || s.connecting, a.agentMotionDisabled(c))
					ui.Text(c, subtitle).FontSize(11.5).TextColor(p.Muted)
					b := ui.ButtonBase(c.Key("server-info")).Size(18, 18).Radius(9).Center().Label(text("Information")).Tooltip(text("Information")).OnClick(func() { s.infoOpen = !s.infoOpen })
					if b.Hovered() || s.infoOpen {
						b.Background(t.Text.Alpha(.08))
					}
					b.Children(func() { infoIcon.standardView(c, p.Muted) })
					infoRows := [][2]string{
						{text("RunningVersion"), s.status.Version},
						{text("AfterRestart"), kongd.Version},
						{text("APIRevision"), fmt.Sprint(s.status.APIRevision)},
					}
					popoverH := float32(81)
					if s.status.HostID != "" {
						infoRows = append(infoRows, [2]string{text("HostID"), s.status.HostID})
						popoverH = 104
					}
					panel := ui.Popover(c, b, &s.infoOpen, func() {
						for _, row := range infoRows {
							ui.Row(c).Height(15).Shrink(0).Gap(8).AlignItems(ui.Center).Children(func() {
								ui.Text(c, row[0]).Width(90).Shrink(0).SingleLine().TextAlign(ui.End).FontSize(12).TextColor(p.Text)
								ui.Text(c, row[1]).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").FontSize(12).TextColor(p.Text)
							})
						}
					})
					panel.Label(text("Information")).Width(318).Height(popoverH).Padding(10, 15).Gap(8).
						AttachTo(b, ui.AnchorTop, ui.AnchorBottom).AttachEdgeMargin(0).Margin(0, 0, 8, 0)
				})
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				settingsPrimaryButton(c, "server-pair", p, tx.ServerPairNewDevice()).
					Disabled(!a.canPairServer()).
					OnClick(a.createServerPairing)
				if s.connected {
					settingsDangerButton(c, "server-stop", p, text("Stop")).Disabled(disabled).OnClick(a.confirmStopServer)
				} else {
					settingsPrimaryButton(c, "server-start", p, text("Start")).Disabled(s.connecting || s.stopping).OnClick(a.connectServerAsync)
				}
			})
		})
		if s.lastErr != "" && s.lastErrScope == serverErrScopeServer {
			settingsRule(c, p)
			serverErrorRow(c, "server-error-server", p, a.msg(), s.lastErr, func() {
				s.lastErr = ""
				a.invalidateAllWindows()
			})
		}
		available := s.connected && ((s.status.Version != "" && s.status.Version != kongd.Version) || s.status.APIRevision < kongd.APIRevision)
		if s.updatePending {
			settingsRule(c, p)
			settingsRow(c, p, text("UpdatePending"), text("UpdatePendingDetail"), func() {
				settingsPrimaryButton(c, "server-update-pending", p, text("Update")).Disabled(disabled).OnClick(a.openServerUpdatePrompt)
			})
		} else if available {
			settingsRule(c, p)
			settingsRow(c, p, text("UpdateAvailable"), text("UpdateDetail"), func() {
				settingsPrimaryButton(c, "server-update", p, text("Update")).Disabled(disabled).OnClick(a.confirmRestartServer)
			})
		}

		// Local Network (LAN) direct TLS listener toggle + listening addresses copy
		settingsRule(c, p)
		lanVal := s.draft.LANEnabled
		lanDetail := tx.ServerLANDirectDetail()
		if len(n.LANAddresses) > 0 {
			lanDetail = tx.ServerLANListening(strings.Join(n.LANAddresses, ", "))
		}
		settingsRow(c, p, tx.ServerLANDirect(), lanDetail, func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				if len(n.LANAddresses) > 0 {
					now := c.Now()
					copiedUntil := ui.Local(c.Root(), "server-copy-lan-until", func() time.Time { return time.Time{} })
					copyLabel := text("Copy")
					copyIc := copyIcon
					if rem := copiedUntil.Sub(now); rem > 0 {
						copyLabel = text("Copied")
						copyIc = copiedIcon
						c.After(rem)
					}
					services := c.Services()
					settingsIconButton(c, "server-copy-address", p, copyLabel, copyIc).Tooltip(n.LANAddresses[0]).OnClick(func() {
						services.WriteClipboard(n.LANAddresses[0])
						*copiedUntil = c.Now().Add(2 * time.Second)
						a.invalidateAllWindows()
					})
				}
				settingsSwitchKeyed(c.Key("server-lan-enabled"), &lanVal).
					Label(tx.ServerLANDirect()).
					Disabled(disabled).
					OnChange(func() {
						s.draft.LANEnabled = lanVal
						a.applyServerSettings()
					})
			})
		})

		// Cross-network hybrid P2P (Iroh: Ed25519 QUIC + instant relay + automatic UDP hole punching)
		settingsRule(c, p)
		p2pVal := s.draft.P2PEnabled
		p2pDetail := tx.ServerP2PDetail()
		if p2pVal && s.connected {
			switch {
			case n.IrohRelayError != "" && !n.IrohRelayConnected:
				p2pDetail = tx.ServerP2PErrorFmt(n.IrohRelayError)
			case n.IrohRelayURL != "":
				p2pDetail = tx.ServerP2PRelayFmt(a.formatIrohRelayDisplay(n.IrohRelayURL))
			case n.IrohEndpointID != "":
				p2pDetail = tx.ServerP2PReady()
			default:
				p2pDetail = tx.ServerP2PStarting()
			}
		}
		settingsRow(c, p, tx.ServerP2PDirect(), p2pDetail, func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				if p2pVal && s.connected && len(n.P2PAddresses) > 0 {
					now := c.Now()
					copiedUntil := ui.Local(c.Root(), "server-copy-p2p-until", func() time.Time { return time.Time{} })
					copyLabel := text("Copy")
					copyIc := copyIcon
					if rem := copiedUntil.Sub(now); rem > 0 {
						copyLabel = text("Copied")
						copyIc = copiedIcon
						c.After(rem)
					}
					services := c.Services()
					settingsIconButton(c, "server-copy-p2p-address", p, copyLabel, copyIc).Tooltip(n.P2PAddresses[0]).OnClick(func() {
						services.WriteClipboard(n.P2PAddresses[0])
						*copiedUntil = c.Now().Add(2 * time.Second)
						a.invalidateAllWindows()
					})
				}
				if p2pVal && s.connected {
					settingsButton(c, "server-p2p-diagnose", p, tx.ServerP2PDiagnose()).
						Disabled(disabled).
						OnClick(a.openP2PDiagnostics)
					probeLbl := tx.ServerP2PRefresh()
					if s.p2pProbing {
						probeLbl = tx.ServerP2PRefreshing()
					}
					settingsButton(c, "server-p2p-probe", p, probeLbl).
						Disabled(disabled || s.p2pProbing).
						OnClick(a.probeP2PAsync)
				}
				settingsSwitchKeyed(c.Key("server-p2p-enabled"), &p2pVal).
					Label(tx.ServerP2PDirect()).
					Disabled(disabled).
					OnChange(func() {
						s.draft.P2PEnabled = p2pVal
						a.applyServerSettings()
					})
			})
		})
		if p2pVal && s.connected {
			p2pWarn := ""
			if n.IrohRelayConnected && !n.IrohHasPublicAddr && len(n.IrohDirectAddrs) > 0 {
				if n.IrohFakeIPTUN {
					p2pWarn = tx.ServerP2PWarningFakeIPTUN()
				} else {
					p2pWarn = tx.ServerP2PWarningNoPublicUDP()
				}
			}
			var probeParts []string
			if len(s.p2pProbe.RelayProbes) > 0 {
				for _, pr := range s.p2pProbe.RelayProbes {
					host := a.formatIrohRelayDisplay(pr.URL)
					if pr.Reachable {
						entry := fmt.Sprintf("%s %dms", host, pr.RTTMs)
						if pr.FakeIP {
							entry += " (" + tx.ServerP2PProbeFakeIPTag() + ")"
						}
						probeParts = append(probeParts, entry)
					} else {
						probeParts = append(probeParts, fmt.Sprintf("%s %s", host, tx.ServerP2PProbeRelayUnreachable()))
					}
				}
			}
			if p2pWarn != "" || len(probeParts) > 0 {
				ui.Column(c.Key("server-p2p-diagnostics")).FillWidth().Gap(4).Padding(0, 0, 10, 0).Selectable().Children(func() {
					if p2pWarn != "" {
						ui.Text(c, p2pWarn).FontSize(11.5).TextColor(p.Warning)
					}
					if len(probeParts) > 0 {
						modeSummary := tx.ServerP2PProbeSummaryRelayOnly()
						if s.p2pProbe.HolePunchReady {
							modeSummary = tx.ServerP2PProbeSummaryDirect()
						}
						ui.Text(c, modeSummary+" · "+strings.Join(probeParts, " · ")).
							FontSize(11).Font(a.monoFontFamily()).TextColor(p.Muted)
					}
				})
			}
		}

		// Primary reachable address row (when Tailscale address differs from LAN or MagicDNS disabled)
		address := n.Address
		addrDetail := serverRemoteAddressDetail(tx, s)
		if address != "" && (len(n.LANAddresses) == 0 || address != n.LANAddresses[0]) {
			settingsRule(c, p)
			settingsRow(c, p, text("RemoteAddress"), addrDetail, func() {
				label := text("Copy")
				icon := copyIcon
				if time.Now().Before(s.copiedUntil) {
					label = text("Copied")
					icon = copiedIcon
				}
				services := c.Services()
				settingsIconButton(c, "server-copy-remote-address", p, label, icon).Tooltip(label).OnClick(func() {
					services.WriteClipboard(address)
					s.copiedUntil = time.Now().Add(2 * time.Second)
					a.invalidateAllWindows()
				})
			})
		} else if address == "" && len(n.LANAddresses) == 0 {
			settingsRule(c, p)
			settingsRow(c, p, text("RemoteAddress"), addrDetail, func() {
				if s.connected && n.SignedIn && s.draft.Serve && (n.MagicDNSDisabled || n.Error != "") {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
						if n.MagicDNSDisabled && isDefaultTailscaleControlURL(s.draft.ControlURL) {
							settingsButton(c, "server-open-dns-settings", p, tx.ServerOpenDNSSettings()).
								OnClick(func() { _ = a.openServerExternalURL("https://login.tailscale.com/admin/dns") })
						}
						settingsButton(c, "server-retry-serve", p, tx.ServerRetryServe()).
							Tooltip(tx.ServerRetryServeTooltip()).
							Disabled(disabled).
							OnClick(a.retryTailscaleServe)
					})
				}
			})
		}

		// iCloud Auto-Mesh status row (Apple platforms only)
		if runtime.GOOS == "darwin" {
			settingsRule(c, p)
			cloudSt, cloudSyncing, _, cloudErr := a.appleCloudStatusSnapshot()
			cloudDetail := tx.ServerICloudUnsupported()
			switch cloudSt.State {
			case "available":
				cloudDetail = tx.ServerICloudSynced()
			case "signed_out":
				cloudDetail = tx.ServerICloudSignedOut()
			case "restricted":
				cloudDetail = tx.ServerICloudRestricted()
			case "not_provisioned":
				cloudDetail = tx.ServerICloudNotProvisioned()
			case "temporarily_unavailable":
				cloudDetail = tx.ServerICloudTemporarilyUnavailable()
			}
			if cloudErr != "" {
				cloudDetail = cloudErr
			}
			settingsRow(c, p, tx.ServerICloudMesh(), cloudDetail, func() {
				if cloudSt.State == "available" || cloudSt.State == "temporarily_unavailable" {
					settingsButton(c, "server-icloud-sync", p, tx.ServerICloudSyncNow()).
						Disabled(cloudSyncing).
						OnClick(a.triggerCloudMeshSyncAndPublish)
				}
			})
		}

	})
	settingsHeading(c, p, "Tailscale")
	settingsCard(c, card, func() {
		n := s.status.Network
		modeIdx := 1 // Built-in default if draft.TailscaleMode == "" (tests/legacy)
		if !s.draft.TailscaleEnabled || s.draft.TailscaleMode == "off" {
			modeIdx = 2
		} else if s.draft.TailscaleMode == "auto" {
			modeIdx = 0
		}
		settingsRow(c, p, tx.ServerTailscaleModeLabel(), tx.ServerTailscaleModeDetail(), func() {
			a.segmented(c, &modeIdx, tx.ServerTailscaleModeAuto(), tx.ServerTailscaleModeBuiltIn(), tx.ServerTailscaleModeOff()).
				Label(tx.ServerTailscaleModeLabel()).
				MinWidth(228).Shrink(0).
				Disabled(disabled).
				OnChange(func() {
					switch modeIdx {
					case 0:
						s.draft.TailscaleEnabled = true
						s.draft.TailscaleMode = "auto"
					case 1:
						s.draft.TailscaleEnabled = true
						s.draft.TailscaleMode = "tsnet"
					default:
						s.draft.TailscaleEnabled = false
						s.draft.TailscaleMode = "off"
					}
					a.applyServerSettings()
				})
		})

		if modeIdx == 0 && n.ActiveTailscaleMode != "tailscaled" && !n.SignedIn {
			settingsRule(c, p)
			settingsRow(c, p, tx.ServerTailscaleAutoWaiting(), "", func() {
				settingsButton(c, "server-switch-builtin-tsnet", p, tx.ServerTailscaleModeBuiltIn()).
					Disabled(disabled).
					OnClick(func() {
						s.draft.TailscaleEnabled = true
						s.draft.TailscaleMode = "tsnet"
						a.applyServerSettings()
						a.openTailnetSignInSheet()
					})
			})
		} else if modeIdx != 2 {
			settingsRule(c, p)
			statusTitle, statusDetail := tailscaleStatusPresentation(tx, s)
			if modeIdx == 0 && n.ActiveTailscaleMode == "tailscaled" && n.SignedIn {
				statusTitle = tx.ServerTailscaleAutoAdopted()
			}
			authURL := tailscaleActiveAuthURL(s)
			enrolling := !n.SignedIn && !s.signingOut && (authURL != "" || s.signingIn || (s.draft.TailscaleEnabled && s.draft.TailscaleMode == "tsnet" && n.State == "starting"))

			serverIdentityRow(c, p, statusTitle, statusDetail, trackColor, func() {
				switch {
				case modeIdx == 0 && n.ActiveTailscaleMode == "tailscaled":
					if len(n.TailscaleAddresses) > 0 {
						ui.Text(c, n.TailscaleAddresses[0]).FontSize(11.5).Font(a.monoFontFamily()).TextColor(p.Muted).SingleLine().Ellipsis("…").MaxWidth(220)
					}
				case s.signingOut:
					settingsButton(c, "server-signout", p, text("SignOut")).Disabled(true)
				case n.SignedIn || n.NeedsMachineAuth:
					settingsButton(c, "server-signout", p, text("SignOut")).Disabled(disabled).OnClick(func() {
						a.confirmServerAction(text("SignOutTitle"), text("SignOutDetail"), text("SignOutConfirm"), a.signOutTailscale)
					})
				case enrolling:
					ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
						if authURL != "" {
							settingsPrimaryButton(c, "server-signin-reopen", p, tx.ServerTailscaleReopen()).
								Tooltip(tx.ServerTailscaleReopenTooltip()).
								Disabled(!s.connected || s.stopping).
								OnClick(a.reopenTailscaleSignIn)
						}
						settingsButton(c, "server-signin-cancel", p, text("Cancel")).
							Tooltip(tx.ServerTailscaleCancelSignInTooltip()).
							Disabled(!s.connected || s.stopping).
							OnClick(a.cancelTailscaleSignIn)
					})
				default:
					settingsPrimaryButton(c, "server-signin", p, tx.ServerTailscaleSignInAction()).
						Disabled(disabled).
						OnClick(a.openTailnetSignInSheet)
				}
			})

			settingsRule(c, p)
			serveVal := n.SignedIn && s.draft.Serve
			settingsRow(c, p, text("Serve"), text("ServeDetail"), func() {
				settingsSwitchKeyed(c.Key("server-serve"), &serveVal).
					Label(text("Serve")).
					Disabled(disabled || !n.SignedIn).
					OnChange(func() {
						s.draft.Serve = serveVal
						if serveVal {
							s.draft.TailscaleEnabled = true
							if s.draft.TailscaleMode == "" || s.draft.TailscaleMode == "off" {
								s.draft.TailscaleMode = "tsnet"
							}
						}
						a.applyServerSettings()
					})
			})

			if modeIdx == 1 {
				settingsRule(c, p)
				hostnameDetail := text("HostnameDetail")
				if n.SignedIn && n.DNSName != "" {
					assignedShort := strings.Split(n.DNSName, ".")[0]
					if assignedShort != "" && !strings.EqualFold(assignedShort, strings.TrimSpace(s.draft.Hostname)) {
						hostnameDetail = tx.ServerHostnameAssignedFmt(n.DNSName)
					}
				}
				settingsRow(c, p, text("Hostname"), hostnameDetail, func() {
					field := settingsTextField(c, "server-hostname", &s.draft.Hostname, text("Hostname"), "", 240).
						Disabled(disabled).
						OnChange(func() { s.settingsDirty = true }).OnSubmit(a.applyServerSettings).OnUnmount(a.applyServerSettings)
					if field.FocusLeft() {
						a.applyServerSettings()
					}
				})
			}

			settingsRule(c, p)
			tagged := len(n.Tags) > 0 || (!n.SignedIn && strings.TrimSpace(s.draft.AdvertiseTags) != "")
			restrictVal := !tagged && (s.draft.RestrictAccount || !s.draft.AllowTailnetMembers)
			var restrictDetail string
			switch {
			case tagged:
				restrictDetail = text("TaggedAccount")
			case restrictVal && n.SignedIn && n.LoginName != "" && n.LoginName != "tagged-devices":
				restrictDetail = tx.ServerRestrictVerifyLoginFmt(n.LoginName)
			case restrictVal:
				restrictDetail = tx.ServerRestrictVerifyOwner()
			default:
				restrictDetail = tx.ServerRestrictAccountDetail()
			}
			settingsRow(c, p, text("RestrictAccount"), restrictDetail, func() {
				settingsSwitchKeyed(c.Key("server-restrict"), &restrictVal).
					Label(text("RestrictAccount")).
					Disabled(disabled || tagged).
					OnChange(func() {
						s.draft.RestrictAccount = restrictVal
						s.draft.AllowTailnetMembers = !restrictVal
						a.applyServerSettings()
					})
			})

			if modeIdx == 1 {
				settingsRule(c, p)
				a.tailscaleMainTagsSection(c, p, tx, trackColor, disabled)

				settingsRule(c, p)
				controlDetail := tx.ServerControlDetailSignedOut()
				if n.SignedIn {
					controlDetail = tx.ServerControlDetailSignedIn()
				}
				controlDisplay := "Tailscale"
				controlTooltip := "https://controlplane.tailscale.com"
				if !isDefaultTailscaleControlURL(s.draft.ControlURL) {
					controlDisplay = strings.TrimSpace(s.draft.ControlURL)
					controlTooltip = controlDisplay
				}
				settingsRow(c, p, text("ControlServer"), controlDetail, func() {
					ui.Text(c, controlDisplay).FontSize(12).TextColor(p.Muted).SingleLine().Ellipsis("…").MaxWidth(260).Tooltip(controlTooltip)
				})
			}
		}

		if n.SmallMTUWarning {
			mtuParts := make([]string, 0, len(n.SmallMTUInterfaces))
			for _, iface := range n.SmallMTUInterfaces {
				mtuParts = append(mtuParts, fmt.Sprintf("%s (MTU %s)", iface.Name, strconv.Itoa(iface.MTU)))
			}
			smallMTUText := tx.ServerSmallMTUWarning(strings.Join(mtuParts, ", "), strconv.Itoa(n.SmallMTURequired), strconv.Itoa(n.SmallMTURecommended))
			ui.Row(c.Key("server-mtu-warning")).FillWidth().Padding(8, 0, 4, 0).Gap(6).AlignItems(ui.Center).Children(func() {
				statusErrorIcon.standardView(c, p.Warning)
				ui.Text(c, smallMTUText).FontSize(11.5).TextColor(p.Warning).Grow(1).MinWidth(0).Selectable()
			})
		}
		if s.lastErr != "" && s.lastErrScope == serverErrScopeTailscale {
			serverErrorRow(c, "server-error-tailscale", p, a.msg(), s.lastErr, func() {
				s.lastErr = ""
				a.invalidateAllWindows()
			})
		}
		if netErr := s.status.Network.Error; netErr != "" && netErr != s.lastErr {
			serverErrorRow(c, "server-error-network", p, a.msg(), netErr, nil)
		}
	})

	a.discoveredHostsSection(c, p, card)
	a.remoteHostsSettings(c, p, card)
	a.remoteHostSettingsSection(c, p, card)

	a.hub.mu.RLock()
	paired := append([]kongd.PairedClientSummary(nil), a.hub.pairedClients...)
	a.hub.mu.RUnlock()
	if len(paired) > 0 {
		settingsHeading(c, p, text("PairedDevices"))
		settingsCard(c, card, func() {
			for i, dev := range paired {
				device := dev
				if i > 0 {
					settingsRule(c, p)
				}
				lbl := device.Label
				if strings.EqualFold(strings.TrimSpace(lbl), "iCloud Mesh") {
					lbl = tx.RemoteHostICloudDevices()
				}
				if strings.TrimSpace(lbl) == "" {
					lbl = device.ID
				}
				sub := ""
				if !device.CreatedAt.IsZero() {
					sub = device.CreatedAt.Local().Format("2006-01-02 15:04")
				}
				settingsRow(c, p, lbl, sub, func() {
					ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
						a.remoteHostDeviceControls(c, p, device)
						settingsDangerButton(c, "server-revoke-paired-"+device.ID, p, text("Revoke")).
							Disabled(disabled).
							OnClick(func() {
								devID, devLbl := device.ID, lbl
								a.confirmServerAction(
									text("Revoke")+" — "+devLbl,
									tx.ServerRevokeConfirmDetail(devLbl),
									text("Revoke"),
									func() {
										a.server.lastErrScope = serverErrScopeServer
										a.runServerOperation(func(ctx context.Context, client *kongd.Client) error {
											remaining, err := client.RevokePairedClient(ctx, devID)
											if err != nil {
												return err
											}
											mygo.RunOnMain(func() {
												a.hub.mu.Lock()
												a.hub.pairedClients = remaining
												a.hub.mu.Unlock()
												a.invalidateAllWindows()
											})
											return nil
										})
									},
								)
							})
					})
				})
			}
		})
	}

	// Collapsible Advanced Network & SSH section
	settingsCardGap(c)
	advBtn := ui.ButtonBase(c.Key("server-advanced-toggle")).FillWidth().Padding(8, 12).Radius(10).
		Background(card).Border(1, t.Text.Alpha(.08)).
		Label(tx.ServerAdvancedHeading()).
		Expanded(s.advancedOpen).
		OnClick(func() {
			s.advancedOpen = !s.advancedOpen
			if s.advancedOpen {
				a.ensureRemoteSSHProbeLoaded(false)
			}
			a.invalidateAllWindows()
		})
	advBtn.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, tx.ServerAdvancedHeading()).FontSize(13).FontWeight(600).TextColor(p.Text).Grow(1)
			targetDeg := float32(0)
			if s.advancedOpen {
				targetDeg = 90
			}
			var chevDeg float32
			if a.agentMotionDisabled(c) {
				chevDeg = advBtn.Jump("adv-chev-deg", targetDeg)
			} else {
				chevDeg = advBtn.AnimateTo("adv-chev-deg", targetDeg, a.agentDisclosureAnim())
			}
			renderAgentDisclosureChevron(c, 12, 0.72, chevDeg, p.Muted)
		})
	})
	if s.advancedOpen {
		ui.Box(c).Height(10)
		settingsCard(c, card, func() {
			settingsRow(c, p, text("Label"), text("LabelDetail"), func() {
				labelPlaceholder := "Kong.app"
				if runtime.GOOS != "darwin" {
					labelPlaceholder = "Kong"
				}
				field := settingsTextField(c, "server-client-label", &a.prefs.Server.ClientLabel, text("Label"), labelPlaceholder, 240).
					Disabled(disabled).
					OnSubmit(a.updateServerClientPreferences).OnUnmount(a.updateServerClientPreferences)
				if field.FocusLeft() {
					a.updateServerClientPreferences()
				}
			})
			settingsRule(c, p)
			settingsRow(c, p, text("RemoteControl"), text("RemoteControlHelp"), func() {
				settingsSwitch(c.Key("server-remote-control"), &a.prefs.Server.RemoteControl).Label(text("RemoteControl")).Disabled(disabled).OnChange(a.updateServerClientPreferences)
			})
			if s.lastErr != "" && s.lastErrScope == serverErrScopeClient {
				serverErrorRow(c, "server-error-client", p, a.msg(), s.lastErr, func() {
					s.lastErr = ""
					a.invalidateAllWindows()
				})
			}

			// Personal self-hosted Iroh relay nodes (not official infrastructure; synced privately via iCloud).
			settingsRule(c, p)
			a.renderPersonalIrohRelaysSection(c, p, "server-iroh", disabled)
			settingsRule(c, p)
			settingsRow(c, p, tx.ServerIrohPrivateDiscoveryLabel(), tx.ServerIrohPrivateDiscoveryDetail(), func() {
				settingsSwitch(c.Key("server-iroh-private-discovery"), &s.draft.IrohDisablePublicDiscovery).
					Label(tx.ServerIrohPrivateDiscoveryLabel()).
					Disabled(disabled).
					OnChange(func() {
						s.settingsDirty = true
						a.applyPersonalIrohRelaysToClient()
						a.applyServerSettings()
					})
			})

			// Legacy kong-relay:// fallback: auto-expanded when active/configured, collapsed
			// by default so users aren't confronted with two competing relay concepts.
			settingsRule(c, p)
			legacyActive := a.prefs.Network.RelaySource == relaySourceCustom ||
				strings.TrimSpace(a.prefs.Network.RelayURL) != "" ||
				strings.TrimSpace(s.draft.RelayURL) != "" ||
				s.status.Network.RelayState == "connected" ||
				s.status.Network.RelayState == "connecting" ||
				s.status.Network.RelayState == "error"
			showLegacyRelay := legacyActive || s.legacyRelayOpen
			if !legacyActive {
				legBtn := ui.ButtonBase(c.Key("server-legacy-relay-toggle")).FillWidth().Padding(8, 0).
					Label(tx.ServerLegacyRelayToggle()).
					Expanded(s.legacyRelayOpen).
					OnClick(func() {
						s.legacyRelayOpen = !s.legacyRelayOpen
						a.invalidateAllWindows()
					})
				legBtn.Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c, tx.ServerLegacyRelayToggle()).FontSize(12.5).TextColor(p.Muted).Grow(1)
						targetDeg := float32(0)
						if s.legacyRelayOpen {
							targetDeg = 90
						}
						var chevDeg float32
						if a.agentMotionDisabled(c) {
							chevDeg = legBtn.Jump("legacy-chev-deg", targetDeg)
						} else {
							chevDeg = legBtn.AnimateTo("legacy-chev-deg", targetDeg, a.agentDisclosureAnim())
						}
						renderAgentDisclosureChevron(c, 12, 0.72, chevDeg, p.Muted)
					})
				})
			}
			if showLegacyRelay {
				relayDetail := tx.ServerRelayDetail()
				switch s.status.Network.RelayState {
				case "connected":
					relayDetail = tx.ServerRelayConnected()
				case "connecting":
					relayDetail = tx.ServerRelayConnecting()
				case "error":
					if s.status.Network.RelayError != "" {
						relayDetail = tx.ServerRelayErrorFmt(s.status.Network.RelayError)
					}
				}
				copyCmdLbl := tx.ServerRelayCopyCmd()
				if time.Now().Before(s.relayCopiedUntil) {
					copyCmdLbl = tx.ServerRelayCopiedCmd()
				}
				services := c.Services()
				ui.Column(c.Key("server-relay-section")).FillWidth().Gap(8).Padding(10, 0).Children(func() {
					ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Text(c, tx.ServerRelayLabel()).FontSize(13).TextColor(p.Text)
							ui.Text(c, relayDetail).FontSize(11.5).TextColor(p.Muted)
						})
						settingsButton(c, "server-relay-copy-cmd", p, copyCmdLbl).
							OnClick(func() {
								services.WriteClipboard("kong relay serve --listen :8443 --host <your-vps-ip>")
								s.relayCopiedUntil = time.Now().Add(2 * time.Second)
								a.invalidateAllWindows()
							})
					})
					sourceIdx := relaySourceIndex(a.prefs.Network.RelaySource)
					a.segmented(c.Key("server-relay-source"), &sourceIdx,
						tx.ServerRelaySourceOff(), tx.ServerRelaySourceCustom()).
						Label(tx.ServerRelaySourceLabel()).
						OnChange(func() { a.setRelaySource(relaySourceFromIndex(sourceIdx)) })
					ui.Text(c, tx.ServerRelaySourceDetail()).FontSize(11.5).TextColor(p.Muted)
					if a.prefs.Network.RelaySource == relaySourceCustom {
						if a.server.customRelayInputFor != a.prefs.Network.RelayURL {
							a.server.customRelayInput = a.prefs.Network.RelayURL
							a.server.customRelayInputFor = a.prefs.Network.RelayURL
						}
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							settingsTextField(c, "server-relay-url", &a.server.customRelayInput, tx.ServerRelaySourceCustom(), tx.ServerRelayPlaceholder(), 0).
								Grow(1).MinWidth(0).
								Disabled(disabled).
								OnSubmit(func() { a.saveCustomRelayURL(a.server.customRelayInput) })
							settingsButton(c, "server-relay-save", p, tx.ServerRelaySave()).
								Disabled(disabled).
								OnClick(func() { a.saveCustomRelayURL(a.server.customRelayInput) })
						})
					}
				})
			}

			settingsRule(c, p)
			a.ensureRemoteSSHProbeLoaded(false)
			st := &a.remoteHostsUI
			settingsRow(c, p, tx.RemoteSSHImportTitle(), tx.RemoteSSHImportDetail(), func() {
				settingsButton(c, "remote-ssh-import-btn", p, tx.RemoteImportConfig()).
					Disabled(!a.server.connected).
					OnClick(a.openSSHConfigImportModal)
			})
			settingsRule(c, p)
			termDetail := tx.RemoteSSHTermGuardDetail()
			canSetEnv := st.sshCaps.Available && st.sshCaps.SupportsSetEnv
			if st.probeLoaded && st.sshCaps.Available && !st.sshCaps.SupportsSetEnv {
				termDetail = tx.RemoteSSHTermGuardUnsupported(st.sshCaps.VersionRaw)
			} else if st.sshCaps.VersionRaw != "" {
				termDetail = termDetail + " (" + st.sshCaps.VersionRaw + ")"
			}
			guardActive := st.sshCaps.TermGuardActive
			settingsRow(c, p, tx.RemoteSSHTermGuardTitle(), termDetail, func() {
				settingsSwitchKeyed(c.Key("remote-ssh-term-guard"), &guardActive).
					Label(tx.RemoteSSHTermGuardTitle()).
					Disabled(!a.server.connected || !canSetEnv).
					OnChange(func() { a.setSSHTermGuardAsync(guardActive) })
			})
		})
	}
	ui.Box(c).Height(8)
}

// serverErrorRow keeps a failure inside the card whose control caused it, next
// to the action instead of after the whole page, with a dismiss control so an
// old error does not linger over later attempts.
func serverErrorRow(c *ui.Context, key string, p uiPalette, tx locales.Messages, message string, onDismiss func()) {
	message = strings.TrimSpace(displayHomeText(message))
	if message == "" {
		return
	}
	ui.Row(c.Key(key)).FillWidth().Padding(8, 0, 2, 0).Gap(8).AlignItems(ui.Start).Children(func() {
		ui.Text(c, message).FontSize(11.5).TextColor(p.Danger).Grow(1).MinWidth(0).Selectable()
		if onDismiss == nil {
			return
		}
		dismiss := ui.ButtonBase(c.Key(key+"-dismiss")).Size(18, 18).Radius(4).Center().Shrink(0).
			Label(tx.NotifDismiss()).Tooltip(tx.NotifDismiss())
		if dismiss.Hovered() {
			dismiss.Background(p.Hover)
		}
		dismiss.Children(func() {
			closeIcon.standardView(c, p.Danger)
		})
		dismiss.OnClick(onDismiss)
	})
}

func serverUptime(start time.Time) string {
	return serverUptimeAt(start, time.Now())
}

func serverUptimeAt(start, now time.Time) string {
	if start.IsZero() {
		return "0s"
	}
	elapsed := now.Sub(start)
	if elapsed < 0 {
		elapsed = 0
	}
	days := int(elapsed.Hours()) / 24
	hours := int(elapsed.Hours()) % 24
	minutes := int(elapsed.Minutes()) % 60
	if days > 0 {
		return fmt.Sprintf("%dd%dh", days, hours)
	}
	if hours > 0 {
		return fmt.Sprintf("%dh%dm", hours, minutes)
	}
	if minutes > 0 {
		return fmt.Sprintf("%dm", minutes)
	}
	return fmt.Sprintf("%ds", int(elapsed.Seconds()))
}
func (a *app) confirmServerAction(title, detail, confirm string, action func()) {
	a.showDevicesSettings()
	a.server.confirmTitle = title
	a.server.confirmDetail = detail
	a.server.confirmLabel = confirm
	a.server.confirmAction = action
	a.server.confirmOpen = true
	a.invalidateAllWindows()
}
func (a *app) serverConfirmation(c *ui.Context, p uiPalette) {
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := settingsSurfacesFor(t)
	s := &a.server
	cancel := func() { s.confirmOpen = false; s.confirmAction = nil }
	ui.DialogBase(c.Key("server-confirmation"), &s.confirmOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := adaptiveDialogScrimAlpha(t.Dark)
		shadowAlpha := float32(.24)
		borderAlpha := float32(.12)
		if t.Dark {
			shadowAlpha = .52
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 348)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(16).Clip()
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 10, 18, 18, 18)
		if a.bindAdaptiveSheetGesture(c, "server-confirmation", sheet, &s.confirmOpen, cancel, backdrop, panel, scrimAlpha, t.Text.Alpha(borderAlpha)) {
			return
		}
		btnH := a.touchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, cancel)
			c.OnShortcut(0, ui.KeyEnter, cancel)
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, s.confirmTitle).FontSize(14).FontWeight(600).TextColor(p.Text)
				ui.Text(c, s.confirmDetail).FontSize(12.5).TextColor(p.Muted)
			})
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				settingsButton(c, "server-confirm-cancel", p, locales.Catalog.Format(a.effectiveLocale(c), "serverCancel", nil)).
					Bind(&s.confirmCancel).Grow(1).MinHeight(btnH).OnClick(cancel).OnShortcut(0, ui.KeyEnter, cancel)
				settingsDangerButton(c, "server-confirm-apply", p, s.confirmLabel).
					Grow(1).MinHeight(btnH).OnClick(func() {
					action := s.confirmAction
					cancel()
					if action != nil {
						action()
					}
				})
			})
		})
	})
}
func (a *app) stopPairCountdownLocked() {
	if a.server.pairTickStop != nil {
		close(a.server.pairTickStop)
		a.server.pairTickStop = nil
	}
}

func (a *app) mobileDeviceStatusSection(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	settingsHeading(c, p, tx.ServerThisDeviceHeading(), true)
	settingsCard(c, card, func() {
		// iCloud Auto-Mesh status
		cloudSt, cloudSyncing, _, cloudErr := a.appleCloudStatusSnapshot()
		cloudDetail := tx.ServerICloudUnsupported()
		switch cloudSt.State {
		case "available":
			cloudDetail = tx.ServerICloudSynced()
		case "signed_out":
			cloudDetail = tx.ServerICloudSignedOut()
		case "restricted":
			cloudDetail = tx.ServerICloudRestricted()
		case "not_provisioned":
			cloudDetail = tx.ServerICloudNotProvisioned()
		case "temporarily_unavailable":
			cloudDetail = tx.ServerICloudTemporarilyUnavailable()
		}
		if cloudErr != "" {
			cloudDetail = cloudErr
		}
		settingsRow(c, p, tx.ServerICloudMesh(), cloudDetail, func() {
			if cloudSt.State == "available" || cloudSt.State == "temporarily_unavailable" {
				settingsButton(c, "mobile-icloud-sync", p, tx.ServerICloudSyncNow()).
					Disabled(cloudSyncing).
					OnClick(a.triggerCloudMeshSync)
			}
		})

		// Cross-Network P2P (Iroh) readiness
		settingsRule(c, p)
		p2pDetail := tx.ServerP2PDeviceReady()
		if info, active := kongd.SharedIrohClientStatus(); active && info.RelayURL != "" {
			p2pDetail = tx.ServerP2PRelayFmt(a.formatIrohRelayDisplay(info.RelayURL))
		}
		settingsRow(c, p, tx.ServerP2PDirect(), p2pDetail, func() {
			settingsButton(c, "mobile-p2p-diagnose", p, tx.ServerP2PDiagnose()).
				OnClick(a.openP2PDiagnostics)
		})

		// Mobile background keep-alive
		settingsRule(c, p)
		keepAliveDetail := tx.ServerBackgroundKeepAliveDetail()
		if st := a.mobileKeepAliveSnapshot(); st.LastError != "" && a.prefs.Network.BackgroundKeepAlive {
			keepAliveDetail = st.LastError
		}
		settingsRow(c, p, tx.ServerBackgroundKeepAlive(), keepAliveDetail, func() {
			settingsSwitchKeyed(c.Key("mobile-background-keepalive"), &a.prefs.Network.BackgroundKeepAlive).
				Label(tx.ServerBackgroundKeepAlive()).
				OnChange(a.preferencesChanged)
		})
	})
}

func (a *app) mobileAdvancedNetworkSection(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	t := c.Theme()
	s := &a.server
	advBtn := ui.ButtonBase(c.Key("mobile-advanced-toggle")).FillWidth().Padding(8, 12).Radius(10).
		Background(card).Border(1, t.Text.Alpha(.08)).
		Label(tx.ServerAdvancedHeading()).
		Expanded(s.advancedOpen).
		OnClick(func() {
			s.advancedOpen = !s.advancedOpen
			a.invalidateAllWindows()
		})
	advBtn.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, tx.ServerAdvancedHeading()).FontSize(13).FontWeight(600).TextColor(p.Text).Grow(1)
			targetDeg := float32(0)
			if s.advancedOpen {
				targetDeg = 90
			}
			var chevDeg float32
			if a.agentMotionDisabled(c) {
				chevDeg = advBtn.Jump("adv-chev-deg", targetDeg)
			} else {
				chevDeg = advBtn.AnimateTo("adv-chev-deg", targetDeg, a.agentDisclosureAnim())
			}
			renderAgentDisclosureChevron(c, 12, 0.72, chevDeg, p.Muted)
		})
	})
	if s.advancedOpen {
		ui.Box(c).Height(10)
		settingsCard(c, card, func() {
			a.renderPersonalIrohRelaysSection(c, p, "mobile-iroh", false)
		})
		ui.Box(c).Height(10)
		a.deviceRelaySettings(c, p, card)
	}
}

func (a *app) deviceRelaySettings(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	settingsCard(c, card, func() {
		ui.Column(c.Key("device-relay-section")).FillWidth().Gap(8).Padding(12, 0).Children(func() {
			ui.Text(c, tx.ServerRelayLabel()).FontSize(13).TextColor(p.Text)
			ui.Text(c, tx.ServerDeviceRelayDetail()).FontSize(11.5).TextColor(p.Muted)
			sourceIdx := relaySourceIndex(a.prefs.Network.RelaySource)
			a.segmented(c.Key("device-relay-source"), &sourceIdx,
				tx.ServerRelaySourceOff(), tx.ServerRelaySourceCustom()).
				Label(tx.ServerRelaySourceLabel()).
				OnChange(func() { a.setRelaySource(relaySourceFromIndex(sourceIdx)) })
			ui.Text(c, tx.ServerRelaySourceDetail()).FontSize(11.5).TextColor(p.Muted)
			switch a.prefs.Network.RelaySource {
			case relaySourceCustom:
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					settingsTextField(c, "device-relay-url", &a.deviceRelay.draft, tx.ServerRelaySourceCustom(), tx.ServerRelayPlaceholder(), 0).
						Grow(1).MinWidth(0).
						OnSubmit(func() { a.saveCustomRelayURL(a.deviceRelay.draft) })
					settingsButton(c, "device-relay-save", p, tx.ServerRelaySave()).
						OnClick(func() { a.saveCustomRelayURL(a.deviceRelay.draft) })
				})
			default:
				ui.Text(c, tx.ServerRelayOffDetail()).FontSize(11.5).TextColor(p.Muted)
			}
			if errText := a.deviceRelayErr(); errText != "" {
				ui.Text(c, errText).FontSize(11.5).TextColor(p.Danger).Selectable()
			}
		})
	})
}

func (a *app) createServerPairing() {
	gen := a.server.gen
	a.server.pairedConfirmClient = ""
	a.server.lastErrScope = serverErrScopeServer
	a.runServerOperation(func(ctx context.Context, client *kongd.Client) error {
		pair, err := client.CreatePairing(ctx)
		if err != nil {
			return err
		}
		code, err := qrcode.New(pair.Code, qrcode.Medium)
		if err != nil {
			return err
		}
		bitmap := ui.NewBitmap(code.Image(448))
		mygo.RunOnMain(func() {
			if a.server.gen != gen || a.server.client != client {
				return
			}
			a.stopPairCountdownLocked()
			a.server.pairTargetServerID = localServerID
			a.server.pairing = pair
			a.server.qr = bitmap
			a.server.pairedConfirmClient = ""
			a.server.pairOpen = true
			a.startPairCountdownLocked(pair.ExpiresAt)
			a.invalidateAllWindows()
		})
		return nil
	})
}

func (a *app) startPairCountdownLocked(exp time.Time) {
	if !a.runtimeReady {
		return
	}
	stopCh := make(chan struct{})
	a.server.pairTickStop = stopCh
	go func(ch chan struct{}, exp time.Time) {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ch:
				return
			case <-ticker.C:
				a.runHubUIUpdate(a.invalidateAllWindows)
				if time.Now().After(exp) {
					return
				}
			}
		}
	}(stopCh, exp)
}

func (a *app) cancelServerPairing() {
	wasConfirmed := a.server.pairedConfirmClient != ""
	targetID := a.server.pairTargetServerID
	a.stopPairCountdownLocked()
	a.server.pairOpen = false
	a.server.pairTargetServerID = ""
	a.server.qr = nil
	a.server.pairedConfirmClient = ""
	if wasConfirmed {
		a.invalidateAllWindows()
		return
	}
	if targetID != "" && targetID != localServerID {
		client := a.serverClientFor(targetID)
		if client == nil {
			a.invalidateAllWindows()
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = client.CancelPairing(ctx)
		}()
		a.invalidateAllWindows()
		return
	}
	a.server.lastErrScope = serverErrScopeServer
	a.runServerOperation(func(ctx context.Context, client *kongd.Client) error { return client.CancelPairing(ctx) })
}

func formatSixDigitPIN(pin string) string {
	p := strings.TrimSpace(pin)
	if len(p) == 6 {
		return p[:3] + " " + p[3:]
	}
	return p
}

func (a *app) serverPairingDialog(c *ui.Context, p uiPalette) {
	s := &a.server
	if !s.pairOpen {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, popupColor := settingsSurfacesFor(t)

	dismiss := func() {
		a.cancelServerPairing()
	}

	ui.DialogBase(c.Key("server-pairing-modal"), &s.pairOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 420)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(14).Clip()
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 14, 18, 18, 18)
		if a.bindAdaptiveSheetGesture(c, "server-pairing-modal", sheet, &s.pairOpen, dismiss, backdrop, panel, scrimAlpha, t.Text.Alpha(borderAlpha)) {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, dismiss)

			if s.pairedConfirmClient != "" {
				ui.Column(c).FillWidth().Padding(12, 8).Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(44, 44).Radius(22).Background(p.Success.Alpha(.16)).Center().Children(func() {
						copiedIcon.standardView(c, p.Success)
					})
					ui.Text(c, tx.PairModalSuccessTitle()).FontSize(16).FontWeight(600).TextColor(p.Text).TextAlign(ui.Center)
					ui.Text(c, tx.PairModalSuccessBody(s.pairedConfirmClient)).FontSize(12.5).TextColor(p.Muted).TextAlign(ui.Center)
					settingsPrimaryButton(c, "pair-modal-done", p, tx.PairModalDone()).FillWidth().Height(34).OnClick(dismiss)
				})
				return
			}

			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, tx.PairModalTitle()).FontSize(15.5).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.PairModalSubtitle()).FontSize(12).TextColor(p.Muted)
			})

			rem := time.Until(s.pairing.ExpiresAt)
			valid := s.qr != nil && rem > 0
			regenerate := func() {
				if targetID := normalizeServerID(s.pairTargetServerID); targetID != localServerID {
					a.remoteServerCreatePairing(targetID)
					return
				}
				a.createServerPairing()
			}
			if valid {
				ui.Column(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Padding(10).Radius(12).Background(ui.Hex("#ffffff")).Border(1, t.Text.Alpha(.08)).Children(func() {
						ui.Image(c, s.qr).Size(196, 196).Radius(6)
					})
					if s.pairing.PIN != "" {
						ui.Column(c).FillWidth().Padding(10, 14).Radius(10).Background(trackColor).Border(1, t.Text.Alpha(.08)).Gap(4).AlignItems(ui.Center).Children(func() {
							ui.Text(c, tx.PairModalPINLabel()).FontSize(11).TextColor(p.Muted)
							ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
								ui.Text(c, formatSixDigitPIN(s.pairing.PIN)).FontSize(26).FontWeight(700).Font(a.monoFontFamily()).TextColor(p.Text)
								services := c.Services()
								pinCopyLbl := tx.PairModalCopyPIN()
								if time.Now().Before(s.pairCopyPINUntil) {
									pinCopyLbl = tx.ServerCopied()
								}
								settingsButton(c, "pair-modal-copy-pin", p, pinCopyLbl).Height(26).OnClick(func() {
									services.WriteClipboard(s.pairing.PIN)
									s.pairCopyPINUntil = time.Now().Add(2 * time.Second)
									a.invalidateAllWindows()
								})
							})
						})
					}
					if s.pairing.Code != "" {
						services := c.Services()
						tokLabel := tx.PairModalCopyToken()
						if time.Now().Before(s.pairCopyTokenUntil) {
							tokLabel = tx.ServerCopied()
						}
						settingsPrimaryButton(c, "pair-modal-copy-token", p, tokLabel).FillWidth().Height(32).OnClick(func() {
							services.WriteClipboard(s.pairing.Code)
							s.pairCopyTokenUntil = time.Now().Add(2 * time.Second)
							a.invalidateAllWindows()
						})
					}
					remSec := max(0, int(rem.Seconds()))
					countdownText := tx.PairModalCountdown(fmt.Sprintf("%d:%02d", remSec/60, remSec%60))
					ui.Text(c, countdownText).FontSize(11.5).Font(a.monoFontFamily()).TextColor(p.Muted).TextAlign(ui.Center)
				})
			} else {
				ui.Column(c).FillWidth().Padding(18, 12).Radius(10).Background(trackColor).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.PairModalExpired()).FontSize(13).TextColor(p.Muted).TextAlign(ui.Center)
					settingsPrimaryButton(c, "pair-modal-regen", p, tx.PairModalRegenerate()).Height(32).OnClick(regenerate)
				})
			}

			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				if valid {
					settingsButton(c, "pair-modal-regen", p, tx.PairModalRegenerate()).Height(30).OnClick(regenerate)
				}
				settingsButton(c, "server-pair-cancel", p, tx.ServerCancel()).Height(30).OnClick(dismiss)
			})
		})
	})
}
func (a *app) restartServerAsync() {
	a.server.restartRequested = true
	a.stopServerAsync()
}

func (a *app) runningSessionCount() int {
	n := 0
	for _, s := range a.agent.index.Sessions {
		if sid, _ := splitServerEntityID(s.ID); sid != localServerID {
			continue
		}
		if agentSessionHasActiveWork(s) {
			n++
		}
	}
	return n
}

// serverStopDetail warns how many live sessions the stop will interrupt.
func (a *app) serverStopDetail() string {
	tx := a.msg()
	if n := a.server.status.ScreenViewers; n > 0 {
		return tx.ServerStopDetailSharing(n)
	}
	if n := a.server.status.ControlLeases; n > 0 {
		return tx.ServerStopDetailSharing(n)
	}
	if n := max(a.runningSessionCount(), a.server.status.ActiveTurns); n > 0 {
		return tx.ServerStopDetailActive(n)
	}
	return tx.ServerStopDetail()
}

func (a *app) confirmStopServer() {
	tx := a.msg()
	a.confirmServerAction(tx.ServerStopTitle(), a.serverStopDetail(), tx.ServerStopConfirm(), a.stopServerAsync)
}
func (a *app) confirmRestartServer() {
	tx := a.msg()
	a.confirmServerAction(tx.ServerRestartTitle(), a.serverStopDetail(), tx.ServerRestartConfirm(), a.restartServerAsync)
}

func serverIdentityRow(c *ui.Context, p uiPalette, title, detail string, badgeBg ui.Color, control func()) {
	t := c.Theme()
	ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(30, 30).Radius(8).Background(badgeBg).Border(1, t.Text.Alpha(.08)).Center().Children(func() { tailnetIcon.standardView(c, p.Muted) })
		ui.Column(c).Grow(1).Children(func() { settingsRow(c, p, title, detail, control) })
	})
}

func (a *app) runServerMain(fn func()) {
	if a.runtimeReady {
		mygo.RunOnMain(fn)
	} else {
		fn()
	}
}

func (a *app) openServerExternalURL(rawURL string) error {
	if a.server.openExternalURL != nil {
		return a.server.openExternalURL(rawURL)
	}
	return mygo.Shell.OpenExternal(rawURL)
}

func isDefaultTailscaleControlURL(raw string) bool {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	return trimmed == "" || strings.EqualFold(trimmed, "https://controlplane.tailscale.com")
}

func parseDisplayTags(raw string) []string {
	var out []string
	seen := make(map[string]struct{})
	for _, item := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' }) {
		if t := strings.TrimSpace(item); t != "" {
			if _, ok := seen[t]; !ok {
				seen[t] = struct{}{}
				out = append(out, t)
			}
		}
	}
	return out
}

func normalizeTailscaleTag(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	if len(s) >= 4 && strings.EqualFold(s[:4], "tag:") {
		s = "tag:" + s[4:]
	} else {
		s = "tag:" + s
	}
	if len(s) <= 4 {
		return "", false
	}
	name := s[4:]
	first := name[0]
	if !((first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z')) {
		return "", false
	}
	for _, r := range name {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-') {
			return "", false
		}
	}
	return s, true
}

func appendTailscaleTags(existingRaw, rawInput string, onlyOnDelimiter bool) (nextRaw string, remaining string, changed bool, invalid bool) {
	tags := parseDisplayTags(existingRaw)
	seen := make(map[string]struct{}, len(tags))
	for _, tag := range tags {
		seen[tag] = struct{}{}
	}
	hasDelim := strings.ContainsAny(rawInput, ",; \t\n")
	if onlyOnDelimiter && !hasDelim {
		return strings.Join(tags, ","), rawInput, false, false
	}
	var toks []string
	var tail string
	if onlyOnDelimiter {
		// Commit every complete token before the last delimiter; keep any partial token typed after it.
		lastDelim := strings.LastIndexAny(rawInput, ",; \t\n")
		head := rawInput[:lastDelim]
		tail = rawInput[lastDelim+1:]
		toks = strings.FieldsFunc(head, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' })
	} else {
		toks = strings.FieldsFunc(rawInput, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' })
	}
	for _, tok := range toks {
		norm, ok := normalizeTailscaleTag(tok)
		if !ok {
			return strings.Join(tags, ","), rawInput, changed, true
		}
		if _, dup := seen[norm]; !dup {
			seen[norm] = struct{}{}
			tags = append(tags, norm)
			changed = true
		}
	}
	return strings.Join(tags, ","), tail, changed, false
}

func removeTailscaleTag(existingRaw, target string) string {
	tags := parseDisplayTags(existingRaw)
	out := make([]string, 0, len(tags))
	for _, tag := range tags {
		if tag != target {
			out = append(out, tag)
		}
	}
	return strings.Join(out, ",")
}

func tailscaleTagsMatch(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	setA := make(map[string]struct{}, len(a))
	for _, item := range a {
		setA[item] = struct{}{}
	}
	for _, item := range b {
		if _, ok := setA[item]; !ok {
			return false
		}
	}
	return true
}

func (a *app) renderTailscaleTagChips(c *ui.Context, p uiPalette, trackColor ui.Color, tx locales.Messages, keyPrefix string, tags []string, disabled bool, onRemove func(string)) {
	t := c.Theme()
	if len(tags) == 0 {
		return
	}
	ui.Row(c.Key(keyPrefix + "-chips")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
		for _, tag := range tags {
			tagVal := tag
			ui.Row(c.Key(keyPrefix+"-chip-"+tagVal)).Height(24).Radius(6).Padding(0, 4, 0, 8).Gap(4).
				Background(trackColor).Border(1, t.Text.Alpha(.12)).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tagVal).Font(a.monoFontFamily()).FontSize(11.5).TextColor(p.Text).SingleLine()
				if !disabled && onRemove != nil {
					rm := ui.ButtonBase(c.Key(keyPrefix+"-rm-"+tagVal)).Size(16, 16).Radius(4).Center().
						Label(tx.ServerTagRemoveTooltipFmt(tagVal)).Tooltip(tx.ServerTagRemoveTooltipFmt(tagVal))
					if rm.Hovered() {
						rm.Background(t.Text.Alpha(.10))
					}
					rm.Children(func() { closeIcon.standardView(c, p.Muted) })
					rm.OnClick(func() { onRemove(tagVal) })
				}
			})
		}
	})
}

func (a *app) renderTailscaleTagInputRow(c *ui.Context, p uiPalette, tx locales.Messages, keyPrefix string, input *string, disabled bool, fieldWidth float32, onAutoCommit func(), onSubmit func()) {
	ui.Row(c.Key(keyPrefix + "-input-row")).Gap(6).AlignItems(ui.Center).Children(func() {
		in := settingsTextField(c, keyPrefix+"-input", input, tx.ServerTags(), tx.ServerTagInputPlaceholder(), fieldWidth).
			Font(a.monoFontFamily()).Disabled(disabled).
			OnChange(func() {
				if onAutoCommit != nil {
					onAutoCommit()
				}
			}).
			OnSubmit(func() {
				if onSubmit != nil {
					onSubmit()
				}
			})
		if fieldWidth <= 0 {
			in.Grow(1).MinWidth(0)
		}
		settingsButton(c, keyPrefix+"-add", p, tx.ServerTagAdd()).
			Height(28).
			Disabled(disabled || strings.TrimSpace(*input) == "").
			OnClick(func() {
				if onSubmit != nil {
					onSubmit()
				}
			})
	})
}

func (a *app) commitMainTailscaleTags(onlyOnDelimiter bool) {
	s := &a.server
	nextRaw, remaining, changed, invalid := appendTailscaleTags(s.draft.AdvertiseTags, s.tagsInput, onlyOnDelimiter)
	s.tagsInput = remaining
	if invalid {
		s.tagsInputErr = a.msg().ServerSignInTagsError()
		a.invalidateAllWindows()
		return
	}
	s.tagsInputErr = ""
	if !changed {
		a.invalidateAllWindows()
		return
	}
	s.draft.AdvertiseTags = nextRaw
	if nextRaw != "" {
		s.draft.RestrictAccount = false
		s.draft.AllowTailnetMembers = true
	}
	a.applyServerSettings()
}

func (a *app) removeMainTailscaleTag(tag string) {
	s := &a.server
	s.tagsInputErr = ""
	nextRaw := removeTailscaleTag(s.draft.AdvertiseTags, tag)
	if nextRaw == s.draft.AdvertiseTags && s.status.Network.SignedIn && len(s.status.Network.Tags) > 0 && s.draft.AdvertiseTags == "" {
		// Initialize draft tags from active network tags when editing live node tags for the first time.
		nextRaw = removeTailscaleTag(strings.Join(s.status.Network.Tags, ","), tag)
	}
	s.draft.AdvertiseTags = nextRaw
	if nextRaw != "" {
		s.draft.RestrictAccount = false
		s.draft.AllowTailnetMembers = true
	}
	a.applyServerSettings()
}

func (a *app) tailscaleMainTagsSection(c *ui.Context, p uiPalette, tx locales.Messages, trackColor ui.Color, disabled bool) {
	s := &a.server
	n := s.status.Network
	tagsDetail := tx.ServerTagsDetailSignedOut()
	if n.SignedIn {
		tagsDetail = tx.ServerTagsDetailSignedIn()
	}
	displayTags := parseDisplayTags(s.draft.AdvertiseTags)
	if len(displayTags) == 0 && !s.draftReady && n.SignedIn && len(n.Tags) > 0 {
		displayTags = n.Tags
	}
	ui.Column(c.Key("server-tags-section")).FillWidth().Padding(9, 0).Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(16).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.ServerTags()).FontSize(13).TextColor(p.Text)
				ui.Text(c, tagsDetail).FontSize(11.5).TextColor(p.Muted)
			})
			a.renderTailscaleTagInputRow(c, p, tx, "server-tags", &s.tagsInput, disabled, 180,
				func() { a.commitMainTailscaleTags(true) },
				func() { a.commitMainTailscaleTags(false) },
			)
		})
		if len(displayTags) == 0 {
			ui.Text(c, tx.ServerNone()).FontSize(11.5).TextColor(p.Muted)
		} else {
			a.renderTailscaleTagChips(c, p, trackColor, tx, "server-tags", displayTags, disabled, a.removeMainTailscaleTag)
		}
		if s.tagsInputErr != "" {
			ui.Text(c, s.tagsInputErr).FontSize(11.5).TextColor(p.Danger).Selectable()
		}
		if n.SignedIn && len(n.Tags) > 0 && !tailscaleTagsMatch(n.Tags, displayTags) {
			ui.Text(c, tx.ServerTagsPendingSyncFmt(strings.Join(n.Tags, ", "))).FontSize(11.5).TextColor(p.Warning).Selectable()
		}
	})
}

func tailscaleActiveAuthURL(s *serverRuntime) string {
	if u := strings.TrimSpace(s.status.Network.AuthURL); u != "" {
		return u
	}
	return strings.TrimSpace(s.pendingAuthURL)
}

func serverRemoteAddressDetail(tx locales.Messages, s *serverRuntime) string {
	n := s.status.Network
	if n.Address != "" {
		return n.Address
	}
	if !s.connected {
		return tx.ServerAddrWaitingServer()
	}
	if !n.SignedIn {
		return tx.ServerAddrSignInFirst()
	}
	if !s.draft.Serve {
		return tx.ServerAddrNotServing()
	}
	if n.NeedsMachineAuth {
		return tx.ServerTailscaleWaitingApprovalDetail()
	}
	if n.MagicDNSDisabled {
		return tx.ServerAddrMagicDNSDisabled()
	}
	if n.Error == "" {
		return tx.ServerAddrWaitingCert()
	}
	return tx.ServerNotAvailable()
}

func tailscaleStatusPresentation(tx locales.Messages, s *serverRuntime) (title, detail string) {
	n := s.status.Network
	if s.signingOut {
		return tx.ServerTailscaleSigningOutTitle(), tx.ServerTailscaleSigningOutDetail()
	}
	if n.NeedsMachineAuth {
		return tx.ServerTailscaleWaitingApprovalTitle(), tx.ServerTailscaleWaitingApprovalDetail()
	}
	if n.SignedIn {
		identity := strings.TrimSpace(n.LoginName)
		if identity == "" || len(n.Tags) > 0 {
			if dns := strings.TrimSpace(n.DNSName); dns != "" {
				identity = dns
			}
		}
		if identity != "" {
			return tx.ServerSignedIn(), tx.ServerSignedInAs() + " " + identity
		}
		return tx.ServerSignedIn(), ""
	}
	if tailscaleActiveAuthURL(s) != "" {
		if s.browserOpenFailed {
			return tx.ServerTailscaleReadyTitle(), tx.ServerTailscaleBrowserOpenFailed()
		}
		return tx.ServerTailscaleReadyTitle(), tx.ServerTailscaleReadyDetail()
	}
	if s.signingIn || (s.draft.TailscaleEnabled && s.draft.TailscaleMode != "off" && n.State == "starting") {
		return tx.ServerTailscalePreparingTitle(), tx.ServerTailscalePreparingDetail()
	}
	return tx.ServerTailscaleSignInTitle(), tx.ServerTailscaleSignInSubtitle()
}

func validateTailnetSignInFields(hostname, tags, controlURL string) (normHost, normTags, normControl, errKind string) {
	normHost = strings.ToLower(strings.TrimSpace(hostname))
	if len(normHost) == 0 || len(normHost) > 63 || strings.Trim(normHost, "-") != normHost {
		return "", "", "", "hostname"
	}
	for _, r := range normHost {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-') {
			return "", "", "", "hostname"
		}
	}

	parsedTags := parseDisplayTags(tags)
	normList := make([]string, 0, len(parsedTags))
	for _, tag := range parsedTags {
		norm, ok := normalizeTailscaleTag(tag)
		if !ok {
			return "", "", "", "tags"
		}
		normList = append(normList, norm)
	}
	normTags = strings.Join(normList, ",")

	trimmedControl := strings.TrimRight(strings.TrimSpace(controlURL), "/")
	if trimmedControl == "" {
		normControl = "https://controlplane.tailscale.com"
	} else {
		u, err := url.Parse(trimmedControl)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return "", "", "", "control"
		}
		normControl = trimmedControl
	}
	return normHost, normTags, normControl, ""
}

func (a *app) openTailnetSignInSheet() {
	s := &a.server
	s.signInOpen = true
	s.signInHostname = strings.TrimSpace(s.draft.Hostname)
	if s.signInHostname == "" {
		s.signInHostname = "kong-mac"
	}
	s.signInTags = strings.Join(parseDisplayTags(s.draft.AdvertiseTags), ",")
	s.signInTagInput = ""
	if isDefaultTailscaleControlURL(s.draft.ControlURL) {
		s.signInControlURL = ""
	} else {
		s.signInControlURL = strings.TrimSpace(s.draft.ControlURL)
	}
	s.signInAuthKeyOpen = false
	s.signInAuthKey = ""
	s.signInErrKind = ""
	a.invalidateAllWindows()
}

func (a *app) commitSignInTags(onlyOnDelimiter bool) bool {
	s := &a.server
	nextRaw, remaining, _, invalid := appendTailscaleTags(s.signInTags, s.signInTagInput, onlyOnDelimiter)
	s.signInTags = nextRaw
	s.signInTagInput = remaining
	if invalid {
		s.signInErrKind = "tags"
		a.invalidateAllWindows()
		return false
	}
	if s.signInErrKind == "tags" {
		s.signInErrKind = ""
	}
	a.invalidateAllWindows()
	return true
}

func (a *app) submitTailnetSignIn() {
	s := &a.server
	if strings.TrimSpace(s.signInTagInput) != "" {
		if !a.commitSignInTags(false) {
			return
		}
	}
	normHost, normTags, normControl, errKind := validateTailnetSignInFields(s.signInHostname, s.signInTags, s.signInControlURL)
	if errKind != "" {
		s.signInErrKind = errKind
		a.invalidateAllWindows()
		return
	}
	client := s.client
	if !s.connected || client == nil || s.busy {
		return
	}
	authKey := strings.TrimSpace(s.signInAuthKey)
	s.signInOpen = false
	s.signInErrKind = ""
	s.signInAuthKey = ""
	s.lastErr = ""
	s.lastErrScope = serverErrScopeTailscale
	s.signingIn = true
	s.browserOpenFailed = false
	s.pendingAuthURL = ""

	next := s.draft
	next.TailscaleEnabled = true
	next.TailscaleMode = "tsnet"
	next.Serve = true
	next.Hostname = normHost
	next.AdvertiseTags = normTags
	next.ControlURL = normControl
	next.AuthKey = authKey
	if normTags != "" {
		next.RestrictAccount = false
		next.AllowTailnetMembers = true
	} else if !next.AllowTailnetMembers {
		next.RestrictAccount = true
		next.AllowTailnetMembers = false
	}
	persistedDraft := next
	persistedDraft.AuthKey = ""
	s.draft = persistedDraft
	s.settingsDirty = false
	s.settingsQueued = false

	if s.signInCancel != nil {
		s.signInCancel()
	}
	opCtx, opCancel := context.WithTimeout(context.Background(), 30*time.Second)
	s.signInCancel = opCancel
	s.busy = true
	s.statusSeq++
	gen := s.gen
	a.invalidateAllWindows()
	a.syncTrayMenu()

	go func() {
		defer opCancel()
		st, err := client.UpdateSettings(opCtx, next)
		var authURL string
		var browserErr error
		if err == nil {
			if authKey != "" {
				for i := 0; i < 20 && !st.Network.SignedIn && opCtx.Err() == nil; i++ {
					time.Sleep(150 * time.Millisecond)
					if latest, sErr := client.GetStatus(opCtx); sErr == nil {
						st = latest
					}
				}
			} else if !st.Network.SignedIn {
				authURL, err = client.Login(opCtx)
				if err == nil && authURL != "" {
					browserErr = a.openServerExternalURL(authURL)
				}
			}
		}
		a.runServerMain(func() {
			if a.server.gen != gen {
				return
			}
			a.server.busy = false
			a.server.signInCancel = nil
			if opCtx.Err() == context.Canceled {
				a.server.signingIn = false
				a.server.pendingAuthURL = ""
				a.server.browserOpenFailed = false
				a.invalidateAllWindows()
				return
			}
			if err != nil {
				a.server.signingIn = false
				a.server.lastErrScope = serverErrScopeTailscale
				a.server.lastErr = err.Error()
			} else {
				a.acceptServerStatus(st)
				if authURL != "" && !a.server.status.Network.SignedIn {
					a.server.pendingAuthURL = authURL
					a.server.browserOpenFailed = browserErr != nil
				}
			}
			a.flushServerEdits()
			a.refreshServerStatus()
			a.invalidateAllWindows()
			a.syncTrayMenu()
		})
	}()
}

func (a *app) reopenTailscaleSignIn() {
	s := &a.server
	u := tailscaleActiveAuthURL(s)
	if u == "" {
		return
	}
	err := a.openServerExternalURL(u)
	s.browserOpenFailed = err != nil
	if err != nil {
		s.lastErrScope = serverErrScopeTailscale
		s.lastErr = err.Error()
	} else {
		s.lastErr = ""
	}
	a.invalidateAllWindows()
}

func (a *app) cancelTailscaleSignIn() {
	s := &a.server
	if s.signInCancel != nil {
		s.signInCancel()
		s.signInCancel = nil
	}
	s.signingIn = false
	s.pendingAuthURL = ""
	s.browserOpenFailed = false
	s.lastErr = ""
	s.lastErrScope = serverErrScopeTailscale
	client := s.client
	if client == nil || !s.connected {
		a.invalidateAllWindows()
		return
	}
	gen := s.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := client.Logout(ctx)
		st, stErr := client.GetStatus(ctx)
		a.runServerMain(func() {
			if a.server.gen != gen {
				return
			}
			a.server.busy = false
			if err != nil {
				a.server.lastErrScope = serverErrScopeTailscale
				a.server.lastErr = err.Error()
			} else if stErr == nil {
				a.acceptServerStatus(st)
			}
			a.invalidateAllWindows()
			a.syncTrayMenu()
		})
	}()
	a.invalidateAllWindows()
}

func (a *app) signOutTailscale() {
	a.server.signingOut = true
	a.server.lastErrScope = serverErrScopeTailscale
	gen := a.server.gen
	a.runServerOperation(func(ctx context.Context, client *kongd.Client) error {
		err := client.Logout(ctx)
		a.runServerMain(func() {
			if a.server.gen == gen {
				a.server.signingOut = false
			}
		})
		return err
	})
}

func (a *app) retryTailscaleServe() {
	s := &a.server
	s.lastErr = ""
	s.lastErrScope = serverErrScopeServer
	submitted := s.draft
	submitted.TailscaleEnabled = true
	if submitted.TailscaleMode == "" || submitted.TailscaleMode == "off" {
		submitted.TailscaleMode = "tsnet"
	}
	submitted.Serve = true
	s.draft = submitted
	gen := s.gen
	a.runServerOperation(func(ctx context.Context, client *kongd.Client) error {
		st, err := client.UpdateSettings(ctx, submitted)
		if err == nil {
			a.runServerMain(func() {
				if a.server.gen == gen {
					a.acceptServerStatus(st)
				}
			})
		}
		return err
	})
}

func (a *app) tailnetSignInErrorText(tx locales.Messages) string {
	switch a.server.signInErrKind {
	case "hostname":
		return tx.ServerSignInHostnameHint()
	case "tags":
		return tx.ServerSignInTagsError()
	case "control":
		return tx.ServerSignInControlError()
	default:
		return ""
	}
}

func (a *app) tailnetSignInDialog(c *ui.Context, p uiPalette) {
	s := &a.server
	if !s.signInOpen {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, popupColor := settingsSurfacesFor(t)

	closeSheet := func() {
		s.signInOpen = false
		s.signInErrKind = ""
		s.signInAuthKey = ""
		s.signInTagInput = ""
		a.invalidateAllWindows()
	}

	ui.DialogBase(c.Key("tailnet-signin-sheet"), &s.signInOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, bodyMaxH := a.configureAdaptiveDialog(c, backdrop, panel, 448)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(14).Clip()
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 12, 18, 18, 18)
		if a.bindAdaptiveSheetGesture(c, "tailnet-signin-sheet", sheet, &s.signInOpen, closeSheet, backdrop, panel, scrimAlpha, t.Text.Alpha(borderAlpha)) {
			return
		}
		btnH := a.touchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closeSheet)

			ui.Column(c).FillWidth().Gap(4).Shrink(0).Children(func() {
				ui.Text(c, tx.ServerTailscaleSignInTitle()).FontSize(14.5).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.ServerSignInSheetDesc()).FontSize(12).TextColor(p.Muted)
			})

			ui.Scroll(c.Key("tailnet-signin-scroll")).FillWidth().MaxHeight(bodyMaxH).Shrink(1).Children(func() {
				ui.Column(c).FillWidth().Gap(14).Children(func() {
					// 1. Hostname
					ui.Column(c).FillWidth().Gap(5).Children(func() {
						ui.Text(c, tx.ServerSignInHostnameLabel()).FontSize(12).FontWeight(500).TextColor(p.Text)
						settingsTextField(c, "tailnet-signin-hostname", &s.signInHostname, tx.ServerSignInHostnameLabel(), "kong-mac", 0).
							FillWidth().AutoFocus().
							OnChange(func() {
								if s.signInErrKind == "hostname" {
									s.signInErrKind = ""
								}
							}).
							OnSubmit(a.submitTailnetSignIn)
						ui.Text(c, tx.ServerSignInHostnameHint()).FontSize(11).TextColor(p.Muted)
					})

					// 2. Tags (optional, multi-tag chips)
					ui.Column(c).FillWidth().Gap(6).Children(func() {
						ui.Text(c, tx.ServerTags()).FontSize(12).FontWeight(500).TextColor(p.Text)
						signInTagList := parseDisplayTags(s.signInTags)
						if len(signInTagList) > 0 {
							a.renderTailscaleTagChips(c, p, trackColor, tx, "tailnet-signin-tags", signInTagList, false, func(tag string) {
								s.signInTags = removeTailscaleTag(s.signInTags, tag)
								if s.signInErrKind == "tags" {
									s.signInErrKind = ""
								}
								a.invalidateAllWindows()
							})
						}
						a.renderTailscaleTagInputRow(c, p, tx, "tailnet-signin-tags", &s.signInTagInput, false, 0,
							func() { a.commitSignInTags(true) },
							func() { a.commitSignInTags(false) },
						)
						ui.Text(c, tx.ServerSignInTagsHint()).FontSize(11).TextColor(p.Muted)
					})

					// 3. Control server (optional)
					ui.Column(c).FillWidth().Gap(5).Children(func() {
						ui.Text(c, tx.ServerSignInControlLabel()).FontSize(12).FontWeight(500).TextColor(p.Text)
						settingsTextField(c, "tailnet-signin-control", &s.signInControlURL, tx.ServerSignInControlLabel(), "https://controlplane.tailscale.com", 0).
							FillWidth().Font(a.monoFontFamily()).
							OnChange(func() {
								if s.signInErrKind == "control" {
									s.signInErrKind = ""
								}
							}).
							OnSubmit(a.submitTailnetSignIn)
						ui.Text(c, tx.ServerSignInControlHint()).FontSize(11).TextColor(p.Muted)
					})

					// Optional Auth Key disclosure for pre-authenticated / unattended enrollment
					if !s.signInAuthKeyOpen {
						ui.Row(c).FillWidth().Children(func() {
							toggle := ui.ButtonBase(c.Key("tailnet-signin-toggle-authkey")).
								MinHeight(a.touchControlSize(c, 22)).Padding(0, 6).Margin(0, -6).Radius(5).Center().
								Label(tx.ServerSignInUseAuthKey())
							if toggle.Hovered() {
								toggle.Background(p.Hover)
							}
							toggle.Children(func() {
								ui.Text(c, tx.ServerSignInUseAuthKey()).FontSize(11.5).TextColor(p.Muted)
							})
							toggle.OnClick(func() {
								s.signInAuthKeyOpen = true
								a.invalidateAllWindows()
							})
						})
					} else {
						ui.Column(c).FillWidth().Gap(5).Children(func() {
							ui.Text(c, tx.ServerAuthKey()).FontSize(12).FontWeight(500).TextColor(p.Text)
							settingsTextField(c, "tailnet-signin-authkey", &s.signInAuthKey, tx.ServerAuthKey(), "tskey-auth-…", 0).
								FillWidth().Password().
								OnSubmit(a.submitTailnetSignIn)
							ui.Text(c, tx.ServerAuthKeyDetail()).FontSize(11).TextColor(p.Muted)
						})
					}

					if errText := a.tailnetSignInErrorText(tx); errText != "" {
						serverErrorRow(c, "tailnet-signin-error", p, tx, errText, func() {
							s.signInErrKind = ""
							a.invalidateAllWindows()
						})
					}
				})
			})

			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Shrink(0).Children(func() {
				settingsButton(c, "tailnet-signin-cancel", p, tx.ServerCancel()).MinHeight(btnH).OnClick(closeSheet)
				settingsPrimaryButton(c, "tailnet-signin-submit", p, tx.ServerSignIn()).
					MinHeight(btnH).
					Disabled(s.busy || strings.TrimSpace(s.signInHostname) == "").
					OnClick(a.submitTailnetSignIn)
			})
		})
	})
}

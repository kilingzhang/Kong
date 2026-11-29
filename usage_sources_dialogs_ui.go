package main

import (
	"context"
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"net/url"
	"sort"
	"strings"
	"time"
)

func usageSourceIDFromURL(rawURL string, existing map[string]kongproto.LimitSourceConfig) string {
	base := "cliproxy"
	if u, err := url.Parse(strings.TrimSpace(rawURL)); err == nil {
		host := strings.ToLower(strings.TrimSpace(u.Hostname()))
		var b strings.Builder
		lastDash := false
		for _, r := range host {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
				b.WriteRune(r)
				lastDash = false
			} else if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
		if p := strings.TrimSpace(u.Port()); p != "" {
			if b.Len() > 0 && !lastDash {
				b.WriteByte('-')
			}
			b.WriteString(p)
		}
		if slug := strings.Trim(b.String(), "-"); slug != "" {
			base = "cliproxy-" + slug
		}
	}
	if _, ok := existing[base]; !ok {
		return base
	}
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s-%d", base, i)
		if _, ok := existing[cand]; !ok {
			return cand
		}
	}
}

func (a *app) openUsageLimitSourcesDialog(hostID string) {
	target := strings.TrimSpace(hostID)
	if target == "" {
		candidates := a.usageSelectedHostIDs()
		if len(candidates) == 0 {
			candidates = a.usageAllHostIDs()
		}
		for _, sid := range candidates {
			if sid == localServerID {
				target = sid
				break
			}
		}
		if target == "" && len(candidates) > 0 {
			target = candidates[0]
		}
		if target == "" {
			target = localServerID
		}
	}
	a.usage.dialogs.hubsTargetHost = target
	a.usage.dialogs.hubsAddURL = ""
	a.usage.dialogs.hubsAddKey = ""
	a.usage.dialogs.hubsAddLabel = ""
	a.usage.dialogs.hubsErr = ""
	a.usage.dialogs.hubsConfirmRemoveID = ""
	a.usage.dialogs.hubsSaving = false
	a.usage.dialogs.hubsDialogOpen = true
	a.invalidateAllWindows()
}

type usageSourceCardOpts struct {
	p      kit.Palette
	specs  kit.AgentSurfaceSpec
	tx     locales.Messages
	hostID string
	id     string
	src    kongproto.LimitSourceConfig
	btnH   float32
}

func (a *app) renderUsageLimitSourcesHostPills(c *ui.Context, p kit.Palette, allHosts []string, hostID string) {
	ui.Row(c).FillWidth().Gap(6).Wrap().Shrink(0).Children(func() {
		for _, sid := range allHosts {
			selected := sid == hostID
			pill := ui.ButtonBase(c.Key("usage-hub-host-"+sid)).Padding(5, 11).Radius(999).
				Label(a.serverLabel(sid))
			if selected {
				pill.Background(p.Accent).Border(1, p.Accent)
			} else {
				pill.Background(p.SurfaceRaised).Border(1, p.Border)
			}
			if !selected && pill.Hovered() {
				pill.Background(p.Hover)
			}
			fg := p.Text
			if selected {
				fg = p.AccentOnSolid
			}
			pill.Children(func() {
				ui.Text(c, a.serverLabel(sid)).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
			})
			sidCopy := sid
			pill.OnClick(func() {
				a.usage.dialogs.hubsTargetHost = sidCopy
				a.usage.dialogs.hubsConfirmRemoveID = ""
				a.usage.dialogs.hubsErr = ""
			})
		}
	})
}

func (a *app) renderUsageLimitSourceCard(c *ui.Context, opts usageSourceCardOpts) {
	p, specs, tx, hostID, id, src, btnH := opts.p, opts.specs, opts.tx, opts.hostID, opts.id, opts.src, opts.btnH
	dispLabel := strings.TrimSpace(src.Label)
	if dispLabel == "" {
		if u, err := url.Parse(src.URL); err == nil && u.Host != "" {
			dispLabel = u.Host
		} else {
			dispLabel = src.URL
		}
	}
	idCopy := id
	srcCopy := src
	dispCopy := dispLabel

	ui.Column(c.Key("usage-hub-item-"+id)).FillWidth().Padding(11, 13).Radius(10).
		Background(p.SurfaceRaised).Border(1, p.Border).Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
					ui.Text(c, dispCopy).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine()
					if srcCopy.HasKey || srcCopy.ManagementKey != "" {
						ui.Box(c).Padding(2, 7).Radius(999).
							Background(p.AccentContainer).Children(func() {
							ui.Text(c, tx.UsageHubsSavedKey()).FontSize(10.5).FontWeight(500).
								TextColor(p.AccentOnContainer).SingleLine()
						})
					}
					if !srcCopy.Enabled {
						ui.Box(c).Padding(2, 7).Radius(999).
							Background(specs.PopoverBg).Border(1, p.Border).Children(func() {
							ui.Text(c, tx.UsageHubsDisabledTag()).FontSize(10.5).FontWeight(500).
								TextColor(p.Muted).SingleLine()
						})
					}
				})
				ui.Text(c, srcCopy.URL).FontSize(11.5).TextColor(p.Muted).SingleLine()
			})

			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				toggleLabel := tx.UsageHubsDisable()
				if !srcCopy.Enabled {
					toggleLabel = tx.UsageHubsEnable()
				}
				kit.SettingsButton(c, "usage-hub-toggle-"+idCopy, p, toggleLabel).
					MinHeight(btnH).Disabled(a.usage.dialogs.hubsSaving).OnClick(func() {
					updated := srcCopy
					updated.Enabled = !updated.Enabled
					updated.ManagementKey = ""
					a.saveLimitSourcesPatch(hostID, map[string]*kongproto.LimitSourceConfig{
						idCopy: &updated,
					}, false)
				})
				kit.SettingsButton(c, "usage-hub-rm-"+idCopy, p, tx.UsageHubsRemoveBtn()).
					MinHeight(btnH).Disabled(a.usage.dialogs.hubsSaving).OnClick(func() {
					a.usage.dialogs.hubsErr = ""
					if a.usage.dialogs.hubsConfirmRemoveID == idCopy {
						a.usage.dialogs.hubsConfirmRemoveID = ""
					} else {
						a.usage.dialogs.hubsConfirmRemoveID = idCopy
					}
				})
			})
		})

		if a.usage.dialogs.hubsConfirmRemoveID == idCopy {
			ui.Column(c).FillWidth().Padding(10, 12).Radius(8).
				Background(p.DangerContainer).Border(1, p.Danger.Alpha(0.35)).Gap(8).Children(func() {
				ui.Text(c, tx.UsageHubsRemoveConfirm(dispCopy)).
					FontSize(12.5).FontWeight(600).TextColor(p.DangerOnContainer)
				ui.Text(c, tx.UsageHubsRemoveDesc()).
					FontSize(11.5).TextColor(p.DangerOnContainer)
				ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
					kit.SettingsButton(c, "usage-hub-rm-cancel-"+idCopy, p, tx.UsagePriceCancel()).
						MinHeight(btnH).Disabled(a.usage.dialogs.hubsSaving).OnClick(func() {
						a.usage.dialogs.hubsConfirmRemoveID = ""
					})
					kit.SettingsDangerButton(c, "usage-hub-rm-confirm-"+idCopy, p, tx.UsageHubsRemoveConfirmBtn()).
						MinHeight(btnH).Disabled(a.usage.dialogs.hubsSaving).OnClick(func() {
						a.saveLimitSourcesPatch(hostID, map[string]*kongproto.LimitSourceConfig{
							idCopy: nil,
						}, false)
					})
				})
			})
		}
	})
}

func (a *app) renderUsageLimitSourceAddForm(c *ui.Context, p kit.Palette, tx locales.Messages, hostID string, limitSources map[string]kongproto.LimitSourceConfig, btnH float32) {
	ui.Column(c).FillWidth().Padding(13, 14).Radius(10).
		Background(p.SurfaceRaised).Border(1, p.Border).Gap(10).Children(func() {
		ui.Text(c, tx.UsageHubsAddTitle()).FontSize(13).FontWeight(600).TextColor(p.Text)
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Text(c, tx.UsageHubsAddURL()).FontSize(11.5).FontWeight(500).TextColor(p.Muted)
			kit.SettingsTextField(c, "usage-hub-url", &a.usage.dialogs.hubsAddURL, tx.UsageHubsAddURL(), "https://hub.example.com", 0).FillWidth()
		})
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Text(c, tx.UsageHubsAddKey()).FontSize(11.5).FontWeight(500).TextColor(p.Muted)
			kit.SettingsTextField(c, "usage-hub-key", &a.usage.dialogs.hubsAddKey, tx.UsageHubsAddKey(), "••••••••", 0).FillWidth().Password()
		})
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Text(c, tx.UsageHubsAddLabel()).FontSize(11.5).FontWeight(500).TextColor(p.Muted)
			kit.SettingsTextField(c, "usage-hub-label", &a.usage.dialogs.hubsAddLabel, tx.UsageHubsAddLabel(), tx.UsageHubsAddLabelHint(), 0).FillWidth()
		})
		ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
			kit.SettingsPrimaryButton(c, "usage-hub-add-btn", p, tx.UsageHubsAddBtn()).
				MinHeight(btnH).Disabled(a.usage.dialogs.hubsSaving).OnClick(func() {
				rawURL := strings.TrimSpace(a.usage.dialogs.hubsAddURL)
				rawKey := strings.TrimSpace(a.usage.dialogs.hubsAddKey)
				u, err := url.Parse(rawURL)
				if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || rawKey == "" {
					a.usage.dialogs.hubsErr = tx.UsageHubsErrInvalid()
					return
				}
				normURL := strings.TrimRight(rawURL, "/")
				lbl := strings.TrimSpace(a.usage.dialogs.hubsAddLabel)
				if lbl == "" {
					lbl = u.Host
				}
				newID := usageSourceIDFromURL(normURL, limitSources)
				cfg := kongproto.LimitSourceConfig{
					Kind:          "cliproxy",
					Label:         lbl,
					URL:           normURL,
					ManagementKey: rawKey,
					Enabled:       true,
				}
				a.saveLimitSourcesPatch(hostID, map[string]*kongproto.LimitSourceConfig{
					newID: &cfg,
				}, true)
			})
		})
	})
}

func (a *app) renderUsageLimitSourcesDialog(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
) {
	if !a.usage.dialogs.hubsDialogOpen {
		return
	}
	specs := a.agentSurfaces(t, p)

	ui.DialogBase(c.Key("usage-hubs-dialog"), &a.usage.dialogs.hubsDialogOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.45))
		sheet, bodyMaxH := a.configureAdaptiveDialog(c, backdrop, panel, 640)
		panel.Clip().
			Background(specs.PopoverBg).
			Shadow(0, 20, 56, 0, ui.RGBA(0, 0, 0, 0.35))
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: specs.PopoverBorder, desktopRadius: 13})
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "usage-hubs-dialog", sheet: sheet && !a.usage.dialogs.hubsSaving, open: &a.usage.dialogs.hubsDialogOpen, onDismiss: func() {
			if !a.usage.dialogs.hubsSaving {
				a.usage.dialogs.hubsDialogOpen = false
			}
		}, baseAlpha: 0.45, borderColor: specs.PopoverBorder}) {
			return
		}
		closeSize := a.touchControlSize(c, 28)
		btnH := a.touchControlSize(c, 30)

		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, func() {
				if !a.usage.dialogs.hubsSaving {
					a.usage.dialogs.hubsDialogOpen = false
				}
			})
			ui.Column(c).FillWidth().Padding(18, 20).Gap(14).Children(func() {
				// Header
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, tx.UsageHubsTitle()).FontSize(15).FontWeight(600).TextColor(p.Text)
						ui.Text(c, tx.UsageHubsSubtitle()).FontSize(12).TextColor(p.Muted)
					})
					closeBtn := ui.ButtonBase(c.Key("usage-hubs-close")).Size(closeSize, closeSize).Radius(7).Center().
						Label(tx.UsageClose()).Disabled(a.usage.dialogs.hubsSaving)
					if closeBtn.Hovered() {
						closeBtn.Background(p.Hover)
					}
					closeBtn.Children(func() { kit.CloseIcon.StandardView(c, p.Muted) })
					closeBtn.OnClick(func() { a.usage.dialogs.hubsDialogOpen = false })
				})

				allHosts := a.usageAllHostIDs()
				if a.usage.dialogs.hubsTargetHost == "" && len(allHosts) > 0 {
					a.usage.dialogs.hubsTargetHost = allHosts[0]
				}
				hostID := a.usage.dialogs.hubsTargetHost
				if len(allHosts) > 1 {
					a.renderUsageLimitSourcesHostPills(c, p, allHosts, hostID)
				}

				settings := a.usage.hostData.settingsByHost[hostID]
				sourceIDs := make([]string, 0, len(settings.LimitSources))
				for id := range settings.LimitSources {
					sourceIDs = append(sourceIDs, id)
				}
				sort.Slice(sourceIDs, func(i, j int) bool {
					li := strings.ToLower(settings.LimitSources[sourceIDs[i]].Label + "|" + settings.LimitSources[sourceIDs[i]].URL + "|" + sourceIDs[i])
					rj := strings.ToLower(settings.LimitSources[sourceIDs[j]].Label + "|" + settings.LimitSources[sourceIDs[j]].URL + "|" + sourceIDs[j])
					return li < rj
				})

				ui.Scroll(c.Key("usage-hubs-body-scroll")).FillWidth().MaxHeight(bodyMaxH).Shrink(1).Children(func() {
					ui.Column(c).FillWidth().Gap(12).Children(func() {
						if len(sourceIDs) == 0 {
							ui.Box(c).FillWidth().Padding(14, 16).Radius(10).
								Background(p.SurfaceRaised).Border(1, p.Border).Children(func() {
								ui.Text(c, tx.UsageHubsEmpty()).FontSize(12.5).TextColor(p.Muted)
							})
						} else {
							for _, id := range sourceIDs {
								a.renderUsageLimitSourceCard(c, usageSourceCardOpts{
									p: p, specs: specs, tx: tx, hostID: hostID, id: id, src: settings.LimitSources[id], btnH: btnH,
								})
							}
						}

						if a.usage.dialogs.hubsErr != "" {
							ui.Box(c).FillWidth().Padding(8, 10).Radius(8).
								Background(p.DangerContainer).Border(1, p.Danger.Alpha(0.35)).Children(func() {
								ui.Text(c, a.usage.dialogs.hubsErr).FontSize(12).TextColor(p.DangerOnContainer).Selectable()
							})
						}

						// Add hub form
						a.renderUsageLimitSourceAddForm(c, p, tx, hostID, settings.LimitSources, btnH)
					})
				})

				// Footer
				ui.Row(c).FillWidth().Padding(8, 0, 0, 0).BorderWidth(0.5, 0, 0, 0).BorderColor(p.Border).
					AlignItems(ui.Center).Justify(ui.End).Shrink(0).Children(func() {
					kit.SettingsButton(c, "usage-hubs-done", p, tx.UsageClose()).
						MinHeight(btnH).Disabled(a.usage.dialogs.hubsSaving).OnClick(func() {
						a.usage.dialogs.hubsDialogOpen = false
					})
				})
			})
		})
	})
}

func (a *app) saveLimitSourcesPatch(
	hostID string,
	sources map[string]*kongproto.LimitSourceConfig,
	clearAddForm bool,
) {
	if hostID == "" {
		a.usage.dialogs.hubsErr = a.msg().UsageEmptyHosts()
		return
	}
	a.usage.dialogs.hubsSaving = true
	a.usage.dialogs.hubsErr = ""
	patch := kongproto.UsageSettingsPatch{LimitSources: sources}

	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		var updated kongproto.UsageSettings
		err := a.callUsageRPC(ctx, hostID, "usage.settings.update", patch, &updated)

		a.publishUsage(func() {
			a.usage.dialogs.hubsSaving = false
			if err != nil {
				a.usage.dialogs.hubsErr = a.formatAppError(err)
			} else {
				delete(a.usage.hostData.hostIncompatible, hostID)
				a.usage.hostData.settingsByHost[hostID] = updated.Clone()
				a.usage.dialogs.hubsConfirmRemoveID = ""
				if clearAddForm {
					a.usage.dialogs.hubsAddURL = ""
					a.usage.dialogs.hubsAddKey = ""
					a.usage.dialogs.hubsAddLabel = ""
				}
				a.fetchUsageLimits(true)
			}
			a.invalidateAllWindows()
		})
	}
	a.runAgentRPC(run)
}

func (a *app) openUsageRedeemDialog(
	hostID string,
	prov kongproto.ProviderKind,
	seg kongproto.PoolSegment,
	opt *kongproto.ResetCreditOption,
) {
	if hostID == "" {
		hostID = localServerID
	}
	in := kongproto.ConsumeResetCreditInput{
		Driver:     prov,
		AccountKey: seg.AccountKey,
		SourceID:   seg.SourceID,
		AccountID:  seg.HubAccountID,
	}
	tx := a.msg()
	desc := tx.UsageLimitsRedeemGenericDesc()
	if opt != nil {
		in.CreditID = opt.CreditID
		if opt.Description != "" {
			lbl := opt.Label
			if lbl == "" {
				lbl = opt.CreditID
			}
			desc = tx.UsageLimitsRedeemOptionDesc(lbl, opt.Description)
		}
	} else if seg.ResetCredits != nil && seg.ResetCredits.NextCreditID != "" {
		in.CreditID = seg.ResetCredits.NextCreditID
	}

	a.usage.hostData.redeemHostID = hostID
	a.usage.hostData.redeemInput = in
	a.usage.hostData.redeemConfirmDesc = desc
	a.usage.hostData.redeemErr = ""
	a.usage.hostData.redeemStatus = ""
	a.usage.hostData.redeemBusy = false
	a.usage.hostData.redeemDialogOpen = true
	a.invalidateAllWindows()
}

func (a *app) renderUsageRedeemDialog(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
) {
	if !a.usage.hostData.redeemDialogOpen {
		return
	}
	specs := a.agentSurfaces(t, p)

	ui.DialogBase(c.Key("usage-redeem-dialog"), &a.usage.hostData.redeemDialogOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.45))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 460)
		panel.Clip().
			Background(specs.PopoverBg).
			Shadow(0, 20, 56, 0, ui.RGBA(0, 0, 0, 0.35))
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: specs.PopoverBorder, desktopRadius: 13})
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "usage-redeem-dialog", sheet: sheet && !a.usage.hostData.redeemBusy, open: &a.usage.hostData.redeemDialogOpen, onDismiss: func() {
			if !a.usage.hostData.redeemBusy {
				a.usage.hostData.redeemDialogOpen = false
			}
		}, baseAlpha: 0.45, borderColor: specs.PopoverBorder}) {
			return
		}
		closeSize := a.touchControlSize(c, 28)
		btnH := a.touchControlSize(c, 30)

		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, func() {
				if !a.usage.hostData.redeemBusy {
					a.usage.hostData.redeemDialogOpen = false
				}
			})
			ui.Column(c).FillWidth().Padding(18, 20).Gap(14).Children(func() {
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.UsageLimitsRedeemTitle()).FontSize(15).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0)
					closeBtn := ui.ButtonBase(c.Key("usage-redeem-close")).Size(closeSize, closeSize).Radius(7).Center().
						Label(tx.UsageClose()).Disabled(a.usage.hostData.redeemBusy)
					if closeBtn.Hovered() {
						closeBtn.Background(p.Hover)
					}
					closeBtn.Children(func() { kit.CloseIcon.StandardView(c, p.Muted) })
					closeBtn.OnClick(func() { a.usage.hostData.redeemDialogOpen = false })
				})

				desc := a.usage.hostData.redeemConfirmDesc
				if desc == "" {
					desc = tx.UsageLimitsRedeemGenericDesc()
				}
				ui.Text(c, desc).FontSize(12.5).TextColor(p.Muted)

				ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
					kit.SettingsButton(c, "usage-redeem-cancel", p, tx.UsagePriceCancel()).
						MinHeight(btnH).Disabled(a.usage.hostData.redeemBusy).OnClick(func() {
						a.usage.hostData.redeemDialogOpen = false
					})
					kit.SettingsPrimaryButton(c, "usage-redeem-confirm", p, tx.UsageLimitsRedeemConfirmBtn()).
						MinHeight(btnH).Disabled(a.usage.hostData.redeemBusy).OnClick(func() {
						a.confirmUsageRedeem()
					})
				})
			})
		})
	})
}

func (a *app) confirmUsageRedeem() {
	if a.usage.hostData.redeemBusy {
		return
	}
	hostID := a.usage.hostData.redeemHostID
	in := a.usage.hostData.redeemInput
	a.usage.hostData.redeemBusy = true
	a.usage.hostData.redeemErr = ""
	a.usage.hostData.redeemStatus = ""

	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		var res kongproto.ConsumeResetCreditResult
		err := a.callUsageRPC(ctx, hostID, "usage.limits.consumeResetCredit", in, &res)

		a.publishUsage(func() {
			a.usage.hostData.redeemBusy = false
			a.usage.hostData.redeemDialogOpen = false
			tx := a.msg()
			if err != nil {
				a.usage.hostData.redeemErr = a.formatAppError(err)
			} else {
				switch res.Outcome {
				case "reset":
					a.usage.hostData.redeemStatus = tx.UsageLimitsOutcomeReset()
					a.fetchUsageLimits(true)
				case "nothingToReset":
					a.usage.hostData.redeemStatus = tx.UsageLimitsOutcomeNothing()
				case "noCredit":
					a.usage.hostData.redeemStatus = tx.UsageLimitsOutcomeNoCredit()
				case "alreadyRedeemed":
					a.usage.hostData.redeemStatus = tx.UsageLimitsOutcomeRedeemed()
				default:
					a.usage.hostData.redeemStatus = res.Outcome
				}
				if res.Warning != "" && a.usage.hostData.redeemStatus != "" {
					a.usage.hostData.redeemStatus += " · " + res.Warning
				}
			}
			a.invalidateAllWindows()
		})
	}
	a.runAgentRPC(run)
}

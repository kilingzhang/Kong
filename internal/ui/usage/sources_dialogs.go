package usage

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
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

func (u *Controller) openUsageLimitSourcesDialog(hostID string) {
	target := strings.TrimSpace(hostID)
	if target == "" {
		candidates := u.usageSelectedHostIDs()
		if len(candidates) == 0 {
			candidates = u.host.AllHostIDs()
		}
		for _, sid := range candidates {
			if sid == kit.LocalServerID {
				target = sid
				break
			}
		}
		if target == "" && len(candidates) > 0 {
			target = candidates[0]
		}
		if target == "" {
			target = kit.LocalServerID
		}
	}
	u.Dialogs.HubsTargetHost = target
	u.Dialogs.HubsAddURL = ""
	u.Dialogs.HubsAddKey = ""
	u.Dialogs.HubsAddLabel = ""
	u.Dialogs.HubsErr = ""
	u.Dialogs.HubsConfirmRemoveID = ""
	u.Dialogs.HubsSaving = false
	u.Dialogs.HubsDialogOpen = true
	u.host.InvalidateAllWindows()
}

type usageSourceCardOpts struct {
	p         kit.Palette
	popBg     ui.Color
	tx        locales.Messages
	hostID    string
	id        string
	src       kongproto.LimitSourceConfig
	btnH      float32
}

func (u *Controller) renderUsageLimitSourcesHostPills(c *ui.Context, p kit.Palette, allHosts []string, hostID string) {
	ui.Row(c).FillWidth().Gap(6).Wrap().Shrink(0).Children(func() {
		for _, sid := range allHosts {
			selected := sid == hostID
			pill := ui.ButtonBase(c.Key("usage-hub-host-"+sid)).Padding(5, 11).Radius(999).
				Label(u.host.ServerLabel(sid))
			if selected {
				pill.Background(p.Accent).Border(1, p.Accent)
			} else {
				pill.Background(p.SurfaceRaised).Border(1, p.Border)
			}
			if !selected && kit.TouchHover(c, pill) {
				pill.Background(p.Hover)
			}
			fg := p.Text
			if selected {
				fg = p.AccentOnSolid
			}
			pill.Children(func() {
				ui.Text(c, u.host.ServerLabel(sid)).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
			})
			sidCopy := sid
			pill.OnClick(func() {
				u.Dialogs.HubsTargetHost = sidCopy
				u.Dialogs.HubsConfirmRemoveID = ""
				u.Dialogs.HubsErr = ""
			})
		}
	})
}

func (u *Controller) renderUsageLimitSourceCard(c *ui.Context, opts usageSourceCardOpts) {
	p, popBg, tx, hostID, id, src, btnH := opts.p, opts.popBg, opts.tx, opts.hostID, opts.id, opts.src, opts.btnH
	dispLabel := strings.TrimSpace(src.Label)
	if dispLabel == "" {
		if parsed, err := url.Parse(src.URL); err == nil && parsed.Host != "" {
			dispLabel = parsed.Host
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
					ui.Text(c, dispCopy).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…")
					if srcCopy.HasKey || srcCopy.ManagementKey != "" {
						ui.Box(c).Padding(2, 7).Radius(999).
							Background(p.AccentContainer).Children(func() {
							ui.Text(c, tx.UsageHubsSavedKey()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).
								TextColor(p.AccentOnContainer).SingleLine()
						})
					}
					if !srcCopy.Enabled {
						ui.Box(c).Padding(2, 7).Radius(999).
							Background(popBg).Border(1, p.Border).Children(func() {
							ui.Text(c, tx.UsageHubsDisabledTag()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).
								TextColor(p.Muted).SingleLine()
						})
					}
				})
				ui.Text(c, srcCopy.URL).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…")
			})

			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				toggleLabel := tx.UsageHubsDisable()
				if !srcCopy.Enabled {
					toggleLabel = tx.UsageHubsEnable()
				}
				kit.SettingsButton(c, "usage-hub-toggle-"+idCopy, p, toggleLabel).
					MinHeight(btnH).Disabled(u.Dialogs.HubsSaving).OnClick(func() {
					updated := srcCopy
					updated.Enabled = !updated.Enabled
					updated.ManagementKey = ""
					u.saveLimitSourcesPatch(hostID, map[string]*kongproto.LimitSourceConfig{
						idCopy: &updated,
					}, false)
				})
				kit.SettingsButton(c, "usage-hub-rm-"+idCopy, p, tx.UsageHubsRemoveBtn()).
					MinHeight(btnH).Disabled(u.Dialogs.HubsSaving).OnClick(func() {
					u.Dialogs.HubsErr = ""
					if u.Dialogs.HubsConfirmRemoveID == idCopy {
						u.Dialogs.HubsConfirmRemoveID = ""
					} else {
						u.Dialogs.HubsConfirmRemoveID = idCopy
					}
				})
			})
		})

		if u.Dialogs.HubsConfirmRemoveID == idCopy {
			ui.Column(c).FillWidth().Padding(10, 12).Radius(8).
				Background(p.DangerContainer).Border(1, p.Danger.Alpha(0.35)).Gap(8).Children(func() {
				ui.Text(c, tx.UsageHubsRemoveConfirm(dispCopy)).
					FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.DangerOnContainer)
				ui.Text(c, tx.UsageHubsRemoveDesc()).
					FontSize(kit.FontLabel).TextColor(p.DangerOnContainer)
				ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
					kit.SettingsButton(c, "usage-hub-rm-cancel-"+idCopy, p, tx.UsagePriceCancel()).
						MinHeight(btnH).Disabled(u.Dialogs.HubsSaving).OnClick(func() {
						u.Dialogs.HubsConfirmRemoveID = ""
					})
					kit.SettingsDangerButton(c, "usage-hub-rm-confirm-"+idCopy, p, tx.UsageHubsRemoveConfirmBtn()).
						MinHeight(btnH).Disabled(u.Dialogs.HubsSaving).OnClick(func() {
						u.saveLimitSourcesPatch(hostID, map[string]*kongproto.LimitSourceConfig{
							idCopy: nil,
						}, false)
					})
				})
			})
		}
	})
}

func (u *Controller) renderUsageLimitSourceAddForm(c *ui.Context, p kit.Palette, tx locales.Messages, hostID string, limitSources map[string]kongproto.LimitSourceConfig, btnH float32) {
	ui.Column(c).FillWidth().Padding(13, 14).Radius(10).
		Background(p.SurfaceRaised).Border(1, p.Border).Gap(10).Children(func() {
		ui.Text(c, tx.UsageHubsAddTitle()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text)
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Text(c, tx.UsageHubsAddURL()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Muted)
			kit.SettingsTextField(c, "usage-hub-url", &u.Dialogs.HubsAddURL, tx.UsageHubsAddURL(), "https://hub.example.com", 0).FillWidth()
		})
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Text(c, tx.UsageHubsAddKey()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Muted)
			kit.SettingsTextField(c, "usage-hub-key", &u.Dialogs.HubsAddKey, tx.UsageHubsAddKey(), "••••••••", 0).FillWidth().Password()
		})
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Text(c, tx.UsageHubsAddLabel()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Muted)
			kit.SettingsTextField(c, "usage-hub-label", &u.Dialogs.HubsAddLabel, tx.UsageHubsAddLabel(), tx.UsageHubsAddLabelHint(), 0).FillWidth()
		})
		ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
			kit.SettingsPrimaryButton(c, "usage-hub-add-btn", p, tx.UsageHubsAddBtn()).
				MinHeight(btnH).Disabled(u.Dialogs.HubsSaving).OnClick(func() {
				rawURL := strings.TrimSpace(u.Dialogs.HubsAddURL)
				rawKey := strings.TrimSpace(u.Dialogs.HubsAddKey)
				parsed, err := url.Parse(rawURL)
				if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || rawKey == "" {
					u.Dialogs.HubsErr = tx.UsageHubsErrInvalid()
					return
				}
				normURL := strings.TrimRight(rawURL, "/")
				lbl := strings.TrimSpace(u.Dialogs.HubsAddLabel)
				if lbl == "" {
					lbl = parsed.Host
				}
				newID := usageSourceIDFromURL(normURL, limitSources)
				cfg := kongproto.LimitSourceConfig{
					Kind:          "cliproxy",
					Label:         lbl,
					URL:           normURL,
					ManagementKey: rawKey,
					Enabled:       true,
				}
				u.saveLimitSourcesPatch(hostID, map[string]*kongproto.LimitSourceConfig{
					newID: &cfg,
				}, true)
			})
		})
	})
}

func (u *Controller) renderUsageLimitSourcesDialog(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
) {
	if !u.Dialogs.HubsDialogOpen {
		return
	}
	popBg, popBorder := u.host.PopoverSurface(t, p)

	ui.DialogBase(c.Key("usage-hubs-dialog"), &u.Dialogs.HubsDialogOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.45))
		sheet, bodyMaxH := u.host.ConfigureAdaptiveDialog(c, backdrop, panel, 640)
		panel.Clip().
			Background(popBg).
			Shadow(0, 20, 56, 0, ui.RGBA(0, 0, 0, 0.35))
		u.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: popBorder, DesktopRadius: 13})
		if u.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{Key: "usage-hubs-dialog", Sheet: sheet && !u.Dialogs.HubsSaving, Open: &u.Dialogs.HubsDialogOpen, OnDismiss: func() {
			if !u.Dialogs.HubsSaving {
				u.Dialogs.HubsDialogOpen = false
			}
		}, BaseAlpha: 0.45, BorderColor: popBorder}) {
			return
		}
		closeSize := u.host.TouchControlSize(c, 28)
		btnH := u.host.TouchControlSize(c, 30)

		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, func() {
				if !u.Dialogs.HubsSaving {
					u.Dialogs.HubsDialogOpen = false
				}
			})
			ui.Column(c).FillWidth().Padding(18, 20).Gap(14).Children(func() {
				// Header
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, tx.UsageHubsTitle()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text)
						ui.Text(c, tx.UsageHubsSubtitle()).FontSize(kit.FontLabel).TextColor(p.Muted)
					})
					closeBtn := ui.ButtonBase(c.Key("usage-hubs-close")).Size(closeSize, closeSize).Radius(7).Center().
						Label(tx.UsageClose()).Disabled(u.Dialogs.HubsSaving)
					if kit.TouchHover(c, closeBtn) {
						closeBtn.Background(p.Hover)
					}
					closeBtn.Children(func() { kit.CloseIcon.StandardView(c, p.Muted) })
					closeBtn.OnClick(func() { u.Dialogs.HubsDialogOpen = false })
				})

				allHosts := u.host.AllHostIDs()
				if u.Dialogs.HubsTargetHost == "" && len(allHosts) > 0 {
					u.Dialogs.HubsTargetHost = allHosts[0]
				}
				hostID := u.Dialogs.HubsTargetHost
				if len(allHosts) > 1 {
					u.renderUsageLimitSourcesHostPills(c, p, allHosts, hostID)
				}

				settings := u.HostData.SettingsByHost[hostID]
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
								ui.Text(c, tx.UsageHubsEmpty()).FontSize(kit.FontBody).TextColor(p.Muted)
							})
						} else {
							for _, id := range sourceIDs {
								u.renderUsageLimitSourceCard(c, usageSourceCardOpts{
									p: p, popBg: popBg, tx: tx, hostID: hostID, id: id, src: settings.LimitSources[id], btnH: btnH,
								})
							}
						}

						if u.Dialogs.HubsErr != "" {
							ui.Box(c).FillWidth().Padding(8, 10).Radius(8).
								Background(p.DangerContainer).Border(1, p.Danger.Alpha(0.35)).Children(func() {
								ui.Text(c, u.Dialogs.HubsErr).FontSize(kit.FontLabel).TextColor(p.DangerOnContainer).Selectable()
							})
						}

						// Add hub form
						u.renderUsageLimitSourceAddForm(c, p, tx, hostID, settings.LimitSources, btnH)
					})
				})

				// Footer
				ui.Row(c).FillWidth().Padding(8, 0, 0, 0).BorderWidth(0.5, 0, 0, 0).BorderColor(p.Border).
					AlignItems(ui.Center).Justify(ui.End).Shrink(0).Children(func() {
					kit.SettingsButton(c, "usage-hubs-done", p, tx.UsageClose()).
						MinHeight(btnH).Disabled(u.Dialogs.HubsSaving).OnClick(func() {
						u.Dialogs.HubsDialogOpen = false
					})
				})
			})
		})
	})
}

func (u *Controller) saveLimitSourcesPatch(
	hostID string,
	sources map[string]*kongproto.LimitSourceConfig,
	clearAddForm bool,
) {
	if hostID == "" {
		u.Dialogs.HubsErr = u.host.Msg().UsageEmptyHosts()
		return
	}
	u.Dialogs.HubsSaving = true
	u.Dialogs.HubsErr = ""
	patch := kongproto.UsageSettingsPatch{LimitSources: sources}

	run := func() {
		ctx := context.Background()

		var updated kongproto.UsageSettings
		err := u.host.CallUsageRPC(ctx, hostID, "usage.settings.update", patch, &updated)

		u.host.PublishUI(func() {
			u.Dialogs.HubsSaving = false
			if err != nil {
				u.Dialogs.HubsErr = u.host.FormatAppError(u.host.Msg(), err)
			} else {
				delete(u.HostData.HostIncompatible, hostID)
				u.HostData.SettingsByHost[hostID] = updated.Clone()
				u.Dialogs.HubsConfirmRemoveID = ""
				if clearAddForm {
					u.Dialogs.HubsAddURL = ""
					u.Dialogs.HubsAddKey = ""
					u.Dialogs.HubsAddLabel = ""
				}
				u.FetchLimits(true)
			}
			u.host.InvalidateAllWindows()
		})
	}
	u.host.RunRPC(run)
}

func (u *Controller) openUsageRedeemDialog(
	hostID string,
	prov kongproto.ProviderKind,
	seg kongproto.PoolSegment,
	opt *kongproto.ResetCreditOption,
) {
	if hostID == "" {
		hostID = kit.LocalServerID
	}
	in := kongproto.ConsumeResetCreditInput{
		Driver:     prov,
		AccountKey: seg.AccountKey,
		SourceID:   seg.SourceID,
		AccountID:  seg.HubAccountID,
	}
	tx := u.host.Msg()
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

	u.HostData.RedeemHostID = hostID
	u.HostData.RedeemInput = in
	u.HostData.RedeemConfirmDesc = desc
	u.HostData.RedeemErr = ""
	u.HostData.RedeemStatus = ""
	u.HostData.RedeemBusy = false
	u.HostData.RedeemDialogOpen = true
	u.host.InvalidateAllWindows()
}

func (u *Controller) renderUsageRedeemDialog(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
) {
	if !u.HostData.RedeemDialogOpen {
		return
	}
	popBg, popBorder := u.host.PopoverSurface(t, p)

	ui.DialogBase(c.Key("usage-redeem-dialog"), &u.HostData.RedeemDialogOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.45))
		sheet, _ := u.host.ConfigureAdaptiveDialog(c, backdrop, panel, 460)
		panel.Clip().
			Background(popBg).
			Shadow(0, 20, 56, 0, ui.RGBA(0, 0, 0, 0.35))
		u.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: popBorder, DesktopRadius: 13})
		if u.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{Key: "usage-redeem-dialog", Sheet: sheet && !u.HostData.RedeemBusy, Open: &u.HostData.RedeemDialogOpen, OnDismiss: func() {
			if !u.HostData.RedeemBusy {
				u.HostData.RedeemDialogOpen = false
			}
		}, BaseAlpha: 0.45, BorderColor: popBorder}) {
			return
		}
		closeSize := u.host.TouchControlSize(c, 28)
		btnH := u.host.TouchControlSize(c, 30)

		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, func() {
				if !u.HostData.RedeemBusy {
					u.HostData.RedeemDialogOpen = false
				}
			})
			ui.Column(c).FillWidth().Padding(18, 20).Gap(14).Children(func() {
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.UsageLimitsRedeemTitle()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).Grow(1).MinWidth(0)
					closeBtn := ui.ButtonBase(c.Key("usage-redeem-close")).Size(closeSize, closeSize).Radius(7).Center().
						Label(tx.UsageClose()).Disabled(u.HostData.RedeemBusy)
					if kit.TouchHover(c, closeBtn) {
						closeBtn.Background(p.Hover)
					}
					closeBtn.Children(func() { kit.CloseIcon.StandardView(c, p.Muted) })
					closeBtn.OnClick(func() { u.HostData.RedeemDialogOpen = false })
				})

				desc := u.HostData.RedeemConfirmDesc
				if desc == "" {
					desc = tx.UsageLimitsRedeemGenericDesc()
				}
				ui.Text(c, desc).FontSize(kit.FontBody).TextColor(p.Muted)

				ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
					kit.SettingsButton(c, "usage-redeem-cancel", p, tx.UsagePriceCancel()).
						MinHeight(btnH).Disabled(u.HostData.RedeemBusy).OnClick(func() {
						u.HostData.RedeemDialogOpen = false
					})
					kit.SettingsPrimaryButton(c, "usage-redeem-confirm", p, tx.UsageLimitsRedeemConfirmBtn()).
						MinHeight(btnH).Disabled(u.HostData.RedeemBusy).OnClick(func() {
						u.confirmUsageRedeem()
					})
				})
			})
		})
	})
}

func (u *Controller) confirmUsageRedeem() {
	if u.HostData.RedeemBusy {
		return
	}
	hostID := u.HostData.RedeemHostID
	in := u.HostData.RedeemInput
	u.HostData.RedeemBusy = true
	u.HostData.RedeemErr = ""
	u.HostData.RedeemStatus = ""

	run := func() {
		ctx := context.Background()

		var res kongproto.ConsumeResetCreditResult
		err := u.host.CallUsageRPC(ctx, hostID, "usage.limits.consumeResetCredit", in, &res)

		u.host.PublishUI(func() {
			u.HostData.RedeemBusy = false
			u.HostData.RedeemDialogOpen = false
			tx := u.host.Msg()
			if err != nil {
				u.HostData.RedeemErr = u.host.FormatAppError(tx, err)
			} else {
				switch res.Outcome {
				case "reset":
					u.HostData.RedeemStatus = tx.UsageLimitsOutcomeReset()
					u.FetchLimits(true)
				case "nothingToReset":
					u.HostData.RedeemStatus = tx.UsageLimitsOutcomeNothing()
				case "noCredit":
					u.HostData.RedeemStatus = tx.UsageLimitsOutcomeNoCredit()
				case "alreadyRedeemed":
					u.HostData.RedeemStatus = tx.UsageLimitsOutcomeRedeemed()
				default:
					u.HostData.RedeemStatus = res.Outcome
				}
				if res.Warning != "" && u.HostData.RedeemStatus != "" {
					u.HostData.RedeemStatus += " · " + res.Warning
				}
			}
			u.host.InvalidateAllWindows()
		})
	}
	u.host.RunRPC(run)
}

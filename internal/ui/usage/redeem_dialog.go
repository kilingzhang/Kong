package usage

import (
	"context"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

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

	kit.DialogBase(c.Key("usage-redeem-dialog"), &u.HostData.RedeemDialogOpen, func(backdrop, panel ui.Element) {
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

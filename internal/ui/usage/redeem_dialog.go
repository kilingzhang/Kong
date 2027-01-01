package usage

import (
	"cmp"
	"context"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
	tx := u.host.Tx()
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

func (pg page) redeemDialog() {
	u, tx := pg.Controller, pg.tx
	busy := live.Of(func() bool { return u.HostData.RedeemBusy })
	pg.dialog(dialog{key: "usage-redeem", title: tx.UsageLimitsRedeemTitle(), width: 460, open: &u.HostData.RedeemDialogOpen, busy: busy}, func(dl dialog) {
		dl.head(pg, dl.heading)
		ui.Text(live.Of(func() string { return cmp.Or(u.HostData.RedeemConfirmDesc, tx.UsageLimitsRedeemGenericDesc()) })).Style(s.FontSize(kit.FontBody), s.TextColor(pg.p.Muted))
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Justify(s.End)).Children(func() {
			high := s.MinHeight(kit.WorkspaceControlSize(30))
			kit.SettingsButton("usage-redeem-cancel", pg.p, tx.UsagePriceCancel()).Style(high).Disabled(busy).OnClick(dl.shut)
			kit.SettingsPrimaryButton("usage-redeem-confirm", pg.p, tx.UsageLimitsRedeemConfirmBtn()).Style(high).Disabled(busy).OnClick(u.confirmUsageRedeem)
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
			tx := u.host.Tx()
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

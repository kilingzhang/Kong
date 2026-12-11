package sidebar

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func (s *Controller) renderSidebarRowPinAndSettle(c *ui.Context, pinSlot ui.Element, rc *sidebarRowRenderCtx, rowPadV, rowPadH float32) {
	p, m, tx, sess := rc.p, rc.m, rc.tx, rc.sess
	keyPrefix, actionLabel, actionIcon := rc.keyPrefix, rc.actionLabel, rc.actionIcon
	titleLineH, pinW, pinH := rc.titleLineH, rc.pinW, rc.pinH
	sideTones := rc.sideTones
	active := rc.flags.active
	activelyRunning, hasPin := rc.work.activelyRunning, rc.work.hasPin
	rowHovered, showAction := rc.frame.rowHovered, rc.frame.showAction
	if hasPin {
		pb := ui.ButtonBase(c.Key(keyPrefix+"pin-"+sess.ID)).Size(pinW, pinH).Radius(4).Center().
			Label(tx.AgentUnpinSession()).Tooltip(tx.AgentUnpinSession())
		if activelyRunning {
			// Keep the pin accessible as a separate button while the slot sets its position.
			pb.AttachTo(pinSlot, ui.AnchorCenter, ui.AnchorCenter).AttachEdgeMargin(0)
		} else {
			pb.Absolute().Right(rowPadH).Top(rowPadV + (titleLineH-pinH)/2)
		}
		if pb.Pressed() {
			pb.Background(p.Pressed)
		} else if pb.Hovered() {
			pb.Background(p.Hover)
		}
		kit.ApplyHoverColorTransition(c, pb)
		pinIcon := kit.AgentPinIcon
		pinTone := sideTones.Section
		if active || rowHovered {
			pinTone = sideTones.TitleRecede
		}
		if pb.Hovered() || pb.Pressed() {
			pinIcon = kit.AgentPinSlashIcon
			pinTone = p.Text
		}
		pb.Children(func() { pinIcon.StandardView(c, pinTone) })
		pb.OnClick(func() { s.h.SetSessionPinned(sess.ID, false) })
	}

	if showAction {
		actionRight := rowPadH
		if hasPin {
			actionRight += pinW + 4
		}
		action := ui.ButtonBase(c.Key(keyPrefix+"settle-"+sess.ID)).
			Absolute().Right(actionRight).Top(rowPadV).Height(titleLineH).Padding(0, 5).Radius(5).Gap(3).
			AlignItems(ui.Center).Justify(ui.Center).Label(actionLabel)
		if action.Pressed() {
			action.Background(p.Pressed)
		} else if action.Hovered() {
			action.Background(p.Hover)
		}
		kit.ApplySubtleFadeEnterExit(c, action, 0)
		tone := sideTones.Section
		if action.Hovered() || action.Pressed() {
			tone = p.Text
		}
		action.Children(func() {
			actionIcon.StandardView(c, tone).Shrink(0)
			ui.Text(c, actionLabel).FontSize(max(11, m.FontSize-2)).FontWeight(400).
				TextColor(tone).SingleLine().Shrink(0)
		})
		action.OnClick(func() { s.h.ToggleSessionSettled(sess.ID) })
	}
}

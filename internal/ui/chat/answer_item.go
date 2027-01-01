package chat

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/agentchat"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// answerItem draws what an agent answered in one message.
type answerItem struct {
	chatPane
	Item *AgentRenderItem
	// Hovered says that the pointer is over the turn, and Latest that it is the
	// last one.
	Hovered, Latest func() bool
	// Footer says that the turn's footer is under this message. Only the last
	// answer of a turn has it: Copy, Fork and the time under each would make
	// one turn look like several. Ended says that no other answer follows.
	Footer, Ended func() bool
}

func (i answerItem) key() string { return agentchat.ItemKey(i.Item) }

func (i answerItem) snapshot() translationui.ItemSnapshot {
	return i.TranslationSnapshotForBlock(i.Blk.ID, i.Item)
}

func (i answerItem) render() {
	col := ui.Column().Style(s.MinWidth(0), s.Gap(3))
	col.Children(func() {
		comingIn := i.body()
		i.itemPullStatus(i.Item)
		i.itemTranslation(i.Item, 3, col, func() bool { return !i.Footer() })
		i.wellbeingNote(i.Item)
		live.Show(i.Footer, func() { i.footer(comingIn) })
	})
}

// itemTranslation shows what a translation adds below the text of item, in a
// column with gap between its parts. While bare holds, which says that no footer
// has the translation's controls, over has them, the text.
func (cp chatPane) itemTranslation(item *AgentRenderItem, gap float32, over ui.Element, bare func() bool) {
	now := func() translationui.ItemAt {
		return translationui.ItemAt{SessionID: cp.sid(), Engine: cp.engine(), Item: cp.TranslationSnapshotForBlock(cp.Blk.ID, item)}
	}
	trans, tones := cp.Host.Translation(), cp.Tones
	// Its place is there before it, and takes no gap of the column's.
	ui.Column().Style(s.MinWidth(0), s.MarginTop(-gap)).Children(func() {
		trans.RenderAssistantOverlay(translationui.AssistantOverlayOpts{
			P: cp.P, Secondary: tones.Secondary, Tertiary: tones.Tertiary, CardBg: tones.CardBg, CardBorder: tones.CardBorder,
			Tx: cp.Tx, Pane: &cp.Pv.TransUI, Now: now,
		})
	})
	action := func() {
		trans.RenderItemAction(translationui.ItemActionOpts{P: cp.P, Secondary: tones.Secondary, Tx: cp.Tx, Now: now})
	}
	live.Show(func() bool { return bare() && trans.HasItemAction(now()) }, func() {
		if kit.UsesTouchControls() {
			action()
			return
		}
		// Over the text: a row that came with the pointer would push what follows.
		ui.Show(over.Hovering().Get, func() {
			ui.Row().Style(s.Position(s.Absolute), s.Right(0), s.Bottom(0), s.Radius(99), s.Background(cp.P.SurfaceRaised),
				s.BorderWidth(0.5), s.BorderColor(tones.CardBorder)).Children(action)
		})
	})
}

func (i answerItem) footer(comingIn func() bool) {
	item, trans := i.Item, i.Host.Translation()
	ready := live.Of(func() bool { return i.Ended() && item.Completed && !comingIn() })
	touch := kit.UsesTouchControls()
	_, high := kit.TurnActionSize()
	copied, say := kit.SaysBriefly(turnCopyShown)
	row := func() {
		gap := float32(3)
		if touch {
			gap = 2
		}
		row := ui.Row().Style(s.Gap(gap), s.Wrap(true), s.Height(high), s.When(func() bool { return touch && ready() }, s.Height(s.Auto), s.MinHeight(high)))
		over := kit.Over(row)
		fadesTo(row, func() float32 {
			switch {
			case !ready():
				return 0
			case touch || i.Hovered() || copied() || over() || item.Status == "interrupted" || agentMemoryCitationCount(item.Citations) > 0 || trans.Translating(i.snapshot()):
				return 1
			case i.Latest():
				return 0.78
			}
			return 0
		})
		hidden := func() bool { return !ready() }
		row.IgnoreInput(hidden).AccessHidden(hidden).Children(func() {
			ui.Show(ready, func() { i.footerParts(copied, say) })
		})
	}
	// Its place is there before it, so that the end of an answer does not push
	// what follows. A phone has no room to spare for that.
	live.Show(func() bool {
		vp := i.Host.Viewport()
		return ready() || !vp.DockedComposer || !vp.IsCompactOrShort()
	}, row)
}

func (i answerItem) footerParts(copied func() bool, say func()) {
	item, tx, tones := i.Item, i.Tx, i.Tones
	gap, inset := float32(1), turnActionInset()
	if kit.UsesTouchControls() {
		gap = 0
	}
	ui.Row().Style(s.Gap(gap), s.NoShrink(true), s.MarginX(-inset)).Children(func() {
		i.copyAction(tx.AgentCopyMessage(), tx.AgentCopiedMessage(), func() string { return item.Text }, copied, say)
		// A bot's chat is one conversation, so it offers no fork.
		if i.sid() != "" && !i.Bot {
			canFork := func() bool { return AgentTurnCanFork(i.Sv, item) }
			live.Show(canFork, i.forkAction)
			// Have another agent check: the last reply of a resting session.
			live.Show(func() bool { return i.Latest() && canFork() }, func() { i.checkReplyAction(i.sid()) })
		}
		i.Host.Translation().RenderItemAction(translationui.ItemActionOpts{P: i.P, Secondary: tones.Secondary, Tx: tx, Now: func() translationui.ItemAt {
			return translationui.ItemAt{SessionID: i.sid(), Engine: i.engine(), Item: i.snapshot()}
		}})
	})
	i.endedAt()
	i.memoryCitations(item)
	live.Show(func() bool { return item.Status == "interrupted" }, func() {
		pill := ui.Row().Style(s.Height(20), s.PaddingX(8))
		kit.ApplyPillSurface(pill, i.P, 10, nil)
		pill.Children(func() {
			ui.Text(tx.AgentTurnInterrupted()).Style(s.FontSize(kit.FontCaption), s.TextColor(tones.Secondary), s.SingleLine(true))
		})
	})
}

func (i answerItem) forkAction() {
	item, sid := i.Item, i.sid()
	key := AgentPendingOpKey(AgentPendingFork, sid)
	forking := func() bool {
		if !i.AgentPendingOpActive(key) {
			return false
		}
		turn := i.AgentPendingOpDetail(key)
		return turn == item.TurnID || turn == "" && i.Latest()
	}
	i.turnAction(func() string {
		if forking() {
			return i.Tx.AgentForkingAction()
		}
		return i.Tx.AgentTurnForkAction()
	}, forking, nil, func(tone func() s.Color) { agentForkIcon.StandardView(tone) }).OnClick(func() {
		kit.PlayTouchHapticMedium()
		i.AgentForkSession(sid, item.TurnID)
	})
}

// endedAt is when the turn ended.
func (i answerItem) endedAt() {
	type stamp struct{ label, tip string }
	live.From(func() stamp {
		ms := AgentTurnEndMsFor(i.Sv, i.Item)
		if ms <= 0 {
			return stamp{}
		}
		at, full := FormatAgentSentTime(ms, ui.Current().Now()), time.UnixMilli(ms).Local().Format("2006-01-02 15:04:05")
		if i.Bot {
			// A bot's chat stamps its messages like a messenger: the time alone.
			return stamp{at, full}
		}
		return stamp{i.Tx.AgentTurnEndedAt(at), i.Tx.AgentTurnEndedAt(full)}
	}, func(now stamp) {
		if now.label != "" {
			ui.Text(now.label).Tooltip(now.tip).Style(s.FontSize(kit.FontCaption), s.FontFeatures("tnum"), s.TextColor(i.Tones.Secondary), s.SingleLine(true))
		}
	})
}

// AgentTurnCanFork reports whether the turn of item can be forked. A running
// session can fork any completed turn. Only the turn that is currently
// producing output is excluded, because lastTurnId must reference a persisted,
// finished turn.
func AgentTurnCanFork(sv *SessionView, item *AgentRenderItem) bool {
	if sv == nil || item == nil {
		return false
	}
	turnID := strings.TrimSpace(item.TurnID)
	if turnID == "" || !item.Completed || item.Status == "running" {
		return false
	}
	activeTurnID := strings.TrimSpace(sv.ActiveTurnID)
	return activeTurnID == "" || turnID != activeTurnID
}

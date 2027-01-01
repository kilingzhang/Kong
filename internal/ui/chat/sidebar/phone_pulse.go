package sidebar

import (
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// PulseHost draws what Pulse shows and other parts of the app own: the
// approvals as cards, the open remote desktops and the Bots with news.
type PulseHost interface {
	// PulseApprovals are the sessions whose request shows as a card, one each.
	PulseApprovals(c *ui.Context) []string
	RenderPulseApprovals(c *ui.Context, t *ui.Theme, p kit.Palette)
	PulseScreens() int
	RenderPulseScreens(c *ui.Context, t *ui.Theme, p kit.Palette)
	// PulseBots counts the Bots with something new, and those that need the user.
	PulseBots() (bots, attention int)
	RenderPulseBots(c *ui.Context, p kit.Palette)
}

// phonePulse is what Pulse lists, by the rules of the desktop's Pulse button:
// what waits for the user, what is new, what was read a short while ago and
// what is at work.
type phonePulse struct {
	valid   bool
	sig     uint64
	cards   []string
	waiting []SessionFamily
	look    []SessionFamily
	recent  []SessionFamily
	running []SessionFamily
	// until is when the first of recent was read too long ago to stay.
	until time.Time
}

// PhoneWaiting counts everything that waits for the user: approvals, questions,
// Workflows and hives. It is the number on the tab and in the heading.
func (s *Controller) PhoneWaiting(c *ui.Context) int {
	pulse := s.phonePulse(c)
	return len(pulse.cards) + len(pulse.waiting)
}

func (s *Controller) phonePulse(c *ui.Context) *phonePulse {
	pulse, now := &s.shelves.phonePulse, c.Now()
	sig, cards := s.BucketsSignature(), s.h.PulseApprovals(c)
	if !pulse.valid || pulse.sig != sig || !slices.Equal(pulse.cards, cards) || (!pulse.until.IsZero() && !now.Before(pulse.until)) {
		*pulse = s.buildPhonePulse(now, cards)
		pulse.valid, pulse.sig = true, sig
	}
	return pulse
}

func (s *Controller) buildPhonePulse(now time.Time, cards []string) phonePulse {
	out := phonePulse{cards: slices.Clone(cards)}
	hasCard := func(sess agentproto.Session) bool { return slices.Contains(cards, sess.ID) }
	// uncarded reports whether something in the row of a chat waits for the user
	// that no card shows.
	uncarded := func(sess agentproto.Session) bool {
		if own, _ := s.OwnPendingCounts(sess); own > 0 && !hasCard(sess) {
			return true
		}
		carded := 0
		if s.helpers(sess.ID).Waiting > 0 {
			for _, helper := range s.h.SessionRows().InRow(sess.ID) {
				if own, _ := s.OwnPendingCounts(*helper); own > 0 && !hasCard(*helper) {
					return true
				} else if own > 0 {
					carded++
				}
			}
		}
		r, room := s.roomRow(sess.ID)
		return room && r.Waiting > carded
	}
	working, pinned, recents, scheduled, older, _, _ := s.FamilyBuckets(now)
	attention, recent, running := s.focusedBuckets(now, func(sess agentproto.Session) bool { return hasCard(sess) && !uncarded(sess) }, working, pinned, recents, scheduled, older)
	out.recent = recent
	for _, fam := range attention {
		rank, _ := s.familyAttentionRank(fam)
		switch {
		case rank > sidebarAttentionAwaitingInput:
			out.look = append(out.look, fam)
		case uncarded(fam.Parent) || slices.ContainsFunc(fam.Children, uncarded):
			out.waiting = append(out.waiting, fam)
		case s.familyBucketMetrics(fam).hasActiveWork:
			// All that waits in it has a card.
			running = append(running, fam)
		}
	}
	out.running = running
	// A filter never hides that something waits.
	rows, sessions := s.h.SessionRows(), s.h.IndexSessions()
	for i := range sessions {
		if sess := &sessions[i]; sess.SettledAt == nil && rows.Has(sess) && !s.h.IsSessionInScope(*sess) && uncarded(*sess) {
			out.waiting = append(out.waiting, SessionFamily{Parent: *sess})
		}
	}
	for _, fam := range recent {
		for _, sess := range append([]agentproto.Session{fam.Parent}, fam.Children...) {
			if !s.sessionRecentlyReadAt(sess, now) {
				continue
			}
			if end := time.UnixMilli(*sess.LastReadAt).Add(sidebarRecentlyReadWindow); out.until.IsZero() || end.Before(out.until) {
				out.until = end
			}
		}
	}
	return out
}

// renderPhonePulse draws the Pulse page of the Sessions tab.
func (s *Controller) renderPhonePulse(c *ui.Context, base sidebarSectionArgs, page ui.Element, listGap float32) {
	t, p, tx := base.t, base.p, base.tx
	pulse := s.phonePulse(c)
	if !pulse.until.IsZero() {
		base.previews.observeTimer(max(time.Second, pulse.until.Sub(c.Now())))
	}
	screens := s.h.PulseScreens()
	bots, botsAttention := s.h.PulseBots()
	waiting := len(pulse.cards) + len(pulse.waiting)
	if waiting+len(pulse.look)+len(pulse.recent)+len(pulse.running)+screens+bots == 0 {
		s.renderPhonePulseEmpty(c, base)
		return
	}
	colors := kit.SidebarSessionStatusColors(t.Dark)
	const rowGap = float32(6)
	first, pageTop := true, page.LayoutBounds().Y
	section := func(key, title string, count int, tone ui.Color, body func(), prefix string, families []SessionFamily) {
		if count == 0 {
			return
		}
		sec := ui.Column(c.Key(key)).Gap(rowGap).MinWidth(0).Shrink(0)
		if !first {
			sec.Margin(12-listGap, 0, 0, 0)
		}
		first = false
		// The cards above are as tall as what they say, so where the rows of a
		// long list begin is measured.
		rowsTopY := base.sectionY
		if b := sec.LayoutBounds(); b.H > 0 {
			rowsTopY += b.Y - pageTop
		}
		kit.HoldSelection(c, sec, func() {
			ui.Row(c.Key(key+"-hdr")).FillWidth().Height(24).Padding(0, 2).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, title).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Muted).SingleLine().Grow(1).MinWidth(0)
				ui.Box(c).Height(20).Padding(0, 7).Radius(10).Center().Background(tone.Alpha(0.12)).Children(func() {
					kit.ApplyNumericRollTransition(c, ui.Text(c, strconv.Itoa(count)).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
						FontFeatures("tnum").TextColor(tone).SingleLine(), false)
				})
			})
			if body != nil {
				body()
			}
			s.renderAgentSidebarFamilyRows(c, agentSidebarFamilyRowsArgs{
				t: t, p: p, tx: tx, families: families, activeSessionID: base.activeSessionID, keyPrefix: prefix,
				previews: base.previews, scrollY: base.scrollY, viewH: base.viewH, rowsTopY: rowsTopY + 24 + rowGap, rowGap: rowGap, drag: base.drag,
			})
		})
	}
	var cards func()
	if len(pulse.cards) > 0 {
		cards = func() { s.h.RenderPulseApprovals(c, t, p) }
	}
	section("phone-pulse-waiting", tx.MobilePulseHeading(), waiting, colors.Pending, cards, "wait-sess-", pulse.waiting)
	section("phone-pulse-screens", tx.RemoteDesktopResidentSection(), screens, p.Accent, func() { s.h.RenderPulseScreens(c, t, p) }, "", nil)
	tone := colors.Completed
	if botsAttention > 0 {
		tone = colors.Pending
	}
	section("phone-pulse-bots", tx.MobilePulseBotsHeading(), bots, tone, func() { s.h.RenderPulseBots(c, p) }, "", nil)
	section("phone-pulse-look", tx.MobilePulseLookHeading(), len(pulse.look), colors.Completed, nil, "attn-sess-", pulse.look)
	section("phone-pulse-recent", tx.SidebarRecentlyReadShelf(), len(pulse.recent), p.Muted, nil, "sess-", pulse.recent)
	section("phone-pulse-running", tx.SidebarWorkingShelf(), len(pulse.running), colors.Running, nil, "work-sess-", pulse.running)
}

func (s *Controller) renderPhonePulseEmpty(c *ui.Context, sec sidebarSectionArgs) {
	p, tx := sec.p, sec.tx
	ui.Column(c.Key("phone-pulse-empty")).FillWidth().Grow(1).MinHeight(240).Center().Padding(20, 20).Gap(10).Children(func() {
		kit.RenderEmptyMark(c, p)
		ui.Text(c, tx.MobilePulseEmptyTitle()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).TextAlign(ui.Center)
		ui.Text(c, tx.MobilePulseEmptyDesc()).FontSize(kit.FontBody).TextColor(p.Muted).TextAlign(ui.Center).MaxWidth(232)
		all := tx.SidebarShowAllSessions()
		btn := ui.ButtonBase(c.Key("phone-pulse-show-all")).MinHeight(kit.MinTouchTarget).Padding(0, 18).Radius(12).Center().Margin(6, 0, 0, 0).Label(all)
		btn.Background(p.Accent.Alpha(0.12))
		if btn.Pressed() {
			btn.Background(p.Accent.Alpha(0.20))
		}
		btn.Children(func() {
			ui.Text(c, all).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Accent).SingleLine()
		})
		btn.OnClick(func() {
			s.h.TouchHapticSelection(c)
			s.showPhonePage(c, kit.PhonePageAll)
		})
	})
}

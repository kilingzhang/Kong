package sidebar

import (
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// PulseHost draws what Pulse shows and other parts of the app own: the
// approvals as cards, the open remote desktops and the Bots with news.
type PulseHost interface {
	// PulseApprovals are the sessions whose request shows as a card, one each.
	PulseApprovals() []string
	RenderPulseApprovals(p kit.Palette)
	PulseScreens() int
	RenderPulseScreens(p kit.Palette)
	// PulseBots counts the Bots with something new, and those that need the user.
	PulseBots() (bots, attention int)
	RenderPulseBots(p kit.Palette)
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
func (ctl *Controller) PhoneWaiting() int {
	pulse := ctl.phonePulse()
	return len(pulse.cards) + len(pulse.waiting)
}

func (ctl *Controller) phonePulse() *phonePulse {
	pulse, now := &ctl.shelves.phonePulse, ui.Current().Now()
	sig, cards := ctl.BucketsSignature(), ctl.h.PulseApprovals()
	if !pulse.valid || pulse.sig != sig || !slices.Equal(pulse.cards, cards) || (!pulse.until.IsZero() && !now.Before(pulse.until)) {
		*pulse = ctl.buildPhonePulse(now, cards)
		pulse.valid, pulse.sig = true, sig
	}
	return pulse
}

func (ctl *Controller) buildPhonePulse(now time.Time, cards []string) phonePulse {
	out := phonePulse{cards: slices.Clone(cards)}
	hasCard := func(sess agentproto.Session) bool { return slices.Contains(cards, sess.ID) }
	// uncarded reports whether something in the row of a chat waits for the user
	// that no card shows.
	uncarded := func(sess agentproto.Session) bool {
		if own, _ := ctl.OwnPendingCounts(sess); own > 0 && !hasCard(sess) {
			return true
		}
		carded := 0
		if ctl.helpers(sess.ID).Waiting > 0 {
			for _, helper := range ctl.h.SessionRows().InRow(sess.ID) {
				if own, _ := ctl.OwnPendingCounts(*helper); own > 0 && !hasCard(*helper) {
					return true
				} else if own > 0 {
					carded++
				}
			}
		}
		r, room := ctl.roomRow(sess.ID)
		return room && r.Waiting > carded
	}
	working, pinned, recents, scheduled, older, _, _ := ctl.FamilyBuckets(now)
	attention, recent, running := ctl.focusedBuckets(now, func(sess agentproto.Session) bool { return hasCard(sess) && !uncarded(sess) }, working, pinned, recents, scheduled, older)
	out.recent = recent
	for _, fam := range attention {
		rank, _ := ctl.familyAttentionRank(fam)
		switch {
		case rank > sidebarAttentionAwaitingInput:
			out.look = append(out.look, fam)
		case uncarded(fam.Parent) || slices.ContainsFunc(fam.Children, uncarded):
			out.waiting = append(out.waiting, fam)
		case ctl.familyBucketMetrics(fam).hasActiveWork:
			// All that waits in it has a card.
			running = append(running, fam)
		}
	}
	out.running = running
	// A filter never hides that something waits.
	rows, sessions := ctl.h.SessionRows(), ctl.h.IndexSessions()
	for i := range sessions {
		if sess := &sessions[i]; sess.SettledAt == nil && rows.Has(sess) && !ctl.h.IsSessionInScope(*sess) && uncarded(*sess) {
			out.waiting = append(out.waiting, SessionFamily{Parent: *sess})
		}
	}
	for _, fam := range recent {
		for _, sess := range append([]agentproto.Session{fam.Parent}, fam.Children...) {
			if !ctl.sessionRecentlyReadAt(sess, now) {
				continue
			}
			if end := time.UnixMilli(*sess.LastReadAt).Add(sidebarRecentlyReadWindow); out.until.IsZero() || end.Before(out.until) {
				out.until = end
			}
		}
	}
	return out
}

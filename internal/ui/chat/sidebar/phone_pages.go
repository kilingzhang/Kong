package sidebar

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const (
	// phoneRowGap is the room between two rows of a page of the phone, and
	// phoneShelfGap that between its shelves.
	phoneRowGap   = float32(6)
	phoneShelfGap = kit.PhonePageGap - 2
)

// phoneBody draws the Sessions tab of the phone below its top bar: the tabs, which
// stay as the list scrolls, and their pages.
func (d *pen) phoneBody() {
	ctl, scroll := d.ctl, &d.ctl.shelves.SidebarListScroll
	page := live.Via(func() int { return int(ctl.search.PhonePage) }, func(i int) { ctl.search.PhonePage = kit.PhoneSessionPage(i) })
	vp := live.Of(ctl.h.Viewport)
	left, right := func() float32 { return 14 + vp().SafeLeft }, func() float32 { return 14 + vp().SafeRight }
	bottom := func() float32 {
		low, keys := kit.PhoneBottomInsets(vp())
		return kit.PhoneDockScrollPadBottom(vp(), low, keys)
	}
	ui.Box().Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0)).Children(func() {
		at := d.sheet(scroll, func(at sheet) {
			high := func() float32 { return at.view.Size().Get().Height }
			at.page.Style(s.MinHeight(high), s.PaddingTop(kit.PhonePageTabsY), s.PaddingBottom(bottom), s.Gap(kit.PhonePageGap)).Children(func() {
				pager := &ctl.shelves.phonePager
				tabs := []kit.PhonePageTab{{Label: d.tx.MobileTabPulse(), Badge: live.Of(ctl.PhoneWaiting)}, {Label: d.tx.MobileFilterAll()}, {Label: d.tx.SidebarSettledShelf()}}
				pager.Tabs(kit.PhonePageTabs{
					Key: "phone-session-tabs", Pal: d.p, Page: page, Tabs: tabs, Scroll: scroll, Left: left, Right: right,
				})
				pager.Pages(kit.PhonePages{
					Page: page, Count: len(tabs), Scroll: scroll, MinH: func() float32 { return high() - kit.PhonePagesY - bottom() },
				}, func(i int, page ui.Element) {
					page.Style(s.PaddingLeft(left), s.PaddingRight(right), s.Gap(phoneShelfGap))
					switch kit.PhoneSessionPage(i) {
					case kit.PhonePagePulse:
						d.pulse()
					case kit.PhonePageSettled:
						d.phoneSettled()
					default:
						d.phoneAll()
					}
				})
			})
		})
		d.refreshes(at)
		live.From(func() float32 {
			low, keys := kit.PhoneBottomInsets(vp())
			if keys {
				return 0
			}
			return kit.PhoneDockBottomOffset(vp(), low) + kit.PhoneDockHeightFor(vp())*.65
		}, func(high float32) { kit.RenderMobileBottomScrollEdge(kit.PhonePageCanvas(d.t.Dark, d.p), high) })
	})
}

// phoneAll is the page with every chat, by its shelves.
func (d *pen) phoneAll() {
	ctl := d.ctl
	live.From(func() bool { return len(ctl.list.sections) == 0 }, func(none bool) {
		if !none {
			d.sections(func(shelf) bool { return true })
			return
		}
		d.phoneEmpty(d.tx.AgentNoSessionsHint(), live.Of(func() string {
			if len(ctl.h.IndexProjects()) == 0 && !ctl.h.HasRemoteHosts() {
				return d.tx.AgentNoProjectsHint()
			}
			return d.tx.MobileFilterAllEmptyDesc()
		}), 280)
	})
}

// phoneSettled is the page of what is done, newest first.
func (d *pen) phoneSettled() {
	ctl := d.ctl
	live.From(func() bool { return len(ctl.list.settled) == 0 }, func(none bool) {
		if none {
			d.phoneEmpty(d.tx.AgentSettledEmpty(), live.Just(d.tx.MobileFilterSettledEmptyDesc()), 280)
			return
		}
		d.rows(sectionID{shelf: shelfSettled}, phoneRowGap, live.Of(func() []SessionFamily { return ctl.list.settled }))
	})
}

// phoneEmpty says that a page has nothing to show, and why.
func (d *pen) phoneEmpty(title string, why func() string, room float32) ui.Element {
	return ui.Column().Style(wide, s.Grow(1), s.MinHeight(240), centre, s.Padding(24), s.Gap(10)).Children(func() {
		kit.RenderEmptyMark(d.p)
		ui.Text(title).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(d.p.Text), s.TextAlign(s.Center))
		ui.Text(why).Style(s.FontSize(kit.FontBody), s.TextColor(d.p.Muted), s.TextAlign(s.Center), s.MaxWidth(room))
	})
}

// pulsePart is a part of Pulse, in the order they stand.
type pulsePart uint8

const (
	pulseWaiting pulsePart = iota
	pulseScreens
	pulseBots
	pulseLook
	pulseRecent
	pulseRunning
	pulseParts
)

// pulseShown is what Pulse shows.
type pulseShown struct {
	phonePulse
	screens, bots, botsWaiting int
}

func (ctl *Controller) pulseShown() pulseShown {
	now := pulseShown{phonePulse: *ctl.phonePulse(), screens: ctl.h.PulseScreens()}
	now.bots, now.botsWaiting = ctl.h.PulseBots()
	return now
}

// n counts what a part holds.
func (now *pulseShown) n(part pulsePart) int {
	switch part {
	case pulseWaiting:
		return len(now.cards) + len(now.waiting)
	case pulseScreens:
		return now.screens
	case pulseBots:
		return now.bots
	}
	return len(now.rows(part))
}

// rows are the chats of a part.
func (now *pulseShown) rows(part pulsePart) []SessionFamily {
	switch part {
	case pulseWaiting:
		return now.waiting
	case pulseLook:
		return now.look
	case pulseRecent:
		return now.recent
	case pulseRunning:
		return now.running
	}
	return nil
}

// pulse is the page of what is going on: what waits for the user first.
func (d *pen) pulse() {
	ctl := d.ctl
	live.Sync(func() {
		if until := ctl.phonePulse().until; !until.IsZero() {
			live.Again(until.Sub(ui.Current().Now()))
		}
	})
	shown := live.Memo(ctl.pulseShown)
	parts := func() (parts []pulsePart) {
		now := shown()
		for part := range pulseParts {
			if now.n(part) > 0 {
				parts = append(parts, part)
			}
		}
		return parts
	}
	live.Show(func() bool { return len(parts()) > 0 }, func() {
		ui.Column().Style(s.MinWidth(0), stays, s.Gap(12)).Children(func() {
			live.Each(parts, func(part pulsePart) pulsePart { return part }, func(part pulsePart, _ func() pulsePart) { d.pulsePart(part, shown) })
		})
	}, func() {
		d.phoneEmpty(d.tx.MobilePulseEmptyTitle(), live.Just(d.tx.MobilePulseEmptyDesc()), 232).Children(func() {
			all := d.tx.SidebarShowAllSessions()
			ui.ButtonBase().Label(all).Style(
				s.MinHeight(kit.MinTouchTarget), s.Padding(0, 18), s.Radius(12), centre, s.MarginTop(6),
				s.Background(d.p.Accent.Alpha(.12)), s.Pressed(s.Background(d.p.Accent.Alpha(.20))),
			).OnClick(tapped(func() { ctl.search.PhonePage = kit.PhonePageAll })).Children(func() {
				d.line(all, kit.FontBody, kit.WeightStrong, d.p.Accent)
			})
		})
	})
}

func (d *pen) pulsePart(part pulsePart, shown func() pulseShown) {
	ctl, tx := d.ctl, d.tx
	n := func() int { now := shown(); return now.n(part) }
	title, tone, of := tx.MobilePulseHeading(), d.states.Pending, shelfWaiting
	var cards func(p kit.Palette)
	switch part {
	case pulseWaiting:
		cards = func(p kit.Palette) {
			live.Show(func() bool { return len(shown().cards) > 0 }, func() { ctl.h.RenderPulseApprovals(p) })
		}
	case pulseScreens:
		title, tone, cards = tx.RemoteDesktopResidentSection(), d.p.Accent, ctl.h.RenderPulseScreens
	case pulseBots:
		title, tone, cards = tx.MobilePulseBotsHeading(), d.states.Completed, ctl.h.RenderPulseBots
	case pulseLook:
		title, tone, of = tx.MobilePulseLookHeading(), d.states.Completed, shelfAttention
	case pulseRecent:
		title, tone, of = tx.SidebarRecentlyReadShelf(), d.p.Muted, shelfRecents
	case pulseRunning:
		title, tone, of = tx.SidebarWorkingShelf(), d.states.Running, shelfRunning
	}
	waits := func() bool { return part == pulseBots && shown().botsWaiting > 0 }
	ui.Column().Style(s.MinWidth(0), stays, s.Gap(phoneRowGap)).Children(func() {
		ui.Row().Style(wide, s.Height(24), stays, s.Padding(0, 2), s.Gap(6)).Children(func() {
			d.line(title, kit.FontBody, kit.WeightStrong, d.p.Muted).Style(takes)
			pill := ui.Row().Style(s.Height(20), s.Padding(0, 7), s.Radius(10), centre, s.Background(tone.Alpha(.12)), s.TextColor(tone))
			pill.Style(s.When(waits, s.Background(d.states.Pending.Alpha(.12)), s.TextColor(d.states.Pending)))
			pill.Children(func() { d.count(n, kit.FontCaption, kit.WeightStrong, s.Color{}) })
		})
		if cards != nil {
			cards(d.p)
		}
		live.Show(func() bool { now := shown(); return len(now.rows(part)) > 0 }, func() {
			d.rows(sectionID{shelf: of}, phoneRowGap, func() []SessionFamily { now := shown(); return now.rows(part) })
		})
	})
}

// PhoneFilterItem is the button in the top bar that says whose chats the tab
// lists.
func (ctl *Controller) PhoneFilterItem(p kit.Palette) kit.PhoneTopBarUtilityItem {
	d := ctl.pen(p)
	return kit.PhoneTopBarUtilityItem{
		Key: "sidebar-project-filter", Icon: kit.AgentListFilterIcon, OnClick: ctl.toggleProjectFilter,
		Label:  func() string { label, _ := ctl.filterLabel(d.tx); return label },
		Active: func() bool { _, on := ctl.filterLabel(d.tx); return on },
		Attach: func(btn ui.Element) { d.projectFilter(btn, btn) },
	}
}

// RenderPhoneFilterScope names what the filter leaves, beside the title, and ends
// the filter when pressed. Without a filter it draws nothing.
func (ctl *Controller) RenderPhoneFilterScope(p kit.Palette) { ctl.pen(p).scopeChip() }

package sidebar

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// foundAt is the place of the chat that the keys are on among n that a search
// found.
func (ctl *Controller) foundAt(n int) int {
	if at := ctl.search.SearchHighlightIdx; at >= 0 && at < n {
		return at
	}
	return 0
}

// found draws the chats that a search found.
func (d *pen) found() {
	ctl := d.ctl
	d.searchControls()
	chats := live.Memo(func() []agentproto.Session { return ctl.h.MatchingSessions(*ctl.searchQuery) })
	type mark struct{ query, id string }
	marked := live.Of(func() mark {
		m, all := mark{query: *ctl.searchQuery}, chats()
		if len(all) > 0 {
			m.id = all[ctl.foundAt(len(all))].ID
		}
		return m
	})
	live.Show(func() bool { return len(chats()) == 0 }, d.foundNothing, func() {
		const gap = float32(2)
		sp := rowSpec{
			prefix: "search-sess-", role: rowFound, density: d.rowDensity(false),
			found: func(sess *agentproto.Session) (owner, words string, semantic bool) {
				hit, _ := ctl.h.SessionSearchHit(*ctl.searchQuery, sess.ID)
				return ctl.h.SessionOwnerName(d.tx, *sess), hit.Subtitle, hit.Source == "semantic"
			},
		}
		list := live.Rows(func() []*agentproto.Session {
			all := chats()
			each := make([]*agentproto.Session, len(all))
			for i := range all {
				each[i] = &all[i]
			}
			return each
		}, func(sess *agentproto.Session) string { return sess.ID }, func(id string, now func() *agentproto.Session, _ ui.ListRow) {
			of := sp
			of.marked = live.Of(func() bool { return marked().id == id })
			kit.HoldSelection(ui.Column().Style(wide, s.MinWidth(0), s.PaddingBottom(gap)), func() { d.row(id, of, now) })
		}).EstimatedRowHeight(d.rowHigh(sp.density)+gap).Style(s.Grow(1), s.MinHeight(0), wide, s.PaddingBottom(kit.BoolToFloat(d.touch)*10))
		// The chat that the keys are on is in view, and the first is as the search
		// is for something else.
		ui.Watch(marked, func(now, was mark) {
			at := slices.IndexFunc(chats(), func(sess agentproto.Session) bool { return sess.ID == now.id })
			if now != was && at >= 0 {
				list.ScrollTo(at, 0)
			}
		})
		list.TrackScroll(&ctl.shelves.SidebarSearchScroll).ScrollbarAxes(false, d.touch).FocusRing(false).TabStop(false)
		d.hoverCard()
	})
}

// foundNothing offers to look further.
func (d *pen) foundNothing() {
	ctl := d.ctl
	type looks struct {
		scope              agentproto.SessionSearchScope
		by                 string
		semantic           bool // which the search could use as well
		projects, machines bool
	}
	ui.Column().Style(s.Padding(12, 10), s.Gap(8), s.Align(s.Start), stays).Children(func() {
		ui.Text(d.tx.SidebarSearchEmpty()).Style(s.FontSize(kit.FontLabel), s.TextColor(d.tones.Section))
		live.From(func() looks {
			return looks{
				scope: ctl.h.SessionSearchScope(), by: ctl.h.SessionSearchOpenedBy(),
				semantic: !ctl.h.SessionSearchSemanticEnabled() && ctl.h.SessionSearchSemanticAvailable(),
				projects: len(ctl.search.ProjectFilterIDs) > 0, machines: len(ctl.search.MachineFilterIDs) > 0,
			}
		}, func(at looks) {
			offer := func(label string, do func()) {
				ui.Button(label).Style(s.Height(24), s.Radius(6), s.Padding(0, 10), s.FontSize(kit.FontLabel)).OnClick(do)
			}
			if at.scope != agentproto.SessionSearchScopeAll {
				offer(widerScope(d.tx, at.scope), func() { ctl.h.CycleSessionSearchScope(*ctl.searchQuery, false) })
			}
			if at.by != agentproto.OpenedByAll {
				offer(d.tx.SidebarSearchByAnyone(), func() {
					for range 2 {
						if ctl.h.SessionSearchOpenedBy() != agentproto.OpenedByAll {
							ctl.h.CycleSessionSearchOpenedBy(*ctl.searchQuery)
						}
					}
				})
			}
			if at.semantic {
				offer(d.tx.SidebarSearchEnableSemantic(), func() { ctl.h.ToggleSessionSearchSemantic(*ctl.searchQuery) })
			}
			switch {
			case at.machines:
				offer(d.tx.SidebarClearFilters(), ctl.h.ClearSidebarFilters)
			case at.projects:
				offer(d.tx.SidebarShowAllProjects(), ctl.h.ClearSidebarFilters)
			}
		})
	})
}

// searchControls say where the search of the sidebar looks, and change it.
func (d *pen) searchControls() {
	high := max(24, kit.WorkspaceControlSize(24))
	ui.Row().Style(wide, s.Height(high), stays, s.Padding(0, 4), s.Gap(6)).Children(func() {
		d.searchChips(searchChips{
			query: func() string { return *d.ctl.searchQuery }, high: high - 4, radius: 6, pad: 8, size: kit.FontCaption,
			ground: d.p.Text.Alpha(.06), over: d.p.Hover, tone: d.tones.Section, quiet: d.tones.Meta,
		})
	})
}

// searchChips say where a search looks, and change it: in the sidebar and in the
// quick palette.
type searchChips struct {
	query        func() string
	high, radius float32
	pad, size    float32
	ground, over s.Color
	tone, quiet  s.Color
}

func (d *pen) searchChips(o searchChips) {
	h := d.ctl.h
	chip := func(label, tip func() string, on func() bool, press func()) ui.Element {
		return ui.ButtonBase().KeepFocus().Label(live.Of(label)).Tooltip(live.Of(tip)).AccessSelected(live.Of(on)).Style(
			s.Height(o.high), s.Radius(o.radius), s.Padding(0, o.pad), s.Gap(4), stays, s.TextColor(o.tone),
			s.Background(o.ground), kit.Hovered(s.Background(o.over)), s.Pressed(s.Background(d.p.Pressed)),
		).OnClick(press)
	}
	says := func(label func() string) func() {
		return func() { d.line(live.Of(label), o.size, kit.WeightMedium, s.Color{}) }
	}
	scope := func() string { return sessionSearchScopeLabel(d.tx, h.SessionSearchScope()) }
	chip(scope, func() string {
		tip := d.tx.SidebarSearchScopeLabel()
		if at := h.SessionSearchScope(); at != agentproto.SessionSearchScopeAll {
			tip += " · " + widerScope(d.tx, at)
		}
		return tip
	}, func() bool { return h.SessionSearchScope() != agentproto.SessionSearchScopeActive }, func() {
		h.CycleSessionSearchScope(o.query(), false)
	}).Children(says(scope))
	by := func() string { return openedByLabel(d.tx, h.SessionSearchOpenedBy()) }
	chip(by, d.tx.SidebarSearchOpenedBy, func() bool { return h.SessionSearchOpenedBy() != agentproto.OpenedByAll }, func() {
		h.CycleSessionSearchOpenedBy(o.query())
	}).Children(says(by))

	// Whether it also looks for what words mean.
	works, accent := live.Of(func() bool { return h.SessionSearchSemanticEnabled() && h.SessionSearchSemanticAvailable() }), d.p.Accent
	chip(d.tx.SidebarSearchSemanticTag, func() string {
		switch {
		case !h.SessionSearchSemanticEnabled():
			return d.tx.SidebarSearchSemanticOff()
		case !h.SessionSearchSemanticAvailable():
			return d.tx.SidebarSearchSemanticUnavailable()
		}
		return d.tx.SidebarSearchSemanticOn()
	}, h.SessionSearchSemanticEnabled, func() { h.ToggleSessionSearchSemantic(o.query()) }).Style(
		s.Padding(0, o.pad-1), s.TextColor(o.quiet), kit.Holds(works, s.TextColor(accent)),
		s.When(works, s.Background(accent.Alpha(.12)), kit.Hovered(s.Background(accent.Alpha(.18))), s.Pressed(s.Background(accent.Alpha(.22)))),
	).Children(func() {
		kit.AgentSparkIcon.StandardView(s.Color{}).Style(stays)
		d.line(d.tx.SidebarSearchSemanticTag(), o.size, kit.WeightMedium, s.Color{})
	})

	notice := live.Of(func() string { return sessionSearchNoticeText(d.tx, h.SessionSearchNotice()) })
	live.Show(func() bool { return notice() != "" }, func() {
		d.line(notice, kit.FontCaption, kit.WeightRegular, o.quiet).Style(takes)
	})
	// After the notice, which stays put when the search starts.
	live.Show(func() bool { return strings.TrimSpace(o.query()) != "" && h.SessionSearchBusy() }, func() {
		kit.RenderPixelOrbitSpinner(12, d.t.Dark, d.p, d.still)
	})
}

// widerScope offers the next wider scope of a search.
func widerScope(tx locales.Messages, scope agentproto.SessionSearchScope) string {
	if scope == agentproto.SessionSearchScopeUnarchived {
		return tx.SidebarSearchIncludeArchived()
	}
	return tx.SidebarSearchIncludeUnarchived()
}

func openedByLabel(tx locales.Messages, by string) string {
	switch by {
	case agentproto.OpenedByUser:
		return tx.SidebarSearchByMe()
	case agentproto.OpenedByAgents:
		return tx.SidebarSearchByAgents()
	default:
		return tx.SidebarSearchByAnyone()
	}
}

func sessionSearchScopeLabel(tx locales.Messages, scope agentproto.SessionSearchScope) string {
	switch scope {
	case agentproto.SessionSearchScopeUnarchived:
		return tx.SidebarSearchScopeUnarchived()
	case agentproto.SessionSearchScopeAll:
		return tx.SidebarSearchScopeAll()
	default:
		return tx.SidebarSearchScopeActive()
	}
}

func sessionSearchNoticeText(tx locales.Messages, notice string) string {
	switch notice {
	case "semantic_cooldown":
		return tx.SidebarSearchNoticeCooldown()
	case "semantic_failed":
		return tx.SidebarSearchNoticeFailed()
	case "semantic_unavailable":
		return tx.SidebarSearchSemanticUnavailable()
	case "search_failed":
		return tx.SidebarSearchFailed()
	default:
		return ""
	}
}

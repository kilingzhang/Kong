package bots

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// The roster is the user's contact list of Bots: the main Bot and the pinned
// ones as tiles on top, the others as rows under them. The Mac shows it in the
// sidebar, the phone in its Bots tab.

// rosterState is what the user does in the list.
type rosterState struct {
	query      string
	scroll     ui.ScrollState
	showHidden bool
}

// roster is what the list is drawn with.
type roster struct {
	ctl   *Controller
	p     kit.Palette
	tx    locales.Messages
	tones kit.AgentSidebarTones
	size  rosterSize
	phone bool
	glass bool
}

// rosterSize is how large the list is drawn.
type rosterSize struct {
	tile, tilePicture, tileName     float32
	row, rowPicture, rowPad, rowGap float32
	name, line, time                float32
}

var (
	macRoster   = rosterSize{tile: 80, tilePicture: 60, tileName: kit.FontLabel, row: 58, rowPicture: 42, rowPad: 9, rowGap: 11, name: kit.FontReading, line: kit.FontBody, time: kit.FontLabel}
	phoneRoster = rosterSize{tile: 104, tilePicture: 74, tileName: kit.FontReading, row: 72, rowPicture: 50, rowPad: 10, rowGap: 13, name: kit.FontHeading, line: kit.FontReading, time: kit.FontBody}
)

func (ctl *Controller) newRoster(p kit.Palette) *roster {
	r := &roster{ctl: ctl, p: p, tx: ctl.host.Tx(), tones: kit.AgentSidebarTextTones(kit.Theme(), p), size: macRoster, glass: ctl.host.Material() == 0}
	if kit.IsPhoneWorkspace() {
		r.phone, r.size = true, phoneRoster
	}
	return r
}

// shown is the chat next to the list, "" while that is a Bot to be.
func (r *roster) shown() string { return r.ctl.host.ShownChat() }

// bots are all the user has.
func (r *roster) bots() []agentchat.BotEntry { return r.ctl.host.Bots().All() }

// RenderSidebar draws the Bots side of the sidebar, down to the footer.
func (ctl *Controller) RenderSidebar(p kit.Palette) {
	r := ctl.newRoster(p)
	r.renderHead()
	ui.ScrollView().Key("bots-roster").TrackScroll(&ctl.roster.scroll).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Label(r.tx.BotsTitle()).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(2, 0, 10, 0), s.Gap(2)).Children(r.renderList)
	})
}

// RenderPhoneHome draws the phone's Bots tab.
func (ctl *Controller) RenderPhoneHome(p kit.Palette) {
	r := ctl.newRoster(p)
	some := func() bool { return ctl.host.Bots().AnyLoaded() && len(r.bots()) > 0 }
	live.Sync(func() {
		if some() {
			ctl.host.AskForAlerts()
		}
	})
	live.Show(func() bool { return some() && len(r.bots()) > searchFrom }, r.renderSearch)
	ui.Column().Key("phone-bots").Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
		r.renderList()
		live.Show(func() bool { return len(r.bots()) > 0 && !r.searching() }, r.renderAppsRow)
	})
}

// renderAppsRow opens Connect apps from the end of the phone's list. The Mac
// has RenderAppsButton for it.
func (r *roster) renderAppsRow() {
	line := live.Of(func() string {
		if have := r.ctl.appNames(); len(have) > 0 {
			return strings.Join(have, r.tx.ListSeparator())
		}
		return r.tx.BotsAppsHint()
	})
	row := ui.ButtonBase().Key("bots-apps-row").Style(r.rowStyle()).Label(r.tx.BotsApps()).Description(line)
	r.paint(row, false)
	row.Children(func() {
		side := r.size.rowPicture
		ui.Box().Style(s.Width(side), s.Height(side), s.Radius(side*.3), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(r.p.Text.Alpha(.055))).Children(func() {
			kit.AppsIcon.DrawView(20, r.p.Muted, 0, true)
		})
		live.From(line, func(line string) { r.renderRowText(rowText{name: r.tx.BotsApps(), nameTone: r.p.Text, line: line}) })
		kit.WSChevronRightIcon.DrawView(12, r.p.Muted.Alpha(.7), 0, true).Style(s.NoShrink(true))
	})
	press(row, r.ctl.OpenApps)
}

// waiting keeps the Bots that have something new or need the user. Those that
// need the user come first. A hidden Bot stays under Hidden.
func waiting(list []agentchat.BotEntry) []agentchat.BotEntry {
	var needs, unread []agentchat.BotEntry
	for _, e := range list {
		switch {
		case e.Offline || e.Hidden:
		case e.NeedsUser():
			needs = append(needs, e)
		case e.UnreadCount > 0:
			unread = append(unread, e)
		}
	}
	return append(needs, unread...)
}

// Waiting counts the Bots with something new and those that need the user.
func (ctl *Controller) Waiting() (bots, attention int) {
	list := waiting(ctl.host.Bots().All())
	for _, e := range list {
		if e.NeedsUser() {
			attention++
		}
	}
	return len(list), attention
}

// RenderWaiting lists the Bots with something new in the phone's Pulse tab.
func (ctl *Controller) RenderWaiting(p kit.Palette) {
	r := ctl.newRoster(p)
	r.rows(func() []agentchat.BotEntry { return waiting(r.bots()) }, false)
}

// searchFrom is the number of Bots the phone lists without a search field.
const searchFrom = 8

// renderHead has the search field and New Bot.
func (r *roster) renderHead() {
	ui.Row().Key("bots-roster-head").Style(s.Width(s.Fill), s.Padding(0, 0, 4, 0), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		r.renderSearch()
		side := kit.WorkspaceControlSize(30)
		add := ui.ButtonBase().Key("bots-new").Style(s.Width(side), s.Height(side), s.Radius(9), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Label(r.tx.BotsNewBot()).Tooltip(r.tx.BotsNewBot())
		lights(fills(add, kit.SidebarRowHover(kit.Theme(), r.p, r.glass), r.p.Pressed), r.tones.TitleRecede, r.p.Text)
		kit.ApplyHoverColorTransition(add)
		kit.ApplyTouchPressScale(add, .92, false)
		add.Children(func() { kit.NewTabIcon.DrawView(14, s.Color{}, 0, true) })
		add.OnClick(func() {
			kit.PlayTouchHapticSelection()
			r.ctl.MeetNew()
		})
	})
}

func (r *roster) searching() bool { return strings.TrimSpace(r.ctl.roster.query) != "" }

func (r *roster) renderSearch() {
	st, h, font := &r.ctl.roster, kit.WorkspaceControlSize(30), kit.FontBody
	if r.phone {
		h, font = 42, kit.FontHeading
	}
	box := ui.Row().Key("bots-search").Style(s.Grow(1), s.MinWidth(0), s.Height(h), s.Radius(min(h/2, 9)), s.Padding(0, 9), s.Gap(7), s.Align(s.Center),
		s.BorderWidth(1), s.BorderColor(r.p.Border.Alpha(.55)), s.Background(r.p.Text.Alpha(.045)), s.Hover(s.Background(r.p.Text.Alpha(.075))))
	if r.phone {
		box.Style(s.Radius(h/2), s.Padding(0, 14), s.Margin(0, 0, 8, 0))
	}
	box.Style(kit.Holds(box.FocusWithin, s.Background(r.p.SurfaceRaised), s.BorderColor(r.p.Accent.Alpha(.55))))
	kit.ApplyHoverColorTransition(box)
	box.Children(func() {
		kit.AgentSearchIcon.DrawView(font, r.tones.Meta, 0, true).Style(s.NoShrink(true))
		query := live.Field(func() *string { return &st.query })
		in := ui.TextInputBase(query).Placeholder(r.tx.SidebarSearchPlaceholder())
		in.Key("bots-search-in").Style(s.Grow(1), s.Height(s.Fill), s.MinWidth(0), s.FontSize(font), s.TextColor(r.p.Text), s.PlaceholderColor(r.tones.Meta)).Label(r.tx.BotsSearch())
		in.OnTextKey(func(k ui.TextKey) bool {
			if k.Key == ui.KeyEscape && st.query != "" {
				st.query = ""
				return true
			}
			if k.Key == ui.KeyEnter && k.Mods == 0 {
				if found := r.found(); len(found) > 0 {
					st.query = ""
					r.ctl.host.OpenSession(found[0].ChatSessionID)
				}
				return true
			}
			return false
		})
		ui.Show(func() bool { return query.Get() != "" }, func() {
			clean := ui.ButtonBase().Key("bots-search-clear").TabStop(false).Style(s.Width(h-10), s.Height(h-10), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Label(r.tx.BotsSearchClear())
			lights(clean, r.tones.Meta, r.p.Text).Children(func() { kit.CloseIcon.DrawView(10, s.Color{}, 0, true) })
			clean.OnClick(func() { st.query = "" })
		})
	})
}

// found keeps the Bots the search field asks for.
func (r *roster) found() []agentchat.BotEntry {
	list, words := r.bots(), strings.Fields(strings.ToLower(r.ctl.roster.query))
	if len(words) == 0 {
		return list
	}
	return slices.DeleteFunc(slices.Clone(list), func(e agentchat.BotEntry) bool {
		text := strings.ToLower(strings.Join([]string{e.Name, e.Label, e.HostLabel, e.LatestText}, " "))
		return slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(text, w) })
	})
}

// renderList draws the tiles and the rows. Until a computer has answered it
// stays empty, so a new user's first Bot never flashes while connecting.
func (r *roster) renderList() {
	b := r.ctl.host.Bots()
	live.Show(b.AnyLoaded, func() { live.Show(r.searching, r.renderFound, r.renderAll) })
}

// renderFound lists the Bots the search field asks for.
func (r *roster) renderFound() {
	r.rows(r.found, true)
	live.Show(func() bool { return len(r.found()) == 0 }, func() {
		ui.Text(r.tx.BotsSearchEmpty()).Style(s.FontSize(r.size.line), s.TextColor(r.tones.Meta), s.TextAlign(s.Center), s.Width(s.Fill), s.Padding(24, 12))
	})
}

func (r *roster) renderAll() {
	b := r.ctl.host.Bots()
	all := live.Memo(b.Roster)
	tiles := func() []agentchat.BotEntry { return all().Tiles() }
	ui.Row().Key("bots-tiles").Style(s.Width(s.Fill), s.Wrap(true), s.Justify(s.Center), s.Gap(2), s.Padding(8, 0, 10, 0)).Children(func() {
		live.Show(func() bool {
			_, hasMain := b.Primary()
			return !hasMain
		}, r.renderMeetTile)
		live.Each(tiles, pageKey, func(_ string, now func() agentchat.BotEntry) { r.renderTile(now, tiles) })
	})
	r.rows(func() []agentchat.BotEntry { return all().Rows() }, true)
	names := func() []string {
		var names []string
		for _, sec := range all().Sections {
			names = append(names, sec.Name)
		}
		return names
	}
	live.Each(names, func(name string) string { return name }, func(name string, _ func() string) {
		r.renderSection(name)
		r.rows(func() []agentchat.BotEntry {
			for _, sec := range all().Sections {
				if sec.Name == name {
					return sec.Bots
				}
			}
			return nil
		}, true)
	})
	hidden := func() []agentchat.BotEntry { return all().Hidden }
	live.Show(func() bool { return len(hidden()) > 0 }, func() { r.renderHidden(hidden) })
}

// rows lists Bots below each other. Where the order is the user's, they can be
// dragged into another.
func (r *roster) rows(list func() []agentchat.BotEntry, ordered bool) {
	group := list
	if !ordered {
		group = nil
	}
	live.Each(list, pageKey, func(_ string, now func() agentchat.BotEntry) { r.renderRow(now, group) })
}

func (r *roster) renderSection(name string) {
	row := ui.ButtonBase().Key("bots-section-"+strings.ToLower(name)).Style(s.Width(s.Fill), s.Height(kit.WorkspaceControlSize(26)), s.Margin(8, 0, 0, 0), s.Radius(7), s.Padding(0, r.size.rowPad),
		s.Align(s.Center), s.NoShrink(true), s.MinWidth(0)).Label(name)
	lights(row, r.tones.Section, r.p.Text)
	over := ui.NewSignal(false)
	row.Children(func() {
		ui.Text(name).Style(s.FontSize(r.size.time), s.FontWeight(kit.WeightStrong), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
		ui.Show(over.Get, func() {
			ui.Box().Style(s.Position(s.Absolute), s.Insets(0), s.Radius(7), s.BorderWidth(1.5), s.BorderColor(r.p.Accent.Alpha(.8))).PassThrough(true)
		})
	})
	r.ctl.host.AttachAdaptiveContextMenuLazy(r.p, row, "bots-section-menu-"+name, name, func() []kit.ActionSheetItem {
		return r.ctl.sectionMenuItems(r.tx, name)
	})
	row.OnDragOver(func(_ botDrag, on bool) { over.Set(on) })
	row.OnDrop(func(drag botDrag, _ ui.Point) {
		if e, ok := r.ctl.host.Bots().Find(drag.serverID, drag.botID); ok && !e.Primary {
			r.ctl.arrange(r.tx, r.ctl.host.Bots().Roster().MoveToSection(e, name))
		}
	})
}

// renderHidden opens and closes the hidden Bots at the end of the list.
func (r *roster) renderHidden(hidden func() []agentchat.BotEntry) {
	st := &r.ctl.roster
	open := live.Of(func() bool { return st.showHidden })
	row := ui.ButtonBase().Key("bots-hidden").Style(s.Width(s.Fill), s.Height(kit.WorkspaceControlSize(28)), s.Margin(8, 0, 0, 0), s.Radius(8), s.Padding(0, r.size.rowPad), s.Gap(4),
		s.Align(s.Center), s.NoShrink(true), s.Pressed(s.Background(r.p.Pressed))).Label(r.tx.BotsHidden()).Expanded(open)
	lights(row, r.tones.Section, r.p.Text)
	row.Children(func() {
		ui.Text(r.tx.BotsHidden()).Style(s.FontSize(r.size.time), s.FontWeight(kit.WeightStrong), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
		live.Show(func() bool {
			return !st.showHidden && slices.ContainsFunc(hidden(), func(e agentchat.BotEntry) bool { return !e.Offline && e.NeedsUser() })
		}, func() { r.renderDot(r.tx.BotsStateNeedsYou()) })
		kit.RenderFoldChevron(16, .78, open, r.tones.Meta)
	})
	press(row, func() { st.showHidden = !st.showHidden })
	live.Show(open, func() { r.rows(hidden, false) })
}

// RenderAppsButton opens Connect apps from the end of the sidebar.
func (ctl *Controller) RenderAppsButton(p kit.Palette, height float32) {
	tx := ctl.host.Tx()
	btn := ui.ButtonBase().Key("bots-apps").Style(s.Height(height), s.Radius(8), s.Padding(0, 9), s.Gap(8)).Label(tx.BotsApps()).Tooltip(live.Of(func() string {
		if key := ctl.host.ShortcutDisplayFor("bots.apps"); key != "" {
			return tx.BotsApps() + "  " + key
		}
		return tx.BotsApps()
	}))
	lights(fills(btn, p.Hover, p.Pressed), kit.AgentSidebarTextTones(kit.Theme(), p).TitleRecede, p.Text)
	kit.ApplyHoverColorTransition(btn)
	btn.Children(func() {
		kit.AppsIcon.DrawView(14, s.Color{}, 0, true).Style(s.NoShrink(true))
		ui.Text(tx.BotsAppsShort()).Style(s.FontSize(kit.FontBody), s.SingleLine(true))
	})
	btn.OnClick(func() {
		kit.PlayTouchHapticSelection()
		ctl.OpenApps()
	})
}

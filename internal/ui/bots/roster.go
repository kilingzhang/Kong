package bots

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// The roster is the user's contact list of Bots: the main Bot and the pinned
// ones as tiles on top, the others as rows under them. The Mac shows it in the
// sidebar, the phone in its Bots tab.

// rosterState is what the user does in the list.
type rosterState struct {
	query      string
	search     ui.Handle
	scroll     ui.ScrollState
	showHidden bool
}

// roster draws the list once.
type roster struct {
	ctl   *Controller
	p     kit.Palette
	tx    locales.Messages
	tones kit.AgentSidebarTones
	size  rosterSize
	phone bool
	glass bool
	// shown is the chat next to the list, "" while that is a Bot to be.
	shown string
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

func (ctl *Controller) newRoster(c *ui.Context, p kit.Palette) *roster {
	r := &roster{
		ctl: ctl, p: p, tx: ctl.host.Tx(c), tones: kit.AgentSidebarTextTones(c.Theme(), p), size: macRoster,
		glass: ctl.host.Material() == 0, shown: ctl.host.ShownChat(),
	}
	if kit.IsPhoneWorkspace(c) {
		r.phone, r.size = true, phoneRoster
	}
	return r
}

// RenderSidebar draws the Bots side of the sidebar, down to the footer.
func (ctl *Controller) RenderSidebar(c *ui.Context, p kit.Palette) {
	r := ctl.newRoster(c, p)
	r.renderHead(c)
	ui.Scroll(c.Key("bots-roster")).TrackScroll(&ctl.roster.scroll).Grow(1).FillWidth().MinHeight(0).Label(r.tx.BotsTitle()).Children(func() {
		ui.Column(c).FillWidth().Padding(2, 0, 10, 0).Gap(2).Children(func() { r.renderList(c) })
	})
}

// RenderPhoneHome draws the phone's Bots tab.
func (ctl *Controller) RenderPhoneHome(c *ui.Context, p kit.Palette) {
	r := ctl.newRoster(c, p)
	if b := ctl.host.Bots(); b.AnyLoaded() && len(b.All()) > 0 {
		ctl.host.AskForAlerts()
		if len(b.All()) > searchFrom {
			r.renderSearch(c)
		}
	}
	ui.Column(c.Key("phone-bots")).FillWidth().Gap(2).Children(func() {
		r.renderList(c)
		if b := ctl.host.Bots(); len(b.All()) > 0 && strings.TrimSpace(ctl.roster.query) == "" {
			r.renderAppsRow(c)
		}
	})
}

// renderAppsRow opens Connect apps from the end of the phone's list. The Mac
// has RenderAppsButton for it.
func (r *roster) renderAppsRow(c *ui.Context) {
	row := ui.ButtonBase(c.Key("bots-apps-row")).Row().FillWidth().MinWidth(0).MinHeight(r.size.row).Radius(13).Padding(8, r.size.rowPad).Gap(r.size.rowGap).
		AlignItems(ui.Center).Shrink(0).Label(r.tx.BotsApps())
	r.paint(c, row, false)
	line := r.tx.BotsAppsHint()
	if have := r.ctl.appNames(); len(have) > 0 {
		line = strings.Join(have, r.tx.ListSeparator())
	}
	row.Description(line)
	row.Children(func() {
		side := r.size.rowPicture
		ui.Box(c).Size(side, side).Radius(side * .3).Center().Shrink(0).Background(r.p.Text.Alpha(.055)).Children(func() {
			kit.AppsIcon.DrawView(c, 20, r.p.Muted, 0, true)
		})
		r.renderRowText(c, rowText{name: r.tx.BotsApps(), nameTone: r.p.Text, line: line})
		kit.WSChevronRightIcon.DrawView(c, 12, r.p.Muted.Alpha(.7), 0, true).Shrink(0)
	})
	kit.BindTouchClick(c, row, func() {
		r.ctl.host.TouchHapticSelection(c)
		r.ctl.OpenApps()
	})
}

// waiting keeps the Bots that have something new or need the user. Those that
// need the user come first.
func waiting(list []agentchat.BotEntry) []agentchat.BotEntry {
	var needs, unread []agentchat.BotEntry
	for _, e := range list {
		switch {
		case e.Offline:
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
func (ctl *Controller) RenderWaiting(c *ui.Context, p kit.Palette) {
	r := ctl.newRoster(c, p)
	for _, e := range waiting(ctl.host.Bots().All()) {
		r.renderRow(c, e, nil)
	}
}

// searchFrom is the number of Bots the phone lists without a search field.
const searchFrom = 8

// renderHead has the search field and New Bot.
func (r *roster) renderHead(c *ui.Context) {
	ui.Row(c.Key("bots-roster-head")).FillWidth().Padding(0, 0, 4, 0).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
		r.renderSearch(c)
		side := r.ctl.host.TouchControlSize(c, 30)
		add := ui.ButtonBase(c.Key("bots-new")).Size(side, side).Radius(9).Center().Shrink(0).Label(r.tx.BotsNewBot()).Tooltip(r.tx.BotsNewBot())
		tone := r.tones.TitleRecede
		if add.Pressed() {
			add.Background(r.p.Pressed)
			tone = r.p.Text
		} else if kit.TouchHover(c, add) {
			add.Background(kit.SidebarRowHover(c.Theme(), r.p, r.glass))
			tone = r.p.Text
		}
		kit.ApplyHoverColorTransition(c, add)
		kit.ApplyTouchPressScale(c, add, .92, kit.MotionDisabled(r.ctl.host.Motion(), c))
		add.Children(func() { kit.NewTabIcon.DrawView(c, 14, tone, 0, true) })
		add.OnClick(func() {
			r.ctl.host.TouchHapticSelection(c)
			r.ctl.MeetNew()
		})
	})
}

func (r *roster) renderSearch(c *ui.Context) {
	st, h, font := &r.ctl.roster, r.ctl.host.TouchControlSize(c, 30), kit.FontBody
	if r.phone {
		h, font = 42, kit.FontHeading
	}
	focused := st.search.Focused(c)
	box := ui.Row(c.Key("bots-search")).Grow(1).MinWidth(0).Height(h).Radius(min(h/2, 9)).Padding(0, 9).Gap(7).AlignItems(ui.Center)
	if r.phone {
		box.Radius(h/2).Padding(0, 14).Margin(0, 0, 8, 0)
	}
	switch {
	case focused:
		box.Background(r.p.SurfaceRaised).Border(1, r.p.Accent.Alpha(.55))
	case box.Hovered():
		box.Background(r.p.Text.Alpha(.075)).Border(1, r.p.Border.Alpha(.55))
	default:
		box.Background(r.p.Text.Alpha(.045)).Border(1, r.p.Border.Alpha(.55))
	}
	kit.ApplyHoverColorTransition(c, box)
	box.Children(func() {
		kit.AgentSearchIcon.DrawView(c, font, r.tones.Meta, 0, true).Shrink(0)
		in := ui.TextInputBase(c.Key("bots-search-in"), &st.query).Bind(&st.search).Grow(1).FillHeight().MinWidth(0).FontSize(font).
			TextColor(r.p.Text).PlaceholderColor(r.tones.Meta).Placeholder(r.tx.SidebarSearchPlaceholder()).Label(r.tx.BotsSearch())
		in.OnTextKey(func(k ui.TextKey) bool {
			if k.Key == ui.KeyEscape && st.query != "" {
				st.query = ""
				return true
			}
			if k.Key == ui.KeyEnter && k.Mods == 0 {
				if found := r.found(r.ctl.host.Bots().All()); len(found) > 0 {
					st.query = ""
					r.ctl.host.OpenSession(found[0].ChatSessionID)
				}
				return true
			}
			return false
		})
		if st.query != "" {
			clean := ui.ButtonBase(c.Key("bots-search-clear")).Size(h-10, h-10).Radius(6).Center().Shrink(0).TabStop(false).Label(r.tx.BotsSearchClear())
			tone := r.tones.Meta
			if kit.TouchHover(c, clean) {
				tone = r.p.Text
			}
			clean.Children(func() { kit.CloseIcon.DrawView(c, 10, tone, 0, true) })
			clean.OnClick(func() { st.query = "" })
		}
	})
}

// found keeps the Bots the search field asks for.
func (r *roster) found(list []agentchat.BotEntry) []agentchat.BotEntry {
	words := strings.Fields(strings.ToLower(r.ctl.roster.query))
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
func (r *roster) renderList(c *ui.Context) {
	b := r.ctl.host.Bots()
	if !b.AnyLoaded() {
		return
	}
	list := b.Roster()
	searching := strings.TrimSpace(r.ctl.roster.query) != ""
	if searching {
		found := r.found(b.All())
		for _, e := range found {
			r.renderRow(c, e, found)
		}
		if len(found) == 0 {
			ui.Text(c, r.tx.BotsSearchEmpty()).FontSize(r.size.line).TextColor(r.tones.Meta).TextAlign(ui.Center).FillWidth().Padding(24, 12)
		}
		return
	}
	tiles, rows := list.Tiles(), list.Rows()
	_, hasMain := b.Primary()
	ui.Row(c.Key("bots-tiles")).FillWidth().Wrap().Justify(ui.Center).Gap(2).Padding(8, 0, 10, 0).Children(func() {
		if !hasMain {
			r.renderMeetTile(c)
		}
		for _, e := range tiles {
			r.renderTile(c, e, tiles)
		}
	})
	if m := r.ctl.meet; m != nil && !m.main {
		r.renderMeetRow(c, m)
	}
	for _, e := range rows {
		r.renderRow(c, e, rows)
	}
	for _, sec := range list.Sections {
		r.renderSection(c, sec.Name)
		for _, e := range sec.Bots {
			r.renderRow(c, e, sec.Bots)
		}
	}
	if len(list.Hidden) > 0 {
		r.renderHidden(c, list.Hidden)
	}
}

func (r *roster) renderSection(c *ui.Context, name string) {
	h := r.ctl.host.TouchControlSize(c, 26)
	row := ui.ButtonBase(c.Key("bots-section-"+strings.ToLower(name))).FillWidth().Height(h).Margin(8, 0, 0, 0).Radius(7).Padding(0, r.size.rowPad).
		AlignItems(ui.Center).Shrink(0).MinWidth(0).Label(name)
	tone := r.tones.Section
	if kit.TouchHover(c, row) {
		tone = r.p.Text
	}
	row.Children(func() {
		ui.Text(c, name).FontSize(r.size.time).FontWeight(kit.WeightStrong).TextColor(tone).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
	})
	r.ctl.host.AttachAdaptiveContextMenuLazy(c, r.p, row, "bots-section-menu-"+name, name, func() []kit.ActionSheetItem {
		return r.ctl.sectionMenuItems(r.tx, name)
	})
	if drag, dropped, over := botDragOn(row); dropped {
		if e, ok := r.ctl.host.Bots().Find(drag.serverID, drag.botID); ok && !e.Primary {
			r.ctl.arrange(r.tx, r.ctl.host.Bots().Roster().MoveToSection(e, name))
		}
	} else if over {
		row.DrawOver(func(pt *ui.Painter, box ui.Rect) { pt.Stroke(box, r.p.Accent.Alpha(.8), 7, 1.5) })
	}
}

// renderHidden opens and closes the hidden Bots at the end of the list.
func (r *roster) renderHidden(c *ui.Context, hidden []agentchat.BotEntry) {
	st := &r.ctl.roster
	row := ui.ButtonBase(c.Key("bots-hidden")).FillWidth().Height(r.ctl.host.TouchControlSize(c, 28)).Margin(8, 0, 0, 0).Radius(8).Padding(0, r.size.rowPad).Gap(4).
		AlignItems(ui.Center).Shrink(0).Label(r.tx.BotsHidden()).Expanded(st.showHidden)
	tone := r.tones.Section
	if row.Pressed() {
		row.Background(r.p.Pressed)
		tone = r.p.Text
	} else if kit.TouchHover(c, row) {
		tone = r.p.Text
	}
	waits := slices.ContainsFunc(hidden, func(e agentchat.BotEntry) bool { return !e.Offline && e.NeedsUser() })
	row.Children(func() {
		ui.Text(c, r.tx.BotsHidden()).FontSize(r.size.time).FontWeight(kit.WeightStrong).TextColor(tone).SingleLine().Grow(1).MinWidth(0)
		if waits && !st.showHidden {
			r.renderDot(c, r.tx.BotsStateNeedsYou())
		}
		angle := float32(0)
		if st.showHidden {
			angle = 90
		}
		kit.RenderDisclosureChevron(c, 16, .78, angle, r.tones.Meta)
	})
	kit.BindTouchClick(c, row, func() {
		r.ctl.host.TouchHapticSelection(c)
		st.showHidden = !st.showHidden
	})
	if st.showHidden {
		for _, e := range hidden {
			r.renderRow(c, e, nil)
		}
	}
}

// appsNameMinWidth is the narrowest sidebar whose footer has room for the name
// of the Apps button next to the icons.
const appsNameMinWidth = 236

// RenderAppsButton opens Connect apps from the footer of a sidebar of this
// width. A narrow one shows the icon alone.
func (ctl *Controller) RenderAppsButton(c *ui.Context, p kit.Palette, height, sidebarWidth float32) {
	tx := ctl.host.Tx(c)
	tones := kit.AgentSidebarTextTones(c.Theme(), p)
	named := sidebarWidth >= appsNameMinWidth
	btn := ui.ButtonBase(c.Key("bots-apps")).Height(height).Radius(8).Label(tx.BotsApps())
	if named {
		btn.Padding(0, 9).Gap(8)
	} else {
		btn.Width(height).MinWidth(0).Shrink(1)
	}
	tip := tx.BotsApps()
	if key := ctl.host.ShortcutDisplayFor("bots.apps"); key != "" {
		tip += "  " + key
	}
	btn.Tooltip(tip)
	tone := tones.TitleRecede
	if btn.Pressed() {
		btn.Background(p.Pressed)
		tone = p.Text
	} else if kit.TouchHover(c, btn) {
		btn.Background(p.Hover)
		tone = p.Text
	}
	kit.ApplyHoverColorTransition(c, btn)
	btn.Children(func() {
		kit.AppsIcon.DrawView(c, 14, tone, 0, true).Shrink(0)
		if named {
			ui.Text(c, tx.BotsAppsShort()).FontSize(kit.FontBody).TextColor(tone).SingleLine()
		}
	})
	btn.OnClick(func() {
		ctl.host.TouchHapticSelection(c)
		ctl.OpenApps()
	})
}

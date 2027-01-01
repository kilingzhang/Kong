package bots

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// paint gives a tile or a row its resting, hovered, pressed, and chosen look.
func (r *roster) paint(el ui.Element, chosen bool) {
	if chosen && !r.phone {
		kit.PaintSidebarSelection(kit.Theme(), r.p, r.glass, el)
	} else {
		fills(el, kit.SidebarRowHover(kit.Theme(), r.p, r.glass), r.p.Pressed)
	}
	if !chosen {
		kit.ApplyHoverColorTransition(el)
	}
	kit.ApplyTouchPressScale(el, .98, false)
}

func (r *roster) tileStyle() s.Attr {
	return s.Of(s.Direction(s.Vertical), s.Width(r.size.tile), s.Radius(14), s.Padding(8, 2, 7, 2), s.Gap(7), s.Align(s.Center), s.NoShrink(true))
}

func (r *roster) rowStyle() s.Attr {
	return s.Of(s.Width(s.Fill), s.MinWidth(0), s.MinHeight(r.size.row), s.Radius(13), s.Padding(8, r.size.rowPad), s.Gap(r.size.rowGap), s.Align(s.Center), s.NoShrink(true))
}

// tooltip is what the row itself does not say, if there is anything.
func (r *roster) tooltip(e agentchat.BotEntry) string {
	var lines []string
	if e.Label != "" {
		lines = append(lines, e.Label)
	}
	if e.HostLabel != "" {
		lines = append(lines, r.tx.BotsHostTooltipLine(e.HostLabel))
	}
	return strings.Join(lines, "\n")
}

// spoken is what a screen reader says after a Bot's name.
func (r *roster) spoken(e agentchat.BotEntry) string {
	var parts []string
	if e.Primary {
		parts = append(parts, r.tx.BotsMainRole())
	}
	if !e.Offline && e.NeedsUser() {
		parts = append(parts, r.tx.BotsStateNeedsYou())
	}
	if !e.Offline && e.UnreadCount > 0 {
		parts = append(parts, r.tx.BotsUnreadCount(e.UnreadCount))
	}
	if line := r.ctl.statusLine(r.tx, e); line != "" && !slices.Contains(parts, line) {
		parts = append(parts, line)
	}
	return strings.Join(parts, r.tx.ListSeparator())
}

// entry makes el the way into a Bot's chat, with its look and its menu.
func (r *roster) entry(el ui.Element, now func() agentchat.BotEntry) {
	e := live.Read(now)
	chosen := live.Read(func() bool { return r.shown() == now().ChatSessionID })
	r.paint(el, chosen)
	el.Label(e.Name).Description(live.Of(func() string { return r.spoken(now()) })).AccessSelected(chosen && !r.phone)
	if tip := r.tooltip(e); tip != "" && !r.phone {
		el.Tooltip(e.Name + "\n" + tip)
	}
	press(el, func() { r.ctl.host.OpenSession(e.ChatSessionID) })
	r.ctl.host.AttachAdaptiveContextMenuLazy(r.p, el, "bots-menu-"+pageKey(e), e.Name, func() []kit.ActionSheetItem {
		return r.ctl.MenuItems(r.tx, now())
	})
}

// renderTile draws the main Bot or a pinned one.
func (r *roster) renderTile(now func() agentchat.BotEntry, group func() []agentchat.BotEntry) {
	e := live.Read(now)
	tile := ui.ButtonBase().Key("bots-tile-" + pageKey(e)).Style(r.tileStyle())
	r.entry(tile, now)
	mark := r.dragged(tile, e, group, true)
	needs := !e.Offline && e.NeedsUser()
	tile.Children(func() {
		ui.Box().Style(s.Width(r.size.tilePicture), s.Height(r.size.tilePicture)).Children(func() {
			r.ctl.ShowFace(now, func(f kit.BotFace) { kit.RenderBotPicture(f, r.size.tilePicture) })
			if e.UnreadCount > 0 && !needs && !e.Offline {
				kit.RenderBadgeDot(8, 2, r.p.Accent, r.p.Pane).Key("unread").Style(s.Position(s.Absolute), s.Top(-3), s.Right(-3))
			}
		})
		r.renderTileName(e.Name, e.UnreadCount > 0 || needs)
		if needs {
			r.renderPill(r.tx.BotsStateNeedsYou())
		}
		mark()
	})
}

func (r *roster) renderTileName(name string, strong bool) {
	weight := s.Weight(kit.WeightMedium)
	if strong {
		weight = kit.WeightStrong
	}
	ui.Text(name).Style(s.FontSize(r.size.tileName), s.FontWeight(weight), s.TextColor(r.p.Text), s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(r.size.tile-6))
}

// renderPill says a word or two over the top edge of a tile.
func (r *roster) renderPill(text string) {
	size, dark := kit.Smaller(r.size.tileName), kit.IsDark()
	ink := s.RGB(255, 255, 255)
	if dark {
		ink = r.p.Canvas
	}
	ui.Row().Key("pill").IgnoreInput(true).Style(s.Position(s.Absolute), s.Top(-6), s.Left(-10), s.Right(-10), s.Justify(s.Center)).Children(func() {
		ui.Row().Style(s.Height(size+7), s.Radius((size+7)/2), s.Padding(0, 7), s.Align(s.Center), s.NoShrink(true), s.Background(kit.WaitingColor(dark))).Children(func() {
			ui.Text(text).Style(s.FontSize(size), s.FontWeight(kit.WeightStrong), s.TextColor(ink), s.SingleLine(true))
		})
	})
}

func (r *roster) renderDot(label string) {
	kit.RenderStatusDot(8, r.p.Accent).Key("dot").Label(label)
}

// renderRow draws a Bot like a chat in a messenger: its picture, its name and
// the time, and the last thing it said. group holds the Bots listed with it,
// nil where the order is not the user's.
func (r *roster) renderRow(now func() agentchat.BotEntry, group func() []agentchat.BotEntry) {
	c, e := ui.Current(), live.Read(now)
	row := ui.ButtonBase().Key("bots-row-" + pageKey(e)).Style(r.rowStyle())
	r.entry(row, now)
	mark := r.dragged(row, e, group, false)
	row.Children(func() {
		r.ctl.ShowFace(now, func(f kit.BotFace) { kit.RenderBotPicture(f, r.size.rowPicture) })
		live.From(func() rowText {
			e := now()
			t := rowText{
				name: e.Name, nameTone: r.p.Text, host: e.HostLabel, time: kit.ChatListTime(r.tx, e.LatestAtMs, c.Now()),
				line: r.ctl.statusLine(r.tx, e), needs: !e.Offline && e.NeedsUser(), unread: !e.Offline && e.UnreadCount > 0,
			}
			if e.Offline {
				t.nameTone, t.host = r.p.Muted, "" // the line below names the computer
			}
			return t
		}, r.renderRowText)
		mark()
	})
}

// rowText is what a row says beside the picture.
type rowText struct {
	name, host, time, line string
	nameTone               s.Color
	needs, unread          bool
}

func (r *roster) renderRowText(t rowText) {
	ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1), s.Justify(s.Center)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Text(t.name).Style(s.FontSize(r.size.name), s.FontWeight(kit.WeightStrong), s.TextColor(t.nameTone), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
			if t.host != "" {
				// The name of the Bot keeps its room as long as it can.
				ui.Text(t.host).Style(s.FontSize(r.size.time), s.TextColor(r.p.Tertiary), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1000), s.MinWidth(0))
			}
			ui.Spacer()
			if t.time != "" {
				ui.Text(t.time).Style(s.FontSize(r.size.time), s.FontFeatures("tnum"), s.TextColor(r.p.Tertiary), s.SingleLine(true), s.NoShrink(true))
			}
		})
		if t.line == "" && !t.unread {
			return
		}
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(8), s.Align(s.Center)).Children(func() {
			tone, weight := r.p.Muted, s.Weight(kit.WeightRegular)
			switch {
			case t.needs:
				tone, weight = kit.WaitingColor(kit.IsDark()), kit.WeightMedium
			case t.unread:
				tone, weight = r.p.Text, kit.WeightMedium
			}
			ui.Text(t.line).Style(s.FontSize(r.size.line), s.FontWeight(weight), s.TextColor(tone), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
			if t.unread {
				r.renderDot(r.tx.OverviewUnread())
			}
		})
	})
}

// botDrag is a Bot being dragged in the list.
type botDrag struct{ serverID, botID string }

// dragged lets the user drag Bots into another order, among the tiles, or into a
// section. The main Bot stays first. across says that the group lies side by
// side. What it returns makes the line that shows where a Bot over el lands, for
// among el's children.
func (r *roster) dragged(el ui.Element, e agentchat.BotEntry, group func() []agentchat.BotEntry, across bool) (mark func()) {
	if r.phone || kit.UsesTouchControls() || group == nil {
		return func() {}
	}
	self := botDrag{e.ServerID, e.ID}
	if !e.Primary && !e.Offline {
		away := ui.NewSignal(false)
		el.Drag(self).OnDragging(away.Set).Style(s.When(away.Get, s.Opacity(.4)))
	}
	// A Bot moved down its own list lands after the one it is dropped on. One
	// from another list lands before it, or after the last one.
	after := func(drag botDrag) bool {
		list := group()
		at := func(d botDrag) int {
			return slices.IndexFunc(list, func(o agentchat.BotEntry) bool { return o.ServerID == d.serverID && o.ID == d.botID })
		}
		from, to := at(drag), at(self)
		return e.Primary || (from >= 0 && from < to) || (from < 0 && to == len(list)-1)
	}
	over := ui.NewSignal(botDrag{})
	el.OnDragOver(func(drag botDrag, on bool) {
		if !on || drag == self {
			drag = botDrag{}
		}
		over.Set(drag)
	})
	el.OnDrop(func(drag botDrag, _ ui.Point) {
		if drag == self {
			return
		}
		if moved, ok := r.ctl.host.Bots().Find(drag.serverID, drag.botID); ok {
			r.ctl.arrange(r.tx, r.ctl.host.Bots().Roster().MoveNextTo(moved, e, after(drag)))
		}
	})
	return func() {
		ui.DynamicOn(over.Get, func(drag botDrag) {
			if drag == (botDrag{}) {
				return
			}
			line := ui.Box().Style(s.Position(s.Absolute), s.Radius(1), s.Background(r.p.Accent)).PassThrough(true)
			switch end := after(drag); {
			case across && end:
				line.Style(s.Right(-1), s.Top(6), s.Bottom(6), s.Width(2))
			case across:
				line.Style(s.Left(-1), s.Top(6), s.Bottom(6), s.Width(2))
			case end:
				line.Style(s.Left(4), s.Right(4), s.Bottom(0), s.Height(2))
			default:
				line.Style(s.Left(4), s.Right(4), s.Top(0), s.Height(2))
			}
		})
	}
}

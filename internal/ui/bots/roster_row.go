package bots

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

// paint gives a tile or a row its resting, hovered, pressed, and chosen look.
func (r *roster) paint(c *ui.Context, el ui.Element, chosen bool) {
	switch {
	case chosen && !r.phone:
		kit.PaintSidebarSelection(c.Theme(), r.p, r.glass, el)
	case el.Pressed():
		el.Background(r.p.Pressed)
	case kit.TouchHover(c, el):
		el.Background(kit.SidebarRowHover(c.Theme(), r.p, r.glass))
	}
	if !chosen {
		kit.ApplyHoverColorTransition(c, el)
	}
	kit.ApplyTouchPressScale(c, el, .98, kit.MotionDisabled(r.ctl.host.Motion(), c))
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

// entry makes el the way into a Bot's chat, with its menu and its dragging.
func (r *roster) entry(c *ui.Context, el ui.Element, e agentchat.BotEntry, group []agentchat.BotEntry, across bool) {
	el.Label(e.Name).Description(r.spoken(e)).AccessSelected(r.shown == e.ChatSessionID && !r.phone)
	if tip := r.tooltip(e); tip != "" && !r.phone {
		el.Tooltip(e.Name + "\n" + tip)
	}
	kit.BindTouchClick(c, el, func() {
		r.ctl.host.TouchHapticSelection(c)
		r.ctl.host.OpenSession(e.ChatSessionID)
	})
	r.ctl.host.AttachAdaptiveContextMenuLazy(c, r.p, el, "bots-menu-"+pageKey(e), e.Name, func() []kit.ActionSheetItem {
		return r.ctl.MenuItems(r.tx, e)
	})
	if !r.phone && !kit.UsesTouchControls(c) && group != nil {
		r.attachDrag(el, e, group, across)
	}
}

// renderTile draws the main Bot or a pinned one.
func (r *roster) renderTile(c *ui.Context, e agentchat.BotEntry, group []agentchat.BotEntry) {
	tile := ui.ButtonBase(c.Key("bots-tile-"+pageKey(e))).Column().Width(r.size.tile).Radius(14).Padding(8, 2, 7, 2).Gap(7).AlignItems(ui.Center).Shrink(0)
	r.paint(c, tile, r.shown == e.ChatSessionID)
	r.entry(c, tile, e, group, true)
	needs := !e.Offline && e.NeedsUser()
	tile.Children(func() {
		ui.Box(c).Size(r.size.tilePicture, r.size.tilePicture).Children(func() {
			kit.RenderBotPicture(c, r.ctl.Face(c, e), r.size.tilePicture)
			if e.UnreadCount > 0 && !needs && !e.Offline {
				kit.RenderBadgeDot(c.Key("unread"), 8, 2, r.p.Accent, r.p.Pane).Absolute().Top(-3).Right(-3)
			}
		})
		r.renderTileName(c, e.Name, e.UnreadCount > 0 || needs)
		if needs {
			r.renderPill(c, r.tx.BotsStateNeedsYou())
		}
	})
}

func (r *roster) renderTileName(c *ui.Context, name string, strong bool) {
	weight := kit.WeightMedium
	if strong {
		weight = kit.WeightStrong
	}
	ui.Text(c, name).FontSize(r.size.tileName).FontWeight(weight).TextColor(r.p.Text).SingleLine().Ellipsis("…").MaxWidth(r.size.tile - 6)
}

// renderPill says a word or two over the top edge of a tile.
func (r *roster) renderPill(c *ui.Context, text string) {
	size, dark := kit.Smaller(r.size.tileName), c.Theme().Dark
	ink := ui.RGB(255, 255, 255)
	if dark {
		ink = r.p.Canvas
	}
	ui.Row(c.Key("pill")).Absolute().IgnoreInput(true).Top(-6).Left(-10).Right(-10).Justify(ui.Center).Children(func() {
		ui.Row(c).Height(size+7).Radius((size+7)/2).Padding(0, 7).AlignItems(ui.Center).Shrink(0).Background(kit.WaitingColor(dark)).Children(func() {
			ui.Text(c, text).FontSize(size).FontWeight(kit.WeightStrong).TextColor(ink).SingleLine()
		})
	})
}

func (r *roster) renderDot(c *ui.Context, label string) {
	kit.RenderStatusDot(c.Key("dot"), 8, r.p.Accent).Label(label)
}

// renderRow draws a Bot like a chat in a messenger: its picture, its name and
// the time, and the last thing it said. group holds the Bots listed with it,
// nil where the order is not the user's.
func (r *roster) renderRow(c *ui.Context, e agentchat.BotEntry, group []agentchat.BotEntry) {
	row := ui.ButtonBase(c.Key("bots-row-"+pageKey(e))).Row().FillWidth().MinWidth(0).MinHeight(r.size.row).Radius(13).Padding(8, r.size.rowPad).Gap(r.size.rowGap).
		AlignItems(ui.Center).Shrink(0)
	r.paint(c, row, r.shown == e.ChatSessionID)
	r.entry(c, row, e, group, false)
	row.Children(func() {
		kit.RenderBotPicture(c, r.ctl.Face(c, e), r.size.rowPicture)
		name, host, needs, unread := r.p.Text, e.HostLabel, !e.Offline && e.NeedsUser(), !e.Offline && e.UnreadCount > 0
		if e.Offline {
			name, host = r.p.Muted, "" // the line below names the computer
		}
		r.renderRowText(c, rowText{
			name: e.Name, nameTone: name, host: host, time: kit.ChatListTime(r.tx, e.LatestAtMs, c.Now()),
			line: r.ctl.statusLine(r.tx, e), needs: needs, unread: unread,
		})
	})
}

// rowText is what a row says beside the picture.
type rowText struct {
	name, host, time, line string
	nameTone               ui.Color
	needs, unread          bool
}

func (r *roster) renderRowText(c *ui.Context, t rowText) {
	ui.Column(c).Grow(1).MinWidth(0).Gap(1).Justify(ui.Center).Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, t.name).FontSize(r.size.name).FontWeight(kit.WeightStrong).TextColor(t.nameTone).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			if t.host != "" {
				// The name of the Bot keeps its room as long as it can.
				ui.Text(c, t.host).FontSize(r.size.time).TextColor(r.p.Tertiary).SingleLine().Ellipsis("…").Shrink(1000).MinWidth(0)
			}
			ui.Spacer(c)
			if t.time != "" {
				ui.Text(c, t.time).FontSize(r.size.time).FontFeatures("tnum").TextColor(r.p.Tertiary).SingleLine().Shrink(0)
			}
		})
		if t.line == "" && !t.unread {
			return
		}
		ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
			tone, weight := r.p.Muted, kit.WeightRegular
			switch {
			case t.needs:
				tone, weight = kit.WaitingColor(c.Theme().Dark), kit.WeightMedium
			case t.unread:
				tone, weight = r.p.Text, kit.WeightMedium
			}
			ui.Text(c, t.line).FontSize(r.size.line).FontWeight(weight).TextColor(tone).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if t.unread {
				r.renderDot(c, r.tx.OverviewUnread())
			}
		})
	})
}

// botDrag is a Bot being dragged in the list.
type botDrag struct{ serverID, botID string }

// botDragOn reports the Bot dragged over el, or just dropped on it.
func botDragOn(el ui.Element) (drag botDrag, dropped, over bool) {
	if drag, dropped = ui.Drop[botDrag](el); dropped {
		return drag, true, false
	}
	drag, over = ui.DragOver[botDrag](el)
	return drag, false, over
}

// attachDrag lets the user drag Bots into another order, among the tiles, or
// into a section. The main Bot stays first. across says that the group lies
// side by side.
func (r *roster) attachDrag(el ui.Element, e agentchat.BotEntry, group []agentchat.BotEntry, across bool) {
	self := botDrag{e.ServerID, e.ID}
	if !e.Primary && !e.Offline {
		el.Drag(self)
		if el.Dragging() {
			el.Opacity(.4)
		}
	}
	drag, dropped, over := botDragOn(el)
	if !dropped && !over || drag == self {
		return
	}
	at := func(d botDrag) int {
		return slices.IndexFunc(group, func(o agentchat.BotEntry) bool { return o.ServerID == d.serverID && o.ID == d.botID })
	}
	// A Bot moved down its own list lands after the one it is dropped on. One
	// from another list lands before it, or after the last one.
	from, to := at(drag), at(self)
	after := e.Primary || (from >= 0 && from < to) || (from < 0 && to == len(group)-1)
	if dropped {
		if moved, ok := r.ctl.host.Bots().Find(drag.serverID, drag.botID); ok {
			r.ctl.arrange(r.tx, r.ctl.host.Bots().Roster().MoveNextTo(moved, e, after))
		}
		return
	}
	el.DrawOver(func(pt *ui.Painter, box ui.Rect) {
		line := ui.Rect{X: box.X + 4, Y: box.Y, W: max(0, box.W-8), H: 2}
		if after {
			line.Y += box.H - 2
		}
		if across {
			line = ui.Rect{X: box.X - 1, Y: box.Y + 6, W: 2, H: max(0, box.H-12)}
			if after {
				line.X += box.W
			}
		}
		pt.Fill(line, r.p.Accent, 1)
	})
}

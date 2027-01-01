package workspace

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// optionList is a list of what the panel can open: on the panel while it is empty,
// in the menu of the "+", or in the sheet that is that menu on a phone.
type optionList struct {
	*panel
	key string
	// row is the height of a line, gap what is between two, and radius and pad
	// those of its ground.
	row, gap, radius, pad float32
	// cards has lines for a finger: each on a ground of its own.
	cards bool
	menu  bool // a menu, which a pick puts away
	sheet bool
	// at is the line the arrow keys are on.
	at *int
}

// available are the options that can be picked.
func (g *panel) available() []rpLauncherOption {
	var out []rpLauncherOption
	for _, o := range g.options() {
		if o.available {
			out = append(out, o)
		}
	}
	return out
}

// renderLauncher draws the empty panel: what it can open.
func (g *panel) renderLauncher() {
	id, tx := g.blk.ID, g.tx
	l := &optionList{panel: g, key: "rp-launch-", row: 32, gap: 2, radius: 12, pad: 14, at: &g.rp.HighlightIdx}
	if g.touch {
		l.row, l.gap, l.cards = 48, 7, true
	}
	ui.ScrollView().Key("rp-empty-launcher-"+id).Style(s.Grow(1), s.Basis(0), s.MinHeight(0)).Children(func() {
		col := ui.Column().Style(s.Align(s.Center), live.Style(func() s.Attr { return s.Padding(20, 20, max(20, g.barH()*0.5), 20) }))
		if g.low() {
			// A short list hangs over the thumb.
			col.Style(s.Justify(s.End), s.MinHeight(live.Of(func() float32 { return g.host.Viewport().UsableH - g.barH() })))
		}
		col.Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(348), s.Gap(l.gap)).Children(func() {
				if g.page != nil {
					ui.Text(tx.RpOpenASurface()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(g.tones.Tertiary), s.Padding(0, 6, 4, 6), s.SingleLine(true))
				} else {
					ui.Text(tx.RpOpenASurface()).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(g.p.Text), s.PaddingBottom(10), s.AlignSelf(s.Center), s.SingleLine(true))
				}
				l.render()
				l.renderSideChats()
				l.renderReopen()
			})
		})
	})
}

// renderAdd draws the "+", with a menu of what it can open.
func (g *panel) renderAdd() {
	id, rp, tx := g.blk.ID, g.rp, g.tx
	size, radius := kit.WorkspaceControlSize(24), float32(6)
	if g.touch {
		radius = 10
	}
	open := live.Field(func() *bool { return &rp.AddMenuOpen })
	btn := ui.ButtonBase().Key("rp-add-"+id).Style(s.Width(size), s.Height(size), s.Radius(radius), s.NoShrink(true), s.TextColor(g.tone),
		kit.Hovered(s.Background(g.p.Hover), s.TextColor(g.p.Text)), s.Pressed(s.Background(g.p.Pressed)),
		kit.Holds(open.Get, s.Background(g.p.AccentContainer), s.TextColor(g.p.Accent))).
		Label(tx.RpAddSurfaceTooltip()).Tooltip(tx.RpAddSurfaceTooltip())
	if g.touch {
		kit.ApplyTouchPressScale(btn, 0.92, g.still)
	}
	btn.Children(func() { kit.NewTabIcon.ActionView(s.Color{}) }).OnClick(func() {
		kit.PlayTouchHapticSelection()
		if !rp.AddMenuOpen {
			g.BlurFocusedInputs()
		}
		rp.AddMenuOpen, rp.AddMenuHighlightIdx = !rp.AddMenuOpen, -1
	})
	kit.PhonePopoverOrSheet(btn, kit.PhonePopoverSheetOpts{
		Key: "rp-add-pop-" + id, Open: open, Title: tx.RpOpenASurface(), SheetBg: g.surf.PopoverBg, BorderCol: g.surf.PopoverBorder, DragHeaderHeight: 56, Place: ui.Placement{Offset: 4},
	}, func(panel ui.Element, sheet bool) {
		l := &optionList{panel: g, key: "rp-add-opt-", row: 30, gap: 2, radius: 8, pad: 10, menu: true, at: &rp.AddMenuHighlightIdx}
		if !sheet {
			if g.touch {
				l.row = 44
			}
			width := float32(232)
			if slices.ContainsFunc(g.options(), func(o rpLauncherOption) bool { return len(o.targets) > 0 }) {
				width = 300
			}
			g.styleMenu(panel, width).Children(l.render)
			return
		}
		l.row, l.gap, l.radius, l.pad, l.cards, l.sheet = 48, 6, 12, 14, true, true
		ui.ScrollView().Key("rp-add-sheet-scroll-"+id).Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Gap(l.gap), s.PaddingBottom(10)).Children(func() {
				ui.Text(tx.RpOpenASurface()).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(g.p.Text), s.Padding(2, 4, 8, 4), s.SingleLine(true))
				l.render()
				l.renderSideChats()
				l.renderReopen()
			})
		})
	})
}

// styleMenu is the look of a menu of the panel.
func (g *panel) styleMenu(panel ui.Element, width float32) ui.Element {
	return panel.Style(s.Width(width), s.Padding(5), s.Gap(2), s.Radius(11), s.Background(g.surf.PopoverBg), s.BorderWidth(1), s.BorderColor(g.surf.PopoverBorder),
		s.Shadow(s.BoxShadow{Y: 10, Blur: 28, Color: s.RGBA(0, 0, 0, 0.24)}))
}

// render draws the lines of the options. A phone leaves out what cannot be opened,
// unless that is all of them.
func (l *optionList) render() {
	phone := kit.IsPhoneWorkspace()
	live.Each(func() []rpLauncherOption {
		if open := l.available(); phone && len(open) > 0 {
			return open
		}
		return l.options()
	}, func(o rpLauncherOption) string { return o.kind }, func(_ string, now func() rpLauncherOption) {
		live.From(now, func(o rpLauncherOption) { l.renderOption(o, now) })
	})
}

func (l *optionList) renderOption(o rpLauncherOption, now func() rpLauncherOption) {
	card := l.sheet || l.cards && o.available
	row := l.line(l.key+l.blk.ID+"-"+o.kind, o.label).Disabled(!o.available)
	if card {
		row.Style(s.Background(l.p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(l.p.Border))
	}
	if len(o.targets) > 1 {
		row.Role(ui.RoleListItem) // it has a button of its own
	}
	switch tip := o.tooltip; {
	case !o.available:
		row.Tooltip(o.disabledReason)
	case l.menu && !l.touch:
		if tip == "" {
			tip = o.label
		}
		if o.shortcut != "" {
			tip += " (" + o.shortcut + ")"
		}
		row.Tooltip(tip)
	case !l.menu:
		row.Tooltip(tip)
	}
	row.Style(s.When(live.Of(func() bool {
		open := l.available()
		return *l.at >= 0 && *l.at < len(open) && open[*l.at].kind == o.kind
	}), s.Background(l.surf.RowHover)))
	word, icon := l.p.Text, l.tones.Secondary
	if !o.available {
		word, icon = l.tones.Tertiary.Alpha(0.55), l.tones.Tertiary.Alpha(0.45)
	}
	row.Children(func() {
		if card {
			iconTile(o.icon, l.p.Accent.Alpha(0.11), l.p.Accent)
		} else {
			// One width for every icon has the labels start on one edge.
			ui.Box().Style(s.Width(16), s.Height(16), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() { o.icon.StandardView(icon) })
		}
		l.word(o.label, word)
		l.renderTarget(o, now, func() {
			if l.menu {
				l.pick(func() {})
			}
		})
		if l.sheet || !l.menu && (l.touch || l.page != nil) {
			l.renderBadge(o)
		} else if !l.touch && o.shortcut != "" {
			l.renderKey(o)
		}
	}).OnClick(func() {
		kit.PlayTouchHapticSelection()
		if l.menu {
			l.pick(now().run)
			return
		}
		now().run()
	})
}

// line is a line of the list, as a button.
func (l *optionList) line(key, label string) ui.Element {
	row := ui.ButtonBase().Key(key).Style(s.Width(s.Fill), s.Height(l.row), s.Padding(0, l.pad), s.Radius(l.radius), s.Gap(12), s.NoShrink(true),
		kit.Hovered(s.Background(l.surf.RowHover)), s.Pressed(s.Background(l.p.Pressed))).Label(label)
	if !l.menu || l.sheet {
		kit.ApplyTouchPressScale(row, 0.97, l.still)
	}
	return row
}

func (l *optionList) fontSize() float32 {
	if l.menu && !l.sheet {
		return kit.FontBody
	}
	return kit.FontReading
}

func (l *optionList) word(text string, tone s.Color) {
	ui.Text(text).Style(s.FontSize(l.fontSize()), s.FontWeight(kit.WeightMedium), s.TextColor(tone), s.SingleLine(true), s.Grow(1), s.Basis(0), s.MinWidth(0))
}

// iconTile is an icon on a small ground of its color.
func iconTile(icon kit.IconRef, ground, tone s.Color) {
	ui.Box().Style(s.Width(28), s.Height(28), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(ground)).Children(func() { icon.StandardView(tone) })
}

// renderBadge says how much there is of what a line opens, and in the sheet
// whether that is open already.
func (l *optionList) renderBadge(o rpLauncherOption) {
	if o.badge != "" {
		ground, tone := l.p.AccentContainer, l.p.AccentOnContainer
		if !o.available {
			ground, tone = l.p.SurfaceSubtle, l.tones.Tertiary
		}
		ui.Row().Style(s.Height(20), s.Padding(0, 7), s.Radius(10), s.Justify(s.Center), s.NoShrink(true), s.Background(ground)).Children(func() {
			ui.Text(o.badge).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.FontFeatures("tnum"), s.TextColor(tone), s.SingleLine(true))
		})
	}
	if l.sheet && o.alreadyOpen {
		kit.CheckIcon.StandardView(l.p.Accent).Style(s.NoShrink(true))
	}
}

// renderKey draws the letter that opens a line.
func (l *optionList) renderKey(o rpLauncherOption) {
	tone, ground := l.tones.Secondary, l.surf.SegmentTrackBg
	if !o.available {
		tone, ground = l.tones.Tertiary.Alpha(0.55), ground.Alpha(0.45)
	}
	// One width for the letters, so that M and W line up with B and F.
	ui.Box().Style(s.Height(18), s.MinWidth(20), s.Padding(0, 4), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(ground),
		s.BorderWidth(0.5), s.BorderColor(l.surf.PopoverBorder.Alpha(0.45))).Children(func() {
		ui.Text(o.shortcut).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(tone), s.SingleLine(true))
	})
}

// extra is a line under the options, about something the panel had already.
func (l *optionList) extra(key, label string) ui.Element {
	row := l.line(key, label)
	if l.cards {
		row.Style(s.Background(l.p.Text.Alpha(0.045)))
	}
	return row
}

// renderSideChats lists the side chats of the chat the panel belongs to.
func (l *optionList) renderSideChats() {
	chats := func() []agentproto.Session {
		if owner := l.owner(); owner != nil && owner.SessionID != "" {
			return l.host.MobileSideChatsFor(owner.SessionID)
		}
		return nil
	}
	live.Show(func() bool { return len(chats()) > 0 }, func() {
		ui.Column().Key(l.key+"sc-sec-"+l.blk.ID).Style(s.PaddingTop(8), s.Gap(l.gap)).Children(func() {
			ui.Text(l.tx.TdItemSideChats()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(l.tones.Tertiary), s.Padding(0, 6, 2, 6), s.SingleLine(true))
			live.Each(chats, func(sess agentproto.Session) string { return sess.ID }, func(id string, now func() agentproto.Session) {
				title := live.Of(func() string {
					if t := citation.PromptDisplayText(now().Title); t != "" {
						return t
					}
					return l.tx.AgentSideChatFleeting()
				})
				row := l.extra(l.key+"sc-"+l.blk.ID+"-"+id, "").Label(live.Of(func() string { return cleanAgentLabel(title()) }))
				if !l.cards {
					row.Style(s.Height(30), s.Radius(8), s.Padding(0, 10))
				}
				row.Children(func() {
					size := kit.FontBody
					if l.cards {
						size = kit.FontReading
						iconTile(kit.AgentSideChatIcon, l.p.Accent.Alpha(0.11), l.p.Accent)
					} else {
						kit.AgentSideChatIcon.StandardView(l.tones.Secondary).Style(s.NoShrink(true))
					}
					l.renderAgentTitle(AgentMarkdownOpts{BlockID: l.blk.ID, Source: title, FontSize: size, FontWeight: kit.WeightMedium, Tone: live.Just(l.p.Text)}).Style(s.Grow(1), s.Basis(0))
					live.Show(func() bool { return now().HasActiveWork() }, func() {
						ui.Row().Style(s.Height(20), s.Padding(0, 7), s.Radius(10), s.Gap(4), s.NoShrink(true), s.Background(l.p.AccentContainer)).Children(func() {
							kit.RenderStatusDot(6, l.p.Accent)
							ui.Text(l.tx.SidebarWorkingShelf()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(l.p.AccentOnContainer), s.SingleLine(true))
						})
					})
				}).OnClick(func() {
					l.leave(func() { l.OpenRightPanelSurface(l.anchor(), RPKindSideChat, id) })
				})
			})
		})
	})
}

// renderReopen draws the line that brings back the tab that was closed last.
func (l *optionList) renderReopen() {
	live.Show(func() bool { return l.HasClosedRightPanelTabs(l.win(), l.blk) }, func() {
		ui.Box().Key(l.key + "reopen-wrap-" + l.blk.ID).Style(s.PaddingTop(8)).Children(func() {
			row := l.extra(l.key+"reopen-"+l.blk.ID, l.tx.RpTabReopenClosed())
			row.Children(func() {
				if l.cards {
					iconTile(kit.ImgEditUndoIcon, l.p.Text.Alpha(0.07), l.p.Text)
					l.word(l.tx.RpTabReopenClosed(), l.p.Text)
					return
				}
				kit.ImgEditUndoIcon.StandardView(l.tones.Secondary).Style(s.NoShrink(true))
				ui.Text(l.tx.RpTabReopenClosed()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(l.p.Text), s.SingleLine(true), s.Grow(1), s.Basis(0), s.MinWidth(0))
			}).OnClick(func() { l.leave(func() { l.ReopenLastClosedRightPanelTab(l.blk.ID) }) })
		})
	})
}

// leave opens something the panel had, from the empty panel or the sheet.
func (l *optionList) leave(open func()) {
	kit.PlayTouchHapticSelection()
	if l.sheet {
		l.BlurFocusedInputs()
	}
	l.pick(open)
}

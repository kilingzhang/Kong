package sidebar

import (
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// folderSize is how large the parts of a folder are.
type folderSize struct {
	pad, radius     float32
	barHigh         float32
	barRadius, font float32
	childTop, gap   float32
}

func (d *pen) folderSize(of density) folderSize {
	z := folderSize{pad: 2, radius: 8, barHigh: 24, barRadius: 5, font: kit.FontCaption, childTop: 2, gap: 2}
	if of != fullRow {
		z.radius, z.barHigh, z.barRadius, z.gap = 6, kit.WorkspaceControlSize(22), 4, 1
	}
	if d.phone {
		z.pad, z.radius, z.barHigh, z.barRadius, z.font, z.childTop, z.gap = 4, 13, 32, 8, kit.FontLabel, 4, 4
		if of != fullRow {
			z.radius, z.barHigh, z.barRadius, z.gap = 10, 28, 7, 1
		}
	}
	return z
}

// folderLook is the ground of a folder, its edge, and the line in it.
func (d *pen) folderLook() (ground, edge, line s.Color) {
	p, white := d.p, func(a float32) s.Color { return s.RGBA(255, 255, 255, a) }
	line = p.Text.Alpha(.06)
	if d.t.Dark {
		line = white(.07)
	}
	switch {
	case d.phone:
		ground, edge = kit.PhoneCardSurface(d.t.Dark, p)
	case d.t.Dark && d.glass:
		ground, edge = white(.04), white(.09)
	case d.t.Dark:
		ground, edge = p.Text.Alpha(.04), p.Border.Alpha(.70)
	case d.glass:
		ground, edge = white(.36), p.Text.Alpha(.08)
	default:
		ground, edge = p.Text.Alpha(.028), p.Border.Alpha(.75)
	}
	return ground, edge, line
}

// chatFolder draws a chat with those that the user put into its folder.
func (d *pen) chatFolder(id string, sp rowSpec, now func() *SessionFamily) {
	z := d.folderSize(sp.density)
	ground, edge, line := d.folderLook()
	card := ui.Column().Style(wide, s.MinWidth(0), stays, s.Padding(z.pad), s.Radius(z.radius), s.Background(ground), s.BorderWidth(.5), s.BorderColor(edge))
	if d.phone {
		kit.ApplyPhoneCardElevation(card, d.t.Dark)
	} else {
		d.takesChats(card, id)
	}
	open := live.Of(func() bool { return d.ctl.isFamilyExpanded(now()) })
	kit.HoldSelection(card, func() {
		own := sp
		own.role = rowFolder
		d.row(id, own, func() *agentproto.Session { return &now().Parent })
		ui.Box().Style(wide, s.Height(2), stays, s.Padding(.5, 6, 1)).Children(func() {
			ui.Box().Style(wide, s.Height(s.Fill), s.Background(line))
		})
		d.folderBar(id, z, now, open)
		kit.Reveal("chats", d.still, open, func() {
			inside := ui.Column().Style(wide, s.MinWidth(0), stays, s.PaddingTop(z.childTop), s.Gap(z.gap))
			kit.FadesOut(inside, d.still)
			kit.HoldSelection(inside, func() {
				of := sp
				of.prefix, of.role, of.folder = sp.prefix+"child-", rowInFolder, id
				live.Each(func() []*agentproto.Session {
					fam := now()
					chats := make([]*agentproto.Session, len(fam.Children))
					for i := range fam.Children {
						chats[i] = &fam.Children[i]
					}
					return chats
				}, func(sess *agentproto.Session) string { return sess.ID }, func(chat string, now func() *agentproto.Session) {
					d.row(chat, of, now)
				})
			})
		})
		d.dropMark(id, z.radius, .5, nil)
	})
}

// folderBar opens a folder and closes it, and tells how its chats are.
func (d *pen) folderBar(id string, z folderSize, now func() *SessionFamily, open func() bool) {
	ctl := d.ctl
	sum := live.Memo(func() FamilyStatusSummary { return ctl.summarizeFamilyChildren(*now()) })
	news := func() int { // while nothing asks for the user
		if f := sum(); f.Pending == 0 && f.Failed == 0 {
			return f.Unread
		}
		return 0
	}
	drop := live.Of(func() bool { return ctl.drag.over == id })
	tip := live.Of(func() string {
		if open() {
			return d.tx.SidebarFamilyCollapseTooltip()
		}
		return d.tx.SidebarFamilyExpandTooltip()
	})
	bar := ui.ButtonBase().Label(tip).Tooltip(tip).Style(
		wide, s.Height(z.barHigh), stays, s.Radius(z.barRadius), s.Padding(0, 6), s.Gap(4), s.Justify(s.Start),
		kit.Hovered(s.Background(d.surf.RowHover)), s.Pressed(s.Background(d.p.Pressed)),
	).OnClick(tapped(func() {
		on := !open()
		ctl.ensureFamilyExpanded(id)
		ctl.shelves.FamilyExpanded[id] = on
	}))
	kit.ApplyTouchPressScale(bar, .985, d.still)
	over, down := kit.Over(bar), kit.Down(bar)
	touched := func() bool { return over() || down() }
	// The number does without its word where the news take the room.
	narrow := func() bool {
		f, w := sum(), bar.Size().Get().Width
		told := 0
		for _, n := range []int{f.Pending, f.Running, f.Failed, news()} {
			told += min(n, 1)
		}
		return told >= 2 && w > 0 && w < 236
	}
	bar.Children(func() {
		ui.Row().Style(takes, s.Gap(4)).Children(func() {
			ui.Box().Style(s.Width(14), s.Height(14), centre, s.Scale(.82), stays).Children(func() {
				kit.AgentFolderIcon.StandardView(func() s.Color {
					switch f := sum(); {
					case drop():
						return d.p.Accent
					case f.Pending > 0:
						return d.states.Pending
					case f.Running > 0:
						return d.states.Running
					case f.Failed > 0:
						return d.states.Failed
					case touched():
						return d.p.Text
					}
					return d.tones.Section
				})
			})
			d.line(func() string {
				if n := sum().Total; !narrow() {
					return d.tx.SidebarFamilyChildrenCount(n)
				}
				return strconv.Itoa(sum().Total)
			}, z.font, kit.WeightMedium, func() s.Color {
				switch {
				case drop():
					return d.p.Accent
				case touched():
					return d.tones.TitleRecede
				}
				return d.tones.Section
			}).Style(digits, s.Shrink(1))
		})
		ui.Row().Style(stays, s.Gap(4)).Children(func() {
			live.Show(drop, func() {
				d.line(d.tx.SidebarFamilyDropHere(), z.font, kit.WeightMedium, d.p.Accent).Style(stays)
			}, func() {
				tells := func(n func() int, says func(int) string, col s.Color, mark func()) {
					live.Show(func() bool { return n() > 0 }, func() {
						ui.Row().Style(s.Gap(3), stays).Children(func() {
							mark()
							d.line(live.Of(func() string { return says(n()) }), z.font, kit.WeightMedium, col).Style(digits, stays)
						})
					})
				}
				st := d.states
				tells(func() int { return sum().Pending }, func(n int) string { return d.tx.SidebarFamilyPendingCount(n) }, st.Pending, func() { kit.RenderPixelPendingBeacon(8, st.Pending) })
				tells(func() int { return sum().Running }, func(n int) string { return d.tx.SidebarFamilyRunningCount(n) }, st.Running, func() {
					kit.RenderPixelOrbitSpinner(10, d.t.Dark, kit.SidebarStatusSpritePalette(st.Running), d.still)
				})
				tells(func() int { return sum().Failed }, func(n int) string { return d.tx.SidebarFamilyFailedCount(n) }, st.Failed, func() { kit.RenderStatusDot(6, st.Failed) })
				tells(news, func(n int) string { return d.tx.SidebarFamilyDoneCount(n) }, st.Completed, func() { kit.RenderStatusDot(6, st.Completed) })
			})
			kit.RenderFoldChevron(12, .72, open, d.tones.Meta)
		})
	})
}

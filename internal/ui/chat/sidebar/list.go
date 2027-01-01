package sidebar

import (
	"cmp"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// RenderBody draws the list of chats with its header, top below the edge of the
// window. On the phone it is a page of its own.
func (ctl *Controller) RenderBody(p kit.Palette, top func() float32) {
	d := ctl.pen(p)
	live.Sync(ctl.follow)
	if d.phone {
		d.phoneBody()
		return
	}
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Padding(0, 8, 6), s.PaddingTop(top), s.Gap(2)).Children(func() {
		d.header()
		live.From(ctl.shows, func(what shows) {
			switch what {
			case showsNoProjects:
				ui.Column().Style(s.Grow(1), s.Padding(6, 10)).Children(func() {
					ui.Text(d.tx.AgentNoProjectsHint()).Style(s.FontSize(kit.FontLabel), s.TextColor(d.tones.Section))
				})
			case showsFound:
				d.found()
			default:
				d.triageBar()
				d.list()
			}
		})
		d.workbenches()
		d.screens()
	})
}

// sheet is what rows stand on: view shows a part of page, as scroll tells.
type sheet struct {
	view, page ui.Element
	scroll     *ui.ScrollState
}

// sheet makes one that fills the room there is, page to be styled and filled.
func (d *pen) sheet(scroll *ui.ScrollState, fill func(sheet)) sheet {
	view := ui.ScrollView().TrackScroll(scroll).ScrollbarAxes(false, d.touch).Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0))
	at := sheet{view: view, scroll: scroll}
	if d.touch {
		// Another row that a finger moves the list by puts back the one aside.
		swipes := kit.MobileSwipeListStateFor()
		ui.Watch(scroll.Active, func(on, _ bool) {
			if on && swipes.OpenKey != "" {
				swipes.OpenKey = ""
				live.Changed()
			}
		})
	}
	view.Children(func() {
		at.page = ui.Column().Style(s.MinWidth(0), stays)
		fill(at)
	})
	return at
}

// refreshes has a pull at the list ask the devices for their chats again.
func (d *pen) refreshes(at sheet) {
	if !kit.HasTouchPointer() {
		return
	}
	refreshing := live.Field(func() *bool { return &d.ctl.shelves.SidebarRefreshing })
	at.view.PullToRefresh(refreshing, d.ctl.h.TriggerSidebarPullRefresh)
	// The sign of it would lie over the rows as the list scrolls under it. The
	// chats come all the same.
	ui.Watch(func() bool { return at.scroll.Y() > 1 }, func(away, _ bool) {
		if away {
			refreshing.Set(false)
		}
	})
}

// list draws the chats, sorted into shelves or by their projects.
func (d *pen) list() {
	room := ui.Column().Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0))
	d.letsChatsOut(room)
	room.Children(func() {
		at := d.sheet(&d.ctl.shelves.SidebarListScroll, func(at sheet) {
			if d.touch {
				at.page.Style(s.PaddingBottom(10))
			}
			// It is as high as the room, so that the drawers stand at its end.
			at.page.Style(s.MinHeight(func() float32 { return at.view.Size().Get().Height }), s.Gap(1))
			kit.HoldSelection(at.page, func() {
				live.From(func() blank { return d.ctl.list.blank }, d.blank)
				d.sections(func(of shelf) bool { return of < shelfWorking })
				ui.Spacer()
				d.sections(func(of shelf) bool { return of >= shelfWorking })
			})
		})
		d.refreshes(at)
		d.hoverCard()
		d.wayOut()
	})
}

// blank says why there are no chats.
func (d *pen) blank(why blank) {
	switch why {
	case blankAll:
		ui.Row().Style(s.Padding(8, 10), s.MinWidth(0)).Children(func() {
			ui.Text(d.tx.AgentNoSessionsHint()).Style(s.FontSize(kit.FontLabel), s.TextColor(d.tones.Meta))
		})
	case blankFilter:
		d.filteredOut()
	}
}

// sections draws those of the list that where tells.
func (d *pen) sections(where func(shelf) bool) {
	live.From(d.ctl.isCompactRows, func(bool) {
		live.Each(func() []section {
			return slices.DeleteFunc(slices.Clone(d.ctl.list.sections), func(sec section) bool { return !where(sec.id.shelf) })
		}, func(sec section) sectionID { return sec.id }, func(id sectionID, now func() section) { d.section(id, now) })
	})
}

// folds reports whether a section folds up to its heading.
func (d *pen) folds(of shelf) bool {
	switch of {
	case shelfAttention, shelfRecents, shelfRunning:
		return false
	case shelfPinned:
		return !d.phone
	}
	return true
}

func (d *pen) section(id sectionID, now func() section) {
	ctl, rows := d.ctl, func() []SessionFamily { return now().rows }
	col := ui.Column().Style(s.MinWidth(0), stays)
	if !d.folds(id.shelf) {
		gap := float32(2)
		if d.phone {
			gap = 6
		}
		kit.HoldSelection(col.Style(s.Gap(gap)), func() {
			d.shelfHead(id, rows)
			d.rows(id, gap, rows)
		})
		return
	}
	open := live.Of(func() bool { return ctl.unfolded(id) })
	kit.HoldSelection(col.Style(s.Padding(3, 0, 1)), func() {
		if id.shelf == shelfProject {
			d.projectHead(id, now, open)
		} else {
			d.drawerHead(id, rows, open)
		}
		kit.Reveal("rows", d.still, open, func() {
			gap := float32(2)
			if id.shelf == shelfSettled {
				gap = 1
			}
			inside := ui.Column().Style(wide, s.MinWidth(0), stays, s.PaddingTop(1))
			kit.FadesOut(inside, d.still)
			kit.HoldSelection(inside, func() {
				d.rows(id, gap, rows)
				if id.shelf == shelfSettled {
					live.Show(func() bool { return len(rows()) == 0 }, func() {
						ui.Row().Style(s.Height(28), s.Padding(0, 10), middle).Children(func() {
							d.line(d.tx.AgentSettledEmpty(), kit.FontLabel, kit.WeightRegular, d.tones.Meta)
						})
					})
				}
			})
		})
	})
}

// rows draws the chats and folders of a section, gap apart.
func (d *pen) rows(id sectionID, gap float32, rows func() []SessionFamily) {
	ctl := d.ctl
	sp := rowSpec{prefix: id.shelf.prefix(), density: d.rowDensity(id.shelf == shelfSettled), inProject: id.shelf == shelfProject}
	place := func(chat string) int {
		return slices.IndexFunc(rows(), func(fam SessionFamily) bool { return fam.Parent.ID == chat || holdsChild(&fam, chat) })
	}
	kit.NearRows(func() []*SessionFamily {
		all := rows()
		each := make([]*SessionFamily, len(all))
		for i := range all {
			each[i] = &all[i]
		}
		return each
	}, func(fam *SessionFamily) string { return fam.Parent.ID }, d.rowHigh(sp.density), gap, func(chat string, now func() *SessionFamily) {
		sp := sp
		if id.shelf == shelfRecents || id.shelf == shelfAttention {
			sp.place = func() int { return place(chat) }
		}
		live.From(func() bool { return len(now().Children) > 0 }, func(folder bool) {
			if folder {
				d.chatFolder(chat, sp, now)
				return
			}
			d.row(chat, sp, func() *agentproto.Session { return &now().Parent })
		})
	}).Keep(func() []int {
		// The row that is dragged and the one that is given a title stay, however
		// far the list scrolls.
		if chat := cmp.Or(ctl.drag.id, ctl.search.RenamingSessionID); chat != "" {
			if at := place(chat); at >= 0 {
				return []int{at}
			}
		}
		return nil
	})
}

// shelfHead is the heading of a shelf that does not fold.
func (d *pen) shelfHead(id sectionID, rows func() []SessionFamily) {
	ctl := d.ctl
	title := live.Of(func() string { return ctl.shelfTitle(d.tx, id.shelf) })
	if d.phone {
		ui.Row().Style(s.Height(28), stays, s.Padding(4, 2, 2), middle).Children(func() {
			d.line(title, kit.FontBody, kit.WeightStrong, d.tones.Section).Style(takes)
		})
		return
	}
	head := ui.Row().Style(s.Height(20), stays, s.Padding(0, 8), s.Gap(5), middle)
	head.Children(func() {
		d.line(title, kit.FontCaption, kit.WeightMedium, d.tones.Section).Style(takes)
		if id.shelf == shelfRecents {
			d.settleRead(kit.Over(head), rows)
		}
		d.count(func() int { return len(rows()) }, kit.FontCaption, kit.WeightRegular, d.tones.Meta)
	})
}

// settleRead is the button that puts away the recent chats the user has read.
func (d *pen) settleRead(over func() bool, rows func() []SessionFamily) {
	ctl := d.ctl
	ids := live.Memo(func() []string { return ctl.recentsSettleableIDs(rows()) })
	live.Show(func() bool { return len(ids()) > 0 }, func() {
		btn := ui.ButtonBase().Label(d.tx.SidebarSettleRead()).Tooltip(live.Of(func() string { return d.tx.SidebarSettleReadTooltip(len(ids())) })).
			Style(s.Height(18), s.Padding(0, 6), s.Radius(5), s.Gap(3), stays)
		d.lit(btn, func() s.Color {
			if over() {
				return d.tones.TitleRecede
			}
			return d.tones.Meta
		}, d.p.Hover)
		kit.ApplyHoverColorTransition(btn)
		btn.Children(func() {
			kit.AgentSettleCheckIcon.DrawView(11, s.Color{}, 0, true)
			d.line(d.tx.SidebarSettleRead(), kit.FontCaption, kit.WeightMedium, s.Color{})
		})
		btn.OnClick(tapped(func() { ctl.RequestBatchSettleRead(ids()) }))
	})
}

// drawerHead is the heading of a shelf that folds. While it is folded it tells
// what is new inside.
func (d *pen) drawerHead(id sectionID, rows func() []SessionFamily, open func() bool) {
	title := d.ctl.shelfTitle(d.tx, id.shelf)
	btn := d.headButton(id, title, .98)
	btn.Style(s.Gap(4), s.TextColor(d.tones.Section), kit.Hovered(s.TextColor(d.p.Text)), s.Pressed(s.Background(d.p.Pressed), s.TextColor(d.p.Text)))
	quiet := d.quiet(btn)
	btn.Children(func() {
		d.line(title, kit.FontLabel, kit.WeightMedium, s.Color{}).Style(takes)
		if id.shelf != shelfOlder && id.shelf != shelfSettled {
			d.alerts(live.Memo(func() DrawerAlertSummary {
				if open() {
					return DrawerAlertSummary{}
				}
				return d.ctl.summarizeBucketAlerts(rows())
			}), id.shelf == shelfScheduled)
		}
		d.count(func() int { return len(rows()) }, kit.FontLabel, kit.WeightRegular, quiet)
		kit.RenderFoldChevron(16, .78, open, quiet)
	})
}

// headButton folds a section, or unfolds it.
func (d *pen) headButton(id sectionID, title string, scale float32) ui.Element {
	btn := ui.ButtonBase().Label(title).Style(wide, s.Height(kit.WorkspaceControlSize(RowHeight)), stays, s.Radius(8), s.Padding(0, 8), s.Justify(s.Start), s.MinWidth(0)).
		OnClick(tapped(func() { d.ctl.fold(id) }))
	kit.ApplyTouchPressScale(btn, scale, d.still)
	return btn
}

// quiet is the tone of what a heading says beside its title.
func (d *pen) quiet(btn ui.Element) func() s.Color {
	over, down := kit.Over(btn), kit.Down(btn)
	return func() s.Color {
		if over() || down() {
			return d.tones.Section
		}
		return d.tones.Meta
	}
}

// projectHead is the heading of the chats of a project.
func (d *pen) projectHead(id sectionID, now func() section, open func() bool) {
	ctl := d.ctl
	type head struct{ title, name, host string }
	live.From(func() head {
		g := now().group
		return head{g.title, g.monoName, g.hostLabel}
	}, func(h head) {
		btn := d.headButton(id, h.title, .98)
		btn.Style(s.Gap(6))
		d.lit(btn, d.tones.TitleRecede, d.surf.RowHover)
		btn.Children(func() {
			kit.RenderProjectMonogram(kit.ProjectMonogramOpts{Dark: d.t.Dark, P: d.p, Name: h.name, Size: 15, Radius: 4})
			ui.Row().Style(takes, s.Gap(5)).Children(func() {
				d.line(h.title, kit.FontLabel, kit.WeightStrong, s.Color{}).Style(s.Shrink(1))
				if h.host != "" {
					d.line(h.host, kit.FontCaption, kit.WeightRegular, d.tones.Meta).Style(s.Shrink(2))
				}
			})
			d.alerts(func() DrawerAlertSummary { return now().group.alerts }, true)
			d.count(func() int { return len(now().rows) }, kit.FontLabel, kit.WeightRegular, d.tones.Meta)
			kit.RenderFoldChevron(16, .78, open, d.tones.Meta)
		})
		if proj, ok := ctl.h.FindProject(id.project); ok && strings.TrimSpace(proj.RootPath) != "" {
			server, _ := kit.SplitServerEntityID(proj.ID)
			ctl.h.AttachAdaptiveContextMenuLazy(d.p, btn, "sidebar-proj-ctx-"+id.project, h.title, live.Just([]kit.ActionSheetItem{{
				Label: d.tx.WorkbenchOpenHere(), Icon: &kit.AgentFolderIcon, Run: func() {
					ctl.h.SetCompactSidebarOpen(false)
					ctl.h.OpenDirWorkbench(kit.NormalizeServerID(server), proj.RootPath, "")
				},
			}}))
		}
	})
}

// alerts tells how many of the chats in a folded section wait for the user,
// failed, are at work (with working), or have something new.
func (d *pen) alerts(now func() DrawerAlertSummary, working bool) {
	badge := func(n func() int, col s.Color) {
		live.Show(func() bool { return n() > 0 }, func() {
			ui.Row().Style(s.Gap(2.5), stays).Children(func() {
				kit.RenderStatusDot(6, col)
				d.count(n, kit.FontCaption, kit.WeightMedium, col)
			})
		})
	}
	waiting := func(a DrawerAlertSummary) int { return a.Pending + a.Stalled }
	badge(func() int { return waiting(now()) }, d.states.Pending)
	badge(func() int { return now().Failed }, d.states.Failed)
	if working {
		badge(func() int { return now().Running }, d.states.Running)
	}
	badge(func() int {
		if a := now(); waiting(a) == 0 && a.Failed == 0 {
			return a.Unread
		}
		return 0
	}, d.states.Completed)
}

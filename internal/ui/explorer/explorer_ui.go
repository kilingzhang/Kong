package explorer

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/previewfs"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

const (
	// roomWait is how long the panel gets to grow wide enough for a file beside
	// the tree.
	roomWait = 80 * time.Millisecond
	// dividerWidth is how much of the tree and the preview the divider between
	// them can be taken hold of on.
	dividerWidth = float32(7)
)

// pen is what the file browser and the previews draw with.
type pen struct {
	ex           *Controller
	t            *ui.Theme
	p            kit.Palette
	tx           locales.Messages
	surf         kit.AgentSurfaceSpec
	paneW        func() float32
	touch, still bool
}

func (ex *Controller) pen(o PaneOpts) pen {
	return pen{
		ex: ex, t: o.Theme, p: o.Palette, tx: ex.host.Tx(), surf: ex.host.AgentSurfaces(o.Theme, o.Palette),
		paneW: o.PaneW, touch: kit.UsesTouchControls(), still: kit.MotionContextDisabled(),
	}
}

// tree draws a Files tab.
type tree struct {
	pen
	ep *explorerPane
	id string // the block's
	// rows are the entries of the folders open in it.
	rows func() []explorerRow
	// beside holds while a file shows next to the tree.
	beside func() bool
}

func (ex *Controller) renderTree(o PaneOpts) {
	live.View(func() {
		d := &tree{pen: ex.pen(o), ep: live.Which(func() *explorerPane { return ex.ensureExplorerPane(o.BlockID) }), id: o.BlockID}
		d.rows = live.Memo(func() []explorerRow { blk := d.blk(); return ex.explorerRows(&blk, d.ep) })
		d.beside = live.Of(func() bool {
			return !d.touch && d.paneW() >= explorerSplitMinPaneW && !d.ep.split.previewDisabled
		})
		if at := d.ep.dir(d.ep.root); at != nil && at.Err == "" {
			// Commands of agents changed files while nobody looked.
			d.ep.outdateOlder(time.Now().Add(-folderStale))
		}
		c := ui.Current()
		live.Sync(func() { d.follow(c) })
		ui.Watch(d.beside, func(now, was bool) {
			if now != was {
				live.Changed()
			}
		})
		type place struct{ root, server string }
		ui.DynamicOn(live.Of(func() place { return place{d.ep.root, d.ep.serverID} }), func(place) { d.folder() })
	})
}

// blk is the block as it is now.
func (d *tree) blk() BlockRef {
	blk, _ := d.ex.host.Block(d.id)
	return blk
}

func (d *tree) searching() bool { return strings.TrimSpace(d.ep.search.query) != "" }

// follow keeps the tab in step with the block it stands for: it asks for what
// shows and is not known, and has the file chosen in the tree show beside it.
func (d *tree) follow(c *ui.Context) {
	ex, ep := d.ex, d.ep
	blk, ok := ex.host.Block(d.id)
	if !ok {
		return
	}
	sid, root := ex.explorerServerID(&blk), ex.explorerRoot(&blk)
	if root != ep.root || ep.serverID != sid {
		hadRoot := ep.root != ""
		ep.serverID = sid
		ep.reset(root)
		ex.destroyFilePreviewPane(inlinePreviewBlockID(d.id))
		if hadRoot || blk.ExplorerExpanded == nil {
			ex.host.SetExplorerExpanded(d.id, make(map[string]bool))
		}
	}
	if blk.ServerID != sid {
		ex.host.SetExplorerServerID(d.id, sid)
	}
	if root == "" {
		return
	}
	blk = d.blk()
	ex.loadShown(&blk, ep, root)
	ep.triggerSearch(ex, &blk, root, sid, ep.search.query)
	if data := ep.dir(root); data == nil || data.Err != "" || d.paneW() <= 0 {
		return
	}
	d.makeRoom(c)
	rows := ex.explorerRows(&blk, ep)
	if ep.pendingRevealPath != "" {
		if at := explorerFindRowIndex(rows, ep.pendingRevealPath); at >= 0 {
			ep.choose(rows[at])
			ep.showSelected, ep.pendingRevealPath = true, ""
		}
	}
	if d.beside() {
		d.showChosen(c.Now(), &blk, rows)
	}
}

// makeRoom asks for a panel wide enough for the file to show beside the tree,
// and opens the file as a tab where it does not get one.
func (d *tree) makeRoom(c *ui.Context) {
	ep := d.ep
	if ep.ensureSplit {
		waits := roomWait
		if !ep.splitAsked.IsZero() {
			waits -= c.Now().Sub(ep.splitAsked)
		}
		if ep.ensureSplit = !d.touch && !ep.split.previewDisabled && !d.beside() && waits > 0; ep.ensureSplit {
			if ep.splitAsked.IsZero() {
				ep.splitAsked = c.Now()
				d.ex.host.EnsureRightPanelSplitViewerWidthForPane(d.id)
				d.ex.host.InvalidateAllWindows()
			}
			live.Again(waits)
			return
		}
	}
	if file := ep.openTabOnNarrow; file != "" {
		ep.openTabOnNarrow = ""
		if !d.beside() {
			c.Post(func() {
				d.ex.openExplorerFile(d.id, ep, file, opening{tab: true})
				live.Changed()
			})
		}
	}
}

// showChosen has the file chosen in the tree show beside it.
func (d *tree) showChosen(now time.Time, blk *BlockRef, rows []explorerRow) {
	ex, ep := d.ex, d.ep
	if r, ok := selectedExplorerEntry(ep, rows); ok && !d.searching() && r.Path != ep.previewSelPath {
		left := ep.passing.left(now, r.Path)
		if left > 0 && !r.IsDir && !ex.files.has(pathAt{kit.NormalizeServerID(ep.serverID), r.Path}) {
			live.Again(left)
		} else {
			ep.previewSelPath = r.Path
			if !r.IsDir {
				ex.openExplorerFile(d.id, ep, r.Path, opening{beside: true})
			}
		}
	}
	inline := inlinePreviewBlockID(d.id)
	if fp := ex.previews[inline]; (fp == nil || fp.path == "") && blk.ExplorerSelectedPath != "" {
		if at := explorerFindRowIndex(rows, blk.ExplorerSelectedPath); at >= 0 && !rows[at].IsDir {
			ep.choose(rows[at])
			ex.OpenPreviewTarget(inline, kit.FilePreviewTarget{Path: blk.ExplorerSelectedPath, ServerID: ep.serverID}, ep.root)
		}
	}
}

// folder draws the folder that the tab stands at.
func (d *tree) folder() {
	ex, ep := d.ex, d.ep
	type stage struct {
		none, known bool
		err         string
	}
	live.From(func() stage {
		data := ep.dir(ep.root)
		if data == nil {
			return stage{none: ep.root == ""}
		}
		return stage{known: true, err: data.Err}
	}, func(at stage) {
		switch {
		case at.none:
			kit.RenderFilePreviewEmptyCard(d.p, kit.IconRef{}, d.tx.ExplorerEmptyTitle(), d.tx.ExplorerEmptyBody(), func() {
				if gallery := kit.PreviewDemoRoot(); gallery != "" {
					kit.RenderPreviewShellButton(d.p, "explorer-gallery-"+d.id, kit.ExplorerIcon, d.tx.PaletteCmdPreviewGallery(), func() {
						ex.openExplorerInWorkspace(d.id, gallery)
					})
				}
			})
		case !at.known:
			d.loading("explorer-loading-", 18)
		case at.err != "":
			kit.RenderFilePreviewEmptyCard(d.p, kit.StatusErrorIcon, d.tx.ExplorerError(), pathfmt.ShortenHomeInText(at.err), func() {
				kit.RenderPreviewShellButton(d.p, "explorer-refresh-err-"+d.id, kit.RefreshIcon, d.tx.ExplorerRefresh(), func() { ex.refreshExplorerPane(d.id) })
			})
		default:
			ui.Column().Key("explorer-"+d.id).Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0), s.MinWidth(0)).Children(func() {
				d.header()
				d.searchBar()
				d.actionDrawer()
				d.body()
				d.footer()
				d.problem()
				kit.RenderInactivePaneFadeScrim(d.t.Dark, d.p, ex.host.InactivePaneSurface(d.t, d.p))
			})
		}
	})
}

func (d *tree) loading(key string, size float32) {
	kit.ShowLoadingLate(ui.Column().Key(key+d.id).Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8))).Children(func() {
		kit.RenderPixelOrbitSpinner(size, d.t.Dark, d.p, d.still)
		ui.Text(d.tx.ExplorerLoading()).Style(s.FontSize(kit.FontLabel), s.TextColor(d.p.Muted))
	})
}

// line is a line of text that ends in dots where it has no room.
func line[V ui.StringValue](text V, size float32, look ...s.Attr) ui.Element {
	return ui.Text(text).Style(s.FontSize(size), s.SingleLine(true)).Style(look...)
}

func pick[T any](cond bool, yes, no T) T {
	if cond {
		return yes
	}
	return no
}

func (d *pen) uiFont() s.Attr   { return s.Font(d.ex.host.UIFontFamily()) }
func (d *pen) monoFont() s.Attr { return s.Font(d.ex.host.MonoFontFamily()) }

// code is the look of a file's own text, size large before the reader's setting.
func (d *pen) code(size float32) s.Attr {
	return s.Of(d.monoFont(), s.FontSize(d.ex.host.ScaledCardMonoFont(size)))
}

// hairline parts the pane from what is below it.
func (d *pen) hairline(alpha float32) {
	ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.NoShrink(true), s.Background(d.p.Border.Alpha(alpha)))
}

// problem says that the computer could not be asked what is in the folders on
// screen now.
func (d *tree) problem() {
	live.From(func() string { blk := d.blk(); return d.ep.missedAnswer(&blk, d.ep.root) }, func(why string) {
		if why == "" {
			return
		}
		kit.ProblemOver{
			Key: "explorer-problem-" + d.id, Message: d.tx.AgentSessionRefreshFailed(), Detail: pathfmt.ShortenHomeInText(why), Inset: 24,
			Action: d.tx.ExplorerRefresh(), OnAction: func() { d.ex.refreshExplorerPane(d.id) },
			Dismiss: d.tx.AgentDismissNotice(), OnDismiss: func() {
				for _, f := range d.ep.folders {
					f.hushed = f.missed != ""
				}
			},
		}.Render()
	})
}

func (d *tree) header() {
	high, pad := float32(36), s.Padding(4, 10)
	if d.touch {
		high, pad = 44, s.Padding(6, 12)
	}
	ui.Row().Key("explorer-hdr-"+d.id).Style(s.Width(s.Fill), s.MinHeight(high), pad, s.Gap(6), s.MinWidth(0)).Children(func() {
		d.breadcrumbs()
		if d.touch {
			d.touchActions()
		} else {
			d.desktopActions()
		}
	})
	d.hairline(0.75)
}

// lights has a small button in the header light up under the pointer.
func (d *pen) lights(btn ui.Element) ui.Element {
	return kit.ApplyHoverColorTransition(btn.Style(kit.Hovered(s.Background(d.p.Hover)), s.Pressed(s.Background(d.p.Pressed))))
}

func (d *tree) breadcrumbs() {
	ex, ep, p, root := d.ex, d.ep, d.p, d.ep.root
	parent, crumbs := explorerParentDir(root), explorerPathDisplayCrumb(root)
	goUp := func() { ex.openExplorerInWorkspaceForServer(d.id, parent, ep.serverID, "") }
	narrow := live.Of(func() bool { return d.paneW() < 520 })

	ui.Row().Key("explorer-crumbs-"+d.id).Style(s.Grow(1), s.MinWidth(0), s.Gap(3), s.Overflow(s.Clip)).Children(func() {
		if parent != "" {
			d.lights(ui.ButtonBase().Key("explorer-up-"+d.id).Label(d.tx.ExplorerParentDir()).
				Style(s.Width(22), s.Height(22), s.Radius(6), s.NoShrink(true)).OnClick(goUp)).
				Children(func() { kit.BackIcon.StandardView(p.Muted) })
		}
		d.lights(ui.ButtonBase().Key("explorer-root-crumb-"+d.id).Label(pathfmt.ShortenHome(root)).
			Style(s.Height(24), s.Padding(0, 4), s.Radius(6), s.Gap(4), s.Shrink(1), s.MinWidth(0), s.MaxWidth(s.Percent(100))).
			OnClick(func() {
				if parent != "" && len(crumbs) > 1 {
					goUp()
				} else {
					ex.host.SetExplorerSelectedPath(d.id, "")
				}
			})).Children(func() {
			kit.FolderOpenIcon.StandardView(p.Accent)
			line(func() string {
				label := strings.Join(crumbs, " / ")
				if narrow() {
					label = previewfs.RemotePathBase(root)
				}
				if label == "" {
					label = pathfmt.ShortenHome(root)
				}
				return label
			}, kit.FontBody, d.uiFont(), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.Shrink(1), s.MinWidth(0))
		})
		live.Show(func() bool { return ep.git.branch != "" && !narrow() }, d.branch)
	})
}

// changedOnly is the ground and the color of what has the tree show changed
// files alone.
func (d *tree) changedOnly(btn ui.Element) (words func() s.Color) {
	p, on := d.p, live.Of(func() bool { return d.ep.git.onlyChanged })
	btn.Style(s.Background(p.SurfaceRaised), s.BorderWidth(0.5), s.BorderColor(p.Border.Alpha(0.75)), kit.Hovered(s.Background(p.Hover)),
		kit.Holds(on, s.Background(p.AccentContainer))).AccessSelected(on)
	return func() s.Color {
		if on() {
			return p.AccentOnContainer
		}
		return p.Muted
	}
}

func (d *tree) toggleChangedOnly() {
	d.ep.git.onlyChanged = !d.ep.git.onlyChanged
	d.ep.dataRev++
}

func (d *tree) branch() {
	type git struct {
		branch  string
		changed int
	}
	live.From(func() git { return git{d.ep.git.branch, len(d.ep.git.files)} }, func(g git) {
		pill := ui.ButtonBase().Key("explorer-git-branch-"+d.id).Label(g.branch).
			Style(s.Height(20), s.Padding(0, 7), s.Radius(999), s.Gap(4), s.NoShrink(true))
		words := d.changedOnly(pill)
		if g.changed > 0 {
			pill.OnClick(d.toggleChangedOnly)
		}
		pill.Children(func() {
			kit.AgentBranchIcon.View(11, words)
			line(g.branch, kit.FontCaption, s.FontWeight(kit.WeightMedium), s.TextColor(words), s.MaxWidth(96))
			if g.changed > 0 {
				line(strconv.Itoa(g.changed), kit.FontMicro, d.monoFont(), s.FontWeight(kit.WeightStrong), s.TextColor(d.p.Warning), s.FontFeatures("tnum"))
			}
		})
	})
}

// tool is a small button in the header. on, when given, tells while what it
// switches is on.
type tool struct {
	key   string
	icon  kit.IconRef
	label func() string
	on    func() bool
	click func()
}

func (d *pen) tool(o tool) ui.Element {
	p := d.p
	live.Else(&o.on, false)
	btn := ui.ButtonBase().Key(o.key).Label(live.Of(o.label)).Style(
		s.Width(24), s.Height(24), s.Radius(6), s.NoShrink(true), s.TextColor(p.Muted),
		kit.Hovered(s.Background(p.Hover), s.TextColor(p.Text)), s.Pressed(s.Background(p.Pressed), s.TextColor(p.Text)),
		kit.Holds(o.on, s.Background(p.AccentContainer), s.TextColor(p.AccentOnContainer)),
	).OnClick(o.click)
	kit.ApplyHoverColorTransition(btn)
	kit.ApplyTouchPressScale(btn, 0.94, d.still)
	return btn.Children(func() { o.icon.StandardView(s.Color{}) })
}

// acts starts something with the tree where the reader is in it.
func (d *tree) acts(kind explorerActionKind) func() {
	return func() {
		blk := d.blk()
		startExplorerAction(d.ep, kind, d.ex.explorerActionTargetDir(&blk, d.ep, d.ep.root), "", "", kind == explorerActionNewFolder)
	}
}

func (d *tree) acting(kind explorerActionKind) func() bool {
	return func() bool { return d.ep.action.kind == kind }
}

// hidden is about whether files hidden by their names show.
func (d *tree) hidden() (shown func() bool, label func() string, toggle func()) {
	shown = live.Of(func() bool { return d.blk().ExplorerShowHidden })
	label = func() string {
		if shown() {
			return d.tx.ExplorerHideHidden()
		}
		return d.tx.ExplorerShowHidden()
	}
	return shown, label, func() {
		d.ex.host.ToggleExplorerShowHidden(d.id)
		d.ep.search.lastQuery = ""
		d.ep.dataRev++
	}
}

func (d *tree) reveal(path string) {
	if d.ex.host.RuntimeReady() {
		go mygo.Shell.ShowItemInFolder(path)
	}
}

func (d *tree) desktopActions() {
	ex, ep, p, tx, menus := d.ex, d.ep, d.p, d.tx, &d.ep.menus
	tight := live.Of(func() bool { return d.paneW() < 340 })
	ui.Row().Key("explorer-actions-"+d.id).Style(s.NoShrink(true), s.Gap(2), s.When(tight, s.Gap(1))).Children(func() {
		d.tool(tool{key: "explorer-new-file-" + d.id, icon: kit.NewFileIcon, label: tx.ExplorerNewFile, on: d.acting(explorerActionNewFile), click: d.acts(explorerActionNewFile)})
		d.tool(tool{key: "explorer-new-folder-" + d.id, icon: kit.NewFolderIcon, label: tx.ExplorerNewFolder, on: d.acting(explorerActionNewFolder), click: d.acts(explorerActionNewFolder)})
		d.sortMenu(d.tool(tool{key: "explorer-sort-" + d.id, icon: kit.SortIcon, label: tx.ExplorerSort, on: func() bool { return menus.sortOpen }, click: func() { menus.sortOpen = !menus.sortOpen }}))
		shown, label, toggle := d.hidden()
		ui.Show(shown, func() {
			d.tool(tool{key: "explorer-hidden-" + d.id, icon: kit.EyeSlashIcon, label: label, on: shown, click: toggle})
		}, func() {
			d.tool(tool{key: "explorer-hidden-" + d.id, icon: kit.EyeIcon, label: label, on: shown, click: toggle})
		})
		live.Show(func() bool { return !tight() }, func() {
			d.tool(tool{key: "explorer-collapse-" + d.id, icon: kit.CollapseAllIcon, label: tx.ExplorerCollapseAll, click: func() { ex.collapseAllExplorerDirs(d.id, ep) }})
		})
		asking := kit.LoadingLasts(func() bool { return ep.asking > 0 })
		d.lights(ui.ButtonBase().Key("explorer-refresh-"+d.id).Label(tx.ExplorerRefresh()).
			Style(s.Width(24), s.Height(24), s.Radius(6), s.NoShrink(true)).OnClick(func() { ex.refreshExplorerPane(d.id) })).Children(func() {
			ui.Show(asking, func() { kit.RenderPixelOrbitSpinner(14, d.t.Dark, p, d.still) }, func() { kit.RefreshIcon.StandardView(p.Muted) })
		})
		live.Show(func() bool { return d.paneW() >= explorerSplitMinPaneW }, func() {
			d.tool(tool{
				key: "explorer-toggle-preview-", icon: kit.SidebarIcon, label: tx.ExplorerTogglePreview,
				on: func() bool { return !ep.split.previewDisabled }, click: func() { ep.split.previewDisabled = !ep.split.previewDisabled },
			})
		})
		if ex.host.CanOpenInLocalHostShell(ep.serverID) {
			d.tool(tool{key: "explorer-reveal-" + d.id, icon: kit.FolderIcon, label: tx.ExplorerRevealRoot, click: func() { d.reveal(ep.root) }})
		}
	})
}

func (d *tree) touchActions() {
	ex, ep, tx, menus := d.ex, d.ep, d.tx, &d.ep.menus
	ui.Row().Key("explorer-touch-actions-"+d.id).Style(s.NoShrink(true), s.Gap(4)).Children(func() {
		d.tool(tool{key: "explorer-t-newfile-" + d.id, icon: kit.NewFileIcon, label: tx.ExplorerNewFile, on: d.acting(explorerActionNewFile), click: d.acts(explorerActionNewFile)})
		d.sortMenu(d.tool(tool{key: "explorer-t-sort-" + d.id, icon: kit.SortIcon, label: tx.ExplorerSort, on: func() bool { return menus.sortOpen }, click: func() { menus.sortOpen = !menus.sortOpen }}))
		more := d.tool(tool{key: "explorer-t-more-" + d.id, icon: kit.RDMoreIcon, label: tx.ExplorerMoreActions, on: func() bool { return menus.moreOpen }, click: func() { menus.moreOpen = !menus.moreOpen }})
		kit.AnchoredPopover("explorer-t-more-pop-"+d.id, more, live.Field(func() *bool { return &menus.moreOpen }), 224, d.surf, func() {
			d.menuRow("t-newfolder", kit.NewFolderIcon, tx.ExplorerNewFolder, nil, d.acts(explorerActionNewFolder))
			then := func(act func()) func() {
				return func() {
					act()
					menus.moreOpen = false
				}
			}
			shown, label, toggle := d.hidden()
			ui.Show(shown, func() { d.menuRow("t-hidden", kit.EyeSlashIcon, label, shown, then(toggle)) }, func() { d.menuRow("t-hidden", kit.EyeIcon, label, nil, then(toggle)) })
			d.menuRow("t-collapse", kit.CollapseAllIcon, tx.ExplorerCollapseAll, nil, then(func() { ex.collapseAllExplorerDirs(d.id, ep) }))
			d.menuRow("t-refresh", kit.RefreshIcon, tx.ExplorerRefresh, nil, then(func() { ex.refreshExplorerPane(d.id) }))
		})
	})
}

// menuRow is a choice in a menu of the header.
func (d *tree) menuRow(key string, icon kit.IconRef, label func() string, on func() bool, click func()) {
	btn := ui.ButtonBase().Key("exp-pop-act-"+key+"-"+d.id).Label(live.Of(label)).Style(s.Width(s.Fill), s.Justify(s.Start), s.TextColor(d.p.Text))
	kit.StyleThreadDetailsRow(btn, kit.ThreadDetailsRowOpts{Palette: d.p, Surface: d.surf, Active: on, MinHeight: 30})
	tone := d.p.Muted
	if on != nil {
		btn.Style(kit.Holds(on, s.TextColor(d.p.Accent)))
		tone = s.Color{}
	}
	btn.OnClick(click).Children(func() {
		icon.StandardView(tone)
		line(live.Of(label), kit.FontBody, s.Grow(1), s.MinWidth(0))
	})
}

func (d *tree) sortMenu(anchor ui.Element) {
	p, ep, menus := d.p, d.ep, &d.ep.menus
	kit.AnchoredPopover("explorer-sort-pop-"+d.id, anchor, live.Field(func() *bool { return &menus.sortOpen }), 210, d.surf, func() {
		for _, mode := range []explorerSortMode{sortNameAsc, sortNameDesc, sortModifiedDesc, sortSizeDesc, sortTypeAsc} {
			label, on := explorerSortLabel(d.tx, mode), live.Of(func() bool { return ep.sortMode == mode })
			btn := ui.ButtonBase().Key("exp-sort-opt-"+strconv.Itoa(int(mode))+"-"+d.id).Label(label).AccessSelected(on).
				Style(s.Width(s.Fill), s.Justify(s.Start), s.TextColor(p.Text))
			kit.StyleThreadDetailsRow(btn, kit.ThreadDetailsRowOpts{Palette: p, Surface: d.surf, Active: on, MinHeight: 28})
			btn.Style(kit.Holds(on, s.TextColor(p.Accent))).OnClick(func() {
				ep.sortMode = mode
				ep.dataRev++
				menus.sortOpen = false
			}).Children(func() {
				line(label, kit.FontLabel, s.Grow(1), s.MinWidth(0))
				ui.Show(on, func() { kit.CheckIcon.StandardView(p.Accent) })
			})
		}
	})
}

func (d *tree) searchBar() {
	ex, ep, p, tx := d.ex, d.ep, d.p, d.tx
	high, size := float32(28), kit.FontLabel
	if d.touch {
		high, size = 34, kit.FontBody
	}
	ui.Row().Key("explorer-search-row-"+d.id).Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(6)).Children(func() {
		ui.Row().Key("explorer-search-box-"+d.id).Style(
			s.Grow(1), s.MinWidth(0), s.Height(high), s.Padding(0, 8), s.Radius(7), s.Gap(6),
			s.Background(d.surf.SegmentTrackBg), s.BorderWidth(0.5), s.BorderColor(p.Border.Alpha(0.75)),
		).Children(func() {
			kit.SearchIcon.View(13, p.Muted)
			in := kit.AsTyped(ui.TextInputBase(live.Field(func() *string { return &ep.search.query }))).Placeholder(tx.ExplorerSearchPlaceholder()).OnTextKey(func(k ui.TextKey) bool {
				switch k.Key {
				case ui.KeyEscape:
					ep.clearSearch()
					return true
				case ui.KeyDown:
					return ep.stepSearchSelection(1)
				case ui.KeyUp:
					return ep.stepSearchSelection(-1)
				case ui.KeyEnter:
					if at := ep.foundSelected(); at >= 0 {
						ex.openFound(d.id, ep, ep.search.entries[at], opening{beside: d.beside()})
						return true
					}
				}
				return false
			})
			kit.FocusWanted(in, &ep.search.focused, func() string { return ep.search.query })
			in.Key("explorer-search-in-"+d.id).Label(tx.ExplorerSearchPlaceholder()).
				Style(s.Grow(1), s.MinWidth(0), d.uiFont(), s.FontSize(size), s.TextColor(p.Text), s.PlaceholderColor(p.Tertiary))
			live.Show(func() bool { return ep.search.query != "" }, func() {
				ui.ButtonBase().Key("explorer-search-clear-"+d.id).Label(tx.ExplorerClearSearch()).
					Style(s.Width(18), s.Height(18), s.Radius(9), s.NoShrink(true), kit.Hovered(s.Background(p.Hover))).
					OnClick(ep.clearSearch).Children(func() { kit.CloseIcon.View(11, p.Muted) })
			})
		})
		live.From(func() int { return len(ep.git.files) }, func(changed int) {
			if changed == 0 {
				return
			}
			label := tx.ExplorerFilterChanged(changed)
			chip := ui.ButtonBase().Key("explorer-git-filter-"+d.id).Label(label).
				Style(s.Height(high), s.Padding(0, 8), s.Radius(7), s.NoShrink(true)).OnClick(d.toggleChangedOnly)
			words := d.changedOnly(chip)
			chip.Children(func() { line(label, kit.FontCaption, s.FontWeight(kit.WeightMedium), s.TextColor(words)) })
		})
	})
}

// foundSelected is the place of the one selected among what the search found, or
// -1.
func (ep *explorerPane) foundSelected() int {
	for i, e := range ep.search.entries {
		if e.Path == ep.search.selected {
			return i
		}
	}
	return -1
}

// actionDrawer asks for the name of what is to be made or renamed, or whether
// something is to be deleted.
func (d *tree) actionDrawer() {
	ex, ep, p, tx := d.ex, d.ep, d.p, d.tx
	ui.DynamicOn(live.Of(func() int {
		if ep.action.kind == explorerActionNone {
			return 0
		}
		return ep.action.nth
	}), func(nth int) {
		if nth == 0 {
			return
		}
		act := ep.action
		deletes := act.kind == explorerActionDeleteConfirm
		ground, edge := p.SurfaceRaised, p.Accent.Alpha(0.45)
		if deletes {
			ground, edge = p.DangerContainer, p.Danger.Alpha(0.5)
		}
		submit := func() { blk := d.blk(); ex.submitExplorerAction(&blk, ep, ep.root, d.beside()) }
		leave := func() { ep.action = explorerActionState{} }
		failure := live.Of(func() string { return ep.action.errText })
		failed := func() {
			live.Show(func() bool { return failure() != "" }, func() {
				ui.Text(failure).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Danger))
			})
		}
		ui.Column().Key("explorer-action-drawer-"+d.id).Style(
			s.Width(s.Fill), s.Padding(8, 10), s.Gap(6), s.NoShrink(true), s.Background(ground), s.BorderWidth(0.5), s.BorderColor(edge),
		).Children(func() {
			if deletes {
				says := tx.ExplorerDeleteConfirm(act.targetName)
				if act.targetIsDir {
					says = tx.ExplorerDeleteConfirmDir(act.targetName)
				}
				ui.Text(says).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.DangerOnContainer))
				failed()
				ui.Row().Style(s.Gap(6)).Children(func() {
					kit.SettingsDangerButton("exp-act-del-"+d.id, p, tx.ExplorerDeleteAction()).OnClick(submit)
					kit.SettingsButton("exp-act-cancel-"+d.id, p, tx.ExplorerCancelAction()).OnClick(leave)
				})
				return
			}
			hint, does := tx.ExplorerNewFilePlaceholder(), tx.ExplorerCreateAction()
			switch act.kind {
			case explorerActionNewFolder:
				hint = tx.ExplorerNewFolderPlaceholder()
			case explorerActionRename:
				hint, does = tx.ExplorerRenamePlaceholder(), tx.ExplorerRenameAction()
			}
			if rel, ok := previewfs.RemoteRelativeSlashPath(ep.root, act.targetDir); ok && act.targetDir != "" && rel != "" {
				line(rel+"/", kit.FontCaption, d.monoFont(), s.TextColor(p.Muted))
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				kit.AsTyped(ui.TextInputBase(live.Field(func() *string { return &ep.action.input }))).Placeholder(hint).OnTextKey(func(k ui.TextKey) bool {
					switch k.Key {
					case ui.KeyEnter:
						submit()
					case ui.KeyEscape:
						leave()
					default:
						return false
					}
					return true
				}).AutoFocus().Key("exp-act-in-"+d.id).Label(hint).Style(
					s.Grow(1), s.MinWidth(0), s.Height(26), s.Padding(0, 8), s.Radius(6), s.Background(p.Pane), s.BorderWidth(1), s.BorderColor(p.Accent.Alpha(0.6)),
					d.uiFont(), s.FontSize(kit.FontLabel), s.TextColor(p.Text), s.PlaceholderColor(p.Tertiary),
				)
				kit.SettingsPrimaryButton("exp-act-sub-"+d.id, p, does).OnClick(submit)
				kit.SettingsButton("exp-act-cancel-"+d.id, p, tx.ExplorerCancelAction()).OnClick(leave)
			})
			failed()
		})
	})
}

// body has the tree, or what a search found, and beside it the file chosen where
// there is room.
func (d *tree) body() {
	ep, p := d.ep, d.p
	width := live.Of(func() float32 {
		wide := ep.split.treeWidth
		if wide <= 0 {
			wide = explorerSplitDefaultTree
		}
		return min(d.widest(), max(explorerSplitMinTree, wide))
	})
	ui.Row().Key("explorer-split-"+d.id).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.MinWidth(0), s.Align(s.Stretch)).Children(func() {
		ui.Column().Key("explorer-split-left-"+d.id).Style(s.MinHeight(0), s.MinWidth(0), live.Style(func() s.Attr {
			if d.beside() {
				return s.Of(s.Width(width()), s.NoShrink(true))
			}
			return s.Grow(1)
		})).Children(func() { live.Show(d.searching, d.found, d.files) })
		live.Show(d.beside, func() {
			held := ui.NewSignal(false)
			grip := d.divider(width, held)
			over := kit.Over(grip)
			ui.Box().Key("explorer-split-line-"+d.id).Style(s.Width(1), s.NoShrink(true), s.Background(func() s.Color {
				if held.Get() || over() {
					return p.Accent.Alpha(0.65)
				}
				return kit.SplitDividerColor(0, d.t.Dark, p)
			}))
			ui.Column().Key("explorer-split-right-"+d.id).Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.MinHeight(0)).Children(func() {
				d.preview(func() float32 { return max(200, d.paneW()-width()-1) })
			})
		})
	})
}

// widest is how wide the tree may be and leave room for the file beside it.
func (d *tree) widest() float32 {
	return min(explorerSplitMaxTree, max(explorerSplitMinTree, d.paneW()-280))
}

// divider is dragged to share the room between the tree, as wide as width, and
// the file beside it. A double click brings back how it is at first.
func (d *tree) divider(width func() float32, held *ui.Signal[bool]) ui.Element {
	to := func(w float32) { d.ep.split.treeWidth = min(d.widest(), max(explorerSplitMinTree, w)) }
	let := func() {
		if held.Peek() {
			held.Set(false)
			kit.ClearWorkspaceResizePhase()
		}
	}
	ui.OnCleanup(let)
	var from, start float32
	return ui.Box().Key("explorer-split-grip-"+d.id).Role(ui.RoleSplitter).Focusable().DragAxis(s.Horizontal).Style(
		s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Width(dividerWidth), s.ZIndex(6), s.Cursor(s.CursorResizeEW),
		s.Left(func() float32 { return width() - dividerWidth/2 }),
	).OnPointer(func(ev ui.PointerEvent) {
		switch {
		case ev.Kind == ui.PointerRelease || ev.Kind == ui.PointerCancel:
			let()
		case ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks == 2:
			to(explorerSplitDefaultTree)
		case ev.Kind == ui.PointerPress && ev.Button == 0:
			held.Set(true)
			from, start = width(), ev.Window.X
			kit.SetPointerDragShield(kit.ResizeAxisHorizontal)
		case ev.Kind == ui.PointerMove && held.Peek():
			to(from + ev.Window.X - start)
			kit.SetWorkspaceResizePhase(kit.ResizeAxisHorizontal)
		}
	})
}

// preview is what is beside the tree: the file chosen in it, or what there is to
// see in the folder.
func (d *tree) preview(width func() float32) {
	inline := inlinePreviewBlockID(d.id)
	live.Show(func() bool { fp := d.ex.previews[inline]; return fp == nil || fp.path == "" }, func() { d.overview(width) }, func() {
		d.ex.renderPreview(previewOpts{
			PaneOpts: PaneOpts{Theme: d.t, Palette: d.p, BlockID: d.id, PaneW: width}, key: inline,
			beside: &besideTree{
				pin: func() {
					if fp := d.ex.previews[inline]; fp != nil {
						d.ex.openExplorerFile(d.id, d.ep, fp.path, opening{beside: true, tab: true})
					}
				},
				toggleTree: func() { d.ep.split.previewDisabled = !d.ep.split.previewDisabled },
			},
		})
	})
}

// files is the tree itself.
func (d *tree) files() {
	ex, ep := d.ex, d.ep
	type nothing struct{ is, onlyChanged bool }
	live.From(func() nothing { return nothing{len(d.rows()) == 0, ep.git.onlyChanged} }, func(at nothing) {
		if at.is {
			d.noFiles(at.onlyChanged)
			return
		}
		high := float32(explorerRowHeight)
		if d.touch {
			high = explorerTouchRowHeight
		}
		list := live.Rows(d.rows, func(r explorerRow) string { return r.Key }, func(_ string, now func() explorerRow, at ui.ListRow) { d.row(now, at) }).
			RowHeight(high).Select(live.Field(func() *string { return &ep.selected })).
			SelectionColor(d.p.AccentContainer).SelectionTextColor(d.p.AccentOnContainer).
			RowLabel(rowName).
			Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0))
		if d.touch {
			list.RowStyle(s.Radius(8)).Style(s.Padding(3, 6))
			list.PullToRefresh(live.Field(func() *bool { return &ep.refreshing }), func() {
				ex.refreshExplorerPane(d.id)
				ep.refreshing = ep.asking > 0
			})
		}
		live.Sync(func() {
			if !ep.showSelected {
				return
			}
			ep.showSelected = false
			if at := slices.IndexFunc(d.rows(), func(r explorerRow) bool { return r.Key == ep.selected }); at >= 0 {
				list.ScrollTo(at, s.Center)
			}
		})
		list.Key("explorer-list-" + d.id).TrackScroll(ep.scroll).FocusRing(false).
			OnKey(func(k ui.KeyEvent) bool { return ex.treeKey(d.id, ep, d.beside(), k) })
	})
}

// rowName is the name of the file or folder whose row has key.
func rowName(key string) string {
	path, _ := strings.CutPrefix(key, "e:")
	return kit.RemotePathBase(path)
}

func (d *tree) noFiles(onlyChanged bool) {
	ep := d.ep
	var act func()
	switch {
	case onlyChanged:
		act = func() {
			kit.RenderPreviewShellButton(d.p, "explorer-all-files-"+d.id, kit.GitIcon, d.tx.ExplorerFilterAll(), d.toggleChangedOnly)
		}
	case d.ex.host.CanOpenInLocalHostShell(ep.serverID):
		act = func() {
			kit.RenderPreviewShellButton(d.p, "explorer-reveal-empty-"+d.id, kit.FolderIcon, d.tx.ExplorerRevealRoot(), func() { d.reveal(ep.root) })
		}
	}
	kit.RenderFilePreviewEmptyCard(d.p, kit.IconRef{}, d.tx.ExplorerNoFiles(), pathfmt.ShortenHome(ep.root), act)
}

const (
	// selectionRuns is how soon after another a change of the selection is one
	// of many, as with an arrow key held down. selectionRests is how long the
	// selection then has to stay before its file opens.
	selectionRuns  = 150 * time.Millisecond
	selectionRests = 100 * time.Millisecond
)

// passingSelection tells the files that arrow keys only pass.
type passingSelection struct {
	path         string
	moved, opens time.Time
}

// left is how much longer path has to stay selected before it opens.
func (ps *passingSelection) left(now time.Time, path string) time.Duration {
	if ps.path != path {
		ps.opens = now
		if now.Sub(ps.moved) < selectionRuns {
			ps.opens = now.Add(selectionRests)
		}
		ps.path, ps.moved = path, now
	}
	return ps.opens.Sub(now)
}

func (d *tree) footer() {
	ep, p, tx := d.ep, d.p, d.tx
	d.hairline(0.85)
	look := s.Of(s.MinHeight(24), s.Padding(4, 12))
	if d.touch {
		look = s.Of(s.MinHeight(30), s.Padding(5, 12, 7, 12))
	}
	dot := func() { line("·", kit.FontCaption, s.TextColor(p.Tertiary)) }
	ui.Row().Key("explorer-footer-"+d.id).Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(8), look).Children(func() {
		live.Show(d.searching, func() {
			line(live.Of(func() string {
				if ep.search.searching {
					return tx.ExplorerLoading()
				}
				return tx.ExplorerSearchMatches(len(ep.search.entries))
			}), kit.FontCaption, s.TextColor(p.Muted), s.FontFeatures("tnum"))
			live.Show(func() bool { return ep.search.truncated }, func() {
				dot()
				line(tx.ExplorerSearchTruncated(), kit.FontCaption, s.TextColor(p.Warning))
			})
		}, func() {
			line(live.Of(func() string {
				return tx.ExplorerEntries(explorerVisibleEntryCount(ep.dir(ep.root), d.blk().ExplorerShowHidden))
			}), kit.FontCaption, s.TextColor(p.Muted), s.FontFeatures("tnum"))
			chosen := live.Of(func() string {
				if path := d.blk().ExplorerSelectedPath; path != "" {
					if rel, ok := previewfs.RemoteRelativeSlashPath(ep.root, path); ok {
						return rel
					}
				}
				return ""
			})
			live.Show(func() bool { return chosen() != "" }, func() {
				dot()
				line(chosen, kit.FontCaption, d.monoFont(), s.TextColor(p.Muted), s.MinWidth(0))
			})
			ui.Box().Style(s.Grow(1))
			if !d.touch {
				line(live.Of(func() string { return explorerSortLabel(tx, ep.sortMode) }), kit.FontCaption, s.TextColor(p.Tertiary))
			}
		})
	})
}

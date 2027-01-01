package explorer

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/previewfs"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func explorerGitStatusColor(p kit.Palette, status string) s.Color {
	switch status {
	case "A", "U":
		return p.Success
	case "D":
		return p.Danger
	case "R":
		return p.Accent
	case "M":
		return p.Warning
	default:
		return p.Muted
	}
}

// whileChosen is a color of a row, which is another one while the row is the one
// chosen.
func whileChosen(at ui.ListRow, chosen, otherwise s.Color) func() s.Color {
	return func() s.Color {
		if at.Selected() {
			return chosen
		}
		return otherwise
	}
}

// hovers lights a row under the pointer, but for the one chosen.
func (d *tree) hovers(row ui.Element, at ui.ListRow) (over func() bool) {
	over = kit.Over(at.Element())
	row.Style(s.Background(func() s.Color {
		if over() && !at.Selected() {
			return d.p.Hover
		}
		return s.Transparent
	}))
	return over
}

// clicks has a click on a row open what it stands for, and a second one open it
// in a tab of its own.
func (d *tree) clicks(row ui.Element, open func(how opening)) {
	twice := false
	row.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress && ev.Button == 0 {
			twice = ev.Clicks == 2
		}
	})
	row.OnClick(func() { open(opening{beside: d.beside(), tab: twice}) })
}

// row is an entry of a folder that is open in the tree, or what there is to say
// of the folder.
func (d *tree) row(now func() explorerRow, at ui.ListRow) {
	ex, ep := d.ex, d.ep
	type fixed struct {
		kind          explorerRowKind
		name, message string
		depth         int
		isDir, hidden bool
	}
	entry := live.Read(func() bool { return now().Kind == rowEntry })
	if entry {
		live.Sync(func() { d.lookAhead(now()) })
		row := at.Element()
		d.clicks(row, func(how opening) {
			kit.PlayTouchHapticSelection()
			ex.openRow(d.id, ep, now(), how)
		})
		row.ContextMenu(func(menu *ui.Menu) {
			r := now()
			d.fileMenu(menu, treeFile{path: r.Path, name: r.Name, relPath: r.RelPath, isDir: r.IsDir})
		})
	}
	high, size := float32(explorerRowHeight), kit.FontLabel
	if d.touch {
		high, size = explorerTouchRowHeight, kit.FontReading
	}
	live.From(func() fixed { r := now(); return fixed{r.Kind, r.Name, r.Message, r.Depth, r.IsDir, r.Hidden} }, func(f fixed) {
		row := ui.Row().Style(s.Width(s.Fill), s.Height(high), s.Padding(0, 10, 0, 8), s.Gap(5), s.MinWidth(0))
		var over func() bool
		if entry && !d.touch {
			over = d.hovers(row, at)
		}
		if f.kind == rowLoading {
			kit.ShowLoadingLate(row)
		}
		row.Children(func() {
			for range min(f.depth, 8) {
				ui.Row().Style(s.Width(14), s.Height(s.Fill), s.NoShrink(true), s.PaddingLeft(6)).Children(func() {
					ui.Box().Style(s.Width(1), s.Height(s.Fill), s.Background(d.p.Border.Alpha(0.32)))
				})
			}
			if f.isDir {
				kit.RenderFoldChevron(12, 0.70, live.Of(func() bool { return d.open(now().Path) }), whileChosen(at, d.p.Accent, d.p.Muted))
			} else {
				ui.Box().Style(s.Width(12), s.NoShrink(true))
			}
			d.rowIcon(f.kind, now, at)
			tone := d.p.Text
			switch {
			case !entry:
				tone = d.p.Tertiary
			case f.hidden:
				tone = d.p.Muted
			}
			ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0)).Children(func() {
				line(f.name, size, d.uiFont(), s.TextColor(whileChosen(at, d.p.AccentOnContainer, tone)), s.FontWeight(kit.WeightRegular), s.When(at.Selected, s.FontWeight(kit.WeightMedium)))
				if f.kind == rowError && f.message != "" {
					line(f.message, kit.FontMicro, s.TextColor(d.p.Danger))
				}
			})
			if entry {
				d.rowFacts(now, at, over)
			}
		})
	})
}

func (d *tree) open(path string) bool { return d.blk().ExplorerExpanded[path] }

func (d *tree) rowIcon(kind explorerRowKind, now func() explorerRow, at ui.ListRow) {
	switch kind {
	case rowError:
		kit.StatusErrorIcon.StandardView(d.p.Danger)
	case rowLoading, rowEmpty, rowTruncated:
		ui.Box().Style(s.Width(kit.UIIconSize), s.Height(kit.UIIconSize), s.NoShrink(true))
	default:
		d.fileIcon(live.Of(func() treeFile { r := now(); return treeFile{path: r.Path, isDir: r.IsDir, open: d.open(r.Path)} }), at)
	}
}

// fileIcon is the icon of a file or a folder in a row.
func (d *tree) fileIcon(of func() treeFile, at ui.ListRow) {
	ui.DynamicOn(of, func(f treeFile) {
		icon, tint := kit.FileTreeIconSpec(f.path, f.isDir, f.open, d.t.Dark, d.p)
		icon.StandardView(whileChosen(at, d.p.Accent, tint))
	})
}

// gitMark says at the end of a row what Git says of its file, or that something
// in the folder changed.
func (d *tree) gitMark(of func() (status string, dirty bool)) {
	type mark struct {
		status string
		dirty  bool
	}
	ui.DynamicOn(live.Of(func() mark { status, dirty := of(); return mark{status, dirty} }), func(m mark) {
		switch {
		case m.dirty:
			kit.RenderStatusDot(6, d.p.Warning)
		case m.status != "":
			line(m.status, kit.FontCaption, d.monoFont(), s.FontWeight(kit.WeightStrong), s.TextColor(explorerGitStatusColor(d.p, m.status)), s.NoShrink(true))
		}
	})
}

// rowFacts are what the end of a row says of the entry, or what there is to do
// with it while over holds, which is nil for a finger.
func (d *tree) rowFacts(now func() explorerRow, at ui.ListRow, over func() bool) {
	d.gitMark(func() (string, bool) { r := now(); return r.GitStatus, r.DirDirty })
	quiet := whileChosen(at, d.p.AccentOnContainer.Alpha(0.75), d.p.Tertiary)
	number := func(says func() string) {
		line(live.Of(says), kit.FontCaption, d.monoFont(), s.TextColor(quiet), s.FontFeatures("tnum"), s.NoShrink(true))
	}
	facts := func() {
		live.Show(func() bool { return now().IsDir }, func() {
			live.Show(func() bool { return now().ChildCount > 0 }, func() { number(func() string { return strconv.Itoa(now().ChildCount) }) })
		}, func() {
			changed := live.Of(func() string { return explorerFormatCompactTime(now().ModTime, time.Now()) })
			live.Show(func() bool { return changed() != "" && d.treeWide() }, func() {
				line(changed, kit.FontMicro, s.TextColor(d.p.Tertiary), s.NoShrink(true))
			})
			number(func() string { return kit.FormatByteSize(now().Size) })
		})
	}
	if over == nil {
		facts()
		return
	}
	ui.Show(over, func() { d.rowActions(now) }, facts)
}

// treeWide reports whether rows have room for when a file changed.
func (d *tree) treeWide() bool {
	wide := d.paneW()
	if d.beside() && d.ep.split.treeWidth > 0 {
		wide = d.ep.split.treeWidth
	}
	return wide >= 420
}

func (d *tree) rowActions(now func() explorerRow) {
	ex, ep, tx := d.ex, d.ep, d.tx
	act := func(key string, icon kit.IconRef, label string, click func()) {
		ui.ButtonBase().Key(key).Label(label).Style(s.Width(20), s.Height(20), s.Radius(5), kit.Hovered(s.Background(d.p.Hover))).
			OnClick(click).Children(func() { icon.View(12, d.p.Muted) })
	}
	ui.Row().Style(s.NoShrink(true), s.Gap(2)).Children(func() {
		live.Show(func() bool { return now().IsDir }, func() {
			act("exp-hv-newf", kit.NewFileIcon, tx.ExplorerNewFile(), func() { startExplorerAction(ep, explorerActionNewFile, now().Path, "", "", false) })
		}, func() {
			live.Show(d.beside, func() {
				act("exp-hv-tab", kit.ExternalOpenIcon, tx.ExplorerOpenInTab(), func() { ex.openExplorerFile(d.id, ep, now().Path, opening{beside: true, tab: true}) })
			})
		})
		live.Show(func() bool { return ex.host.CanAddToChat(d.id) }, func() {
			act("exp-hv-chat", kit.AddIcon, tx.AgentAddToChat(), func() { d.addToChat(now().Path, now().IsDir) })
		})
	})
}

func (d *tree) addToChat(path string, isDir bool) {
	d.ex.host.AddToChat(d.id, kit.TextSelectionSource{Kind: "file", FilePath: path, ServerID: d.ep.serverID, IsDir: isDir}, "")
}

// lookAhead asks for the closed folders on screen, all that the frame brings.
func (d *tree) lookAhead(r explorerRow) {
	ep := d.ep
	if r.IsDir && !d.open(r.Path) && ep.folderOnScreen(d.ex, r) && !ep.gathers {
		ep.gathers = true
		ui.Current().Post(func() {
			ep.gathers = false
			ep.fetchAhead(d.ex)
		})
	}
}

// treeFile is a file or folder that a menu or an icon is for.
type treeFile struct {
	path, name, relPath string
	isDir, open         bool
}

func (d *tree) fileMenu(menu *ui.Menu, f treeFile) {
	ex, ep, tx, c := d.ex, d.ep, d.tx, ui.Current()
	start := func(kind explorerActionKind, dir string) func() {
		return func() { startExplorerAction(ep, kind, dir, "", "", kind == explorerActionNewFolder) }
	}
	change := func(kind explorerActionKind) func() {
		return func() { startExplorerAction(ep, kind, explorerParentDir(f.path), f.path, f.name, f.isDir) }
	}
	if !f.isDir && d.beside() {
		menu.Item(tx.ExplorerOpenInTab()).OnClick(func() { ex.openExplorerFile(d.id, ep, f.path, opening{beside: true, tab: true}) })
	}
	if ex.host.CanAddToChat(d.id) {
		menu.Item(tx.AgentAddToChat()).OnClick(func() { d.addToChat(f.path, f.isDir) })
	}
	if f.isDir {
		menu.Item(tx.ExplorerNewFile()).OnClick(start(explorerActionNewFile, f.path))
		menu.Item(tx.ExplorerNewFolder()).OnClick(start(explorerActionNewFolder, f.path))
	} else {
		listItems(menu, ex.host.FileSaveItems(ep.serverID, f.path))
		menu.Item(tx.ExplorerNewFile()).OnClick(start(explorerActionNewFile, cmp.Or(explorerParentDir(f.path), ep.root)))
	}
	menu.Item(tx.AgentCopyPath()).OnClick(func() { c.WriteClipboard(f.path) })
	if f.relPath != "" {
		menu.Item(tx.ExplorerCopyRelPath()).OnClick(func() { c.WriteClipboard(f.relPath) })
	}
	menu.Item(tx.ExplorerRename()).OnClick(change(explorerActionRename))
	menu.Item(tx.ExplorerDelete()).OnClick(change(explorerActionDeleteConfirm))
	if ex.host.CanOpenInLocalHostShell(ep.serverID) {
		menu.Item(tx.FilePreviewRevealInFinder()).OnClick(func() { d.reveal(f.path) })
	}
}

// found is what a search found.
func (d *tree) found() {
	ep := d.ep
	type stage struct {
		waits  bool
		detail string
		any    bool
	}
	live.From(func() stage {
		if len(ep.search.entries) > 0 {
			return stage{any: true}
		}
		return stage{waits: ep.search.searching, detail: cmp.Or(ep.search.errText, ep.search.query)}
	}, func(at stage) {
		switch {
		case at.any:
			d.foundList()
		case at.waits:
			d.loading("exp-search-loading-", 16)
		default:
			kit.RenderFilePreviewEmptyCard(d.p, kit.SearchIcon, d.tx.ExplorerSearchNoMatches(), at.detail, func() {
				kit.RenderPreviewShellButton(d.p, "exp-search-reset-"+d.id, kit.CloseIcon, d.tx.ExplorerClearSearch(), ep.clearSearch)
			})
		}
	})
}

func (d *tree) foundList() {
	ep := d.ep
	high := float32(34)
	if d.touch {
		high = 48
	}
	list := live.List(func() []kongrpc.FSSearchEntry { return ep.search.entries }, func(e kongrpc.FSSearchEntry) string { return e.Path }, func(e kongrpc.FSSearchEntry, at ui.ListRow) {
		row := ui.Row().Style(s.Width(s.Fill), s.Height(high), s.Padding(0, 10), s.Gap(8), s.MinWidth(0))
		if !d.touch {
			d.hovers(row, at)
		}
		quiet := whileChosen(at, d.p.AccentOnContainer.Alpha(0.75), d.p.Tertiary)
		row.Children(func() {
			d.fileIcon(live.Just(treeFile{path: e.Path, isDir: e.IsDir}), at)
			ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0)).Children(func() {
				line(e.Name, kit.FontLabel, d.uiFont(), s.FontWeight(kit.WeightMedium), s.TextColor(whileChosen(at, d.p.AccentOnContainer, d.p.Text)))
				if dir := strings.ReplaceAll(kit.RemotePathDir(e.RelPath), "\\", "/"); dir != "" && dir != "." && dir != "/" {
					line(dir, kit.FontMicro, d.monoFont(), s.TextColor(quiet))
				}
			})
			d.gitMark(func() (string, bool) { return ep.gitEntryStatus(e.Path, e.IsDir) })
			if !e.IsDir {
				line(kit.FormatByteSize(e.Size), kit.FontCaption, d.monoFont(), s.TextColor(quiet), s.FontFeatures("tnum"), s.NoShrink(true))
			}
		})
		d.foundClicks(at, e)
	}).RowHeight(high).Select(live.Field(func() *string { return &ep.search.selected })).
		SelectionColor(d.p.AccentContainer).SelectionTextColor(d.p.AccentOnContainer).RowLabel(kit.RemotePathBase).
		Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0))
	live.Sync(func() {
		if at := ep.foundSelected(); ep.search.show && at >= 0 {
			list.ScrollTo(at, s.Center)
		}
		ep.search.show = false
	})
	list.Key("explorer-search-list-" + d.id).FocusRing(false)
}

// foundClicks is what presses do to a row of the search.
func (d *tree) foundClicks(at ui.ListRow, e kongrpc.FSSearchEntry) {
	row := at.Element()
	d.clicks(row, func(how opening) { d.ex.openFound(d.id, d.ep, e, how) })
	row.ContextMenu(func(menu *ui.Menu) {
		d.fileMenu(menu, treeFile{path: e.Path, name: e.Name, relPath: e.RelPath, isDir: e.IsDir})
	})
}

// keyFiles are the files that say the most about a project, in this order.
var keyFiles = []string{"README.md", "AGENTS.md", "CLAUDE.md", "PRODUCT.md", "DESIGN.md", "package.json", "go.mod", "Cargo.toml", "pyproject.toml", "Makefile"}

// folderFacts are what there is to see in a folder.
type folderFacts struct {
	files, folders, changed int
	key                     []string // paths
	changes                 []folderChange
}

type folderChange struct{ rel, status string }

func (d *tree) facts() folderFacts {
	var f folderFacts
	hidden := d.blk().ExplorerShowHidden
	if data := d.ep.dir(d.ep.root); data != nil {
		var key []explorerEntry
		for _, e := range data.Entries {
			switch {
			case e.Hidden && !hidden:
			case e.IsDir:
				f.folders++
			default:
				f.files++
				if slices.Contains(keyFiles, e.Name) {
					key = append(key, e)
				}
			}
		}
		slices.SortStableFunc(key, func(a, b explorerEntry) int {
			return slices.Index(keyFiles, a.Name) - slices.Index(keyFiles, b.Name)
		})
		for _, e := range key {
			f.key = append(f.key, e.Path)
		}
	}
	changed := slices.Sorted(maps.Keys(d.ep.git.files))
	f.changed = len(changed)
	for _, rel := range changed[:min(len(changed), 8)] {
		f.changes = append(f.changes, folderChange{rel, d.ep.git.files[rel]})
	}
	return f
}

// overview is what there is to see in the folder while no file of it is chosen.
func (d *tree) overview(width func() float32) {
	p, tx, root := d.p, d.tx, d.ep.root
	badge := func(ground, edge, words s.Color, says string) {
		kit.AgentReqPillBadge(ground, edge, words, says, false)
	}
	ui.ScrollView().Key("exp-overview-scroll-"+d.id).Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0)).Children(func() {
		ui.Column().Key("exp-overview-col-"+d.id).Style(s.Width(s.Fill), s.Padding(24), s.Gap(18), s.NoShrink(true), s.When(func() bool { return width() > 560 }, s.MaxWidth(640))).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
				ui.Row().Style(s.Width(40), s.Height(40), s.Radius(10), s.Justify(s.Center), s.NoShrink(true), s.Background(p.AccentContainer)).
					Children(func() { kit.FolderOpenIcon.StandardView(p.Accent) })
				ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(2)).Children(func() {
					line(previewfs.RemotePathBase(root), kit.FontTitle, d.uiFont(), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
					line(pathfmt.ShortenHome(root), kit.FontCaption, d.monoFont(), s.TextColor(p.Muted))
				})
			})
			live.From(d.facts, func(f folderFacts) {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true)).Children(func() {
					badge(p.SurfaceRaised, p.Border.Alpha(0.7), p.Muted, tx.ExplorerOverviewFolders(f.folders))
					badge(p.SurfaceRaised, p.Border.Alpha(0.7), p.Muted, tx.ExplorerOverviewFiles(f.files))
					if f.changed > 0 {
						badge(p.Warning.Alpha(0.14), p.Warning.Alpha(0.35), p.Warning, tx.ExplorerOverviewModified(f.changed))
					}
				})
				if len(f.key) > 0 {
					d.overviewTitle(tx.ExplorerOverviewQuickOpen())
					ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true)).Children(func() {
						for _, path := range f.key {
							d.quickOpen(path)
						}
					})
				}
				if len(f.changes) > 0 {
					d.overviewTitle(tx.ExplorerOverviewChanges())
					ui.Column().Style(s.Width(s.Fill), s.Radius(10), s.Background(p.SurfaceRaised), s.BorderWidth(0.5), s.BorderColor(p.Border.Alpha(0.7))).Children(func() {
						for i, change := range f.changes {
							if i > 0 {
								d.hairline(0.45)
							}
							d.changedFile(change)
						}
					})
				}
			})
			ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Radius(8), s.Gap(4), s.Background(p.SurfaceSubtle.Alpha(0.65)), s.BorderWidth(0.5), s.BorderColor(p.Border.Alpha(0.5))).Children(func() {
				ui.Text(tx.ExplorerOverviewEmptyHint()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
				ui.Text(tx.ExplorerOverviewShortcuts()).Style(d.monoFont(), s.FontSize(kit.FontCaption), s.TextColor(p.Tertiary))
			})
		})
	})
}

// opensFile has a button of the overview show a file, and gives it the menu that
// the file has in the tree, if it is still there.
func (d *tree) opensFile(btn ui.Element, path, relPath string, there bool) {
	btn.OnClick(func() {
		d.ex.revealPathInExplorer(d.id, path)
		d.ex.openExplorerFile(d.id, d.ep, path, opening{beside: true})
	})
	if there {
		btn.ContextMenu(func(menu *ui.Menu) {
			d.fileMenu(menu, treeFile{path: path, name: kit.RemotePathBase(path), relPath: relPath})
		})
	}
}

func (d *tree) quickOpen(path string) {
	p, name := d.p, kit.RemotePathBase(path)
	card := ui.ButtonBase().Key("exp-ov-quick-"+path).Label(name).Style(
		s.Height(32), s.Padding(0, 12), s.Radius(8), s.Gap(7), s.Background(p.SurfaceRaised), s.BorderWidth(0.5), s.BorderColor(p.Border.Alpha(0.75)),
		kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed)))
	kit.ApplyHoverColorTransition(card)
	d.opensFile(card, path, "", true)
	card.Children(func() {
		icon, tint := kit.FileTreeIconSpec(path, false, false, d.t.Dark, p)
		icon.StandardView(tint)
		line(name, kit.FontBody, s.FontWeight(kit.WeightMedium), s.TextColor(p.Text))
	})
}

func (d *tree) changedFile(change folderChange) {
	path := previewfs.JoinRemotePath(d.ep.git.repoRoot, change.rel)
	row := ui.ButtonBase().Key("exp-ov-git-"+change.rel).Label(change.rel).Style(
		s.Width(s.Fill), s.Height(30), s.Padding(0, 12), s.Gap(8), s.Justify(s.Start), kit.Hovered(s.Background(d.p.Hover)))
	d.opensFile(row, path, change.rel, change.status != "D")
	row.Children(func() {
		icon, tint := kit.FileTreeIconSpec(path, false, false, d.t.Dark, d.p)
		icon.StandardView(tint)
		line(change.rel, kit.FontLabel, d.monoFont(), s.TextColor(d.p.Text), s.Grow(1), s.Basis(0), s.MinWidth(0))
		line(change.status, kit.FontCaption, d.monoFont(), s.FontWeight(kit.WeightStrong), s.TextColor(explorerGitStatusColor(d.p, change.status)), s.NoShrink(true))
	})
}

func (d *tree) overviewTitle(title string) {
	line(strings.ToUpper(title), kit.FontCaption, s.FontWeight(kit.WeightStrong), s.TextColor(d.p.Tertiary), s.LetterSpacing(0.6))
}

// explorerFormatCompactTime is when a file changed, as short as a row has room for.
func explorerFormatCompactTime(at, now time.Time) string {
	if at.IsZero() {
		return ""
	}
	at = at.Local()
	switch d := now.Sub(at); {
	case d < 24*time.Hour:
		return at.Format("15:04")
	case d < 7*24*time.Hour:
		return at.Format("Mon 15:04")
	case at.Year() == now.Year():
		return at.Format("01/02")
	}
	return at.Format("2006/01/02")
}

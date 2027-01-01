package explorer

import (
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func parseMarkdownOutline(src string) []mdOutlineItem {
	if strings.TrimSpace(src) == "" {
		return nil
	}
	doc := parser.New(parser.Default)
	doc.Set(src)
	var items []mdOutlineItem
	for i := 1; i < doc.Len(); i = doc.Block(i).Next {
		b := doc.Block(i)
		if b.Kind != parser.Heading || b.Level < 1 || b.Level > 4 {
			continue
		}
		title := strings.TrimSpace(parser.PlainText(doc.Inlines(i)))
		if title == "" {
			continue
		}
		line := 1
		if b.Start > 0 && b.Start <= len(src) {
			line += strings.Count(src[:b.Start], "\n")
		}
		items = append(items, mdOutlineItem{
			level: b.Level,
			title: title,
			piece: docPieceText(doc, i),
			slug:  markdown.Slug(title),
			line:  line,
		})
	}
	return items
}

const (
	outlineListH = 340
	outlineRowH  = 26
	// outlineRowGap is between two rows.
	outlineRowGap = 2
)

// goToHeading goes to a heading, in whichever view the file shows.
func (fp *filePreviewPane) goToHeading(item mdOutlineItem) {
	fp.outline.open = false
	switch {
	case fp.isShowingDiff() || fp.showingSourceText():
		fp.diffView.diffViewMode = false
		fp.setTargetRange(item.line, 0, 0)
		fp.triggerJump()
	case fp.writesFormatted():
		fp.mdView.writing.GoToLine(item.line - 1)
	default:
		fp.mdView.jumpTo(item.slug)
	}
}

// outlineButton opens the list of the file's headings.
func (d *preview) outlineButton() {
	p, fp, label := d.p, d.fp, d.tx.FilePreviewOutline()
	open := live.Field(func() *bool { return &fp.outline.open })
	btn := d.tool(tool{key: "fp-outline-" + d.id, icon: kit.OutlineIcon, label: func() string { return label }, on: open.Get, click: func() { open.Set(!open.Peek()) }}).Tooltip(label)
	kit.AnchoredPopover("fp-outline-pop-"+d.id, btn, open, 276, d.surf, func() {
		// The headings come out of the text as it is while the list shows.
		items := live.Memo(func() []mdOutlineItem { return parseMarkdownOutline(fp.textContent) })
		live.Show(func() bool { return len(items()) == 0 }, func() {
			ui.Text(d.tx.FilePreviewOutlineEmpty()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.Padding(8, 10))
		}, func() {
			list := live.Rows(items, func(item mdOutlineItem) string { return strconv.Itoa(item.line) }, func(_ string, now func() mdOutlineItem, _ ui.ListRow) {
				d.heading(now)
			}).EstimatedRowHeight(outlineRowH + outlineRowGap).RowStyle(s.PaddingBottom(outlineRowGap))
			d.translateHeadings(items, list)
			list.TrackScroll(fp.outline.scroll).Key("fp-outline-scroll-"+d.id).
				Style(s.Width(s.Fill), s.Height(live.Of(func() float32 { return min(outlineListH, float32(len(items()))*(outlineRowH+outlineRowGap)) })))
		})
	})
}

func (d *preview) heading(now func() mdOutlineItem) {
	p, fp := d.p, d.fp
	live.From(now, func(item mdOutlineItem) {
		title := live.Of(func() string { return d.headingTitle(item) })
		look := s.Of(s.FontSize(kit.FontLabel), s.TextColor(p.Text))
		switch {
		case item.level == 1:
			look = s.Of(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
		case item.level >= 3:
			look = s.Of(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
		}
		ui.ButtonBase().Label(title).Style(s.Width(s.Fill), s.MinHeight(outlineRowH), s.Padding(4, 10, 4, float32(8+max(0, item.level-1)*12)),
			s.Radius(7), s.Gap(6), s.Justify(s.Start), kit.Hovered(s.Background(d.surf.RowHover)), s.Pressed(s.Background(p.Pressed))).
			OnClick(func() { fp.goToHeading(item) }).Children(func() {
			ui.Text(title).Style(look, s.Grow(1), s.MinWidth(0), s.SingleLine(true))
			line("L"+strconv.Itoa(item.line), kit.FontMicro, d.monoFont(), s.TextColor(p.Tertiary), s.FontFeatures("tnum"), s.NoShrink(true))
		})
	})
}

// ensureSiblings asks for the folder of the file once each time the list opens.
// What is known of it shows until then.
func (fp *filePreviewPane) ensureSiblings(ex *Controller) {
	sib, dir := &fp.siblings, explorerParentDir(fp.path)
	if dir == "" || sib.dir == dir {
		return
	}
	at := pathAt{kit.NormalizeServerID(fp.serverID), dir}
	known, _ := ex.known.look(at)
	sib.dir, sib.folder = dir, known.data
	asked := time.Now()
	ex.offMain(func() func() {
		folder, answered := ex.readFolder(at.server, at.path)
		return func() {
			if folder.Err == "" {
				ex.keepFolder(at, folder, asked)
			}
			if sib.dir == dir && (answered || sib.folder == nil) {
				sib.folder = folder
			}
			ex.host.InvalidateAllWindows()
		}
	})
}

// siblingFiles are the files of the folder without the hidden ones.
func (fp *filePreviewPane) siblingFiles() []explorerEntry {
	var files []explorerEntry
	for _, entry := range fp.siblings.folder.Entries {
		if !entry.IsDir && (!entry.Hidden || entry.Path == fp.path) {
			files = append(files, entry)
		}
	}
	return files
}

// siblings is the list of the files beside the one on screen.
func (d *preview) siblings(anchor ui.Element) {
	p, tx, fp := d.p, d.tx, d.fp
	open := live.Field(func() *bool { return &fp.siblings.open })
	live.Sync(func() {
		if fp.siblings.open {
			fp.ensureSiblings(d.ex)
		} else {
			fp.siblings.dir = ""
		}
	})
	kit.AnchoredPopover("fp-siblings-pop-"+d.id, anchor, open, 256, d.surf, func() {
		ui.Text(tx.FilePreviewSiblings()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(p.Tertiary), s.Padding(2, 6))
		live.From(func() *explorerDirData { return fp.siblings.folder }, func(folder *explorerDirData) {
			if folder == nil {
				ui.Row().Style(s.Padding(8, 10), s.Gap(8)).Children(func() {
					kit.RenderPixelOrbitSpinner(14, d.t.Dark, p, d.still)
					ui.Text(tx.ExplorerLoading()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
				})
				return
			}
			files := fp.siblingFiles()
			if len(files) == 0 {
				why := kit.FirstNonEmptyString(pathfmt.ShortenHomeInText(folder.Err), tx.ExplorerNoFiles())
				ui.Text(why).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.Padding(6, 10))
				return
			}
			high := float32(28)
			if d.touch {
				high = 44
			}
			ui.List(files, func(file explorerEntry) string { return file.Path }, func(file explorerEntry, _ ui.ListRow) {
				d.sibling(file)
			}).EstimatedRowHeight(high+2).RowStyle(s.PaddingBottom(2)).
				Style(s.Width(s.Fill), s.Height(min(320, float32(len(files))*(high+2)))).Key("fp-siblings-scroll-" + d.id)
		})
	})
}

func (d *preview) sibling(file explorerEntry) {
	p, fp := d.p, d.fp
	here := live.Of(func() bool { return file.Path == fp.path })
	btn := ui.ButtonBase().Label(file.Name).Style(s.Width(s.Fill), s.Justify(s.Start))
	kit.StyleThreadDetailsRow(btn, kit.ThreadDetailsRowOpts{Palette: p, Surface: d.surf, Active: here, MinHeight: 28})
	btn.OnClick(func() {
		fp.siblings.open = false
		if file.Path != fp.path {
			d.ex.OpenPreviewTarget(d.id, kit.FilePreviewTarget{Path: file.Path, ServerID: fp.serverID}, fp.projectRoot)
		}
	}).Children(func() {
		icon, tone := kit.FileTreeIconSpec(file.Path, false, false, d.t.Dark, p)
		icon.StandardView(func() s.Color { return pick(here(), p.Accent, tone) })
		line(file.Name, kit.FontLabel, s.TextColor(func() s.Color { return pick(here(), p.Accent, p.Text) }), s.Grow(1), s.MinWidth(0))
		ui.Show(here, func() { kit.CheckIcon.StandardView(p.Accent) })
	})
}

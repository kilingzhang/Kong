package explorer

import (
	"context"
	"hash/fnv"
	"sort"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"kong/internal/client/previewfs"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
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

func (fp *filePreviewPane) ensureMarkdownOutline() []mdOutlineItem {
	h := fnv.New64a()
	_, _ = h.Write([]byte(fp.textContent))
	sum := h.Sum64()
	if fp.outline.textHash == sum && fp.outline.items != nil {
		return fp.outline.items
	}
	items := parseMarkdownOutline(fp.textContent)
	if items == nil {
		items = []mdOutlineItem{}
	}
	fp.outline.textHash = sum
	fp.outline.items = items
	return items
}

const (
	outlineListH  = 340
	outlineRowH   = 26
	outlineRowGap = 2
)

// onScreen returns the headings in view of the open list, and one more to
// either side.
func (o *fpOutlineState) onScreen() []mdOutlineItem {
	at := func(y float32) int { return min(len(o.items), max(0, int(y/(outlineRowH+outlineRowGap)))) }
	return o.items[at(o.scroll.Y-outlineRowH):at(o.scroll.Y+outlineListH+2*outlineRowH)]
}

func (ex *Controller) jumpToOutlineItem(fp *filePreviewPane, item mdOutlineItem) {
	if fp == nil {
		return
	}
	fp.outline.open = false
	if fp.isShowingDiff() || fp.showingSourceText() || !fp.mdView.mdPreviewMode {
		fp.diffView.diffViewMode = false
		fp.setTargetRange(item.line, 0, 0)
		fp.triggerJump()
		return
	}
	fp.mdView.mdAnchor = item.slug
	fp.mdView.mdAnchorVer++
	if !fp.mdView.mdVirtual.virtualize && fp.lineCount > 1 {
		frac := float32(max(0, item.line-1)) / float32(max(1, fp.lineCount))
		targetY := frac * max(float32(480), float32(fp.lineCount)*18)
		fp.mdView.mdScroll.ScrollTo(0, targetY, ui.Smooth)
	}
}

func (ex *Controller) renderFilePreviewOutlineButton(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	if fp.kind != fileKindMarkdown || fp.isShowingDiff() {
		return
	}
	items := fp.ensureMarkdownOutline()
	btn := explorerToolIconBtn(c, explorerToolBtnOpts{
		p: p, key: "fp-outline-" + blockID, icon: kit.OutlineIcon, label: tx.FilePreviewOutline(),
		active: fp.outline.open, disableMotion: ex.host.MotionDisabled(c),
		onClick: func() { fp.outline.open = !fp.outline.open },
	}).Tooltip(tx.FilePreviewOutline())
	surf := ex.host.AgentSurfaces(t, p)
	kit.AnchoredPopover(c, "fp-outline-pop-"+blockID, btn, &fp.outline.open, 276, surf, func() {
		if len(items) == 0 {
			ui.Text(c, tx.FilePreviewOutlineEmpty()).FontSize(kit.FontLabel).TextColor(p.Muted).Padding(8, 10)
			return
		}
		ui.Scroll(c.Key("fp-outline-scroll-" + blockID)).FillWidth().MaxHeight(outlineListH).TrackScroll(&fp.outline.scroll).Children(func() {
			ui.Column(c).FillWidth().Gap(outlineRowGap).Children(func() {
				for idx, it := range items {
					item := it
					title := fp.translation.headingTitle(item)
					indent := float32(8 + max(0, item.level-1)*12)
					row := ui.ButtonBase(c.Key("fp-out-it-"+strconv.Itoa(idx)+"-"+blockID)).FillWidth().
						MinHeight(outlineRowH).Padding(4, 10, 4, indent).Radius(7).AlignItems(ui.Center).Gap(6).Label(title)
					if row.Pressed() {
						row.Background(p.Pressed)
					} else if row.Hovered() {
						row.Background(surf.RowHover)
					}
					row.Children(func() {
						weight := kit.WeightRegular
						fontSize := kit.FontLabel
						col := p.Text
						if item.level == 1 {
							weight = kit.WeightStrong
							fontSize = kit.FontBody
						} else if item.level >= 3 {
							col = p.Muted
							fontSize = kit.FontLabel
						}
						ui.Text(c, title).FontSize(fontSize).FontWeight(weight).TextColor(col).
							Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						ui.Text(c, "L"+strconv.Itoa(item.line)).Font(ex.host.MonoFontFamily()).FontSize(kit.FontMicro).
							TextColor(p.Tertiary).FontFeatures("tnum").SingleLine().Shrink(0)
					})
					row.OnClick(func() {
						ex.jumpToOutlineItem(fp, item)
					})
				}
			})
		})
	})
}

func (fp *filePreviewPane) ensureSiblings(ex *Controller) {
	dir := explorerParentDir(fp.path)
	if dir == "" || (fp.siblings.dir == dir && (len(fp.siblings.items) > 0 || fp.siblings.loading || fp.siblings.errText != "")) {
		return
	}
	sid := kit.NormalizeServerID(fp.serverID)
	if !ex.host.HasControlBackendFor(sid) {
		return
	}
	fp.siblings.dir = dir
	fp.siblings.loading = true
	fp.siblings.errText = ""
	fp.siblings.items = nil
	gen := fp.loadGen

	loadAndApply := func() {
		var out kongrpc.FSListOutput
		err := ex.host.CallServerNode(context.Background(), sid, "fs.list", kongrpc.FSListInput{
			Path:          dir,
			IncludeHidden: false,
		}, &out)
		apply := func() {
			if fp.loadGen != gen || fp.siblings.dir != dir {
				return
			}
			fp.siblings.loading = false
			if err != nil {
				fp.siblings.errText = err.Error()
				ex.host.InvalidateAllWindows()
				return
			}
			items := make([]previewSiblingItem, 0, len(out.Entries))
			for _, e := range out.Entries {
				p := e.Path
				if p == "" {
					p = previewfs.JoinRemotePath(dir, e.Name)
				}
				items = append(items, previewSiblingItem{
					name:  e.Name,
					path:  p,
					isDir: e.IsDir,
				})
			}
			sort.SliceStable(items, func(i, j int) bool {
				if items[i].isDir != items[j].isDir {
					return !items[i].isDir
				}
				return strings.ToLower(items[i].name) < strings.ToLower(items[j].name)
			})
			fp.siblings.items = items
			ex.host.InvalidateAllWindows()
		}
		if ex.host.RuntimeReady() {
			mygo.RunOnMain(apply)
			return
		}
		apply()
	}

	if !ex.host.RuntimeReady() {
		loadAndApply()
		return
	}
	go loadAndApply()
}

func (ex *Controller) renderFilePreviewSiblingsPopover(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane, anchor ui.Element) {
	if !fp.siblings.open {
		return
	}
	fp.ensureSiblings(ex)
	surf := ex.host.AgentSurfaces(t, p)
	kit.AnchoredPopover(c, "fp-siblings-pop-"+blockID, anchor, &fp.siblings.open, 256, surf, func() {
		ui.Text(c, tx.FilePreviewSiblings()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Tertiary).Padding(2, 6)
		if fp.siblings.loading {
			ui.Row(c).Padding(8, 10).Gap(8).AlignItems(ui.Center).Children(func() {
				kit.RenderPixelOrbitSpinner(c, 14, t.Dark, p, ex.host.MotionDisabled(c))
				ui.Text(c, tx.ExplorerLoading()).FontSize(kit.FontLabel).TextColor(p.Muted)
			})
			return
		}
		if len(fp.siblings.items) == 0 {
			ui.Text(c, tx.ExplorerNoFiles()).FontSize(kit.FontLabel).TextColor(p.Muted).Padding(6, 10)
			return
		}
		ui.Scroll(c.Key("fp-siblings-scroll-" + blockID)).FillWidth().MaxHeight(320).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				for _, entry := range fp.siblings.items {
					if entry.isDir {
						continue
					}
					item := entry
					active := item.path == fp.path
					btn := ui.ButtonBase(c.Key("fp-sib-" + item.path)).FillWidth().Label(item.name)
					kit.StyleThreadDetailsRow(c, btn, kit.ThreadDetailsRowOpts{
						Palette:       p,
						Surface:       surf,
						Active:        active,
						DisableMotion: ex.host.MotionDisabled(c),
						MinHeight:     28,
					})
					btn.Children(func() {
						ic, col := kit.FileTreeIconSpec(item.path, false, false, t.Dark, p)
						if active {
							col = p.Accent
						}
						ic.StandardView(c, col)
						txtCol := p.Text
						if active {
							txtCol = p.Accent
						}
						ui.Text(c, item.name).FontSize(kit.FontLabel).TextColor(txtCol).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						if active {
							kit.CheckIcon.StandardView(c, p.Accent)
						}
					})
					btn.OnClick(func() {
						fp.siblings.open = false
						if item.path != fp.path {
							ex.OpenPreviewTarget(blockID, kit.FilePreviewTarget{
								Path:     item.path,
								ServerID: fp.serverID,
							}, fp.projectRoot)
						}
					})
				}
			})
		})
	})
}

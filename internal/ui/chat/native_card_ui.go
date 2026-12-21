package chat

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/genui"
	"kong/internal/ui/kit"
	"kong/internal/workbench"
	"kong/locales"
)

const (
	agentNativeCopiedTTL = 1800 * time.Millisecond
	// agentNativeCompactWidth is the content width below which blocks take
	// their narrow layouts: a phone's answer column, or a narrow split.
	agentNativeCompactWidth = 420
	// agentNativeInlineRows is how many rows of a long table or list a card
	// in the conversation shows; the rest are a tap away in full screen.
	agentNativeInlineRows = 8
	// agentNativeInlineRowLimit is the longest table or list a card shows
	// whole in the conversation.
	agentNativeInlineRowLimit = 10
)

type agentTableSortState struct {
	col int
	dir int // 0 = none, 1 = asc, 2 = desc
}

// agentNativeCardState stores loaded UISpec JSON and the interactive state
// of tabs, sorted tables, checklists, chart inspection, and copy notices.
// The card in the conversation and the full screen viewer share it, so the
// tab, sort, and checks the user chose stay as they were in both.
type agentNativeCardState struct {
	mu       sync.Mutex
	gen      uint64
	started  bool
	failed   bool
	spec     *genui.UISpec
	blockID  string
	serverID string
	path     string
	title    string

	tabIdx       map[string]int
	sortByBlock  map[string]agentTableSortState
	checkedByKey map[string]bool
	hoverIdx     map[string]int
	pickedIdx    map[string]int
	copiedKey    string
	copiedUntil  time.Time
}

func (s *agentNativeCardState) beginLoad() (uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return 0, false
	}
	s.started = true
	return s.gen, true
}

func (s *agentNativeCardState) finishLoad(gen uint64, spec *genui.UISpec, err error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gen != gen {
		return false
	}
	if err != nil {
		s.failed = true
		return true
	}
	s.spec = spec
	s.failed = false
	return true
}

// retry reads a card that could not load again.
func (s *agentNativeCardState) retry() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.failed {
		return
	}
	s.gen++
	s.started = false
	s.failed = false
}

func (s *agentNativeCardState) snapshot() (spec *genui.UISpec, failed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.spec, s.failed
}

func (s *agentNativeCardState) getTab(key string, n int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.tabIdx[key]
	if v < 0 || v >= n {
		return 0
	}
	return v
}

func (s *agentNativeCardState) setTab(key string, idx int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tabIdx == nil {
		s.tabIdx = make(map[string]int)
	}
	s.tabIdx[key] = idx
}

func (s *agentNativeCardState) tableSort(key string) agentTableSortState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sortByBlock[key]
}

func (s *agentNativeCardState) cycleTableSort(key string, col int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sortByBlock == nil {
		s.sortByBlock = make(map[string]agentTableSortState)
	}
	cur := s.sortByBlock[key]
	switch {
	case cur.col != col || cur.dir == 0:
		s.sortByBlock[key] = agentTableSortState{col: col, dir: 1}
	case cur.dir == 1:
		s.sortByBlock[key] = agentTableSortState{col: col, dir: 2}
	default:
		s.sortByBlock[key] = agentTableSortState{}
	}
}

func (s *agentNativeCardState) isChecked(key string, defaultVal bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.checkedByKey[key]; ok {
		return v
	}
	return defaultVal
}

func (s *agentNativeCardState) toggleChecked(key string, defaultVal bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.checkedByKey == nil {
		s.checkedByKey = make(map[string]bool)
	}
	cur := defaultVal
	if v, ok := s.checkedByKey[key]; ok {
		cur = v
	}
	s.checkedByKey[key] = !cur
	return !cur
}

// setHoverIdx records the chart point under the mouse, per drawn chart.
func (s *agentNativeCardState) setHoverIdx(key string, idx int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hoverIdx == nil {
		s.hoverIdx = make(map[string]int)
	}
	s.hoverIdx[key] = idx
}

func (s *agentNativeCardState) getHoverIdx(key string) (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.hoverIdx[key]
	return v, ok && v >= 0
}

// pickIdx records the chart point a finger tapped, which stays inspected
// until another tap: touch has no hover. Tapping the same point again lets
// it go.
func (s *agentNativeCardState) pickIdx(key string, idx int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pickedIdx == nil {
		s.pickedIdx = make(map[string]int)
	}
	if cur, ok := s.pickedIdx[key]; ok && cur == idx {
		delete(s.pickedIdx, key)
		return
	}
	s.pickedIdx[key] = idx
}

func (s *agentNativeCardState) pickedIndex(key string) (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.pickedIdx[key]
	return v, ok
}

func (s *agentNativeCardState) markCopied(key string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.copiedKey = key
	s.copiedUntil = now.Add(agentNativeCopiedTTL)
}

func (s *agentNativeCardState) isCopied(key string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.copiedKey == key && now.Before(s.copiedUntil)
}

func (a *Controller) ensureNativeCardState(el ui.Element, path, blockID, serverID, title string) *agentNativeCardState {
	return ui.Local(el, "agent-native-state:"+path, func() agentNativeCardState {
		return agentNativeCardState{blockID: blockID, serverID: serverID, path: path, title: title}
	})
}

// nativeCardTitle is the title a loaded card shows.
func nativeCardTitle(spec *genui.UISpec, fallback string) string {
	if spec != nil {
		if title := strings.TrimSpace(spec.Title); title != "" {
			return title
		}
	}
	return fallback
}

// agentNativeCardMarkdown is how text blocks inside a card render: as the
// conversation's Markdown.
func (a *Controller) agentNativeCardMarkdown(c *ui.Context, t *ui.Theme, pv *PaneView, blockID, projectRoot string, tx locales.Messages) *markdown.Options {
	return a.AgentMarkdownOptions(c, t, pv, blockID, projectRoot, tx, AgentMarkdownChatStyle)
}

func (a *Controller) renderAgentNativeCard(c *ui.Context, args agentVisualCardArgs) {
	box := ui.Column(c.Key(args.Key)).FillWidth().MinWidth(0)
	serverID := a.visualCardServerID(args.BlockID)
	st := a.ensureNativeCardState(box, args.Path, args.BlockID, serverID, args.Title)
	if st == nil {
		return
	}
	if gen, ok := st.beginLoad(); ok {
		a.startAgentNativeCardLoad(st, gen)
	}
	spec, failed := st.snapshot()
	box.Children(func() {
		switch {
		case failed:
			a.renderAgentVisualNotice(c, agentVisualNoticeArgs{
				T: args.T, P: args.P, Tones: args.Tones, Tx: args.Tx, Key: args.Key + "-failed",
				Title: args.Title, Note: args.Tx.AgentNativeCardFailed(), Failed: true,
				OnRetry: func() {
					st.retry()
					a.Host.InvalidateAllWindows()
				},
			})
		case spec == nil:
			a.renderAgentVisualNotice(c, agentVisualNoticeArgs{
				T: args.T, P: args.P, Tones: args.Tones, Tx: args.Tx, Key: args.Key + "-loading",
				Title: args.Title, Note: args.Tx.AgentNativeCardLoading(),
			})
		default:
			title := nativeCardTitle(spec, args.Title)
			mdOpts := args.MdOpts
			if mdOpts == nil {
				mdOpts = a.agentNativeCardMarkdown(c, args.T, args.Pv, args.BlockID, args.ProjectRoot, args.Tx)
			}
			openFullscreen := func() {
				a.openCardFullscreen(&agentCardFullscreen{
					blockID: args.BlockID, projectRoot: args.ProjectRoot,
					title: title, subtitle: spec.Subtitle, native: st,
				})
			}
			card := ui.Column(c.Key(args.Key+"-native-frame")).FillWidth().MinWidth(0).
				Radius(agentVisualCardRadius).Border(agentVisualCardBorder, args.Tones.CardBorder).
				Background(args.Tones.CardBg).Clip()
			card.Children(func() {
				a.renderAgentVisualCardHeader(c, agentVisualHeaderArgs{
					T: args.T, P: args.P, Tones: args.Tones, Tx: args.Tx,
					Key: args.Key + "-hdr", Title: title, Subtitle: spec.Subtitle,
					OnFullscreen: openFullscreen,
				})
				ui.Box(c).FillWidth().Height(1).Background(args.Tones.CardBorder)
				body := ui.Column(c.Key(args.Key + "-body")).FillWidth().MinWidth(0)
				width := a.nativeInlineContentWidth(body.Bounds().W)
				pad := float32(14)
				if width < agentNativeCompactWidth {
					pad = 12
				}
				body.Padding(pad).Gap(14)
				body.Children(func() {
					a.renderNativeBlocks(c, nativeRenderCtx{
						T: args.T, P: args.P, Tones: args.Tones, Tx: args.Tx,
						BlockID: args.BlockID, MdOpts: mdOpts,
						Width: max(1, width-2*pad), Touch: a.Host.UseTouchUI(c),
						Surface: args.Tones.CardBg.Over(args.P.Pane), Scale: a.agentCardTextScale(),
						KeyPfx: args.Key + "-nb", State: st, OnShowAll: openFullscreen,
					}, spec.Blocks, "root", 0)
				})
			})
		}
	})
}

// nativeInlineContentWidth is the width a card's body has: what it measured
// in the frame before, or, for its first layout, the answer column's width
// as the viewport suggests. MyGo builds the frame again when the measure
// changes, so the estimate never shows.
func (a *Controller) nativeInlineContentWidth(measured float32) float32 {
	if measured > 1 {
		return measured
	}
	vp := a.Host.Viewport()
	if vp.PhoneLayout || (vp.WindowW > 0 && vp.WindowW < 600) {
		return max(240, vp.WindowW-32)
	}
	return 720
}

func (a *Controller) startAgentNativeCardLoad(st *agentNativeCardState, gen uint64) {
	go func() {
		raw, err := a.readAgentVisualFragment(st.serverID, st.path)
		var spec *genui.UISpec
		if err == nil {
			spec, err = genui.ValidateUISpec(raw)
		}
		a.Host.AgentRunOnMain(func() {
			if st.finishLoad(gen, spec, err) {
				a.Host.InvalidateAllWindows()
			}
		})
	}()
}

// nativeRenderCtx is what every block of a card lays out with.
type nativeRenderCtx struct {
	T       *ui.Theme
	P       kit.Palette
	Tones   kit.AgentTones
	Tx      locales.Messages
	BlockID string
	MdOpts  *markdown.Options
	// Width is the content width the blocks share, in DIPs.
	Width float32
	// Fullscreen lays the blocks out for the full screen viewer: whole
	// tables and lists, larger figures.
	Fullscreen bool
	// Touch sizes controls for fingers.
	Touch bool
	// PlotHeight overrides the height of chart plots; 0 picks one from Width.
	PlotHeight float32
	// Surface is the opaque color the blocks sit on, for parts that must
	// hide what scrolls under them.
	Surface ui.Color
	// Scale sizes the blocks' text with the conversation's text size; 0
	// is 1.
	Scale  float32
	KeyPfx string
	State  *agentNativeCardState
	// OnShowAll opens the card full screen, where long tables and lists
	// show whole; nil in the viewer itself.
	OnShowAll func()
}

func (ctx nativeRenderCtx) compact() bool { return ctx.Width < agentNativeCompactWidth }

// fs is a text size of the blocks at the conversation's text size: a card
// reads as large as the answer around it.
func (ctx nativeRenderCtx) fs(size float32) float32 {
	if ctx.Scale <= 0 {
		return size
	}
	return size * ctx.Scale
}

// agentCardTextScale is how much larger than the default the user set the
// conversation's text, which cards follow.
func (a *Controller) agentCardTextScale() float32 {
	size := a.Host.ContentFontSize()
	if size <= 0 {
		return 1
	}
	return max(0.85, min(1.45, size/agentChatDefaultFontSize))
}

// nativeMeasure is how wide text set at size and weight is, as drawn.
func nativeMeasure(c *ui.Context, text string, size float32, weight int) float32 {
	w, _ := c.MeasureText(0, ui.Span{Text: text, Size: size, Weight: weight})
	return w
}

// nativeLongestWordWidth is how wide the widest word of text is, as drawn.
func nativeLongestWordWidth(c *ui.Context, text string, size float32, weight int) float32 {
	w := float32(0)
	for _, word := range strings.Fields(text) {
		w = max(w, nativeMeasure(c, word, size, weight))
	}
	return w
}

// nativeBlockKeys name one block: State keys its interactive state, shared
// by the card and the full screen viewer; Elem keys its elements, which
// differ between the two.
type nativeBlockKeys struct {
	State string
	Elem  string
}

func (k nativeBlockKeys) el(suffix string) string { return k.Elem + suffix }

func nativeToneColor(t *ui.Theme, p kit.Palette, tone string) ui.Color {
	switch tone {
	case "positive":
		if t != nil && t.Dark {
			return ui.RGB(64, 201, 119)
		}
		return ui.RGB(0, 152, 60)
	case "negative":
		if t != nil && t.Dark {
			return ui.RGB(255, 103, 100)
		}
		return ui.RGB(216, 44, 40)
	case "warn":
		if t != nil && t.Dark {
			return ui.RGB(255, 210, 64)
		}
		return ui.RGB(184, 120, 0)
	case "accent":
		return p.Accent
	default:
		return p.Muted
	}
}

func nativeChartSeriesColor(t *ui.Theme, p kit.Palette, tone string, idx int) ui.Color {
	if tone != "" && tone != "neutral" {
		return nativeToneColor(t, p, tone)
	}
	switch idx % 6 {
	case 0:
		return p.Accent
	case 1:
		return nativeToneColor(t, p, "positive")
	case 2:
		return nativeToneColor(t, p, "warn")
	case 3:
		if t != nil && t.Dark {
			return ui.RGB(173, 123, 249)
		}
		return ui.RGB(146, 79, 247)
	case 4:
		return nativeToneColor(t, p, "negative")
	default:
		if t != nil && t.Dark {
			return ui.RGB(100, 210, 255)
		}
		return ui.RGB(0, 136, 204)
	}
}

// nativeTextWidth estimates how wide text set at fontSize is, counting East
// Asian wide characters as two Latin ones. Blocks size columns and tiles
// with it before layout.
func nativeTextWidth(s string, fontSize float32) float32 {
	units := float32(0)
	for _, r := range s {
		switch {
		case r >= 0x1100 && (r <= 0x115f || (r >= 0x2e80 && r <= 0xa4cf) || (r >= 0xac00 && r <= 0xd7a3) ||
			(r >= 0xf900 && r <= 0xfaff) || (r >= 0xfe30 && r <= 0xfe4f) || (r >= 0xff00 && r <= 0xff60) ||
			(r >= 0xffe0 && r <= 0xffe6) || (r >= 0x1f300 && r <= 0x1faff) || (r >= 0x20000 && r <= 0x3fffd)):
			units += 1.0
		case r == ' ':
			units += 0.28
		case r >= '0' && r <= '9':
			units += 0.58
		case strings.ContainsRune("ilj.,:;'|!", r):
			units += 0.3
		case r >= 'A' && r <= 'Z', strings.ContainsRune("mwMW%@", r):
			units += 0.68
		default:
			units += 0.55
		}
	}
	return units * fontSize
}

// nativeGridColumns is how many columns of items at least minW wide fit in
// width, balanced so the last row is not left with a lone item.
func nativeGridColumns(width, minW, gap float32, n int) int {
	if n <= 1 {
		return 1
	}
	cols := int((width + gap) / (minW + gap))
	cols = max(1, min(cols, n))
	rows := (n + cols - 1) / cols
	return (n + rows - 1) / rows
}

func (a *Controller) renderNativeBlocks(c *ui.Context, ctx nativeRenderCtx, blocks []genui.UIBlock, path string, depth int) {
	if depth > 4 {
		return
	}
	for i, blk := range blocks {
		state := fmt.Sprintf("%s-%d", path, i)
		keys := nativeBlockKeys{State: state, Elem: ctx.KeyPfx + "-" + state}
		switch blk.Type {
		case "metrics":
			a.renderNativeMetricsBlock(c, ctx, keys, blk)
		case "chart":
			a.renderNativeChartBlock(c, ctx, keys, blk)
		case "table":
			a.renderNativeTableBlock(c, ctx, keys, blk)
		case "list":
			a.renderNativeListBlock(c, ctx, keys, blk)
		case "comparison":
			a.renderNativeComparisonBlock(c, ctx, keys, blk)
		case "tabs":
			a.renderNativeTabsBlock(c, ctx, keys, depth, blk)
		case "callout":
			a.renderNativeCalloutBlock(c, ctx, keys, blk)
		case "actions":
			a.renderNativeActionsBlock(c, ctx, keys, blk)
		case "text":
			a.renderNativeTextBlock(c, ctx, keys, blk)
		case "divider":
			ui.Box(c.Key(keys.el("-div"))).FillWidth().Height(1).Background(ctx.Tones.CardBorder)
		}
	}
}

// renderNativeBlockTitle shows the title some blocks carry above them.
func renderNativeBlockTitle(c *ui.Context, ctx nativeRenderCtx, title string) {
	if title = strings.TrimSpace(title); title != "" {
		ui.Text(c, title).FontSize(ctx.fs(12.5)).FontWeight(600).TextColor(ctx.P.Text)
	}
}

// renderNativeShowAll shows how many rows of a long table or list the card
// left out, as a button opening the card full screen where they all show.
func (a *Controller) renderNativeShowAll(c *ui.Context, ctx nativeRenderCtx, key, label string) {
	if ctx.OnShowAll == nil {
		return
	}
	btn := ui.ButtonBase(c.Key(key)).FillWidth().Height(a.Host.TouchControlSize(c, 30)).
		Radius(8).Center().Gap(6).Row().Label(label)
	switch {
	case btn.Pressed():
		btn.Background(ctx.P.Text.Alpha(0.08))
	case kit.TouchHover(c, btn):
		btn.Background(ctx.P.Text.Alpha(0.05))
	default:
		btn.Background(ctx.P.Text.Alpha(0.03))
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(ctx.fs(12)).FontWeight(500).TextColor(ctx.P.Accent).SingleLine()
		kit.RDFullScreenIcon.StandardView(c, ctx.P.Accent)
	})
	btn.OnClick(ctx.OnShowAll)
}

// nativeVisibleRows is how many of n rows the card shows: all of them full
// screen or when there are few, else the first agentNativeInlineRows.
func nativeVisibleRows(ctx nativeRenderCtx, n int) int {
	if ctx.Fullscreen || ctx.OnShowAll == nil || n <= agentNativeInlineRowLimit {
		return n
	}
	return agentNativeInlineRows
}

func (a *Controller) renderNativeMetricsBlock(c *ui.Context, ctx nativeRenderCtx, keys nativeBlockKeys, blk genui.UIBlock) {
	valueSize := ctx.fs(19)
	switch {
	case ctx.Fullscreen && !ctx.compact():
		valueSize = ctx.fs(24)
	case ctx.compact():
		valueSize = ctx.fs(18)
	}
	// A tile is as wide as its widest value needs, so short figures sit
	// three or four abreast on a phone and long ones get room.
	minTile := ctx.fs(96)
	for _, item := range blk.Items {
		// Tabular figures run a little wider than the measured text.
		minTile = max(minTile, nativeMeasure(c, item.Value, valueSize, 600)*1.05+26)
	}
	minTile = min(minTile, ctx.fs(220))
	const gap = 8
	cols := nativeGridColumns(ctx.Width, minTile, gap, len(blk.Items))
	tileBg := ctx.P.Text.Alpha(0.035)
	if ctx.T != nil && ctx.T.Dark {
		tileBg = ctx.P.Text.Alpha(0.055)
	}
	grid := ui.Grid(c.Key(keys.el("-metrics"))).FillWidth().MinWidth(0).Columns(cols).Gap(gap)
	grid.Children(func() {
		for idx, item := range blk.Items {
			tile := ui.Column(c.Key(fmt.Sprintf("%s-m-%d", keys.Elem, idx))).MinWidth(0).
				Padding(10, 12).Radius(10).Background(tileBg).Border(0.5, ctx.Tones.CardBorder).Gap(3)
			tile.Children(func() {
				if item.Label != "" {
					ui.Text(c, item.Label).FontSize(ctx.fs(11.5)).TextColor(ctx.Tones.Secondary).MaxLines(2)
				}
				ui.Text(c, item.Value).FontSize(valueSize).FontWeight(600).FontFeatures("tnum").
					TextColor(ctx.P.Text).SingleLine().Ellipsis("…")
				if item.Delta != "" {
					deltaColor := nativeToneColor(ctx.T, ctx.P, item.Tone)
					if item.Tone == "" || item.Tone == "neutral" {
						deltaColor = ctx.Tones.Secondary
					}
					ui.Row(c.Key(fmt.Sprintf("%s-d-%d", keys.Elem, idx))).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Padding(1, 6).Radius(5).Background(deltaColor.Alpha(0.12)).Children(func() {
							ui.Text(c, item.Delta).FontSize(ctx.fs(11)).FontWeight(500).FontFeatures("tnum").
								TextColor(deltaColor).SingleLine()
						})
					})
				}
			})
		}
	})
}

// nativeLabelValue is one labeled value of a list or a comparison.
type nativeLabelValue struct {
	Key, Label, Sub, Value, Tone string
	FontSize                     float32
}

// renderNativeLabelValue shows a label and its value on one row: the label
// takes the room the value leaves, never breaking inside a word, and a long
// value wraps at the end instead of pushing the label out of the card.
func renderNativeLabelValue(c *ui.Context, ctx nativeRenderCtx, lv nativeLabelValue) {
	label, sub, value, tone, fontSize := lv.Label, lv.Sub, lv.Value, lv.Tone, lv.FontSize
	labelMin := min(nativeLongestWordWidth(c, label, fontSize, 400)+1, ctx.fs(120))
	ui.Row(c.Key(lv.Key)).FillWidth().MinWidth(0).Gap(12).AlignItems(ui.Start).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(labelMin).Gap(1).Children(func() {
			ui.Text(c, label).FontSize(fontSize).TextColor(ctx.Tones.Secondary)
			if sub != "" {
				ui.Text(c, sub).FontSize(fontSize - 1).TextColor(ctx.Tones.Tertiary)
			}
		})
		if value == "" {
			return
		}
		if tone != "" && tone != "neutral" {
			colr := nativeToneColor(ctx.T, ctx.P, tone)
			ui.Box(c).Padding(2, 7).Radius(5).Background(colr.Alpha(0.12)).Shrink(1).MinWidth(0).
				MaxWidthPercent(62).Children(func() {
				ui.Text(c, value).FontSize(fontSize - 0.5).FontWeight(500).TextColor(colr).TextAlign(ui.End)
			})
			return
		}
		ui.Text(c, value).FontSize(fontSize).FontWeight(500).FontFeatures("tnum").
			TextColor(ctx.P.Text).TextAlign(ui.End).Shrink(1).MinWidth(0).MaxWidthPercent(62)
	})
}

func (a *Controller) renderNativeListBlock(c *ui.Context, ctx nativeRenderCtx, keys nativeBlockKeys, blk genui.UIBlock) {
	shown := nativeVisibleRows(ctx, len(blk.Items))
	col := ui.Column(c.Key(keys.el("-list"))).FillWidth().MinWidth(0).Gap(0)
	col.Children(func() {
		renderNativeBlockTitle(c, ctx, blk.Title)
		for idx, item := range blk.Items[:shown] {
			title := strings.TrimSpace(item.Title)
			if title == "" {
				title = strings.TrimSpace(item.Label)
			}
			switch blk.Variant {
			case "timeline":
				a.renderNativeTimelineItem(c, ctx, keys, idx, idx == shown-1, title, item)
			case "checklist":
				a.renderNativeChecklistItem(c, ctx, keys, idx, title, item)
			default:
				if idx > 0 {
					ui.Box(c).FillWidth().Height(0.5).Background(ctx.Tones.CardBorder)
				}
				ui.Box(c.Key(fmt.Sprintf("%s-kvp-%d", keys.Elem, idx))).FillWidth().MinWidth(0).Padding(8, 2).Children(func() {
					renderNativeLabelValue(c, ctx, nativeLabelValue{
						Key: fmt.Sprintf("%s-kv-%d", keys.Elem, idx), Label: title,
						Sub: item.Subtitle, Value: item.Value, Tone: item.Tone, FontSize: ctx.fs(12.5),
					})
				})
			}
		}
		if shown < len(blk.Items) {
			ui.Box(c).Height(6)
			a.renderNativeShowAll(c, ctx, keys.el("-all"), ctx.Tx.AgentCardShowAllItemsFmt(len(blk.Items)))
		}
	})
}

func (a *Controller) renderNativeTimelineItem(c *ui.Context, ctx nativeRenderCtx, keys nativeBlockKeys, idx int, last bool, title string, item genui.UIBlockItem) {
	dotColor := nativeToneColor(ctx.T, ctx.P, item.Tone)
	if item.Tone == "" || item.Tone == "neutral" {
		dotColor = ctx.P.Accent
	}
	ui.Row(c.Key(fmt.Sprintf("%s-tl-%d", keys.Elem, idx))).FillWidth().MinWidth(0).Gap(10).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Width(14).Shrink(0).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Height(5)
			ui.Box(c).Size(8, 8).Radius(4).Background(dotColor)
			if !last {
				ui.Box(c).Width(1.5).Grow(1).MinHeight(12).Background(ctx.Tones.CardBorder)
			}
		})
		ui.Column(c).Grow(1).MinWidth(0).Padding(0, 0, 12, 0).Gap(2).Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Start).Children(func() {
				ui.Text(c, title).FontSize(ctx.fs(13)).FontWeight(500).TextColor(ctx.P.Text).Grow(1).Basis(0).MinWidth(0)
				badge := item.Status
				if badge == "" {
					badge = item.Badge
				}
				if badge != "" {
					ui.Box(c).Padding(1, 6).Radius(5).Shrink(0).Background(dotColor.Alpha(0.12)).Children(func() {
						ui.Text(c, badge).FontSize(ctx.fs(11)).FontWeight(500).TextColor(dotColor).SingleLine()
					})
				}
			})
			if item.Subtitle != "" {
				ui.Text(c, item.Subtitle).FontSize(ctx.fs(12)).TextColor(ctx.Tones.Secondary)
			}
		})
	})
}

func (a *Controller) renderNativeChecklistItem(c *ui.Context, ctx nativeRenderCtx, keys nativeBlockKeys, idx int, title string, item genui.UIBlockItem) {
	stateKey := fmt.Sprintf("%s-chk-%d", keys.State, idx)
	checked := ctx.State.isChecked(stateKey, item.Checked)
	padY := float32(6)
	if ctx.Touch {
		padY = 11
	}
	btn := ui.ButtonBase(c.Key(fmt.Sprintf("%s-chk-%d", keys.Elem, idx))).FillWidth().MinWidth(0).
		Padding(padY, 4).Radius(7).AlignItems(ui.Center).Label(title).Role(ui.RoleCheckBox).Checked(checked)
	if ctx.Touch {
		btn.MinHeight(kit.MinTouchTarget)
	}
	if btn.Pressed() {
		btn.Background(ctx.P.Text.Alpha(0.06))
	} else if kit.TouchHover(c, btn) {
		btn.Background(ctx.P.Text.Alpha(0.04))
	}
	btn.Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(10).AlignItems(ui.Start).Children(func() {
			checkBox := ui.Box(c).Size(17, 17).Radius(5).Border(1, ctx.Tones.CardBorder.Alpha(1)).Center().Shrink(0)
			if checked {
				checkBox.Border(1, ctx.P.Accent).Background(ctx.P.Accent)
			}
			checkBox.Children(func() {
				if checked {
					ui.Text(c, "✓").FontSize(11).FontWeight(700).TextColor(ui.RGB(255, 255, 255))
				}
			})
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(1).Children(func() {
				txt := ui.Text(c, title).FontSize(ctx.fs(13))
				if checked {
					txt.TextColor(ctx.Tones.Secondary).Strikethrough()
				} else {
					txt.TextColor(ctx.P.Text)
				}
				if item.Subtitle != "" {
					ui.Text(c, item.Subtitle).FontSize(ctx.fs(11.5)).TextColor(ctx.Tones.Secondary)
				}
			})
			if item.Badge != "" {
				ui.Text(c, item.Badge).FontSize(ctx.fs(11.5)).TextColor(ctx.Tones.Secondary).SingleLine().Shrink(0)
			}
		})
	})
	btn.OnClick(func() {
		ctx.State.toggleChecked(stateKey, item.Checked)
		a.Host.TouchHapticSelection(c)
		a.Host.InvalidateAllWindows()
	})
}

func (a *Controller) renderNativeComparisonBlock(c *ui.Context, ctx nativeRenderCtx, keys nativeBlockKeys, blk genui.UIBlock) {
	const gap = 8
	n := len(blk.Compare)
	// Side by side only while each option keeps a readable width: its
	// labels whole and its values on a line or two.
	sideBySide := n > 1 && ctx.Width >= float32(n)*ctx.fs(210)+float32(n-1)*gap
	renderCols := func() {
		for idx, cmp := range blk.Compare {
			borderCol, borderW, bgCol := ctx.Tones.CardBorder, float32(0.5), ctx.P.Text.Alpha(0.03)
			if cmp.Recommended {
				borderCol, borderW, bgCol = ctx.P.Accent.Alpha(0.65), 1, ctx.P.Accent.Alpha(0.05)
			}
			card := ui.Column(c.Key(fmt.Sprintf("%s-cmp-%d", keys.Elem, idx))).Padding(10, 12).Radius(10).
				Border(borderW, borderCol).Background(bgCol).Gap(7).MinWidth(0)
			if sideBySide {
				card.Grow(1).Basis(0)
			} else {
				card.FillWidth()
			}
			card.Children(func() {
				ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Start).Children(func() {
					ui.Text(c, cmp.Title).FontSize(ctx.fs(13.5)).FontWeight(600).TextColor(ctx.P.Text).Grow(1).Basis(0).MinWidth(0)
					if cmp.Badge != "" {
						badgeBg, badgeFg := ctx.P.Text.Alpha(0.08), ctx.Tones.Secondary
						if cmp.Recommended {
							badgeBg, badgeFg = ctx.P.Accent.Alpha(0.14), ctx.P.Accent
						}
						ui.Box(c).Padding(1, 6).Radius(5).Background(badgeBg).Shrink(0).Children(func() {
							ui.Text(c, cmp.Badge).FontSize(ctx.fs(11)).FontWeight(500).TextColor(badgeFg).SingleLine()
						})
					}
				})
				for rIdx, kv := range cmp.Rows {
					ui.Box(c).FillWidth().Height(0.5).Background(ctx.Tones.CardBorder)
					renderNativeLabelValue(c, ctx, nativeLabelValue{
						Key:   fmt.Sprintf("%s-cr-%d-%d", keys.Elem, idx, rIdx),
						Label: kv.Label, Value: kv.Value, FontSize: ctx.fs(12),
					})
				}
			})
		}
	}
	if sideBySide {
		ui.Row(c.Key(keys.el("-cmp-row"))).FillWidth().MinWidth(0).Gap(gap).AlignItems(ui.Stretch).Children(renderCols)
		return
	}
	ui.Column(c.Key(keys.el("-cmp-col"))).FillWidth().MinWidth(0).Gap(gap).Children(renderCols)
}

func (a *Controller) renderNativeTabsBlock(c *ui.Context, ctx nativeRenderCtx, keys nativeBlockKeys, depth int, blk genui.UIBlock) {
	labels := make([]string, len(blk.Tabs))
	for i, tab := range blk.Tabs {
		lbl := strings.TrimSpace(tab.Label)
		if lbl == "" {
			lbl = fmt.Sprintf("%d", i+1)
		}
		labels[i] = lbl
	}
	active := ctx.State.getTab(keys.State, len(blk.Tabs))
	next := active
	ui.Column(c.Key(keys.el("-tabs"))).FillWidth().MinWidth(0).Gap(12).Children(func() {
		// Every label shows whole: many or long tabs scroll sideways
		// rather than squeezing their labels.
		kit.SegmentedControlFit(c, kit.SegmentedFitOpts{
			Key: keys.el("-seg"), Anim: a.Host.AgentScrollGlideAnim(), PadX: 12, Avail: ctx.Width, Edge: ctx.Surface,
		}, &next, labels...)
		if next != active {
			ctx.State.setTab(keys.State, next)
			active = next
		}
		if active >= 0 && active < len(blk.Tabs) {
			a.renderNativeBlocks(c, ctx, blk.Tabs[active].Blocks, fmt.Sprintf("%s-t%d", keys.State, active), depth+1)
		}
	})
}

func (a *Controller) renderNativeCalloutBlock(c *ui.Context, ctx nativeRenderCtx, keys nativeBlockKeys, blk genui.UIBlock) {
	toneColor := nativeToneColor(ctx.T, ctx.P, blk.Tone)
	if blk.Tone == "" || blk.Tone == "neutral" {
		toneColor = ctx.P.Accent
	}
	ui.Row(c.Key(keys.el("-callout"))).FillWidth().MinWidth(0).Radius(9).
		Background(toneColor.Alpha(0.08)).Border(0.5, toneColor.Alpha(0.24)).Clip().
		AlignItems(ui.Stretch).Children(func() {
		ui.Box(c).Width(3).Shrink(0).Background(toneColor)
		ui.Column(c).Grow(1).MinWidth(0).Padding(10, 12).Gap(3).Children(func() {
			if strings.TrimSpace(blk.Title) != "" {
				ui.Text(c, blk.Title).FontSize(ctx.fs(13)).FontWeight(600).TextColor(ctx.P.Text)
			}
			body := strings.TrimSpace(blk.Body)
			if body == "" {
				body = strings.TrimSpace(blk.Text)
			}
			if body != "" {
				ui.Text(c, body).FontSize(ctx.fs(12.5)).LineHeight(1.45).TextColor(ctx.P.Text.Alpha(0.88))
			}
		})
	})
}

func (a *Controller) renderNativeActionsBlock(c *ui.Context, ctx nativeRenderCtx, keys nativeBlockKeys, blk genui.UIBlock) {
	now := time.Now()
	btnH := a.Host.TouchControlSize(c, 30)
	fontSize := ctx.fs(12.5)
	if ctx.Scale > 1 {
		btnH = max(btnH, 30*ctx.Scale)
	}
	ui.Row(c.Key(keys.el("-actions"))).FillWidth().MinWidth(0).Wrap().Gap(8).Children(func() {
		for idx, item := range blk.Items {
			stateKey := fmt.Sprintf("%s-act-%d", keys.State, idx)
			primary := strings.EqualFold(strings.TrimSpace(item.Style), "primary")
			label := item.Label
			if item.Prompt == "" && item.CopyText != "" && ctx.State.isCopied(stateKey, now) {
				label = ctx.Tx.AgentCardCopied()
			}
			btn := ui.ButtonBase(c.Key(fmt.Sprintf("%s-act-%d", keys.Elem, idx))).Height(btnH).Padding(0, 14).
				Radius(min(btnH/2, 9)).Center().MinWidth(0).Label(label)
			switch {
			case ctx.compact() && primary:
				// The main action of a phone card spans its width.
				btn.FillWidth()
			case ctx.compact():
				// The others fill the rows they wrap onto, alone or
				// side by side, rather than leaving ragged gaps.
				btn.Basis(nativeMeasure(c, label, fontSize, 500) + 30).Grow(1)
			default:
				btn.Shrink(0)
			}
			fg := ctx.P.Text
			if primary {
				bg := ctx.P.Accent
				if btn.Pressed() {
					bg = ctx.P.Accent.Alpha(0.82)
				}
				btn.Background(bg)
				fg = ui.RGB(255, 255, 255)
			} else {
				btn.Border(0.5, ctx.Tones.CardBorder)
				switch {
				case btn.Pressed():
					btn.Background(ctx.P.Text.Alpha(0.09))
				case kit.TouchHover(c, btn):
					btn.Background(ctx.P.Text.Alpha(0.05))
				default:
					btn.Background(ctx.P.Text.Alpha(0.02))
				}
			}
			btn.Children(func() {
				ui.Text(c, label).FontSize(fontSize).FontWeight(500).TextColor(fg).SingleLine().Ellipsis("…")
			})
			prompt, copyText := strings.TrimSpace(item.Prompt), item.CopyText
			btn.OnClick(func() {
				if prompt != "" {
					a.fillAgentVisualFollowup(ctx.BlockID, prompt)
					a.closeCardFullscreen()
					return
				}
				if copyText != "" {
					c.Services().WriteClipboard(copyText)
					ctx.State.markCopied(stateKey, time.Now())
					a.Host.TouchHapticSuccess(c)
					a.Host.InvalidateAllWindows()
				}
			})
		}
	})
}

func (a *Controller) renderNativeTextBlock(c *ui.Context, ctx nativeRenderCtx, keys nativeBlockKeys, blk genui.UIBlock) {
	body := strings.TrimSpace(blk.Text)
	if body == "" {
		body = strings.TrimSpace(blk.Body)
	}
	if body == "" {
		return
	}
	if ctx.MdOpts != nil && !blk.Muted {
		ui.Column(c.Key(keys.el("-text"))).FillWidth().MinWidth(0).Children(func() {
			workbench.RenderMarkdown(c, body, ctx.MdOpts, false)
		})
		return
	}
	col := ctx.P.Text
	if blk.Muted {
		col = ctx.Tones.Secondary
	}
	ui.Text(c, body).FontSize(ctx.fs(13)).LineHeight(1.5).TextColor(col)
}

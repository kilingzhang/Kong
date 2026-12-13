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

const agentExpandedCopiedTTL = 1800 * time.Millisecond

type agentTableSortState struct {
	col int
	dir int // 0 = none, 1 = asc, 2 = desc
}

// agentNativeCardState stores loaded UISpec JSON and interactive local state for
// tabs, sorted tables, checklists, chart hover inspection, and clipboard notice.
type agentNativeCardState struct {
	mu       sync.Mutex
	gen      uint64
	started  bool
	failed   bool
	spec     *genui.UISpec
	blockID  string
	serverID string
	path     string
	mode     string
	title    string

	tabIdx       map[string]int
	sortByBlock  map[string]agentTableSortState
	checkedByKey map[string]bool
	hoverIdx     map[string]int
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

func (s *agentNativeCardState) snapshot() (spec *genui.UISpec, failed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.spec, s.failed
}

func (s *agentNativeCardState) getTab(key string, n int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tabIdx == nil {
		return 0
	}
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
	if s.sortByBlock == nil {
		return agentTableSortState{}
	}
	return s.sortByBlock[key]
}

func (s *agentNativeCardState) cycleTableSort(key string, col int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sortByBlock == nil {
		s.sortByBlock = make(map[string]agentTableSortState)
	}
	cur := s.sortByBlock[key]
	if cur.col != col || cur.dir == 0 {
		s.sortByBlock[key] = agentTableSortState{col: col, dir: 1}
	} else if cur.dir == 1 {
		s.sortByBlock[key] = agentTableSortState{col: col, dir: 2}
	} else {
		s.sortByBlock[key] = agentTableSortState{}
	}
}

func (s *agentNativeCardState) isChecked(key string, defaultVal bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.checkedByKey == nil {
		return defaultVal
	}
	v, ok := s.checkedByKey[key]
	if !ok {
		return defaultVal
	}
	return v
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
	next := !cur
	s.checkedByKey[key] = next
	return next
}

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
	if s.hoverIdx == nil {
		return -1, false
	}
	v, ok := s.hoverIdx[key]
	return v, ok && v >= 0
}

func (s *agentNativeCardState) markCopied(key string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.copiedKey = key
	s.copiedUntil = now.Add(agentExpandedCopiedTTL)
}

func (s *agentNativeCardState) isCopied(key string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.copiedKey == key && now.Before(s.copiedUntil)
}

func (a *Controller) ensureNativeCardState(c *ui.Context, el ui.Element, path, mode, blockID, serverID, title string) *agentNativeCardState {
	return ui.Local(el, "agent-native-state:"+path+":"+mode, func() agentNativeCardState {
		return agentNativeCardState{
			blockID: blockID, serverID: serverID, path: path, mode: mode, title: title,
		}
	})
}

func (a *Controller) renderAgentNativeCard(c *ui.Context, args agentVisualCardArgs) {
	box := ui.Column(c.Key(args.Key)).FillWidth().MinWidth(0)
	serverID := a.visualCardServerID(args.BlockID)
	st := a.ensureNativeCardState(c, box, args.Path, args.Mode, args.BlockID, serverID, args.Title)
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
			a.renderAgentVisualNoticeBody(c, args.Key+"-failed", args.Title, args.Tx.AgentNativeCardFailed(), args.P, args.Tones, args.Tx)
		case spec == nil:
			a.renderAgentVisualNoticeBody(c, args.Key+"-loading", args.Title, args.Tx.AgentNativeCardLoading(), args.P, args.Tones, args.Tx)
		default:
			title := strings.TrimSpace(spec.Title)
			if title == "" {
				title = args.Title
			}
			mode := args.Mode
			if mode == "" {
				mode = spec.Mode
			}
			vp := a.Host.Viewport()
			compact := !a.Host.IsDesktopPlatform() || vp.IsCompact() || (vp.WindowW > 0 && vp.WindowW < 580)
			card := ui.Column(c.Key(args.Key + "-native-frame")).FillWidth().MinWidth(0).
				Radius(agentVisualCardRadius).Border(agentVisualCardBorder, args.Tones.CardBorder).
				Background(args.Tones.CardBg).Clip()
			card.Children(func() {
				a.renderAgentVisualCardHeader(c, agentVisualHeaderArgs{
					T: args.T, P: args.P, Tones: args.Tones, Tx: args.Tx,
					Key: args.Key + "-hdr", Title: title, Subtitle: spec.Subtitle, Mode: mode,
					OnAction: func() {
						a.openExpandedCard(agentVisualExpandedOpenOpts{
							BlockID: args.BlockID, ProjectRoot: args.ProjectRoot, ServerID: serverID,
							Path: args.Path, Title: title, Mode: mode,
							Kind: genui.FragmentKindUI, Dark: args.T.Dark, Spec: spec,
						})
					},
				})
				ui.Box(c).FillWidth().Height(1).Background(args.Tones.CardBorder)
				ui.Column(c.Key(args.Key + "-body")).FillWidth().MinWidth(0).Padding(12, 14).Gap(12).Children(func() {
					a.renderNativeBlocks(c, nativeRenderCtx{
						T: args.T, P: args.P, Tones: args.Tones, Tx: args.Tx,
						BlockID: args.BlockID, MdOpts: args.MdOpts,
						Compact: compact, KeyPfx: args.Key + "-nb", State: st,
					}, spec.Blocks, "root", 0)
				})
			})
		}
	})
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

type nativeRenderCtx struct {
	T       *ui.Theme
	P       kit.Palette
	Tones   kit.AgentTones
	Tx      locales.Messages
	BlockID string
	MdOpts  *markdown.Options
	Compact bool
	KeyPfx  string
	State   *agentNativeCardState
}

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

func (a *Controller) renderNativeBlocks(c *ui.Context, ctx nativeRenderCtx, blocks []genui.UIBlock, path string, depth int) {
	if depth > 4 {
		return
	}
	for i, blk := range blocks {
		blkKey := fmt.Sprintf("%s-%s-%d", ctx.KeyPfx, path, i)
		switch blk.Type {
		case "metrics":
			a.renderNativeMetricsBlock(c, ctx, blkKey, blk)
		case "chart":
			a.renderNativeChartBlock(c, ctx, blkKey, blk)
		case "table":
			a.renderNativeTableBlock(c, ctx, blkKey, blk)
		case "list":
			a.renderNativeListBlock(c, ctx, blkKey, blk)
		case "comparison":
			a.renderNativeComparisonBlock(c, ctx, blkKey, blk)
		case "tabs":
			a.renderNativeTabsBlock(c, ctx, blkKey, path, i, depth, blk)
		case "callout":
			a.renderNativeCalloutBlock(c, ctx, blkKey, blk)
		case "actions":
			a.renderNativeActionsBlock(c, ctx, blkKey, blk)
		case "text":
			a.renderNativeTextBlock(c, ctx, blkKey, blk)
		case "divider":
			ui.Box(c.Key(blkKey + "-div")).FillWidth().Height(1).Background(ctx.Tones.CardBorder)
		}
	}
}

func (a *Controller) renderNativeMetricsBlock(c *ui.Context, ctx nativeRenderCtx, blkKey string, blk genui.UIBlock) {
	cols := 3
	if len(blk.Items) == 4 {
		cols = 4
	} else if len(blk.Items) <= 2 {
		cols = len(blk.Items)
	}
	if ctx.Compact {
		cols = min(len(blk.Items), 2)
	}
	if cols < 1 {
		cols = 1
	}
	tileBg := ctx.P.Text.Alpha(0.035)
	if ctx.T != nil && ctx.T.Dark {
		tileBg = ctx.P.Text.Alpha(0.055)
	}
	col := ui.Column(c.Key(blkKey + "-metrics")).FillWidth().MinWidth(0).Gap(8)
	col.Children(func() {
		for start := 0; start < len(blk.Items); start += cols {
			end := min(start+cols, len(blk.Items))
			row := ui.Row(c.Key(fmt.Sprintf("%s-r-%d", blkKey, start))).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Stretch)
			row.Children(func() {
				for idx := start; idx < end; idx++ {
					item := blk.Items[idx]
					tile := ui.Column(c.Key(fmt.Sprintf("%s-m-%d", blkKey, idx))).Grow(1).MinWidth(0).
						Padding(10, 12).Radius(9).Background(tileBg).Border(0.5, ctx.Tones.CardBorder).Gap(3)
					tile.Children(func() {
						if item.Label != "" {
							ui.Text(c, item.Label).FontSize(11).TextColor(ctx.Tones.Secondary).SingleLine().Ellipsis("…")
						}
						ui.Text(c, item.Value).FontSize(18).FontWeight(600).FontFeatures("tnum").
							TextColor(ctx.P.Text).SingleLine().Ellipsis("…")
						if item.Delta != "" {
							deltaColor := nativeToneColor(ctx.T, ctx.P, item.Tone)
							if item.Tone == "" || item.Tone == "neutral" {
								deltaColor = ctx.Tones.Secondary
							}
							ui.Row(c.Key(fmt.Sprintf("%s-d-%d", blkKey, idx))).AlignItems(ui.Center).Children(func() {
								ui.Box(c).Padding(1, 6).Radius(5).Background(deltaColor.Alpha(0.12)).Children(func() {
									ui.Text(c, item.Delta).FontSize(10.5).FontWeight(500).FontFeatures("tnum").
										TextColor(deltaColor).SingleLine()
								})
							})
						}
					})
				}
			})
		}
	})
}

func (a *Controller) renderNativeListBlock(c *ui.Context, ctx nativeRenderCtx, blkKey string, blk genui.UIBlock) {
	col := ui.Column(c.Key(blkKey + "-list")).FillWidth().MinWidth(0).Gap(0)
	col.Children(func() {
		for idx, item := range blk.Items {
			title := strings.TrimSpace(item.Title)
			if title == "" {
				title = strings.TrimSpace(item.Label)
			}
			switch blk.Variant {
			case "timeline":
				dotColor := nativeToneColor(ctx.T, ctx.P, item.Tone)
				if item.Tone == "" || item.Tone == "neutral" {
					dotColor = ctx.P.Accent
				}
				isLast := idx == len(blk.Items)-1
				ui.Row(c.Key(fmt.Sprintf("%s-tl-%d", blkKey, idx))).FillWidth().MinWidth(0).Gap(10).AlignItems(ui.Stretch).Children(func() {
					ui.Column(c).Width(14).Shrink(0).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Height(5)
						ui.Box(c).Size(8, 8).Radius(4).Background(dotColor)
						if !isLast {
							ui.Box(c).Width(1.5).Grow(1).MinHeight(12).Background(ctx.Tones.CardBorder)
						}
					})
					ui.Column(c).Grow(1).MinWidth(0).Padding(0, 0, 10, 0).Gap(2).Children(func() {
						ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(ctx.P.Text).Grow(1).MinWidth(0)
							badge := item.Status
							if badge == "" {
								badge = item.Badge
							}
							if badge != "" {
								ui.Box(c).Padding(1, 6).Radius(5).Background(dotColor.Alpha(0.12)).Children(func() {
									ui.Text(c, badge).FontSize(10.5).FontWeight(500).TextColor(dotColor).SingleLine()
								})
							}
						})
						if item.Subtitle != "" {
							ui.Text(c, item.Subtitle).FontSize(11.5).TextColor(ctx.Tones.Secondary)
						}
					})
				})
			case "checklist":
				itemKey := fmt.Sprintf("%s-chk-%d", blkKey, idx)
				checked := ctx.State.isChecked(itemKey, item.Checked)
				btn := ui.ButtonBase(c.Key(itemKey)).FillWidth().MinWidth(0).Padding(6, 4).Radius(6).
					AlignItems(ui.Center).Label(title)
				if kit.TouchHover(c, btn) {
					btn.Background(ctx.P.Text.Alpha(0.04))
				}
				btn.Children(func() {
					ui.Row(c).FillWidth().MinWidth(0).Gap(9).AlignItems(ui.Center).Children(func() {
						boxBorder := ctx.Tones.CardBorder
						checkBox := ui.Box(c).Size(16, 16).Radius(4).Border(1, boxBorder).Center().Shrink(0)
						if checked {
							checkBox.Border(1, ctx.P.Accent).Background(ctx.P.Accent)
						}
						checkBox.Children(func() {
							if checked {
								ui.Text(c, "✓").FontSize(10.5).FontWeight(700).TextColor(ui.RGB(255, 255, 255))
							}
						})
						txt := ui.Text(c, title).FontSize(12.5).Grow(1).MinWidth(0)
						if checked {
							txt.TextColor(ctx.Tones.Secondary).Strikethrough()
						} else {
							txt.TextColor(ctx.P.Text)
						}
						if item.Badge != "" {
							ui.Text(c, item.Badge).FontSize(11).TextColor(ctx.Tones.Secondary).SingleLine()
						}
					})
				})
				btn.OnClick(func() {
					ctx.State.toggleChecked(itemKey, item.Checked)
					a.Host.InvalidateAllWindows()
				})
			default:
				if idx > 0 {
					ui.Box(c).FillWidth().Height(0.5).Background(ctx.Tones.CardBorder)
				}
				ui.Row(c.Key(fmt.Sprintf("%s-kv-%d", blkKey, idx))).FillWidth().MinWidth(0).Padding(7, 2).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
						ui.Text(c, title).FontSize(12).TextColor(ctx.Tones.Secondary)
						if item.Subtitle != "" {
							ui.Text(c, item.Subtitle).FontSize(11).TextColor(ctx.Tones.Secondary.Alpha(0.8))
						}
					})
					if item.Tone != "" && item.Tone != "neutral" && item.Value != "" {
						colr := nativeToneColor(ctx.T, ctx.P, item.Tone)
						ui.Box(c).Padding(2, 7).Radius(5).Background(colr.Alpha(0.12)).Shrink(0).Children(func() {
							ui.Text(c, item.Value).FontSize(11.5).FontWeight(500).TextColor(colr).SingleLine()
						})
					} else if item.Value != "" {
						ui.Text(c, item.Value).FontSize(12.5).FontWeight(500).FontFeatures("tnum").
							TextColor(ctx.P.Text).Shrink(0)
					}
				})
			}
		}
	})
}

func (a *Controller) renderNativeComparisonBlock(c *ui.Context, ctx nativeRenderCtx, blkKey string, blk genui.UIBlock) {
	renderCols := func() {
		for idx, cmp := range blk.Compare {
			borderCol, borderW, bgCol := ctx.Tones.CardBorder, float32(0.5), ctx.P.Text.Alpha(0.03)
			if cmp.Recommended {
				borderCol, borderW, bgCol = ctx.P.Accent.Alpha(0.65), 1, ctx.P.Accent.Alpha(0.05)
			}
			card := ui.Column(c.Key(fmt.Sprintf("%s-cmp-%d", blkKey, idx))).Padding(10, 12).Radius(9).
				Border(borderW, borderCol).Background(bgCol).Gap(6)
			if !ctx.Compact {
				card.Grow(1).MinWidth(0)
			} else {
				card.FillWidth().MinWidth(0)
			}
			card.Children(func() {
				ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, cmp.Title).FontSize(13).FontWeight(600).TextColor(ctx.P.Text).Grow(1).MinWidth(0)
					if cmp.Badge != "" {
						badgeBg, badgeFg := ctx.P.Text.Alpha(0.08), ctx.Tones.Secondary
						if cmp.Recommended {
							badgeBg, badgeFg = ctx.P.Accent.Alpha(0.14), ctx.P.Accent
						}
						ui.Box(c).Padding(1, 6).Radius(5).Background(badgeBg).Shrink(0).Children(func() {
							ui.Text(c, cmp.Badge).FontSize(10.5).FontWeight(500).TextColor(badgeFg).SingleLine()
						})
					}
				})
				for rIdx, kv := range cmp.Rows {
					ui.Box(c).FillWidth().Height(0.5).Background(ctx.Tones.CardBorder)
					ui.Row(c.Key(fmt.Sprintf("%s-cr-%d-%d", blkKey, idx, rIdx))).FillWidth().MinWidth(0).Gap(8).Justify(ui.SpaceBetween).Children(func() {
						ui.Text(c, kv.Label).FontSize(11.5).TextColor(ctx.Tones.Secondary)
						ui.Text(c, kv.Value).FontSize(11.5).FontWeight(500).FontFeatures("tnum").TextColor(ctx.P.Text)
					})
				}
			})
		}
	}
	if ctx.Compact {
		ui.Column(c.Key(blkKey + "-cmp-col")).FillWidth().MinWidth(0).Gap(8).Children(renderCols)
	} else {
		ui.Row(c.Key(blkKey + "-cmp-row")).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Stretch).Children(renderCols)
	}
}

func (a *Controller) renderNativeTabsBlock(c *ui.Context, ctx nativeRenderCtx, blkKey, path string, idx, depth int, blk genui.UIBlock) {
	labels := make([]string, len(blk.Tabs))
	for i, tab := range blk.Tabs {
		lbl := strings.TrimSpace(tab.Label)
		if lbl == "" {
			lbl = fmt.Sprintf("Tab %d", i+1)
		}
		labels[i] = lbl
	}
	active := ctx.State.getTab(blkKey, len(blk.Tabs))
	next := active
	ui.Column(c.Key(blkKey + "-tabs")).FillWidth().MinWidth(0).Gap(10).Children(func() {
		kit.SegmentedControlBase(c, blkKey+"-seg", a.Host.AgentScrollGlideAnim(), 10, false, &next, labels...)
		if next != active {
			ctx.State.setTab(blkKey, next)
			active = next
		}
		if active >= 0 && active < len(blk.Tabs) {
			a.renderNativeBlocks(c, ctx, blk.Tabs[active].Blocks, fmt.Sprintf("%s-t%d-%d", path, idx, active), depth+1)
		}
	})
}

func (a *Controller) renderNativeCalloutBlock(c *ui.Context, ctx nativeRenderCtx, blkKey string, blk genui.UIBlock) {
	toneColor := nativeToneColor(ctx.T, ctx.P, blk.Tone)
	if blk.Tone == "" || blk.Tone == "neutral" {
		toneColor = ctx.P.Accent
	}
	ui.Row(c.Key(blkKey + "-callout")).FillWidth().MinWidth(0).Radius(8).
		Background(toneColor.Alpha(0.08)).Border(0.5, toneColor.Alpha(0.24)).Clip().
		AlignItems(ui.Stretch).Children(func() {
		ui.Box(c).Width(3).Shrink(0).Background(toneColor)
		ui.Column(c).Grow(1).MinWidth(0).Padding(9, 12).Gap(3).Children(func() {
			if strings.TrimSpace(blk.Title) != "" {
				ui.Text(c, blk.Title).FontSize(12.5).FontWeight(600).TextColor(ctx.P.Text)
			}
			body := strings.TrimSpace(blk.Body)
			if body == "" {
				body = strings.TrimSpace(blk.Text)
			}
			if body != "" {
				ui.Text(c, body).FontSize(12).TextColor(ctx.P.Text.Alpha(0.88))
			}
		})
	})
}

func (a *Controller) renderNativeActionsBlock(c *ui.Context, ctx nativeRenderCtx, blkKey string, blk genui.UIBlock) {
	now := time.Now()
	ui.Row(c.Key(blkKey + "-actions")).FillWidth().MinWidth(0).Wrap().Gap(8).Children(func() {
		for idx, item := range blk.Items {
			actKey := fmt.Sprintf("%s-act-%d", blkKey, idx)
			primary := strings.EqualFold(strings.TrimSpace(item.Style), "primary")
			label := item.Label
			if item.Prompt == "" && item.CopyText != "" && ctx.State.isCopied(actKey, now) {
				label = ctx.Tx.AgentCardCopied()
			}
			btn := ui.ButtonBase(c.Key(actKey)).Height(28).Padding(0, 12).Radius(7).Center().Shrink(0).Label(label)
			if primary {
				bg := ctx.P.Accent
				if btn.Pressed() {
					bg = ctx.P.Accent.Alpha(0.82)
				}
				btn.Background(bg)
				btn.Children(func() {
					ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(ui.RGB(255, 255, 255)).SingleLine()
				})
			} else {
				btn.Border(0.5, ctx.Tones.CardBorder)
				switch {
				case btn.Pressed():
					btn.Background(ctx.P.Text.Alpha(0.09))
				case kit.TouchHover(c, btn):
					btn.Background(ctx.P.Text.Alpha(0.05))
				default:
					btn.Background(ctx.Tones.CardBg)
				}
				btn.Children(func() {
					ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(ctx.P.Text).SingleLine()
				})
			}
			prompt, copyText := strings.TrimSpace(item.Prompt), item.CopyText
			btn.OnClick(func() {
				if prompt != "" {
					a.fillAgentVisualFollowup(ctx.BlockID, prompt)
					a.closeExpandedCard()
					return
				}
				if copyText != "" {
					c.Services().WriteClipboard(copyText)
					ctx.State.markCopied(actKey, time.Now())
					a.Host.InvalidateAllWindows()
				}
			})
		}
	})
}

func (a *Controller) renderNativeTextBlock(c *ui.Context, ctx nativeRenderCtx, blkKey string, blk genui.UIBlock) {
	body := strings.TrimSpace(blk.Text)
	if body == "" {
		body = strings.TrimSpace(blk.Body)
	}
	if body == "" {
		return
	}
	if ctx.MdOpts != nil && !blk.Muted {
		workbench.RenderMarkdown(c, body, ctx.MdOpts, false)
		return
	}
	col := ctx.P.Text
	if blk.Muted {
		col = ctx.Tones.Secondary
	}
	ui.Text(c, body).FontSize(12.5).LineHeight(1.45).TextColor(col)
}

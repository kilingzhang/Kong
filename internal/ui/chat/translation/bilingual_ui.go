package translation

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/citation"
	"kong/internal/client/prefs"
	"kong/internal/translate"
	"kong/internal/ui/kit"
	"kong/internal/workbench"
)

// BilingualOverlayText returns localized overlay text when bilingual reading mode applies.
func (ctrl *Controller) BilingualOverlayText(item ItemSnapshot) (zhText string, streaming bool, ok bool) {
	if ctrl == nil || ctrl.host == nil {
		return "", false, false
	}
	tp := ctrl.PrefsForServer(item.ServerID)
	if !tp.Enabled || tp.ReadingMode != prefs.TranslationModeBilingual {
		return "", false, false
	}
	if !item.Completed || item.Status == "running" {
		return "", false, false
	}
	ov := ctrl.ItemOverlay(item)
	if ov == nil || (ov.Status != "ready" && ov.Status != "translating") {
		return "", false, false
	}
	zh := strings.TrimSpace(ov.Translated)
	if zh == "" {
		zh = strings.TrimSpace(ov.ReadingText)
	}
	if zh == "" {
		return "", false, false
	}
	return zh, ov.Status == "translating", true
}

func syncMarkdownOptionsFields(dst, src *markdown.Options) {
	if dst == nil || src == nil {
		return
	}
	dst.Extensions = src.Extensions
	dst.LinkMenu = src.LinkMenu
	dst.OnLink = src.OnLink
	dst.LinkIcon = src.LinkIcon
	dst.LinkColor = src.LinkColor
	dst.Anchor = src.Anchor
	dst.AnchorVersion = src.AnchorVersion
	dst.AnchorBlock = src.AnchorBlock
	dst.OnTask = src.OnTask
	dst.Resolve = src.Resolve
	dst.CodeLink = src.CodeLink
	dst.FindLinks = src.FindLinks
	dst.TextLink = src.TextLink
	dst.ColorLiterals = src.ColorLiterals
	dst.RichTokens = src.RichTokens
	dst.OnTokenClick = src.OnTokenClick
	dst.TokenPreview = src.TokenPreview
	dst.TokenMenu = src.TokenMenu
	dst.Preview = src.Preview
	dst.LoadImage = src.LoadImage
	dst.CodeBlock = src.CodeBlock
	dst.Code = src.Code
	dst.WrapCode = src.WrapCode
	dst.Math = src.Math
	dst.InlineMath = src.InlineMath
	dst.HTML = src.HTML
	dst.Block = src.Block
	dst.Reveal = src.Reveal
	dst.ShareSelection = src.ShareSelection
}

func bilingualSubtextMarkdownOptions(opts BilingualOpts) *markdown.Options {
	baseOpts := opts.MdOpts
	if baseOpts == nil || baseOpts.Theme == nil {
		return baseOpts
	}
	slotIdx := 0
	if opts.T.Dark {
		slotIdx = 1
	}
	var cachedOpts **markdown.Options
	var cachedKey *MdOptsKey
	if opts.Pane != nil {
		if opts.Trace {
			cachedOpts = &opts.Pane.Bilingual.TraceMdOpts[slotIdx]
			cachedKey = &opts.Pane.Bilingual.TraceMdKeys[slotIdx]
		} else {
			cachedOpts = &opts.Pane.Bilingual.MdOpts[slotIdx]
			cachedKey = &opts.Pane.Bilingual.MdKeys[slotIdx]
		}
	}

	subSize := max(float32(12.0), baseOpts.Theme.FontSize-0.75)
	subLH := max(float32(1.45), baseOpts.Theme.LineHeight-0.06)
	if opts.Trace {
		subSize = max(float32(11.5), baseOpts.Theme.FontSize-0.5)
		subLH = max(float32(1.38), baseOpts.Theme.LineHeight-0.04)
	}
	key := MdOptsKey{
		Inited:      true,
		Dark:        opts.T.Dark,
		UIFont:      baseOpts.Theme.Font,
		MonoFont:    baseOpts.Theme.CodeFont,
		FontSize:    subSize,
		LineHeight:  subLH,
		TextColor:   opts.Secondary,
		MutedColor:  opts.Tertiary,
		AccentColor: opts.P.Accent,
		CardBg:      opts.CardBg,
		CardBorder:  opts.CardBorder,
	}

	var md *markdown.Options
	if cachedOpts != nil && *cachedOpts != nil {
		md = *cachedOpts
	} else {
		md = &markdown.Options{}
	}
	syncMarkdownOptionsFields(md, baseOpts)
	if cachedKey != nil && *cachedKey == key && md.Theme != nil {
		return md
	}

	th := *baseOpts.Theme
	th.FontSize = subSize
	th.LineHeight = subLH
	th.CodeLineHeight = max(float32(1.25), subLH-0.08)
	th.Text = opts.Secondary
	th.Strong = opts.P.Text.Mix(opts.Secondary, 0.38)
	th.StrongWeight = 500
	th.Muted = opts.Tertiary
	th.Link = opts.P.Accent.Mix(opts.Secondary, 0.28)
	th.LinkWeight = 500
	th.Code = opts.Secondary.Mix(opts.P.Text, 0.35)
	th.CodeBackground = opts.P.Text.Alpha(kit.MapBoolFloat(opts.T.Dark, 0.065, 0.038))
	th.QuoteText = opts.Tertiary
	th.QuoteBar = opts.P.Accent.Alpha(0.32)
	th.BlockSpacing = max(float32(0.35), baseOpts.Theme.BlockSpacing*0.72)
	th.ItemSpacing = max(float32(0.20), baseOpts.Theme.ItemSpacing*0.75)
	md.Theme = &th

	if cachedOpts != nil && cachedKey != nil {
		*cachedOpts = md
		*cachedKey = key
	}
	return md
}

func (ctrl *Controller) registerBilingualCitation(c *ui.Context, opts BilingualOpts, mdEl ui.Element) {
	if ctrl == nil || ctrl.host == nil || opts.Pane == nil || opts.Item.Kind != "assistant" || !mdEl.Valid() {
		return
	}
	ctrl.host.RegisterBilingualCitationElement(c, opts.P, opts.BlockID, opts.Item.ID, mdEl)
}

func (ctrl *Controller) renderBilingualSubtextWithRail(
	c *ui.Context, opts BilingualOpts, key, zhText string, trMdOpts *markdown.Options, streaming bool,
) {
	railAlpha := kit.MapBoolFloat(opts.T.Dark, 0.28, 0.24)
	ui.Row(c.Key(key)).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Stretch).Children(func() {
		ui.Box(c).Width(1.5).Radius(1).Background(opts.P.Accent.Alpha(railAlpha)).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			zhEl := workbench.RenderMarkdown(c, citation.ReadableLinks(zhText), trMdOpts, streaming)
			if ctrl != nil && ctrl.host != nil {
				ctrl.host.NoteStreamReveal(opts.BlockID, zhEl)
			}
			ctrl.registerBilingualCitation(c, opts, zhEl)
		})
	})
}

// RenderBilingualMarkdown renders interleaved English and translated Chinese blocks.
func (ctrl *Controller) RenderBilingualMarkdown(c *ui.Context, opts BilingualOpts) ui.Element {
	zhSource, streaming, ok := ctrl.BilingualOverlayText(opts.Item)
	if !ok {
		return workbench.RenderMarkdown(c, citation.ReadableLinks(opts.RenderText), opts.MdOpts, false)
	}
	pairs := translate.AlignBilingualBlocks(opts.RenderText, zhSource, streaming)
	if len(pairs) == 0 {
		return workbench.RenderMarkdown(c, citation.ReadableLinks(opts.RenderText), opts.MdOpts, false)
	}

	trMdOpts := bilingualSubtextMarkdownOptions(opts)
	blockGap, itemGap := float32(11), float32(9)
	if opts.Trace {
		blockGap, itemGap = 8, 7
	}

	col := ui.Column(c.Key(opts.KeyPrefix)).FillWidth().MinWidth(0).Gap(blockGap)
	col.Children(func() {
		for idx, pair := range pairs {
			pair := pair
			idxKey := opts.KeyPrefix + "-" + strconv.Itoa(idx)
			if pair.English == "" && pair.Chinese == "" && len(pair.Items) == 0 {
				continue
			}
			ctrl.renderBilingualPair(c, opts, trMdOpts, pair, idxKey, itemGap)
		}
	})
	return col
}

func (ctrl *Controller) renderBilingualPair(
	c *ui.Context, opts BilingualOpts, trMdOpts *markdown.Options,
	pair translate.BilingualPair, idxKey string, itemGap float32,
) {
	switch {
	case pair.Kind == translate.BlockList && len(pair.Items) > 0:
		markerW := float32(18)
		if pair.Ordered {
			markerW = 24
		}
		listCol := ui.Column(c.Key(idxKey + "-list")).FillWidth().MinWidth(0).Gap(itemGap)
		listCol.Children(func() {
			for itemIdx, li := range pair.Items {
				li := li
				ui.Row(c.Key(idxKey + "-li-" + strconv.Itoa(itemIdx))).FillWidth().MinWidth(0).Gap(0).AlignItems(ui.Start).Children(func() {
					ui.Box(c).Width(markerW).Shrink(0).Padding(0, 4, 0, 0).Children(func() {
						ui.Text(c, li.Marker).FontSize(opts.MdOpts.Theme.FontSize).LineHeight(opts.MdOpts.Theme.LineHeight).
							TextColor(opts.Secondary).SingleLine()
					})
					ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
						if li.English != "" {
							enEl := workbench.RenderMarkdown(c, citation.ReadableLinks(li.English), opts.MdOpts, false)
							ctrl.registerBilingualCitation(c, opts, enEl)
						}
						if li.Chinese != "" {
							zhEl := workbench.RenderMarkdown(c, citation.ReadableLinks(li.Chinese), trMdOpts, li.Streaming)
							if ctrl != nil && ctrl.host != nil {
								ctrl.host.NoteStreamReveal(opts.BlockID, zhEl)
							}
							ctrl.registerBilingualCitation(c, opts, zhEl)
						}
					})
				})
			}
		})

	case pair.Kind == translate.BlockCode || pair.Kind == translate.BlockRule:
		el := workbench.RenderMarkdown(c, citation.ReadableLinks(pair.English), opts.MdOpts, false)
		ctrl.registerBilingualCitation(c, opts, el)

	case pair.Kind == translate.BlockHeading:
		ui.Column(c.Key(idxKey + "-hdr")).FillWidth().MinWidth(0).Gap(2).Children(func() {
			if pair.English != "" {
				enEl := workbench.RenderMarkdown(c, citation.ReadableLinks(pair.English), opts.MdOpts, false)
				ctrl.registerBilingualCitation(c, opts, enEl)
			}
			if pair.Chinese != "" {
				ctrl.renderBilingualSubtextWithRail(c, opts, idxKey+"-zh", pair.Chinese, trMdOpts, pair.Streaming)
			}
		})

	default:
		ui.Column(c.Key(idxKey + "-blk")).FillWidth().MinWidth(0).Gap(3.5).Children(func() {
			if pair.English != "" {
				enEl := workbench.RenderMarkdown(c, citation.ReadableLinks(pair.English), opts.MdOpts, false)
				ctrl.registerBilingualCitation(c, opts, enEl)
			}
			if pair.Chinese != "" {
				ctrl.renderBilingualSubtextWithRail(c, opts, idxKey+"-zh", pair.Chinese, trMdOpts, pair.Streaming)
			}
		})
	}
}

// RenderBilingualSubtextBlock renders a Chinese translation Markdown block prefixed by
// the Phrase Translate vertical accent rail (matching Bilingual transcript styling).
func (ctrl *Controller) RenderBilingualSubtextBlock(c *ui.Context, opts BilingualOpts, key, zhText string, streaming bool) {
	if c == nil || strings.TrimSpace(zhText) == "" || opts.T == nil || opts.MdOpts == nil {
		return
	}
	trMdOpts := bilingualSubtextMarkdownOptions(opts)
	ctrl.renderBilingualSubtextWithRail(c, opts, key, zhText, trMdOpts, streaming)
}

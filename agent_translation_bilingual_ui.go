// Active spec: docs/specs/extensions.md

package main

import (
	"kong/internal/client/prefs"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/translate"
	"kong/internal/ui/kit"
	"kong/internal/workbench"
)

type agentBilingualMarkdownArgs struct {
	t          *ui.Theme
	p          kit.Palette
	tones      agentTones
	pv         *agentPaneView
	keyPrefix  string
	item       *agentRenderItem
	renderText string
	mdOpts     *markdown.Options
	trace      bool
}

func (a *app) bilingualTranslationOverlayText(item *agentRenderItem) (zhText string, streaming bool, ok bool) {
	if a == nil || item == nil || !a.prefs.Translation.Enabled || a.prefs.Translation.ReadingMode != prefs.TranslationModeBilingual {
		return "", false, false
	}
	if !item.Completed || item.Status == "running" {
		return "", false, false
	}
	ov := a.itemTranslationOverlay(item)
	if ov == nil || (ov.Status != "ready" && ov.Status != "translating") {
		return "", false, false
	}
	// Prefer Translated over ReadingText because Translated keeps fenced code blocks
	// in their 1-to-1 structural anchor positions for accurate block alignment.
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

func (a *app) agentBilingualSubtextMarkdownOptions(
	t *ui.Theme,
	p kit.Palette,
	tones agentTones,
	pv *agentPaneView,
	baseOpts *markdown.Options,
	trace bool,
) *markdown.Options {
	if baseOpts == nil || baseOpts.Theme == nil {
		return baseOpts
	}
	slotIdx := 0
	if t.Dark {
		slotIdx = 1
	}
	var cachedOpts **markdown.Options
	var cachedKey *agentMdOptsKey
	if pv != nil {
		if trace {
			cachedOpts = &pv.mdLayout.bilingualTraceMdOpts[slotIdx]
			cachedKey = &pv.mdLayout.bilingualTraceMdKeys[slotIdx]
		} else {
			cachedOpts = &pv.mdLayout.bilingualMdOpts[slotIdx]
			cachedKey = &pv.mdLayout.bilingualMdKeys[slotIdx]
		}
	}

	subSize := max(float32(12.0), baseOpts.Theme.FontSize-0.75)
	subLH := max(float32(1.45), baseOpts.Theme.LineHeight-0.06)
	if trace {
		subSize = max(float32(11.5), baseOpts.Theme.FontSize-0.5)
		subLH = max(float32(1.38), baseOpts.Theme.LineHeight-0.04)
	}
	key := agentMdOptsKey{
		inited:      true,
		dark:        t.Dark,
		uiFont:      baseOpts.Theme.Font,
		monoFont:    baseOpts.Theme.CodeFont,
		fontSize:    subSize,
		lineHeight:  subLH,
		textColor:   tones.Secondary,
		mutedColor:  tones.Tertiary,
		accentColor: p.Accent,
		cardBg:      tones.CardBg,
		cardBorder:  tones.CardBorder,
	}

	var opts *markdown.Options
	if cachedOpts != nil && *cachedOpts != nil {
		opts = *cachedOpts
	} else {
		opts = &markdown.Options{}
	}
	syncMarkdownOptionsFields(opts, baseOpts)
	if cachedKey != nil && *cachedKey == key && opts.Theme != nil {
		return opts
	}

	th := *baseOpts.Theme
	th.FontSize = subSize
	th.LineHeight = subLH
	th.CodeLineHeight = max(float32(1.25), subLH-0.08)
	th.Text = tones.Secondary
	th.Strong = p.Text.Mix(tones.Secondary, 0.38)
	th.StrongWeight = 500
	th.Muted = tones.Tertiary
	th.Link = p.Accent.Mix(tones.Secondary, 0.28)
	th.LinkWeight = 500
	th.Code = tones.Secondary.Mix(p.Text, 0.35)
	th.CodeBackground = p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.065, 0.038))
	th.QuoteText = tones.Tertiary
	th.QuoteBar = p.Accent.Alpha(0.32)
	th.BlockSpacing = max(float32(0.35), baseOpts.Theme.BlockSpacing*0.72)
	th.ItemSpacing = max(float32(0.20), baseOpts.Theme.ItemSpacing*0.75)
	opts.Theme = &th

	if cachedOpts != nil && cachedKey != nil {
		*cachedOpts = opts
		*cachedKey = key
	}
	return opts
}

func (a *app) registerBilingualCitationElement(
	c *ui.Context,
	p kit.Palette,
	pv *agentPaneView,
	item *agentRenderItem,
	mdEl ui.Element,
) {
	if a == nil || pv == nil || item == nil || item.Kind != "assistant" || !mdEl.Valid() {
		return
	}
	if pv.citations.citationMessageIDs == nil {
		pv.citations.citationMessageIDs = make(map[uint64]string)
	}
	pv.citations.citationMessageIDs[mdEl.ID()] = item.ID
	if pv.citations.citationMessageElementIDs == nil {
		pv.citations.citationMessageElementIDs = make(map[string][]uint64)
	}
	pv.citations.citationMessageElementIDs[item.ID] = append(pv.citations.citationMessageElementIDs[item.ID], mdEl.ID())
	a.renderAgentCitationHighlight(c, p, pv, item.ID, mdEl.ID(), mdEl)
}

type bilingualSubtextRailArgs struct {
	t         *ui.Theme
	p         kit.Palette
	pv        *agentPaneView
	item      *agentRenderItem
	key       string
	zhText    string
	trMdOpts  *markdown.Options
	streaming bool
}

func (a *app) renderBilingualSubtextWithRail(c *ui.Context, args bilingualSubtextRailArgs) {
	railAlpha := kit.MapBoolFloat(args.t.Dark, 0.28, 0.24)
	ui.Row(c.Key(args.key)).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Stretch).Children(func() {
		ui.Box(c).Width(1.5).Radius(1).Background(args.p.Accent.Alpha(railAlpha)).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			zhEl := workbench.RenderMarkdown(c, args.zhText, args.trMdOpts, args.streaming)
			noteChatStreamReveal(args.pv, zhEl)
			a.registerBilingualCitationElement(c, args.p, args.pv, args.item, zhEl)
		})
	})
}

func (a *app) renderAgentBilingualMarkdown(c *ui.Context, args agentBilingualMarkdownArgs) ui.Element {
	t, p, tones, pv, keyPrefix, item, renderText, mdOpts, trace :=
		args.t, args.p, args.tones, args.pv, args.keyPrefix, args.item, args.renderText, args.mdOpts, args.trace

	zhSource, streaming, ok := a.bilingualTranslationOverlayText(item)
	if !ok {
		return workbench.RenderMarkdown(c, renderText, mdOpts, false)
	}
	pairs := translate.AlignBilingualBlocks(renderText, zhSource, streaming)
	if len(pairs) == 0 {
		return workbench.RenderMarkdown(c, renderText, mdOpts, false)
	}

	trMdOpts := a.agentBilingualSubtextMarkdownOptions(t, p, tones, pv, mdOpts, trace)
	blockGap := float32(11)
	itemGap := float32(9)
	if trace {
		blockGap = 8
		itemGap = 7
	}

	col := ui.Column(c.Key(keyPrefix)).FillWidth().MinWidth(0).Gap(blockGap)
	col.Children(func() {
		for idx, pair := range pairs {
			pair := pair
			idxKey := keyPrefix + "-" + strconv.Itoa(idx)
			if pair.English == "" && pair.Chinese == "" && len(pair.Items) == 0 {
				continue
			}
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
						liKey := idxKey + "-li-" + strconv.Itoa(itemIdx)
						ui.Row(c.Key(liKey)).FillWidth().MinWidth(0).Gap(0).AlignItems(ui.Start).Children(func() {
							ui.Box(c).Width(markerW).Shrink(0).Padding(0, 4, 0, 0).Children(func() {
								ui.Text(c, li.Marker).FontSize(mdOpts.Theme.FontSize).LineHeight(mdOpts.Theme.LineHeight).
									TextColor(tones.Secondary).SingleLine()
							})
							ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
								if li.English != "" {
									enEl := workbench.RenderMarkdown(c, li.English, mdOpts, false)
									a.registerBilingualCitationElement(c, p, pv, item, enEl)
								}
								if li.Chinese != "" {
									zhEl := workbench.RenderMarkdown(c, li.Chinese, trMdOpts, li.Streaming)
									noteChatStreamReveal(pv, zhEl)
									a.registerBilingualCitationElement(c, p, pv, item, zhEl)
								}
							})
						})
					}
				})

			case pair.Kind == translate.BlockCode || pair.Kind == translate.BlockRule:
				el := workbench.RenderMarkdown(c, pair.English, mdOpts, false)
				a.registerBilingualCitationElement(c, p, pv, item, el)

			case pair.Kind == translate.BlockHeading:
				ui.Column(c.Key(idxKey + "-hdr")).FillWidth().MinWidth(0).Gap(2).Children(func() {
					if pair.English != "" {
						enEl := workbench.RenderMarkdown(c, pair.English, mdOpts, false)
						a.registerBilingualCitationElement(c, p, pv, item, enEl)
					}
					if pair.Chinese != "" {
						a.renderBilingualSubtextWithRail(c, bilingualSubtextRailArgs{
							t: t, p: p, pv: pv, item: item,
							key: idxKey + "-zh", zhText: pair.Chinese, trMdOpts: trMdOpts, streaming: pair.Streaming,
						})
					}
				})

			default:
				ui.Column(c.Key(idxKey + "-blk")).FillWidth().MinWidth(0).Gap(3.5).Children(func() {
					if pair.English != "" {
						enEl := workbench.RenderMarkdown(c, pair.English, mdOpts, false)
						a.registerBilingualCitationElement(c, p, pv, item, enEl)
					}
					if pair.Chinese != "" {
						a.renderBilingualSubtextWithRail(c, bilingualSubtextRailArgs{
							t: t, p: p, pv: pv, item: item,
							key: idxKey + "-zh", zhText: pair.Chinese, trMdOpts: trMdOpts, streaming: pair.Streaming,
						})
					}
				})
			}
		}
	})
	return col
}

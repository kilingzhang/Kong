package main

import (
	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
	"kong/internal/agentsvc"
	"kong/locales"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	agentCardMonoFont                      = "SF Mono, Menlo, monospace"
	agentMaxThumbCacheEntries              = 64
	agentImageThumbRevalidateLocalTTL      = 1 * time.Second
	agentImageThumbRevalidateRemoteOKTTL   = 5 * time.Minute
	agentImageThumbRevalidateRemoteFailTTL = 10 * time.Second
	agentToolScrollMaxHeight               = float32(240)
	agentToolFullMaxHeadLines              = 900
	agentToolFullMaxTailLines              = 100
	agentToolFullDiffBudget                = 1000
)

var (
	agentTerminalIcon = iconRef{
		symbol: "terminal",
		weight: sfsymbols.Regular,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2" y="2.75" width="12" height="10.5" rx="2.2"/>` +
				`<path d="M5 6.1L7.3 8 5 9.9M8.3 9.9h2.7"/>` +
				`</svg>`,
		)),
	}
	agentMcpIcon = iconRef{
		symbol: "puzzlepiece.extension",
		weight: sfsymbols.Regular,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M4.2 3.2h2.2a1.4 1.4 0 1 1 2.8 0h2.2a1.1 1.1 0 0 1 1.1 1.1v2.2a1.4 1.4 0 1 1 0 2.8v2.2a1.1 1.1 0 0 1-1.1 1.1H9.2a1.4 1.4 0 1 1-2.8 0H4.2a1.1 1.1 0 0 1-1.1-1.1V4.3a1.1 1.1 0 0 1 1.1-1.1z"/>` +
				`</svg>`,
		)),
	}
	agentPlanIcon = iconRef{
		symbol: "checklist",
		weight: sfsymbols.Regular,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3 5.2l1.3 1.3 2.3-2.5M8.5 5.2h4.5M3 10.6l1.3 1.3 2.3-2.5M8.5 10.6h4.5"/>` +
				`</svg>`,
		)),
	}
	agentCollabIcon = iconRef{
		symbol: "person.2",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="6" cy="5.5" r="2.1"/>` +
				`<path d="M2.3 12.6c.4-2 2-3.2 3.7-3.2s3.3 1.2 3.7 3.2"/>` +
				`<circle cx="10.8" cy="6" r="1.7"/>` +
				`<path d="M11 9.6c1.4.2 2.5 1.2 2.8 2.8"/>` +
				`</svg>`,
		)),
	}
	agentDiffIcon   = agentSquarePenIcon
	agentMoreChevDn = iconRef{
		symbol: "chevron.down",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.8 6L8 10.2 12.2 6"/>` +
				`</svg>`,
		)),
	}
	agentMoreChevUp = iconRef{
		symbol: "chevron.up",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3.8 10.2L8 6l4.2 4.2"/>` +
				`</svg>`,
		)),
	}
	agentPlanRunIcon = iconRef{
		symbol: "arrow.trianglehead.2.clockwise",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M12.5 5.4A5 5 0 0 0 3.7 5.2M3.5 10.6a5 5 0 0 0 8.8.2"/>` +
				`<path d="M10.4 5.5h2.3V3.2M5.6 10.5H3.3v2.3"/>` +
				`</svg>`,
		)),
	}
	agentCompactIcon = iconRef{
		symbol: "arrow.down.right.and.arrow.up.left",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M3 3l3.6 3.6M6.6 3.6v3H3.6M13 13L9.4 9.4M9.4 12.4v-3h3"/>` +
				`</svg>`,
		)),
	}
)

type agentCardPalette struct {
	HeaderBg    ui.Color
	FooterBg    ui.Color
	SubHeaderBg ui.Color
	StickyBg    ui.Color
	FloatBg     ui.Color
	Sep         ui.Color
	BadgeBg     ui.Color
	BadgeBorder ui.Color
	AddBg       ui.Color
	AddBar      ui.Color
	DelBg       ui.Color
	DelBar      ui.Color
	HunkBg      ui.Color
}

func (a *app) agentCardColors(t *ui.Theme, p uiPalette, tones agentTones) agentCardPalette {
	opaque := func(col ui.Color) ui.Color {
		col.A = 255
		return col
	}
	_, paneActive, _, _ := a.mainSurfaces(t, p)
	base := opaque(p.Pane)
	if p.Pane.A == 0 {
		base = opaque(p.Canvas)
	}
	if paneActive.A > 0 {
		base = base.Mix(opaque(paneActive), float32(paneActive.A)/255)
	}
	cardSolid := base.Mix(opaque(tones.CardBg), float32(tones.CardBg.A)/255)
	floatBg := p.SurfaceRaised.Alpha(0.94)
	if a.material == 0 {
		if t.Dark {
			floatBg = opaque(cardSolid.Mix(ui.Hex("#ffffff"), 0.07)).Alpha(0.92)
		} else {
			floatBg = opaque(cardSolid.Mix(ui.Hex("#ffffff"), 0.54)).Alpha(0.92)
		}
	}

	if a.material == 0 {
		if t.Dark {
			return agentCardPalette{
				HeaderBg:    ui.RGBA(255, 255, 255, 0.032),
				FooterBg:    ui.RGBA(255, 255, 255, 0.018),
				SubHeaderBg: ui.RGBA(0, 0, 0, 0.14),
				StickyBg:    opaque(cardSolid.Mix(ui.Hex("#ffffff"), 0.03)),
				FloatBg:     floatBg,
				Sep:         ui.RGBA(255, 255, 255, 0.065),
				BadgeBg:     ui.RGBA(255, 255, 255, 0.07),
				BadgeBorder: ui.RGBA(255, 255, 255, 0.11),
				AddBg:       p.Success.Alpha(0.14),
				AddBar:      p.Success.Alpha(0.75),
				DelBg:       p.Danger.Alpha(0.14),
				DelBar:      p.Danger.Alpha(0.75),
				HunkBg:      p.Info.Alpha(0.08),
			}
		}
		return agentCardPalette{
			HeaderBg:    ui.RGBA(255, 255, 255, 0.34),
			FooterBg:    ui.RGBA(0, 0, 0, 0.018),
			SubHeaderBg: ui.RGBA(0, 0, 0, 0.028),
			StickyBg:    opaque(cardSolid.Mix(ui.Hex("#ffffff"), 0.36)),
			FloatBg:     floatBg,
			Sep:         ui.RGBA(0, 0, 0, 0.065),
			BadgeBg:     ui.RGBA(0, 0, 0, 0.048),
			BadgeBorder: ui.RGBA(0, 0, 0, 0.085),
			AddBg:       p.Success.Alpha(0.09),
			AddBar:      p.Success.Alpha(0.72),
			DelBg:       p.Danger.Alpha(0.09),
			DelBar:      p.Danger.Alpha(0.72),
			HunkBg:      p.Info.Alpha(0.055),
		}
	}
	if t.Dark {
		return agentCardPalette{
			HeaderBg:    p.SurfaceRaised.Alpha(0.56),
			FooterBg:    p.Canvas.Alpha(0.32),
			SubHeaderBg: p.Canvas.Alpha(0.28),
			StickyBg:    opaque(cardSolid.Mix(opaque(p.SurfaceRaised), 0.72)),
			FloatBg:     floatBg,
			Sep:         tones.CardBorder,
			BadgeBg:     p.SurfaceRaised,
			BadgeBorder: p.Border,
			AddBg:       p.Success.Alpha(0.13),
			AddBar:      p.Success.Alpha(0.75),
			DelBg:       p.Danger.Alpha(0.13),
			DelBar:      p.Danger.Alpha(0.75),
			HunkBg:      p.Info.Alpha(0.08),
		}
	}
	return agentCardPalette{
		HeaderBg:    p.SurfaceRaised,
		FooterBg:    p.Canvas.Alpha(0.42),
		SubHeaderBg: p.Text.Alpha(0.03),
		StickyBg:    opaque(p.SurfaceRaised),
		FloatBg:     floatBg,
		Sep:         tones.CardBorder,
		BadgeBg:     p.Text.Alpha(0.05),
		BadgeBorder: p.Border,
		AddBg:       p.Success.Alpha(0.085),
		AddBar:      p.Success.Alpha(0.72),
		DelBg:       p.Danger.Alpha(0.085),
		DelBar:      p.Danger.Alpha(0.72),
		HunkBg:      p.Info.Alpha(0.055),
	}
}

func agentToolFileIcon(path string) iconRef {
	if agentsvc.IsAudioAttachmentExt(path) {
		return agentAudioWaveIcon
	}
	if isImageFileExt(path) {
		return agentVisionIcon
	}
	return fileDocIcon
}

// renderCodexToolCard renders a specialized, Reference-styled tool card with
// compact-first disclosure and an optional "More" / "Show less" footer.
type agentToolCardAction struct {
	kind    string // "open" | "copy"
	key     string
	label   string
	tooltip string
	payload string
	onOpen  func()
}

type agentToolCardPrep struct {
	hasMore      bool
	hiddenLines  int
	stickyTop    bool
	scrollAlways bool
	actions      []agentToolCardAction
	renderHeader func()
	renderBody   func(expandedView bool)
}

func agentToolCopyAction(key, tooltip, payload string) (agentToolCardAction, bool) {
	if strings.TrimSpace(payload) == "" {
		return agentToolCardAction{}, false
	}
	return agentToolCardAction{
		kind:    "copy",
		key:     key,
		tooltip: tooltip,
		payload: payload,
	}, true
}

func renderToolCardFloatingActions(
	c *ui.Context, p uiPalette, tones agentTones, ct agentCardPalette, sv *agentSessionView,
	itemID string, hasScrollbar, cardHovered bool, actions []agentToolCardAction,
) {
	if len(actions) == 0 {
		return
	}
	rightInset := float32(4)
	if hasScrollbar {
		rightInset = 10
	}
	anyCopied := false
	for _, act := range actions {
		if act.kind == "copy" && agentToolCopyActive(c, sv, act.key) {
			anyCopied = true
		}
	}
	actsRow := ui.Row(c.Key("tool-float-acts-" + itemID)).Padding(1).Gap(1).Radius(6).
		AlignItems(ui.Center).Absolute().Top(3).Right(rightInset).ZIndex(5)
	touch := usesTouchControls(c)
	btnSize := float32(22)
	if touch {
		btnSize = 36
	}
	showActs := touch || cardHovered || actsRow.Hovered() || anyCopied
	shadowA := float32(0.05)
	if c.Theme().Dark {
		shadowA = 0.10
	}
	actsRow.Background(ct.FloatBg).Border(0.5, ct.Sep).
		Shadow(0, 1, 4, 0, ui.RGBA(0, 0, 0, shadowA))
	if motionContextDisabled(c) {
		if showActs {
			actsRow.Opacity(1)
		} else {
			actsRow.Opacity(0)
		}
	} else {
		pose := ui.Pose{Fade: 1, Y: 2}
		if showActs {
			pose = ui.Pose{Fade: 0, Y: 0}
		}
		actsRow.AnimatePose(pose, motionMicroAnim(motionContextMode(c)))
	}
	actsRow.Children(func() {
		for _, act := range actions {
			switch act.kind {
			case "open":
				btn := ui.ButtonBase(c.Key("tool-open-"+act.key)).Size(btnSize, btnSize).Radius(6).Center().Shrink(0).
					Label(act.label).Tooltip(act.tooltip)
				openCol := tones.Secondary
				if btn.Pressed() {
					btn.Background(p.Pressed)
					openCol = p.Text
				} else if touchHover(c, btn) {
					btn.Background(p.Hover)
					openCol = p.Text
				}
				applyTouchPressScale(c, btn, 0.90, motionContextDisabled(c))
				btn.Children(func() {
					externalOpenIcon.standardView(c, openCol)
				})
				if act.onOpen != nil {
					onOpen := act.onOpen
					btn.OnClick(func() {
						playTouchHapticSelection(c)
						onOpen()
					})
				}
			case "copy":
				renderToolCardCopyButton(c, p, tones, sv, act.key, act.tooltip, act.payload)
			}
		}
	})
}

func (a *app) renderAgentToolCard(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	traceMdOpts *markdown.Options, pv *agentPaneView, blockID string, sv *agentSessionView,
	projectRoot string, item *agentRenderItem, image *agentImageView,
) {
	ct := a.agentCardColors(t, p, tones)
	services := c.Services()
	failed := item.Status != "interrupted" && (item.Status == "failed" || (item.ExitCode != nil && *item.ExitCode != 0))
	itemKey := agentItemKey(item)
	full := sv.isToolFullExpanded(item)

	isShellCard := item.Kind == "command"
	if isShellCard {
		if cmdKind, _ := classifyAgentCommandCard(item); cmdKind != "command" {
			isShellCard = false
		}
	}
	cardBg := tones.CardBg
	cardBorder := tones.CardBorder
	cardBorderW := float32(0.5)
	if isShellCard {
		if t.Dark {
			cardBg = p.Text.Alpha(0.028)
			cardBorder = p.Text.Alpha(0.12)
		} else {
			cardBg = p.Text.Alpha(0.014)
			cardBorder = p.Text.Alpha(0.10)
		}
		cardBorderW = 0.75
	}
	card := ui.Column(c.Key("tool-card-"+itemKey)).Radius(10).MinHeight(30).FillWidth().
		Background(cardBg).Border(cardBorderW, cardBorder).MinWidth(0).Shrink(0).Clip()
	trackAgentDisclosureAnchor(pv, "tool-more:"+itemKey, card)
	cardHovered := card.Hovered()

	moreProg := a.agentProgress(card, "tool-more", full, c)
	if pv != nil && ((full && moreProg < 0.999) || (!full && moreProg > 0.005)) {
		pv.scrollAnchor.disclosureAnimating = true
	}
	showFullBody := full || moreProg > 0.005

	var prep agentToolCardPrep

	card.Children(func() {
		if strings.TrimSpace(item.ApprovalOutcome) != "" {
			renderAgentToolOutcomeRow(c, p, tones, ct, tx, item)
		}

		isSecretAnswered := item.ApprovalOutcome == "answered" &&
			(item.Kind == "user_input" || item.Kind == "userInput" ||
				strings.Contains(strings.ToLower(item.Query), `"issecret":true`))
		if !isSecretAnswered {
			var cardMdOpts *markdown.Options
			switch item.Kind {
			case "mcp_tool", "web_search", "plan", "collab":
				cardMdOpts = a.agentCardMarkdownOptions(c, t, p, tones, ct, pv, blockID, projectRoot, tx)
			case "command", "file_change", "image_view":
			default:
				cardMdOpts = a.agentCardMarkdownOptions(c, t, p, tones, ct, pv, blockID, projectRoot, tx)
			}
			_ = traceMdOpts
			switch item.Kind {
			case "command":
				cmdKind, primaryAct := classifyAgentCommandCard(item)
				switch cmdKind {
				case "search":
					prep = a.prepareAgentSearchCard(c, t, p, tones, ct, tx, blockID, sv, projectRoot, item, primaryAct, showFullBody)
				case "read":
					prep = a.prepareAgentReadCard(c, t, p, tones, ct, tx, blockID, projectRoot, item, primaryAct, showFullBody)
				case "list_files":
					prep = a.prepareAgentListFilesCard(c, p, tones, ct, tx, blockID, projectRoot, item, primaryAct, showFullBody)
				default:
					prep = a.prepareAgentShellCard(c, p, tones, ct, tx, sv, projectRoot, item, failed, cardHovered, showFullBody)
				}
			case "file_change":
				prep = a.prepareAgentFileChangeCard(c, t, p, tones, ct, tx, blockID, sv, projectRoot, item, showFullBody)
			case "mcp_tool":
				prep = a.prepareAgentMcpCard(c, t, p, tones, ct, tx, cardMdOpts, blockID, projectRoot, item, failed)
			case "web_search":
				prep = a.prepareAgentWebSearchCard(c, p, tones, ct, tx, cardMdOpts, item)
			case "image_view":
				prep = a.prepareAgentImageViewCard(c, p, tones, ct, tx, blockID, projectRoot, item, image)
			case "plan":
				prep = a.prepareAgentPlanCard(c, p, tones, tx, cardMdOpts, item)
			case "collab":
				prep = a.prepareAgentCollabCard(c, p, tones, ct, tx, cardMdOpts, item)
			default:
				rc := agentTraceCardRenderCtx{palette: p, tones: tones, cardPalette: ct, tx: tx, cardMdOpts: cardMdOpts}
				if bPrep, ok := a.prepareAgentTraceStepCard(c, rc, blockID, projectRoot, item); ok {
					prep = bPrep
				} else {
					prep = a.prepareAgentGenericCard(c, tones, cardMdOpts, item)
				}
			}
		}

		if prep.renderHeader != nil {
			prep.renderHeader()
		}

		renderBodyArea := func() {
			if prep.renderBody == nil {
				return
			}
			bodyClip := ui.Column(c.Key("tool-body-clip-" + itemKey)).FillWidth().MinWidth(0).Shrink(0)
			if !prep.hasMore && prep.renderHeader == nil && strings.TrimSpace(item.ApprovalOutcome) == "" {
				bodyClip.MinHeight(30).Justify(ui.Center)
			}
			var bodyInner ui.Element
			useScrollViewport := showFullBody || prep.scrollAlways
			if !useScrollViewport {
				if st := sv.disclosures.toolScrolls[itemKey]; st != nil {
					st.X, st.Y = 0, 0
				}
				sv.closeToolNavsForItem(itemKey)
				bodyClip.Children(func() {
					bodyInner = ui.Column(c.Key("tool-body-inner-" + itemKey)).FillWidth().MinWidth(0).Shrink(0)
					bodyInner.Children(func() {
						prep.renderBody(false)
					})
				})
				sv.disclosures.toolCompactHeights[itemKey] = bodyInner.LayoutBounds().H
			} else {
				st := sv.toolScrollState(itemKey)
				var sc ui.Element
				bodyClip.Children(func() {
					maxH := agentToolScrollMaxHeight
					if isShellCard {
						maxH = 208
					}
					sc = ui.Scroll(c.Key("tool-body-scroll-"+itemKey)).FillWidth().Shrink(0).
						MaxHeight(maxH).TrackScroll(st).
						ScrollbarAxes(false, true).KeepScrollbars(true).
						ScrollbarInsets(4, 1, 4, 0).
						ScrollbarStyle(ui.ScrollbarStyle{
							TrackWidth: 9,
							ThumbWidth: 4,
							Radius:     2,
							MinLength:  24,
							Thumb:      tones.Tertiary.Alpha(0.46),
							Hover:      tones.Secondary.Alpha(0.72),
							Active:     tones.Secondary.Alpha(0.92),
						})
					// Avoid sc.MaskLinearGradient on scrollable tool cards: gradient clip
					// masks disable GPU analytic clipping and trigger CPU ClipMask
					// rasterization for every inner rounded element on every frame.
					sc.Children(func() {
						bodyInner = ui.Column(c.Key("tool-body-inner-" + itemKey)).FillWidth().MinWidth(0).Shrink(0)
						bodyInner.Children(func() {
							prep.renderBody(true)
						})
					})
				})
				if !prep.scrollAlways && moreProg < 0.999 {
					startH := sv.disclosures.toolCompactHeights[itemKey]
					targetH := sc.LayoutBounds().H
					if startH > 0 {
						if targetH > startH {
							bodyClip.ClipY().Height(startH + (targetH-startH)*moreProg)
						} else if targetH <= 0 {
							bodyClip.ClipY().Height(startH)
						}
					}
				}
			}
		}

		sessID := ""
		if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
			sessID = blk.SessionID
		}

		floatInBodyHost := !prep.stickyTop && len(prep.actions) > 0 && prep.renderBody != nil
		if prep.renderBody != nil {
			ui.Column(c.Key("tool-body-host-" + itemKey)).FillWidth().MinWidth(0).Shrink(0).Children(func() {
				renderBodyArea()
				if floatInBodyHost {
					hasScrollbar := (showFullBody || prep.scrollAlways) && sv.toolScrollState(itemKey).MaxY > 2
					renderToolCardFloatingActions(c, p, tones, ct, sv, itemKey, hasScrollbar, cardHovered, prep.actions)
				}
			})
		} else if item.detailMeta.DetailTruncated {
			ui.Box(c.Key("tool-pull-empty-"+itemKey)).Padding(6, 10).FillWidth().MinWidth(0).Children(func() {
				a.renderAgentItemPullStatus(c, t, p, tones, tx, sessID, sv, item, "tool-empty-"+itemKey)
			})
		}

		if item.Completed && !failed && len(item.Media) == 0 && (item.Kind == "command" || item.Kind == "mcp_tool") {
			a.renderAgentToolOutputMedia(c, card, p, tones, tx, blockID, projectRoot, item)
		}

		if item.detailMeta.DetailTruncated && prep.renderBody != nil {
			ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
			ui.Box(c.Key("tool-pull-foot-"+itemKey)).Padding(3, 10).FillWidth().Background(ct.FooterBg).MinWidth(0).Children(func() {
				a.renderAgentItemPullStatus(c, t, p, tones, tx, sessID, sv, item, "tool-foot-"+itemKey)
			})
		}

		if prep.hasMore {
			ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
			var moreLabel string
			switch {
			case full:
				moreLabel = tx.AgentToolShowLess()
			case prep.hiddenLines > 0:
				moreLabel = tx.AgentToolShowMoreLines(prep.hiddenLines)
			default:
				moreLabel = tx.AgentToolShowMore()
			}
			moreBtn := ui.ButtonBase(c.Key("tool-more-btn-"+itemKey)).Height(workspaceControlSize(c, 26)).FillWidth().Padding(0, 10).
				Gap(5).AlignItems(ui.Center).Justify(ui.Center).MinWidth(0).Label(moreLabel)
			if moreBtn.Pressed() {
				moreBtn.Background(p.Pressed)
			} else if moreBtn.Hovered() {
				moreBtn.Background(p.Hover)
			} else {
				moreBtn.Background(ct.FooterBg)
			}
			moreBtn.Children(func() {
				chev := agentMoreChevDn
				if full {
					chev = agentMoreChevUp
				}
				chev.standardView(c, tones.Secondary).Shrink(0)
				ui.Text(c, moreLabel).FontSize(11).FontWeight(500).TextColor(tones.Secondary).
					FontFeatures("tnum").SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			})
			moreBtn.OnClick(func() {
				next := !full
				armAgentDisclosureAnchor(pv, "tool-more:"+itemKey, card, a.agentMotionDisabled(c))
				sv.setToolFullExpanded(item, next)
				if next {
					sv.disclosures.disclosureExpandSeq++
					if item.detailMeta.DetailTruncated && sessID != "" {
						item.detailMeta.DetailError = false
						a.agentPullItemDetail(sessID, item.TurnID, item.ID)
					}
				} else {
					sv.closeToolNavsForItem(itemKey)
					if item.ID != "" && item.ID != itemKey {
						sv.closeToolNavsForItem(item.ID)
					}
					if pv != nil && pv.scrollAnchor.holdScrollFrames < 2 {
						pv.scrollAnchor.holdScrollFrames = 2
					}
				}
				services.Invalidate()
			})
		}

		if !floatInBodyHost && !prep.stickyTop && len(prep.actions) > 0 {
			hasScrollbar := showFullBody && sv.toolScrollState(itemKey).MaxY > 2
			renderToolCardFloatingActions(c, p, tones, ct, sv, itemKey, hasScrollbar, cardHovered, prep.actions)
		}
	})
}

type agentLineWindow struct {
	headEnd     int
	tailStart   int
	hiddenCount int
}

func computeAgentLineWindow(total, headCap, tailCap, minOverflow int) agentLineWindow {
	capTotal := headCap + tailCap
	if capTotal <= 0 || total <= capTotal+minOverflow {
		return agentLineWindow{headEnd: total, tailStart: total}
	}
	if tailCap <= 0 {
		return agentLineWindow{
			headEnd:     headCap,
			tailStart:   total,
			hiddenCount: total - headCap,
		}
	}
	return agentLineWindow{
		headEnd:     headCap,
		tailStart:   total - tailCap,
		hiddenCount: total - headCap - tailCap,
	}
}

func agentSplitLines(raw string) []string {
	trimmed := strings.TrimRight(raw, "\r\n")
	if trimmed == "" {
		return nil
	}
	lines := strings.Split(trimmed, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], "\r")
	}
	return lines
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func agentCommandClamped(cmd string) bool {
	return strings.Contains(cmd, "\n") || utf8.RuneCountInString(cmd) > 90
}

func countAgentSearchMatches(output string) int {
	n := 0
	for _, l := range agentSplitLines(output) {
		if parseSearchOutputLine(l, "").isMatch {
			n++
		}
	}
	return n
}

func collectAgentListEntries(output string) []string {
	rawLines := agentSplitLines(output)
	entries := make([]string, 0, len(rawLines))
	for _, l := range rawLines {
		if s := strings.TrimSpace(l); s != "" {
			entries = append(entries, s)
		}
	}
	return entries
}

func agentPlanProgress(body string) (int, int) {
	if body == "" {
		return 0, 0
	}
	_, steps := parseAgentPlanBody(body)
	done := 0
	for _, st := range steps {
		if st.state == "done" {
			done++
		}
	}
	return done, len(steps)
}

func agentToolCopyActive(c *ui.Context, sv *agentSessionView, copyKey string) bool {
	if sv == nil || copyKey == "" || sv.disclosures.copiedToolKey != copyKey {
		return false
	}
	rem := 1500*time.Millisecond - c.Now().Sub(sv.disclosures.copiedToolAt)
	if rem > 0 {
		c.After(rem)
		return true
	}
	return false
}

func renderToolCardCopyButton(c *ui.Context, p uiPalette, tones agentTones, sv *agentSessionView, copyKey, tooltip, payload string) {
	if strings.TrimSpace(payload) == "" {
		return
	}
	services := c.Services()
	copied := agentToolCopyActive(c, sv, copyKey)
	btnSize := float32(22)
	if usesTouchControls(c) {
		btnSize = 36
	}
	btn := ui.ButtonBase(c.Key("tool-copy-"+copyKey)).Size(btnSize, btnSize).Radius(6).Center().Shrink(0).
		Label(tooltip).Tooltip(tooltip)
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if touchHover(c, btn) {
		btn.Background(p.Hover)
	}
	applyTouchPressScale(c, btn, 0.90, motionContextDisabled(c))
	ic := copyIcon
	col := tones.Secondary
	if copied {
		ic = copiedIcon
		col = p.Success
	} else if touchHover(c, btn) || btn.Pressed() {
		col = p.Text
	}
	btn.Children(func() { applyIconSwapTransition(c, ic.standardView(c, col)) })
	now := c.Now()
	btn.OnClick(func() {
		playTouchHapticSuccess(c)
		services.WriteClipboard(payload)
		sv.disclosures.copiedToolKey = copyKey
		sv.disclosures.copiedToolAt = now
		services.Invalidate()
	})
}

func renderToolCardBadge(c *ui.Context, bg, border, fg ui.Color, label string, tnum bool) {
	box := ui.Box(c).Padding(1, 5).Radius(4).Background(bg).Shrink(0)
	if border.A > 0 {
		box.Border(0.5, border)
	}
	box.Children(func() {
		txt := ui.Text(c, label).FontSize(10).FontWeight(500).TextColor(fg).SingleLine()
		if tnum {
			txt.FontFeatures("tnum")
		}
	})
}

func agentToolItemHasDetailsBelow(item *agentRenderItem) bool {
	if item == nil {
		return false
	}
	if item.ApprovalOutcome == "answered" &&
		(item.Kind == "user_input" || item.Kind == "userInput" ||
			strings.Contains(strings.ToLower(item.Query), `"issecret":true`)) {
		return false
	}
	switch item.Kind {
	case "file_change":
		return len(item.Changes) > 0
	case "mcp_tool", "web_search", "plan", "collab":
		return true
	case "image_view":
		return strings.TrimSpace(item.Query) != "" || strings.TrimSpace(item.Text) != "" || strings.TrimSpace(item.Output) != ""
	default:
		return strings.TrimSpace(item.Command) != "" || strings.TrimSpace(item.Output) != "" || strings.TrimSpace(item.Text) != ""
	}
}

func renderAgentToolOutcomeRow(
	c *ui.Context, p uiPalette, tones agentTones, ct agentCardPalette, tx locales.Messages, item *agentRenderItem,
) {
	if item == nil {
		return
	}
	outcome := strings.TrimSpace(item.ApprovalOutcome)
	if outcome == "" {
		return
	}
	var (
		label   string
		bg      ui.Color
		border  ui.Color
		fg      ui.Color
		ic      iconRef
		icColor ui.Color
	)
	switch outcome {
	case "accepted":
		label = tx.AgentReqOutcomeAccepted()
		bg = p.SuccessContainer
		border = p.Success.Alpha(0.28)
		fg = p.SuccessOnContainer
		ic = statusDoneIcon
		icColor = p.Success
	case "acceptedForSession":
		label = tx.AgentReqOutcomeAcceptedSession()
		bg = p.SuccessContainer
		border = p.Success.Alpha(0.28)
		fg = p.SuccessOnContainer
		ic = statusDoneIcon
		icColor = p.Success
	case "acceptedWithRule":
		label = tx.AgentReqOutcomeAcceptedRule()
		bg = p.SuccessContainer
		border = p.Success.Alpha(0.28)
		fg = p.SuccessOnContainer
		ic = statusDoneIcon
		icColor = p.Success
	case "declined":
		label = tx.AgentReqOutcomeDeclined()
		bg = p.WarningContainer
		border = p.Warning.Alpha(0.30)
		fg = p.WarningOnContainer
		ic = statusBlockedIcon
		icColor = p.Warning
	case "cancelled":
		label = tx.AgentReqOutcomeCancelled()
		bg = ct.BadgeBg
		border = ct.BadgeBorder
		fg = tones.Secondary
		ic = closeIcon
		icColor = tones.Secondary
	case "answered":
		label = tx.AgentReqOutcomeAnswered()
		bg = p.AccentContainer
		border = p.Accent.Alpha(0.28)
		fg = p.AccentOnContainer
		ic = statusDoneIcon
		icColor = p.Accent
	default:
		label = outcome
		bg = ct.BadgeBg
		border = ct.BadgeBorder
		fg = tones.Secondary
		ic = infoIcon
		icColor = tones.Secondary
	}

	ui.Row(c.Key("tool-outcome-row-"+item.ID)).FillWidth().Padding(4, 8).Gap(6).
		AlignItems(ui.Center).Background(ct.SubHeaderBg).MinWidth(0).Children(func() {
		ic.standardView(c, icColor).Shrink(0)
		renderToolCardBadge(c, bg, border, fg, label, false)
		switch item.HandlerAttribution {
		case "dispatcher":
			renderToolCardBadge(c, p.InfoContainer, p.Info.Alpha(0.26), p.InfoOnContainer, tx.AgentReqAttrByDispatcher(), false)
		case "user":
			renderToolCardBadge(c, ct.BadgeBg, ct.BadgeBorder, tones.Secondary, tx.AgentReqAttrByUser(), false)
		}
	})
	if agentToolItemHasDetailsBelow(item) {
		ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
	}
}

func (a *app) renderToolCardEllipsisRow(c *ui.Context, tones agentTones) {
	ui.Row(c).Padding(2, 10).MinWidth(0).Children(func() {
		ui.Text(c, "…").Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(11)).TextColor(tones.Tertiary).SingleLine()
	})
}

func renderToolCardSectionTitle(c *ui.Context, tones agentTones, title string) {
	ui.Text(c, title).FontSize(10).FontWeight(600).TextColor(tones.Tertiary).SingleLine()
}

func agentTokenizeLine(lang *editor.Language, ct *editor.Theme, state uint64, line string, fallback ui.Color) ([]ui.Span, uint64) {
	if lang == nil || lang.Tokenizer == nil {
		if line == "" {
			return []ui.Span{{Text: " ", Color: fallback}}, state
		}
		return []ui.Span{{Text: line, Color: fallback}}, state
	}
	toks, nextState := lang.Tokenizer.Tokenize(line, state, nil)
	if len(toks) == 0 {
		if line == "" {
			return []ui.Span{{Text: " ", Color: fallback}}, nextState
		}
		return []ui.Span{{Text: line, Color: fallback}}, nextState
	}
	spans := make([]ui.Span, 0, len(toks)+1)
	start := 0
	for _, tok := range toks {
		end := min(tok.End, len(line))
		if end <= start {
			continue
		}
		col := fallback
		if c := ct.Tokens[tok.Kind].Color; c.A > 0 {
			col = c
		}
		sp := ui.Span{Text: line[start:end], Color: col}
		if st := ct.Tokens[tok.Kind]; st.Bold {
			sp.Weight = 600
		} else if st.Italic {
			sp.Italic = true
		}
		spans = append(spans, sp)
		start = end
	}
	if start < len(line) {
		spans = append(spans, ui.Span{Text: line[start:], Color: fallback})
	}
	if len(spans) == 0 {
		spans = append(spans, ui.Span{Text: " ", Color: fallback})
	}
	return spans, nextState
}

func (a *app) agentResolveClickableFile(blockID, projectRoot, rawPath string, line int) (filePreviewTarget, bool) {
	tgt, ok := parseFilePreviewTarget(rawPath, projectRoot)
	if !ok {
		return filePreviewTarget{}, false
	}
	exists, _ := a.agentCachedFileExistsForServer(a.blockWorkspaceServerIDByID(blockID), tgt.Path)
	if !exists {
		return filePreviewTarget{}, false
	}
	if tgt.Line == 0 && line > 0 {
		tgt.Line = line
	}
	return tgt, true
}

func classifyAgentCommandCard(item *agentRenderItem) (string, *agentsvc.CommandActionMeta) {
	if len(item.Actions) == 0 {
		return "command", nil
	}
	first := &item.Actions[0]
	if first.Kind == "search" {
		return "search", first
	}
	if first.Kind == "read" || first.Kind == "list_files" {
		consistent := true
		for i := 1; i < len(item.Actions); i++ {
			k := item.Actions[i].Kind
			if k != "" && k != "unknown" && k != first.Kind {
				consistent = false
				break
			}
		}
		if consistent {
			return first.Kind, first
		}
	}
	return "command", nil
}

// ---- Sticky Section Headers & Compound Search Attribution ----

type agentSectionNavEntry struct {
	rel     string
	rawPath string
	matches int
	adds    int
	dels    int
	kindTag string // "", "add", "delete", "move"
	target  filePreviewTarget
	canOpen bool
}

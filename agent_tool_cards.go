package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/internal/workbench"
	"kong/locales"
)

const (
	agentCardMonoFont                      = "SF Mono, Menlo, monospace"
	agentMaxThumbCacheEntries              = 64
	agentImageThumbRevalidateLocalTTL      = 1 * time.Second
	agentImageThumbRevalidateRemoteOKTTL   = 5 * time.Minute
	agentImageThumbRevalidateRemoteFailTTL = 10 * time.Second
	agentToolScrollMaxHeight               = float32(240)
	agentToolFullMaxHeadLines          = 900
	agentToolFullMaxTailLines          = 100
	agentToolFullDiffBudget            = 1000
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

// codexToolStepIcon picks the semantic step icon and calm tone shown beside the
// disclosure chevron in the trace rail.
func agentToolStepIcon(item *agentRenderItem, p uiPalette, tones agentTones, active, running, failed, declined bool) (iconRef, ui.Color) {
	var ic iconRef
	switch item.Kind {
	case "command":
		ic = agentTerminalIcon
		for _, act := range item.Actions {
			switch act.Kind {
			case "read":
				ic = agentToolFileIcon(firstNonEmpty(act.Path, act.Name))
			case "list_files":
				ic = agentFolderIcon
			case "search":
				ic = agentSearchIcon
			default:
				continue
			}
			break
		}
	case "file_change":
		ic = agentDiffIcon
	case "mcp_tool":
		ic = agentMcpIcon
	case "web_search":
		ic = globeIcon
	case "image_view":
		ic = agentVisionIcon
	case "plan":
		ic = agentPlanIcon
	case "collab":
		ic = agentCollabIcon
	case "compaction":
		ic = agentCompactIcon
	default:
		if ic2, col2, ok := agentBatch1StepIcon(item, p, tones, active, running, failed, declined); ok {
			return ic2, col2
		}
		ic = fileDocIcon
	}

	col := tones.Tertiary
	switch {
	case running:
		col = p.Accent
	case failed:
		col = p.Danger
	case declined:
		col = p.Warning
	case active:
		col = tones.Secondary
	}
	return ic, col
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
		Shadow(0, 1, 4, 0, ui.RGBA(0, 0, 0, shadowA)).
		IgnoreInput(!showActs)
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
		pv.disclosureAnimating = true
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
				if bPrep, ok := a.prepareAgentBatch1Card(c, p, tones, ct, tx, cardMdOpts, blockID, projectRoot, item); ok {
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
				if st := sv.toolScrolls[itemKey]; st != nil {
					st.X, st.Y = 0, 0
				}
				sv.closeToolNavsForItem(itemKey)
				bodyClip.Children(func() {
					bodyInner = ui.Column(c.Key("tool-body-inner-" + itemKey)).FillWidth().MinWidth(0).Shrink(0)
					bodyInner.Children(func() {
						prep.renderBody(false)
					})
				})
				sv.toolCompactHeights[itemKey] = bodyInner.LayoutBounds().H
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
					startH := sv.toolCompactHeights[itemKey]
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
		} else if item.DetailTruncated {
			ui.Box(c.Key("tool-pull-empty-"+itemKey)).Padding(6, 10).FillWidth().MinWidth(0).Children(func() {
				a.renderAgentItemPullStatus(c, t, p, tones, tx, sessID, sv, item, "tool-empty-"+itemKey)
			})
		}

		if item.Completed && !failed && len(item.Media) == 0 && (item.Kind == "command" || item.Kind == "mcp_tool") {
			a.renderAgentToolOutputMedia(c, card, p, tones, tx, blockID, projectRoot, item)
		}

		if item.DetailTruncated && prep.renderBody != nil {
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
					sv.disclosureExpandSeq++
					if item.DetailTruncated && sessID != "" {
						item.DetailError = false
						a.agentPullItemDetail(sessID, item.TurnID, item.ID)
					}
				} else {
					sv.closeToolNavsForItem(itemKey)
					if item.ID != "" && item.ID != itemKey {
						sv.closeToolNavsForItem(item.ID)
					}
					if pv != nil && pv.holdScrollFrames < 2 {
						pv.holdScrollFrames = 2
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

func agentShellCommandNeedsPrompt(cmd string) bool {
	return agentCommandClamped(strings.TrimSpace(cmd))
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
	if sv == nil || copyKey == "" || sv.copiedToolKey != copyKey {
		return false
	}
	rem := 1500*time.Millisecond - c.Now().Sub(sv.copiedToolAt)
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
		sv.copiedToolKey = copyKey
		sv.copiedToolAt = now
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

func (a *app) renderAgentStickySectionHeader(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, ct agentCardPalette, tx locales.Messages,
	blockID string, sv *agentSessionView, projectRoot string, itemID, secKeyPrefix string,
	secIdx int, navEntries []agentSectionNavEntry, extraRight func(),
) {
	if secIdx < 0 || secIdx >= len(navEntries) {
		return
	}
	ent := navEntries[secIdx]
	services := c.Services()

	stickyCol := ui.Column(c.Key(secKeyPrefix + "-sticky-" + strconv.Itoa(secIdx))).FillWidth().MinWidth(0).Shrink(0).
		Background(ct.StickyBg).Sticky().Top(0).ZIndex(2)
	stickyCol.Children(func() {
		if secIdx > 0 {
			ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
		}
		ui.Row(c.Key(secKeyPrefix+"-hdrrow-"+strconv.Itoa(secIdx))).Height(26).Padding(0, 12, 0, 8).
			Gap(6).AlignItems(ui.Center).FillWidth().MinWidth(0).Children(func() {
			switch ent.kindTag {
			case "add":
				renderToolCardBadge(c, p.SuccessContainer, ui.Color{}, p.SuccessOnContainer, tx.AgentToolDiffAdded(), false)
			case "delete":
				renderToolCardBadge(c, p.DangerContainer, ui.Color{}, p.DangerOnContainer, tx.AgentToolDiffDeleted(), false)
			case "move":
				renderToolCardBadge(c, p.InfoContainer, ui.Color{}, p.InfoOnContainer, tx.AgentToolDiffMoved(), false)
			}

			monoFont := a.monoFontFamily()
			badgeFont := a.scaledCardMonoFont(10)
			labelFont := a.scaledCardMonoFont(10.5)
			drawFile := func(hovered bool) {
				agentToolFileIcon(ent.rawPath).standardView(c, tones.Secondary).Shrink(0)
				ui.Text(c, ent.rel).Font(monoFont).FontSize(labelFont).FontWeight(500).TextColor(p.Text).
					SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
				if ent.matches > 0 {
					ui.Text(c, strconv.Itoa(ent.matches)).Font(monoFont).FontSize(badgeFont).
						TextColor(tones.Tertiary).FontFeatures("tnum").SingleLine().Shrink(0)
				}
				if ent.adds > 0 {
					ui.Text(c, "+"+strconv.Itoa(ent.adds)).Font(monoFont).FontSize(badgeFont).
						TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
				}
				if ent.dels > 0 {
					ui.Text(c, "-"+strconv.Itoa(ent.dels)).Font(monoFont).FontSize(badgeFont).
						TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
				}
				if hovered {
					externalOpenIcon.standardView(c, tones.Tertiary).Shrink(0)
				}
			}

			if ent.canOpen {
				fBtn := ui.ButtonBase(c.Key(secKeyPrefix+"-fbtn-"+strconv.Itoa(secIdx))).Height(21).Padding(0, 6).Radius(5).
					Gap(5).AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).Shrink(1).MaxWidthPercent(100).
					Label(ent.rel).Tooltip(tx.FilePreviewOpenSplit())
				if fBtn.Pressed() {
					fBtn.Background(p.Pressed)
				} else if fBtn.Hovered() {
					fBtn.Background(p.Hover)
				} else {
					fBtn.Background(ct.BadgeBg)
				}
				fBtn.Children(func() { drawFile(fBtn.Hovered()) })
				fBtn.OnClick(func() {
					a.openFilePreviewFromBlock(blockID, projectRoot, ent.target)
					services.Invalidate()
				})
			} else {
				ui.Row(c.Key(secKeyPrefix+"-frow-"+strconv.Itoa(secIdx))).Height(21).Padding(0, 6).Radius(5).
					Gap(5).AlignItems(ui.Center).Background(ct.BadgeBg).MinWidth(0).Shrink(1).
					Children(func() { drawFile(false) })
			}

			ui.Box(c).Grow(1)

			if len(navEntries) > 1 {
				navKey := itemID + ":" + secKeyPrefix + ":" + strconv.Itoa(secIdx)
				openPtr := sv.toolNavOpenPtr(navKey)
				countLabel := strconv.Itoa(secIdx+1) + "/" + strconv.Itoa(len(navEntries))
				navBtn := ui.ButtonBase(c.Key(secKeyPrefix+"-nav-"+strconv.Itoa(secIdx))).Height(20).Padding(0, 6).Radius(5).
					Gap(3).AlignItems(ui.Center).Shrink(0).Border(0.5, ct.BadgeBorder).
					Label(tx.AgentToolJumpToFile() + " " + countLabel).Tooltip(tx.AgentToolJumpToFile())
				if navBtn.Pressed() {
					navBtn.Background(p.Pressed)
				} else if navBtn.Hovered() || *openPtr {
					navBtn.Background(p.Hover)
				} else {
					navBtn.Background(ct.BadgeBg)
				}
				navBtn.Children(func() {
					ui.Text(c, countLabel).Font(monoFont).FontSize(badgeFont).
						FontFeatures("tnum").TextColor(tones.Secondary).SingleLine()
					agentMoreChevDn.standardView(c, tones.Tertiary).Shrink(0)
				})
				navBtn.OnClick(func() {
					sv.toggleToolNav(navKey)
					services.Invalidate()
				})

				_, _, _, _, selectedColor, _, _, popupColor := settingsSurfacesFor(t)
				phonePopoverOrSheet(c, navKey+"-sheet", navBtn, openPtr, tx.AgentToolJumpToFile(), popupColor, t.Border, nil, func(panel ui.Element, sheet bool) {
					if !sheet {
						panel.Column().Width(272).MaxHeight(240).Margin(4, 0, 0, 0).Padding(5).Gap(2).Radius(9).
							Background(popupColor).Border(1, t.Border).
							Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.22)).
							AttachEdgeMargin(8).
							AttachTo(navBtn, ui.AnchorBottomEnd, ui.AnchorTopEnd).
							Label(tx.AgentToolJumpToFile())
					} else {
						ui.Row(c).FillWidth().Padding(2, 4, 4, 4).AlignItems(ui.Center).Shrink(0).Children(func() {
							ui.Text(c, tx.AgentToolJumpToFile()).FontSize(14).FontWeight(600).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						})
					}
					sc := ui.Scroll(c.Key(navKey + "-pop-sc")).FillWidth()
					if sheet {
						sc.Grow(1).MinHeight(0)
					} else {
						sc.MaxHeight(228)
					}
					sc.Children(func() {
						rowGap := float32(2)
						if sheet {
							rowGap = 5
						}
						ui.Column(c).Gap(rowGap).FillWidth().MinWidth(0).Padding(0, 0, func() float32 {
							if sheet {
								return 8
							}
							return 0
						}(), 0).Children(func() {
							for j, opt := range navEntries {
								targetIdx := j
								isCur := j == secIdx
								optBtn := ui.ButtonBase(c.Key(navKey + "-opt-" + strconv.Itoa(j))).FillWidth().
									AlignItems(ui.Center).Justify(ui.Start).
									MinWidth(0).Label(opt.rel).AccessSelected(isCur)
								if sheet {
									optBtn.MinHeight(46).Radius(12).Padding(8, 12).Gap(10).
										Background(p.SurfaceSubtle).Border(0.5, p.Border)
									if isCur {
										optBtn.Background(selectedColor).Border(0.5, p.Accent.Alpha(0.35))
									}
									applyTouchPressScale(c, optBtn, 0.98, a.agentMotionDisabled(c))
								} else {
									optBtn.Height(26).Radius(6).Padding(0, 7).Gap(6)
								}
								if optBtn.Pressed() {
									optBtn.Background(p.Pressed)
								} else if !sheet && (optBtn.Hovered() || isCur) {
									optBtn.Background(selectedColor)
								}
								optBtn.Children(func() {
									agentToolFileIcon(opt.rawPath).standardView(c, tones.Secondary).Shrink(0)
									lblSize := labelFont
									if sheet {
										lblSize = max(float32(13), labelFont)
									}
									lbl := ui.Text(c, opt.rel).Font(monoFont).FontSize(lblSize).TextColor(p.Text).
										SingleLine().Ellipsis("…").MinWidth(0).Grow(1)
									if isCur {
										lbl.FontWeight(600)
									}
									if opt.matches > 0 {
										ui.Text(c, strconv.Itoa(opt.matches)).Font(monoFont).FontSize(badgeFont).
											TextColor(tones.Tertiary).FontFeatures("tnum").SingleLine().Shrink(0)
									}
									if opt.adds > 0 {
										ui.Text(c, "+"+strconv.Itoa(opt.adds)).Font(monoFont).FontSize(badgeFont).
											TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
									}
									if opt.dels > 0 {
										ui.Text(c, "-"+strconv.Itoa(opt.dels)).Font(monoFont).FontSize(badgeFont).
											TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
									}
									if isCur {
										agentCheckIcon.standardView(c, p.Accent).Shrink(0)
									}
								})
								optBtn.OnClick(func() {
									if sheet {
										a.touchHapticSelection(c)
									}
									*openPtr = false
									targetY := sv.getToolSectionOffset(itemID, targetIdx)
									st := sv.toolScrollState(itemID)
									if st.MaxY > 0 && targetY > st.MaxY {
										targetY = st.MaxY
									}
									if a.agentMotionDisabled(c) {
										st.Y = targetY
									} else {
										st.ScrollTo(0, targetY, a.agentScrollGlideAnim())
									}
									services.Invalidate()
								})
							}
						})
					})
				})
			}

			if extraRight != nil {
				extraRight()
			}
		})
		ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
	})
}

func splitShellCommandStages(cmd string) []string {
	var stages []string
	var cur strings.Builder
	var inSingle, inDouble, escaped bool
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			stages = append(stages, s)
		}
		cur.Reset()
	}
	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			continue
		}
		if !inSingle && ch == '\\' {
			cur.WriteByte(ch)
			escaped = true
			continue
		}
		if !inDouble && ch == '\'' {
			inSingle = !inSingle
			cur.WriteByte(ch)
			continue
		}
		if !inSingle && ch == '"' {
			inDouble = !inDouble
			cur.WriteByte(ch)
			continue
		}
		if !inSingle && !inDouble {
			if ch == ';' || ch == '\n' {
				flush()
				continue
			}
			if (ch == '&' || ch == '|') && i+1 < len(cmd) && cmd[i+1] == ch {
				flush()
				i++
				continue
			}
		}
		cur.WriteByte(ch)
	}
	flush()
	return stages
}

func splitShellWordsFirstPipe(stage string) []string {
	var words []string
	var cur strings.Builder
	hasWord := false
	var inSingle, inDouble, escaped bool
	flushWord := func() {
		if hasWord || cur.Len() > 0 {
			words = append(words, cur.String())
		}
		cur.Reset()
		hasWord = false
	}
	for i := 0; i < len(stage); i++ {
		ch := stage[i]
		if escaped {
			cur.WriteByte(ch)
			hasWord = true
			escaped = false
			continue
		}
		if !inSingle && ch == '\\' {
			escaped = true
			continue
		}
		if !inDouble && ch == '\'' {
			inSingle = !inSingle
			hasWord = true
			continue
		}
		if !inSingle && ch == '"' {
			inDouble = !inDouble
			hasWord = true
			continue
		}
		if !inSingle && !inDouble {
			if ch == '|' {
				flushWord()
				return words
			}
			if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' {
				flushWord()
				continue
			}
		}
		cur.WriteByte(ch)
		hasWord = true
	}
	flushWord()
	return words
}

func extractSearchFileFromStage(stage string) string {
	words := splitShellWordsFirstPipe(stage)
	i := 0
	for i < len(words) {
		w := strings.TrimLeft(words[i], "(")
		if w == "" || w == "env" || w == "command" || (strings.Contains(w, "=") && !strings.HasPrefix(w, "-")) {
			i++
			continue
		}
		words[i] = w
		break
	}
	if i >= len(words) {
		return ""
	}
	bin := filepath.Base(words[i])
	if bin == "git" && i+1 < len(words) && words[i+1] == "grep" {
		bin = "grep"
		i += 2
	} else if bin == "rg" || bin == "grep" || bin == "egrep" || bin == "fgrep" || bin == "ag" {
		i++
	} else {
		return ""
	}

	sawExplicitPattern := false
	endOfFlags := false
	var pos []string
	for ; i < len(words); i++ {
		w := strings.TrimRight(words[i], ")")
		if !endOfFlags && w == "--" {
			endOfFlags = true
			continue
		}
		if !endOfFlags && strings.HasPrefix(w, "--") {
			if strings.HasPrefix(w, "--regexp=") || strings.HasPrefix(w, "--file=") {
				sawExplicitPattern = true
				continue
			}
			if w == "--regexp" || w == "--file" {
				sawExplicitPattern = true
				i++
				continue
			}
			switch w {
			case "--glob", "--iglob", "--type", "--type-not", "--max-count", "--after-context",
				"--before-context", "--context", "--color", "--encoding", "--threads",
				"--replace", "--sort", "--sortr", "--max-depth", "--path-separator":
				i++
			}
			continue
		}
		if !endOfFlags && strings.HasPrefix(w, "-") && len(w) > 1 {
			last := w[len(w)-1]
			if strings.ContainsAny(w[1:], "ef") {
				sawExplicitPattern = true
			}
			switch last {
			case 'e', 'f', 'g', 't', 'T', 'm', 'A', 'B', 'C', 'j', 'M':
				i++
			case 'E':
				if bin == "rg" {
					i++
				}
			}
			continue
		}
		if w != "" {
			pos = append(pos, w)
		}
	}

	paths := pos
	if !sawExplicitPattern {
		if len(pos) < 2 {
			return ""
		}
		paths = pos[1:]
	}
	if len(paths) != 1 {
		return ""
	}
	cand := paths[0]
	if filepath.Ext(cand) == "" || strings.ContainsAny(cand, "*?[]") {
		return ""
	}
	return cand
}

func extractSearchDefaultFiles(cmd string, actions []agentsvc.CommandActionMeta) []string {
	var cmdFiles []string
	for _, st := range splitShellCommandStages(cmd) {
		if f := extractSearchFileFromStage(st); f != "" {
			cmdFiles = append(cmdFiles, f)
		}
	}
	if len(cmdFiles) > 0 {
		return cmdFiles
	}
	var actFiles []string
	for _, act := range actions {
		if act.Kind == "search" {
			if p := strings.TrimSpace(act.Path); p != "" && filepath.Ext(p) != "" {
				actFiles = append(actFiles, p)
			}
		}
	}
	return actFiles
}

// ---- Search Card ----

type agentSearchLine struct {
	file            string
	line            int
	code            string
	raw             string
	isMatch         bool
	isSeparator     bool
	hasExplicitFile bool
}

func parseSearchOutputLine(raw, defaultFile string) agentSearchLine {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "..." || trimmed == "--" {
		return agentSearchLine{raw: raw, isSeparator: true}
	}
	if trimmed == "" {
		return agentSearchLine{raw: raw}
	}
	leftTrimmed := strings.TrimLeft(raw, " \t")
	if c1 := strings.IndexByte(leftTrimmed, ':'); c1 > 0 {
		if num, ok := parsePositiveInt(leftTrimmed[:c1]); ok {
			return agentSearchLine{
				file:    defaultFile,
				line:    num,
				code:    leftTrimmed[c1+1:],
				raw:     raw,
				isMatch: true,
			}
		}
	}
	if c1 := strings.IndexByte(leftTrimmed, ':'); c1 > 0 && c1 < len(leftTrimmed)-2 {
		candPath := leftTrimmed[:c1]
		if !strings.ContainsAny(candPath, " \t\"'`()[]{}") && (strings.Contains(candPath, ".") || strings.Contains(candPath, "/")) {
			rest := leftTrimmed[c1+1:]
			if c2 := strings.IndexByte(rest, ':'); c2 > 0 {
				if num, ok := parsePositiveInt(rest[:c2]); ok {
					return agentSearchLine{
						file:            candPath,
						line:            num,
						code:            rest[c2+1:],
						raw:             raw,
						isMatch:         true,
						hasExplicitFile: true,
					}
				}
			}
		}
	}
	return agentSearchLine{raw: raw}
}

type agentIndexedSearchRow struct {
	idx int
	row agentSearchLine
}

type agentSearchSection struct {
	file      string
	navIdx    int
	matches   int
	firstLine int
	rows      []agentIndexedSearchRow
}

func buildSearchRenderSections(parsed []agentSearchLine, w agentLineWindow) ([]agentSearchSection, int) {
	items := make([]agentIndexedSearchRow, 0, w.headEnd+max(0, len(parsed)-w.tailStart)+1)
	for i := 0; i < w.headEnd && i < len(parsed); i++ {
		items = append(items, agentIndexedSearchRow{idx: i, row: parsed[i]})
	}
	if w.tailStart > w.headEnd || w.hiddenCount > 0 {
		items = append(items, agentIndexedSearchRow{idx: -1, row: agentSearchLine{isSeparator: true}})
	}
	if w.tailStart > w.headEnd {
		for i := w.tailStart; i < len(parsed); i++ {
			items = append(items, agentIndexedSearchRow{idx: i, row: parsed[i]})
		}
	}

	var sections []agentSearchSection
	curNamed := -1
	namedCount := 0

	appendPlain := func(it agentIndexedSearchRow) {
		curNamed = -1
		if len(sections) > 0 && sections[len(sections)-1].file == "" {
			sections[len(sections)-1].rows = append(sections[len(sections)-1].rows, it)
			return
		}
		sections = append(sections, agentSearchSection{
			navIdx: -1,
			rows:   []agentIndexedSearchRow{it},
		})
	}

	for _, it := range items {
		r := it.row
		if it.idx < 0 {
			appendPlain(it)
			continue
		}
		if r.isSeparator {
			if curNamed >= 0 {
				sections[curNamed].rows = append(sections[curNamed].rows, it)
			} else {
				appendPlain(it)
			}
			continue
		}
		if r.isMatch && r.file != "" {
			if curNamed >= 0 && sections[curNamed].file == r.file {
				s := &sections[curNamed]
				s.rows = append(s.rows, it)
				s.matches++
				if s.firstLine == 0 && r.line > 0 {
					s.firstLine = r.line
				}
			} else {
				sections = append(sections, agentSearchSection{
					file:      r.file,
					navIdx:    namedCount,
					matches:   1,
					firstLine: r.line,
					rows:      []agentIndexedSearchRow{it},
				})
				curNamed = len(sections) - 1
				namedCount++
			}
			continue
		}
		appendPlain(it)
	}
	return sections, namedCount
}

func (a *app) prepareAgentSearchCard(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, ct agentCardPalette, tx locales.Messages,
	blockID string, sv *agentSessionView, projectRoot string, item *agentRenderItem,
	act *agentsvc.CommandActionMeta, showFullBody bool,
) agentToolCardPrep {
	cmd := strings.TrimSpace(agentsvc.UnwrapShellCommand(item.Command))
	rawLines := agentSplitLines(item.Output)
	defaultFiles := extractSearchDefaultFiles(cmd, item.Actions)
	if len(defaultFiles) == 0 && act != nil && strings.TrimSpace(act.Path) != "" {
		if ext := filepath.Ext(strings.TrimSpace(act.Path)); ext != "" {
			defaultFiles = []string{strings.TrimSpace(act.Path)}
		}
	}

	parsed := make([]agentSearchLine, len(rawLines))
	fileIdx := 0
	inUnprefixedRun := false
	sawAnyUnprefixed := false
	prevUnprefixedLine := 0
	for i, l := range rawLines {
		pl := parseSearchOutputLine(l, "")
		if pl.isMatch {
			if pl.hasExplicitFile {
				inUnprefixedRun = false
			} else {
				if sawAnyUnprefixed && (!inUnprefixedRun || pl.line <= prevUnprefixedLine) {
					if fileIdx+1 < len(defaultFiles) {
						fileIdx++
					}
				}
				if len(defaultFiles) > 0 {
					pl.file = defaultFiles[fileIdx]
				}
				inUnprefixedRun = true
				sawAnyUnprefixed = true
				prevUnprefixedLine = pl.line
			}
		} else if !pl.isSeparator {
			inUnprefixedRun = false
		}
		parsed[i] = pl
	}

	win := computeAgentLineWindow(len(parsed), 5, 2, 1)
	cmdClamped := agentCommandClamped(cmd)
	hasMore := win.hiddenCount > 0 || (len(parsed) == 0 && cmdClamped)

	headerTitle := ""
	if act != nil {
		headerTitle = firstNonEmpty(act.Query, agentRelPath(projectRoot, act.Path))
	}
	if headerTitle == "" {
		headerTitle = firstSingleLine(cmd)
	}
	copyPayload := firstNonEmpty(strings.TrimRight(item.Output, "\r\n"), cmd)
	copyTip := tx.AgentCopyOutput()
	if strings.TrimSpace(item.Output) == "" {
		copyTip = tx.AgentCopyCommand()
	}

	edTheme := appEditorTheme(t, p)
	monoFont := a.monoFontFamily()
	codeFont := a.scaledCardMonoFont(11)
	smallFont := a.scaledCardMonoFont(10.5)
	numFont := a.scaledCardMonoFont(10)

	renderCmdBar := func(fullCmd bool, rPad float32) {
		cmdRow := ui.Box(c.Key("srch-cmd-"+item.ID)).Padding(5, rPad, 5, 9).FillWidth().
			Background(ct.SubHeaderBg).MinWidth(0)
		cmdRow.Children(func() {
			rt := ui.RichText(c,
				ui.Span{Text: "$ ", Color: tones.Tertiary, Weight: 600},
				ui.Span{Text: cmd, Color: tones.Secondary},
			).Font(monoFont).FontSize(smallFont).MinWidth(0)
			if !fullCmd && cmdClamped {
				rt.MaxLines(1).Ellipsis("…")
			} else if fullCmd && cmdClamped {
				rt.MaxLines(3).Ellipsis("…")
			}
		})
	}

	if len(parsed) == 0 && cmd == "" {
		return agentToolCardPrep{}
	}

	var fullSections []agentSearchSection
	var navEntries []agentSectionNavEntry
	stickyTop := false
	if showFullBody && len(parsed) > 0 {
		fullWin := computeAgentLineWindow(len(parsed), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
		var namedCount int
		fullSections, namedCount = buildSearchRenderSections(parsed, fullWin)
		if namedCount > 0 {
			stickyTop = true
			navEntries = make([]agentSectionNavEntry, 0, namedCount)
			for _, sec := range fullSections {
				if sec.file == "" {
					continue
				}
				rel := firstNonEmpty(agentRelPath(projectRoot, sec.file), sec.file)
				tgt, canOpen := a.agentResolveClickableFile(blockID, projectRoot, sec.file, sec.firstLine)
				navEntries = append(navEntries, agentSectionNavEntry{
					rel:     rel,
					rawPath: sec.file,
					matches: sec.matches,
					target:  tgt,
					canOpen: canOpen,
				})
			}
		}
	}

	var actions []agentToolCardAction
	if !stickyTop {
		if act, ok := agentToolCopyAction("srch-"+item.ID, copyTip, copyPayload); ok {
			actions = append(actions, act)
		}
	}

	renderBody := func(fullView bool) {
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		if len(parsed) == 0 {
			if cmd != "" {
				renderCmdBar(fullView, rPad)
			}
			return
		}

		drawSearchRow := func(row agentSearchLine, keyPrefix string, idx int) {
			if row.isSeparator {
				a.renderToolCardEllipsisRow(c, tones)
				return
			}
			if !row.isMatch {
				ui.Box(c).Padding(1.5, rPad, 1.5, 8).FillWidth().MinWidth(0).Children(func() {
					txt := ui.Text(c, row.raw).Font(monoFont).FontSize(smallFont).TextColor(tones.Secondary).MinWidth(0)
					if !fullView {
						txt.SingleLine().Ellipsis("…")
					}
				})
				return
			}
			var lang *editor.Language
			if row.file != "" {
				lang = editor.LanguageFor(filepath.Base(row.file))
			}
			spans, _ := agentTokenizeLine(lang, edTheme, 0, strings.TrimRight(row.code, "\r"), p.Text)
			tgt, canJump := a.agentResolveClickableFile(blockID, projectRoot, row.file, row.line)
			drawMatchContent := func() {
				ui.Box(c).Width(36).Shrink(0).Children(func() {
					ui.Text(c, strconv.Itoa(row.line)).Font(monoFont).FontSize(numFont).
						TextColor(tones.Tertiary).FontFeatures("tnum").TextAlign(ui.End).SingleLine().Unselectable()
				})
				rt := ui.RichText(c, spans...).Font(monoFont).FontSize(codeFont).MinWidth(0).Grow(1)
				if !fullView {
					rt.SingleLine().Ellipsis("…")
				}
			}
			if canJump {
				mBtn := ui.ButtonBase(c.Key(keyPrefix+"-m-"+strconv.Itoa(idx))).Padding(1.5, rPad, 1.5, 8).FillWidth().
					Gap(8).AlignItems(ui.Start).Justify(ui.Start).MinWidth(0).
					Label(firstNonEmpty(row.file, headerTitle) + ":" + strconv.Itoa(row.line)).Tooltip(tx.FilePreviewOpenSplit())
				if mBtn.Pressed() {
					mBtn.Background(p.Pressed)
				} else if mBtn.Hovered() {
					mBtn.Background(p.Hover)
				}
				mBtn.Children(drawMatchContent)
				mBtn.OnClick(func() {
					a.openFilePreviewFromBlock(blockID, projectRoot, tgt)
					c.Services().Invalidate()
				})
			} else {
				ui.Row(c.Key(keyPrefix+"-mr-"+strconv.Itoa(idx))).Padding(1.5, rPad, 1.5, 8).FillWidth().
					Gap(8).AlignItems(ui.Start).MinWidth(0).Children(drawMatchContent)
			}
		}

		if fullView && len(navEntries) > 0 {
			bodyRoot := ui.Column(c.Key("srch-full-root-" + item.ID)).FillWidth().Gap(0).MinWidth(0)
			secCols := make([]ui.Element, len(navEntries))
			bodyRoot.Children(func() {
				for si, sec := range fullSections {
					if sec.file == "" {
						ui.Column(c.Key("srch-plain-"+item.ID+"-"+strconv.Itoa(si))).Padding(2, 0).FillWidth().MinWidth(0).Children(func() {
							for ri, it := range sec.rows {
								keyIdx := it.idx
								if keyIdx < 0 {
									keyIdx = 100000 + si*100 + ri
								}
								drawSearchRow(it.row, "f", keyIdx)
							}
						})
						continue
					}
					var copyRight func()
					if sec.navIdx == 0 && copyPayload != "" {
						copyRight = func() {
							renderToolCardCopyButton(c, p, tones, sv, "srch-"+item.ID, copyTip, copyPayload)
						}
					}
					secCol := ui.Column(c.Key("srch-sec-" + item.ID + "-" + strconv.Itoa(sec.navIdx))).FillWidth().MinWidth(0).Shrink(0)
					secCol.Children(func() {
						a.renderAgentStickySectionHeader(c, t, p, tones, ct, tx, blockID, sv, projectRoot, item.ID, "srch-"+item.ID, sec.navIdx, navEntries, copyRight)
						ui.Column(c.Key("srch-sec-rows-"+item.ID+"-"+strconv.Itoa(sec.navIdx))).Padding(2, 0, 4, 0).FillWidth().MinWidth(0).Children(func() {
							for ri, it := range sec.rows {
								keyIdx := it.idx
								if keyIdx < 0 {
									keyIdx = 200000 + sec.navIdx*1000 + ri
								}
								drawSearchRow(it.row, "f", keyIdx)
							}
						})
					})
					secCols[sec.navIdx] = secCol
				}
			})
			baseY := bodyRoot.LayoutBounds().Y
			offsets := make([]float32, len(secCols))
			for i, scEl := range secCols {
				if off := scEl.LayoutBounds().Y - baseY; off > 0 {
					offsets[i] = off
				}
			}
			sv.setToolSectionOffsets(item.ID, offsets)
			return
		}

		w := win
		if fullView {
			w = computeAgentLineWindow(len(parsed), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
		}
		renderSlice := func(start, end int, keyPrefix string) {
			lastGroupFile := ""
			for i := start; i < end; i++ {
				row := parsed[i]
				if row.isMatch && row.file != "" && row.file != lastGroupFile {
					lastGroupFile = row.file
					rel := firstNonEmpty(agentRelPath(projectRoot, row.file), row.file)
					tgt, canOpen := a.agentResolveClickableFile(blockID, projectRoot, row.file, row.line)
					ui.Row(c.Key(keyPrefix+"-grp-"+strconv.Itoa(i))).Padding(4, rPad, 2, 8).FillWidth().MinWidth(0).Children(func() {
						if canOpen {
							fBtn := ui.ButtonBase(c.Key(keyPrefix+"-fbtn-"+strconv.Itoa(i))).Height(21).Padding(0, 6).Radius(5).
								Gap(5).AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).Shrink(1).MaxWidthPercent(100).
								Label(rel).Tooltip(tx.FilePreviewOpenSplit())
							if fBtn.Pressed() {
								fBtn.Background(p.Pressed)
							} else if fBtn.Hovered() {
								fBtn.Background(p.Hover)
							} else {
								fBtn.Background(ct.BadgeBg)
							}
							fBtn.Children(func() {
								agentToolFileIcon(row.file).standardView(c, tones.Secondary).Shrink(0)
								ui.Text(c, rel).Font(monoFont).FontSize(smallFont).FontWeight(500).TextColor(p.Text).
									SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
								if fBtn.Hovered() {
									externalOpenIcon.standardView(c, tones.Tertiary).Shrink(0)
								}
							})
							fBtn.OnClick(func() {
								a.openFilePreviewFromBlock(blockID, projectRoot, tgt)
								c.Services().Invalidate()
							})
						} else {
							ui.Row(c).Height(21).Padding(0, 6).Radius(5).Gap(5).AlignItems(ui.Center).Background(ct.BadgeBg).MinWidth(0).Children(func() {
								agentToolFileIcon(row.file).standardView(c, tones.Secondary).Shrink(0)
								ui.Text(c, rel).Font(monoFont).FontSize(smallFont).FontWeight(500).TextColor(p.Text).
									SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
							})
						}
					})
				}
				drawSearchRow(row, keyPrefix, i)
			}
		}

		ui.Column(c).Padding(5, 0).Gap(0).FillWidth().MinWidth(0).Children(func() {
			renderSlice(0, w.headEnd, "h")
			if w.tailStart > w.headEnd {
				a.renderToolCardEllipsisRow(c, tones)
				renderSlice(w.tailStart, len(parsed), "t")
			} else if w.hiddenCount > 0 {
				a.renderToolCardEllipsisRow(c, tones)
			}
		})
	}

	return agentToolCardPrep{
		hasMore:     hasMore,
		hiddenLines: win.hiddenCount,
		stickyTop:   stickyTop,
		actions:     actions,
		renderBody:  renderBody,
	}
}

// ---- Read File Card ----

type agentReadLine struct {
	lineNum int
	hasNum  bool
	code    string
}

func parseAgentReadLines(rawLines []string) ([]agentReadLine, bool) {
	out := make([]agentReadLine, len(rawLines))
	numberedCount := 0
	nonEmpty := 0
	prevNum := 0
	monotonic := 0
	for i, raw := range rawLines {
		trimmed := strings.TrimLeft(raw, " \t")
		out[i] = agentReadLine{code: raw}
		if trimmed == "" {
			continue
		}
		nonEmpty++
		sepIdx := -1
		sepLen := 1
		for j := 0; j < len(trimmed); j++ {
			b := trimmed[j]
			if b >= '0' && b <= '9' {
				continue
			}
			if b == ':' || b == '\t' {
				sepIdx = j
				sepLen = 1
			} else if strings.HasPrefix(trimmed[j:], "→") {
				sepIdx = j
				sepLen = len("→")
			}
			break
		}
		if sepIdx > 0 {
			if n, ok := parsePositiveInt(trimmed[:sepIdx]); ok {
				code := trimmed[sepIdx+sepLen:]
				if strings.HasPrefix(code, " ") && (trimmed[sepIdx] == ':' || strings.HasPrefix(trimmed[sepIdx:], "→")) {
					code = code[1:]
				}
				out[i] = agentReadLine{lineNum: n, hasNum: true, code: code}
				numberedCount++
				if n > prevNum {
					monotonic++
				}
				prevNum = n
			}
		}
	}
	useGutter := nonEmpty > 0 && numberedCount >= (nonEmpty+1)/2 && (monotonic >= 2 || (nonEmpty == 1 && numberedCount == 1))
	if !useGutter {
		for i := range out {
			out[i] = agentReadLine{code: rawLines[i]}
		}
	}
	return out, useGutter
}

func agentReadActionMeta(projectRoot string, item *agentRenderItem, act *agentsvc.CommandActionMeta) (rawPath, rel, langName string, lang *editor.Language) {
	fallbackName := ""
	if act != nil {
		rawPath = strings.TrimSpace(act.Path)
		fallbackName = strings.TrimSpace(act.Name)
	}
	cmd := ""
	if item != nil {
		cmd = strings.TrimSpace(agentsvc.UnwrapShellCommand(item.Command))
	}
	rel = firstNonEmpty(agentRelPath(projectRoot, rawPath), fallbackName, firstSingleLine(cmd))
	lang = editor.LanguageFor(filepath.Base(firstNonEmpty(rawPath, rel)))
	if lang != nil {
		langName = lang.Name
	}
	return rawPath, rel, langName, lang
}

func (a *app) prepareAgentReadCard(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, ct agentCardPalette, tx locales.Messages,
	blockID, projectRoot string, item *agentRenderItem,
	act *agentsvc.CommandActionMeta, _ bool,
) agentToolCardPrep {
	rawPath, rel, _, lang := agentReadActionMeta(projectRoot, item, act)
	cmd := strings.TrimSpace(agentsvc.UnwrapShellCommand(item.Command))
	rawLines := agentSplitLines(item.Output)
	parsed, useGutter := parseAgentReadLines(rawLines)

	win := computeAgentLineWindow(len(parsed), 7, 0, 1)
	hasMore := win.hiddenCount > 0 || (len(parsed) == 0 && agentCommandClamped(cmd))

	edTheme := appEditorTheme(t, p)

	var plainBuf strings.Builder
	for i, pl := range parsed {
		if i > 0 {
			plainBuf.WriteByte('\n')
		}
		plainBuf.WriteString(pl.code)
	}
	copyPayload := firstNonEmpty(plainBuf.String(), cmd)
	tgt, canOpen := a.agentResolveClickableFile(blockID, projectRoot, rawPath, 0)
	if canOpen && useGutter && len(parsed) > 0 && parsed[0].hasNum {
		tgt.Line = parsed[0].lineNum
	}

	var actions []agentToolCardAction
	if canOpen {
		actions = append(actions, agentToolCardAction{
			kind:    "open",
			key:     "read-" + item.ID,
			label:   rel,
			tooltip: tx.FilePreviewOpenSplit(),
			onOpen: func() {
				a.openFilePreviewFromBlock(blockID, projectRoot, tgt)
				c.Services().Invalidate()
			},
		})
	}
	if copyAct, ok := agentToolCopyAction("read-"+item.ID, tx.AgentCopyOutput(), copyPayload); ok {
		actions = append(actions, copyAct)
	}

	if len(parsed) == 0 && cmd == "" && !canOpen {
		return agentToolCardPrep{actions: actions}
	}

	renderBody := func(fullView bool) {
		monoFont := a.monoFontFamily()
		codeFont := a.scaledCardMonoFont(11)
		numFont := a.scaledCardMonoFont(10)
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		if len(parsed) == 0 {
			if cmd != "" {
				ui.Box(c).Padding(7, rPad, 7, 9).FillWidth().MinWidth(0).Children(func() {
					rt := ui.RichText(c,
						ui.Span{Text: "$ ", Color: tones.Tertiary, Weight: 600},
						ui.Span{Text: cmd, Color: p.Text.Alpha(0.88)},
					).Font(monoFont).FontSize(codeFont).MinWidth(0)
					if !fullView && agentCommandClamped(cmd) {
						rt.MaxLines(2).Ellipsis("…")
					}
				})
				return
			}
			ui.Box(c).Padding(6, rPad, 6, 8).FillWidth().MinWidth(0).Children(func() {
				fBtn := ui.ButtonBase(c.Key("read-open-fallback-"+item.ID)).Height(22).Padding(0, 6).Radius(5).
					Gap(5).AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).Shrink(1).MaxWidthPercent(100).
					Label(rel).Tooltip(tx.FilePreviewOpenSplit())
				if fBtn.Pressed() {
					fBtn.Background(p.Pressed)
				} else if fBtn.Hovered() {
					fBtn.Background(p.Hover)
				}
				fBtn.Children(func() {
					agentToolFileIcon(firstNonEmpty(rawPath, rel)).standardView(c, tones.Secondary).Shrink(0)
					ui.Text(c, rel).Font(monoFont).FontSize(codeFont).FontWeight(500).TextColor(p.Text).
						SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
					externalOpenIcon.standardView(c, tones.Tertiary).Shrink(0)
				})
				fBtn.OnClick(func() {
					a.openFilePreviewFromBlock(blockID, projectRoot, tgt)
					c.Services().Invalidate()
				})
			})
			return
		}

		w := win
		if fullView {
			w = computeAgentLineWindow(len(parsed), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
		}

		var state uint64
		renderRange := func(start, end int) {
			for i := start; i < end; i++ {
				row := parsed[i]
				var spans []ui.Span
				spans, state = agentTokenizeLine(lang, edTheme, state, row.code, p.Text)
				ui.Row(c).Padding(1, rPad, 1, 8).Gap(8).AlignItems(ui.Start).FillWidth().MinWidth(0).Children(func() {
					if useGutter {
						numStr := ""
						if row.hasNum {
							numStr = strconv.Itoa(row.lineNum)
						}
						ui.Box(c).Width(32).Shrink(0).Children(func() {
							ui.Text(c, numStr).Font(monoFont).FontSize(numFont).TextColor(tones.Tertiary).
								FontFeatures("tnum").TextAlign(ui.End).SingleLine().Unselectable()
						})
					}
					rt := ui.RichText(c, spans...).Font(monoFont).FontSize(codeFont).MinWidth(0).Grow(1)
					if !fullView {
						rt.SingleLine().Ellipsis("…")
					}
				})
			}
		}

		ui.Column(c).Padding(5, 0).Gap(0).FillWidth().MinWidth(0).Children(func() {
			renderRange(0, w.headEnd)
			if w.tailStart > w.headEnd {
				a.renderToolCardEllipsisRow(c, tones)
				state = 0
				renderRange(w.tailStart, len(parsed))
			} else if w.hiddenCount > 0 {
				a.renderToolCardEllipsisRow(c, tones)
			}
		})
	}

	return agentToolCardPrep{
		hasMore:     hasMore,
		hiddenLines: win.hiddenCount,
		actions:     actions,
		renderBody:  renderBody,
	}
}

// ---- List Files Card ----

func (a *app) prepareAgentListFilesCard(
	c *ui.Context, p uiPalette, tones agentTones, _ agentCardPalette, tx locales.Messages,
	blockID, projectRoot string, item *agentRenderItem,
	act *agentsvc.CommandActionMeta, _ bool,
) agentToolCardPrep {
	baseRaw := ""
	if act != nil {
		baseRaw = strings.TrimSpace(act.Path)
	}
	relDir := firstNonEmpty(agentRelPath(projectRoot, baseRaw), ".")
	entries := collectAgentListEntries(item.Output)

	win := computeAgentLineWindow(len(entries), 8, 0, 1)
	cmd := strings.TrimSpace(agentsvc.UnwrapShellCommand(item.Command))
	hasMore := win.hiddenCount > 0 || (len(entries) == 0 && agentCommandClamped(cmd))

	var actions []agentToolCardAction
	if copyAct, ok := agentToolCopyAction("ls-"+item.ID, tx.AgentCopyOutput(), firstNonEmpty(strings.Join(entries, "\n"), cmd)); ok {
		actions = append(actions, copyAct)
	}

	if len(entries) == 0 && cmd == "" {
		return agentToolCardPrep{actions: actions}
	}

	renderBody := func(fullView bool) {
		monoFont := a.monoFontFamily()
		codeFont := a.scaledCardMonoFont(11)
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		if len(entries) == 0 {
			ui.Box(c).Padding(7, rPad, 7, 9).FillWidth().MinWidth(0).Children(func() {
				rt := ui.RichText(c,
					ui.Span{Text: "$ ", Color: tones.Tertiary, Weight: 600},
					ui.Span{Text: cmd, Color: p.Text.Alpha(0.88)},
				).Font(monoFont).FontSize(codeFont).MinWidth(0)
				if !fullView && agentCommandClamped(cmd) {
					rt.MaxLines(2).Ellipsis("…")
				}
			})
			return
		}
		w := win
		if fullView {
			w = computeAgentLineWindow(len(entries), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
		}
		renderEntry := func(idx int, entry string) {
			isDir := strings.HasSuffix(entry, "/")
			candPath := entry
			if baseRaw != "" && !filepath.IsAbs(entry) && !strings.HasPrefix(entry, relDir+"/") {
				candPath = filepath.Join(baseRaw, strings.TrimSuffix(entry, "/"))
			}
			tgt, canOpen := a.agentResolveClickableFile(blockID, projectRoot, strings.TrimSuffix(candPath, "/"), 0)
			if isDir {
				canOpen = false
			}
			ic := agentToolFileIcon(entry)
			if isDir {
				ic = agentFolderIcon
			}
			draw := func() {
				ic.standardView(c, tones.Secondary).Shrink(0)
				ui.Text(c, entry).Font(monoFont).FontSize(codeFont).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			}
			if canOpen {
				btn := ui.ButtonBase(c.Key("ls-item-"+item.ID+"-"+strconv.Itoa(idx))).Height(22).Padding(0, rPad, 0, 8).FillWidth().
					Gap(6).AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).Label(entry).Tooltip(tx.FilePreviewOpenSplit())
				if btn.Pressed() {
					btn.Background(p.Pressed)
				} else if btn.Hovered() {
					btn.Background(p.Hover)
				}
				btn.Children(draw)
				btn.OnClick(func() {
					a.openFilePreviewFromBlock(blockID, projectRoot, tgt)
					c.Services().Invalidate()
				})
			} else {
				ui.Row(c).Height(22).Padding(0, rPad, 0, 8).Gap(6).AlignItems(ui.Center).FillWidth().MinWidth(0).Children(draw)
			}
		}

		ui.Column(c).Padding(5, 0).Gap(0).FillWidth().MinWidth(0).Children(func() {
			for i := 0; i < w.headEnd; i++ {
				renderEntry(i, entries[i])
			}
			if w.tailStart > w.headEnd {
				a.renderToolCardEllipsisRow(c, tones)
				for i := w.tailStart; i < len(entries); i++ {
					renderEntry(i, entries[i])
				}
			} else if w.hiddenCount > 0 {
				a.renderToolCardEllipsisRow(c, tones)
			}
		})
	}

	return agentToolCardPrep{
		hasMore:     hasMore,
		hiddenLines: win.hiddenCount,
		actions:     actions,
		renderBody:  renderBody,
	}
}

// ---- Shell Command Card ----

func isShellErrorLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	lower := strings.ToLower(trimmed)
	return strings.HasPrefix(trimmed, "FAIL") ||
		strings.HasPrefix(lower, "error:") ||
		strings.HasPrefix(lower, "fatal:") ||
		strings.HasPrefix(lower, "panic:")
}

func formatAgentShellPromptDir(projectRoot, itemCwd string) string {
	dir := strings.TrimSpace(itemCwd)
	if dir == "" {
		dir = strings.TrimSpace(projectRoot)
	}
	if dir == "" {
		return ""
	}
	dir = filepath.Clean(dir)
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		home = filepath.Clean(home)
		if dir == home {
			return "~"
		}
		if strings.HasPrefix(dir, home+string(filepath.Separator)) {
			dir = "~" + dir[len(home):]
		}
	}
	dir = filepath.ToSlash(dir)
	if utf8.RuneCountInString(dir) > 32 {
		parts := strings.Split(strings.TrimPrefix(dir, "~/"), "/")
		if len(parts) >= 2 {
			base := parts[len(parts)-1]
			if strings.HasPrefix(dir, "~/") {
				return "~/…/" + base
			}
			return "…/" + base
		}
	}
	return dir
}

func (a *app) prepareAgentShellCard(
	c *ui.Context, p uiPalette, tones agentTones, ct agentCardPalette, tx locales.Messages,
	sv *agentSessionView, projectRoot string, item *agentRenderItem, failed, cardHovered, _ bool,
) agentToolCardPrep {
	cmd := strings.TrimSpace(agentsvc.UnwrapShellCommand(item.Command))
	lines := agentSplitLines(item.Output)
	promptDir := formatAgentShellPromptDir(projectRoot, item.Cwd)

	copyKey := "sh-" + item.ID
	copyPayload := firstNonEmpty(strings.TrimRight(item.Output, "\r\n"), cmd)
	copyTip := tx.AgentCopyOutput()
	if strings.TrimSpace(item.Output) == "" {
		copyTip = tx.AgentCopyCommand()
	}

	var fallbackActions []agentToolCardAction
	if cmd == "" {
		if copyAct, ok := agentToolCopyAction(copyKey, copyTip, copyPayload); ok {
			fallbackActions = append(fallbackActions, copyAct)
		}
	}

	if len(lines) == 0 && cmd == "" {
		return agentToolCardPrep{actions: fallbackActions}
	}

	monoFont := a.monoFontFamily()
	codeFont := a.scaledCardMonoFont(12)
	shellSep := p.Text.Alpha(0.085)

	var renderHeader func()
	if cmd != "" {
		renderHeader = func() {
			prefix := "$ "
			if promptDir != "" {
				prefix = promptDir + " $ "
			}
			hdr := ui.Row(c.Key("sh-cmd-"+item.ID)).Padding(8, 10, 8, 14).FillWidth().
				MinWidth(0).Gap(8).AlignItems(ui.Center)
			hdr.Children(func() {
				ui.RichText(c,
					ui.Span{Text: prefix, Color: p.Text.Alpha(0.46)},
					ui.Span{Text: cmd, Color: p.Text.Alpha(0.86)},
				).Font(monoFont).FontSize(codeFont).Grow(1).Shrink(1).MinWidth(0)

				if strings.TrimSpace(copyPayload) != "" {
					copied := agentToolCopyActive(c, sv, copyKey)
					copyWrap := ui.Box(c.Key("sh-copy-wrap-" + item.ID)).Shrink(0)
					if usesTouchControls(c) || cardHovered || hdr.Hovered() || copyWrap.Hovered() || copied {
						copyWrap.Opacity(1)
					} else {
						copyWrap.Opacity(0)
					}
					copyWrap.Children(func() {
						renderToolCardCopyButton(c, p, tones, sv, copyKey, copyTip, copyPayload)
					})
				}
			})
			if len(lines) > 0 {
				ui.Box(c).Height(0.75).FillWidth().Background(shellSep)
			}
		}
	}

	var renderBody func(bool)
	if len(lines) > 0 {
		renderBody = func(_ bool) {
			w := computeAgentLineWindow(len(lines), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
			renderSlice := func(start, end int) {
				for i := start; i < end; i++ {
					line := lines[i]
					col := p.Text.Alpha(0.84)
					if failed && isShellErrorLine(line) {
						col = p.Danger
					}
					ui.Text(c, line).Font(monoFont).FontSize(codeFont).TextColor(col).FillWidth().MinWidth(0)
				}
			}
			ui.Column(c).Padding(10, 14, 10, 14).Gap(2.5).FillWidth().MinWidth(0).Children(func() {
				renderSlice(0, w.headEnd)
				if w.tailStart > w.headEnd {
					ui.Text(c, "…").Font(monoFont).FontSize(codeFont).TextColor(tones.Tertiary).SingleLine()
					renderSlice(w.tailStart, len(lines))
				}
			})
		}
	}

	return agentToolCardPrep{
		scrollAlways: len(lines) > 0,
		actions:      fallbackActions,
		renderHeader: renderHeader,
		renderBody:   renderBody,
	}
}

// ---- File Change / Diff Card ----

type agentDiffRow struct {
	kind    string // "hunk", "add", "del", "ctx"
	raw     string
	oldLine int
	newLine int
}

func parseHunkHeader(line string) (oldStart, newStart int, ok bool) {
	if !strings.HasPrefix(line, "@@ ") {
		return 0, 0, false
	}
	parseStart := func(prefix string) int {
		idx := strings.Index(line, prefix)
		if idx < 0 {
			return 0
		}
		rest := line[idx+len(prefix):]
		end := 0
		for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
			end++
		}
		if end == 0 {
			return 0
		}
		n, _ := parsePositiveInt(rest[:end])
		return n
	}
	return parseStart("-"), parseStart("+"), true
}

func parseUnifiedDiffRows(cleanedDiff string) ([]agentDiffRow, bool) {
	rawLines := agentSplitLines(cleanedDiff)
	if len(rawLines) == 0 {
		return nil, false
	}
	rows := make([]agentDiffRow, 0, len(rawLines))
	hasHunk := false
	oldLn, newLn := 0, 0
	for _, raw := range rawLines {
		if oStart, nStart, ok := parseHunkHeader(raw); ok {
			hasHunk = true
			if oStart > 0 {
				oldLn = oStart
			}
			if nStart > 0 {
				newLn = nStart
			}
			rows = append(rows, agentDiffRow{kind: "hunk", raw: raw})
			continue
		}
		switch {
		case strings.HasPrefix(raw, "+"):
			rows = append(rows, agentDiffRow{kind: "add", raw: raw, newLine: newLn})
			if newLn > 0 {
				newLn++
			}
		case strings.HasPrefix(raw, "-"):
			rows = append(rows, agentDiffRow{kind: "del", raw: raw, oldLine: oldLn})
			if oldLn > 0 {
				oldLn++
			}
		default:
			rows = append(rows, agentDiffRow{kind: "ctx", raw: raw, oldLine: oldLn, newLine: newLn})
			if oldLn > 0 {
				oldLn++
			}
			if newLn > 0 {
				newLn++
			}
		}
	}
	return rows, hasHunk
}

func isUIUnifiedDiffText(raw, kind string) bool {
	norm := strings.ReplaceAll(raw, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	norm = strings.TrimSuffix(norm, "\n")
	if norm == "" {
		return false
	}
	lines := strings.Split(norm, "\n")
	if strings.HasPrefix(lines[0], "@@ ") || strings.HasPrefix(lines[0], "diff --git ") ||
		(len(lines) >= 2 && strings.HasPrefix(lines[0], "--- ") && strings.HasPrefix(lines[1], "+++ ")) {
		return true
	}
	if kind != "add" && kind != "delete" {
		return false
	}
	nonEmpty := 0
	for _, line := range lines {
		if line == "" {
			continue
		}
		nonEmpty++
		switch kind {
		case "add":
			if !strings.HasPrefix(line, "+") || strings.HasPrefix(line, "+ ") {
				return false
			}
		case "delete":
			if !strings.HasPrefix(line, "-") || strings.HasPrefix(line, "- ") {
				return false
			}
		}
	}
	return nonEmpty > 0
}

func parseFileChangeDiffRows(ch agentsvc.FileChangeMeta) (rows []agentDiffRow, hasHunks bool, adds, dels int) {
	kind := strings.TrimSpace(ch.Kind)
	if (kind == "add" || kind == "delete") && ch.Diff != "" && !isUIUnifiedDiffText(ch.Diff, kind) {
		norm := strings.ReplaceAll(ch.Diff, "\r\n", "\n")
		norm = strings.ReplaceAll(norm, "\r", "\n")
		norm = strings.TrimSuffix(norm, "\n")
		lines := strings.Split(norm, "\n")
		rows = make([]agentDiffRow, 0, len(lines)+1)
		if kind == "add" {
			rows = append(rows, agentDiffRow{
				kind: "hunk",
				raw:  fmt.Sprintf("@@ -0,0 +1,%d @@", len(lines)),
			})
			for idx, line := range lines {
				rows = append(rows, agentDiffRow{
					kind:    "add",
					raw:     "+" + line,
					newLine: idx + 1,
				})
			}
			return rows, true, len(lines), 0
		}
		rows = append(rows, agentDiffRow{
			kind: "hunk",
			raw:  fmt.Sprintf("@@ -1,%d +0,0 @@", len(lines)),
		})
		for idx, line := range lines {
			rows = append(rows, agentDiffRow{
				kind:    "del",
				raw:     "-" + line,
				oldLine: idx + 1,
			})
		}
		return rows, true, 0, len(lines)
	}

	cleaned := agentCleanUnifiedDiff(ch.Diff)
	rows, hasHunks = parseUnifiedDiffRows(cleaned)
	for _, r := range rows {
		switch r.kind {
		case "add":
			adds++
		case "del":
			dels++
		}
	}
	if !hasHunks && len(rows) > 0 {
		if kind == "add" && adds == len(rows) {
			withHunk := make([]agentDiffRow, 0, len(rows)+1)
			withHunk = append(withHunk, agentDiffRow{
				kind: "hunk",
				raw:  fmt.Sprintf("@@ -0,0 +1,%d @@", len(rows)),
			})
			for idx, r := range rows {
				r.newLine = idx + 1
				withHunk = append(withHunk, r)
			}
			return withHunk, true, adds, dels
		}
		if kind == "delete" && dels == len(rows) {
			withHunk := make([]agentDiffRow, 0, len(rows)+1)
			withHunk = append(withHunk, agentDiffRow{
				kind: "hunk",
				raw:  fmt.Sprintf("@@ -1,%d +0,0 @@", len(rows)),
			})
			for idx, r := range rows {
				r.oldLine = idx + 1
				withHunk = append(withHunk, r)
			}
			return withHunk, true, adds, dels
		}
	}
	return rows, hasHunks, adds, dels
}

func effectiveFileChangeCounts(ch agentsvc.FileChangeMeta) (adds, dels int) {
	if ch.Additions > 0 || ch.Deletions > 0 {
		return ch.Additions, ch.Deletions
	}
	if ch.Diff == "" {
		return 0, 0
	}
	_, _, adds, dels = parseFileChangeDiffRows(ch)
	return adds, dels
}

type parsedFileChange struct {
	ch       agentsvc.FileChangeMeta
	rawPath  string
	rel      string
	rows     []agentDiffRow
	hasHunks bool
	target   filePreviewTarget
	canOpen  bool
	lang     *editor.Language
}

func (a *app) prepareAgentFileChangeCard(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, ct agentCardPalette, tx locales.Messages,
	blockID string, sv *agentSessionView, projectRoot string, item *agentRenderItem, showFullBody bool,
) agentToolCardPrep {
	parsed := make([]parsedFileChange, len(item.Changes))
	totalRows := 0
	for i, ch := range item.Changes {
		rawPath := firstNonEmpty(ch.Path, ch.MovePath)
		rel := firstNonEmpty(agentRelPath(projectRoot, rawPath), rawPath)
		rows, hasHunks, adds, dels := parseFileChangeDiffRows(ch)
		if ch.Additions == 0 && ch.Deletions == 0 {
			ch.Additions = adds
			ch.Deletions = dels
		}
		tgt, canOpen := makeFileChangePreviewTarget(ch, projectRoot)
		parsed[i] = parsedFileChange{
			ch:       ch,
			rawPath:  rawPath,
			rel:      rel,
			rows:     rows,
			hasHunks: hasHunks,
			target:   tgt,
			canOpen:  canOpen,
			lang:     editor.LanguageFor(filepath.Base(rawPath)),
		}
		totalRows += len(rows)
	}

	const compactDiffBudget = 8
	hasMore := totalRows > 10
	hiddenLines := 0
	if hasMore {
		hiddenLines = totalRows - compactDiffBudget
	}
	joinedDiff := agentJoinedStepDiff(item)
	edTheme := appEditorTheme(t, p)
	monoFont := a.monoFontFamily()
	codeFont := a.scaledCardMonoFont(11)
	smallFont := a.scaledCardMonoFont(10.5)
	numFont := a.scaledCardMonoFont(10)

	renderFileHeader := func(idx int, fc parsedFileChange) {
		ui.Row(c.Key("fc-hdr-bar-"+item.ID+"-"+strconv.Itoa(idx))).Padding(5, 8).Gap(6).AlignItems(ui.Center).
			Background(ct.HeaderBg).FillWidth().MinWidth(0).Children(func() {
			if fc.ch.Kind == "add" {
				renderToolCardBadge(c, p.SuccessContainer, ui.Color{}, p.SuccessOnContainer, tx.AgentToolDiffAdded(), false)
			} else if fc.ch.Kind == "delete" {
				renderToolCardBadge(c, p.DangerContainer, ui.Color{}, p.DangerOnContainer, tx.AgentToolDiffDeleted(), false)
			} else if fc.ch.MovePath != "" {
				renderToolCardBadge(c, p.InfoContainer, ui.Color{}, p.InfoOnContainer, tx.AgentToolDiffMoved(), false)
			}

			drawPath := func() {
				agentToolFileIcon(fc.rawPath).standardView(c, tones.Secondary).Shrink(0)
				ui.Text(c, fc.rel).Font(monoFont).FontSize(codeFont).FontWeight(500).TextColor(p.Text).
					SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
				if fc.ch.Additions > 0 {
					ui.Text(c, "+"+strconv.Itoa(fc.ch.Additions)).Font(monoFont).FontSize(smallFont).
						TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
				}
				if fc.ch.Deletions > 0 {
					ui.Text(c, "-"+strconv.Itoa(fc.ch.Deletions)).Font(monoFont).FontSize(smallFont).
						TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
				}
			}
			if fc.canOpen {
				fcBtn := ui.ButtonBase(c.Key("fc-open-"+strconv.Itoa(idx))).Height(22).Padding(0, 5).Radius(5).
					Gap(6).AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).Shrink(1).MaxWidthPercent(100).
					Label(fc.rel).Tooltip(tx.FilePreviewOpenSplit())
				if fcBtn.Pressed() {
					fcBtn.Background(p.Pressed)
				} else if fcBtn.Hovered() {
					fcBtn.Background(p.Hover)
				}
				fcBtn.Children(func() {
					drawPath()
					if fcBtn.Hovered() {
						externalOpenIcon.standardView(c, tones.Tertiary).Shrink(0)
					}
				})
				fcBtn.OnClick(func() {
					a.openFilePreviewFromBlock(blockID, projectRoot, fc.target)
					c.Services().Invalidate()
				})
			} else {
				ui.Row(c.Key("fc-" + strconv.Itoa(idx))).Height(22).Gap(6).AlignItems(ui.Center).MinWidth(0).Shrink(1).Children(drawPath)
			}

			ui.Box(c).Grow(1)
			if idx == 0 && joinedDiff != "" {
				renderToolCardCopyButton(c, p, tones, sv, "diff-"+item.ID, tx.AgentCopyDiff(), joinedDiff)
			}
		})
	}

	renderDiffRow := func(fc parsedFileChange, r agentDiffRow, fullView bool) {
		if r.kind == "hunk" {
			ui.Row(c).Padding(2.5, 8).FillWidth().Background(ct.HunkBg).MinWidth(0).Children(func() {
				ui.Text(c, r.raw).Font(monoFont).FontSize(smallFont).TextColor(tones.Tertiary).
					SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			})
			return
		}

		var rowBg, barCol, prefixCol, baseTextCol ui.Color
		switch r.kind {
		case "add":
			rowBg = ct.AddBg
			barCol = ct.AddBar
			prefixCol = p.Success
			baseTextCol = p.Text
		case "del":
			rowBg = ct.DelBg
			barCol = ct.DelBar
			prefixCol = p.Danger
			baseTextCol = p.Text.Mix(p.Danger, 0.2)
		default:
			baseTextCol = tones.Secondary
		}

		rowEl := ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Stretch)
		if rowBg.A > 0 {
			rowEl.Background(rowBg)
		}
		rowEl.Children(func() {
			if barCol.A > 0 {
				ui.Box(c).Width(2).Shrink(0).Background(barCol)
			} else {
				ui.Box(c).Width(2).Shrink(0)
			}
			rPad := float32(10)
			if fullView {
				rPad = 12
			}
			inner := ui.Row(c).Padding(1, rPad, 1, 6).Gap(6).AlignItems(ui.Start).Grow(1).MinWidth(0)
			inner.Children(func() {
				if fc.hasHunks {
					oldStr, newStr := "", ""
					if r.oldLine > 0 {
						oldStr = strconv.Itoa(r.oldLine)
					}
					if r.newLine > 0 {
						newStr = strconv.Itoa(r.newLine)
					}
					ui.Row(c).Width(42).Gap(3).Shrink(0).Children(func() {
						ui.Text(c, oldStr).Font(monoFont).FontSize(numFont).TextColor(tones.Tertiary).
							FontFeatures("tnum").TextAlign(ui.End).SingleLine().Grow(1).Unselectable()
						ui.Text(c, newStr).Font(monoFont).FontSize(numFont).TextColor(tones.Tertiary).
							FontFeatures("tnum").TextAlign(ui.End).SingleLine().Grow(1).Unselectable()
					})
				}

				if len(r.raw) > 0 && (r.kind == "add" || r.kind == "del" || r.raw[0] == ' ') {
					prefix := r.raw[:1]
					code := r.raw[1:]
					codeSpans, _ := agentTokenizeLine(fc.lang, edTheme, 0, code, baseTextCol)
					if len(codeSpans) == 1 && code == "" {
						codeSpans = nil
					}
					allSpans := append([]ui.Span{{Text: prefix, Color: prefixCol, Weight: 600}}, codeSpans...)
					rt := ui.RichText(c, allSpans...).Font(monoFont).FontSize(codeFont).MinWidth(0).Grow(1)
					if !fullView {
						rt.SingleLine().Ellipsis("…")
					}
				} else {
					txt := ui.Text(c, r.raw).Font(monoFont).FontSize(codeFont).TextColor(baseTextCol).MinWidth(0).Grow(1)
					if !fullView {
						txt.SingleLine().Ellipsis("…")
					}
				}
			})
		})
	}

	singleFile := len(parsed) == 1
	var actions []agentToolCardAction
	if singleFile {
		fc := parsed[0]
		if fc.canOpen {
			actions = append(actions, agentToolCardAction{
				kind:    "open",
				key:     "fc-" + item.ID,
				label:   fc.rel,
				tooltip: tx.FilePreviewOpenSplit(),
				onOpen: func() {
					a.openFilePreviewFromBlock(blockID, projectRoot, fc.target)
					c.Services().Invalidate()
				},
			})
		}
		if copyAct, ok := agentToolCopyAction("diff-"+item.ID, tx.AgentCopyDiff(), joinedDiff); ok {
			actions = append(actions, copyAct)
		}
		if len(fc.rows) == 0 {
			return agentToolCardPrep{actions: actions}
		}
	}

	stickyTop := showFullBody && !singleFile && len(parsed) > 1
	var navEntries []agentSectionNavEntry
	if stickyTop {
		navEntries = make([]agentSectionNavEntry, len(parsed))
		for idx, fc := range parsed {
			kindTag := ""
			if fc.ch.Kind == "add" || fc.ch.Kind == "delete" {
				kindTag = fc.ch.Kind
			} else if fc.ch.MovePath != "" {
				kindTag = "move"
			}
			navEntries[idx] = agentSectionNavEntry{
				rel:     fc.rel,
				rawPath: fc.rawPath,
				adds:    fc.ch.Additions,
				dels:    fc.ch.Deletions,
				kindTag: kindTag,
				target:  fc.target,
				canOpen: fc.canOpen,
			}
		}
	}

	renderBody := func(fullView bool) {
		budget := agentToolFullDiffBudget
		if !fullView && hasMore {
			budget = compactDiffBudget
		}
		used := 0
		if fullView && !singleFile && len(navEntries) > 0 {
			bodyRoot := ui.Column(c.Key("fc-full-root-" + item.ID)).FillWidth().Gap(0).MinWidth(0)
			secCols := make([]ui.Element, len(parsed))
			bodyRoot.Children(func() {
				for idx, fc := range parsed {
					take := len(fc.rows)
					if used+take > budget {
						take = max(0, budget-used)
					}
					truncatedFile := take < len(fc.rows)
					used += take

					var copyRight func()
					if idx == 0 && joinedDiff != "" {
						copyRight = func() {
							renderToolCardCopyButton(c, p, tones, sv, "diff-"+item.ID, tx.AgentCopyDiff(), joinedDiff)
						}
					}
					secCol := ui.Column(c.Key("fc-sec-" + item.ID + "-" + strconv.Itoa(idx))).FillWidth().MinWidth(0).Shrink(0)
					secCol.Children(func() {
						a.renderAgentStickySectionHeader(c, t, p, tones, ct, tx, blockID, sv, projectRoot, item.ID, "fc-"+item.ID, idx, navEntries, copyRight)
						if take > 0 || truncatedFile {
							ui.Column(c.Key("fc-sec-rows-"+item.ID+"-"+strconv.Itoa(idx))).Padding(3, 0, 5, 0).Gap(0).FillWidth().MinWidth(0).Children(func() {
								for i := 0; i < take; i++ {
									renderDiffRow(fc, fc.rows[i], fullView)
								}
								if truncatedFile {
									a.renderToolCardEllipsisRow(c, tones)
								}
							})
						}
					})
					secCols[idx] = secCol
				}
			})
			baseY := bodyRoot.LayoutBounds().Y
			offsets := make([]float32, len(secCols))
			for i, scEl := range secCols {
				if off := scEl.LayoutBounds().Y - baseY; off > 0 {
					offsets[i] = off
				}
			}
			sv.setToolSectionOffsets(item.ID, offsets)
			return
		}

		ui.Column(c).FillWidth().Gap(0).MinWidth(0).Children(func() {
			for idx, fc := range parsed {
				if !singleFile {
					if idx > 0 {
						ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
					}
					renderFileHeader(idx, fc)
					if len(fc.rows) == 0 {
						continue
					}
					ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
				}
				take := len(fc.rows)
				if used+take > budget {
					take = max(0, budget-used)
				}
				truncatedFile := take < len(fc.rows)
				used += take
				ui.Column(c).Padding(4, 0).Gap(0).FillWidth().MinWidth(0).Children(func() {
					for i := 0; i < take; i++ {
						renderDiffRow(fc, fc.rows[i], fullView)
					}
					if truncatedFile {
						a.renderToolCardEllipsisRow(c, tones)
					}
				})
			}
		})
	}

	return agentToolCardPrep{
		hasMore:     hasMore,
		hiddenLines: hiddenLines,
		stickyTop:   stickyTop,
		actions:     actions,
		renderBody:  renderBody,
	}
}

// ---- MCP Tool Card ----

func (a *app) prepareAgentMcpCard(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, ct agentCardPalette, tx locales.Messages,
	cardMdOpts *markdown.Options, blockID, projectRoot string, item *agentRenderItem, failed bool,
) agentToolCardPrep {
	itemKey := agentItemKey(item)
	argLines := agentSplitLines(item.Query)
	outRaw := firstNonEmpty(item.Output, item.Text)
	outLines := agentSplitLines(outRaw)
	hasMedia := len(item.Media) > 0

	argWin := computeAgentLineWindow(len(argLines), 4, 0, 1)
	outWin := computeAgentLineWindow(len(outLines), 6, 0, 1)
	hidden := argWin.hiddenCount + outWin.hiddenCount
	hasMore := hidden > 0

	edTheme := appEditorTheme(t, p)
	jsonLang := editor.LanguageNamed("json")

	copyPayload := firstNonEmpty(strings.TrimRight(outRaw, "\r\n"), strings.TrimRight(item.Query, "\r\n"))
	var actions []agentToolCardAction
	if copyAct, ok := agentToolCopyAction("mcp-"+itemKey, tx.AgentCopyOutput(), copyPayload); ok {
		actions = append(actions, copyAct)
	}

	if len(argLines) == 0 && len(outLines) == 0 && !hasMedia {
		return agentToolCardPrep{actions: actions}
	}

	renderBody := func(fullView bool) {
		aw := argWin
		ow := outWin
		if fullView {
			aw = computeAgentLineWindow(len(argLines), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
			ow = computeAgentLineWindow(len(outLines), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
		}
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		trimmedOut := strings.TrimSpace(outRaw)
		outJSON := !failed && (strings.HasPrefix(trimmedOut, "{") || strings.HasPrefix(trimmedOut, "["))
		outMarkdown := !failed && !outJSON && agentLooksLikeMarkdown(outRaw)

		renderJSONOrTextBlock := func(title string, allLines []string, w agentLineWindow, useJSON, isErr bool) {
			monoFont := a.monoFontFamily()
			codeFont := a.scaledCardMonoFont(11)
			ui.Column(c).Padding(7, rPad, 7, 9).Gap(3).FillWidth().MinWidth(0).Children(func() {
				renderToolCardSectionTitle(c, tones, title)
				var state uint64
				for i := 0; i < w.headEnd; i++ {
					line := allLines[i]
					baseCol := tones.Secondary
					if isErr {
						baseCol = p.Danger
					} else if title == tx.AgentToolSectionResult() {
						baseCol = p.Text
					}
					if useJSON && jsonLang != nil {
						var spans []ui.Span
						spans, state = agentTokenizeLine(jsonLang, edTheme, state, line, baseCol)
						rt := ui.RichText(c, spans...).Font(monoFont).FontSize(codeFont).FillWidth().MinWidth(0)
						if !fullView {
							rt.SingleLine().Ellipsis("…")
						}
					} else {
						txt := ui.Text(c, line).Font(monoFont).FontSize(codeFont).TextColor(baseCol).FillWidth().MinWidth(0)
						if !fullView {
							txt.SingleLine().Ellipsis("…")
						}
					}
				}
				if w.hiddenCount > 0 {
					ui.Text(c, "…").Font(monoFont).FontSize(codeFont).TextColor(tones.Tertiary).SingleLine()
				}
			})
		}

		ui.Column(c).FillWidth().Gap(0).MinWidth(0).Children(func() {
			if len(argLines) > 0 {
				renderJSONOrTextBlock(tx.AgentToolSectionParams(), argLines, aw, jsonLang != nil, false)
			}
			if len(argLines) > 0 && (len(outLines) > 0 || hasMedia) {
				ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
			}
			if len(outLines) > 0 {
				if outMarkdown {
					ui.Column(c.Key("mcp-md-"+itemKey)).Padding(7, rPad, 7, 9).Gap(3).FillWidth().MinWidth(0).Children(func() {
						renderToolCardSectionTitle(c, tones, tx.AgentToolSectionResult())
						workbench.RenderMarkdown(c, agentMarkdownPreviewSlice(outLines, ow.headEnd), cardMdOpts, false)
						if ow.hiddenCount > 0 {
							ui.Text(c, "…").Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(11)).TextColor(tones.Tertiary).SingleLine()
						}
					})
				} else {
					renderJSONOrTextBlock(tx.AgentToolSectionResult(), outLines, ow, outJSON, failed)
				}
			}
			if hasMedia {
				if len(outLines) > 0 {
					ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
				}
				serverID := a.blockWorkspaceServerIDByID(blockID)
				remote := a.shouldUseRemoteFS(serverID)
				ui.Row(c.Key("mcp-media-"+itemKey)).Padding(7, rPad, 7, 9).Wrap().Gap(6).AlignItems(ui.Center).FillWidth().MinWidth(0).Children(func() {
					for idx, mItem := range item.Media {
						m := mItem
						src := agentMediaItemSource(m)
						label := agentMediaDisplayName(tx, m)
						tileKey := "mcp-media-tile-" + itemKey + "-" + strconv.Itoa(idx)
						if media := resolveAgentToolFileMedia(m.Path, projectRoot, remote); media.kind != markdownMediaNone {
							a.renderAgentToolFileMedia(c, p, tones, tx, serverID, blockID, projectRoot, tileKey, label, media)
							continue
						}
						thumb := a.agentLoadImageThumbForBlock(blockID, src)
						hasThumb := thumb != nil && thumb.ok && thumb.src != nil
						canOpen := m.Path != "" || agentMediaIsHTTPURL(m.URL) || hasThumb
						tile := ui.ButtonBase(c.Key(tileKey)).
							Size(120, 84).Radius(6).Clip().Center().
							Background(tones.CardBg).Border(0.5, ct.Sep).Label(label)
						tile.OnClick(func() {
							if canOpen {
								a.agentPreviewMedia(blockID, projectRoot, m, label)
							} else {
								a.actionBlockedToast(label, tx.AgentMediaPreviewBlocked())
							}
						})
						tile.Children(func() {
							if hasThumb {
								ui.Image(c, thumb.src).Fill().Fit(ui.Cover)
							} else {
								ui.Column(c).Fill().Center().Padding(6).Gap(3).Children(func() {
									agentVisionIcon.standardView(c, tones.Secondary)
									ui.Text(c, label).FontSize(10).TextColor(tones.Secondary).MaxWidth(104).SingleLine().Ellipsis("…")
								})
							}
						})
					}
				})
			}
		})
	}

	return agentToolCardPrep{
		hasMore:     hasMore,
		hiddenLines: hidden,
		actions:     actions,
		renderBody:  renderBody,
	}
}

// ---- Web Search Card ----

const webSearchPreviewMaxUnits = 160

func escapeWebSearchTitleMarkdown(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 4)
	for _, r := range s {
		switch r {
		case '\\', '*', '_', '[', ']', '`', '<':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func splitWebSearchOrderedPrefix(s string) (prefix, rest string, ok bool) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 || i+1 >= len(s) {
		return "", "", false
	}
	if (s[i] == '.' || s[i] == ')') && s[i+1] == ' ' {
		return s[:i+2], s[i+2:], true
	}
	return "", "", false
}

func webSearchURLPrefixEnd(s string) (end int, ok bool) {
	if !strings.HasPrefix(s, "https://") && !strings.HasPrefix(s, "http://") {
		return 0, false
	}
	end = strings.IndexAny(s, " \t\r\n")
	if end < 0 {
		end = len(s)
	}
	return end, end > len("http://")
}

func formatWebSearchHeaderMarkdown(trimmedLine string) (md string, isHeader bool, isOrdered bool) {
	if ordPrefix, rest, ok := splitWebSearchOrderedPrefix(trimmedLine); ok {
		if urlEnd, okURL := webSearchURLPrefixEnd(rest); okURL {
			return ordPrefix + "<" + rest[:urlEnd] + ">" + rest[urlEnd:], true, true
		}
	}
	if urlEnd, okURL := webSearchURLPrefixEnd(trimmedLine); okURL {
		return "<" + trimmedLine[:urlEnd] + ">" + trimmedLine[urlEnd:], true, false
	}
	sepIdx := strings.LastIndex(trimmedLine, " — https://")
	if httpIdx := strings.LastIndex(trimmedLine, " — http://"); httpIdx > sepIdx {
		sepIdx = httpIdx
	}
	if sepIdx > 0 {
		rawTitle := strings.TrimSpace(trimmedLine[:sepIdx])
		rawURLRest := trimmedLine[sepIdx+len(" — "):]
		if urlEnd, okURL := webSearchURLPrefixEnd(rawURLRest); okURL && rawTitle != "" {
			return "**" + escapeWebSearchTitleMarkdown(rawTitle) + "** — <" + rawURLRest[:urlEnd] + ">" + rawURLRest[urlEnd:], true, false
		}
	}
	return "", false, false
}

func runeDisplayUnits(r rune) int {
	if r >= 0x1100 {
		return 2
	}
	return 1
}

type byteSpan struct {
	start, end int
}

func collectWebSearchProtectedSpans(s string) []byteSpan {
	var spans []byteSpan
	for i := 0; i < len(s); {
		switch {
		case s[i] == '`':
			closeIdx := strings.IndexByte(s[i+1:], '`')
			if closeIdx >= 0 {
				spans = append(spans, byteSpan{i, i + 1 + closeIdx + 1})
				i += 1 + closeIdx + 1
				continue
			}
		case s[i] == '[':
			mid := strings.Index(s[i:], "](")
			if mid > 0 {
				endRel := strings.IndexByte(s[i+mid+2:], ')')
				if endRel >= 0 {
					end := i + mid + 2 + endRel + 1
					spans = append(spans, byteSpan{i, end})
					i = end
					continue
				}
			}
		case strings.HasPrefix(s[i:], "https://") || strings.HasPrefix(s[i:], "http://"):
			end := i
			for end < len(s) && s[end] != ' ' && s[end] != '\t' && s[end] != ')' && s[end] != '>' {
				end++
			}
			spans = append(spans, byteSpan{i, end})
			i = end
			continue
		}
		_, sz := utf8.DecodeRuneInString(s[i:])
		if sz <= 0 {
			sz = 1
		}
		i += sz
	}
	return spans
}

func clampWebSearchPreviewLine(line string, maxUnits int) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return line, false
	}
	if _, ok, _ := formatWebSearchHeaderMarkdown(trimmed); ok {
		return line, false
	}
	totalUnits := 0
	cutByte := -1
	for idx, r := range line {
		totalUnits += runeDisplayUnits(r)
		if cutByte < 0 && totalUnits > maxUnits {
			cutByte = idx
		}
	}
	if totalUnits <= maxUnits || cutByte <= 0 {
		return line, false
	}
	for _, sp := range collectWebSearchProtectedSpans(line) {
		if sp.start < cutByte && sp.end > cutByte {
			if sp.start >= len(line)/3 && sp.start > 16 {
				cutByte = sp.start
			} else {
				cutByte = sp.end
			}
			break
		}
	}
	prefix := strings.TrimRight(line[:cutByte], " \t.,;:，。；：\\")
	if prefix == "" {
		return line, false
	}
	return prefix + "…", true
}

func atxHeadingMarkerLen(s string) int {
	n := 0
	for n < 6 && n < len(s) && s[n] == '#' {
		n++
	}
	if n > 0 && n < len(s) && s[n] == ' ' {
		return n + 1
	}
	return 0
}

func isMarkdownListStart(s string) bool {
	if strings.HasPrefix(s, "- ") || strings.HasPrefix(s, "* ") || strings.HasPrefix(s, "+ ") {
		return true
	}
	_, _, ok := splitWebSearchOrderedPrefix(s)
	return ok
}

func matchEllipsisSeparator(s string, pos int) (sepLen int, ok bool) {
	if pos > 0 && s[pos-1] != ' ' {
		return 0, false
	}
	switch {
	case strings.HasPrefix(s[pos:], "..."):
		sepLen = 3
	case strings.HasPrefix(s[pos:], "…"):
		sepLen = len("…")
	default:
		return 0, false
	}
	after := pos + sepLen
	if after >= len(s) || (s[after] != ' ' && !isSnippetBlockMarkerAt(s, after)) {
		return 0, false
	}
	for after < len(s) && s[after] == ' ' {
		after++
	}
	return after - pos, true
}

func isSnippetBlockMarkerAt(s string, pos int) bool {
	if pos >= len(s) {
		return false
	}
	sub := s[pos:]
	return atxHeadingMarkerLen(sub) > 0 ||
		strings.HasPrefix(sub, "> ") ||
		strings.HasPrefix(sub, "●") ||
		strings.HasPrefix(sub, "•")
}

func rewriteLeadingBulletRune(s string) string {
	for _, b := range []string{"●", "•"} {
		if strings.HasPrefix(s, b) {
			rest := strings.TrimLeft(s[len(b):], " \t")
			if rest != "" {
				return "- " + rest
			}
		}
	}
	return s
}

func expandWebSearchSnippetBlocks(raw string) []string {
	cur := rewriteLeadingBulletRune(strings.TrimSpace(raw))
	if cur == "" {
		return nil
	}
	var out []string
	for cur != "" {
		if atxHeadingMarkerLen(cur) > 0 {
			splitAt := -1
			afterAt := -1
			inCode := false
			for i := 0; i < len(cur); {
				if cur[i] == '`' {
					inCode = !inCode
					i++
					continue
				}
				if !inCode && i > 0 && (cur[i] == '.' || strings.HasPrefix(cur[i:], "…")) {
					if sepLen, ok := matchEllipsisSeparator(cur, i); ok {
						splitAt = i
						afterAt = i + sepLen
						break
					}
				}
				_, sz := utf8.DecodeRuneInString(cur[i:])
				if sz <= 0 {
					sz = 1
				}
				i += sz
			}
			if splitAt > 0 {
				head := strings.TrimRight(cur[:splitAt], " \t")
				rest := strings.TrimLeft(cur[afterAt:], " \t")
				if head != "" {
					out = append(out, head)
				}
				cur = rewriteLeadingBulletRune(rest)
				continue
			}
			out = append(out, cur)
			break
		}

		splitAt := -1
		afterAt := -1
		inCode := false
		for i := 0; i < len(cur); {
			if cur[i] == '`' {
				inCode = !inCode
				i++
				continue
			}
			if !inCode && i > 0 && (cur[i] == '.' || strings.HasPrefix(cur[i:], "…")) {
				if sepLen, ok := matchEllipsisSeparator(cur, i); ok && isSnippetBlockMarkerAt(cur, i+sepLen) {
					splitAt = i
					afterAt = i + sepLen
					break
				}
			}
			_, sz := utf8.DecodeRuneInString(cur[i:])
			if sz <= 0 {
				sz = 1
			}
			i += sz
		}
		if splitAt > 0 {
			head := strings.TrimRight(cur[:splitAt], " \t")
			rest := strings.TrimLeft(cur[afterAt:], " \t")
			if head != "" {
				out = append(out, head)
			}
			cur = rewriteLeadingBulletRune(rest)
			continue
		}
		out = append(out, cur)
		break
	}
	return out
}

func formatAgentWebSearchMarkdown(lines []string) string {
	type wsKind int
	const (
		wsKindNone wsKind = iota
		wsKindHeader
		wsKindOrderedHeader
		wsKindProse
		wsKindList
		wsKindBlock
		wsKindFence
	)
	type wsChunk struct {
		kind wsKind
		text string
	}

	var chunks []wsChunk
	inFence := false
	fenceTok := ""

	pushChunk := func(k wsKind, text string) {
		if text == "" {
			return
		}
		n := len(chunks)
		if n > 0 {
			last := &chunks[n-1]
			switch {
			case k == wsKindFence && last.kind == wsKindFence:
				last.text += "\n" + text
				return
			case k == wsKindProse && (last.kind == wsKindHeader || last.kind == wsKindProse):
				last.text += "  \n" + text
				last.kind = wsKindProse
				return
			case k == wsKindProse && last.kind == wsKindOrderedHeader:
				last.text += "  \n   " + text
				return
			case k == wsKindList && last.kind == wsKindList:
				last.text += "\n" + text
				return
			case k == wsKindOrderedHeader && last.kind == wsKindOrderedHeader:
				last.text += "\n" + text
				return
			}
		}
		chunks = append(chunks, wsChunk{kind: k, text: text})
	}

	for _, rawLine := range lines {
		indented := strings.HasPrefix(rawLine, "  ") || strings.HasPrefix(rawLine, "\t")
		if !indented {
			if inFence {
				inFence = false
				fenceTok = ""
			}
			trimmed := strings.TrimSpace(rawLine)
			if trimmed == "" {
				continue
			}
			if hdr, ok, ord := formatWebSearchHeaderMarkdown(trimmed); ok {
				if ord {
					pushChunk(wsKindOrderedHeader, hdr)
				} else {
					pushChunk(wsKindHeader, hdr)
				}
				continue
			}
		}

		content := rawLine
		if strings.HasPrefix(content, "  ") {
			content = content[2:]
		} else if strings.HasPrefix(content, "\t") {
			content = content[1:]
		}
		if strings.TrimSpace(content) == "" {
			continue
		}

		if inFence {
			trimmed := strings.TrimSpace(content)
			if strings.HasPrefix(trimmed, fenceTok) {
				pushChunk(wsKindFence, trimmed)
				inFence = false
				fenceTok = ""
			} else {
				pushChunk(wsKindFence, content)
			}
			continue
		}

		trimmedContent := strings.TrimSpace(content)
		if strings.HasPrefix(trimmedContent, "```") || strings.HasPrefix(trimmedContent, "~~~") {
			fenceTok = trimmedContent[:3]
			inFence = true
			pushChunk(wsKindFence, trimmedContent)
			continue
		}

		for _, sub := range expandWebSearchSnippetBlocks(content) {
			switch {
			case atxHeadingMarkerLen(sub) > 0 || strings.HasPrefix(sub, "> ") || sub == ">":
				pushChunk(wsKindBlock, sub)
			case isMarkdownListStart(sub):
				pushChunk(wsKindList, sub)
			default:
				pushChunk(wsKindProse, sub)
			}
		}
	}

	if inFence && len(chunks) > 0 && chunks[len(chunks)-1].kind == wsKindFence {
		chunks[len(chunks)-1].text += "\n" + fenceTok
	}

	parts := make([]string, len(chunks))
	for i := range chunks {
		parts[i] = chunks[i].text
	}
	return strings.Join(parts, "\n\n")
}

func agentMarkdownPreviewSlice(lines []string, headEnd int) string {
	if headEnd <= 0 || len(lines) == 0 {
		return ""
	}
	if headEnd > len(lines) {
		headEnd = len(lines)
	}
	inFence := false
	fenceTok := ""
	for i := 0; i < headEnd; i++ {
		tr := strings.TrimSpace(lines[i])
		if !inFence {
			if strings.HasPrefix(tr, "```") {
				inFence, fenceTok = true, "```"
			} else if strings.HasPrefix(tr, "~~~") {
				inFence, fenceTok = true, "~~~"
			}
		} else if strings.HasPrefix(tr, fenceTok) {
			inFence, fenceTok = false, ""
		}
	}
	src := strings.Join(lines[:headEnd], "\n")
	if inFence && fenceTok != "" {
		src += "\n" + fenceTok
	}
	return src
}

func agentLooksLikeMarkdown(raw string) bool {
	trimmedAll := strings.TrimSpace(raw)
	if trimmedAll == "" {
		return false
	}
	norm := strings.ReplaceAll(strings.ReplaceAll(trimmedAll, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(norm, "\n")
	hasPipeHeader := false
	for _, rawLine := range lines {
		tr := strings.TrimSpace(rawLine)
		if tr == "" {
			continue
		}
		if atxHeadingMarkerLen(tr) > 0 ||
			strings.HasPrefix(tr, "```") ||
			strings.HasPrefix(tr, "~~~") ||
			strings.HasPrefix(tr, "> ") ||
			strings.HasPrefix(tr, "- ") ||
			strings.HasPrefix(tr, "* ") ||
			strings.HasPrefix(tr, "+ ") {
			return true
		}
		if _, _, ok := splitWebSearchOrderedPrefix(tr); ok {
			return true
		}
		if strings.HasPrefix(tr, "|") && strings.HasSuffix(tr, "|") {
			if hasPipeHeader && (strings.Contains(tr, "---") || strings.Contains(tr, ":--")) {
				return true
			}
			hasPipeHeader = true
		} else {
			hasPipeHeader = false
		}
		if strings.Contains(tr, "https://") || strings.Contains(tr, "http://") {
			return true
		}
		if mid := strings.Index(tr, "]("); mid > 0 && strings.LastIndexByte(tr[:mid], '[') >= 0 && strings.IndexByte(tr[mid+2:], ')') > 0 {
			return true
		}
		if idx := strings.Index(tr, "**"); idx >= 0 {
			if rest := tr[idx+2:]; strings.Contains(rest, "**") {
				innerEnd := strings.Index(rest, "**")
				if innerEnd > 0 && strings.TrimSpace(rest[:innerEnd]) != "" {
					return true
				}
			}
		}
		if idx := strings.IndexByte(tr, '`'); idx >= 0 {
			if closeIdx := strings.IndexByte(tr[idx+1:], '`'); closeIdx > 0 {
				return true
			}
		}
	}
	return false
}

func (a *app) prepareAgentWebSearchCard(
	c *ui.Context, p uiPalette, tones agentTones, ct agentCardPalette, tx locales.Messages,
	cardMdOpts *markdown.Options, item *agentRenderItem,
) agentToolCardPrep {
	query := firstNonEmpty(item.Query, tx.AgentToolWebSearchDefault())
	outLines := agentSplitLines(item.Output)
	win := computeAgentLineWindow(len(outLines), 5, 0, 1)
	queryClamped := agentCommandClamped(query)

	previewClamped := false
	for i := 0; i < win.headEnd; i++ {
		if _, clamped := clampWebSearchPreviewLine(outLines[i], webSearchPreviewMaxUnits); clamped {
			previewClamped = true
			break
		}
	}
	hasMore := win.hiddenCount > 0 || queryClamped || previewClamped

	var actions []agentToolCardAction
	if copyAct, ok := agentToolCopyAction("ws-"+item.ID, tx.AgentCopyOutput(), firstNonEmpty(strings.TrimRight(item.Output, "\r\n"), query)); ok {
		actions = append(actions, copyAct)
	}

	if len(outLines) == 0 && !queryClamped {
		return agentToolCardPrep{actions: actions}
	}

	renderBody := func(fullView bool) {
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		ui.Column(c).FillWidth().Gap(0).MinWidth(0).Children(func() {
			if queryClamped && (fullView || len(outLines) == 0) {
				qBox := ui.Box(c.Key("ws-query-"+item.ID)).Padding(7, rPad, 7, 9).FillWidth().MinWidth(0)
				if len(outLines) > 0 {
					qBox.Background(ct.SubHeaderBg)
				}
				qBox.Children(func() {
					ui.Text(c, query).FontSize(11.5).FontWeight(500).TextColor(p.Text).FillWidth().MinWidth(0)
				})
				if len(outLines) > 0 {
					ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
				}
			}
			if len(outLines) == 0 {
				return
			}
			w := win
			if fullView {
				w = computeAgentLineWindow(len(outLines), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
			}
			shown := make([]string, w.headEnd)
			for i := 0; i < w.headEnd; i++ {
				line := outLines[i]
				if !fullView {
					line, _ = clampWebSearchPreviewLine(line, webSearchPreviewMaxUnits)
				}
				shown[i] = line
			}
			mdSrc := formatAgentWebSearchMarkdown(shown)
			ui.Column(c.Key("ws-md-"+item.ID)).Padding(7, rPad, 7, 9).Gap(2.5).FillWidth().MinWidth(0).Children(func() {
				if mdSrc != "" {
					workbench.RenderMarkdown(c, mdSrc, cardMdOpts, false)
				}
				if w.hiddenCount > 0 {
					ui.Text(c, "…").FontSize(11).TextColor(tones.Tertiary).SingleLine()
				}
			})
		})
	}
	return agentToolCardPrep{
		hasMore:     hasMore,
		hiddenLines: win.hiddenCount,
		actions:     actions,
		renderBody:  renderBody,
	}
}

// ---- Image View Card ----

type agentThumbReadResult struct {
	found        bool
	tooLarge     bool
	transientErr bool
	isPreview    bool
	remotePath   string
	ext          string
	data         []byte
	totalSize    int64
	origW        int
	origH        int
	hash         [32]byte
}

func (a *app) invalidateImageThumbFreshness() {
	if a == nil || len(a.agent.imageThumbCache) == 0 {
		return
	}
	for _, entry := range a.agent.imageThumbCache {
		if entry != nil {
			entry.checkedAt = time.Time{}
		}
	}
}

func (a *app) invalidateImageThumbFreshnessForServer(serverID string) {
	if a == nil || len(a.agent.imageThumbCache) == 0 {
		return
	}
	sid := normalizeServerID(serverID)
	prefix := ""
	if sid != localServerID {
		prefix = "@" + sid + "/"
	}
	for key, entry := range a.agent.imageThumbCache {
		if entry == nil {
			continue
		}
		if sid == localServerID {
			if strings.HasPrefix(key, "@") {
				continue
			}
		} else if !strings.HasPrefix(key, prefix) {
			continue
		}
		entry.checkedAt = time.Time{}
	}
}

func (a *app) evictImageThumbCacheIfNeeded() {
	if a == nil || len(a.agent.imageThumbCache) < agentMaxThumbCacheEntries {
		return
	}
	type keyedEntry struct {
		key  string
		used time.Time
	}
	items := make([]keyedEntry, 0, len(a.agent.imageThumbCache))
	for k, e := range a.agent.imageThumbCache {
		var used time.Time
		if e != nil {
			used = e.lastUsedAt
		}
		items = append(items, keyedEntry{key: k, used: used})
	}
	slices.SortFunc(items, func(x, y keyedEntry) int {
		if x.used.Before(y.used) {
			return -1
		}
		if x.used.After(y.used) {
			return 1
		}
		return strings.Compare(x.key, y.key)
	})
	drop := len(items) / 2
	if drop < 1 {
		drop = 1
	}
	for i := 0; i < drop; i++ {
		delete(a.agent.imageThumbCache, items[i].key)
	}
}

func (a *app) agentLoadImageThumb(absPath string) *agentThumbEntry {
	return a.agentLoadImageThumbForServer(localServerID, absPath)
}

func (a *app) agentLoadImageThumbForBlock(blockID, absPath string) *agentThumbEntry {
	return a.agentLoadImageThumbForServer(a.blockWorkspaceServerIDByID(blockID), absPath)
}

func (a *app) agentMarkdownImageCacheSpec(serverID, baseDir, rawDest string) (sid, cacheKey string, isDataURI bool, candidates []string, ok bool) {
	trimmed := strings.TrimSpace(rawDest)
	if trimmed == "" {
		return "", "", false, nil, false
	}
	sid = normalizeServerID(serverID)
	if len(trimmed) >= 11 && strings.EqualFold(trimmed[:11], "data:image/") {
		h := fnv.New64a()
		_, _ = h.Write([]byte(trimmed))
		return sid, fmt.Sprintf("data:%016x:%d", h.Sum64(), len(trimmed)), true, []string{trimmed}, true
	}
	remoteFS := a.shouldUseRemoteFS(sid)
	candidates = resolveMarkdownImageCandidatesForFS(trimmed, baseDir, remoteFS)
	if len(candidates) == 0 {
		return "", "", false, nil, false
	}
	cacheKey = candidates[0]
	if len(candidates) > 1 {
		cacheKey = strings.Join(candidates, "\x00")
	}
	if remoteFS {
		cacheKey = qualifyServerEntityID(sid, cacheKey)
	}
	return sid, cacheKey, false, candidates, true
}

func (a *app) agentLoadMarkdownImage(serverID, baseDir, rawDest string) *agentThumbEntry {
	sid, cacheKey, isDataURI, candidates, ok := a.agentMarkdownImageCacheSpec(serverID, baseDir, rawDest)
	if !ok {
		return nil
	}
	allowLocalFallback := !a.shouldUseRemoteFS(sid)
	return a.agentLoadImageCandidatesForServer(sid, cacheKey, isDataURI, allowLocalFallback, candidates)
}

func (a *app) agentRetryMarkdownImage(serverID, baseDir, rawDest string) {
	sid, cacheKey, isDataURI, candidates, ok := a.agentMarkdownImageCacheSpec(serverID, baseDir, rawDest)
	if !ok || isDataURI || a == nil {
		return
	}
	if a.agent.imageThumbCache != nil {
		if entry, exists := a.agent.imageThumbCache[cacheKey]; exists && entry != nil {
			entry.checkedAt = time.Time{}
		}
	}
	allowLocalFallback := !a.shouldUseRemoteFS(sid)
	a.agentLoadImageCandidatesForServer(sid, cacheKey, false, allowLocalFallback, candidates)
}

func (a *app) agentLoadImageThumbForServer(serverID, absPath string) *agentThumbEntry {
	trimmed := strings.TrimSpace(absPath)
	if trimmed == "" {
		return nil
	}
	sid := normalizeServerID(serverID)
	remoteFS := a.shouldUseRemoteFS(sid)
	isDataURI := len(trimmed) >= 11 && strings.EqualFold(trimmed[:11], "data:image/")
	if !isDataURI && !isImageFileExt(trimmed) {
		return nil
	}
	cacheKey := trimmed
	if isDataURI {
		h := fnv.New64a()
		_, _ = h.Write([]byte(trimmed))
		cacheKey = fmt.Sprintf("data:%016x:%d", h.Sum64(), len(trimmed))
	} else if remoteFS {
		cacheKey = qualifyServerEntityID(sid, trimmed)
	}
	return a.agentLoadImageCandidatesForServer(sid, cacheKey, isDataURI, true, []string{trimmed})
}

func (a *app) agentRevalidateImageThumbForServer(serverID, absPath string, entry *agentThumbEntry) {
	trimmed := strings.TrimSpace(absPath)
	if trimmed == "" || entry == nil {
		return
	}
	isDataURI := len(trimmed) >= 11 && strings.EqualFold(trimmed[:11], "data:image/")
	if isDataURI || !isImageFileExt(trimmed) {
		return
	}
	a.agentRevalidateImageCandidates(normalizeServerID(serverID), true, []string{trimmed}, entry)
}

func (a *app) agentLoadImageCandidatesForServer(sid, cacheKey string, isDataURI, allowLocalFallback bool, candidates []string) *agentThumbEntry {
	if a == nil || len(candidates) == 0 {
		return nil
	}
	if a.agent.imageThumbCache == nil {
		a.agent.imageThumbCache = make(map[string]*agentThumbEntry)
	}
	now := time.Now()
	if entry, ok := a.agent.imageThumbCache[cacheKey]; ok {
		entry.lastUsedAt = now
		if !isDataURI {
			a.agentRevalidateImageCandidates(sid, allowLocalFallback, candidates, entry)
		}
		return entry
	}

	remoteFS := a.shouldUseRemoteFS(sid)
	remoteClient := a.serverClientFor(sid)
	if remoteFS && !isDataURI && remoteClient == nil {
		localExists := false
		if allowLocalFallback {
			for _, pth := range candidates {
				if info, err := os.Stat(pth); err == nil && !info.IsDir() {
					localExists = true
					break
				}
			}
		} else if a.runtimeReady {
			for _, pth := range candidates {
				if cp := a.remoteImageDiskCachePath(sid, pth); cp != "" {
					if info, err := os.Stat(cp); err == nil && !info.IsDir() && info.Size() > 0 {
						localExists = true
						break
					}
				}
			}
		}
		if !localExists {
			// Avoid caching a permanent failure while a remote host is temporarily disconnected.
			return nil
		}
	}

	a.evictImageThumbCacheIfNeeded()
	entry := &agentThumbEntry{lastUsedAt: now}
	a.agent.imageThumbCache[cacheKey] = entry

	if isDataURI {
		decodeDataURI := func(uri string) agentThumbEntry {
			_, ext, isImg, _, data, ok := decodeAgentDataURI(uri)
			if !ok || !isImg || len(data) == 0 || int64(len(data)) > filePreviewMaxImageSize {
				return agentThumbEntry{loaded: true, checkedAt: time.Now()}
			}
			hash := sha256.Sum256(data)
			return decodeAgentThumbBytes(ext, data, int64(len(data)), hash)
		}
		if !a.runtimeReady {
			res := decodeDataURI(candidates[0])
			res.lastUsedAt = now
			*entry = res
			return entry
		}
		entry.loading = true
		go func(uri string, dst *agentThumbEntry) {
			res := decodeDataURI(uri)
			mygo.RunOnMain(func() {
				lastUsed := dst.lastUsedAt
				*dst = res
				dst.lastUsedAt = lastUsed
				a.invalidateAllWindows()
			})
		}(candidates[0], entry)
		return entry
	}

	a.agentRevalidateImageCandidates(sid, allowLocalFallback, candidates, entry)
	return entry
}

func decodeAgentThumbBytes(ext string, data []byte, totalSize int64, hash [32]byte) agentThumbEntry {
	var (
		src ui.ImageSource
		err error
	)
	if strings.EqualFold(ext, ".svg") {
		src, err = ui.ParseSVG(data)
	} else {
		src, err = ui.DecodeBitmap(data)
	}
	now := time.Now()
	if err != nil || src == nil {
		return agentThumbEntry{
			loaded:      true,
			size:        totalSize,
			contentHash: hash,
			hasHash:     true,
			checkedAt:   now,
		}
	}
	w, h := ui.ImageSize(src)
	return agentThumbEntry{
		loaded:      true,
		ok:          true,
		src:         src,
		gifData:     imagePreviewGIFData(data),
		w:           int(w + 0.5),
		h:           int(h + 0.5),
		size:        totalSize,
		contentHash: hash,
		hasHash:     true,
		checkedAt:   now,
	}
}

const (
	remoteImagePreviewMaxDim      = 1440
	remoteImagePreviewQuality     = 82
	remoteImageDiskCacheMaxBytes  = 128 * 1024 * 1024
	remoteImageDiskCacheMaxFiles  = 256
	remoteImageFetchMaxConcurrent = 3
)

// remoteImageFetchSem bounds concurrent remote image fetches so multi-image
// messages pipeline smoothly over weak/high-RTT links instead of stampeding.
var remoteImageFetchSem = make(chan struct{}, remoteImageFetchMaxConcurrent)

func (a *app) remoteImageDiskCacheDir() string {
	if a == nil {
		return ""
	}
	return filepath.Join(a.remoteMediaCacheRoot(), "images")
}

func (a *app) remoteImageDiskCachePath(sid, remotePath string) string {
	dir := a.remoteImageDiskCacheDir()
	if dir == "" || sid == "" || remotePath == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(normalizeServerID(sid) + "\x00" + remotePath))
	return filepath.Join(dir, fmt.Sprintf("%x.img", sum[:16]))
}

func (a *app) readRemoteImageDiskCache(sid, remotePath string) ([]byte, bool) {
	p := a.remoteImageDiskCachePath(sid, remotePath)
	if p == "" {
		return nil, false
	}
	info, err := os.Stat(p)
	if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > filePreviewMaxImageSize {
		return nil, false
	}
	data, err := os.ReadFile(p)
	if err != nil || len(data) == 0 {
		return nil, false
	}
	now := time.Now()
	_ = os.Chtimes(p, now, now)
	return data, true
}

func (a *app) writeRemoteImageDiskCache(sid, remotePath string, data []byte) {
	if len(data) == 0 || int64(len(data)) > filePreviewMaxImageSize {
		return
	}
	dir := a.remoteImageDiskCacheDir()
	p := a.remoteImageDiskCachePath(sid, remotePath)
	if dir == "" || p == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, "img-*.part")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	if err := os.Rename(tmpPath, p); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	pruneRemoteMediaCache(dir, p, remoteImageDiskCacheMaxBytes, remoteImageDiskCacheMaxFiles)
}

func isKongdNotFoundErr(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *kongd.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Status == 404 || apiErr.Code == kongd.ErrCodeNotFound
	}
	return false
}

type remoteImageFetchResult struct {
	data         []byte
	totalSize    int64
	origW        int
	origH        int
	isPreview    bool
	truncated    bool
	transientErr bool
}

// readRemoteImageBytes fetches a remote image optimized for weak networks:
// 1) Server-side adaptive preview via GET /api/fs/image (downscaled + JPEG for large PNGs, ~50x smaller, pooled keep-alive stream)
// 2) Direct raw binary original via GET /api/fs/download (zero Base64 bloat, no 512 KiB stop-and-wait)
// 3) Legacy fallback via fs.read RPC for older kongd servers.
func readRemoteImageBytes(client *kongd.Client, path string, maxBytes int64) (data []byte, totalSize int64, truncated bool, transientErr bool, err error) {
	res, err := readRemoteImagePreviewBytes(client, path, maxBytes, true)
	return res.data, res.totalSize, res.truncated, res.transientErr, err
}

func readRemoteImagePreviewBytes(client *kongd.Client, path string, maxBytes int64, preferPreview bool) (remoteImageFetchResult, error) {
	if client == nil {
		return remoteImageFetchResult{transientErr: true}, kongd.ErrNotConnected
	}
	remoteImageFetchSem <- struct{}{}
	defer func() { <-remoteImageFetchSem }()

	if preferPreview {
		prevCtx, prevCancel := context.WithTimeout(context.Background(), 25*time.Second)
		var prevBuf bytes.Buffer
		cw := &cappedMediaWriter{dst: &prevBuf, limit: maxBytes}
		meta, unsupported, prevErr := client.DownloadImagePreview(prevCtx, path, remoteImagePreviewMaxDim, remoteImagePreviewQuality, cw)
		prevCancel()
		if prevErr == nil && prevBuf.Len() > 0 {
			totalSize := meta.OriginalSize
			if totalSize <= 0 {
				totalSize = int64(prevBuf.Len())
			}
			return remoteImageFetchResult{
				data:      prevBuf.Bytes(),
				totalSize: totalSize,
				origW:     meta.OrigWidth,
				origH:     meta.OrigHeight,
				isPreview: meta.IsPreview,
			}, nil
		}
		if prevErr != nil && !unsupported && isKongdNotFoundErr(prevErr) {
			return remoteImageFetchResult{transientErr: false}, prevErr
		}
	}

	// Binary original stream (/api/fs/download): avoids Base64 inflation and
	// never contends with live chat streaming on the control WebSocket.
	dlCtx, dlCancel := context.WithTimeout(context.Background(), 25*time.Second)
	var dlBuf bytes.Buffer
	dlCW := &cappedMediaWriter{dst: &dlBuf, limit: maxBytes}
	n, dlErr := client.DownloadFileStream(dlCtx, path, dlCW)
	dlCancel()
	if dlErr == nil && n > 0 {
		return remoteImageFetchResult{
			data:      dlBuf.Bytes(),
			totalSize: n,
		}, nil
	}
	if dlErr != nil && isKongdNotFoundErr(dlErr) {
		return remoteImageFetchResult{transientErr: false}, dlErr
	}

	// Legacy fallback for older kongd servers without HTTP binary download routes.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	raw, totalSize, truncated, rpcErr := readRemoteFileBytes(ctx, client, path, maxBytes)
	cancel()
	if rpcErr == nil {
		return remoteImageFetchResult{
			data:      raw,
			totalSize: totalSize,
			truncated: truncated,
		}, nil
	}
	if isKongdNotFoundErr(rpcErr) {
		return remoteImageFetchResult{transientErr: false}, rpcErr
	}
	return remoteImageFetchResult{transientErr: true}, rpcErr
}

func (a *app) readAgentThumbCandidates(sid string, remoteFS, allowLocalFallback bool, remoteClient *kongd.Client, candidates []string) agentThumbReadResult {
	var sawTransient bool
	if remoteFS && remoteClient != nil {
		for _, pth := range candidates {
			res, err := readRemoteImagePreviewBytes(remoteClient, pth, filePreviewMaxImageSize, true)
			if err == nil {
				if res.truncated || len(res.data) == 0 || (!res.isPreview && res.totalSize > filePreviewMaxImageSize) {
					return agentThumbReadResult{found: true, tooLarge: true, totalSize: res.totalSize}
				}
				if a != nil && a.runtimeReady {
					a.writeRemoteImageDiskCache(sid, pth, res.data)
				}
				return agentThumbReadResult{
					found:      true,
					isPreview:  res.isPreview,
					remotePath: pth,
					ext:        filepath.Ext(pth),
					data:       res.data,
					totalSize:  res.totalSize,
					origW:      res.origW,
					origH:      res.origH,
					hash:       sha256.Sum256(res.data),
				}
			}
			if res.transientErr {
				sawTransient = true
			}
		}
		if !allowLocalFallback {
			// On transient failure or offline host, fall back to our persistent local
			// disk cache of previously fetched remote previews so chat images still show.
			if a != nil && a.runtimeReady && sawTransient {
				for _, pth := range candidates {
					if cached, ok := a.readRemoteImageDiskCache(sid, pth); ok {
						return agentThumbReadResult{
							found:      true,
							isPreview:  true,
							remotePath: pth,
							ext:        filepath.Ext(pth),
							data:       cached,
							totalSize:  int64(len(cached)),
							hash:       sha256.Sum256(cached),
						}
					}
				}
			}
			return agentThumbReadResult{transientErr: sawTransient}
		}
	} else if remoteFS && !allowLocalFallback {
		if a != nil && a.runtimeReady {
			for _, pth := range candidates {
				if cached, ok := a.readRemoteImageDiskCache(sid, pth); ok {
					return agentThumbReadResult{
						found:      true,
						isPreview:  true,
						remotePath: pth,
						ext:        filepath.Ext(pth),
						data:       cached,
						totalSize:  int64(len(cached)),
						hash:       sha256.Sum256(cached),
					}
				}
			}
		}
		return agentThumbReadResult{transientErr: true}
	}
	for _, pth := range candidates {
		info, err := os.Stat(pth)
		if err != nil || info.IsDir() {
			continue
		}
		if info.Size() > filePreviewMaxImageSize {
			return agentThumbReadResult{found: true, tooLarge: true, totalSize: info.Size()}
		}
		data, err := os.ReadFile(pth)
		if err != nil {
			continue
		}
		return agentThumbReadResult{
			found:     true,
			ext:       filepath.Ext(pth),
			data:      data,
			totalSize: info.Size(),
			hash:      sha256.Sum256(data),
		}
	}
	return agentThumbReadResult{transientErr: sawTransient}
}

func (a *app) agentRevalidateImageCandidates(sid string, allowLocalFallback bool, candidates []string, entry *agentThumbEntry) {
	if a == nil || entry == nil || len(candidates) == 0 {
		return
	}
	if entry.loading || entry.revalidating {
		return
	}
	remoteFS := a.shouldUseRemoteFS(sid)
	now := time.Now()
	ttl := agentImageThumbRevalidateLocalTTL
	if remoteFS {
		if entry.loaded && entry.ok && entry.src != nil {
			ttl = agentImageThumbRevalidateRemoteOKTTL
		} else {
			ttl = agentImageThumbRevalidateRemoteFailTTL
		}
	}
	if a.runtimeReady && entry.loaded && !entry.checkedAt.IsZero() && now.Sub(entry.checkedAt) < ttl {
		return
	}
	remoteClient := a.serverClientFor(sid)
	if remoteFS && remoteClient == nil && entry.loaded && entry.ok {
		// Keep the previously decoded remote image while the remote host is temporarily offline.
		entry.checkedAt = now
		return
	}

	prevLoaded := entry.loaded
	prevOK := entry.ok
	prevHasHash := entry.hasHash
	prevHash := entry.contentHash
	candsCopy := append([]string(nil), candidates...)

	eval := func() (next agentThumbEntry, unchanged bool, changed bool, transient bool) {
		rd := a.readAgentThumbCandidates(sid, remoteFS, allowLocalFallback, remoteClient, candsCopy)
		if !rd.found || rd.tooLarge || len(rd.data) == 0 {
			if rd.transientErr && prevLoaded && prevOK {
				// Preserve a previously decoded remote image across transient network blips.
				return agentThumbEntry{}, true, false, true
			}
			if prevLoaded && !prevOK && !prevHasHash {
				return agentThumbEntry{}, true, false, rd.transientErr
			}
			return agentThumbEntry{
				loaded:    true,
				size:      rd.totalSize,
				checkedAt: time.Now(),
			}, false, prevOK || prevHasHash || !prevLoaded, rd.transientErr
		}
		if prevLoaded && prevHasHash && rd.hash == prevHash {
			return agentThumbEntry{}, true, false, false
		}
		decoded := decodeAgentThumbBytes(rd.ext, rd.data, rd.totalSize, rd.hash)
		decoded.isPreview = rd.isPreview
		decoded.origW = rd.origW
		decoded.origH = rd.origH
		if remoteFS && rd.remotePath != "" {
			decoded.remoteSID = sid
			decoded.remotePath = rd.remotePath
		}
		return decoded, false, true, false
	}

	if !a.runtimeReady {
		next, unchanged, _, _ := eval()
		if unchanged {
			entry.checkedAt = time.Now()
			return
		}
		lastUsed := entry.lastUsedAt
		*entry = next
		entry.lastUsedAt = lastUsed
		return
	}

	if !entry.loaded {
		entry.loading = true
	} else {
		entry.revalidating = true
	}
	go func(dst *agentThumbEntry) {
		next, unchanged, changed, transient := eval()
		mygo.RunOnMain(func() {
			if unchanged {
				dst.loading = false
				dst.revalidating = false
				dst.loaded = true
				if transient && remoteFS && a.serverClientFor(sid) == nil {
					dst.checkedAt = time.Time{}
				} else {
					dst.checkedAt = time.Now()
				}
				return
			}
			lastUsed := dst.lastUsedAt
			*dst = next
			dst.lastUsedAt = lastUsed
			if transient && !dst.ok && remoteFS && a.serverClientFor(sid) == nil {
				dst.checkedAt = time.Time{}
			}
			if changed {
				a.invalidateAllWindows()
			}
		})
	}(entry)
}

type agentImageView struct {
	target filePreviewTarget
	thumb  *agentThumbEntry
	// A viewed image is a timeline record. Keep the last successful decode
	// when revalidation finds that the tool's temporary file was removed.
	lastGood agentThumbEntry
}

func (v *agentImageView) hasThumbnail() bool {
	return v.lastGood.src != nil
}

func (a *app) loadAgentImageView(step ui.Element, blockID, projectRoot string, item *agentRenderItem, load bool) *agentImageView {
	path := item.Query
	for _, media := range item.Media {
		if media.Kind == agentsvc.MediaKindLocalImage && media.Path != "" {
			path = media.Path
			break
		}
	}
	serverID := a.blockWorkspaceServerIDByID(blockID)
	// Keep the requested thumbnail with the mounted row. A long trace can
	// outlive the shared cache's entries without repeatedly decoding them.
	key := struct{ serverID, root, path string }{serverID, projectRoot, path}
	view := ui.Local(step, key, func() agentImageView {
		target, _ := parseFilePreviewTarget(path, projectRoot)
		return agentImageView{target: target}
	})
	if load && view.target.Path != "" {
		if view.thumb == nil {
			view.thumb = a.agentLoadImageThumbForServer(serverID, view.target.Path)
		} else {
			a.agentRevalidateImageThumbForServer(serverID, view.target.Path, view.thumb)
		}
	}
	if thumb := view.thumb; thumb != nil && thumb.ok && thumb.src != view.lastGood.src {
		view.lastGood = *thumb
	}
	return view
}

func (a *app) prepareAgentImageViewCard(
	c *ui.Context, p uiPalette, tones agentTones, ct agentCardPalette, tx locales.Messages,
	blockID, projectRoot string, item *agentRenderItem, view *agentImageView,
) agentToolCardPrep {
	if view == nil || view.target.Path == "" {
		return agentToolCardPrep{}
	}
	rel := firstNonEmpty(agentRelPath(projectRoot, item.Query), item.Query)
	target := view.target
	services := c.Services()
	openSplit := func() {
		a.openFilePreviewFromBlock(blockID, projectRoot, target)
		services.Invalidate()
	}
	itemKey := agentItemKey(item)
	thumb := &view.lastGood
	hasThumb := view.hasThumbnail()

	renderBody := func(fullView bool) {
		rPad := float32(8)
		if fullView {
			rPad = 12
		}
		if !hasThumb {
			ui.Box(c).Padding(6, rPad, 6, 8).FillWidth().MinWidth(0).Children(func() {
				btn := ui.ButtonBase(c.Key("img-open-"+itemKey)).Height(22).Padding(0, 6).Radius(5).
					Gap(5).AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).Shrink(1).MaxWidthPercent(100).
					Label(rel).Tooltip(tx.FilePreviewOpenSplit())
				if btn.Pressed() {
					btn.Background(p.Pressed)
				} else if btn.Hovered() {
					btn.Background(p.Hover)
				}
				btn.Children(func() {
					agentVisionIcon.standardView(c, tones.Secondary).Shrink(0)
					ui.Text(c, rel).Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(11)).FontWeight(500).TextColor(p.Text).
						SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
					externalOpenIcon.standardView(c, tones.Tertiary).Shrink(0)
				})
				btn.OnClick(openSplit)
			})
			return
		}
		ui.Column(c).Padding(8, rPad, 8, 8).Gap(5).FillWidth().MinWidth(0).Children(func() {
			w, h := ui.ImageSize(thumb.src)
			scale := min(1, 288/max(1, w), 160/max(1, h))
			label := tx.AgentPreviewFileTooltip(rel)
			picBtn := ui.ButtonBase(c.Key("img-thumb-"+itemKey)).Size(max(24, w*scale), max(24, h*scale)).
				MaxWidthPercent(100).MinWidth(0).AlignSelf(ui.Start).Radius(6).Clip().Center().
				Label(label).Tooltip(label)
			if picBtn.Hovered() || picBtn.FocusVisible() {
				picBtn.Border(1, p.Accent)
			} else {
				picBtn.Border(0.5, ct.Sep)
			}
			picBtn.Children(func() {
				ui.Image(c, thumb.src).Fill().Fit(ui.Contain)
			})
			picBtn.OnClick(func() {
				a.openImagePreviewFromThumb(rel, thumb, nil)
			})
			if thumb.w > 0 && thumb.h > 0 {
				meta := strconv.Itoa(thumb.w) + "×" + strconv.Itoa(thumb.h)
				if thumb.size > 0 {
					meta += " · " + formatByteSize(thumb.size)
				}
				ui.Text(c, meta).Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(10)).TextColor(tones.Tertiary).FontFeatures("tnum").SingleLine()
			}
		})
	}
	return agentToolCardPrep{
		actions: []agentToolCardAction{{
			kind:    "open",
			key:     "img-" + itemKey,
			label:   rel,
			tooltip: tx.FilePreviewOpenSplit(),
			onOpen:  openSplit,
		}},
		renderBody: renderBody,
	}
}

// ---- Plan Card ----

type agentPlanStep struct {
	state string // "done", "doing", "todo"
	label string
}

func parseAgentPlanBody(body string) (notes string, steps []agentPlanStep) {
	var noteLines []string
	for _, raw := range agentSplitLines(body) {
		trimmed := strings.TrimSpace(raw)
		cleaned := trimmed
		if strings.HasPrefix(cleaned, "- ") || strings.HasPrefix(cleaned, "* ") {
			cleaned = strings.TrimSpace(cleaned[2:])
		}
		switch {
		case strings.HasPrefix(cleaned, "[x] ") || strings.HasPrefix(cleaned, "[X] "):
			steps = append(steps, agentPlanStep{state: "done", label: strings.TrimSpace(cleaned[4:])})
		case strings.HasPrefix(cleaned, "[›] ") || strings.HasPrefix(cleaned, "[>] "):
			steps = append(steps, agentPlanStep{state: "doing", label: strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(cleaned, "[›] "), "[>] "))})
		case strings.HasPrefix(cleaned, "[ ] "):
			steps = append(steps, agentPlanStep{state: "todo", label: strings.TrimSpace(cleaned[4:])})
		default:
			noteLines = append(noteLines, raw)
		}
	}
	return strings.TrimSpace(strings.Join(noteLines, "\n")), steps
}

func (a *app) prepareAgentPlanCard(
	c *ui.Context, p uiPalette, tones agentTones, tx locales.Messages,
	cardMdOpts *markdown.Options, item *agentRenderItem,
) agentToolCardPrep {
	itemKey := agentItemKey(item)
	body := strings.TrimSpace(item.Text)
	if body == "" {
		return agentToolCardPrep{}
	}
	var actions []agentToolCardAction
	if copyAct, ok := agentToolCopyAction("plan-"+itemKey, tx.AgentCopyOutput(), body); ok {
		actions = append(actions, copyAct)
	}
	notes, steps := parseAgentPlanBody(body)
	if item.Source == "proposed" || len(steps) == 0 {
		rawLines := agentSplitLines(body)
		hasMore := len(rawLines) > 10
		hidden := 0
		if hasMore {
			hidden = len(rawLines) - 7
		}
		renderBody := func(fullView bool) {
			shown := body
			if hasMore && !fullView {
				shown = strings.Join(rawLines[:7], "\n") + "\n\n…"
			}
			rPad := float32(10)
			if fullView {
				rPad = 12
			}
			ui.Box(c.Key("trace-plan-md-"+itemKey)).Padding(7, rPad, 7, 9).MinWidth(0).FillWidth().Children(func() {
				workbench.RenderMarkdown(c, shown, cardMdOpts, false)
			})
		}
		return agentToolCardPrep{
			hasMore:     hasMore,
			hiddenLines: hidden,
			actions:     actions,
			renderBody:  renderBody,
		}
	}

	win := computeAgentLineWindow(len(steps), 6, 0, 1)
	hasMore := win.hiddenCount > 0

	renderBody := func(fullView bool) {
		w := win
		if fullView {
			w = computeAgentLineWindow(len(steps), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
		}
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		ui.Column(c).Padding(7, rPad, 7, 9).Gap(4).FillWidth().MinWidth(0).Children(func() {
			if notes != "" {
				ui.Box(c.Key("trace-plan-notes-" + itemKey)).MinWidth(0).FillWidth().Children(func() {
					workbench.RenderMarkdown(c, notes, cardMdOpts, false)
				})
			}
			for i := 0; i < w.headEnd; i++ {
				st := steps[i]
				ui.Row(c).Gap(7).AlignItems(ui.Start).FillWidth().MinWidth(0).Children(func() {
					ui.Box(c).Size(15, 17).Center().Shrink(0).Children(func() {
						switch st.state {
						case "done":
							agentSettleCheckIcon.standardView(c, p.Success.Mix(tones.Secondary, 0.15))
						case "doing":
							agentPlanRunIcon.standardView(c, p.Accent)
						default:
							ui.Box(c).Size(10, 10).Radius(5).Border(1.1, tones.Tertiary.Alpha(0.85))
						}
					})
					textCol := p.Text
					if st.state == "done" {
						textCol = tones.Secondary
					}
					ui.Text(c, st.label).FontSize(11.5).TextColor(textCol).MinWidth(0).Grow(1)
				})
			}
			if w.hiddenCount > 0 {
				ui.Text(c, "…").FontSize(11).TextColor(tones.Tertiary).SingleLine()
			}
		})
	}
	return agentToolCardPrep{
		hasMore:     hasMore,
		hiddenLines: win.hiddenCount,
		actions:     actions,
		renderBody:  renderBody,
	}
}

// ---- Collab / Subagent Card ----

func (a *app) prepareAgentCollabCard(
	c *ui.Context, p uiPalette, tones agentTones, ct agentCardPalette, tx locales.Messages,
	cardMdOpts *markdown.Options, item *agentRenderItem,
) agentToolCardPrep {
	itemKey := agentItemKey(item)
	promptLines := agentSplitLines(item.Text)
	outLines := agentSplitLines(item.Output)
	subagents := item.Subagents
	pWin := computeAgentLineWindow(len(promptLines), 4, 0, 1)
	oWin := computeAgentLineWindow(len(outLines), 4, 0, 1)
	sWin := computeAgentLineWindow(len(subagents), 5, 0, 1)
	hidden := pWin.hiddenCount + oWin.hiddenCount + sWin.hiddenCount
	hasMore := hidden > 0

	copyPayload := firstNonEmpty(strings.TrimRight(item.Output, "\r\n"), strings.TrimRight(item.Text, "\r\n"))
	var actions []agentToolCardAction
	if copyAct, ok := agentToolCopyAction("collab-"+itemKey, tx.AgentCopyOutput(), copyPayload); ok {
		actions = append(actions, copyAct)
	}

	if len(promptLines) == 0 && len(outLines) == 0 && len(subagents) == 0 {
		return agentToolCardPrep{actions: actions}
	}

	promptMarkdown := agentLooksLikeMarkdown(item.Text)
	outMarkdown := agentLooksLikeMarkdown(item.Output)

	renderBody := func(fullView bool) {
		pw := pWin
		ow := oWin
		sw := sWin
		if fullView {
			pw = computeAgentLineWindow(len(promptLines), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
			ow = computeAgentLineWindow(len(outLines), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
			sw = computeAgentLineWindow(len(subagents), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
		}
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		renderSec := func(keySuffix, title string, lines []string, w agentLineWindow, col ui.Color, asMarkdown bool) {
			ui.Column(c.Key("collab-"+keySuffix+"-"+itemKey)).Padding(7, rPad, 7, 9).Gap(3).FillWidth().MinWidth(0).Children(func() {
				renderToolCardSectionTitle(c, tones, title)
				if asMarkdown {
					workbench.RenderMarkdown(c, agentMarkdownPreviewSlice(lines, w.headEnd), cardMdOpts, false)
				} else {
					for i := 0; i < w.headEnd; i++ {
						txt := ui.Text(c, lines[i]).FontSize(11.5).TextColor(col).FillWidth().MinWidth(0)
						if !fullView {
							txt.SingleLine().Ellipsis("…")
						}
					}
				}
				if w.hiddenCount > 0 {
					ui.Text(c, "…").FontSize(11).TextColor(tones.Tertiary).SingleLine()
				}
			})
		}
		ui.Column(c).FillWidth().Gap(0).MinWidth(0).Children(func() {
			if len(subagents) > 0 {
				ui.Column(c.Key("collab-subagents-"+itemKey)).Padding(7, rPad, 7, 9).Gap(4).FillWidth().MinWidth(0).Children(func() {
					renderToolCardSectionTitle(c, tones, tx.AgentToolSectionSubagents())
					for i := 0; i < sw.headEnd; i++ {
						sa := subagents[i]
						name := firstNonEmpty(sa.Role, sa.AgentPath, sa.ThreadID, "agent")
						status := strings.TrimSpace(sa.Status)
						if status == "" {
							status = "running"
						}
						badgeBg := ct.BadgeBg
						badgeBorder := ct.BadgeBorder
						badgeFg := tones.Secondary
						switch status {
						case "completed":
							badgeBg = p.SuccessContainer
							badgeBorder = p.Success.Alpha(0.28)
							badgeFg = p.SuccessOnContainer
						case "errored", "failed", "notFound":
							badgeBg = p.DangerContainer
							badgeBorder = p.Danger.Alpha(0.28)
							badgeFg = p.DangerOnContainer
						case "running", "pendingInit":
							badgeBg = p.AccentContainer
							badgeBorder = p.Accent.Alpha(0.28)
							badgeFg = p.AccentOnContainer
						}
						ui.Column(c.Key("collab-sa-" + itemKey + "-" + strconv.Itoa(i))).Gap(2).FillWidth().MinWidth(0).Children(func() {
							ui.Row(c).Gap(6).AlignItems(ui.Center).FillWidth().MinWidth(0).Children(func() {
								ui.Text(c, name).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
								if sa.Model != "" {
									meta := sa.Model
									if sa.ReasoningEffort != "" {
										meta += " · " + sa.ReasoningEffort
									}
									ui.Text(c, meta).Font(a.monoFontFamily()).FontSize(10).TextColor(tones.Tertiary).SingleLine().Shrink(0)
								}
								ui.Box(c).Grow(1).MinWidth(2)
								renderToolCardBadge(c, badgeBg, badgeBorder, badgeFg, status, false)
							})
							if msg := strings.TrimSpace(sa.Message); msg != "" && len(outLines) == 0 {
								txt := ui.Text(c, msg).FontSize(11).TextColor(tones.Secondary).FillWidth().MinWidth(0)
								if !fullView {
									txt.MaxLines(2).Ellipsis("…")
								}
							}
						})
					}
					if sw.hiddenCount > 0 {
						ui.Text(c, "…").FontSize(11).TextColor(tones.Tertiary).SingleLine()
					}
				})
				if len(promptLines) > 0 || len(outLines) > 0 {
					ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
				}
			}
			if len(promptLines) > 0 {
				renderSec("prompt", tx.AgentToolSectionPrompt(), promptLines, pw, tones.Secondary, promptMarkdown)
			}
			if len(promptLines) > 0 && len(outLines) > 0 {
				ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
			}
			if len(outLines) > 0 {
				renderSec("out", tx.AgentToolSectionResult(), outLines, ow, p.Text, outMarkdown)
			}
		})
	}
	return agentToolCardPrep{
		hasMore:     hasMore,
		hiddenLines: hidden,
		actions:     actions,
		renderBody:  renderBody,
	}
}

// ---- Fallback Generic Card ----

func (a *app) prepareAgentGenericCard(
	c *ui.Context, tones agentTones, cardMdOpts *markdown.Options, item *agentRenderItem,
) agentToolCardPrep {
	itemKey := agentItemKey(item)
	body := firstNonEmpty(item.Output, item.Text)
	lines := agentSplitLines(body)
	if len(lines) == 0 {
		return agentToolCardPrep{}
	}
	win := computeAgentLineWindow(len(lines), 6, 0, 1)
	hasMore := win.hiddenCount > 0
	isMarkdown := agentLooksLikeMarkdown(body)

	renderBody := func(fullView bool) {
		w := win
		if fullView {
			w = computeAgentLineWindow(len(lines), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
		}
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		ui.Column(c.Key("generic-md-"+itemKey)).Padding(7, rPad, 7, 9).Gap(2).FillWidth().MinWidth(0).Children(func() {
			if isMarkdown {
				workbench.RenderMarkdown(c, agentMarkdownPreviewSlice(lines, w.headEnd), cardMdOpts, false)
			} else {
				for i := 0; i < w.headEnd; i++ {
					txt := ui.Text(c, lines[i]).FontSize(11.5).TextColor(tones.Secondary).FillWidth().MinWidth(0)
					if !fullView {
						txt.SingleLine().Ellipsis("…")
					}
				}
			}
			if w.hiddenCount > 0 {
				ui.Text(c, "…").FontSize(11).TextColor(tones.Tertiary).SingleLine()
			}
		})
	}
	return agentToolCardPrep{
		hasMore:     hasMore,
		hiddenLines: win.hiddenCount,
		renderBody:  renderBody,
	}
}

func schedulerEventKindLabel(tx locales.Messages, kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "phase_handoff":
		return tx.SchedEventPhaseHandoff()
	case "soft_gate":
		return tx.SchedEventSoftGate()
	case "two_failure_escalation", "scoped_edit_promote", "hot_promote":
		return tx.SchedEventHotPromote()
	case "failover":
		return tx.SchedEventFailover()
	case "goal_set":
		return tx.SchedGoalEventSetTitle()
	case "goal_resumed":
		return tx.SchedGoalEventResumedTitle()
	case "goal_paused":
		return tx.SchedGoalEventPausedTitle()
	case "goal_cleared":
		return tx.SchedGoalEventClearedTitle()
	case "goal_completed":
		return tx.SchedGoalEventCompletedTitle()
	case "budget":
		return tx.SchedEventBudget()
	default:
		return tx.SchedEventGeneric()
	}
}

func isSuppressedGoalTimelineEvent(it *agentRenderItem) bool {
	if it == nil || it.Kind != "scheduler_event" || it.SchedulerEvent == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(it.SchedulerEvent.EventKind), "goal_set")
}

func providerSwitchEngineDisplayLabel(tx locales.Messages, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	switch agentsvc.NormalizeEngine(trimmed) {
	case agentsvc.EngineAntigravity:
		return tx.ComposerEngineAntigravity()
	case agentsvc.EngineClaude:
		return tx.ComposerEngineClaude()
	case agentsvc.EngineOpenCode:
		return tx.ComposerEngineOpenCode()
	case agentsvc.EngineGrok:
		return tx.ComposerEngineGrok()
	case agentsvc.EnginePi:
		return tx.ComposerEnginePi()
	case agentsvc.EngineKimi:
		return tx.ComposerEngineKimi()
	case agentsvc.EngineCursor:
		return tx.ComposerEngineCursor()
	default:
		return tx.ComposerEngineCodex()
	}
}

// renderAgentSchedulerEventCard renders a chronological 26pt collapsible card
// for phase handoffs, soft-gate escalations, scoped_edit hot promotions,
// failover switches, and goal lifecycle milestones. Zero animation timers are
// armed when Animation Style is Off.
func (a *app) renderAgentSchedulerEventCard(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	sv *agentSessionView, blockID string, item *agentRenderItem,
) {
	if item == nil || isSuppressedGoalTimelineEvent(item) {
		return
	}
	// When the latest goal_completed event is already merged into the bottom Goal
	// status card, skip rendering a second redundant "Goal completed" card in the trace.
	if item.SchedulerEvent != nil && strings.EqualFold(strings.TrimSpace(item.SchedulerEvent.EventKind), "goal_completed") {
		var sess agentsvc.Session
		if blk := a.ensureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
			sess, _ = a.agentFindSession(blk.SessionID)
		}
		if mergedItem, _ := agentMergedGoalCompletedEvent(sv, a.effectiveSessionGoal(sv, sess)); mergedItem != nil &&
			(mergedItem == item || (mergedItem.ID != "" && mergedItem.ID == item.ID)) {
			return
		}
	}
	itemKey := agentItemKey(item)
	meta := item.SchedulerEvent
	eventKind := ""
	title := strings.TrimSpace(item.Text)
	detail := strings.TrimSpace(item.Output)
	transition := ""
	var targetSeq int64
	formatSchedToken := func(tok string) string {
		switch strings.ToLower(strings.TrimSpace(tok)) {
		case "plan":
			return tx.SchedOrcPhasePlan()
		case "execute":
			return tx.SchedOrcPhaseExecute()
		case "plan_review":
			return tx.SchedOrcPhaseReview()
		case agentsvc.ProfileSlotPlanner, agentsvc.ProfileSlotExecutor, agentsvc.ProfileSlotVerifier, agentsvc.ProfileSlotResearcher, agentsvc.ProfileSlotInherit:
			return executionProfileSlotTitle(tx, tok)
		default:
			return tok
		}
	}
	if meta != nil {
		eventKind = meta.EventKind
		if strings.TrimSpace(meta.Title) != "" {
			title = strings.TrimSpace(meta.Title)
		}
		if strings.TrimSpace(meta.Detail) != "" {
			detail = strings.TrimSpace(meta.Detail)
		}
		targetSeq = meta.TargetSeq
		if strings.EqualFold(eventKind, agentsvc.EventKindProviderSwitch) {
			if strings.TrimSpace(meta.ToSlot) != "" {
				transition = strings.TrimSpace(meta.ToSlot)
			}
		} else if !strings.EqualFold(eventKind, "soft_gate") {
			if meta.FromPhase != "" && meta.ToPhase != "" {
				transition = formatSchedToken(meta.FromPhase) + " → " + formatSchedToken(meta.ToPhase)
			} else if meta.FromSlot != "" && meta.ToSlot != "" {
				transition = formatSchedToken(meta.FromSlot) + " → " + formatSchedToken(meta.ToSlot)
			} else if meta.ToPhase != "" {
				transition = formatSchedToken(meta.ToPhase)
			} else if meta.ToSlot != "" {
				transition = formatSchedToken(meta.ToSlot)
			}
		}
	}
	title, detail = resolveSchedulerEventCopy(tx, meta, title, detail)
	if title == "" {
		title = schedulerEventKindLabel(tx, eventKind)
	}

	kindLower := strings.ToLower(strings.TrimSpace(eventKind))
	isProviderSwitch := kindLower == agentsvc.EventKindProviderSwitch
	switchToEngine := ""
	if isProviderSwitch && meta != nil && strings.TrimSpace(meta.ToPhase) != "" {
		switchToEngine = agentsvc.NormalizeEngine(meta.ToPhase)
	}
	isGoalEvent := false
	goalIcon := agentGoalIcon
	accentColor := p.Accent
	cardBg := p.Text.Alpha(mapBoolFloat(t.Dark, 0.04, 0.03))
	cardBorder := tones.CardBorder
	titleColor := p.Text

	switch kindLower {
	case agentsvc.EventKindProviderSwitch:
		accentColor = tones.Secondary
		titleColor = tones.Secondary
		cardBg = p.Text.Alpha(mapBoolFloat(t.Dark, 0.035, 0.025))
		cardBorder = tones.CardBorder
	case "goal_set", "goal_resumed":
		isGoalEvent = true
		accentColor = p.Accent
		cardBg = p.Accent.Alpha(mapBoolFloat(t.Dark, 0.075, 0.045))
		cardBorder = p.Accent.Alpha(mapBoolFloat(t.Dark, 0.25, 0.18))
	case "goal_completed":
		isGoalEvent = true
		goalIcon = statusDoneIcon
		accentColor = p.Success
		cardBg = p.Success.Alpha(mapBoolFloat(t.Dark, 0.085, 0.055))
		cardBorder = p.Success.Alpha(mapBoolFloat(t.Dark, 0.28, 0.22))
	case "goal_paused":
		isGoalEvent = true
		accentColor = p.Warning
		cardBg = p.Warning.Alpha(mapBoolFloat(t.Dark, 0.085, 0.055))
		cardBorder = p.Warning.Alpha(mapBoolFloat(t.Dark, 0.30, 0.22))
	case "goal_cleared":
		isGoalEvent = true
		accentColor = tones.Tertiary
		titleColor = tones.Secondary
	case "soft_gate", "two_failure_escalation", "scoped_edit_promote", "hot_promote":
		accentColor = p.Warning
	case "failover":
		accentColor = p.Danger
	}

	compSummary, compEvidence, hasStructuredComplete := "", "", false
	if kindLower == "goal_completed" {
		compSummary, compEvidence, hasStructuredComplete = parseGoalCompletedDetail(detail)
	}

	preview := ""
	if isProviderSwitch && detail != "" {
		preview = detail
	} else if isGoalEvent {
		if hasStructuredComplete && compSummary != "" {
			preview = compSummary
		} else if detail != "" {
			if first, _, _ := strings.Cut(detail, "\n"); strings.TrimSpace(first) != "" {
				preview = strings.TrimSpace(first)
			}
		}
	}

	expanded := sv != nil && sv.isToolExpanded(item)
	// goal_set / goal_resumed and provider_switch carry only compact single-line summaries inline,
	// so they don't need an expandable drawer.
	hasDetails := detail != "" || targetSeq > 0
	if isProviderSwitch && targetSeq == 0 {
		hasDetails = false
	}
	if (kindLower == "goal_set" || kindLower == "goal_resumed") && targetSeq == 0 && !strings.Contains(detail, "\n") {
		hasDetails = false
	}

	ui.Box(c.Key("sched-event-wrap-"+itemKey)).FillWidth().MinWidth(0).Shrink(0).Padding(2, 0).Children(func() {
		card := ui.Column(c.Key("sched-event-card-"+itemKey)).FillWidth().MinWidth(0).Shrink(0).Gap(0).
			Radius(8).Clip().Background(cardBg).Border(0.5, cardBorder)
		card.Children(func() {
			// Exact 26pt collapsible header row matching Kong's restrained timeline rhythm.
			hdr := ui.ButtonBase(c.Key("sched-event-hdr-"+itemKey)).
				FillWidth().MinWidth(0).Height(26).Padding(0, 10).
				Label(title)
			if hasDetails {
				if hdr.Pressed() {
					hdr.Background(p.Text.Alpha(mapBoolFloat(t.Dark, 0.08, 0.06)))
				} else if hdr.Hovered() {
					hdr.Background(p.Text.Alpha(mapBoolFloat(t.Dark, 0.045, 0.032)))
				}
			}
			hdr.Children(func() {
				ui.Row(c).FillWidth().MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
					if isProviderSwitch && switchToEngine != "" {
						engineBrandIcon(switchToEngine).drawView(c, 12, tones.Secondary, 0, false).Shrink(0)
					} else if isGoalEvent {
						goalIcon.standardView(c, accentColor).Shrink(0)
					} else {
						ui.Box(c).Size(6, 6).Radius(3).Background(accentColor).Shrink(0)
					}
					if preview != "" && !expanded {
						ui.Text(c, title).FontSize(12).FontWeight(500).TextColor(titleColor).
							SingleLine().Shrink(0)
						ui.Text(c, "·").FontSize(11.5).TextColor(tones.Tertiary).SingleLine().Shrink(0)
						ui.Text(c, preview).FontSize(11.5).TextColor(tones.Secondary).
							SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					} else {
						ui.Text(c, title).FontSize(12).FontWeight(500).TextColor(titleColor).
							SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					}
					if transition != "" {
						ui.Box(c).Padding(1.5, 6.5).Radius(4).Background(accentColor.Alpha(0.14)).Shrink(0).Children(func() {
							ui.Text(c, transition).FontSize(10.5).FontWeight(500).TextColor(accentColor).SingleLine()
						})
					}
					if hasDetails {
						if expanded {
							profileDisclosureOpenIcon.standardView(c, tones.Tertiary).Shrink(0)
						} else {
							profileDisclosureClosedIcon.standardView(c, tones.Tertiary).Shrink(0)
						}
					}
				})
			})
			if hasDetails {
				hdr.OnClick(func() {
					if sv != nil {
						sv.setToolExpanded(item, !expanded)
						a.invalidateAllWindows()
					}
				})
			}

			if expanded && hasDetails {
				ui.Box(c).Height(0.5).FillWidth().Background(cardBorder)
				if hasStructuredComplete {
					ui.Column(c.Key("sched-event-body-"+itemKey)).FillWidth().MinWidth(0).
						Padding(8, 12, 9, 12).Gap(7).Children(func() {
						if compSummary != "" {
							ui.Column(c).FillWidth().MinWidth(0).Gap(2).Children(func() {
								ui.Text(c, tx.SchedGoalEventSummaryLabel()).FontSize(10.5).FontWeight(600).
									TextColor(tones.Tertiary).SingleLine()
								ui.Text(c, compSummary).FontSize(12).TextColor(p.Text).FillWidth().MinWidth(0)
							})
						}
						if compEvidence != "" {
							ui.Column(c).FillWidth().MinWidth(0).Gap(2).Children(func() {
								ui.Text(c, tx.SchedGoalEventEvidenceLabel()).FontSize(10.5).FontWeight(600).
									TextColor(tones.Tertiary).SingleLine()
								ui.Text(c, compEvidence).FontSize(11.5).TextColor(tones.Secondary).FillWidth().MinWidth(0)
							})
						}
					})
				} else {
					ui.Row(c.Key("sched-event-body-"+itemKey)).FillWidth().MinWidth(0).
						Padding(7, 10, 8, 11).Gap(8).Children(func() {
						// 1.5pt accent detail rail.
						ui.Box(c).Width(1.5).FillHeight().Radius(0.75).Background(accentColor.Alpha(0.45)).Shrink(0)
						ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
							if detail != "" {
								ui.Text(c, detail).FontSize(11.5).TextColor(tones.Secondary).FillWidth().MinWidth(0)
							}
							if targetSeq > 0 {
								jumpLabel := fmt.Sprintf("#%d", targetSeq)
								jumpBtn := ui.ButtonBase(c.Key("sched-event-jump-"+itemKey)).
									Height(20).Padding(0, 6).Radius(4).Background(p.Accent.Alpha(0.12)).
									Center().Label(jumpLabel)
								jumpBtn.Children(func() {
									ui.Text(c, jumpLabel).FontSize(11).FontWeight(500).TextColor(p.Accent).SingleLine()
								})
								seq := targetSeq
								jumpBtn.OnClick(func() {
									if blk := a.ensureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
										a.ensureSwarmBoardSplitOpen(blockID, blk.SessionID)
										a.swarmBoardJumpToSeq(blk.SessionID, seq)
									}
								})
							}
						})
					})
				}
			}
		})
	})
}

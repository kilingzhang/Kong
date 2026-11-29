package chat

import (
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

const (
	// codexSkillCardDelay is how long the pointer rests on a $skill token
	// before its card shows, so passing over the composer does not flash it.
	AgentSkillCardDelay = 160 * time.Millisecond
	// codexSkillCardCloseDelay lets the pointer travel from a token onto its
	// card without the card closing between the two.
	AgentSkillCardCloseDelay = 140 * time.Millisecond
	// codexSkillTokenWeight is the weight of $skill tokens in the composer,
	// which also shapes the text used to find them under the pointer.
	agentSkillTokenWeight = 500
	agentSkillCardWidth   = 336
)

type agentSkillToken = agentchat.SkillToken

type AgentSkillCardState struct {
	Open   bool
	Pinned bool

	name  string
	desc  string
	path  string
	Start int
	End   int

	// anchor is the token's box relative to the composer body's padding box,
	// where the marker the card attaches to sits.
	anchorX, anchorY, anchorW, anchorH float32

	HoverKey    string
	hoverSince  time.Time
	hideAt      time.Time
	suppressKey string
}

func (s *AgentSkillCardState) setToken(tok *agentSkillToken) {
	s.name = tok.Name
	s.desc = tok.Desc
	s.path = tok.Path
	s.Start = tok.Start
	s.End = tok.End
	s.hideAt = time.Time{}
}

func (s *AgentSkillCardState) dismiss() {
	s.Open = false
	s.Pinned = false
	s.name = ""
	s.desc = ""
	s.path = ""
	s.Start = 0
	s.End = 0
	s.hideAt = time.Time{}
}

// closeAtPointer dismisses the card and suppresses the token under the pointer
// so it does not reopen until the pointer leaves.
func (s *AgentSkillCardState) closeAtPointer() {
	s.dismiss()
	if s.HoverKey != "" {
		s.suppressKey = s.HoverKey
	}
}

func agentSkillTokenKey(tok *agentSkillToken) string {
	if tok == nil {
		return ""
	}
	return strconv.Itoa(tok.Start) + ":" + tok.Name
}

// codexSkillTokenRects shapes the draft as the composer shows it and returns
// each token's boxes, keyed by its start offset in runes, for finding the
// token under the pointer.
func agentSkillTokenRects(draft string, tokens []agentSkillToken, fontSize, width float32) (map[int][]ui.Rect, float32) {
	if width <= 1 || fontSize <= 0 || len(tokens) == 0 {
		return nil, 0
	}
	runes := []rune(draft)
	spans := make([]ui.Span, 0, len(tokens)*2+1)
	add := func(from, to int, weight int) {
		if to <= from {
			return
		}
		spans = append(spans, ui.Span{Text: string(runes[from:to]), Size: fontSize, Weight: weight})
	}
	prev := 0
	for _, tok := range tokens {
		add(prev, tok.Start, 400)
		add(tok.Start, tok.End, agentSkillTokenWeight)
		prev = tok.End
	}
	add(prev, len(runes), 400)
	layout := ui.ShapeRichText(spans, ui.Font{Size: fontSize}, width)
	_, contentH := layout.Size()
	out := make(map[int][]ui.Rect, len(tokens))
	for _, tok := range tokens {
		out[tok.Start] = layout.SelectionRects(ui.TextInputRange{Start: tok.Start, End: tok.End})
	}
	return out, contentH
}

func agentHitSkillToken(rects map[int][]ui.Rect, tokens []agentSkillToken, x, y float32) *agentSkillToken {
	for i := range tokens {
		for _, r := range rects[tokens[i].Start] {
			if x >= r.X-1 && x <= r.X+r.W+1 && y >= r.Y-1 && y <= r.Y+r.H+1 {
				return &tokens[i]
			}
		}
	}
	return nil
}

func agentUnionRects(rects []ui.Rect) (ui.Rect, bool) {
	if len(rects) == 0 {
		return ui.Rect{}, false
	}
	out := rects[0]
	for _, r := range rects[1:] {
		x2 := max(out.X+out.W, r.X+r.W)
		y2 := max(out.Y+out.H, r.Y+r.H)
		out.X = min(out.X, r.X)
		out.Y = min(out.Y, r.Y)
		out.W = x2 - out.X
		out.H = y2 - out.Y
	}
	return out, true
}

func agentOpenSkillPreview(a *Controller, blk *kit.UIBlock, proj agentproto.Project, path string) {
	if a == nil || path == "" {
		return
	}
	blockID := ""
	if blk != nil {
		blockID = blk.ID
	}
	a.Host.OpenFilePreviewFromBlock(blockID, proj.RootPath, kit.FilePreviewTarget{Path: path})
}

// renderCodexComposerSkillPreview styles $skill tokens in the composer, shows a
// card over the token the pointer rests on or clicks, and opens the skill's
// SKILL.md from that card.
func (a *Controller) renderAgentComposerSkillPreview(c *ui.Context, in, inputBody ui.Element, args agentComposerSkillPreviewArgs) {
	p, blk, pv, proj, hasProj := args.P, args.Blk, args.Pv, args.Proj, args.HasProj
	local := args.local
	if c == nil || blk == nil || pv == nil || local == nil {
		return
	}
	st := &pv.SkillCard
	if !hasProj || proj.ID == "" || !strings.Contains(pv.Draft, "$") {
		st.dismiss()
		st.HoverKey = ""
		local.skillCardHovered = false
		return
	}
	tokens := agentchat.ScanSkillTokens(pv.Draft, a.agentEnsureSkillsLoadedForEngine(proj.ID, a.effectivePaneEngine(blk, pv), false))
	if len(tokens) == 0 {
		st.dismiss()
		st.HoverKey = ""
		local.skillCardHovered = false
		return
	}

	ranges := make([]ui.TextRange, 0, len(tokens))
	for _, tok := range tokens {
		ranges = append(ranges, ui.TextRange{Start: tok.Start, End: tok.End, Color: p.Accent, Weight: agentSkillTokenWeight})
	}
	in.TextRanges(ranges...)

	if st.Open {
		found := false
		for i := range tokens {
			if tokens[i].Start == st.Start && tokens[i].End == st.End && tokens[i].Name == st.name {
				found = true
				break
			}
		}
		if !found {
			st.dismiss()
		}
	}

	a.syncAgentSkillPreviewPointer(c, in, inputBody, args, tokens)
}

func (a *Controller) syncAgentSkillPreviewPointer(c *ui.Context, in, inputBody ui.Element, args agentComposerSkillPreviewArgs, tokens []agentSkillToken) {
	blk, pv, popupOpen, local := args.Blk, args.Pv, args.popupOpen, args.local
	st := &pv.SkillCard
	_ = blk
	now := c.Now()
	var pointerX, pointerY float32
	pointerOver := false
	if !popupOpen && in.Hovered() {
		pointerX, pointerY, pointerOver = in.PointerPosition()
	}

	var rects map[int][]ui.Rect
	inBounds := in.Bounds()
	// A textarea whose draft scrolls lays its text out above the view, which
	// this does not measure: its clicks still know their token by offset, but
	// its hover would guess, so it shows no card.
	scrolled := false
	if inBounds.W > 1 && (st.Open || pointerOver) {
		var contentH float32
		rects, contentH = agentSkillTokenRects(pv.Draft, tokens, a.Host.ContentFontSize(), inBounds.W)
		scrolled = contentH > inBounds.H+1
	}
	if st.Open && rects != nil && !scrolled {
		bodyBounds := inputBody.Bounds()
		if r, ok := agentUnionRects(rects[st.Start]); ok {
			st.anchorX = inBounds.X - bodyBounds.X + r.X
			st.anchorY = inBounds.Y - bodyBounds.Y + r.Y
			st.anchorW = r.W
			st.anchorH = r.H
		}
	}

	var hoverTok *agentSkillToken
	if pointerOver && !scrolled {
		hoverTok = agentHitSkillToken(rects, tokens, pointerX, pointerY)
	}
	hoverKey := agentSkillTokenKey(hoverTok)
	if hoverKey != st.HoverKey {
		st.HoverKey = hoverKey
		st.hoverSince = now
		if hoverKey != "" {
			c.After(AgentSkillCardDelay)
		}
	}
	if hoverKey == "" {
		st.suppressKey = ""
	}

	switch {
	case st.Open && !st.Pinned:
		if hoverTok != nil {
			st.setToken(hoverTok)
		} else if local.skillCardHovered {
			st.hideAt = time.Time{}
		} else if st.hideAt.IsZero() {
			st.hideAt = now
			c.After(AgentSkillCardCloseDelay)
		} else if now.Sub(st.hideAt) >= AgentSkillCardCloseDelay {
			st.dismiss()
		}
	case !st.Open && hoverTok != nil && hoverKey != st.suppressKey:
		if now.Sub(st.hoverSince) >= AgentSkillCardDelay {
			st.Open = true
			st.Pinned = false
			st.setToken(hoverTok)
		} else {
			c.After(AgentSkillCardDelay - now.Sub(st.hoverSince))
		}
	}

	in.OnClick(func() {
		selStart, selEnd := in.TextSelection()
		if selStart != selEnd {
			return
		}
		var tok *agentSkillToken
		for i := range tokens {
			if selStart >= tokens[i].Start && selStart <= tokens[i].End {
				tok = &tokens[i]
				break
			}
		}
		if tok == nil {
			if st.Open && st.Pinned {
				st.dismiss()
			}
			return
		}
		// The caret the click leaves inside the token would also open the $
		// completion popup; the card is the preview it asks for instead.
		if trig := detectAgentComposerTrigger(pv.Draft, selStart, selEnd); trig.Kind != "" {
			local.dismiss(trig)
			pv.TriggerUI.ComposerTriggerKind = ""
			pv.TriggerUI.composerTriggerIdx = 0
			pv.TriggerUI.composerTriggerShown = ""
		}
		key := agentSkillTokenKey(tok)
		if st.Open && st.Pinned && st.Start == tok.Start {
			st.dismiss()
			st.suppressKey = key
			return
		}
		st.Open = true
		st.Pinned = true
		st.setToken(tok)
		st.suppressKey = ""
		st.hideAt = time.Time{}
	})

	if !st.Open && !kit.IsPhoneWorkspace(c) {
		local.skillCardHovered = false
		return
	}
	a.renderAgentSkillPreviewCard(c, in, args)
}

func (a *Controller) renderAgentSkillPreviewCard(c *ui.Context, in ui.Element, args agentComposerSkillPreviewArgs) {
	t, p, tx, blk, pv, proj, local := args.T, args.P, args.Tx, args.Blk, args.Pv, args.Proj, args.local
	st := &pv.SkillCard

	surf := a.Host.AgentSurfaces(t, p)
	bg := surf.PopoverBg
	bg.A = 255
	if kit.IsPhoneWorkspace(c) {
		local.skillCardHovered = false
		sheetOpen := st.Open
		kit.PhonePopoverOrSheet(c, in, kit.PhonePopoverSheetOpts{Key: "composer-skill-sheet-" + blk.ID, Open: &sheetOpen, Title: "$" + st.name, SheetBg: bg, BorderCol: surf.PopoverBorder, OnOpenSheet: func() { a.Host.BlurFocusedInputs(c) }}, func(_ ui.Element, _ bool) {
			ui.Column(c).FillWidth().Padding(4, 2, 10, 2).Gap(10).Children(func() {
				ui.Row(c).FillWidth().Gap(9).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(28, 28).Radius(8).Center().Shrink(0).
						Background(p.Accent.Alpha(0.13)).Border(0.5, p.Accent.Alpha(0.28)).
						Children(func() {
							kit.SkillIcon.StandardView(c, p.Accent)
						})
					ui.Text(c, "$"+st.name).FontSize(15).FontWeight(600).TextColor(p.Accent).
						SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				})
				if st.desc != "" {
					ui.Text(c, st.desc).FontSize(13.5).TextColor(p.Text).LineHeight(1.45)
				}
				if st.path != "" {
					view := ui.ButtonBase(c.Key("composer-skill-card-view-"+blk.ID)).
						FillWidth().MinHeight(46).Padding(0, 14).Radius(12).Center().Shrink(0).
						Border(0.5, surf.PopoverBorder).Background(surf.SegmentTrackBg).
						Label(tx.AgentSkillPreviewViewInstructions()).
						Tooltip(tx.AgentSkillPreviewViewInstructions())
					if view.Pressed() {
						view.Background(p.Pressed)
					}
					kit.ApplyTouchPressScale(c, view, 0.98, a.Host.AgentMotionDisabled(c))
					view.Children(func() {
						ui.Text(c, tx.AgentSkillPreviewViewInstructions()).FontSize(14).FontWeight(500).
							TextColor(p.Text).SingleLine()
					})
					view.OnClick(func() {
						a.Host.TouchHapticSelection(c)
						agentOpenSkillPreview(a, blk, proj, st.path)
						st.dismiss()
					})
				}
			})
		})
		if st.Open && !sheetOpen {
			st.dismiss()
		}
		return
	}

	marker := ui.Box(c.Key("composer-skill-card-anchor-"+blk.ID)).
		Size(max(float32(1), st.anchorW), max(float32(1), st.anchorH)).
		Attach(ui.AnchorTopLeft, ui.AnchorTopLeft).
		Left(st.anchorX).
		Top(st.anchorY).
		IgnoreInput(true)

	ui.Overlay(c, func() {
		panel := ui.Column(c.Key("composer-skill-card-"+blk.ID)).
			Role(ui.RolePopup).
			Width(agentSkillCardWidth).MaxWidthPercent(92).
			Padding(14, 14, 12, 14).Gap(9).Radius(12).
			Background(bg).Border(0.5, surf.PopoverBorder).
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.24)).
			AttachTo(marker, ui.AnchorTopStart, ui.AnchorBottomStart).
			Margin(0, 0, 8, 0).AttachEdgeMargin(10)
		local.skillCardHovered = panel.Hovered()
		kit.ApplyHD2DCrystalRim(panel, t.Dark, c.Preferences().HighContrast, p, 12, 0.22)

		panel.Children(func() {
			ui.Row(c).FillWidth().Gap(9).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(26, 26).Radius(8).Center().Shrink(0).
					Background(p.Accent.Alpha(0.13)).Border(0.5, p.Accent.Alpha(0.28)).
					Children(func() {
						kit.SkillIcon.StandardView(c, p.Accent)
					})
				ui.Text(c, "$"+st.name).FontSize(13).FontWeight(600).TextColor(p.Accent).
					SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			})
			if st.desc != "" {
				ui.Text(c, st.desc).FontSize(12.5).TextColor(p.Text).LineHeight(1.42).
					MaxLines(9).Ellipsis("…")
			}
			if st.path == "" {
				return
			}
			ui.Row(c).FillWidth().Children(func() {
				view := ui.ButtonBase(c.Key("composer-skill-card-view-"+blk.ID)).
					Height(30).Padding(0, 12).Radius(8).Center().Shrink(0).
					Border(1, surf.PopoverBorder).Background(surf.SegmentTrackBg).
					Label(tx.AgentSkillPreviewViewInstructions()).
					Tooltip(tx.AgentSkillPreviewViewInstructions())
				if view.Pressed() {
					view.Background(p.Pressed)
				} else if view.Hovered() {
					view.Background(surf.RowHover)
				}
				view.Children(func() {
					ui.Text(c, tx.AgentSkillPreviewViewInstructions()).FontSize(12).FontWeight(500).
						TextColor(p.Text).SingleLine()
				})
				view.OnClick(func() {
					agentOpenSkillPreview(a, blk, proj, st.path)
					st.dismiss()
					local.skillCardHovered = false
				})
			})
		})

		// A press on a token stays in the composer, where the click handler
		// decides; any other press outside the card closes it.
		if !in.PressedInside() && panel.PressedOutside() {
			st.closeAtPointer()
			local.skillCardHovered = false
		}
		if panel.OverlayShortcut(0, ui.KeyEscape) {
			st.closeAtPointer()
			local.skillCardHovered = false
		}
	})
}

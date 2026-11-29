package main

import (
	"kong/internal/agentproto"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

const (
	// codexSkillCardDelay is how long the pointer rests on a $skill token
	// before its card shows, so passing over the composer does not flash it.
	agentSkillCardDelay = 160 * time.Millisecond
	// codexSkillCardCloseDelay lets the pointer travel from a token onto its
	// card without the card closing between the two.
	agentSkillCardCloseDelay = 140 * time.Millisecond
	// codexSkillTokenWeight is the weight of $skill tokens in the composer,
	// which also shapes the text used to find them under the pointer.
	agentSkillTokenWeight = 500
	agentSkillCardWidth   = 336
)

type agentSkillToken struct {
	start, end int // rune offsets of "$name" in the draft
	name       string
	desc       string
	path       string
}

type agentSkillCardState struct {
	open   bool
	pinned bool

	name  string
	desc  string
	path  string
	start int
	end   int

	// anchor is the token's box relative to the composer body's padding box,
	// where the marker the card attaches to sits.
	anchorX, anchorY, anchorW, anchorH float32

	hoverKey    string
	hoverSince  time.Time
	hideAt      time.Time
	suppressKey string
}

func (s *agentSkillCardState) setToken(tok *agentSkillToken) {
	s.name = tok.name
	s.desc = tok.desc
	s.path = tok.path
	s.start = tok.start
	s.end = tok.end
	s.hideAt = time.Time{}
}

func (s *agentSkillCardState) dismiss() {
	s.open = false
	s.pinned = false
	s.name = ""
	s.desc = ""
	s.path = ""
	s.start = 0
	s.end = 0
	s.hideAt = time.Time{}
}

// closeAtPointer dismisses the card and suppresses the token under the pointer
// so it does not reopen until the pointer leaves.
func (s *agentSkillCardState) closeAtPointer() {
	s.dismiss()
	if s.hoverKey != "" {
		s.suppressKey = s.hoverKey
	}
}

func agentSkillTokenKey(tok *agentSkillToken) string {
	if tok == nil {
		return ""
	}
	return strconv.Itoa(tok.start) + ":" + tok.name
}

// agentSkillExtensionID extracts the owning extension/plugin identifier (lowercase)
// when sk comes from an extension scope ("extension:artideck"), a namespaced plugin
// skill ("artideck:artifacts"), or an extension runtime path.
func agentSkillExtensionID(sk agentproto.SkillMeta) string {
	scope := strings.TrimSpace(sk.Scope)
	if strings.HasPrefix(strings.ToLower(scope), "extension:") {
		if id := strings.ToLower(strings.TrimSpace(scope[len("extension:"):])); id != "" {
			return id
		}
	}
	if name := strings.TrimSpace(sk.Name); name != "" {
		if idx := strings.IndexByte(name, ':'); idx > 0 {
			ns := strings.ToLower(strings.TrimSpace(name[:idx]))
			if ns != "" && ns != "agents-skills" {
				return ns
			}
		}
	}
	slashPath := strings.ReplaceAll(strings.TrimSpace(sk.Path), "\\", "/")
	if idx := strings.Index(slashPath, "/extensions/"); idx >= 0 {
		rest := slashPath[idx+len("/extensions/"):]
		if slash := strings.IndexByte(rest, '/'); slash > 0 {
			return strings.ToLower(strings.TrimSpace(rest[:slash]))
		}
	}
	if idx := strings.Index(slashPath, "/claude-plugin-view/"); idx >= 0 {
		rest := slashPath[idx+len("/claude-plugin-view/"):]
		if slash := strings.IndexByte(rest, '/'); slash > 0 {
			seg := rest[:slash]
			if dash := strings.IndexByte(seg, '-'); dash > 0 {
				return strings.ToLower(strings.TrimSpace(seg[:dash]))
			}
			return strings.ToLower(strings.TrimSpace(seg))
		}
	}
	return ""
}

func agentSkillBaseName(sk agentproto.SkillMeta, extID string) string {
	name := strings.TrimSpace(sk.Name)
	if extID != "" && strings.HasPrefix(strings.ToLower(name), extID+":") {
		return strings.TrimSpace(name[len(extID)+1:])
	}
	return name
}

// agentPrimaryExtensionSkill picks the primary entry skill when the user types
// "$<pluginID>" (for example "$artideck"): prefers "using-<pluginID>" when active,
// then "artifacts", then the first enabled skill from that extension.
func agentPrimaryExtensionSkill(extID string, extSkills []agentproto.SkillMeta) (agentproto.SkillMeta, bool) {
	if len(extSkills) == 0 {
		return agentproto.SkillMeta{}, false
	}
	wantUsing := "using-" + extID
	for _, sk := range extSkills {
		base := strings.ToLower(agentSkillBaseName(sk, extID))
		if base == extID || base == wantUsing || (extID == "artideck" && base == "using-ryugi") {
			return sk, true
		}
	}
	for _, sk := range extSkills {
		if strings.EqualFold(agentSkillBaseName(sk, extID), "artifacts") {
			return sk, true
		}
	}
	return extSkills[0], true
}

func agentBuildSkillLookup(skills []agentproto.SkillMeta) map[string]agentproto.SkillMeta {
	byName := make(map[string]agentproto.SkillMeta, len(skills)*2)
	byExt := make(map[string][]agentproto.SkillMeta)
	var extOrder []string
	for _, sk := range skills {
		name := strings.TrimSpace(sk.Name)
		if !sk.Enabled || name == "" {
			continue
		}
		lowerName := strings.ToLower(name)
		if _, exists := byName[lowerName]; !exists {
			byName[lowerName] = sk
		}
		if extID := agentSkillExtensionID(sk); extID != "" {
			base := agentSkillBaseName(sk, extID)
			lowerBase := strings.ToLower(base)
			if lowerBase != "" {
				nsKey := extID + ":" + lowerBase
				if _, exists := byName[nsKey]; !exists {
					byName[nsKey] = sk
				}
				if _, exists := byName[lowerBase]; !exists {
					byName[lowerBase] = sk
				}
			}
			if _, seen := byExt[extID]; !seen {
				extOrder = append(extOrder, extID)
			}
			byExt[extID] = append(byExt[extID], sk)
		}
	}
	for _, extID := range extOrder {
		if _, exists := byName[extID]; exists {
			continue
		}
		if primary, ok := agentPrimaryExtensionSkill(extID, byExt[extID]); ok {
			byName[extID] = primary
		}
	}
	return byName
}

// codexScanSkillTokens finds $name tokens in draft that name an enabled skill
// of the project (including "$<plugin>:<skill>" and "$<plugin>" aliases such as
// "$artideck"). A token starts at the beginning of a word, as the $ trigger that
// adds skill chips does, so email addresses and prices stay plain text.
func agentScanSkillTokens(draft string, skills []agentproto.SkillMeta) []agentSkillToken {
	if len(skills) == 0 || !strings.Contains(draft, "$") {
		return nil
	}
	byName := agentBuildSkillLookup(skills)
	if len(byName) == 0 {
		return nil
	}
	runes := []rune(draft)
	var out []agentSkillToken
	for i := 0; i < len(runes); i++ {
		if runes[i] != '$' {
			continue
		}
		if i > 0 && !unicode.IsSpace(runes[i-1]) {
			continue
		}
		j := i + 1
		for j < len(runes) && agentSkillNameRune(runes[j]) {
			j++
		}
		if j == i+1 {
			continue
		}
		sk, ok := byName[strings.ToLower(string(runes[i+1:j]))]
		if !ok {
			continue
		}
		desc := strings.TrimSpace(sk.Description)
		if desc == "" {
			desc = strings.TrimSpace(sk.ShortDescription)
		}
		out = append(out, agentSkillToken{
			start: i,
			end:   j,
			name:  sk.Name,
			desc:  desc,
			path:  sk.Path,
		})
		i = j - 1
	}
	return out
}

func agentSkillNameRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == ':'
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
		add(prev, tok.start, 400)
		add(tok.start, tok.end, agentSkillTokenWeight)
		prev = tok.end
	}
	add(prev, len(runes), 400)
	layout := ui.ShapeRichText(spans, ui.Font{Size: fontSize}, width)
	_, contentH := layout.Size()
	out := make(map[int][]ui.Rect, len(tokens))
	for _, tok := range tokens {
		out[tok.start] = layout.SelectionRects(ui.TextInputRange{Start: tok.start, End: tok.end})
	}
	return out, contentH
}

func agentHitSkillToken(rects map[int][]ui.Rect, tokens []agentSkillToken, x, y float32) *agentSkillToken {
	for i := range tokens {
		for _, r := range rects[tokens[i].start] {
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

func agentOpenSkillPreview(a *app, blk *UIBlock, proj agentproto.Project, path string) {
	if a == nil || path == "" {
		return
	}
	blockID := ""
	if blk != nil {
		blockID = blk.ID
	}
	a.explorer().OpenFilePreviewFromBlock(blockID, proj.RootPath, kit.FilePreviewTarget{Path: path})
}

// renderCodexComposerSkillPreview styles $skill tokens in the composer, shows a
// card over the token the pointer rests on or clicks, and opens the skill's
// SKILL.md from that card.
func (a *app) renderAgentComposerSkillPreview(c *ui.Context, in, inputBody ui.Element, args agentComposerSkillPreviewArgs) {
	p, blk, pv, proj, hasProj := args.p, args.blk, args.pv, args.proj, args.hasProj
	local := args.local
	if c == nil || blk == nil || pv == nil || local == nil {
		return
	}
	st := &pv.skillCard
	if !hasProj || proj.ID == "" || !strings.Contains(pv.draft, "$") {
		st.dismiss()
		st.hoverKey = ""
		local.skillCardHovered = false
		return
	}
	tokens := agentScanSkillTokens(pv.draft, a.agentEnsureSkillsLoadedForEngine(proj.ID, a.effectivePaneEngine(blk, pv), false))
	if len(tokens) == 0 {
		st.dismiss()
		st.hoverKey = ""
		local.skillCardHovered = false
		return
	}

	ranges := make([]ui.TextRange, 0, len(tokens))
	for _, tok := range tokens {
		ranges = append(ranges, ui.TextRange{Start: tok.start, End: tok.end, Color: p.Accent, Weight: agentSkillTokenWeight})
	}
	in.TextRanges(ranges...)

	if st.open {
		found := false
		for i := range tokens {
			if tokens[i].start == st.start && tokens[i].end == st.end && tokens[i].name == st.name {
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

func (a *app) syncAgentSkillPreviewPointer(c *ui.Context, in, inputBody ui.Element, args agentComposerSkillPreviewArgs, tokens []agentSkillToken) {
	blk, pv, popupOpen, local := args.blk, args.pv, args.popupOpen, args.local
	st := &pv.skillCard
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
	if inBounds.W > 1 && (st.open || pointerOver) {
		var contentH float32
		rects, contentH = agentSkillTokenRects(pv.draft, tokens, a.contentFontSize(), inBounds.W)
		scrolled = contentH > inBounds.H+1
	}
	if st.open && rects != nil && !scrolled {
		bodyBounds := inputBody.Bounds()
		if r, ok := agentUnionRects(rects[st.start]); ok {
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
	if hoverKey != st.hoverKey {
		st.hoverKey = hoverKey
		st.hoverSince = now
		if hoverKey != "" {
			c.After(agentSkillCardDelay)
		}
	}
	if hoverKey == "" {
		st.suppressKey = ""
	}

	switch {
	case st.open && !st.pinned:
		if hoverTok != nil {
			st.setToken(hoverTok)
		} else if local.skillCardHovered {
			st.hideAt = time.Time{}
		} else if st.hideAt.IsZero() {
			st.hideAt = now
			c.After(agentSkillCardCloseDelay)
		} else if now.Sub(st.hideAt) >= agentSkillCardCloseDelay {
			st.dismiss()
		}
	case !st.open && hoverTok != nil && hoverKey != st.suppressKey:
		if now.Sub(st.hoverSince) >= agentSkillCardDelay {
			st.open = true
			st.pinned = false
			st.setToken(hoverTok)
		} else {
			c.After(agentSkillCardDelay - now.Sub(st.hoverSince))
		}
	}

	in.OnClick(func() {
		selStart, selEnd := in.TextSelection()
		if selStart != selEnd {
			return
		}
		var tok *agentSkillToken
		for i := range tokens {
			if selStart >= tokens[i].start && selStart <= tokens[i].end {
				tok = &tokens[i]
				break
			}
		}
		if tok == nil {
			if st.open && st.pinned {
				st.dismiss()
			}
			return
		}
		// The caret the click leaves inside the token would also open the $
		// completion popup; the card is the preview it asks for instead.
		if trig := detectAgentComposerTrigger(pv.draft, selStart, selEnd); trig.kind != "" {
			local.dismiss(trig)
			pv.triggerUI.composerTriggerKind = ""
			pv.triggerUI.composerTriggerIdx = 0
			pv.triggerUI.composerTriggerShown = ""
		}
		key := agentSkillTokenKey(tok)
		if st.open && st.pinned && st.start == tok.start {
			st.dismiss()
			st.suppressKey = key
			return
		}
		st.open = true
		st.pinned = true
		st.setToken(tok)
		st.suppressKey = ""
		st.hideAt = time.Time{}
	})

	if !st.open && !kit.IsPhoneWorkspace(c) {
		local.skillCardHovered = false
		return
	}
	a.renderAgentSkillPreviewCard(c, in, args)
}

func (a *app) renderAgentSkillPreviewCard(c *ui.Context, in ui.Element, args agentComposerSkillPreviewArgs) {
	t, p, tx, blk, pv, proj, local := args.t, args.p, args.tx, args.blk, args.pv, args.proj, args.local
	st := &pv.skillCard

	surf := a.agentSurfaces(t, p)
	bg := surf.PopoverBg
	bg.A = 255
	if kit.IsPhoneWorkspace(c) {
		local.skillCardHovered = false
		sheetOpen := st.open
		kit.PhonePopoverOrSheet(c, in, kit.PhonePopoverSheetOpts{Key: "composer-skill-sheet-" + blk.ID, Open: &sheetOpen, Title: "$" + st.name, SheetBg: bg, BorderCol: surf.PopoverBorder, OnOpenSheet: func() { a.blurFocusedInputs(c) }}, func(_ ui.Element, _ bool) {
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
					kit.ApplyTouchPressScale(c, view, 0.98, a.agentMotionDisabled(c))
					view.Children(func() {
						ui.Text(c, tx.AgentSkillPreviewViewInstructions()).FontSize(14).FontWeight(500).
							TextColor(p.Text).SingleLine()
					})
					view.OnClick(func() {
						a.touchHapticSelection(c)
						agentOpenSkillPreview(a, blk, proj, st.path)
						st.dismiss()
					})
				}
			})
		})
		if st.open && !sheetOpen {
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

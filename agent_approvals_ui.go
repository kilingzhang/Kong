package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
	"math"
	"slices"
	"strings"
	"time"
)

type agentDeckUIState struct {
	anim              agentDeckAnimState
	snap              agentsvc.PendingRequest
	snapQueueLen      int
	uiSnap            agentsvc.PendingRequest
	lastQReqID        string
	lastQIdx          int
	qStepDir          int
	qSwitchAt         time.Time
	qAdvanceAt        time.Time
	qAdvanceReqID     string
	qAdvanceFrom      int
	cmdScroll         *ui.ScrollState
	cmdScrollReqID    string
	fcScroll          *ui.ScrollState
	fcScrollReqID     string
	qScroll           *ui.ScrollState
	qScrollReqID      string
	qFocusIdx         int
	qFocusReqID       string
	otherInputHandle  ui.Handle
	wantFocusOther    bool
	lastGroupBounds   ui.Rect
	primaryBtnBounds  ui.Rect
	burstAt           time.Time
	burstDXFromRight  float32
	burstDYFromBottom float32
}

type agentDeckAnimState struct {
	seenClosed     bool
	openPrimed     bool
	animatingOut   bool
	lastH          float32
	uiSeenClosed   bool
	uiOpenPrimed   bool
	uiAnimatingOut bool
	uiLastH        float32
}

func getAgentDeckUIState(a *app, blockID string, create bool) *agentDeckUIState {
	if a == nil {
		return nil
	}
	if a.agent.approvalDecks == nil {
		if !create {
			return nil
		}
		a.agent.approvalDecks = make(map[string]*agentDeckUIState)
	}
	st := a.agent.approvalDecks[blockID]
	if st == nil && create {
		if a.layout != nil {
			for existingID := range a.agent.approvalDecks {
				if a.layout.Blocks[existingID] == nil {
					delete(a.agent.approvalDecks, existingID)
				}
			}
		}
		st = &agentDeckUIState{
			qFocusIdx: -1,
		}
		a.agent.approvalDecks[blockID] = st
	}
	return st
}

// codexQuestionMultiSelect tells whether a question accepts more than one
// option. The app-server schema has no such flag yet; the card lets the user
// opt in, stored as an explicit override here.
func agentQuestionMultiSelect(pv *agentPaneView, q agentsvc.PendingQuestion) bool {
	if pv != nil && pv.reqDeck.reqMultiSelect != nil {
		if v, ok := pv.reqDeck.reqMultiSelect[q.ID]; ok {
			return v
		}
	}
	return q.IsMultiSelect
}

// scheduleCodexQuestionAdvance moves a single-select card on 200ms after a
// choice, keeping the selected answer. Multi-select and the last question
// wait for Continue or Submit. Reduce Motion advances at once, with no timer.
func (st *agentDeckUIState) scheduleAgentQuestionAdvance(c *ui.Context, pv *agentPaneView, req agentsvc.PendingRequest, qIdx int, disableMotion bool) {
	if st == nil || pv == nil || qIdx < 0 || qIdx >= len(req.Questions)-1 {
		return
	}
	if agentQuestionMultiSelect(pv, req.Questions[qIdx]) {
		return
	}
	if disableMotion || c.Instant() {
		pv.reqDeck.reqQuestionIdx = qIdx + 1
		st.wantFocusOther = false
		st.qAdvanceAt = time.Time{}
		return
	}
	st.qAdvanceReqID = req.ID
	st.qAdvanceFrom = qIdx
	st.qAdvanceAt = c.Now().Add(200 * time.Millisecond)
	c.After(200 * time.Millisecond)
}

func (st *agentDeckUIState) cancelAgentQuestionAdvance() {
	if st != nil {
		st.qAdvanceAt = time.Time{}
	}
}

func (st *agentDeckUIState) triggerBurst(c *ui.Context, disableMotion bool) {
	if st == nil || disableMotion {
		if st != nil {
			st.burstAt = time.Time{}
		}
		return
	}
	st.burstAt = c.Now()
	st.burstDXFromRight = 44
	st.burstDYFromBottom = 132
	br := st.primaryBtnBounds
	gr := st.lastGroupBounds
	if br.W > 0 && gr.W > 0 {
		st.burstDXFromRight = (gr.X + gr.W) - (br.X + br.W*0.5)
		st.burstDYFromBottom = (gr.Y + gr.H) - (br.Y + br.H*0.5)
	}
}

func (a *app) drawAgentApprovalSparkBurst(
	c *ui.Context, t *ui.Theme, p uiPalette, blockID string, group ui.Element, disableMotion bool,
) {
	st := getAgentDeckUIState(a, blockID, false)
	if st == nil || st.burstAt.IsZero() {
		return
	}
	if disableMotion {
		st.burstAt = time.Time{}
		return
	}
	raw := c.Now().Sub(st.burstAt).Seconds() / 0.32
	if raw < 0 || raw >= 1 {
		st.burstAt = time.Time{}
		return
	}
	primary, _, tertiary := pixelAccents(t.Dark, p)
	shakeAmp := float32(1.0)
	if a.isOverdriveMotion(c) {
		shakeAmp = 1.55
	}
	if dx, dy, active := hd2dMicroShakeOffset(c.Now(), st.burstAt, shakeAmp, disableMotion); active {
		group.Translate(dx, dy)
	}
	dxFromRight := st.burstDXFromRight
	dyFromBottom := st.burstDYFromBottom
	scale := max(float32(0.9), a.hd2dEnergyScale(c)*0.88)
	c.AnimationFrame()
	group.DrawOver(func(pt *ui.Painter, r ui.Rect) {
		if raw < 0.75 {
			beamProg := float32(raw / 0.75)
			sx := r.X + beamProg*r.W
			sweepAlpha := float32(math.Sin(float64(beamProg)*math.Pi)) * mapBoolFloat(t.Dark, 0.85, 0.65)
			drawHD2DGlow(pt, sx, r.Y+2, 22, tertiary.Mix(primary, 0.30), sweepAlpha*0.55)
			barStart := max(r.X, sx-12)
			barEnd := min(r.X+r.W, sx+12)
			if barEnd > barStart {
				pt.Fill(ui.Rect{X: barStart, Y: r.Y + 1, W: barEnd - barStart, H: 2},
					tertiary.Mix(ui.Hex("#ffffff"), 0.45).Alpha(sweepAlpha), 0)
			}
		}
		ox := r.X + r.W - dxFromRight
		oy := r.Y + r.H - dyFromBottom
		drawHD2DShockwaveBurst(pt, ox, oy, float32(raw), scale, t.Dark, p)
	})
}

func (st *agentDeckUIState) scrollForCommand(reqID string) *ui.ScrollState {
	if st.cmdScroll == nil || st.cmdScrollReqID != reqID {
		st.cmdScroll = &ui.ScrollState{}
		st.cmdScrollReqID = reqID
	}
	return st.cmdScroll
}

func (st *agentDeckUIState) scrollForChanges(reqID string) *ui.ScrollState {
	if st.fcScroll == nil || st.fcScrollReqID != reqID {
		st.fcScroll = &ui.ScrollState{}
		st.fcScrollReqID = reqID
	}
	return st.fcScroll
}

func (st *agentDeckUIState) scrollForQuestions(reqID string) *ui.ScrollState {
	if st.qScroll == nil || st.qScrollReqID != reqID {
		st.qScroll = &ui.ScrollState{}
		st.qScrollReqID = reqID
	}
	return st.qScroll
}

func (a *app) agentIsBlockFocused(blockID string) bool {
	if a == nil || blockID == "" {
		return false
	}
	wl := a.ensureLayout()
	if wl == nil {
		return false
	}
	for _, w := range wl.Windows {
		if w != nil && w.FocusedBlockID == blockID {
			return true
		}
	}
	return false
}

func agentPixelBracketSurface(el ui.Element, dark bool, p uiPalette, tones agentTones, hovered bool) ui.Element {
	bg := p.Canvas.Mix(p.Text, 0.022)
	if dark {
		bg = ui.RGB(255, 255, 255).Alpha(0.038)
	}
	if hovered {
		if dark {
			bg = ui.RGB(255, 255, 255).Alpha(0.062)
		} else {
			bg = p.Canvas.Mix(p.Text, 0.038)
		}
	}
	bracketCol := tones.Tertiary.Alpha(0.56)
	if hovered {
		bracketCol = p.Accent.Alpha(0.82)
	}
	el.Radius(6).Background(bg)
	el.DrawOver(func(pt *ui.Painter, r ui.Rect) {
		drawPixelCornerBrackets(pt, r, 5, 1.5, bracketCol)
	})
	return el
}

func agentTrayFieldSurface(el ui.Element, dark bool, p uiPalette, tones agentTones, hovered, pressed bool) {
	if pressed {
		el.Background(p.Pressed).Border(0.5, tones.CardBorder)
		return
	}
	if dark {
		bg := ui.RGB(255, 255, 255).Alpha(0.062)
		if hovered {
			bg = ui.RGB(255, 255, 255).Alpha(0.098)
		}
		el.Background(bg).Border(0.5, ui.RGB(255, 255, 255).Alpha(0.12))
		return
	}
	bg := ui.RGB(255, 255, 255).Alpha(0.76)
	if hovered {
		bg = ui.RGB(255, 255, 255).Alpha(0.95)
	}
	el.Background(bg).Border(0.5, tones.CardBorder)
}

func agentRenderKeycap(c *ui.Context, dark bool, p uiPalette, tones agentTones, glyph string, onPrimary bool) {
	if usesTouchControls(c) {
		return
	}
	capBox := ui.Box(c).Height(16).Padding(0, 4.5).Radius(4).Center().Shrink(0)
	if onPrimary {
		ink := p.AccentOnSolid.Alpha(0.94)
		capBox.Width(18).Padding(0, 0).Background(p.AccentOnSolid.Alpha(0.22)).DrawOver(func(pt *ui.Painter, r ui.Rect) {
			// Crisp integer-aligned vector return glyph (down stem + left arrow + chevron).
			ox := float32(math.Round(float64(r.X + (r.W-9)*0.5)))
			oy := float32(math.Round(float64(r.Y + (r.H-8)*0.5)))
			pt.Fill(ui.Rect{X: ox + 7, Y: oy + 1, W: 1.5, H: 4.5}, ink, 0)
			pt.Fill(ui.Rect{X: ox + 2, Y: oy + 4.5, W: 6.5, H: 1.5}, ink, 0)
			pt.Fill(ui.Rect{X: ox + 2.5, Y: oy + 3, W: 1.5, H: 1.5}, ink, 0)
			pt.Fill(ui.Rect{X: ox + 2.5, Y: oy + 6, W: 1.5, H: 1.5}, ink, 0)
			pt.Fill(ui.Rect{X: ox + 1, Y: oy + 4.5, W: 1.5, H: 1.5}, ink, 0)
		})
		return
	}
	bg := p.Text.Alpha(0.055)
	if dark {
		bg = ui.RGB(255, 255, 255).Alpha(0.085)
	}
	capBox.Background(bg).Border(0.5, tones.CardBorder.Alpha(0.65)).Children(func() {
		ui.Text(c, glyph).Font(agentCardMonoFont).FontSize(9.5).FontWeight(500).
			TextColor(tones.Secondary).SingleLine()
	})
}

type agentReqRenderCtx struct {
	Theme         *ui.Theme
	Palette       uiPalette
	Tones         agentTones
	Surface       agentSurfaceSpec
	Tx            locales.Messages
	Block         *UIBlock
	Pane          *agentPaneView
	Deck          *agentDeckUIState
	Req           agentsvc.PendingRequest
	SessionID     string
	Submitting    bool
	DisableMotion bool
}

func (rc agentReqRenderCtx) dark() bool {
	return rc.Theme != nil && rc.Theme.Dark
}

type agentApproveDeclineOpts struct {
	Prefix         string
	SessionID      string
	ReqID          string
	AllowSession   bool
	SessionWarning string
	RuleAction     string
}

type agentReqButtonOpts struct {
	Palette       uiPalette
	Tones         agentTones
	Surface       agentSurfaceSpec
	Key           string
	Label         string
	Primary       bool
	Danger        bool
	Disabled      bool
	DisableMotion bool
	OnClick       func()
}

func agentReqActionButton(c *ui.Context, o agentReqButtonOpts) ui.Element {
	p, tones, key, label, primary, danger, disabled, disableMotion, onClick :=
		o.Palette, o.Tones, o.Key, o.Label, o.Primary, o.Danger, o.Disabled, o.DisableMotion, o.OnClick
	dark := c.Theme().Dark
	touch := usesTouchControls(c)
	hPad := float32(10)
	if primary {
		hPad = 11
	} else if danger {
		hPad = 7
	}
	btnH := float32(26)
	rad := float32(7)
	if touch {
		btnH = 40
		rad = 9
		hPad += 4
	}
	btn := ui.ButtonBase(c.Key(key)).Height(btnH).Padding(0, hPad).Radius(rad).
		Gap(5).Center().Shrink(0).Label(label).Disabled(disabled)
	switch {
	case disabled:
		if primary {
			btn.Background(p.Accent.Alpha(0.45))
		} else if !danger {
			disFill := p.Text.Alpha(0.03)
			if dark {
				disFill = ui.RGB(255, 255, 255).Alpha(0.038)
			}
			btn.Background(disFill).Border(0.5, tones.CardBorder.Alpha(0.58))
		}
	case primary:
		btn.InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.28))
		if btn.Pressed() {
			btn.Background(p.Accent.Alpha(0.84))
		} else if touchHover(c, btn) {
			btn.Background(p.Accent.Alpha(0.92))
		} else {
			btn.Background(p.Accent)
		}
	case danger:
		if btn.Pressed() {
			btn.Background(p.DangerContainer)
		} else if touchHover(c, btn) {
			btn.Background(p.DangerContainer.Alpha(0.68))
		}
	default:
		agentTrayFieldSurface(btn, dark, p, tones, touchHover(c, btn), btn.Pressed())
	}
	if !disabled {
		if touch {
			applyTouchPressScale(c, btn, 0.95, disableMotion)
		} else if btn.Pressed() && !disableMotion {
			btn.Scale(0.96, 0.96)
		}
	}
	btn.OnClick(func() {
		if !disabled && onClick != nil {
			switch {
			case primary:
				playTouchHapticSuccess(c)
			case danger:
				playTouchHapticWarning(c)
			default:
				playTouchHapticSelection(c)
			}
			onClick()
		}
	})
	return btn
}

func agentReqGhostButton(c *ui.Context, o agentReqButtonOpts) ui.Element {
	p, surf, key, label, disabled, disableMotion, onClick :=
		o.Palette, o.Surface, o.Key, o.Label, o.Disabled, o.DisableMotion, o.OnClick
	touch := usesTouchControls(c)
	btnH := float32(26)
	hPad := float32(7)
	rad := float32(7)
	if touch {
		btnH = 40
		hPad = 12
		rad = 9
	}
	btn := ui.ButtonBase(c.Key(key)).Height(btnH).Padding(0, hPad).Radius(rad).
		Gap(5).Center().Shrink(0).Label(label).Disabled(disabled)
	if !disabled {
		if btn.Pressed() {
			btn.Background(p.Pressed)
		} else if touchHover(c, btn) {
			btn.Background(surf.RowHover)
		}
		if touch {
			applyTouchPressScale(c, btn, 0.95, disableMotion)
		} else if btn.Pressed() && !disableMotion {
			btn.Scale(0.96, 0.96)
		}
	}
	btn.OnClick(func() {
		if !disabled && onClick != nil {
			playTouchHapticLight(c)
			onClick()
		}
	})
	return btn
}

func agentReqPillBadge(c *ui.Context, bg, border, fg ui.Color, label string, tnum bool) {
	box := ui.Box(c).Padding(2, 7).Radius(5).Background(bg).Shrink(0)
	if border.A > 0 {
		box.Border(0.5, border)
	}
	box.Children(func() {
		txt := ui.Text(c, label).FontSize(10.5).FontWeight(500).TextColor(fg).SingleLine()
		if tnum {
			txt.FontFeatures("tnum")
		}
	})
}

func buildAgentUserInputAnswers(req agentsvc.PendingRequest, pv *agentPaneView) map[string][]string {
	answers := make(map[string][]string, len(req.Questions))
	if pv == nil {
		for _, q := range req.Questions {
			if !q.Optional {
				answers[q.ID] = []string{}
			}
		}
		return answers
	}
	for _, q := range req.Questions {
		useCustom := (pv.reqDeck.reqOtherSelected != nil && pv.reqDeck.reqOtherSelected[q.ID]) || len(q.Options) == 0
		var picked []string
		if pv.reqDeck.reqDraftAnswers != nil && len(pv.reqDeck.reqDraftAnswers[q.ID]) > 0 {
			picked = append([]string(nil), pv.reqDeck.reqDraftAnswers[q.ID]...)
		}
		if useCustom {
			raw := ""
			if pv.reqDeck.reqOtherText != nil {
				raw = pv.reqDeck.reqOtherText[q.ID]
			}
			if !q.IsSecret {
				raw = strings.TrimSpace(raw)
			}
			if raw != "" {
				if agentQuestionMultiSelect(pv, q) && len(picked) > 0 {
					answers[q.ID] = append(picked, raw)
				} else {
					answers[q.ID] = []string{raw}
				}
			} else if len(picked) > 0 {
				answers[q.ID] = picked
			} else if !q.Optional {
				answers[q.ID] = []string{}
			}
			continue
		}
		if len(picked) > 0 {
			answers[q.ID] = picked
		} else if !q.Optional {
			answers[q.ID] = []string{}
		}
	}
	return answers
}

// resolveCodexPendingRequestItemFallback populates missing v2 approval metadata
// (such as fileChange Changes and commandExecution Command/Cwd) from the matching
// turn item in sv when the server's requestApproval params omit them.
func resolveAgentPendingRequestItemFallback(sv *agentSessionView, req agentsvc.PendingRequest) agentsvc.PendingRequest {
	if sv == nil || req.ItemID == "" {
		return req
	}
	it := sv.itemByID[req.ItemID]
	if it == nil {
		for i := len(sv.items) - 1; i >= 0; i-- {
			if sv.items[i] != nil && sv.items[i].ID == req.ItemID {
				it = sv.items[i]
				break
			}
		}
	}
	if it == nil {
		return req
	}
	switch req.Kind {
	case agentsvc.PendingRequestFileChange:
		if len(req.Changes) == 0 && len(it.Changes) > 0 {
			req.Changes = append([]agentsvc.FileChangeSummary(nil), it.Changes...)
		} else if len(req.Changes) > 0 && len(it.Changes) > 0 {
			needMerge := false
			for _, ch := range req.Changes {
				if ch.Diff == "" {
					needMerge = true
					break
				}
			}
			if needMerge {
				merged := append([]agentsvc.FileChangeSummary(nil), req.Changes...)
				for i := range merged {
					if merged[i].Diff != "" {
						continue
					}
					var src *agentsvc.FileChangeSummary
					if i < len(it.Changes) && it.Changes[i].Path == merged[i].Path {
						src = &it.Changes[i]
					} else {
						for j := range it.Changes {
							if it.Changes[j].Path == merged[i].Path && merged[i].Path != "" {
								src = &it.Changes[j]
								break
							}
						}
					}
					if src != nil {
						if merged[i].Kind == "" {
							merged[i].Kind = src.Kind
						}
						if merged[i].MovePath == "" {
							merged[i].MovePath = src.MovePath
						}
						merged[i].Diff = src.Diff
						if merged[i].Additions == 0 && merged[i].Deletions == 0 {
							merged[i].Additions = src.Additions
							merged[i].Deletions = src.Deletions
						}
					}
				}
				req.Changes = merged
			}
		}
	case agentsvc.PendingRequestCommandExecution:
		if strings.TrimSpace(req.Command) == "" && strings.TrimSpace(it.Command) != "" {
			req.Command = it.Command
		}
		if strings.TrimSpace(req.Cwd) == "" && strings.TrimSpace(it.Cwd) != "" {
			req.Cwd = it.Cwd
		}
	}
	return req
}

// renderCodexPendingRequestDeck renders the interactive approval, user-input,
// or MCP elicitation deck directly above the session composer card.
func (a *app) renderAgentPendingRequestDeck(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones,
	tx locales.Messages, blk *UIBlock, pv *agentPaneView, sv *agentSessionView,
) {
	if a == nil || blk == nil || pv == nil {
		return
	}
	disableMotion := a.agentMotionDisabled(c) || c.Instant()
	hasPending := sv != nil && len(sv.pendingRequests) > 0
	userInputDocked := false
	if hasPending {
		topReq := resolveAgentPendingRequestItemFallback(sv, sv.pendingRequests[0])
		if topReq.Kind == agentsvc.PendingRequestUserInput && len(topReq.Questions) > 0 {
			// User-input requests render in their own docked card above the composer;
			// keep the inner composer deck collapsed without wiping draft answers.
			userInputDocked = true
			hasPending = false
		}
	}

	if !hasPending {
		if pv.reqDeck.reqActiveID != "" && !userInputDocked {
			pv.clearRequestDraft()
		}
		st := getAgentDeckUIState(a, blk.ID, true)
		if disableMotion || st.snap.ID == "" {
			st.anim.seenClosed = true
			st.snap = agentsvc.PendingRequest{}
			st.anim.animatingOut = false
			st.anim.openPrimed = false
			st.anim.lastH = 0
			st.lastGroupBounds = ui.Rect{}
			st.primaryBtnBounds = ui.Rect{}
			return
		}
		st.anim.animatingOut = true
		deck := ui.Column(c.Key("composer-deck-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
		prog := a.agentProgress(deck, "req-deck-"+blk.ID, false, c)
		var inner ui.Element
		deck.Children(func() {
			inner = ui.Column(c.Key("composer-deck-inner-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
			inner.Children(func() {
				a.renderAgentPendingRequestCard(c, agentReqRenderCtx{
					Theme: t, Palette: p, Tones: tones, Tx: tx,
					Block: blk, Pane: pv, Deck: st, Req: st.snap,
					DisableMotion: true,
				}, st.snapQueueLen, true)
			})
		})
		targetH := inner.LayoutBounds().H
		if targetH <= 0 {
			targetH = st.anim.lastH
		}
		if prog <= 0.005 {
			deck.ClipY().Height(0).Opacity(0).IgnoreInput(true)
			st.anim.seenClosed = true
			st.snap = agentsvc.PendingRequest{}
			st.anim.animatingOut = false
			st.anim.openPrimed = false
			st.anim.lastH = 0
			st.lastGroupBounds = ui.Rect{}
			st.primaryBtnBounds = ui.Rect{}
			c.Invalidate()
			return
		}
		deck.ClipY().Height(max(0, prog) * targetH).Opacity(max(0, min(1, prog))).IgnoreInput(true)
		return
	}

	topReq := resolveAgentPendingRequestItemFallback(sv, sv.pendingRequests[0])
	queueLen := len(sv.pendingRequests)
	if pv.reqDeck.reqActiveID != topReq.ID {
		pv.clearRequestDraft()
		pv.reqDeck.reqActiveID = topReq.ID
		pv.reqDeck.reqSubmitting = a.agent.reqInFlight != nil && a.agent.reqInFlight[topReq.ID]
		seedAgentMcpFormDefaults(topReq, pv)
	}
	if topReq.Kind == agentsvc.PendingRequestUserInput && len(topReq.Questions) > 0 {
		if pv.reqDeck.reqQuestionIdx < 0 {
			pv.reqDeck.reqQuestionIdx = 0
		} else if pv.reqDeck.reqQuestionIdx >= len(topReq.Questions) {
			pv.reqDeck.reqQuestionIdx = len(topReq.Questions) - 1
		}
	}

	st := getAgentDeckUIState(a, blk.ID, true)
	st.anim.animatingOut = false
	st.snap = cloneAgentPendingRequest(topReq)
	st.snapQueueLen = queueLen

	deck := ui.Column(c.Key("composer-deck-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
	var prog float32
	if disableMotion {
		st.anim.openPrimed = true
		prog = deck.Jump("req-deck-"+blk.ID, 1)
	} else if st.anim.seenClosed && !st.anim.openPrimed {
		st.anim.openPrimed = true
		deck.Jump("req-deck-"+blk.ID, 0)
		prog = 0
		c.Invalidate()
	} else {
		st.anim.openPrimed = true
		prog = a.agentProgress(deck, "req-deck-"+blk.ID, true, c)
	}

	var inner ui.Element
	deck.Children(func() {
		inner = ui.Column(c.Key("composer-deck-inner-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
		inner.Children(func() {
			a.renderAgentPendingRequestCard(c, agentReqRenderCtx{
				Theme: t, Palette: p, Tones: tones, Tx: tx,
				Block: blk, Pane: pv, Deck: st, Req: topReq,
				DisableMotion: disableMotion,
			}, queueLen, false)
		})
	})

	if ih := inner.LayoutBounds().H; ih > 0 {
		st.anim.lastH = ih
	}
	if !disableMotion && prog < 0.999 {
		targetH := inner.LayoutBounds().H
		if targetH <= 0 {
			targetH = st.anim.lastH
		}
		deck.ClipY().Height(max(0, prog) * targetH).Opacity(max(0, min(1, prog)))
	}

	a.bindAgentPendingRequestShortcuts(c, blk, pv, st, topReq, deck, !hasPending)
}

func (a *app) bindAgentPendingRequestShortcuts(
	c *ui.Context, blk *UIBlock, pv *agentPaneView, st *agentDeckUIState,
	req agentsvc.PendingRequest, deck ui.Element, closing bool,
) {
	if closing || !a.agentIsBlockFocused(blk.ID) {
		return
	}
	submitting := pv.reqDeck.reqSubmitting || (a.agent.reqInFlight != nil && a.agent.reqInFlight[req.ID])
	if submitting {
		return
	}
	if a.agent.paletteNav.paletteOpen || pv.pickerUI.modelPickerOpen || pv.reqDeck.contextPopoverOpen || pv.reqDeck.creationPopoverOpen || pv.wsGitA.workspacePopoverOpen {
		return
	}
	if pv.triggerUI.composerTriggerKind != "" || strings.TrimSpace(pv.draft) != "" {
		return
	}

	tx := a.tx(c)
	disableMotion := a.agentMotionDisabled(c) || c.Instant()
	sessionID := firstNonEmpty(req.SessionID, blk.SessionID)
	primaryAction := func() {
		switch req.Kind {
		case agentsvc.PendingRequestCommandExecution:
			st.triggerBurst(c, disableMotion)
			a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
				Action:             "accept",
				HandlerAttribution: "user",
			})
		case agentsvc.PendingRequestFileChange:
			st.triggerBurst(c, disableMotion)
			a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
				Action:             "accept",
				HandlerAttribution: "user",
			})
		case agentsvc.PendingRequestPermissions:
			scope := "turn"
			if pv.reqDeck.reqScopeSession {
				scope = "session"
			}
			st.triggerBurst(c, disableMotion)
			a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
				Action:             "accept",
				GrantScope:         scope,
				HandlerAttribution: "user",
			})
		case agentsvc.PendingRequestUserInput:
			st.cancelAgentQuestionAdvance()
			if len(req.Questions) > 0 {
				qIdx := max(0, min(pv.reqDeck.reqQuestionIdx, len(req.Questions)-1))
				q := req.Questions[qIdx]
				canAnswer := len(pv.reqDeck.reqDraftAnswers[q.ID]) > 0 ||
					(pv.reqDeck.reqOtherSelected[q.ID] && strings.TrimSpace(pv.reqDeck.reqOtherText[q.ID]) != "")
				if !canAnswer {
					return
				}
			}
			if len(req.Questions) > 1 && pv.reqDeck.reqQuestionIdx < len(req.Questions)-1 {
				pv.reqDeck.reqQuestionIdx++
				return
			}
			answers := buildAgentUserInputAnswers(req, pv)
			if sv := a.agent.sessions[blk.SessionID]; sv != nil {
				agentRecordAnsweredUserInput(sv, req, answers, c.Now())
			}
			st.triggerBurst(c, disableMotion)
			a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
				Action:             "accept",
				Answers:            answers,
				HandlerAttribution: "user",
			})
		case agentsvc.PendingRequestMcpElicitation:
			if len(req.ElicitationFields) > 0 {
				if !isAgentMcpFormValid(tx, req, pv) {
					return
				}
				st.triggerBurst(c, disableMotion)
				a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
					Action:             "accept",
					Answers:            buildAgentMcpFormAnswers(req, pv),
					HandlerAttribution: "user",
				})
				return
			}
			st.triggerBurst(c, disableMotion)
			a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
				Action:             "accept",
				HandlerAttribution: "user",
			})
		case agentsvc.PendingRequestDynamicToolCall:
			st.triggerBurst(c, disableMotion)
			a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
				Action:             "accept",
				Answers:            buildAgentDynamicToolAnswers(pv),
				HandlerAttribution: "user",
			})
		}
	}
	declineAction := func() {
		act := "decline"
		if req.Kind == agentsvc.PendingRequestUserInput {
			act = "cancel"
		}
		a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
			Action:             act,
			HandlerAttribution: "user",
		})
	}

	// Deck-focused Esc declines/cancels without fighting M1 Esc Turn-Stop in composer-in.
	deck.OnShortcut(0, ui.KeyEscape, declineAction)

	// Cmd/Ctrl+Enter confirms the primary action cleanly even while empty composer or custom input has focus.
	c.OnWindowShortcut(ui.Cmd, ui.KeyEnter, primaryAction)

	if c.FocusTakesText() {
		return
	}

	c.OnWindowShortcut(0, ui.KeyEnter, primaryAction)

	if req.Kind != agentsvc.PendingRequestUserInput || len(req.Questions) == 0 {
		return
	}
	q := req.Questions[pv.reqDeck.reqQuestionIdx]
	multi := agentQuestionMultiSelect(pv, q)
	selectOption := func(idx int) {
		if idx < 0 {
			return
		}
		if pv.reqDeck.reqOtherSelected == nil {
			pv.reqDeck.reqOtherSelected = make(map[string]bool)
		}
		if pv.reqDeck.reqDraftAnswers == nil {
			pv.reqDeck.reqDraftAnswers = make(map[string][]string)
		}
		if idx < len(q.Options) {
			label := q.Options[idx].Label
			if multi {
				if pv.reqDeck.reqMultiSelect == nil {
					pv.reqDeck.reqMultiSelect = make(map[string]bool)
				}
				pv.reqDeck.reqMultiSelect[q.ID] = true
				cur := append([]string(nil), pv.reqDeck.reqDraftAnswers[q.ID]...)
				if slices.Contains(cur, label) {
					cur = slices.DeleteFunc(cur, func(v string) bool { return v == label })
				} else {
					cur = append(cur, label)
				}
				pv.reqDeck.reqDraftAnswers[q.ID] = cur
			} else {
				pv.reqDeck.reqOtherSelected[q.ID] = false
				pv.reqDeck.reqDraftAnswers[q.ID] = []string{label}
				st.scheduleAgentQuestionAdvance(c, pv, req, pv.reqDeck.reqQuestionIdx, a.agentMotionDisabled(c))
			}
			st.qFocusReqID = req.ID
			st.qFocusIdx = idx
			return
		}
		if idx == len(q.Options) && q.IsOther {
			pv.reqDeck.reqOtherSelected[q.ID] = true
			if !multi {
				pv.reqDeck.reqDraftAnswers[q.ID] = nil
			}
			st.qFocusReqID = req.ID
			st.qFocusIdx = idx
			st.wantFocusOther = true
		}
	}

	totalChoices := len(q.Options)
	if q.IsOther {
		totalChoices++
	}
	focusOption := func(idx int) {
		if idx < 0 || idx >= totalChoices {
			return
		}
		st.qFocusReqID = req.ID
		st.qFocusIdx = idx
	}
	maxDigits := min(9, totalChoices)
	for i := 0; i < maxDigits; i++ {
		idx := i
		c.OnWindowShortcut(0, ui.Key1+ui.Key(idx), func() {
			selectOption(idx)
		})
	}
	if totalChoices > 0 {
		c.OnWindowShortcut(0, ui.KeyDown, func() {
			if multi {
				cur := st.qFocusIdx
				if st.qFocusReqID != req.ID {
					cur = -1
				}
				focusOption(cur + 1)
				return
			}
			cur := agentQuestionSelectedIndex(pv, q)
			if cur < 0 {
				selectOption(0)
			} else if cur+1 < totalChoices {
				selectOption(cur + 1)
			}
		})
		c.OnWindowShortcut(0, ui.KeyUp, func() {
			if multi {
				cur := st.qFocusIdx
				if st.qFocusReqID != req.ID || cur <= 0 {
					cur = 1
				}
				focusOption(cur - 1)
				return
			}
			cur := agentQuestionSelectedIndex(pv, q)
			if cur <= 0 {
				selectOption(0)
			} else {
				selectOption(cur - 1)
			}
		})
	}
	if len(req.Questions) > 1 {
		c.OnWindowShortcut(0, ui.KeyLeft, func() {
			st.cancelAgentQuestionAdvance()
			if pv.reqDeck.reqQuestionIdx > 0 {
				pv.reqDeck.reqQuestionIdx--
			}
		})
		c.OnWindowShortcut(0, ui.KeyRight, func() {
			st.cancelAgentQuestionAdvance()
			if pv.reqDeck.reqQuestionIdx < len(req.Questions)-1 {
				pv.reqDeck.reqQuestionIdx++
			}
		})
	}
}

func agentQuestionSelectedIndex(pv *agentPaneView, q agentsvc.PendingQuestion) int {
	if pv == nil {
		return -1
	}
	if pv.reqDeck.reqOtherSelected != nil && pv.reqDeck.reqOtherSelected[q.ID] {
		if q.IsOther {
			return len(q.Options)
		}
		return -1
	}
	if pv.reqDeck.reqDraftAnswers != nil {
		ans := pv.reqDeck.reqDraftAnswers[q.ID]
		if len(ans) > 0 {
			for i, opt := range q.Options {
				if opt.Label == ans[0] {
					return i
				}
			}
		}
	}
	return -1
}

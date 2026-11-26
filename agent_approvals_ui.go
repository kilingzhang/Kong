package main

import (
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/locales"
)

type agentDeckStateKey struct {
	app     *app
	blockID string
}

type agentDeckUIState struct {
	seenClosed        bool
	openPrimed        bool
	animatingOut      bool
	lastH             float32
	snap              agentsvc.PendingRequest
	snapQueueLen      int
	uiSeenClosed      bool
	uiOpenPrimed      bool
	uiAnimatingOut    bool
	uiLastH           float32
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

var (
	agentDeckStateMu sync.Mutex
	//archlint:allow ARCH-GLOBAL-MAP per-block UI deck state swept when blocks leave workspaceLayout
	agentDeckStates = make(map[agentDeckStateKey]*agentDeckUIState)
)

func getAgentDeckUIState(a *app, blockID string, create bool) *agentDeckUIState {
	agentDeckStateMu.Lock()
	defer agentDeckStateMu.Unlock()
	k := agentDeckStateKey{app: a, blockID: blockID}
	st := agentDeckStates[k]
	if st == nil && create {
		for existing := range agentDeckStates {
			if existing.app != nil && existing.app.layout != nil && existing.app.layout.Blocks[existing.blockID] == nil {
				delete(agentDeckStates, existing)
			}
		}
		st = &agentDeckUIState{
			qFocusIdx: -1,
		}
		agentDeckStates[k] = st
	}
	return st
}

// codexQuestionMultiSelect tells whether a question accepts more than one
// option. The app-server schema has no such flag yet; the card lets the user
// opt in, stored as an explicit override here.
func agentQuestionMultiSelect(pv *agentPaneView, q agentsvc.PendingQuestion) bool {
	if pv != nil && pv.reqMultiSelect != nil {
		if v, ok := pv.reqMultiSelect[q.ID]; ok {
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
		pv.reqQuestionIdx = qIdx + 1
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

func agentReqActionButton(
	c *ui.Context, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	key, label string, primary, danger, disabled, disableMotion bool,
	onClick func(),
) ui.Element {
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

func agentReqGhostButton(
	c *ui.Context, p uiPalette, surf agentSurfaceSpec,
	key, label string, disabled, disableMotion bool,
	onClick func(),
) ui.Element {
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
			answers[q.ID] = []string{}
		}
		return answers
	}
	for _, q := range req.Questions {
		useCustom := (pv.reqOtherSelected != nil && pv.reqOtherSelected[q.ID]) || len(q.Options) == 0
		var picked []string
		if pv.reqDraftAnswers != nil && len(pv.reqDraftAnswers[q.ID]) > 0 {
			picked = append([]string(nil), pv.reqDraftAnswers[q.ID]...)
		}
		if useCustom {
			raw := ""
			if pv.reqOtherText != nil {
				raw = pv.reqOtherText[q.ID]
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
			} else {
				answers[q.ID] = []string{}
			}
			continue
		}
		if len(picked) > 0 {
			answers[q.ID] = picked
		} else {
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
		if pv.reqActiveID != "" && !userInputDocked {
			pv.clearRequestDraft()
		}
		st := getAgentDeckUIState(a, blk.ID, true)
		if disableMotion || st.snap.ID == "" {
			st.seenClosed = true
			st.snap = agentsvc.PendingRequest{}
			st.animatingOut = false
			st.openPrimed = false
			st.lastH = 0
			st.lastGroupBounds = ui.Rect{}
			st.primaryBtnBounds = ui.Rect{}
			return
		}
		st.animatingOut = true
		deck := ui.Column(c.Key("composer-deck-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
		prog := a.agentProgress(deck, "req-deck-"+blk.ID, false, c)
		var inner ui.Element
		deck.Children(func() {
			inner = ui.Column(c.Key("composer-deck-inner-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
			inner.Children(func() {
				a.renderAgentPendingRequestCard(c, t, p, tones, tx, blk, pv, st, st.snap, st.snapQueueLen, true, true)
			})
		})
		targetH := inner.LayoutBounds().H
		if targetH <= 0 {
			targetH = st.lastH
		}
		if prog <= 0.005 {
			deck.ClipY().Height(0).Opacity(0).IgnoreInput(true)
			st.seenClosed = true
			st.snap = agentsvc.PendingRequest{}
			st.animatingOut = false
			st.openPrimed = false
			st.lastH = 0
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
	if pv.reqActiveID != topReq.ID {
		pv.clearRequestDraft()
		pv.reqActiveID = topReq.ID
		pv.reqSubmitting = a.agent.reqInFlight != nil && a.agent.reqInFlight[topReq.ID]
		seedAgentMcpFormDefaults(topReq, pv)
	}
	if topReq.Kind == agentsvc.PendingRequestUserInput && len(topReq.Questions) > 0 {
		if pv.reqQuestionIdx < 0 {
			pv.reqQuestionIdx = 0
		} else if pv.reqQuestionIdx >= len(topReq.Questions) {
			pv.reqQuestionIdx = len(topReq.Questions) - 1
		}
	}

	st := getAgentDeckUIState(a, blk.ID, true)
	st.animatingOut = false
	st.snap = cloneAgentPendingRequest(topReq)
	st.snapQueueLen = queueLen

	deck := ui.Column(c.Key("composer-deck-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
	var prog float32
	if disableMotion {
		st.openPrimed = true
		prog = deck.Jump("req-deck-"+blk.ID, 1)
	} else if st.seenClosed && !st.openPrimed {
		st.openPrimed = true
		deck.Jump("req-deck-"+blk.ID, 0)
		prog = 0
		c.Invalidate()
	} else {
		st.openPrimed = true
		prog = a.agentProgress(deck, "req-deck-"+blk.ID, true, c)
	}

	var inner ui.Element
	deck.Children(func() {
		inner = ui.Column(c.Key("composer-deck-inner-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
		inner.Children(func() {
			a.renderAgentPendingRequestCard(c, t, p, tones, tx, blk, pv, st, topReq, queueLen, disableMotion, false)
		})
	})

	if ih := inner.LayoutBounds().H; ih > 0 {
		st.lastH = ih
	}
	if !disableMotion && prog < 0.999 {
		targetH := inner.LayoutBounds().H
		if targetH <= 0 {
			targetH = st.lastH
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
	submitting := pv.reqSubmitting || (a.agent.reqInFlight != nil && a.agent.reqInFlight[req.ID])
	if submitting {
		return
	}
	if a.agent.paletteOpen || pv.modelPickerOpen || pv.contextPopoverOpen || pv.creationPopoverOpen || pv.workspacePopoverOpen {
		return
	}
	if pv.composerTriggerKind != "" || strings.TrimSpace(pv.draft) != "" {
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
			if pv.reqScopeSession {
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
				qIdx := max(0, min(pv.reqQuestionIdx, len(req.Questions)-1))
				q := req.Questions[qIdx]
				canAnswer := len(pv.reqDraftAnswers[q.ID]) > 0 ||
					(pv.reqOtherSelected[q.ID] && strings.TrimSpace(pv.reqOtherText[q.ID]) != "")
				if !canAnswer {
					return
				}
			}
			if len(req.Questions) > 1 && pv.reqQuestionIdx < len(req.Questions)-1 {
				pv.reqQuestionIdx++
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
	q := req.Questions[pv.reqQuestionIdx]
	multi := agentQuestionMultiSelect(pv, q)
	selectOption := func(idx int) {
		if idx < 0 {
			return
		}
		if pv.reqOtherSelected == nil {
			pv.reqOtherSelected = make(map[string]bool)
		}
		if pv.reqDraftAnswers == nil {
			pv.reqDraftAnswers = make(map[string][]string)
		}
		if idx < len(q.Options) {
			label := q.Options[idx].Label
			if multi {
				if pv.reqMultiSelect == nil {
					pv.reqMultiSelect = make(map[string]bool)
				}
				pv.reqMultiSelect[q.ID] = true
				cur := append([]string(nil), pv.reqDraftAnswers[q.ID]...)
				if slices.Contains(cur, label) {
					cur = slices.DeleteFunc(cur, func(v string) bool { return v == label })
				} else {
					cur = append(cur, label)
				}
				pv.reqDraftAnswers[q.ID] = cur
			} else {
				pv.reqOtherSelected[q.ID] = false
				pv.reqDraftAnswers[q.ID] = []string{label}
				st.scheduleAgentQuestionAdvance(c, pv, req, pv.reqQuestionIdx, a.agentMotionDisabled(c))
			}
			st.qFocusReqID = req.ID
			st.qFocusIdx = idx
			return
		}
		if idx == len(q.Options) && q.IsOther {
			pv.reqOtherSelected[q.ID] = true
			if !multi {
				pv.reqDraftAnswers[q.ID] = nil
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
			if pv.reqQuestionIdx > 0 {
				pv.reqQuestionIdx--
			}
		})
		c.OnWindowShortcut(0, ui.KeyRight, func() {
			st.cancelAgentQuestionAdvance()
			if pv.reqQuestionIdx < len(req.Questions)-1 {
				pv.reqQuestionIdx++
			}
		})
	}
}

func agentQuestionSelectedIndex(pv *agentPaneView, q agentsvc.PendingQuestion) int {
	if pv == nil {
		return -1
	}
	if pv.reqOtherSelected != nil && pv.reqOtherSelected[q.ID] {
		if q.IsOther {
			return len(q.Options)
		}
		return -1
	}
	if pv.reqDraftAnswers != nil {
		ans := pv.reqDraftAnswers[q.ID]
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

func agentReqScrollbarStyle(tones agentTones) ui.ScrollbarStyle {
	return ui.ScrollbarStyle{
		TrackWidth: 8,
		ThumbWidth: 4,
		Radius:     2,
		MinLength:  20,
		Thumb:      tones.Tertiary.Alpha(0.46),
		Hover:      tones.Secondary.Alpha(0.72),
		Active:     tones.Secondary.Alpha(0.92),
	}
}

func (a *app) renderAgentPendingRequestCard(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones,
	tx locales.Messages, blk *UIBlock, pv *agentPaneView, st *agentDeckUIState,
	req agentsvc.PendingRequest, queueLen int, disableMotion, closing bool,
) {
	surf := a.agentSurfaces(t, p)

	hdrTitle := tx.AgentReqCommandTitle()
	switch req.Kind {
	case agentsvc.PendingRequestCommandExecution:
		hdrTitle = tx.AgentReqCommandTitle()
	case agentsvc.PendingRequestFileChange:
		hdrTitle = tx.AgentReqFileChangeTitle()
	case agentsvc.PendingRequestPermissions:
		hdrTitle = tx.AgentReqPermissionsTitle()
	case agentsvc.PendingRequestUserInput:
		hdrTitle = tx.AgentReqUserInputTitle()
	case agentsvc.PendingRequestMcpElicitation:
		hdrTitle = tx.AgentReqMcpTitle()
	case agentsvc.PendingRequestDynamicToolCall:
		hdrTitle = tx.AgentReqDynamicToolTitle()
	}

	trayBg := p.Text.Alpha(0.024)
	if t.Dark {
		trayBg = ui.RGB(255, 255, 255).Alpha(0.032)
	}

	var activeQHeader string
	showQStep := false
	qStepCur, qStepTotal := 1, 0
	if req.Kind == agentsvc.PendingRequestUserInput && len(req.Questions) > 0 {
		qIdx := pv.reqQuestionIdx
		if qIdx < 0 {
			qIdx = 0
		} else if qIdx >= len(req.Questions) {
			qIdx = len(req.Questions) - 1
		}
		activeQHeader = strings.TrimSpace(req.Questions[qIdx].Header)
		if len(req.Questions) > 1 {
			showQStep = true
			qStepCur = qIdx + 1
			qStepTotal = len(req.Questions)
		}
	}

	rightReserve := float32(0)
	if queueLen > 1 {
		rightReserve += 64
	}
	if showQStep {
		rightReserve += 68
	}

	submitting := closing || pv.reqSubmitting || (a.agent.reqInFlight != nil && a.agent.reqInFlight[req.ID])
	sessionID := firstNonEmpty(req.SessionID, blk.SessionID)

	card := ui.Column(c.Key("req-card-" + req.ID)).FillWidth().MinWidth(0).
		Focusable().Role(ui.RoleRegion).Label(hdrTitle)
	card.Draw(func(pt *ui.Painter, r ui.Rect) {
		drawTrayPixelBackgroundAndHeader(pt, r, trayBg, 34, rightReserve, t.Dark, p)
	})

	card.Children(func() {
		// Header strip with crisp integer-snapped Cosmic Pixel beacon.
		hdr := ui.Row(c.Key("req-card-hdr-"+req.ID)).FillWidth().Padding(10, 14, 5, 14).Gap(6).
			Wrap().AlignItems(ui.Center)
		hdr.Children(func() {
			ui.Row(c.Key("req-card-title-" + req.ID)).Gap(7).AlignItems(ui.Center).Grow(1).Shrink(1).MinWidth(120).Children(func() {
				renderPixelPendingBeacon(c, 14, t.Dark, p)
				ui.Text(c, hdrTitle).FontSize(12.5).FontWeight(600).TextColor(p.Text.Alpha(0.90)).
					SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			})
			hasSubagent := req.SubagentSessionID != "" || strings.TrimSpace(req.SubagentTitle) != ""
			hasBadges := hasSubagent ||
				(req.Kind == agentsvc.PendingRequestMcpElicitation && strings.TrimSpace(req.ServerName) != "") ||
				(req.Kind == agentsvc.PendingRequestDynamicToolCall && strings.TrimSpace(req.ToolNamespace) != "") ||
				activeQHeader != "" || req.ForwardedToDispatcher || showQStep || queueLen > 1
			if hasBadges {
				ui.Row(c.Key("req-card-badges-" + req.ID)).Gap(6).AlignItems(ui.Center).Wrap().Shrink(0).Children(func() {
					if hasSubagent {
						subTitle := firstNonEmpty(strings.TrimSpace(req.SubagentTitle), tx.AgentSubagentLabel())
						badgeText := tx.AgentSubagentAttributionBadge(subTitle)
						if req.SubagentSessionID != "" {
							btn := ui.ButtonBase(c.Key("req-subagent-badge-"+req.ID)).Height(20).Padding(0, 7).
								Radius(99).Center().Label(badgeText).Tooltip(tx.AgentSubagentOpenHint()).
								Background(p.Accent.Alpha(0.12)).Border(0.5, p.Accent.Alpha(0.28))
							if btn.Hovered() {
								btn.Background(p.Accent.Alpha(0.20))
							}
							btn.Children(func() {
								ui.Text(c, badgeText).FontSize(10.5).FontWeight(500).TextColor(p.Accent).SingleLine()
							})
							btn.OnClick(func() {
								a.agentOpenSubagentPane(req.SubagentSessionID, blk.ID)
								c.Services().Invalidate()
							})
						} else {
							agentReqPillBadge(c, p.Accent.Alpha(0.12), p.Accent.Alpha(0.28), p.Accent, badgeText, false)
						}
					}
					if req.Kind == agentsvc.PendingRequestMcpElicitation && strings.TrimSpace(req.ServerName) != "" {
						agentReqPillBadge(c, surf.SegmentTrackBg, tones.CardBorder, tones.Secondary, req.ServerName, false)
					}
					if req.Kind == agentsvc.PendingRequestDynamicToolCall && strings.TrimSpace(req.ToolNamespace) != "" {
						agentReqPillBadge(c, surf.SegmentTrackBg, tones.CardBorder, tones.Secondary, req.ToolNamespace, false)
					}
					if activeQHeader != "" {
						agentReqPillBadge(c, p.AccentContainer, p.Accent.Alpha(0.24), p.AccentOnContainer, activeQHeader, false)
					}
					if req.ForwardedToDispatcher {
						agentReqPillBadge(c, p.InfoContainer, p.Info.Alpha(0.28), p.InfoOnContainer, tx.AgentReqForwardedDispatcher(), false)
					}
					if showQStep {
						agentReqPillBadge(c, surf.SegmentTrackBg, tones.CardBorder, tones.Secondary,
							tx.AgentReqQueueBadge(qStepCur, qStepTotal), true)
					}
					if queueLen > 1 {
						agentReqPillBadge(c, surf.SegmentTrackBg, tones.CardBorder, tones.Secondary, tx.AgentReqQueueBadge(1, queueLen), true)
					}
				})
			}
		})

		switch req.Kind {
		case agentsvc.PendingRequestCommandExecution:
			a.renderAgentCommandApprovalBody(c, t.Dark, p, tones, surf, tx, st, req, sessionID, submitting, disableMotion)
		case agentsvc.PendingRequestFileChange:
			a.renderAgentFileChangeApprovalBody(c, t.Dark, p, tones, surf, tx, blk, st, req, sessionID, submitting, disableMotion)
		case agentsvc.PendingRequestPermissions:
			a.renderAgentPermissionsApprovalBody(c, t.Dark, p, tones, surf, tx, pv, st, req, sessionID, submitting, disableMotion)
		case agentsvc.PendingRequestUserInput:
			a.renderAgentUserInputBody(c, p, tones, surf, tx, pv, st, req, sessionID, submitting, disableMotion)
		case agentsvc.PendingRequestMcpElicitation:
			a.renderAgentMcpElicitationBody(c, t.Dark, p, tones, surf, tx, pv, st, req, sessionID, submitting, disableMotion)
		case agentsvc.PendingRequestDynamicToolCall:
			a.renderAgentDynamicToolCallBody(c, t.Dark, p, tones, surf, tx, pv, st, req, sessionID, submitting, disableMotion)
		}

		ui.Box(c).Height(0.5).FillWidth().Background(tones.CardBorder)
	})
}

func (a *app) renderAgentCommandApprovalBody(
	c *ui.Context, dark bool, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, st *agentDeckUIState,
	req agentsvc.PendingRequest, sessionID string, submitting, disableMotion bool,
) {
	monoFont := a.monoFontFamily()
	monoSmall := a.scaledCardMonoFont(10.5)
	monoReg := a.scaledCardMonoFont(11)
	monoCode := a.scaledCardMonoFont(12)
	ui.Column(c.Key("req-cmd-body")).FillWidth().Padding(5, 14, 10, 14).Gap(7).MinWidth(0).Children(func() {
		if strings.TrimSpace(req.Reason) != "" {
			ui.Text(c, strings.TrimSpace(req.Reason)).FontSize(a.scaledDocFont(12)).TextColor(tones.Secondary).FillWidth().MinWidth(0)
		}

		if strings.TrimSpace(req.Cwd) != "" || req.NetworkHost != "" || req.NetworkProtocol != "" {
			ui.Row(c.Key("req-cmd-meta")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
				if strings.TrimSpace(req.Cwd) != "" {
					cwdRow := ui.Row(c.Key("req-cmd-cwd")).Padding(3, 7).Radius(5).Gap(5).AlignItems(ui.Center).
						MaxWidthPercent(100).MinWidth(0)
					agentTrayFieldSurface(cwdRow, dark, p, tones, false, false)
					cwdRow.Children(func() {
						agentFolderIcon.standardView(c, tones.Secondary).Shrink(0)
						ui.Text(c, displayHomePath(strings.TrimSpace(req.Cwd))).Font(monoFont).FontSize(monoReg).
							TextColor(tones.Secondary).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
					})
				}
				if req.NetworkHost != "" || req.NetworkProtocol != "" {
					netLabel := req.NetworkHost
					if req.NetworkProtocol != "" && req.NetworkHost != "" {
						netLabel = req.NetworkProtocol + " · " + req.NetworkHost
					} else if req.NetworkProtocol != "" {
						netLabel = req.NetworkProtocol
					}
					ui.Row(c.Key("req-cmd-net")).Padding(3, 7).Radius(5).Gap(4).AlignItems(ui.Center).
						Background(p.AccentContainer).Border(0.5, p.Accent.Alpha(0.24)).Shrink(0).Children(func() {
						globeIcon.standardView(c, p.AccentOnContainer).Shrink(0)
						ui.Text(c, netLabel).Font(monoFont).FontSize(monoSmall).FontWeight(500).
							TextColor(p.AccentOnContainer).SingleLine()
					})
				}
			})
		}

		cmdText := strings.TrimSpace(req.Command)
		if cmdText != "" {
			sc := ui.Scroll(c.Key("cmd-scroll-"+req.ID)).FillWidth().MaxHeight(108).
				TrackScroll(st.scrollForCommand(req.ID)).ScrollbarAxes(false, true).
				ScrollbarStyle(agentReqScrollbarStyle(tones)).MinWidth(0)
			agentPixelBracketSurface(sc, dark, p, tones, false)
			sc.Children(func() {
				ui.Row(c).FillWidth().Padding(8, 10).Gap(7).AlignItems(ui.Start).MinWidth(0).Children(func() {
					ui.Text(c, "$").Font(monoFont).FontSize(monoCode).FontWeight(700).
						TextColor(p.Accent).SingleLine().Shrink(0)
					ui.Text(c, cmdText).Font(monoFont).FontSize(monoCode).
						TextColor(p.Text).Grow(1).Shrink(1).MinWidth(0)
				})
			})
		}

		hasExecRule := req.AllowSessionScope && len(req.ExecpolicyAmendment) > 0
		hasNetRule := req.AllowSessionScope && !hasExecRule && req.NetworkPolicyAmendment != nil && strings.TrimSpace(req.NetworkPolicyAmendment.Host) != ""
		ruleAction := ""
		if hasExecRule || hasNetRule {
			ruleText := ""
			if hasExecRule {
				ruleAction = "acceptWithExecpolicyAmendment"
				ruleText = strings.Join(req.ExecpolicyAmendment, " ")
			} else {
				ruleAction = "applyNetworkPolicyAmendment"
				act := firstNonEmpty(strings.TrimSpace(req.NetworkPolicyAmendment.Action), "allow")
				ruleText = act + " " + strings.TrimSpace(req.NetworkPolicyAmendment.Host)
			}
			ruleRow := ui.Row(c.Key("req-cmd-rule-"+req.ID)).FillWidth().Padding(5, 8).Radius(7).Gap(6).
				AlignItems(ui.Center).MinWidth(0)
			agentTrayFieldSurface(ruleRow, dark, p, tones, false, false)
			ruleRow.Children(func() {
				agentReqPillBadge(c, p.AccentContainer, p.Accent.Alpha(0.24), p.AccentOnContainer, tx.AgentReqSuggestedRule(), false)
				ui.Text(c, ruleText).Font(monoFont).FontSize(monoReg).TextColor(p.Text).
					SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
			})
		}

		if req.AllowSessionScope && strings.TrimSpace(req.SessionScopeWarning) != "" {
			renderAgentSessionScopeWarningRow(c, p, "req-cmd-warn-"+req.ID, strings.TrimSpace(req.SessionScopeWarning))
		}

		a.renderAgentApproveDeclineFooter(c, p, tones, surf, tx, st, "cmd", sessionID, req.ID, req.AllowSessionScope, req.SessionScopeWarning, ruleAction, submitting, disableMotion)
	})
}

func renderAgentSessionScopeWarningRow(c *ui.Context, p uiPalette, key, warning string) {
	ui.Row(c.Key(key)).FillWidth().Padding(6, 9).Radius(7).Gap(7).AlignItems(ui.Start).MinWidth(0).
		Background(p.WarningContainer).Border(0.5, p.Warning.Alpha(0.32)).Children(func() {
		infoIcon.standardView(c, p.WarningOnContainer).Margin(1, 0, 0, 0).Shrink(0)
		ui.Text(c, warning).FontSize(11.5).TextColor(p.WarningOnContainer).Grow(1).MinWidth(0).Selectable()
	})
}

func (a *app) renderAgentApproveDeclineFooter(
	c *ui.Context, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, st *agentDeckUIState,
	prefix, sessionID, reqID string, allowSession bool, sessionWarning, ruleAction string, submitting, disableMotion bool,
) {
	dark := c.Theme().Dark
	ui.Row(c.Key("req-" + prefix + "-actions")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
		decBtn := agentReqActionButton(c, p, tones, surf, prefix+"-decline", tx.AgentReqDecline(), false, true, submitting, disableMotion, func() {
			a.agentRespondRequest(sessionID, reqID, agentsvc.RequestDecision{
				Action:             "decline",
				HandlerAttribution: "user",
			})
		}).Margin(0, 0, 0, -7)
		decBtn.Children(func() {
			fg := tones.Secondary
			if !submitting && (decBtn.Hovered() || decBtn.Pressed()) {
				fg = p.DangerOnContainer
			}
			ui.Text(c, tx.AgentReqDecline()).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
			agentRenderKeycap(c, dark, p, tones, "Esc", false)
		})

		ui.Box(c).Grow(1).MinWidth(4)

		ui.Row(c.Key("req-" + prefix + "-allow-group")).Wrap().Gap(6).AlignItems(ui.Center).Justify(ui.End).Shrink(1).MinWidth(0).Children(func() {
			if allowSession && ruleAction != "" {
				ruleBtn := agentReqActionButton(c, p, tones, surf, prefix+"-allow-rule", tx.AgentReqAllowAlwaysRule(), false, false, submitting, disableMotion, func() {
					a.agentRespondRequest(sessionID, reqID, agentsvc.RequestDecision{
						Action:             ruleAction,
						GrantScope:         "session",
						HandlerAttribution: "user",
					})
				})
				ruleBtn.Children(func() {
					ui.Text(c, tx.AgentReqAllowAlwaysRule()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
				})
			}

			if allowSession {
				sessBtn := agentReqActionButton(c, p, tones, surf, prefix+"-allow-session", tx.AgentReqAllowSession(), false, false, submitting, disableMotion, func() {
					a.agentRespondRequest(sessionID, reqID, agentsvc.RequestDecision{
						Action:             "acceptForSession",
						GrantScope:         "session",
						HandlerAttribution: "user",
					})
				})
				if w := strings.TrimSpace(sessionWarning); w != "" {
					sessBtn.Tooltip(w)
				}
				sessBtn.Children(func() {
					ui.Text(c, tx.AgentReqAllowSession()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
				})
			}

			allowBtn := agentReqActionButton(c, p, tones, surf, prefix+"-allow-once", tx.AgentReqAllowOnce(), true, false, submitting, disableMotion, func() {
				st.triggerBurst(c, disableMotion)
				a.agentRespondRequest(sessionID, reqID, agentsvc.RequestDecision{
					Action:             "accept",
					HandlerAttribution: "user",
				})
			})
			allowBtn.Draw(func(_ *ui.Painter, r ui.Rect) {
				if st != nil && !st.animatingOut {
					st.primaryBtnBounds = r
				}
			})
			allowBtn.Children(func() {
				ui.Text(c, tx.AgentReqAllowOnce()).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
				agentRenderKeycap(c, dark, p, tones, "↩", true)
			})
		})
	})
}

func (a *app) renderAgentFileChangeApprovalBody(
	c *ui.Context, dark bool, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, blk *UIBlock, st *agentDeckUIState,
	req agentsvc.PendingRequest, sessionID string, submitting, disableMotion bool,
) {
	proj, _ := a.agentPaneProject(blk)
	previewRoot := proj.RootPath
	if previewRoot == "" {
		previewRoot = firstNonEmpty(req.GrantRoot, req.Cwd)
	}

	monoFont := a.monoFontFamily()
	monoTiny := a.scaledCardMonoFont(10)
	monoSmall := a.scaledCardMonoFont(10.5)
	monoMedium := a.scaledCardMonoFont(11.5)
	ui.Column(c.Key("req-fc-body")).FillWidth().Padding(5, 14, 10, 14).Gap(7).MinWidth(0).Children(func() {
		if strings.TrimSpace(req.Reason) != "" {
			ui.Text(c, strings.TrimSpace(req.Reason)).FontSize(a.scaledDocFont(12)).TextColor(tones.Secondary).FillWidth().MinWidth(0)
		}

		var (
			hasDiffPreview   bool
			previewCh        agentsvc.FileChangeSummary
			previewTarget    filePreviewTarget
			previewCanOpen   bool
			previewRootFound string
			previewRel       string
		)

		if len(req.Changes) > 0 {
			sc := ui.Scroll(c.Key("fc-scroll-"+req.ID)).FillWidth().MaxHeight(132).
				TrackScroll(st.scrollForChanges(req.ID)).ScrollbarAxes(false, true).
				ScrollbarStyle(agentReqScrollbarStyle(tones)).MinWidth(0)
			sc.Children(func() {
				ui.Column(c.Key("req-fc-list")).FillWidth().MinWidth(0).Children(func() {
					for i, ch := range req.Changes {
						idx := i
						rawPath := firstNonEmpty(ch.Path, ch.MovePath)
						targetRoot := previewRoot
						tgt, canOpen := makeFileChangePreviewTarget(ch, targetRoot)
						if !canOpen {
							if altRoot := firstNonEmpty(req.GrantRoot, req.Cwd); altRoot != "" && altRoot != targetRoot {
								if altTgt, altOK := makeFileChangePreviewTarget(ch, altRoot); altOK {
									tgt = altTgt
									targetRoot = altRoot
									canOpen = true
								}
							}
						}
						rel := firstNonEmpty(agentRelPath(targetRoot, rawPath), rawPath)
						if !hasDiffPreview && strings.TrimSpace(ch.Diff) != "" {
							hasDiffPreview = true
							previewCh = ch
							previewTarget = tgt
							previewCanOpen = canOpen
							previewRootFound = targetRoot
							previewRel = rel
						}
						effAdd, effDel := effectiveFileChangeCounts(ch)
						if idx > 0 {
							ui.Box(c).Height(0.5).FillWidth().Background(tones.CardBorder.Alpha(0.6))
						}
						row := ui.Row(c.Key("req-fc-row-"+strconv.Itoa(idx))).FillWidth().Padding(2, 0).Gap(6).
							Wrap().AlignItems(ui.Center).Justify(ui.SpaceBetween).MinWidth(0)
						row.Children(func() {
							openBtn := ui.ButtonBase(c.Key("fc-file-"+strconv.Itoa(idx))).Height(a.touchControlSize(c, 24)).Padding(0, 6).Margin(0, 0, 0, -6).Radius(6).
								Gap(6).AlignItems(ui.Center).Justify(ui.Start).MinWidth(130).Grow(1).Shrink(1).
								Label(rel)
							if canOpen {
								if openBtn.Pressed() {
									openBtn.Background(p.Pressed)
								} else if touchHover(c, openBtn) {
									openBtn.Background(surf.RowHover)
								}
								applyTouchPressScale(c, openBtn, 0.98, disableMotion)
							}
							openBtn.OnClick(func() {
								a.touchHapticSelection(c)
								if canOpen {
									a.openFilePreviewFromBlock(blk.ID, targetRoot, tgt)
								} else {
									a.actionBlockedToast(tx.AgentOpenFileAction(), tx.AgentOpenFileBlocked())
								}
							})
							openBtn.Children(func() {
								switch ch.Kind {
								case "add":
									agentReqPillBadge(c, p.SuccessContainer, ui.Color{}, p.SuccessOnContainer, tx.AgentToolDiffAdded(), false)
								case "delete":
									agentReqPillBadge(c, p.DangerContainer, ui.Color{}, p.DangerOnContainer, tx.AgentToolDiffDeleted(), false)
								default:
									if ch.MovePath != "" {
										agentReqPillBadge(c, p.InfoContainer, ui.Color{}, p.InfoOnContainer, tx.AgentToolDiffMoved(), false)
									} else {
										agentDiffIcon.standardView(c, p.Info).Shrink(0)
									}
								}
								agentToolFileIcon(rawPath).standardView(c, tones.Secondary).Shrink(0)
								ui.Text(c, rel).Font(monoFont).FontSize(monoMedium).FontWeight(500).TextColor(p.Text).
									SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
								if effAdd > 0 {
									ui.Text(c, "+"+strconv.Itoa(effAdd)).Font(monoFont).FontSize(monoSmall).
										TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
								}
								if effDel > 0 {
									ui.Text(c, "-"+strconv.Itoa(effDel)).Font(monoFont).FontSize(monoSmall).
										TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
								}
							})

							if canOpen {
								diffBtn := ui.ButtonBase(c.Key("fc-view-diff-"+strconv.Itoa(idx))).Height(a.touchControlSize(c, 22)).Padding(0, 9).Margin(0, -7, 0, 0).Radius(7).
									Gap(4).Center().Shrink(0).Label(tx.AgentReqViewDiff())
								if diffBtn.Pressed() {
									diffBtn.Background(p.Pressed)
								} else if touchHover(c, diffBtn) {
									diffBtn.Background(surf.RowHover)
								}
								applyTouchPressScale(c, diffBtn, 0.95, disableMotion)
								diffBtn.Children(func() {
									ui.Text(c, tx.AgentReqViewDiff()).FontSize(11).FontWeight(500).TextColor(tones.Secondary).SingleLine()
									externalOpenIcon.standardView(c, tones.Tertiary).Shrink(0)
								})
								diffBtn.OnClick(func() {
									a.touchHapticSelection(c)
									a.openFilePreviewFromBlock(blk.ID, targetRoot, tgt)
								})
							}
						})
					}
				})
			})

			if hasDiffPreview && len(req.Changes) <= 3 {
				rows, _, _, _ := parseFileChangeDiffRows(agentsvc.FileChangeMeta{
					Path:     previewCh.Path,
					Kind:     previewCh.Kind,
					MovePath: previewCh.MovePath,
					Diff:     previewCh.Diff,
				})
				var microRows []agentDiffRow
				totalChanged := 0
				for _, r := range rows {
					if r.kind == "add" || r.kind == "del" {
						totalChanged++
						if len(microRows) < 4 {
							microRows = append(microRows, r)
						}
					}
				}
				if len(microRows) == 0 {
					for _, r := range rows {
						if r.kind == "ctx" {
							microRows = append(microRows, r)
							if len(microRows) >= 4 {
								break
							}
						}
					}
				}
				if len(microRows) > 0 {
					previewBox := ui.ButtonBase(c.Key("fc-micro-preview-"+req.ID)).FillWidth().Padding(6, 7).
						Column().Gap(3).AlignItems(ui.Stretch).Justify(ui.Start).MinWidth(0).
						Label(previewRel + " — " + tx.AgentReqViewDiff())
					hovered := previewBox.Hovered()
					agentPixelBracketSurface(previewBox, dark, p, tones, hovered)
					previewBox.OnClick(func() {
						if previewCanOpen {
							a.openFilePreviewFromBlock(blk.ID, previewRootFound, previewTarget)
						} else {
							a.actionBlockedToast(tx.AgentReqViewDiff(), tx.AgentOpenFileBlocked())
						}
					})
					previewBox.Children(func() {
						ui.Column(c.Key("fc-micro-hunk-" + req.ID)).FillWidth().Gap(0).Clip().Radius(4).MinWidth(0).Children(func() {
							for idx, r := range microRows {
								ln := r.newLine
								sign := " "
								signCol := tones.Tertiary
								codeCol := tones.Secondary
								rowTint := ui.Color{}
								code := strings.TrimPrefix(r.raw, " ")
								switch r.kind {
								case "add":
									sign = "+"
									signCol = p.Success
									codeCol = p.Text
									rowTint = p.Success.Alpha(0.068)
									code = strings.TrimPrefix(r.raw, "+")
								case "del":
									ln = r.oldLine
									sign = "-"
									signCol = p.Danger
									codeCol = p.Text.Mix(p.Danger, 0.25)
									rowTint = p.Danger.Alpha(0.068)
									code = strings.TrimPrefix(r.raw, "-")
								}
								if code == "" {
									code = " "
								}
								lnText := ""
								if ln > 0 {
									lnText = strconv.Itoa(ln)
								}
								lineRow := ui.Row(c.Key("fc-micro-line-"+strconv.Itoa(idx))).FillWidth().Padding(2.2, 6).Gap(5).
									AlignItems(ui.Center).MinWidth(0)
								if rowTint.A > 0 {
									lineRow.Background(rowTint)
								}
								lineRow.Children(func() {
									ui.Row(c).Width(16).Shrink(0).Justify(ui.End).Children(func() {
										ui.Text(c, lnText).Font(monoFont).FontSize(monoTiny).
											TextColor(tones.Tertiary).FontFeatures("tnum").SingleLine()
									})
									ui.Row(c).Width(10).Shrink(0).Justify(ui.Center).Children(func() {
										ui.Text(c, sign).Font(monoFont).FontSize(monoMedium).FontWeight(600).
											TextColor(signCol).SingleLine()
									})
									ui.Text(c, code).Font(monoFont).FontSize(monoMedium).
										TextColor(codeCol).SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
								})
							}
						})
						if overflow := totalChanged - len(microRows); overflow > 0 {
							ui.Row(c.Key("fc-micro-more")).FillWidth().Padding(0, 6).Gap(5).AlignItems(ui.Center).MinWidth(0).Children(func() {
								ui.Box(c).Width(31).Height(1).Shrink(0)
								ui.Text(c, "… +"+strconv.Itoa(overflow)).Font(monoFont).FontSize(monoSmall).
									TextColor(tones.Tertiary).FontFeatures("tnum").SingleLine()
							})
						}
					})
				}
			}
		} else if strings.TrimSpace(req.GrantRoot) != "" {
			rootRow := ui.Row(c.Key("req-fc-grant-root")).FillWidth().Padding(6, 9).Radius(7).Gap(6).AlignItems(ui.Center).
				MinWidth(0)
			agentTrayFieldSurface(rootRow, dark, p, tones, false, false)
			rootRow.Children(func() {
				agentFolderIcon.standardView(c, tones.Secondary).Shrink(0)
				ui.Text(c, displayHomePath(strings.TrimSpace(req.GrantRoot))).Font(monoFont).FontSize(monoMedium).
					TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			})
		}

		allowSession := req.AllowSessionScope
		if allowSession && strings.TrimSpace(req.SessionScopeWarning) != "" {
			renderAgentSessionScopeWarningRow(c, p, "req-fc-warn-"+req.ID, strings.TrimSpace(req.SessionScopeWarning))
		}
		a.renderAgentApproveDeclineFooter(c, p, tones, surf, tx, st, "fc", sessionID, req.ID, allowSession, req.SessionScopeWarning, "", submitting, disableMotion)
	})
}

func (a *app) renderAgentPermissionsApprovalBody(
	c *ui.Context, dark bool, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, pv *agentPaneView, st *agentDeckUIState,
	req agentsvc.PendingRequest, sessionID string, submitting, disableMotion bool,
) {
	renderPermChip := func(key string, ic iconRef, icCol, bg, border, fg ui.Color, text string, mono bool) {
		box := ui.Row(c.Key(key)).Padding(3, 8).Radius(6).Gap(5).AlignItems(ui.Center).
			Background(bg).MaxWidthPercent(100).MinWidth(0)
		if border.A > 0 {
			box.Border(0.5, border)
		}
		box.Children(func() {
			ic.standardView(c, icCol).Shrink(0)
			txt := ui.Text(c, text).FontSize(a.scaledCardMonoFont(11)).FontWeight(500).TextColor(fg).
				SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			if mono {
				txt.Font(a.monoFontFamily())
			}
		})
	}

	ui.Column(c.Key("req-perm-body")).FillWidth().Padding(5, 14, 10, 14).Gap(8).MinWidth(0).Children(func() {
		if strings.TrimSpace(req.Reason) != "" {
			ui.Text(c, strings.TrimSpace(req.Reason)).FontSize(12).TextColor(tones.Secondary).FillWidth().MinWidth(0)
		}

		if req.Permissions != nil {
			pm := req.Permissions
			if len(pm.ReadRoots) > 0 || len(pm.WriteRoots) > 0 || len(pm.NetworkHosts) > 0 || len(pm.MacOSSummary) > 0 {
				ui.Row(c.Key("req-perm-chips")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
					for i, root := range pm.ReadRoots {
						renderPermChip("perm-r-"+strconv.Itoa(i), fileDocIcon, p.InfoOnContainer, p.InfoContainer, p.Info.Alpha(0.28), p.InfoOnContainer, displayHomePath(root), true)
					}
					for i, root := range pm.WriteRoots {
						renderPermChip("perm-w-"+strconv.Itoa(i), agentDiffIcon, p.AccentOnContainer, p.AccentContainer, p.Accent.Alpha(0.26), p.AccentOnContainer, displayHomePath(root), true)
					}
					for i, host := range pm.NetworkHosts {
						renderPermChip("perm-n-"+strconv.Itoa(i), globeIcon, p.AccentOnContainer, p.AccentContainer, p.Accent.Alpha(0.28), p.AccentOnContainer, host, true)
					}
					for i, note := range pm.MacOSSummary {
						renderPermChip("perm-m-"+strconv.Itoa(i), infoIcon, tones.Secondary, surf.SegmentTrackBg, tones.CardBorder, p.Text, note, false)
					}
				})
			}
		}

		ui.Row(c.Key("req-perm-footer")).FillWidth().Margin(3, 0, 0, 0).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
			decBtn := agentReqActionButton(c, p, tones, surf, "perm-decline", tx.AgentReqDecline(), false, true, submitting, disableMotion, func() {
				a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
					Action:             "decline",
					HandlerAttribution: "user",
				})
			}).Margin(0, 0, 0, -7)
			decBtn.Children(func() {
				fg := tones.Secondary
				if !submitting && (decBtn.Hovered() || decBtn.Pressed()) {
					fg = p.DangerOnContainer
				}
				ui.Text(c, tx.AgentReqDecline()).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
				agentRenderKeycap(c, dark, p, tones, "Esc", false)
			})

			ui.Box(c).Grow(1).MinWidth(4)

			ui.Row(c.Key("req-perm-allow-group")).Wrap().Gap(6).AlignItems(ui.Center).Justify(ui.End).Shrink(1).MinWidth(0).Children(func() {
				canSessionScope := req.AllowSessionScope
				if !canSessionScope {
					pv.reqScopeSession = false
				}
				if canSessionScope {
					scopeGroupH := float32(26)
					scopeBtnH := float32(22)
					if a.useTouchUI(c) {
						scopeGroupH = 40
						scopeBtnH = 36
					}
					scopeGroup := ui.Row(c.Key("perm-scope-group")).Height(scopeGroupH).Padding(2).Radius(9).Gap(2).AlignItems(ui.Center).Shrink(0)
					agentTrayFieldSurface(scopeGroup, dark, p, tones, false, false)
					scopeGroup.Children(func() {
						scopes := []struct {
							key      string
							label    string
							selected bool
							session  bool
						}{
							{key: "perm-scope-turn", label: tx.AgentReqScopeTurn(), selected: !pv.reqScopeSession, session: false},
							{key: "perm-scope-session", label: tx.AgentReqScopeSession(), selected: pv.reqScopeSession, session: true},
						}
						for _, sc := range scopes {
							item := sc
							btn := ui.ButtonBase(c.Key(item.key)).Height(scopeBtnH).Padding(0, 10).Radius(7).Center().
								Label(item.label).AccessSelected(item.selected).Disabled(submitting)
							if item.selected {
								if dark {
									btn.Background(ui.RGB(255, 255, 255).Alpha(0.14)).Border(0.5, ui.RGB(255, 255, 255).Alpha(0.16))
								} else {
									btn.Background(surf.SegmentActiveBg)
								}
							} else if btn.Pressed() {
								btn.Background(p.Pressed)
							} else if touchHover(c, btn) {
								btn.Background(surf.RowHover)
							}
							if !submitting {
								applyTouchPressScale(c, btn, 0.95, disableMotion)
							}
							btn.Children(func() {
								fg := tones.Secondary
								if item.selected {
									fg = surf.SegmentActiveFg
								}
								ui.Text(c, item.label).FontSize(11.5).FontWeight(500).TextColor(fg).SingleLine()
							})
							btn.OnClick(func() {
								a.touchHapticSelection(c)
								pv.reqScopeSession = item.session
							})
						}
					})
				}

				allowLabel := tx.AgentReqAllowOnce()
				if canSessionScope && pv.reqScopeSession {
					allowLabel = tx.AgentReqAllowSession()
				}
				allowBtn := agentReqActionButton(c, p, tones, surf, "perm-allow", allowLabel, true, false, submitting, disableMotion, func() {
					scope := "turn"
					if canSessionScope && pv.reqScopeSession {
						scope = "session"
					}
					st.triggerBurst(c, disableMotion)
					a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
						Action:             "accept",
						GrantScope:         scope,
						HandlerAttribution: "user",
					})
				})
				allowBtn.Draw(func(_ *ui.Painter, r ui.Rect) {
					if st != nil && !st.animatingOut {
						st.primaryBtnBounds = r
					}
				})
				allowBtn.Children(func() {
					ui.Text(c, allowLabel).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
					agentRenderKeycap(c, dark, p, tones, "↩", true)
				})
			})
		})
	})
}

func (a *app) renderAgentUserInputBody(
	c *ui.Context, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, pv *agentPaneView, st *agentDeckUIState,
	req agentsvc.PendingRequest, sessionID string, submitting, disableMotion bool,
) {
	dark := c.Theme().Dark
	if st.lastQReqID != req.ID {
		st.lastQReqID = req.ID
		st.lastQIdx = pv.reqQuestionIdx
		st.qSwitchAt = time.Time{}
	} else if st.lastQIdx != pv.reqQuestionIdx {
		st.lastQIdx = pv.reqQuestionIdx
		if !disableMotion {
			st.qSwitchAt = c.Now()
		} else {
			st.qSwitchAt = time.Time{}
		}
	}

	qAlpha := float32(1)
	if !disableMotion && !st.qSwitchAt.IsZero() {
		raw := float32(c.Now().Sub(st.qSwitchAt).Seconds() / 0.14)
		if raw >= 1 {
			st.qSwitchAt = time.Time{}
		} else {
			if raw < 0 {
				raw = 0
			}
			inv := 1 - raw
			qAlpha = 1 - inv*inv*inv
			c.AnimationFrame()
		}
	}

	ui.Column(c.Key("req-ui-body")).FillWidth().Padding(5, 14, 10, 14).Gap(8).MinWidth(0).Children(func() {
		if len(req.Questions) > 0 {
			q := req.Questions[pv.reqQuestionIdx]
			if pv.reqDraftAnswers == nil {
				pv.reqDraftAnswers = make(map[string][]string)
			}
			if pv.reqOtherSelected == nil {
				pv.reqOtherSelected = make(map[string]bool)
			}
			if pv.reqOtherText == nil {
				pv.reqOtherText = make(map[string]string)
			}

			qCol := ui.Column(c.Key("req-q-panel-" + strconv.Itoa(pv.reqQuestionIdx))).FillWidth().Gap(7).MinWidth(0)
			if qAlpha < 0.999 {
				qCol.Opacity(qAlpha)
			}
			qCol.Children(func() {
				if strings.TrimSpace(q.Question) != "" {
					ui.Text(c, strings.TrimSpace(q.Question)).FontSize(13).FontWeight(500).
						TextColor(p.Text).FillWidth().MinWidth(0)
				}

				selectedAns := pv.reqDraftAnswers[q.ID]
				otherSelected := pv.reqOtherSelected[q.ID] || len(q.Options) == 0

				if len(q.Options) > 0 || q.IsOther {
					sc := ui.Scroll(c.Key("q-opts-scroll-"+q.ID)).FillWidth().MaxHeight(200).
						TrackScroll(st.scrollForQuestions(req.ID+"-"+q.ID)).ScrollbarAxes(false, true).
						ScrollbarStyle(agentReqScrollbarStyle(tones)).MinWidth(0)
					sc.Children(func() {
						ui.Column(c.Key("req-q-opts")).FillWidth().Gap(5).MinWidth(0).Children(func() {
							renderOptionRow := func(key string, num int, title, desc string, selected bool, onPick func()) {
								rowBtn := ui.ButtonBase(c.Key(key)).FillWidth().
									Padding(7, 9).Radius(8).Gap(8).AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).
									Label(title).AccessSelected(selected).Disabled(submitting)
								if selected {
									rowBtn.Background(surf.RowSelected).Border(1, p.Accent.Alpha(0.55))
								} else {
									agentTrayFieldSurface(rowBtn, dark, p, tones, rowBtn.Hovered(), rowBtn.Pressed())
								}
								if !submitting && rowBtn.Pressed() && !disableMotion {
									rowBtn.Scale(0.96, 0.96)
								}
								rowBtn.Children(func() {
									numBox := ui.Box(c).Size(19, 19).Radius(5).Center().Shrink(0)
									if selected {
										numBox.Background(p.Accent).Children(func() {
											ui.Text(c, strconv.Itoa(num)).FontSize(10.5).FontWeight(600).
												FontFeatures("tnum").TextColor(p.AccentOnSolid).SingleLine()
										})
									} else {
										numBox.Background(p.Canvas).Border(0.5, tones.CardBorder).Children(func() {
											ui.Text(c, strconv.Itoa(num)).FontSize(10.5).FontWeight(600).
												FontFeatures("tnum").TextColor(tones.Secondary).SingleLine()
										})
									}
									ui.Column(c.Key(key + "-txt")).Grow(1).Shrink(1).Gap(2).MinWidth(0).Children(func() {
										ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(p.Text).FillWidth().MinWidth(0)
										if strings.TrimSpace(desc) != "" {
											ui.Text(c, strings.TrimSpace(desc)).FontSize(11).TextColor(tones.Secondary).FillWidth().MinWidth(0)
										}
									})
									if selected {
										checkIcon.standardView(c, p.Accent).Shrink(0)
									}
								})
								rowBtn.OnClick(onPick)
							}

							for i, opt := range q.Options {
								idx := i
								choice := opt
								isSel := !otherSelected && len(selectedAns) > 0 && selectedAns[0] == choice.Label
								descText := strings.TrimSpace(choice.Description)
								if prev := strings.TrimSpace(choice.Preview); prev != "" {
									if descText != "" {
										descText += "\n" + prev
									} else {
										descText = prev
									}
								}
								renderOptionRow("q-opt-"+strconv.Itoa(idx), idx+1, choice.Label, descText, isSel, func() {
									pv.reqOtherSelected[q.ID] = false
									pv.reqDraftAnswers[q.ID] = []string{choice.Label}
								})
							}

							if q.IsOther && len(q.Options) > 0 {
								renderOptionRow("q-other-opt", len(q.Options)+1, tx.AgentReqOtherOption(), "", otherSelected, func() {
									pv.reqOtherSelected[q.ID] = true
									pv.reqDraftAnswers[q.ID] = nil
									st.wantFocusOther = true
								})
							}
						})
					})
				}

				if otherSelected {
					ph := tx.AgentReqOtherPlaceholder()
					if q.IsSecret {
						ph = tx.AgentReqSecretPlaceholder()
					}
					val := pv.reqOtherText[q.ID]
					inputBox := ui.Row(c.Key("q-other-box-"+q.ID)).FillWidth().Padding(6, 9).Radius(8).
						AlignItems(ui.Center).MinWidth(0)
					agentTrayFieldSurface(inputBox, dark, p, tones, false, false)
					inputBox.Children(func() {
						in := ui.TextInputBase(c.Key("q-other-in"), &val).
							Bind(&st.otherInputHandle).
							FillWidth().MinWidth(0).
							FontSize(13).TextColor(p.Text).
							Placeholder(ph).PlaceholderColor(tones.Tertiary).
							Label(ph)
						if q.IsSecret {
							in.Password()
						}
						if st.wantFocusOther {
							st.wantFocusOther = false
							st.otherInputHandle.Focus(c)
						}
						if in.Focused() {
							inputBox.Border(1, surf.ComposerFocusEdge)
						}
						in.OnChange(func() {
							pv.reqOtherText[q.ID] = val
						})
						in.OnSubmit(func() {
							pv.reqOtherText[q.ID] = val
							if submitting {
								return
							}
							if pv.reqQuestionIdx < len(req.Questions)-1 {
								pv.reqQuestionIdx++
								return
							}
							answers := buildAgentUserInputAnswers(req, pv)
							st.triggerBurst(c, disableMotion)
							a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
								Action:             "accept",
								Answers:            answers,
								HandlerAttribution: "user",
							})
						})
						in.OnTextKey(func(k ui.TextKey) bool {
							if k.Key == ui.KeyEscape {
								pv.composerHandle.Focus(c)
								return true
							}
							return false
						})
					})
				}
			})
		}

		ui.Row(c.Key("req-q-actions")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			cancelBtn := agentReqGhostButton(c, p, surf, "q-cancel", tx.AgentReqCancel(), submitting, disableMotion, func() {
				a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
					Action:             "cancel",
					HandlerAttribution: "user",
				})
			}).Margin(0, 0, 0, -7)
			cancelBtn.Children(func() {
				ui.Text(c, tx.AgentReqCancel()).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine()
				agentRenderKeycap(c, dark, p, tones, "Esc", false)
			})

			ui.Row(c.Key("req-q-nav")).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				if len(req.Questions) > 1 {
					prevDisabled := submitting || pv.reqQuestionIdx <= 0
					prevBtn := agentReqActionButton(c, p, tones, surf, "q-prev", tx.AgentReqPrev(), false, false, prevDisabled, disableMotion, func() {
						if pv.reqQuestionIdx > 0 {
							pv.reqQuestionIdx--
						}
					})
					prevBtn.Children(func() {
						fg := p.Text
						if prevDisabled {
							fg = tones.Secondary.Alpha(0.62)
						}
						backIcon.standardView(c, fg).Shrink(0)
						ui.Text(c, tx.AgentReqPrev()).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
					})
				}

				if len(req.Questions) > 1 && pv.reqQuestionIdx < len(req.Questions)-1 {
					nextBtn := agentReqActionButton(c, p, tones, surf, "q-next", tx.AgentReqNext(), true, false, submitting, disableMotion, func() {
						if pv.reqQuestionIdx < len(req.Questions)-1 {
							pv.reqQuestionIdx++
						}
					})
					nextBtn.Children(func() {
						ui.Text(c, tx.AgentReqNext()).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
						forwardIcon.standardView(c, p.AccentOnSolid).Shrink(0)
					})
				} else {
					subBtn := agentReqActionButton(c, p, tones, surf, "q-submit", tx.AgentReqSubmit(), true, false, submitting, disableMotion, func() {
						answers := buildAgentUserInputAnswers(req, pv)
						st.triggerBurst(c, disableMotion)
						a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
							Action:             "accept",
							Answers:            answers,
							HandlerAttribution: "user",
						})
					})
					subBtn.Draw(func(_ *ui.Painter, r ui.Rect) {
						if st != nil && !st.animatingOut {
							st.primaryBtnBounds = r
						}
					})
					subBtn.Children(func() {
						ui.Text(c, tx.AgentReqSubmit()).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
						agentRenderKeycap(c, dark, p, tones, "↩", true)
					})
				}
			})
		})
	})
}

func formatMcpNumber(v float64) string {
	if !math.IsNaN(v) && !math.IsInf(v, 0) && v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

func formatMcpRangeFloatHint(tx locales.Messages, minPtr, maxPtr *float64) string {
	switch {
	case minPtr != nil && maxPtr != nil:
		return tx.AgentReqRangeMinMax(formatMcpNumber(*minPtr), formatMcpNumber(*maxPtr))
	case minPtr != nil:
		return tx.AgentReqRangeMin(formatMcpNumber(*minPtr))
	case maxPtr != nil:
		return tx.AgentReqRangeMax(formatMcpNumber(*maxPtr))
	default:
		return ""
	}
}

func formatMcpRangeIntHint(tx locales.Messages, minPtr, maxPtr *int) string {
	var minF, maxF *float64
	if minPtr != nil {
		v := float64(*minPtr)
		minF = &v
	}
	if maxPtr != nil {
		v := float64(*maxPtr)
		maxF = &v
	}
	return formatMcpRangeFloatHint(tx, minF, maxF)
}

func seedAgentMcpFormDefaults(req agentsvc.PendingRequest, pv *agentPaneView) {
	if pv == nil || req.Kind != agentsvc.PendingRequestMcpElicitation || len(req.ElicitationFields) == 0 {
		return
	}
	if pv.reqDraftAnswers == nil {
		pv.reqDraftAnswers = make(map[string][]string, len(req.ElicitationFields))
	}
	if pv.reqOtherSelected == nil {
		pv.reqOtherSelected = make(map[string]bool)
	}
	seedKey := "__mcp_seeded_" + req.ID
	if pv.reqOtherSelected[seedKey] {
		return
	}
	pv.reqOtherSelected[seedKey] = true
	for _, f := range req.ElicitationFields {
		if existing := pv.reqDraftAnswers[f.Name]; len(existing) > 0 {
			continue
		}
		if len(f.Default) > 0 {
			pv.reqDraftAnswers[f.Name] = append([]string(nil), f.Default...)
		} else if f.Type == "boolean" {
			pv.reqDraftAnswers[f.Name] = []string{"false"}
		}
	}
}

func validateAgentMcpField(tx locales.Messages, f agentsvc.ElicitationField, vals []string) (bool, string) {
	switch f.Type {
	case "boolean":
		if len(vals) > 0 {
			s := strings.TrimSpace(vals[0])
			if strings.EqualFold(s, "true") || strings.EqualFold(s, "false") || s == "1" || s == "0" {
				return true, ""
			}
		}
		return !f.Required, ""
	case "integer":
		raw := ""
		if len(vals) > 0 {
			raw = strings.TrimSpace(vals[0])
		}
		if raw == "" {
			return !f.Required, ""
		}
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return false, tx.AgentReqInvalidNumber()
		}
		fv := float64(n)
		if (f.MinValue != nil && fv < *f.MinValue) || (f.MaxValue != nil && fv > *f.MaxValue) {
			return false, formatMcpRangeFloatHint(tx, f.MinValue, f.MaxValue)
		}
		return true, ""
	case "number":
		raw := ""
		if len(vals) > 0 {
			raw = strings.TrimSpace(vals[0])
		}
		if raw == "" {
			return !f.Required, ""
		}
		fv, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(fv) || math.IsInf(fv, 0) {
			return false, tx.AgentReqInvalidNumber()
		}
		if (f.MinValue != nil && fv < *f.MinValue) || (f.MaxValue != nil && fv > *f.MaxValue) {
			return false, formatMcpRangeFloatHint(tx, f.MinValue, f.MaxValue)
		}
		return true, ""
	case "array":
		count := 0
		if len(f.Options) == 0 && len(vals) == 1 && strings.Contains(vals[0], ",") {
			for _, part := range strings.Split(vals[0], ",") {
				if strings.TrimSpace(part) != "" {
					count++
				}
			}
		} else {
			for _, v := range vals {
				if strings.TrimSpace(v) != "" {
					count++
				}
			}
		}
		if count == 0 {
			if f.Required || (f.MinItems != nil && *f.MinItems > 0) {
				return false, ""
			}
			return true, ""
		}
		if (f.MinItems != nil && count < *f.MinItems) || (f.MaxItems != nil && count > *f.MaxItems) {
			return false, formatMcpRangeIntHint(tx, f.MinItems, f.MaxItems)
		}
		return true, ""
	default:
		raw := ""
		if len(vals) > 0 {
			raw = vals[0]
			if !f.IsSecret {
				raw = strings.TrimSpace(raw)
			}
		}
		if raw == "" {
			return !f.Required, ""
		}
		ln := len([]rune(raw))
		if (f.MinLength != nil && ln < *f.MinLength) || (f.MaxLength != nil && ln > *f.MaxLength) {
			return false, formatMcpRangeIntHint(tx, f.MinLength, f.MaxLength)
		}
		return true, ""
	}
}

func isAgentMcpFormValid(tx locales.Messages, req agentsvc.PendingRequest, pv *agentPaneView) bool {
	if len(req.ElicitationFields) == 0 {
		return true
	}
	var answers map[string][]string
	if pv != nil {
		answers = pv.reqDraftAnswers
	}
	for _, f := range req.ElicitationFields {
		vals := answers[f.Name]
		if len(vals) == 0 && len(f.Default) > 0 && (pv == nil || pv.reqOtherSelected == nil || !pv.reqOtherSelected["__mcp_seeded_"+req.ID]) {
			vals = f.Default
		} else if len(vals) == 0 && f.Type == "boolean" && (pv == nil || pv.reqOtherSelected == nil || !pv.reqOtherSelected["__mcp_seeded_"+req.ID]) {
			vals = []string{"false"}
		}
		if ok, _ := validateAgentMcpField(tx, f, vals); !ok {
			return false
		}
	}
	return true
}

func buildAgentMcpFormAnswers(req agentsvc.PendingRequest, pv *agentPaneView) map[string][]string {
	out := make(map[string][]string, len(req.ElicitationFields))
	var draft map[string][]string
	if pv != nil {
		draft = pv.reqDraftAnswers
	}
	for _, f := range req.ElicitationFields {
		vals := draft[f.Name]
		switch f.Type {
		case "boolean":
			if len(vals) == 0 {
				if len(f.Default) > 0 {
					vals = f.Default
				} else {
					vals = []string{"false"}
				}
			}
			s := strings.TrimSpace(vals[0])
			if strings.EqualFold(s, "true") || s == "1" {
				out[f.Name] = []string{"true"}
			} else {
				out[f.Name] = []string{"false"}
			}
		case "array":
			var items []string
			if len(f.Options) == 0 && len(vals) == 1 && strings.Contains(vals[0], ",") {
				for _, part := range strings.Split(vals[0], ",") {
					if trimmed := strings.TrimSpace(part); trimmed != "" {
						items = append(items, trimmed)
					}
				}
			} else {
				for _, v := range vals {
					if strings.TrimSpace(v) != "" {
						items = append(items, v)
					}
				}
			}
			if len(items) > 0 || f.Required {
				if items == nil {
					items = []string{}
				}
				out[f.Name] = items
			}
		default:
			raw := ""
			if len(vals) > 0 {
				raw = vals[0]
				if !f.IsSecret {
					raw = strings.TrimSpace(raw)
				}
			}
			if raw != "" || f.Required {
				out[f.Name] = []string{raw}
			}
		}
	}
	return out
}

func (a *app) renderAgentMcpElicitationBody(
	c *ui.Context, dark bool, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, pv *agentPaneView, st *agentDeckUIState, req agentsvc.PendingRequest, sessionID string, submitting, disableMotion bool,
) {
	isForm := len(req.ElicitationFields) > 0
	if isForm {
		seedAgentMcpFormDefaults(req, pv)
	}
	formValid := !isForm || isAgentMcpFormValid(tx, req, pv)

	ui.Column(c.Key("req-mcp-body")).FillWidth().Padding(5, 14, 10, 14).Gap(7).MinWidth(0).Children(func() {
		if strings.TrimSpace(req.Reason) != "" {
			ui.Text(c, strings.TrimSpace(req.Reason)).FontSize(12).TextColor(tones.Secondary).FillWidth().MinWidth(0)
		}

		if strings.TrimSpace(req.ElicitationURL) != "" {
			rawURL := strings.TrimSpace(req.ElicitationURL)
			urlRow := ui.Row(c.Key("req-mcp-url-row")).FillWidth().Padding(6, 9).Gap(8).AlignItems(ui.Center).MinWidth(0)
			agentPixelBracketSurface(urlRow, dark, p, tones, false)
			urlRow.Children(func() {
				globeIcon.standardView(c, tones.Secondary).Shrink(0)
				ui.Text(c, rawURL).Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(11)).TextColor(p.Text).
					SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
				openBtn := ui.ButtonBase(c.Key("mcp-open-url")).Height(24).Padding(0, 8).Radius(6).
					Gap(4).Center().Shrink(0).Label(tx.AgentReqOpenURL())
				agentTrayFieldSurface(openBtn, dark, p, tones, openBtn.Hovered(), openBtn.Pressed())
				if openBtn.Pressed() && !disableMotion {
					openBtn.Scale(0.96, 0.96)
				}
				openBtn.Children(func() {
					ui.Text(c, tx.AgentReqOpenURL()).FontSize(11).FontWeight(500).TextColor(p.Text).SingleLine()
					externalOpenIcon.standardView(c, tones.Secondary).Shrink(0)
				})
				openBtn.OnClick(func() {
					a.agentOpenExternalURL(rawURL)
				})
			})
		}

		if isForm {
			sc := ui.Scroll(c.Key("mcp-form-scroll-"+req.ID)).FillWidth().MaxHeight(232).
				TrackScroll(st.scrollForQuestions(req.ID+"-mcp")).ScrollbarAxes(false, true).
				ScrollbarStyle(agentReqScrollbarStyle(tones)).MinWidth(0)
			sc.Children(func() {
				ui.Column(c.Key("mcp-form-fields-"+req.ID)).FillWidth().Gap(9).Padding(0, 2, 0, 0).MinWidth(0).Children(func() {
					for _, f := range req.ElicitationFields {
						field := f
						fieldLabel := firstNonEmpty(strings.TrimSpace(field.Title), field.Name)
						vals := pv.reqDraftAnswers[field.Name]
						valid, errMsg := validateAgentMcpField(tx, field, vals)

						ui.Column(c.Key("mcp-field-" + req.ID + "-" + field.Name)).FillWidth().Gap(4).MinWidth(0).Children(func() {
							ui.Row(c.Key("mcp-field-hdr-" + req.ID + "-" + field.Name)).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().MinWidth(0).Children(func() {
								ui.Text(c, fieldLabel).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
								if field.Required {
									agentReqPillBadge(c, p.AccentContainer, p.Accent.Alpha(0.24), p.AccentOnContainer, tx.AgentReqRequiredBadge(), false)
								}
								if hint := formatMcpRangeFloatHint(tx, field.MinValue, field.MaxValue); hint != "" {
									ui.Text(c, hint).FontSize(10.5).TextColor(tones.Secondary.Alpha(0.82)).SingleLine().Shrink(0)
								} else if hint := formatMcpRangeIntHint(tx, field.MinItems, field.MaxItems); hint != "" {
									ui.Text(c, hint).FontSize(10.5).TextColor(tones.Secondary.Alpha(0.82)).SingleLine().Shrink(0)
								}
							})

							if strings.TrimSpace(field.Description) != "" {
								ui.Text(c, strings.TrimSpace(field.Description)).FontSize(11).TextColor(tones.Secondary).FillWidth().MinWidth(0)
							}

							switch {
							case field.Type == "boolean":
								checked := len(vals) > 0 && (strings.EqualFold(strings.TrimSpace(vals[0]), "true") || vals[0] == "1")
								stateText := tx.AgentReqBoolFalse()
								trackBg := tones.Tertiary.Alpha(0.32)
								knobJustify := ui.Start
								if checked {
									stateText = tx.AgentReqBoolTrue()
									trackBg = p.Accent
									knobJustify = ui.End
								}
								toggleBtn := ui.ButtonBase(c.Key("mcp-bool-"+req.ID+"-"+field.Name)).FillWidth().MinHeight(30).
									Padding(5, 9).Radius(8).Gap(8).AlignItems(ui.Center).Justify(ui.SpaceBetween).MinWidth(0).
									Disabled(submitting).Label(fieldLabel + ": " + stateText).AccessSelected(checked)
								if checked {
									toggleBtn.Background(surf.RowSelected).Border(1, p.Accent.Alpha(0.55))
								} else {
									agentTrayFieldSurface(toggleBtn, dark, p, tones, toggleBtn.Hovered(), toggleBtn.Pressed())
								}
								if !submitting && toggleBtn.Pressed() && !disableMotion {
									toggleBtn.Scale(0.985, 0.985)
								}
								toggleBtn.Children(func() {
									ui.Text(c, stateText).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
									ui.Row(c.Key("mcp-bool-track-"+req.ID+"-"+field.Name)).Size(28, 16).Radius(8).Padding(2).
										Background(trackBg).AlignItems(ui.Center).Justify(knobJustify).Shrink(0).Children(func() {
										ui.Box(c).Size(12, 12).Radius(6).Background(p.AccentOnSolid)
									})
								})
								toggleBtn.OnClick(func() {
									if pv.reqDraftAnswers == nil {
										pv.reqDraftAnswers = make(map[string][]string)
									}
									if checked {
										pv.reqDraftAnswers[field.Name] = []string{"false"}
									} else {
										pv.reqDraftAnswers[field.Name] = []string{"true"}
									}
								})

							case field.Type == "string" && len(field.Options) > 0:
								cur := ""
								if len(vals) > 0 {
									cur = vals[0]
								}
								ui.Row(c.Key("mcp-opts-" + req.ID + "-" + field.Name)).FillWidth().Wrap().Gap(6).MinWidth(0).Children(func() {
									for idx, opt := range field.Options {
										choice := opt
										selected := cur == choice.Value
										optBtn := ui.ButtonBase(c.Key("mcp-opt-"+req.ID+"-"+field.Name+"-"+strconv.Itoa(idx))).
											MinHeight(28).Padding(4, 10).Radius(8).Gap(5).AlignItems(ui.Center).
											Label(choice.Label).AccessSelected(selected).Disabled(submitting)
										if selected {
											optBtn.Background(surf.RowSelected).Border(1, p.Accent.Alpha(0.58))
										} else {
											agentTrayFieldSurface(optBtn, dark, p, tones, optBtn.Hovered(), optBtn.Pressed())
										}
										if !submitting && optBtn.Pressed() && !disableMotion {
											optBtn.Scale(0.96, 0.96)
										}
										optBtn.Children(func() {
											if selected {
												checkIcon.standardView(c, p.Accent).Shrink(0)
											}
											ui.Text(c, choice.Label).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
										})
										optBtn.OnClick(func() {
											if pv.reqDraftAnswers == nil {
												pv.reqDraftAnswers = make(map[string][]string)
											}
											if selected && !field.Required {
												delete(pv.reqDraftAnswers, field.Name)
											} else {
												pv.reqDraftAnswers[field.Name] = []string{choice.Value}
											}
										})
									}
								})

							case field.Type == "array" && len(field.Options) > 0:
								ui.Row(c.Key("mcp-arr-" + req.ID + "-" + field.Name)).FillWidth().Wrap().Gap(6).MinWidth(0).Children(func() {
									for idx, opt := range field.Options {
										choice := opt
										selected := false
										for _, curVal := range vals {
											if curVal == choice.Value {
												selected = true
												break
											}
										}
										optBtn := ui.ButtonBase(c.Key("mcp-arr-opt-"+req.ID+"-"+field.Name+"-"+strconv.Itoa(idx))).
											MinHeight(28).Padding(4, 10).Radius(8).Gap(6).AlignItems(ui.Center).
											Label(choice.Label).AccessSelected(selected).Disabled(submitting)
										if selected {
											optBtn.Background(surf.RowSelected).Border(1, p.Accent.Alpha(0.58))
										} else {
											agentTrayFieldSurface(optBtn, dark, p, tones, optBtn.Hovered(), optBtn.Pressed())
										}
										if !submitting && optBtn.Pressed() && !disableMotion {
											optBtn.Scale(0.96, 0.96)
										}
										optBtn.Children(func() {
											box := ui.Box(c).Size(14, 14).Radius(4).Center().Shrink(0)
											if selected {
												box.Background(p.Accent)
												box.Children(func() {
													checkIcon.standardView(c, p.AccentOnSolid)
												})
											} else {
												box.Border(1, tones.Tertiary.Alpha(0.55))
											}
											ui.Text(c, choice.Label).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
										})
										optBtn.OnClick(func() {
											if pv.reqDraftAnswers == nil {
												pv.reqDraftAnswers = make(map[string][]string)
											}
											selSet := make(map[string]bool, len(vals))
											for _, v := range vals {
												selSet[v] = true
											}
											if selected {
												delete(selSet, choice.Value)
											} else {
												selSet[choice.Value] = true
											}
											next := make([]string, 0, len(selSet))
											for _, o := range field.Options {
												if selSet[o.Value] {
													next = append(next, o.Value)
												}
											}
											pv.reqDraftAnswers[field.Name] = next
										})
									}
								})

							default:
								ph := tx.AgentReqOtherPlaceholder()
								if field.IsSecret {
									ph = tx.AgentReqSecretPlaceholder()
								} else if hint := formatMcpRangeFloatHint(tx, field.MinValue, field.MaxValue); hint != "" {
									ph = hint
								} else if strings.TrimSpace(field.Format) != "" {
									ph = strings.TrimSpace(field.Format)
								}
								val := ""
								if len(vals) > 0 {
									val = vals[0]
								}
								inputBox := ui.Row(c.Key("mcp-in-box-"+req.ID+"-"+field.Name)).FillWidth().Padding(6, 9).Radius(8).
									AlignItems(ui.Center).MinWidth(0)
								agentTrayFieldSurface(inputBox, dark, p, tones, false, false)
								inputBox.Children(func() {
									in := ui.TextInputBase(c.Key("mcp-in-"+req.ID+"-"+field.Name), &val).
										FillWidth().MinWidth(0).
										FontSize(13).TextColor(p.Text).
										Placeholder(ph).PlaceholderColor(tones.Tertiary).
										Label(fieldLabel)
									if field.IsSecret {
										in.Password()
									}
									if !valid && errMsg != "" {
										inputBox.Border(1, p.Danger.Alpha(0.75))
									} else if in.Focused() {
										inputBox.Border(1, surf.ComposerFocusEdge)
									}
									in.OnChange(func() {
										if pv.reqDraftAnswers == nil {
											pv.reqDraftAnswers = make(map[string][]string)
										}
										if val == "" {
											delete(pv.reqDraftAnswers, field.Name)
										} else {
											pv.reqDraftAnswers[field.Name] = []string{val}
										}
									})
									in.OnSubmit(func() {
										if pv.reqDraftAnswers == nil {
											pv.reqDraftAnswers = make(map[string][]string)
										}
										if val == "" {
											delete(pv.reqDraftAnswers, field.Name)
										} else {
											pv.reqDraftAnswers[field.Name] = []string{val}
										}
										if submitting || !isAgentMcpFormValid(tx, req, pv) {
											return
										}
										st.triggerBurst(c, disableMotion)
										a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
											Action:             "accept",
											Answers:            buildAgentMcpFormAnswers(req, pv),
											HandlerAttribution: "user",
										})
									})
									in.OnTextKey(func(k ui.TextKey) bool {
										if k.Key == ui.KeyEscape {
											pv.composerHandle.Focus(c)
											return true
										}
										return false
									})
								})
								if !valid && errMsg != "" {
									ui.Text(c, errMsg).FontSize(11).TextColor(p.Danger).FillWidth().MinWidth(0).Selectable()
								}
							}
						})
					}
				})
			})
		}

		primaryLabel := tx.AgentReqAllowOnce()
		if isForm {
			primaryLabel = tx.AgentReqSubmit()
		}
		ui.Row(c.Key("req-mcp-actions")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Row(c.Key("req-mcp-left")).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				decBtn := agentReqActionButton(c, p, tones, surf, "mcp-decline", tx.AgentReqDecline(), false, true, submitting, disableMotion, func() {
					a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
						Action:             "decline",
						HandlerAttribution: "user",
					})
				}).Margin(0, 0, 0, -7)
				decBtn.Children(func() {
					fg := tones.Secondary
					if !submitting && (decBtn.Hovered() || decBtn.Pressed()) {
						fg = p.DangerOnContainer
					}
					ui.Text(c, tx.AgentReqDecline()).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
					agentRenderKeycap(c, dark, p, tones, "Esc", false)
				})

				cancelBtn := agentReqGhostButton(c, p, surf, "mcp-cancel", tx.AgentReqCancel(), submitting, disableMotion, func() {
					a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
						Action:             "cancel",
						HandlerAttribution: "user",
					})
				})
				cancelBtn.Children(func() {
					ui.Text(c, tx.AgentReqCancel()).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine()
				})
			})

			ui.Box(c).Grow(1).MinWidth(4)

			if !isForm && req.AllowSessionScope {
				sessBtn := agentReqGhostButton(c, p, surf, "mcp-allow-session", tx.AgentReqAllowSession(), submitting, disableMotion, func() {
					st.triggerBurst(c, disableMotion)
					a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
						Action:             "acceptForSession",
						HandlerAttribution: "user",
					})
				})
				sessBtn.Children(func() {
					ui.Text(c, tx.AgentReqAllowSession()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
				})
			}

			allowBtn := agentReqActionButton(c, p, tones, surf, "mcp-allow", primaryLabel, true, false, submitting || !formValid, disableMotion, func() {
				var answers map[string][]string
				if isForm {
					answers = buildAgentMcpFormAnswers(req, pv)
				}
				st.triggerBurst(c, disableMotion)
				a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
					Action:             "accept",
					Answers:            answers,
					HandlerAttribution: "user",
				})
			})
			allowBtn.Draw(func(_ *ui.Painter, r ui.Rect) {
				if st != nil && !st.animatingOut {
					st.primaryBtnBounds = r
				}
			})
			allowBtn.Children(func() {
				ui.Text(c, primaryLabel).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
				agentRenderKeycap(c, dark, p, tones, "↩", true)
			})
		})
	})
}

func agentRecordAnsweredUserInput(sv *agentSessionView, req agentsvc.PendingRequest, answers map[string][]string, now time.Time) {
	if sv == nil {
		return
	}
	if sv.answeredUserInputs == nil {
		sv.answeredUserInputs = make(map[string]agentAnsweredUserInput)
	}
	sv.answeredUserInputs[req.ID] = agentAnsweredUserInput{
		Questions: req.Questions,
		Answers:   answers,
		At:        now,
		TurnID:    req.TurnID,
	}
	if len(sv.answeredUserInputs) > 64 {
		oldestID := ""
		var oldest time.Time
		for id, rec := range sv.answeredUserInputs {
			if oldestID == "" || rec.At.Before(oldest) {
				oldestID = id
				oldest = rec.At
			}
		}
		delete(sv.answeredUserInputs, oldestID)
	}
}

// renderAgentDockedUserInput docks the active user-input question card directly
// above the composer so it stays anchored and interactive without scrolling
// away in the transcript.
func (a *app) renderAgentDockedUserInput(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages, blk *UIBlock, pv *agentPaneView, sv *agentSessionView) {
	if a == nil || blk == nil || pv == nil {
		return
	}
	disableMotion := a.agentMotionDisabled(c) || c.Instant()
	var activeReq agentsvc.PendingRequest
	hasUserInput := false
	if sv != nil && len(sv.pendingRequests) > 0 {
		topReq := resolveAgentPendingRequestItemFallback(sv, sv.pendingRequests[0])
		if topReq.Kind == agentsvc.PendingRequestUserInput && len(topReq.Questions) > 0 {
			activeReq = topReq
			hasUserInput = true
		}
	}

	st := getAgentDeckUIState(a, blk.ID, true)
	if st == nil {
		return
	}

	if !hasUserInput {
		if disableMotion || st.uiSnap.ID == "" {
			st.uiSeenClosed = true
			st.uiSnap = agentsvc.PendingRequest{}
			st.uiAnimatingOut = false
			st.uiOpenPrimed = false
			st.uiLastH = 0
			return
		}
		st.uiAnimatingOut = true
		deck := ui.Column(c.Key("user-input-deck-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
		prog := a.agentProgress(deck, "user-input-deck-"+blk.ID, false, c)
		var inner ui.Element
		deck.Children(func() {
			inner = ui.Column(c.Key("user-input-deck-inner-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
			inner.Children(func() {
				a.renderAgentUserInputCard(c, t, p, tones, tx, blk, pv, sv, st, st.uiSnap, true, true)
			})
		})
		targetH := inner.LayoutBounds().H
		if targetH <= 0 {
			targetH = st.uiLastH
		}
		if prog <= 0.005 {
			deck.ClipY().Height(0).Opacity(0).IgnoreInput(true)
			st.uiSeenClosed = true
			st.uiSnap = agentsvc.PendingRequest{}
			st.uiAnimatingOut = false
			st.uiOpenPrimed = false
			st.uiLastH = 0
			c.Invalidate()
			return
		}
		deck.ClipY().Height(max(0, prog) * targetH).Opacity(max(0, min(1, prog))).IgnoreInput(true)
		return
	}

	if pv.reqActiveID != activeReq.ID {
		pv.clearRequestDraft()
		pv.reqActiveID = activeReq.ID
		pv.reqSubmitting = a.agent.reqInFlight != nil && a.agent.reqInFlight[activeReq.ID]
	}
	st.uiAnimatingOut = false
	st.uiSnap = cloneAgentPendingRequest(activeReq)

	deck := ui.Column(c.Key("user-input-deck-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
	var prog float32
	if disableMotion {
		st.uiOpenPrimed = true
		prog = deck.Jump("user-input-deck-"+blk.ID, 1)
	} else if st.uiSeenClosed && !st.uiOpenPrimed {
		st.uiOpenPrimed = true
		deck.Jump("user-input-deck-"+blk.ID, 0)
		prog = 0
		c.Invalidate()
	} else {
		st.uiOpenPrimed = true
		prog = a.agentProgress(deck, "user-input-deck-"+blk.ID, true, c)
	}

	var inner ui.Element
	deck.Children(func() {
		inner = ui.Column(c.Key("user-input-deck-inner-" + blk.ID)).FillWidth().MinWidth(0).Shrink(0)
		inner.Children(func() {
			a.renderAgentUserInputCard(c, t, p, tones, tx, blk, pv, sv, st, activeReq, disableMotion, false)
		})
	})

	if ih := inner.LayoutBounds().H; ih > 0 {
		st.uiLastH = ih
	}
	if !disableMotion && prog < 0.999 {
		targetH := inner.LayoutBounds().H
		if targetH <= 0 {
			targetH = st.uiLastH
		}
		deck.ClipY().Height(max(0, prog) * targetH).Opacity(max(0, min(1, prog)))
	}
}

func (a *app) renderAgentUserInputCard(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, sv *agentSessionView, st *agentDeckUIState,
	req agentsvc.PendingRequest, disableMotion, closing bool,
) {
	if pv.reqQuestionIdx < 0 {
		pv.reqQuestionIdx = 0
	} else if pv.reqQuestionIdx >= len(req.Questions) {
		pv.reqQuestionIdx = len(req.Questions) - 1
	}
	if pv.reqDraftAnswers == nil {
		pv.reqDraftAnswers = make(map[string][]string)
	}
	if pv.reqOtherSelected == nil {
		pv.reqOtherSelected = make(map[string]bool)
	}
	if pv.reqOtherText == nil {
		pv.reqOtherText = make(map[string]string)
	}
	surf := a.agentSurfaces(t, p)
	sessionID := firstNonEmpty(req.SessionID, blk.SessionID)
	submitting := closing || pv.reqSubmitting || (a.agent.reqInFlight != nil && a.agent.reqInFlight[req.ID])

	if !closing && !st.qAdvanceAt.IsZero() {
		if st.qAdvanceReqID != req.ID || st.qAdvanceFrom != pv.reqQuestionIdx {
			st.qAdvanceAt = time.Time{}
		} else if !c.Now().Before(st.qAdvanceAt) {
			st.qAdvanceAt = time.Time{}
			if pv.reqQuestionIdx < len(req.Questions)-1 {
				pv.reqQuestionIdx++
				st.wantFocusOther = false
			}
		} else {
			c.After(st.qAdvanceAt.Sub(c.Now()))
		}
	}

	q := req.Questions[pv.reqQuestionIdx]
	qIdx := pv.reqQuestionIdx
	lastQuestion := qIdx == len(req.Questions)-1
	if st.lastQReqID != req.ID {
		st.lastQReqID = req.ID
		st.lastQIdx = qIdx
		st.qStepDir = 1
		st.qSwitchAt = time.Time{}
	} else if st.lastQIdx != qIdx {
		if qIdx < st.lastQIdx {
			st.qStepDir = -1
		} else {
			st.qStepDir = 1
		}
		st.lastQIdx = qIdx
		if !disableMotion {
			st.qSwitchAt = c.Now()
		} else {
			st.qSwitchAt = time.Time{}
		}
	}
	qProg := float32(1)
	if !disableMotion && !st.qSwitchAt.IsZero() {
		raw := float32(c.Now().Sub(st.qSwitchAt).Seconds() / 0.2)
		if raw >= 1 {
			st.qSwitchAt = time.Time{}
		} else {
			qProg = agentMorphEase(raw)
			c.AnimationFrame()
		}
	}

	multi := agentQuestionMultiSelect(pv, q)
	selected := pv.reqDraftAnswers[q.ID]
	otherSelected := pv.reqOtherSelected[q.ID]
	otherText := strings.TrimSpace(pv.reqOtherText[q.ID])
	canSubmit := len(selected) > 0 || (otherSelected && otherText != "")

	submit := func(skip bool) {
		if submitting {
			return
		}
		st.cancelAgentQuestionAdvance()
		if skip {
			a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
				Action:             "cancel",
				HandlerAttribution: "user",
			})
			return
		}
		if !q.IsSecret && pv.reqOtherSelected[q.ID] {
			raw := pv.reqOtherText[q.ID]
			if prompt, sideChat := parseAgentSideChatCommand(raw); sideChat && a.agentSideChatDisabledReason(tx, blk) == "" {
				a.agentStartSideChatInternal(blk.ID, "", prompt, false, func() {
					if pv.reqOtherText[q.ID] == raw {
						delete(pv.reqOtherText, q.ID)
					}
				})
				return
			}
		}
		if !lastQuestion {
			pv.reqQuestionIdx++
			st.wantFocusOther = false
			return
		}
		answers := buildAgentUserInputAnswers(req, pv)
		agentRecordAnsweredUserInput(sv, req, answers, c.Now())
		st.triggerBurst(c, disableMotion)
		a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
			Action:             "accept",
			Answers:            answers,
			HandlerAttribution: "user",
		})
	}

	card := ui.Column(c.Key("inline-user-input-" + req.ID)).FillWidth().MinWidth(0).Gap(2).
		Padding(8, 6, 10, 6).Radius(16).
		Background(surf.PopoverBg).Border(0.75, tones.CardBorder).
		Shadow(0, 4, 18, 0, ui.RGBA(0, 0, 0, .07)).
		Focusable().Role(ui.RoleRegion).Label(tx.AgentAskingQuestions(len(req.Questions)))
	card.Children(func() {
		hdr := ui.Row(c.Key("inline-q-hdr-"+req.ID)).FillWidth().MinHeight(32).
			Padding(4, 8, 4, 8).Gap(6).AlignItems(ui.Center).MinWidth(0)
		hdr.Children(func() {
			infoIcon.standardView(c, tones.Secondary).Shrink(0)
			ui.Text(c, tx.AgentAskingQuestions(len(req.Questions))).FontSize(14).TextColor(p.Text).
				Grow(1).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
			if req.SubagentSessionID != "" || strings.TrimSpace(req.SubagentTitle) != "" {
				subTitle := firstNonEmptyString(strings.TrimSpace(req.SubagentTitle), tx.AgentSubagentLabel())
				badgeText := tx.AgentSubagentAttributionBadge(subTitle)
				if req.SubagentSessionID != "" {
					btn := ui.ButtonBase(c.Key("inline-q-subagent-"+req.ID)).Height(20).Padding(0, 7).
						Radius(99).Center().Label(badgeText).Tooltip(tx.AgentSubagentOpenHint()).
						Background(p.Accent.Alpha(0.12)).Border(0.5, p.Accent.Alpha(0.28))
					if btn.Hovered() {
						btn.Background(p.Accent.Alpha(0.20))
					}
					btn.Children(func() {
						ui.Text(c, badgeText).FontSize(10.5).FontWeight(500).TextColor(p.Accent).SingleLine()
					})
					btn.OnClick(func() {
						a.agentOpenSubagentPane(req.SubagentSessionID, blk.ID)
						c.Services().Invalidate()
					})
				} else {
					agentReqPillBadge(c, p.Accent.Alpha(0.12), p.Accent.Alpha(0.28), p.Accent, badgeText, false)
				}
			}
			if len(q.Options) > 1 {
				pillH := float32(20)
				if a.useTouchUI(c) {
					pillH = 34
				}
				pill := ui.ButtonBase(c.Key("inline-q-multi-"+req.ID+"-"+q.ID)).Height(pillH).Padding(0, 10).
					Radius(pillH / 2).Center().Label(tx.AgentMultiSelect()).Disabled(submitting)
				if multi {
					pill.Background(p.Accent.Alpha(0.16)).Border(0.5, p.Accent.Alpha(0.42))
				} else if pill.Pressed() {
					pill.Background(p.Pressed)
				} else if touchHover(c, pill) {
					pill.Background(p.Hover)
				}
				applyTouchPressScale(c, pill, 0.95, disableMotion)
				pill.Children(func() {
					color := tones.Secondary
					if multi {
						color = p.Accent
					}
					ui.Text(c, tx.AgentMultiSelect()).FontSize(11.5).FontWeight(500).TextColor(color).SingleLine()
				})
				pill.OnClick(func() {
					a.touchHapticSelection(c)
					next := !multi
					if pv.reqMultiSelect == nil {
						pv.reqMultiSelect = make(map[string]bool)
					}
					pv.reqMultiSelect[q.ID] = next
					if !next {
						if sel := pv.reqDraftAnswers[q.ID]; len(sel) > 1 {
							pv.reqDraftAnswers[q.ID] = sel[:1]
						}
					}
					st.cancelAgentQuestionAdvance()
				})
			}
			if len(req.Questions) > 1 {
				navSz := float32(20)
				if a.useTouchUI(c) {
					navSz = 36
				}
				prev := ui.ButtonBase(c.Key("inline-q-prev-"+req.ID)).Size(navSz, navSz).Radius(7).Center().
					Label(tx.AgentReqPrev()).Disabled(submitting || qIdx == 0)
				if prev.Pressed() {
					prev.Background(p.Pressed)
				} else if touchHover(c, prev) {
					prev.Background(p.Hover)
				}
				applyTouchPressScale(c, prev, 0.92, disableMotion)
				prev.Children(func() {
					renderAgentDisclosureChevron(c, 12, 1, 180, tones.Secondary)
				})
				prev.OnClick(func() {
					a.touchHapticSelection(c)
					st.cancelAgentQuestionAdvance()
					if pv.reqQuestionIdx > 0 {
						pv.reqQuestionIdx--
					}
				})
				applyNumericRollTransition(c, ui.Text(c, tx.AgentReqQueueBadge(qIdx+1, len(req.Questions))).FontSize(12).
					TextColor(tones.Secondary).FontFeatures("tnum").SingleLine().Shrink(0), false)
				next := ui.ButtonBase(c.Key("inline-q-next-"+req.ID)).Size(navSz, navSz).Radius(7).Center().
					Label(tx.AgentReqNext()).Disabled(submitting || lastQuestion)
				if next.Pressed() {
					next.Background(p.Pressed)
				} else if touchHover(c, next) {
					next.Background(p.Hover)
				}
				applyTouchPressScale(c, next, 0.92, disableMotion)
				next.Children(func() {
					renderAgentDisclosureChevron(c, 12, 1, 0, tones.Secondary)
				})
				next.OnClick(func() {
					a.touchHapticSelection(c)
					st.cancelAgentQuestionAdvance()
					if pv.reqQuestionIdx < len(req.Questions)-1 {
						pv.reqQuestionIdx++
					}
				})
			}
		})

		scrollMaxH := float32(240)
		if a.viewport.DockedComposer && a.viewport.IsCompactOrShort() {
			scrollMaxH = 160
			if a.viewport.KeyboardOpen {
				scrollMaxH = 120
			}
		}
		sc := ui.Scroll(c.Key("docked-q-scroll-"+req.ID+"-"+q.ID)).FillWidth().MaxHeight(scrollMaxH).
			TrackScroll(st.scrollForQuestions(req.ID+"-"+q.ID)).ScrollbarAxes(false, true).
			ScrollbarStyle(agentReqScrollbarStyle(tones)).MinWidth(0)
		sc.Children(func() {
			ui.Column(c.Key("docked-q-body-"+req.ID+"-"+q.ID)).FillWidth().MinWidth(0).Gap(3).Children(func() {
				qSlideX := float32(10) * (1 - qProg)
				if st.qStepDir < 0 {
					qSlideX = -qSlideX
				}
				if question := strings.TrimSpace(q.Question); question != "" {
					qEl := ui.Text(c, question).FontSize(14).TextColor(p.Text).FillWidth().MinWidth(0).
						Padding(2, 8, 2, 8)
					if qProg < 0.999 {
						qEl.Opacity(qProg).Translate(qSlideX, 0)
					}
				}

				rowH := a.touchControlSize(c, 28)
				if multi && rowH < 32 {
					rowH = 32
				}
				for i, opt := range q.Options {
					idx := i
					choice := opt
					sel := slices.Contains(selected, choice.Label)
					if !multi {
						sel = sel && !otherSelected
					}
					row := ui.ButtonBase(c.Key("inline-q-opt-"+req.ID+"-"+q.ID+"-"+strconv.Itoa(idx))).
						FillWidth().MinHeight(rowH).Padding(6, 10, 6, 8).Radius(10).Gap(8).
						AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).Label(choice.Label).Disabled(submitting)
					if row.Pressed() {
						row.Background(p.Pressed)
					} else if sel {
						row.Background(p.Hover).Border(0.75, tones.CardBorder)
					} else if touchHover(c, row) {
						row.Background(p.Hover)
					}
					applyTouchPressScale(c, row, 0.98, disableMotion)
					if qProg < 0.999 {
						row.Opacity(qProg).Translate(qSlideX, 0)
					}
					row.Children(func() {
						if multi {
							box := ui.Box(c).Size(16, 16).Radius(3).Center().Shrink(0)
							if sel {
								box.Background(p.Accent)
								box.Children(func() {
									checkIcon.standardView(c, p.AccentOnSolid)
								})
							} else {
								box.Border(1, tones.Tertiary.Alpha(0.55))
							}
						} else {
							badge := ui.Box(c).Size(18, 18).Radius(4).Background(tones.CardBorder).Center().Shrink(0)
							badge.Children(func() {
								ui.Text(c, strconv.Itoa(idx+1)).Font(a.monoFontFamily()).FontSize(11.5).
									TextColor(tones.Secondary).SingleLine()
							})
						}
						labelColor := tones.Secondary
						if sel {
							labelColor = p.Text
						}
						ui.Column(c.Key("inline-q-opt-text-" + req.ID + "-" + q.ID + "-" + strconv.Itoa(idx))).
							Grow(1).Shrink(1).MinWidth(0).Gap(1).Children(func() {
							ui.Text(c, choice.Label).FontSize(14).TextColor(labelColor).
								FillWidth().MinWidth(0).MaxLines(3).Ellipsis("…")
							if desc := strings.TrimSpace(choice.Description); desc != "" {
								ui.Text(c, desc).FontSize(12).TextColor(tones.Tertiary).
									FillWidth().MinWidth(0).MaxLines(2).Ellipsis("…")
							}
							if prev := strings.TrimSpace(choice.Preview); prev != "" {
								ui.Box(c).FillWidth().Padding(4, 7).Margin(2, 0, 0, 0).Radius(6).
									Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).Children(func() {
									ui.Text(c, prev).Font(a.monoFontFamily()).FontSize(11).TextColor(tones.Secondary).
										FillWidth().MinWidth(0).MaxLines(4).Ellipsis("…")
								})
							}
						})
					})
					row.OnClick(func() {
						a.touchHapticSelection(c)
						mods := row.ClickModifiers()
						multiToggle := multi || mods&ui.Cmd != 0
						st.cancelAgentQuestionAdvance()
						if multiToggle {
							if pv.reqMultiSelect == nil {
								pv.reqMultiSelect = make(map[string]bool)
							}
							pv.reqMultiSelect[q.ID] = true
							cur := append([]string(nil), pv.reqDraftAnswers[q.ID]...)
							if slices.Contains(cur, choice.Label) {
								cur = slices.DeleteFunc(cur, func(v string) bool { return v == choice.Label })
							} else {
								cur = append(cur, choice.Label)
							}
							pv.reqDraftAnswers[q.ID] = cur
						} else {
							pv.reqOtherSelected[q.ID] = false
							pv.reqDraftAnswers[q.ID] = []string{choice.Label}
							st.scheduleAgentQuestionAdvance(c, pv, req, qIdx, disableMotion)
						}
						st.qFocusReqID = req.ID
						st.qFocusIdx = idx
					})
				}

				if q.IsOther || q.IsSecret || len(q.Options) == 0 {
					otherH := float32(28)
					if multi {
						otherH = 32
					}
					otherRow := ui.Row(c.Key("inline-q-other-row-"+req.ID+"-"+q.ID)).FillWidth().MinHeight(otherH).
						Padding(4, 8, 4, 6).Radius(8).Gap(8).AlignItems(ui.Center).MinWidth(0)
					if otherSelected {
						otherRow.Background(p.Hover).Border(0.75, tones.CardBorder)
					} else if otherRow.Hovered() {
						otherRow.Background(p.Hover)
					}
					if qProg < 0.999 {
						otherRow.Opacity(qProg).Translate(qSlideX, 0)
					}
					otherRow.Children(func() {
						if q.IsSecret && len(q.Options) == 0 {
							ui.Box(c).Size(16, 16).Center().Shrink(0).Children(func() {
								agentShieldReadIcon.standardView(c, tones.Secondary)
							})
						} else {
							ui.Box(c).Size(16, 16).Center().Shrink(0).Children(func() {
								agentSquarePenIcon.standardView(c, tones.Secondary)
							})
						}
						val := pv.reqOtherText[q.ID]
						placeholder := tx.AgentOtherAnswer()
						if q.IsSecret {
							placeholder = tx.AgentReqSecretPlaceholder()
						}
						in := ui.TextInputBase(c.Key("inline-q-other-"+req.ID+"-"+q.ID), &val).
							Bind(&st.otherInputHandle).Grow(1).MinWidth(0).FontSize(14).TextColor(p.Text).
							Placeholder(placeholder).PlaceholderColor(tones.Tertiary).
							Label(placeholder)
						if q.IsSecret {
							in.Password()
						}
						if st.wantFocusOther {
							st.wantFocusOther = false
							st.otherInputHandle.Focus(c)
						}
						in.OnChange(func() {
							pv.reqOtherText[q.ID] = val
							if strings.TrimSpace(val) != "" {
								pv.reqOtherSelected[q.ID] = true
								if !multi {
									pv.reqDraftAnswers[q.ID] = nil
								}
							}
						})
						in.OnSubmit(func() {
							pv.reqOtherText[q.ID] = val
							if strings.TrimSpace(val) != "" {
								pv.reqOtherSelected[q.ID] = true
								if !multi {
									pv.reqDraftAnswers[q.ID] = nil
								}
							}
							submit(false)
						})
					})
				}
			})
		})

		btnH := a.touchControlSize(c, 28)
		footer := ui.Row(c.Key("inline-q-footer-"+req.ID)).FillWidth().Padding(4, 8, 0, 8).
			Gap(6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Wrap().MinWidth(0)
		footer.Children(func() {
			skip := ui.ButtonBase(c.Key("inline-q-skip-"+req.ID)).MinHeight(btnH).Padding(0, 12).Radius(8).
				Center().Label(tx.AgentSkip()).Disabled(submitting)
			if submitting {
				skip.Opacity(0.5)
			}
			if skip.Pressed() {
				skip.Background(p.Pressed)
			} else if touchHover(c, skip) {
				skip.Background(p.Hover)
			}
			applyTouchPressScale(c, skip, 0.95, disableMotion)
			skip.Children(func() {
				ui.Text(c, tx.AgentSkip()).FontSize(14).TextColor(tones.Secondary).SingleLine()
			})
			skip.OnClick(func() {
				a.touchHapticLight(c)
				submit(true)
			})

			primaryLabel := tx.AgentContinue()
			if lastQuestion {
				primaryLabel = tx.AgentSubmit()
			}
			primary := ui.ButtonBase(c.Key("inline-q-submit-"+req.ID)).MinHeight(btnH).Padding(0, 14).Radius(8).
				Gap(5).Center().Label(primaryLabel).Disabled(submitting || !canSubmit)
			if primary.Pressed() && !submitting && canSubmit {
				primary.Background(p.Accent.Alpha(0.84))
			} else {
				primary.Background(p.Accent)
			}
			if submitting || !canSubmit {
				primary.Opacity(0.5)
			} else {
				applyTouchPressScale(c, primary, 0.95, disableMotion)
			}
			primary.Draw(func(_ *ui.Painter, r ui.Rect) {
				if st != nil && !closing {
					st.primaryBtnBounds = r
				}
			})
			primary.Children(func() {
				ui.Text(c, primaryLabel).FontSize(14).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
				agentRenderKeycap(c, t.Dark, p, tones, "↩", true)
			})
			primary.OnClick(func() {
				a.touchHapticSuccess(c)
				submit(false)
			})
		})
	})
	if !closing {
		a.bindAgentPendingRequestShortcuts(c, blk, pv, st, req, card, false)
	}
}

// renderCodexAnsweredUserInputs renders the completed question cards under the
// turn that produced them. The card stays in the timeline after the request is
// answered, matching the source app's "Asked N questions" treatment.
func (a *app) renderAgentAnsweredUserInputs(c *ui.Context, p uiPalette, tones agentTones, tx locales.Messages, sv *agentSessionView, turnID string, seen map[string]bool) {
	if sv == nil || len(sv.answeredUserInputs) == 0 {
		return
	}
	type record struct {
		id  string
		rec agentAnsweredUserInput
	}
	var records []record
	for id, rec := range sv.answeredUserInputs {
		if seen[id] {
			continue
		}
		if turnID != "" && rec.TurnID != turnID {
			continue
		}
		records = append(records, record{id: id, rec: rec})
	}
	if len(records) == 0 {
		return
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].rec.At.Before(records[j].rec.At)
	})
	for _, item := range records {
		seen[item.id] = true
		rec := item.rec
		ui.Column(c.Key("answered-input-" + item.id)).FillWidth().MinWidth(0).Children(func() {
			card := ui.Column(c).FillWidth().MinWidth(0).Radius(12).
				Border(0.75, tones.CardBorder).Background(tones.CardBg).Clip()
			card.Children(func() {
				hdr := ui.Row(c.Key("answered-input-hdr-"+item.id)).FillWidth().
					Padding(6, 10, 6, 10).Gap(6).AlignItems(ui.Center).MinWidth(0)
				hdr.Children(func() {
					infoIcon.standardView(c, tones.Secondary).Shrink(0)
					ui.Text(c, tx.AgentAskedQuestions(len(rec.Questions))).FontSize(12).
						TextColor(tones.Secondary).SingleLine()
				})
				for i, q := range rec.Questions {
					if i > 0 {
						ui.Box(c).Height(0.5).FillWidth().Background(tones.CardBorder)
					}
					entry := ui.Column(c.Key("answered-input-entry-"+item.id+"-"+strconv.Itoa(i))).
						FillWidth().Padding(6, 10, 6, 10).Gap(3).MinWidth(0)
					entry.Children(func() {
						if question := strings.TrimSpace(q.Question); question != "" {
							ui.Text(c, question).FontSize(12).TextColor(tones.Secondary).
								FillWidth().MinWidth(0).MaxLines(2).Ellipsis("…")
						}
						answers := rec.Answers[q.ID]
						switch {
						case q.IsSecret:
							ui.Text(c, "••••••").FontSize(14).TextColor(p.Text).SingleLine()
						case len(answers) == 0:
							ui.Text(c, tx.AgentSkipped()).FontSize(14).TextColor(tones.Tertiary).SingleLine()
						default:
							ui.Text(c, strings.Join(answers, ", ")).FontSize(14).TextColor(p.Text).
								FillWidth().MinWidth(0).MaxLines(3).Ellipsis("…")
							for _, ans := range answers {
								for _, opt := range q.Options {
									if opt.Label == ans && strings.TrimSpace(opt.Preview) != "" {
										ui.Box(c).FillWidth().Padding(4, 7).Margin(2, 0, 0, 0).Radius(6).
											Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).Children(func() {
											ui.Text(c, strings.TrimSpace(opt.Preview)).Font(a.monoFontFamily()).FontSize(11).TextColor(tones.Secondary).
												FillWidth().MinWidth(0).MaxLines(4).Ellipsis("…")
										})
										break
									}
								}
							}
						}
					})
				}
			})
		})
	}
}

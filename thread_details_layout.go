package main

import (
	"kong/internal/agentproto"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

const (
	// Aligned with T3 Code's threadDetailsCardLayout.ts and chatCanvasLayout.ts.
	threadDetailsCardGap         = float32(12)
	threadDetailsCardWidth       = float32(280)
	threadDetailsCardClearance   = float32(32)
	threadDetailsCardMinHeight   = float32(160)
	threadDetailsMinChatWidth    = float32(640)
	threadDetailsChatLanePadding = float32(16)

	// Aligned with T3 Code's ThreadRelationshipsControl.tsx.
	threadLineageInitialCount  = 6
	threadLineagePageCount     = 12
	threadLineageMaxListHeight = float32(216) // 13.5rem
)

type threadDetailsDensity string

const (
	tdDensityFull      threadDetailsDensity = "full"
	tdDensityCompact   threadDetailsDensity = "compact"
	tdDensityEssential threadDetailsDensity = "essential"
)

type threadDetailsCardPlacement struct {
	X      float32
	Right  float32
	Y      float32
	Width  float32
	Height float32
}

type chatCanvasLane struct {
	Left       float32
	Width      float32
	InsetStart float32
	InsetEnd   float32
}

// resolveThreadDetailsCardLayout mirrors T3 Code's resolveThreadDetailsCardLayout:
// inline placement is allowed only when the canvas can hold both the 280px card
// and a readable chat column (minChatWidth) with clearance, plus at least 160px height.
// Otherwise the card switches to popover mode anchored to the header toggle button.
func resolveThreadDetailsCardLayout(
	paneW, paneH, padding, minChatWidth, topInset float32,
) (threadDetailsCardPlacement, bool) {
	if paneW <= 0 {
		return threadDetailsCardPlacement{}, false
	}
	gap := threadDetailsCardGap
	width := threadDetailsCardWidth
	x := paneW - width - gap
	if paneW-width-gap-threadDetailsCardClearance-padding < minChatWidth {
		return threadDetailsCardPlacement{}, false
	}
	y := gap + max(float32(0), topInset)
	height := float32(520)
	if paneH > 0 {
		height = paneH - y - gap
	}
	if height < threadDetailsCardMinHeight {
		return threadDetailsCardPlacement{}, false
	}
	return threadDetailsCardPlacement{
		X:      x,
		Right:  gap,
		Y:      y,
		Width:  width,
		Height: height,
	}, true
}

// resolveChatCanvasLayout mirrors T3 Code's resolveChatCanvasLayout:
// when an inline details card is open, the chat timeline and floating composer stay
// centered while they clear the card, then shift smoothly left (via InsetEnd) and
// finally narrow down to minChatWidth so they never overlap the floating card.
func resolveChatCanvasLayout(
	paneW, padding, maxChatWidth float32,
	inlineCard *threadDetailsCardPlacement,
) chatCanvasLane {
	if paneW <= 0 {
		return chatCanvasLane{}
	}
	centeredWidth := max(float32(0), min(maxChatWidth, paneW-padding*2))
	laneRight := paneW - padding
	if inlineCard != nil {
		laneRight = inlineCard.X - threadDetailsCardClearance
	}
	normalWidth := max(float32(0), min(centeredWidth, laneRight-padding))
	canvasCenterLeft := (paneW - normalWidth) / 2
	normalLeft := max(padding, min(canvasCenterLeft, laneRight-normalWidth))
	insetEnd := max(float32(0), paneW-normalLeft*2-normalWidth)
	return chatCanvasLane{
		Left:       normalLeft,
		Width:      normalWidth,
		InsetStart: 0,
		InsetEnd:   insetEnd,
	}
}

// resolveThreadDetailsCardDensity mirrors T3 Code's resolveThreadDetailsCardDensity.
func resolveThreadDetailsCardDensity(availH, fullH, compactH float32) threadDetailsDensity {
	if fullH <= 0 || fullH <= availH {
		return tdDensityFull
	}
	if compactH <= 0 || compactH <= availH {
		return tdDensityCompact
	}
	return tdDensityEssential
}

func resolveThreadLineageWindow(total, visibleCount int) (shown, hidden int) {
	if total <= 0 {
		return 0, 0
	}
	if visibleCount <= 0 {
		visibleCount = threadLineageInitialCount
	}
	if visibleCount >= total {
		return total, 0
	}
	return visibleCount, total - visibleCount
}

func isFinishedThreadSubagentStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case agentproto.SubagentStatusCompleted,
		agentproto.SubagentStatusFailed,
		"error",
		"cancelled",
		agentproto.SubagentStatusInterrupted,
		"idle":
		return true
	default:
		return false
	}
}

func (a *app) chatPaneDimensions(c *ui.Context, blk *UIBlock, pv *agentPaneView, paneW float32) (float32, float32) {
	w := paneW
	if w <= 0 && blk != nil && blk.lastBounds.W > 0 {
		w = blk.lastBounds.W
	}
	if w <= 0 && c != nil {
		w = a.estimatedCanvasWidth(c)
	}
	var h float32
	if pv != nil && pv.tdLayout.chatPaneBounds.H > 0 {
		h = pv.tdLayout.chatPaneBounds.H
	} else if blk != nil && blk.lastBounds.H > 0 {
		// Subtract approximate pane header height when only full leaf bounds are available.
		h = max(0, blk.lastBounds.H-36)
	} else if c != nil {
		_, winH := c.Size()
		if winH > 0 {
			h = max(0, winH-72)
		}
	}
	if a != nil && a.viewport.KeyboardOpen && a.viewport.UsableH > 0 {
		kbAvail := max(float32(0), a.viewport.UsableH-a.viewport.IMEHeight-48)
		if h <= 0 || kbAvail < h {
			h = kbAvail
		}
	}
	return w, h
}

func (a *app) canShowThreadDetailsForBlock(blk *UIBlock) bool {
	if a == nil || blk == nil || blk.Kind != blockKindAgentChat || a.isCompanionBlock(blk) {
		return false
	}
	_, _, proj, hasProj := a.agentBlockEffectiveServerAndRoot(blk)
	if hasProj && proj.IsCreation() {
		return false
	}
	return true
}

func (a *app) resolveInlineThreadDetailsPlacement(
	c *ui.Context, blk *UIBlock, pv *agentPaneView, paneW float32,
) (threadDetailsCardPlacement, bool) {
	if !a.canShowThreadDetailsForBlock(blk) || a.compactNavA.compactWorkspace || a.compactNavA.phoneWorkspace {
		return threadDetailsCardPlacement{}, false
	}
	if c != nil && kit.IsPhoneWorkspace(c) {
		return threadDetailsCardPlacement{}, false
	}
	// On touch/mobile devices (e.g. iPad with software keyboard open), yield inline
	// placement so the docked composer and keyboard always keep full unobstructed width.
	if a.viewport.KeyboardOpen && (!a.isDesktopPlatform() || (c != nil && a.useTouchUI(c))) {
		return threadDetailsCardPlacement{}, false
	}
	w, h := a.chatPaneDimensions(c, blk, pv, paneW)
	return resolveThreadDetailsCardLayout(w, h, threadDetailsChatLanePadding, threadDetailsMinChatWidth, 0)
}

func (a *app) resolveAgentChatLane(
	c *ui.Context, blk *UIBlock, pv *agentPaneView, paneW, sidePad, maxChatW float32,
) chatCanvasLane {
	w, _ := a.chatPaneDimensions(c, blk, pv, paneW)
	var inlineCard *threadDetailsCardPlacement
	if a != nil && a.prefs.Interface.ThreadDetailsOpen {
		if placement, ok := a.resolveInlineThreadDetailsPlacement(c, blk, pv, w); ok {
			inlineCard = &placement
		}
	}
	return resolveChatCanvasLayout(w, sidePad, maxChatW, inlineCard)
}

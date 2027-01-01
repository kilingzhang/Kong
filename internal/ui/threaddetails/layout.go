package threaddetails

import (
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"strings"

	"github.com/egoist/mygo/ui"
)

const (
	// Aligned with T3 Code's threadDetailsCardLayout.ts and chatCanvasLayout.ts.
	CardGap         = float32(12)
	CardWidth       = float32(280)
	CardClearance   = float32(32)
	CardMinHeight   = float32(160)
	MinChatWidth    = float32(640)
	ChatLanePadding = float32(16)

	// Aligned with T3 Code's ThreadRelationshipsControl.tsx.
	LineageInitialCount  = 6
	LineagePageCount     = 12
	LineageMaxListHeight = float32(216) // 13.5rem
)

// Density identifies the responsive density tier of a thread-details card.
type Density string

const (
	DensityFull      Density = "full"
	DensityCompact   Density = "compact"
	DensityEssential Density = "essential"
)

// CardPlacement holds the inline floating card coordinates within a chat pane.
type CardPlacement struct {
	X      float32
	Right  float32
	Y      float32
	Width  float32
	Height float32
}

// ChatCanvasLane describes horizontal chat timeline/composer clearance around an inline card.
type ChatCanvasLane = kit.ChatCanvasLane

// ResolveCardLayout determines whether the thread-details card fits inline beside the chat lane.
func ResolveCardLayout(
	paneW, paneH, padding, minChatWidth, topInset float32,
) (CardPlacement, bool) {
	if paneW <= 0 {
		return CardPlacement{}, false
	}
	gap := CardGap
	width := CardWidth
	x := paneW - width - gap
	if paneW-width-gap-CardClearance-padding < minChatWidth {
		return CardPlacement{}, false
	}
	y := gap + max(float32(0), topInset)
	height := float32(520)
	if paneH > 0 {
		height = paneH - y - gap
	}
	if height < CardMinHeight {
		return CardPlacement{}, false
	}
	return CardPlacement{
		X:      x,
		Right:  gap,
		Y:      y,
		Width:  width,
		Height: height,
	}, true
}

// ResolveChatCanvasLayout centers the chat column when it clears the card and shifts/narrows smoothly otherwise.
func ResolveChatCanvasLayout(
	paneW, padding, maxChatWidth float32,
	inlineCard *CardPlacement,
) ChatCanvasLane {
	if paneW <= 0 {
		return ChatCanvasLane{}
	}
	centeredWidth := max(float32(0), min(maxChatWidth, paneW-padding*2))
	laneRight := paneW - padding
	if inlineCard != nil {
		laneRight = inlineCard.X - CardClearance
	}
	normalWidth := max(float32(0), min(centeredWidth, laneRight-padding))
	canvasCenterLeft := (paneW - normalWidth) / 2
	normalLeft := max(padding, min(canvasCenterLeft, laneRight-normalWidth))
	insetEnd := max(float32(0), paneW-normalLeft*2-normalWidth)
	return ChatCanvasLane{
		Left:       normalLeft,
		Width:      normalWidth,
		InsetStart: 0,
		InsetEnd:   insetEnd,
	}
}

// ResolveCardDensity selects full, compact, or essential card density for available height.
func ResolveCardDensity(availH, fullH, compactH float32) Density {
	if fullH <= 0 || fullH <= availH {
		return DensityFull
	}
	if compactH <= 0 || compactH <= availH {
		return DensityCompact
	}
	return DensityEssential
}

// ResolveLineageWindow computes the visible item count and hidden remainder for paginated lineage lists.
func ResolveLineageWindow(total, visibleCount int) (shown, hidden int) {
	if total <= 0 {
		return 0, 0
	}
	if visibleCount <= 0 {
		visibleCount = LineageInitialCount
	}
	if visibleCount >= total {
		return total, 0
	}
	return visibleCount, total - visibleCount
}

// IsFinishedSubagentStatus reports whether a subagent status belongs in the settled Previous agents section.
func IsFinishedSubagentStatus(status string) bool {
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

func (ctrl *Controller) chatPaneDimensions(blk BlockRef, st PaneState, paneW float32) (float32, float32) {
	w := paneW
	if w <= 0 {
		w = ctrl.host.EstimatedCanvasWidth()
	}
	h := st.Layout.ChatPane.Get().Height
	if h <= 0 {
		h = max(0, ui.Current().Size().Get().Height-72)
	}
	kbOpen, usableH, imeH, _ := ctrl.host.ViewportKeyboardState()
	if kbOpen && usableH > 0 {
		kbAvail := max(float32(0), usableH-imeH-48)
		if h <= 0 || kbAvail < h {
			h = kbAvail
		}
	}
	return w, h
}

// ResolveInlinePlacement checks viewport and block constraints and returns inline placement when permitted.
func (ctrl *Controller) ResolveInlinePlacement(
	blk BlockRef, st PaneState, paneW float32,
) (CardPlacement, bool) {
	if ctrl.host == nil || !ctrl.host.CanShowThreadDetails(blk.ID) || ctrl.host.IsCompactOrPhoneWorkspace() || kit.IsPhoneWorkspace() {
		return CardPlacement{}, false
	}
	kbOpen, _, _, _ := ctrl.host.ViewportKeyboardState()
	if kbOpen && (!ctrl.host.IsDesktopPlatform() || kit.UsesTouchControls()) {
		return CardPlacement{}, false
	}
	w, h := ctrl.chatPaneDimensions(blk, st, paneW)
	return ResolveCardLayout(w, h, ChatLanePadding, MinChatWidth, 0)
}

// ResolveChatLane resolves horizontal clearance and insets for the chat timeline and composer.
func (ctrl *Controller) ResolveChatLane(
	blk BlockRef, st PaneState, paneW, sidePad, maxChatW float32,
) ChatCanvasLane {
	w, _ := ctrl.chatPaneDimensions(blk, st, paneW)
	var inlineCard *CardPlacement
	if ctrl.host != nil && ctrl.host.ThreadDetailsOpen() {
		if placement, ok := ctrl.ResolveInlinePlacement(blk, st, w); ok {
			inlineCard = &placement
		}
	}
	padding := sidePad
	if ctrl.host != nil && ctrl.host.IsDesktopPlatform() {
		gutter := min(w*0.05, kit.Metrics(true).ContentInset)
		if inlineCard != nil {
			// Keep the reading column usable at the inline card's minimum width.
			gutter = min(gutter, inlineCard.X-CardClearance-MinChatWidth)
		}
		padding = max(sidePad, gutter)
	}
	lane := ResolveChatCanvasLayout(w, padding, maxChatW, inlineCard)
	// The timeline and composer already apply their own base padding.
	extra := padding - sidePad
	lane.InsetStart += extra
	lane.InsetEnd += extra
	return lane
}

package chat

import (
	"math"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// composerRow is what the buttons under the text give up for one another on a
// phone. The row cuts off what does not fit, and on its right is what sends the
// message: so something else gives way first.
type composerRow struct {
	startersAway bool // a Workflow and a hive start from the + button
	attachAway   bool // files and photos are attached from the + button
	voiceAway    bool // the keyboard of the phone has its own microphone
	wordless     bool // Queue, Steer, Use suggestion and Workflow show their icon only
}

// composerRoomy reports whether the row has room for words. A window of a
// computer that is as narrow as a phone has the row of a phone.
func (a *Controller) composerRoomy(c *ui.Context) bool {
	return a.Host.IsDesktopPlatform() && !kit.IsPhoneWorkspace(c)
}

func (a *Controller) composerRowGap(c *ui.Context) float32 {
	if kit.IsPhoneWorkspace(c) {
		return 4 // the buttons reach further than they look
	}
	return 6
}

// composerButtonSizes are the height of what sends the message and the size of
// the buttons beside it, smaller where the keyboard or the interface scale
// leaves little room.
func composerButtonSizes(c *ui.Context, shortKB, compactKB bool) (bar, icon float32) {
	bar, icon = kit.WorkspaceControlSize(c, 30), kit.WorkspaceControlSize(c, 28)
	if shortKB {
		bar, icon = 32, 34
	} else if compactKB {
		bar, icon = 40, 40
	}
	if kit.ScaledUpPhone(c) {
		bar, icon = min(bar, 36), min(icon, 34)
	}
	return bar, icon
}

// fitComposerRow picks the fullest row that fits in bar. icons counts the
// buttons it holds besides the starters and the actions.
func (a *Controller) fitComposerRow(c *ui.Context, fc *composerRenderCtx, bar ui.Element, gap float32, icons int) composerRow {
	if a.composerRoomy(c) || !a.Host.UseTouchUI(c) {
		return composerRow{}
	}
	width := bar.LayoutBounds().W
	bar.Draw(func(_ *ui.Painter, r ui.Rect) {
		if r.W != width { // it was as wide as this in the last frame only
			c.Invalidate()
		}
	})
	if width <= 0 { // not laid out yet
		winW, _ := c.Size()
		width = winW - 2*kit.MinTouchTarget
	}
	rows := []composerRow{{}, {startersAway: true}, {startersAway: true, wordless: true}, {startersAway: true, wordless: true, attachAway: true}}
	if fc.vpFlags.shortKB {
		rows = append(rows, composerRow{startersAway: true, wordless: true, attachAway: true, voiceAway: true})
	}
	switch {
	case fc.takesOver(): // what is on names itself, and shortens
		rows = []composerRow{{}, {attachAway: !fc.hive.on}}
	case fc.isDraft: // it shows what a chat can start as as long as it can
		rows[1] = composerRow{wordless: true}
	}
	for _, row := range rows {
		w := float32(icons) * (fc.iconTarget + gap)
		for _, away := range []bool{row.attachAway, row.voiceAway} {
			if away {
				w -= fc.iconTarget + gap
			}
		}
		if fc.takesOver() {
			w += gap + composerTakesOverW
		} else if !row.startersAway {
			for _, s := range a.composerStarters(fc) {
				w += gap + max(fc.iconTarget, a.composerStarterWord(c, fc, s, row.wordless))
			}
		}
		// The empty middle has a gap on both sides.
		if w+gap+a.composerActionsWidth(c, fc, gap, row.wordless) <= width {
			return row
		}
	}
	return rows[len(rows)-1]
}

// composerTakesOverW is what the button of a Workflow or a hive that is on needs
// at least: its icon, the arrow of its menu and some of its name.
const composerTakesOverW = 96

// composerStarter is another way to send the message than to one agent.
type composerStarter struct {
	key, label string
	icon       kit.IconRef
	run        func()
}

func (a *Controller) composerStarters(fc *composerRenderCtx) []composerStarter {
	var out []composerStarter
	if fc.flow.can {
		out = append(out, composerStarter{"flow", fc.Tx.FlowTitle(), kit.WorkflowIcon, func() { a.putFlowOn(fc.Blk, fc.Pv) }})
	}
	if fc.hive.can {
		out = append(out, composerStarter{"hive", fc.Tx.RoomOpenTitle(), kit.AgentCollabIcon, func() { a.toggleHive(fc.Blk, fc.Pv, fc.hive.at) }})
	}
	return out
}

// A new chat names the Workflow beside its icon.
const composerStarterPadX, composerStarterWordGap = 2, 4

func (a *Controller) composerStarterWord(c *ui.Context, fc *composerRenderCtx, s composerStarter, wordless bool) float32 {
	if !fc.isDraft || wordless || s.key != "flow" {
		return 0
	}
	w, _ := c.MeasureText(0, ui.Span{Text: s.label, Size: kit.FontLabel, Weight: kit.WeightMedium})
	return 2*composerStarterPadX + kit.UIIconSize + composerStarterWordGap + ceil32(w)
}

// composerActionsWidth is how wide renderComposerPrimaryAction draws.
func (a *Controller) composerActionsWidth(c *ui.Context, fc *composerRenderCtx, gap float32, wordless bool) float32 {
	size, hasContent := fc.barHeight, agentHasSendableContent(fc.Pv)
	w := size
	if fc.chatMenu(a) != nil && (hasContent || fc.Running) {
		w += size + gap
	}
	switch {
	case fc.Running:
		if hasContent && !fc.Pv.Creating.CreatingSession {
			look := a.touchFollowUp(size, wordless)
			label, _, _ := a.agentFollowUp(fc.Tx, fc.Blk)
			w += look.gap + look.width(c, label)
		}
	case fc.offeredSuggestion != "":
		chip := composerSuggestionChipHeight(c, size)
		accept := chip
		if !wordless {
			accept = composerSuggestionAcceptWidth(c, fc.Tx)
		}
		w += accept + gap + chip + gap
	}
	return w
}

// touchFollowUpLook is the button that queues or steers a message under a
// finger, beside Stop.
type touchFollowUpLook struct {
	size, gap, padX float32
	wordless        bool
}

const touchFollowUpWordGap = 5

func (a *Controller) touchFollowUp(size float32, wordless bool) touchFollowUpLook {
	if a.Host.Viewport().IsShort() && a.Host.Viewport().KeyboardOpen {
		return touchFollowUpLook{size: size, gap: 8, padX: 11, wordless: wordless}
	}
	return touchFollowUpLook{size: size, gap: 10, padX: 13, wordless: wordless}
}

func (l touchFollowUpLook) width(c *ui.Context, label string) float32 {
	if l.wordless {
		return l.size
	}
	w, _ := c.MeasureText(0, ui.Span{Text: label, Size: kit.FontBody, Weight: kit.WeightStrong})
	return max(l.size, 2*l.padX+kit.UIIconSize+touchFollowUpWordGap+ceil32(w))
}

func ceil32(v float32) float32 { return float32(math.Ceil(float64(v))) }

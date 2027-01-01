package chat

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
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
func (a *Controller) composerRoomy() bool {
	return a.Host.IsDesktopPlatform() && !kit.IsPhoneWorkspace()
}

func composerRowGap() float32 {
	if kit.IsPhoneWorkspace() {
		return 4 // the buttons reach further than they look
	}
	return 6
}

// composerButtonSizes are the height of what sends the message and the size of
// the buttons beside it, smaller where the keyboard or the interface scale
// leaves little room.
func composerButtonSizes(short, compact bool) (bar, icon float32) {
	bar, icon = kit.WorkspaceControlSize(30), kit.WorkspaceControlSize(28)
	if short {
		bar, icon = 32, 34
	} else if compact {
		bar, icon = 40, 40
	}
	if kit.ScaledUpPhone() {
		bar, icon = min(bar, 36), min(icon, 34)
	}
	return bar, icon
}

// composerFits tells the fullest row that fits in room. icons counts the
// buttons it holds besides the starters and the actions.
func (b composer) composerFits(room func() float32, icons func() int) func() composerRow {
	if b.composerRoomy() || !kit.UsesTouchControls() {
		return live.Just(composerRow{})
	}
	return live.Of(func() composerRow { return b.fitRow(room(), icons()) })
}

func (b composer) fitRow(width float32, icons int) composerRow {
	n, gap := b.now, composerRowGap()
	if width <= 0 { // not laid out yet
		width = n.View.WindowW - 2*kit.MinTouchTarget
	}
	rows := []composerRow{{}, {startersAway: true}, {startersAway: true, wordless: true}, {startersAway: true, wordless: true, attachAway: true}}
	if n.Short {
		rows = append(rows, composerRow{startersAway: true, wordless: true, attachAway: true, voiceAway: true})
	}
	switch {
	case b.takesOver(): // what is on names itself, and shortens
		rows = []composerRow{{}, {attachAway: !n.Hive.on}}
	case b.Draft: // it shows what a chat can start as as long as it can
		rows[1] = composerRow{wordless: true}
	}
	for _, row := range rows {
		w := float32(icons) * (n.Icon + gap)
		for _, away := range []bool{row.attachAway, row.voiceAway} {
			if away {
				w -= n.Icon + gap
			}
		}
		if b.takesOver() {
			w += gap + composerTakesOverW
		} else if !row.startersAway {
			for _, start := range b.composerStarters() {
				w += gap + max(n.Icon, b.starterWord(start, row.wordless))
			}
		}
		// The empty middle has a gap on both sides.
		if w+gap+b.actionsWidth(gap, row.wordless) <= width {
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

func (b composer) composerStarters() []composerStarter {
	var out []composerStarter
	if b.now.Flow.can {
		out = append(out, composerStarter{"flow", b.Tx.FlowTitle(), kit.WorkflowIcon, func() { b.putFlowOn(b.Blk, b.Pv) }})
	}
	if b.now.Hive.can {
		out = append(out, composerStarter{"hive", b.Tx.RoomOpenTitle(), kit.AgentCollabIcon, func() { b.toggleHive(b.Blk, b.Pv, b.now.Hive.at) }})
	}
	return out
}

// A new chat names the Workflow beside its icon.
const composerStarterPadX, composerStarterWordGap = 2, 4

func (b composer) starterWord(start composerStarter, wordless bool) float32 {
	if !b.Draft || wordless || start.key != "flow" {
		return 0
	}
	return 2*composerStarterPadX + kit.UIIconSize + composerStarterWordGap + wordWidth(start.label, kit.FontLabel, kit.WeightMedium)
}

// wordWidth is how wide text is, in whole units.
func wordWidth(text string, size float32, weight s.Weight) float32 {
	w := ui.ShapeText(text, s.Of(s.FontSize(size), s.FontWeight(weight)), 0).Width
	return float32(math.Ceil(float64(w)))
}

// actionsWidth is how wide what sends the message is.
func (b composer) actionsWidth(gap float32, wordless bool) float32 {
	size, written := b.now.Bar, agentHasSendableContent(b.Pv)
	w := size
	if b.hasChatMenu() && (written || b.now.Running) {
		w += size + gap
	}
	switch {
	case b.now.Running:
		if written && !b.Pv.Creating.CreatingSession {
			look := b.touchFollowUp(size, wordless)
			label, _, _ := b.agentFollowUp(b.Blk)
			w += look.gap + look.width(label)
		}
	case b.now.Suggestion != "":
		chip := suggestionChipHeight(size)
		accept := chip
		if !wordless {
			accept = suggestionAcceptWidth(b.Tx)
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
	if vp := a.Host.Viewport(); vp.IsShort() && vp.KeyboardOpen {
		return touchFollowUpLook{size: size, gap: 8, padX: 11, wordless: wordless}
	}
	return touchFollowUpLook{size: size, gap: 10, padX: 13, wordless: wordless}
}

func (l touchFollowUpLook) width(label string) float32 {
	if l.wordless {
		return l.size
	}
	return max(l.size, 2*l.padX+kit.UIIconSize+touchFollowUpWordGap+wordWidth(label, kit.FontBody, kit.WeightStrong))
}

const composerSuggestionPadX = 10

// suggestionChipHeight is how tall the suggestion buttons look next to buttons
// of actionHeight.
func suggestionChipHeight(actionHeight float32) float32 {
	if kit.UsesTouchControls() {
		return max(26, min(actionHeight-4, 30))
	}
	return 22
}

// suggestionAcceptWidth is how wide the button that takes the suggestion is
// under a finger.
func suggestionAcceptWidth(tx locales.Messages) float32 {
	return wordWidth(tx.AgentPromptSuggestionTouchPill(), kit.FontLabel, kit.WeightMedium) + 2*composerSuggestionPadX + 2
}

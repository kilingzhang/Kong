package chat

import (
	"math"
	"strings"
	"time"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	companionui "kong/internal/ui/chat/companion"
	voiceui "kong/internal/ui/chat/voice"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// The text of the message box, what stands beside it in a box of one line, and
// its keys.

// inputRow is the text. In the pill of a Bot, and in the box of a phone that is
// folded to one line, the buttons stand on both sides of it.
func (b composer) inputRow() {
	size := live.Just(composerPillSize())
	if !b.Bot {
		size = live.Of(func() float32 { return b.now.Small })
	}
	folded := live.Of(b.folded)
	// taken says that what the user speaks has the place of the text.
	taken := live.Of(func() bool {
		return b.Bot && b.spoken() != writes || b.folded() && b.spoken() == dictates
	})
	sides := live.Of(func() bool { return b.Bot || b.folded() })
	row := ui.Row().Key("composer-input-row-"+b.Blk.ID).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(func() float32 {
		if folded() {
			return 2
		}
		return 6
	}))
	if b.Bot {
		row.Style(s.Align(s.End))
	}
	row.Children(func() {
		live.Show(sides, func() { b.orSpoken(size, func() { b.attachButton(size, true) }) })
		b.textSlot(taken, folded)
		live.Show(func() bool { return sides() && !taken() }, func() {
			if b.Bot {
				b.pillAction(size)
				return
			}
			if b.composerRecords() {
				b.voiceButton(size, true)
			}
			b.primaryAction(size, false)
		})
	})
}

// textSlot is the place of the text. It stays the same while the box folds and
// while something is said, so that the text keeps its focus and its undo.
func (b composer) textSlot(taken, folded func() bool) {
	pv, id := b.Pv, b.Blk.ID
	slot := ui.Row().Key("composer-in-slot-"+id).Hidden(taken).Style(s.Grow(1), s.Basis(0), s.MinWidth(0))
	b.at.slot = slot
	switch {
	case b.Bot:
		slot.Style(s.MinHeight(composerPillSize()), s.PaddingY(6))
	case b.docks:
		slot.Style(live.Style(func() s.Attr {
			if folded() {
				return s.Height(b.now.Small)
			}
			return s.Of()
		}))
	}
	if kit.UsesTouchControls() {
		slot.OnClick(func() { b.at.text.Focus() })
	}
	slot.Children(func() {
		value := live.Field(func() *string { return &pv.Draft })
		in := ui.TextAreaBase(value).ReadOnly(live.Of(b.locked)).Placeholder(live.Of(func() string {
			if b.folded() {
				return ""
			}
			return b.now.Hint
		}))
		b.at.text, pv.CompFocus.box = in, in
		ui.OnCleanup(func() {
			if pv.CompFocus.box == in {
				pv.CompFocus.box = nil
			}
		})
		in.Key("composer-in-"+id).Label(live.Of(func() string { return b.now.Usual })).
			FocusBind(live.Field(func() *bool { return &pv.CompFocus.ComposerFocused }), true).
			Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.FontSize(b.Host.ContentFontSize()), s.TextColor(b.P.Text), s.PlaceholderColor(b.Tones.Tertiary))
		b.sizes(in)
		b.cursor(in)

		chips := chipBox{composer: b, in: in, slot: slot}
		chips.chips = live.Memo(func() []composerChip {
			z := b.chipSizes(in.Size().Get().Width)
			out := b.composerChips(value.Get(), b.chipsIn())
			for i := range out {
				z.measure(&out[i])
			}
			return out
		})
		chips.paint()
		b.formats(in, value, chips)
		in.OnPaste(b.pastes)
		in.OnTextKey(func(k ui.TextKey) bool { return b.textKey(k, chips) })
		b.edits(in, value)
		chips.quotes()
		skillCard{chipBox: chips, st: &pv.SkillCard}.follow()

		live.Show(func() bool { return b.folded() && pv.Draft == "" }, func() {
			ui.Row().Style(s.Position(s.Absolute), s.Insets(0)).IgnoreInput(true).Children(func() {
				ui.Text(live.Of(func() string {
					if b.now.Suggestion != "" {
						return b.now.Hint
					}
					return b.Tx.AgentComposerCompactPlaceholder()
				})).Style(s.FontSize(min(b.Host.ContentFontSize(), kit.FontHeading)), s.TextColor(b.Tones.Tertiary), s.SingleLine(true), s.Grow(1), s.Basis(0), s.MinWidth(0))
			})
		})
	})
}

// formats shows the Markdown in the text as it will read once it is sent.
func (b composer) formats(in *ui.TextAreaElement, value *ui.Signal[string], chips chipBox) {
	// Beside the text of a card is its edge, and in a pill there are
	// buttons.
	bleed := float32(8)
	if b.Bot {
		bleed = 2
	}
	b.at.ink.Format(in, value, kit.MarkdownInkOpts{
		Theme: b.answerTheme(), Bleed: bleed, Off: b.locked,
		Chips: func() []kit.InkChip {
			all := chips.chips()
			out := make([]kit.InkChip, len(all))
			for i, chip := range all {
				out[i] = kit.InkChip{Start: chip.Start, End: chip.End}
			}
			return out
		},
	})
	font := ui.Font{Family: b.Host.UIFontFamily(), Size: b.Host.ContentFontSize()}
	in.TextRanges(func() []ui.TextRange { return chipRanges(chips.chips(), font) })
	kit.SpaceMarkers(in, value)
}

// edits makes the changes to the text that come from elsewhere, and has the box
// go by what is typed.
func (b composer) edits(in *ui.TextAreaElement, value *ui.Signal[string]) {
	pv := b.Pv
	live.Sync(func() {
		if r := pv.TriggerUI.PendingTextReplace; r != nil {
			pv.TriggerUI.PendingTextReplace = nil
			if r.HasPre && pv.Draft == r.PostText {
				// Undo goes back to what was there before.
				pv.Draft = r.PreText
			}
			// The box may not have heard yet of a text given to the chat.
			value.Set(pv.Draft)
			in.ReplaceText(r.Start, min(r.End, utf8.RuneCountInString(value.Peek())), r.Text)
			pv.Draft = value.Peek()
			b.follow()
		}
		b.followTyping()
	})
	type typed struct {
		text         string
		start, caret int
	}
	ui.Watch(live.Of(func() typed {
		start, caret := in.TextAnchorCaret()
		return typed{value.Get(), start, caret}
	}), func(now, was typed) {
		if now == was {
			return
		}
		before, open := pv.TriggerUI.trig, pv.TriggerUI.ComposerTriggerKind
		b.followTyping()
		if pv.TriggerUI.trig != before || pv.TriggerUI.ComposerTriggerKind != open {
			live.Changed()
		}
	})
	if b.Draft {
		// The sky over a new chat answers to what is typed.
		still := kit.MotionContextDisabled()
		ui.Watch(value.Get, func(text, _ string) {
			pv.Cosmos.ObserveDraft(ui.Current().Now(), len(text), still || b.now.View.KeyboardOpen)
		})
	}
}

// ---- How high the text stands ----

// textSize is how many lines the text shows at least and at most, and how high
// it is at least.
type textSize struct {
	least, most int
	high        float32
}

func (b composer) sizes(in *ui.TextAreaElement) {
	size := live.Of(b.textSize)
	ui.Watch(size, func(now, _ textSize) { in.Lines(now.least, now.most) })
	in.Style(s.MinHeight(func() float32 { return size().high }))
}

func (b composer) textSize() textSize {
	n, vp := b.now, b.now.View
	keys := vp.KeyboardOpen
	offers := n.Suggestion != "" && b.Pv.Draft == ""
	switch {
	case b.Draft && n.Short:
		return textSize{1, 3, 26}
	case b.Draft:
		return textSize{2, 7, kit.WorkspaceControlSize(46)}
	case b.folded():
		return textSize{1, 1, n.Small}
	case b.Bot:
		size := textSize{1, 8, 0}
		if keys && n.Above < 370 {
			size.most = 3
		}
		if offers {
			line := ui.ShapeText("A", s.Of(s.FontSize(b.Host.ContentFontSize())), 0).Height
			size.least = max(1, min(size.most, int(math.Round(float64(b.suggestionHeight()/line)))))
		}
		return size
	case !b.docks:
		return textSize{1, 8, kit.WorkspaceControlSize(34)}
	case b.Pv.CompFocus.ComposerExpanded:
		switch {
		case n.Short:
			return textSize{3, 5, 52}
		case keys && n.Above < 370:
			return textSize{5, 7, 96}
		case keys:
			return textSize{6, 9, 118}
		}
		return textSize{6, 12, 120}
	}
	size := textSize{1, 5, 28}
	switch {
	case n.Short && (b.waiting() || n.Asked):
		size = textSize{1, 1, 22}
	case n.Short || keys && n.Above < 220:
		size = textSize{1, 2, 24}
	case vp.IsShort() || keys && n.Above < 370:
		size = textSize{1, 3, 26}
	case keys:
		size = textSize{1, 4, 26}
	}
	if offers {
		most := float32(66)
		if n.Short || keys {
			most = 50
		}
		size.high = max(size.high, min(b.suggestionHeight()+8, most))
	}
	return size
}

// suggestionHeight is how tall the suggested message is in the field.
func (b composer) suggestionHeight() float32 {
	width := b.at.slot.Size().Get().Width
	if width < 120 {
		width = max(200, b.now.View.WindowW-48)
	}
	return ui.ShapeText(b.now.Suggestion, s.Of(s.FontSize(b.Host.ContentFontSize())), width).Height
}

// ---- The pointer ----

const (
	// composerCursorDwell is how long the pointer rests over the box before it
	// turns into the one for text: on its way to a button it stays as it is.
	composerCursorDwell = 65 * time.Millisecond
	composerCursorRest  = 3.5
)

// cursor gives the whole box the pointer for text once it rests there.
func (b composer) cursor(in *ui.TextAreaElement) {
	if kit.HasTouchPointer() {
		return
	}
	rests, body := ui.NewSignal(false), b.at.body
	var at ui.Point
	over, stop := false, func() {}
	body.OnPointerMove(func(x, y float32) {
		live.Quiet()
		if rests.Peek() || over && math.Hypot(float64(x-at.X), float64(y-at.Y)) <= composerCursorRest {
			return
		}
		over, at = true, ui.Point{X: x, Y: y}
		stop()
		stop = ui.Current().After(composerCursorDwell, func() {
			live.Quiet()
			rests.Set(true)
		})
	})
	body.OnHover(func(on bool) {
		if !on {
			stop()
			over = false
			rests.Set(false)
		}
	})
	in.OnPress(func(on bool) {
		if on {
			rests.Set(true)
		}
	})
	shape := s.Cursor(func() s.CursorShape {
		if rests.Get() {
			return s.CursorText
		}
		return s.CursorDefault
	})
	body.Style(shape)
	in.Style(shape)
}

// ---- The keys ----

// composerSends reports whether k sends the message, or has it go the other way
// than usual into a turn.
func composerSends(k ui.TextKey) bool {
	touch := kit.UsesTouchControls()
	return agentComposerSubmitKey(k, touch) || AgentComposerAlternateSubmitKey(k, touch)
}

func (b composer) textKey(k ui.TextKey, chips chipBox) bool {
	if b.locked() {
		b.spokenKey(k)
		return true
	}
	all := ui.Untrack(chips.chips)
	if b.chipKey(k, b.Pv.Draft, all, b.chipsIn()) || b.at.ink.Key(k) || b.boxKey(k) {
		return true
	}
	// Return sends on a keyboard, and breaks the line on a phone.
	return k.Key == ui.KeyEnter && (k.Mods == ui.Shift || k.Mods == 0 && kit.UsesTouchControls()) && kit.ContinueList(k)
}

// spokenKey is what a key does while the user speaks to the box.
func (b composer) spokenKey(k ui.TextKey) {
	voice, id := b.Host.Voice(), b.Blk.ID
	switch {
	case k.Key == ui.KeyEscape && voice.IsDictating(id):
		voice.CancelVoiceDictation(id)
	case k.Key == ui.KeyEscape:
		voice.CancelVoiceRecord(id)
	case !composerSends(k):
	case voice.DictationPhase(id) == voiceui.PhaseRecording:
		voice.FinishVoiceDictation(id)
	case voice.VoiceIsRecording(id):
		voice.FinishVoiceRecord(id)
	}
}

func (b composer) boxKey(k ui.TextKey) bool {
	pv, n, touch := b.Pv, b.now, kit.UsesTouchControls()
	switch {
	case k.Key == ui.KeyEscape:
		return b.escapeKey(k)
	case b.pops() && k.Mods == 0 && b.listKey(k):
		return true
	case !b.pops() && k.Key == ui.KeyTab && k.Mods == 0 && n.Suggestion != "" && k.Text() == "":
		pv.TriggerUI.PendingTextReplace = nil
		k.SetText(n.Suggestion)
		return true
	case n.Hive.on:
		return b.hiveKey(k)
	case n.Flow.on:
		return b.flowKey(k)
	}
	other := AgentComposerAlternateSubmitKey(k, touch)
	if other && n.Asked || !other && !agentComposerSubmitKey(k, touch) {
		return false
	}
	text := k.Text()
	_, aside := companionui.ParseSideChatCommand(text)
	if pv.Creating.CreatingSession || pv.TransUI.Busy || n.Blocked != "" && !aside {
		return true
	}
	switch {
	case AgentHasSendableComposerContent(text, pv):
		if other && n.Running {
			b.sendAs(text, !b.gwMgr.DefaultFollowUpSteer())
		} else {
			b.send(text)
		}
	case other && !b.Draft && b.Sv != nil && len(b.Sv.Sched.QueuedTurns) > 0:
		b.agentSteerFirstQueuedTurn(b.Blk.ID)
	}
	return true
}

// escapeKey closes what is open over the box, and then leaves what the box is
// set to.
func (b composer) escapeKey(k ui.TextKey) bool {
	pv, n := b.Pv, b.now
	empty := k.Mods == 0 && !n.Running && strings.TrimSpace(k.Text()) == ""
	switch {
	case b.pops():
		pv.TriggerUI.putListAway()
	case pv.SkillCard.Open:
		pv.SkillCard.closeAtPointer()
	case n.Hive.on:
		return b.hiveKey(k)
	case n.Flow.on:
		return b.flowKey(k)
	case empty && k.Text() == "" && n.Suggestion != "" && b.Sv != nil && b.Sv.PromptSuggestion != nil:
		b.agentDismissPromptSuggestion(b.sid(), b.Sv.PromptSuggestion.TurnID)
	case empty && kit.IsDraftSideChatBlock(b.Blk) && b.Host.IsUntouchedDraftSideChat(b.Blk):
		return b.Host.CloseRightPanelSubBlock(b.Blk.ID)
	default:
		return false
	}
	return true
}

// listKey is what a key does in the list over the box.
func (b composer) listKey(k ui.TextKey) bool {
	st := &b.Pv.TriggerUI
	count := len(st.items)
	switch k.Key {
	case ui.KeyUp, ui.KeyDown:
		step := 1
		if k.Key == ui.KeyUp {
			step = count - 1
		}
		if count > 0 {
			st.at = (st.at + step) % count
		}
		return true
	case ui.KeyEnter, ui.KeyTab:
		if k.Key == ui.KeyEnter && kit.UsesTouchControls() {
			return false
		}
		if count > 0 {
			it := st.items[st.at]
			if cmd, ok := agentBuiltinSlashCommand(string(it.SlashID)); ok && !cmd.takesArgument {
				k.SetText("")
				b.Pv.Draft = ""
			}
			b.take(it, true)
		}
		return true
	}
	return false
}

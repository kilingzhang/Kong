package kit

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	voiceNoteButton = float32(32)
	voiceNoteBar    = float32(3)
	voiceNoteGap    = float32(2)
	voiceNoteHeight = float32(24)
	voiceNoteBars   = 32
)

// VoiceNote is a voice message in a chat: a button, how loud it is along the
// way, and how long it takes.
type VoiceNote struct {
	Key      string
	Levels   []int // 0 to 100; none draws an even one
	Length   time.Duration
	At       time.Duration // how far it has played
	Active   bool          // it was started and not yet put away
	Playing  bool
	Loading  bool
	Problem  string // why it cannot play, in place of the length
	Tone     ui.Color
	Play     string // the button's label
	Stop     string
	OnToggle func()
}

// RenderVoiceNote draws a voice message.
func RenderVoiceNote(c *ui.Context, n VoiceNote) {
	ui.Row(c.Key("voice-note-" + n.Key)).Gap(10).AlignItems(ui.Center).MinWidth(0).Children(func() {
		icon, label := PlayIcon, n.Play
		switch {
		case n.Loading:
			icon = StatusWorkingIcon
		case n.Playing:
			icon, label = PauseIcon, n.Stop
		}
		play := ui.ButtonBase(c.Key("play")).Size(voiceNoteButton, voiceNoteButton).Radius(voiceNoteButton / 2).Center().Shrink(0).
			Background(n.Tone.Alpha(.12)).Label(label).Tooltip(label).Disabled(n.Loading)
		if play.Pressed() || TouchHover(c, play) {
			play.Background(n.Tone.Alpha(.2))
		}
		ApplyHoverColorTransition(c, play)
		BindTouchClick(c, play, n.OnToggle)
		play.Children(func() { icon.DrawView(c, 15, n.Tone, 0, true) })

		levels := voiceNoteLevels(n.Levels)
		played := 0.0
		if n.Active && n.Length > 0 && (n.Playing || n.Length-n.At > 200*time.Millisecond) { // one played to its end is ready to play again
			played = min(1, n.At.Seconds()/n.Length.Seconds())
		}
		ui.Box(c).Size(float32(len(levels))*(voiceNoteBar+voiceNoteGap)-voiceNoteGap, voiceNoteHeight).Shrink(1).ClipX().Draw(func(pt *ui.Painter, r ui.Rect) {
			for i, l := range levels {
				h := max(voiceNoteBar, float32(l)/100*r.H)
				tone := n.Tone.Alpha(.32)
				if (float64(i)+.5)/float64(len(levels)) <= played {
					tone = n.Tone
				}
				pt.Fill(ui.Rect{X: r.X + float32(i)*(voiceNoteBar+voiceNoteGap), Y: r.Y + (r.H-h)/2, W: voiceNoteBar, H: h}, tone, voiceNoteBar/2)
			}
		})
		text := FormatAudioClock(n.Length)
		if n.Active && n.At > 0 && n.At < n.Length {
			text = FormatAudioClock(n.At)
		}
		if n.Problem != "" {
			text = n.Problem
		}
		ui.Text(c, text).FontSize(FontLabel).FontFeatures("tnum").TextColor(n.Tone.Alpha(.65)).SingleLine().Shrink(0)
	})
}

// voiceNoteLevels are the levels to draw. A recording that brings none gets a
// calm wave.
func voiceNoteLevels(levels []int) []int {
	if len(levels) > 0 {
		return levels
	}
	out := make([]int, voiceNoteBars)
	for i := range out {
		x := float64(i)
		out[i] = int(48 + 26*math.Sin(x*.9) + 18*math.Sin(x*2.3+1))
	}
	return out
}

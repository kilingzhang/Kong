package kit

import (
	"math"
	"sort"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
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
	Key    string
	Levels []int // 0 to 100; none draws an even one
	// Now is what it does, which the view follows.
	Now      func() VoiceNotePlay
	Tone     s.Color
	Play     string // the button's label
	Stop     string
	OnToggle func()
}

// VoiceNotePlay is what a voice message does.
type VoiceNotePlay struct {
	Length  time.Duration
	At      time.Duration // how far it has played
	Active  bool          // it was started and not yet put away
	Playing bool
	Loading bool
	Problem string // why it cannot play, in place of the length
}

// played is how much of the message has been heard, from 0 to 1. One played to
// its end is ready to play again.
func (n VoiceNotePlay) played() float64 {
	if !n.Active || n.Length <= 0 || !n.Playing && n.Length-n.At <= 200*time.Millisecond {
		return 0
	}
	return min(1, n.At.Seconds()/n.Length.Seconds())
}

// says is what stands after the message: its length, how far it has played, or
// why it cannot.
func (n VoiceNotePlay) says() string {
	switch {
	case n.Problem != "":
		return n.Problem
	case n.Active && n.At > 0 && n.At < n.Length:
		return FormatAudioClock(n.At)
	}
	return FormatAudioClock(n.Length)
}

// RenderVoiceNote draws a voice message.
func RenderVoiceNote(n VoiceNote) {
	now := live.Of(n.Now)
	ui.Row().Key("voice-note-"+n.Key).Style(s.Gap(10), s.Align(s.Center), s.MinWidth(0)).Children(func() {
		label := func() string {
			if v := now(); v.Playing && !v.Loading {
				return n.Stop
			}
			return n.Play
		}
		play := ui.ButtonBase().Key("play").Style(s.Width(voiceNoteButton), s.Height(voiceNoteButton), s.Radius(voiceNoteButton/2), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
			Label(label).Tooltip(label).Disabled(func() bool { return now().Loading })
		fills(play, n.Tone.Alpha(.12), n.Tone.Alpha(.2), n.Tone.Alpha(.2))
		ApplyHoverColorTransition(play)
		BindTouchClick(play, n.OnToggle)
		play.Children(func() {
			ui.DynamicOn(func() IconRef {
				switch v := now(); {
				case v.Loading:
					return StatusWorkingIcon
				case v.Playing:
					return PauseIcon
				}
				return PlayIcon
			}, func(icon IconRef) { icon.DrawView(15, n.Tone, 0, true) })
		})

		levels := voiceNoteLevels(n.Levels)
		heard := func() int { // bars
			played := now().played()
			return sort.Search(len(levels), func(i int) bool { return (float64(i)+.5)/float64(len(levels)) > played })
		}
		wave := ui.Box().Key("wave").Style(s.Width(float32(len(levels))*(voiceNoteBar+voiceNoteGap)-voiceNoteGap), s.Height(voiceNoteHeight), s.NoShrink(true)).IgnoreInput(true)
		repaintOn(wave, heard)
		wave.Draw(func(pt *ui.Painter, r ui.Rect) {
			heard := ui.Untrack(heard)
			for i, l := range levels {
				h := max(voiceNoteBar, float32(l)/100*r.H)
				tone := n.Tone.Alpha(.32)
				if i < heard {
					tone = n.Tone
				}
				pt.Fill(ui.Rect{X: r.X + float32(i)*(voiceNoteBar+voiceNoteGap), Y: r.Y + (r.H-h)/2, W: voiceNoteBar, H: h}, tone, voiceNoteBar/2)
			}
		})
		ui.Text(func() string { return now().says() }).Style(s.FontSize(FontLabel), s.FontFeatures("tnum"), s.TextColor(n.Tone.Alpha(.65)), s.SingleLine(true), s.NoShrink(true))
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

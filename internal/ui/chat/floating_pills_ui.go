package chat

import (
	"strconv"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// What floats over the end of the messages: the way back to the newest one, and
// what is slow or went wrong, where the reader looks as it does. None of it takes
// the place of a message.

const (
	// pillBottom is the room under what floats over the messages of a computer.
	pillBottom = float32(12)
	// jumpFarEnough is how far from the end the button to it shows.
	jumpFarEnough = float32(70)
	phoneJumpSize = float32(44)
)

// floatingSays is the word for something slow, or for what went wrong.
type floatingSays struct {
	Text   string
	Failed bool
}

// floats are the parts that float over the messages.
type floats struct {
	*messageList
	// away says that the end of the chat is out of sight, and writes that an
	// answer is being written there.
	away, writes func() bool
	says         func() floatingSays
}

// floatsOver draws what floats over the messages.
func (m *messageList) floatsOver() {
	f := floats{messageList: m, away: m.awayFromEnd(), writes: live.Of(func() bool { return m.rows.Writes })}
	// What floats goes with the words it had.
	var last floatingSays
	f.says = live.Memo(func() floatingSays {
		sid := m.sid()
		if text := m.agentPendingOverlayLabel(m.Tx, m.Pv, sid); text != "" {
			last = floatingSays{Text: text}
		} else if text := m.AgentActionNoticeActive(sid); text != "" {
			last = floatingSays{Text: text, Failed: true}
		} else {
			return floatingSays{}
		}
		return last
	})
	live.From(func() bool { return m.Host.Viewport().DockedComposer }, func(docked bool) {
		if docked {
			f.onPhone()
		} else {
			f.onComputer()
		}
	})
}

// awayFromEnd reports whether the newest is out of sight. It is not while the
// messages move to their place, or something in them opens.
func (m *messageList) awayFromEnd() func() bool {
	pv, c := m.Pv, ui.Current()
	moves := ui.NewSignal(false).OwnedWrite()
	live.Sync(func() {
		until := m.keepsUntil
		if carried := pv.Reading.came.Add(carryLasts); carried.After(until) {
			until = carried
		}
		left := until.Sub(c.Now())
		moves.Set(left > 0)
		if left > 0 {
			live.Again(left)
		}
	})
	return ui.NewMemo(func() bool {
		end := pv.Scroll.MaxY()
		return !moves.Get() && !m.list.AtEnd() && end > 40 && end-pv.Scroll.Y() > jumpFarEnough
	}).Get
}

// center is where the middle of the messages is.
func (f floats) center() s.Attr {
	return s.Of(s.Left(live.Of(func() float32 {
		if lane := f.column().Lane; lane.OffCenter() && lane.Width > 0 {
			return lane.Left + lane.Width/2
		}
		return f.PaneW() / 2
	})), s.TranslatePercent(-50, 0))
}

// floatsUp has a part come from below and go back there. more are the things of
// it that change softly while it is there.
func floatsUp(from s.Attr, more ui.Transition) s.Attr {
	if kit.MotionContextDisabled() {
		return s.Of()
	}
	more.Animation = kit.MotionDisclosureAnimForMode(kit.MotionContextMode())
	more.Pose, more.Opacity = true, true
	return s.Of(ui.Animate(&more), s.Enter(s.Opacity(0), from), s.Exit(s.Opacity(0), from))
}

// edge gives a pill, which has a rim of light, an edge of one color.
func edge(width float32, color s.Color) s.Attr {
	return s.Of(s.BorderWidth(width), s.BorderColor(color), ui.BorderGradient(ui.LinearGradient{From: color, To: color}))
}

func (f floats) toNewest() {
	kit.PlayTouchHapticLight()
	f.Pv.carryToNewest(f.sid())
}

func (f floats) chevron() {
	ui.Box().Style(s.Width(15), s.Height(15), s.Align(s.Center), s.Justify(s.Center), s.Rotate(90)).Children(func() {
		kit.AgentChevronRight.StandardView(f.P.Text)
	})
}

func (f floats) word(text any, weight s.Weight, color s.Color, more ...s.Attr) {
	look := s.Of(s.FontSize(kit.FontLabel), s.FontWeight(weight), s.TextColor(color), s.SingleLine(true), s.Of(more...))
	switch text := text.(type) {
	case string:
		ui.Text(text).Style(look)
	case func() string:
		ui.Text(text).Style(look)
	}
}

func (f floats) onComputer() {
	size, still := kit.WorkspaceControlSize(32), kit.MotionContextDisabled()
	live.Show(f.away, func() {
		at := ui.Box().Style(s.Position(s.Absolute), s.Bottom(pillBottom), s.ZIndex(10), f.center(), floatsUp(s.Of(s.Y(16), s.Scale(.92)), ui.Transition{}))
		at.Children(func() {
			btn := ui.ButtonBase().Key("jump-latest-" + f.Blk.ID).KeepFocus().Label(f.Tx.AgentJumpToLatest()).OnClick(f.toNewest)
			btn.Style(s.Height(size), s.MinWidth(size), s.Gap(7), s.Align(s.Center), s.Justify(s.Center))
			kit.ApplyPillSurfaceSolid(btn, f.P, size/2, btn)
			btn.Style(s.When(f.writes, s.PaddingX(13), edge(.75, f.P.Accent.Alpha(kit.MapBoolFloat(f.T.Dark, .45, .35)))))
			if !still {
				btn.Style(ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 175 * time.Millisecond, Ease: kit.MotionEaseOut}, Width: true, Colors: true}))
			}
			kit.PillPress(btn, .94)
			btn.Children(func() {
				live.Show(f.writes, func() {
					kit.RenderSessionLoadingSprite(f.sid(), 12, f.T.Dark, f.P, still)
					f.word(f.Tx.AgentStreamingLivePill(), kit.WeightStrong, f.P.Text)
				})
				f.chevron()
			})
		})
	})

	// A slow fork, rewind, review or compaction begins at a message or in the
	// message box, so that is where it says how it goes, also once what began it
	// scrolled out of sight. Dialogs and popovers that show it themselves have it
	// say nothing.
	over := kit.Progress(f.away)
	live.Show(func() bool { return f.says().Text != "" }, func() {
		chip := ui.Row().Key("pending-chip-"+f.Blk.ID).IgnoreInput(true).Style(s.Position(s.Absolute), s.ZIndex(9), f.center(),
			s.Bottom(func() float32 { return pillBottom + (size+8)*over.Get() }), s.Height(28), s.PaddingX(12), s.Gap(7), s.Justify(s.Center),
			s.MaxWidth(live.Of(func() float32 { return f.column().Most })), floatsUp(s.Y(5), ui.Transition{Width: true, Colors: true}))
		kit.ApplyPillSurfaceSolid(chip, f.P, 14, ui.Element{})
		failed := live.Of(func() bool { return f.says().Failed })
		chip.Style(s.When(failed, edge(.5, f.P.Danger.Alpha(.32))))
		chip.Children(func() {
			live.Show(failed, func() { f.failure(func() float32 { return max(80, f.column().Most-52) }) }, func() {
				kit.RenderPixelOrbitSpinner(11, f.T.Dark, f.P, still)
				f.word(live.Of(func() string { return f.says().Text }), kit.WeightMedium, f.Tones.Secondary)
			})
		})
	})
}

func (f floats) failure(most func() float32) {
	tone := kit.ResolvePillTone("error", f.P)
	kit.RenderPillStatusGlyph(live.Just(tone), f.P)
	f.word(live.Of(func() string { return f.says().Text }), kit.WeightMedium, tone.TitleColor, s.MaxWidth(live.Of(most)))
}

// phoneRoom is how wide what floats over the message box of a phone may be.
type phoneRoom struct{ All, Status, Text float32 }

func (f floats) phoneRoom() phoneRoom {
	most, vp := f.column().Most, f.Host.Viewport()
	room := phoneRoom{max(120, most-12), max(120, most-64), max(80, most-110)}
	if f.Host.Translation().SideOrbVisible(f.Blk.SessionID, true, f.agentSessionHasMessages(nil, f.sid())) {
		side := float32(18)
		if vp.IsCompact() {
			side = 12
		}
		if free := vp.UsableW - 2*(side+translationui.SideOrbSize()+10); free > 0 {
			room.All = min(room.All, max(100, free))
			room.Status = min(room.Status, room.All)
			room.Text = min(room.Text, max(60, room.Status-44))
		}
	}
	return room
}

// onPhone draws both in one row over the message box, with the number of helpers
// at work.
func (f floats) onPhone() {
	still, room := kit.MotionContextDisabled(), live.Of(f.phoneRoom)
	helpers := live.Of(func() int { return f.activeSubagentCountForSession(f.sid()) })
	status := func() bool { return helpers() > 0 || f.says().Text != "" }
	ui.Row().Key("mobile-float-"+f.Blk.ID).PassThrough(true).Style(s.Position(s.Absolute), s.ZIndex(10), f.center(),
		s.Bottom(live.Of(f.mobileFloatingBottomInset)), s.Gap(8), s.Justify(s.Center),
		s.MaxWidth(func() float32 { return room().All })).Children(func() {
		live.Show(status, func() { f.phoneStatus(helpers, room) })
		live.Show(f.away, func() {
			lively := live.Of(func() bool { return f.writes() && !status() })
			btn := ui.ButtonBase().Key("jump-latest-" + f.Blk.ID).KeepFocus().Label(f.Tx.AgentJumpToLatest())
			btn.Style(s.Height(phoneJumpSize), s.MinWidth(phoneJumpSize), s.Radius(phoneJumpSize/2), s.NoShrink(true), floatsUp(s.Y(12), ui.Transition{Width: true}))
			kit.BindTouchClick(btn, f.toNewest)
			btn.Children(func() {
				look := ui.Row().Style(s.Height(s.Fill), s.MinWidth(phoneJumpSize), s.Gap(7), s.Justify(s.Center), s.When(lively, s.PaddingX(14)))
				kit.ApplyMobileFloatingPillGlass(look, f.P, phoneJumpSize/2, btn)
				kit.ApplyTouchPressScaleTarget(btn, look, .90, still)
				look.Children(func() {
					live.Show(lively, func() {
						kit.RenderPixelOrbitSpinner(11, f.T.Dark, f.P, still)
						f.word(f.Tx.AgentStreamingLivePill(), kit.WeightStrong, f.P.Text)
					})
					f.chevron()
				})
			})
		})
	})
}

func (f floats) phoneStatus(helpers func() int, room func() phoneRoom) {
	failed := live.Of(func() bool { return f.says().Failed && helpers() == 0 })
	pill := ui.Row().Key("pending-chip-"+f.Blk.ID).IgnoreInput(true).Style(s.Height(mobileFloatingPillH), s.PaddingX(12), s.Gap(7), s.Justify(s.Center),
		s.MaxWidth(func() float32 { return room().Status }), floatsUp(s.Y(12), ui.Transition{}))
	kit.ApplyMobileFloatingPillGlass(pill, f.P, mobileFloatingPillH/2, ui.Element{})
	pill.Style(s.When(failed, edge(.75, f.P.Danger.Alpha(.45))))
	pill.Children(func() {
		live.Show(failed, func() { f.failure(func() float32 { return room().Text }) }, func() {
			says := live.Of(func() bool { return f.says().Text != "" })
			live.Show(says, func() {
				kit.RenderPixelOrbitSpinner(11, f.T.Dark, f.P, kit.MotionContextDisabled())
				f.word(live.Of(func() string { return f.says().Text }), kit.WeightStrong, f.P.Text, s.MinWidth(0))
			})
			live.Show(func() bool { return says() && helpers() > 0 }, func() {
				ui.Box().Style(s.Width(1), s.Height(14), s.Background(f.P.Border), s.NoShrink(true))
			})
			live.Show(func() bool { return helpers() > 0 }, func() {
				ui.Row().Style(s.Gap(4), s.NoShrink(true)).Children(func() {
					kit.RenderStatusDot(6, f.P.Accent)
					f.word(func() string { return strconv.Itoa(helpers()) }, kit.WeightStrong, f.P.Text, s.FontFeatures("tnum"))
				})
			})
		})
	})
}

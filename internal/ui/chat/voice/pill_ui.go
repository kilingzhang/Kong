package voice

import (
	"fmt"
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// DrawSmoothWaveform renders a rounded-capsule scrolling audio waveform from the 64-sample ring buffer.
func DrawSmoothWaveform(
	pt *ui.Painter,
	r ui.Rect,
	levels [WaveBars]float32,
	activeCol, idleCol s.Color,
	maxBars int,
	still bool,
) {
	if r.W <= 4 || r.H <= 4 {
		return
	}
	const barW = float32(2.2)
	const gap = float32(2.4)
	step := barW + gap
	fit := int(math.Floor(float64((r.W + gap) / step)))
	if fit < 4 {
		return
	}
	n := min(fit, len(levels))
	if maxBars > 0 && n > maxBars {
		n = maxBars
	}
	totalW := float32(n)*barW + float32(n-1)*gap
	startX := r.X + max(0, (r.W-totalW)*0.5)
	midY := r.Y + r.H*0.5
	minH := float32(3.0)
	maxH := max(minH, r.H-2)
	offset := len(levels) - n
	staticProfile := [16]float32{0.18, 0.34, 0.56, 0.42, 0.70, 0.48, 0.28, 0.64, 0.52, 0.38, 0.68, 0.44, 0.30, 0.54, 0.36, 0.22}

	for i := range n {
		amp := levels[offset+i]
		if still {
			amp = staticProfile[i%len(staticProfile)]
		}
		if amp < 0 {
			amp = 0
		} else if amp > 1 {
			amp = 1
		}
		bh := minH + amp*(maxH-minH)
		bx := startX + float32(i)*step
		by := midY - bh*0.5
		col := idleCol
		if amp > 0.04 {
			col = idleCol.Mix(activeCol, min(1, 0.35+amp*0.65))
		}
		pt.Fill(ui.Rect{X: bx, Y: by, W: barW, H: bh}, col, barW*0.5)
	}
}

// FormatRecordingClock formats the live dictation timer and returns a warning severity
// (0=normal, 1=final 30s warning, 2=final 10s critical) switching to remaining countdown.
func FormatRecordingClock(elapsed time.Duration) (text string, urgency int) {
	maxDur := time.Duration(MaxDurationSec) * time.Second
	remaining := maxDur - elapsed
	if remaining <= 30*time.Second {
		if remaining < 0 {
			remaining = 0
		}
		sec := int(math.Ceil(remaining.Seconds()))
		if remaining <= 10*time.Second {
			return fmt.Sprintf("-%d:%02d", sec/60, sec%60), 2
		}
		return fmt.Sprintf("-%d:%02d", sec/60, sec%60), 1
	}
	return kit.FormatAudioClock(elapsed), 0
}

// RenderBusySpinner draws an 8-dot orbit spinner for preparing/transcribing states.
func RenderBusySpinner(size float32, fg s.Color) ui.Element {
	const dots, step = 8, 85 * time.Millisecond
	still := kit.MotionContextDisabled()
	return ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true)).Draw(func(pt *ui.Painter, r ui.Rect) {
		active := 0
		if !still {
			active = int(pt.Now().UnixMilli() / step.Milliseconds() % dots)
			pt.RepaintAfter(step)
		}
		cx, cy := r.X+r.W*0.5, r.Y+r.H*0.5
		orbitR := min(r.W, r.H)*0.5 - 2.0
		dotR := max(float32(1.2), min(r.W, r.H)*0.115)
		for i := range dots {
			angle := float64(i)*(2*math.Pi/float64(dots)) - math.Pi/2
			x, y := cx+float32(math.Cos(angle))*orbitR, cy+float32(math.Sin(angle))*orbitR
			alpha := float32(0.24)
			if still {
				alpha = 0.55 + 0.35*float32(i%2)
			} else if behind := (active - i + dots) % dots; behind < 3 {
				alpha = [3]float32{1, 0.72, 0.48}[behind]
			}
			pt.Fill(ui.Rect{X: x - dotR, Y: y - dotR, W: dotR * 2, H: dotR * 2}, fg.Alpha(alpha), dotR)
		}
	})
}

// clock is the time of a recording of block, as text and in the color that
// warns of its end.
func (c *Controller) clock(p kit.Palette, block string) (text func() string, color func() s.Color) {
	now := live.Every(SampleInterval*5, func() bool { return c.recording(block) })
	text, urgency := live.Two(func() (string, int) { return FormatRecordingClock(c.VoiceElapsed(block, now())) })
	return text, func() s.Color {
		switch urgency() {
		case 2:
			return p.Danger
		case 1:
			return p.Warning
		}
		return p.Text
	}
}

// recording reports whether the microphone of block takes down what is said.
func (c *Controller) recording(block string) bool {
	return c.DictationPhase(block) == PhaseRecording || c.VoiceIsRecording(block)
}

// busy reports whether block gets ready to listen, or writes down what it heard.
func (c *Controller) busy(block string) bool {
	phase := c.DictationPhase(block)
	return phase == PhasePreparing || phase == PhaseTranscribing
}

// wave draws how loud the recording of block was a moment ago.
func (c *Controller) wave(box ui.Element, block string, active, idle s.Color, bars int) ui.Element {
	still := kit.MotionContextDisabled()
	return box.Draw(func(pt *ui.Painter, r ui.Rect) {
		DrawSmoothWaveform(pt, r, c.VoiceLevelsAt(block, pt.Now()), active, idle, bars, still)
		if c.recording(block) {
			pt.RepaintAfter(SampleInterval)
		}
	})
}

// RenderMobileDictationToolbar renders the in-place composer dictation bar:
// [✕ Cancel] [Waveform + timer / status] [✓ Confirm / Spinner].
func (c *Controller) RenderMobileDictationToolbar(args ToolbarArgs) {
	if c == nil || c.host == nil || args.BlockID == "" {
		return
	}
	p, tones, tx, blockID := args.Palette, args.Tones, args.Tx, args.BlockID
	ctx, still := ui.Current(), kit.MotionContextDisabled()
	size := live.Of(func() float32 { return max(34, args.BarHeight()) })
	seen := func() float32 { return min(size(), 36) }
	// round is a button as large as the bar with a smaller disc to see.
	round := func(label string, disc s.Attr, act func(), sign func()) ui.Element {
		btn := ui.ButtonBase().Label(label).Tooltip(label).Group().
			Style(s.Width(size), s.Height(size), s.Radius(func() float32 { return size() / 2 }), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
		btn.Children(func() {
			circle := ui.Box().Style(s.Width(seen), s.Height(seen), s.Radius(func() float32 { return seen() / 2 }), s.Align(s.Center), s.Justify(s.Center), disc)
			kit.ApplyInteractivePressScaleTarget(btn, circle, kit.DesktopPressScaleFromTouch(0.92), 0.92, still)
			circle.Children(sign)
		})
		kit.BindTouchClick(btn, act)
		return btn
	}

	row := ui.Row().Key("voice-dictate-bar-"+blockID).Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center), s.Gap(10))
	if !still {
		row.Style(s.Enter(s.Opacity(0), s.ScaleY(0.72)),
			ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: ToolbarFlipDuration, Ease: kit.PixelEaseOut}, Opacity: true, Pose: true}))
	}
	row.Children(func() {
		round(tx.AgentVoiceCancelDictation(),
			s.Of(s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(tones.CardBorder), s.GroupHover(s.Background(args.Surf.RowHover)), s.GroupPressed(s.Background(p.Pressed))),
			func() {
				kit.PlayTouchHapticLight()
				c.CancelVoiceDictation(blockID)
			}, func() { kit.CloseIcon.StandardView(tones.Secondary) })

		live.From(func() Phase { return c.DictationPhase(blockID) }, func(phase Phase) { c.renderDictationCenterTrack(args, phase) })

		busy := live.Of(func() bool { return c.busy(blockID) })
		round(tx.AgentVoiceConfirmDictation(),
			s.Of(s.Background(p.Accent), s.Shadow(s.BoxShadow{Y: 1, Color: s.RGBA(255, 255, 255, 0.26), Inset: true}),
				s.GroupHover(s.Background(p.Accent.Alpha(0.92))), s.GroupPressed(s.Background(p.Accent.Alpha(0.85))), s.When(busy, s.Background(p.Accent.Alpha(0.88)))),
			func() {
				kit.PlayTouchHapticMedium()
				c.FinishVoiceDictationAt(blockID, ctx.Now())
			}, func() {
				ui.Show(busy, func() { RenderBusySpinner(15, p.AccentOnSolid) }, func() { kit.CheckIcon.StandardView(p.AccentOnSolid) })
			}).Disabled(busy)
	})
}

func (c *Controller) renderDictationCenterTrack(args ToolbarArgs, phase Phase) {
	p, tones, tx, blockID := args.Palette, args.Tones, args.Tx, args.BlockID
	track := ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center))
	switch phase {
	case PhasePreparing, PhaseTranscribing:
		track.Style(s.Justify(s.Center), s.Gap(8)).Children(func() {
			text := tx.AgentVoicePreparing()
			if phase == PhaseTranscribing {
				text = tx.AgentVoiceTranscribing()
			}
			ui.Text(text).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(tones.Secondary), s.SingleLine(true))
			if said := c.Dictation.DictationElapsed; phase == PhaseTranscribing && said > 0 {
				ui.Text(kit.FormatAudioClock(said)).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.FontFeatures("tnum"), s.TextColor(tones.Tertiary), s.SingleLine(true), s.NoShrink(true))
			}
		})
	default:
		track.Style(s.Gap(10)).Children(func() {
			c.wave(ui.Box().Style(s.Grow(1), s.MinWidth(48), s.Height(26)), blockID, p.Text, p.Text.Alpha(kit.MapBoolFloat(kit.IsDark(), 0.22, 0.16)), WaveBars).
				Label(tx.AgentVoiceDictating()).Tooltip(tx.AgentVoiceDictating())
			text, color := c.clock(p, blockID)
			ui.Text(text).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.FontFeatures("tnum"), s.TextColor(color), s.SingleLine(true), s.NoShrink(true))
		})
	}
}

// voicePill is the pill at the edge of the phone while the voice of block is
// taken down out of sight of its message box.
type voicePill struct {
	c     *Controller
	p     kit.Palette
	tones kit.AgentTones
	tx    locales.Messages
	block string

	clock      func() string
	clockColor func() s.Color
}

const pillCollapsedW, pillCollapsedH, pillExpandedH = float32(82), float32(44), float32(50)

func (v voicePill) collapsed(opacity func() float32) {
	c, p, tx := v.c, v.p, v.tx
	btn := ui.ButtonBase().Label(tx.MobileVoiceExpandPill()).Tooltip(tx.MobileVoiceExpandPill()).
		Style(s.Height(pillCollapsedH-4), s.Radius((pillCollapsedH-4)/2), s.Gap(7), s.Align(s.Center), s.Justify(s.Center), s.Opacity(opacity))
	kit.ApplyTouchPressScale(btn, 0.94, kit.MotionContextDisabled())
	label := func(text string, color s.Color) {
		ui.Text(text).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(color), s.SingleLine(true), s.NoShrink(true))
	}
	btn.Children(func() {
		live.Show(func() bool { return c.HasError(v.block) }, func() {
			kit.RenderStatusDot(8, p.Danger)
			label(tx.AgentRetryAction(), p.Danger)
		}, func() {
			live.Show(func() bool { return c.busy(v.block) }, func() {
				RenderBusySpinner(13, p.Accent)
				label(tx.AgentVoiceTranscribing(), p.Text)
			}, func() {
				still := kit.MotionContextDisabled()
				ui.Box().Style(s.Width(8), s.Height(8), s.NoShrink(true)).Draw(func(pt *ui.Painter, r ui.Rect) {
					alpha := float32(1)
					if !still {
						beat := math.Mod(float64(pt.Now().UnixMilli())/1000, 1.4) / 1.4
						alpha = float32(0.55 + 0.45*0.5*(1+math.Cos(beat*2*math.Pi)))
						pt.RepaintAfter(SampleInterval)
					}
					pt.Fill(r, p.Danger.Alpha(alpha), r.H/2)
				})
				ui.Text(v.clock).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.FontFeatures("tnum"), s.TextColor(v.clockColor), s.SingleLine(true), s.NoShrink(true))
			})
		})
	})
	kit.BindTouchClick(btn, func() {
		kit.PlayTouchHapticSelection()
		c.Dictation.FloatingExpanded = true
	})
}

// failed says what went wrong, with what can be done about it.
func (v voicePill) failed() {
	c, p, tx := v.c, v.p, v.tx
	live.From(func() dictationProblem { return c.problem(tx) }, func(now dictationProblem) {
		ui.Text(now.text).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Danger), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…")).Selectable()
		if now.act == nil {
			return
		}
		btn := ui.ButtonBase().Label(now.label).Tooltip(now.label).
			Style(s.Height(30), s.Padding(0, 10), s.Radius(15), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(p.Accent))
		kit.ApplyTouchPressScale(btn, 0.92, kit.MotionContextDisabled())
		btn.Children(func() {
			ui.Text(now.label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.AccentOnSolid), s.SingleLine(true))
		})
		kit.BindTouchClick(btn, func() {
			kit.PlayTouchHapticSelection()
			now.act(v.block)
		})
	})
}

func (v voicePill) expanded(opacity func() float32) {
	c, p, tones, tx, block := v.c, v.p, v.tones, v.tx, v.block
	ctx, still := ui.Current(), kit.MotionContextDisabled()
	// note is an audio note, which is sent as it is, and else what is said is
	// written into the message.
	note := live.Of(func() bool { return c.VoiceIsRecording(block) })
	failed := live.Of(func() bool { return c.HasError(block) })
	busy := live.Of(func() bool { return c.busy(block) })
	round := func(label func() string, fill s.Attr, act func()) ui.Element {
		btn := ui.ButtonBase().Label(label).Tooltip(label).
			Style(s.Width(38), s.Height(38), s.Radius(19), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), fill)
		kit.ApplyTouchPressScale(btn, 0.92, still)
		kit.BindTouchClick(btn, act)
		return btn
	}

	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center), s.Gap(8), s.Opacity(opacity)).Children(func() {
		round(func() string {
			switch {
			case failed():
				return tx.NotifDismiss()
			case note():
				return tx.AgentVoiceCancel()
			}
			return tx.AgentVoiceCancelDictation()
		}, s.Of(s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(tones.CardBorder)), func() {
			kit.PlayTouchHapticLight()
			switch {
			case failed():
				c.DismissVoiceError(block)
			case note():
				c.CancelVoiceRecord(block)
			default:
				c.CancelVoiceDictation(block)
			}
		}).Children(func() { kit.CloseIcon.StandardView(tones.Secondary) })

		ui.Show(failed, v.failed, func() {
			back := ui.ButtonBase().Label(tx.MobileVoiceReturnToThread()).Tooltip(tx.MobileVoiceReturnToThread()).
				Style(s.Height(40), s.Padding(0, 4), s.Radius(8), s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Justify(s.Start), s.Gap(6))
			kit.ApplyTouchPressScale(back, 0.96, still)
			back.Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Text(live.Of(func() string { return c.host.VoiceThreadTitle(tx, block) })).
						Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"))
					ui.Text(live.Of(func() string {
						switch phase := c.DictationPhase(block); {
						case note():
							return tx.AgentVoiceRecording()
						case phase == PhasePreparing:
							return tx.AgentVoicePreparing()
						case phase == PhaseTranscribing:
							return tx.AgentVoiceTranscribing()
						}
						return tx.AgentVoiceDictating()
					})).Style(s.FontSize(kit.FontCaption), s.TextColor(tones.Secondary), s.SingleLine(true), s.Ellipsis("…"))
				})
				live.Show(func() bool { return c.recording(block) }, func() {
					c.wave(ui.Box().Style(s.Width(38), s.Height(18), s.NoShrink(true)), block, p.Danger, p.Text.Alpha(kit.MapBoolFloat(kit.IsDark(), 0.24, 0.18)), 8)
					ui.Text(v.clock).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.FontFeatures("tnum"), s.TextColor(v.clockColor), s.SingleLine(true), s.NoShrink(true))
				})
			})
			kit.BindTouchClick(back, func() {
				kit.PlayTouchHapticSelection()
				c.host.NavigateToVoiceBlock(block)
			})

			round(func() string {
				if note() {
					return tx.AgentVoiceDone()
				}
				return tx.AgentVoiceConfirmDictation()
			}, s.Of(s.Background(p.Accent), s.When(busy, s.Background(p.Accent.Alpha(0.88)))), func() {
				kit.PlayTouchHapticMedium()
				if note() {
					c.FinishVoiceRecord(block)
				} else {
					c.FinishVoiceDictationAt(block, ctx.Now())
				}
			}).Disabled(busy).Children(func() {
				ui.Show(busy, func() { RenderBusySpinner(13, p.AccentOnSolid) }, func() { kit.CheckIcon.StandardView(p.AccentOnSolid) })
			})
		})
	})
}

// RenderMobileFloatingVoicePill renders a right-edge docked, expandable glass
// voice control whenever voice dictation, recording, or an error is active while
// the user is away from the target composer.
func (c *Controller) RenderMobileFloatingVoicePill(p kit.Palette) {
	if c == nil || c.host == nil {
		return
	}
	// away is the block whose voice is taken down out of sight.
	away := func() string {
		if block := c.Dictation.BlockID; (c.IsActive("") || c.HasError("")) && !c.host.IsComposerBlockVisibleOnScreen(block) {
			return block
		}
		return ""
	}
	live.Sync(func() {
		if away() == "" {
			c.Dictation.FloatingExpanded = false
		}
	})
	live.From(away, func(block string) {
		if block != "" {
			c.voicePill(p, block)
		}
	})
}

func (c *Controller) voicePill(p kit.Palette, block string) {
	ctx, tx := ui.Current(), c.host.Tx()
	v := voicePill{c: c, p: p, tones: c.host.AgentTones(kit.Theme(), p), tx: tx, block: block}
	v.clock, v.clockColor = c.clock(p, block)
	expanded := live.Of(func() bool { return c.Dictation.FloatingExpanded })
	ui.Show(expanded, func() {
		ui.Box().Style(s.Position(s.Absolute), s.Width(s.Fill), s.Height(s.Fill), s.ZIndex(27)).Label(tx.MobileVoiceCollapsePill()).OnClick(func() {
			kit.PlayTouchHapticLight()
			c.Dictation.FloatingExpanded = false
		})
	})

	open := kit.Moving(func() float32 { return kit.MapBoolFloat(expanded(), 1, 0) },
		ui.Animation{Duration: PillMorphDuration, Ease: kit.PixelEaseOut}, kit.MotionContextDisabled())
	at := open.Get
	height := func() float32 { return pillCollapsedH + (pillExpandedH-pillCollapsedH)*at() }

	pill := ui.Row().Key("mobile-global-voice-pill").Style(s.Position(s.Absolute), s.Right(0), s.ZIndex(28), s.Align(s.Center), s.Overflow(s.Clip),
		s.Bottom(live.Of(func() float32 { return c.host.BottomInset() + 64 })))
	kit.ApplyMobileFloatingPillGlass(pill, p, pillCollapsedH/2, pill)
	pill.Style(s.Height(height), s.BorderWidth(0.75, 0, 0.75, 0.75),
		s.Shadow(s.BoxShadow{Y: 6, Blur: 20, Color: s.RGBA(0, 0, 0, kit.MapBoolFloat(kit.IsDark(), 0.36, 0.16))}),
		s.BorderColor(live.Of(func() s.Color {
			switch {
			case c.HasError(block):
				return p.Danger.Alpha(0.65)
			case c.recording(block):
				return p.Danger.Alpha(0.55)
			case c.busy(block):
				return p.Accent.Alpha(0.45)
			}
			return p.BorderStrong
		})),
		s.Dynamic(func() s.Attr { return s.Radius(height()/2, 0, 0, height()/2) }),
		live.Style(func() s.Attr {
			if c.busy(block) && !expanded() && at() < 0.01 {
				// As wide as what it says.
				return s.Of(s.MinWidth(pillCollapsedW), s.Padding(0, 12), s.Gap(7))
			}
			full := min(332, max(236, ctx.Size().Get().Width-16))
			return s.Of(s.Width(pillCollapsedW+(full-pillCollapsedW)*at()), s.Padding(0, 12-6*at()), s.Gap(7+at()))
		}))
	pill.Children(func() {
		ui.Show(func() bool { return at() < 0.45 },
			func() { v.collapsed(func() float32 { return max(0, 1-at()/0.45) }) },
			func() { v.expanded(func() float32 { return min(1, max(0, (at()-0.45)/0.55)) }) })
	})
}

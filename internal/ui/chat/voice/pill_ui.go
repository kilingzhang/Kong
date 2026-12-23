package voice

import (
	"fmt"
	"math"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

// DrawSmoothWaveform renders a rounded-capsule scrolling audio waveform from the 64-sample ring buffer.
func DrawSmoothWaveform(
	pt *ui.Painter,
	r ui.Rect,
	levels [WaveBars]float32,
	activeCol, idleCol ui.Color,
	maxBars int,
	disableMotion bool,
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
		if disableMotion {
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
func RenderBusySpinner(ctx *ui.Context, size float32, fg ui.Color, disableMotion bool) ui.Element {
	const dots = 8
	activeIdx := 0
	if !disableMotion && !ctx.Instant() {
		activeIdx = int((ctx.Now().UnixMilli() / 85) % dots)
		ctx.After(85 * time.Millisecond)
	}
	el := ui.Box(ctx).Size(size, size).Shrink(0)
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		cx := r.X + r.W*0.5
		cy := r.Y + r.H*0.5
		orbitR := min(r.W, r.H)*0.5 - 2.0
		dotR := max(float32(1.2), min(r.W, r.H)*0.115)
		for i := 0; i < dots; i++ {
			angle := float64(i)*(2*math.Pi/float64(dots)) - math.Pi/2
			dx := cx + float32(math.Cos(angle))*orbitR
			dy := cy + float32(math.Sin(angle))*orbitR
			alpha := float32(0.28)
			if disableMotion {
				alpha = 0.55 + 0.35*float32(i%2)
			} else {
				switch (activeIdx - i + dots) % dots {
				case 0:
					alpha = 1.0
				case 1:
					alpha = 0.72
				case 2:
					alpha = 0.48
				default:
					alpha = 0.24
				}
			}
			pt.Fill(ui.Rect{X: dx - dotR, Y: dy - dotR, W: dotR * 2, H: dotR * 2}, fg.Alpha(alpha), dotR)
		}
	})
	return el
}

// RenderMobileDictationToolbar renders the in-place composer dictation bar:
// [✕ Cancel] [Waveform + timer / status] [✓ Confirm / Spinner].
func (c *Controller) RenderMobileDictationToolbar(ctx *ui.Context, args ToolbarArgs) {
	if c == nil || c.host == nil || args.BlockID == "" {
		return
	}
	t, p, surf, tones, tx, blockID, btnSize, disableMotion :=
		args.Theme, args.Palette, args.Surf, args.Tones, args.Tx, args.BlockID, args.BarHeight, args.DisableMotion
	phase := c.DictationPhase(blockID)
	if phase == PhaseRecording {
		if disableMotion {
			ctx.After(250 * time.Millisecond)
		} else {
			ctx.After(SampleInterval)
		}
	}
	if btnSize < 34 {
		btnSize = 34
	}

	row := ui.Row(ctx.Key("voice-dictate-bar-" + blockID)).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(10)
	if !disableMotion && !ctx.Instant() {
		inited := ui.Local(row, "voice-bar-inited", func() bool { return false })
		if !*inited {
			*inited = true
			row.Jump("voice-bar-enter", 0)
		}
		enter := row.AnimateTo("voice-bar-enter", 1, ui.Animation{
			Duration: ToolbarFlipDuration,
			Ease:     kit.PixelEaseOut,
		})
		if enter < 0.999 {
			row.Opacity(enter).Scale(1, 0.72+0.28*enter)
		}
	}

	row.Children(func() {
		visualBtnSz := min(btnSize, float32(36))
		cancelBtn := ui.ButtonBase(ctx.Key("voice-dictate-cancel-"+blockID)).
			Size(btnSize, btnSize).Radius(btnSize / 2).Center().Shrink(0).
			Label(tx.AgentVoiceCancelDictation()).Tooltip(tx.AgentVoiceCancelDictation())
		cancelBtn.Children(func() {
			circle := ui.Box(ctx).Size(visualBtnSz, visualBtnSz).Radius(visualBtnSz/2).Center().
				Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder)
			if cancelBtn.Pressed() {
				circle.Background(p.Pressed)
			} else if cancelBtn.Hovered() {
				circle.Background(surf.RowHover)
			}
			kit.ApplyInteractivePressScaleTarget(ctx, cancelBtn, circle, kit.DesktopPressScaleFromTouch(0.92), 0.92, disableMotion)
			circle.Children(func() {
				kit.CloseIcon.StandardView(ctx, tones.Secondary)
			})
		})
		kit.BindTouchClick(ctx, cancelBtn, func() {
			c.host.TouchHapticLight(ctx)
			c.CancelVoiceDictation(blockID)
		})

		c.renderDictationCenterTrack(ctx, args, phase)

		busy := phase == PhasePreparing || phase == PhaseTranscribing
		confirmBtn := ui.ButtonBase(ctx.Key("voice-dictate-confirm-"+blockID)).
			Size(btnSize, btnSize).Radius(btnSize / 2).Center().Shrink(0).
			Label(tx.AgentVoiceConfirmDictation()).Tooltip(tx.AgentVoiceConfirmDictation()).
			Disabled(busy)
		confirmBtn.Children(func() {
			circleBg := p.Accent
			if busy {
				circleBg = p.Accent.Alpha(0.88)
			} else if confirmBtn.Pressed() {
				circleBg = p.Accent.Alpha(0.85)
			} else if confirmBtn.Hovered() {
				circleBg = p.Accent.Alpha(0.92)
			}
			circle := ui.Box(ctx).Size(visualBtnSz, visualBtnSz).Radius(visualBtnSz/2).Center().
				Background(circleBg).InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.26))
			if !busy {
				kit.ApplyInteractivePressScaleTarget(ctx, confirmBtn, circle, kit.DesktopPressScaleFromTouch(0.92), 0.92, disableMotion)
			}
			circle.Children(func() {
				if busy {
					RenderBusySpinner(ctx, 15, p.AccentOnSolid, disableMotion)
				} else {
					kit.CheckIcon.StandardView(ctx, p.AccentOnSolid)
				}
			})
		})
		kit.BindTouchClickEnabled(ctx, confirmBtn, !busy, func() {
			if busy {
				return
			}
			c.host.TouchHapticMedium(ctx)
			c.FinishVoiceDictationAt(blockID, ctx.Now())
		})
	})
	_ = t
}

func (c *Controller) renderDictationCenterTrack(ctx *ui.Context, args ToolbarArgs, phase Phase) {
	t, p, tones, tx, blockID, disableMotion := args.Theme, args.Palette, args.Tones, args.Tx, args.BlockID, args.DisableMotion
	switch phase {
	case PhasePreparing:
		ui.Row(ctx.Key("voice-dictate-prep-" + blockID)).Grow(1).MinWidth(0).AlignItems(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
			ui.Text(ctx, tx.AgentVoicePreparing()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine()
		})
	case PhaseTranscribing:
		ui.Row(ctx.Key("voice-dictate-transcribing-" + blockID)).Grow(1).MinWidth(0).AlignItems(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
			ui.Text(ctx, tx.AgentVoiceTranscribing()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine()
			if c.Dictation.DictationElapsed > 0 {
				ui.Text(ctx, kit.FormatAudioClock(c.Dictation.DictationElapsed)).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).
					FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine().Shrink(0)
			}
		})
	default:
		elapsed := c.VoiceElapsed(blockID, ctx.Now())
		levels := c.VoiceLevelsAt(blockID, ctx.Now())
		ui.Row(ctx.Key("voice-dictate-live-" + blockID)).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(10).Children(func() {
			waveBox := ui.Box(ctx.Key("voice-dictate-wave-" + blockID)).Grow(1).MinWidth(48).Height(26).
				Label(tx.AgentVoiceDictating()).Tooltip(tx.AgentVoiceDictating())
			activeCol := p.Text
			idleCol := p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.22, 0.16))
			waveBox.Draw(func(pt *ui.Painter, r ui.Rect) {
				DrawSmoothWaveform(pt, r, levels, activeCol, idleCol, WaveBars, disableMotion)
			})
			clockText, clockUrgency := FormatRecordingClock(elapsed)
			clockCol := p.Text
			if clockUrgency == 2 {
				clockCol = p.Danger
			} else if clockUrgency == 1 {
				clockCol = p.Warning
			}
			ui.Text(ctx, clockText).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).
				FontFeatures("tnum").TextColor(clockCol).SingleLine().Shrink(0)
		})
	}
}

type floatingPillRenderSpec struct {
	t              *ui.Theme
	p              kit.Palette
	tones          kit.AgentTones
	tx             locales.Messages
	voiceBlockID   string
	clockText      string
	phase          Phase
	clockCol       ui.Color
	audioRecording bool
	disableMotion  bool
}

func (c *Controller) renderMobileVoicePillCollapsed(ctx *ui.Context, spec floatingPillRenderSpec, morphProg, collapsedH float32) {
	p, tx := spec.p, spec.tx
	isBusy := spec.phase == PhasePreparing || spec.phase == PhaseTranscribing
	isError := spec.phase == PhaseError
	expandBtn := ui.ButtonBase(ctx.Key("mobile-global-voice-expand")).
		Height(collapsedH - 4).Radius((collapsedH - 4) / 2).Gap(7).
		AlignItems(ui.Center).Center().
		Opacity(max(0, 1-morphProg/0.45)).
		Label(tx.MobileVoiceExpandPill()).Tooltip(tx.MobileVoiceExpandPill())
	kit.ApplyTouchPressScale(ctx, expandBtn, 0.94, spec.disableMotion)
	expandBtn.Children(func() {
		switch {
		case isError:
			ui.Box(ctx).Size(8, 8).Radius(4).Background(p.Danger).Shrink(0)
			ui.Text(ctx, tx.AgentRetryAction()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Danger).SingleLine().Shrink(0)
		case isBusy:
			RenderBusySpinner(ctx, 13, p.Accent, spec.disableMotion)
			ui.Text(ctx, tx.AgentVoiceTranscribing()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Shrink(0)
		default:
			dotAlpha := float32(1)
			if !spec.disableMotion && !ctx.Instant() {
				phase := math.Mod(float64(ctx.Now().UnixMilli())/1000.0, 1.4) / 1.4
				dotAlpha = float32(0.55 + 0.45*0.5*(1+math.Cos(phase*2*math.Pi)))
			}
			ui.Box(ctx.Key("mobile-global-voice-dot")).Size(8, 8).Radius(4).
				Background(p.Danger.Alpha(dotAlpha)).Shrink(0)
			ui.Text(ctx, spec.clockText).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).
				FontFeatures("tnum").TextColor(spec.clockCol).SingleLine().Shrink(0)
		}
	})
	kit.BindTouchClick(ctx, expandBtn, func() {
		c.host.TouchHapticSelection(ctx)
		c.Dictation.FloatingExpanded = true
		ctx.Invalidate()
	})
}

func (c *Controller) renderMobileVoicePillErrorRow(ctx *ui.Context, spec floatingPillRenderSpec) {
	p, tx, voiceBlockID, disableMotion := spec.p, spec.tx, spec.voiceBlockID, spec.disableMotion
	msg := c.ErrorMessage(tx, c.Dictation.ErrorCode)
	ui.Text(ctx, msg).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Danger).
		Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Selectable()

	if c.Dictation.ErrorAction == ErrActionRetry {
		retryBtn := ui.ButtonBase(ctx.Key("mobile-global-voice-retry")).
			Height(30).Padding(0, 10).Radius(15).Center().Shrink(0).
			Background(p.Accent).Label(tx.AgentRetryAction()).Tooltip(tx.AgentRetryAction())
		kit.ApplyTouchPressScale(ctx, retryBtn, 0.92, disableMotion)
		retryBtn.Children(func() {
			ui.Text(ctx, tx.AgentRetryAction()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.AccentOnSolid).SingleLine()
		})
		kit.BindTouchClick(ctx, retryBtn, func() {
			c.host.TouchHapticSelection(ctx)
			c.StartVoiceDictation(voiceBlockID)
		})
	} else if c.Dictation.ErrorAction == ErrActionSettings {
		errCode := c.Dictation.ErrorCode
		setBtn := ui.ButtonBase(ctx.Key("mobile-global-voice-settings")).
			Height(30).Padding(0, 10).Radius(15).Center().Shrink(0).
			Background(p.Accent).Label(tx.AgentVoiceOpenSettings()).Tooltip(tx.AgentVoiceOpenSettings())
		kit.ApplyTouchPressScale(ctx, setBtn, 0.92, disableMotion)
		setBtn.Children(func() {
			ui.Text(ctx, tx.AgentVoiceOpenSettings()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.AccentOnSolid).SingleLine()
		})
		kit.BindTouchClick(ctx, setBtn, func() {
			c.host.TouchHapticSelection(ctx)
			c.OpenVoiceSettings(errCode)
		})
	}
}

func (c *Controller) renderMobileVoicePillExpanded(ctx *ui.Context, spec floatingPillRenderSpec, morphProg float32) {
	t, p, tones, tx := spec.t, spec.p, spec.tones, spec.tx
	voiceBlockID, phase, disableMotion, audioRecording := spec.voiceBlockID, spec.phase, spec.disableMotion, spec.audioRecording
	isRecording := phase == PhaseRecording || audioRecording
	isBusy := phase == PhasePreparing || phase == PhaseTranscribing
	isError := phase == PhaseError

	threadTitle := c.host.VoiceThreadTitle(tx, voiceBlockID)
	expandedAlpha := float32(1)
	if morphProg < 0.999 {
		expandedAlpha = max(0, min(1, (morphProg-0.45)/0.55))
	}
	inner := ui.Row(ctx.Key("mobile-global-voice-expanded-inner")).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(8)
	if expandedAlpha < 0.999 {
		inner.Opacity(expandedAlpha)
	}
	inner.Children(func() {
		cancelLabel := tx.AgentVoiceCancelDictation()
		if isError {
			cancelLabel = tx.NotifDismiss()
		} else if audioRecording {
			cancelLabel = tx.AgentVoiceCancel()
		}
		cancelBtn := ui.ButtonBase(ctx.Key("mobile-global-voice-cancel")).
			Size(38, 38).Radius(19).Center().Shrink(0).
			Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).
			Label(cancelLabel).Tooltip(cancelLabel)
		kit.ApplyTouchPressScale(ctx, cancelBtn, 0.92, disableMotion)
		cancelBtn.Children(func() { kit.CloseIcon.StandardView(ctx, tones.Secondary) })
		kit.BindTouchClick(ctx, cancelBtn, func() {
			c.host.TouchHapticLight(ctx)
			switch {
			case isError:
				c.DismissVoiceError(voiceBlockID)
			case audioRecording:
				c.CancelVoiceRecord(voiceBlockID)
			default:
				c.CancelVoiceDictation(voiceBlockID)
			}
		})

		if isError {
			c.renderMobileVoicePillErrorRow(ctx, spec)
			return
		}

		returnBtn := ui.ButtonBase(ctx.Key("mobile-global-voice-return")).
			Height(40).Padding(0, 4).Radius(8).Grow(1).MinWidth(0).
			AlignItems(ui.Center).Justify(ui.Start).Gap(6).
			Label(tx.MobileVoiceReturnToThread()).Tooltip(tx.MobileVoiceReturnToThread())
		kit.ApplyTouchPressScale(ctx, returnBtn, 0.96, disableMotion)
		returnBtn.Children(func() {
			ui.Column(ctx).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(ctx, threadTitle).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…")
				statusText := tx.AgentVoiceDictating()
				if audioRecording {
					statusText = tx.AgentVoiceRecording()
				} else if phase == PhasePreparing {
					statusText = tx.AgentVoicePreparing()
				} else if phase == PhaseTranscribing {
					statusText = tx.AgentVoiceTranscribing()
				}
				ui.Text(ctx, statusText).FontSize(kit.FontCaption).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			})
			if isRecording {
				levels := c.VoiceLevelsAt(voiceBlockID, ctx.Now())
				wave := ui.Box(ctx.Key("mobile-global-voice-wave")).Size(38, 18).Shrink(0)
				activeCol := p.Danger
				idleCol := p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.24, 0.18))
				wave.Draw(func(pt *ui.Painter, r ui.Rect) {
					DrawSmoothWaveform(pt, r, levels, activeCol, idleCol, 8, disableMotion)
				})
				ui.Text(ctx, spec.clockText).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).
					FontFeatures("tnum").TextColor(spec.clockCol).SingleLine().Shrink(0)
			}
		})
		kit.BindTouchClick(ctx, returnBtn, func() {
			c.host.TouchHapticSelection(ctx)
			c.host.NavigateToVoiceBlock(voiceBlockID)
		})

		confirmLabel := tx.AgentVoiceConfirmDictation()
		if audioRecording {
			confirmLabel = tx.AgentVoiceDone()
		}
		confirmBtn := ui.ButtonBase(ctx.Key("mobile-global-voice-stop")).
			Size(38, 38).Radius(19).Center().Shrink(0).
			Background(p.Accent).Label(confirmLabel).Tooltip(confirmLabel).
			Disabled(isBusy)
		if isBusy {
			confirmBtn.Background(p.Accent.Alpha(0.88))
		} else {
			kit.ApplyTouchPressScale(ctx, confirmBtn, 0.92, disableMotion)
		}
		confirmBtn.Children(func() {
			if isBusy {
				RenderBusySpinner(ctx, 13, p.AccentOnSolid, disableMotion)
			} else {
				kit.CheckIcon.StandardView(ctx, p.AccentOnSolid)
			}
		})
		kit.BindTouchClickEnabled(ctx, confirmBtn, !isBusy, func() {
			if isBusy {
				return
			}
			c.host.TouchHapticMedium(ctx)
			if audioRecording {
				c.FinishVoiceRecord(voiceBlockID)
			} else {
				c.FinishVoiceDictationAt(voiceBlockID, ctx.Now())
			}
		})
	})
}

// RenderMobileFloatingVoicePill renders a right-edge docked, expandable glass
// voice control whenever voice dictation, recording, or an error is active while
// the user is away from the target composer.
func (c *Controller) RenderMobileFloatingVoicePill(ctx *ui.Context, t *ui.Theme, p kit.Palette) {
	if c == nil || c.host == nil || (!c.IsActive("") && !c.HasError("")) {
		return
	}
	voiceBlockID := c.Dictation.BlockID
	if voiceBlockID == "" {
		return
	}
	if c.host.IsComposerBlockVisibleOnScreen(voiceBlockID) {
		c.Dictation.FloatingExpanded = false
		return
	}

	disableMotion := c.host.MotionDisabled(ctx)
	phase := c.DictationPhase(voiceBlockID)
	audioRecording := c.VoiceIsRecording(voiceBlockID)
	isRecording := phase == PhaseRecording || audioRecording
	isBusy := phase == PhasePreparing || phase == PhaseTranscribing
	isError := phase == PhaseError

	if isRecording {
		if disableMotion {
			ctx.After(250 * time.Millisecond)
		} else {
			ctx.After(SampleInterval)
		}
	}

	tx := c.host.Msg()
	tones := c.host.AgentTones(t, p)
	elapsed := c.VoiceElapsed(voiceBlockID, ctx.Now())
	winW, _ := ctx.Size()
	expanded := c.Dictation.FloatingExpanded
	bottomY := c.host.BottomInset() + 64

	if expanded {
		scrim := ui.Box(ctx.Key("mobile-global-voice-backdrop")).Absolute().Fill().ZIndex(27).
			Label(tx.MobileVoiceCollapsePill())
		scrim.OnClick(func() {
			c.host.TouchHapticLight(ctx)
			c.Dictation.FloatingExpanded = false
			ctx.Invalidate()
		})
	}

	const collapsedW, collapsedH, expandedH = float32(82), float32(44), float32(50)
	expandedW := min(float32(332), max(float32(236), winW-16))

	borderCol := p.BorderStrong
	if isRecording || isError {
		borderCol = p.Danger.Alpha(0.55)
		if isError {
			borderCol = p.Danger.Alpha(0.65)
		}
	} else if isBusy {
		borderCol = p.Accent.Alpha(0.45)
	}

	pill := ui.Row(ctx.Key("mobile-global-voice-pill")).
		Absolute().Right(0).Bottom(bottomY).ZIndex(28).
		AlignItems(ui.Center).Clip().
		Shadow(0, 6, 20, 0, ui.RGBA(0, 0, 0, kit.MapBoolFloat(t.Dark, 0.36, 0.16)))

	targetProg := kit.MapBoolFloat(expanded, 1, 0)
	morphProg := targetProg
	if !disableMotion && !ctx.Instant() {
		morphProg = pill.AnimateTo("mobile-global-voice-morph", targetProg, ui.Animation{
			Duration: PillMorphDuration,
			Ease:     kit.PixelEaseOut,
		})
	} else {
		morphProg = pill.Jump("mobile-global-voice-morph", targetProg)
	}

	curH := collapsedH + (expandedH-collapsedH)*morphProg
	if isBusy && !expanded && morphProg < 0.01 {
		pill.MinWidth(collapsedW).Height(curH).Padding(0, 12, 0, 12).Gap(7)
	} else {
		curW := collapsedW + (expandedW-collapsedW)*morphProg
		pad := 12 - 6*morphProg
		pill.Width(curW).Height(curH).Padding(0, pad, 0, pad).Gap(7 + morphProg)
	}
	kit.ApplyMobileFloatingPillGlass(ctx, pill, kit.MobileFloatingPillOpts{
		Palette:       p,
		Radius:        curH / 2,
		Interactive:   true,
		Desktop:       c.host.IsDesktopPlatform(),
		GlassMaterial: c.host.GlassMaterial(),
	})
	pill.Radius(curH/2, 0, 0, curH/2).BorderWidth(0.75, 0, 0.75, 0.75).BorderColor(borderCol)

	clockText, clockUrgency := FormatRecordingClock(elapsed)
	clockCol := p.Text
	if clockUrgency == 2 {
		clockCol = p.Danger
	} else if clockUrgency == 1 {
		clockCol = p.Warning
	}

	spec := floatingPillRenderSpec{
		t: t, p: p, tones: tones, tx: tx, voiceBlockID: voiceBlockID,
		clockText: clockText, phase: phase, clockCol: clockCol,
		audioRecording: audioRecording, disableMotion: disableMotion,
	}
	pill.Children(func() {
		if morphProg < 0.45 {
			c.renderMobileVoicePillCollapsed(ctx, spec, morphProg, collapsedH)
			return
		}
		c.renderMobileVoicePillExpanded(ctx, spec, morphProg)
	})
}

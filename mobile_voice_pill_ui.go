package main

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"strings"
	"time"
)

// drawSmoothVoiceWaveform renders a crisp, rounded-capsule scrolling waveform
// (matching T3 Code's ComposerDictationWaveform) from the 64-sample ring buffer.
func drawSmoothVoiceWaveform(
	pt *ui.Painter,
	r ui.Rect,
	levels [agentVoiceWaveBars]float32,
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

// formatVoiceRecordingClock formats the live dictation timer and returns a
// warning severity (0=normal, 1=final 30s warning, 2=final 10s critical)
// switching to remaining countdown in the final 30 seconds before the 5:00 cap.
func formatVoiceRecordingClock(elapsed time.Duration) (text string, urgency int) {
	maxDur := time.Duration(agentVoiceMaxDurationSec) * time.Second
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

// renderVoiceBusySpinner draws a crisp high-contrast circular dot-orbit spinner
// in fg (e.g. p.AccentOnSolid white on an accent button) so preparing/transcribing
// state stays unmistakable in both Dark and Light themes.
func renderVoiceBusySpinner(c *ui.Context, size float32, fg ui.Color, disableMotion bool) ui.Element {
	const dots = 8
	activeIdx := 0
	if !disableMotion && !c.Instant() {
		activeIdx = int((c.Now().UnixMilli() / 85) % dots)
		c.After(85 * time.Millisecond)
	}
	el := ui.Box(c).Size(size, size).Shrink(0)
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
				dist := (activeIdx - i + dots) % dots
				switch dist {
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

// renderMobileDictationToolbar renders the focused, clutter-free T3-aligned
// dictation toolbar in place inside the composer (both compact resting capsule
// and expanded toolbar row): [✕ Cancel] [Smooth scrolling waveform + 0:04 / status] [✓ Confirm / Spinner].
func (a *app) renderMobileDictationToolbar(c *ui.Context, args agentComposerDeckArgs) {
	t, p, surf, tones, tx, blk, btnSize, disableMotion :=
		args.t, args.p, args.surf, args.tones, args.tx, args.blk, args.barHeight, args.disableMotion
	phase := a.agentVoiceDictationPhase(blk.ID)
	if phase == voicePhaseRecording {
		if disableMotion {
			c.After(250 * time.Millisecond)
		} else {
			c.After(agentVoiceSampleInterval)
		}
	}

	if btnSize < 34 {
		btnSize = 34
	}

	// Smooth in-place toolbar flip entrance (no composer height jump).
	row := ui.Row(c.Key("voice-dictate-bar-" + blk.ID)).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(10)
	if !disableMotion && !c.Instant() {
		inited := ui.Local(row, "voice-bar-inited", func() bool { return false })
		if !*inited {
			*inited = true
			row.Jump("voice-bar-enter", 0)
		}
		enter := row.AnimateTo("voice-bar-enter", 1, ui.Animation{
			Duration: voiceToolbarFlipDuration,
			Ease:     kit.PixelEaseOut,
		})
		if enter < 0.999 {
			row.Opacity(enter).Scale(1, 0.72+0.28*enter)
		}
	}

	row.Children(func() {
		visualBtnSz := min(btnSize, float32(36))
		// 1. Leading circular Cancel button (✕)
		cancelBtn := ui.ButtonBase(c.Key("voice-dictate-cancel-"+blk.ID)).
			Size(btnSize, btnSize).Radius(btnSize / 2).Center().Shrink(0).
			Label(tx.AgentVoiceCancelDictation()).Tooltip(tx.AgentVoiceCancelDictation())
		kit.ApplyTouchPressScale(c, cancelBtn, 0.92, disableMotion)
		cancelBtn.Children(func() {
			circle := ui.Box(c).Size(visualBtnSz, visualBtnSz).Radius(visualBtnSz/2).Center().
				Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder)
			if cancelBtn.Pressed() {
				circle.Background(p.Pressed)
			} else if cancelBtn.Hovered() {
				circle.Background(surf.RowHover)
			}
			circle.Children(func() {
				kit.CloseIcon.StandardView(c, tones.Secondary)
			})
		})
		cancelBtn.OnClick(func() {
			a.touchHapticLight(c)
			a.agentCancelVoiceDictation(blk.ID)
		})

		// 2. Center status track: live 64-bar scrolling waveform + tabular timer, or status text
		switch phase {
		case voicePhasePreparing:
			ui.Row(c.Key("voice-dictate-prep-" + blk.ID)).Grow(1).MinWidth(0).AlignItems(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
				ui.Text(c, tx.AgentVoicePreparing()).FontSize(13).FontWeight(500).TextColor(tones.Secondary).SingleLine()
			})
		case voicePhaseTranscribing:
			ui.Row(c.Key("voice-dictate-transcribing-" + blk.ID)).Grow(1).MinWidth(0).AlignItems(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
				ui.Text(c, tx.AgentVoiceTranscribing()).FontSize(13).FontWeight(500).TextColor(tones.Secondary).SingleLine()
				if a.agent.mediaModals.voice.dictationElapsed > 0 {
					ui.Text(c, kit.FormatAudioClock(a.agent.mediaModals.voice.dictationElapsed)).FontSize(12).FontWeight(500).
						FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine().Shrink(0)
				}
			})
		default: // voicePhaseRecording
			elapsed := a.agentVoiceElapsed(blk.ID, c.Now())
			levels := a.agentVoiceLevelsAt(blk.ID, c.Now())
			ui.Row(c.Key("voice-dictate-live-" + blk.ID)).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(10).Children(func() {
				waveBox := ui.Box(c.Key("voice-dictate-wave-" + blk.ID)).Grow(1).MinWidth(48).Height(26).
					Label(tx.AgentVoiceDictating()).Tooltip(tx.AgentVoiceDictating())
				activeCol := p.Text
				idleCol := p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.22, 0.16))
				waveBox.Draw(func(pt *ui.Painter, r ui.Rect) {
					drawSmoothVoiceWaveform(pt, r, levels, activeCol, idleCol, agentVoiceWaveBars, disableMotion)
				})
				clockText, clockUrgency := formatVoiceRecordingClock(elapsed)
				clockCol := p.Text
				if clockUrgency == 2 {
					clockCol = p.Danger
				} else if clockUrgency == 1 {
					clockCol = p.Warning
				}
				ui.Text(c, clockText).FontSize(13).FontWeight(600).
					FontFeatures("tnum").TextColor(clockCol).SingleLine().Shrink(0)
			})
		}

		// 3. Trailing circular Primary Confirm button (✓) — morphs into high-contrast Spinner during preparing/transcribing
		busy := phase == voicePhasePreparing || phase == voicePhaseTranscribing
		confirmBtn := ui.ButtonBase(c.Key("voice-dictate-confirm-"+blk.ID)).
			Size(btnSize, btnSize).Radius(btnSize / 2).Center().Shrink(0).
			Label(tx.AgentVoiceConfirmDictation()).Tooltip(tx.AgentVoiceConfirmDictation()).
			Disabled(busy)
		if !busy {
			kit.ApplyTouchPressScale(c, confirmBtn, 0.92, disableMotion)
		}
		confirmBtn.Children(func() {
			circleBg := p.Accent
			if busy {
				circleBg = p.Accent.Alpha(0.88)
			} else if confirmBtn.Pressed() {
				circleBg = p.Accent.Alpha(0.85)
			} else if confirmBtn.Hovered() {
				circleBg = p.Accent.Alpha(0.92)
			}
			circle := ui.Box(c).Size(visualBtnSz, visualBtnSz).Radius(visualBtnSz/2).Center().
				Background(circleBg).InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.26))
			circle.Children(func() {
				if busy {
					renderVoiceBusySpinner(c, 15, p.AccentOnSolid, disableMotion)
				} else {
					kit.CheckIcon.StandardView(c, p.AccentOnSolid)
				}
			})
		})
		confirmBtn.OnClick(func() {
			if busy {
				return
			}
			a.touchHapticMedium(c)
			a.agentFinishVoiceDictationAt(blk.ID, c.Now())
		})
	})
}

// MARK: - V4: Right-Edge Docked Morphing Global Floating Voice Control

func (a *app) voiceThreadTitle(tx locales.Messages, blockID string) string {
	if a == nil || blockID == "" {
		return tx.MobileVoiceReturnToThread()
	}
	if blk := a.ensureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok {
			if title := strings.TrimSpace(sess.Title); title != "" {
				return title
			}
		}
	}
	return tx.MobileVoiceReturnToThread()
}

func (a *app) isVoiceTargetComposerVisibleOnScreen(voiceBlockID string) bool {
	if a == nil || voiceBlockID == "" {
		return false
	}
	if a.settings.Window.InWindowOpen || a.usage.Open || a.shell().Onboarding.Open || a.shell().Screensaver.Open || a.agent.paletteNav.paletteOpen {
		return false
	}
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if win == nil || win.FocusedBlockID != voiceBlockID {
		return false
	}
	if a.usesPhoneSessionRoot() {
		return !a.compactNavA.phoneOnSessionList && !a.canPopCompactPane()
	}
	if a.compactNavA.compactWorkspace {
		return !a.compactNavA.compactSidebarOpen && !a.canPopCompactPane()
	}
	return true
}

func (a *app) navigateToVoiceBlock(voiceBlockID string) {
	if a == nil || voiceBlockID == "" {
		return
	}
	a.settings.Window.InWindowOpen = false
	a.usage.Open = false
	a.agent.paletteNav.paletteOpen = false
	a.compactNavA.compactSidebarOpen = false
	a.enterPhoneThreadView()
	if a.canPopCompactPane() {
		a.popToPrimaryPane()
	}
	if w := a.ensureLayout().activeWindow(); w != nil {
		w.FocusedBlockID = voiceBlockID
	}
	a.agent.mediaModals.voice.floatingExpanded = false
	a.markVisibleActiveSessionRead()
	a.invalidateAllWindows()
}

// renderMobileFloatingVoicePill renders a right-edge docked, expandable glass
// voice control (matching T3 Code's GlobalVoiceInputControl) whenever voice
// dictation, recording, or a voice error is active while the user is away from
// the target thread's composer (Session List, Diff, Settings, Usage, iPad split).
// Zero overhead and zero timers when idle.
type mobileVoicePillRenderSpec struct {
	t              *ui.Theme
	p              kit.Palette
	tones          agentTones
	tx             locales.Messages
	voiceBlockID   string
	clockText      string
	phase          agentVoicePhase
	clockCol       ui.Color
	audioRecording bool
	disableMotion  bool
}

func (a *app) renderMobileVoicePillCollapsed(c *ui.Context, spec mobileVoicePillRenderSpec, morphProg, collapsedH float32) {
	p, tx := spec.p, spec.tx
	isBusy := spec.phase == voicePhasePreparing || spec.phase == voicePhaseTranscribing
	isError := spec.phase == voicePhaseError
	expandBtn := ui.ButtonBase(c.Key("mobile-global-voice-expand")).
		Height(collapsedH - 4).Radius((collapsedH - 4) / 2).Gap(7).
		AlignItems(ui.Center).Center().
		Opacity(max(0, 1-morphProg/0.45)).
		Label(tx.MobileVoiceExpandPill()).Tooltip(tx.MobileVoiceExpandPill())
	kit.ApplyTouchPressScale(c, expandBtn, 0.94, spec.disableMotion)
	expandBtn.Children(func() {
		switch {
		case isError:
			ui.Box(c).Size(8, 8).Radius(4).Background(p.Danger).Shrink(0)
			ui.Text(c, tx.AgentRetryAction()).FontSize(12).FontWeight(600).TextColor(p.Danger).SingleLine().Shrink(0)
		case isBusy:
			renderVoiceBusySpinner(c, 13, p.Accent, spec.disableMotion)
			ui.Text(c, tx.AgentVoiceTranscribing()).FontSize(11.5).FontWeight(600).TextColor(p.Text).SingleLine().Shrink(0)
		default:
			dotAlpha := float32(1)
			if !spec.disableMotion && !c.Instant() {
				phase := math.Mod(float64(c.Now().UnixMilli())/1000.0, 1.4) / 1.4
				dotAlpha = float32(0.55 + 0.45*0.5*(1+math.Cos(phase*2*math.Pi)))
			}
			ui.Box(c.Key("mobile-global-voice-dot")).Size(8, 8).Radius(4).
				Background(p.Danger.Alpha(dotAlpha)).Shrink(0)
			ui.Text(c, spec.clockText).FontSize(12.5).FontWeight(600).
				FontFeatures("tnum").TextColor(spec.clockCol).SingleLine().Shrink(0)
		}
	})
	expandBtn.OnClick(func() {
		a.touchHapticSelection(c)
		a.agent.mediaModals.voice.floatingExpanded = true
		c.Invalidate()
	})
}

func (a *app) renderMobileVoicePillErrorRow(c *ui.Context, spec mobileVoicePillRenderSpec) {
	p, tx, voiceBlockID, disableMotion := spec.p, spec.tx, spec.voiceBlockID, spec.disableMotion
	msg := a.agentVoiceErrorMessage(tx, a.agent.mediaModals.voice.errorCode)
	ui.Text(c, msg).FontSize(12).FontWeight(500).TextColor(p.Danger).
		Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Selectable()

	if a.agent.mediaModals.voice.errorAction == voiceErrActionRetry {
		retryBtn := ui.ButtonBase(c.Key("mobile-global-voice-retry")).
			Height(30).Padding(0, 10).Radius(15).Center().Shrink(0).
			Background(p.Accent).Label(tx.AgentRetryAction()).Tooltip(tx.AgentRetryAction())
		kit.ApplyTouchPressScale(c, retryBtn, 0.92, disableMotion)
		retryBtn.Children(func() {
			ui.Text(c, tx.AgentRetryAction()).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
		})
		retryBtn.OnClick(func() {
			a.touchHapticSelection(c)
			a.agentStartVoiceDictation(voiceBlockID)
		})
	} else if a.agent.mediaModals.voice.errorAction == voiceErrActionSettings {
		errCode := a.agent.mediaModals.voice.errorCode
		setBtn := ui.ButtonBase(c.Key("mobile-global-voice-settings")).
			Height(30).Padding(0, 10).Radius(15).Center().Shrink(0).
			Background(p.Accent).Label(tx.AgentVoiceOpenSettings()).Tooltip(tx.AgentVoiceOpenSettings())
		kit.ApplyTouchPressScale(c, setBtn, 0.92, disableMotion)
		setBtn.Children(func() {
			ui.Text(c, tx.AgentVoiceOpenSettings()).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
		})
		setBtn.OnClick(func() {
			a.touchHapticSelection(c)
			a.agentOpenVoiceSettings(errCode)
		})
	}
}

func (a *app) renderMobileVoicePillExpanded(c *ui.Context, spec mobileVoicePillRenderSpec, morphProg float32) {
	t, p, tones, tx := spec.t, spec.p, spec.tones, spec.tx
	voiceBlockID, phase, disableMotion, audioRecording := spec.voiceBlockID, spec.phase, spec.disableMotion, spec.audioRecording
	isRecording := phase == voicePhaseRecording || audioRecording
	isBusy := phase == voicePhasePreparing || phase == voicePhaseTranscribing
	isError := phase == voicePhaseError

	threadTitle := a.voiceThreadTitle(tx, voiceBlockID)
	expandedAlpha := float32(1)
	if morphProg < 0.999 {
		expandedAlpha = max(0, min(1, (morphProg-0.45)/0.55))
	}
	inner := ui.Row(c.Key("mobile-global-voice-expanded-inner")).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(8)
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
		cancelBtn := ui.ButtonBase(c.Key("mobile-global-voice-cancel")).
			Size(38, 38).Radius(19).Center().Shrink(0).
			Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).
			Label(cancelLabel).Tooltip(cancelLabel)
		kit.ApplyTouchPressScale(c, cancelBtn, 0.92, disableMotion)
		cancelBtn.Children(func() { kit.CloseIcon.StandardView(c, tones.Secondary) })
		cancelBtn.OnClick(func() {
			a.touchHapticLight(c)
			switch {
			case isError:
				a.agentDismissVoiceError(voiceBlockID)
			case audioRecording:
				a.agentCancelVoiceRecord(voiceBlockID)
			default:
				a.agentCancelVoiceDictation(voiceBlockID)
			}
		})

		if isError {
			a.renderMobileVoicePillErrorRow(c, spec)
			return
		}

		returnBtn := ui.ButtonBase(c.Key("mobile-global-voice-return")).
			Height(40).Padding(0, 4).Radius(8).Grow(1).MinWidth(0).
			AlignItems(ui.Center).Justify(ui.Start).Gap(6).
			Label(tx.MobileVoiceReturnToThread()).Tooltip(tx.MobileVoiceReturnToThread())
		kit.ApplyTouchPressScale(c, returnBtn, 0.96, disableMotion)
		returnBtn.Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, threadTitle).FontSize(12).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
				statusText := tx.AgentVoiceDictating()
				if audioRecording {
					statusText = tx.AgentVoiceRecording()
				} else if phase == voicePhasePreparing {
					statusText = tx.AgentVoicePreparing()
				} else if phase == voicePhaseTranscribing {
					statusText = tx.AgentVoiceTranscribing()
				}
				ui.Text(c, statusText).FontSize(10.5).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			})
			if isRecording {
				levels := a.agentVoiceLevelsAt(voiceBlockID, c.Now())
				wave := ui.Box(c.Key("mobile-global-voice-wave")).Size(38, 18).Shrink(0)
				activeCol := p.Danger
				idleCol := p.Text.Alpha(kit.MapBoolFloat(t.Dark, 0.24, 0.18))
				wave.Draw(func(pt *ui.Painter, r ui.Rect) {
					drawSmoothVoiceWaveform(pt, r, levels, activeCol, idleCol, 8, disableMotion)
				})
				ui.Text(c, spec.clockText).FontSize(12).FontWeight(600).
					FontFeatures("tnum").TextColor(spec.clockCol).SingleLine().Shrink(0)
			}
		})
		returnBtn.OnClick(func() {
			a.touchHapticSelection(c)
			a.navigateToVoiceBlock(voiceBlockID)
		})

		confirmLabel := tx.AgentVoiceConfirmDictation()
		if audioRecording {
			confirmLabel = tx.AgentVoiceDone()
		}
		confirmBtn := ui.ButtonBase(c.Key("mobile-global-voice-stop")).
			Size(38, 38).Radius(19).Center().Shrink(0).
			Background(p.Accent).Label(confirmLabel).Tooltip(confirmLabel).
			Disabled(isBusy)
		if isBusy {
			confirmBtn.Background(p.Accent.Alpha(0.88))
		} else {
			kit.ApplyTouchPressScale(c, confirmBtn, 0.92, disableMotion)
		}
		confirmBtn.Children(func() {
			if isBusy {
				renderVoiceBusySpinner(c, 13, p.AccentOnSolid, disableMotion)
			} else {
				kit.CheckIcon.StandardView(c, p.AccentOnSolid)
			}
		})
		confirmBtn.OnClick(func() {
			if isBusy {
				return
			}
			a.touchHapticMedium(c)
			if audioRecording {
				a.agentFinishVoiceRecord(voiceBlockID)
			} else {
				a.agentFinishVoiceDictationAt(voiceBlockID, c.Now())
			}
		})
	})
}

func (a *app) renderMobileFloatingVoicePill(
	c *ui.Context, t *ui.Theme, p kit.Palette, _ kit.UIMetrics, _ float32,
) {
	if a == nil || (!a.agentVoiceIsActive("") && !a.agentVoiceHasError("")) {
		return
	}
	voiceBlockID := a.agent.mediaModals.voice.blockID
	if voiceBlockID == "" {
		return
	}
	if a.isVoiceTargetComposerVisibleOnScreen(voiceBlockID) {
		a.agent.mediaModals.voice.floatingExpanded = false
		return
	}

	disableMotion := a.agentMotionDisabled(c)
	phase := a.agentVoiceDictationPhase(voiceBlockID)
	audioRecording := a.agentVoiceIsRecording(voiceBlockID)
	isRecording := phase == voicePhaseRecording || audioRecording
	isBusy := phase == voicePhasePreparing || phase == voicePhaseTranscribing
	isError := phase == voicePhaseError

	if isRecording {
		if disableMotion {
			c.After(250 * time.Millisecond)
		} else {
			c.After(agentVoiceSampleInterval)
		}
	}

	tx := a.msg()
	tones := a.agentChatTones(t, p)
	elapsed := a.agentVoiceElapsed(voiceBlockID, c.Now())
	winW, _ := c.Size()
	expanded := a.agent.mediaModals.voice.floatingExpanded
	bottomY := a.viewport.HWBottom + 64

	if expanded {
		scrim := ui.Box(c.Key("mobile-global-voice-backdrop")).Absolute().Fill().ZIndex(27).
			Label(tx.MobileVoiceCollapsePill())
		scrim.OnClick(func() {
			a.touchHapticLight(c)
			a.agent.mediaModals.voice.floatingExpanded = false
			c.Invalidate()
		})
	}

	const collapsedW, collapsedH, expandedH = float32(82), float32(44), float32(50)
	expandedW := min(float32(332), max(float32(236), winW-16))

	borderCol := p.BorderStrong
	if isRecording {
		borderCol = p.Danger.Alpha(0.55)
	} else if isError {
		borderCol = p.Danger.Alpha(0.65)
	} else if isBusy {
		borderCol = p.Accent.Alpha(0.45)
	}

	pill := ui.Row(c.Key("mobile-global-voice-pill")).
		Absolute().Right(0).Bottom(bottomY).ZIndex(28).
		AlignItems(ui.Center).Clip().
		Shadow(0, 6, 20, 0, ui.RGBA(0, 0, 0, kit.MapBoolFloat(t.Dark, 0.36, 0.16)))

	targetProg := kit.MapBoolFloat(expanded, 1, 0)
	morphProg := targetProg
	if !disableMotion && !c.Instant() {
		morphProg = pill.AnimateTo("mobile-global-voice-morph", targetProg, ui.Animation{
			Duration: voicePillMorphDuration,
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
	kit.ApplyMobileFloatingPillGlass(c, pill, kit.MobileFloatingPillOpts{Palette: p, Radius: curH/2, Interactive: true, Hovered: false, Pressed: false, Desktop: a.isDesktopPlatform(), GlassMaterial: a.material == 0})
	pill.Radius(curH/2, 0, 0, curH/2).BorderWidth(0.75, 0, 0.75, 0.75).BorderColor(borderCol)

	clockText, clockUrgency := formatVoiceRecordingClock(elapsed)
	clockCol := p.Text
	if clockUrgency == 2 {
		clockCol = p.Danger
	} else if clockUrgency == 1 {
		clockCol = p.Warning
	}

	spec := mobileVoicePillRenderSpec{
		t: t, p: p, tones: tones, tx: tx, voiceBlockID: voiceBlockID,
		clockText: clockText, phase: phase, clockCol: clockCol,
		audioRecording: audioRecording, disableMotion: disableMotion,
	}
	pill.Children(func() {
		if morphProg < 0.45 {
			a.renderMobileVoicePillCollapsed(c, spec, morphProg, collapsedH)
			return
		}
		a.renderMobileVoicePillExpanded(c, spec, morphProg)
	})
}

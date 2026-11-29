package main

import (
	"context"
	"github.com/egoist/mygo/ui"
	"kong/internal/mobilevoice"
	"kong/internal/ui/kit"
	"kong/locales"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (a *app) agentStartVoiceDictationPrepared(
	blockID string,
	gen uint64,
	ctx context.Context,
	factory func() (mobilevoice.Service, error),
) {
	if factory == nil {
		factory = mobilevoice.NewService
	}
	wavPath := a.voiceDictationTempWAVPath(blockID)
	runStart := func() {
		svc, err := factory()
		if err != nil {
			a.agentRunOnMain(func() {
				a.setVoiceDictationError(blockID, gen, voiceErrUnavailable, voiceErrActionNone, err.Error())
			})
			return
		}
		if ctx.Err() != nil {
			_ = svc.Close()
			return
		}

		capInfo, capErr := svc.SpeechAvailable()
		if capErr != nil || !capInfo.Available {
			_ = svc.Close()
			detail := ""
			if capErr != nil {
				detail = capErr.Error()
			}
			a.agentRunOnMain(func() {
				a.setVoiceDictationError(blockID, gen, voiceErrUnavailable, voiceErrActionNone, detail)
			})
			return
		}

		auth, authErr := svc.SpeechAuthorized()
		if authErr == nil && !auth {
			auth, authErr = svc.RequestSpeechPermission(ctx)
		}
		if ctx.Err() != nil {
			_ = svc.Close()
			return
		}
		if authErr != nil || !auth {
			_ = svc.Close()
			detail := ""
			if authErr != nil {
				detail = authErr.Error()
			}
			a.agentRunOnMain(func() {
				a.setVoiceDictationError(blockID, gen, voiceErrSpeechDenied, voiceErrActionSettings, detail)
			})
			return
		}

		if mkErr := os.MkdirAll(filepath.Dir(wavPath), 0o755); mkErr != nil {
			_ = svc.Close()
			a.agentRunOnMain(func() {
				a.setVoiceDictationError(blockID, gen, voiceErrStartFailed, voiceErrActionRetry, mkErr.Error())
			})
			return
		}

		// Prepare / download the on-device speech asset concurrently while recording begins
		// (matching T3 Code's prepareVoiceTranscription so recording starts immediately).
		prepDone := make(chan struct{})
		var prepLocale string
		var prepErr error
		if a.winLifecycle.runtimeReady || a.agent.mediaModals.voice.dictationAsync {
			go func() {
				defer close(prepDone)
				prepLocale, prepErr = svc.PrepareTranscription(ctx, "")
			}()
		} else {
			prepLocale, prepErr = svc.PrepareTranscription(ctx, "")
			close(prepDone)
		}

		preferBuiltIn := a.prefs.Interface.VoicePreferBuiltInMic
		if startErr := svc.StartRecording(wavPath, agentVoiceMaxDurationSec, preferBuiltIn); startErr != nil {
			_ = svc.CancelRecording()
			_ = svc.Close()
			_ = os.Remove(wavPath)
			a.agentRunOnMain(func() {
				a.setVoiceDictationError(blockID, gen, voiceErrStartFailed, voiceErrActionRetry, startErr.Error())
			})
			return
		}

		if ctx.Err() != nil {
			_ = svc.CancelRecording()
			_ = svc.Close()
			_ = os.Remove(wavPath)
			return
		}

		a.agentRunOnMain(func() {
			if a.agent.mediaModals.voice.reqGeneration != gen || a.agent.mediaModals.voice.phase != voicePhasePreparing {
				_ = svc.CancelRecording()
				_ = svc.Close()
				_ = os.Remove(wavPath)
				return
			}
			a.agent.mediaModals.voice.dictationSvc = svc
			a.agent.mediaModals.voice.dictationWAVPath = wavPath
			a.agent.mediaModals.voice.dictationLocale = capInfo.PreferredLocale
			a.agent.mediaModals.voice.dictationPrepDone = prepDone
			a.agent.mediaModals.voice.dictationStartedAt = time.Now()
			a.agent.mediaModals.voice.dictationElapsed = 0
			a.agent.mediaModals.voice.lastSample = time.Time{}
			a.agent.mediaModals.voice.levels = [agentVoiceWaveBars]float32{}
			a.agent.mediaModals.voice.phase = voicePhaseRecording
			a.agentInvalidateWindows()

			// Store prep results atomically once prepDone closes.
			go func() {
				<-prepDone
				a.agentRunOnMain(func() {
					if a.agent.mediaModals.voice.reqGeneration != gen {
						return
					}
					a.agent.mediaModals.voice.dictationPrepLocale = prepLocale
					a.agent.mediaModals.voice.dictationPrepErr = prepErr
				})
			}()

			// Watchdog only lives during active recording (zero goroutines when idle)
			// so backgrounding, calls, route loss, or 5-min duration cap are handled even
			// when the UI frame loop is paused.
			if a.winLifecycle.runtimeReady || a.agent.mediaModals.voice.dictationAsync {
				go a.runVoiceInterruptionWatchdog(ctx, svc, blockID, gen)
			}
		})
	}

	if a.winLifecycle.runtimeReady || a.agent.mediaModals.voice.dictationAsync {
		go runStart()
	} else {
		runStart()
	}
}

func (a *app) runVoiceInterruptionWatchdog(ctx context.Context, svc mobilevoice.Service, blockID string, gen uint64) {
	ticker := time.NewTicker(voiceWatchdogInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			st, err := svc.Metering()
			if err != nil {
				return
			}
			if st.Interrupted {
				reason := st.InterruptReason
				a.agentRunOnMain(func() {
					a.handleVoiceRecordingInterruption(blockID, gen, reason)
				})
				return
			}
		}
	}
}

func (a *app) handleVoiceRecordingInterruption(blockID string, gen uint64, reason string) {
	if a == nil || a.agent.mediaModals.voice.reqGeneration != gen || a.agent.mediaModals.voice.phase != voicePhaseRecording {
		return
	}
	// Reaching the 5-minute capture cap automatically finishes and transcribes the recording.
	if reason == "duration-limit" {
		a.agentFinishVoiceDictation(blockID)
		return
	}
	// When headphones or a USB mic unplug mid-sentence, native capture finalizes and
	// preserves any recorded WAV >= 0.25s; transcribe it instead of throwing away speech.
	if reason == "route-lost" && a.agent.mediaModals.voice.dictationWAVPath != "" {
		if st, err := os.Stat(a.agent.mediaModals.voice.dictationWAVPath); err == nil && st.Size() > 44 {
			a.agentFinishVoiceDictation(blockID)
			return
		}
	}
	svc := a.agent.mediaModals.voice.dictationSvc
	cancel := a.agent.mediaModals.voice.dictationCancel
	wavPath := a.agent.mediaModals.voice.dictationWAVPath
	if cancel != nil {
		cancel()
	}
	if svc != nil {
		_ = svc.CancelRecording()
		_ = svc.Close()
	}
	if wavPath != "" {
		_ = os.Remove(wavPath)
	}
	code := voiceErrInterrupted
	if reason == "background" {
		code = voiceErrBackground
	}
	a.setVoiceDictationError(blockID, gen, code, voiceErrActionRetry, "")
}

func (a *app) agentFinishVoiceDictation(blockID string) {
	a.agentFinishVoiceDictationAt(blockID, time.Now())
}

func (a *app) agentFinishVoiceDictationAt(blockID string, now time.Time) {
	if a == nil || a.agentVoiceDictationPhase(blockID) != voicePhaseRecording {
		return
	}
	gen := a.agent.mediaModals.voice.reqGeneration
	targetBlock := a.agent.mediaModals.voice.blockID
	svc := a.agent.mediaModals.voice.dictationSvc
	wavPath := a.agent.mediaModals.voice.dictationWAVPath
	prepDone := a.agent.mediaModals.voice.dictationPrepDone
	fallbackLocale := a.agent.mediaModals.voice.dictationLocale
	snapshot := a.agent.mediaModals.voice.dictationSnapshot

	a.agent.mediaModals.voice.dictationElapsed = a.agentVoiceElapsed(targetBlock, now)
	contextualTerms := a.collectVoiceContextualTerms(targetBlock)
	// Replace recording ctx (stops watchdog) with a fresh transcribing ctx so Cancel still aborts transcription.
	if a.agent.mediaModals.voice.dictationCancel != nil {
		a.agent.mediaModals.voice.dictationCancel()
	}
	transcribeCtx, transcribeCancel := context.WithCancel(context.Background())
	a.agent.mediaModals.voice.dictationCancel = transcribeCancel
	a.agent.mediaModals.voice.phase = voicePhaseTranscribing
	a.agentInvalidateWindows()

	runTranscribe := func() {
		defer func() {
			if svc != nil {
				_ = svc.Close()
			}
		}()
		if svc == nil || wavPath == "" {
			a.agentRunOnMain(func() {
				a.setVoiceDictationError(targetBlock, gen, voiceErrTranscriptionFailed, voiceErrActionRetry, "")
			})
			return
		}

		// Stop recording & immediately release AVAudioSession so Bluetooth/music resume
		// while transcription runs on the finalized WAV file.
		_, _ = svc.StopRecording()
		if transcribeCtx.Err() != nil {
			_ = os.Remove(wavPath)
			return
		}

		// Wait for model preparation if still finishing.
		if prepDone != nil {
			select {
			case <-prepDone:
			case <-transcribeCtx.Done():
				_ = os.Remove(wavPath)
				return
			}
		}

		locale := fallbackLocale
		var prepErr error
		a.agentRunOnMain(func() {
			if a.agent.mediaModals.voice.reqGeneration == gen {
				if a.agent.mediaModals.voice.dictationPrepLocale != "" {
					locale = a.agent.mediaModals.voice.dictationPrepLocale
				}
				prepErr = a.agent.mediaModals.voice.dictationPrepErr
			}
		})
		if prepErr != nil {
			_ = os.Remove(wavPath)
			code := voiceErrTranscriptionFailed
			if strings.Contains(strings.ToLower(prepErr.Error()), "locale") || strings.Contains(strings.ToLower(prepErr.Error()), "language") {
				code = voiceErrUnsupportedLocale
			}
			a.agentRunOnMain(func() {
				a.setVoiceDictationError(targetBlock, gen, code, voiceErrActionRetry, prepErr.Error())
			})
			return
		}

		transcript, err := svc.TranscribeFile(transcribeCtx, wavPath, locale, contextualTerms)
		if transcribeCtx.Err() != nil {
			_ = os.Remove(wavPath)
			return
		}
		if err != nil {
			// Retain the finalized WAV file so tapping Retry re-transcribes without re-recording!
			a.agentRunOnMain(func() {
				if a.agent.mediaModals.voice.reqGeneration != gen {
					_ = os.Remove(wavPath)
					return
				}
				a.agent.mediaModals.voice.retryWAVPath = wavPath
				a.agent.mediaModals.voice.retryLocale = locale
				a.agent.mediaModals.voice.retryOwnerKey = snapshot.ownerKey
				a.agent.mediaModals.voice.retryBlockID = targetBlock
				a.setVoiceDictationError(targetBlock, gen, voiceErrTranscriptionFailed, voiceErrActionRetry, err.Error())
			})
			return
		}

		a.agentRunOnMain(func() {
			if a.agent.mediaModals.voice.reqGeneration != gen {
				_ = os.Remove(wavPath)
				return
			}
			a.commitTranscribedVoiceDraft(targetBlock, gen, snapshot, wavPath, transcript, locale)
		})
	}

	if a.winLifecycle.runtimeReady || a.agent.mediaModals.voice.dictationAsync {
		go runTranscribe()
	} else {
		runTranscribe()
	}
}

func (a *app) agentRetryVoiceTranscription(blockID string) {
	if a == nil || blockID == "" || a.agent.mediaModals.voice.retryWAVPath == "" {
		return
	}
	wavPath := a.agent.mediaModals.voice.retryWAVPath
	locale := a.agent.mediaModals.voice.retryLocale
	snapshot := a.captureVoiceDraftSnapshot(blockID)
	contextualTerms := a.collectVoiceContextualTerms(blockID)
	gen := a.agent.mediaModals.voice.reqGeneration + 1
	ctx, cancel := context.WithCancel(context.Background())

	factory := a.agent.mediaModals.voice.dictationServiceFactory
	if factory == nil {
		factory = mobilevoice.NewService
	}

	next := a.agent.mediaModals.voice.resetPreservingPrefs(gen)
	next.blockID = blockID
	next.phase = voicePhaseTranscribing
	next.dictationCancel = cancel
	next.dictationWAVPath = wavPath
	next.dictationLocale = locale
	next.dictationSnapshot = snapshot
	next.retryWAVPath = wavPath
	next.retryLocale = locale
	next.retryOwnerKey = snapshot.ownerKey
	next.retryBlockID = blockID
	a.agent.mediaModals.voice = next
	a.agentInvalidateWindows()

	runRetry := func() {
		svc, err := factory()
		if err != nil {
			a.agentRunOnMain(func() {
				a.setVoiceDictationError(blockID, gen, voiceErrUnavailable, voiceErrActionNone, err.Error())
			})
			return
		}
		defer func() { _ = svc.Close() }()

		transcript, err := svc.TranscribeFile(ctx, wavPath, locale, contextualTerms)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			a.agentRunOnMain(func() {
				a.setVoiceDictationError(blockID, gen, voiceErrTranscriptionFailed, voiceErrActionRetry, err.Error())
			})
			return
		}
		a.agentRunOnMain(func() {
			if a.agent.mediaModals.voice.reqGeneration != gen {
				return
			}
			a.commitTranscribedVoiceDraft(blockID, gen, snapshot, wavPath, transcript, locale)
		})
	}

	if a.winLifecycle.runtimeReady || a.agent.mediaModals.voice.dictationAsync {
		go runRetry()
	} else {
		runRetry()
	}
}

func (a *app) commitTranscribedVoiceDraft(
	blockID string,
	gen uint64,
	snapshot voiceDraftSnapshot,
	wavPath string,
	transcript string,
	locale string,
) {
	pv := a.agent.ensurePaneView(blockID)
	curOwner := a.voiceDraftOwnerKey(blockID)
	res := resolveVoiceTranscriptCommit(snapshot, curOwner, pv.draft, transcript, locale)
	switch res.kind {
	case voiceCommitStale:
		a.clearRetryVoiceRecording()
		if wavPath != "" {
			_ = os.Remove(wavPath)
		}
		a.setVoiceDictationError(blockID, gen, voiceErrDraftChanged, voiceErrActionRetry, "")
		return
	case voiceCommitEmpty:
		a.clearRetryVoiceRecording()
		if wavPath != "" {
			_ = os.Remove(wavPath)
		}
		a.setVoiceDictationError(blockID, gen, voiceErrNoSpeech, voiceErrActionRetry, "")
		return
	}

	preDraft := pv.draft
	pv.draft = res.text
	pv.triggerUI.pendingTextReplace = &agentPendingReplace{
		Start:    res.startRune,
		End:      res.endRune,
		Text:     res.insertion,
		HasPre:   true,
		PreText:  preDraft,
		PostText: res.text,
	}
	pv.triggerUI.composerSelStart = res.cursorRune
	pv.triggerUI.composerSelEnd = res.cursorRune
	pv.triggerUI.composerSelTracked = true

	a.clearRetryVoiceRecording()
	if wavPath != "" {
		_ = os.Remove(wavPath)
	}
	a.agent.mediaModals.voice = a.agent.mediaModals.voice.resetPreservingPrefs(gen + 1)
	a.agentInvalidateWindows()
}

func (a *app) agentCancelVoiceDictation(blockID string) {
	if a == nil {
		return
	}
	if a.agent.mediaModals.voice.phase == "" || a.agent.mediaModals.voice.phase == voicePhaseIdle {
		return
	}
	if blockID != "" && a.agent.mediaModals.voice.blockID != blockID {
		return
	}
	svc := a.agent.mediaModals.voice.dictationSvc
	cancel := a.agent.mediaModals.voice.dictationCancel
	wavPath := a.agent.mediaModals.voice.dictationWAVPath
	a.clearRetryVoiceRecording()
	a.agent.mediaModals.voice.cancelGuide()
	a.agent.mediaModals.voice = a.agent.mediaModals.voice.resetPreservingPrefs(a.agent.mediaModals.voice.reqGeneration + 1)
	if cancel != nil {
		cancel()
	}
	if svc != nil {
		_ = svc.CancelRecording()
		_ = svc.Close()
	}
	if wavPath != "" {
		_ = os.Remove(wavPath)
	}
	a.agentInvalidateWindows()
}

func (a *app) agentVoiceErrorMessage(tx locales.Messages, code agentVoiceErrorCode) string {
	switch code {
	case voiceErrMicDenied:
		return tx.AgentVoiceMicDenied()
	case voiceErrSpeechDenied:
		return tx.AgentVoiceSpeechDenied()
	case voiceErrUnavailable:
		return tx.AgentVoiceErrUnavailable()
	case voiceErrUnsupportedLocale:
		return tx.AgentVoiceErrUnsupportedLocale()
	case voiceErrStartFailed:
		return tx.AgentVoiceErrStartFailed()
	case voiceErrInterrupted:
		return tx.AgentVoiceErrInterrupted()
	case voiceErrBackground:
		return tx.AgentVoiceErrBackground()
	case voiceErrTranscriptionFailed:
		return tx.AgentVoiceErrTranscriptionFailed()
	case voiceErrNoSpeech:
		return tx.AgentVoiceErrNoSpeech()
	case voiceErrDraftChanged:
		return tx.AgentVoiceErrDraftChanged()
	default:
		return tx.AgentVoiceErrTranscriptionFailed()
	}
}

// MARK: - V3: Clean Single-Purpose In-Place Dictation Toolbar & Inline Error

// renderAgentComposerDictationError renders a compact, actionable inline error banner
// inside the composer card whenever voice dictation failed or lacked permissions.
func (a *app) renderAgentComposerDictationError(
	c *ui.Context, p kit.Palette, surf kit.AgentSurfaceSpec,
	tx locales.Messages, blk *UIBlock,
) {
	if a == nil || blk == nil || !a.agentVoiceHasError(blk.ID) {
		return
	}
	msg := a.agentVoiceErrorMessage(tx, a.agent.mediaModals.voice.errorCode)
	action := a.agent.mediaModals.voice.errorAction
	ui.Row(c.Key("voice-dictation-err-"+blk.ID)).FillWidth().Padding(6, 10).Radius(10).Gap(8).AlignItems(ui.Center).
		Background(p.DangerContainer).Border(0.5, p.Danger.Alpha(0.32)).Children(func() {
		agentMicIcon.StandardView(c, p.DangerOnContainer).Shrink(0)
		ui.Text(c, msg).FontSize(12).TextColor(p.DangerOnContainer).Grow(1).MinWidth(0).Selectable()

		errBtnH := float32(24)
		errBtnR := float32(7)
		errDismissSz := float32(22)
		if a.useTouchUI(c) {
			errBtnH = 32
			errBtnR = errBtnH / 2
			errDismissSz = 30
		}
		if action == voiceErrActionRetry {
			retryBtn := ui.ButtonBase(c.Key("voice-err-retry-"+blk.ID)).
				Height(errBtnH).Padding(0, 10).Radius(errBtnR).Center().Shrink(0).
				Background(p.Danger.Alpha(0.18)).Border(0.5, p.Danger.Alpha(0.35)).
				Label(tx.AgentRetryAction()).Tooltip(tx.AgentRetryAction())
			if retryBtn.Pressed() {
				retryBtn.Background(p.Danger.Alpha(0.28))
			}
			kit.ApplyTouchPressScale(c, retryBtn, 0.94, a.agentMotionDisabled(c))
			retryBtn.Children(func() {
				ui.Text(c, tx.AgentRetryAction()).FontSize(11.5).FontWeight(600).TextColor(p.DangerOnContainer).SingleLine()
			})
			retryBtn.OnClick(func() {
				a.touchHapticSelection(c)
				a.agentStartVoiceDictation(blk.ID)
			})
		} else if action == voiceErrActionSettings {
			setBtn := ui.ButtonBase(c.Key("voice-err-settings-"+blk.ID)).
				Height(errBtnH).Padding(0, 10).Radius(errBtnR).Center().Shrink(0).
				Background(p.Danger.Alpha(0.18)).Border(0.5, p.Danger.Alpha(0.35)).
				Label(tx.AgentVoiceOpenSettings()).Tooltip(tx.AgentVoiceOpenSettings())
			if setBtn.Pressed() {
				setBtn.Background(p.Danger.Alpha(0.28))
			}
			kit.ApplyTouchPressScale(c, setBtn, 0.94, a.agentMotionDisabled(c))
			setBtn.Children(func() {
				ui.Text(c, tx.AgentVoiceOpenSettings()).FontSize(11.5).FontWeight(600).TextColor(p.DangerOnContainer).SingleLine()
			})
			errCode := a.agent.mediaModals.voice.errorCode
			setBtn.OnClick(func() {
				a.touchHapticSelection(c)
				a.agentOpenVoiceSettings(errCode)
			})
		}

		dismissBtn := ui.ButtonBase(c.Key("voice-err-dismiss-"+blk.ID)).
			Size(errDismissSz, errDismissSz).Radius(errDismissSz / 2).Center().Shrink(0).
			Label(tx.NotifDismiss()).Tooltip(tx.NotifDismiss())
		if dismissBtn.Pressed() || kit.TouchHover(c, dismissBtn) {
			dismissBtn.Background(surf.RowHover)
		}
		kit.ApplyTouchPressScale(c, dismissBtn, 0.92, a.agentMotionDisabled(c))
		dismissBtn.Children(func() {
			kit.CloseIcon.StandardView(c, p.DangerOnContainer)
		})
		dismissBtn.OnClick(func() {
			a.touchHapticLight(c)
			a.agentDismissVoiceError(blk.ID)
		})
	})
}

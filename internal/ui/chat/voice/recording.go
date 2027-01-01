package voice

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/mobilevoice"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

func (c *Controller) startVoiceDictationPrepared(
	blockID string,
	gen uint64,
	ctx context.Context,
	factory func() (mobilevoice.Service, error),
) {
	if factory == nil {
		factory = mobilevoice.NewService
	}
	wavPath := c.voiceDictationTempWAVPath(blockID)
	runStart := func() {
		c.executePreparedDictationStart(blockID, gen, ctx, wavPath, factory)
	}
	if c.runtimeReady() || c.DictationAsync {
		go runStart()
	} else {
		runStart()
	}
}

func (c *Controller) executePreparedDictationStart(
	blockID string,
	gen uint64,
	ctx context.Context,
	wavPath string,
	factory func() (mobilevoice.Service, error),
) {
	svc, err := factory()
	if err != nil {
		c.runOnMain(func() {
			c.setVoiceDictationError(blockID, gen, ErrUnavailable, ErrActionNone, err.Error())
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
		c.runOnMain(func() {
			c.setVoiceDictationError(blockID, gen, ErrUnavailable, ErrActionNone, detail)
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
		c.runOnMain(func() {
			c.setVoiceDictationError(blockID, gen, ErrSpeechDenied, ErrActionSettings, detail)
		})
		return
	}

	if mkErr := os.MkdirAll(filepath.Dir(wavPath), 0o755); mkErr != nil {
		_ = svc.Close()
		c.runOnMain(func() {
			c.setVoiceDictationError(blockID, gen, ErrStartFailed, ErrActionRetry, mkErr.Error())
		})
		return
	}

	prepDone := make(chan struct{})
	var prepLocale string
	var prepErr error
	if c.runtimeReady() || c.DictationAsync {
		go func() {
			defer close(prepDone)
			prepLocale, prepErr = svc.PrepareTranscription(ctx, "")
		}()
	} else {
		prepLocale, prepErr = svc.PrepareTranscription(ctx, "")
		close(prepDone)
	}

	preferBuiltIn := c.host != nil && c.host.PreferBuiltInMic()
	if startErr := svc.StartRecording(wavPath, MaxDurationSec, preferBuiltIn); startErr != nil {
		_ = svc.CancelRecording()
		_ = svc.Close()
		_ = os.Remove(wavPath)
		c.runOnMain(func() {
			c.setVoiceDictationError(blockID, gen, ErrStartFailed, ErrActionRetry, startErr.Error())
		})
		return
	}
	if ctx.Err() != nil {
		_ = svc.CancelRecording()
		_ = svc.Close()
		_ = os.Remove(wavPath)
		return
	}

	c.runOnMain(func() {
		if c.Dictation.ReqGeneration != gen || c.Dictation.Phase != PhasePreparing {
			_ = svc.CancelRecording()
			_ = svc.Close()
			_ = os.Remove(wavPath)
			return
		}
		c.Dictation.dictationSvc = svc
		c.Dictation.DictationWAVPath = wavPath
		c.Dictation.dictationLocale = capInfo.PreferredLocale
		c.Dictation.dictationPrepDone = prepDone
		c.Dictation.DictationStartedAt = time.Now()
		c.Dictation.DictationElapsed = 0
		c.Dictation.lastSample = time.Time{}
		c.Dictation.Levels = [WaveBars]float32{}
		c.Dictation.Phase = PhaseRecording
		c.invalidateWindows()

		go func() {
			<-prepDone
			c.runOnMain(func() {
				if c.Dictation.ReqGeneration != gen {
					return
				}
				c.Dictation.dictationPrepLocale = prepLocale
				c.Dictation.dictationPrepErr = prepErr
			})
		}()

		if c.runtimeReady() || c.DictationAsync {
			go c.runVoiceInterruptionWatchdog(ctx, svc, blockID, gen)
		}
	})
}

func (c *Controller) runVoiceInterruptionWatchdog(ctx context.Context, svc mobilevoice.Service, blockID string, gen uint64) {
	ticker := time.NewTicker(WatchdogInterval)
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
				c.runOnMain(func() {
					c.HandleRecordingInterruption(blockID, gen, reason)
				})
				return
			}
		}
	}
}

// HandleRecordingInterruption responds to audio session interruptions, route changes,
// and maximum-duration limits during active dictation.
func (c *Controller) HandleRecordingInterruption(blockID string, gen uint64, reason string) {
	if c == nil || c.Dictation.ReqGeneration != gen || c.Dictation.Phase != PhaseRecording {
		return
	}
	if reason == "duration-limit" {
		c.FinishVoiceDictation(blockID)
		return
	}
	if reason == "route-lost" && c.Dictation.DictationWAVPath != "" {
		if st, err := os.Stat(c.Dictation.DictationWAVPath); err == nil && st.Size() > 44 {
			c.FinishVoiceDictation(blockID)
			return
		}
	}
	svc := c.Dictation.dictationSvc
	cancel := c.Dictation.dictationCancel
	wavPath := c.Dictation.DictationWAVPath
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
	code := ErrInterrupted
	if reason == "background" {
		code = ErrBackground
	}
	c.setVoiceDictationError(blockID, gen, code, ErrActionRetry, "")
}

// FinishVoiceDictation completes the active dictation recording at time.Now().
func (c *Controller) FinishVoiceDictation(blockID string) {
	c.FinishVoiceDictationAt(blockID, time.Now())
}

// FinishVoiceDictationAt stops recording and transcribes the captured WAV at now.
func (c *Controller) FinishVoiceDictationAt(blockID string, now time.Time) {
	if c == nil || c.DictationPhase(blockID) != PhaseRecording {
		return
	}
	gen := c.Dictation.ReqGeneration
	targetBlock := c.Dictation.BlockID
	svc := c.Dictation.dictationSvc
	wavPath := c.Dictation.DictationWAVPath
	prepDone := c.Dictation.dictationPrepDone
	fallbackLocale := c.Dictation.dictationLocale
	snapshot := c.Dictation.dictationSnapshot

	c.Dictation.DictationElapsed = c.VoiceElapsed(targetBlock, now)
	var contextualTerms []string
	if c.host != nil {
		contextualTerms = c.host.CollectContextualTerms(targetBlock)
	}
	if c.Dictation.dictationCancel != nil {
		c.Dictation.dictationCancel()
	}
	transcribeCtx, transcribeCancel := context.WithCancel(context.Background())
	c.Dictation.dictationCancel = transcribeCancel
	c.Dictation.Phase = PhaseTranscribing
	c.invalidateWindows()

	runTranscribe := func() {
		c.runDictationTranscription(transcribeCtx, dictationTranscribeJob{
			svc:             svc,
			targetBlock:     targetBlock,
			gen:             gen,
			wavPath:         wavPath,
			prepDone:        prepDone,
			fallbackLocale:  fallbackLocale,
			snapshot:        snapshot,
			contextualTerms: contextualTerms,
		})
	}
	if c.runtimeReady() || c.DictationAsync {
		go runTranscribe()
	} else {
		runTranscribe()
	}
}

type dictationTranscribeJob struct {
	svc             mobilevoice.Service
	targetBlock     string
	gen             uint64
	wavPath         string
	prepDone        <-chan struct{}
	fallbackLocale  string
	snapshot        DraftSnapshot
	contextualTerms []string
}

func (c *Controller) runDictationTranscription(ctx context.Context, job dictationTranscribeJob) {
	svc, targetBlock, gen, wavPath, prepDone, fallbackLocale, snapshot, contextualTerms :=
		job.svc, job.targetBlock, job.gen, job.wavPath, job.prepDone, job.fallbackLocale, job.snapshot, job.contextualTerms
	defer func() {
		if svc != nil {
			_ = svc.Close()
		}
	}()
	if svc == nil || wavPath == "" {
		c.runOnMain(func() {
			c.setVoiceDictationError(targetBlock, gen, ErrTranscriptionFailed, ErrActionRetry, "")
		})
		return
	}
	_, _ = svc.StopRecording()
	if ctx.Err() != nil {
		_ = os.Remove(wavPath)
		return
	}
	if prepDone != nil {
		select {
		case <-prepDone:
		case <-ctx.Done():
			_ = os.Remove(wavPath)
			return
		}
	}

	locale := fallbackLocale
	var prepErr error
	c.runOnMain(func() {
		if c.Dictation.ReqGeneration == gen {
			if c.Dictation.dictationPrepLocale != "" {
				locale = c.Dictation.dictationPrepLocale
			}
			prepErr = c.Dictation.dictationPrepErr
		}
	})
	if prepErr != nil {
		_ = os.Remove(wavPath)
		code := ErrTranscriptionFailed
		if strings.Contains(strings.ToLower(prepErr.Error()), "locale") || strings.Contains(strings.ToLower(prepErr.Error()), "language") {
			code = ErrUnsupportedLocale
		}
		c.runOnMain(func() {
			c.setVoiceDictationError(targetBlock, gen, code, ErrActionRetry, prepErr.Error())
		})
		return
	}

	transcript, err := svc.TranscribeFile(ctx, wavPath, locale, contextualTerms)
	if ctx.Err() != nil {
		_ = os.Remove(wavPath)
		return
	}
	if err != nil {
		c.runOnMain(func() {
			if c.Dictation.ReqGeneration != gen {
				_ = os.Remove(wavPath)
				return
			}
			c.Dictation.RetryWAVPath = wavPath
			c.Dictation.retryLocale = locale
			c.Dictation.retryOwnerKey = snapshot.OwnerKey
			c.Dictation.retryBlockID = targetBlock
			c.setVoiceDictationError(targetBlock, gen, ErrTranscriptionFailed, ErrActionRetry, err.Error())
		})
		return
	}

	c.runOnMain(func() {
		if c.Dictation.ReqGeneration != gen {
			_ = os.Remove(wavPath)
			return
		}
		c.commitTranscribedVoiceDraft(targetBlock, gen, snapshot, wavPath, transcript, locale)
	})
}

func (c *Controller) retryVoiceTranscription(blockID string) {
	if c == nil || c.host == nil || blockID == "" || c.Dictation.RetryWAVPath == "" {
		return
	}
	wavPath := c.Dictation.RetryWAVPath
	locale := c.Dictation.retryLocale
	snapshot := c.captureVoiceDraftSnapshot(blockID)
	contextualTerms := c.host.CollectContextualTerms(blockID)
	gen := c.Dictation.ReqGeneration + 1
	ctx, cancel := context.WithCancel(context.Background())

	factory := c.DictationServiceFactory
	if factory == nil {
		factory = mobilevoice.NewService
	}

	next := c.Dictation.resetPreservingPrefs(gen)
	next.BlockID = blockID
	next.Phase = PhaseTranscribing
	next.dictationCancel = cancel
	next.DictationWAVPath = wavPath
	next.dictationLocale = locale
	next.dictationSnapshot = snapshot
	next.RetryWAVPath = wavPath
	next.retryLocale = locale
	next.retryOwnerKey = snapshot.OwnerKey
	next.retryBlockID = blockID
	c.Dictation = next
	c.invalidateWindows()

	runRetry := func() {
		svc, err := factory()
		if err != nil {
			c.runOnMain(func() {
				c.setVoiceDictationError(blockID, gen, ErrUnavailable, ErrActionNone, err.Error())
			})
			return
		}
		defer func() { _ = svc.Close() }()

		transcript, err := svc.TranscribeFile(ctx, wavPath, locale, contextualTerms)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			c.runOnMain(func() {
				c.setVoiceDictationError(blockID, gen, ErrTranscriptionFailed, ErrActionRetry, err.Error())
			})
			return
		}
		c.runOnMain(func() {
			if c.Dictation.ReqGeneration != gen {
				return
			}
			c.commitTranscribedVoiceDraft(blockID, gen, snapshot, wavPath, transcript, locale)
		})
	}
	if c.runtimeReady() || c.DictationAsync {
		go runRetry()
	} else {
		runRetry()
	}
}

func (c *Controller) commitTranscribedVoiceDraft(
	blockID string,
	gen uint64,
	snapshot DraftSnapshot,
	wavPath, transcript, locale string,
) {
	if c.host == nil {
		return
	}
	curSnap := c.host.VoiceDraftSnapshot(blockID)
	res := ResolveTranscriptCommit(snapshot, curSnap.OwnerKey, curSnap.Text, transcript, locale)
	switch res.Kind {
	case CommitStale:
		c.clearRetryVoiceRecording()
		if wavPath != "" {
			_ = os.Remove(wavPath)
		}
		c.setVoiceDictationError(blockID, gen, ErrDraftChanged, ErrActionRetry, "")
		return
	case CommitEmpty:
		c.clearRetryVoiceRecording()
		if wavPath != "" {
			_ = os.Remove(wavPath)
		}
		c.setVoiceDictationError(blockID, gen, ErrNoSpeech, ErrActionRetry, "")
		return
	}

	c.host.ApplyTranscribedDraft(DraftCommit{
		BlockID: blockID,
		PreText: curSnap.Text,
		Result:  res,
	})

	c.clearRetryVoiceRecording()
	if wavPath != "" {
		_ = os.Remove(wavPath)
	}
	c.Dictation = c.Dictation.resetPreservingPrefs(gen + 1)
	c.invalidateWindows()
}

// CancelVoiceDictation aborts active preparation, recording, or transcription.
func (c *Controller) CancelVoiceDictation(blockID string) {
	if c == nil || c.Dictation.Phase == "" || c.Dictation.Phase == PhaseIdle {
		return
	}
	if blockID != "" && c.Dictation.BlockID != blockID {
		return
	}
	svc := c.Dictation.dictationSvc
	cancel := c.Dictation.dictationCancel
	wavPath := c.Dictation.DictationWAVPath
	c.clearRetryVoiceRecording()
	c.Dictation.cancelGuide()
	c.Dictation = c.Dictation.resetPreservingPrefs(c.Dictation.ReqGeneration + 1)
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
	c.invalidateWindows()
}

// ErrorMessage returns the localized copy for a structured voice error code.
func (c *Controller) ErrorMessage(tx locales.Messages, code ErrorCode) string {
	switch code {
	case ErrMicDenied:
		return tx.AgentVoiceMicDenied()
	case ErrSpeechDenied:
		return tx.AgentVoiceSpeechDenied()
	case ErrUnavailable:
		return tx.AgentVoiceErrUnavailable()
	case ErrUnsupportedLocale:
		return tx.AgentVoiceErrUnsupportedLocale()
	case ErrStartFailed:
		return tx.AgentVoiceErrStartFailed()
	case ErrInterrupted:
		return tx.AgentVoiceErrInterrupted()
	case ErrBackground:
		return tx.AgentVoiceErrBackground()
	case ErrTranscriptionFailed:
		return tx.AgentVoiceErrTranscriptionFailed()
	case ErrNoSpeech:
		return tx.AgentVoiceErrNoSpeech()
	case ErrDraftChanged:
		return tx.AgentVoiceErrDraftChanged()
	default:
		return tx.AgentVoiceErrTranscriptionFailed()
	}
}

// dictationProblem is why nothing was written down, and what can be done about it.
type dictationProblem struct {
	text, label string
	act         func(block string)
}

func (c *Controller) problem(tx locales.Messages) dictationProblem {
	now := dictationProblem{text: c.ErrorMessage(tx, c.Dictation.ErrorCode)}
	switch code := c.Dictation.ErrorCode; c.Dictation.ErrorAction {
	case ErrActionRetry:
		now.label, now.act = tx.AgentRetryAction(), c.StartVoiceDictation
	case ErrActionSettings:
		now.label, now.act = tx.AgentVoiceOpenSettings(), func(string) { c.OpenVoiceSettings(code) }
	}
	return now
}

// RenderComposerDictationError renders the compact inline error banner inside the composer card.
func (c *Controller) RenderComposerDictationError(args DictationErrorArgs) {
	if c == nil || c.host == nil || args.BlockID == "" {
		return
	}
	p, tx, blockID := args.Palette, args.Tx, args.BlockID
	type state struct {
		dictationProblem
		failed, stacked bool
	}
	live.From(func() state {
		if !c.HasError(blockID) {
			return state{}
		}
		now := state{dictationProblem: c.problem(tx), failed: true}
		now.stacked = now.act != nil && kit.NoticeCompactStack(0)
		return now
	}, func(now state) {
		if !now.failed {
			return
		}
		banner := ui.Row().Key("voice-dictation-err-"+blockID).Style(s.Width(s.Fill), s.Padding(5, 6, 5, 10), s.Gap(8), s.Align(s.Center))
		if now.stacked {
			banner.Style(s.Direction(s.Vertical), s.Padding(6, 7, 6, 10), s.Gap(6))
		}
		look := kit.ApplyNoticeSurface(banner, kit.NoticeSurfaceOpts{
			Palette: p,
			BaseBg:  args.Surf.PopoverBg,
			Tone:    kit.NoticeToneDanger,
			Radius:  12,
			Flat:    true,
		})
		says := func() {
			kit.MicIcon.StandardView(p.DangerOnContainer).Style(s.NoShrink(true))
			ui.Text(now.text).Style(s.FontSize(kit.FontLabel), s.TextColor(look.Text), s.Grow(1), s.MinWidth(0)).Selectable()
		}
		action := func() {
			if now.act != nil {
				kit.NoticeActionButton(kit.NoticeActionButtonOpts{
					Palette: p,
					Key:     "voice-err-action-" + blockID,
					Label:   now.label,
					Tooltip: now.label,
					Variant: kit.NoticeActionDangerTint,
					OnClick: func() { now.act(blockID) },
				})
			}
		}
		dismiss := func() {
			size := float32(22)
			if kit.UsesTouchControls() {
				size = 28
			}
			btn := ui.ButtonBase().Key("voice-err-dismiss-"+blockID).Label(tx.NotifDismiss()).Tooltip(tx.NotifDismiss()).
				Style(s.Width(size), s.Height(size), s.Radius(size/2), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					s.Hover(s.Background(args.Surf.RowHover)), s.Pressed(s.Background(args.Surf.RowHover)))
			kit.ApplyTouchPressScale(btn, 0.92, kit.MotionContextDisabled())
			btn.Children(func() { kit.CloseIcon.StandardView(p.DangerOnContainer) })
			btn.OnClick(func() {
				kit.PlayTouchHapticLight()
				c.DismissVoiceError(blockID)
			})
		}
		banner.Children(func() {
			if !now.stacked {
				says()
				action()
				dismiss()
				return
			}
			ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(7), s.Align(s.Center)).Children(func() {
				says()
				dismiss()
			})
			ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6), s.Align(s.Center), s.Justify(s.End), s.Wrap(true)).Children(action)
		})
	})
}

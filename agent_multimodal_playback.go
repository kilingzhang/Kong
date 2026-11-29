package main

import (
	"bytes"
	"context"
	"fmt"
	"github.com/egoist/mygo/audio"
	"github.com/egoist/mygo/plugins/permissionflow"
	"kong/internal/agentproto"
	"kong/internal/client/voice"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (a *app) agentToggleAudioPlayback(pathOrURI string) {
	if a == nil {
		return
	}
	source := strings.TrimSpace(pathOrURI)
	if source == "" {
		return
	}

	pb := &a.agent.mediaModals.audioPlayback
	pb.mu.Lock()
	if pb.source == source && pb.player != nil {
		pl := pb.player
		playing := pb.playing
		ended := pb.ended
		dur := pb.dur
		pb.mu.Unlock()

		if playing {
			pl.Pause()
			pos := pl.Position()
			pb.mu.Lock()
			if pb.player == pl {
				pb.playing = false
				pb.pos = pos
			}
			pb.mu.Unlock()
			a.agentInvalidateWindows()
			return
		}
		if !ended {
			pos := pl.Position()
			if dur <= 0 {
				dur = pl.Duration()
			}
			if dur <= 0 || pos < dur {
				a.explorer().PauseAllVideoPreviews()
				pl.Play()
				pb.mu.Lock()
				if pb.player == pl {
					pb.playing = true
					if dur > 0 {
						pb.dur = dur
					}
				}
				pb.mu.Unlock()
				a.agentInvalidateWindows()
				return
			}
		}
		// Restarting after end: fall through to Stop+Close old player cleanly before opening a new one.
	} else {
		pb.mu.Unlock()
	}

	a.agentStopAudioPlayback()
	a.explorer().PauseAllVideoPreviews()

	var pl *audio.Player
	if len(source) >= 11 && strings.EqualFold(source[:11], "data:audio/") {
		_, _, _, isAudio, raw, ok := decodeAgentDataURI(source)
		if !ok || !isAudio {
			pb.mu.Lock()
			pb.source = source
			pb.errMsg = "invalid audio data URI"
			pb.mu.Unlock()
			a.agentInvalidateWindows()
			return
		}
		opened, err := audio.OpenStream(bytes.NewReader(raw))
		if err != nil {
			pb.mu.Lock()
			pb.source = source
			pb.errMsg = err.Error()
			pb.mu.Unlock()
			a.agentInvalidateWindows()
			return
		}
		pl = opened
	} else {
		f, err := os.Open(source)
		if err != nil {
			pb.mu.Lock()
			pb.source = source
			pb.errMsg = err.Error()
			pb.mu.Unlock()
			a.agentInvalidateWindows()
			return
		}
		opened, err := audio.OpenStream(f)
		if err != nil {
			_ = f.Close()
			pb.mu.Lock()
			pb.source = source
			pb.errMsg = err.Error()
			pb.mu.Unlock()
			a.agentInvalidateWindows()
			return
		}
		pl = opened
	}

	dur := pl.Duration()
	if dur <= 0 {
		if meta := a.agentProbeAudioMeta(source); meta.Duration > 0 {
			dur = meta.Duration
		}
	}

	offEnd := pl.OnEnd(func() {
		a.agentRunOnMain(func() {
			pb.mu.Lock()
			if pb.player == pl {
				pb.playing = false
				pb.ended = true
				pb.pos = pb.dur
			}
			pb.mu.Unlock()
			a.agentInvalidateWindows()
		})
	})

	pb.mu.Lock()
	pb.source = source
	pb.player = pl
	pb.offEnd = offEnd
	pb.playing = true
	pb.ended = false
	pb.pos = 0
	pb.dur = dur
	pb.errMsg = ""
	pb.mu.Unlock()

	pl.Play()
	a.agentInvalidateWindows()
}

func (a *app) agentSeekAudioPlayback(frac float64) {
	if a == nil {
		return
	}
	if frac < 0 {
		frac = 0
	} else if frac > 1 {
		frac = 1
	}

	pb := &a.agent.mediaModals.audioPlayback
	pb.mu.Lock()
	pl := pb.player
	dur := pb.dur
	if pl != nil && dur <= 0 {
		dur = pl.Duration()
		pb.dur = dur
	}
	if pl == nil || dur <= 0 {
		pb.mu.Unlock()
		return
	}
	target := time.Duration(float64(dur) * frac)
	pb.pos = target
	if target < dur {
		pb.ended = false
	}
	pb.mu.Unlock()

	pl.Seek(target)
	a.agentInvalidateWindows()
}

func (a *app) agentAudioPlaybackState(pathOrURI string) (active bool, playing bool, pos time.Duration, dur time.Duration, errMsg string) {
	if a == nil {
		return false, false, 0, 0, ""
	}
	source := strings.TrimSpace(pathOrURI)
	if source == "" {
		return false, false, 0, 0, ""
	}

	pb := &a.agent.mediaModals.audioPlayback
	pb.mu.Lock()
	if pb.source != source {
		pb.mu.Unlock()
		return false, false, 0, 0, ""
	}
	pl := pb.player
	playing = pb.playing
	ended := pb.ended
	pos = pb.pos
	dur = pb.dur
	errMsg = pb.errMsg
	pb.mu.Unlock()

	if pl != nil {
		if d := pl.Duration(); d > 0 {
			dur = d
		}
		if ended {
			pos = dur
			playing = false
		} else {
			p := pl.Position()
			if dur > 0 && p > dur {
				p = dur
			}
			pos = p
		}
	}
	return true, playing, pos, dur, errMsg
}

func (a *app) agentHasActiveAudioPlayback() bool {
	if a == nil {
		return false
	}
	pb := &a.agent.mediaModals.audioPlayback
	pb.mu.Lock()
	active := pb.player != nil && pb.playing
	pb.mu.Unlock()
	return active
}

func (a *app) agentVoiceIsRecording(blockID string) bool {
	if a == nil || a.agent.mediaModals.voice.recorder == nil || !a.agent.mediaModals.voice.recorder.Recording() {
		return false
	}
	if blockID == "" {
		return true
	}
	return a.agent.mediaModals.voice.blockID == blockID
}

func (a *app) agentVoiceElapsed(blockID string, now time.Time) time.Duration {
	if a.agentVoiceIsDictating(blockID) {
		switch a.agent.mediaModals.voice.phase {
		case voicePhaseRecording:
			if a.agent.mediaModals.voice.dictationStartedAt.IsZero() {
				return 0
			}
			if !now.IsZero() {
				if d := now.Sub(a.agent.mediaModals.voice.dictationStartedAt); d >= 0 {
					return d
				}
			}
			return max(0, time.Since(a.agent.mediaModals.voice.dictationStartedAt))
		case voicePhaseTranscribing:
			return a.agent.mediaModals.voice.dictationElapsed
		default:
			return 0
		}
	}
	if !a.agentVoiceIsRecording(blockID) {
		return 0
	}
	return a.agent.mediaModals.voice.recorder.Elapsed()
}

func (a *app) agentVoiceLevels(blockID string) [agentVoiceWaveBars]float32 {
	return a.agentVoiceLevelsAt(blockID, time.Now())
}

func (a *app) agentVoiceLevelsAt(blockID string, now time.Time) [agentVoiceWaveBars]float32 {
	if now.IsZero() {
		now = time.Now()
	}
	if a.agentVoiceDictationPhase(blockID) == voicePhaseRecording {
		if a.agent.mediaModals.voice.lastSample.IsZero() || now.Sub(a.agent.mediaModals.voice.lastSample) >= agentVoiceSampleInterval || now.Before(a.agent.mediaModals.voice.lastSample) {
			var level float32
			if svc := a.agent.mediaModals.voice.dictationSvc; svc != nil {
				if st, err := svc.Metering(); err == nil {
					level = voice.ClampUnitFloat32(float32(st.Level))
					if st.Interrupted {
						gen := a.agent.mediaModals.voice.reqGeneration
						bID := a.agent.mediaModals.voice.blockID
						reason := st.InterruptReason
						a.handleVoiceRecordingInterruption(bID, gen, reason)
					}
				}
			}
			copy(a.agent.mediaModals.voice.levels[:agentVoiceWaveBars-1], a.agent.mediaModals.voice.levels[1:])
			a.agent.mediaModals.voice.levels[agentVoiceWaveBars-1] = level
			a.agent.mediaModals.voice.lastSample = now
		}
		return a.agent.mediaModals.voice.levels
	}
	if !a.agentVoiceIsRecording(blockID) {
		return [agentVoiceWaveBars]float32{}
	}
	if a.agent.mediaModals.voice.lastSample.IsZero() || now.Sub(a.agent.mediaModals.voice.lastSample) >= agentVoiceSampleInterval || now.Before(a.agent.mediaModals.voice.lastSample) {
		copy(a.agent.mediaModals.voice.levels[:agentVoiceWaveBars-1], a.agent.mediaModals.voice.levels[1:])
		a.agent.mediaModals.voice.levels[agentVoiceWaveBars-1] = voice.ClampUnitFloat32(a.agent.mediaModals.voice.recorder.Level())
		a.agent.mediaModals.voice.lastSample = now
	}
	return a.agent.mediaModals.voice.levels
}

func (a *app) agentVoiceOwnerKey(blockID string) string {
	owner := blockID
	if a != nil {
		if blk := a.ensureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
			owner = blk.SessionID
		}
	}
	return sanitizeAgentPastedOwnerKey(owner)
}

func (a *app) agentVoiceOutputPath(blockID string) string {
	dir := filepath.Join(a.agentStateDir(), "pasted-images", a.agentVoiceOwnerKey(blockID))
	seq := agentTempFileSeq.Add(1)
	return filepath.Join(dir, fmt.Sprintf("voice-%d-%d.wav", time.Now().UnixNano(), seq))
}

func (a *app) agentToggleVoiceRecord(blockID string) {
	if a == nil || blockID == "" {
		return
	}
	if a.agentVoiceIsRecording(blockID) {
		a.agentFinishVoiceRecord(blockID)
		return
	}
	if a.agent.mediaModals.voice.recorder != nil {
		a.agentCancelVoiceRecord(a.agent.mediaModals.voice.blockID)
	}

	pv := a.agent.ensurePaneView(blockID)
	pv.triggerUI.micDenied = false
	pv.triggerUI.micDeniedMsg = ""

	a.agent.mediaModals.voice.reqGeneration++
	gen := a.agent.mediaModals.voice.reqGeneration

	if a.agent.mediaModals.voiceRecorderFactory != nil {
		a.agentStartVoiceRecordNow(blockID, a.agent.mediaModals.voiceRecorderFactory)
		return
	}

	st, err := permissionflow.Check(permissionflow.Microphone)
	if err != nil || st == permissionflow.Denied {
		pv.triggerUI.micDenied = true
		if err != nil {
			pv.triggerUI.micDeniedMsg = err.Error()
		}
		a.agentInvalidateWindows()
		return
	}
	if st == permissionflow.Granted {
		a.agentStartVoiceRecordNow(blockID, voice.NewRecorder)
		return
	}

	// NotDetermined / Unknown: prompt on a background goroutine because permissionflow.Request blocks.
	go func() {
		res, reqErr := permissionflow.Request(context.Background(), permissionflow.Microphone)
		a.agentRunOnMain(func() {
			if a.agent.mediaModals.voice.reqGeneration != gen {
				return
			}
			pane := a.agent.ensurePaneView(blockID)
			if reqErr == nil && res == permissionflow.Granted {
				a.agentStartVoiceRecordNow(blockID, voice.NewRecorder)
				return
			}
			pane.triggerUI.micDenied = true
			if reqErr != nil {
				pane.triggerUI.micDeniedMsg = reqErr.Error()
			}
			a.agentInvalidateWindows()
		})
	}()
}

func (a *app) agentStartVoiceRecordNow(blockID string, factory func() voice.Recorder) {
	if a == nil || blockID == "" {
		return
	}
	a.agentStopAudioPlayback()

	outPath := a.agentVoiceOutputPath(blockID)
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		pv := a.agent.ensurePaneView(blockID)
		pv.triggerUI.micDeniedMsg = err.Error()
		a.agentInvalidateWindows()
		return
	}

	if factory == nil {
		factory = voice.NewRecorder
	}
	rec := factory()
	if rec == nil {
		return
	}
	if err := rec.Start(outPath); err != nil {
		_ = rec.Cancel()
		_ = os.Remove(outPath)
		pv := a.agent.ensurePaneView(blockID)
		pv.triggerUI.micDeniedMsg = err.Error()
		a.agent.mediaModals.voice.cancelGuide()
		a.agent.mediaModals.voice = a.agent.mediaModals.voice.resetPreservingPrefs(a.agent.mediaModals.voice.reqGeneration)
		a.agentInvalidateWindows()
		return
	}

	a.agent.mediaModals.voice.cancelGuide()
	next := a.agent.mediaModals.voice.resetPreservingPrefs(a.agent.mediaModals.voice.reqGeneration)
	next.blockID = blockID
	next.outPath = outPath
	next.recorder = rec
	next.lastSample = time.Now()
	a.agent.mediaModals.voice = next
	a.agentInvalidateWindows()
}

func (a *app) agentFinishVoiceRecord(blockID string) {
	if a == nil || !a.agentVoiceIsRecording(blockID) {
		return
	}
	rec := a.agent.mediaModals.voice.recorder
	outPath := a.agent.mediaModals.voice.outPath
	a.agent.mediaModals.voice.cancelGuide()
	a.agent.mediaModals.voice = a.agent.mediaModals.voice.resetPreservingPrefs(a.agent.mediaModals.voice.reqGeneration + 1)

	durMs, err := rec.Stop()
	if err == nil && durMs > 0 {
		if st, statErr := os.Stat(outPath); statErr == nil && !st.IsDir() {
			a.agentAttachMedia(blockID, agentproto.MediaInput{
				Kind:       agentproto.MediaKindLocalAudio,
				Path:       outPath,
				Name:       filepath.Base(outPath),
				DurationMs: durMs,
				MimeType:   "audio/wav",
			})
			a.agentInvalidateWindows()
			return
		}
	}
	if outPath != "" {
		_ = os.Remove(outPath)
	}
	if err != nil {
		pv := a.agent.ensurePaneView(blockID)
		pv.triggerUI.micDeniedMsg = err.Error()
	}
	a.agentInvalidateWindows()
}

func (a *app) agentCancelVoiceRecord(blockID string) {
	if a == nil {
		return
	}
	if a.agent.mediaModals.voice.recorder == nil && a.agent.mediaModals.voice.outPath == "" {
		return
	}
	if blockID != "" && a.agent.mediaModals.voice.blockID != blockID {
		return
	}
	rec := a.agent.mediaModals.voice.recorder
	outPath := a.agent.mediaModals.voice.outPath
	a.agent.mediaModals.voice.cancelGuide()
	a.agent.mediaModals.voice = a.agent.mediaModals.voice.resetPreservingPrefs(a.agent.mediaModals.voice.reqGeneration + 1)

	if rec != nil {
		_ = rec.Cancel()
	}
	if outPath != "" {
		_ = os.Remove(outPath)
	}
	a.agentInvalidateWindows()
}

func (a *app) agentOpenMicSettings() {
	if a == nil {
		return
	}
	a.agent.mediaModals.voice.cancelGuide()
	a.agent.mediaModals.voice.reqGeneration++
	gen := a.agent.mediaModals.voice.reqGeneration
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	a.agent.mediaModals.voice.guideCancel = cancel

	go func() {
		defer cancel()
		st, err := permissionflow.Guide(ctx, permissionflow.Microphone, permissionflow.GuideOptions{})
		a.agentRunOnMain(func() {
			if a.agent.mediaModals.voice.reqGeneration == gen {
				a.agent.mediaModals.voice.guideCancel = nil
			}
			if err != nil || st != permissionflow.Granted {
				return
			}
			for _, pv := range a.agent.panes {
				if pv == nil {
					continue
				}
				pv.triggerUI.micDenied = false
				pv.triggerUI.micDeniedMsg = ""
			}
			a.agentInvalidateWindows()
		})
	}()
}

func (a *app) agentStopAllAudioAndRecording() {
	a.agentStopAudioPlayback()
	a.agentCancelVoiceRecord("")
	a.agentCancelVoiceDictation("")
	a.agent.mediaModals.voice.cancelGuide()
}

func agentSliceHasModality(modalities []string, target string) bool {
	target = strings.ToLower(strings.TrimSpace(target))
	if target == "" {
		return false
	}
	for _, raw := range modalities {
		if strings.EqualFold(strings.TrimSpace(raw), target) {
			return true
		}
	}
	return false
}

func (a *app) agentDraftUnsupportedModalityForEngine(serverID, engine string, pv *agentPaneView, modelID string) string {
	if a == nil || pv == nil {
		return ""
	}
	modalities := a.modelModalitiesForEngine(serverID, engine, modelID)
	if len(modalities) == 0 {
		return ""
	}
	hasAudioMod := agentSliceHasModality(modalities, "audio")
	hasImageMod := agentSliceHasModality(modalities, "image")

	hasAudioDraft := false
	hasImageDraft := false
	for _, m := range pv.media {
		switch m.Kind {
		case agentproto.MediaKindLocalAudio, agentproto.MediaKindAudio:
			hasAudioDraft = true
		case agentproto.MediaKindLocalImage, agentproto.MediaKindImage:
			hasImageDraft = true
		}
	}
	for _, att := range pv.attachments {
		if agentIsAudioPath(att) {
			hasAudioDraft = true
		} else if agentIsRasterImagePath(att) {
			hasImageDraft = true
		}
	}

	if hasAudioDraft && !hasAudioMod {
		return "audio"
	}
	if hasImageDraft && !hasImageMod {
		return "image"
	}
	return ""
}

func (a *app) agentFindBestModelWithModalityForEngine(serverID, engine, currentModelID, modality string) (agentproto.ModelOption, bool) {
	_ = currentModelID
	if a == nil {
		return agentproto.ModelOption{}, false
	}
	models := a.modelsForEngine(serverID, engine)
	if len(models) == 0 {
		return agentproto.ModelOption{}, false
	}
	target := strings.ToLower(strings.TrimSpace(modality))
	if target == "" {
		return agentproto.ModelOption{}, false
	}

	for _, m := range models {
		if m.IsDefault && agentSliceHasModality(m.InputModalities, target) {
			return m, true
		}
	}

	hasAnyExplicit := false
	for _, m := range models {
		if len(m.InputModalities) > 0 {
			hasAnyExplicit = true
			if agentSliceHasModality(m.InputModalities, target) {
				return m, true
			}
		}
	}

	if !hasAnyExplicit {
		for _, m := range models {
			if m.IsDefault {
				return m, true
			}
		}
		return models[0], true
	}
	return agentproto.ModelOption{}, false
}

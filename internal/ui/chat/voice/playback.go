package voice

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/audio"
	_ "github.com/egoist/mygo/audio/aac" // what a bot's voice comes in
	_ "github.com/egoist/mygo/audio/mp4"
	"github.com/egoist/mygo/plugins/permissionflow"
	clientvoice "kong/internal/client/voice"
	"kong/internal/ui/kit"
)

// ToggleAudioPlayback toggles playback for a local file path or data:audio/ URI.
func (c *Controller) ToggleAudioPlayback(pathOrURI string) {
	if c == nil {
		return
	}
	source := strings.TrimSpace(pathOrURI)
	if source == "" {
		return
	}

	pb := &c.Playback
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
			c.invalidateWindows()
			return
		}
		if !ended {
			pos := pl.Position()
			if dur <= 0 {
				dur = pl.Duration()
			}
			if dur <= 0 || pos < dur {
				if c.host != nil {
					c.host.PauseAllVideoPreviews()
				}
				pl.Play()
				pb.mu.Lock()
				if pb.player == pl {
					pb.playing = true
					if dur > 0 {
						pb.dur = dur
					}
				}
				pb.mu.Unlock()
				c.invalidateWindows()
				return
			}
		}
	} else {
		pb.mu.Unlock()
	}

	c.StopAudioPlayback()
	if c.host != nil {
		c.host.PauseAllVideoPreviews()
	}

	pl, errMsg := c.openPlaybackPlayer(source)
	if errMsg != "" || pl == nil {
		pb.mu.Lock()
		pb.source = source
		pb.errMsg = errMsg
		pb.mu.Unlock()
		c.invalidateWindows()
		return
	}

	dur := pl.Duration()
	if dur <= 0 {
		if meta := c.ProbeAudioMeta(source); meta.Duration > 0 {
			dur = meta.Duration
		}
	}

	offEnd := pl.OnEnd(func() {
		c.runOnMain(func() {
			pb.mu.Lock()
			if pb.player == pl {
				pb.playing = false
				pb.ended = true
				pb.pos = pb.dur
			}
			pb.mu.Unlock()
			c.invalidateWindows()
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
	delete(pb.errs, source)
	pb.mu.Unlock()

	pl.Play()
	c.invalidateWindows()
}

func (c *Controller) openPlaybackPlayer(source string) (*audio.Player, string) {
	if len(source) >= 11 && strings.EqualFold(source[:11], "data:audio/") {
		_, _, _, isAudio, raw, ok := kit.DecodeDataURI(source)
		if !ok || !isAudio {
			return nil, "invalid audio data URI"
		}
		opened, err := audio.OpenStream(bytes.NewReader(raw))
		if err != nil {
			return nil, err.Error()
		}
		return opened, ""
	}
	f, err := os.Open(source)
	if err != nil {
		return nil, err.Error()
	}
	opened, err := audio.OpenStream(f)
	if err != nil {
		_ = f.Close()
		return nil, err.Error()
	}
	return opened, ""
}

// SeekAudioPlayback seeks the active inline audio player by fraction [0, 1].
func (c *Controller) SeekAudioPlayback(frac float64) {
	if c == nil {
		return
	}
	if frac < 0 {
		frac = 0
	} else if frac > 1 {
		frac = 1
	}

	pb := &c.Playback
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
	c.invalidateWindows()
}

const playbackErrorLimit = 64

// setPlaybackError records a playback failure for source without disturbing the
// clip that is currently playing or paused.
func (c *Controller) setPlaybackError(source, msg string) {
	if c == nil || source == "" || msg == "" {
		return
	}
	pb := &c.Playback
	pb.mu.Lock()
	if pb.errs == nil {
		pb.errs = make(map[string]string)
	}
	if len(pb.errs) >= playbackErrorLimit {
		for k := range pb.errs {
			if k != source {
				delete(pb.errs, k)
				break
			}
		}
	}
	pb.errs[source] = msg
	pb.mu.Unlock()
	c.invalidateWindows()
}

// AudioPlaybackState returns playback status and position for pathOrURI.
func (c *Controller) AudioPlaybackState(pathOrURI string) (active, playing bool, pos, dur time.Duration, errMsg string) {
	if c == nil {
		return false, false, 0, 0, ""
	}
	source := strings.TrimSpace(pathOrURI)
	if source == "" {
		return false, false, 0, 0, ""
	}

	pb := &c.Playback
	pb.mu.Lock()
	if pb.source != source {
		errMsg = pb.errs[source]
		pb.mu.Unlock()
		return false, false, 0, 0, errMsg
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

// HasActiveAudioPlayback reports whether inline audio playback is actively playing.
func (c *Controller) HasActiveAudioPlayback() bool {
	if c == nil {
		return false
	}
	pb := &c.Playback
	pb.mu.Lock()
	active := pb.player != nil && pb.playing
	pb.mu.Unlock()
	return active
}

// VoiceIsRecording reports whether audio-note recording is active (globally or on blockID).
func (c *Controller) VoiceIsRecording(blockID string) bool {
	if c == nil || c.Dictation.Recorder == nil || !c.Dictation.Recorder.Recording() {
		return false
	}
	if blockID == "" {
		return true
	}
	return c.Dictation.BlockID == blockID
}

// VoiceElapsed returns the elapsed recording or dictation time at now.
func (c *Controller) VoiceElapsed(blockID string, now time.Time) time.Duration {
	if c.IsDictating(blockID) {
		switch c.Dictation.Phase {
		case PhaseRecording:
			if c.Dictation.DictationStartedAt.IsZero() {
				return 0
			}
			if !now.IsZero() {
				if d := now.Sub(c.Dictation.DictationStartedAt); d >= 0 {
					return d
				}
			}
			return max(0, time.Since(c.Dictation.DictationStartedAt))
		case PhaseTranscribing:
			return c.Dictation.DictationElapsed
		default:
			return 0
		}
	}
	if !c.VoiceIsRecording(blockID) {
		return 0
	}
	return c.Dictation.Recorder.Elapsed()
}

// VoiceLevels returns the latest 64-bar waveform buffer at time.Now().
func (c *Controller) VoiceLevels(blockID string) [WaveBars]float32 {
	return c.VoiceLevelsAt(blockID, time.Now())
}

// VoiceLevelsAt samples live metering at SampleInterval granularity and returns the ring buffer.
func (c *Controller) VoiceLevelsAt(blockID string, now time.Time) [WaveBars]float32 {
	if now.IsZero() {
		now = time.Now()
	}
	if c.DictationPhase(blockID) == PhaseRecording {
		if c.Dictation.lastSample.IsZero() || now.Sub(c.Dictation.lastSample) >= SampleInterval || now.Before(c.Dictation.lastSample) {
			var level float32
			if svc := c.Dictation.dictationSvc; svc != nil {
				if st, err := svc.Metering(); err == nil {
					level = clientvoice.ClampUnitFloat32(float32(st.Level))
					if st.Interrupted {
						gen := c.Dictation.ReqGeneration
						bID := c.Dictation.BlockID
						reason := st.InterruptReason
						c.HandleRecordingInterruption(bID, gen, reason)
					}
				}
			}
			copy(c.Dictation.Levels[:WaveBars-1], c.Dictation.Levels[1:])
			c.Dictation.Levels[WaveBars-1] = level
			c.Dictation.lastSample = now
		}
		return c.Dictation.Levels
	}
	if !c.VoiceIsRecording(blockID) {
		return [WaveBars]float32{}
	}
	if c.Dictation.lastSample.IsZero() || now.Sub(c.Dictation.lastSample) >= SampleInterval || now.Before(c.Dictation.lastSample) {
		copy(c.Dictation.Levels[:WaveBars-1], c.Dictation.Levels[1:])
		c.Dictation.Levels[WaveBars-1] = clientvoice.ClampUnitFloat32(c.Dictation.Recorder.Level())
		c.Dictation.lastSample = now
	}
	return c.Dictation.Levels
}

func (c *Controller) voiceOwnerKey(blockID string) string {
	if c != nil && c.host != nil {
		return c.host.VoiceOwnerKey(blockID)
	}
	return kit.SanitizeOwnerKey(blockID)
}

func (c *Controller) voiceOutputPath(blockID string) string {
	stateDir := ""
	if c != nil && c.host != nil {
		stateDir = c.host.StateDir()
	}
	dir := filepath.Join(stateDir, "pasted-images", c.voiceOwnerKey(blockID))
	seq := c.tempFileSeq.Add(1)
	return filepath.Join(dir, fmt.Sprintf("voice-%d-%d.wav", time.Now().UnixNano(), seq))
}

// ToggleVoiceRecord starts or finishes a composer audio-note recording.
func (c *Controller) ToggleVoiceRecord(blockID string) {
	if c == nil || c.host == nil || blockID == "" {
		return
	}
	if c.VoiceIsRecording(blockID) {
		c.FinishVoiceRecord(blockID)
		return
	}
	if c.Dictation.Recorder != nil {
		c.CancelVoiceRecord(c.Dictation.BlockID)
	}

	c.host.ClearMicDenied(blockID)
	c.Dictation.ReqGeneration++
	gen := c.Dictation.ReqGeneration

	if c.RecorderFactory != nil {
		c.startVoiceRecordNow(blockID, c.RecorderFactory)
		return
	}

	st, err := permissionflow.Check(permissionflow.Microphone)
	if err != nil || st == permissionflow.Denied {
		errMsg := ""
		if err != nil {
			errMsg = err.Error()
		}
		c.host.SetMicDenied(blockID, true, errMsg)
		c.invalidateWindows()
		return
	}
	if st == permissionflow.Granted {
		c.startVoiceRecordNow(blockID, clientvoice.NewRecorder)
		return
	}

	go func() {
		res, reqErr := permissionflow.Request(context.Background(), permissionflow.Microphone)
		c.runOnMain(func() {
			if c.Dictation.ReqGeneration != gen {
				return
			}
			if reqErr == nil && res == permissionflow.Granted {
				c.startVoiceRecordNow(blockID, clientvoice.NewRecorder)
				return
			}
			errMsg := ""
			if reqErr != nil {
				errMsg = reqErr.Error()
			}
			c.host.SetMicDenied(blockID, true, errMsg)
			c.invalidateWindows()
		})
	}()
}

func (c *Controller) startVoiceRecordNow(blockID string, factory func() clientvoice.Recorder) {
	if c == nil || c.host == nil || blockID == "" {
		return
	}
	c.StopAudioPlayback()

	outPath := c.voiceOutputPath(blockID)
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		c.host.SetMicDenied(blockID, false, err.Error())
		c.invalidateWindows()
		return
	}

	if factory == nil {
		factory = clientvoice.NewRecorder
	}
	rec := factory()
	if rec == nil {
		return
	}
	if err := rec.Start(outPath); err != nil {
		_ = rec.Cancel()
		_ = os.Remove(outPath)
		c.host.SetMicDenied(blockID, false, err.Error())
		c.Dictation.cancelGuide()
		c.Dictation = c.Dictation.resetPreservingPrefs(c.Dictation.ReqGeneration)
		c.invalidateWindows()
		return
	}

	c.Dictation.cancelGuide()
	next := c.Dictation.resetPreservingPrefs(c.Dictation.ReqGeneration)
	next.BlockID = blockID
	next.outPath = outPath
	next.Recorder = rec
	next.lastSample = time.Now()
	c.Dictation = next
	c.invalidateWindows()
}

// FinishVoiceRecord stops an active audio-note recording and attaches the saved WAV.
func (c *Controller) FinishVoiceRecord(blockID string) {
	if c == nil || !c.VoiceIsRecording(blockID) {
		return
	}
	rec := c.Dictation.Recorder
	outPath := c.Dictation.outPath
	c.Dictation.cancelGuide()
	c.Dictation = c.Dictation.resetPreservingPrefs(c.Dictation.ReqGeneration + 1)

	durMs, err := rec.Stop()
	if err == nil && durMs > 0 {
		if st, statErr := os.Stat(outPath); statErr == nil && !st.IsDir() {
			if c.host != nil {
				c.writeDownNote(blockID, outPath)
				c.host.AttachRecordedAudio(blockID, outPath, durMs)
			}
			c.invalidateWindows()
			return
		}
	}
	if outPath != "" {
		_ = os.Remove(outPath)
	}
	if err != nil && c.host != nil {
		c.host.SetMicDenied(blockID, false, err.Error())
	}
	c.invalidateWindows()
}

// CancelVoiceRecord cancels an active audio-note recording and removes its temp WAV.
func (c *Controller) CancelVoiceRecord(blockID string) {
	if c == nil {
		return
	}
	if c.Dictation.Recorder == nil && c.Dictation.outPath == "" {
		return
	}
	if blockID != "" && c.Dictation.BlockID != blockID {
		return
	}
	rec := c.Dictation.Recorder
	outPath := c.Dictation.outPath
	c.Dictation.cancelGuide()
	c.Dictation = c.Dictation.resetPreservingPrefs(c.Dictation.ReqGeneration + 1)

	if rec != nil {
		_ = rec.Cancel()
	}
	if outPath != "" {
		_ = os.Remove(outPath)
	}
	c.invalidateWindows()
}

// OpenMicSettings guides the user to grant microphone permissions in system settings.
func (c *Controller) OpenMicSettings() {
	if c == nil || c.host == nil {
		return
	}
	c.Dictation.cancelGuide()
	c.Dictation.ReqGeneration++
	gen := c.Dictation.ReqGeneration
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	c.Dictation.guideCancel = cancel

	go func() {
		defer cancel()
		st, err := permissionflow.Guide(ctx, permissionflow.Microphone, permissionflow.GuideOptions{})
		c.runOnMain(func() {
			if c.Dictation.ReqGeneration == gen {
				c.Dictation.guideCancel = nil
			}
			if err != nil || st != permissionflow.Granted {
				return
			}
			c.host.ClearMicDenied("")
			c.invalidateWindows()
		})
	}()
}

// StopAllAudioAndRecording halts inline audio playback, audio-note recording,
// mobile voice dictation, and active permission guides.
func (c *Controller) StopAllAudioAndRecording() {
	if c == nil {
		return
	}
	c.StopAudioPlayback()
	c.CancelVoiceRecord("")
	c.CancelVoiceDictation("")
	c.Dictation.cancelGuide()
}

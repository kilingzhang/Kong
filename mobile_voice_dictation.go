package main

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/permissionflow"
	"github.com/egoist/mygo/ui"

	"kong/internal/mobilevoice"
	"kong/locales"
)

const (
	voiceToolbarFlipDuration = 220 * time.Millisecond
	voicePillMorphDuration   = 220 * time.Millisecond
	voiceWatchdogInterval    = 120 * time.Millisecond
)

// MARK: - Capabilities & Phase Queries

func (a *app) agentVoiceDictationSupported() bool {
	if a == nil {
		return false
	}
	if a.agent.voice.dictationServiceFactory != nil {
		return true
	}
	return !a.isDesktopPlatform()
}

func (a *app) agentVoiceDictationPhase(blockID string) agentVoicePhase {
	if a == nil {
		return voicePhaseIdle
	}
	ph := a.agent.voice.phase
	if ph == "" || ph == voicePhaseIdle {
		return voicePhaseIdle
	}
	if blockID != "" && a.agent.voice.blockID != blockID {
		return voicePhaseIdle
	}
	return ph
}

func (a *app) agentVoiceIsDictating(blockID string) bool {
	switch a.agentVoiceDictationPhase(blockID) {
	case voicePhasePreparing, voicePhaseRecording, voicePhaseTranscribing:
		return true
	default:
		return false
	}
}

func (a *app) agentVoiceBlocksSubmission(blockID string) bool {
	return a.agentVoiceIsDictating(blockID) || a.agentVoiceIsRecording(blockID)
}

func (a *app) agentVoiceIsActive(blockID string) bool {
	return a.agentVoiceIsRecording(blockID) || a.agentVoiceIsDictating(blockID)
}

func (a *app) agentVoiceHasError(blockID string) bool {
	return a.agentVoiceDictationPhase(blockID) == voicePhaseError
}

// agentMobileVoiceLabel returns the accessible label for the mobile composer
// microphone button (single-purpose speech-to-text dictation).
func (a *app) agentMobileVoiceLabel(tx locales.Messages) string {
	if a != nil && a.agentVoiceDictationSupported() {
		return tx.AgentVoiceDictate()
	}
	return tx.AgentVoiceRecord()
}

// agentToggleMobileVoice handles the mobile composer microphone action.
// Mobile mic is single-purpose dictation (raw voice notes live in the '+' sheet).
func (a *app) agentToggleMobileVoice(blockID string) {
	if a == nil || blockID == "" {
		return
	}
	if a.agentVoiceDictationSupported() {
		a.agentToggleVoiceDictation(blockID)
		return
	}
	a.agentToggleVoiceRecord(blockID)
}

func (a *app) agentToggleVoiceDictation(blockID string) {
	if a == nil || blockID == "" {
		return
	}
	switch a.agentVoiceDictationPhase(blockID) {
	case voicePhaseRecording:
		a.agentFinishVoiceDictation(blockID)
	case voicePhasePreparing, voicePhaseTranscribing:
		// Already starting or transcribing — ignore duplicate taps on mic button.
	default:
		a.agentStartVoiceDictation(blockID)
	}
}

// MARK: - Draft-Safe Cursor Insertion & Smart CJK/Latin Spacing

type voiceCommitKind int

const (
	voiceCommitOK voiceCommitKind = iota
	voiceCommitEmpty
	voiceCommitStale
)

type voiceCommitResult struct {
	kind       voiceCommitKind
	text       string
	startRune  int
	endRune    int
	insertion  string
	cursorRune int
}

var voiceSpacelessLanguages = map[string]bool{
	"zh":  true,
	"ja":  true,
	"yue": true,
	"th":  true,
	"lo":  true,
	"km":  true,
	"my":  true,
}

func voiceLocaleLanguage(locale string) string {
	clean := strings.TrimSpace(strings.ToLower(locale))
	if clean == "" {
		return "auto"
	}
	for i, r := range clean {
		if r == '-' || r == '_' {
			return clean[:i]
		}
	}
	return clean
}

// mapRunePosition maps a rune index in `before` onto `current`, preserving any
// external edit (paste / citation insertion) made while voice input was running.
func mapRunePosition(before, current []rune, pos int, suffixFirst bool) int {
	shared := min(len(before), len(current))
	prefix := 0
	suffix := 0
	if suffixFirst {
		for suffix < shared && before[len(before)-1-suffix] == current[len(current)-1-suffix] {
			suffix++
		}
	}
	for prefix < shared-suffix && before[prefix] == current[prefix] {
		prefix++
	}
	if !suffixFirst {
		for suffix < shared-prefix && before[len(before)-1-suffix] == current[len(current)-1-suffix] {
			suffix++
		}
	}
	if pos < prefix {
		return pos
	}
	if pos >= len(before)-suffix {
		return pos + len(current) - len(before)
	}
	return len(current) - suffix
}

func isLatinWordOrNumber(r rune) bool {
	return unicode.Is(unicode.Latin, r) || (r >= '0' && r <= '9')
}

func isASCIILeftEdge(r rune) bool {
	return isLatinWordOrNumber(r) || strings.ContainsRune(".!?,:;)]}'\"", r)
}

func isASCIIRightEdge(r rune) bool {
	return isLatinWordOrNumber(r) || strings.ContainsRune("([{'\"", r)
}

func isSpacelessScriptRune(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Thai, r) ||
		unicode.Is(unicode.Lao, r) ||
		unicode.Is(unicode.Khmer, r) ||
		unicode.Is(unicode.Myanmar, r)
}

// resolveVoiceTranscriptCommit merges a finalized transcript into the live draft
// at the captured caret/selection without clobbering concurrent external edits,
// and applies locale/script-aware boundary spacing (never inserting stray spaces
// between Chinese/Japanese phrases while keeping English word boundaries clean).
func resolveVoiceTranscriptCommit(
	captured voiceDraftSnapshot,
	currentOwnerKey string,
	currentText string,
	transcript string,
	locale string,
) voiceCommitResult {
	if currentOwnerKey == "" || currentOwnerKey != captured.ownerKey {
		return voiceCommitResult{kind: voiceCommitStale}
	}
	replacement := strings.TrimSpace(transcript)
	if replacement == "" {
		return voiceCommitResult{kind: voiceCommitEmpty}
	}

	curRunes := []rune(currentText)
	capRunes := []rune(captured.text)
	capStart := max(0, min(captured.selStart, len(capRunes)))
	capEnd := max(capStart, min(captured.selEnd, len(capRunes)))

	unchanged := currentText == captured.text
	var start, end int
	if unchanged {
		start = capStart
		end = capEnd
	} else {
		end = max(
			mapRunePosition(capRunes, curRunes, capEnd, false),
			mapRunePosition(capRunes, curRunes, capEnd, true),
		)
		end = max(0, min(end, len(curRunes)))
		start = end
	}

	repRunes := []rune(replacement)
	lang := voiceLocaleLanguage(locale)
	spacelessLocale := voiceSpacelessLanguages[lang]

	if start == end && len(repRunes) > 0 {
		firstRep := repRunes[0]
		lastRep := repRunes[len(repRunes)-1]
		hasLeft := start > 0
		hasRight := end < len(curRunes)

		needLeftSpace := false
		if hasLeft {
			left := curRunes[start-1]
			if !unicode.IsSpace(left) {
				rightOK := !hasRight || unicode.IsSpace(curRunes[end])
				if rightOK && !isSpacelessScriptRune(left) && !isSpacelessScriptRune(firstRep) {
					if !spacelessLocale {
						if isASCIILeftEdge(left) || unicode.IsLetter(left) || unicode.IsDigit(left) {
							needLeftSpace = true
						}
					} else if isASCIILeftEdge(left) && isLatinWordOrNumber(firstRep) {
						needLeftSpace = true
					}
				}
			}
		}

		needRightSpace := false
		if hasRight {
			right := curRunes[end]
			if !unicode.IsSpace(right) {
				leftOK := !hasLeft || unicode.IsSpace(curRunes[start-1])
				if leftOK && !isSpacelessScriptRune(lastRep) && !isSpacelessScriptRune(right) {
					if !spacelessLocale {
						if isASCIIRightEdge(right) || unicode.IsLetter(right) || unicode.IsDigit(right) {
							needRightSpace = true
						}
					} else if isLatinWordOrNumber(lastRep) && isASCIIRightEdge(right) {
						needRightSpace = true
					}
				}
			}
		}

		if needLeftSpace {
			replacement = " " + replacement
		}
		if needRightSpace {
			replacement = replacement + " "
		}
	}

	insRunes := []rune(replacement)
	out := make([]rune, 0, len(curRunes)-(end-start)+len(insRunes))
	out = append(out, curRunes[:start]...)
	out = append(out, insRunes...)
	out = append(out, curRunes[end:]...)

	return voiceCommitResult{
		kind:       voiceCommitOK,
		text:       string(out),
		startRune:  start,
		endRune:    end,
		insertion:  replacement,
		cursorRune: start + len(insRunes),
	}
}

// collectVoiceContextualTerms extracts up to 48 high-signal in-memory coding
// vocabulary terms (project name, branch, mentioned/attached filenames, skills,
// and CamelCase/snake_case/file identifiers from title and draft) to boost
// on-device Apple SpeechAnalyzer / SFSpeechRecognizer accuracy with zero I/O.
func (a *app) collectVoiceContextualTerms(blockID string) []string {
	if a == nil || blockID == "" {
		return nil
	}
	const maxTerms = 48
	out := make([]string, 0, 16)
	seen := make(map[string]bool, 32)
	add := func(raw string) {
		if len(out) >= maxTerms {
			return
		}
		term := strings.TrimSpace(raw)
		term = strings.Trim(term, "`'\"()[]{}<>.,;:!?")
		if len(term) < 2 || len(term) > 64 {
			return
		}
		key := strings.ToLower(term)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, term)
	}
	extractCodeTokens := func(text string) {
		if text == "" || len(out) >= maxTerms {
			return
		}
		fields := strings.FieldsFunc(text, func(r rune) bool {
			return unicode.IsSpace(r) || strings.ContainsRune(",;()[]{}<>\"'`!?，。；、（）【】", r)
		})
		for _, tok := range fields {
			if len(out) >= maxTerms {
				return
			}
			clean := strings.Trim(tok, ".:/\\-_")
			if len(clean) < 3 || len(clean) > 64 {
				continue
			}
			hasDot := strings.ContainsRune(clean, '.')
			hasUnderscore := strings.ContainsRune(clean, '_')
			hasSlash := strings.ContainsRune(clean, '/')
			hasInnerUpper := false
			for i, r := range clean {
				if i > 0 && unicode.IsUpper(r) && unicode.Is(unicode.Latin, r) {
					hasInnerUpper = true
					break
				}
			}
			if hasSlash {
				add(filepath.Base(clean))
				continue
			}
			if hasDot || hasUnderscore || hasInnerUpper {
				add(clean)
			}
		}
	}

	blk := a.ensureLayout().Blocks[blockID]
	if blk != nil {
		if proj, ok := a.agentPaneProject(blk); ok {
			add(proj.Name)
			if proj.RootPath != "" {
				add(filepath.Base(proj.RootPath))
			}
			if branch, isRepo := a.agentGitBranchForProject(proj); isRepo {
				add(branch)
			}
		}
		if blk.SessionID != "" {
			if sess, ok := a.agentFindSession(blk.SessionID); ok {
				extractCodeTokens(sess.Title)
			}
		}
	}
	if pv := a.agent.panes[blockID]; pv != nil {
		for _, m := range pv.mentions {
			add(m.Name)
			if m.Path != "" {
				add(filepath.Base(m.Path))
			}
		}
		for _, att := range pv.attachments {
			add(filepath.Base(att))
		}
		for _, sk := range pv.selectedSkills {
			add(sk.Name)
		}
		extractCodeTokens(pv.draft)
	}
	return out
}

func (a *app) agentOpenVoiceSettings(code agentVoiceErrorCode) {
	if a == nil {
		return
	}
	if code == voiceErrSpeechDenied {
		factory := a.agent.voice.dictationServiceFactory
		if factory == nil {
			factory = mobilevoice.NewService
		}
		if svc, err := factory(); err == nil && svc != nil {
			openErr := svc.OpenAppSettings()
			_ = svc.Close()
			if openErr == nil {
				return
			}
		}
	}
	a.agentOpenMicSettings()
}

// MARK: - State Machine Lifecycle

func (a *app) voiceDraftOwnerKey(blockID string) string {
	if a == nil || blockID == "" {
		return ""
	}
	if blk := a.ensureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
		return blockID + ":" + blk.SessionID
	}
	return blockID + ":draft"
}

func (a *app) captureVoiceDraftSnapshot(blockID string) voiceDraftSnapshot {
	pv := a.agent.ensurePaneView(blockID)
	nRunes := utf8.RuneCountInString(pv.draft)
	selStart, selEnd := nRunes, nRunes
	if pv.composerSelTracked {
		selStart = max(0, min(pv.composerSelStart, nRunes))
		selEnd = max(selStart, min(pv.composerSelEnd, nRunes))
	}
	return voiceDraftSnapshot{
		blockID:  blockID,
		ownerKey: a.voiceDraftOwnerKey(blockID),
		text:     pv.draft,
		selStart: selStart,
		selEnd:   selEnd,
	}
}

func (a *app) voiceDictationTempWAVPath(blockID string) string {
	dir := filepath.Join(a.agentStateDir(), "voice-dictation")
	seq := agentTempFileSeq.Add(1)
	return filepath.Join(dir, fmt.Sprintf("dictate-%s-%d-%d.wav", sanitizeAgentPastedOwnerKey(blockID), time.Now().UnixNano(), seq))
}

func (a *app) clearRetryVoiceRecording() {
	if a == nil {
		return
	}
	if p := a.agent.voice.retryWAVPath; p != "" {
		_ = os.Remove(p)
	}
	a.agent.voice.retryWAVPath = ""
	a.agent.voice.retryLocale = ""
	a.agent.voice.retryOwnerKey = ""
	a.agent.voice.retryBlockID = ""
}

func (a *app) setVoiceDictationError(blockID string, gen uint64, code agentVoiceErrorCode, action agentVoiceErrorAction, detail string) {
	if a == nil || a.agent.voice.reqGeneration != gen {
		return
	}
	retryPath := a.agent.voice.retryWAVPath
	retryLocale := a.agent.voice.retryLocale
	retryOwner := a.agent.voice.retryOwnerKey
	retryBlock := a.agent.voice.retryBlockID

	next := a.agent.voice.resetPreservingPrefs(gen)
	next.blockID = blockID
	next.phase = voicePhaseError
	next.errorCode = code
	next.errorAction = action
	next.errorDetail = strings.TrimSpace(detail)
	next.retryWAVPath = retryPath
	next.retryLocale = retryLocale
	next.retryOwnerKey = retryOwner
	next.retryBlockID = retryBlock
	a.agent.voice = next
	a.agentInvalidateWindows()
}

func (a *app) agentDismissVoiceError(blockID string) {
	if a == nil {
		return
	}
	if a.agent.voice.phase != voicePhaseError {
		return
	}
	if blockID != "" && a.agent.voice.blockID != blockID {
		return
	}
	a.clearRetryVoiceRecording()
	a.agent.voice.cancelGuide()
	a.agent.voice = a.agent.voice.resetPreservingPrefs(a.agent.voice.reqGeneration + 1)
	a.agentInvalidateWindows()
}

func (a *app) agentStartVoiceDictation(blockID string) {
	if a == nil || blockID == "" || !a.agentVoiceDictationSupported() {
		return
	}
	// If we retained a failed recording for the exact same block/session, retry
	// transcribing it immediately instead of forcing the user to re-speak.
	if a.agent.voice.retryWAVPath != "" {
		curOwner := a.voiceDraftOwnerKey(blockID)
		if a.agent.voice.retryBlockID == blockID && a.agent.voice.retryOwnerKey == curOwner {
			if _, statErr := os.Stat(a.agent.voice.retryWAVPath); statErr == nil {
				a.agentRetryVoiceTranscription(blockID)
				return
			}
		}
		a.clearRetryVoiceRecording()
	}

	// Recording and dictation share the microphone exclusively.
	if a.agent.voice.recorder != nil {
		a.agentCancelVoiceRecord(a.agent.voice.blockID)
	}
	if a.agentVoiceIsDictating("") {
		a.agentCancelVoiceDictation(a.agent.voice.blockID)
	}

	pv := a.agent.ensurePaneView(blockID)
	pv.micDenied = false
	pv.micDeniedMsg = ""
	a.agentStopAudioPlayback()

	snapshot := a.captureVoiceDraftSnapshot(blockID)
	gen := a.agent.voice.reqGeneration + 1
	ctx, cancel := context.WithCancel(context.Background())

	a.agent.voice.cancelGuide()
	next := a.agent.voice.resetPreservingPrefs(gen)
	next.blockID = blockID
	next.phase = voicePhasePreparing
	next.dictationCancel = cancel
	next.dictationSnapshot = snapshot
	a.agent.voice = next
	a.agentInvalidateWindows()

	// Test factory bypasses OS permissionflow for deterministic headless testing.
	if a.agent.voice.dictationServiceFactory != nil {
		a.agentStartVoiceDictationPrepared(blockID, gen, ctx, a.agent.voice.dictationServiceFactory)
		return
	}

	st, err := permissionflow.Check(permissionflow.Microphone)
	if err != nil || st == permissionflow.Denied {
		detail := ""
		if err != nil {
			detail = err.Error()
		}
		cancel()
		a.setVoiceDictationError(blockID, gen, voiceErrMicDenied, voiceErrActionSettings, detail)
		return
	}
	if st == permissionflow.Granted {
		a.agentStartVoiceDictationPrepared(blockID, gen, ctx, mobilevoice.NewService)
		return
	}

	go func() {
		res, reqErr := permissionflow.Request(context.Background(), permissionflow.Microphone)
		a.agentRunOnMain(func() {
			if a.agent.voice.reqGeneration != gen || ctx.Err() != nil {
				return
			}
			if reqErr == nil && res == permissionflow.Granted {
				a.agentStartVoiceDictationPrepared(blockID, gen, ctx, mobilevoice.NewService)
				return
			}
			detail := ""
			if reqErr != nil {
				detail = reqErr.Error()
			}
			cancel()
			a.setVoiceDictationError(blockID, gen, voiceErrMicDenied, voiceErrActionSettings, detail)
		})
	}()
}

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
		if a.runtimeReady || a.agent.voice.dictationAsync {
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
			if a.agent.voice.reqGeneration != gen || a.agent.voice.phase != voicePhasePreparing {
				_ = svc.CancelRecording()
				_ = svc.Close()
				_ = os.Remove(wavPath)
				return
			}
			a.agent.voice.dictationSvc = svc
			a.agent.voice.dictationWAVPath = wavPath
			a.agent.voice.dictationLocale = capInfo.PreferredLocale
			a.agent.voice.dictationPrepDone = prepDone
			a.agent.voice.dictationStartedAt = time.Now()
			a.agent.voice.dictationElapsed = 0
			a.agent.voice.lastSample = time.Time{}
			a.agent.voice.levels = [agentVoiceWaveBars]float32{}
			a.agent.voice.phase = voicePhaseRecording
			a.agentInvalidateWindows()

			// Store prep results atomically once prepDone closes.
			go func() {
				<-prepDone
				a.agentRunOnMain(func() {
					if a.agent.voice.reqGeneration != gen {
						return
					}
					a.agent.voice.dictationPrepLocale = prepLocale
					a.agent.voice.dictationPrepErr = prepErr
				})
			}()

			// Watchdog only lives during active recording (zero goroutines when idle)
			// so backgrounding, calls, route loss, or 5-min duration cap are handled even
			// when the UI frame loop is paused.
			if a.runtimeReady || a.agent.voice.dictationAsync {
				go a.runVoiceInterruptionWatchdog(ctx, svc, blockID, gen)
			}
		})
	}

	if a.runtimeReady || a.agent.voice.dictationAsync {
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
	if a == nil || a.agent.voice.reqGeneration != gen || a.agent.voice.phase != voicePhaseRecording {
		return
	}
	// Reaching the 5-minute capture cap automatically finishes and transcribes the recording.
	if reason == "duration-limit" {
		a.agentFinishVoiceDictation(blockID)
		return
	}
	// When headphones or a USB mic unplug mid-sentence, native capture finalizes and
	// preserves any recorded WAV >= 0.25s; transcribe it instead of throwing away speech.
	if reason == "route-lost" && a.agent.voice.dictationWAVPath != "" {
		if st, err := os.Stat(a.agent.voice.dictationWAVPath); err == nil && st.Size() > 44 {
			a.agentFinishVoiceDictation(blockID)
			return
		}
	}
	svc := a.agent.voice.dictationSvc
	cancel := a.agent.voice.dictationCancel
	wavPath := a.agent.voice.dictationWAVPath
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
	gen := a.agent.voice.reqGeneration
	targetBlock := a.agent.voice.blockID
	svc := a.agent.voice.dictationSvc
	wavPath := a.agent.voice.dictationWAVPath
	prepDone := a.agent.voice.dictationPrepDone
	fallbackLocale := a.agent.voice.dictationLocale
	snapshot := a.agent.voice.dictationSnapshot

	a.agent.voice.dictationElapsed = a.agentVoiceElapsed(targetBlock, now)
	contextualTerms := a.collectVoiceContextualTerms(targetBlock)
	// Replace recording ctx (stops watchdog) with a fresh transcribing ctx so Cancel still aborts transcription.
	if a.agent.voice.dictationCancel != nil {
		a.agent.voice.dictationCancel()
	}
	transcribeCtx, transcribeCancel := context.WithCancel(context.Background())
	a.agent.voice.dictationCancel = transcribeCancel
	a.agent.voice.phase = voicePhaseTranscribing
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
			if a.agent.voice.reqGeneration == gen {
				if a.agent.voice.dictationPrepLocale != "" {
					locale = a.agent.voice.dictationPrepLocale
				}
				prepErr = a.agent.voice.dictationPrepErr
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
				if a.agent.voice.reqGeneration != gen {
					_ = os.Remove(wavPath)
					return
				}
				a.agent.voice.retryWAVPath = wavPath
				a.agent.voice.retryLocale = locale
				a.agent.voice.retryOwnerKey = snapshot.ownerKey
				a.agent.voice.retryBlockID = targetBlock
				a.setVoiceDictationError(targetBlock, gen, voiceErrTranscriptionFailed, voiceErrActionRetry, err.Error())
			})
			return
		}

		a.agentRunOnMain(func() {
			if a.agent.voice.reqGeneration != gen {
				_ = os.Remove(wavPath)
				return
			}
			a.commitTranscribedVoiceDraft(targetBlock, gen, snapshot, wavPath, transcript, locale)
		})
	}

	if a.runtimeReady || a.agent.voice.dictationAsync {
		go runTranscribe()
	} else {
		runTranscribe()
	}
}

func (a *app) agentRetryVoiceTranscription(blockID string) {
	if a == nil || blockID == "" || a.agent.voice.retryWAVPath == "" {
		return
	}
	wavPath := a.agent.voice.retryWAVPath
	locale := a.agent.voice.retryLocale
	snapshot := a.captureVoiceDraftSnapshot(blockID)
	contextualTerms := a.collectVoiceContextualTerms(blockID)
	gen := a.agent.voice.reqGeneration + 1
	ctx, cancel := context.WithCancel(context.Background())

	factory := a.agent.voice.dictationServiceFactory
	if factory == nil {
		factory = mobilevoice.NewService
	}

	next := a.agent.voice.resetPreservingPrefs(gen)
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
	a.agent.voice = next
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
			if a.agent.voice.reqGeneration != gen {
				return
			}
			a.commitTranscribedVoiceDraft(blockID, gen, snapshot, wavPath, transcript, locale)
		})
	}

	if a.runtimeReady || a.agent.voice.dictationAsync {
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
	pv.pendingTextReplace = &agentPendingReplace{
		Start:    res.startRune,
		End:      res.endRune,
		Text:     res.insertion,
		HasPre:   true,
		PreText:  preDraft,
		PostText: res.text,
	}
	pv.composerSelStart = res.cursorRune
	pv.composerSelEnd = res.cursorRune
	pv.composerSelTracked = true

	a.clearRetryVoiceRecording()
	if wavPath != "" {
		_ = os.Remove(wavPath)
	}
	a.agent.voice = a.agent.voice.resetPreservingPrefs(gen + 1)
	a.agentInvalidateWindows()
}

func (a *app) agentCancelVoiceDictation(blockID string) {
	if a == nil {
		return
	}
	if a.agent.voice.phase == "" || a.agent.voice.phase == voicePhaseIdle {
		return
	}
	if blockID != "" && a.agent.voice.blockID != blockID {
		return
	}
	svc := a.agent.voice.dictationSvc
	cancel := a.agent.voice.dictationCancel
	wavPath := a.agent.voice.dictationWAVPath
	a.clearRetryVoiceRecording()
	a.agent.voice.cancelGuide()
	a.agent.voice = a.agent.voice.resetPreservingPrefs(a.agent.voice.reqGeneration + 1)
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
	c *ui.Context, p uiPalette, surf agentSurfaceSpec,
	tx locales.Messages, blk *UIBlock,
) {
	if a == nil || blk == nil || !a.agentVoiceHasError(blk.ID) {
		return
	}
	msg := a.agentVoiceErrorMessage(tx, a.agent.voice.errorCode)
	action := a.agent.voice.errorAction
	ui.Row(c.Key("voice-dictation-err-"+blk.ID)).FillWidth().Padding(6, 10).Radius(10).Gap(8).AlignItems(ui.Center).
		Background(p.DangerContainer).Border(0.5, p.Danger.Alpha(0.32)).Children(func() {
		agentMicIcon.standardView(c, p.DangerOnContainer).Shrink(0)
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
			applyTouchPressScale(c, retryBtn, 0.94, a.agentMotionDisabled(c))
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
			applyTouchPressScale(c, setBtn, 0.94, a.agentMotionDisabled(c))
			setBtn.Children(func() {
				ui.Text(c, tx.AgentVoiceOpenSettings()).FontSize(11.5).FontWeight(600).TextColor(p.DangerOnContainer).SingleLine()
			})
			errCode := a.agent.voice.errorCode
			setBtn.OnClick(func() {
				a.touchHapticSelection(c)
				a.agentOpenVoiceSettings(errCode)
			})
		}

		dismissBtn := ui.ButtonBase(c.Key("voice-err-dismiss-"+blk.ID)).
			Size(errDismissSz, errDismissSz).Radius(errDismissSz / 2).Center().Shrink(0).
			Label(tx.NotifDismiss()).Tooltip(tx.NotifDismiss())
		if dismissBtn.Pressed() || touchHover(c, dismissBtn) {
			dismissBtn.Background(surf.RowHover)
		}
		applyTouchPressScale(c, dismissBtn, 0.92, a.agentMotionDisabled(c))
		dismissBtn.Children(func() {
			closeIcon.standardView(c, p.DangerOnContainer)
		})
		dismissBtn.OnClick(func() {
			a.touchHapticLight(c)
			a.agentDismissVoiceError(blk.ID)
		})
	})
}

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
	return agentFormatAudioClock(elapsed), 0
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
			angle := float64(i) * (2 * math.Pi / float64(dots)) - math.Pi/2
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
func (a *app) renderMobileDictationToolbar(
	c *ui.Context, t *ui.Theme, p uiPalette, surf agentSurfaceSpec, tones agentTones,
	tx locales.Messages, blk *UIBlock, btnSize float32, disableMotion bool,
) {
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
	row := ui.Row(c.Key("voice-dictate-bar-"+blk.ID)).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(10)
	if !disableMotion && !c.Instant() {
		inited := ui.Local(row, "voice-bar-inited", func() bool { return false })
		if !*inited {
			*inited = true
			row.Jump("voice-bar-enter", 0)
		}
		enter := row.AnimateTo("voice-bar-enter", 1, ui.Animation{
			Duration: voiceToolbarFlipDuration,
			Ease:     pixelEaseOut,
		})
		if enter < 0.999 {
			row.Opacity(enter).Scale(1, 0.72+0.28*enter)
		}
	}

	row.Children(func() {
		// 1. Leading circular Cancel button (✕)
		cancelBtn := ui.ButtonBase(c.Key("voice-dictate-cancel-"+blk.ID)).
			Size(btnSize, btnSize).Radius(btnSize / 2).Center().Shrink(0).
			Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).
			Label(tx.AgentVoiceCancelDictation()).Tooltip(tx.AgentVoiceCancelDictation())
		if cancelBtn.Pressed() {
			cancelBtn.Background(p.Pressed)
		} else if cancelBtn.Hovered() {
			cancelBtn.Background(surf.RowHover)
		}
		applyTouchPressScale(c, cancelBtn, 0.92, disableMotion)
		cancelBtn.Children(func() {
			closeIcon.standardView(c, tones.Secondary)
		})
		cancelBtn.OnClick(func() {
			a.touchHapticLight(c)
			a.agentCancelVoiceDictation(blk.ID)
		})

		// 2. Center status track: live 64-bar scrolling waveform + tabular timer, or status text
		switch phase {
		case voicePhasePreparing:
			ui.Row(c.Key("voice-dictate-prep-"+blk.ID)).Grow(1).MinWidth(0).AlignItems(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
				ui.Text(c, tx.AgentVoicePreparing()).FontSize(13).FontWeight(500).TextColor(tones.Secondary).SingleLine()
			})
		case voicePhaseTranscribing:
			ui.Row(c.Key("voice-dictate-transcribing-"+blk.ID)).Grow(1).MinWidth(0).AlignItems(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
				ui.Text(c, tx.AgentVoiceTranscribing()).FontSize(13).FontWeight(500).TextColor(tones.Secondary).SingleLine()
				if a.agent.voice.dictationElapsed > 0 {
					ui.Text(c, agentFormatAudioClock(a.agent.voice.dictationElapsed)).FontSize(12).FontWeight(500).
						FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine().Shrink(0)
				}
			})
		default: // voicePhaseRecording
			elapsed := a.agentVoiceElapsed(blk.ID, c.Now())
			levels := a.agentVoiceLevelsAt(blk.ID, c.Now())
			ui.Row(c.Key("voice-dictate-live-"+blk.ID)).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(10).Children(func() {
				waveBox := ui.Box(c.Key("voice-dictate-wave-" + blk.ID)).Grow(1).MinWidth(48).Height(26).
					Label(tx.AgentVoiceDictating()).Tooltip(tx.AgentVoiceDictating())
				activeCol := p.Text
				idleCol := p.Text.Alpha(mapBoolFloat(t.Dark, 0.22, 0.16))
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
			Background(p.Accent).InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.26)).
			Label(tx.AgentVoiceConfirmDictation()).Tooltip(tx.AgentVoiceConfirmDictation()).
			Disabled(busy)
		if busy {
			confirmBtn.Background(p.Accent.Alpha(0.88))
		} else if confirmBtn.Pressed() {
			confirmBtn.Background(p.Accent.Alpha(0.85))
		} else if confirmBtn.Hovered() {
			confirmBtn.Background(p.Accent.Alpha(0.92))
		}
		if !busy {
			applyTouchPressScale(c, confirmBtn, 0.92, disableMotion)
		}
		confirmBtn.Children(func() {
			if busy {
				renderVoiceBusySpinner(c, 15, p.AccentOnSolid, disableMotion)
			} else {
				checkIcon.standardView(c, p.AccentOnSolid)
			}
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
	if a.settings.inWindowOpen || a.usage.open || a.onboarding.open || a.screensaver.open || a.agent.paletteOpen {
		return false
	}
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if win == nil || win.FocusedBlockID != voiceBlockID {
		return false
	}
	if a.usesPhoneSessionRoot() {
		return !a.phoneOnSessionList && !a.canPopCompactPane()
	}
	if a.compactWorkspace {
		return !a.compactSidebarOpen && !a.canPopCompactPane()
	}
	return true
}

func (a *app) navigateToVoiceBlock(voiceBlockID string) {
	if a == nil || voiceBlockID == "" {
		return
	}
	a.settings.inWindowOpen = false
	a.usage.open = false
	a.agent.paletteOpen = false
	a.compactSidebarOpen = false
	a.enterPhoneThreadView()
	if a.canPopCompactPane() {
		a.popToPrimaryPane()
	}
	if w := a.ensureLayout().activeWindow(); w != nil {
		w.FocusedBlockID = voiceBlockID
	}
	a.agent.voice.floatingExpanded = false
	a.invalidateAllWindows()
}

// renderMobileFloatingVoicePill renders a right-edge docked, expandable glass
// voice control (matching T3 Code's GlobalVoiceInputControl) whenever voice
// dictation, recording, or a voice error is active while the user is away from
// the target thread's composer (Session List, Diff, Settings, Usage, iPad split).
// Zero overhead and zero timers when idle.
func (a *app) renderMobileFloatingVoicePill(
	c *ui.Context, t *ui.Theme, p uiPalette, _ UIMetrics, _ float32,
) {
	if a == nil || (!a.agentVoiceIsActive("") && !a.agentVoiceHasError("")) {
		return
	}
	voiceBlockID := a.agent.voice.blockID
	if voiceBlockID == "" {
		return
	}
	if a.isVoiceTargetComposerVisibleOnScreen(voiceBlockID) {
		a.agent.voice.floatingExpanded = false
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
	expanded := a.agent.voice.floatingExpanded
	// Position cleanly above the Session List bottom action bar / docked composer
	// safe area so the right-edge tab never covers bottom-right footer buttons.
	bottomY := max(float32(76), a.viewport.HWBottom+76)

	// Tap-outside backdrop collapses the expanded right-edge pill cleanly.
	if expanded {
		scrim := ui.Box(c.Key("mobile-global-voice-backdrop")).Absolute().Fill().ZIndex(27).
			Label(tx.MobileVoiceCollapsePill())
		scrim.OnClick(func() {
			a.touchHapticLight(c)
			a.agent.voice.floatingExpanded = false
			c.Invalidate()
		})
	}

	const collapsedW = float32(76)
	const collapsedH = float32(38)
	const expandedH = float32(46)
	expandedW := min(float32(316), max(float32(220), winW-16))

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
		Shadow(0, 6, 20, 0, ui.RGBA(0, 0, 0, mapBoolFloat(t.Dark, 0.36, 0.16)))

	targetProg := mapBoolFloat(expanded, 1, 0)
	morphProg := targetProg
	if !disableMotion && !c.Instant() {
		morphProg = pill.AnimateTo("mobile-global-voice-morph", targetProg, ui.Animation{
			Duration: voicePillMorphDuration,
			Ease:     pixelEaseOut,
		})
	} else {
		morphProg = pill.Jump("mobile-global-voice-morph", targetProg)
	}

	curH := collapsedH + (expandedH-collapsedH)*morphProg
	if isBusy && !expanded && morphProg < 0.01 {
		pill.MinWidth(collapsedW).Height(curH).Padding(0, 12, 0, 12).Gap(7)
	} else {
		curW := collapsedW + (expandedW-collapsedW)*morphProg
		padL := 12 - 4*morphProg
		padR := 12 - 2*morphProg
		pill.Width(curW).Height(curH).Padding(0, padR, 0, padL).Gap(7 + morphProg)
	}
	a.applyMobileFloatingPillGlass(c, pill, p, curH/2, true, false, false)
	// Re-apply left-only rounded corners & open right border AFTER glass helper so
	// the control docks razor-flush to the right screen edge (rounded-l-full).
	pill.Radius(curH/2, 0, 0, curH/2).BorderWidth(0.75, 0, 0.75, 0.75).BorderColor(borderCol)

	clockText, clockUrgency := formatVoiceRecordingClock(elapsed)
	clockCol := p.Text
	if clockUrgency == 2 {
		clockCol = p.Danger
	} else if clockUrgency == 1 {
		clockCol = p.Warning
	}

	if !expanded && morphProg < 0.45 {
		pill.Children(func() {
			expandBtn := ui.ButtonBase(c.Key("mobile-global-voice-expand")).
				Height(collapsedH-4).Radius((collapsedH-4)/2).Gap(7).
				AlignItems(ui.Center).Center().
				Opacity(max(0, 1-morphProg*2.2)).
				Label(tx.MobileVoiceExpandPill()).Tooltip(tx.MobileVoiceExpandPill())
			applyTouchPressScale(c, expandBtn, 0.94, disableMotion)
			expandBtn.Children(func() {
				switch {
				case isError:
					ui.Box(c).Size(8, 8).Radius(4).Background(p.Danger).Shrink(0)
					ui.Text(c, tx.AgentRetryAction()).FontSize(12).FontWeight(600).TextColor(p.Danger).SingleLine().Shrink(0)
				case isBusy:
					renderVoiceBusySpinner(c, 13, p.Accent, disableMotion)
					ui.Text(c, tx.AgentVoiceTranscribing()).FontSize(11.5).FontWeight(600).TextColor(p.Text).SingleLine().Shrink(0)
				default:
					dotAlpha := float32(1)
					if !disableMotion && !c.Instant() {
						phase := math.Mod(float64(c.Now().UnixMilli())/1000.0, 1.4) / 1.4
						dotAlpha = float32(0.55 + 0.45*0.5*(1+math.Cos(phase*2*math.Pi)))
					}
					ui.Box(c.Key("mobile-global-voice-dot")).Size(8, 8).Radius(4).
						Background(p.Danger.Alpha(dotAlpha)).Shrink(0)
					ui.Text(c, clockText).FontSize(12.5).FontWeight(600).
						FontFeatures("tnum").TextColor(clockCol).SingleLine().Shrink(0)
				}
			})
			expandBtn.OnClick(func() {
				a.touchHapticSelection(c)
				a.agent.voice.floatingExpanded = true
				c.Invalidate()
			})
		})
		return
	}

	// Expanded right-edge panel: [✕] [Destination thread title] [8-bar waveform / status] [0:00] [✓ / Spinner / Retry]
	threadTitle := a.voiceThreadTitle(tx, voiceBlockID)
	expandedAlpha := float32(1)
	if morphProg < 0.999 {
		expandedAlpha = max(0, min(1, (morphProg-0.25)/0.75))
	}
	pill.Children(func() {
		inner := ui.Row(c.Key("mobile-global-voice-expanded-inner")).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(8)
		if expandedAlpha < 0.999 {
			inner.Opacity(expandedAlpha)
		}
		inner.Children(func() {
			// 1. Cancel / Dismiss (✕)
			cancelLabel := tx.AgentVoiceCancelDictation()
			if isError {
				cancelLabel = tx.NotifDismiss()
			} else if audioRecording {
				cancelLabel = tx.AgentVoiceCancel()
			}
			cancelBtn := ui.ButtonBase(c.Key("mobile-global-voice-cancel")).
				Size(30, 30).Radius(15).Center().Shrink(0).
				Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).
				Label(cancelLabel).Tooltip(cancelLabel)
			applyTouchPressScale(c, cancelBtn, 0.92, disableMotion)
			cancelBtn.Children(func() {
				closeIcon.standardView(c, tones.Secondary)
			})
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

			// 2. Center body: jump-to-thread label + compact live waveform or error/status
			if isError {
				msg := a.agentVoiceErrorMessage(tx, a.agent.voice.errorCode)
				ui.Text(c, msg).FontSize(12).FontWeight(500).TextColor(p.Danger).
					Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Selectable()

				if a.agent.voice.errorAction == voiceErrActionRetry {
					retryBtn := ui.ButtonBase(c.Key("mobile-global-voice-retry")).
						Height(30).Padding(0, 10).Radius(15).Center().Shrink(0).
						Background(p.Accent).Label(tx.AgentRetryAction()).Tooltip(tx.AgentRetryAction())
					applyTouchPressScale(c, retryBtn, 0.92, disableMotion)
					retryBtn.Children(func() {
						ui.Text(c, tx.AgentRetryAction()).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
					})
					retryBtn.OnClick(func() {
						a.touchHapticSelection(c)
						a.agentStartVoiceDictation(voiceBlockID)
					})
				} else if a.agent.voice.errorAction == voiceErrActionSettings {
					errCode := a.agent.voice.errorCode
					setBtn := ui.ButtonBase(c.Key("mobile-global-voice-settings")).
						Height(30).Padding(0, 10).Radius(15).Center().Shrink(0).
						Background(p.Accent).Label(tx.AgentVoiceOpenSettings()).Tooltip(tx.AgentVoiceOpenSettings())
					applyTouchPressScale(c, setBtn, 0.92, disableMotion)
					setBtn.Children(func() {
						ui.Text(c, tx.AgentVoiceOpenSettings()).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
					})
					setBtn.OnClick(func() {
						a.touchHapticSelection(c)
						a.agentOpenVoiceSettings(errCode)
					})
				}
				return
			}

			returnBtn := ui.ButtonBase(c.Key("mobile-global-voice-return")).
				Height(34).Padding(0, 4).Radius(8).Grow(1).MinWidth(0).
				AlignItems(ui.Center).Justify(ui.Start).Gap(6).
				Label(tx.MobileVoiceReturnToThread()).Tooltip(tx.MobileVoiceReturnToThread())
			applyTouchPressScale(c, returnBtn, 0.96, disableMotion)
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
					idleCol := p.Text.Alpha(mapBoolFloat(t.Dark, 0.24, 0.18))
					wave.Draw(func(pt *ui.Painter, r ui.Rect) {
						drawSmoothVoiceWaveform(pt, r, levels, activeCol, idleCol, 8, disableMotion)
					})
					ui.Text(c, clockText).FontSize(12).FontWeight(600).
						FontFeatures("tnum").TextColor(clockCol).SingleLine().Shrink(0)
				}
			})
			returnBtn.OnClick(func() {
				a.touchHapticSelection(c)
				a.navigateToVoiceBlock(voiceBlockID)
			})

			// 3. Trailing Confirm (✓) or high-contrast Spinner
			confirmLabel := tx.AgentVoiceConfirmDictation()
			if audioRecording {
				confirmLabel = tx.AgentVoiceDone()
			}
			confirmBtn := ui.ButtonBase(c.Key("mobile-global-voice-stop")).
				Size(30, 30).Radius(15).Center().Shrink(0).
				Background(p.Accent).Label(confirmLabel).Tooltip(confirmLabel).
				Disabled(isBusy)
			if isBusy {
				confirmBtn.Background(p.Accent.Alpha(0.88))
			} else {
				applyTouchPressScale(c, confirmBtn, 0.92, disableMotion)
			}
			confirmBtn.Children(func() {
				if isBusy {
					renderVoiceBusySpinner(c, 13, p.AccentOnSolid, disableMotion)
				} else {
					checkIcon.standardView(c, p.AccentOnSolid)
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
	})
}

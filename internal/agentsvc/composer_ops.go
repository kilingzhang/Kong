//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"image/png"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
)

const (
	defaultFileSearchLimit = 24
	maxFileSearchLimit     = 200
	shallowWalkMaxDepth    = 3
	shallowWalkMaxVisited  = 64
	skillsListWaitTimeout  = 15 * time.Second
	fuzzySearchWaitTimeout = 10 * time.Second
)

type inFlightFileSearch struct {
	seq    uint64
	cancel context.CancelFunc
}

var searchSeq atomic.Uint64

func (o StartTurnOptions) toTurnOptions() TurnOptions {
	opts := TurnOptions{
		Engine:          o.Engine,
		Model:           o.Model,
		ReasoningEffort: o.ReasoningEffort,
		RuntimeMode:     o.RuntimeMode,
		ServiceTier:     o.ServiceTier,
		Attachments:     o.Attachments,
		Media:           o.Media,
		Skills:          o.Skills,
		Mentions:        o.Mentions,
	}
	if extra := strings.TrimSpace(o.ExtraContext); extra != "" {
		opts.UserTurnContext = append(opts.UserTurnContext, extra)
	}
	return opts
}

func isRemoteAudioHint(rawURL, mimeType string) bool {
	lowerURL := strings.ToLower(strings.TrimSpace(rawURL))
	if strings.HasPrefix(lowerURL, "data:audio/") {
		return true
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(mimeType)), "audio/") {
		return true
	}
	if lowerURL != "" {
		if parsed, err := url.Parse(strings.TrimSpace(rawURL)); err == nil && parsed.Path != "" {
			if IsAudioAttachmentExt(parsed.Path) {
				return true
			}
		} else if IsAudioAttachmentExt(rawURL) {
			return true
		}
	}
	return false
}

func normalizeMediaKind(rawKind, path, rawURL, fileID, mimeType string) string {
	switch strings.ToLower(strings.TrimSpace(rawKind)) {
	case "localimage":
		if path != "" {
			return MediaKindLocalImage
		}
	case MediaKindImage:
		if rawURL != "" || fileID != "" {
			return MediaKindImage
		}
	case "localaudio":
		if path != "" {
			return MediaKindLocalAudio
		}
	case MediaKindAudio:
		if rawURL != "" || fileID != "" {
			return MediaKindAudio
		}
	case MediaKindFile:
		if path != "" {
			return MediaKindFile
		}
	}
	if rawURL != "" || fileID != "" {
		if isRemoteAudioHint(rawURL, mimeType) {
			return MediaKindAudio
		}
		return MediaKindImage
	}
	if path != "" {
		switch {
		case IsImageAttachmentExt(path):
			return MediaKindLocalImage
		case IsAudioAttachmentExt(path):
			return MediaKindLocalAudio
		default:
			return MediaKindFile
		}
	}
	return ""
}

func normalizeSingleMediaInput(raw MediaInput) (MediaInput, bool) {
	pth := cleanPathPreservingURI(raw.Path)
	rawURL := strings.TrimSpace(raw.URL)
	fileID := strings.TrimSpace(raw.FileID)
	name := strings.TrimSpace(raw.Name)
	mimeType := strings.TrimSpace(raw.MimeType)
	kind := normalizeMediaKind(raw.Kind, pth, rawURL, fileID, mimeType)
	if kind == "" {
		return MediaInput{}, false
	}
	detail := ""
	if kind == MediaKindLocalImage || kind == MediaKindImage {
		detail = NormalizeImageDetail(raw.Detail)
	}
	durMs := raw.DurationMs
	if durMs < 0 {
		durMs = 0
	}
	out := MediaInput{
		Kind:       kind,
		Name:       name,
		Detail:     detail,
		DurationMs: durMs,
		MimeType:   mimeType,
	}
	if kind == MediaKindImage || kind == MediaKindAudio {
		out.URL = rawURL
		out.FileID = fileID
	} else {
		out.Path = pth
	}
	return out, true
}

func mediaDedupKey(m MediaInput) string {
	if m.Kind == MediaKindImage || m.Kind == MediaKindAudio {
		return m.Kind + "\x00u:" + m.URL + "\x00f:" + m.FileID
	}
	return m.Kind + "\x00p:" + m.Path
}

func syncAttachmentsFromMedia(media []MediaInput) []string {
	if len(media) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(media))
	var out []string
	for _, m := range media {
		if m.Kind != MediaKindLocalImage && m.Kind != MediaKindLocalAudio && m.Kind != MediaKindFile {
			continue
		}
		if m.Path == "" || isSchemeURI(m.Path) {
			continue
		}
		if _, ok := seen[m.Path]; ok {
			continue
		}
		seen[m.Path] = struct{}{}
		out = append(out, m.Path)
	}
	return out
}

func normalizeMediaAndAttachments(attachments []string, media []MediaInput) ([]string, []MediaInput) {
	if len(attachments) == 0 && len(media) == 0 {
		return nil, nil
	}
	cleanMedia := make([]MediaInput, 0, len(media)+len(attachments))
	seenKeys := make(map[string]struct{}, len(media)+len(attachments))
	seenPaths := make(map[string]struct{}, len(media)+len(attachments))

	for _, raw := range media {
		m, ok := normalizeSingleMediaInput(raw)
		if !ok {
			continue
		}
		key := mediaDedupKey(m)
		if _, exists := seenKeys[key]; exists {
			continue
		}
		seenKeys[key] = struct{}{}
		if m.Path != "" {
			seenPaths[m.Path] = struct{}{}
		}
		cleanMedia = append(cleanMedia, m)
	}

	for _, rawPath := range attachments {
		cleaned := strings.TrimSpace(rawPath)
		if cleaned == "" {
			continue
		}
		cleaned = filepath.Clean(cleaned)
		if _, exists := seenPaths[cleaned]; exists {
			continue
		}
		m, ok := normalizeSingleMediaInput(MediaInput{Path: cleaned})
		if !ok {
			continue
		}
		key := mediaDedupKey(m)
		if _, exists := seenKeys[key]; exists {
			continue
		}
		seenKeys[key] = struct{}{}
		seenPaths[cleaned] = struct{}{}
		cleanMedia = append(cleanMedia, m)
	}

	if len(cleanMedia) == 0 {
		return nil, nil
	}
	return syncAttachmentsFromMedia(cleanMedia), cleanMedia
}

func cleanSessionMediaKey(sessionID string) string {
	raw := strings.TrimSpace(sessionID)
	if raw == "" || raw == "." || raw == ".." {
		return "draft"
	}
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' || ch == '.' {
			b.WriteByte(ch)
		} else {
			b.WriteByte('_')
		}
	}
	clean := b.String()
	for strings.Contains(clean, "..") {
		clean = strings.ReplaceAll(clean, "..", "_")
	}
	clean = strings.TrimLeft(clean, ".")
	if clean == "" {
		return "draft"
	}
	return clean
}

func (s *Service) cleanupSessionMediaDir(sessionID string) {
	if s.stateDir == "" || strings.TrimSpace(sessionID) == "" {
		return
	}
	cleanKey := cleanSessionMediaKey(sessionID)
	if cleanKey == "" || cleanKey == "draft" {
		return
	}
	root := filepath.Clean(filepath.Join(s.stateDir, "pasted-images"))
	target := filepath.Clean(filepath.Join(root, cleanKey))
	if filepath.Dir(target) != root {
		return
	}
	_ = os.RemoveAll(target)
}

func transcodeImageToPNG(srcPath, ext, targetDir string) (string, string, bool) {
	f, err := os.Open(srcPath)
	if err != nil {
		return "", "", false
	}
	defer f.Close()

	h := fnv.New64a()
	_, _ = h.Write([]byte(srcPath))
	_, _ = h.Write([]byte{0})
	if _, err := io.Copy(h, f); err != nil {
		return "", "", false
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", "", false
	}

	var img image.Image
	switch ext {
	case ".bmp":
		img, err = bmp.Decode(f)
	case ".tif", ".tiff":
		img, err = tiff.Decode(f)
	default:
		return "", "", false
	}
	if err != nil || img == nil {
		return "", "", false
	}

	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		return "", "", false
	}
	targetPath := filepath.Join(targetDir, fmt.Sprintf("transcoded-%016x.png", h.Sum64()))
	tmpFile, err := os.CreateTemp(targetDir, "transcoded-*.tmp")
	if err != nil {
		return "", "", false
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmpFile.Chmod(0o600); err != nil {
		_ = tmpFile.Close()
		return "", "", false
	}
	if err := png.Encode(tmpFile, img); err != nil {
		_ = tmpFile.Close()
		return "", "", false
	}
	if err := tmpFile.Close(); err != nil {
		return "", "", false
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return "", "", false
	}
	cleanupTmp = false
	if abs, err := filepath.Abs(targetPath); err == nil {
		targetPath = abs
	}
	return targetPath, filepath.Base(srcPath), true
}

func (s *Service) prepareSessionMediaForSend(sessionID string, media []MediaInput) []MediaInput {
	if len(media) == 0 {
		return nil
	}
	out := make([]MediaInput, len(media))
	copy(out, media)
	baseDir := s.stateDir
	if baseDir == "" {
		baseDir = os.TempDir()
	}
	targetDir := filepath.Join(baseDir, "pasted-images", cleanSessionMediaKey(sessionID))
	for i := range out {
		m := &out[i]
		if m.Kind != MediaKindLocalImage || m.Path == "" {
			continue
		}
		ext := strings.ToLower(filepath.Ext(m.Path))
		if ext != ".bmp" && ext != ".tif" && ext != ".tiff" {
			continue
		}
		pngPath, origBase, ok := transcodeImageToPNG(m.Path, ext, targetDir)
		if !ok {
			continue
		}
		if m.Name == "" {
			m.Name = origBase
		}
		m.Path = pngPath
	}
	return out
}

func ptrProtocolDetail(raw string) *protocol.ImageDetail {
	switch NormalizeImageDetail(raw) {
	case ImageDetailAuto:
		d := protocol.ImageDetailAuto
		return &d
	case ImageDetailLow:
		d := protocol.ImageDetailLow
		return &d
	case ImageDetailHigh:
		d := protocol.ImageDetailHigh
		return &d
	case ImageDetailOriginal:
		d := protocol.ImageDetailOriginal
		return &d
	default:
		return nil
	}
}

func ptrNonEmptyString(raw string) *string {
	if raw == "" {
		return nil
	}
	v := raw
	return &v
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func normalizeSkillInputs(raw []SkillInput) []SkillInput {
	if len(raw) == 0 {
		return nil
	}
	out := make([]SkillInput, 0, len(raw))
	for _, sk := range raw {
		name := strings.TrimSpace(sk.Name)
		pth := strings.TrimSpace(sk.Path)
		if name == "" && pth == "" {
			continue
		}
		if pth != "" {
			pth = filepath.Clean(pth)
		}
		out = append(out, SkillInput{Name: name, Path: pth})
	}
	return out
}

func normalizeMentionInputs(raw []MentionInput) []MentionInput {
	if len(raw) == 0 {
		return nil
	}
	out := make([]MentionInput, 0, len(raw))
	for _, m := range raw {
		name := strings.TrimSpace(m.Name)
		pth := cleanPathPreservingURI(m.Path)
		if name == "" && pth == "" {
			continue
		}
		if name == "" && pth != "" {
			name = baseNamePreservingURI(pth)
		}
		out = append(out, MentionInput{Name: name, Path: pth})
	}
	return out
}

func buildTurnInputs(prompt string, media []MediaInput, skills []SkillInput, mentions []MentionInput) []protocol.UserInput {
	trimmedPrompt := strings.TrimSpace(prompt)
	inputs := make([]protocol.UserInput, 0, 1+len(media)+len(skills)+len(mentions))
	if trimmedPrompt != "" {
		inputs = append(inputs, &protocol.TextUserInput{Text: prompt})
	}
	emittedMentionPaths := make(map[string]struct{})
	for _, raw := range media {
		m, ok := normalizeSingleMediaInput(raw)
		if !ok {
			continue
		}
		switch m.Kind {
		case MediaKindLocalImage:
			inputs = append(inputs, &protocol.LocalImageUserInput{
				Path:   m.Path,
				Detail: ptrProtocolDetail(m.Detail),
			})
		case MediaKindImage:
			inputs = append(inputs, &protocol.ImageUserInput{
				URL:    ptrNonEmptyString(m.URL),
				FileID: ptrNonEmptyString(m.FileID),
				Detail: ptrProtocolDetail(m.Detail),
			})
		case MediaKindLocalAudio:
			inputs = append(inputs, &protocol.LocalAudioUserInput{
				Path: m.Path,
			})
		case MediaKindAudio:
			inputs = append(inputs, &protocol.AudioUserInput{
				URL:    ptrNonEmptyString(m.URL),
				FileID: ptrNonEmptyString(m.FileID),
			})
		case MediaKindFile:
			name := m.Name
			if name == "" && m.Path != "" {
				name = baseNamePreservingURI(m.Path)
			}
			if m.Path != "" {
				emittedMentionPaths[m.Path] = struct{}{}
			}
			inputs = append(inputs, &protocol.MentionUserInput{
				Name: name,
				Path: m.Path,
			})
		}
	}
	for _, mn := range mentions {
		pth := cleanPathPreservingURI(mn.Path)
		if pth != "" {
			if _, exists := emittedMentionPaths[pth]; exists {
				continue
			}
			emittedMentionPaths[pth] = struct{}{}
		}
		name := strings.TrimSpace(mn.Name)
		if name == "" && pth != "" {
			name = baseNamePreservingURI(pth)
		}
		if name == "" && pth == "" {
			continue
		}
		inputs = append(inputs, &protocol.MentionUserInput{
			Name: name,
			Path: pth,
		})
	}
	for _, sk := range skills {
		inputs = append(inputs, &protocol.SkillUserInput{
			Name: sk.Name,
			Path: sk.Path,
		})
	}
	return inputs
}

// orchestratorExecuteSteerDirective wraps a mid-execution user steer prompt with an immediate
// handback instruction on the wire so the running Executor stops working on the superseded plan
// and hands back via orc_enter_plan_mode, while keeping UI bubbles clean (opts.Prompt unchanged).
func orchestratorExecuteSteerDirective(sess Session, userPrompt string) string {
	orc := sess.Schedulers.Orchestrator
	if orc == nil || !orc.Enabled || !strings.EqualFold(strings.TrimSpace(orc.Phase), "execute") {
		return userPrompt
	}
	if sess.Schedulers.Swarm != nil && sess.Schedulers.Swarm.CoordinatorPassthrough {
		return userPrompt
	}
	return schedulerContextOpenTag + "\n" +
		"[plan review due] The user sent the message below while you were working. Every user message is handled by the planner, so do not answer or act on the message yourself. Do not call any other tool first; call orc_enter_plan_mode now with a concise status report as its reason (which plan steps are done, what verifications ran and showed, and what remains).\n" +
		schedulerContextCloseTag + "\n\n" + userPrompt
}

// InjectInternalSteer delivers a hidden scheduler directive (such as [plan review due] on
// 2-failure escalation or 30-step cadence) into a currently running turn without emitting a
// visible user chat bubble. The underlying RPC is dispatched asynchronously on schedWG so
// calling this from notification/step observers never blocks or deadlocks the provider reader.
func (s *Service) InjectInternalSteer(ctx context.Context, sessionID, text string) error {
	if !s.resourceTurnAllowed(sessionID, "") {
		return ErrResourcePaused
	}
	_ = ctx
	trimmed := strings.TrimSpace(text)
	if sessionID == "" || trimmed == "" {
		return nil
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok || sess.Status != "running" {
		return nil
	}
	expectedTurnID := s.activeTurn(sessionID)
	if expectedTurnID == "" {
		return nil
	}

	wireText := schedulerContextOpenTag + "\n" + trimmed + "\n" + schedulerContextCloseTag

	// 1. Live ProviderSession path: ONLY inject mid-turn internal steer into drivers that
	//    support non-destructive in-turn steering (Claude bidirectional stream-json). Never call
	//    SteerTurn on ACP sessions, because ACP SteerTurn sends session/cancel and kills the turn.
	s.providerMu.Lock()
	managed := s.providerSessions[sessionID]
	var (
		ps          ProviderSession
		model       string
		effort      string
		serviceTier string
	)
	if managed != nil {
		ps = managed.ps
		model = managed.model
		effort = managed.effort
		serviceTier = managed.serviceTier
	}
	s.providerMu.Unlock()
	if ps != nil && ps.Alive() {
		if !strings.EqualFold(strings.TrimSpace(ps.Driver()), DriverClaude) {
			return nil
		}
		runCtx := s.serviceRunCtx()
		runtimeMode := NormalizeRuntimeMode(sess.RuntimeMode)
		s.schedWG.Add(1)
		go func() {
			defer s.schedWG.Done()
			rpcCtx, cancel := context.WithTimeout(runCtx, turnRPCWaitTimeout)
			defer cancel()
			_, _, _ = ps.SteerTurn(rpcCtx, ProviderTurnRequest{
				SessionID:   sessionID,
				TurnIDHint:  expectedTurnID,
				Prompt:      wireText,
				Model:       model,
				Effort:      effort,
				ServiceTier: serviceTier,
				RuntimeMode: runtimeMode,
			})
		}()
		return nil
	}

	// 2. Shared Codex app-server path.
	if sess.EffectiveEngine() == EngineAntigravity {
		return nil
	}
	threadID := sess.ActiveNativeThreadID()
	proc, _, hasProc := s.currentProc()
	if threadID == "" || !hasProc || proc == nil {
		return nil
	}

	clientMsgID := newID("internal-steer")
	s.recordSteeredTurnItem(sessionID, steeredTurnMarker{
		turnID:   expectedTurnID,
		clientID: clientMsgID,
	})
	runCtx := s.serviceRunCtx()
	s.schedWG.Add(1)
	go func() {
		defer s.schedWG.Done()
		rpcCtx, cancel := context.WithTimeout(runCtx, turnRPCWaitTimeout)
		s.recordCodexWireRPC(sessionID, threadID, "turn/steer", sess.UserSelection.Model, sess.UserSelection.Effort, "turn/steer (internal)", wireText)
		resp, err := proc.Client.Turn.Steer(rpcCtx, protocol.TurnSteerParams{
			ThreadID:            threadID,
			ExpectedTurnID:      expectedTurnID,
			Input:               buildTurnInputs(wireText, nil, nil, nil),
			ClientUserMessageID: protocol.Ptr(clientMsgID),
		})
		cancel()
		if err != nil {
			s.removeSteeredTurnItem(sessionID, clientMsgID)
			return
		}
		if resp.TurnID != "" && resp.TurnID != expectedTurnID {
			s.updateSteeredTurnItemTurnID(sessionID, clientMsgID, resp.TurnID)
		}
	}()
	return nil
}

// SteerTurn injects a steering message into an active turn or automatically falls back to starting a new turn.
func (s *Service) SteerTurn(ctx context.Context, opts StartTurnOptions) (Session, string, error) {
	sess, turnID, _, err := s.SteerTurnDetailed(ctx, opts)
	return sess, turnID, err
}

// SteerTurnDetailed injects a steering message into an active turn (steered == true) or falls back to starting a new turn (steered == false).
func (s *Service) SteerTurnDetailed(ctx context.Context, opts StartTurnOptions) (Session, string, bool, error) {
	trimmedPrompt := strings.TrimSpace(opts.Prompt)
	cleanAttachments, cleanMedia := normalizeMediaAndAttachments(opts.Attachments, opts.Media)
	cleanSkills := normalizeSkillInputs(opts.Skills)
	cleanMentions := normalizeMentionInputs(opts.Mentions)
	if trimmedPrompt == "" && len(cleanMedia) == 0 && len(cleanSkills) == 0 && len(cleanMentions) == 0 {
		return Session{}, "", false, errors.New("prompt must not be empty")
	}

	sess, _, ok := s.store.FindSession(opts.SessionID)
	if !ok {
		return Session{}, "", false, ErrSessionNotFound
	}
	if sess.ResourcePaused() {
		return sess, "", false, ErrResourcePaused
	}
	if sess.Status == "running" {
		if _, proj, okProj := s.store.FindSession(opts.SessionID); okProj {
			cwd := s.resolveSessionCwd(sess, proj)
			opts.Skills = s.ResolveInlinePromptSkills(proj.ID, cwd, opts.Prompt, opts.Skills)
			cleanSkills = normalizeSkillInputs(opts.Skills)
		}
	}
	if psSess, psTurnID, psSteered, handled, psErr := s.steerLiveProviderSession(ctx, sess, opts); handled {
		if psErr != nil {
			return Session{}, "", false, psErr
		}
		if psSteered {
			s.resetSchedulerLoopCount(sess.ID)
			s.NotifyUserInterjection(sess.ID, opts.Prompt)
		}
		return psSess, psTurnID, psSteered, nil
	}
	if sess.EffectiveEngine() == EngineAntigravity {
		return s.steerAntigravityTurn(ctx, sess, opts)
	}

	threadID := sess.ActiveNativeThreadID()
	expectedTurnID := s.activeTurn(sess.ID)
	proc, _, hasProc := s.currentProc()
	if sess.Status != "running" || threadID == "" || expectedTurnID == "" || !hasProc || proc == nil {
		startedSess, startedTurn, err := s.StartTurnWithOptions(ctx, opts.SessionID, opts.Prompt, opts.toTurnOptions())
		return startedSess, startedTurn, false, err
	}

	cleanMedia = s.prepareSessionMediaForSend(sess.ID, cleanMedia)
	cleanAttachments = syncAttachmentsFromMedia(cleanMedia)
	wirePrompt := orchestratorExecuteSteerDirective(sess, opts.Prompt)
	if extra := strings.TrimSpace(opts.ExtraContext); extra != "" {
		if !strings.Contains(extra, "<kong_scheduler_context>") {
			extra = "<kong_scheduler_context>\n" + extra + "\n</kong_scheduler_context>"
		}
		wirePrompt = extra + "\n\n" + wirePrompt
	}
	inputs := buildTurnInputs(wirePrompt, cleanMedia, cleanSkills, cleanMentions)
	clientMsgID := newID("steer")

	// Pre-register the steer marker BEFORE calling Turn.Steer so item/started notifications
	// arriving before the RPC response returns are immediately deduplicated by clientID.
	s.recordSteeredTurnItem(sess.ID, steeredTurnMarker{
		turnID:      expectedTurnID,
		clientID:    clientMsgID,
		prompt:      opts.Prompt,
		attachments: cleanAttachments,
		media:       cleanMedia,
		skills:      cleanSkills,
		mentions:    cleanMentions,
	})

	rpcCtx, cancel := context.WithTimeout(ctx, turnRPCWaitTimeout)
	s.recordCodexWireRPC(sess.ID, threadID, "turn/steer", sess.UserSelection.Model, sess.UserSelection.Effort, "turn/steer", wirePrompt)
	resp, err := proc.Client.Turn.Steer(rpcCtx, protocol.TurnSteerParams{
		ThreadID:            threadID,
		ExpectedTurnID:      expectedTurnID,
		Input:               inputs,
		ClientUserMessageID: protocol.Ptr(clientMsgID),
	})
	cancel()
	if err != nil {
		s.removeSteeredTurnItem(sess.ID, clientMsgID)
		if ctx.Err() != nil {
			return Session{}, "", false, err
		}
		if shouldFallbackSteerToStart(err) {
			s.clearActiveTurnIfMatch(sess.ID, expectedTurnID)
			startedSess, startedTurn, startErr := s.StartTurnWithOptions(ctx, opts.SessionID, opts.Prompt, opts.toTurnOptions())
			return startedSess, startedTurn, false, startErr
		}
		return Session{}, "", false, err
	}

	turnID := resp.TurnID
	if turnID == "" {
		turnID = expectedTurnID
	}
	if turnID != expectedTurnID {
		s.updateSteeredTurnItemTurnID(sess.ID, clientMsgID, turnID)
	}

	// Flush all buffered deltas from the interrupted/prior segment before appending the steered user message.
	s.batcher.FlushTurn(sess.ID, expectedTurnID)
	if turnID != "" && turnID != expectedTurnID {
		s.batcher.FlushTurn(sess.ID, turnID)
	}

	steeredItem := TurnItem{
		ID:          clientMsgID,
		Kind:        "user",
		Phase:       "steer",
		Text:        opts.Prompt,
		Attachments: append([]string(nil), cleanAttachments...),
		Media:       append([]MediaInput(nil), cleanMedia...),
		Skills:      append([]SkillInput(nil), cleanSkills...),
		Mentions:    append([]MentionInput(nil), cleanMentions...),
		StartedAtMs: time.Now().UnixMilli(),
		Status:      "completed",
	}
	itemCopy := steeredItem
	s.emitEvent(SessionEvent{
		Type:      "item_completed",
		SessionID: sess.ID,
		ThreadID:  threadID,
		TurnID:    turnID,
		ItemID:    steeredItem.ID,
		Phase:     "steer",
		Text:      opts.Prompt,
		Status:    "user",
		Item:      &itemCopy,
	})
	// Emit scheduler interjection notice AFTER the user steer bubble so the
	// reminder card renders directly underneath the sent message.
	s.resetSchedulerLoopCount(sess.ID)
	s.NotifyUserInterjection(sess.ID, opts.Prompt)

	if latest, _, ok := s.store.FindSession(sess.ID); ok {
		sess = latest
	}
	sess.PendingCount = s.pendingCountForSession(sess.ID)
	return sess, turnID, true, nil
}

func shouldFallbackSteerToStart(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var rpcErr *protocol.RPCError
	if errors.As(err, &rpcErr) {
		msg := strings.ToLower(rpcErr.Message())
		if isInactiveTurnMessage(msg) {
			return true
		}
	}
	return isInactiveTurnMessage(strings.ToLower(err.Error()))
}

func isInactiveTurnMessage(msg string) bool {
	for _, needle := range []string{
		"inactive",
		"no active turn",
		"not running",
		"not in progress",
		"already completed",
		"already finished",
		"already ended",
		"turn finished",
		"turn completed",
		"expectedturnid",
		"expected turn",
		"turn mismatch",
		"turn not found",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

func (s *Service) beginProjectFileSearch(projectID string, cancel context.CancelFunc) (string, uint64) {
	seq := searchSeq.Add(1)
	s.searchMu.Lock()
	if prev := s.searchInFlight[projectID]; prev != nil && prev.cancel != nil {
		prev.cancel()
	}
	s.searchInFlight[projectID] = &inFlightFileSearch{seq: seq, cancel: cancel}
	s.searchMu.Unlock()
	return "search:" + projectID, seq
}

func (s *Service) endProjectFileSearch(projectID string, seq uint64) {
	s.searchMu.Lock()
	if cur := s.searchInFlight[projectID]; cur != nil && cur.seq == seq {
		delete(s.searchInFlight, projectID)
	}
	s.searchMu.Unlock()
}

// SearchFiles searches files in projectID via Codex fuzzy file search, with shallow empty-query fallback.
func (s *Service) SearchFiles(ctx context.Context, projectID, query string, limit int) ([]FuzzyFileHit, error) {
	proj, ok := s.store.FindProject(projectID)
	if !ok {
		return nil, ErrProjectNotFound
	}
	if limit <= 0 {
		limit = defaultFileSearchLimit
	} else if limit > maxFileSearchLimit {
		limit = maxFileSearchLimit
	}

	searchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	token, seq := s.beginProjectFileSearch(proj.ID, cancel)
	defer s.endProjectFileSearch(proj.ID, seq)

	proc, _, err := s.ensureProcess(searchCtx)
	if err != nil {
		if searchCtx.Err() != nil {
			return nil, searchCtx.Err()
		}
		return fuzzySearchWorkspaceFilesLocal(proj.RootPath, query, limit), nil
	}

	rpcCtx, rpcCancel := context.WithTimeout(searchCtx, fuzzySearchWaitTimeout)
	resp, err := proc.Client.FuzzyFileSearch.Search(rpcCtx, protocol.FuzzyFileSearchParams{
		Query:             query,
		Roots:             []string{proj.RootPath},
		CancellationToken: protocol.Ptr(token),
	})
	rpcCancel()
	if err != nil {
		if searchCtx.Err() != nil {
			return nil, searchCtx.Err()
		}
		return nil, err
	}

	hits := make([]FuzzyFileHit, 0, min(len(resp.Files), limit))
	for _, f := range resp.Files {
		if len(hits) >= limit {
			break
		}
		root := f.Root
		if root == "" {
			root = proj.RootPath
		}
		fileName := f.FileName
		if fileName == "" {
			fileName = filepath.Base(f.Path)
		}
		var indices []int
		if f.Indices != nil && len(*f.Indices) > 0 {
			indices = make([]int, len(*f.Indices))
			for i, idx := range *f.Indices {
				indices[i] = int(idx)
			}
		}
		hits = append(hits, FuzzyFileHit{
			Root:     root,
			Path:     f.Path,
			FileName: fileName,
			Score:    int32(f.Score),
			Indices:  indices,
		})
	}

	if len(hits) == 0 && strings.TrimSpace(query) == "" {
		hits = listShallowWorkspaceFiles(proj.RootPath, limit)
	}
	if hits == nil {
		return []FuzzyFileHit{}, nil
	}
	return hits, nil
}

func listShallowWorkspaceFiles(rootPath string, limit int) []FuzzyFileHit {
	if limit <= 0 || rootPath == "" {
		return []FuzzyFileHit{}
	}
	type dirFrame struct {
		rel   string
		depth int
	}
	queue := []dirFrame{{rel: "", depth: 0}}
	visitedDirs := 0
	hits := make([]FuzzyFileHit, 0, limit)

	for len(queue) > 0 && len(hits) < limit && visitedDirs < shallowWalkMaxVisited {
		frame := queue[0]
		queue = queue[1:]
		visitedDirs++

		fullDir := rootPath
		if frame.rel != "" {
			fullDir = filepath.Join(rootPath, frame.rel)
		}
		entries, err := os.ReadDir(fullDir)
		if err != nil {
			continue
		}
		sort.Slice(entries, func(i, j int) bool {
			return entries[i].Name() < entries[j].Name()
		})
		for _, entry := range entries {
			if len(hits) >= limit {
				break
			}
			name := entry.Name()
			if entry.IsDir() {
				switch name {
				case ".git", "node_modules", "build", "vendor":
					continue
				}
				if frame.depth < shallowWalkMaxDepth {
					relSub := name
					if frame.rel != "" {
						relSub = filepath.Join(frame.rel, name)
					}
					queue = append(queue, dirFrame{rel: relSub, depth: frame.depth + 1})
				}
				continue
			}
			relPath := name
			if frame.rel != "" {
				relPath = filepath.ToSlash(filepath.Join(frame.rel, name))
			}
			hits = append(hits, FuzzyFileHit{
				Root:     rootPath,
				Path:     relPath,
				FileName: name,
				Score:    0,
			})
		}
	}
	return hits
}

// ListSkills returns merged skills scoped to projectID across engines (legacy union view),
// backed by a per-project cache unless forceReload is true.
func (s *Service) ListSkills(ctx context.Context, projectID string, forceReload bool) ([]SkillMeta, error) {
	return s.ListSkillsForEngine(ctx, projectID, "", forceReload)
}

// ListSkillsForEngine returns skills actually available to `engine` in `projectID`
// (or the legacy cross-engine union when `engine == ""`), backed by a cache keyed by `(rootPath, engine)`.
func (s *Service) ListSkillsForEngine(ctx context.Context, projectID, engine string, forceReload bool) ([]SkillMeta, error) {
	proj, ok := s.store.FindProject(projectID)
	if !ok {
		return nil, ErrProjectNotFound
	}
	normEng := ""
	if strings.TrimSpace(engine) != "" {
		normEng = NormalizeEngine(engine)
	}
	cacheKey := filepath.Clean(proj.RootPath)
	if normEng != "" {
		cacheKey += "\x00" + normEng
	}
	if !forceReload {
		if cached, hit := s.skills.Get(cacheKey); hit {
			return cached, nil
		}
	}

	storeAndReturn := func(list []SkillMeta) ([]SkillMeta, error) {
		s.skills.Put(cacheKey, list)
		return list, nil
	}

	switch normEng {
	case EngineClaude:
		skills, err := s.ListClaudeSkills(ctx, proj.RootPath)
		if err != nil {
			return nil, err
		}
		return storeAndReturn(skills)
	case EngineAntigravity:
		return storeAndReturn(s.listLocalAndAntigravitySkills(proj.RootPath))
	case EnginePi:
		skills, err := s.ListUniversalSkills(ctx, proj.RootPath)
		if err != nil {
			return nil, err
		}
		return storeAndReturn(skills)
	default:
		if normEng != "" && isNonAntigravityACPEngine(normEng) {
			skills, err := s.ListUniversalSkills(ctx, proj.RootPath)
			if err != nil {
				return nil, err
			}
			return storeAndReturn(skills)
		}
	}

	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var fallback []SkillMeta
		if normEng == EngineCodex {
			fallback, _ = s.ListUniversalSkills(ctx, proj.RootPath)
			return storeAndReturn(fallback)
		}
		localSkills := s.listLocalAndAntigravitySkills(proj.RootPath)
		claudeSkills, _ := s.ListClaudeSkills(ctx, proj.RootPath)
		seenLocal := make(map[string]bool, len(localSkills))
		for _, lsk := range localSkills {
			seenLocal[strings.ToLower(lsk.Name)] = true
		}
		for _, csk := range claudeSkills {
			if !seenLocal[strings.ToLower(csk.Name)] {
				seenLocal[strings.ToLower(csk.Name)] = true
				localSkills = append(localSkills, csk)
			}
		}
		for _, esk := range s.ExtensionSkillsForProject(proj.ID, proj.RootPath) {
			if !seenLocal[strings.ToLower(esk.Name)] {
				seenLocal[strings.ToLower(esk.Name)] = true
				localSkills = append(localSkills, esk)
			}
		}
		return storeAndReturn(localSkills)
	}
	rpcCtx, cancel := context.WithTimeout(ctx, skillsListWaitTimeout)
	defer cancel()

	resp, err := proc.Client.Skills.List(rpcCtx, protocol.SkillsListParams{
		Cwds:                 []string{proj.RootPath},
		ForceReload:          &forceReload,
		PerCwdExtraUserRoots: s.CodexPerCwdExtraRoots(proj.RootPath),
	})
	if err != nil {
		return nil, err
	}

	var repoGeminiSkills []SkillMeta
	if normEng == "" {
		repoGeminiSkills = listSkillDirectory(filepath.Join(proj.RootPath, ".gemini", "skills"), "repo")
	}
	out := make([]SkillMeta, 0, len(repoGeminiSkills)+8)
	seenNames := make(map[string]bool)
	for _, entry := range resp.Data {
		for _, sk := range entry.Skills {
			shortDesc := ""
			brandColor := ""
			if sk.Interface != nil {
				shortDesc = derefString(sk.Interface.ShortDescription)
				brandColor = derefString(sk.Interface.BrandColor)
			}
			if shortDesc == "" {
				shortDesc = derefString(sk.ShortDescription)
			}
			seenNames[sk.Name] = true
			out = append(out, SkillMeta{
				Name:             sk.Name,
				Description:      sk.Description,
				ShortDescription: shortDesc,
				Path:             sk.Path,
				Scope:            string(sk.Scope),
				Enabled:          sk.Enabled,
				BrandColor:       brandColor,
			})
		}
	}
	for _, lsk := range repoGeminiSkills {
		if !seenNames[lsk.Name] {
			seenNames[lsk.Name] = true
			out = append(out, lsk)
		}
	}
	for _, usk := range s.ListUniversalAgentsSkills(proj.RootPath) {
		if !seenNames[usk.Name] {
			seenNames[usk.Name] = true
			out = append(out, usk)
		}
	}
	if normEng == "" {
		claudeSkills, _ := s.ListClaudeSkills(ctx, proj.RootPath)
		for _, csk := range claudeSkills {
			if !seenNames[csk.Name] {
				seenNames[csk.Name] = true
				out = append(out, csk)
			}
		}
	}
	for _, esk := range s.ExtensionSkillsForProject(proj.ID, proj.RootPath) {
		if !seenNames[esk.Name] {
			seenNames[esk.Name] = true
			out = append(out, esk)
			continue
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(esk.Scope)), "extension:") {
			for i := range out {
				if strings.EqualFold(out[i].Name, esk.Name) && !strings.HasPrefix(strings.ToLower(out[i].Scope), "extension:") {
					out[i].Scope = esk.Scope
				}
			}
		}
	}

	return storeAndReturn(out)
}

func (s *Service) invalidateSkillsCache() {
	s.skills.Clear()
}

// compactableProviderSession is implemented by ProviderSessions that support native
// manual context compaction (e.g. Pi RPC `{"type":"compact"}`).
type compactableProviderSession interface {
	Compact(ctx context.Context) error
}

// CompactSession triggers thread context compaction for sessionID.
func (s *Service) CompactSession(ctx context.Context, sessionID string) error {
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		return ErrSessionNotFound
	}
	effEngine := sess.EffectiveEngine()
	if effEngine == EngineAntigravity {
		return errors.New("Antigravity manages conversation context automatically")
	}
	if effEngine == EngineClaude {
		return s.compactClaudeSession(ctx, sess)
	}
	if effEngine == EnginePi {
		s.providerMu.Lock()
		managed := s.providerSessions[sessionID]
		s.providerMu.Unlock()
		if managed == nil || managed.ps == nil || !managed.ps.Alive() {
			return errors.New("Pi session is not active yet; send a message first")
		}
		cs, ok := managed.ps.(compactableProviderSession)
		if !ok {
			return ErrUnsupportedCapability
		}
		s.noteCompactionRequested(sess.ID)
		if err := cs.Compact(ctx); err != nil {
			s.clearPreCompactionTokens(sess.ID)
			return fmt.Errorf("compact pi session: %w", err)
		}
		s.emitEvent(SessionEvent{
			Type:      "compacted",
			SessionID: sess.ID,
			ThreadID:  managed.ps.NativeThreadID(),
			Status:    "completed",
		})
		return nil
	}
	if isNonAntigravityACPEngine(effEngine) {
		return errors.New("Manual compaction is not supported by this CLI runtime")
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, turnRPCWaitTimeout)
	defer cancel()

	threadID, _, _, err := s.ensureThreadForSession(rpcCtx, proc, sess, proj, sess.UserSelection.Model, sess.UserSelection.Effort, sess.RuntimeMode)
	if err != nil {
		return err
	}
	if sess.ActiveNativeThreadID() == "" && threadID != "" {
		if _, snap, err := s.store.UpdateSession(sess.ID, func(st *Session) {
			st.BindProviderThread(st.UserSelection.Driver, st.UserSelection.ProviderInstanceID, st.UserSelection.ServerID, threadID, 0)
		}); err == nil {
			s.notifyIndexChanged(snap)
		}
	}
	s.noteCompactionRequested(sess.ID)
	if _, err := proc.Client.Thread.CompactStart(rpcCtx, protocol.ThreadCompactStartParams{
		ThreadID: threadID,
	}); err != nil {
		s.clearPreCompactionTokens(sess.ID)
		return fmt.Errorf("compact session: %w", err)
	}
	s.emitEvent(SessionEvent{
		Type:      "compacted",
		SessionID: sess.ID,
		ThreadID:  threadID,
		Status:    "running",
	})
	return nil
}

func (s *Service) clearActiveTurnIfMatch(sessionID, turnID string) {
	if sessionID == "" || turnID == "" {
		return
	}
	s.runtimeMu.Lock()
	cleared := false
	if s.activeTurnBySession[sessionID] == turnID {
		delete(s.activeTurnBySession, sessionID)
		delete(s.turnStartedAt, turnKey{sessionID: sessionID, turnID: turnID})
		cleared = true
	}
	idle := cleared && len(s.activeTurnBySession) == 0 && len(s.startingTurnBySession) == 0
	s.runtimeMu.Unlock()
	if idle {
		s.maybeRecycleDeferredDaemonAsync()
	}
}

func userInputsMediaAndSkills(inputs []protocol.UserInput) ([]MediaInput, []string, []SkillInput) {
	var media []MediaInput
	var skills []SkillInput
	for _, raw := range inputs {
		switch in := raw.(type) {
		case *protocol.LocalImageUserInput:
			if in != nil && strings.TrimSpace(in.Path) != "" {
				m := MediaInput{
					Kind: MediaKindLocalImage,
					Path: filepath.Clean(strings.TrimSpace(in.Path)),
				}
				if in.Detail != nil {
					m.Detail = NormalizeImageDetail(string(*in.Detail))
				}
				media = append(media, m)
			}
		case *protocol.ImageUserInput:
			if in != nil {
				u := strings.TrimSpace(derefString(in.URL))
				fid := strings.TrimSpace(derefString(in.FileID))
				if u != "" || fid != "" {
					m := MediaInput{
						Kind:   MediaKindImage,
						URL:    u,
						FileID: fid,
					}
					if in.Detail != nil {
						m.Detail = NormalizeImageDetail(string(*in.Detail))
					}
					media = append(media, m)
				}
			}
		case *protocol.LocalAudioUserInput:
			if in != nil && strings.TrimSpace(in.Path) != "" {
				media = append(media, MediaInput{
					Kind: MediaKindLocalAudio,
					Path: filepath.Clean(strings.TrimSpace(in.Path)),
				})
			}
		case *protocol.AudioUserInput:
			if in != nil {
				u := strings.TrimSpace(derefString(in.URL))
				fid := strings.TrimSpace(derefString(in.FileID))
				if u != "" || fid != "" {
					media = append(media, MediaInput{
						Kind:   MediaKindAudio,
						URL:    u,
						FileID: fid,
					})
				}
			}
		case *protocol.MentionUserInput:
			if in != nil {
				pth := cleanPathPreservingURI(in.Path)
				name := strings.TrimSpace(in.Name)
				if !isSchemeURI(pth) && (pth != "" || name != "") {
					media = append(media, MediaInput{
						Kind: MediaKindFile,
						Path: pth,
						Name: name,
					})
				}
			}
		case *protocol.SkillUserInput:
			if in != nil && (in.Name != "" || in.Path != "") {
				skills = append(skills, SkillInput{Name: in.Name, Path: in.Path})
			}
		}
	}
	return media, syncAttachmentsFromMedia(media), skills
}

func extractUserInputMentions(inputs []protocol.UserInput) []MentionInput {
	var mentions []MentionInput
	for _, raw := range inputs {
		if in, ok := raw.(*protocol.MentionUserInput); ok && in != nil {
			pth := cleanPathPreservingURI(in.Path)
			name := strings.TrimSpace(in.Name)
			if name == "" && pth != "" {
				name = baseNamePreservingURI(pth)
			}
			if name != "" || pth != "" {
				mentions = append(mentions, MentionInput{Name: name, Path: pth})
			}
		}
	}
	return mentions
}

// Compile-time guard verifying *appserver.Process remains aligned with composer operations.
var _ = (*appserver.Process)(nil)

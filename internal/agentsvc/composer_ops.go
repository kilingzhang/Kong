//go:build !ios && !android

package agentsvc

import (
	"context"
	"fmt"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
	"hash/fnv"
	"image"
	"image/png"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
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
		ContextWindow:   o.ContextWindow,
		AlwaysThinking:  cloneOptionalBool(o.AlwaysThinking),
		Ultracode:       o.Ultracode,
		Attachments:     o.Attachments,
		Media:           o.Media,
		Skills:          o.Skills,
		Mentions:        o.Mentions,
		ScheduledTaskID: o.ScheduledTaskID,
		FreshContext:    o.FreshContext,
		SkipTranslation: o.SkipTranslation,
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

	// Live ProviderSession path: query declared capabilities instead of switching on engine names.
	s.providers.providerMu.Lock()
	managed := s.providers.providerSessions[sessionID]
	var (
		ps          ProviderSession
		model       string
		effort      string
		serviceTier string
		caps        ProviderCapabilities
	)
	if managed != nil {
		ps = managed.ps
		model = managed.model
		effort = managed.effort
		serviceTier = managed.serviceTier
		caps = managed.caps
	}
	s.providers.providerMu.Unlock()
	if ps != nil && ps.Alive() {
		if drv, ok := s.DriverForProfile(sess.UserSelection); ok && drv != nil {
			caps = CapabilitiesForDriver(drv)
		}
		if !caps.SupportsNonDestructiveSteer {
			return nil
		}
		runCtx := s.serviceRunCtx()
		runtimeMode := NormalizeRuntimeMode(sess.RuntimeMode)
		s.sched.schedWG.Add(1)
		go func() {
			defer s.sched.schedWG.Done()
			rpcCtx, cancel := context.WithTimeout(runCtx, turnRPCWaitTimeout)
			defer cancel()
			_, _, _ = ps.SteerTurn(rpcCtx, ProviderTurnRequest{
				SessionID:   sessionID,
				TurnIDHint:  expectedTurnID,
				Prompt:      wireText,
				RawPrompt:   wireText,
				Model:       model,
				Effort:      effort,
				ServiceTier: serviceTier,
				RuntimeMode: runtimeMode,
			})
		}()
		return nil
	}
	return nil
}

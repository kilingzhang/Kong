//go:build !ios && !android

package agentsvc

import (
	"context"
	"fmt"
	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
	"hash/fnv"
	"image"
	"image/png"
	"io"
	"kong/internal/agentproto"
	"mime"
	"net/http"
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
			if agentproto.IsAudioAttachmentExt(parsed.Path) {
				return true
			}
		} else if agentproto.IsAudioAttachmentExt(rawURL) {
			return true
		}
	}
	return false
}

func isRemoteVideoHint(rawURL, mimeType string) bool {
	lowerURL := strings.ToLower(strings.TrimSpace(rawURL))
	if strings.HasPrefix(lowerURL, "data:video/") {
		return true
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(mimeType)), "video/") {
		return true
	}
	if lowerURL != "" {
		if parsed, err := url.Parse(strings.TrimSpace(rawURL)); err == nil && parsed.Path != "" {
			if agentproto.IsVideoAttachmentExt(parsed.Path) {
				return true
			}
		} else if agentproto.IsVideoAttachmentExt(rawURL) {
			return true
		}
	}
	return false
}

func normalizeMediaKind(rawKind, path, rawURL, fileID, mimeType string) string {
	switch strings.ToLower(strings.TrimSpace(rawKind)) {
	case "localimage":
		if path != "" {
			return agentproto.MediaKindLocalImage
		}
	case agentproto.MediaKindImage:
		if rawURL != "" || fileID != "" {
			return agentproto.MediaKindImage
		}
	case "localaudio":
		if path != "" {
			return agentproto.MediaKindLocalAudio
		}
	case agentproto.MediaKindAudio:
		if rawURL != "" || fileID != "" {
			return agentproto.MediaKindAudio
		}
	case "localvideo":
		if path != "" {
			return agentproto.MediaKindLocalVideo
		}
	case agentproto.MediaKindVideo:
		if rawURL != "" || fileID != "" {
			return agentproto.MediaKindVideo
		}
	case agentproto.MediaKindFile:
		if path != "" {
			return agentproto.MediaKindFile
		}
	}
	if rawURL != "" || fileID != "" {
		if isRemoteAudioHint(rawURL, mimeType) {
			return agentproto.MediaKindAudio
		}
		if isRemoteVideoHint(rawURL, mimeType) {
			return agentproto.MediaKindVideo
		}
		return agentproto.MediaKindImage
	}
	if path != "" {
		switch {
		case agentproto.IsImageAttachmentExt(path):
			return agentproto.MediaKindLocalImage
		case agentproto.IsAudioAttachmentExt(path):
			return agentproto.MediaKindLocalAudio
		case agentproto.IsVideoAttachmentExt(path):
			return agentproto.MediaKindLocalVideo
		default:
			return agentproto.MediaKindFile
		}
	}
	return ""
}

func normalizeSingleMediaInput(raw agentproto.MediaInput) (agentproto.MediaInput, bool) {
	pth := cleanPathPreservingURI(raw.Path)
	rawURL := strings.TrimSpace(raw.URL)
	fileID := strings.TrimSpace(raw.FileID)
	name := strings.TrimSpace(raw.Name)
	mimeType := strings.TrimSpace(raw.MimeType)
	kind := normalizeMediaKind(raw.Kind, pth, rawURL, fileID, mimeType)
	if kind == "" {
		return agentproto.MediaInput{}, false
	}
	detail := ""
	if kind == agentproto.MediaKindLocalImage || kind == agentproto.MediaKindImage {
		detail = agentproto.NormalizeImageDetail(raw.Detail)
	}
	durMs := raw.DurationMs
	if durMs < 0 {
		durMs = 0
	}
	out := agentproto.MediaInput{
		Kind:       kind,
		Name:       name,
		Detail:     detail,
		DurationMs: durMs,
		MimeType:   mimeType,
	}
	if kind == agentproto.MediaKindImage || kind == agentproto.MediaKindAudio || kind == agentproto.MediaKindVideo {
		out.URL = rawURL
		out.FileID = fileID
	} else {
		out.Path = pth
	}
	return out, true
}

func mediaDedupKey(m agentproto.MediaInput) string {
	if m.Kind == agentproto.MediaKindImage || m.Kind == agentproto.MediaKindAudio || m.Kind == agentproto.MediaKindVideo {
		return m.Kind + "\x00u:" + m.URL + "\x00f:" + m.FileID
	}
	return m.Kind + "\x00p:" + m.Path
}

func syncAttachmentsFromMedia(media []agentproto.MediaInput) []string {
	if len(media) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(media))
	var out []string
	for _, m := range media {
		if m.Kind != agentproto.MediaKindLocalImage &&
			m.Kind != agentproto.MediaKindLocalAudio &&
			m.Kind != agentproto.MediaKindLocalVideo &&
			m.Kind != agentproto.MediaKindFile {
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

func normalizeMediaAndAttachments(attachments []string, media []agentproto.MediaInput) ([]string, []agentproto.MediaInput) {
	if len(attachments) == 0 && len(media) == 0 {
		return nil, nil
	}
	cleanMedia := make([]agentproto.MediaInput, 0, len(media)+len(attachments))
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
		m, ok := normalizeSingleMediaInput(agentproto.MediaInput{Path: cleaned})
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

func (s *Service) prepareSessionMediaForSend(sessionID string, media []agentproto.MediaInput) []agentproto.MediaInput {
	if len(media) == 0 {
		return nil
	}
	out := make([]agentproto.MediaInput, len(media))
	copy(out, media)
	baseDir := s.stateDir
	if baseDir == "" {
		baseDir = os.TempDir()
	}
	targetDir := filepath.Join(baseDir, "pasted-images", cleanSessionMediaKey(sessionID))
	for i := range out {
		m := &out[i]
		if m.Kind != agentproto.MediaKindLocalImage || m.Path == "" {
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

func FirstNonEmptyString(vals ...string) string {
	return firstNonEmptyString(vals...)
}

// FirstNonEmptyTrimmed returns the trimmed text of the first non-blank string in vals.
func FirstNonEmptyTrimmed(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// ReadBoundedFile reads path up to maxBytes; if the file exceeds maxBytes it returns tooLarge=true without reading more.
func ReadBoundedFile(path string, maxBytes int64) (data []byte, tooLarge bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()
	if maxBytes <= 0 {
		raw, err := io.ReadAll(f)
		return raw, false, err
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(raw)) > maxBytes {
		return nil, true, nil
	}
	return raw, false, nil
}

func normalizeMediaMime(raw string) string {
	mt := strings.ToLower(strings.TrimSpace(raw))
	if semi := strings.IndexByte(mt, ';'); semi >= 0 {
		mt = strings.TrimSpace(mt[:semi])
	}
	if mt == "image/jpg" {
		return "image/jpeg"
	}
	return mt
}

// InferMediaMime determines a normalized media MIME type from explicit hint, file extension, or leading bytes.
func InferMediaMime(data []byte, explicit, path string) string {
	if mt := normalizeMediaMime(explicit); mt != "" && mt != "application/octet-stream" {
		return mt
	}
	if mt := normalizeMediaMime(mediaMimeByExt(filepath.Ext(path))); mt != "" {
		return mt
	}
	if len(data) > 0 {
		mt := normalizeMediaMime(http.DetectContentType(data))
		if mt != "" && mt != "application/octet-stream" && !strings.HasPrefix(mt, "text/plain") {
			return mt
		}
	}
	return ""
}

func mediaMimeByExt(ext string) string {
	switch strings.ToLower(strings.TrimSpace(ext)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".heic":
		return "image/heic"
	case ".heif":
		return "image/heif"
	case ".bmp":
		return "image/bmp"
	case ".tif", ".tiff":
		return "image/tiff"
	case ".svg":
		return "image/svg+xml"
	case ".avif":
		return "image/avif"
	case ".ico":
		return "image/x-icon"
	case ".pdf":
		return "application/pdf"
	case ".mp3":
		return "audio/mpeg"
	case ".wav":
		return "audio/wav"
	case ".ogg":
		return "audio/ogg"
	case ".m4a":
		return "audio/mp4"
	case ".flac":
		return "audio/flac"
	case ".aac":
		return "audio/aac"
	case ".webm":
		return "video/webm"
	case "":
		return ""
	default:
		return mime.TypeByExtension(ext)
	}
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func TruncateUTF8Runes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return strings.TrimSpace(string(runes[:maxRunes-3])) + "..."
}

func normalizeSkillInputs(raw []agentproto.SkillInput) []agentproto.SkillInput {
	if len(raw) == 0 {
		return nil
	}
	out := make([]agentproto.SkillInput, 0, len(raw))
	for _, sk := range raw {
		name := strings.TrimSpace(sk.Name)
		pth := strings.TrimSpace(sk.Path)
		if name == "" && pth == "" {
			continue
		}
		if pth != "" {
			pth = filepath.Clean(pth)
		}
		out = append(out, agentproto.SkillInput{Name: name, Path: pth})
	}
	return out
}

func normalizeMentionInputs(raw []agentproto.MentionInput) []agentproto.MentionInput {
	if len(raw) == 0 {
		return nil
	}
	out := make([]agentproto.MentionInput, 0, len(raw))
	for _, m := range raw {
		name := strings.TrimSpace(m.Name)
		pth := cleanPathPreservingURI(m.Path)
		if name == "" && pth == "" {
			continue
		}
		if name == "" && pth != "" {
			name = baseNamePreservingURI(pth)
		}
		out = append(out, agentproto.MentionInput{Name: name, Path: pth})
	}
	return out
}

// orchestratorExecuteSteerDirective wraps a mid-execution user steer prompt with an immediate
// handback instruction on the wire so the running Executor stops working on the superseded plan
// and hands back via plan_enter, while keeping UI bubbles clean (opts.Prompt unchanged).
func orchestratorExecuteSteerDirective(sess agentproto.Session, userPrompt string) string {
	orc := sess.Schedulers.Orchestrator
	if orc == nil || !orc.Enabled || !strings.EqualFold(strings.TrimSpace(orc.Phase), "execute") {
		return userPrompt
	}
	if sess.Schedulers.Swarm != nil && sess.Schedulers.Swarm.CoordinatorPassthrough {
		return userPrompt
	}
	return schedulerContextOpenTag + "\n" +
		"[plan review due] The user sent the message below while you were working. Every user message is handled by the planner, so do not answer or act on the message yourself. Do not call any other tool first; call plan_enter now with a concise status report as its reason (which plan steps are done, what verifications ran and showed, and what remains).\n" +
		schedulerContextCloseTag + "\n\n" + userPrompt
}

// InjectInternalSteer delivers a hidden scheduler directive (such as [plan review due] on
// 2-failure escalation or 30-step cadence) into a currently running turn without emitting a
// visible user chat bubble. The underlying RPC is dispatched asynchronously on schedWG so
// calling this from notification/step observers never blocks or deadlocks the provider reader.
func (s *Service) InjectInternalSteer(_ context.Context, sessionID, text string) error {
	_, err := s.sendInternalSteer(sessionID, text)
	return err
}

// sendInternalSteer is InjectInternalSteer for a caller that waits until the
// note has arrived: sent is closed then. It is nil when nothing is sent.
func (s *Service) sendInternalSteer(sessionID, text string) (sent <-chan struct{}, err error) {
	if !s.resourceTurnAllowed(sessionID, "") {
		return nil, agentproto.ErrResourcePaused
	}
	trimmed := strings.TrimSpace(text)
	if sessionID == "" || trimmed == "" {
		return nil, nil
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok || sess.Status != "running" {
		return nil, nil
	}
	expectedTurnID := s.activeTurn(sessionID)
	if expectedTurnID == "" {
		return nil, nil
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
		caps        agentproto.ProviderCapabilities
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
			return nil, nil
		}
		runCtx := s.serviceRunCtx()
		runtimeMode := agentproto.NormalizeRuntimeMode(sess.RuntimeMode)
		done := make(chan struct{})
		s.sched.schedWG.Add(1)
		go func() {
			defer s.sched.schedWG.Done()
			defer close(done)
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
		return done, nil
	}
	return nil, nil
}

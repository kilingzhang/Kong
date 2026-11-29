package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongrpc"
	markdownui "kong/internal/ui/chat/markdown"
	mediaui "kong/internal/ui/chat/media"
	voiceui "kong/internal/ui/chat/voice"
	"kong/internal/ui/kit"
	shellui "kong/internal/ui/shell"
	"kong/locales"
)

func (a *app) media() *mediaui.Controller {
	if a != nil && a.subsystems.media == nil {
		a.subsystems.media = mediaui.New(&mediaHost{a: a})
	}
	if a == nil {
		return mediaui.New(nil)
	}
	return a.subsystems.media
}

type mediaHost struct {
	a *app
}

func (h *mediaHost) Tx(c *ui.Context) locales.Messages { return h.a.tx(c) }
func (h *mediaHost) MonoFontFamily() string            { return h.a.monoFontFamily() }

func (h *mediaHost) Viewport(c *ui.Context) kit.ViewportProfile {
	vp := h.a.viewport
	if vp.WindowW == 0 {
		vp = h.a.wsCtrl().UpdateViewportProfile(c)
	}
	return vp
}

func (h *mediaHost) IsDesktopPlatform() bool { return h.a.wsCtrl().IsDesktopPlatform() }
func (h *mediaHost) IsMainWindowLive() bool  { return h.a.win != nil && !h.a.win.IsDestroyed() }
func (h *mediaHost) IsSettingsWindowLive() bool {
	return h.a.winLifecycle.settingsWin != nil && !h.a.winLifecycle.settingsWin.IsDestroyed()
}
func (h *mediaHost) TouchControlSize(c *ui.Context, base float32) float32 {
	return h.a.wsCtrl().TouchControlSize(c, base)
}
func (h *mediaHost) UseTouchUI(c *ui.Context) bool     { return h.a.wsCtrl().UseTouchUI(c) }
func (h *mediaHost) MotionDisabled(c *ui.Context) bool { return h.a.agentMotionDisabled(c) }
func (h *mediaHost) MotionMode() kit.MotionMode        { return kit.MotionMode(h.a.motion) }
func (h *mediaHost) GestureSheetAnim(c *ui.Context) ui.Animation {
	return h.a.wsCtrl().GestureSheetAnim(c)
}
func (h *mediaHost) TouchHapticSelection(c *ui.Context) { h.a.wsCtrl().TouchHapticSelection(c) }
func (h *mediaHost) TouchHapticLight(c *ui.Context)     { h.a.wsCtrl().TouchHapticLight(c) }
func (h *mediaHost) IsRuntimeReady() bool               { return h.a.winLifecycle.runtimeReady }
func (h *mediaHost) InvalidateAllWindows()              { h.a.invalidateAllWindows() }

func (h *mediaHost) ReadEditorSourceBytes(serverID string, m agentproto.MediaInput) ([]byte, string, error) {
	return h.a.readImageEditorSourceBytes(serverID, m)
}

func (a *app) voiceHostOwnerKey(blockID string) string {
	owner := blockID
	if a != nil {
		if blk := a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
			owner = blk.SessionID
		}
	}
	return kit.SanitizeOwnerKey(owner)
}

func (h *mediaHost) BlockWorkspaceServerID(blockID string) string {
	return h.a.blockWorkspaceServerIDByID(blockID)
}

func (h *mediaHost) VoiceOwnerKey(blockID string) string {
	return h.a.voiceHostOwnerKey(blockID)
}

func (h *mediaHost) SavePastedBytes(ownerKey, prefix, ext string, data []byte) (string, error) {
	return h.a.agentSavePastedBytes(ownerKey, prefix, ext, data)
}

func (h *mediaHost) ReplaceComposerImage(target mediaui.EditTarget, savedPath string, pngBytes []byte, previewBmp *ui.Bitmap, outW, outH int) {
	h.a.agentReplaceMediaImage(target, savedPath, pngBytes, previewBmp, outW, outH)
}

func (h *mediaHost) LookupFeedbackAttachment(attID string) (string, []byte, bool, bool, bool) {
	_, att := h.a.shell().FindFeedbackAttachmentByID(attID)
	inSettings := h.a.shell().Feedback.OpenInSettings
	if att == nil {
		return "", nil, false, inSettings, false
	}
	if !att.IsImage {
		return att.Name, nil, false, inSettings, true
	}
	data, err := shellui.ReadFeedbackAttachmentBytes(att)
	if err != nil || len(data) == 0 {
		return att.Name, nil, true, inSettings, false
	}
	return att.Name, data, true, inSettings, true
}

func (h *mediaHost) ReplaceFeedbackAttachment(attID string, pngBytes []byte, previewBmp *ui.Bitmap) bool {
	return h.a.shell().ReplaceFeedbackAttachmentImage(attID, pngBytes, previewBmp)
}

func (h *mediaHost) StopAudioPlayback()          { h.a.voice().StopAudioPlayback() }
func (h *mediaHost) PauseInlineMarkdownVideo()   { h.a.markdown().PauseInlineVideo() }
func (h *mediaHost) PauseExplorerVideoPreviews() { h.a.explorer().PauseAllVideoPreviews() }
func (h *mediaHost) SyncInlineVideoState(muted, loop bool) {
	h.a.markdown().InlineVideo.Muted = muted
	h.a.markdown().InlineVideo.Loop = loop
}
func (h *mediaHost) OpenFilePreviewInSplit(blockID, baseDir, path string) {
	h.a.explorer().OpenFilePreviewFromBlock(blockID, baseDir, kit.FilePreviewTarget{Path: path})
}

func (a *app) readImageEditorSourceBytes(serverID string, m agentproto.MediaInput) ([]byte, string, error) {
	src := agentMediaItemSource(m)
	if src == "" {
		return nil, "", errors.New("empty image source")
	}
	if len(src) >= 11 && strings.EqualFold(src[:11], "data:image/") {
		_, ext, isImg, _, data, ok := kit.DecodeDataURI(src)
		if !ok || !isImg || len(data) == 0 {
			return nil, "", errors.New("invalid image data uri")
		}
		return data, ext, nil
	}
	if m.Path != "" {
		sid := normalizeServerID(serverID)
		if a.gwMgr().UsesGatewayFS(sid) && a.gwMgr().HasControlBackendFor(sid) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			data, _, truncated, err := a.gwMgr().ReadNodeFileBytes(ctx, sid, m.Path, kit.FilePreviewMaxImageSize)
			cancel()
			if err == nil && !truncated && len(data) > 0 {
				return data, filepath.Ext(m.Path), nil
			}
		}
		data, err := os.ReadFile(m.Path)
		if err != nil {
			return nil, "", err
		}
		return data, filepath.Ext(m.Path), nil
	}
	return nil, "", errors.New("unsupported image source")
}

func (a *app) agentReplaceMediaImage(
	target mediaui.EditTarget,
	savedPath string,
	pngBytes []byte,
	previewBmp *ui.Bitmap,
	outW, outH int,
) {
	if a == nil || target.BlockID == "" || savedPath == "" {
		return
	}
	pv := a.agent.panes[target.BlockID]
	if pv == nil {
		return
	}
	pv.media, pv.attachments = agentNormalizeMediaAndAttachments(pv.media, pv.attachments)

	idx := target.MediaIdx
	if idx < 0 || idx >= len(pv.media) || agentMediaItemSource(pv.media[idx]) != agentMediaItemSource(target.Media) {
		idx = -1
		wantSrc := agentMediaItemSource(target.Media)
		for i, item := range pv.media {
			if agentMediaItemSource(item) == wantSrc {
				idx = i
				break
			}
		}
	}
	if idx < 0 {
		return
	}

	prev := pv.media[idx]
	displayName := strings.TrimSpace(prev.Name)
	if displayName == "" && prev.Path != "" {
		displayName = filepath.Base(prev.Path)
	}
	if displayName == "" {
		displayName = filepath.Base(savedPath)
	}
	if a.agent.mediaModals.imageEditorOriginals == nil {
		a.agent.mediaModals.imageEditorOriginals = make(map[string]agentproto.MediaInput)
	}
	orig := prev
	if prev.Path != "" {
		if rootOrig, ok := a.agent.mediaModals.imageEditorOriginals[prev.Path]; ok {
			orig = rootOrig
		}
	}
	a.agent.mediaModals.imageEditorOriginals[savedPath] = orig

	pv.media[idx] = agentproto.MediaInput{
		Kind:     agentproto.MediaKindLocalImage,
		Path:     savedPath,
		Name:     displayName,
		MimeType: "image/png",
		Detail:   prev.Detail,
	}

	nextAtts := make([]string, 0, len(pv.attachments)+1)
	seen := make(map[string]struct{}, len(pv.attachments)+1)
	for _, pth := range pv.attachments {
		if prev.Path != "" && pth == prev.Path {
			continue
		}
		if _, dup := seen[pth]; !dup {
			seen[pth] = struct{}{}
			nextAtts = append(nextAtts, pth)
		}
	}
	if _, dup := seen[savedPath]; !dup {
		nextAtts = append(nextAtts, savedPath)
	}
	pv.attachments = nextAtts

	if previewBmp != nil {
		now := time.Now()
		entry := &agentThumbEntry{
			Loaded:      true,
			OK:          true,
			Src:         previewBmp,
			W:           outW,
			H:           outH,
			Size:        int64(len(pngBytes)),
			ContentHash: sha256.Sum256(pngBytes),
			HasHash:     true,
			CheckedAt:   now,
			LastUsedAt:  now,
		}
		sid := normalizeServerID(target.ServerID)
		cacheKey := qualifyServerEntityID(sid, savedPath)
		a.toolCards().SeedThumb([]string{cacheKey, savedPath}, entry)
	}

	a.syncAgentAttachments()
	a.invalidateAllWindows()
}

// openImagePreviewFromThumb opens the workspace lightbox immediately with the
// cached image and, if thumb is a downscaled remote preview, progressively
// upgrades to the full-resolution original in the background.
func (a *app) openImagePreviewFromThumb(label string, thumb *agentThumbEntry, editTarget *mediaui.EditTarget) {
	if thumb == nil || !thumb.OK || thumb.Src == nil {
		return
	}
	w, h := thumb.W, thumb.H
	if thumb.OrigW > 0 && thumb.OrigH > 0 {
		w, h = thumb.OrigW, thumb.OrigH
	}
	if w <= 0 || h <= 0 {
		iw, ih := ui.ImageSize(thumb.Src)
		w, h = int(iw+0.5), int(ih+0.5)
	}
	ctr := a.media()
	ctr.OpenImagePreview(mediaui.ImagePreviewOpenOpts{
		Label:      label,
		Src:        thumb.Src,
		Width:      w,
		Height:     h,
		Size:       thumb.Size,
		GIFData:    thumb.GIFData,
		EditTarget: editTarget,
	})
	if !thumb.IsPreview || !a.winLifecycle.runtimeReady || thumb.RemoteSID == "" || thumb.RemotePath == "" {
		return
	}
	if !a.gwMgr().HasControlBackendFor(thumb.RemoteSID) {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	previewSrc := thumb.Src
	ctr.ImagePreview.CancelFullRes = cancel
	ctr.ImagePreview.UpgradingFullRes = true
	sid, remotePath := thumb.RemoteSID, thumb.RemotePath
	go func() {
		res, err := a.toolCards().ReadNodeImagePreviewBytes(sid, remotePath, kit.FilePreviewMaxImageSize, false)
		if err != nil || ctx.Err() != nil || len(res.Data) == 0 || res.Truncated {
			mygo.RunOnMain(func() {
				if ctr.ImagePreview.Src == previewSrc {
					ctr.ImagePreview.UpgradingFullRes = false
					a.invalidateAllWindows()
				}
			})
			return
		}
		fullSrc, decErr := decodeMarkdownImageBytes(filepath.Ext(remotePath), res.Data)
		if decErr != nil || fullSrc == nil || ctx.Err() != nil {
			mygo.RunOnMain(func() {
				if ctr.ImagePreview.Src == previewSrc {
					ctr.ImagePreview.UpgradingFullRes = false
					a.invalidateAllWindows()
				}
			})
			return
		}
		fw, fh := ui.ImageSize(fullSrc)
		fullGIF := kit.ImagePreviewGIFData(res.Data)
		mygo.RunOnMain(func() {
			if ctx.Err() != nil {
				return
			}
			if thumb.RemoteSID == sid && thumb.RemotePath == remotePath {
				thumb.Src = fullSrc
				thumb.IsPreview = false
				thumb.W = int(fw + 0.5)
				thumb.H = int(fh + 0.5)
				thumb.OrigW = thumb.W
				thumb.OrigH = thumb.H
				thumb.Size = res.TotalSize
				thumb.GIFData = fullGIF
			}
			if ctr.ImagePreview.Open && ctr.ImagePreview.Src == previewSrc {
				ctr.ImagePreview.Src = fullSrc
				ctr.ImagePreview.Width = int(fw + 0.5)
				ctr.ImagePreview.Height = int(fh + 0.5)
				if res.TotalSize > 0 {
					ctr.ImagePreview.Size = res.TotalSize
				}
				ctr.ImagePreview.UpgradingFullRes = false
				if len(fullGIF) > 0 && ctr.ImagePreview.GIFPlayer == nil {
					ctr.LoadImagePreviewGIF(fullGIF)
				}
				a.invalidateAllWindows()
			}
		})
	}()
}

// agentPreviewMedia opens the preview that fits an attachment.
func (a *app) agentPreviewMedia(blockID, projectRoot string, m agentproto.MediaInput, label string) {
	a.agentPreviewMediaAt(a.agentMessageLocation(blockID, projectRoot), m, label)
}

func (a *app) agentPreviewMediaAt(location agentUserMessageLocation, m agentproto.MediaInput, label string) {
	switch m.Kind {
	case agentproto.MediaKindLocalImage, agentproto.MediaKindImage:
		if thumb := a.toolCards().LoadImageThumbForServer(location.serverID, agentMediaItemSource(m)); thumb != nil && thumb.OK && thumb.Src != nil {
			a.media().OpenImagePreview(mediaui.ImagePreviewOpenOpts{
				Label:   label,
				Src:     thumb.Src,
				Width:   thumb.W,
				Height:  thumb.H,
				Size:    thumb.Size,
				GIFData: thumb.GIFData,
			})
			return
		}
	case agentproto.MediaKindLocalAudio, agentproto.MediaKindAudio:
		if m.Path == "" && !agentMediaIsHTTPURL(m.URL) {
			if src := agentMediaItemSource(m); strings.HasPrefix(strings.ToLower(src), "data:audio/") {
				a.voice().ToggleAudioPlayback(src)
				return
			}
		}
	}
	a.agentOpenMediaSource(location, m)
}

func (a *app) agentPreviewComposerMedia(blockID, projectRoot string, mediaIdx int, m agentproto.MediaInput, label string) {
	location := a.agentMessageLocation(blockID, projectRoot)
	switch m.Kind {
	case agentproto.MediaKindLocalImage, agentproto.MediaKindImage:
		if thumb := a.toolCards().LoadImageThumbForServer(location.serverID, agentMediaItemSource(m)); thumb != nil && thumb.OK && thumb.Src != nil {
			target := &mediaui.EditTarget{
				BlockID:  blockID,
				MediaIdx: mediaIdx,
				ServerID: location.serverID,
				Media:    m,
			}
			a.media().OpenImagePreview(mediaui.ImagePreviewOpenOpts{
				Label:      label,
				Src:        thumb.Src,
				Width:      thumb.W,
				Height:     thumb.H,
				Size:       thumb.Size,
				GIFData:    thumb.GIFData,
				EditTarget: target,
			})
			return
		}
	}
	a.agentPreviewMediaAt(location, m, label)
}

func resolveMarkdownImageCandidatesForFS(rawURL, baseDir string, remoteFS bool) []string {
	return markdownui.ResolveMediaCandidates(rawURL, baseDir, remoteFS, kit.IsImageFileExt)
}

func decodeMarkdownImageBytes(ext string, data []byte) (ui.ImageSource, error) {
	if strings.EqualFold(ext, ".svg") {
		return ui.ParseSVG(data)
	}
	return ui.DecodeBitmap(data)
}

func (a *app) newMarkdownImageLoader(serverID string, localClient *kongrpc.Client, baseDir string, remoteFS bool) func(string) (ui.ImageSource, error) {
	sid := normalizeServerID(serverID)
	return func(rawURL string) (ui.ImageSource, error) {
		trimmed := strings.TrimSpace(rawURL)
		if trimmed == "" {
			return nil, os.ErrNotExist
		}
		if len(trimmed) >= 11 && strings.EqualFold(trimmed[:11], "data:image/") {
			_, ext, isImg, _, data, ok := kit.DecodeDataURI(trimmed)
			if !ok || !isImg || len(data) == 0 || int64(len(data)) > kit.FilePreviewMaxImageSize {
				return nil, os.ErrNotExist
			}
			return decodeMarkdownImageBytes(ext, data)
		}
		candidates := resolveMarkdownImageCandidatesForFS(trimmed, baseDir, remoteFS)
		if len(candidates) == 0 {
			return nil, os.ErrNotExist
		}
		if remoteFS {
			if !a.gwMgr().HasControlBackendFor(sid) {
				return nil, os.ErrNotExist
			}
			for _, pth := range candidates {
				data, totalSize, truncated, _, err := a.toolCards().ReadNodeImageBytes(sid, pth, kit.FilePreviewMaxImageSize)
				if err == nil && !truncated && totalSize <= kit.FilePreviewMaxImageSize && len(data) > 0 {
					return decodeMarkdownImageBytes(filepath.Ext(pth), data)
				}
			}
			return nil, os.ErrNotExist
		}
		for _, pth := range candidates {
			info, err := os.Stat(pth)
			if err != nil || info.IsDir() || info.Size() > kit.FilePreviewMaxImageSize {
				continue
			}
			data, err := os.ReadFile(pth)
			if err != nil {
				continue
			}
			return decodeMarkdownImageBytes(filepath.Ext(pth), data)
		}
		return nil, os.ErrNotExist
	}
}

func (a *app) voice() *voiceui.Controller {
	if a != nil && a.subsystems.voice == nil {
		a.subsystems.voice = voiceui.New(&voiceHost{a: a})
	}
	if a == nil {
		return voiceui.New(nil)
	}
	return a.subsystems.voice
}

type voiceHost struct {
	a *app
}

func (h *voiceHost) RuntimeReady() bool      { return h.a != nil && h.a.winLifecycle.runtimeReady }
func (h *voiceHost) RunOnMain(fn func())     { h.a.agentRunOnMain(fn) }
func (h *voiceHost) InvalidateAllWindows()   { h.a.invalidateAllWindows() }
func (h *voiceHost) StateDir() string        { return h.a.agentStateDir() }
func (h *voiceHost) Window() *mygo.Window    { return h.a.win }
func (h *voiceHost) IsDesktopPlatform() bool { return h.a.wsCtrl().IsDesktopPlatform() }
func (h *voiceHost) GlassMaterial() bool     { return h.a.material == 0 }
func (h *voiceHost) BottomInset() float32    { return h.a.viewport.HWBottom }
func (h *voiceHost) PreferBuiltInMic() bool  { return h.a.prefs.Interface.VoicePreferBuiltInMic }
func (h *voiceHost) UseTouchUI(c *ui.Context) bool {
	return h.a.wsCtrl().UseTouchUI(c)
}
func (h *voiceHost) MotionDisabled(c *ui.Context) bool {
	return h.a.agentMotionDisabled(c)
}
func (h *voiceHost) Tx(c *ui.Context) locales.Messages { return h.a.tx(c) }
func (h *voiceHost) Msg() locales.Messages             { return h.a.msg() }
func (h *voiceHost) AgentTones(t *ui.Theme, p kit.Palette) kit.AgentTones {
	return kit.AgentTones(h.a.agentChatTones(t, p))
}
func (h *voiceHost) TouchHapticSelection(c *ui.Context) { h.a.wsCtrl().TouchHapticSelection(c) }
func (h *voiceHost) TouchHapticLight(c *ui.Context)     { h.a.wsCtrl().TouchHapticLight(c) }
func (h *voiceHost) TouchHapticMedium(c *ui.Context)    { h.a.wsCtrl().TouchHapticMedium(c) }
func (h *voiceHost) PauseAllVideoPreviews()             { h.a.explorer().PauseAllVideoPreviews() }
func (h *voiceHost) UsesGatewayFS(serverID string) bool { return h.a.gwMgr().UsesGatewayFS(serverID) }
func (h *voiceHost) CanOpenInLocalHostShell(serverID string) bool {
	return h.a.gwMgr().CanOpenInLocalHostShell(serverID)
}
func (h *voiceHost) HasControlBackendFor(serverID string) bool {
	return h.a.gwMgr().HasControlBackendFor(serverID)
}
func (h *voiceHost) CallServerNode(ctx context.Context, serverID, method string, in, out any) (uint64, error) {
	return h.a.gwMgr().CallServerNode(ctx, serverID, method, in, out)
}
func (h *voiceHost) FetchNodeMediaToCache(ctx context.Context, serverID, remotePath string, size int64, modTime time.Time, maxBytes int64, fallbackExt string) (string, error) {
	return h.a.gwMgr().FetchNodeMediaToCache(ctx, serverID, remotePath, size, modTime, maxBytes, fallbackExt)
}
func (h *voiceHost) VoiceOwnerKey(blockID string) string {
	return h.a.voiceHostOwnerKey(blockID)
}
func (h *voiceHost) VoiceDraftOwnerKey(blockID string) string {
	if h.a == nil || blockID == "" {
		return ""
	}
	if blk := h.a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
		return blockID + ":" + blk.SessionID
	}
	return blockID + ":draft"
}
func (h *voiceHost) VoiceDraftSnapshot(blockID string) voiceui.DraftSnapshot {
	pv := h.a.agent.ensurePaneView(blockID)
	nRunes := utf8.RuneCountInString(pv.draft)
	selStart, selEnd := nRunes, nRunes
	if pv.triggerUI.composerSelTracked {
		selStart = max(0, min(pv.triggerUI.composerSelStart, nRunes))
		selEnd = max(selStart, min(pv.triggerUI.composerSelEnd, nRunes))
	}
	return voiceui.DraftSnapshot{
		BlockID:  blockID,
		OwnerKey: h.VoiceDraftOwnerKey(blockID),
		Text:     pv.draft,
		SelStart: selStart,
		SelEnd:   selEnd,
	}
}
func (h *voiceHost) CollectContextualTerms(blockID string) []string {
	if h.a == nil || blockID == "" {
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
	if blk := h.a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil {
		if proj, ok := h.a.agentPaneProject(blk); ok {
			add(proj.Name)
			if proj.RootPath != "" {
				add(filepath.Base(proj.RootPath))
			}
			if branch, isRepo := h.a.agentGitBranchForProject(proj); isRepo {
				add(branch)
			}
		}
		if blk.SessionID != "" {
			if sess, ok := h.a.agentFindSession(blk.SessionID); ok {
				extractCodeTokens(sess.Title)
			}
		}
	}
	if pv := h.a.agent.panes[blockID]; pv != nil {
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
func (h *voiceHost) ApplyTranscribedDraft(commit voiceui.DraftCommit) {
	pv := h.a.agent.ensurePaneView(commit.BlockID)
	pv.draft = commit.Result.Text
	pv.triggerUI.pendingTextReplace = &agentPendingReplace{
		Start:    commit.Result.StartRune,
		End:      commit.Result.EndRune,
		Text:     commit.Result.Insertion,
		HasPre:   true,
		PreText:  commit.PreText,
		PostText: commit.Result.Text,
	}
	pv.triggerUI.composerSelStart = commit.Result.CursorRune
	pv.triggerUI.composerSelEnd = commit.Result.CursorRune
	pv.triggerUI.composerSelTracked = true
}
func (h *voiceHost) AttachRecordedAudio(blockID, path string, durMs int64) {
	h.a.agentAttachMedia(blockID, agentproto.MediaInput{
		Kind:       agentproto.MediaKindLocalAudio,
		Path:       path,
		Name:       filepath.Base(path),
		DurationMs: durMs,
		MimeType:   "audio/wav",
	})
}
func (h *voiceHost) ClearMicDenied(blockID string) {
	if blockID == "" {
		for _, pv := range h.a.agent.panes {
			if pv != nil {
				pv.triggerUI.micDenied = false
				pv.triggerUI.micDeniedMsg = ""
			}
		}
		return
	}
	pv := h.a.agent.ensurePaneView(blockID)
	pv.triggerUI.micDenied = false
	pv.triggerUI.micDeniedMsg = ""
}
func (h *voiceHost) SetMicDenied(blockID string, denied bool, errMsg string) {
	pv := h.a.agent.ensurePaneView(blockID)
	if denied {
		pv.triggerUI.micDenied = true
	}
	pv.triggerUI.micDeniedMsg = errMsg
}
func (h *voiceHost) VoiceThreadTitle(tx locales.Messages, blockID string) string {
	if h.a == nil || blockID == "" {
		return tx.MobileVoiceReturnToThread()
	}
	if blk := h.a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
		if sess, ok := h.a.agentFindSession(blk.SessionID); ok {
			if title := strings.TrimSpace(sess.Title); title != "" {
				return title
			}
		}
	}
	return tx.MobileVoiceReturnToThread()
}
func (h *voiceHost) IsComposerBlockVisibleOnScreen(voiceBlockID string) bool {
	if h.a == nil || voiceBlockID == "" {
		return false
	}
	if h.a.settings.Window.InWindowOpen || h.a.usage.Open || h.a.shell().Onboarding.Open || h.a.shell().Screensaver.Open || h.a.agent.paletteNav.PaletteOpen {
		return false
	}
	win := h.a.wsCtrl().EnsureLayout().ActiveWindow()
	if win == nil || win.FocusedBlockID != voiceBlockID {
		return false
	}
	if h.a.wsCtrl().UsesPhoneSessionRoot() {
		return !h.a.wsCtrl().NavA.PhoneOnSessionList && !h.a.wsCtrl().CanPopCompactPane()
	}
	if h.a.wsCtrl().NavA.CompactWorkspace {
		return !h.a.wsCtrl().NavA.CompactSidebarOpen && !h.a.wsCtrl().CanPopCompactPane()
	}
	return true
}
func (h *voiceHost) NavigateToVoiceBlock(voiceBlockID string) {
	if h.a == nil || voiceBlockID == "" {
		return
	}
	h.a.settings.Window.InWindowOpen = false
	h.a.usage.Open = false
	h.a.agent.paletteNav.PaletteOpen = false
	h.a.wsCtrl().NavA.CompactSidebarOpen = false
	h.a.wsCtrl().EnterPhoneThreadView()
	if h.a.wsCtrl().CanPopCompactPane() {
		h.a.wsCtrl().PopToPrimaryPane()
	}
	if w := h.a.wsCtrl().EnsureLayout().ActiveWindow(); w != nil {
		w.FocusedBlockID = voiceBlockID
	}
	h.a.voice().Dictation.FloatingExpanded = false
	h.a.markVisibleActiveSessionRead()
	h.a.invalidateAllWindows()
}

var _ voiceui.Host = (*voiceHost)(nil)

// builtInSpeakSelectionAction registers the on-device "Speak" / "Stop" action
// into Kong's floating text-selection toolbar without clearing the selection.
func builtInSpeakSelectionAction(a *app, tx locales.Messages, _ *UIBlock, _ *agentPaneView, sel chatSelectionContext) *chatSelectionAction {
	if a == nil || !voiceui.HasSpeakableText(sel.Text) {
		return nil
	}
	if a.voice().IsSpeakingText(sel.Text) {
		lbl := tx.ChatSelectionStopSpeaking()
		return &chatSelectionAction{
			ID:      "speak",
			Label:   lbl,
			Tooltip: tx.ChatSelectionStopSpeakingTip(),
			Icon:    &kit.SpeakerMutedIcon,
			Accent:  true,
			Order:   25,
			OnInvoke: func(c *ui.Context, _ *UIBlock, _ *agentPaneView, _ chatSelectionContext) {
				a.voice().StopSpeech(c)
			},
		}
	}
	lbl := tx.ChatSelectionSpeak()
	return &chatSelectionAction{
		ID:      "speak",
		Label:   lbl,
		Tooltip: lbl,
		Icon:    &kit.SpeakerLoudIcon,
		Accent:  false,
		Order:   25,
		OnInvoke: func(c *ui.Context, _ *UIBlock, _ *agentPaneView, selCtx chatSelectionContext) {
			a.voice().ToggleSpeakText(c, selCtx.Text, "")
		},
	}
}

func (a *app) fakeAgentSessionIDs() []string {
	if a == nil {
		return nil
	}
	var ids []string
	for _, s := range a.agent.index.Sessions {
		if s.IsSubagent() {
			continue
		}
		if sid, _ := splitServerEntityID(s.ID); sid != localServerID {
			continue
		}
		if s.EffectiveEngine() == agentproto.EngineFake {
			ids = append(ids, s.ID)
		}
	}
	return ids
}

func (a *app) clearFakeEngineComposerOverrides() {
	if a == nil {
		return
	}
	for pid, sel := range a.prefs.Composer.Projects {
		if agentproto.NormalizeEngine(sel.Engine) == agentproto.EngineFake {
			a.gwMgr().SetComposerSelectionForProjectFull(pid, prefs.ComposerProjectSelection{})
		}
	}
	if a.layout == nil {
		return
	}
	for _, blk := range a.layout.Blocks {
		if blk == nil || blk.Kind != blockKindAgentChat {
			continue
		}
		pv := a.agent.ensurePaneView(blk.ID)
		if agentproto.NormalizeEngine(pv.pickerUI.engineOverride) != agentproto.EngineFake {
			continue
		}
		if blk.SessionID != "" {
			if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.EffectiveEngine() == agentproto.EngineFake {
				continue
			}
		}
		pv.pickerUI.engineOverride = ""
		pv.pickerUI.modelOverride = ""
		pv.pickerUI.effortOverride = ""
		pv.composerSelApplied = paneComposerProjectSelection(pv)
	}
}

func (a *app) resetFakeAgentSessions() {
	ids := a.fakeAgentSessionIDs()
	if len(ids) > 0 {
		a.agentDeleteSessions(ids)
	}
}

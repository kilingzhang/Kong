package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	mediaui "kong/internal/ui/chat/media"
	"kong/internal/ui/kit"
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
		vp = h.a.updateViewportProfile(c)
	}
	return vp
}

func (h *mediaHost) IsDesktopPlatform() bool { return h.a.isDesktopPlatform() }
func (h *mediaHost) IsMainWindowLive() bool  { return h.a.win != nil && !h.a.win.IsDestroyed() }
func (h *mediaHost) IsSettingsWindowLive() bool {
	return h.a.winLifecycle.settingsWin != nil && !h.a.winLifecycle.settingsWin.IsDestroyed()
}
func (h *mediaHost) TouchControlSize(c *ui.Context, base float32) float32 {
	return h.a.touchControlSize(c, base)
}
func (h *mediaHost) UseTouchUI(c *ui.Context) bool     { return h.a.useTouchUI(c) }
func (h *mediaHost) MotionDisabled(c *ui.Context) bool { return h.a.agentMotionDisabled(c) }
func (h *mediaHost) MotionMode() kit.MotionMode        { return kit.MotionMode(h.a.motion) }
func (h *mediaHost) GestureSheetAnim(c *ui.Context) ui.Animation {
	return h.a.gestureSheetAnim(c)
}
func (h *mediaHost) TouchHapticSelection(c *ui.Context) { h.a.touchHapticSelection(c) }
func (h *mediaHost) TouchHapticLight(c *ui.Context)     { h.a.touchHapticLight(c) }
func (h *mediaHost) IsRuntimeReady() bool               { return h.a.winLifecycle.runtimeReady }
func (h *mediaHost) InvalidateAllWindows()              { h.a.invalidateAllWindows() }

func (h *mediaHost) ReadEditorSourceBytes(serverID string, m agentproto.MediaInput) ([]byte, string, error) {
	return h.a.readImageEditorSourceBytes(serverID, m)
}

func (h *mediaHost) BlockWorkspaceServerID(blockID string) string {
	return h.a.blockWorkspaceServerIDByID(blockID)
}

func (h *mediaHost) VoiceOwnerKey(blockID string) string {
	return h.a.agentVoiceOwnerKey(blockID)
}

func (h *mediaHost) SavePastedBytes(ownerKey, prefix, ext string, data []byte) (string, error) {
	return h.a.agentSavePastedBytes(ownerKey, prefix, ext, data)
}

func (h *mediaHost) ReplaceComposerImage(target mediaui.EditTarget, savedPath string, pngBytes []byte, previewBmp *ui.Bitmap, outW, outH int) {
	h.a.agentReplaceMediaImage(target, savedPath, pngBytes, previewBmp, outW, outH)
}

func (h *mediaHost) LookupFeedbackAttachment(attID string) (string, []byte, bool, bool, bool) {
	_, att := h.a.findFeedbackAttachmentByID(attID)
	if att == nil {
		return "", nil, false, h.a.subsystems.feedback.openInSettings, false
	}
	if !att.IsImage {
		return att.Name, nil, false, h.a.subsystems.feedback.openInSettings, true
	}
	data, err := readFeedbackAttachmentBytes(att)
	if err != nil || len(data) == 0 {
		return att.Name, nil, true, h.a.subsystems.feedback.openInSettings, false
	}
	return att.Name, data, true, h.a.subsystems.feedback.openInSettings, true
}

func (h *mediaHost) ReplaceFeedbackAttachment(attID string, pngBytes []byte, previewBmp *ui.Bitmap) bool {
	return h.a.replaceFeedbackAttachmentImage(attID, pngBytes, previewBmp)
}

func (h *mediaHost) StopAudioPlayback()          { h.a.agentStopAudioPlayback() }
func (h *mediaHost) PauseInlineMarkdownVideo()   { h.a.pauseInlineMarkdownVideo() }
func (h *mediaHost) PauseExplorerVideoPreviews() { h.a.explorer().PauseAllVideoPreviews() }
func (h *mediaHost) SyncInlineVideoState(muted, loop bool) {
	h.a.agent.mediaModals.inlineVideo.muted = muted
	h.a.agent.mediaModals.inlineVideo.loop = loop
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
		_, ext, isImg, _, data, ok := decodeAgentDataURI(src)
		if !ok || !isImg || len(data) == 0 {
			return nil, "", errors.New("invalid image data uri")
		}
		return data, ext, nil
	}
	if m.Path != "" {
		sid := normalizeServerID(serverID)
		if a.usesGatewayFS(sid) && a.hasControlBackendFor(sid) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			data, _, truncated, err := a.readNodeFileBytes(ctx, sid, m.Path, kit.FilePreviewMaxImageSize)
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
		if a.agent.statCaches.imageThumbCache == nil {
			a.agent.statCaches.imageThumbCache = make(map[string]*agentThumbEntry)
		}
		now := time.Now()
		entry := &agentThumbEntry{
			loaded:      true,
			ok:          true,
			src:         previewBmp,
			w:           outW,
			h:           outH,
			size:        int64(len(pngBytes)),
			contentHash: sha256.Sum256(pngBytes),
			hasHash:     true,
			checkedAt:   now,
			lastUsedAt:  now,
		}
		sid := normalizeServerID(target.ServerID)
		cacheKey := qualifyServerEntityID(sid, savedPath)
		a.agent.statCaches.imageThumbCache[cacheKey] = entry
		a.agent.statCaches.imageThumbCache[savedPath] = entry
	}

	a.syncAgentAttachments()
	a.invalidateAllWindows()
}

// openImagePreviewFromThumb opens the workspace lightbox immediately with the
// cached image and, if thumb is a downscaled remote preview, progressively
// upgrades to the full-resolution original in the background.
func (a *app) openImagePreviewFromThumb(label string, thumb *agentThumbEntry, editTarget *mediaui.EditTarget) {
	if thumb == nil || !thumb.ok || thumb.src == nil {
		return
	}
	w, h := thumb.w, thumb.h
	if thumb.origW > 0 && thumb.origH > 0 {
		w, h = thumb.origW, thumb.origH
	}
	if w <= 0 || h <= 0 {
		iw, ih := ui.ImageSize(thumb.src)
		w, h = int(iw+0.5), int(ih+0.5)
	}
	ctr := a.media()
	ctr.OpenImagePreview(mediaui.ImagePreviewOpenOpts{
		Label:      label,
		Src:        thumb.src,
		Width:      w,
		Height:     h,
		Size:       thumb.size,
		GIFData:    thumb.gifData,
		EditTarget: editTarget,
	})
	if !thumb.isPreview || !a.winLifecycle.runtimeReady || thumb.remoteSID == "" || thumb.remotePath == "" {
		return
	}
	if !a.hasControlBackendFor(thumb.remoteSID) {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	previewSrc := thumb.src
	ctr.ImagePreview.CancelFullRes = cancel
	ctr.ImagePreview.UpgradingFullRes = true
	sid, remotePath := thumb.remoteSID, thumb.remotePath
	go func() {
		res, err := a.readNodeImagePreviewBytes(sid, remotePath, kit.FilePreviewMaxImageSize, false)
		if err != nil || ctx.Err() != nil || len(res.data) == 0 || res.truncated {
			mygo.RunOnMain(func() {
				if ctr.ImagePreview.Src == previewSrc {
					ctr.ImagePreview.UpgradingFullRes = false
					a.invalidateAllWindows()
				}
			})
			return
		}
		fullSrc, decErr := decodeMarkdownImageBytes(filepath.Ext(remotePath), res.data)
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
		fullGIF := kit.ImagePreviewGIFData(res.data)
		mygo.RunOnMain(func() {
			if ctx.Err() != nil {
				return
			}
			if thumb.remoteSID == sid && thumb.remotePath == remotePath {
				thumb.src = fullSrc
				thumb.isPreview = false
				thumb.w = int(fw + 0.5)
				thumb.h = int(fh + 0.5)
				thumb.origW = thumb.w
				thumb.origH = thumb.h
				thumb.size = res.totalSize
				thumb.gifData = fullGIF
			}
			if ctr.ImagePreview.Open && ctr.ImagePreview.Src == previewSrc {
				ctr.ImagePreview.Src = fullSrc
				ctr.ImagePreview.Width = int(fw + 0.5)
				ctr.ImagePreview.Height = int(fh + 0.5)
				if res.totalSize > 0 {
					ctr.ImagePreview.Size = res.totalSize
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
		if thumb := a.agentLoadImageThumbForServer(location.serverID, agentMediaItemSource(m)); thumb != nil && thumb.ok && thumb.src != nil {
			a.media().OpenImagePreview(mediaui.ImagePreviewOpenOpts{
				Label:   label,
				Src:     thumb.src,
				Width:   thumb.w,
				Height:  thumb.h,
				Size:    thumb.size,
				GIFData: thumb.gifData,
			})
			return
		}
	case agentproto.MediaKindLocalAudio, agentproto.MediaKindAudio:
		if m.Path == "" && !agentMediaIsHTTPURL(m.URL) {
			if src := agentMediaItemSource(m); strings.HasPrefix(strings.ToLower(src), "data:audio/") {
				a.agentToggleAudioPlayback(src)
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
		if thumb := a.agentLoadImageThumbForServer(location.serverID, agentMediaItemSource(m)); thumb != nil && thumb.ok && thumb.src != nil {
			target := &mediaui.EditTarget{
				BlockID:  blockID,
				MediaIdx: mediaIdx,
				ServerID: location.serverID,
				Media:    m,
			}
			a.media().OpenImagePreview(mediaui.ImagePreviewOpenOpts{
				Label:      label,
				Src:        thumb.src,
				Width:      thumb.w,
				Height:     thumb.h,
				Size:       thumb.size,
				GIFData:    thumb.gifData,
				EditTarget: target,
			})
			return
		}
	}
	a.agentPreviewMediaAt(location, m, label)
}

func resolveMarkdownImageCandidatesForFS(rawURL, baseDir string, remoteFS bool) []string {
	return resolveMarkdownMediaCandidates(rawURL, baseDir, remoteFS, kit.IsImageFileExt)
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
			_, ext, isImg, _, data, ok := decodeAgentDataURI(trimmed)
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
			if !a.hasControlBackendFor(sid) {
				return nil, os.ErrNotExist
			}
			for _, pth := range candidates {
				data, totalSize, truncated, _, err := a.readNodeImageBytes(sid, pth, kit.FilePreviewMaxImageSize)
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

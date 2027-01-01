package main

import (
	"context"
	"crypto/sha256"
	"errors"
	chat "kong/internal/ui/chat"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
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
	return h.a.chatCtrl().AgentSavePastedBytes(ownerKey, prefix, ext, data)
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

func (h *mediaHost) FileSaveItems(f kit.FileToSave) []kit.ActionSheetItem {
	return h.a.fileSaveItems(f)
}

func (h *mediaHost) AttachContextMenu(c *ui.Context, p kit.Palette, el ui.Element, key, title string, items func() []kit.ActionSheetItem) {
	h.a.wsCtrl().AttachAdaptiveContextMenuLazy(c, p, el, key, title, items)
}

func (h *mediaHost) AttachMenuButton(c *ui.Context, p kit.Palette, btn ui.Element, key, title string, items func() []kit.ActionSheetItem) {
	h.a.wsCtrl().AttachAdaptiveMenuButtonLazy(c, p, btn, key, title, items)
}

func (h *mediaHost) StopAudioPlayback()          { h.a.voice().StopAudioPlayback() }
func (h *mediaHost) PauseInlineMarkdownVideo()   { h.a.markdown().PauseInlineVideo() }
func (h *mediaHost) PauseExplorerVideoPreviews() { h.a.explorer().PauseAllVideoPreviews() }
func (h *mediaHost) SyncInlineVideoState(muted, loop bool) {
	h.a.markdown().InlineVideo.Muted = muted
	h.a.markdown().InlineVideo.Loop = loop
}

// OpenFilePreviewInSplit opens the file of the video viewer, which only plays
// files of this device.
func (h *mediaHost) OpenFilePreviewInSplit(blockID, baseDir, path string) {
	h.a.explorer().OpenFilePreviewFromBlock(blockID, baseDir, kit.FilePreviewTarget{Path: path, ServerID: localServerID, Attached: true})
}

func (a *app) isClientLocalAttachmentPath(pth string) bool {
	return pathfmt.IsClientLocalAttachmentPath(a.chatCtrl().AgentStateDir(), pth)
}

func (a *app) readImageEditorSourceBytes(serverID string, m agentproto.MediaInput) ([]byte, string, error) {
	src := chat.AgentMediaItemSource(m)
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
		if a.isClientLocalAttachmentPath(m.Path) {
			if data, err := os.ReadFile(m.Path); err == nil && len(data) > 0 {
				return data, kit.RemotePathExt(m.Path), nil
			}
		}
		sid := normalizeServerID(serverID)
		if a.gwMgr().UsesGatewayFS(sid) && a.gwMgr().HasControlBackendFor(sid) {
			ctx := context.Background()
			data, _, truncated, err := a.gwMgr().ReadNodeFileBytes(ctx, sid, m.Path, kit.FilePreviewMaxImageSize)
			if err == nil && !truncated && len(data) > 0 {
				return data, kit.RemotePathExt(m.Path), nil
			}
		}
		data, err := os.ReadFile(m.Path)
		if err != nil {
			return nil, "", err
		}
		return data, kit.RemotePathExt(m.Path), nil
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
	pv := a.chatCtrl().State.Panes[target.BlockID]
	if pv == nil {
		return
	}
	pv.Media, pv.Attachments = chat.AgentNormalizeMediaAndAttachments(pv.Media, pv.Attachments)

	idx := target.MediaIdx
	if idx < 0 || idx >= len(pv.Media) || chat.AgentMediaItemSource(pv.Media[idx]) != chat.AgentMediaItemSource(target.Media) {
		idx = -1
		wantSrc := chat.AgentMediaItemSource(target.Media)
		for i, item := range pv.Media {
			if chat.AgentMediaItemSource(item) == wantSrc {
				idx = i
				break
			}
		}
	}
	var prev agentproto.MediaInput
	var displayName string
	inDraft := false
	if idx >= 0 {
		prev = pv.Media[idx]
		displayName = strings.TrimSpace(prev.Name)
		if displayName == "" && prev.Path != "" {
			displayName = kit.RemotePathBase(prev.Path)
		}
		if displayName == "" {
			displayName = kit.RemotePathBase(savedPath)
		}
	} else {
		var ok bool
		prev, displayName, ok = chat.AgentReplaceInlineMediaImage(pv, target.Media, savedPath)
		if !ok {
			return
		}
		inDraft = true
	}

	if a.chatCtrl().State.MediaModals.ImageEditorOriginals == nil {
		a.chatCtrl().State.MediaModals.ImageEditorOriginals = make(map[string]agentproto.MediaInput)
	}
	orig := prev
	if prev.Path != "" {
		if rootOrig, ok := a.chatCtrl().State.MediaModals.ImageEditorOriginals[prev.Path]; ok {
			orig = rootOrig
		}
	}
	a.chatCtrl().State.MediaModals.ImageEditorOriginals[savedPath] = orig

	if !inDraft {
		pv.Media[idx] = agentproto.MediaInput{
			Kind:     agentproto.MediaKindLocalImage,
			Path:     savedPath,
			Name:     displayName,
			MimeType: "image/png",
			Detail:   prev.Detail,
		}

		nextAtts := make([]string, 0, len(pv.Attachments)+1)
		seen := make(map[string]struct{}, len(pv.Attachments)+1)
		for _, pth := range pv.Attachments {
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
		pv.Attachments = nextAtts
	}

	if previewBmp != nil {
		now := time.Now()
		entry := &chat.AgentThumbEntry{
			Loaded:      true,
			OK:          true,
			Src:         previewBmp,
			W:           outW,
			H:           outH,
			Size:        int64(len(pngBytes)),
			LocalPath:   savedPath,
			ContentHash: sha256.Sum256(pngBytes),
			HasHash:     true,
			CheckedAt:   now,
			LastUsedAt:  now,
		}
		sid := normalizeServerID(target.ServerID)
		cacheKey := qualifyServerEntityID(sid, savedPath)
		a.toolCards().SeedThumb([]string{cacheKey, savedPath}, entry)
	}

	a.chatCtrl().SyncAgentAttachments()
	a.invalidateAllWindows()
}

// openImagePreviewFromThumb opens the workspace lightbox immediately with the
// cached image and, if thumb is a downscaled remote preview, progressively
// upgrades to the full-resolution original in the background.
func (a *app) openImagePreviewFromThumb(label string, thumb *chat.AgentThumbEntry, editTarget *mediaui.EditTarget) {
	if opts, state := a.imagePreviewOfThumb(label, thumb, editTarget); state == mediaui.PictureReady {
		a.media().OpenImagePreview(opts)
	}
}

// openImagePreviewSet opens picture index of count pictures shown together,
// which the preview moves through.
func (a *app) openImagePreviewSet(count, index int, open func(int) (mediaui.ImagePreviewOpenOpts, mediaui.PictureState)) {
	opts, state := open(index)
	if state != mediaui.PictureReady {
		return
	}
	opts.Gallery = &mediaui.ImageGallery{Index: index, Count: count, Open: open}
	a.media().OpenImagePreview(opts)
}

// openThumbPreviewSet is openImagePreviewSet over cached thumbnails.
func (a *app) openThumbPreviewSet(count, index int, picture func(int) (string, *chat.AgentThumbEntry)) {
	a.openImagePreviewSet(count, index, func(i int) (mediaui.ImagePreviewOpenOpts, mediaui.PictureState) {
		label, thumb := picture(i)
		return a.imagePreviewOfThumb(label, thumb, nil)
	})
}

func (a *app) imagePreviewOfThumb(label string, thumb *chat.AgentThumbEntry, editTarget *mediaui.EditTarget) (mediaui.ImagePreviewOpenOpts, mediaui.PictureState) {
	if thumb != nil && thumb.Loading && thumb.Src == nil {
		return mediaui.ImagePreviewOpenOpts{}, mediaui.PictureLoading
	}
	if thumb == nil || !thumb.OK || thumb.Src == nil {
		return mediaui.ImagePreviewOpenOpts{}, mediaui.PictureUnavailable
	}
	w, h := thumb.W, thumb.H
	if thumb.OrigW > 0 && thumb.OrigH > 0 {
		w, h = thumb.OrigW, thumb.OrigH
	}
	if w <= 0 || h <= 0 {
		iw, ih := ui.ImageSize(thumb.Src)
		w, h = int(iw+0.5), int(ih+0.5)
	}
	opts := mediaui.ImagePreviewOpenOpts{
		Label:      label,
		Src:        thumb.Src,
		Width:      w,
		Height:     h,
		Size:       thumb.Size,
		GIFData:    thumb.GIFData,
		EditTarget: editTarget,
		File:       a.fileOfThumb(label, thumb),
	}
	if thumb.IsPreview {
		sid, remotePath := thumb.RemoteSID, thumb.RemotePath
		if gifData := thumb.GIFData; len(gifData) > 0 {
			// The thumbnail already has the encoded original of a passthrough GIF.
			if w > thumb.W || h > thumb.H {
				opts.LoadFullRes = func(ctx context.Context) (ui.ImageSource, int64, []byte) {
					if ctx.Err() != nil {
						return nil, 0, nil
					}
					src, err := ui.DecodeBitmap(gifData)
					if err != nil {
						return nil, 0, nil
					}
					return src, 0, nil
				}
			}
		} else if address := thumb.WebAddress; address != "" {
			opts.LoadFullRes = func(ctx context.Context) (ui.ImageSource, int64, []byte) {
				data, err := a.toolCards().FetchWebPicture(ctx, address)
				if err != nil {
					return nil, 0, nil
				}
				src, err := ui.DecodeBitmap(data)
				if err != nil {
					return nil, 0, nil
				}
				return src, int64(len(data)), nil
			}
		} else if a.winLifecycle.runtimeReady && sid != "" && remotePath != "" && a.gwMgr().HasControlBackendFor(sid) {
			opts.LoadFullRes = func(ctx context.Context) (ui.ImageSource, int64, []byte) {
				return a.originalImage(ctx, sid, remotePath)
			}
		}
	}
	return opts, mediaui.PictureReady
}

// fileOfThumb is the picture that thumb shows, wherever it came from.
func (a *app) fileOfThumb(label string, thumb *chat.AgentThumbEntry) kit.FileToSave {
	switch {
	case thumb.RemotePath != "":
		return kit.FileToSave{ServerID: thumb.RemoteSID, Path: thumb.RemotePath}
	case thumb.LocalPath != "":
		return kit.FileToSave{Path: thumb.LocalPath, OnDevice: true}
	case thumb.WebAddress != "":
		address := thumb.WebAddress
		return kit.FileToSave{Name: thumb.WebName, Read: func() ([]byte, error) {
			return a.toolCards().FetchWebPicture(context.Background(), address)
		}}
	case thumb.DataURI != "":
		uri := thumb.DataURI
		return kit.FileToSave{Name: label + kit.DataURIExt(uri), Read: func() ([]byte, error) {
			if _, _, _, _, data, ok := kit.DecodeDataURI(uri); ok {
				return data, nil
			}
			return nil, errors.New("invalid image data uri")
		}}
	}
	return kit.FileToSave{}
}

// originalImage loads the whole of a picture on another computer, from the copy
// on this device's disk when it has one of that version.
func (a *app) originalImage(ctx context.Context, serverID, path string) (src ui.ImageSource, size int64, gifData []byte) {
	var st kongrpc.FSStatOutput
	err := a.gwMgr().CallServerNode(ctx, serverID, "fs.stat", kongrpc.FSStatInput{Path: path}, &st)
	if err != nil || !st.Exists || st.IsDir || st.Size > kit.FilePreviewMaxImageSize {
		return nil, 0, nil
	}
	modTime, _ := time.Parse(time.RFC3339, st.ModTime)
	copied, err := a.gwMgr().FetchNodeMediaToCache(ctx, pathfmt.MediaFile{
		ServerID: serverID, Path: path, Size: st.Size, ModTime: modTime, MaxBytes: kit.FilePreviewMaxImageSize, FallbackExt: ".img",
	})
	if err != nil {
		return nil, 0, nil
	}
	data, err := os.ReadFile(copied)
	if err != nil {
		return nil, 0, nil
	}
	if src, err = decodeMarkdownImageBytes(kit.RemotePathExt(path), data); err != nil {
		return nil, 0, nil
	}
	return src, int64(len(data)), kit.ImagePreviewGIFData(data)
}

// agentPreviewMedia opens the preview that fits an attachment.
func (a *app) agentPreviewMedia(blockID, projectRoot string, m agentproto.MediaInput, label string) {
	location := a.chatCtrl().AgentMessageLocation(blockID, projectRoot)
	if m.Path != "" {
		location.ServerID = a.chatCtrl().FileServerID(blockID, m.Path)
	}
	a.agentPreviewMediaAt(location, m, label)
}

func (a *app) loadImagePreviewThumbSync(serverID string, m agentproto.MediaInput) *chat.AgentThumbEntry {
	src := chat.AgentMediaItemSource(m)
	if thumb := a.toolCards().LoadImageThumbForServer(serverID, src); thumb != nil && thumb.OK && thumb.Src != nil {
		return thumb
	}
	// Inline composer/message image cards don't pre-warm a thumbnail tray on every frame,
	// and mobile/remote clients can attach client-local files (such as iOS photo-picker paths).
	// A file on another computer is left to the file preview, which reads it
	// off the UI thread and can be retried.
	if sid := normalizeServerID(serverID); m.Path != "" && !a.isClientLocalAttachmentPath(m.Path) &&
		a.winLifecycle.runtimeReady && !a.gwMgr().CanOpenInLocalHostShell(sid) {
		return nil
	}
	data, ext, err := a.readImageEditorSourceBytes(serverID, m)
	if err != nil || len(data) == 0 || int64(len(data)) > kit.FilePreviewMaxImageSize {
		return nil
	}
	decoded, err := decodeMarkdownImageBytes(ext, data)
	if err != nil || decoded == nil {
		return nil
	}
	iw, ih := ui.ImageSize(decoded)
	w, h := int(iw+0.5), int(ih+0.5)
	if w <= 0 || h <= 0 {
		return nil
	}
	now := time.Now()
	entry := &chat.AgentThumbEntry{
		Loaded:      true,
		OK:          true,
		Src:         decoded,
		W:           w,
		H:           h,
		Size:        int64(len(data)),
		ContentHash: sha256.Sum256(data),
		HasHash:     true,
		GIFData:     kit.ImagePreviewGIFData(data),
		CheckedAt:   now,
		LastUsedAt:  now,
	}
	if m.Path != "" {
		entry.LocalPath = m.Path
	} else {
		entry.DataURI = src
	}
	if src != "" {
		keys := []string{src}
		sid := normalizeServerID(serverID)
		if a.gwMgr().UsesGatewayFS(sid) {
			keys = append(keys, qualifyServerEntityID(sid, src))
		}
		a.toolCards().SeedThumb(keys, entry)
	}
	return entry
}

func (a *app) agentPreviewMediaAt(location chat.UserMessageLocation, m agentproto.MediaInput, label string) {
	switch m.Kind {
	case agentproto.MediaKindLocalImage, agentproto.MediaKindImage:
		if thumb := a.loadImagePreviewThumbSync(location.ServerID, m); thumb != nil && thumb.OK && thumb.Src != nil {
			a.openImagePreviewFromThumb(label, thumb, nil)
			return
		}
	case agentproto.MediaKindLocalAudio, agentproto.MediaKindAudio:
		if m.Path == "" && !chat.AgentMediaIsHTTPURL(m.URL) {
			if src := chat.AgentMediaItemSource(m); strings.HasPrefix(strings.ToLower(src), "data:audio/") {
				a.voice().ToggleAudioPlayback(src)
				return
			}
		}
	case agentproto.MediaKindLocalVideo, agentproto.MediaKindVideo:
		sid := normalizeServerID(location.ServerID)
		if m.Path != "" && (!a.gwMgr().UsesGatewayFS(sid) || a.isClientLocalAttachmentPath(m.Path)) && kit.FileExistsOnDisk(m.Path) {
			a.media().OpenVideoPreview(mediaui.VideoPreviewOpenOpts{
				Title:   label,
				Path:    m.Path,
				BlockID: location.BlockID,
				BaseDir: location.ProjectRoot,
			})
			return
		}
	}
	a.chatCtrl().AgentOpenMediaSource(location, m)
}

// agentAttachedPicture is how to preview an attached image, read now when no
// thumbnail of it is on the way.
func (a *app) agentAttachedPicture(serverID string, m agentproto.MediaInput, label string, editTarget *mediaui.EditTarget) (mediaui.ImagePreviewOpenOpts, mediaui.PictureState) {
	thumb := a.toolCards().LoadImageThumbForServer(serverID, chat.AgentMediaItemSource(m))
	if thumb == nil || !thumb.Loading {
		thumb = a.loadImagePreviewThumbSync(serverID, m)
	}
	return a.imagePreviewOfThumb(label, thumb, editTarget)
}

// agentPreviewImagesAt previews one of a message's attached images, the others
// a scroll away.
func (a *app) agentPreviewImagesAt(location chat.UserMessageLocation, images []agentproto.MediaInput, labels []string, index int) {
	open := func(i int) (mediaui.ImagePreviewOpenOpts, mediaui.PictureState) {
		return a.agentAttachedPicture(location.ServerID, images[i], labels[i], nil)
	}
	if _, state := open(index); state != mediaui.PictureReady {
		a.agentPreviewMediaAt(location, images[index], labels[index])
		return
	}
	a.openImagePreviewSet(len(images), index, open)
}

// agentPreviewComposerMedia previews a draft's attachment; its images among
// attached are previewed together.
func (a *app) agentPreviewComposerMedia(blockID, projectRoot string, mediaIdx int, m agentproto.MediaInput, label string, attached []agentproto.MediaInput) {
	location := a.chatCtrl().AgentMessageLocation(blockID, projectRoot)
	if isImageMedia(m) {
		type picture struct {
			index int
			media agentproto.MediaInput
			label string
		}
		pictures, at := []picture{{mediaIdx, m, label}}, 0
		if mediaIdx >= 0 && mediaIdx < len(attached) {
			pictures = pictures[:0]
			tx := a.msg()
			for i, other := range attached {
				switch {
				case i == mediaIdx:
					at = len(pictures)
					pictures = append(pictures, picture{i, m, label})
				case isImageMedia(other):
					pictures = append(pictures, picture{i, other, chat.AgentMediaDisplayName(tx, other)})
				}
			}
		}
		open := func(i int) (mediaui.ImagePreviewOpenOpts, mediaui.PictureState) {
			p := pictures[i]
			return a.agentAttachedPicture(location.ServerID, p.media, p.label, &mediaui.EditTarget{
				BlockID:  blockID,
				MediaIdx: p.index,
				ServerID: location.ServerID,
				Media:    p.media,
			})
		}
		if _, state := open(at); state == mediaui.PictureReady {
			a.openImagePreviewSet(len(pictures), at, open)
			return
		}
	}
	a.agentPreviewMediaAt(location, m, label)
}

func isImageMedia(m agentproto.MediaInput) bool {
	return m.Kind == agentproto.MediaKindLocalImage || m.Kind == agentproto.MediaKindImage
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

// newMarkdownImageLoader loads the images of a text from the first of serverIDs
// that has them, and with web set those at web addresses too.
func (a *app) newMarkdownImageLoader(serverIDs []string, baseDir string, remoteFS, web bool) func(string) (ui.ImageSource, error) {
	cards := a.toolCards()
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
		if web && kit.IsWebAddress(trimmed) {
			return cards.DecodeWebPicture(context.Background(), trimmed)
		}
		candidates := resolveMarkdownImageCandidatesForFS(trimmed, baseDir, remoteFS)
		if len(candidates) == 0 {
			return nil, os.ErrNotExist
		}
		if remoteFS {
			for i, sid := range serverIDs {
				if !a.gwMgr().HasControlBackendFor(sid) {
					continue
				}
				for _, pth := range candidates {
					if i > 0 && kit.PathInFolder(baseDir, pth) {
						continue // the folder is on the first computer only
					}
					img, err := a.toolCards().ReadNodeImage(context.Background(), sid, pth, "")
					if err == nil && !img.TooLarge && len(img.Data) > 0 {
						return decodeMarkdownImageBytes(kit.RemotePathExt(pth), img.Data)
					}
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
			return decodeMarkdownImageBytes(kit.RemotePathExt(pth), data)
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
func (h *voiceHost) StateDir() string        { return h.a.chatCtrl().AgentStateDir() }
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
func (h *voiceHost) CallServerNode(ctx context.Context, serverID, method string, in, out any) error {
	return h.a.gwMgr().CallServerNode(ctx, serverID, method, in, out)
}
func (h *voiceHost) FetchNodeMediaToCache(ctx context.Context, file pathfmt.MediaFile) (string, error) {
	return h.a.gwMgr().FetchNodeMediaToCache(ctx, file)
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
	pv := h.a.chatCtrl().State.EnsurePaneView(blockID)
	nRunes := utf8.RuneCountInString(pv.Draft)
	selStart, selEnd := nRunes, nRunes
	if pv.TriggerUI.ComposerSelTracked {
		selStart = max(0, min(pv.TriggerUI.ComposerSelStart, nRunes))
		selEnd = max(selStart, min(pv.TriggerUI.ComposerSelEnd, nRunes))
	}
	return voiceui.DraftSnapshot{
		BlockID:  blockID,
		OwnerKey: h.VoiceDraftOwnerKey(blockID),
		Text:     pv.Draft,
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
				add(kit.RemotePathBase(clean))
				continue
			}
			if hasDot || hasUnderscore || hasInnerUpper {
				add(clean)
			}
		}
	}
	if blk := h.a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil {
		if proj, ok := h.a.chatCtrl().AgentPaneProject(blk); ok {
			add(proj.Name)
			if proj.RootPath != "" {
				add(kit.RemotePathBase(proj.RootPath))
			}
			if branch, isRepo := h.a.chatCtrl().AgentGitBranchForProject(proj); isRepo {
				add(branch)
			}
		}
		if blk.SessionID != "" {
			if sess, ok := h.a.chatCtrl().AgentFindSession(blk.SessionID); ok {
				extractCodeTokens(chat.AgentSessionTitleText(sess.Title))
			}
		}
	}
	if pv := h.a.chatCtrl().State.Panes[blockID]; pv != nil {
		for _, m := range pv.Mentions {
			add(m.Name)
			if m.Path != "" {
				add(kit.RemotePathBase(m.Path))
			}
		}
		for _, att := range pv.Attachments {
			add(kit.RemotePathBase(att))
		}
		for _, sk := range pv.SelectedSkills {
			add(sk.Name)
		}
		extractCodeTokens(pv.Draft)
	}
	return out
}
func (h *voiceHost) ApplyTranscribedDraft(commit voiceui.DraftCommit) {
	pv := h.a.chatCtrl().State.EnsurePaneView(commit.BlockID)
	pv.Draft = commit.Result.Text
	pv.TriggerUI.PendingTextReplace = &chat.AgentPendingReplace{
		Start:    commit.Result.StartRune,
		End:      commit.Result.EndRune,
		Text:     commit.Result.Insertion,
		HasPre:   true,
		PreText:  commit.PreText,
		PostText: commit.Result.Text,
	}
	pv.TriggerUI.ComposerSelStart = commit.Result.CursorRune
	pv.TriggerUI.ComposerSelEnd = commit.Result.CursorRune
	pv.TriggerUI.ComposerSelTracked = true
}
func (h *voiceHost) AttachRecordedAudio(blockID, path string, durMs int64) {
	h.a.chatCtrl().AgentAttachMedia(blockID, agentproto.MediaInput{
		Kind:       agentproto.MediaKindLocalAudio,
		Path:       path,
		Name:       kit.RemotePathBase(path),
		DurationMs: durMs,
		MimeType:   "audio/wav",
	})
}
func (h *voiceHost) WritesDownNotes(blockID string) (string, bool) {
	return h.a.chatCtrl().BotNoteLocale(h.a.wsCtrl().EnsureLayout().Blocks[blockID])
}
func (h *voiceHost) ClearMicDenied(blockID string) {
	if blockID == "" {
		for _, pv := range h.a.chatCtrl().State.Panes {
			if pv != nil {
				pv.TriggerUI.MicDenied = false
				pv.TriggerUI.MicDeniedMsg = ""
			}
		}
		return
	}
	pv := h.a.chatCtrl().State.EnsurePaneView(blockID)
	pv.TriggerUI.MicDenied = false
	pv.TriggerUI.MicDeniedMsg = ""
}
func (h *voiceHost) SetMicDenied(blockID string, denied bool, errMsg string) {
	pv := h.a.chatCtrl().State.EnsurePaneView(blockID)
	if denied {
		pv.TriggerUI.MicDenied = true
	}
	pv.TriggerUI.MicDeniedMsg = errMsg
}
func (h *voiceHost) VoiceThreadTitle(tx locales.Messages, blockID string) string {
	if h.a == nil || blockID == "" {
		return tx.MobileVoiceReturnToThread()
	}
	if blk := h.a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
		if sess, ok := h.a.chatCtrl().AgentFindSession(blk.SessionID); ok {
			if title := strings.TrimSpace(sess.Title); title != "" {
				return strings.TrimSpace(agentproto.CleanSubagentResultPreview(chat.AgentSessionTitleText(title), 0))
			}
		}
	}
	return tx.MobileVoiceReturnToThread()
}
func (h *voiceHost) IsComposerBlockVisibleOnScreen(voiceBlockID string) bool {
	if h.a == nil || voiceBlockID == "" {
		return false
	}
	if h.a.settings.Window.InWindowOpen || h.a.shell().Feedback.Open || h.a.usage.IsBlockingOverlayOpen() || h.a.shell().Onboarding.Open || h.a.shell().Screensaver.Open || h.a.chatCtrl().State.PaletteNav.PaletteOpen {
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
	h.a.usage.Close()
	h.a.usage.DeactivateEmbedded()
	h.a.chatCtrl().State.PaletteNav.PaletteOpen = false
	h.a.wsCtrl().NavA.CompactSidebarOpen = false
	h.a.wsCtrl().EnterPhoneThreadView()
	if h.a.wsCtrl().CanPopCompactPane() {
		h.a.wsCtrl().PopToPrimaryPane()
	}
	if w := h.a.wsCtrl().EnsureLayout().ActiveWindow(); w != nil {
		w.FocusedBlockID = voiceBlockID
	}
	h.a.voice().Dictation.FloatingExpanded = false
	h.a.chatCtrl().MarkVisibleActiveSessionRead()
	h.a.invalidateAllWindows()
}

var _ voiceui.Host = (*voiceHost)(nil)

func (a *app) fakeAgentSessionIDs() []string {
	if a == nil {
		return nil
	}
	var ids []string
	for _, s := range a.chatCtrl().State.Index.Sessions {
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
		pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
		if agentproto.NormalizeEngine(pv.PickerUI.EngineOverride) != agentproto.EngineFake {
			continue
		}
		if blk.SessionID != "" {
			if sess, ok := a.chatCtrl().AgentFindSession(blk.SessionID); ok && sess.EffectiveEngine() == agentproto.EngineFake {
				continue
			}
		}
		pv.PickerUI.EngineOverride = ""
		pv.PickerUI.ModelOverride = ""
		pv.PickerUI.EffortOverride = ""
		pv.PickerUI.ServiceTierOverride = ""
		pv.ComposerSelApplied = chat.PaneComposerProjectSelection(pv)
	}
}

func (a *app) resetFakeAgentSessions() {
	ids := a.fakeAgentSessionIDs()
	if len(ids) > 0 {
		a.chatCtrl().AgentDeleteSessions(ids)
	}
}

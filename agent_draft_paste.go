package main

import (
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

func agentTokenUsageEqual(a, b *agentproto.TokenUsageSnapshot) bool {
	return reflect.DeepEqual(a, b)
}

func (pv *agentPaneView) resetComposerTransientState() {
	if pv == nil {
		return
	}
	pv.triggerUI.composerTriggerKind = ""
	pv.triggerUI.composerTriggerStart = 0
	pv.triggerUI.composerTriggerEnd = 0
	pv.triggerUI.composerTriggerQuery = ""
	pv.triggerUI.composerTriggerIdx = 0
	pv.triggerUI.composerTriggerShown = ""
	pv.triggerUI.fileHits = nil
	pv.triggerUI.fileSearchLoading = false
	pv.triggerUI.fileSearchSeq++
	pv.triggerUI.pendingTextReplace = nil
	pv.citations.citationSelection = nil
	pv.mdLayout.chatSelectionText = ""
	if pv.transUI.SelectionPopup != nil {
		pv.transUI.SelectionPopup.CancelStream()
		pv.transUI.SelectionPopup = nil
	}
	pv.citations.citationComment = nil
	pv.citations.citationPendingReveal = nil
	pv.citations.citationPendingRevealAlt = nil
	pv.citations.citationHighlight = citation.Citation{}
	pv.citations.citationHighlightAlt = nil
	pv.citations.citationHighlightUntil = time.Time{}
	pv.reqDeck.contextPopoverOpen = false
	pv.reqDeck.creationPopoverOpen = false
	pv.wsGitA.WorkspacePopoverOpen = false
	pv.wsGitA.WorkspacePopoverView = ""
	pv.wsGitB.GitErr = ""
	pv.wsGitA.BranchesErr = ""
	pv.wsGitA.ScriptErr = ""
	pv.reqDeck.reqSubmitting = false
	pv.transUI.ReqSeq++
	pv.transUI.Busy = false
	pv.transUI.Err = ""
	pv.transUI.FailedDraft = ""
	pv.transUI.FailedSteer = false
}

func (pv *agentPaneView) clearRequestDraft() {
	if pv == nil {
		return
	}
	pv.reqDeck.reqQuestionIdx = 0
	pv.reqDeck.reqActiveID = ""
	pv.reqDeck.reqScopeSession = false
	pv.reqDeck.reqDraftAnswers = nil
	pv.reqDeck.reqOtherSelected = nil
	pv.reqDeck.reqOtherText = nil
	pv.reqDeck.reqMultiSelect = nil
	pv.reqDeck.reqSubmitting = false
}

func (pv *agentPaneView) clearDraftAll() {
	if pv == nil {
		return
	}
	pv.draft = ""
	pv.pickerUI.engineOverride = ""
	pv.pickerUI.modelOverride = ""
	pv.pickerUI.effortOverride = ""
	pv.pickerUI.sandboxOverride = ""
	pv.pickerUI.contextWindowOverride = ""
	pv.alwaysThinkingOverride = nil
	pv.ultracodeOverride = nil
	pv.providerInstanceOverride = ""
	pv.composerSelApplied = prefs.ComposerProjectSelection{}
	pv.attachments = nil
	pv.media = nil
	pv.triggerUI.micDenied = false
	pv.triggerUI.micDeniedMsg = ""
	pv.selectedSkills = nil
	pv.mentions = nil
	pv.clearRequestDraft()
	pv.resetComposerTransientState()
}

func captureAgentPaneDraft(pv *agentPaneView) agentPaneDraft {
	if pv == nil {
		return agentPaneDraft{}
	}
	return agentPaneDraft{
		Draft:                    pv.draft,
		EngineOverride:           pv.pickerUI.engineOverride,
		ModelOverride:            pv.pickerUI.modelOverride,
		EffortOverride:           pv.pickerUI.effortOverride,
		SandboxOverride:          pv.pickerUI.sandboxOverride,
		ContextWindowOverride:    pv.pickerUI.contextWindowOverride,
		AlwaysThinkingOverride:   prefs.CloneBoolPtr(pv.alwaysThinkingOverride),
		UltracodeOverride:        prefs.CloneBoolPtr(pv.ultracodeOverride),
		ProviderInstanceOverride: pv.providerInstanceOverride,
		ScrollY:                  pv.scroll.Y,
		PinnedBottom:             pv.creating.pinnedBottom,
		Attachments:              agentchat.CloneStrings(pv.attachments),
		Media:                    agentchat.CloneMedia(pv.media),
		SelectedSkills:           agentchat.CloneSkills(pv.selectedSkills),
		Mentions:                 agentchat.CloneMentions(pv.mentions),
		ReqQuestionIdx:           pv.reqDeck.reqQuestionIdx,
		ReqActiveID:              pv.reqDeck.reqActiveID,
		ReqScopeSession:          pv.reqDeck.reqScopeSession,
		ReqDraftAnswers:          agentchat.CloneStringSliceMap(pv.reqDeck.reqDraftAnswers),
		ReqOtherSelected:         agentchat.CloneBoolMap(pv.reqDeck.reqOtherSelected),
		ReqOtherText:             agentchat.CloneStringMap(pv.reqDeck.reqOtherText),
		ReqMultiSelect:           agentchat.CloneBoolMap(pv.reqDeck.reqMultiSelect),
	}
}

func applyAgentPaneDraftToSession(sv *agentSessionView, pv *agentPaneView) {
	if sv == nil || pv == nil {
		return
	}
	d := captureAgentPaneDraft(pv)
	sv.SavedPane.SavedDraft = d.Draft
	sv.SavedPane.SavedEngineOverride = d.EngineOverride
	sv.SavedPane.SavedModelOverride = d.ModelOverride
	sv.SavedPane.SavedEffortOverride = d.EffortOverride
	sv.SavedPane.SavedSandboxOverride = d.SandboxOverride
	sv.SavedPane.SavedContextWindowOverride = d.ContextWindowOverride
	sv.SavedPane.SavedAlwaysThinkingOverride = prefs.CloneBoolPtr(d.AlwaysThinkingOverride)
	sv.SavedPane.SavedUltracodeOverride = prefs.CloneBoolPtr(d.UltracodeOverride)
	sv.SavedPane.SavedProviderInstanceOverride = d.ProviderInstanceOverride
	sv.SavedPane.SavedScrollY = d.ScrollY
	sv.SavedPane.SavedPinnedBottom = d.PinnedBottom
	sv.SavedPane.SavedAttachments = d.Attachments
	sv.SavedPane.SavedMedia = d.Media
	sv.SavedPane.SavedSelectedSkills = d.SelectedSkills
	sv.SavedPane.SavedMentions = d.Mentions
	sv.SavedPane.SavedReqQuestionIdx = d.ReqQuestionIdx
	sv.SavedPane.SavedReqActiveID = d.ReqActiveID
	sv.SavedPane.SavedReqScopeSession = d.ReqScopeSession
	sv.SavedPane.SavedReqDraftAnswers = d.ReqDraftAnswers
	sv.SavedPane.SavedReqOtherSelected = d.ReqOtherSelected
	sv.SavedPane.SavedReqOtherText = d.ReqOtherText
	sv.SavedPane.SavedReqMultiSelect = d.ReqMultiSelect
	sv.SavedPane.HasSavedPaneState = true
}

func restoreAgentPaneDraftFromSession(pv *agentPaneView, sv *agentSessionView) {
	if pv == nil || sv == nil {
		return
	}
	pv.draft = sv.SavedPane.SavedDraft
	pv.pickerUI.engineOverride = sv.SavedPane.SavedEngineOverride
	pv.pickerUI.modelOverride = sv.SavedPane.SavedModelOverride
	pv.pickerUI.effortOverride = sv.SavedPane.SavedEffortOverride
	pv.pickerUI.sandboxOverride = sv.SavedPane.SavedSandboxOverride
	pv.pickerUI.contextWindowOverride = sv.SavedPane.SavedContextWindowOverride
	pv.alwaysThinkingOverride = prefs.CloneBoolPtr(sv.SavedPane.SavedAlwaysThinkingOverride)
	pv.ultracodeOverride = prefs.CloneBoolPtr(sv.SavedPane.SavedUltracodeOverride)
	pv.providerInstanceOverride = sv.SavedPane.SavedProviderInstanceOverride
	pv.creating.pinnedBottom = sv.SavedPane.SavedPinnedBottom
	pv.scroll.Y = sv.SavedPane.SavedScrollY
	pv.attachments = agentchat.CloneStrings(sv.SavedPane.SavedAttachments)
	pv.media = agentchat.CloneMedia(sv.SavedPane.SavedMedia)
	if len(pv.attachments) > 0 || len(pv.media) > 0 {
		pv.media, pv.attachments = agentNormalizeMediaAndAttachments(pv.media, pv.attachments)
	}
	pv.triggerUI.micDenied = false
	pv.triggerUI.micDeniedMsg = ""
	pv.selectedSkills = agentchat.CloneSkills(sv.SavedPane.SavedSelectedSkills)
	pv.mentions = agentchat.CloneMentions(sv.SavedPane.SavedMentions)
	pv.reqDeck.reqQuestionIdx = sv.SavedPane.SavedReqQuestionIdx
	pv.reqDeck.reqActiveID = sv.SavedPane.SavedReqActiveID
	pv.reqDeck.reqScopeSession = sv.SavedPane.SavedReqScopeSession
	pv.reqDeck.reqDraftAnswers = agentchat.CloneStringSliceMap(sv.SavedPane.SavedReqDraftAnswers)
	pv.reqDeck.reqOtherSelected = agentchat.CloneBoolMap(sv.SavedPane.SavedReqOtherSelected)
	pv.reqDeck.reqOtherText = agentchat.CloneStringMap(sv.SavedPane.SavedReqOtherText)
	pv.reqDeck.reqMultiSelect = agentchat.CloneBoolMap(sv.SavedPane.SavedReqMultiSelect)
	pv.resetComposerTransientState()
}

func (a *app) resetInFlightAgentTurnState() {
	for _, pv := range a.agent.panes {
		if pv != nil {
			pv.reqDeck.reqSubmitting = false
			pv.triggerUI.fileSearchLoading = false
			pv.creating.creatingSession = false
			pv.creating.creatingProjectID = ""
			pv.creating.creatingModel = ""
			pv.creating.creatingEffort = ""
			pv.creating.creatingSandbox = ""
			pv.creating.creatingOptItem = nil
			pv.creating.creatingSessionView = nil
		}
	}
	for _, sv := range a.agent.sessions {
		if sv != nil {
			sv.Compacting = false
		}
	}
}

func (a *app) agentStateDir() string {
	if a != nil {
		if d := strings.TrimSpace(a.agent.stateDir); d != "" {
			return filepath.Clean(d)
		}
		if d := strings.TrimSpace(a.server.Cfg.StateDir); d != "" {
			return filepath.Clean(d)
		}
	}
	if d, err := pathfmt.DefaultStateDir(); err == nil && strings.TrimSpace(d) != "" {
		return filepath.Clean(d)
	}
	if a != nil && a.winLifecycle.runtimeReady && mygo.App != nil {
		if d, err := mygo.App.Path(mygo.PathUserData); err == nil && strings.TrimSpace(d) != "" {
			return filepath.Clean(d)
		}
	}
	return filepath.Join(os.TempDir(), "kong-state")
}

func (a *app) agentSavePastedBytes(ownerKey, prefix, ext string, raw []byte) (string, error) {
	if len(raw) == 0 {
		return "", errors.New("pasted payload is empty")
	}
	cleanExt := strings.ToLower(strings.TrimSpace(ext))
	if cleanExt != "" && !strings.HasPrefix(cleanExt, ".") {
		cleanExt = "." + cleanExt
	}
	if prefix == "" {
		prefix = "paste"
	}
	cleanKey := kit.SanitizeOwnerKey(ownerKey)
	dir := filepath.Join(a.agentStateDir(), "pasted-images", cleanKey)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	for ts := time.Now().UnixNano(); ; ts++ {
		candidate := filepath.Join(dir, fmt.Sprintf("%s-%d%s", prefix, ts, cleanExt))
		f, err := os.OpenFile(candidate, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			if os.IsExist(err) {
				continue
			}
			return "", err
		}
		_, writeErr := f.Write(raw)
		closeErr := f.Close()
		if writeErr != nil {
			_ = os.Remove(candidate)
			return "", writeErr
		}
		if closeErr != nil {
			_ = os.Remove(candidate)
			return "", closeErr
		}
		abs, err := filepath.Abs(candidate)
		if err != nil {
			return candidate, nil
		}
		return abs, nil
	}
}

// codexSavePastedImage persists clipboard PNG bytes under <StateDir>/pasted-images/<ownerKey>/ and returns the absolute file path.
func (a *app) agentSavePastedImage(ownerKey string, pngBytes []byte) (string, error) {
	if len(pngBytes) == 0 {
		return "", errors.New("pasted image payload is empty")
	}
	return a.agentSavePastedBytes(ownerKey, "paste", ".png", pngBytes)
}

func (a *app) agentCleanupSessionPastedImages(sessionID string) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	cleanKey := kit.SanitizeOwnerKey(sessionID)
	if cleanKey == "" || cleanKey == "draft" {
		return
	}
	root := filepath.Clean(filepath.Join(a.agentStateDir(), "pasted-images"))
	target := filepath.Clean(filepath.Join(root, cleanKey))
	if filepath.Dir(target) != root {
		return
	}
	_ = os.RemoveAll(target)
}

func agentAudioMIMETypeForExt(ext string) string {
	switch strings.ToLower(strings.TrimSpace(ext)) {
	case ".wav":
		return "audio/wav"
	case ".mp3":
		return "audio/mpeg"
	case ".m4a", ".mp4":
		return "audio/mp4"
	case ".aac":
		return "audio/aac"
	case ".ogg", ".oga":
		return "audio/ogg"
	case ".flac":
		return "audio/flac"
	case ".webm":
		return "audio/webm"
	case ".opus":
		return "audio/opus"
	default:
		return ""
	}
}

func agentMediaURLDisplayName(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) >= 5 && strings.EqualFold(trimmed[:5], "data:") {
		header, _, found := strings.Cut(trimmed[5:], ",")
		if found {
			mimeType := strings.ToLower(strings.TrimSpace(strings.Split(header, ";")[0]))
			if strings.HasPrefix(mimeType, "audio/") {
				return "audio"
			}
			if strings.HasPrefix(mimeType, "image/") {
				return "image"
			}
		}
		return "media"
	}
	if parsed, err := url.Parse(trimmed); err == nil {
		base := path.Base(parsed.Path)
		if base != "" && base != "/" && base != "." {
			return base
		}
		if parsed.Host != "" {
			return parsed.Host
		}
	}
	return trimmed
}

func agentIsRemoteAudioURL(rawURL, mimeType string) bool {
	lowerURL := strings.ToLower(strings.TrimSpace(rawURL))
	if strings.HasPrefix(lowerURL, "data:audio/") || strings.HasPrefix(strings.ToLower(strings.TrimSpace(mimeType)), "audio/") {
		return true
	}
	if parsed, err := url.Parse(strings.TrimSpace(rawURL)); err == nil && parsed.Path != "" {
		return agentproto.IsAudioAttachmentExt(parsed.Path)
	}
	return agentproto.IsAudioAttachmentExt(rawURL)
}

func agentClassifyLocalMedia(cleanPath string) agentproto.MediaInput {
	name := filepath.Base(cleanPath)
	switch {
	case agentproto.IsImageAttachmentExt(cleanPath):
		return agentproto.MediaInput{
			Kind:   agentproto.MediaKindLocalImage,
			Path:   cleanPath,
			Name:   name,
			Detail: agentproto.ImageDetailAuto,
		}
	case agentproto.IsAudioAttachmentExt(cleanPath):
		return agentproto.MediaInput{
			Kind:     agentproto.MediaKindLocalAudio,
			Path:     cleanPath,
			Name:     name,
			MimeType: agentAudioMIMETypeForExt(filepath.Ext(cleanPath)),
		}
	default:
		return agentproto.MediaInput{
			Kind: agentproto.MediaKindFile,
			Path: cleanPath,
			Name: name,
		}
	}
}

func agentNormalizeMediaItem(raw agentproto.MediaInput) (agentproto.MediaInput, string, bool) {
	item := raw
	item.Kind = strings.TrimSpace(item.Kind)
	item.Path = strings.TrimSpace(item.Path)
	item.URL = strings.TrimSpace(item.URL)
	item.FileID = strings.TrimSpace(item.FileID)
	item.Name = strings.TrimSpace(item.Name)
	item.MimeType = strings.TrimSpace(item.MimeType)
	item.Detail = strings.TrimSpace(item.Detail)

	if item.Kind == "" {
		switch {
		case item.Path != "":
			inferred := agentClassifyLocalMedia(item.Path)
			item.Kind = inferred.Kind
			if item.Detail == "" {
				item.Detail = inferred.Detail
			}
			if item.MimeType == "" {
				item.MimeType = inferred.MimeType
			}
		case item.URL != "" || item.FileID != "":
			if agentIsRemoteAudioURL(item.URL, item.MimeType) {
				item.Kind = agentproto.MediaKindAudio
			} else {
				item.Kind = agentproto.MediaKindImage
			}
		}
	}

	var key string
	switch {
	case item.Path != "":
		key = "path:" + item.Path
	case item.URL != "":
		key = "url:" + item.URL
	case item.FileID != "":
		key = "file:" + item.FileID
	default:
		return agentproto.MediaInput{}, "", false
	}

	if item.Name == "" {
		if item.Path != "" {
			item.Name = filepath.Base(item.Path)
		} else if item.URL != "" {
			item.Name = agentMediaURLDisplayName(item.URL)
		} else {
			item.Name = item.FileID
		}
	}
	if item.Kind == agentproto.MediaKindLocalImage || item.Kind == agentproto.MediaKindImage {
		if norm := agentproto.NormalizeImageDetail(item.Detail); norm != "" {
			item.Detail = norm
		} else {
			item.Detail = agentproto.ImageDetailAuto
		}
	} else {
		item.Detail = ""
	}
	return item, key, true
}

func agentNormalizeMediaAndAttachments(media []agentproto.MediaInput, attachments []string) ([]agentproto.MediaInput, []string) {
	seenMedia := make(map[string]struct{}, len(media)+len(attachments))
	seenPaths := make(map[string]struct{}, len(media)+len(attachments))
	outMedia := make([]agentproto.MediaInput, 0, len(media)+len(attachments))
	outAtts := make([]string, 0, len(media)+len(attachments))

	addAtt := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		if _, exists := seenPaths[p]; exists {
			return
		}
		seenPaths[p] = struct{}{}
		outAtts = append(outAtts, p)
	}

	for _, raw := range media {
		item, key, ok := agentNormalizeMediaItem(raw)
		if !ok {
			continue
		}
		if _, dup := seenMedia[key]; dup {
			continue
		}
		seenMedia[key] = struct{}{}
		outMedia = append(outMedia, item)
		if item.Path != "" {
			addAtt(item.Path)
		}
	}

	for _, rawPath := range attachments {
		clean := strings.TrimSpace(rawPath)
		if clean == "" {
			continue
		}
		addAtt(clean)
		if _, dup := seenMedia["path:"+clean]; !dup {
			seenMedia["path:"+clean] = struct{}{}
			outMedia = append(outMedia, agentClassifyLocalMedia(clean))
		}
	}

	if len(outMedia) == 0 {
		outMedia = nil
	}
	if len(outAtts) == 0 {
		outAtts = nil
	}
	return outMedia, outAtts
}

func agentHasSendableContent(pv *agentPaneView) bool {
	if pv == nil {
		return false
	}
	return strings.TrimSpace(pv.draft) != "" ||
		len(pv.media) > 0 ||
		len(pv.attachments) > 0 ||
		len(pv.selectedSkills) > 0 ||
		len(pv.mentions) > 0
}

func (a *app) agentAttachMedia(blockID string, items ...agentproto.MediaInput) {
	if a == nil || blockID == "" || len(items) == 0 {
		return
	}
	pv := a.agent.ensurePaneView(blockID)
	baseMedia, baseAtts := agentNormalizeMediaAndAttachments(pv.media, pv.attachments)
	seen := make(map[string]struct{}, len(baseMedia)+len(items))
	for _, existing := range baseMedia {
		if _, key, ok := agentNormalizeMediaItem(existing); ok {
			seen[key] = struct{}{}
		}
	}
	seenPaths := make(map[string]struct{}, len(baseAtts))
	for _, p := range baseAtts {
		seenPaths[p] = struct{}{}
	}

	changed := false
	for _, raw := range items {
		item, key, ok := agentNormalizeMediaItem(raw)
		if !ok {
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		if item.Kind == agentproto.MediaKindLocalAudio && item.DurationMs <= 0 && item.Path != "" {
			if meta := a.voice().ProbeAudioMeta(item.Path); meta.Duration > 0 {
				item.DurationMs = meta.Duration.Milliseconds()
			}
		}
		seen[key] = struct{}{}
		baseMedia = append(baseMedia, item)
		if item.Path != "" {
			if _, exists := seenPaths[item.Path]; !exists {
				seenPaths[item.Path] = struct{}{}
				baseAtts = append(baseAtts, item.Path)
			}
		}
		changed = true
	}

	if changed {
		pv.media = baseMedia
		pv.attachments = baseAtts
		a.invalidateAllWindows()
	}
}

func (a *app) agentAttachDataURI(blockID, raw string) bool {
	if a == nil || blockID == "" {
		return false
	}
	mimeType, ext, isImage, isAudio, data, ok := kit.DecodeDataURI(raw)
	if !ok || (!isImage && !isAudio) || len(data) == 0 {
		return false
	}
	ownerKey := kit.SanitizeOwnerKey(blockID)
	if blk := a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
		ownerKey = kit.SanitizeOwnerKey(blk.SessionID)
	}
	savedPath, err := a.agentSavePastedBytes(ownerKey, "pasted", ext, data)
	if err != nil {
		return false
	}
	if isImage {
		a.agentAttachMedia(blockID, agentproto.MediaInput{
			Kind:     agentproto.MediaKindLocalImage,
			Path:     savedPath,
			Name:     filepath.Base(savedPath),
			Detail:   agentproto.ImageDetailAuto,
			MimeType: mimeType,
		})
		return true
	}
	var durMs int64
	if meta := a.voice().ProbeAudioMeta(savedPath); meta.Duration > 0 {
		durMs = meta.Duration.Milliseconds()
	}
	a.agentAttachMedia(blockID, agentproto.MediaInput{
		Kind:       agentproto.MediaKindLocalAudio,
		Path:       savedPath,
		Name:       filepath.Base(savedPath),
		DurationMs: durMs,
		MimeType:   mimeType,
	})
	return true
}

func (a *app) agentAttachDroppedURLs(blockID string, urls []string) (attached int, textURLs []string) {
	if a == nil || blockID == "" || len(urls) == 0 {
		return 0, nil
	}
	for _, raw := range urls {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if len(trimmed) >= 5 && strings.EqualFold(trimmed[:5], "data:") {
			if a.agentAttachDataURI(blockID, trimmed) {
				attached++
			} else {
				textURLs = append(textURLs, trimmed)
			}
			continue
		}
		parsed, err := url.Parse(trimmed)
		if err != nil {
			textURLs = append(textURLs, trimmed)
			continue
		}
		switch strings.ToLower(parsed.Scheme) {
		case "file":
			localPath := strings.TrimSpace(parsed.Path)
			if localPath != "" {
				a.agentAttachFiles(blockID, localPath)
				attached++
			}
		case "http", "https":
			switch {
			case agentproto.IsAudioAttachmentExt(parsed.Path):
				a.agentAttachMedia(blockID, agentproto.MediaInput{
					Kind: agentproto.MediaKindAudio,
					URL:  trimmed,
					Name: agentMediaURLDisplayName(trimmed),
				})
				attached++
			case agentproto.IsImageAttachmentExt(parsed.Path):
				a.agentAttachMedia(blockID, agentproto.MediaInput{
					Kind:   agentproto.MediaKindImage,
					URL:    trimmed,
					Name:   agentMediaURLDisplayName(trimmed),
					Detail: agentproto.ImageDetailAuto,
				})
				attached++
			default:
				textURLs = append(textURLs, trimmed)
			}
		default:
			textURLs = append(textURLs, trimmed)
		}
	}
	return attached, textURLs
}

func (a *app) agentRemoveMedia(blockID string, idx int) {
	if a == nil || blockID == "" {
		return
	}
	pv := a.agent.panes[blockID]
	if pv == nil || idx < 0 || idx >= len(pv.media) {
		return
	}
	removed := pv.media[idx]
	pv.media = append(pv.media[:idx], pv.media[idx+1:]...)
	if removed.Path != "" && len(pv.attachments) > 0 {
		filtered := make([]string, 0, len(pv.attachments))
		for _, p := range pv.attachments {
			if p != removed.Path {
				filtered = append(filtered, p)
			}
		}
		pv.attachments = filtered
	}
	if len(pv.media) == 0 && len(pv.attachments) == 0 {
		pv.media = nil
		pv.attachments = nil
	} else {
		// Sync any remaining local media paths into pv.attachments without restoring removed entries.
		seen := make(map[string]struct{}, len(pv.attachments))
		for _, p := range pv.attachments {
			seen[p] = struct{}{}
		}
		for _, m := range pv.media {
			if m.Path != "" {
				if _, ok := seen[m.Path]; !ok {
					seen[m.Path] = struct{}{}
					pv.attachments = append(pv.attachments, m.Path)
				}
			}
		}
	}
	a.invalidateAllWindows()
}

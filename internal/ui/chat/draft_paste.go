package chat

import (
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	"math"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

func agentTokenUsageEqual(a, b *agentproto.TokenUsageSnapshot) bool {
	return reflect.DeepEqual(a, b)
}

func (pv *PaneView) ResetComposerTransientState() {
	if pv == nil {
		return
	}
	pv.TriggerUI.ComposerTriggerKind = ""
	pv.TriggerUI.composerTriggerStart = 0
	pv.TriggerUI.composerTriggerEnd = 0
	pv.TriggerUI.composerTriggerQuery = ""
	pv.TriggerUI.composerTriggerIdx = 0
	pv.TriggerUI.composerTriggerShown = ""
	pv.TriggerUI.fileHits = nil
	pv.TriggerUI.fileSearchLoading = false
	pv.TriggerUI.fileSearchSeq++
	if pv.TriggerUI.fileSearchTimer != nil {
		pv.TriggerUI.fileSearchTimer.Stop()
		pv.TriggerUI.fileSearchTimer = nil
	}
	pv.TriggerUI.memo.detectValid = false
	pv.TriggerUI.memo.popupValid = false
	pv.TriggerUI.PendingTextReplace = nil
	pv.Citations.citationSelection = nil
	pv.MdLayout.chatSelectionText = ""
	if pv.TransUI.SelectionPopup != nil {
		pv.TransUI.SelectionPopup.CancelStream()
		pv.TransUI.SelectionPopup = nil
	}
	pv.Citations.CitationComment = nil
	pv.Citations.citationPendingReveal = nil
	pv.Citations.citationPendingRevealAlt = nil
	pv.Citations.CitationHighlight = citation.Citation{}
	pv.Citations.CitationHighlightAlt = nil
	pv.Citations.citationHighlightUntil = time.Time{}
	pv.ReqDeck.ContextPopoverOpen = false
	pv.ReqDeck.CreationPopoverOpen = false
	pv.ReqDeck.reqSubmitting = false
	pv.TransUI.ReqSeq++
	pv.TransUI.Busy = false
	pv.TransUI.Err = ""
	pv.TransUI.FailedDraft = ""
	pv.TransUI.FailedSteer = false
}

func (pv *PaneView) clearRequestDraft() {
	if pv == nil {
		return
	}
	pv.ReqDeck.ReqQuestionIdx = 0
	pv.ReqDeck.ReqActiveID = ""
	pv.ReqDeck.reqScopeSession = false
	pv.ReqDeck.ReqDraftAnswers = nil
	pv.ReqDeck.ReqOtherSelected = nil
	pv.ReqDeck.ReqOtherText = nil
	pv.ReqDeck.ReqMultiSelect = nil
	pv.ReqDeck.reqSubmitting = false
	pv.ReqDeck.ReqTranslationErrors = nil
	pv.ReqDeck.ReqFailedDecisions = nil
}

func (pv *PaneView) ClearDraftAll() {
	if pv == nil {
		return
	}
	pv.Draft = ""
	pv.PickerUI.EngineOverride = ""
	pv.PickerUI.ModelOverride = ""
	pv.PickerUI.EffortOverride = ""
	pv.PickerUI.SandboxOverride = ""
	pv.PickerUI.ContextWindowOverride = ""
	pv.AlwaysThinkingOverride = nil
	pv.UltracodeOverride = nil
	pv.ProviderInstanceOverride = ""
	pv.ComposerSelApplied = prefs.ComposerProjectSelection{}
	pv.Attachments = nil
	pv.Media = nil
	pv.TriggerUI.MicDenied = false
	pv.TriggerUI.MicDeniedMsg = ""
	pv.SelectedSkills = nil
	pv.Mentions = nil
	pv.clearRequestDraft()
	pv.ResetComposerTransientState()
}

func captureAgentPaneDraft(pv *PaneView) agentPaneDraft {
	if pv == nil {
		return agentPaneDraft{}
	}
	return agentPaneDraft{
		Draft:                    pv.Draft,
		EngineOverride:           pv.PickerUI.EngineOverride,
		ModelOverride:            pv.PickerUI.ModelOverride,
		EffortOverride:           pv.PickerUI.EffortOverride,
		SandboxOverride:          pv.PickerUI.SandboxOverride,
		ContextWindowOverride:    pv.PickerUI.ContextWindowOverride,
		AlwaysThinkingOverride:   prefs.CloneBoolPtr(pv.AlwaysThinkingOverride),
		UltracodeOverride:        prefs.CloneBoolPtr(pv.UltracodeOverride),
		ProviderInstanceOverride: pv.ProviderInstanceOverride,
		ScrollY:                  pv.Scroll.Y,
		PinnedBottom:             pv.Creating.PinnedBottom,
		Attachments:              agentchat.CloneStrings(pv.Attachments),
		Media:                    agentchat.CloneMedia(pv.Media),
		SelectedSkills:           agentchat.CloneSkills(pv.SelectedSkills),
		Mentions:                 agentchat.CloneMentions(pv.Mentions),
		ReqQuestionIdx:           pv.ReqDeck.ReqQuestionIdx,
		ReqActiveID:              pv.ReqDeck.ReqActiveID,
		ReqScopeSession:          pv.ReqDeck.reqScopeSession,
		ReqDraftAnswers:          agentchat.CloneStringSliceMap(pv.ReqDeck.ReqDraftAnswers),
		ReqOtherSelected:         agentchat.CloneBoolMap(pv.ReqDeck.ReqOtherSelected),
		ReqOtherText:             agentchat.CloneStringMap(pv.ReqDeck.ReqOtherText),
		ReqMultiSelect:           agentchat.CloneBoolMap(pv.ReqDeck.ReqMultiSelect),
	}
}

func ApplyAgentPaneDraftToSession(sv *SessionView, pv *PaneView) {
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
	sv.SavedPane.SavedPinnedTopKey = ""
	if pv.ScrollAnchor.PinnedTopFollow {
		sv.SavedPane.SavedPinnedTopKey = pv.ScrollAnchor.PinnedTopStageKey
	}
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

func restoreAgentPaneDraftFromSession(pv *PaneView, sv *SessionView) {
	if pv == nil || sv == nil {
		return
	}
	pv.Draft = sv.SavedPane.SavedDraft
	pv.PickerUI.EngineOverride = sv.SavedPane.SavedEngineOverride
	pv.PickerUI.ModelOverride = sv.SavedPane.SavedModelOverride
	pv.PickerUI.EffortOverride = sv.SavedPane.SavedEffortOverride
	pv.PickerUI.SandboxOverride = sv.SavedPane.SavedSandboxOverride
	pv.PickerUI.ContextWindowOverride = sv.SavedPane.SavedContextWindowOverride
	pv.AlwaysThinkingOverride = prefs.CloneBoolPtr(sv.SavedPane.SavedAlwaysThinkingOverride)
	pv.UltracodeOverride = prefs.CloneBoolPtr(sv.SavedPane.SavedUltracodeOverride)
	pv.ProviderInstanceOverride = sv.SavedPane.SavedProviderInstanceOverride
	pv.Creating.PinnedBottom = sv.SavedPane.SavedPinnedBottom
	pv.Scroll.Y = sv.SavedPane.SavedScrollY
	pv.ScrollAnchor.RestoredPinKey = sv.SavedPane.SavedPinnedTopKey
	pv.Attachments = agentchat.CloneStrings(sv.SavedPane.SavedAttachments)
	pv.Media = agentchat.CloneMedia(sv.SavedPane.SavedMedia)
	if len(pv.Attachments) > 0 || len(pv.Media) > 0 {
		pv.Media, pv.Attachments = AgentNormalizeMediaAndAttachments(pv.Media, pv.Attachments)
	}
	pv.TriggerUI.MicDenied = false
	pv.TriggerUI.MicDeniedMsg = ""
	pv.SelectedSkills = agentchat.CloneSkills(sv.SavedPane.SavedSelectedSkills)
	pv.Mentions = agentchat.CloneMentions(sv.SavedPane.SavedMentions)
	pv.ReqDeck.ReqQuestionIdx = sv.SavedPane.SavedReqQuestionIdx
	pv.ReqDeck.ReqActiveID = sv.SavedPane.SavedReqActiveID
	pv.ReqDeck.reqScopeSession = sv.SavedPane.SavedReqScopeSession
	pv.ReqDeck.ReqDraftAnswers = agentchat.CloneStringSliceMap(sv.SavedPane.SavedReqDraftAnswers)
	pv.ReqDeck.ReqOtherSelected = agentchat.CloneBoolMap(sv.SavedPane.SavedReqOtherSelected)
	pv.ReqDeck.ReqOtherText = agentchat.CloneStringMap(sv.SavedPane.SavedReqOtherText)
	pv.ReqDeck.ReqMultiSelect = agentchat.CloneBoolMap(sv.SavedPane.SavedReqMultiSelect)
	pv.ResetComposerTransientState()
}

func (a *Controller) resetInFlightAgentTurnState() {
	for _, pv := range a.State.Panes {
		if pv != nil {
			pv.ReqDeck.reqSubmitting = false
			pv.TriggerUI.fileSearchLoading = false
			pv.Creating.CreatingSession = false
			pv.Creating.CreatingProjectID = ""
			pv.Creating.CreatingModel = ""
			pv.Creating.CreatingEffort = ""
			pv.Creating.CreatingSandbox = ""
			pv.Creating.CreatingOptItem = nil
			pv.Creating.CreatingSessionView = nil
		}
	}
	for _, sv := range a.State.Sessions {
		if sv != nil {
			sv.Compacting = false
		}
	}
}

func (a *Controller) AgentStateDir() string {
	if a != nil {
		if d := strings.TrimSpace(a.State.StateDir); d != "" {
			return filepath.Clean(d)
		}
		if d := strings.TrimSpace(a.Host.ServerStateDir()); d != "" {
			return filepath.Clean(d)
		}
	}
	if d, err := pathfmt.DefaultStateDir(); err == nil && strings.TrimSpace(d) != "" {
		return filepath.Clean(d)
	}
	if a != nil && a.Host.RuntimeReady() && mygo.App != nil {
		if d, err := mygo.App.Path(mygo.PathUserData); err == nil && strings.TrimSpace(d) != "" {
			return filepath.Clean(d)
		}
	}
	return filepath.Join(os.TempDir(), "kong-state")
}

func (a *Controller) AgentSavePastedBytes(ownerKey, prefix, ext string, raw []byte) (string, error) {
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
	dir := filepath.Join(a.AgentStateDir(), "pasted-images", cleanKey)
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
func (a *Controller) agentSavePastedImage(ownerKey string, pngBytes []byte) (string, error) {
	if len(pngBytes) == 0 {
		return "", errors.New("pasted image payload is empty")
	}
	return a.AgentSavePastedBytes(ownerKey, "paste", ".png", pngBytes)
}

func (a *Controller) AgentCleanupSessionPastedImages(sessionID string) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	cleanKey := kit.SanitizeOwnerKey(sessionID)
	if cleanKey == "" || cleanKey == "draft" {
		return
	}
	root := filepath.Clean(filepath.Join(a.AgentStateDir(), "pasted-images"))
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

func agentVideoMIMETypeForExt(ext string) string {
	switch strings.ToLower(strings.TrimSpace(ext)) {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".mov":
		return "video/quicktime"
	case ".mkv":
		return "video/x-matroska"
	case ".avi":
		return "video/x-msvideo"
	case ".mpg", ".mpeg":
		return "video/mpeg"
	case ".3gp":
		return "video/3gpp"
	case ".ogv":
		return "video/ogg"
	case ".m2ts":
		return "video/mp2t"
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
			if strings.HasPrefix(mimeType, "video/") {
				return "video"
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

func agentIsRemoteVideoURL(rawURL, mimeType string) bool {
	lowerURL := strings.ToLower(strings.TrimSpace(rawURL))
	if strings.HasPrefix(lowerURL, "data:video/") || strings.HasPrefix(strings.ToLower(strings.TrimSpace(mimeType)), "video/") {
		return true
	}
	if parsed, err := url.Parse(strings.TrimSpace(rawURL)); err == nil && parsed.Path != "" {
		return agentproto.IsVideoAttachmentExt(parsed.Path)
	}
	return agentproto.IsVideoAttachmentExt(rawURL)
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
	case agentproto.IsVideoAttachmentExt(cleanPath):
		return agentproto.MediaInput{
			Kind:     agentproto.MediaKindLocalVideo,
			Path:     cleanPath,
			Name:     name,
			MimeType: agentVideoMIMETypeForExt(filepath.Ext(cleanPath)),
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
			switch {
			case agentIsRemoteAudioURL(item.URL, item.MimeType):
				item.Kind = agentproto.MediaKindAudio
			case agentIsRemoteVideoURL(item.URL, item.MimeType):
				item.Kind = agentproto.MediaKindVideo
			default:
				item.Kind = agentproto.MediaKindImage
			}
		}
	}
	if item.Kind == agentproto.MediaKindLocalVideo && item.MimeType == "" && item.Path != "" {
		item.MimeType = agentVideoMIMETypeForExt(filepath.Ext(item.Path))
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

func AgentNormalizeMediaAndAttachments(media []agentproto.MediaInput, attachments []string) ([]agentproto.MediaInput, []string) {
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

func AgentMediaDedupKey(raw agentproto.MediaInput) (string, bool) {
	_, key, ok := agentNormalizeMediaItem(raw)
	return key, ok
}

func AgentMediaToCitation(raw agentproto.MediaInput) (citation.Citation, bool) {
	item, _, ok := agentNormalizeMediaItem(raw)
	if !ok {
		return citation.Citation{}, false
	}
	cit := citation.Citation{
		Version:    citation.Version,
		Path:       item.Path,
		MediaKind:  item.Kind,
		MediaURL:   item.URL,
		FileID:     item.FileID,
		Name:       item.Name,
		Detail:     item.Detail,
		DurationMs: item.DurationMs,
		MimeType:   item.MimeType,
	}
	if !cit.Valid() {
		return citation.Citation{}, false
	}
	return cit, true
}

func AgentCitationToMedia(cit citation.Citation) (agentproto.MediaInput, bool) {
	if !cit.IsMedia() {
		return agentproto.MediaInput{}, false
	}
	item, _, ok := agentNormalizeMediaItem(agentproto.MediaInput{
		Kind:       cit.MediaKind,
		Path:       cit.Path,
		URL:        cit.MediaURL,
		FileID:     cit.FileID,
		Name:       cit.Name,
		Detail:     cit.Detail,
		DurationMs: cit.DurationMs,
		MimeType:   cit.MimeType,
	})
	return item, ok
}

func AgentExtractInlineCitationMedia(prompt string) ([]agentproto.MediaInput, []string) {
	if !strings.Contains(prompt, "[") {
		return nil, nil
	}
	matches := citation.Collect(prompt)
	if len(matches) == 0 {
		return nil, nil
	}
	var raw []agentproto.MediaInput
	for _, m := range matches {
		if item, ok := AgentCitationToMedia(m.Citation); ok {
			raw = append(raw, item)
		}
	}
	if len(raw) == 0 {
		return nil, nil
	}
	return AgentNormalizeMediaAndAttachments(raw, nil)
}

func AgentFilterMediaNotInPrompt(prompt string, media []agentproto.MediaInput, attachments []string) ([]agentproto.MediaInput, []string) {
	baseMedia, baseAtts := AgentNormalizeMediaAndAttachments(media, attachments)
	inlineMedia, _ := AgentExtractInlineCitationMedia(prompt)
	if len(inlineMedia) == 0 || (len(baseMedia) == 0 && len(baseAtts) == 0) {
		return baseMedia, baseAtts
	}
	inlineKeys := make(map[string]struct{}, len(inlineMedia))
	for _, m := range inlineMedia {
		if key, ok := AgentMediaDedupKey(m); ok {
			inlineKeys[key] = struct{}{}
		}
	}
	outMedia := make([]agentproto.MediaInput, 0, len(baseMedia))
	for _, m := range baseMedia {
		if key, ok := AgentMediaDedupKey(m); ok {
			if _, covered := inlineKeys[key]; covered {
				continue
			}
		}
		outMedia = append(outMedia, m)
	}
	outAtts := make([]string, 0, len(baseAtts))
	for _, p := range baseAtts {
		if _, covered := inlineKeys["path:"+strings.TrimSpace(p)]; covered {
			continue
		}
		outAtts = append(outAtts, p)
	}
	if len(outMedia) == 0 {
		outMedia = nil
	}
	if len(outAtts) == 0 {
		outAtts = nil
	}
	return outMedia, outAtts
}

func AgentCombinePromptAndExplicitMedia(prompt string, media []agentproto.MediaInput, attachments []string) ([]agentproto.MediaInput, []string) {
	inlineMedia, inlineAtts := AgentExtractInlineCitationMedia(prompt)
	if len(inlineMedia) == 0 && len(inlineAtts) == 0 {
		return AgentNormalizeMediaAndAttachments(media, attachments)
	}
	combinedMedia := make([]agentproto.MediaInput, 0, len(inlineMedia)+len(media))
	combinedMedia = append(combinedMedia, inlineMedia...)
	combinedMedia = append(combinedMedia, media...)
	combinedAtts := make([]string, 0, len(inlineAtts)+len(attachments))
	combinedAtts = append(combinedAtts, inlineAtts...)
	combinedAtts = append(combinedAtts, attachments...)
	return AgentNormalizeMediaAndAttachments(combinedMedia, combinedAtts)
}

func AgentHasSendableComposerContent(draft string, pv *PaneView) bool {
	if strings.TrimSpace(draft) != "" {
		return true
	}
	if pv == nil {
		return false
	}
	return len(pv.Media) > 0 ||
		len(pv.Attachments) > 0 ||
		len(pv.SelectedSkills) > 0 ||
		len(pv.Mentions) > 0
}

func agentHasSendableContent(pv *PaneView) bool {
	if pv == nil {
		return false
	}
	return AgentHasSendableComposerContent(pv.Draft, pv)
}

func (a *Controller) AgentAttachMedia(blockID string, items ...agentproto.MediaInput) {
	if a == nil || blockID == "" || len(items) == 0 {
		return
	}
	pv := a.State.EnsurePaneView(blockID)
	baseMedia, _ := AgentNormalizeMediaAndAttachments(pv.Media, pv.Attachments)
	inlineMedia, _ := AgentExtractInlineCitationMedia(pv.Draft)

	seen := make(map[string]struct{}, len(baseMedia)+len(inlineMedia)+len(items))
	for _, m := range baseMedia {
		if key, ok := AgentMediaDedupKey(m); ok {
			seen[key] = struct{}{}
		}
	}
	for _, m := range inlineMedia {
		if key, ok := AgentMediaDedupKey(m); ok {
			seen[key] = struct{}{}
		}
	}

	var serialized strings.Builder
	added := 0
	for _, raw := range items {
		item, key, ok := agentNormalizeMediaItem(raw)
		if !ok {
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		if item.Kind == agentproto.MediaKindLocalAudio && item.DurationMs <= 0 && item.Path != "" {
			if voiceCtrl := a.Host.Voice(); voiceCtrl != nil {
				if meta := voiceCtrl.ProbeAudioMeta(item.Path); meta.Duration > 0 {
					item.DurationMs = meta.Duration.Milliseconds()
				}
			}
		}
		cit, citOK := AgentMediaToCitation(item)
		if !citOK {
			continue
		}
		seen[key] = struct{}{}
		serialized.WriteString(citation.Serialize(cit))
		serialized.WriteByte(' ')
		added++
	}
	if added == 0 {
		return
	}

	preDraft := pv.Draft
	runes := []rune(preDraft)
	start, end := len(runes), len(runes)
	if pv.TriggerUI.ComposerSelTracked {
		start = max(0, min(pv.TriggerUI.ComposerSelStart, len(runes)))
		end = max(start, min(pv.TriggerUI.ComposerSelEnd, len(runes)))
	}
	insertText := serialized.String()
	if start > 0 && runes[start-1] != '\n' && !unicode.IsSpace(runes[start-1]) {
		insertText = " " + insertText
	}
	postDraft := string(runes[:start]) + insertText + string(runes[end:])
	pv.Draft = postDraft

	newCaret := start + utf8.RuneCountInString(insertText)
	if prev := pv.TriggerUI.PendingTextReplace; prev != nil && prev.HasPre && preDraft == prev.PostText {
		prevEnd := prev.Start + utf8.RuneCountInString(prev.Text)
		if start == prevEnd && end == start {
			pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{
				Start:    prev.Start,
				End:      prev.End,
				Text:     prev.Text + insertText,
				HasPre:   true,
				PreText:  prev.PreText,
				PostText: postDraft,
			}
		} else {
			pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{
				Start:    0,
				End:      math.MaxInt,
				Text:     postDraft,
				HasPre:   true,
				PreText:  prev.PreText,
				PostText: postDraft,
			}
		}
	} else {
		pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{
			Start:    start,
			End:      end,
			Text:     insertText,
			HasPre:   true,
			PreText:  preDraft,
			PostText: postDraft,
		}
	}
	pv.TriggerUI.ComposerSelStart = newCaret
	pv.TriggerUI.ComposerSelEnd = newCaret
	pv.TriggerUI.ComposerSelTracked = true
	a.Host.InvalidateAllWindows()
}

func agentMediaHasRichPreview(m agentproto.MediaInput) bool {
	switch m.Kind {
	case agentproto.MediaKindLocalImage, agentproto.MediaKindImage,
		agentproto.MediaKindLocalAudio, agentproto.MediaKindAudio,
		agentproto.MediaKindLocalVideo, agentproto.MediaKindVideo:
		return true
	default:
		return false
	}
}

func (a *Controller) agentAttachDataURI(blockID, raw string) bool {
	if a == nil || blockID == "" {
		return false
	}
	mimeType, ext, isImage, isAudio, data, ok := kit.DecodeDataURI(raw)
	if !ok || (!isImage && !isAudio) || len(data) == 0 {
		return false
	}
	ownerKey := kit.SanitizeOwnerKey(blockID)
	if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
		ownerKey = kit.SanitizeOwnerKey(blk.SessionID)
	}
	savedPath, err := a.AgentSavePastedBytes(ownerKey, "pasted", ext, data)
	if err != nil {
		return false
	}
	if isImage {
		a.AgentAttachMedia(blockID, agentproto.MediaInput{
			Kind:     agentproto.MediaKindLocalImage,
			Path:     savedPath,
			Name:     filepath.Base(savedPath),
			Detail:   agentproto.ImageDetailAuto,
			MimeType: mimeType,
		})
		return true
	}
	var durMs int64
	if meta := a.Host.Voice().ProbeAudioMeta(savedPath); meta.Duration > 0 {
		durMs = meta.Duration.Milliseconds()
	}
	a.AgentAttachMedia(blockID, agentproto.MediaInput{
		Kind:       agentproto.MediaKindLocalAudio,
		Path:       savedPath,
		Name:       filepath.Base(savedPath),
		DurationMs: durMs,
		MimeType:   mimeType,
	})
	return true
}

func (a *Controller) agentAttachDroppedURLs(blockID string, urls []string) (attached int, textURLs []string) {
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
				a.AgentAttachFiles(blockID, localPath)
				attached++
			}
		case "http", "https":
			switch {
			case agentproto.IsAudioAttachmentExt(parsed.Path):
				a.AgentAttachMedia(blockID, agentproto.MediaInput{
					Kind: agentproto.MediaKindAudio,
					URL:  trimmed,
					Name: agentMediaURLDisplayName(trimmed),
				})
				attached++
			case agentproto.IsVideoAttachmentExt(parsed.Path):
				a.AgentAttachMedia(blockID, agentproto.MediaInput{
					Kind: agentproto.MediaKindVideo,
					URL:  trimmed,
					Name: agentMediaURLDisplayName(trimmed),
				})
				attached++
			case agentproto.IsImageAttachmentExt(parsed.Path):
				a.AgentAttachMedia(blockID, agentproto.MediaInput{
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

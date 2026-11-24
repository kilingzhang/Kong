package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo"
	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/internal/translate"
)

func cloneAgentStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	return append([]string(nil), in...)
}

func cloneAgentSkills(in []agentsvc.SkillInput) []agentsvc.SkillInput {
	if len(in) == 0 {
		return nil
	}
	return append([]agentsvc.SkillInput(nil), in...)
}

func cloneAgentMentions(in []agentsvc.MentionInput) []agentsvc.MentionInput {
	if len(in) == 0 {
		return nil
	}
	return append([]agentsvc.MentionInput(nil), in...)
}

func cloneAgentMedia(in []agentsvc.MediaInput) []agentsvc.MediaInput {
	if len(in) == 0 {
		return nil
	}
	return append([]agentsvc.MediaInput(nil), in...)
}

func cloneAgentStringSliceMap(in map[string][]string) map[string][]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string][]string, len(in))
	for k, v := range in {
		out[k] = append([]string(nil), v...)
	}
	return out
}

func cloneAgentBoolMap(in map[string]bool) map[string]bool {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]bool, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneAgentStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneAgentPendingRequest(r agentsvc.PendingRequest) agentsvc.PendingRequest {
	out := r
	if len(r.ExecpolicyAmendment) > 0 {
		out.ExecpolicyAmendment = append([]string(nil), r.ExecpolicyAmendment...)
	}
	if r.NetworkPolicyAmendment != nil {
		nr := *r.NetworkPolicyAmendment
		out.NetworkPolicyAmendment = &nr
	}
	if len(r.Changes) > 0 {
		out.Changes = append([]agentsvc.FileChangeSummary(nil), r.Changes...)
	}
	if r.Permissions != nil {
		perm := *r.Permissions
		perm.ReadRoots = cloneAgentStrings(r.Permissions.ReadRoots)
		perm.WriteRoots = cloneAgentStrings(r.Permissions.WriteRoots)
		perm.NetworkHosts = cloneAgentStrings(r.Permissions.NetworkHosts)
		perm.MacOSSummary = cloneAgentStrings(r.Permissions.MacOSSummary)
		out.Permissions = &perm
	}
	if len(r.Questions) > 0 {
		qs := make([]agentsvc.PendingQuestion, len(r.Questions))
		for i, q := range r.Questions {
			qs[i] = q
			if len(q.Options) > 0 {
				qs[i].Options = append([]agentsvc.PendingQuestionOption(nil), q.Options...)
			}
		}
		out.Questions = qs
	}
	if len(r.ElicitationFields) > 0 {
		fs := make([]agentsvc.ElicitationField, len(r.ElicitationFields))
		for i, f := range r.ElicitationFields {
			fc := f
			if len(f.Options) > 0 {
				fc.Options = append([]agentsvc.ElicitationOption(nil), f.Options...)
			}
			if len(f.Default) > 0 {
				fc.Default = append([]string(nil), f.Default...)
			}
			if f.MinValue != nil {
				v := *f.MinValue
				fc.MinValue = &v
			}
			if f.MaxValue != nil {
				v := *f.MaxValue
				fc.MaxValue = &v
			}
			if f.MinLength != nil {
				v := *f.MinLength
				fc.MinLength = &v
			}
			if f.MaxLength != nil {
				v := *f.MaxLength
				fc.MaxLength = &v
			}
			if f.MinItems != nil {
				v := *f.MinItems
				fc.MinItems = &v
			}
			if f.MaxItems != nil {
				v := *f.MaxItems
				fc.MaxItems = &v
			}
			fs[i] = fc
		}
		out.ElicitationFields = fs
	}
	return out
}

func cloneAgentPendingRequests(in []agentsvc.PendingRequest) []agentsvc.PendingRequest {
	if len(in) == 0 {
		return nil
	}
	out := make([]agentsvc.PendingRequest, len(in))
	for i, r := range in {
		out[i] = cloneAgentPendingRequest(r)
	}
	return out
}

func cloneAgentTokenUsage(tu *agentsvc.TokenUsageSnapshot) *agentsvc.TokenUsageSnapshot {
	if tu == nil {
		return nil
	}
	cp := *tu
	if tu.ModelContextWindow != nil {
		w := *tu.ModelContextWindow
		cp.ModelContextWindow = &w
	}
	return &cp
}

func agentTokenUsageEqual(a, b *agentsvc.TokenUsageSnapshot) bool {
	return reflect.DeepEqual(a, b)
}

// mergeCodexTokenUsageSpeed keeps the session's last measured decode rate when
// a refresh carries no new measurement, so the Speed strip never blanks to "—"
// while earlier data exists. A positive incoming rate always wins.
func mergeAgentTokenUsageSpeed(prev, next *agentsvc.TokenUsageSnapshot) *agentsvc.TokenUsageSnapshot {
	if next == nil {
		return nil
	}
	merged := cloneAgentTokenUsage(next)
	if merged.TokensPerSecond <= 0 && prev != nil && prev.TokensPerSecond > 0 {
		merged.TokensPerSecond = prev.TokensPerSecond
	}
	return merged
}

func agentPendingRequestsEqual(a, b []agentsvc.PendingRequest) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return reflect.DeepEqual(a, b)
}

func (pv *agentPaneView) resetComposerTransientM2() {
	if pv == nil {
		return
	}
	pv.composerTriggerKind = ""
	pv.composerTriggerStart = 0
	pv.composerTriggerEnd = 0
	pv.composerTriggerQuery = ""
	pv.composerTriggerIdx = 0
	pv.composerTriggerShown = ""
	pv.fileHits = nil
	pv.fileSearchLoading = false
	pv.fileSearchSeq++
	pv.pendingTextReplace = nil
	pv.citationSelection = nil
	pv.chatSelectionText = ""
	if pv.transSelectionPopup != nil {
		pv.transSelectionPopup.cancelStream()
		pv.transSelectionPopup = nil
	}
	pv.citationComment = nil
	pv.citationHighlight = assistantCitation{}
	pv.citationHighlightUntil = time.Time{}
	pv.contextPopoverOpen = false
	pv.creationPopoverOpen = false
	pv.workspacePopoverOpen = false
	pv.workspacePopoverView = ""
	pv.wsGitErr = ""
	pv.wsBranchesErr = ""
	pv.wsScriptErr = ""
	pv.reqSubmitting = false
	pv.transReqSeq++
	pv.transBusy = false
	pv.transErr = ""
	pv.transFailedDraft = ""
	pv.transFailedSteer = false
}

func (pv *agentPaneView) clearRequestDraft() {
	if pv == nil {
		return
	}
	pv.reqQuestionIdx = 0
	pv.reqActiveID = ""
	pv.reqScopeSession = false
	pv.reqDraftAnswers = nil
	pv.reqOtherSelected = nil
	pv.reqOtherText = nil
	pv.reqMultiSelect = nil
	pv.reqSubmitting = false
}

func (pv *agentPaneView) clearDraftAll() {
	if pv == nil {
		return
	}
	pv.draft = ""
	pv.engineOverride = ""
	pv.modelOverride = ""
	pv.effortOverride = ""
	pv.sandboxOverride = ""
	pv.contextWindowOverride = ""
	pv.alwaysThinkingOverride = nil
	pv.ultracodeOverride = nil
	pv.providerInstanceOverride = ""
	pv.composerSelApplied = composerProjectSelection{}
	pv.attachments = nil
	pv.media = nil
	pv.micDenied = false
	pv.micDeniedMsg = ""
	pv.selectedSkills = nil
	pv.mentions = nil
	pv.clearRequestDraft()
	pv.resetComposerTransientM2()
}

func captureAgentPaneDraft(pv *agentPaneView) agentPaneDraft {
	if pv == nil {
		return agentPaneDraft{}
	}
	return agentPaneDraft{
		draft:                    pv.draft,
		engineOverride:           pv.engineOverride,
		modelOverride:            pv.modelOverride,
		effortOverride:           pv.effortOverride,
		sandboxOverride:          pv.sandboxOverride,
		contextWindowOverride:    pv.contextWindowOverride,
		alwaysThinkingOverride:   cloneBoolPtr(pv.alwaysThinkingOverride),
		ultracodeOverride:        cloneBoolPtr(pv.ultracodeOverride),
		providerInstanceOverride: pv.providerInstanceOverride,
		scrollY:                  pv.scroll.Y,
		pinnedBottom:             pv.pinnedBottom,
		attachments:              cloneAgentStrings(pv.attachments),
		media:                    cloneAgentMedia(pv.media),
		selectedSkills:           cloneAgentSkills(pv.selectedSkills),
		mentions:                 cloneAgentMentions(pv.mentions),
		reqQuestionIdx:           pv.reqQuestionIdx,
		reqActiveID:              pv.reqActiveID,
		reqScopeSession:          pv.reqScopeSession,
		reqDraftAnswers:          cloneAgentStringSliceMap(pv.reqDraftAnswers),
		reqOtherSelected:         cloneAgentBoolMap(pv.reqOtherSelected),
		reqOtherText:             cloneAgentStringMap(pv.reqOtherText),
		reqMultiSelect:           cloneAgentBoolMap(pv.reqMultiSelect),
	}
}

func applyAgentPaneDraftToSession(sv *agentSessionView, pv *agentPaneView) {
	if sv == nil || pv == nil {
		return
	}
	d := captureAgentPaneDraft(pv)
	sv.savedDraft = d.draft
	sv.savedEngineOverride = d.engineOverride
	sv.savedModelOverride = d.modelOverride
	sv.savedEffortOverride = d.effortOverride
	sv.savedSandboxOverride = d.sandboxOverride
	sv.savedContextWindowOverride = d.contextWindowOverride
	sv.savedAlwaysThinkingOverride = cloneBoolPtr(d.alwaysThinkingOverride)
	sv.savedUltracodeOverride = cloneBoolPtr(d.ultracodeOverride)
	sv.savedProviderInstanceOverride = d.providerInstanceOverride
	sv.savedScrollY = d.scrollY
	sv.savedPinnedBottom = d.pinnedBottom
	sv.savedAttachments = d.attachments
	sv.savedMedia = d.media
	sv.savedSelectedSkills = d.selectedSkills
	sv.savedMentions = d.mentions
	sv.savedReqQuestionIdx = d.reqQuestionIdx
	sv.savedReqActiveID = d.reqActiveID
	sv.savedReqScopeSession = d.reqScopeSession
	sv.savedReqDraftAnswers = d.reqDraftAnswers
	sv.savedReqOtherSelected = d.reqOtherSelected
	sv.savedReqOtherText = d.reqOtherText
	sv.savedReqMultiSelect = d.reqMultiSelect
	sv.hasSavedPaneState = true
}

func restoreAgentPaneDraftFromSession(pv *agentPaneView, sv *agentSessionView) {
	if pv == nil || sv == nil {
		return
	}
	pv.draft = sv.savedDraft
	pv.engineOverride = sv.savedEngineOverride
	pv.modelOverride = sv.savedModelOverride
	pv.effortOverride = sv.savedEffortOverride
	pv.sandboxOverride = sv.savedSandboxOverride
	pv.contextWindowOverride = sv.savedContextWindowOverride
	pv.alwaysThinkingOverride = cloneBoolPtr(sv.savedAlwaysThinkingOverride)
	pv.ultracodeOverride = cloneBoolPtr(sv.savedUltracodeOverride)
	pv.providerInstanceOverride = sv.savedProviderInstanceOverride
	pv.pinnedBottom = sv.savedPinnedBottom
	pv.scroll.Y = sv.savedScrollY
	pv.attachments = cloneAgentStrings(sv.savedAttachments)
	pv.media = cloneAgentMedia(sv.savedMedia)
	if len(pv.attachments) > 0 || len(pv.media) > 0 {
		pv.media, pv.attachments = agentNormalizeMediaAndAttachments(pv.media, pv.attachments)
	}
	pv.micDenied = false
	pv.micDeniedMsg = ""
	pv.selectedSkills = cloneAgentSkills(sv.savedSelectedSkills)
	pv.mentions = cloneAgentMentions(sv.savedMentions)
	pv.reqQuestionIdx = sv.savedReqQuestionIdx
	pv.reqActiveID = sv.savedReqActiveID
	pv.reqScopeSession = sv.savedReqScopeSession
	pv.reqDraftAnswers = cloneAgentStringSliceMap(sv.savedReqDraftAnswers)
	pv.reqOtherSelected = cloneAgentBoolMap(sv.savedReqOtherSelected)
	pv.reqOtherText = cloneAgentStringMap(sv.savedReqOtherText)
	pv.reqMultiSelect = cloneAgentBoolMap(sv.savedReqMultiSelect)
	pv.resetComposerTransientM2()
}

func (a *app) resetInFlightAgentM2State() {
	for _, pv := range a.agent.panes {
		if pv != nil {
			pv.reqSubmitting = false
			pv.fileSearchLoading = false
			pv.creatingSession = false
			pv.creatingProjectID = ""
			pv.creatingModel = ""
			pv.creatingEffort = ""
			pv.creatingSandbox = ""
			pv.creatingOptItem = nil
			pv.creatingSessionView = nil
		}
	}
	for _, sv := range a.agent.sessions {
		if sv != nil {
			sv.compacting = false
		}
	}
}

func (a *app) agentStateDir() string {
	if a != nil {
		if d := strings.TrimSpace(a.agent.stateDir); d != "" {
			return filepath.Clean(d)
		}
		if d := strings.TrimSpace(a.server.cfg.StateDir); d != "" {
			return filepath.Clean(d)
		}
	}
	if d, err := kongd.DefaultStateDir(); err == nil && strings.TrimSpace(d) != "" {
		return filepath.Clean(d)
	}
	if a != nil && a.runtimeReady && mygo.App != nil {
		if d, err := mygo.App.Path(mygo.PathUserData); err == nil && strings.TrimSpace(d) != "" {
			return filepath.Clean(d)
		}
	}
	return filepath.Join(os.TempDir(), "kong-state")
}

func sanitizeAgentPastedOwnerKey(ownerKey string) string {
	raw := strings.TrimSpace(ownerKey)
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
	cleanKey := sanitizeAgentPastedOwnerKey(ownerKey)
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
	cleanKey := sanitizeAgentPastedOwnerKey(sessionID)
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
		return agentsvc.IsAudioAttachmentExt(parsed.Path)
	}
	return agentsvc.IsAudioAttachmentExt(rawURL)
}

func agentClassifyLocalMedia(cleanPath string) agentsvc.MediaInput {
	name := filepath.Base(cleanPath)
	switch {
	case agentsvc.IsImageAttachmentExt(cleanPath):
		return agentsvc.MediaInput{
			Kind:   agentsvc.MediaKindLocalImage,
			Path:   cleanPath,
			Name:   name,
			Detail: agentsvc.ImageDetailAuto,
		}
	case agentsvc.IsAudioAttachmentExt(cleanPath):
		return agentsvc.MediaInput{
			Kind:     agentsvc.MediaKindLocalAudio,
			Path:     cleanPath,
			Name:     name,
			MimeType: agentAudioMIMETypeForExt(filepath.Ext(cleanPath)),
		}
	default:
		return agentsvc.MediaInput{
			Kind: agentsvc.MediaKindFile,
			Path: cleanPath,
			Name: name,
		}
	}
}

func agentNormalizeMediaItem(raw agentsvc.MediaInput) (agentsvc.MediaInput, string, bool) {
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
				item.Kind = agentsvc.MediaKindAudio
			} else {
				item.Kind = agentsvc.MediaKindImage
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
		return agentsvc.MediaInput{}, "", false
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
	if item.Kind == agentsvc.MediaKindLocalImage || item.Kind == agentsvc.MediaKindImage {
		if norm := agentsvc.NormalizeImageDetail(item.Detail); norm != "" {
			item.Detail = norm
		} else {
			item.Detail = agentsvc.ImageDetailAuto
		}
	} else {
		item.Detail = ""
	}
	return item, key, true
}

func agentNormalizeMediaAndAttachments(media []agentsvc.MediaInput, attachments []string) ([]agentsvc.MediaInput, []string) {
	seenMedia := make(map[string]struct{}, len(media)+len(attachments))
	seenPaths := make(map[string]struct{}, len(media)+len(attachments))
	outMedia := make([]agentsvc.MediaInput, 0, len(media)+len(attachments))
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

func (a *app) agentAttachMedia(blockID string, items ...agentsvc.MediaInput) {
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
		if item.Kind == agentsvc.MediaKindLocalAudio && item.DurationMs <= 0 && item.Path != "" {
			if meta := a.agentProbeAudioMeta(item.Path); meta.Duration > 0 {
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

func (a *app) agentAttachPastedAudio(blockID string, raw []byte, ext string) (string, error) {
	if a == nil || blockID == "" {
		return "", errors.New("block id is required")
	}
	cleanExt := strings.ToLower(strings.TrimSpace(ext))
	if cleanExt != "" && !strings.HasPrefix(cleanExt, ".") {
		cleanExt = "." + cleanExt
	}
	if cleanExt == "" || !agentsvc.IsAudioAttachmentExt("audio"+cleanExt) {
		return "", fmt.Errorf("unsupported audio extension %q", ext)
	}
	savedPath, err := a.agentSavePastedBytes(a.agentVoiceOwnerKey(blockID), "pasted", cleanExt, raw)
	if err != nil {
		return "", err
	}
	var durMs int64
	if meta := a.agentProbeAudioMeta(savedPath); meta.Duration > 0 {
		durMs = meta.Duration.Milliseconds()
	}
	a.agentAttachMedia(blockID, agentsvc.MediaInput{
		Kind:       agentsvc.MediaKindLocalAudio,
		Path:       savedPath,
		Name:       filepath.Base(savedPath),
		DurationMs: durMs,
		MimeType:   agentAudioMIMETypeForExt(cleanExt),
	})
	return savedPath, nil
}

func (a *app) agentAttachDataURI(blockID, raw string) bool {
	if a == nil || blockID == "" {
		return false
	}
	mimeType, ext, isImage, isAudio, data, ok := decodeAgentDataURI(raw)
	if !ok || (!isImage && !isAudio) || len(data) == 0 {
		return false
	}
	savedPath, err := a.agentSavePastedBytes(a.agentVoiceOwnerKey(blockID), "pasted", ext, data)
	if err != nil {
		return false
	}
	if isImage {
		a.agentAttachMedia(blockID, agentsvc.MediaInput{
			Kind:     agentsvc.MediaKindLocalImage,
			Path:     savedPath,
			Name:     filepath.Base(savedPath),
			Detail:   agentsvc.ImageDetailAuto,
			MimeType: mimeType,
		})
		return true
	}
	var durMs int64
	if meta := a.agentProbeAudioMeta(savedPath); meta.Duration > 0 {
		durMs = meta.Duration.Milliseconds()
	}
	a.agentAttachMedia(blockID, agentsvc.MediaInput{
		Kind:       agentsvc.MediaKindLocalAudio,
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
			case agentsvc.IsAudioAttachmentExt(parsed.Path):
				a.agentAttachMedia(blockID, agentsvc.MediaInput{
					Kind: agentsvc.MediaKindAudio,
					URL:  trimmed,
					Name: agentMediaURLDisplayName(trimmed),
				})
				attached++
			case agentsvc.IsImageAttachmentExt(parsed.Path):
				a.agentAttachMedia(blockID, agentsvc.MediaInput{
					Kind:   agentsvc.MediaKindImage,
					URL:    trimmed,
					Name:   agentMediaURLDisplayName(trimmed),
					Detail: agentsvc.ImageDetailAuto,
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

func (a *app) agentCycleImageDetail(blockID string, idx int) {
	if a == nil || blockID == "" {
		return
	}
	pv := a.agent.panes[blockID]
	if pv == nil || idx < 0 || idx >= len(pv.media) {
		return
	}
	item := &pv.media[idx]
	if item.Kind != agentsvc.MediaKindLocalImage && item.Kind != agentsvc.MediaKindImage {
		return
	}
	cur := agentsvc.NormalizeImageDetail(item.Detail)
	if cur == "" {
		cur = agentsvc.ImageDetailAuto
	}
	switch cur {
	case agentsvc.ImageDetailAuto:
		item.Detail = agentsvc.ImageDetailLow
	case agentsvc.ImageDetailLow:
		item.Detail = agentsvc.ImageDetailHigh
	case agentsvc.ImageDetailHigh:
		item.Detail = agentsvc.ImageDetailOriginal
	default:
		item.Detail = agentsvc.ImageDetailAuto
	}
	a.invalidateAllWindows()
}

func (a *app) agentOpenExternalURL(rawURL string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u == nil || u.Host == "" {
		return false
	}
	if !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	dest := u.String()
	if a != nil && a.runtimeReady {
		go func(target string) {
			_ = mygo.Shell.OpenExternal(target)
		}(dest)
	}
	return true
}

func (a *app) setAgentSessionPendingCount(sessionID string, count int) bool {
	if sessionID == "" {
		return false
	}
	for i := range a.agent.index.Sessions {
		if a.agent.index.Sessions[i].ID == sessionID {
			if a.agent.index.Sessions[i].PendingCount != count {
				a.agent.index.Sessions[i].PendingCount = count
				return true
			}
			return false
		}
	}
	return false
}

func (a *app) applyAgentAttachResult(sessionID string, res agentsvc.HydrateResult) bool {
	if sessionID == "" {
		return false
	}
	sv := a.agent.ensureSessionView(sessionID)
	changed := false
	reqChanged := false
	statusAuthoritative := res.LastSeq == 0 || sv.lastSeq <= res.LastSeq
	if res.LastSeq > sv.lastSeq {
		sv.lastSeq = res.LastSeq
	}
	if statusAuthoritative {
		if res.ActiveTurnID != "" || (res.Session.Status != "" && res.Session.Status != "running") {
			if sv.activeTurnID != res.ActiveTurnID {
				sv.activeTurnID = res.ActiveTurnID
				changed = true
			}
		}
		if res.Session.Status != "" {
			sv.status = res.Session.Status
			if res.Session.Status != "running" {
				sv.compacting = false
				if finalizeAgentStaleTurnItemsForSession(sv, res.Session) {
					changed = true
				}
			}
		}
		if !agentPendingRequestsEqual(sv.pendingRequests, res.PendingRequests) {
			sv.pendingRequests = cloneAgentPendingRequests(res.PendingRequests)
			reqChanged = true
			changed = true
		}
		mergedQueue := mergeServerQueuedTurns(sv.queuedTurns, res.QueuedTurns)
		if !agentQueuedTurnsEqual(sv.queuedTurns, mergedQueue) {
			sv.queuedTurns = mergedQueue
			changed = true
		}
	}
	if a.applyAgentHydratePromptSuggestion(sv, res, statusAuthoritative) {
		changed = true
		sv.cacheDirty = true
	}
	if len(res.AnsweredInputs) > 0 {
		if sv.answeredUserInputs == nil {
			sv.answeredUserInputs = make(map[string]agentAnsweredUserInput, len(res.AnsweredInputs))
		}
		for _, rec := range res.AnsweredInputs {
			if rec.ID == "" {
				continue
			}
			at := time.UnixMilli(rec.AtMs)
			if rec.AtMs <= 0 {
				at = time.Time{}
			}
			if existing, ok := sv.answeredUserInputs[rec.ID]; ok && !existing.At.Before(at) {
				if existing.TurnID == "" && rec.TurnID != "" {
					existing.TurnID = rec.TurnID
					sv.answeredUserInputs[rec.ID] = existing
					reqChanged = true
					changed = true
				}
				continue
			}
			ansCopy := make(map[string][]string, len(rec.Answers))
			for k, vals := range rec.Answers {
				ansCopy[k] = append([]string(nil), vals...)
			}
			qsCopy := make([]agentsvc.PendingQuestion, len(rec.Questions))
			for i, q := range rec.Questions {
				qCopy := q
				if len(q.Options) > 0 {
					qCopy.Options = append([]agentsvc.PendingQuestionOption(nil), q.Options...)
				}
				qsCopy[i] = qCopy
			}
			sv.answeredUserInputs[rec.ID] = agentAnsweredUserInput{
				Questions: qsCopy,
				Answers:   ansCopy,
				At:        at,
				TurnID:    rec.TurnID,
			}
			reqChanged = true
			changed = true
		}
	}
	if res.TokenUsage != nil {
		next := mergeAgentTokenUsageSpeed(sv.tokenUsage, res.TokenUsage)
		if !agentTokenUsageEqual(sv.tokenUsage, next) {
			sv.tokenUsage = next
			changed = true
		}
	}
	if a.setAgentSessionPendingCount(sessionID, len(sv.pendingRequests)) {
		changed = true
	}
	if reqChanged {
		sv.contentSeq++
	}
	return changed
}

func sortAgentPendingRequests(reqs []agentsvc.PendingRequest) {
	sort.SliceStable(reqs, func(i, j int) bool {
		if reqs[i].CreatedAt != reqs[j].CreatedAt {
			return reqs[i].CreatedAt < reqs[j].CreatedAt
		}
		return reqs[i].ID < reqs[j].ID
	})
}

func (a *app) applyAgentRequestOpened(sv *agentSessionView, ev agentsvc.SessionEvent) bool {
	if sv == nil || ev.Request == nil || ev.Request.ID == "" {
		return false
	}
	req := cloneAgentPendingRequest(*ev.Request)
	if req.SessionID == "" {
		req.SessionID = ev.SessionID
	}
	changed := false
	found := false
	for i := range sv.pendingRequests {
		if sv.pendingRequests[i].ID == req.ID {
			found = true
			if !reflect.DeepEqual(sv.pendingRequests[i], req) {
				sv.pendingRequests[i] = req
				changed = true
			}
			break
		}
	}
	if !found {
		sv.pendingRequests = append(sv.pendingRequests, req)
		sortAgentPendingRequests(sv.pendingRequests)
		changed = true
	}
	if a.setAgentSessionPendingCount(ev.SessionID, len(sv.pendingRequests)) {
		changed = true
	}
	if changed {
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	return changed
}

func (a *app) applyAgentRequestResolved(sv *agentSessionView, ev agentsvc.SessionEvent) bool {
	if sv == nil {
		return false
	}
	changed := false
	var (
		removedItemID string
		removedTurnID string
		removedKind   agentsvc.PendingRequestKind
	)
	if ev.RequestID != "" {
		kept := sv.pendingRequests[:0]
		for _, r := range sv.pendingRequests {
			if r.ID == ev.RequestID {
				if removedItemID == "" {
					removedItemID = r.ItemID
				}
				if removedTurnID == "" {
					removedTurnID = r.TurnID
				}
				if removedKind == "" {
					removedKind = r.Kind
				}
				changed = true
				continue
			}
			kept = append(kept, r)
		}
		if len(kept) == 0 {
			sv.pendingRequests = nil
		} else {
			sv.pendingRequests = kept
		}
		if a.agent.reqInFlight != nil && a.agent.reqInFlight[ev.RequestID] {
			delete(a.agent.reqInFlight, ev.RequestID)
		}
	}

	wl := a.ensureLayout()
	for blockID, pv := range a.agent.panes {
		if pv == nil {
			continue
		}
		blk := wl.Blocks[blockID]
		sameSession := blk != nil && blk.SessionID == ev.SessionID
		if ev.RequestID != "" && pv.reqActiveID == ev.RequestID {
			pv.clearRequestDraft()
			changed = true
		} else if sameSession && pv.reqSubmitting {
			pv.reqSubmitting = false
			changed = true
		}
	}

	if ev.Outcome != "" || ev.HandlerAttribution != "" {
		itemID := ev.ItemID
		if itemID == "" {
			itemID = removedItemID
		}
		turnID := ev.TurnID
		if turnID == "" {
			turnID = removedTurnID
		}
		reqKind := ev.RequestKind
		if reqKind == "" {
			reqKind = removedKind
		}
		var target *agentRenderItem
		switch {
		case reqKind == agentsvc.PendingRequestMcpElicitation:
			// Elicitation requests use elicitationId as ItemID and may arrive during a turn
			// after earlier tool items settled; never match non-MCP or settled items.
			if turnID != "" {
				for i := len(sv.items) - 1; i >= 0; i-- {
					it := sv.items[i]
					if it.TurnID == turnID && !it.Completed && it.Kind == "mcp_tool" && it.ApprovalOutcome == "" {
						target = it
						break
					}
				}
			}
		case itemID != "":
			target = sv.lookupRenderItem(turnID, itemID)
			if target == nil {
				if sv.pendingItemApprovals == nil {
					sv.pendingItemApprovals = make(map[string]agentPendingItemApproval)
				}
				sv.pendingItemApprovals[itemID] = agentPendingItemApproval{
					outcome:     ev.Outcome,
					attribution: ev.HandlerAttribution,
				}
			}
		case turnID != "":
			for i := len(sv.items) - 1; i >= 0; i-- {
				it := sv.items[i]
				if it.TurnID != turnID || it.ApprovalOutcome != "" {
					continue
				}
				switch reqKind {
				case agentsvc.PendingRequestCommandExecution:
					if it.Kind == "command" {
						target = it
					}
				case agentsvc.PendingRequestFileChange:
					if it.Kind == "file_change" {
						target = it
					}
				case "":
					if it.Kind == "command" || it.Kind == "file_change" || it.Kind == "mcp_tool" {
						target = it
					}
				}
				if target != nil {
					break
				}
			}
		}
		if target != nil {
			if ev.Outcome != "" && target.ApprovalOutcome != ev.Outcome {
				target.ApprovalOutcome = ev.Outcome
				changed = true
			}
			if ev.HandlerAttribution != "" && target.HandlerAttribution != ev.HandlerAttribution {
				target.HandlerAttribution = ev.HandlerAttribution
				changed = true
			}
		}
	}

	if a.setAgentSessionPendingCount(ev.SessionID, len(sv.pendingRequests)) {
		changed = true
	}
	if changed {
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	return changed
}

func (a *app) applyAgentTokenUsageUpdated(sv *agentSessionView, ev agentsvc.SessionEvent) bool {
	if sv == nil || ev.TokenUsage == nil {
		return false
	}
	backfilled := noteAgentClientTokenUsageForCompaction(sv, ev.TokenUsage)
	next := mergeAgentTokenUsageSpeed(sv.tokenUsage, ev.TokenUsage)
	if agentTokenUsageEqual(sv.tokenUsage, next) && !backfilled {
		return false
	}
	sv.tokenUsage = next
	if backfilled {
		sv.contentSeq++
	}
	a.invalidateAllWindows()
	return true
}

func (a *app) applyAgentCompacted(sv *agentSessionView, ev agentsvc.SessionEvent) bool {
	if sv == nil {
		return false
	}
	if ev.Status == "running" || ev.Status == "started" {
		noteAgentClientCompactionRequested(sv)
		if !sv.hasRunningCompactionItem() && !sv.compacting {
			sv.compacting = true
			a.invalidateAllWindows()
			return true
		}
		return false
	}
	changed := sv.compacting
	sv.compacting = false
	sv.compactedAt = time.Now()
	for _, it := range sv.items {
		if it.Kind != "compaction" || it.Completed {
			continue
		}
		// CompactSession emits a synthetic compacted ack with TurnID == "" when
		// Thread.CompactStart returns, which can race right after a turn-scoped
		// compaction item_started. Only complete turn-scoped items when TurnID matches.
		if (ev.TurnID != "" && (it.TurnID == ev.TurnID || it.TurnID == "")) || (ev.TurnID == "" && it.TurnID == "") {
			it.Completed = true
			it.Status = "completed"
			noteAgentClientCompactionCompleted(sv, it)
			changed = true
		}
	}
	if ev.Item != nil {
		var ri *agentRenderItem
		if ev.Item.ID != "" {
			ri = sv.lookupRenderItem(ev.TurnID, ev.Item.ID)
		} else if ev.ItemID != "" {
			ri = sv.lookupRenderItem(ev.TurnID, ev.ItemID)
		}
		if ri == nil && len(sv.items) > 0 {
			last := sv.items[len(sv.items)-1]
			if last != nil && last.Kind == "compaction" && (last.TurnID == ev.TurnID || last.TurnID == "" || ev.TurnID == "") {
				ri = last
			}
		}
		if ri == nil {
			id := ev.Item.ID
			if id == "" {
				id = ev.ItemID
			}
			if id == "" {
				a.agent.localOptimistic++
				id = fmt.Sprintf("evt-item-%d", a.agent.localOptimistic)
			}
			kind := ev.Item.Kind
			if kind == "" {
				kind = "compaction"
			}
			ri = &agentRenderItem{
				ID:     id,
				TurnID: ev.TurnID,
				Kind:   kind,
			}
			_ = agentItemKey(ri)
			sv.items = append(sv.items, ri)
			sv.indexRenderItem(ri)
		}
		copyTurnItemMeta(ri, ev.Item)
		ri.Completed = true
		ri.Status = "completed"
		noteAgentClientCompactionCompleted(sv, ri)
		changed = true
	}
	if changed || !sv.compactedAt.IsZero() {
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	return true
}

func agentUserMessageText(text string, sess agentsvc.Session) string {
	restored := restoreAssistantCitationsInPrompt(agentsvc.StripConversationContext(text, sess))
	return normalizeGoalUserPromptDisplay(restored)
}

// normalizeGoalUserPromptDisplay converts the server-expanded /goal start prompt
// back into the user's concise "/goal <objective>" form so both live reconciliation
// and post-restart history hydration render cleanly without leaking internal prompts.
func normalizeGoalUserPromptDisplay(text string) string {
	trimmed := strings.TrimSpace(text)
	for _, prefix := range []string{
		"Active goal set. Begin working toward the objective and call goal_complete({summary, evidence}) once verified:",
		"This thread's goal is already set. Do not call create_goal. Start working on it now:",
	} {
		if strings.HasPrefix(trimmed, prefix) {
			obj := strings.TrimSpace(strings.TrimPrefix(trimmed, prefix))
			if obj != "" {
				return "/goal " + obj
			}
		}
	}
	return text
}

func assistantCitationProviderForm(text string) bool {
	return strings.Contains(text, "<"+assistantCitationProviderTag+">")
}

// codexPreferIncomingUserText keeps the restored composer form over the
// provider's longer wire form. Length alone would otherwise preserve the
// expanded <assistant_citations> payload through hydrate and reconciliation.
func agentPreferIncomingUserText(cur, incoming string) bool {
	curProvider := assistantCitationProviderForm(cur)
	incomingProvider := assistantCitationProviderForm(incoming)
	if curProvider != incomingProvider {
		return !incomingProvider
	}
	return agentShouldPreferIncomingText(cur, incoming)
}

func (a *app) applyAgentUserEventItem(sv *agentSessionView, ev agentsvc.SessionEvent) bool {
	if sv == nil {
		return false
	}
	sess, _ := a.agentFindSession(ev.SessionID)
	if ev.Text != "" {
		ev.Text = agentUserMessageText(ev.Text, sess)
	}
	if ev.Item != nil && ev.Item.Text != "" {
		item := *ev.Item
		item.Text = agentUserMessageText(item.Text, sess)
		ev.Item = &item
	}
	if ev.Text == "" && ev.Item != nil {
		ev.Text = ev.Item.Text
	}
	if ev.ItemID != "" {
		if existing := sv.lookupRenderItem(ev.TurnID, ev.ItemID); existing != nil {
			_ = agentItemKey(existing)
			if ev.TurnID != "" && existing.TurnID == "" {
				existing.TurnID = ev.TurnID
				sv.indexRenderItem(existing)
			}
			if ev.Phase != "" {
				existing.Phase = ev.Phase
			}
			if ev.Text != "" {
				existing.Text = ev.Text
			}
			copyTurnItemMeta(existing, ev.Item)
			existing.optimistic = false
			existing.Completed = true
			existing.Status = "completed"
			return true
		}
	}
	evTrim := strings.TrimSpace(ev.Text)
	for _, it := range sv.items {
		if !it.optimistic || it.Kind != "user" {
			continue
		}
		if it.Phase == "steer" && ev.Phase != "" && ev.Phase != "steer" {
			continue
		}
		if it.Phase == "" && ev.Phase == "steer" {
			continue
		}
		itTrim := strings.TrimSpace(it.Text)
		goalFlagMatch := strings.HasPrefix(strings.ToLower(itTrim), "/goal ") && strings.HasPrefix(strings.ToLower(evTrim), "/goal ")
		if evTrim != "" && itTrim != "" && evTrim != itTrim && !goalFlagMatch {
			continue
		}
		if !((ev.TurnID != "" && it.TurnID == ev.TurnID) || it.TurnID == "" || (evTrim != "" && evTrim == itTrim) || goalFlagMatch) {
			continue
		}
		_ = agentItemKey(it)
		oldTurnID, oldID := it.TurnID, it.ID
		if ev.TurnID != "" {
			it.TurnID = ev.TurnID
		}
		if ev.ItemID != "" && ev.ItemID != oldID {
			sv.unindexRenderItemID(oldTurnID, oldID)
			it.ID = ev.ItemID
		}
		sv.indexRenderItem(it)
		if ev.Phase != "" {
			it.Phase = ev.Phase
		}
		if ev.Text != "" && !goalFlagMatch {
			it.Text = ev.Text
		}
		copyTurnItemMeta(it, ev.Item)
		it.optimistic = false
		it.Completed = true
		it.Status = "completed"
		return true
	}
	if ev.Phase != "steer" && ev.TurnID != "" {
		firstNonUserIdx := -1
		hasTurnItem := false
		for i, it := range sv.items {
			if it.TurnID != ev.TurnID {
				continue
			}
			hasTurnItem = true
			if it.Kind == "user" && it.Phase != "steer" && evTrim != "" && strings.TrimSpace(it.Text) == evTrim {
				if ev.Text != "" {
					it.Text = ev.Text
				}
				copyTurnItemMeta(it, ev.Item)
				it.optimistic = false
				it.Completed = true
				it.Status = "completed"
				sv.contentSeq++
				return true
			}
			if firstNonUserIdx < 0 && (it.Kind != "user" || it.Phase == "steer") {
				firstNonUserIdx = i
			}
		}
		if hasTurnItem {
			if firstNonUserIdx < 0 {
				firstNonUserIdx = len(sv.items)
			}
			ri := &agentRenderItem{
				ID:        firstNonEmptyString(ev.ItemID, "user-"+ev.TurnID),
				TurnID:    ev.TurnID,
				Kind:      "user",
				Phase:     ev.Phase,
				Text:      ev.Text,
				Completed: true,
				Status:    "completed",
			}
			copyTurnItemMeta(ri, ev.Item)
			sv.items = append(sv.items, nil)
			copy(sv.items[firstNonUserIdx+1:], sv.items[firstNonUserIdx:])
			sv.items[firstNonUserIdx] = ri
			sv.indexRenderItem(ri)
			sv.contentSeq++
			return true
		}
	}
	return false
}

func agentPruneMentions(prompt string, mentions []agentsvc.MentionInput) []agentsvc.MentionInput {
	if len(mentions) == 0 {
		return nil
	}
	promptEmpty := strings.TrimSpace(prompt) == ""
	out := make([]agentsvc.MentionInput, 0, len(mentions))
	seen := make(map[string]struct{}, len(mentions))
	for _, m := range mentions {
		name := strings.TrimSpace(m.Name)
		mpath := strings.TrimSpace(m.Path)
		if name == "" && mpath == "" {
			continue
		}
		matched := promptEmpty ||
			(mpath != "" && strings.Contains(prompt, "@"+mpath)) ||
			(name != "" && strings.Contains(prompt, "@"+name))
		if !matched {
			continue
		}
		key := mpath + "\x00" + name
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, agentsvc.MentionInput{Name: name, Path: mpath})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// agentMergeTypedFileMentions adds @relative/path tokens that resolve to real
// files in the project. The composer popup already records the files a user
// picks, but typing a complete path is equally explicit and must reach the
// provider as a mention input on submission.
func agentMergeTypedFileMentions(prompt, projectRoot string, mentions []agentsvc.MentionInput) []agentsvc.MentionInput {
	out := cloneAgentMentions(mentions)
	if projectRoot == "" || !strings.ContainsRune(prompt, '@') {
		return out
	}
	seen := make(map[string]struct{}, len(out))
	for _, m := range out {
		if m.Path != "" {
			seen[filepath.Clean(m.Path)] = struct{}{}
		}
	}
	runes := []rune(prompt)
	for i := 0; i < len(runes); i++ {
		if runes[i] != '@' || i > 0 && !agentTypedMentionBoundary(runes[i-1]) {
			continue
		}
		end := i + 1
		for end < len(runes) && !unicode.IsSpace(runes[end]) && !agentTypedMentionDelimiter(runes[end]) {
			end++
		}
		if end == i+1 {
			continue
		}
		raw := strings.TrimSpace(string(runes[i+1 : end]))
		trimmed := strings.TrimRightFunc(raw, func(r rune) bool {
			return strings.ContainsRune(".,;:!?，。；：、!?)]}）】》」』", r)
		})
		for _, candidate := range []string{raw, trimmed} {
			if candidate == "" {
				continue
			}
			target, ok := parseFilePreviewTarget(candidate, projectRoot)
			if !ok || !fileExistsOnDisk(target.Path) {
				continue
			}
			cleanPath := filepath.Clean(target.Path)
			if _, exists := seen[cleanPath]; !exists {
				out = append(out, agentsvc.MentionInput{
					Name: filepath.ToSlash(candidate),
					Path: cleanPath,
				})
				seen[cleanPath] = struct{}{}
			}
			break
		}
		i = end - 1
	}
	return out
}

func agentTypedMentionBoundary(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune("([{（【《「『\"'", r)
}

func agentTypedMentionDelimiter(r rune) bool {
	return strings.ContainsRune("，。；：、,;!?", r)
}

func agentCleanAttachments(attachments []string) []string {
	if len(attachments) == 0 {
		return nil
	}
	out := make([]string, 0, len(attachments))
	for _, raw := range attachments {
		if clean := strings.TrimSpace(raw); clean != "" {
			out = append(out, clean)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func agentCleanSkills(skills []agentsvc.SkillInput) []agentsvc.SkillInput {
	if len(skills) == 0 {
		return nil
	}
	out := make([]agentsvc.SkillInput, 0, len(skills))
	seen := make(map[string]struct{}, len(skills))
	for _, sk := range skills {
		name := strings.TrimSpace(sk.Name)
		skPath := strings.TrimSpace(sk.Path)
		if name == "" && skPath == "" {
			continue
		}
		key := skPath + "\x00" + name
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, agentsvc.SkillInput{Name: name, Path: skPath})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (a *app) agentResolvePaneTurnOptions(blk *UIBlock, pv *agentPaneView) (model, effort, sandbox, serviceTier string) {
	var sess agentsvc.Session
	var hasSession bool
	if blk != nil && blk.SessionID != "" {
		sess, hasSession = a.agentFindSession(blk.SessionID)
	}
	effEngine := a.effectivePaneEngine(blk, pv)
	sameEngine := !hasSession || effEngine == sess.EffectiveEngine()
	if pv != nil {
		model = pv.modelOverride
		effort = pv.effortOverride
		sandbox = pv.sandboxOverride
	}
	if model == "" && hasSession && sameEngine {
		model = sess.UserSelection.Model
	}
	if effort == "" && hasSession && sameEngine {
		effort = sess.UserSelection.Effort
	}
	if sandbox == "" {
		if hasSession && sess.RuntimeMode != "" {
			sandbox = agentsvc.NormalizeRuntimeMode(sess.RuntimeMode)
		} else {
			sandbox = agentsvc.RuntimeModeFullAccess
		}
	}
	if pv != nil && effEngine != agentsvc.EngineAntigravity {
		sid := a.blockWorkspaceServerID(blk)
		if sid == localServerID && hasSession && sess.ProjectID != "" {
			sid, _ = splitServerEntityID(sess.ProjectID)
		} else if sid == localServerID {
			if proj, ok := a.agentPaneProject(blk); ok && proj.ID != "" {
				sid, _ = splitServerEntityID(proj.ID)
			}
		}
		if a.agentPaneFastMode(pv) && a.modelSupportsFastForEngine(sid, effEngine, model) {
			serviceTier = "fast"
		} else {
			serviceTier = "default"
		}
	}
	return model, effort, sandbox, serviceTier
}

// agentResolvePaneClaudeExtras resolves Claude-specific extended execution controls
// (1M context window, always-thinking toggle, ultracode mode, and account instance ID).
func (a *app) agentResolvePaneClaudeExtras(blk *UIBlock, pv *agentPaneView) (contextWindow string, alwaysThinking *bool, ultracode bool, providerInstanceID string) {
	var sess agentsvc.Session
	hasSession := false
	if blk != nil && blk.SessionID != "" {
		sess, hasSession = a.agentFindSession(blk.SessionID)
	}
	effEngine := a.effectivePaneEngine(blk, pv)
	if effEngine != agentsvc.EngineClaude {
		return "", nil, false, ""
	}
	sameEngine := !hasSession || effEngine == sess.EffectiveEngine()
	if pv != nil {
		contextWindow = strings.TrimSpace(pv.contextWindowOverride)
		if pv.alwaysThinkingOverride != nil {
			v := *pv.alwaysThinkingOverride
			alwaysThinking = &v
		}
		if pv.ultracodeOverride != nil {
			ultracode = *pv.ultracodeOverride
		}
		providerInstanceID = strings.TrimSpace(pv.providerInstanceOverride)
	}
	if hasSession && sameEngine {
		if contextWindow == "" {
			contextWindow = strings.TrimSpace(sess.UserSelection.ContextWindow)
		}
		if alwaysThinking == nil && sess.UserSelection.AlwaysThinking != nil {
			v := *sess.UserSelection.AlwaysThinking
			alwaysThinking = &v
		}
		if pv == nil || pv.ultracodeOverride == nil {
			ultracode = sess.UserSelection.Ultracode
		}
		if providerInstanceID == "" {
			providerInstanceID = strings.TrimSpace(sess.UserSelection.ProviderInstanceID)
		}
	}
	return contextWindow, alwaysThinking, ultracode, providerInstanceID
}

// agentSyncSessionSelectionIfEligible persists model, effort, and service tier immediately on the
// backend for same-engine picks (and engine too on untouched empty sessions), matching T3 Code's
// thread.model-selection.set. Cross-engine picks on started sessions remain staged on pv until send.
func (a *app) agentSyncSessionSelectionIfEligible(blk *UIBlock, pv *agentPaneView) {
	if a == nil || blk == nil || pv == nil || blk.SessionID == "" {
		return
	}
	sess, ok := a.agentFindSession(blk.SessionID)
	if !ok || sess.IsProviderNativeSubagent() {
		return
	}
	effEngine := a.effectivePaneEngine(blk, pv)
	sameEngine := effEngine == sess.EffectiveEngine()
	emptyUntouched := sess.MessageCount == 0 && len(sess.ProviderThreads) == 0 && !sess.HasActiveWork()
	if !sameEngine && !emptyUntouched {
		return
	}
	model, effort, _, serviceTier := a.agentResolvePaneTurnOptions(blk, pv)
	ctxWin, alwaysThink, ultra, instID := a.agentResolvePaneClaudeExtras(blk, pv)
	var ultraPtr *bool
	if effEngine == agentsvc.EngineClaude {
		u := ultra
		ultraPtr = &u
	}
	a.agentSetSessionSelectionFull(blk.SessionID, agentsvc.SessionSelectionUpdate{
		Engine:             effEngine,
		ProviderInstanceID: instID,
		Model:              model,
		Effort:             effort,
		ServiceTier:        serviceTier,
		ContextWindow:      ctxWin,
		AlwaysThinking:     alwaysThink,
		Ultracode:          ultraPtr,
	})
}

func (a *app) agentSetSessionSelection(sessionID, engine, model, effort, serviceTier string) {
	a.agentSetSessionSelectionFull(sessionID, agentsvc.SessionSelectionUpdate{
		Engine:      engine,
		Model:       model,
		Effort:      effort,
		ServiceTier: serviceTier,
	})
}

func (a *app) agentSetSessionSelectionFull(sessionID string, upd agentsvc.SessionSelectionUpdate) {
	sessionID = strings.TrimSpace(sessionID)
	if a == nil || sessionID == "" {
		return
	}
	normEngine := ""
	if strings.TrimSpace(upd.Engine) != "" {
		normEngine = agentsvc.NormalizeEngine(upd.Engine)
	}
	upd.Engine = normEngine
	applyUpdated := func(updated agentsvc.Session) {
		if updated.ID == "" {
			return
		}
		for i := range a.agent.index.Sessions {
			if a.agent.index.Sessions[i].ID == sessionID {
				a.agent.index.Sessions[i].UserSelection = updated.UserSelection
				break
			}
		}
		if wl := a.ensureLayout(); wl != nil {
			for _, blk := range wl.Blocks {
				if blk != nil && blk.SessionID == sessionID {
					a.reconcilePaneSelectionAfterSessionUpdate(blk.ID, updated)
				}
			}
		}
	}

	sid, _ := splitServerEntityID(sessionID)
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			updated, snap, err := svc.SetSessionSelectionFull(sessionID, upd)
			if err == nil {
				a.recordLocalAgentIndex(snap)
				applyUpdated(updated)
				a.invalidateAllWindows()
			}
		}
		return
	}

	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		params := map[string]any{
			"session_id":       sessionID,
			"engine":           normEngine,
			"model":            upd.Model,
			"reasoning_effort": upd.Effort,
			"service_tier":     upd.ServiceTier,
		}
		if upd.ProviderInstanceID != "" {
			params["provider_instance_id"] = upd.ProviderInstanceID
		}
		if upd.ContextWindow != "" {
			params["context_window"] = upd.ContextWindow
		}
		if upd.AlwaysThinking != nil {
			params["always_thinking"] = *upd.AlwaysThinking
		}
		if upd.Ultracode != nil {
			params["ultracode"] = *upd.Ultracode
		}
		var out struct {
			Session agentsvc.Session `json:"session"`
		}
		_, sentGen, err := a.callAgentRPCWithGeneration(ctx, sid, "agent.session.set_selection", params, &out)
		if sid != localServerID {
			gen = sentGen
		}
		if err != nil {
			return
		}
		mygo.RunOnMain(func() {
			if gen != a.serverGenFor(sid) {
				return
			}
			applyUpdated(out.Session)
			a.invalidateAllWindows()
		})
	}()
}

// reconcilePaneSelectionAfterSessionUpdate clears staged pane overrides once the backend session
// reflects the switched engine/model/effort, avoiding visual flicker while keeping any newer
// user edits intact.
func (a *app) reconcilePaneSelectionAfterSessionUpdate(blockID string, updated agentsvc.Session) {
	if a == nil || updated.ID == "" {
		return
	}
	if blockID == "" {
		return
	}
	pv := a.agent.panes[blockID]
	if pv == nil {
		return
	}
	if pv.engineOverride != "" && agentsvc.NormalizeEngine(pv.engineOverride) == updated.EffectiveEngine() {
		pv.engineOverride = ""
	}
	if pv.engineOverride == "" {
		if pv.modelOverride != "" && pv.modelOverride == updated.UserSelection.Model {
			pv.modelOverride = ""
		}
		if pv.effortOverride != "" && pv.effortOverride == updated.UserSelection.Effort {
			pv.effortOverride = ""
		}
	}
}

func agentOptimisticMediaLabel(trimmed string, media []agentsvc.MediaInput, atts []string) string {
	if trimmed != "" {
		return ""
	}
	if len(media) > 0 {
		names := make([]string, 0, len(media))
		for _, m := range media {
			label := strings.TrimSpace(m.Name)
			if label == "" && m.Path != "" {
				label = filepath.Base(m.Path)
			}
			if label == "" && m.URL != "" {
				label = agentMediaURLDisplayName(m.URL)
			}
			if label == "" {
				label = strings.TrimSpace(m.FileID)
			}
			if label != "" {
				names = append(names, label)
			}
		}
		if len(names) > 0 {
			return strings.Join(names, ", ")
		}
	}
	if len(atts) > 0 {
		names := make([]string, 0, len(atts))
		for _, p := range atts {
			names = append(names, filepath.Base(p))
		}
		return strings.Join(names, ", ")
	}
	return ""
}

func (a *app) agentSubmitOrSteer(blockID, prompt string) {
	a.agentSubmitOrSteerMode(blockID, prompt, a.defaultFollowUpSteer())
}

func (a *app) agentSubmitAndQueue(blockID, prompt string) {
	a.agentSubmitOrSteerMode(blockID, prompt, false)
}

func (a *app) agentSubmitAndSteer(blockID, prompt string) {
	a.agentSubmitOrSteerMode(blockID, prompt, true)
}

func (a *app) agentSubmitFollowUpAlternate(blockID, prompt string) {
	a.agentSubmitOrSteerMode(blockID, prompt, !a.defaultFollowUpSteer())
}

func (a *app) agentSubmitOrSteerMode(blockID, prompt string, steerNow bool) {
	a.agentSubmitOrSteerModeWithSkip(blockID, prompt, steerNow, false)
}

func (a *app) agentSubmitOrSteerSkipTranslation(blockID, prompt string, steerNow bool) {
	a.agentSubmitOrSteerModeWithSkip(blockID, prompt, steerNow, true)
}

func (a *app) agentSubmitOrSteerModeWithSkip(blockID, prompt string, steerNow, skipTranslation bool) {
	blk := a.ensureLayout().Blocks[blockID]
	if blk == nil {
		return
	}
	// /btw opens a side chat instead of sending to this thread, even
	// while the thread is running.
	if sidePrompt, ok := parseAgentSideChatCommand(prompt); ok {
		a.agentStartSideChatFromComposer(blockID, prompt, sidePrompt)
		return
	}
	// Bare "/swarm" opens the Swarm Board companion split directly when already active on a bound session.
	// All other /swarm and /orchestrator (/orc) commands forward to kongd's authoritative slash router
	// whenever attached to a server or starting from a draft pane (so /swarm <goal> starts the Coordinator turn).
	if orcAction, orcPlanner, orcExecutor, ok := parseAgentOrchestratorCommand(prompt); ok {
		if blk.SessionID != "" && !a.hasAttachedServerForSession(blk.SessionID) {
			a.handleAgentOrchestratorCommand(blockID, orcAction, orcPlanner, orcExecutor)
			return
		}
	}
	if swarmAction, swarmArg, swarmMode, ok := parseAgentSwarmCommand(prompt); ok {
		if swarmAction == "open" && blk.SessionID != "" {
			pv := a.agent.ensurePaneView(blockID)
			pv.draft = ""
			a.ensureSwarmBoardSplitOpen(blockID, blk.SessionID)
			return
		}
		if blk.SessionID != "" && !a.hasAttachedServerForSession(blk.SessionID) {
			a.handleAgentSwarmCommand(blockID, swarmAction, swarmArg, swarmMode)
			return
		}
	}
	pv := a.agent.ensurePaneView(blockID)
	if pv.transBusy {
		return
	}
	pv.transErr = ""
	pv.transFailedDraft = ""
	if !skipTranslation && a.isTranslationBeforeSendCandidate(blk, pv, prompt) {
		effEngine := a.effectivePaneEngine(blk, pv)
		sessionID := blk.SessionID
		in := chatBeforeSendInput{
			ServerID:  a.blockWorkspaceServerID(blk),
			SessionID: sessionID,
			Engine:    effEngine,
			Prompt:    prompt,
			IsSteer:   steerNow,
		}
		if translate.ShouldTranslateInput(prompt) {
			pv.transReqSeq++
			reqSeq := pv.transReqSeq
			pv.transBusy = true
			a.invalidateAllWindows()
			run := func() {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				res, err := a.runChatBeforeSendTranslation(ctx, in)
				a.postTranslationUIUpdate(func() {
					liveBlk := a.ensureLayout().Blocks[blockID]
					if liveBlk == nil || pv.transReqSeq != reqSeq || liveBlk.SessionID != sessionID {
						return
					}
					pv.transBusy = false
					if err != nil {
						pv.transErr = err.Error()
						pv.transFailedDraft = prompt
						pv.transFailedSteer = steerNow
						if strings.TrimSpace(pv.draft) == "" {
							pv.draft = prompt
							pv.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: prompt}
						}
						a.invalidateAllWindows()
						return
					}
					a.recordPendingUserTranslation(sessionID, blockID, res.SentPrompt, res.UserOverlay, res.ExtraContext)
					a.agentSubmitOrSteerModeDispatch(blockID, res.SentPrompt, steerNow)
				})
			}
			if a.runtimeReady {
				go run()
			} else {
				run()
			}
			return
		}
		trimmed := strings.TrimSpace(prompt)
		if trimmed != "" && !strings.HasPrefix(trimmed, "/") && !strings.HasPrefix(trimmed, "!") {
			a.recordPendingUserTranslation(sessionID, blockID, prompt, nil, translate.EnglishReplyGuidance())
		}
	}
	a.agentSubmitOrSteerModeDispatch(blockID, prompt, steerNow)
}

func (a *app) agentSubmitOrSteerModeDispatch(blockID, prompt string, steerNow bool) {
	blk := a.ensureLayout().Blocks[blockID]
	if blk == nil {
		return
	}
	pv := a.agent.ensurePaneView(blockID)
	pv.draft = ""
	pv.composerExpanded = false
	pv.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
	if proj, ok := a.agentPaneProject(blk); ok {
		pv.mentions = agentMergeTypedFileMentions(prompt, proj.RootPath, pv.mentions)
	}
	if blk.SessionID != "" {
		if sess, hasSess := a.agentFindSession(blk.SessionID); hasSess && sess.IsProviderNativeSubagent() {
			return
		}
		if sv := a.agent.sessions[blk.SessionID]; sv != nil {
			sv.promptSuggestion = nil
		}
		sess, hasSess := a.agentFindSession(blk.SessionID)
		sv := a.agent.sessions[blk.SessionID]
		if (hasSess && sess.HasActiveWork()) || (sv != nil && sv.status == "running") {
			atts := cloneAgentStrings(pv.attachments)
			media := cloneAgentMedia(pv.media)
			skills := cloneAgentSkills(pv.selectedSkills)
			mentions := agentPruneMentions(prompt, pv.mentions)
			effEngine := a.effectivePaneEngine(blk, pv)
			model, effort, sandbox, serviceTier := a.agentResolvePaneTurnOptions(blk, pv)
			if hasSess && effEngine != sess.EffectiveEngine() {
				// Never steer a cross-engine follow-up into the currently running old engine;
				// queue it so the backend switches engines cleanly when the active turn finishes.
				steerNow = false
			}
			if a.mobileOutboxEnabled() {
				sessSID, _ := splitServerEntityID(blk.SessionID)
				if a.isServerOfflineForOutbox(sessSID) {
					pv.draft = ""
					pv.attachments = nil
					pv.media = nil
					pv.selectedSkills = nil
					pv.mentions = nil
					pv.resetComposerTransientM2()
					a.enqueueMobileOutboxWithEngine(blk.SessionID, blockID, prompt, effEngine, model, effort, sandbox, serviceTier, atts, media, skills, mentions)
					return
				}
			}
			command := agentsvc.ParseGoalCommand(
				prompt,
				len(atts) > 0 || len(media) > 0 || len(skills) > 0 || len(mentions) > 0,
			)
			goalStatus := ""
			if sv != nil && sv.goal != nil {
				goalStatus = sv.goal.Status
			}
			priority := agentsvc.GoalCommandStopsActiveRun(command, goalStatus)
			if priority {
				a.agentInterruptTurn(blk.SessionID)
				a.agentEnqueueTurnWithEngine(blockID, blk.SessionID, prompt, effEngine, model, effort, sandbox, serviceTier, atts, media, skills, mentions, priority)
				return
			}
			if steerNow {
				a.agentSteerTurnWithOptions(blockID, blk.SessionID, prompt, model, effort, sandbox, serviceTier, atts, media, skills, mentions)
				return
			}
			a.agentEnqueueTurnWithEngine(blockID, blk.SessionID, prompt, effEngine, model, effort, sandbox, serviceTier, atts, media, skills, mentions, priority)
			return
		}
	}
	a.agentSubmitPrompt(blockID, prompt)
}

func (a *app) agentSteerFirstQueuedTurn(blockID string) bool {
	blk := a.ensureLayout().Blocks[blockID]
	if blk == nil || blk.SessionID == "" {
		return false
	}
	sv := a.agent.sessions[blk.SessionID]
	if sv == nil || len(sv.queuedTurns) == 0 {
		return false
	}
	if sv.hydrating || sv.rewindInFlight > 0 || len(sv.pendingRequests) > 0 {
		return false
	}
	if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.IsProviderNativeSubagent() {
		return false
	}
	for _, item := range sv.queuedTurns {
		if sv.queueOpInFlight != nil && sv.queueOpInFlight[item.ID] {
			continue
		}
		if isOptimisticQueueID(item.ID) && sv.optQueueActions != nil && sv.optQueueActions[item.ID] != "" {
			continue
		}
		a.agentSteerQueuedTurn(blockID, blk.SessionID, item.ID)
		return true
	}
	return false
}

// codexSubmitGoalCommand runs a goal-row action without attaching composer
// context or clearing the draft the user is editing.
func (a *app) agentSubmitGoalCommand(blockID, prompt string) {
	blk := a.ensureLayout().Blocks[blockID]
	if blk == nil || blk.SessionID == "" {
		return
	}
	if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.IsProviderNativeSubagent() {
		return
	}
	pv := a.agent.ensurePaneView(blockID)
	model, effort, sandbox, serviceTier := a.agentResolvePaneTurnOptions(blk, pv)
	sv := a.agent.sessions[blk.SessionID]
	running := sv != nil && (sv.status == "running" || sv.activeTurnID != "")
	if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.HasActiveWork() {
		running = true
	}
	command := agentsvc.ParseGoalCommand(prompt, false)
	if running {
		goalStatus := ""
		if sv != nil && sv.goal != nil {
			goalStatus = sv.goal.Status
		}
		priority := agentsvc.GoalCommandStopsActiveRun(command, goalStatus)
		if priority {
			a.agentInterruptTurn(blk.SessionID)
		}
		a.agentEnqueueTurn(blockID, blk.SessionID, prompt, model, effort, sandbox, serviceTier, nil, nil, nil, nil, priority)
		return
	}
	a.agentStartTurnM2Internal(blk.SessionID, blockID, prompt, model, effort, sandbox, serviceTier, nil, nil, nil, nil, nil, false, nil)
}

func (a *app) agentSubmitPrompt(blockID, prompt string) {
	blk := a.ensureLayout().Blocks[blockID]
	if blk == nil {
		return
	}
	if blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.IsProviderNativeSubagent() {
			return
		}
	}
	pv := a.agent.ensurePaneView(blockID)
	if pv.creatingSession {
		return
	}
	atts := cloneAgentStrings(pv.attachments)
	media := cloneAgentMedia(pv.media)
	skills := cloneAgentSkills(pv.selectedSkills)
	mentions := agentPruneMentions(prompt, pv.mentions)
	if strings.TrimSpace(prompt) == "" && len(media) == 0 && len(atts) == 0 && len(skills) == 0 && len(mentions) == 0 {
		return
	}
	effEngine := a.effectivePaneEngine(blk, pv)
	model, effort, sandbox, serviceTier := a.agentResolvePaneTurnOptions(blk, pv)
	if _, isSideChat := parseAgentSideChatCommand(prompt); !isSideChat {
		sid := a.blockWorkspaceServerID(blk)
		if sid == localServerID {
			if proj, ok := a.agentPaneProject(blk); ok && proj.ID != "" {
				sid, _ = splitServerEntityID(proj.ID)
			}
		}
		if reason := a.agentAntigravitySendBlockReason(a.msg(), sid, effEngine, model); reason != "" {
			a.queueToast("warning", reason, "")
			return
		}
	}

	pv.draft = ""
	pv.attachments = nil
	pv.media = nil
	pv.selectedSkills = nil
	pv.mentions = nil
	pv.resetComposerTransientM2()
	a.clearPersistedComposerDraftForPane(blk, pv)

	if blk.SessionID != "" {
		if a.mobileOutboxEnabled() {
			sessSID, _ := splitServerEntityID(blk.SessionID)
			if a.isServerOfflineForOutbox(sessSID) {
				a.enqueueMobileOutboxWithEngine(blk.SessionID, blockID, prompt, effEngine, model, effort, sandbox, serviceTier, atts, media, skills, mentions)
				return
			}
		}
		a.agentStartTurnM2WithEngine(blk.SessionID, blockID, prompt, effEngine, model, effort, sandbox, serviceTier, atts, media, skills, mentions)
		return
	}
	if blk.SessionID == "" {
		hasNonText := len(atts) > 0 || len(media) > 0 || len(skills) > 0 || len(mentions) > 0
		if gCmd := agentsvc.ParseGoalCommand(prompt, hasNonText); gCmd != nil {
			if gCmd.Type != agentsvc.GoalCommandSet {
				a.queueToast("info", a.msg().AgentGoalNone(), "")
				return
			}
			if strings.TrimSpace(gCmd.Objective) == "" {
				a.queueToast("info", a.msg().AgentGoalNone(), "")
				restoreAgentFailedDraft(pv, a.userOriginalPromptForSent(blk.SessionID, blockID, prompt), atts, media, skills, mentions)
				return
			}
		}
	}

	proj, hasProj := a.agentPaneProject(blk)
	if !hasProj || proj.ID == "" {
		pv.draft = a.userOriginalPromptForSent(blk.SessionID, blockID, prompt)
		pv.attachments = atts
		pv.media = media
		pv.selectedSkills = skills
		pv.mentions = mentions
		return
	}
	a.agentCreateAndStartTurnM2(proj.ID, blockID, prompt, model, effort, sandbox, serviceTier, atts, media, skills, mentions)
}

func removeUnacceptedOptimisticAgentItem(sv *agentSessionView, optID string) bool {
	if sv == nil || optID == "" {
		return false
	}
	for i := len(sv.items) - 1; i >= 0; i-- {
		it := sv.items[i]
		if it == nil || (it.ID != optID && it.uiKey != optID) {
			continue
		}
		if !it.optimistic {
			return false
		}
		sv.unindexRenderItemID(it.TurnID, it.ID)
		sv.items = append(sv.items[:i], sv.items[i+1:]...)
		return true
	}
	return false
}

func findAgentItemByOptKey(sv *agentSessionView, optID string) *agentRenderItem {
	if sv == nil || optID == "" {
		return nil
	}
	for i := len(sv.items) - 1; i >= 0; i-- {
		it := sv.items[i]
		if it != nil && (it.ID == optID || it.uiKey == optID) {
			return it
		}
	}
	return nil
}

func (a *app) restoreAgentPaneDraftOnError(blockID, prompt string, atts []string, cleanMedia []agentsvc.MediaInput, cleanSkills []agentsvc.SkillInput, cleanMentions []agentsvc.MentionInput) {
	pv := a.agent.panes[blockID]
	sessID := ""
	if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
		sessID = blk.SessionID
	}
	restoreAgentFailedDraft(pv, a.userOriginalPromptForSent(sessID, blockID, prompt), atts, cleanMedia, cleanSkills, cleanMentions)
	if blk := a.ensureLayout().Blocks[blockID]; blk != nil && pv != nil {
		a.savePersistedPaneDraft(blk, pv, "")
	}
}

func restoreAgentFailedDraft(pv *agentPaneView, prompt string, atts []string, cleanMedia []agentsvc.MediaInput, cleanSkills []agentsvc.SkillInput, cleanMentions []agentsvc.MentionInput) {
	if pv == nil {
		return
	}
	if pv.draft == "" {
		pv.draft = prompt
		pv.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: prompt}
	}
	if len(pv.attachments) == 0 && len(atts) > 0 {
		pv.attachments = append([]string(nil), atts...)
	}
	if len(pv.media) == 0 && len(cleanMedia) > 0 {
		pv.media = cloneAgentMedia(cleanMedia)
	}
	if len(pv.selectedSkills) == 0 && len(cleanSkills) > 0 {
		pv.selectedSkills = append([]agentsvc.SkillInput(nil), cleanSkills...)
	}
	if len(pv.mentions) == 0 && len(cleanMentions) > 0 {
		pv.mentions = append([]agentsvc.MentionInput(nil), cleanMentions...)
	}
}

func (a *app) restoreAgentFailedDraftToSessionView(sessionID string, prompt string, atts []string, cleanMedia []agentsvc.MediaInput, cleanSkills []agentsvc.SkillInput, cleanMentions []agentsvc.MentionInput) {
	if sessionID == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if !sv.hasSavedPaneState {
		a.restorePersistedSessionDraftToView(sessionID, sv)
	}
	var saved agentPaneView
	restoreAgentPaneDraftFromSession(&saved, sv)
	restoreAgentFailedDraft(&saved, prompt, atts, cleanMedia, cleanSkills, cleanMentions)
	applyAgentPaneDraftToSession(sv, &saved)
	a.savePersistedSessionViewDraft(sessionID, sv)
}

func (a *app) restoreAgentTurnDraftOnError(sessionID, blockID, prompt string, atts []string, media []agentsvc.MediaInput, skills []agentsvc.SkillInput, mentions []agentsvc.MentionInput) {
	prompt = a.userOriginalPromptForSent(sessionID, blockID, prompt)
	if blockID == "" {
		a.restoreAgentFailedDraftToSessionView(sessionID, prompt, atts, media, skills, mentions)
		return
	}
	blk := a.ensureLayout().Blocks[blockID]
	if blk == nil {
		if sess, ok := a.agentFindSession(sessionID); ok && sess.IsHiddenChild() {
			rootID := a.agentRootCompanionParentID(sess.ID)
			if parked := a.term.sessionLayouts[sessionPaneOwnerKey(rootID, "", "")]; parked != nil {
				blk = parked.Blocks[blockID]
			}
		}
	}
	if blk == nil || blk.SessionID != sessionID {
		// The pane may now show another session or side tab. Return failed text
		// to its originating session without overwriting any newer draft there.
		a.restoreAgentFailedDraftToSessionView(sessionID, prompt, atts, media, skills, mentions)
		return
	}
	a.restoreAgentPaneDraftOnError(blockID, prompt, atts, media, skills, mentions)
}

func (a *app) newOptimisticAgentUserItem(prompt, trimmed string, atts []string, cleanMedia []agentsvc.MediaInput, cleanSkills []agentsvc.SkillInput, cleanMentions []agentsvc.MentionInput) *agentRenderItem {
	optText := prompt
	if trimmed == "" {
		if label := agentOptimisticMediaLabel(trimmed, cleanMedia, atts); label != "" {
			optText = label
		}
	}
	a.agent.localOptimistic++
	optID := fmt.Sprintf("optimistic-user-%d", a.agent.localOptimistic)
	return &agentRenderItem{
		ID:          optID,
		uiKey:       optID,
		Kind:        "user",
		Text:        optText,
		Status:      "completed",
		Completed:   true,
		SentAtMs:    time.Now().UnixMilli(),
		Attachments: cloneAgentStrings(atts),
		Media:       cloneAgentMedia(cleanMedia),
		Skills:      cloneAgentSkills(cleanSkills),
		Mentions:    cloneAgentMentions(cleanMentions),
		optimistic:  true,
	}
}

func (a *app) agentSessionResumeState(blk *UIBlock, sv *agentSessionView) (canResume, resumeTurn, hasPausedQueue bool) {
	if blk == nil || blk.SessionID == "" {
		return false, false, false
	}
	sess, _ := a.agentFindSession(blk.SessionID)
	if sess.ResourcePaused() {
		return sess.ResourceProtection.Phase == agentsvc.ResourceProtectionPaused, false, false
	}
	if sess.HasActiveWork() || (sv != nil && (sv.status == "running" || sv.activeTurnID != "")) {
		return false, false, false
	}
	if sv != nil && len(sv.pendingRequests) > 0 {
		return false, false, false
	}
	status := sess.Status
	if sv != nil {
		if sv.status != "" {
			status = sv.status
		}
		resumeTurn = sv.interrupted
		hasPausedQueue = len(sv.queuedTurns) > 0
	}
	resumeTurn = resumeTurn || status == "interrupted" || status == "error"
	return resumeTurn || hasPausedQueue, resumeTurn, hasPausedQueue
}

func (a *app) agentResumeSession(blockID, continuePrompt string) {
	blk := a.ensureLayout().Blocks[blockID]
	if blk == nil || blk.SessionID == "" {
		return
	}
	pv := a.agent.ensurePaneView(blockID)
	if pv.creatingSession {
		return
	}
	sv := a.agent.sessions[blk.SessionID]
	if sv != nil && (sv.hydrating || sv.rewindInFlight > 0 || len(sv.queueOpInFlight) > 0) {
		return
	}
	canResume, resumeTurn, hasPausedQueue := a.agentSessionResumeState(blk, sv)
	if !canResume {
		return
	}
	if sv != nil {
		sv.promptSuggestion = nil
	}
	if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.ResourcePaused() {
		sessionID := sess.ID
		sid, _ := splitServerEntityID(sessionID)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, err := a.callAgentRPC(ctx, sid, "resource.protection.resume", map[string]any{"session_id": sessionID}, nil)
			if err != nil {
				mygo.RunOnMain(func() { a.showAgentActionFailure(sessionID, a.formatAppError(err)); a.invalidateAllWindows() })
			}
		}()
		return
	}
	if resumeTurn {
		prompt := strings.TrimSpace(continuePrompt)
		if prompt == "" {
			prompt = a.msg().AgentContinuePrompt()
		}
		model, effort, sandbox, serviceTier := a.agentResolvePaneTurnOptions(blk, pv)
		a.agentStartTurnM2Internal(blk.SessionID, blockID, prompt, model, effort, sandbox, serviceTier, nil, nil, nil, nil, nil, true, nil)
		return
	}
	if hasPausedQueue && sv != nil && len(sv.queuedTurns) > 0 {
		a.agentSteerQueuedTurn(blockID, blk.SessionID, sv.queuedTurns[0].ID)
	}
}

func (a *app) agentStartTurnM2(sessionID, blockID, prompt, model, effort, sandboxMode, serviceTier string, attachments []string, media []agentsvc.MediaInput, skills []agentsvc.SkillInput, mentions []agentsvc.MentionInput) {
	a.agentStartTurnM2InternalWithEngine(sessionID, blockID, prompt, "", model, effort, sandboxMode, serviceTier, attachments, media, skills, mentions, nil, false, nil)
}

func (a *app) agentStartTurnM2WithEngine(sessionID, blockID, prompt, engine, model, effort, sandboxMode, serviceTier string, attachments []string, media []agentsvc.MediaInput, skills []agentsvc.SkillInput, mentions []agentsvc.MentionInput) {
	a.agentStartTurnM2InternalWithEngine(sessionID, blockID, prompt, engine, model, effort, sandboxMode, serviceTier, attachments, media, skills, mentions, nil, false, nil)
}

func (a *app) agentStartTurnM2WithOptItem(sessionID, blockID, prompt, model, effort, sandboxMode, serviceTier string, attachments []string, media []agentsvc.MediaInput, skills []agentsvc.SkillInput, mentions []agentsvc.MentionInput, prebuiltOpt *agentRenderItem) {
	a.agentStartTurnM2InternalWithEngine(sessionID, blockID, prompt, "", model, effort, sandboxMode, serviceTier, attachments, media, skills, mentions, prebuiltOpt, false, nil)
}

func (a *app) agentStartTurnM2Internal(sessionID, blockID, prompt, model, effort, sandboxMode, serviceTier string, attachments []string, media []agentsvc.MediaInput, skills []agentsvc.SkillInput, mentions []agentsvc.MentionInput, prebuiltOpt *agentRenderItem, preserveDraft bool, onStart func(error)) {
	a.agentStartTurnM2InternalWithEngine(sessionID, blockID, prompt, "", model, effort, sandboxMode, serviceTier, attachments, media, skills, mentions, prebuiltOpt, preserveDraft, onStart)
}

func (a *app) agentStartTurnM2InternalWithEngine(sessionID, blockID, prompt, engine, model, effort, sandboxMode, serviceTier string, attachments []string, media []agentsvc.MediaInput, skills []agentsvc.SkillInput, mentions []agentsvc.MentionInput, prebuiltOpt *agentRenderItem, preserveDraft bool, onStart func(error)) {
	trimmed := strings.TrimSpace(prompt)
	providerPrompt := expandAssistantCitationsForProvider(prompt)
	cleanMedia, atts := agentNormalizeMediaAndAttachments(media, attachments)
	cleanSkills := agentCleanSkills(skills)
	cleanMentions := agentPruneMentions(prompt, mentions)
	engine = strings.TrimSpace(engine)
	if sessionID == "" || (trimmed == "" && len(cleanMedia) == 0 && len(atts) == 0 && len(cleanSkills) == 0 && len(cleanMentions) == 0) {
		if onStart != nil {
			onStart(context.Canceled)
		}
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sess, ok := a.agentFindSession(sessionID); ok && sess.HasActiveWork() {
		if onStart != nil {
			onStart(context.Canceled)
			return
		}
		a.agentEnqueueTurnWithEngine(blockID, sessionID, prompt, engine, model, effort, sandboxMode, serviceTier, atts, cleanMedia, cleanSkills, cleanMentions, false)
		return
	}

	sv.turnError = ""
	sv.hydrateError = false
	sv.hydrateAttempt = 0
	sv.interrupted = false
	sv.status = "running"
	optItem := prebuiltOpt
	if optItem == nil {
		optItem = a.newOptimisticAgentUserItem(prompt, trimmed, atts, cleanMedia, cleanSkills, cleanMentions)
	}
	if optItem.ExtensionOverlays != nil && optItem.ExtensionOverlays[translationPluginID] != nil {
		ov := optItem.ExtensionOverlays[translationPluginID]
		a.persistTranslationOverlayAsync(sessionID, "", a.userOverlayContentHash(ov, prompt), *ov)
	} else {
		a.attachAndPersistPendingUserOverlay(sessionID, blockID, prompt, optItem)
	}
	extraCtx := a.consumePendingExtraContext(sessionID, blockID)
	optID := optItem.uiKey
	if optID == "" {
		optID = optItem.ID
	}
	sv.items = append(sv.items, optItem)
	sv.indexRenderItem(optItem)
	sv.contentSeq++

	if pv := a.agent.panes[blockID]; pv != nil {
		pv.pinnedBottom = true
		pv.holdScrollFrames = 0
		pv.scroll.Y = math.MaxFloat32
		if !preserveDraft {
			pv.attachments = nil
			pv.media = nil
			pv.selectedSkills = nil
			pv.mentions = nil
			pv.resetComposerTransientM2()
		}
	}

	// Optimistically mirror idle -> running in index so Stop button morphs immediately.
	a.setAgentSessionStatus(sessionID, "running", "")
	a.invalidateAllWindows()

	var (
		ctxWindow      string
		alwaysThinking *bool
		ultracode      bool
	)
	if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
		if pv := a.agent.panes[blockID]; pv != nil {
			ctxWindow, alwaysThinking, ultracode, _ = a.agentResolvePaneClaudeExtras(blk, pv)
		}
	}
	sid, _ := splitServerEntityID(sessionID)
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			run := func() {
				localOpts := agentsvc.TurnOptions{
					Engine:          engine,
					Model:           model,
					ReasoningEffort: effort,
					RuntimeMode:     sandboxMode,
					ServiceTier:     serviceTier,
					ContextWindow:   ctxWindow,
					AlwaysThinking:  alwaysThinking,
					Ultracode:       ultracode,
					Attachments:     atts,
					Media:           cleanMedia,
					Skills:          cleanSkills,
					Mentions:        cleanMentions,
				}
				if extraCtx != "" {
					localOpts.AppendContext = append(localOpts.AppendContext, extraCtx)
				}
				updatedSess, turnID, err := svc.StartTurnWithOptions(context.Background(), sessionID, providerPrompt, localOpts)
				finish := func() {
					if onStart != nil {
						defer onStart(err)
					}
					if err != nil {
						if agentGoalCommandErrorIsTooLong(err) {
							a.finishAgentGoalCommandNotice(sessionID, a.msg().AgentGoalTooLong(), sv)
							a.recordLocalAgentIndex(svc.Index())
							a.invalidateAllWindows()
							return
						}
						if agentGoalCommandErrorIsNoGoal(err) {
							a.finishAgentGoalCommandNoGoal(sessionID, sv)
							a.recordLocalAgentIndex(svc.Index())
							a.invalidateAllWindows()
							return
						}
						if removeUnacceptedOptimisticAgentItem(sv, optID) && !preserveDraft {
							a.restoreAgentTurnDraftOnError(sessionID, blockID, prompt, atts, cleanMedia, cleanSkills, cleanMentions)
						}
						sv.turnError = a.formatAppError(err)
						sv.status = "error"
						sv.contentSeq++
						a.setAgentSessionStatus(sessionID, "error", sv.turnError)
					} else if turnID != "" {
						sv.activeTurnID = turnID
						if it := findAgentItemByOptKey(sv, optID); it != nil && it.TurnID == "" {
							it.TurnID = turnID
							sv.indexRenderItem(it)
						}
						a.reconcilePaneSelectionAfterSessionUpdate(blockID, updatedSess)
					} else {
						a.finishAgentGoalCommand(sessionID, prompt, sv)
					}
					a.recordLocalAgentIndex(svc.Index())
					a.invalidateAllWindows()
				}
				if a.runtimeReady {
					mygo.RunOnMain(finish)
				} else {
					finish()
				}
			}
			if a.runtimeReady {
				go run()
			} else {
				run()
			}
		} else if onStart != nil {
			onStart(context.Canceled)
		}
		return
	}

	a.ensureServerReadyForAction(sid)
	a.syncAgentAttachments()
	gen := a.serverGenFor(sid)
	go func() {
		stageCtx, stageCancel := context.WithTimeout(context.Background(), a.remoteAttachmentStageTimeout(sid, atts, cleanMedia))
		wireAtts, wireMedia, stageErr := a.stageRemoteTurnAttachments(stageCtx, sid, atts, cleanMedia)
		stageCancel()
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		var out struct {
			Session agentsvc.Session `json:"session"`
			TurnID  string           `json:"turn_id"`
		}
		err := stageErr
		if err == nil {
			params := map[string]any{
				"session_id":       sessionID,
				"prompt":           providerPrompt,
				"model":            model,
				"reasoning_effort": effort,
			}
			if engine != "" {
				params["engine"] = engine
			}
			if sandboxMode != "" {
				params["runtime_mode"] = agentsvc.NormalizeRuntimeMode(sandboxMode)
			}
			if serviceTier != "" {
				params["service_tier"] = serviceTier
			}
			if ctxWindow != "" {
				params["context_window"] = ctxWindow
			}
			if alwaysThinking != nil {
				params["always_thinking"] = *alwaysThinking
			}
			if ultracode {
				params["ultracode"] = true
			}
			if len(wireAtts) > 0 {
				params["attachments"] = wireAtts
			}
			if len(wireMedia) > 0 {
				params["media"] = wireMedia
			}
			if len(cleanSkills) > 0 {
				params["skills"] = cleanSkills
			}
			if len(cleanMentions) > 0 {
				params["mentions"] = cleanMentions
			}
			if extraCtx != "" {
				params["extra_context"] = extraCtx
			}
			var sentGen uint64
			_, sentGen, err = a.callAgentRPCWithGeneration(ctx, sid, "agent.turn.start", params, &out)
			if sid != localServerID {
				gen = sentGen
			}
		}
		mygo.RunOnMain(func() {
			if !a.canApplyAgentRPCResult(sid, sessionID, sv, gen, err) {
				if err != nil && !preserveDraft && a.agent.sessions[sessionID] == sv {
					if removeUnacceptedOptimisticAgentItem(sv, optID) {
						a.restoreAgentTurnDraftOnError(sessionID, blockID, prompt, atts, cleanMedia, cleanSkills, cleanMentions)
					}
				}
				if onStart != nil {
					onStart(context.Canceled)
				}
				return
			}
			if onStart != nil {
				defer onStart(err)
			}
			if err != nil {
				if agentGoalCommandErrorIsTooLong(err) {
					a.finishAgentGoalCommandNotice(sessionID, a.msg().AgentGoalTooLong(), sv)
					a.invalidateAllWindows()
					return
				}
				if agentGoalCommandErrorIsNoGoal(err) {
					a.finishAgentGoalCommandNoGoal(sessionID, sv)
					a.invalidateAllWindows()
					return
				}
				if a.mobileOutboxEnabled() && onStart == nil && isMobileOutboxRetryableNetErr(err) {
					removeUnacceptedOptimisticAgentItem(sv, optID)
					sv.turnError = ""
					sv.status = "idle"
					a.setAgentSessionStatus(sessionID, "idle", "")
					a.enqueueMobileOutboxWithEngine(sessionID, blockID, prompt, engine, model, effort, sandboxMode, serviceTier, atts, cleanMedia, cleanSkills, cleanMentions)
					return
				}
				if removeUnacceptedOptimisticAgentItem(sv, optID) && !preserveDraft {
					a.restoreAgentTurnDraftOnError(sessionID, blockID, prompt, atts, cleanMedia, cleanSkills, cleanMentions)
				}
				sv.turnError = a.formatAppError(err)
				sv.status = "error"
				sv.contentSeq++
				a.setAgentSessionStatus(sessionID, "error", sv.turnError)
			} else if out.TurnID != "" {
				sv.activeTurnID = out.TurnID
				if it := findAgentItemByOptKey(sv, optID); it != nil && it.TurnID == "" {
					it.TurnID = out.TurnID
					sv.indexRenderItem(it)
				}
				if out.Session.ID != "" {
					for i := range a.agent.index.Sessions {
						if a.agent.index.Sessions[i].ID == sessionID {
							a.agent.index.Sessions[i].UserSelection = out.Session.UserSelection
							a.agent.index.Sessions[i].ProviderThreads = out.Session.ProviderThreads
							a.agent.index.Sessions[i].ActiveThreadRef = out.Session.ActiveThreadRef
							break
						}
					}
					a.reconcilePaneSelectionAfterSessionUpdate(blockID, out.Session)
				}
			} else {
				a.finishAgentGoalCommand(sessionID, prompt, sv)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) agentCreateAndStartTurnM2(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier string, attachments []string, media []agentsvc.MediaInput, skills []agentsvc.SkillInput, mentions []agentsvc.MentionInput) {
	trimmed := strings.TrimSpace(prompt)
	cleanMedia, atts := agentNormalizeMediaAndAttachments(media, attachments)
	cleanSkills := agentCleanSkills(skills)
	cleanMentions := agentPruneMentions(prompt, mentions)
	if projectID == "" || (trimmed == "" && len(cleanMedia) == 0 && len(atts) == 0 && len(cleanSkills) == 0 && len(cleanMentions) == 0) {
		return
	}
	var blk *UIBlock
	var pv *agentPaneView
	if blockID != "" {
		blk = a.ensureLayout().Blocks[blockID]
		pv = a.agent.ensurePaneView(blockID)
		if pv.creatingSession {
			return
		}
		if pv.draft == prompt {
			pv.draft = ""
		}
		pv.attachments = nil
		pv.media = nil
		pv.selectedSkills = nil
		pv.mentions = nil
		pv.resetComposerTransientM2()
	}
	a.clearPersistedComposerDraftByKey(agentUnboundDraftKey(projectID))
	effEngine := a.effectivePaneEngine(blk, pv)
	delete(a.agent.collapsedProjects, projectID)
	initTitle := derivePromptSessionTitle(trimmed)
	if initTitle == "" {
		initTitle = agentOptimisticMediaLabel("", cleanMedia, atts)
	}

	restoreOnError := func() {
		if blockID != "" {
			if curBlk := a.ensureLayout().Blocks[blockID]; curBlk != nil && curBlk.SessionID == "" {
				a.restoreAgentPaneDraftOnError(blockID, prompt, atts, cleanMedia, cleanSkills, cleanMentions)
				return
			}
		}
		var tmp agentPaneView
		restoreAgentFailedDraft(&tmp, prompt, atts, cleanMedia, cleanSkills, cleanMentions)
		key := agentUnboundDraftKey(projectID)
		if entry, ok := buildPersistedComposerDraftFromPane(key, "", projectID, &tmp, a.composerDraftsNow().UnixMilli()); ok {
			if a.setPersistedComposerDraft(key, entry, true) {
				a.flushComposerDraftsNow()
			}
		}
	}

	var (
		ctxWindow      string
		alwaysThinking *bool
		ultracode      bool
	)
	if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
		ctxWindow, alwaysThinking, ultracode, _ = a.agentResolvePaneClaudeExtras(blk, pv)
	}
	sid, _ := splitServerEntityID(projectID)
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			sess, snap, err := svc.CreateSessionWithOptions(agentsvc.CreateSessionOptions{
				ProjectID:       projectID,
				Title:           initTitle,
				TitleAuto:       initTitle != "",
				Model:           model,
				ReasoningEffort: effort,
				ServiceTier:     serviceTier,
				ContextWindow:   ctxWindow,
				AlwaysThinking:  alwaysThinking,
				Ultracode:       ultracode,
				RuntimeMode:     sandboxMode,
				Engine:          effEngine,
			})
			if err != nil {
				a.agent.daemonErr = err.Error()
				restoreOnError()
				a.invalidateAllWindows()
				return
			}
			a.agent.daemonErr = ""
			a.bindCreatedAgentSessionAndStartTurnM2(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier, atts, cleanMedia, cleanSkills, cleanMentions, sess, snap)
		}
		return
	}

	var prebuiltOpt *agentRenderItem
	if pv != nil {
		prebuiltOpt = a.newOptimisticAgentUserItem(prompt, trimmed, atts, cleanMedia, cleanSkills, cleanMentions)
		if uOv := a.consumePendingUserOverlay("", blockID, prompt); uOv != nil {
			prebuiltOpt.ExtensionOverlays = map[string]*agentsvc.TurnItemOverlay{translationPluginID: uOv}
		}
		creatingSV := newAgentSessionView()
		creatingSV.hydrated = true
		creatingSV.status = "running"
		creatingSV.items = append(creatingSV.items, prebuiltOpt)
		creatingSV.indexRenderItem(prebuiltOpt)
		creatingSV.contentSeq = 1

		pv.creatingSession = true
		pv.creatingProjectID = projectID
		pv.creatingModel = model
		pv.creatingEffort = effort
		pv.creatingSandbox = sandboxMode
		pv.creatingOptItem = prebuiltOpt
		pv.creatingSessionView = creatingSV
		pv.pinnedBottom = true
		pv.holdScrollFrames = 0
		pv.scroll.Y = math.MaxFloat32
		a.invalidateAllWindows()
	}
	clearCreatingPane := func() *agentRenderItem {
		if pv == nil {
			return prebuiltOpt
		}
		handed := pv.creatingOptItem
		pv.creatingSession = false
		pv.creatingProjectID = ""
		pv.creatingModel = ""
		pv.creatingEffort = ""
		pv.creatingSandbox = ""
		pv.creatingOptItem = nil
		pv.creatingSessionView = nil
		return handed
	}
	pendingOrch := ""
	var launchStrategy *agentsvc.WorkspaceStrategy
	if pv != nil {
		pendingOrch = pv.pendingOrchestrationID
		st := pv.effectiveWorktreeStrategy(a.resolvedWorktreeSettingsForProject(projectID))
		if st.Type != "" && st.Type != agentsvc.WorkspaceStrategyLocal {
			launchStrategy = &st
		}
	}
	atomicInitialTurn := pendingOrch != orchestrationIDOrchestrator
	providerPrompt := expandAssistantCitationsForProvider(prompt)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
		var wireAtts []string
		var wireMedia []agentsvc.MediaInput
		var stageErr error
		if atomicInitialTurn {
			stageCtx, stageCancel := context.WithTimeout(context.Background(), a.remoteAttachmentStageTimeout(sid, atts, cleanMedia))
			wireAtts, wireMedia, stageErr = a.stageRemoteTurnAttachments(stageCtx, sid, atts, cleanMedia)
			stageCancel()
		}
		rpcTimeout := 10 * time.Second
		if atomicInitialTurn {
			rpcTimeout = 35 * time.Second
		}
		ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
		defer cancel()
		var out struct {
			Session       agentsvc.Session                `json:"session"`
			Index         agentsvc.IndexSnapshot          `json:"index"`
			Attached      bool                            `json:"attached"`
			LastSeq       uint64                          `json:"last_seq"`
			TurnStarted   bool                            `json:"turn_started"`
			TurnID        string                          `json:"turn_id"`
			SetupSnapshot *agentsvc.WorktreeSetupSnapshot `json:"setup_snapshot"`
		}
		err := stageErr
		if err == nil {
			params := map[string]any{
				"project_id": projectID,
				"attach":     true,
			}
			if launchStrategy != nil {
				params["workspace_strategy"] = launchStrategy
			}
			if effEngine != "" && effEngine != agentsvc.EngineCodex {
				params["engine"] = effEngine
			}
			if initTitle != "" {
				params["title"] = initTitle
				params["auto_title"] = true
			}
			if model != "" {
				params["model"] = model
			}
			if effort != "" {
				params["reasoning_effort"] = effort
			}
			if sandboxMode != "" {
				params["runtime_mode"] = agentsvc.NormalizeRuntimeMode(sandboxMode)
			}
			if serviceTier != "" {
				params["service_tier"] = serviceTier
			}
			if ctxWindow != "" {
				params["context_window"] = ctxWindow
			}
			if alwaysThinking != nil {
				params["always_thinking"] = *alwaysThinking
			}
			if ultracode {
				params["ultracode"] = true
			}
			if atomicInitialTurn {
				initialTurn := map[string]any{
					"prompt":           providerPrompt,
					"model":            model,
					"reasoning_effort": effort,
				}
				if sandboxMode != "" {
					initialTurn["runtime_mode"] = agentsvc.NormalizeRuntimeMode(sandboxMode)
				}
				if serviceTier != "" {
					initialTurn["service_tier"] = serviceTier
				}
				if ctxWindow != "" {
					initialTurn["context_window"] = ctxWindow
				}
				if alwaysThinking != nil {
					initialTurn["always_thinking"] = *alwaysThinking
				}
				if ultracode {
					initialTurn["ultracode"] = true
				}
				if len(wireAtts) > 0 {
					initialTurn["attachments"] = wireAtts
				}
				if len(wireMedia) > 0 {
					initialTurn["media"] = wireMedia
				}
				if len(cleanSkills) > 0 {
					initialTurn["skills"] = cleanSkills
				}
				if len(cleanMentions) > 0 {
					initialTurn["mentions"] = cleanMentions
				}
				if extraCtx := a.consumePendingExtraContext("", blockID); extraCtx != "" {
					initialTurn["extra_context"] = extraCtx
				}
				params["initial_turn"] = initialTurn
			}
			var sentGen uint64
			_, sentGen, err = a.callAgentRPCWithGeneration(ctx, sid, "agent.session.create", params, &out)
			if sid != localServerID {
				gen = sentGen
			}
		}
		mygo.RunOnMain(func() {
			if !a.canApplyAgentCreateResult(sid, gen, err) {
				_ = clearCreatingPane()
				if err != nil {
					restoreOnError()
					a.invalidateAllWindows()
				}
				return
			}
			handedOpt := clearCreatingPane()
			if err != nil {
				a.agent.daemonErr = a.formatAppError(err)
				restoreOnError()
				a.invalidateAllWindows()
				return
			}
			a.agent.daemonErr = ""
			if out.SetupSnapshot != nil && out.Session.ID != "" {
				a.setAgentWorktreeSetupSnapshot(out.Session.ID, out.SetupSnapshot)
			}
			if out.Session.WorktreePath != "" {
				a.recordLastWorktreeForProject(projectID, out.Session.WorktreePath, out.Session.Branch)
			}
			turnStarted := out.TurnStarted || (atomicInitialTurn && launchStrategy != nil && launchStrategy.Type == agentsvc.WorkspaceStrategyWorktree)
			a.bindCreatedAgentSessionAndStartTurnM2WithAttachAndResult(projectID, blockID, prompt, model, effort, sandboxMode, serviceTier, atts, cleanMedia, cleanSkills, cleanMentions, out.Session, out.Index, out.Attached, out.LastSeq, handedOpt, turnStarted, out.TurnID)
		})
	}()
}

func (a *app) agentSteerTurn(blockID, sessionID, prompt string, attachments []string, media []agentsvc.MediaInput, skills []agentsvc.SkillInput, mentions []agentsvc.MentionInput) {
	a.agentSteerTurnWithOptions(blockID, sessionID, prompt, "", "", "", "", attachments, media, skills, mentions)
}

func (a *app) agentSteerTurnWithOptions(blockID, sessionID, prompt, model, effort, sandboxMode, serviceTier string, attachments []string, media []agentsvc.MediaInput, skills []agentsvc.SkillInput, mentions []agentsvc.MentionInput) {
	trimmed := strings.TrimSpace(prompt)
	providerPrompt := expandAssistantCitationsForProvider(prompt)
	cleanMedia, atts := agentNormalizeMediaAndAttachments(media, attachments)
	cleanSkills := agentCleanSkills(skills)
	cleanMentions := agentPruneMentions(prompt, mentions)
	if sessionID == "" || (trimmed == "" && len(cleanMedia) == 0 && len(atts) == 0 && len(cleanSkills) == 0 && len(cleanMentions) == 0) {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)

	optText := prompt
	if trimmed == "" {
		if label := agentOptimisticMediaLabel(trimmed, cleanMedia, atts); label != "" {
			optText = label
		}
	}

	a.agent.localOptimistic++
	optID := fmt.Sprintf("optimistic-steer-%d", a.agent.localOptimistic)
	sv.turnError = ""
	optItem := &agentRenderItem{
		ID:          optID,
		uiKey:       optID,
		TurnID:      sv.activeTurnID,
		Kind:        "user",
		Phase:       "steer",
		Text:        optText,
		Status:      "completed",
		Completed:   true,
		SentAtMs:    time.Now().UnixMilli(),
		Attachments: cloneAgentStrings(atts),
		Media:       cloneAgentMedia(cleanMedia),
		Skills:      cloneAgentSkills(cleanSkills),
		Mentions:    cloneAgentMentions(cleanMentions),
		optimistic:  true,
	}
	a.attachAndPersistPendingUserOverlay(sessionID, blockID, prompt, optItem)
	steerExtraCtx := a.consumePendingExtraContext(sessionID, blockID)
	sv.items = append(sv.items, optItem)
	sv.indexRenderItem(optItem)
	sv.contentSeq++

	if pv := a.agent.panes[blockID]; pv != nil {
		pv.draft = ""
		pv.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
		pv.attachments = nil
		pv.media = nil
		pv.selectedSkills = nil
		pv.mentions = nil
		pv.resetComposerTransientM2()
		pv.pinnedBottom = true
		pv.holdScrollFrames = 0
		pv.scroll.Y = math.MaxFloat32
		if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
			a.clearPersistedComposerDraftForPane(blk, pv)
		} else {
			a.clearPersistedComposerDraftByKey(agentSessionDraftKey(sessionID))
		}
	} else {
		a.clearPersistedComposerDraftByKey(agentSessionDraftKey(sessionID))
	}
	a.invalidateAllWindows()

	var steerCtxWin string
	var steerAlwaysThink *bool
	var steerUltra bool
	if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
		if pv := a.agent.panes[blockID]; pv != nil {
			steerCtxWin, steerAlwaysThink, steerUltra, _ = a.agentResolvePaneClaudeExtras(blk, pv)
		}
	}
	opts := agentsvc.StartTurnOptions{
		SessionID:       sessionID,
		Prompt:          providerPrompt,
		Model:           model,
		ReasoningEffort: effort,
		RuntimeMode:     sandboxMode,
		ServiceTier:     serviceTier,
		ContextWindow:   steerCtxWin,
		AlwaysThinking:  steerAlwaysThink,
		Ultracode:       steerUltra,
		ExtraContext:    steerExtraCtx,
		Attachments:     atts,
		Media:           cleanMedia,
		Skills:          cleanSkills,
		Mentions:        cleanMentions,
	}

	reconcileSteerFallback := func(turnID string, steered bool) {
		if turnID != "" {
			sv.activeTurnID = turnID
		}
		it := findAgentItemByOptKey(sv, optID)
		if it == nil {
			return
		}
		oldTurnID := it.TurnID
		if !steered && it.Phase == "steer" {
			it.Phase = ""
			sv.contentSeq++
		}
		if turnID != "" && it.TurnID != turnID {
			sv.unindexRenderItemID(oldTurnID, it.ID)
			it.TurnID = turnID
			sv.indexRenderItem(it)
			sv.contentSeq++
		}
	}

	sid, _ := splitServerEntityID(sessionID)
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			run := func() {
				_, turnID, steered, err := svc.SteerTurnDetailed(context.Background(), opts)
				finish := func() {
					if err != nil {
						if removeUnacceptedOptimisticAgentItem(sv, optID) {
							a.restoreAgentTurnDraftOnError(sessionID, blockID, prompt, atts, cleanMedia, cleanSkills, cleanMentions)
						}
						sv.turnError = a.formatAppError(err)
						sv.contentSeq++
					} else {
						reconcileSteerFallback(turnID, steered)
					}
					a.invalidateAllWindows()
				}
				if a.runtimeReady {
					mygo.RunOnMain(finish)
				} else {
					finish()
				}
			}
			if a.runtimeReady {
				go run()
			} else {
				run()
			}
		}
		return
	}

	a.syncAgentAttachments()
	gen := a.serverGenFor(sid)
	go func() {
		stageCtx, stageCancel := context.WithTimeout(context.Background(), a.remoteAttachmentStageTimeout(sid, atts, cleanMedia))
		wireAtts, wireMedia, stageErr := a.stageRemoteTurnAttachments(stageCtx, sid, atts, cleanMedia)
		stageCancel()
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		var out struct {
			Session agentsvc.Session `json:"session"`
			TurnID  string           `json:"turn_id"`
			Steered *bool            `json:"steered"`
		}
		err := stageErr
		if err == nil {
			wireOpts := opts
			wireOpts.Attachments = wireAtts
			wireOpts.Media = wireMedia
			var sentGen uint64
			_, sentGen, err = a.callAgentRPCWithGeneration(ctx, sid, "agent.turn.steer", wireOpts, &out)
			if sid != localServerID {
				gen = sentGen
			}
		}
		mygo.RunOnMain(func() {
			if !a.canApplyAgentRPCResult(sid, sessionID, sv, gen, err) {
				if err != nil && a.agent.sessions[sessionID] == sv {
					if removeUnacceptedOptimisticAgentItem(sv, optID) {
						a.restoreAgentTurnDraftOnError(sessionID, blockID, prompt, atts, cleanMedia, cleanSkills, cleanMentions)
					}
				}
				return
			}
			if err != nil {
				if removeUnacceptedOptimisticAgentItem(sv, optID) {
					a.restoreAgentTurnDraftOnError(sessionID, blockID, prompt, atts, cleanMedia, cleanSkills, cleanMentions)
				}
				sv.turnError = a.formatAppError(err)
				sv.contentSeq++
			} else {
				steered := true
				if out.Steered != nil {
					steered = *out.Steered
				}
				reconcileSteerFallback(out.TurnID, steered)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) agentRespondRequest(sessionID, requestID string, decision agentsvc.RequestDecision) {
	if sessionID == "" || requestID == "" {
		return
	}
	if a.agent.reqInFlight == nil {
		a.agent.reqInFlight = make(map[string]bool)
	}
	if a.agent.reqInFlight[requestID] {
		return
	}
	wl := a.ensureLayout()
	for blockID, pv := range a.agent.panes {
		if pv == nil {
			continue
		}
		if pv.reqActiveID == requestID && pv.reqSubmitting {
			return
		}
		if blk := wl.Blocks[blockID]; blk != nil && blk.SessionID == sessionID && (pv.reqActiveID == "" || pv.reqActiveID == requestID) {
			pv.reqSubmitting = true
		}
		if pv.reqActiveID == requestID {
			pv.reqSubmitting = true
		}
	}
	a.agent.reqInFlight[requestID] = true
	a.invalidateAllWindows()

	sv := a.agent.ensureSessionView(sessionID)
	finish := func(err error) {
		delete(a.agent.reqInFlight, requestID)
		curLayout := a.ensureLayout()
		for blockID, pv := range a.agent.panes {
			if pv == nil {
				continue
			}
			blk := curLayout.Blocks[blockID]
			if pv.reqActiveID == requestID || (blk != nil && blk.SessionID == sessionID) {
				pv.reqSubmitting = false
			}
		}
		if err == nil || errors.Is(err, agentsvc.ErrRequestNotFound) {
			a.applyAgentRequestResolved(sv, agentsvc.SessionEvent{
				SessionID: sessionID,
				RequestID: requestID,
			})
		} else {
			sv.turnError = err.Error()
			sv.contentSeq++
			a.showAgentActionFailure(sessionID, err.Error())
		}
		a.invalidateAllWindows()
	}

	sid, _ := splitServerEntityID(sessionID)
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			run := func() {
				err := svc.RespondRequest(context.Background(), sessionID, requestID, decision)
				if a.runtimeReady {
					mygo.RunOnMain(func() { finish(err) })
				} else {
					finish(err)
				}
			}
			if a.runtimeReady {
				go run()
			} else {
				run()
			}
		} else {
			finish(errors.New("codex service unavailable"))
		}
		return
	}

	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, err := a.callAgentRPC(ctx, sid, "agent.request.respond", map[string]any{
			"session_id": sessionID,
			"request_id": requestID,
			"decision":   decision,
		}, nil)
		mygo.RunOnMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			finish(err)
		})
	}()
}

func (a *app) agentSearchFilesAsync(blockID, projectID, query string) {
	if blockID == "" || projectID == "" {
		return
	}
	pv := a.agent.ensurePaneView(blockID)
	pv.fileSearchSeq++
	seq := pv.fileSearchSeq
	pv.fileSearchLoading = true
	a.invalidateAllWindows()

	applyResult := func(hits []agentsvc.FuzzyFileHit, err error) {
		curPV := a.agent.panes[blockID]
		if curPV == nil || curPV.fileSearchSeq != seq {
			return
		}
		curPV.fileSearchLoading = false
		if err != nil {
			curPV.fileHits = nil
		} else {
			curPV.fileHits = append([]agentsvc.FuzzyFileHit(nil), hits...)
		}
		a.invalidateAllWindows()
	}

	sid, _ := splitServerEntityID(projectID)
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			run := func() {
				hits, err := svc.SearchFiles(context.Background(), projectID, query, 20)
				if a.runtimeReady {
					mygo.RunOnMain(func() { applyResult(hits, err) })
				} else {
					applyResult(hits, err)
				}
			}
			if a.runtimeReady {
				go run()
			} else {
				run()
			}
		} else {
			applyResult(nil, nil)
		}
		return
	}

	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Hits []agentsvc.FuzzyFileHit `json:"hits"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.files.search", map[string]any{
			"project_id": projectID,
			"query":      query,
			"limit":      20,
		}, &out)
		mygo.RunOnMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			applyResult(out.Hits, err)
		})
	}()
}

// invalidateAgentSkillsForServer clears cached project skills for serverID and
// bumps the server's skills generation so in-flight RPC responses from before
// an extension profile/enable/uninstall change cannot repopulate stale skills.
func (a *app) invalidateAgentSkillsForServer(serverID string) {
	if a == nil {
		return
	}
	targetSID := normalizeServerID(serverID)
	if a.agent.skillsCacheGen == nil {
		a.agent.skillsCacheGen = make(map[string]uint64)
	}
	a.agent.skillsCacheGen[targetSID]++
	for pid := range a.agent.skillsByProject {
		if sid, _ := splitServerEntityID(pid); sid == targetSID {
			delete(a.agent.skillsByProject, pid)
		}
	}
	for pid := range a.agent.skillsLoading {
		if sid, _ := splitServerEntityID(pid); sid == targetSID {
			delete(a.agent.skillsLoading, pid)
		}
	}
}

func (a *app) agentEnsureSkillsLoaded(projectID string, force bool) []agentsvc.SkillMeta {
	if projectID == "" {
		return nil
	}
	if a.agent.skillsByProject == nil {
		a.agent.skillsByProject = make(map[string][]agentsvc.SkillMeta)
	}
	if a.agent.skillsLoading == nil {
		a.agent.skillsLoading = make(map[string]bool)
	}
	if a.agent.skillsCacheGen == nil {
		a.agent.skillsCacheGen = make(map[string]uint64)
	}
	cached, ok := a.agent.skillsByProject[projectID]
	if ok && !force {
		return cached
	}
	if a.agent.skillsLoading[projectID] {
		return cached
	}
	a.agent.skillsLoading[projectID] = true

	sid, _ := splitServerEntityID(projectID)
	skillsGen := a.agent.skillsCacheGen[sid]
	applyResult := func(skills []agentsvc.SkillMeta, err error) {
		if a.agent.skillsCacheGen[sid] != skillsGen {
			return
		}
		delete(a.agent.skillsLoading, projectID)
		if err == nil {
			if skills == nil {
				skills = []agentsvc.SkillMeta{}
			}
			a.agent.skillsByProject[projectID] = append([]agentsvc.SkillMeta(nil), skills...)
		}
		a.invalidateAllWindows()
	}

	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			run := func() {
				skills, err := svc.ListSkills(context.Background(), projectID, force)
				if a.runtimeReady {
					mygo.RunOnMain(func() { applyResult(skills, err) })
				} else {
					applyResult(skills, err)
				}
			}
			if a.runtimeReady {
				go run()
			} else {
				run()
			}
		} else {
			delete(a.agent.skillsLoading, projectID)
		}
		return a.agent.skillsByProject[projectID]
	}

	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var out struct {
			Skills []agentsvc.SkillMeta `json:"skills"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.skills.list", map[string]any{
			"project_id":   projectID,
			"force_reload": force,
		}, &out)
		mygo.RunOnMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			applyResult(out.Skills, err)
		})
	}()
	return cached
}

func (a *app) agentCompactSession(sessionID string) {
	if sessionID == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.isCompacting() {
		return
	}
	noteAgentClientCompactionRequested(sv)
	sv.compacting = true
	sv.turnError = ""
	a.invalidateAllWindows()

	finish := func(err error) {
		if err != nil {
			sv.compacting = false
			sv.preCompactTokens = 0
			sv.turnError = err.Error()
			sv.contentSeq++
			a.showAgentActionFailure(sessionID, err.Error())
		}
		a.invalidateAllWindows()
	}

	sid, _ := splitServerEntityID(sessionID)
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			run := func() {
				err := svc.CompactSession(context.Background(), sessionID)
				if a.runtimeReady {
					mygo.RunOnMain(func() { finish(err) })
				} else {
					finish(err)
				}
			}
			if a.runtimeReady {
				go run()
			} else {
				run()
			}
		} else {
			finish(errors.New("codex service unavailable"))
		}
		return
	}

	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		_, err := a.callAgentRPC(ctx, sid, "agent.session.compact", map[string]any{
			"session_id": sessionID,
		}, nil)
		mygo.RunOnMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			finish(err)
		})
	}()
}

func (a *app) agentReconnectDaemon() {
	a.agent.daemonErr = ""
	for _, h := range a.remoteHostsSnapshot() {
		if !h.Disabled && a.serverClientFor(h.ID) == nil {
			a.retryRemoteHostAsync(h.ID)
		}
	}
	if a.server.client == nil || !a.server.connected {
		a.connectServerAsync()
		a.invalidateAllWindows()
		return
	}
	for id := range a.agent.attached {
		if ownerSID, _ := splitServerEntityID(id); ownerSID == localServerID {
			delete(a.agent.attached, id)
		}
	}
	a.refreshCodexStatusAsync()
	a.syncAgentAttachments()
	a.invalidateAllWindows()
}

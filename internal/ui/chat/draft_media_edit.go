package chat

import (
	"math"
	"path/filepath"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/citation"
)

func AgentReplaceInlineMediaImage(pv *PaneView, target agentproto.MediaInput, savedPath string) (prev agentproto.MediaInput, displayName string, ok bool) {
	if pv == nil || savedPath == "" || !strings.Contains(pv.Draft, "[") {
		return agentproto.MediaInput{}, "", false
	}
	wantKey, hasKey := AgentMediaDedupKey(target)
	wantSrc := AgentMediaItemSource(target)
	matches := citation.Collect(pv.Draft)
	for _, m := range matches {
		item, isMedia := AgentCitationToMedia(m.Citation)
		if !isMedia {
			continue
		}
		if itemKey, itemHasKey := AgentMediaDedupKey(item); hasKey && itemHasKey {
			if itemKey != wantKey {
				continue
			}
		} else if AgentMediaItemSource(item) != wantSrc {
			continue
		}
		prev = item
		displayName = strings.TrimSpace(prev.Name)
		if displayName == "" && prev.Path != "" {
			displayName = filepath.Base(prev.Path)
		}
		if displayName == "" {
			displayName = filepath.Base(savedPath)
		}
		edited := agentproto.MediaInput{
			Kind:     agentproto.MediaKindLocalImage,
			Path:     savedPath,
			Name:     displayName,
			MimeType: "image/png",
			Detail:   prev.Detail,
		}
		nextCit, citOK := AgentMediaToCitation(edited)
		if !citOK {
			return agentproto.MediaInput{}, "", false
		}
		preDraft := pv.Draft
		repl := citation.Serialize(nextCit)
		postDraft := preDraft[:m.Start] + repl + preDraft[m.End:]
		pv.Draft = postDraft
		origPre := preDraft
		if r := pv.TriggerUI.PendingTextReplace; r != nil && r.HasPre && preDraft == r.PostText {
			origPre = r.PreText
		}
		pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{
			Start:    0,
			End:      math.MaxInt,
			Text:     postDraft,
			HasPre:   true,
			PreText:  origPre,
			PostText: postDraft,
		}
		return prev, displayName, true
	}
	return agentproto.MediaInput{}, "", false
}

func (a *Controller) agentRemoveMedia(blockID string, idx int) {
	if a == nil || blockID == "" {
		return
	}
	pv := a.State.Panes[blockID]
	if pv == nil || idx < 0 || idx >= len(pv.Media) {
		return
	}
	removed := pv.Media[idx]
	pv.Media = append(pv.Media[:idx], pv.Media[idx+1:]...)
	if removed.Path != "" && len(pv.Attachments) > 0 {
		filtered := make([]string, 0, len(pv.Attachments))
		for _, p := range pv.Attachments {
			if p != removed.Path {
				filtered = append(filtered, p)
			}
		}
		pv.Attachments = filtered
	}
	if len(pv.Media) == 0 && len(pv.Attachments) == 0 {
		pv.Media = nil
		pv.Attachments = nil
	} else {
		// Sync any remaining local media paths into pv.attachments without restoring removed entries.
		seen := make(map[string]struct{}, len(pv.Attachments))
		for _, p := range pv.Attachments {
			seen[p] = struct{}{}
		}
		for _, m := range pv.Media {
			if m.Path != "" {
				if _, ok := seen[m.Path]; !ok {
					seen[m.Path] = struct{}{}
					pv.Attachments = append(pv.Attachments, m.Path)
				}
			}
		}
	}
	a.Host.InvalidateAllWindows()
}

func (a *Controller) agentRemoveMediaByKey(blockID, key string) {
	if a == nil || blockID == "" || key == "" {
		return
	}
	pv := a.State.Panes[blockID]
	if pv == nil {
		return
	}
	pv.Media, pv.Attachments = AgentNormalizeMediaAndAttachments(pv.Media, pv.Attachments)
	for i, m := range pv.Media {
		if mKey, ok := AgentMediaDedupKey(m); ok && mKey == key {
			a.agentRemoveMedia(blockID, i)
			return
		}
	}
}

//go:build !ios && !android

package acp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"kong/internal/agentsvc"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func normalizeACPPromptUsage(u *promptUsage) (inTok, cachedTok, outTok, reasonTok, totalTok int64) {
	if u == nil {
		return 0, 0, 0, 0, 0
	}
	return agentsvc.NormalizePromptUsage(agentsvc.RawPromptUsage{
		InputTokens:       u.InputTokens,
		OutputTokens:      u.OutputTokens,
		CachedReadTokens:  u.CachedReadTokens,
		CachedWriteTokens: u.CachedWriteTokens,
		ThoughtTokens:     u.ThoughtTokens,
		TotalTokens:       u.TotalTokens,
	})
}

func (s *Session) recordPromptUsage(nativeID, turnID string, u *promptUsage) {
	inTok, cachedTok, outTok, reasonTok, turnTotal := normalizeACPPromptUsage(u)
	if turnTotal <= 0 {
		return
	}
	s.mu.Lock()
	s.cumUsage.InputTokens += inTok
	s.cumUsage.CachedInputTokens += cachedTok
	s.cumUsage.OutputTokens += outTok
	s.cumUsage.ReasoningOutputTokens += reasonTok
	s.cumUsage.TotalTokens += turnTotal
	cum := s.cumUsage
	lastUsed := s.lastUsedTokens
	var ctxWin *int64
	if s.lastContextWindow > 0 {
		w := s.lastContextWindow
		ctxWin = &w
	}
	s.mu.Unlock()

	snap := &agentsvc.TokenUsageSnapshot{
		TotalTokens:           cum.TotalTokens,
		InputTokens:           cum.InputTokens,
		CachedInputTokens:     cum.CachedInputTokens,
		OutputTokens:          cum.OutputTokens,
		ReasoningOutputTokens: cum.ReasoningOutputTokens,
		ModelContextWindow:    ctxWin,
	}
	// Only copy turn-level breakdown into Last* when it reflects a single step (not a multi-step sum exceeding usage_update).
	tol := max(int64(128), lastUsed/20)
	if lastUsed <= 0 || turnTotal <= lastUsed+tol {
		snap.LastTurnTotalTokens = turnTotal
		snap.LastInputTokens = inTok
		snap.LastCachedInputTokens = cachedTok
		snap.LastOutputTokens = outTok
		snap.LastReasoningOutputTokens = reasonTok
	} else {
		snap.LastTurnTotalTokens = lastUsed
	}
	s.emitEvent(agentsvc.SessionEvent{
		Type:       "token_usage_updated",
		SessionID:  s.sessionID,
		ThreadID:   nativeID,
		TurnID:     turnID,
		TokenUsage: snap,
	})
	s.emitStep(agentsvc.StepEvent{
		TurnID:      turnID,
		Kind:        agentsvc.StepKindTokenUsage,
		TokensDelta: turnTotal,
		TotalTokens: cum.TotalTokens,
	})
}

func (s *Session) streamTextChunk(nativeID, turnID, itemKind, deltaType, delta string) {
	s.mu.Lock()
	preClose, _, started, curID := s.stream.BeginOrAppend(&s.itemSeq, s.sessionID, nativeID, turnID, itemKind, delta)
	s.mu.Unlock()

	agentsvc.EmitTextChunkEvents(s.emitEvent, agentsvc.TextChunkEventInput{
		SessionID: s.sessionID,
		NativeID:  nativeID,
		TurnID:    turnID,
		ItemKind:  itemKind,
		DeltaType: deltaType,
		Delta:     delta,
		CurID:     curID,
		PreClose:  preClose,
		Started:   started,
	})
}

func (s *Session) flushOpenStreamItem(nativeID, turnID string) {
	s.mu.Lock()
	ev, ok := s.closeOpenStreamLocked(nativeID, turnID)
	s.mu.Unlock()
	if ok {
		s.emitEvent(ev)
	}
}

func (s *Session) closeOpenStreamLocked(nativeID, turnID string) (agentsvc.SessionEvent, bool) {
	ev, _, ok := s.stream.Close(s.sessionID, nativeID, turnID, "completed")
	return ev, ok
}

func (s *Session) emitEvent(ev agentsvc.SessionEvent) {
	if s.onEvent != nil {
		s.onEvent(ev)
	}
}

func (s *Session) emitStep(step agentsvc.StepEvent) {
	if s.onStep != nil {
		s.onStep(step)
	}
}

type acpPromptCaps struct {
	Image           bool
	Audio           bool
	EmbeddedContext bool
}

const acpMaxInlineMediaBytes = 10 << 20

func detectACPMediaMimeType(path, explicit string) string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return strings.ToLower(trimmed)
	}
	switch strings.ToLower(filepath.Ext(path)) {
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
	case ".wav":
		return "audio/wav"
	case ".mp3":
		return "audio/mpeg"
	case ".m4a":
		return "audio/mp4"
	case ".aac":
		return "audio/aac"
	case ".ogg", ".oga":
		return "audio/ogg"
	case ".flac":
		return "audio/flac"
	case ".opus":
		return "audio/opus"
	case ".pdf":
		return "application/pdf"
	}
	if ext := filepath.Ext(path); ext != "" {
		if detected := mime.TypeByExtension(ext); detected != "" {
			if semi := strings.IndexByte(detected, ';'); semi >= 0 {
				detected = detected[:semi]
			}
			return strings.ToLower(strings.TrimSpace(detected))
		}
	}
	return ""
}

func acpFileURI(path string) string {
	cleaned := filepath.Clean(path)
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(cleaned)}).String()
}

func buildACPPromptBlocks(req agentsvc.ProviderTurnRequest, devInstr string, caps acpPromptCaps) []map[string]any {
	var sections []string
	if trimmed := strings.TrimSpace(devInstr); trimmed != "" {
		sections = append(sections, trimmed)
	}
	for _, extra := range req.AppendContext {
		if trimmed := strings.TrimSpace(extra); trimmed != "" && !slices.Contains(sections, trimmed) {
			sections = append(sections, trimmed)
		}
	}

	var (
		mediaBlocks      []map[string]any
		fallbackTextRefs []string
		seenPaths        = make(map[string]bool)
	)
	appendMediaItem := func(m agentsvc.MediaInput) {
		p := strings.TrimSpace(m.Path)
		if p == "" {
			if u := strings.TrimSpace(m.URL); u != "" {
				fallbackTextRefs = append(fallbackTextRefs, u)
			}
			return
		}
		p = filepath.Clean(p)
		if seenPaths[p] {
			return
		}
		seenPaths[p] = true
		name := strings.TrimSpace(m.Name)
		if name == "" {
			name = filepath.Base(p)
		}
		mimeType := detectACPMediaMimeType(p, m.MimeType)
		isImg := m.Kind == agentsvc.MediaKindLocalImage || strings.EqualFold(m.Kind, agentsvc.MediaKindImage) || strings.HasPrefix(mimeType, "image/")
		isAud := m.Kind == agentsvc.MediaKindLocalAudio || strings.EqualFold(m.Kind, agentsvc.MediaKindAudio) || strings.HasPrefix(mimeType, "audio/")

		if isImg && caps.Image {
			if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Size() > 0 && info.Size() <= acpMaxInlineMediaBytes {
				if raw, rErr := os.ReadFile(p); rErr == nil && len(raw) > 0 {
					if mimeType == "" {
						mimeType = "image/png"
					}
					mediaBlocks = append(mediaBlocks, map[string]any{
						"type":     "image",
						"mimeType": mimeType,
						"data":     base64.StdEncoding.EncodeToString(raw),
					})
					return
				}
			}
		}
		if isAud && caps.Audio {
			if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Size() > 0 && info.Size() <= acpMaxInlineMediaBytes {
				if raw, rErr := os.ReadFile(p); rErr == nil && len(raw) > 0 {
					if mimeType == "" {
						mimeType = "audio/wav"
					}
					mediaBlocks = append(mediaBlocks, map[string]any{
						"type":     "audio",
						"mimeType": mimeType,
						"data":     base64.StdEncoding.EncodeToString(raw),
					})
					return
				}
			}
		}

		link := map[string]any{
			"type": "resource_link",
			"name": name,
			"uri":  acpFileURI(p),
		}
		if mimeType != "" {
			link["mimeType"] = mimeType
		}
		mediaBlocks = append(mediaBlocks, link)
		switch {
		case isImg:
			fallbackTextRefs = append(fallbackTextRefs, fmt.Sprintf("[Image: %s]", p))
		case isAud:
			fallbackTextRefs = append(fallbackTextRefs, fmt.Sprintf("[Audio: %s]", p))
		}
	}

	for _, m := range req.Media {
		appendMediaItem(m)
	}
	for _, att := range req.Attachments {
		if p := strings.TrimSpace(att); p != "" {
			appendMediaItem(agentsvc.MediaInput{Path: p, Name: filepath.Base(p)})
		}
	}

	promptText := req.Prompt
	if len(fallbackTextRefs) > 0 {
		refBlock := strings.Join(fallbackTextRefs, "\n")
		if strings.TrimSpace(promptText) != "" {
			promptText = strings.TrimRight(promptText, "\n") + "\n\n" + refBlock
		} else {
			promptText = refBlock
		}
	}

	var buf bytes.Buffer
	if req.Handoff != nil {
		buf.WriteString(agentsvc.FormatHandoffContext(*req.Handoff))
		buf.WriteString("\n\n")
	}
	isSlash := strings.HasPrefix(strings.TrimLeft(promptText, " \t\r\n"), "/")
	if len(sections) > 0 && !isSlash {
		buf.WriteString("<kong_instructions>\n")
		buf.WriteString(strings.Join(sections, "\n\n"))
		buf.WriteString("\n</kong_instructions>\n\n<user_request>\n")
		buf.WriteString(promptText)
		buf.WriteString("\n</user_request>")
	} else {
		buf.WriteString(promptText)
	}
	blocks := []map[string]any{
		{
			"type": "text",
			"text": buf.String(),
		},
	}
	blocks = append(blocks, mediaBlocks...)
	for _, m := range req.Mentions {
		if p := strings.TrimSpace(m.Path); p != "" && !seenPaths[filepath.Clean(p)] {
			seenPaths[filepath.Clean(p)] = true
			blocks = append(blocks, map[string]any{
				"type": "resource_link",
				"name": strings.TrimSpace(m.Name),
				"uri":  "file://" + p,
			})
		}
	}
	return blocks
}

func parseACPToolRawInput(raw json.RawMessage) (command, cwd string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", ""
	}
	var obj struct {
		Command string `json:"command"`
		Cmd     string `json:"cmd"`
		Cwd     string `json:"cwd"`
	}
	if json.Unmarshal(trimmed, &obj) != nil {
		return "", ""
	}
	cmd := strings.TrimSpace(obj.Command)
	if cmd == "" {
		cmd = strings.TrimSpace(obj.Cmd)
	}
	return cmd, strings.TrimSpace(obj.Cwd)
}

func parseACPToolRawOutput(raw json.RawMessage) (output, stderr string, exitCode *int32) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", "", nil
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return s, "", nil
		}
	}
	if trimmed[0] == '{' {
		var obj struct {
			Output   string `json:"output"`
			Text     string `json:"text"`
			Stdout   string `json:"stdout"`
			Stderr   string `json:"stderr"`
			ExitCode *int32 `json:"exitCode"`
			ExitSnk  *int32 `json:"exit_code"`
		}
		if json.Unmarshal(trimmed, &obj) == nil {
			ec := obj.ExitCode
			if ec == nil {
				ec = obj.ExitSnk
			}
			out := obj.Output
			if out == "" {
				out = obj.Text
			}
			if out == "" {
				switch {
				case obj.Stdout != "" && obj.Stderr != "":
					out = obj.Stdout + "\n" + obj.Stderr
				case obj.Stdout != "":
					out = obj.Stdout
				case obj.Stderr != "":
					out = obj.Stderr
				}
			}
			if out == "" {
				out = string(trimmed)
			}
			return out, obj.Stderr, ec
		}
	}
	return string(trimmed), "", nil
}

func extractModelsFromSessionResult(res sessionResult) []agentsvc.ModelOption {
	var out []agentsvc.ModelOption
	if res.Models != nil && len(res.Models.AvailableModels) > 0 {
		for _, m := range res.Models.AvailableModels {
			if strings.TrimSpace(m.ModelID) == "" {
				continue
			}
			name := strings.TrimSpace(m.Name)
			if name == "" {
				name = m.ModelID
			}
			out = append(out, agentsvc.ModelOption{
				ID:          m.ModelID,
				Model:       m.ModelID,
				DisplayName: name,
				IsDefault:   m.ModelID == res.Models.CurrentModelID,
			})
		}
		return out
	}
	for _, opt := range res.ConfigOptions {
		cat := strings.ToLower(strings.TrimSpace(opt.Category))
		id := strings.ToLower(strings.TrimSpace(opt.ID))
		if cat != "model" && id != "model" && id != "model_id" {
			continue
		}
		for _, ch := range opt.choices() {
			name := strings.TrimSpace(ch.Name)
			if name == "" {
				name = ch.Value
			}
			out = append(out, agentsvc.ModelOption{
				ID:          ch.Value,
				Model:       ch.Value,
				DisplayName: name,
				IsDefault:   ch.Value == opt.CurrentValue,
			})
		}
	}
	return out
}

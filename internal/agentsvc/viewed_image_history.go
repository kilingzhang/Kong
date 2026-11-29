//go:build !ios && !android

package agentsvc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
)

// A single rollout record can contain a base64 image or a large unrelated
// tool result. Bound the buffer and skip oversized records through the newline.
const maxViewedImageRolloutLineBytes = 32 * 1024 * 1024

type viewedImageRolloutRecord struct {
	Type    string `json:"type"`
	Payload struct {
		Type   string `json:"type"`
		Name   string `json:"name"`
		CallID string `json:"call_id"`
		Output []struct {
			Type     string `json:"type"`
			ImageURL string `json:"image_url"`
		} `json:"output"`
	} `json:"payload"`
}

type pendingViewedImage struct {
	item     *agentproto.TurnItem
	callSeen bool
}

// Codex's ImageViewThreadItem contains only the original path. Its matching
// view_image result in the thread rollout may still contain the image bytes.
func (s *Service) restoreViewedImagesFromRollout(ctx context.Context, sessionID, rolloutPath string, turns []agentproto.HydrateTurn) bool {
	if strings.TrimSpace(rolloutPath) == "" {
		return false
	}
	var missing map[string]pendingViewedImage
	for _, turn := range turns {
		for i := range turn.Items {
			item := &turn.Items[i]
			if item.Kind != "image_view" || item.ID == "" || item.Query == "" || len(item.Media) > 0 {
				continue
			}
			if filepath.IsAbs(item.Query) {
				if st, err := os.Stat(item.Query); err == nil && st.Mode().IsRegular() {
					continue
				}
			}
			if missing == nil {
				missing = make(map[string]pendingViewedImage)
			}
			missing[item.ID] = pendingViewedImage{item: item}
		}
	}
	if len(missing) == 0 || ctx.Err() != nil {
		return false
	}

	f, err := os.Open(rolloutPath)
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	reader := bufio.NewReaderSize(io.LimitReader(f, st.Size()), rolloutScanChunkSize)
	initialMissing := len(missing)
	var line []byte
	oversized := false
	for len(missing) > 0 && ctx.Err() == nil {
		part, readErr := reader.ReadSlice('\n')
		if readErr == bufio.ErrBufferFull {
			oversized = oversized || len(line)+len(part) > maxViewedImageRolloutLineBytes
			if !oversized {
				line = append(line, part...)
			}
			continue
		}
		if readErr != nil && readErr != io.EOF {
			break
		}
		if !oversized && len(line)+len(part) <= maxViewedImageRolloutLineBytes {
			if len(line) > 0 {
				part = append(line, part...)
			}
			s.restoreViewedImageRecord(sessionID, part, missing)
		}
		if readErr == io.EOF {
			break
		}
		line, oversized = line[:0], false
	}
	return len(missing) < initialMissing
}

func (s *Service) restoreViewedImageRecord(sessionID string, line []byte, missing map[string]pendingViewedImage) {
	if !bytes.Contains(line, []byte(`"view_image"`)) &&
		!(bytes.Contains(line, []byte(`"function_call_output"`)) && bytes.Contains(line, []byte(`"input_image"`))) {
		return
	}
	var record viewedImageRolloutRecord
	if json.Unmarshal(line, &record) != nil || record.Type != "response_item" {
		return
	}
	payload := record.Payload
	pending, ok := missing[payload.CallID]
	if !ok {
		return
	}
	if payload.Type == "function_call" && payload.Name == "view_image" {
		pending.callSeen = true
		missing[payload.CallID] = pending
	}
	if payload.Type != "function_call_output" || !pending.callSeen {
		return
	}
	item := pending.item
	for _, content := range payload.Output {
		if content.Type != "input_image" || !strings.HasPrefix(content.ImageURL, "data:image/") {
			continue
		}
		if saved, ok := s.materializeInlineImage(sessionID, "viewed", item.ID, content.ImageURL); ok {
			item.Media = []agentproto.MediaInput{{Kind: agentproto.MediaKindLocalImage, Path: saved, Name: filepath.Base(item.Query)}}
			delete(missing, item.ID)
			return
		}
	}
}

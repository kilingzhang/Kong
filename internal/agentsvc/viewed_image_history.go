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
	"sync"
)

// A single rollout record can contain a base64 image or a large unrelated
// tool result. Bound the buffer and skip oversized records through the newline.
const maxViewedImageRolloutLineBytes = 32 * 1024 * 1024

type cachedRolloutViewedImages struct {
	size            int64
	modTimeUnixNano int64
	fullScanned     bool
	mediaByCallID   map[string]agentproto.MediaInput
}

var (
	rolloutViewedImagesMu sync.Mutex
	//archlint:allow ARCH-GLOBAL-MAP bounded <=128 rollout viewed-image file-mtime parse cache
	rolloutViewedImagesCache = make(map[string]cachedRolloutViewedImages)
)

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

	cleanPath := strings.TrimSpace(rolloutPath)
	st, err := os.Stat(cleanPath)
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	size := st.Size()
	mtime := st.ModTime().UnixNano()
	cacheKey := sessionID + "\x00" + cleanPath
	var restored bool
	rolloutViewedImagesMu.Lock()
	if hit, ok := rolloutViewedImagesCache[cacheKey]; ok && hit.size == size && hit.modTimeUnixNano == mtime {
		for callID, pending := range missing {
			if m, found := hit.mediaByCallID[callID]; found && m.Path != "" {
				if pst, pErr := os.Stat(m.Path); pErr == nil && pst.Mode().IsRegular() {
					pending.item.Media = []agentproto.MediaInput{m}
					delete(missing, callID)
					restored = true
				}
			}
		}
		if len(missing) == 0 || hit.fullScanned {
			rolloutViewedImagesMu.Unlock()
			return restored
		}
	}
	rolloutViewedImagesMu.Unlock()

	f, err := os.Open(cleanPath)
	if err != nil {
		return restored
	}
	defer f.Close()
	reader := bufio.NewReaderSize(io.LimitReader(f, size), rolloutScanChunkSize)
	initialMissing := len(missing)
	var newlyResolved map[string]agentproto.MediaInput
	reachedEOF := false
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
			if callID, media, ok := s.restoreViewedImageRecord(sessionID, part, missing); ok {
				if newlyResolved == nil {
					newlyResolved = make(map[string]agentproto.MediaInput)
				}
				newlyResolved[callID] = media
			}
		}
		if readErr == io.EOF {
			reachedEOF = true
			break
		}
		line, oversized = line[:0], false
	}
	if reachedEOF || len(newlyResolved) > 0 {
		rolloutViewedImagesMu.Lock()
		if len(rolloutViewedImagesCache) >= 128 {
			clear(rolloutViewedImagesCache)
		}
		entry := rolloutViewedImagesCache[cacheKey]
		if entry.size != size || entry.modTimeUnixNano != mtime {
			entry = cachedRolloutViewedImages{
				size:            size,
				modTimeUnixNano: mtime,
			}
		}
		if reachedEOF {
			entry.fullScanned = true
		}
		if len(newlyResolved) > 0 {
			if entry.mediaByCallID == nil {
				entry.mediaByCallID = make(map[string]agentproto.MediaInput, len(newlyResolved))
			}
			for callID, m := range newlyResolved {
				entry.mediaByCallID[callID] = m
			}
		}
		rolloutViewedImagesCache[cacheKey] = entry
		rolloutViewedImagesMu.Unlock()
	}
	return restored || len(missing) < initialMissing
}

func (s *Service) restoreViewedImageRecord(sessionID string, line []byte, missing map[string]pendingViewedImage) (string, agentproto.MediaInput, bool) {
	if !bytes.Contains(line, []byte(`"view_image"`)) &&
		!(bytes.Contains(line, []byte(`"function_call_output"`)) && bytes.Contains(line, []byte(`"input_image"`))) {
		return "", agentproto.MediaInput{}, false
	}
	var record viewedImageRolloutRecord
	if json.Unmarshal(line, &record) != nil || record.Type != "response_item" {
		return "", agentproto.MediaInput{}, false
	}
	payload := record.Payload
	pending, ok := missing[payload.CallID]
	if !ok {
		return "", agentproto.MediaInput{}, false
	}
	if payload.Type == "function_call" && payload.Name == "view_image" {
		pending.callSeen = true
		missing[payload.CallID] = pending
	}
	if payload.Type != "function_call_output" || !pending.callSeen {
		return "", agentproto.MediaInput{}, false
	}
	item := pending.item
	for _, content := range payload.Output {
		if content.Type != "input_image" || !strings.HasPrefix(content.ImageURL, "data:image/") {
			continue
		}
		if saved, ok := s.materializeInlineImage(sessionID, "viewed", item.ID, content.ImageURL); ok {
			media := agentproto.MediaInput{Kind: agentproto.MediaKindLocalImage, Path: saved, Name: filepath.Base(item.Query)}
			item.Media = []agentproto.MediaInput{media}
			delete(missing, item.ID)
			return item.ID, media, true
		}
	}
	return "", agentproto.MediaInput{}, false
}

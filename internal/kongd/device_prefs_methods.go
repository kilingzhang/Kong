//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const maxDevicePreferencesBytes = 256 * 1024

func (s *Server) devicePrefsFilePath() string {
	return filepath.Join(s.cfg.ServerDir(), "device_preferences.json")
}

func (s *Server) loadDevicePrefsLocked() DevicePreferencesDocument {
	if s.devicePrefsLoaded {
		return s.devicePrefs
	}
	s.devicePrefsLoaded = true
	data, err := os.ReadFile(s.devicePrefsFilePath())
	if err != nil {
		return s.devicePrefs
	}
	var doc DevicePreferencesDocument
	if json.Unmarshal(data, &doc) == nil {
		s.devicePrefs = doc
	}
	return s.devicePrefs
}

func canonicalCompactJSON(raw json.RawMessage) ([]byte, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, os.ErrInvalid
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, trimmed); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (s *Server) registerDevicePrefsMethods() {
	s.RegisterMethod("device.preferences.get", "Read this device's mirrored application preferences document.", false, func(_ context.Context, p Principal, _ json.RawMessage) (any, *APIError) {
		if !canManageDevice(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Reading device preferences requires a local owner or paired device.")
		}
		s.devicePrefsMu.Lock()
		doc := s.loadDevicePrefsLocked()
		s.devicePrefsMu.Unlock()
		return doc, nil
	})

	s.RegisterMethod("device.preferences.set", "Update this device's mirrored application preferences and notify connected clients.", true, func(_ context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canManageDevice(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Updating device preferences requires a local owner or paired device.")
		}
		var in DevicePreferencesSetInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		if len(in.Preferences) > maxDevicePreferencesBytes {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "preferences payload exceeds 256 KiB limit")
		}
		compact, err := canonicalCompactJSON(in.Preferences)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "preferences must be a valid JSON object")
		}

		s.devicePrefsMu.Lock()
		cur := s.loadDevicePrefsLocked()
		curCompact, _ := canonicalCompactJSON(cur.Preferences)
		if len(curCompact) > 0 && bytes.Equal(curCompact, compact) && cur.MergeShared == in.MergeShared {
			s.devicePrefsMu.Unlock()
			return cur, nil
		}
		sourceClientID := strings.TrimSpace(in.SourceClientID)
		if sourceClientID == "" {
			switch {
			case strings.TrimSpace(p.PairedClientID) != "":
				sourceClientID = strings.TrimSpace(p.PairedClientID)
			case strings.TrimSpace(p.TailnetNode) != "":
				sourceClientID = "tailnet:" + strings.TrimSpace(p.TailnetNode)
			case p.Kind != "peer" && p.Kind != "internal":
				sourceClientID = "remote"
			}
		}
		next := DevicePreferencesDocument{
			Preferences:     json.RawMessage(compact),
			MergeShared:     in.MergeShared,
			UpdatedAtUnixMs: time.Now().UnixMilli(),
			Revision:        cur.Revision + 1,
			SourceClientID:  sourceClientID,
		}
		encoded, err := json.MarshalIndent(next, "", "  ")
		if err != nil {
			s.devicePrefsMu.Unlock()
			return nil, NewAPIError(ErrCodeInternal, 500, err.Error())
		}
		if err := writeFileAtomic(s.devicePrefsFilePath(), encoded, 0o600); err != nil {
			s.devicePrefsMu.Unlock()
			return nil, NewAPIError(ErrCodeInternal, 500, err.Error())
		}
		s.devicePrefs = next
		s.devicePrefsMu.Unlock()

		s.mu.Lock()
		s.broadcastAllLocked("device_preferences_changed", next)
		s.mu.Unlock()
		return next, nil
	})
}

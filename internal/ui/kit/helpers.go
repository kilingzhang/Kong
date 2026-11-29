package kit

import (
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/locales"
)

func RemotePresenceShortStatusLabel(tx locales.Messages, state kongproto.NodePresenceState) string {
	switch state {
	case kongproto.NodePresenceStopped:
		return tx.RemoteStatusStopped()
	case kongproto.NodePresenceSleeping:
		return tx.RemoteStatusSleeping()
	case kongproto.NodePresenceRestarting:
		return tx.RemoteStatusRestarting()
	default:
		return tx.RemoteStatusOffline()
	}
}

const (
	LocalServerID           = "local"
	ServerErrScopeServer    = "server"
	ServerErrScopeTailscale = "tailscale"
	ServerErrScopeClient    = "client"
)

func TransportBadgeText(tx locales.Messages, kind string) string {
	switch kind {
	case "lan":
		return tx.RemoteTransportLAN()
	case "p2p":
		return tx.RemoteTransportP2P()
	case "relay":
		return tx.RemoteTransportRelay()
	case "tailscale":
		return "Tailscale"
	case "ssh":
		return "SSH"
	case "https":
		return "HTTPS"
	case "local":
		return tx.HostLocalLabel()
	default:
		return "TCP"
	}
}

func FormatUptime(start time.Time) string {
	return FormatUptimeAt(start, time.Now())
}

func FormatUptimeAt(start, now time.Time) string {
	if start.IsZero() {
		return "0s"
	}
	elapsed := now.Sub(start)
	if elapsed < 0 {
		elapsed = 0
	}
	days := int(elapsed.Hours()) / 24
	hours := int(elapsed.Hours()) % 24
	minutes := int(elapsed.Minutes()) % 60
	if days > 0 {
		return fmt.Sprintf("%dd%dh", days, hours)
	}
	if hours > 0 {
		return fmt.Sprintf("%dh%dm", hours, minutes)
	}
	if minutes > 0 {
		return fmt.Sprintf("%dm", minutes)
	}
	return fmt.Sprintf("%ds", int(elapsed.Seconds()))
}

func NormalizeServerID(id string) string {
	s := strings.TrimSpace(id)
	if s == "" || strings.EqualFold(s, LocalServerID) {
		return LocalServerID
	}
	return s
}

func FirstNonEmptyString(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func DisplayHostLabel(label string) string {
	label = strings.TrimSpace(label)
	const prefix = "kong-"
	if len(label) > len(prefix) && strings.EqualFold(label[:len(prefix)], prefix) {
		if trimmed := strings.TrimSpace(label[len(prefix):]); trimmed != "" {
			return trimmed
		}
	}
	return label
}

func AbsF(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

// QualifyServerEntityID namespaces remote project/session/terminal IDs as
// `@<serverID>/<rawID>` while keeping `"local"` IDs unprefixed.
func QualifyServerEntityID(serverID, rawID string) string {
	sid := NormalizeServerID(serverID)
	rid := strings.TrimSpace(rawID)
	if rid == "" || sid == LocalServerID {
		return rid
	}
	prefix := "@" + sid + "/"
	if strings.HasPrefix(rid, prefix) {
		return rid
	}
	if existingSID, inner := SplitServerEntityID(rid); existingSID != LocalServerID && inner != "" {
		return "@" + sid + "/" + inner
	}
	return prefix + rid
}

// SplitServerEntityID splits `@<serverID>/<rawID>` into `(serverID, rawID)`.
func SplitServerEntityID(qualified string) (serverID, rawID string) {
	s := strings.TrimSpace(qualified)
	if !strings.HasPrefix(s, "@") {
		return LocalServerID, s
	}
	slash := strings.IndexByte(s, '/')
	if slash <= 1 || slash >= len(s)-1 {
		return LocalServerID, s
	}
	return NormalizeServerID(s[1:slash]), s[slash+1:]
}

// DecodeDataURI parses a base64 `data:` URI for supported image or audio MIME types.
func DecodeDataURI(raw string) (mimeType string, ext string, isImage bool, isAudio bool, data []byte, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < 5 || !strings.EqualFold(trimmed[:5], "data:") {
		return "", "", false, false, nil, false
	}
	header, payload, found := strings.Cut(trimmed[5:], ",")
	if !found {
		return "", "", false, false, nil, false
	}
	parts := strings.Split(header, ";")
	mimeType = strings.ToLower(strings.TrimSpace(parts[0]))
	hasBase64 := false
	for _, p := range parts[1:] {
		if strings.EqualFold(strings.TrimSpace(p), "base64") {
			hasBase64 = true
			break
		}
	}
	if !hasBase64 || mimeType == "" || strings.TrimSpace(payload) == "" {
		return "", "", false, false, nil, false
	}
	switch mimeType {
	case "image/png":
		ext, isImage = ".png", true
	case "image/jpeg", "image/jpg":
		ext, isImage = ".jpg", true
	case "image/webp":
		ext, isImage = ".webp", true
	case "image/gif":
		ext, isImage = ".gif", true
	case "image/bmp", "image/x-bmp":
		ext, isImage = ".bmp", true
	case "image/tiff":
		ext, isImage = ".tif", true
	case "audio/wav", "audio/x-wav", "audio/wave", "audio/vnd.wave":
		ext, isAudio = ".wav", true
	case "audio/mpeg", "audio/mp3":
		ext, isAudio = ".mp3", true
	case "audio/mp4", "audio/m4a", "audio/x-m4a":
		ext, isAudio = ".m4a", true
	case "audio/aac", "audio/x-aac":
		ext, isAudio = ".aac", true
	case "audio/ogg", "audio/vorbis":
		ext, isAudio = ".ogg", true
	case "audio/flac", "audio/x-flac":
		ext, isAudio = ".flac", true
	default:
		return mimeType, "", false, false, nil, false
	}

	cleaned := strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, payload)
	decoded, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(cleaned)
		if err != nil {
			return "", "", false, false, nil, false
		}
	}
	if len(decoded) == 0 {
		return "", "", false, false, nil, false
	}
	return mimeType, ext, isImage, isAudio, decoded, true
}

// SanitizeOwnerKey normalizes a block or session owner identifier into a safe
// single path segment for local media/recording files.
func SanitizeOwnerKey(ownerKey string) string {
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

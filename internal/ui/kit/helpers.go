package kit

import (
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/pathfmt"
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
	LocalServerID           = pathfmt.LocalServerID
	ServerErrScopeServer    = kongproto.ServerErrScopeServer
	ServerErrScopeTailscale = kongproto.ServerErrScopeTailscale
	ServerErrScopeClient    = kongproto.ServerErrScopeClient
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

// TransportPathBadge returns the user-facing path label and whether the active
// path currently traverses a relay or DERP server.
func TransportPathBadge(tx locales.Messages, transport, irohPathKind, tsRelay, tsDirectAddr string, connected bool) (label string, isRelay bool) {
	return TransportPathBadgeWithSubnet(tx, transport, irohPathKind, tsRelay, tsDirectAddr, connected, false)
}

// TransportPathBadgeWithSubnet additionally marks tailnet connections that
// reach a private address through a subnet router.
func TransportPathBadgeWithSubnet(tx locales.Messages, transport, irohPathKind, tsRelay, tsDirectAddr string, connected, subnetRouted bool) (label string, isRelay bool) {
	tr := strings.ToLower(strings.TrimSpace(transport))
	pk := strings.ToLower(strings.TrimSpace(irohPathKind))
	relay := strings.TrimSpace(tsRelay)
	direct := strings.TrimSpace(tsDirectAddr)
	switch tr {
	case "lan":
		return tx.RemoteTransportLANDirect(), false
	case "p2p":
		if connected && pk == "relay" {
			return tx.RemoteTransportP2PRelay(), true
		}
		return tx.RemoteTransportP2PDirect(), false
	case "tailscale":
		if subnetRouted {
			if connected && direct == "" && relay != "" {
				return tx.RemoteTransportTailscaleSubnetDERPFmt(relay), true
			}
			return tx.RemoteTransportTailscaleSubnet(), false
		}
		if connected && direct == "" && relay != "" {
			return tx.RemoteTransportTailscaleDERPFmt(relay), true
		}
		if connected && direct != "" {
			return tx.RemoteTransportTailscaleDirect(), false
		}
		return "Tailscale", false
	case "relay":
		return tx.RemoteTransportRelay(), true
	case "ssh":
		return "SSH", false
	default:
		return TransportBadgeText(tx, transport), false
	}
}

// FormatBytesIEC formats a cumulative byte count using compact units.
func FormatBytesIEC(b uint64) string {
	const (
		kb = 1024.0
		mb = 1024.0 * 1024.0
		gb = 1024.0 * 1024.0 * 1024.0
	)
	v := float64(b)
	switch {
	case b < 1024:
		return fmt.Sprintf("%d B", b)
	case v < mb:
		return fmt.Sprintf("%.1f KB", v/kb)
	case v < gb:
		return fmt.Sprintf("%.2f MB", v/mb)
	default:
		return fmt.Sprintf("%.2f GB", v/gb)
	}
}

// FormatBytesRate formats a transfer speed in bytes per second.
func FormatBytesRate(bytesPerSec float64) string {
	if bytesPerSec <= 0 {
		return "0 B/s"
	}
	const (
		kb = 1024.0
		mb = 1024.0 * 1024.0
		gb = 1024.0 * 1024.0 * 1024.0
	)
	switch {
	case bytesPerSec < kb:
		return fmt.Sprintf("%.0f B/s", bytesPerSec)
	case bytesPerSec < mb:
		return fmt.Sprintf("%.1f KB/s", bytesPerSec/kb)
	case bytesPerSec < gb:
		return fmt.Sprintf("%.2f MB/s", bytesPerSec/mb)
	default:
		return fmt.Sprintf("%.2f GB/s", bytesPerSec/gb)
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
	return pathfmt.NormalizeServerID(id)
}

func FirstNonEmptyString(values ...string) string {
	return pathfmt.FirstNonEmptyString(values...)
}

func DisplayHostLabel(label string) string {
	return pathfmt.DisplayDeviceLabel(label)
}

func FirstDisplayHostLabel(values ...string) string {
	return pathfmt.FirstDisplayHostLabel(values...)
}

// FirstDisplayHostLabelOr returns the first real display name from values,
// falling back to fallback only when none of values yields a usable name.
// Keeping fallback outside FirstDisplayHostLabel ensures localized placeholders
// never override a valid device hostname such as "dev-remote".
func FirstDisplayHostLabelOr(fallback string, values ...string) string {
	if label := pathfmt.FirstDisplayHostLabel(values...); label != "" {
		return label
	}
	return strings.TrimSpace(fallback)
}

// HostRecordDisplayLabel returns the user-facing name for a remote host.
func HostRecordDisplayLabel(rec kongproto.HostRecord) string {
	values := []string{rec.Label}
	if rec.Card != nil {
		values = append(values, rec.Card.Label, rec.Card.Capabilities.Hostname)
	}
	return FirstDisplayHostLabel(values...)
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
	return pathfmt.QualifyServerEntityID(serverID, rawID)
}

// SplitServerEntityID splits `@<serverID>/<rawID>` into `(serverID, rawID)`.
func SplitServerEntityID(qualified string) (serverID, rawID string) {
	return pathfmt.SplitServerEntityID(qualified)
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

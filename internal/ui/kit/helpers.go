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

// TransportBadgeText names the path a connection runs on: a device link's
// path ("lan", "direct", "tailnet", "relay"), "ssh", or "local". An unknown
// or empty kind has no name.
func TransportBadgeText(tx locales.Messages, kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "lan":
		return tx.RemoteTransportLANDirect()
	case "direct":
		return tx.RemoteTransportInternetDirect()
	case "tailnet":
		return "Tailscale"
	case "relay":
		return tx.RemoteTransportRelay()
	case "ssh":
		return "SSH"
	default:
		return ""
	}
}

// LinkSummaryText is what a device card says about an up link: its path,
// its delay, and its loss once it loses packets, such as "Tailscale · 45 ms"
// or "Relay · 180 ms · Loss 1.3%". What is not known is left out.
func LinkSummaryText(tx locales.Messages, path string, rttMs, lossPermille int64) string {
	parts := make([]string, 0, 2)
	if name := TransportBadgeText(tx, path); name != "" {
		parts = append(parts, name)
	}
	if q := LinkQualityText(tx, rttMs, lossPermille); q != "" {
		parts = append(parts, q)
	}
	return strings.Join(parts, " · ")
}

// LinkQualityText is an up link's delay, and its loss once it loses
// packets: "45 ms" or "45 ms · Loss 1.3%".
func LinkQualityText(tx locales.Messages, rttMs, lossPermille int64) string {
	parts := make([]string, 0, 2)
	if rttMs > 0 {
		parts = append(parts, kongproto.DelayText(rttMs))
	}
	if lossPermille > 0 {
		parts = append(parts, tx.ConnMonitorLossFmt(fmt.Sprintf("%.1f", float64(lossPermille)/10)))
	}
	return strings.Join(parts, " · ")
}

// LinkStateText names the link states a device card shows instead of the
// path: the device restarting, or running a Kong too old or too new to talk
// to. It is empty for the others.
func LinkStateText(tx locales.Messages, state string) string {
	switch state {
	case "restarting":
		return tx.RemoteStatusRestarting()
	case "update_required":
		return tx.RemoteStatusNeedsUpdate()
	default:
		return ""
	}
}

// IsLinkPath reports whether kind is a path of a device link, as opposed to
// an SSH or local connection.
func IsLinkPath(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "lan", "direct", "tailnet", "relay":
		return true
	default:
		return false
	}
}

// IsRelayPath reports whether a link path runs through a relay server.
func IsRelayPath(kind string) bool {
	return strings.EqualFold(strings.TrimSpace(kind), "relay")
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

// DataURIExt is the file extension of what a data URI holds, "" when unknown.
func DataURIExt(uri string) string {
	header, _, _ := strings.Cut(strings.TrimSpace(uri), ",")
	if len(header) < 5 || !strings.EqualFold(header[:5], "data:") {
		return ""
	}
	mimeType, _, _ := strings.Cut(header[5:], ";")
	ext, _, _ := dataURIKind(strings.ToLower(strings.TrimSpace(mimeType)))
	return ext
}

func dataURIKind(mimeType string) (ext string, isImage, isAudio bool) {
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
	}
	return ext, isImage, isAudio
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
	if ext, isImage, isAudio = dataURIKind(mimeType); ext == "" {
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

package kit

import (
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

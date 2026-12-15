package kongrpc

// DefaultAPNSRelayURL is Kong's stateless Cloudflare Worker APNs Live Activity
// relay endpoint. It may be overridden at build time via:
//
//	-ldflags "-X kong/internal/kongd.DefaultAPNSRelayURL=https://<custom-relay>/v1/apns/live-activity"
//
// or at runtime via KONG_APNS_RELAY_URL / ServerSettings.APNSRelayURL.
var DefaultAPNSRelayURL = "https://kong-apns-relay.kylecianchi.workers.dev/v1/apns/live-activity"

// LiveActivityRegisterInput registers an iOS device's push tokens, for Live
// Activities and bot alerts, with kongd over Kong's existing authenticated
// LAN/Iroh P2P mesh.
type LiveActivityRegisterInput struct {
	DeviceID         string `json:"device_id"`
	ActivityID       string `json:"activity_id,omitempty"`
	PushToken        string `json:"push_token,omitempty"`
	PushToStartToken string `json:"push_to_start_token,omitempty"`
	// AlertToken is the app's own push token, for the alerts of bots.
	AlertToken string `json:"alert_token,omitempty"`
	// AlertsOff forgets that token: the user wants no alerts on this device.
	AlertsOff   bool   `json:"alerts_off,omitempty"`
	Environment string `json:"environment,omitempty"` // "production" or "sandbox"
	Locale      string `json:"locale,omitempty"`      // "en" or "zh-Hans"
	RelayURL    string `json:"relay_url,omitempty"`
	RelayToken  string `json:"relay_token,omitempty"`
	ServerID    string `json:"server_id,omitempty"`  // Client's qualified server ID for deep links
	HostLabel   string `json:"host_label,omitempty"` // Human-readable host name for multi-host headers
	MultiHost   bool   `json:"multi_host,omitempty"` // True when mobile connects to >1 host (suppresses destructive APNs end)
}

// LiveActivityUnregisterInput removes an ended activity token (or entire device)
// from kongd's APNs push registry.
type LiveActivityUnregisterInput struct {
	DeviceID        string `json:"device_id"`
	ActivityID      string `json:"activity_id,omitempty"`
	ClearStartToken bool   `json:"clear_start_token,omitempty"`
}

// LiveActivityStatusOutput summarizes registered mobile Live Activity devices
// and APNs relay dispatch diagnostics on kongd.
type LiveActivityStatusOutput struct {
	RegisteredDevices    int    `json:"registered_devices"`
	ActiveActivityTokens int    `json:"active_activity_tokens"`
	StartTokens          int    `json:"start_tokens"`
	RelayURL             string `json:"relay_url,omitempty"`
	RelayConfigured      bool   `json:"relay_configured"`
	LastPushAtUnix       int64  `json:"last_push_at_unix,omitempty"`
	LastPushError        string `json:"last_push_error,omitempty"`
}

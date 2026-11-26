package devicesvc

import (
	"fmt"
	"sort"
)

type Platform string

const (
	PlatformIOS     Platform = "ios"
	PlatformAndroid Platform = "android"
)

const (
	LocalHostID    = "local"
	LocalHostLabel = "This machine"
	HubRoutePrefix = "/api/device-hub"
)

type HostKind string

const (
	HostKindLocal HostKind = "local"
	HostKindSSH   HostKind = "ssh"
)

type HostStatus string

const (
	HostStatusDisabled   HostStatus = "disabled"
	HostStatusIdle       HostStatus = "idle"
	HostStatusInstalling HostStatus = "installing"
	HostStatusStarting   HostStatus = "starting"
	HostStatusReady      HostStatus = "ready"
	HostStatusFailed     HostStatus = "failed"
)

type SSHHostConfig struct {
	Kind         string `json:"kind,omitempty"`
	ID           string `json:"id"`
	Label        string `json:"label"`
	Target       string `json:"target"`
	IdentityFile string `json:"identityFile,omitempty"`
	Port         int    `json:"port,omitempty"`
}

type DeviceSummary struct {
	HostID   string   `json:"hostId"`
	ID       string   `json:"id"`
	Platform Platform `json:"platform"`
	Name     string   `json:"name"`
	Version  string   `json:"version"`
	Booted   bool     `json:"booted"`
	Physical bool     `json:"physical"`
}

type PlatformAvailability struct {
	Platform  Platform `json:"platform"`
	Available bool     `json:"available"`
	Reason    string   `json:"reason,omitempty"`
}

type ToolVersion struct {
	RequiredVersion   string   `json:"requiredVersion"`
	InstalledVersions []string `json:"installedVersions"`
	RunningVersion    string   `json:"runningVersion,omitempty"`
}

type ToolVersions struct {
	Hub   ToolVersion `json:"hub"`
	Agent ToolVersion `json:"agent"`
}

type HostSummary struct {
	ID                   string                 `json:"id"`
	Label                string                 `json:"label"`
	Kind                 HostKind               `json:"kind"`
	Platforms            []PlatformAvailability `json:"platforms"`
	Tools                *ToolVersions          `json:"tools,omitempty"`
	ToolInspectionError  string                 `json:"toolInspectionError,omitempty"`
	HubInstalled         bool                   `json:"hubInstalled"`
	AgentDeviceInstalled bool                   `json:"agentDeviceInstalled"`
}

type HostStatusEntry struct {
	Status                     HostStatus `json:"status"`
	Detail                     string     `json:"detail,omitempty"`
	AndroidDiscoveryIncomplete bool       `json:"androidDiscoveryIncomplete,omitempty"`
	IncompletePlatforms        []Platform `json:"incompletePlatforms,omitempty"`
}

type DeviceSession struct {
	ThreadID      string   `json:"threadId"`
	HostID        string   `json:"hostId"`
	DeviceID      string   `json:"deviceId"`
	Platform      Platform `json:"platform"`
	OpenedAt      string   `json:"openedAt"`
	OpenedByAgent bool     `json:"openedByAgent,omitempty"`
}

type BootingDevice struct {
	DeviceSummary
	ThreadID string `json:"threadId"`
}

type ServiceState struct {
	SupportsHostRetry      bool                       `json:"supportsHostRetry"`
	SupportsToolUpdate     bool                       `json:"supportsToolUpdate"`
	SupportsToolInspection bool                       `json:"supportsToolInspection"`
	Hosts                  []HostSummary              `json:"hosts"`
	SSHHosts               []SSHHostConfig            `json:"sshHosts,omitempty"`
	HostStatus             HostStatus                 `json:"hostStatus"`
	HostStatusDetail       string                     `json:"hostStatusDetail,omitempty"`
	HostStatuses           map[string]HostStatusEntry `json:"hostStatuses"`
	Devices                []DeviceSummary            `json:"devices"`
	Sessions               []DeviceSession            `json:"sessions"`
	BootingDevices         []BootingDevice            `json:"bootingDevices,omitempty"`
	OnboardingCompleted    bool                       `json:"onboardingCompleted"`
	AgentAccessEnabled     bool                       `json:"agentAccessEnabled"`
	HubBasePath            string                     `json:"hubBasePath"`
	Revision               int64                      `json:"revision"`
}

type ConfigureInput struct {
	Enabled             *bool `json:"enabled,omitempty"`
	AgentAccessEnabled  *bool `json:"agentAccessEnabled,omitempty"`
	OnboardingCompleted *bool `json:"onboardingCompleted,omitempty"`
}

type ListInput struct {
	UpdateTool  string `json:"updateTool,omitempty"` // "hub" | "agent"
	InspectOnly bool   `json:"inspectOnly,omitempty"`
	RetryHostID string `json:"retryHostId,omitempty"`
}

type OpenInput struct {
	ThreadID      string   `json:"threadId"`
	HostID        string   `json:"hostId,omitempty"`
	DeviceID      string   `json:"deviceId"`
	Platform      Platform `json:"platform"`
	Boot          *bool    `json:"boot,omitempty"`
	OpenedByAgent bool     `json:"openedByAgent,omitempty"`
}

type CloseInput struct {
	HostID   string `json:"hostId,omitempty"`
	ThreadID string `json:"threadId"`
	DeviceID string `json:"deviceId,omitempty"`
	Shutdown bool   `json:"shutdown,omitempty"`
}

type ShutdownInput struct {
	HostID   string   `json:"hostId,omitempty"`
	DeviceID string   `json:"deviceId"`
	Platform Platform `json:"platform"`
}

type DetailInput struct {
	HostID   string `json:"hostId,omitempty"`
	DeviceID string `json:"deviceId"`
}

type LocationValue struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

type DeviceSettings struct {
	Appearance         string         `json:"appearance,omitempty"` // "light" | "dark"
	TextSize           string         `json:"textSize,omitempty"`   // "small" | "default" | "large" | "extra-large"
	ReduceMotion       *bool          `json:"reduceMotion,omitempty"`
	IncreaseContrast   *bool          `json:"increaseContrast,omitempty"`
	ReduceTransparency *bool          `json:"reduceTransparency,omitempty"`
	ShowBorders        *bool          `json:"showBorders,omitempty"`
	VoiceOver          *bool          `json:"voiceOver,omitempty"`
	LiquidGlass        string         `json:"liquidGlass,omitempty"` // "clear" | "tinted"
	ColorFilter        string         `json:"colorFilter,omitempty"` // "none" | "grayscale" | "red-green" | "green-red" | "blue-yellow"
	NetworkEnabled     *bool          `json:"networkEnabled,omitempty"`
	Location           *LocationValue `json:"location,omitempty"`
}

type ForegroundApp struct {
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	Version string `json:"version,omitempty"`
}

type DeviceDetail struct {
	HostID        string         `json:"hostId"`
	DeviceID      string         `json:"deviceId"`
	Settings      DeviceSettings `json:"settings"`
	ForegroundApp *ForegroundApp `json:"foregroundApp"`
	ReadAt        string         `json:"readAt"`
}

type ActionInput struct {
	HostID     string  `json:"hostId,omitempty"`
	DeviceID   string  `json:"deviceId"`
	Type       string  `json:"type"`
	Value      string  `json:"value,omitempty"`
	BoolValue  *bool   `json:"boolValue,omitempty"`
	Setting    string  `json:"setting,omitempty"`
	Latitude   float64 `json:"latitude,omitempty"`
	Longitude  float64 `json:"longitude,omitempty"`
	AppID      string  `json:"appId,omitempty"`
	Permission string  `json:"permission,omitempty"`
	Decision   string  `json:"decision,omitempty"`
	URL        string  `json:"url,omitempty"`
	Payload    any     `json:"payload,omitempty"`
}

type ScreenshotInput struct {
	HostID   string `json:"hostId,omitempty"`
	DeviceID string `json:"deviceId"`
}

type ScreenshotOutput struct {
	Device   DeviceSummary `json:"device"`
	MimeType string        `json:"mimeType"`
	Data     string        `json:"data"` // base64 PNG
	Width    int           `json:"width"`
	Height   int           `json:"height"`
}

type AgentDeviceCLIInfo struct {
	Command    string   `json:"command"`
	TargetArgs []string `json:"targetArgs"`
	Session    string   `json:"session"`
}

type AgentOpenResult struct {
	Device      DeviceSummary      `json:"device"`
	AgentDevice AgentDeviceCLIInfo `json:"agentDevice"`
	QuickStart  string             `json:"quickStart"`
}

type HubTicketOutput struct {
	Ticket      string `json:"ticket"`
	ExpiresAtMs int64  `json:"expiresAtMs"`
	HubBasePath string `json:"hubBasePath"`
}

type SaveSSHHostsInput struct {
	Hosts []SSHHostConfig `json:"hosts"`
}

// ToolInstallMessage matches t3code's deviceToolInstallMessage formatting.
func ToolInstallMessage(name string, tool *ToolVersion) string {
	if tool == nil {
		return fmt.Sprintf("Installing %s…", name)
	}
	previous := tool.RunningVersion
	if previous == "" && len(tool.InstalledVersions) > 0 {
		sorted := append([]string(nil), tool.InstalledVersions...)
		sort.Strings(sorted)
		previous = sorted[len(sorted)-1]
	}
	hasRequired := false
	for _, v := range tool.InstalledVersions {
		if v == tool.RequiredVersion {
			hasRequired = true
			break
		}
	}
	if previous != "" && !hasRequired {
		return fmt.Sprintf("Updating %s from %s to %s…", name, previous, tool.RequiredVersion)
	}
	return fmt.Sprintf("Installing %s %s…", name, tool.RequiredVersion)
}

package kongd

import "kong/internal/agentsvc"

// ExtensionStatusInfo combines persisted record, manifest metadata, and live process status for UI/CLI.
type ExtensionStatusInfo struct {
	Record         ExtensionRecord         `json:"record"`
	Manifest       *ExtensionManifest      `json:"manifest,omitempty"`
	ServiceRunning bool                    `json:"service_running,omitempty"`
	ActiveWatchers int                     `json:"active_watchers,omitempty"`
	RuntimeVersion string                  `json:"runtime_version,omitempty"`
	UpdateState    string                  `json:"update_state,omitempty"`
	UpdateError    string                  `json:"update_error,omitempty"`
	NodeAvailable  bool                    `json:"node_available,omitempty"`
	NodeVersion    string                  `json:"node_version,omitempty"`
	SettingsSchema []ExtensionSettingField `json:"settings_schema,omitempty"`
}

// --- Plugin / Extension Control RPC Models ---

type PluginCatalogOutput struct {
	Extensions []ExtensionStatusInfo  `json:"extensions"`
	Catalog    []OfficialCatalogEntry `json:"catalog"`
	Plugins    []PluginInfo           `json:"plugins,omitempty"`
}

type artideckRelease struct {
	Version    string
	TarballURL string
	HookURL    string
	HookSHA256 string
}

type artideckRuntimeRelease struct {
	PackageName string
	Version     string
	Integrity   string
	TarballURL  string
}

type PluginCheckUpdateInput struct {
	ID    string `json:"id"`
	Force bool   `json:"force,omitempty"`
}

type PluginInstallInput struct {
	ID               string   `json:"id,omitempty"`
	Source           string   `json:"source,omitempty"` // catalog ID, release URL, archive path, or local dir
	Version          string   `json:"version,omitempty"`
	AllowLocal       bool     `json:"allow_local,omitempty"`
	AllowDowngrade   bool     `json:"allow_downgrade,omitempty"`
	GrantPermissions []string `json:"grant_permissions,omitempty"`
	AutoGrant        bool     `json:"auto_grant,omitempty"`
	SkipPrewarm      bool     `json:"skip_prewarm,omitempty"`
	artideck         pluginArtideckInstallCtx
}

type pluginArtideckInstallCtx struct {
	automatic        bool
	artideckManual   bool
	artideckForce    bool
	artideckRelease  *artideckRelease
	artideckRuntime  *artideckRuntimeRelease
	artideckPrevious *ExtensionRecord
}

type PluginInstallOutput struct {
	Extension ExtensionStatusInfo `json:"extension"`
	Prewarmed bool                `json:"prewarmed,omitempty"`
}

type PluginUninstallInput struct {
	ID    string `json:"id"`
	Purge bool   `json:"purge,omitempty"`
}

type PluginUninstallOutput struct {
	ID                string `json:"id"`
	Removed           bool   `json:"removed"`
	PurgedData        bool   `json:"purged_data,omitempty"`
	StoppedProcesses  int    `json:"stopped_processes,omitempty"`
	ProjectDotDirNote string `json:"project_dotdir_note,omitempty"`
}

type PluginSetEnabledInput struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
}

type PluginConfigureInput struct {
	ID              string                    `json:"id"`
	Settings        map[string]string         `json:"settings,omitempty"`
	ProjectID       string                    `json:"project_id,omitempty"`
	ProjectOverride *ExtensionProjectOverride `json:"project_override,omitempty"`
	ClearProject    bool                      `json:"clear_project,omitempty"`
}

type PluginDoctorInput struct {
	ID string `json:"id,omitempty"`
}

type PluginDoctorCheck struct {
	PluginID string `json:"plugin_id"`
	Name     string `json:"name"`
	OK       bool   `json:"ok"`
	Detail   string `json:"detail,omitempty"`
}

type PluginDoctorOutput struct {
	Healthy bool                `json:"healthy"`
	Checks  []PluginDoctorCheck `json:"checks"`
}

type PluginLogsInput struct {
	ID       string `json:"id"`
	MaxBytes int    `json:"max_bytes,omitempty"`
}

type PluginLogsOutput struct {
	ID      string `json:"id"`
	Content string `json:"content"`
}

type PluginIssueViewTicketInput struct {
	PluginID        string `json:"plugin_id"`
	ProjectRoot     string `json:"project_root,omitempty"`
	SessionID       string `json:"session_id,omitempty"`
	RouteKind       string `json:"route_kind,omitempty"` // "hub" | "board"
	Subpath         string `json:"subpath,omitempty"`
	SidebarActionID string `json:"sidebar_action_id,omitempty"`
}

type PluginIssueViewTicketOutput struct {
	PluginID    string `json:"plugin_id"`
	ProjectRoot string `json:"project_root,omitempty"`
	Ticket      string `json:"ticket"`
	HubPrefix   string `json:"hub_prefix"`
	BoardPrefix string `json:"board_prefix,omitempty"`
	TargetPath  string `json:"target_path"`
	ExpiresAtMs int64  `json:"expires_at_ms"`
}

// PluginDeliverEventRPCInput wraps agentsvc.DeliverExtensionEventInput with plugin identification.
type PluginDeliverEventRPCInput struct {
	PluginID string                              `json:"plugin_id"`
	Event    agentsvc.DeliverExtensionEventInput `json:"event"`
}

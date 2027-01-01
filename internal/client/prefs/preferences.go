package prefs

import (
	"kong/internal/configmeta"
	"kong/internal/kongproto"
	"reflect"
	"runtime"
)

// Preferences is the versioned, application-owned settings document.
type Preferences struct {
	Server        ServerClientPreferences  `json:"server"`
	Version       int                      `json:"version"`
	Network       NetworkPreferences       `json:"network,omitempty"`
	Interface     InterfacePreferences     `json:"interface"`
	Themes        ThemePreferences         `json:"themes"`
	Shortcuts     ShortcutPreferences      `json:"shortcuts"`
	Notifications NotificationPreferences  `json:"notifications"`
	Integrations  IntegrationPreferences   `json:"integrations"`
	Updates       UpdatePreferences        `json:"updates"`
	Terminal      TerminalPreferences      `json:"terminal"`
	Composer      ComposerPreferences      `json:"composer"`
	Developer     DeveloperPreferences     `json:"developer"`
	Usage         UsagePreferences         `json:"usage,omitempty"`
	RemoteDesktop RemoteDesktopPreferences `json:"remoteDesktop,omitempty"`
	// RemoteKeys are the rows of keys the user changed in remote control, by
	// app. They follow the account.
	RemoteKeys map[string][]kongproto.RemoteKey `json:"remoteKeys,omitempty"`
	Archive    ArchivePreferences               `json:"archive,omitempty"`
	Tasks      TaskPreferences                  `json:"tasks,omitzero"`
	Workflows  WorkflowPreferences              `json:"workflows,omitzero"`
	Files      FilePreferences                  `json:"files"`
}

// Default returns a normalized Preferences document initialized with platform defaults.
func Default() Preferences {
	clientLabel := "Kong"
	if runtime.GOOS == "darwin" {
		clientLabel = "Kong.app"
	} else if !PlatformDesktop {
		clientLabel = ""
	}
	return Preferences{
		Version:       1,
		Server:        ServerClientPreferences{ClientLabel: clientLabel},
		Network:       DefaultNetworkPreferences(),
		Interface:     DefaultInterfacePreferences(),
		Themes:        DefaultThemePreferences(),
		Shortcuts:     DefaultShortcutPreferences(),
		Notifications: DefaultNotificationPreferences(),
		Integrations:  DefaultIntegrationPreferences(),
		Updates:       DefaultUpdatePreferences(),
		Terminal:      DefaultTerminalPreferences(),
		Developer:     DeveloperPreferences{Enabled: true, MetalHUDLayout: MetalHUDLayoutStandard},
		Usage:         DefaultUsagePreferences(),
		Archive:       DefaultArchivePreferences(),
		Files:         FilePreferences{KeepGB: DefaultKeepGB},
	}
}

// NormalizeAll clamps and canonicalizes every section of a Preferences document.
func NormalizeAll(p *Preferences) {
	if p == nil {
		return
	}
	if p.Version == 0 {
		p.Version = 1
	}
	p.Interface.Normalize()
	p.Network.Normalize()
	p.Integrations.Normalize()
	p.Updates.Normalize()
	p.Terminal.Normalize()
	p.Composer.Normalize()
	p.Usage.Normalize()
	p.Developer.Normalize()
	p.RemoteDesktop.Normalize()
	p.RemoteKeys = kongproto.CleanRemoteKeyRows(p.RemoteKeys)
	p.Archive.Normalize()
	p.Files.Normalize()
}

// DifferFromDefaults reports whether any user-configurable setting in p differs
// from its default. Custom themes, onboarding state, update check history,
// and per-project composer memory are not settings, so they are ignored.
func DifferFromDefaults(p Preferences) bool {
	p.Themes.Custom = nil
	p.Themes.DeletedIDs = nil
	p.Interface.OnboardingCompleted = false
	p.Interface.SidebarSessionGroups = nil
	p.Interface.StartSide = ""
	p.Interface.SideColumnHidden = false
	p.Tasks, p.Workflows = TaskPreferences{}, WorkflowPreferences{}
	p.Updates.SkippedVersion = ""
	p.Updates.LastCheckedAt = ""
	p.Composer.LastProjectID = ""
	p.Composer.ProjectUsedAt = nil
	p.Composer.Projects = nil
	p.Developer.LastReportedCrashKey = ""
	p.Usage.MagpieHosts = nil
	// Relay refresh timestamps record when relays were last fetched, not a
	// user setting; ResetAllSettingsForTarget stamps it while resetting.
	p.Network.IrohRelaysUpdatedAtUnix = 0
	p.Server = Default().Server
	p.Network.Normalize()
	want := Default()
	want.Themes.Custom = nil
	want.Themes.DeletedIDs = nil
	want.Interface.OnboardingCompleted = false
	want.Interface.SidebarSessionGroups = nil
	want.Composer.LastProjectID = ""
	want.Composer.Projects = nil
	want.Network.IrohRelaysUpdatedAtUnix = 0
	NormalizeAll(&want)
	NormalizeAll(&p)
	if len(p.Shortcuts.Recorded) == 0 {
		p.Shortcuts.Recorded = nil
	}
	if len(p.Shortcuts.Order) == 0 {
		p.Shortcuts.Order = nil
	}
	if len(p.RemoteDesktop.QuickInputs) == 0 {
		p.RemoteDesktop.QuickInputs = nil
	}
	if len(p.RemoteDesktop.HiddenToolbar) == 0 {
		p.RemoteDesktop.HiddenToolbar = nil
	}
	if len(p.Usage.HiddenProviders) == 0 {
		p.Usage.HiddenProviders = nil
	}
	if len(p.Interface.FavoriteModels) == 0 {
		p.Interface.FavoriteModels = nil
	}
	if len(p.Interface.ThreadDetailsItems) == 0 {
		p.Interface.ThreadDetailsItems = nil
	}
	if len(p.Interface.PreferredScriptByProject) == 0 {
		p.Interface.PreferredScriptByProject = nil
	}
	if len(want.Shortcuts.Recorded) == 0 {
		want.Shortcuts.Recorded = nil
	}
	if len(want.RemoteDesktop.QuickInputs) == 0 {
		want.RemoteDesktop.QuickInputs = nil
	}
	return !reflect.DeepEqual(p, want)
}

// DefaultConfigMetaRegistry exposes structural metadata derived from Default().
var DefaultConfigMetaRegistry = configmeta.NewRegistry(func() any {
	d := Default()
	return &d
})

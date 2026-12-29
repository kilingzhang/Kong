package prefs

import (
	"encoding/json"
	"maps"
	"strings"
)

// DevicePreferences is one installation's local settings document. These
// settings follow the device, never the account: screen layout and input feel,
// notifications, shortcuts, update policy, terminal interaction, developer
// overlays, remote-desktop viewer options, and the composer's last project.
// They live in client-preferences.json beside the client cache and are never
// projected into kongproto.MeshProfile.
type DevicePreferences struct {
	Version int `json:"version"`
	// LegacyMeshAdopted records that this installation already migrated the
	// moved settings out of its last synced MeshProfile, so a later change is
	// never overwritten by the same legacy snapshot again.
	LegacyMeshAdopted bool                       `json:"legacyMeshAdopted,omitempty"`
	Interface         DeviceInterfacePreferences `json:"interface"`
	Notifications     NotificationPreferences    `json:"notifications"`
	Shortcuts         ShortcutPreferences        `json:"shortcuts"`
	Updates           DeviceUpdatePreferences    `json:"updates"`
	Terminal          DeviceTerminalPreferences  `json:"terminal"`
	Developer         DeviceDeveloperPreferences `json:"developer"`
	RemoteDesktop     RemoteDesktopPreferences   `json:"remoteDesktop,omitempty"`
	Composer          DeviceComposerPreferences  `json:"composer,omitempty"`
	Tasks             TaskPreferences            `json:"tasks,omitzero"`
	Workflows         WorkflowPreferences        `json:"workflows,omitzero"`
	Files             FilePreferences            `json:"files"`
}

//archlint:allow ARCH-STATE flat device preferences JSON persistence schema
type DeviceInterfacePreferences struct {
	Density                       int     `json:"density"`
	StreamHaptics                 bool    `json:"streamHaptics"`
	MobileMaterial                *int    `json:"mobileMaterial,omitempty"`
	UIScale                       float64 `json:"uiScale"`
	ContentMaxWidth               float64 `json:"contentMaxWidth"`
	SidebarWidth                  float32 `json:"sidebarWidth"`
	IconLocation                  string  `json:"iconLocation"`
	ShowOnLaunch                  bool    `json:"showOnLaunch"`
	ScreensaverIdle               string  `json:"screensaverIdle"`
	AutoShowFloatingDevicePreview *bool   `json:"autoShowFloatingDevicePreview,omitempty"`
	VoicePreferBuiltInMic         bool    `json:"voicePreferBuiltInMic"`
	DefaultOpenInApp              string  `json:"defaultOpenInApp"`
	StartSide                     string  `json:"startSide,omitempty"`
	SideColumnHidden              bool    `json:"sideColumnHidden,omitempty"`
}

type DeviceUpdatePreferences struct {
	Automation    string  `json:"automation"`
	Channel       string  `json:"channel"`
	IntervalHours float64 `json:"intervalHours"`
}

type DeviceTerminalPreferences struct {
	ExitBehavior string  `json:"exitBehavior"`
	OptionAsAlt  bool    `json:"optionAsAlt"`
	CopyOnSelect bool    `json:"copyOnSelect"`
	RightClick   string  `json:"rightClick"`
	ScrollbackMB float64 `json:"scrollbackMB"`
}

type DeviceDeveloperPreferences struct {
	FakeAgentSandbox    bool   `json:"fakeAgentSandbox"`
	ExpandDetailedSteps bool   `json:"expandDetailedSteps"`
	LayoutGuides        bool   `json:"layoutGuides"`
	MetalHUD            bool   `json:"metalHUD"`
	MetalHUDLayout      string `json:"metalHUDLayout"`
}

func (p *DeviceDeveloperPreferences) Normalize() {
	if p == nil {
		return
	}
	p.MetalHUDLayout = NormalizeMetalHUDLayout(p.MetalHUDLayout)
}

type DeviceComposerPreferences struct {
	LastProjectID string           `json:"lastProjectID,omitempty"`
	ProjectUsedAt map[string]int64 `json:"projectUsedAt,omitempty"`
}

// DefaultDevicePreferences returns the per-installation defaults shared by the
// device-local document and the in-memory Preferences baseline.
func DefaultDevicePreferences() DevicePreferences {
	d := Default()
	return DevicePreferencesFrom(d)
}

// DevicePreferencesFrom extracts the device-local settings from p.
func DevicePreferencesFrom(p Preferences) DevicePreferences {
	qis := make([]RDQuickInput, 0, len(p.RemoteDesktop.QuickInputs))
	qis = append(qis, p.RemoteDesktop.QuickInputs...)
	return DevicePreferences{
		Version: 1,
		Interface: DeviceInterfacePreferences{
			Density:                       p.Interface.Density,
			StreamHaptics:                 p.Interface.StreamHaptics,
			MobileMaterial:                CloneIntPtr(p.Interface.MobileMaterial),
			UIScale:                       p.Interface.UIScale,
			ContentMaxWidth:               p.Interface.ContentMaxWidth,
			SidebarWidth:                  p.Interface.SidebarWidth,
			IconLocation:                  p.Interface.IconLocation,
			ShowOnLaunch:                  p.Interface.ShowOnLaunch,
			ScreensaverIdle:               p.Interface.ScreensaverIdle,
			AutoShowFloatingDevicePreview: CloneBoolPtr(p.Interface.AutoShowFloatingDevicePreview),
			VoicePreferBuiltInMic:         p.Interface.VoicePreferBuiltInMic,
			DefaultOpenInApp:              p.Interface.DefaultOpenInApp,
			StartSide:                     p.Interface.StartSide,
			SideColumnHidden:              p.Interface.SideColumnHidden,
		},
		Notifications: p.Notifications,
		Shortcuts: ShortcutPreferences{
			Recorded: maps.Clone(p.Shortcuts.Recorded),
			Order:    append([]string(nil), p.Shortcuts.Order...),
		},
		Updates: DeviceUpdatePreferences{
			Automation:    p.Updates.Automation,
			Channel:       p.Updates.Channel,
			IntervalHours: p.Updates.IntervalHours,
		},
		Terminal: DeviceTerminalPreferences{
			ExitBehavior: p.Terminal.ExitBehavior,
			OptionAsAlt:  p.Terminal.OptionAsAlt,
			CopyOnSelect: p.Terminal.CopyOnSelect,
			RightClick:   p.Terminal.RightClick,
			ScrollbackMB: p.Terminal.ScrollbackMB,
		},
		Developer: DeviceDeveloperPreferences{
			FakeAgentSandbox:    p.Developer.FakeAgentSandbox,
			ExpandDetailedSteps: p.Developer.ExpandDetailedSteps,
			LayoutGuides:        p.Developer.LayoutGuides,
			MetalHUD:            p.Developer.MetalHUD,
			MetalHUDLayout:      p.Developer.MetalHUDLayout,
		},
		RemoteDesktop: RemoteDesktopPreferences{
			QuickInputs:           qis,
			HiddenToolbar:         append([]string(nil), p.RemoteDesktop.HiddenToolbar...),
			MaxFPS:                p.RemoteDesktop.MaxFPS,
			CloseWindowAction:     p.RemoteDesktop.CloseWindowAction,
			KeepBackgroundFullFPS: p.RemoteDesktop.KeepBackgroundFullFPS,
			AutoPiPOnMinimize:     p.RemoteDesktop.AutoPiPOnMinimize,
			PanelHosts:            append([]string(nil), p.RemoteDesktop.PanelHosts...),
		},
		Composer: DeviceComposerPreferences{
			LastProjectID: p.Composer.LastProjectID,
			ProjectUsedAt: maps.Clone(p.Composer.ProjectUsedAt),
		},
		Tasks: p.Tasks.Clone(), Workflows: p.Workflows,
		Files: p.Files,
	}
}

// ApplyDevicePreferences writes the device-local settings onto dst without
// touching account-wide fields owned by MeshProfile.
func ApplyDevicePreferences(dst *Preferences, d DevicePreferences) {
	if dst == nil {
		return
	}
	d.Normalize()
	dst.Interface.Density = d.Interface.Density
	dst.Interface.StreamHaptics = d.Interface.StreamHaptics
	dst.Interface.MobileMaterial = CloneIntPtr(d.Interface.MobileMaterial)
	dst.Interface.UIScale = d.Interface.UIScale
	dst.Interface.ContentMaxWidth = d.Interface.ContentMaxWidth
	dst.Interface.SidebarWidth = d.Interface.SidebarWidth
	dst.Interface.IconLocation = d.Interface.IconLocation
	dst.Interface.ShowOnLaunch = d.Interface.ShowOnLaunch
	dst.Interface.ScreensaverIdle = d.Interface.ScreensaverIdle
	dst.Interface.AutoShowFloatingDevicePreview = CloneBoolPtr(d.Interface.AutoShowFloatingDevicePreview)
	dst.Interface.VoicePreferBuiltInMic = d.Interface.VoicePreferBuiltInMic
	dst.Interface.DefaultOpenInApp = d.Interface.DefaultOpenInApp
	dst.Interface.StartSide = d.Interface.StartSide
	dst.Interface.SideColumnHidden = d.Interface.SideColumnHidden

	dst.Notifications = d.Notifications
	dst.Shortcuts = ShortcutPreferences{
		Recorded: maps.Clone(d.Shortcuts.Recorded),
		Order:    append([]string(nil), d.Shortcuts.Order...),
	}
	dst.Updates.Automation = d.Updates.Automation
	dst.Updates.Channel = d.Updates.Channel
	dst.Updates.IntervalHours = d.Updates.IntervalHours
	dst.Terminal.ExitBehavior = d.Terminal.ExitBehavior
	dst.Terminal.OptionAsAlt = d.Terminal.OptionAsAlt
	dst.Terminal.CopyOnSelect = d.Terminal.CopyOnSelect
	dst.Terminal.RightClick = d.Terminal.RightClick
	dst.Terminal.ScrollbackMB = d.Terminal.ScrollbackMB
	dst.Developer.FakeAgentSandbox = d.Developer.FakeAgentSandbox
	dst.Developer.ExpandDetailedSteps = d.Developer.ExpandDetailedSteps
	dst.Developer.LayoutGuides = d.Developer.LayoutGuides
	dst.Developer.MetalHUD = d.Developer.MetalHUD
	dst.Developer.MetalHUDLayout = d.Developer.MetalHUDLayout
	dst.RemoteDesktop = RemoteDesktopPreferences{
		QuickInputs:           append([]RDQuickInput(nil), d.RemoteDesktop.QuickInputs...),
		HiddenToolbar:         append([]string(nil), d.RemoteDesktop.HiddenToolbar...),
		MaxFPS:                d.RemoteDesktop.MaxFPS,
		CloseWindowAction:     d.RemoteDesktop.CloseWindowAction,
		KeepBackgroundFullFPS: d.RemoteDesktop.KeepBackgroundFullFPS,
		AutoPiPOnMinimize:     d.RemoteDesktop.AutoPiPOnMinimize,
		PanelHosts:            append([]string(nil), d.RemoteDesktop.PanelHosts...),
	}
	dst.Composer.LastProjectID = d.Composer.LastProjectID
	dst.Composer.ProjectUsedAt = maps.Clone(d.Composer.ProjectUsedAt)
	dst.Tasks, dst.Workflows = d.Tasks.Clone(), d.Workflows
	dst.Files = d.Files
	NormalizeAll(dst)
}

// Normalize clamps the device-local document to the same bounds as Preferences.
func (d *DevicePreferences) Normalize() {
	if d == nil {
		return
	}
	if d.Version == 0 {
		d.Version = 1
	}
	ip := DefaultInterfacePreferences()
	ip.Density = d.Interface.Density
	ip.StreamHaptics = d.Interface.StreamHaptics
	ip.MobileMaterial = d.Interface.MobileMaterial
	ip.UIScale = d.Interface.UIScale
	ip.ContentMaxWidth = d.Interface.ContentMaxWidth
	ip.SidebarWidth = d.Interface.SidebarWidth
	ip.IconLocation = d.Interface.IconLocation
	ip.ShowOnLaunch = d.Interface.ShowOnLaunch
	ip.ScreensaverIdle = d.Interface.ScreensaverIdle
	ip.AutoShowFloatingDevicePreview = d.Interface.AutoShowFloatingDevicePreview
	ip.VoicePreferBuiltInMic = d.Interface.VoicePreferBuiltInMic
	ip.DefaultOpenInApp = d.Interface.DefaultOpenInApp
	ip.Normalize()
	d.Interface.Density = ip.Density
	d.Interface.StreamHaptics = ip.StreamHaptics
	d.Interface.MobileMaterial = CloneIntPtr(ip.MobileMaterial)
	d.Interface.UIScale = ip.UIScale
	d.Interface.ContentMaxWidth = ip.ContentMaxWidth
	d.Interface.SidebarWidth = ip.SidebarWidth
	d.Interface.IconLocation = ip.IconLocation
	d.Interface.ShowOnLaunch = ip.ShowOnLaunch
	d.Interface.ScreensaverIdle = ip.ScreensaverIdle
	d.Interface.AutoShowFloatingDevicePreview = CloneBoolPtr(ip.AutoShowFloatingDevicePreview)
	d.Interface.VoicePreferBuiltInMic = ip.VoicePreferBuiltInMic
	d.Interface.DefaultOpenInApp = ip.DefaultOpenInApp

	d.RemoteDesktop.Normalize()
	d.Developer.Normalize()
	d.Files.Normalize()
	up := UpdatePreferences{
		Automation:    d.Updates.Automation,
		Channel:       d.Updates.Channel,
		IntervalHours: d.Updates.IntervalHours,
	}
	up.Normalize()
	d.Updates.Automation = up.Automation
	d.Updates.Channel = up.Channel
	d.Updates.IntervalHours = up.IntervalHours

	tp := DefaultTerminalPreferences()
	tp.ExitBehavior = d.Terminal.ExitBehavior
	tp.OptionAsAlt = d.Terminal.OptionAsAlt
	tp.CopyOnSelect = d.Terminal.CopyOnSelect
	tp.RightClick = d.Terminal.RightClick
	tp.ScrollbackMB = d.Terminal.ScrollbackMB
	tp.Normalize()
	d.Terminal.ExitBehavior = tp.ExitBehavior
	d.Terminal.OptionAsAlt = tp.OptionAsAlt
	d.Terminal.CopyOnSelect = tp.CopyOnSelect
	d.Terminal.RightClick = tp.RightClick
	d.Terminal.ScrollbackMB = tp.ScrollbackMB
	d.Composer.LastProjectID = strings.TrimSpace(d.Composer.LastProjectID)
}

// legacyDeviceMeshProfile decodes the moved sections of a pre-migration
// MeshProfile JSON document. It exists only to migrate the last locally synced
// profile once per installation and can be deleted after the migration window.
type legacyDeviceMeshProfile struct {
	Interface     *legacyDeviceMeshInterface `json:"interface"`
	Notifications *legacyMeshNotifications   `json:"notifications"`
	Shortcuts     *legacyMeshShortcuts       `json:"shortcuts"`
	Updates       *legacyMeshUpdates         `json:"updates"`
	Terminal      *legacyMeshTerminal        `json:"terminal"`
	Developer     *legacyMeshDeveloper       `json:"developer"`
	RemoteDesktop *legacyMeshRemoteDesktop   `json:"remote_desktop"`
	Composer      *legacyMeshComposer        `json:"composer"`
}

//archlint:allow ARCH-STATE legacy MeshProfile wire schema kept for one-time device migration
type legacyDeviceMeshInterface struct {
	Density                       int     `json:"density"`
	StreamHaptics                 bool    `json:"stream_haptics"`
	MobileMaterial                *int    `json:"mobile_material,omitempty"`
	UIScale                       float64 `json:"ui_scale"`
	ContentMaxWidth               float64 `json:"content_max_width,omitempty"`
	SidebarWidth                  float32 `json:"sidebar_width"`
	IconLocation                  string  `json:"icon_location"`
	ShowOnLaunch                  bool    `json:"show_on_launch"`
	ScreensaverIdle               string  `json:"screensaver_idle"`
	AutoShowFloatingDevicePreview *bool   `json:"auto_show_floating_device_preview,omitempty"`
	VoicePreferBuiltInMic         bool    `json:"voice_prefer_built_in_mic,omitempty"`
	DefaultOpenInApp              string  `json:"default_open_in_app,omitempty"`
}

type legacyMeshStatusNotification struct {
	Enabled   bool   `json:"enabled"`
	Tabs      bool   `json:"tabs"`
	System    bool   `json:"system"`
	Dock      bool   `json:"dock"`
	Sound     bool   `json:"sound"`
	SoundName string `json:"sound_name"`
}

//archlint:allow ARCH-STATE legacy MeshProfile wire schema kept for one-time device migration
type legacyMeshNotifications struct {
	Position          int                          `json:"position"`
	Tabs              bool                         `json:"tabs"`
	System            bool                         `json:"system"`
	Dock              bool                         `json:"dock"`
	Sounds            bool                         `json:"sounds"`
	Terminal          bool                         `json:"terminal"`
	TailscaleSignIn   bool                         `json:"tailscale_sign_in"`
	TailscaleApproval bool                         `json:"tailscale_approval"`
	TailscaleFailures bool                         `json:"tailscale_failures"`
	Volume            float64                      `json:"volume"`
	Working           legacyMeshStatusNotification `json:"working"`
	Blocked           legacyMeshStatusNotification `json:"blocked"`
	Error             legacyMeshStatusNotification `json:"error"`
	Done              legacyMeshStatusNotification `json:"done"`
}

type legacyMeshShortcuts struct {
	Recorded map[string]string `json:"recorded,omitempty"`
	Order    []string          `json:"order,omitempty"`
}

type legacyMeshUpdates struct {
	Automation    string  `json:"automation"`
	Channel       string  `json:"channel"`
	IntervalHours float64 `json:"interval_hours,omitempty"`
}

type legacyMeshTerminal struct {
	ExitBehavior string  `json:"exit_behavior"`
	OptionAsAlt  bool    `json:"option_as_alt"`
	CopyOnSelect bool    `json:"copy_on_select"`
	RightClick   string  `json:"right_click"`
	ScrollbackMB float64 `json:"scrollback_mb"`
}

type legacyMeshDeveloper struct {
	FakeAgentSandbox bool   `json:"fake_agent_sandbox,omitempty"`
	LayoutGuides     bool   `json:"layout_guides,omitempty"`
	MetalHUD         bool   `json:"metal_hud,omitempty"`
	MetalHUDLayout   string `json:"metal_hud_layout,omitempty"`
}

type legacyMeshRDQuickInput struct {
	ID    string `json:"id"`
	Label string `json:"label,omitempty"`
	Text  string `json:"text"`
}

type legacyMeshRemoteDesktop struct {
	QuickInputs           []legacyMeshRDQuickInput `json:"quick_inputs,omitempty"`
	HiddenToolbar         []string                 `json:"hidden_toolbar,omitempty"`
	MaxFPS                int                      `json:"max_fps,omitempty"`
	CloseWindowAction     string                   `json:"close_window_action,omitempty"`
	KeepBackgroundFullFPS bool                     `json:"keep_background_full_fps,omitempty"`
	AutoPiPOnMinimize     bool                     `json:"auto_pip_on_minimize,omitempty"`
}

type legacyMeshComposer struct {
	LastProjectID string `json:"last_project_id,omitempty"`
}

func legacyStatusNotification(s legacyMeshStatusNotification) StatusNotificationPreferences {
	return StatusNotificationPreferences{
		Enabled:   s.Enabled,
		Tabs:      s.Tabs,
		System:    s.System,
		Dock:      s.Dock,
		Sound:     s.Sound,
		SoundName: s.SoundName,
	}
}

// ApplyLegacyDeviceMeshProfile adopts the moved settings from a pre-migration
// MeshProfile raw document into dst. It reports whether a migration snapshot
// was applied.
func ApplyLegacyDeviceMeshProfile(dst *Preferences, raw json.RawMessage) bool {
	if dst == nil || len(raw) == 0 {
		return false
	}
	var legacy legacyDeviceMeshProfile
	if err := json.Unmarshal(raw, &legacy); err != nil {
		return false
	}
	if legacy.Interface == nil && legacy.Notifications == nil && legacy.Shortcuts == nil &&
		legacy.Updates == nil && legacy.Terminal == nil && legacy.Developer == nil &&
		legacy.RemoteDesktop == nil && legacy.Composer == nil {
		return false
	}
	d := DevicePreferences{Files: dst.Files}
	if legacy.Interface != nil {
		src := legacy.Interface
		d.Interface = DeviceInterfacePreferences{
			Density:                       src.Density,
			StreamHaptics:                 src.StreamHaptics,
			MobileMaterial:                CloneIntPtr(src.MobileMaterial),
			UIScale:                       src.UIScale,
			ContentMaxWidth:               src.ContentMaxWidth,
			SidebarWidth:                  src.SidebarWidth,
			IconLocation:                  src.IconLocation,
			ShowOnLaunch:                  src.ShowOnLaunch,
			ScreensaverIdle:               src.ScreensaverIdle,
			AutoShowFloatingDevicePreview: CloneBoolPtr(src.AutoShowFloatingDevicePreview),
			VoicePreferBuiltInMic:         src.VoicePreferBuiltInMic,
			DefaultOpenInApp:              src.DefaultOpenInApp,
		}
	} else {
		d.Interface = DefaultDevicePreferences().Interface
	}
	if legacy.Notifications != nil {
		n := legacy.Notifications
		d.Notifications = NotificationPreferences{
			Position:          n.Position,
			Tabs:              n.Tabs,
			System:            n.System,
			Dock:              n.Dock,
			Sounds:            n.Sounds,
			Terminal:          n.Terminal,
			TailscaleSignIn:   n.TailscaleSignIn,
			TailscaleApproval: n.TailscaleApproval,
			TailscaleFailures: n.TailscaleFailures,
			Volume:            n.Volume,
			Working:           legacyStatusNotification(n.Working),
			Blocked:           legacyStatusNotification(n.Blocked),
			Error:             legacyStatusNotification(n.Error),
			Done:              legacyStatusNotification(n.Done),
		}
	} else {
		d.Notifications = DefaultNotificationPreferences()
	}
	if legacy.Shortcuts != nil {
		d.Shortcuts = ShortcutPreferences{
			Recorded: maps.Clone(legacy.Shortcuts.Recorded),
			Order:    append([]string(nil), legacy.Shortcuts.Order...),
		}
	} else {
		d.Shortcuts = DefaultShortcutPreferences()
	}
	if legacy.Updates != nil {
		d.Updates = DeviceUpdatePreferences{
			Automation:    legacy.Updates.Automation,
			Channel:       legacy.Updates.Channel,
			IntervalHours: legacy.Updates.IntervalHours,
		}
	} else {
		d.Updates = DefaultDevicePreferences().Updates
	}
	if legacy.Terminal != nil {
		d.Terminal = DeviceTerminalPreferences{
			ExitBehavior: legacy.Terminal.ExitBehavior,
			OptionAsAlt:  legacy.Terminal.OptionAsAlt,
			CopyOnSelect: legacy.Terminal.CopyOnSelect,
			RightClick:   legacy.Terminal.RightClick,
			ScrollbackMB: legacy.Terminal.ScrollbackMB,
		}
	} else {
		d.Terminal = DefaultDevicePreferences().Terminal
	}
	if legacy.Developer != nil {
		d.Developer = DeviceDeveloperPreferences{
			FakeAgentSandbox: legacy.Developer.FakeAgentSandbox,
			LayoutGuides:     legacy.Developer.LayoutGuides,
			MetalHUD:         legacy.Developer.MetalHUD,
			MetalHUDLayout:   legacy.Developer.MetalHUDLayout,
		}
	} else {
		d.Developer = DefaultDevicePreferences().Developer
	}
	if legacy.RemoteDesktop != nil {
		var qis []RDQuickInput
		for _, qi := range legacy.RemoteDesktop.QuickInputs {
			qis = append(qis, RDQuickInput{ID: qi.ID, Label: qi.Label, Text: qi.Text})
		}
		d.RemoteDesktop = RemoteDesktopPreferences{
			QuickInputs:           qis,
			HiddenToolbar:         append([]string(nil), legacy.RemoteDesktop.HiddenToolbar...),
			MaxFPS:                legacy.RemoteDesktop.MaxFPS,
			CloseWindowAction:     legacy.RemoteDesktop.CloseWindowAction,
			KeepBackgroundFullFPS: legacy.RemoteDesktop.KeepBackgroundFullFPS,
			AutoPiPOnMinimize:     legacy.RemoteDesktop.AutoPiPOnMinimize,
		}
	}
	if legacy.Composer != nil {
		d.Composer.LastProjectID = legacy.Composer.LastProjectID
	}
	ApplyDevicePreferences(dst, d)
	return true
}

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
	Version int    `json:"version"`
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
}

//archlint:allow ARCH-STATE flat device preferences JSON persistence schema
type DeviceInterfacePreferences struct {
	Density                       int     `json:"density"`
	StreamHaptics                 bool    `json:"streamHaptics"`
	MobileMaterial                *int    `json:"mobileMaterial,omitempty"`
	Layout                        int     `json:"layout"`
	ToolbarBehavior               string  `json:"toolbarBehavior"`
	HeaderBehavior                string  `json:"headerBehavior"`
	UIScale                       float64 `json:"uiScale"`
	ContentMaxWidth               float64 `json:"contentMaxWidth"`
	SidebarText                   float64 `json:"sidebarText"`
	SidebarWidth                  float32 `json:"sidebarWidth"`
	PreserveWidth                 bool    `json:"preserveWidth"`
	Gesture                       string  `json:"gesture"`
	Trackpad                      bool    `json:"trackpad"`
	IconLocation                  string  `json:"iconLocation"`
	ShowOnLaunch                  bool    `json:"showOnLaunch"`
	TabIcons                      float64 `json:"tabIcons"`
	PaddingX                      float64 `json:"paddingX"`
	PaddingY                      float64 `json:"paddingY"`
	FillProgram                   string  `json:"fillProgram"`
	IncludeHeader                 bool    `json:"includeHeader"`
	HighlightActive               bool    `json:"highlightActive"`
	FadeInactive                  string  `json:"fadeInactive"`
	AutoBalance                   bool    `json:"autoBalance"`
	GoldenSplits                  bool    `json:"goldenSplits"`
	FocusMouse                    bool    `json:"focusMouse"`
	ScreensaverIdle               string  `json:"screensaverIdle"`
	ScreensaverShowHUD            bool    `json:"screensaverShowHUD"`
	AutoShowFloatingDevicePreview *bool   `json:"autoShowFloatingDevicePreview,omitempty"`
	VoicePreferBuiltInMic         bool    `json:"voicePreferBuiltInMic"`
	DefaultOpenInApp              string  `json:"defaultOpenInApp"`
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
	ScrollSpeed  float64 `json:"scrollSpeed"`
}

type DeviceDeveloperPreferences struct {
	FakeAgentSandbox bool   `json:"fakeAgentSandbox"`
	MinimalStream    bool   `json:"minimalStream"`
	LayoutGuides     bool   `json:"layoutGuides"`
	MetalHUD         bool   `json:"metalHUD"`
	MetalHUDLayout   string `json:"metalHUDLayout"`
	MetalHUDScale    int    `json:"metalHUDScale"`
}

func (p *DeviceDeveloperPreferences) Normalize() {
	if p == nil {
		return
	}
	p.MetalHUDLayout = NormalizeMetalHUDLayout(p.MetalHUDLayout)
	p.MetalHUDScale = NormalizeMetalHUDScale(p.MetalHUDScale)
}

type DeviceComposerPreferences struct {
	LastProjectID string `json:"lastProjectID,omitempty"`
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
			Layout:                        p.Interface.Layout,
			ToolbarBehavior:               p.Interface.ToolbarBehavior,
			HeaderBehavior:                p.Interface.HeaderBehavior,
			UIScale:                       p.Interface.UIScale,
			ContentMaxWidth:               p.Interface.ContentMaxWidth,
			SidebarText:                   p.Interface.SidebarText,
			SidebarWidth:                  p.Interface.SidebarWidth,
			PreserveWidth:                 p.Interface.PreserveWidth,
			Gesture:                       p.Interface.Gesture,
			Trackpad:                      p.Interface.Trackpad,
			IconLocation:                  p.Interface.IconLocation,
			ShowOnLaunch:                  p.Interface.ShowOnLaunch,
			TabIcons:                      p.Interface.TabIcons,
			PaddingX:                      p.Interface.PaddingX,
			PaddingY:                      p.Interface.PaddingY,
			FillProgram:                   p.Interface.FillProgram,
			IncludeHeader:                 p.Interface.IncludeHeader,
			HighlightActive:               p.Interface.HighlightActive,
			FadeInactive:                  p.Interface.FadeInactive,
			AutoBalance:                   p.Interface.AutoBalance,
			GoldenSplits:                  p.Interface.GoldenSplits,
			FocusMouse:                    p.Interface.FocusMouse,
			ScreensaverIdle:               p.Interface.ScreensaverIdle,
			ScreensaverShowHUD:            p.Interface.ScreensaverShowHUD,
			AutoShowFloatingDevicePreview: CloneBoolPtr(p.Interface.AutoShowFloatingDevicePreview),
			VoicePreferBuiltInMic:         p.Interface.VoicePreferBuiltInMic,
			DefaultOpenInApp:              p.Interface.DefaultOpenInApp,
		},
		Notifications: p.Notifications,
		Shortcuts: ShortcutPreferences{
			Recorded:     maps.Clone(p.Shortcuts.Recorded),
			Order:        append([]string(nil), p.Shortcuts.Order...),
			FileBindings: append([]ShortcutBinding(nil), p.Shortcuts.FileBindings...),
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
			ScrollSpeed:  p.Terminal.ScrollSpeed,
		},
		Developer: DeviceDeveloperPreferences{
			FakeAgentSandbox: p.Developer.FakeAgentSandbox,
			MinimalStream:    p.Developer.MinimalStream,
			LayoutGuides:     p.Developer.LayoutGuides,
			MetalHUD:         p.Developer.MetalHUD,
			MetalHUDLayout:   p.Developer.MetalHUDLayout,
			MetalHUDScale:    p.Developer.MetalHUDScale,
		},
		RemoteDesktop: RemoteDesktopPreferences{
			QuickInputs:           qis,
			HiddenToolbar:         append([]string(nil), p.RemoteDesktop.HiddenToolbar...),
			MaxFPS:                p.RemoteDesktop.MaxFPS,
			CloseWindowAction:     p.RemoteDesktop.CloseWindowAction,
			KeepBackgroundFullFPS: p.RemoteDesktop.KeepBackgroundFullFPS,
			AutoPiPOnMinimize:     p.RemoteDesktop.AutoPiPOnMinimize,
		},
		Composer: DeviceComposerPreferences{LastProjectID: p.Composer.LastProjectID},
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
	dst.Interface.Layout = d.Interface.Layout
	dst.Interface.ToolbarBehavior = d.Interface.ToolbarBehavior
	dst.Interface.HeaderBehavior = d.Interface.HeaderBehavior
	dst.Interface.UIScale = d.Interface.UIScale
	dst.Interface.ContentMaxWidth = d.Interface.ContentMaxWidth
	dst.Interface.SidebarText = d.Interface.SidebarText
	dst.Interface.SidebarWidth = d.Interface.SidebarWidth
	dst.Interface.PreserveWidth = d.Interface.PreserveWidth
	dst.Interface.Gesture = d.Interface.Gesture
	dst.Interface.Trackpad = d.Interface.Trackpad
	dst.Interface.IconLocation = d.Interface.IconLocation
	dst.Interface.ShowOnLaunch = d.Interface.ShowOnLaunch
	dst.Interface.TabIcons = d.Interface.TabIcons
	dst.Interface.PaddingX = d.Interface.PaddingX
	dst.Interface.PaddingY = d.Interface.PaddingY
	dst.Interface.FillProgram = d.Interface.FillProgram
	dst.Interface.IncludeHeader = d.Interface.IncludeHeader
	dst.Interface.HighlightActive = d.Interface.HighlightActive
	dst.Interface.FadeInactive = d.Interface.FadeInactive
	dst.Interface.AutoBalance = d.Interface.AutoBalance
	dst.Interface.GoldenSplits = d.Interface.GoldenSplits
	dst.Interface.FocusMouse = d.Interface.FocusMouse
	dst.Interface.ScreensaverIdle = d.Interface.ScreensaverIdle
	dst.Interface.ScreensaverShowHUD = d.Interface.ScreensaverShowHUD
	dst.Interface.AutoShowFloatingDevicePreview = CloneBoolPtr(d.Interface.AutoShowFloatingDevicePreview)
	dst.Interface.VoicePreferBuiltInMic = d.Interface.VoicePreferBuiltInMic
	dst.Interface.DefaultOpenInApp = d.Interface.DefaultOpenInApp

	dst.Notifications = d.Notifications
	dst.Shortcuts = ShortcutPreferences{
		Recorded:     maps.Clone(d.Shortcuts.Recorded),
		Order:        append([]string(nil), d.Shortcuts.Order...),
		FileBindings: append([]ShortcutBinding(nil), d.Shortcuts.FileBindings...),
	}
	dst.Updates.Automation = d.Updates.Automation
	dst.Updates.Channel = d.Updates.Channel
	dst.Updates.IntervalHours = d.Updates.IntervalHours
	dst.Terminal.ExitBehavior = d.Terminal.ExitBehavior
	dst.Terminal.OptionAsAlt = d.Terminal.OptionAsAlt
	dst.Terminal.CopyOnSelect = d.Terminal.CopyOnSelect
	dst.Terminal.RightClick = d.Terminal.RightClick
	dst.Terminal.ScrollbackMB = d.Terminal.ScrollbackMB
	dst.Terminal.ScrollSpeed = d.Terminal.ScrollSpeed
	dst.Developer.FakeAgentSandbox = d.Developer.FakeAgentSandbox
	dst.Developer.MinimalStream = d.Developer.MinimalStream
	dst.Developer.LayoutGuides = d.Developer.LayoutGuides
	dst.Developer.MetalHUD = d.Developer.MetalHUD
	dst.Developer.MetalHUDLayout = d.Developer.MetalHUDLayout
	dst.Developer.MetalHUDScale = d.Developer.MetalHUDScale
	dst.RemoteDesktop = RemoteDesktopPreferences{
		QuickInputs:           append([]RDQuickInput(nil), d.RemoteDesktop.QuickInputs...),
		HiddenToolbar:         append([]string(nil), d.RemoteDesktop.HiddenToolbar...),
		MaxFPS:                d.RemoteDesktop.MaxFPS,
		CloseWindowAction:     d.RemoteDesktop.CloseWindowAction,
		KeepBackgroundFullFPS: d.RemoteDesktop.KeepBackgroundFullFPS,
		AutoPiPOnMinimize:     d.RemoteDesktop.AutoPiPOnMinimize,
	}
	dst.Composer.LastProjectID = d.Composer.LastProjectID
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
	ip.Layout = d.Interface.Layout
	ip.ToolbarBehavior = d.Interface.ToolbarBehavior
	ip.HeaderBehavior = d.Interface.HeaderBehavior
	ip.UIScale = d.Interface.UIScale
	ip.ContentMaxWidth = d.Interface.ContentMaxWidth
	ip.SidebarText = d.Interface.SidebarText
	ip.SidebarWidth = d.Interface.SidebarWidth
	ip.PreserveWidth = d.Interface.PreserveWidth
	ip.Gesture = d.Interface.Gesture
	ip.Trackpad = d.Interface.Trackpad
	ip.IconLocation = d.Interface.IconLocation
	ip.ShowOnLaunch = d.Interface.ShowOnLaunch
	ip.TabIcons = d.Interface.TabIcons
	ip.PaddingX = d.Interface.PaddingX
	ip.PaddingY = d.Interface.PaddingY
	ip.FillProgram = d.Interface.FillProgram
	ip.IncludeHeader = d.Interface.IncludeHeader
	ip.HighlightActive = d.Interface.HighlightActive
	ip.FadeInactive = d.Interface.FadeInactive
	ip.AutoBalance = d.Interface.AutoBalance
	ip.GoldenSplits = d.Interface.GoldenSplits
	ip.FocusMouse = d.Interface.FocusMouse
	ip.ScreensaverIdle = d.Interface.ScreensaverIdle
	ip.ScreensaverShowHUD = d.Interface.ScreensaverShowHUD
	ip.AutoShowFloatingDevicePreview = d.Interface.AutoShowFloatingDevicePreview
	ip.VoicePreferBuiltInMic = d.Interface.VoicePreferBuiltInMic
	ip.DefaultOpenInApp = d.Interface.DefaultOpenInApp
	ip.Normalize()
	d.Interface.Density = ip.Density
	d.Interface.StreamHaptics = ip.StreamHaptics
	d.Interface.MobileMaterial = CloneIntPtr(ip.MobileMaterial)
	d.Interface.Layout = ip.Layout
	d.Interface.ToolbarBehavior = strings.TrimSpace(ip.ToolbarBehavior)
	d.Interface.HeaderBehavior = strings.TrimSpace(ip.HeaderBehavior)
	d.Interface.UIScale = ip.UIScale
	d.Interface.ContentMaxWidth = ip.ContentMaxWidth
	d.Interface.SidebarText = ip.SidebarText
	d.Interface.SidebarWidth = ip.SidebarWidth
	d.Interface.PreserveWidth = ip.PreserveWidth
	d.Interface.Gesture = strings.TrimSpace(ip.Gesture)
	d.Interface.Trackpad = ip.Trackpad
	d.Interface.IconLocation = ip.IconLocation
	d.Interface.ShowOnLaunch = ip.ShowOnLaunch
	d.Interface.TabIcons = ip.TabIcons
	d.Interface.PaddingX = ip.PaddingX
	d.Interface.PaddingY = ip.PaddingY
	d.Interface.FillProgram = ip.FillProgram
	d.Interface.IncludeHeader = ip.IncludeHeader
	d.Interface.HighlightActive = ip.HighlightActive
	d.Interface.FadeInactive = strings.TrimSpace(ip.FadeInactive)
	d.Interface.AutoBalance = ip.AutoBalance
	d.Interface.GoldenSplits = ip.GoldenSplits
	d.Interface.FocusMouse = ip.FocusMouse
	d.Interface.ScreensaverIdle = ip.ScreensaverIdle
	d.Interface.ScreensaverShowHUD = ip.ScreensaverShowHUD
	d.Interface.AutoShowFloatingDevicePreview = CloneBoolPtr(ip.AutoShowFloatingDevicePreview)
	d.Interface.VoicePreferBuiltInMic = ip.VoicePreferBuiltInMic
	d.Interface.DefaultOpenInApp = ip.DefaultOpenInApp

	d.RemoteDesktop.Normalize()
	d.Developer.Normalize()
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
	tp.ScrollSpeed = d.Terminal.ScrollSpeed
	tp.Normalize()
	d.Terminal.ExitBehavior = tp.ExitBehavior
	d.Terminal.OptionAsAlt = tp.OptionAsAlt
	d.Terminal.CopyOnSelect = tp.CopyOnSelect
	d.Terminal.RightClick = tp.RightClick
	d.Terminal.ScrollbackMB = tp.ScrollbackMB
	d.Terminal.ScrollSpeed = tp.ScrollSpeed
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
	Layout                        int     `json:"layout"`
	ToolbarBehavior               string  `json:"toolbar_behavior"`
	HeaderBehavior                string  `json:"header_behavior"`
	UIScale                       float64 `json:"ui_scale"`
	ContentMaxWidth               float64 `json:"content_max_width,omitempty"`
	SidebarText                   float64 `json:"sidebar_text"`
	SidebarWidth                  float32 `json:"sidebar_width"`
	PreserveWidth                 bool    `json:"preserve_width"`
	Gesture                       string  `json:"gesture"`
	Trackpad                      bool    `json:"trackpad"`
	IconLocation                  string  `json:"icon_location"`
	ShowOnLaunch                  bool    `json:"show_on_launch"`
	TabIcons                      float64 `json:"tab_icons"`
	PaddingX                      float64 `json:"padding_x"`
	PaddingY                      float64 `json:"padding_y"`
	FillProgram                   string  `json:"fill_program"`
	IncludeHeader                 bool    `json:"include_header"`
	HighlightActive               bool    `json:"highlight_active"`
	FadeInactive                  string  `json:"fade_inactive"`
	AutoBalance                   bool    `json:"auto_balance"`
	GoldenSplits                  bool    `json:"golden_splits,omitempty"`
	FocusMouse                    bool    `json:"focus_mouse"`
	ScreensaverIdle               string  `json:"screensaver_idle"`
	ScreensaverShowHUD            bool    `json:"screensaver_show_hud"`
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
	Position          int                       `json:"position"`
	Tabs              bool                      `json:"tabs"`
	System            bool                      `json:"system"`
	Dock              bool                      `json:"dock"`
	Sounds            bool                      `json:"sounds"`
	Terminal          bool                      `json:"terminal"`
	TailscaleSignIn   bool                      `json:"tailscale_sign_in"`
	TailscaleApproval bool                      `json:"tailscale_approval"`
	TailscaleFailures bool                      `json:"tailscale_failures"`
	Volume            float64                   `json:"volume"`
	Working           legacyMeshStatusNotification `json:"working"`
	Blocked           legacyMeshStatusNotification `json:"blocked"`
	Error             legacyMeshStatusNotification `json:"error"`
	Done              legacyMeshStatusNotification `json:"done"`
}

type legacyMeshShortcutBinding struct {
	Action string `json:"action"`
	Key    string `json:"key"`
}

type legacyMeshShortcuts struct {
	Recorded     map[string]string           `json:"recorded,omitempty"`
	Order        []string                    `json:"order,omitempty"`
	FileBindings []legacyMeshShortcutBinding `json:"file_bindings,omitempty"`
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
	ScrollSpeed  float64 `json:"scroll_speed"`
}

type legacyMeshDeveloper struct {
	FakeAgentSandbox bool   `json:"fake_agent_sandbox,omitempty"`
	MinimalStream    bool   `json:"minimal_stream,omitempty"`
	LayoutGuides     bool   `json:"layout_guides,omitempty"`
	MetalHUD         bool   `json:"metal_hud,omitempty"`
	MetalHUDLayout   string `json:"metal_hud_layout,omitempty"`
	MetalHUDScale    int    `json:"metal_hud_scale,omitempty"`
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
	var d DevicePreferences
	if legacy.Interface != nil {
		src := legacy.Interface
		d.Interface = DeviceInterfacePreferences{
			Density:                       src.Density,
			StreamHaptics:                 src.StreamHaptics,
			MobileMaterial:                CloneIntPtr(src.MobileMaterial),
			Layout:                        src.Layout,
			ToolbarBehavior:               src.ToolbarBehavior,
			HeaderBehavior:                src.HeaderBehavior,
			UIScale:                       src.UIScale,
			ContentMaxWidth:               src.ContentMaxWidth,
			SidebarText:                   src.SidebarText,
			SidebarWidth:                  src.SidebarWidth,
			PreserveWidth:                 src.PreserveWidth,
			Gesture:                       src.Gesture,
			Trackpad:                      src.Trackpad,
			IconLocation:                  src.IconLocation,
			ShowOnLaunch:                  src.ShowOnLaunch,
			TabIcons:                      src.TabIcons,
			PaddingX:                      src.PaddingX,
			PaddingY:                      src.PaddingY,
			FillProgram:                   src.FillProgram,
			IncludeHeader:                 src.IncludeHeader,
			HighlightActive:               src.HighlightActive,
			FadeInactive:                  src.FadeInactive,
			AutoBalance:                   src.AutoBalance,
			GoldenSplits:                  src.GoldenSplits,
			FocusMouse:                    src.FocusMouse,
			ScreensaverIdle:               src.ScreensaverIdle,
			ScreensaverShowHUD:            src.ScreensaverShowHUD,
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
		var bindings []ShortcutBinding
		for _, fb := range legacy.Shortcuts.FileBindings {
			bindings = append(bindings, ShortcutBinding{Action: fb.Action, Key: fb.Key})
		}
		d.Shortcuts = ShortcutPreferences{
			Recorded:     maps.Clone(legacy.Shortcuts.Recorded),
			Order:        append([]string(nil), legacy.Shortcuts.Order...),
			FileBindings: bindings,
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
			ScrollSpeed:  legacy.Terminal.ScrollSpeed,
		}
	} else {
		d.Terminal = DefaultDevicePreferences().Terminal
	}
	if legacy.Developer != nil {
		d.Developer = DeviceDeveloperPreferences{
			FakeAgentSandbox: legacy.Developer.FakeAgentSandbox,
			MinimalStream:    legacy.Developer.MinimalStream,
			LayoutGuides:     legacy.Developer.LayoutGuides,
			MetalHUD:         legacy.Developer.MetalHUD,
			MetalHUDLayout:   legacy.Developer.MetalHUDLayout,
			MetalHUDScale:    legacy.Developer.MetalHUDScale,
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

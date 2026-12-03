package prefs

import (
	"math"
	"runtime"
	"strings"

	"github.com/egoist/mygo/i18n"
	"kong/internal/kongrpc"
)

const (
	DefaultProseLineHeight         = 1.62
	DefaultSidebarWidth    float32 = 288
	PlatformDesktop                = runtime.GOOS != "ios" && runtime.GOOS != "android"

	FollowUpBehaviorQueue = "queue"
	FollowUpBehaviorSteer = "steer"

	FavoriteDefaultModelToken = "__default__"
)

type ServerClientPreferences struct {
	ClientLabel   string `json:"client_label"`
	RemoteControl bool   `json:"remote_control"`
}

//archlint:allow ARCH-STATE flat user preferences.json persistence schema
type InterfacePreferences struct {
	Language                      string            `json:"language"`
	Scheme                        int               `json:"scheme"`
	Material                      int               `json:"material"`
	MobileMaterial                *int              `json:"mobileMaterial,omitempty"`
	Density                       int               `json:"density"`
	Motion                        int               `json:"motion"`
	StreamHaptics                 bool              `json:"streamHaptics"`
	Tint                          bool              `json:"tint"`
	GlassPanes                    bool              `json:"glassPanes"`
	Layout                        int               `json:"layout"`
	ToolbarBehavior               string            `json:"toolbarBehavior"`
	HeaderBehavior                string            `json:"headerBehavior"`
	FontFamily                    string            `json:"fontFamily,omitempty"`
	MonoFontFamily                string            `json:"monoFontFamily,omitempty"`
	FontSize                      float64           `json:"fontSize"`
	LineHeight                    float64           `json:"lineHeight"`
	UIScale                       float64           `json:"uiScale"`
	ContentMaxWidth               float64           `json:"contentMaxWidth,omitempty"`
	ContentWidth                  string            `json:"contentWidth,omitempty"`
	SidebarText                   float64           `json:"sidebarText"`
	SidebarWidth                  float32           `json:"sidebarWidth"`
	PreserveWidth                 bool              `json:"preserveWidth"`
	Gesture                       string            `json:"gesture"`
	Trackpad                      bool              `json:"trackpad"`
	IconLocation                  string            `json:"iconLocation"`
	ShowOnLaunch                  bool              `json:"showOnLaunch"`
	TabIcons                      float64           `json:"tabIcons"`
	TabColor                      string            `json:"tabColor"`
	ShellTheme                    string            `json:"shellTheme"`
	PaddingX                      float64           `json:"paddingX"`
	PaddingY                      float64           `json:"paddingY"`
	FillProgram                   string            `json:"fillProgram"`
	IncludeHeader                 bool              `json:"includeHeader"`
	HighlightActive               bool              `json:"highlightActive"`
	FadeInactive                  string            `json:"fadeInactive"`
	AutoBalance                   bool              `json:"autoBalance"`
	GoldenSplits                  bool              `json:"goldenSplits,omitempty"`
	FocusMouse                    bool              `json:"focusMouse"`
	FavoriteModels                []string          `json:"favoriteModels,omitempty"`
	FastMode                      bool              `json:"fastMode,omitempty"`
	OnboardingCompleted           bool              `json:"onboardingCompleted,omitempty"`
	ScreensaverIdle               string            `json:"screensaverIdle"`
	ScreensaverShowHUD            bool              `json:"screensaverShowHUD"`
	HideModelServiceTierWarnings  bool              `json:"hideModelServiceTierWarnings,omitempty"`
	AutoContinueRestartedSessions bool              `json:"autoContinueRestartedSessions"`
	AutoShowFloatingDevicePreview *bool             `json:"autoShowFloatingDevicePreview,omitempty"`
	DefaultOpenInApp              string            `json:"defaultOpenInApp,omitempty"`
	DefaultGitAction              string            `json:"defaultGitAction,omitempty"`
	FollowUpBehavior              string            `json:"followUpBehavior,omitempty"`
	VoicePreferBuiltInMic         bool              `json:"voicePreferBuiltInMic,omitempty"`
	ThreadDetailsOpen             bool              `json:"threadDetailsOpen,omitempty"`
	ThreadDetailsItems            map[string]bool   `json:"threadDetailsItems,omitempty"`
	PreferredScriptByProject      map[string]string `json:"preferredScriptByProject,omitempty"`
	SidebarSessionGroups          map[string]string `json:"sidebarSessionGroups,omitempty"`
}

func DefaultInterfacePreferences() InterfacePreferences {
	// Keep Material=1 as the shared desktop default and leave MobileMaterial nil
	// so mobile defaults to Liquid Glass (0) via EffectiveMaterial without
	// overwriting desktop's Classic (1) appearance across mesh sync.
	return InterfacePreferences{
		Scheme:                        0,
		Material:                      1,
		StreamHaptics:                 true,
		Tint:                          true,
		GlassPanes:                    true,
		Layout:                        1,
		ToolbarBehavior:               "Always show",
		HeaderBehavior:                "Always show",
		FontSize:                      14,
		LineHeight:                    DefaultProseLineHeight,
		UIScale:                       100,
		ContentMaxWidth:               840,
		SidebarText:                   13,
		SidebarWidth:                  DefaultSidebarWidth,
		PreserveWidth:                 true,
		Gesture:                       "Swipe",
		Trackpad:                      true,
		IconLocation:                  "Dock and menu bar",
		ShowOnLaunch:                  true,
		TabIcons:                      3,
		TabColor:                      "Never",
		ShellTheme:                    "Use theme",
		PaddingX:                      10,
		PaddingY:                      6,
		FillProgram:                   "Automatic",
		IncludeHeader:                 true,
		FadeInactive:                  "Surface & Content",
		AutoBalance:                   true,
		ScreensaverIdle:               "Off",
		ScreensaverShowHUD:            true,
		AutoContinueRestartedSessions: true,
		FollowUpBehavior:              FollowUpBehaviorQueue,
	}
}

func (p InterfacePreferences) EffectiveMaterial(desktop bool) int {
	if desktop {
		return max(0, min(1, p.Material))
	}
	if p.MobileMaterial != nil {
		return max(0, min(1, *p.MobileMaterial))
	}
	return 0
}

func (p *InterfacePreferences) SetEffectiveMaterial(desktop bool, v int) {
	if p == nil {
		return
	}
	clamped := max(0, min(1, v))
	if desktop {
		p.Material = clamped
		return
	}
	p.MobileMaterial = &clamped
}

func (p *InterfacePreferences) Normalize() {
	p.Scheme = max(0, min(2, p.Scheme))
	p.Material = max(0, min(1, p.Material))
	if p.MobileMaterial != nil {
		v := max(0, min(1, *p.MobileMaterial))
		p.MobileMaterial = &v
	}
	p.Density = max(0, min(1, p.Density))
	p.Motion = max(0, min(3, p.Motion))
	p.Layout = max(0, min(2, p.Layout))
	p.FontFamily = strings.TrimSpace(p.FontFamily)
	p.MonoFontFamily = strings.TrimSpace(p.MonoFontFamily)
	if p.FontSize <= 0 {
		p.FontSize = 14
	}
	p.FontSize = max(12, min(20, math.Round(p.FontSize)))
	if p.LineHeight <= 0 {
		p.LineHeight = DefaultProseLineHeight
	}
	p.LineHeight = max(1.2, min(2.0, math.Round(p.LineHeight*100)/100))
	if p.UIScale <= 0 {
		p.UIScale = 100
	}
	p.UIScale = max(80, min(150, math.Round(p.UIScale/5)*5))
	if p.ContentMaxWidth <= 0 {
		switch strings.TrimSpace(p.ContentWidth) {
		case "Standard":
			p.ContentMaxWidth = 740
		case "Wide":
			p.ContentMaxWidth = 1040
		case "Full":
			p.ContentMaxWidth = 1400
		default:
			p.ContentMaxWidth = 840
		}
	}
	p.ContentWidth = ""
	p.ContentMaxWidth = max(640, min(1400, math.Round(p.ContentMaxWidth/20)*20))
	p.SidebarWidth = max(220, min(380, p.SidebarWidth))
	p.SidebarText = max(13, min(20, p.SidebarText))
	p.TabIcons = max(0, min(3, p.TabIcons))
	p.PaddingX = max(0, min(80, p.PaddingX))
	p.PaddingY = max(0, min(80, p.PaddingY))
	switch p.IconLocation {
	case "Dock and menu bar", "Dock only", "Menu bar only":
	default:
		p.IconLocation = "Dock and menu bar"
	}
	if p.ShellTheme == "" {
		p.ShellTheme = "Use theme"
	}
	if p.FillProgram == "" {
		p.FillProgram = "Automatic"
	}
	p.Language = NormalizeLanguagePreference(p.Language)
	p.ScreensaverIdle = NormalizeScreensaverIdle(p.ScreensaverIdle)
	p.DefaultOpenInApp = NormalizeDefaultOpenInApp(p.DefaultOpenInApp)
	p.DefaultGitAction = NormalizeDefaultGitAction(p.DefaultGitAction)
	p.FollowUpBehavior = NormalizeFollowUpBehavior(p.FollowUpBehavior)
	p.SidebarSessionGroups = kongrpc.NormalizeSidebarSessionGroups(p.SidebarSessionGroups)
}

type LanguageOption struct {
	Tag     string
	Autonym string
}

var SupportedLanguages = []LanguageOption{
	{Tag: ""},
	{Tag: "en", Autonym: "English"},
	{Tag: "zh-Hans", Autonym: "简体中文"},
}

func SupportedCatalogLocales() []string {
	out := make([]string, 0, len(SupportedLanguages)-1)
	for _, opt := range SupportedLanguages {
		if opt.Tag != "" {
			out = append(out, opt.Tag)
		}
	}
	return out
}

func NormalizeLanguagePreference(lang string) string {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "", "system", "auto":
		return ""
	case "en", "en-us", "en-gb":
		return "en"
	case "zh", "zh-cn", "zh-hans", "zh-hans-cn", "zh-sg":
		return "zh-Hans"
	default:
		n := i18n.Normalize(lang)
		if n == "" {
			return ""
		}
		if m := i18n.Match([]string{n}, SupportedCatalogLocales()); m != "" {
			if strings.HasPrefix(n, "zh") {
				return "zh-Hans"
			}
			return m
		}
		return ""
	}
}

func NormalizeScreensaverIdle(raw string) string {
	switch strings.TrimSpace(raw) {
	case "5m", "10m", "15m", "30m":
		return strings.TrimSpace(raw)
	default:
		return "Off"
	}
}

func NormalizeFollowUpBehavior(v string) string {
	switch strings.TrimSpace(strings.ToLower(v)) {
	case FollowUpBehaviorSteer:
		return FollowUpBehaviorSteer
	default:
		return FollowUpBehaviorQueue
	}
}

func NormalizeDefaultOpenInApp(v string) string {
	clean := strings.TrimSpace(strings.ToLower(v))
	if clean == "" {
		return "finder"
	}
	return clean
}

func NormalizeDefaultGitAction(v string) string {
	switch strings.TrimSpace(strings.ToLower(v)) {
	case "commit":
		return "commit"
	case "create_pr":
		return "create_pr"
	default:
		return "commit_push"
	}
}

func NormalizeFavoriteAgentID(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" {
		return "codex"
	}
	return v
}

func ParseFavoriteModelEntry(raw string) (engine, slug string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", false
	}
	if prefix, rest, hasSep := strings.Cut(trimmed, ":"); hasSep {
		cleanSlug := strings.TrimSpace(rest)
		if cleanSlug == "" {
			return "", "", false
		}
		if cleanSlug == FavoriteDefaultModelToken {
			cleanSlug = ""
		}
		return NormalizeFavoriteAgentID(prefix), cleanSlug, true
	}
	if trimmed == FavoriteDefaultModelToken {
		return "codex", "", true
	}
	return "codex", trimmed, true
}

func FormatFavoriteModelEntry(engine, slug string) string {
	cleanSlug := strings.TrimSpace(slug)
	if cleanSlug == "" {
		cleanSlug = FavoriteDefaultModelToken
	}
	return NormalizeFavoriteAgentID(engine) + ":" + cleanSlug
}

type ThreadDetailsItemSpec struct {
	ID             string
	DefaultVisible bool
}

var AllThreadDetailsItemSpecs = []ThreadDetailsItemSpec{
	{ID: "runContext", DefaultVisible: true},
	{ID: "openIn", DefaultVisible: true},
	{ID: "scripts", DefaultVisible: true},
	{ID: "branch", DefaultVisible: true},
	{ID: "gitActions", DefaultVisible: true},
	{ID: "diff", DefaultVisible: true},
	{ID: "servers", DefaultVisible: true},
	{ID: "automations", DefaultVisible: true},
	{ID: "lineage", DefaultVisible: true},
	{ID: "sideChats", DefaultVisible: true},
	{ID: "usageLimits", DefaultVisible: false},
	{ID: "contextWindow", DefaultVisible: false},
}

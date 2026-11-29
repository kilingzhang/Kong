package fakeagent

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Demo capability profile names supported by DemoSuite.
const (
	DemoProfileFull  = "full"
	DemoProfileBasic = "basic"
)

// DemoCapabilities returns Capabilities matching profile ("full" or "basic").
func DemoCapabilities(profile string) Capabilities {
	if strings.EqualFold(strings.TrimSpace(profile), DemoProfileBasic) {
		return Capabilities{
			SupportsNonDestructiveSteer:  true,
			SupportsInSessionModelSwitch: true,
			SupportsNativeFork:           true,
			SupportsTurnRollback:         true,
		}
	}
	return Capabilities{
		SupportsNonDestructiveSteer:  true,
		SupportsInSessionModelSwitch: true,
		SupportsDynamicMCP:           true,
		SupportsNativeFork:           true,
		SupportsManualCompact:        true,
		SupportsNativeReview:         true,
		SupportsTurnRollback:         true,
		SupportsBackgroundTasks:      true,
		SupportsStopTask:             true,
		SupportsRuntimeModeLimits:    true,
		SupportsMCPOAuth:             true,
		SupportsFastMode:             true,
		SupportsPromptUltrathink:     true,
		PreserveBackgroundOnIdle:     true,
	}
}

// DemoModels returns model catalog entries matching profile ("full" or "basic").
func DemoModels(profile string) []ModelInfo {
	if strings.EqualFold(strings.TrimSpace(profile), DemoProfileBasic) {
		return []ModelInfo{{
			ID:               "fake-basic",
			Model:            "fake-basic",
			DisplayName:      "Fake Basic",
			IsDefault:        true,
			DefaultEffort:    "medium",
			SupportedEfforts: []string{"medium", "high"},
			InputModalities:  []string{"text"},
		}}
	}
	return []ModelInfo{
		{
			ID:                     "fake-pro",
			Model:                  "fake-pro",
			DisplayName:            "Fake Pro",
			IsDefault:              true,
			DefaultEffort:          "medium",
			SupportedEfforts:       []string{"low", "medium", "high", "max"},
			ContextWindows:         []string{"200k", "1m"},
			DefaultContextWindow:   "200k",
			ServiceTiers:           []string{"standard", "fast"},
			InputModalities:        []string{"text", "image", "audio"},
			SupportsThinkingToggle: true,
			SupportsUltracode:      true,
		},
		{
			ID:               "fake-lite",
			Model:            "fake-lite",
			DisplayName:      "Fake Lite",
			DefaultEffort:    "low",
			SupportedEfforts: []string{"low", "medium"},
			InputModalities:  []string{"text", "image"},
		},
	}
}

// DemoRuntimeModes returns sandbox runtime modes matching profile ("full" or "basic").
func DemoRuntimeModes(profile string) []string {
	if strings.EqualFold(strings.TrimSpace(profile), DemoProfileBasic) {
		return []string{"full-access", "workspace-write", "read-only"}
	}
	return []string{"full-access", "auto", "workspace-write", "read-only"}
}

// DemoSuiteConfig configures an interactive multi-turn script suite inside fakeagent.
type DemoSuiteConfig struct {
	Locale     string
	Profile    string
	StreamTick time.Duration
	AssetsDir  string
}

// DemoSuite provides scripted multi-turn walkthroughs, slash demos, live capability switches,
// interactive forms/approvals, streaming/steer, background commands, and real child subagents.
type DemoSuite struct {
	mu            sync.Mutex
	client        *Client
	locale        string
	profile       string
	streamTick    time.Duration
	assetsDir     string
	ownsAssetsDir bool
	assetsReady   bool
	stages        map[string]int
	prompts       map[string][]string
}

// NewDemoSuite creates a Client configured with interactive demo capabilities, models,
// slash commands, runtime modes, and the DemoSuite default TurnScript.
func NewDemoSuite(cfg DemoSuiteConfig) (*Client, *DemoSuite) {
	prof := DemoProfileFull
	if strings.EqualFold(strings.TrimSpace(cfg.Profile), DemoProfileBasic) {
		prof = DemoProfileBasic
	}
	loc := NormalizeDemoLocale(cfg.Locale)
	d := &DemoSuite{
		locale:     loc,
		profile:    prof,
		streamTick: cfg.StreamTick,
		assetsDir:  strings.TrimSpace(cfg.AssetsDir),
		stages:     make(map[string]int),
		prompts:    make(map[string][]string),
	}
	cli := NewClient(ClientConfig{
		Capabilities:          DemoCapabilities(prof),
		Models:                DemoModels(prof),
		Skills:                []string{"ui-check", "diff-audit", "plain-copy"},
		SlashCommands:         DemoSlashCommands(loc),
		SupportedRuntimeModes: DemoRuntimeModes(prof),
		DefaultTurn:           d.TurnScript(),
	})
	d.client = cli
	return cli, d
}

// Locale returns the normalized current locale ("zh-Hans" or "en").
func (d *DemoSuite) Locale() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.locale
}

// SetLocale updates the demo locale and refreshes slash command descriptions on Client.
func (d *DemoSuite) SetLocale(locale string) {
	loc := NormalizeDemoLocale(locale)
	d.mu.Lock()
	d.locale = loc
	cli := d.client
	d.mu.Unlock()
	if cli != nil {
		cli.SetSlashCommands(DemoSlashCommands(loc))
	}
}

// Profile returns the current demo capability preset ("full" or "basic").
func (d *DemoSuite) Profile() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.profile
}

// SetProfile updates the capability preset, model catalog, and runtime modes on Client.
func (d *DemoSuite) SetProfile(profile string) {
	next := DemoProfileFull
	if strings.EqualFold(strings.TrimSpace(profile), DemoProfileBasic) {
		next = DemoProfileBasic
	}
	d.mu.Lock()
	d.profile = next
	cli := d.client
	d.mu.Unlock()

	if cli != nil {
		cli.SetCapabilities(DemoCapabilities(next))
		cli.SetModels(DemoModels(next))
		cli.SetSupportedRuntimeModes(DemoRuntimeModes(next))
	}
}

// StreamTick returns the configured pacing tick duration.
func (d *DemoSuite) StreamTick() time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.streamTick
}

// SetStreamTick updates the pacing tick duration for subsequent waits and streams.
func (d *DemoSuite) SetStreamTick(tick time.Duration) {
	d.mu.Lock()
	d.streamTick = tick
	d.mu.Unlock()
}

// AssetsDir returns the isolated asset directory holding generated demo images and citation samples.
func (d *DemoSuite) AssetsDir() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.assetsDir
}

// Close removes any temporary asset directory created internally by DemoSuite.
func (d *DemoSuite) Close() error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	dir := d.assetsDir
	owns := d.ownsAssetsDir
	d.assetsDir = ""
	d.ownsAssetsDir = false
	d.assetsReady = false
	d.mu.Unlock()
	if owns && dir != "" {
		return os.RemoveAll(dir)
	}
	return nil
}

func (d *DemoSuite) ensureDemoAssets() string {
	d.mu.Lock()
	if d.assetsReady && d.assetsDir != "" {
		dir := d.assetsDir
		d.mu.Unlock()
		return dir
	}
	dir := d.assetsDir
	owns := d.ownsAssetsDir
	if dir == "" {
		if tmp, err := os.MkdirTemp("", "fakeagent-demo-assets-*"); err == nil {
			dir = tmp
			owns = true
		}
	}
	d.assetsDir = dir
	d.ownsAssetsDir = owns
	d.assetsReady = dir != ""
	d.mu.Unlock()

	if dir == "" {
		return ""
	}
	_ = os.MkdirAll(filepath.Join(dir, "assets"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, "docs"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, "src"), 0o755)

	archMD := "# Decoupled Chat UI Architecture\n\n" +
		"Kong separates conversation UI components from backend providers via agentchat.Port.\n" +
		"UI controls read agentproto.ProviderCapabilities and ModelInfo options dynamically\n" +
		"rather than hardcoding engine names.\n" +
		"Fake Agent drives every interaction scenario through kongd and agentsvc/fake.\n"
	_ = os.WriteFile(filepath.Join(dir, "docs", "architecture.md"), []byte(archMD), 0o644)

	chatGo := "package fakeview\n\n" +
		"// RenderTimeline keeps reasoning and tool steps in chronological order.\n" +
		"func pinAutoFollow(scrollY, maxY float32, scrolling bool) bool {\n" +
		"    if scrolling {\n        return false\n    }\n" +
		"    return scrollY >= maxY-2\n}\n"
	_ = os.WriteFile(filepath.Join(dir, "src", "chat_view.go"), []byte(chatGo), 0o644)

	_ = os.WriteFile(filepath.Join(dir, "assets", "ui-preview.png"), renderDemoPreviewPNG(), 0o644)
	return dir
}

func renderDemoPreviewPNG() []byte {
	const w, h = 160, 100
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r := uint8(24 + (x*40)/w)
			g := uint8(96 + (y*90)/h)
			b := uint8(190 + (x*55)/w)
			// Draw a crisp inner card highlight so the thumbnail is visually unmistakable.
			if x >= 16 && x < w-16 && y >= 18 && y < h-18 {
				r, g, b = 248, 250, 252
				if y < 32 {
					r, g, b = 37, 99, 235
				} else if x >= 24 && x < 76 && y >= 42 && y < 66 {
					r, g, b = 16, 185, 129
				} else if x >= 84 && x < w-24 && y >= 42 && y < 66 {
					r, g, b = 226, 232, 240
				}
			}
			img.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// Reset clears per-session walkthrough stage and prompt history.
func (d *DemoSuite) Reset() {
	d.mu.Lock()
	d.stages = make(map[string]int)
	d.prompts = make(map[string][]string)
	d.mu.Unlock()
}

func (d *DemoSuite) recordPrompt(sessionID, prompt string) {
	d.mu.Lock()
	d.prompts[sessionID] = append(d.prompts[sessionID], strings.TrimSpace(prompt))
	d.mu.Unlock()
}

func (d *DemoSuite) sessionStats(sessionID string) (turnNum int, prevPrompt string, cwd string) {
	cwd = "."
	d.mu.Lock()
	cli := d.client
	hist := d.prompts[sessionID]
	turnNum = len(hist)
	if turnNum >= 2 {
		prevPrompt = hist[turnNum-2]
	}
	d.mu.Unlock()

	if cli != nil {
		if sess := cli.Session(sessionID); sess != nil {
			if sc := strings.TrimSpace(sess.Cwd()); sc != "" {
				cwd = sc
			}
		}
	}
	if turnNum == 0 {
		turnNum = 1
	}
	return turnNum, prevPrompt, cwd
}

func (d *DemoSuite) advanceStage(sessionID string, minStage int) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	if minStage > 0 {
		if d.stages[sessionID] < minStage {
			d.stages[sessionID] = minStage
		}
		return minStage
	}
	d.stages[sessionID]++
	return d.stages[sessionID]
}

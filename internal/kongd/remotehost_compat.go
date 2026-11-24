package kongd

import (
	"encoding/json"
	"regexp"
	"strings"
)

// RemoteHostDeviceProfile describes the host or viewer platform/hardware for
// matching compatibility overrides (aligned with streamer-config.json).
type RemoteHostDeviceProfile struct {
	Role     string `json:"role"`     // "host" | "controller"
	Platform string `json:"platform"` // "macos" | "ios" | "windows" | "linux" | "android"
	GPU      string `json:"gpu,omitempty"`
	Brand    string `json:"brand,omitempty"`
	Model    string `json:"model,omitempty"`
}

// RemoteHostCompatRule selectively disables problematic codecs/profiles or clamps
// max decode capabilities for known buggy GPUs/drivers/devices.
type RemoteHostCompatRule struct {
	Name             string   `json:"name,omitempty"`
	Enable           bool     `json:"enable"`
	Roles            []string `json:"roles,omitempty"`
	Platforms        []string `json:"platforms,omitempty"`
	GPUPatterns      []string `json:"gpu_patterns,omitempty"`
	Brands           []string `json:"brands,omitempty"`
	Models           []string `json:"models,omitempty"`
	DisableHEVC      bool     `json:"disable_hevc,omitempty"`
	DisableChroma444 bool     `json:"disable_chroma_444,omitempty"`
	DisableHDR       bool     `json:"disable_hdr,omitempty"`
	MaxWidth         int      `json:"max_width,omitempty"`
	MaxHeight        int      `json:"max_height,omitempty"`
	MaxFPS           int      `json:"max_fps,omitempty"`
}

// RemoteHostCompatPolicy holds ordered compatibility rules that can be loaded from
// JSON or initialized with Kong's built-in hardware safety rules.
type RemoteHostCompatPolicy struct {
	Rules []RemoteHostCompatRule `json:"rules"`
}

// DefaultRemoteHostCompatPolicy returns built-in codec/GPU safety rules covering
// legacy NVIDIA GTX 7xx/9xx (no hardware HEVC 4:4:4 / fragile HEVC decode) and
// constrained mobile decoders.
func DefaultRemoteHostCompatPolicy() RemoteHostCompatPolicy {
	return RemoteHostCompatPolicy{
		Rules: []RemoteHostCompatRule{
			{
				Name:             "legacy-nvidia-gtx-7-9-disable-hevc",
				Enable:           true,
				Roles:            []string{"controller", "host"},
				Platforms:        []string{"windows", "linux"},
				GPUPatterns:      []string{`(?i)GTX\s*7\d\d`, `(?i)GT\s*7\d\d`, `(?i)GTX\s*9\d\d`, `(?i)GT\s*9\d\d`},
				DisableHEVC:      true,
				DisableChroma444: true,
			},
			{
				Name:             "intel-hd-pre-skylake-disable-hevc",
				Enable:           true,
				Roles:            []string{"controller", "host"},
				Platforms:        []string{"macos", "windows", "linux"},
				GPUPatterns:      []string{`(?i)Intel.*HD Graphics\s*(4\d\d\d|5\d\d\d)`},
				DisableHEVC:      true,
				DisableChroma444: true,
			},
			{
				Name:      "lenovo-tb371fc-cap-decoder",
				Enable:    true,
				Roles:     []string{"controller"},
				Platforms: []string{"android"},
				Brands:    []string{"Lenovo"},
				Models:    []string{"TB371FC"},
				MaxWidth:  1920,
				MaxHeight: 1200,
				MaxFPS:    60,
			},
		},
	}
}

func ParseRemoteHostCompatPolicy(raw []byte) (RemoteHostCompatPolicy, error) {
	var p RemoteHostCompatPolicy
	if err := json.Unmarshal(raw, &p); err != nil {
		return RemoteHostCompatPolicy{}, err
	}
	return p, nil
}

// Apply clamps RemoteHostCaptureOptions against every enabled rule matching dev.
func (p RemoteHostCompatPolicy) Apply(opts RemoteHostCaptureOptions, dev RemoteHostDeviceProfile) RemoteHostCaptureOptions {
	out := opts
	for _, rule := range p.Rules {
		if !rule.Enable || !rule.matches(dev) {
			continue
		}
		if rule.DisableHEVC && out.Codec == RemoteHostCodecHEVC {
			out.Codec = RemoteHostCodecH264
		}
		if rule.DisableChroma444 {
			out.Chroma444 = false
		}
		if rule.DisableHDR {
			out.HDR = false
		}
		if rule.MaxWidth > 0 && (out.MaxWidth == 0 || out.MaxWidth > rule.MaxWidth) {
			out.MaxWidth = rule.MaxWidth
		}
		if rule.MaxHeight > 0 && (out.MaxHeight == 0 || out.MaxHeight > rule.MaxHeight) {
			out.MaxHeight = rule.MaxHeight
		}
		if rule.MaxFPS > 0 && (out.FPS == 0 || out.FPS > rule.MaxFPS) {
			out.FPS = rule.MaxFPS
		}
	}
	return out
}

func (r RemoteHostCompatRule) matches(dev RemoteHostDeviceProfile) bool {
	if len(r.Roles) > 0 && !containsFold(r.Roles, dev.Role) {
		return false
	}
	if len(r.Platforms) > 0 && !containsFold(r.Platforms, dev.Platform) {
		return false
	}
	if len(r.Brands) > 0 && !containsFold(r.Brands, dev.Brand) {
		return false
	}
	if len(r.Models) > 0 && !containsFold(r.Models, dev.Model) {
		return false
	}
	if len(r.GPUPatterns) > 0 {
		gpu := strings.TrimSpace(dev.GPU)
		if gpu == "" {
			return false
		}
		matched := false
		for _, pat := range r.GPUPatterns {
			if re, err := regexp.Compile(pat); err == nil && re.MatchString(gpu) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func containsFold(list []string, target string) bool {
	target = strings.TrimSpace(target)
	for _, item := range list {
		if strings.EqualFold(strings.TrimSpace(item), target) {
			return true
		}
	}
	return false
}

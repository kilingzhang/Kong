package agentsvc

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"kong/internal/kongdb"
)

// ClaudeCLICompatibilityTier classifies an installed Claude CLI version against T3 Code's manifest policy.
const (
	ClaudeCompatRecommended = "recommended" // >= 2.1.301
	ClaudeCompatSupported   = "supported"   // >= 2.1.280
	ClaudeCompatGraceful    = "graceful"    // >= 2.1.111 < 2.1.280
	ClaudeCompatUnsupported = "unsupported" // < 2.1.111

	ClaudeMinRecommendedVersion = "2.1.301"
	ClaudeMinSupportedVersion   = "2.1.280"
	ClaudeMinGracefulVersion    = "2.1.111"

	claudeModelNewBadgeWindow = 7 * 24 * time.Hour
)

// ClaudeModelManifestCache stores an optional refreshed model-manifest.json overlay loaded from disk/remote.
type ClaudeModelManifestOverlay struct {
	UpdatedAt string        `json:"updated_at,omitempty"`
	Models    []ModelOption `json:"models,omitempty"`
}

var (
	claudeManifestMu       sync.RWMutex
	claudeManifestOverlay  *ClaudeModelManifestOverlay
	claudeDatedModelSuffix = regexp.MustCompile(`-\d{8}$`)
	claudeSemverRE         = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)
)

// BundledClaudeModelManifestUpdatedAt is the baseline timestamp of Kong's bundled Claude model manifest.
const BundledClaudeModelManifestUpdatedAt = "2026-11-23T00:00:00Z"

// LoadClaudeModelManifestFromDisk loads the optional `claude_model_manifest` overlay from `<stateDir>/kong.db`
// if newer than the bundled baseline (matching T3 Code's updatedAt monotonicity guard).
func LoadClaudeModelManifestFromDisk(stateDir string) {
	if strings.TrimSpace(stateDir) == "" {
		return
	}
	db, exists, err := kongdb.OpenExistingStateDir(stateDir)
	if err != nil || !exists {
		return
	}
	defer func() { _ = db.Close() }()
	var overlay ClaudeModelManifestOverlay
	if _, ok, err := db.GetConfigJSON("claude_model_manifest", &overlay); err != nil || !ok || len(overlay.Models) == 0 {
		return
	}
	if !isManifestNewer(overlay.UpdatedAt, BundledClaudeModelManifestUpdatedAt) {
		return
	}
	claudeManifestMu.Lock()
	claudeManifestOverlay = &overlay
	claudeManifestMu.Unlock()
}

func isManifestNewer(candidate, baseline string) bool {
	cTime, cErr := time.Parse(time.RFC3339, strings.TrimSpace(candidate))
	bTime, bErr := time.Parse(time.RFC3339, strings.TrimSpace(baseline))
	if cErr != nil || bErr != nil {
		return false
	}
	return cTime.After(bTime)
}

func isReleasedRecently(releasedAt string, now time.Time) bool {
	s := strings.TrimSpace(releasedAt)
	if s == "" {
		return false
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return false
	}
	if now.Before(t) {
		return false
	}
	return now.Sub(t) <= claudeModelNewBadgeWindow
}

// BuiltInClaudeModels returns Kong's full 14-model bundled Claude catalog aligned 1:1 with T3 Code's
// `model-manifest.json` (including profiles, effortMaps, context windows, ultracode, fastMode, thinking,
// minVersion gates, status current/legacy, releasedAt 7-day "new" badge, and aliases).
func BuiltInClaudeModels() []ModelOption {
	claudeManifestMu.RLock()
	overlay := claudeManifestOverlay
	claudeManifestMu.RUnlock()

	var base []ModelOption
	if overlay != nil && len(overlay.Models) > 0 {
		base = cloneModelOptions(overlay.Models)
	} else {
		base = bundledClaudeCatalogModels()
	}
	now := time.Now().UTC()
	for i := range base {
		if base[i].Badge == "" && isReleasedRecently(base[i].ReleasedAt, now) {
			base[i].Badge = "new"
		}
	}
	return base
}

func bundledClaudeCatalogModels() []ModelOption {
	effortsWithUltracode := []string{"low", "medium", "high", "xhigh", "max", "ultrathink"}
	effortsOpus47 := []string{"low", "medium", "high", "xhigh", "max", "ultrathink"}
	efforts46 := []string{"low", "medium", "high", "max", "ultrathink"}
	efforts45 := []string{"low", "medium", "high", "max"}
	effortsSonnet5 := []string{"low", "medium", "high", "xhigh", "max", "ultrathink"}
	modalities := []string{"text", "image"}
	cw200k1m := []string{"200k", "1m"}

	out := bundledClaudeOpusAndFableModels(effortsWithUltracode, effortsOpus47, efforts46, efforts45, modalities, cw200k1m)
	return append(out, bundledClaudeSonnetAndHaikuModels(effortsWithUltracode, effortsSonnet5, efforts46, modalities, cw200k1m)...)
}

func bundledClaudeOpusAndFableModels(effortsWithUltracode, effortsOpus47, efforts46, efforts45, modalities, cw200k1m []string) []ModelOption {
	return []ModelOption{
		{
			ID:                     "claude-opus-5-5",
			Model:                  "claude-opus-5-5",
			DisplayName:            "Claude Opus 5.5",
			IsDefault:              true,
			Status:                 "current",
			DefaultReasoningEffort: "medium",
			SupportedEfforts:       append([]string(nil), effortsWithUltracode...),
			EffortMap:              map[string]string{"ultracode": "xhigh", "ultrathink": ""},
			InputModalities:        append([]string(nil), modalities...),
			ServiceTiers:           []string{"standard", "fast"},
			FixedContextTokens:     1_000_000,
			SupportsUltracode:      true,
			MinCLIVersion:          "2.1.280",
			Aliases:                []string{"opus", "opus-5.5", "claude-opus-5.5"},
		},
		{
			ID:                     "claude-sonnet-5-5",
			Model:                  "claude-sonnet-5-5",
			DisplayName:            "Claude Sonnet 5.5",
			Status:                 "current",
			DefaultReasoningEffort: "high",
			SupportedEfforts:       append([]string(nil), effortsWithUltracode...),
			EffortMap:              map[string]string{"ultracode": "xhigh", "ultrathink": ""},
			InputModalities:        append([]string(nil), modalities...),
			ServiceTiers:           []string{"standard"},
			FixedContextTokens:     1_000_000,
			SupportsUltracode:      true,
			MinCLIVersion:          "2.1.284",
			Aliases:                []string{"sonnet", "sonnet-5.5", "claude-sonnet-5.5"},
		},
		{
			ID:                     "claude-fable-5-2",
			Model:                  "claude-fable-5-2",
			DisplayName:            "Claude Fable 5.2",
			Status:                 "current",
			DefaultReasoningEffort: "medium",
			SupportedEfforts:       append([]string(nil), effortsWithUltracode...),
			EffortMap:              map[string]string{"ultracode": "xhigh", "ultrathink": ""},
			InputModalities:        append([]string(nil), modalities...),
			ServiceTiers:           []string{"standard", "fast"},
			FixedContextTokens:     1_000_000,
			SupportsUltracode:      true,
			MinCLIVersion:          "2.1.321",
			Aliases:                []string{"fable", "fable-5.2", "claude-fable-5.2"},
		},
		{
			ID:                     "claude-fable-5-1",
			Model:                  "claude-fable-5-1",
			DisplayName:            "Claude Fable 5.1",
			Status:                 "legacy",
			DefaultReasoningEffort: "medium",
			SupportedEfforts:       append([]string(nil), effortsWithUltracode...),
			EffortMap:              map[string]string{"ultracode": "xhigh", "ultrathink": ""},
			InputModalities:        append([]string(nil), modalities...),
			ServiceTiers:           []string{"standard"},
			FixedContextTokens:     1_000_000,
			SupportsUltracode:      true,
			MinCLIVersion:          "2.1.257",
			Aliases:                []string{"fable-5.1", "claude-fable-5.1"},
		},
		{
			ID:                     "claude-fable-5",
			Model:                  "claude-fable-5",
			DisplayName:            "Claude Fable 5",
			Status:                 "legacy",
			DefaultReasoningEffort: "medium",
			SupportedEfforts:       append([]string(nil), effortsWithUltracode...),
			EffortMap:              map[string]string{"ultracode": "xhigh", "ultrathink": ""},
			InputModalities:        append([]string(nil), modalities...),
			ServiceTiers:           []string{"standard"},
			FixedContextTokens:     1_000_000,
			SupportsUltracode:      true,
			MinCLIVersion:          "2.1.169",
		},
		{
			ID:                     "claude-opus-5",
			Model:                  "claude-opus-5",
			DisplayName:            "Claude Opus 5",
			Status:                 "legacy",
			DefaultReasoningEffort: "high",
			SupportedEfforts:       append([]string(nil), effortsWithUltracode...),
			EffortMap:              map[string]string{"ultracode": "xhigh", "ultrathink": ""},
			InputModalities:        append([]string(nil), modalities...),
			ServiceTiers:           []string{"standard", "fast"},
			FixedContextTokens:     1_000_000,
			SupportsUltracode:      true,
			MinCLIVersion:          "2.1.219",
			Aliases:                []string{"opus-5", "claude-opus-5.0", "claude-opus-5-0"},
		},
		{
			ID:                     "claude-opus-4-8",
			Model:                  "claude-opus-4-8",
			DisplayName:            "Claude Opus 4.8",
			Status:                 "legacy",
			DefaultReasoningEffort: "high",
			SupportedEfforts:       append([]string(nil), effortsWithUltracode...),
			EffortMap:              map[string]string{"ultracode": "xhigh", "ultrathink": ""},
			InputModalities:        append([]string(nil), modalities...),
			ServiceTiers:           []string{"standard", "fast"},
			FixedContextTokens:     1_000_000,
			SupportsUltracode:      true,
			MinCLIVersion:          "2.1.154",
			Aliases:                []string{"opus-4.8", "claude-opus-4.8"},
		},
		{
			ID:                     "claude-opus-4-7",
			Model:                  "claude-opus-4-7",
			DisplayName:            "Claude Opus 4.7",
			Status:                 "legacy",
			DefaultReasoningEffort: "xhigh",
			SupportedEfforts:       append([]string(nil), effortsOpus47...),
			EffortMap:              map[string]string{"xhigh": "max", "ultrathink": ""},
			InputModalities:        append([]string(nil), modalities...),
			ServiceTiers:           []string{"standard", "fast"},
			FixedContextTokens:     1_000_000,
			MinCLIVersion:          "2.1.111",
			Aliases:                []string{"opus-4.7", "claude-opus-4.7"},
		},
		{
			ID:                     "claude-opus-4-6",
			Model:                  "claude-opus-4-6",
			DisplayName:            "Claude Opus 4.6",
			Status:                 "legacy",
			DefaultReasoningEffort: "high",
			SupportedEfforts:       append([]string(nil), efforts46...),
			EffortMap:              map[string]string{"ultrathink": ""},
			InputModalities:        append([]string(nil), modalities...),
			ServiceTiers:           []string{"standard", "fast"},
			ContextWindows:         append([]string(nil), cw200k1m...),
			DefaultContextWindow:   "1m",
			ModelSuffixes:          map[string]string{"1m": "[1m]"},
			Aliases:                []string{"opus-4.6", "claude-opus-4.6", "claude-opus-4-6-20251117"},
		},
		{
			ID:                     "claude-opus-4-5",
			Model:                  "claude-opus-4-5",
			DisplayName:            "Claude Opus 4.5",
			Status:                 "legacy",
			DefaultReasoningEffort: "high",
			SupportedEfforts:       append([]string(nil), efforts45...),
			InputModalities:        append([]string(nil), modalities...),
			ServiceTiers:           []string{"standard", "fast"},
			FixedContextTokens:     200_000,
		},
	}
}

func bundledClaudeSonnetAndHaikuModels(effortsWithUltracode, effortsSonnet5, efforts46, modalities, cw200k1m []string) []ModelOption {
	return []ModelOption{
		{
			ID:                     "claude-sonnet-5",
			Model:                  "claude-sonnet-5",
			DisplayName:            "Claude Sonnet 5",
			Status:                 "legacy",
			DefaultReasoningEffort: "high",
			SupportedEfforts:       append([]string(nil), effortsSonnet5...),
			EffortMap:              map[string]string{"ultrathink": ""},
			InputModalities:        append([]string(nil), modalities...),
			ServiceTiers:           []string{"standard"},
			FixedContextTokens:     1_000_000,
			Aliases:                []string{"sonnet-5", "claude-sonnet-5.0", "claude-sonnet-5-0"},
		},
		{
			ID:                     "claude-sonnet-4-6",
			Model:                  "claude-sonnet-4-6",
			DisplayName:            "Claude Sonnet 4.6",
			Status:                 "legacy",
			DefaultReasoningEffort: "high",
			SupportedEfforts:       append([]string(nil), efforts46...),
			EffortMap:              map[string]string{"max": "high", "ultrathink": ""},
			InputModalities:        append([]string(nil), modalities...),
			ServiceTiers:           []string{"standard"},
			ContextWindows:         append([]string(nil), cw200k1m...),
			DefaultContextWindow:   "200k",
			ModelSuffixes:          map[string]string{"1m": "[1m]"},
			Aliases:                []string{"sonnet-4.6", "claude-sonnet-4.6", "claude-sonnet-4-6-20251117"},
		},
		{
			ID:                     "claude-haiku-5-5",
			Model:                  "claude-haiku-5-5",
			DisplayName:            "Claude Haiku 5.5",
			Status:                 "current",
			ReleasedAt:             "2026-10-07",
			DefaultReasoningEffort: "medium",
			SupportedEfforts:       append([]string(nil), effortsWithUltracode...),
			EffortMap:              map[string]string{"ultracode": "xhigh", "ultrathink": ""},
			InputModalities:        append([]string(nil), modalities...),
			ServiceTiers:           []string{"standard"},
			FixedContextTokens:     1_000_000,
			SupportsUltracode:      true,
			MinCLIVersion:          "2.1.293",
			Aliases:                []string{"haiku", "haiku-5.5", "claude-haiku-5.5"},
		},
		{
			ID:                     "claude-haiku-4-5",
			Model:                  "claude-haiku-4-5",
			DisplayName:            "Claude Haiku 4.5",
			Status:                 "legacy",
			InputModalities:        append([]string(nil), modalities...),
			ServiceTiers:           []string{"standard"},
			FixedContextTokens:     200_000,
			SupportsThinkingToggle: true,
			Aliases:                []string{"haiku-4.5", "claude-haiku-4.5", "claude-haiku-4-5-20251001"},
		},
	}
}

func cloneModelOptions(in []ModelOption) []ModelOption {
	if len(in) == 0 {
		return nil
	}
	out := make([]ModelOption, len(in))
	for i, m := range in {
		cp := m
		cp.SupportedEfforts = append([]string(nil), m.SupportedEfforts...)
		cp.InputModalities = append([]string(nil), m.InputModalities...)
		if m.ServiceTiers != nil {
			cp.ServiceTiers = make([]string, len(m.ServiceTiers))
			copy(cp.ServiceTiers, m.ServiceTiers)
		}
		cp.ContextWindows = append([]string(nil), m.ContextWindows...)
		cp.Aliases = append([]string(nil), m.Aliases...)
		if len(m.EffortLabels) > 0 {
			cp.EffortLabels = make(map[string]string, len(m.EffortLabels))
			for k, v := range m.EffortLabels {
				cp.EffortLabels[k] = v
			}
		}
		if len(m.EffortMap) > 0 {
			cp.EffortMap = make(map[string]string, len(m.EffortMap))
			for k, v := range m.EffortMap {
				cp.EffortMap[k] = v
			}
		}
		if len(m.ModelSuffixes) > 0 {
			cp.ModelSuffixes = make(map[string]string, len(m.ModelSuffixes))
			for k, v := range m.ModelSuffixes {
				cp.ModelSuffixes[k] = v
			}
		}
		out[i] = cp
	}
	return out
}

// ParseClaudeSemver extracts (major, minor, patch) from a Claude CLI version string.
func ParseClaudeSemver(raw string) (major, minor, patch int, ok bool) {
	m := claudeSemverRE.FindStringSubmatch(strings.TrimSpace(raw))
	if len(m) != 4 {
		return 0, 0, 0, false
	}
	maj, e1 := strconv.Atoi(m[1])
	min, e2 := strconv.Atoi(m[2])
	pat, e3 := strconv.Atoi(m[3])
	if e1 != nil || e2 != nil || e3 != nil {
		return 0, 0, 0, false
	}
	return maj, min, pat, true
}

// CompareClaudeSemver compares two version strings. Returns -1 if a < b, 0 if equal, +1 if a > b.
func CompareClaudeSemver(a, b string) (int, bool) {
	aMaj, aMin, aPat, okA := ParseClaudeSemver(a)
	bMaj, bMin, bPat, okB := ParseClaudeSemver(b)
	if !okA || !okB {
		return 0, false
	}
	if aMaj != bMaj {
		if aMaj < bMaj {
			return -1, true
		}
		return 1, true
	}
	if aMin != bMin {
		if aMin < bMin {
			return -1, true
		}
		return 1, true
	}
	if aPat != bPat {
		if aPat < bPat {
			return -1, true
		}
		return 1, true
	}
	return 0, true
}

// EvaluateClaudeCLICompatibility classifies an installed Claude CLI version against T3 Code's manifest policy.
func EvaluateClaudeCLICompatibility(cliVersion string) string {
	if _, _, _, ok := ParseClaudeSemver(cliVersion); !ok {
		return ClaudeCompatSupported
	}
	if cmp, ok := CompareClaudeSemver(cliVersion, ClaudeMinRecommendedVersion); ok && cmp >= 0 {
		return ClaudeCompatRecommended
	}
	if cmp, ok := CompareClaudeSemver(cliVersion, ClaudeMinSupportedVersion); ok && cmp >= 0 {
		return ClaudeCompatSupported
	}
	if cmp, ok := CompareClaudeSemver(cliVersion, ClaudeMinGracefulVersion); ok && cmp >= 0 {
		return ClaudeCompatGraceful
	}
	return ClaudeCompatUnsupported
}

// ClaudeModelSupportedForVersion reports whether model m satisfies its minVersion / maxVersionExclusive gates.
func ClaudeModelSupportedForVersion(m ModelOption, cliVersion string) bool {
	if _, _, _, ok := ParseClaudeSemver(cliVersion); !ok {
		return true
	}
	if m.MinCLIVersion != "" {
		if cmp, ok := CompareClaudeSemver(cliVersion, m.MinCLIVersion); ok && cmp < 0 {
			return false
		}
	}
	if m.MaxCLIVersionExclusive != "" {
		if cmp, ok := CompareClaudeSemver(cliVersion, m.MaxCLIVersionExclusive); ok && cmp >= 0 {
			return false
		}
	}
	return true
}

// ResolveClaudeModelsForVersion filters the bundled Claude catalog by installed CLI version
// and guarantees one valid IsDefault entry.
func ResolveClaudeModelsForVersion(cliVersion string) []ModelOption {
	all := BuiltInClaudeModels()
	out := make([]ModelOption, 0, len(all))
	hasDefault := false
	for _, m := range all {
		if !ClaudeModelSupportedForVersion(m, cliVersion) {
			continue
		}
		if m.IsDefault {
			hasDefault = true
		}
		out = append(out, m)
	}
	if len(out) == 0 {
		return all
	}
	if !hasDefault {
		// Fall back to claude-opus-4-6 or first available model when Opus 5.5 is gated out on older CLIs.
		picked := false
		for i := range out {
			if out[i].Model == "claude-opus-4-6" {
				out[i].IsDefault = true
				picked = true
				break
			}
		}
		if !picked {
			out[0].IsDefault = true
		}
	}
	return out
}

// ResolveClaudeCatalogModel resolves a slug, alias, `[1m]`-suffixed model, or dated wire ID onto its
// canonical catalog ModelOption.
func ResolveClaudeCatalogModel(models []ModelOption, raw string) (ModelOption, bool) {
	if len(models) == 0 {
		models = BuiltInClaudeModels()
	}
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return ModelOption{}, false
	}
	if strings.HasSuffix(strings.ToLower(clean), "[1m]") {
		clean = strings.TrimSpace(clean[:len(clean)-4])
	}
	if m, ok := FindModelOption(models, clean); ok {
		return m, true
	}
	// Strip dated suffix (e.g., claude-opus-4-5-20251101 -> claude-opus-4-5) and retry.
	undated := claudeDatedModelSuffix.ReplaceAllString(clean, "")
	if undated != clean {
		if m, ok := FindModelOption(models, undated); ok {
			return m, true
		}
	}
	// Normalize dot notation (e.g., claude-opus-5.5 -> claude-opus-5-5).
	dotted := strings.ReplaceAll(strings.ToLower(undated), ".", "-")
	if dotted != strings.ToLower(undated) {
		if m, ok := FindModelOption(models, dotted); ok {
			return m, true
		}
	}
	return ModelOption{}, false
}

// ResolveClaudeReportedModelSlug normalizes a CLI-reported model ID (including dated IDs and `[1m]`
// suffixes) back to its canonical catalog slug when known.
func ResolveClaudeReportedModelSlug(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if m, ok := ResolveClaudeCatalogModel(BuiltInClaudeModels(), trimmed); ok {
		return m.Model
	}
	clean := trimmed
	if strings.HasSuffix(strings.ToLower(clean), "[1m]") {
		clean = strings.TrimSpace(clean[:len(clean)-4])
	}
	return claudeDatedModelSuffix.ReplaceAllString(clean, "")
}

// NormalizeClaudeEffortForModel maps UI/canonical effort values onto the wire CLI effort value
// and optional prompt-injected effort token (e.g. ultrathink) matching T3 Code ClaudeModelCatalog.
func NormalizeClaudeEffortForModel(model, effort string) (cliEffort string, promptEffort string) {
	eff := strings.ToLower(strings.TrimSpace(effort))
	if eff == "" || eff == "default" {
		return "", ""
	}
	if eff == "ultrathink" {
		return "", "ultrathink"
	}
	if eff == "ultracode" {
		return "xhigh", ""
	}
	// Consult catalog effortMap first (handles opus-4-7 xhigh->max, sonnet-4-6 max->high, etc.).
	if m, ok := ResolveClaudeCatalogModel(BuiltInClaudeModels(), model); ok && len(m.EffortMap) > 0 {
		if mapped, exists := m.EffortMap[eff]; exists {
			if mapped == "" {
				return "", eff
			}
			return mapped, ""
		}
	}
	lowModel := strings.ToLower(strings.TrimSpace(model))
	if strings.Contains(lowModel, "sonnet-4-6") && eff == "max" {
		return "high", ""
	}
	if strings.Contains(lowModel, "opus-4-7") && eff == "xhigh" {
		return "max", ""
	}
	return eff, ""
}

// ApplyClaudeContextWindowSuffix appends the model's context-window suffix (e.g. `[1m]`) when applicable,
// honoring per-model `ModelSuffixes`, selectable `ContextWindows`, and `DefaultContextWindow`
// (matching T3 Code resolveClaudeCatalogApiModelId). Never appends `[1m]` to fixed-1M models.
func ApplyClaudeContextWindowSuffix(wireModel, contextWindow string) string {
	m := strings.TrimSpace(wireModel)
	if m == "" {
		return ""
	}
	cw := strings.ToLower(strings.TrimSpace(contextWindow))
	if cw == "1000000" {
		cw = "1m"
	}
	if cat, ok := ResolveClaudeCatalogModel(BuiltInClaudeModels(), m); ok {
		// Fixed-context models (e.g. Opus 5.5 1M, Haiku 4.5 200k) never take a context suffix.
		if cat.FixedContextTokens > 0 && len(cat.ContextWindows) == 0 {
			return m
		}
		effCW := cw
		if effCW == "" {
			effCW = strings.ToLower(strings.TrimSpace(cat.DefaultContextWindow))
		}
		if effCW != "" && len(cat.ModelSuffixes) > 0 {
			if suffix, okS := cat.ModelSuffixes[effCW]; okS && suffix != "" {
				if !strings.HasSuffix(strings.ToLower(m), strings.ToLower(suffix)) {
					return m + suffix
				}
			}
		}
		return m
	}
	// Unknown / custom model: append `[1m]` only when explicitly requested.
	if cw == "1m" {
		if !strings.HasSuffix(strings.ToLower(m), "[1m]") {
			return m + "[1m]"
		}
	}
	return m
}

// ResolveClaudeEffectiveContextTokens returns the known context window token limit for a model + selection.
func ResolveClaudeEffectiveContextTokens(model, contextWindow string) int64 {
	cw := strings.ToLower(strings.TrimSpace(contextWindow))
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(model)), "[1m]") || cw == "1m" || cw == "1000000" {
		return 1_000_000
	}
	if cat, ok := ResolveClaudeCatalogModel(BuiltInClaudeModels(), model); ok {
		if cat.FixedContextTokens > 0 {
			return cat.FixedContextTokens
		}
		effCW := cw
		if effCW == "" {
			effCW = strings.ToLower(strings.TrimSpace(cat.DefaultContextWindow))
		}
		if effCW == "1m" {
			return 1_000_000
		}
		if effCW == "200k" {
			return 200_000
		}
	}
	return 0
}

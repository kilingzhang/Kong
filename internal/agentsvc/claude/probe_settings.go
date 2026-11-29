//go:build !ios && !android

package claude

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

func parseClaudeSettingsProbeResponse(raw json.RawMessage, out *agentproto.ClaudeCapabilitiesProbe) {
	var parsed struct {
		Effective map[string]any `json:"effective"`
		Sources   []struct {
			Settings map[string]any `json:"settings"`
		} `json:"sources"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return
	}
	extractSource := func(settings map[string]any) *agentproto.ClaudeSettingsEffortSource {
		if settings == nil {
			return nil
		}
		var src agentproto.ClaudeSettingsEffortSource
		if rawMax, ok := settings["maxEffortLevel"].(string); ok {
			lvl := strings.ToLower(strings.TrimSpace(rawMax))
			if claudeEffortRank[lvl] > 0 {
				src.TopLevelMax = lvl
				if out.GlobalMaxEffort == "" || claudeEffortRank[lvl] < claudeEffortRank[out.GlobalMaxEffort] {
					out.GlobalMaxEffort = lvl
				}
			}
		}
		if ms, ok := settings["modelSettings"].(map[string]any); ok {
			for modelKey, rawVal := range ms {
				mObj, okM := rawVal.(map[string]any)
				if !okM {
					continue
				}
				rawMax, _ := mObj["maxEffortLevel"].(string)
				lvl := strings.ToLower(strings.TrimSpace(rawMax))
				if claudeEffortRank[lvl] <= 0 {
					continue
				}
				if src.PerModelMax == nil {
					src.PerModelMax = make(map[string]string)
				}
				src.PerModelMax[modelKey] = lvl
				if out.EffortCaps == nil {
					out.EffortCaps = make(map[string]string)
				}
				if prev := out.EffortCaps[modelKey]; prev == "" || claudeEffortRank[lvl] < claudeEffortRank[prev] {
					out.EffortCaps[modelKey] = lvl
				}
			}
		}
		if src.TopLevelMax == "" && len(src.PerModelMax) == 0 {
			return nil
		}
		return &src
	}
	if len(parsed.Sources) > 0 {
		for _, src := range parsed.Sources {
			if extracted := extractSource(src.Settings); extracted != nil {
				out.EffortCapSources = append(out.EffortCapSources, *extracted)
			}
		}
	} else if extracted := extractSource(parsed.Effective); extracted != nil {
		out.EffortCapSources = append(out.EffortCapSources, *extracted)
	}
}

func claudeModelFamilyAlias(slug string) string {
	low := strings.ToLower(stripClaudeContextWindowSuffix(slug))
	for _, fam := range []string{"opus", "sonnet", "haiku", "fable"} {
		if low == fam || strings.Contains(low, "-"+fam+"-") || strings.HasPrefix(low, fam+"-") || strings.HasSuffix(low, "-"+fam) || strings.Contains(low, "claude-"+fam) {
			return fam
		}
	}
	return ""
}

// matchClaudeEffortCapForModel resolves per-model cap keys in `modelSettings` matching T3 Code
// capClaudeCatalogEffort: exact match -> stripped/canonical match -> family alias (opus/sonnet/haiku/fable)
// -> longest substring match (catching dated & Bedrock/Vertex model IDs).
func matchClaudeEffortCapForModel(modelSlug string, perModel map[string]string) string {
	if len(perModel) == 0 {
		return ""
	}
	cleanSlug := strings.ToLower(stripClaudeContextWindowSuffix(modelSlug))
	normSlug := strings.ToLower(normalizeClaudeReportedSlug(cleanSlug))
	family := claudeModelFamilyAlias(cleanSlug)

	if v := perModel[modelSlug]; v != "" {
		return v
	}
	bestCap := ""
	bestScore := 0
	for rawKey, capVal := range perModel {
		kClean := strings.ToLower(stripClaudeContextWindowSuffix(rawKey))
		kStripped := strings.ToLower(stripClaudeBackendDecoration(kClean))
		kNorm := strings.ToLower(normalizeClaudeReportedSlug(kStripped))
		score := 0
		switch {
		case kClean == cleanSlug || kStripped == cleanSlug:
			score = 1000
		case kNorm == normSlug && normSlug != "":
			score = 900
		case family != "" && (kClean == family || kStripped == family):
			score = 500
		case kNorm != "" && strings.Contains(cleanSlug, kNorm):
			score = 100 + len(kNorm)
		case normSlug != "" && strings.Contains(kStripped, normSlug):
			score = 100 + len(normSlug)
		}
		if score > bestScore {
			bestScore = score
			bestCap = capVal
		}
	}
	return bestCap
}

// resolveEffectiveClaudeEffortCap computes the lowest effort cap across settings sources,
// where a per-model cap within one source replaces that source's top-level cap (max = uncapped).
func resolveEffectiveClaudeEffortCap(modelSlug string, globalCap string, perModel map[string]string, sources []agentproto.ClaudeSettingsEffortSource) string {
	if len(sources) > 0 {
		best := ""
		bestRank := 0
		for _, src := range sources {
			srcCap := src.TopLevelMax
			if pm := matchClaudeEffortCapForModel(modelSlug, src.PerModelMax); pm != "" {
				// Per-model cap replaces this source's top-level cap (`max` = uncapped).
				srcCap = pm
			}
			r := claudeEffortRank[strings.ToLower(srcCap)]
			if r > 0 && r < claudeEffortRank["max"] {
				if bestRank == 0 || r < bestRank {
					bestRank = r
					best = strings.ToLower(srcCap)
				}
			}
		}
		return best
	}
	best := ""
	bestRank := 0
	if r := claudeEffortRank[strings.ToLower(globalCap)]; r > 0 && r < claudeEffortRank["max"] {
		best = strings.ToLower(globalCap)
		bestRank = r
	}
	if pm := matchClaudeEffortCapForModel(modelSlug, perModel); pm != "" {
		if r := claudeEffortRank[strings.ToLower(pm)]; r > 0 && (bestRank == 0 || r < bestRank) {
			best = strings.ToLower(pm)
		}
	}
	if best == "max" {
		return ""
	}
	return best
}

// applyClaudeEffortCaps matches T3 Code capClaudeCatalogEffort: keeps stored effort options valid
// by relabeling capped options in EffortLabels ("Max (capped to High)") rather than deleting them,
// skips custom models, uses the highest supported effort <= capRank, honors normalized sent effort
// (e.g. sonnet-4-6 max->high), and lowers DefaultReasoningEffort when it exceeds the cap.
func applyClaudeEffortCaps(models []agentproto.ModelOption, globalCap string, perModel map[string]string, sources ...agentproto.ClaudeSettingsEffortSource) []agentproto.ModelOption {
	if globalCap == "" && len(perModel) == 0 && len(sources) == 0 {
		return models
	}
	out := make([]agentproto.ModelOption, len(models))
	for i, m := range models {
		cp := m
		if m.IsCustom {
			out[i] = cp
			continue
		}
		effCap := resolveEffectiveClaudeEffortCap(m.Model, globalCap, perModel, sources)
		maxRank := claudeEffortRank[effCap]
		if maxRank > 0 && len(m.SupportedEfforts) > 0 {
			// Find the model's highest *supported* effort <= capRank (matching T3 Code ClaudeModelCatalog:503-511).
			highestAllowed := ""
			highestAllowedRank := 0
			for _, e := range m.SupportedEfforts {
				r := claudeEffortRank[strings.ToLower(e)]
				if r > 0 && r <= maxRank && r > highestAllowedRank {
					highestAllowedRank = r
					highestAllowed = e
				}
			}
			capDisplay := claudeEffortDisplayLabel(effCap)
			if highestAllowed != "" {
				capDisplay = claudeEffortDisplayLabel(highestAllowed)
			}
			labels := make(map[string]string)
			for k, v := range m.EffortLabels {
				labels[k] = v
			}
			for _, e := range m.SupportedEfforts {
				dispRank := claudeEffortRank[strings.ToLower(e)]
				sentEff, _ := agentproto.NormalizeClaudeEffortForModel(m.Model, e)
				sentRank := claudeEffortRank[strings.ToLower(sentEff)]
				if sentRank == 0 {
					sentRank = dispRank
				}
				// Only relabel when BOTH displayed rank and normalized sent rank exceed the cap!
				if dispRank > maxRank && sentRank > maxRank {
					labels[e] = claudeEffortDisplayLabel(e) + " (capped to " + capDisplay + ")"
				}
			}
			if len(labels) > 0 {
				cp.EffortLabels = labels
			}
			if highestAllowed != "" && claudeEffortRank[strings.ToLower(cp.DefaultReasoningEffort)] > maxRank {
				cp.DefaultReasoningEffort = highestAllowed
			}
		}
		out[i] = cp
	}
	return out
}

func mergeClaudeModels(probed []agentproto.ModelOption, customModels []string, globalCap string, perModel map[string]string, sources ...agentproto.ClaudeSettingsEffortSource) []agentproto.ModelOption {
	return mergeClaudeModelsForVersion(probed, customModels, "", globalCap, perModel, sources...)
}

func mergeClaudeModelsForVersion(probed []agentproto.ModelOption, customModels []string, cliVersion, globalCap string, perModel map[string]string, sources ...agentproto.ClaudeSettingsEffortSource) []agentproto.ModelOption {
	// Keep version-supported built-in catalog AND augment with probed models (updating probed
	// capabilities when matched, and appending unknown gateway/reported models).
	var base []agentproto.ModelOption
	if len(probed) > 0 {
		base = append(base, probed...)
		seenProbed := make(map[string]bool, len(probed)*2)
		for _, pm := range probed {
			seenProbed[strings.ToLower(pm.Model)] = true
			if norm := strings.ToLower(agentproto.ResolveClaudeReportedModelSlug(pm.Model)); norm != "" {
				seenProbed[norm] = true
			}
			for _, al := range pm.Aliases {
				seenProbed[strings.ToLower(al)] = true
			}
		}
		for _, bm := range agentproto.ResolveClaudeModelsForVersion(cliVersion) {
			if seenProbed[strings.ToLower(bm.Model)] {
				continue
			}
			// Only backfill built-in models that aren't already represented by probed models.
			if bm.Status == "current" {
				cp := bm
				cp.IsDefault = false
				base = append(base, cp)
				seenProbed[strings.ToLower(bm.Model)] = true
			}
		}
	} else {
		base = agentproto.ResolveClaudeModelsForVersion(cliVersion)
	}

	// Build lowercase custom model set and strip colliding aliases from built-in models (T3 Code scopeClaudeModelCatalog).
	customSet := make(map[string]bool, len(customModels))
	for _, rawCustom := range customModels {
		if slug := strings.TrimSpace(rawCustom); slug != "" {
			customSet[strings.ToLower(slug)] = true
		}
	}
	if len(customSet) > 0 {
		for i := range base {
			if len(base[i].Aliases) == 0 {
				continue
			}
			kept := base[i].Aliases[:0]
			for _, al := range base[i].Aliases {
				if !customSet[strings.ToLower(al)] {
					kept = append(kept, al)
				}
			}
			base[i].Aliases = kept
		}
	}

	seen := make(map[string]bool, len(base))
	for _, m := range base {
		seen[strings.ToLower(m.Model)] = true
	}
	for _, rawCustom := range customModels {
		slug := strings.TrimSpace(rawCustom)
		if slug == "" || seen[strings.ToLower(slug)] {
			continue
		}
		seen[strings.ToLower(slug)] = true
		base = append(base, agentproto.ModelOption{
			ID:                     slug,
			Model:                  slug,
			DisplayName:            slug,
			IsCustom:               true,
			DefaultReasoningEffort: "high",
			SupportedEfforts:       []string{"low", "medium", "high", "max"},
			InputModalities:        []string{"text", "image"},
			ServiceTiers:           []string{"standard"},
			SupportsThinkingToggle: true,
			SupportsUltracode:      true,
		})
	}
	return applyClaudeEffortCaps(base, globalCap, perModel, sources...)
}

func classifyClaudeSubscriptionLabel(subType string) string {
	norm := strings.NewReplacer(" ", "", "_", "", "-", "").Replace(strings.ToLower(strings.TrimSpace(subType)))
	switch norm {
	case "claudemaxsubscription", "claudemax5xsubscription", "max", "maxplan", "max5":
		return "Max"
	case "claudemax20xsubscription", "max20", "ultra":
		return "Ultra"
	case "claudeenterprisesubscription", "enterprise":
		return "Enterprise"
	case "claudeteamsubscription", "team":
		return "Team"
	case "claudeprosubscription", "pro":
		return "Pro"
	case "claudefreesubscription", "free":
		return "Free"
	case "":
		return ""
	default:
		trimmed := strings.TrimSpace(subType)
		if len(trimmed) == 1 {
			return strings.ToUpper(trimmed)
		}
		return strings.ToUpper(trimmed[:1]) + trimmed[1:]
	}
}

func classifyClaudeAuth(probe agentproto.ClaudeCapabilitiesProbe) (authStatus string, acct agentproto.AccountStatus, planLabel string) {
	planLabel = classifyClaudeSubscriptionLabel(probe.SubscriptionType)
	if probe.APIProvider != "" && probe.APIProvider != "firstParty" {
		label := probe.APIProvider
		if strings.EqualFold(probe.APIProvider, "bedrock") {
			label = "Amazon Bedrock"
		} else if strings.EqualFold(probe.APIProvider, "vertex") {
			label = "Google Vertex AI"
		}
		return agentproto.ClaudeAuthStatusAuthenticated, agentproto.AccountStatus{
			SignedIn:     true,
			AuthMode:     probe.APIProvider,
			AccountLabel: label,
		}, planLabel
	}
	if probe.CustomEndpoint != "" {
		return agentproto.ClaudeAuthStatusAuthenticated, agentproto.AccountStatus{
			SignedIn:     true,
			AuthMode:     "customEndpoint",
			AccountLabel: probe.CustomEndpoint,
		}, planLabel
	}
	hasAPIKey := probe.APIKeySource != "" && probe.APIKeySource != "none"
	normTok := strings.NewReplacer(" ", "", "_", "", "-", "").Replace(strings.ToLower(probe.TokenSource))
	isAPIKeyTok := normTok == "apikey" || normTok == "anthropicapikey" || normTok == "anthropicauthtoken"

	if probe.TokenSource == "none" && !hasAPIKey && probe.Email == "" && probe.SubscriptionType == "" {
		return agentproto.ClaudeAuthStatusUnauthenticated, agentproto.AccountStatus{SignedIn: false}, ""
	}
	if isAPIKeyTok || hasAPIKey {
		label := "Claude API Key"
		if probe.Email != "" {
			label = probe.Email
		}
		return agentproto.ClaudeAuthStatusAuthenticated, agentproto.AccountStatus{
			SignedIn:     true,
			AuthMode:     "apiKey",
			AccountLabel: label,
		}, planLabel
	}
	label := probe.Email
	if label == "" && planLabel != "" {
		label = "Claude " + planLabel
	}
	if label == "" {
		label = "Claude"
	}
	return agentproto.ClaudeAuthStatusAuthenticated, agentproto.AccountStatus{
		SignedIn:     true,
		AuthMode:     agentsvc.FirstNonEmptyString(probe.SubscriptionType, "oauth"),
		AccountLabel: label,
	}, planLabel
}

var (
	claudeCtxSuffixRE   = regexp.MustCompile(`\[[^\]]*\]$`)
	claudeBedrockPrefRE = regexp.MustCompile(`^(?:[a-z-]+\.)?anthropic\.`)
	claudeBedrockVerRE  = regexp.MustCompile(`-v\d+(?::\d+)?$`)
	claudeVertexDateRE  = regexp.MustCompile(`@[^@]*$`)
	claudeScopeTokenRE  = regexp.MustCompile(`[^a-z0-9]+`)
)

func stripClaudeContextWindowSuffix(value string) string {
	return strings.TrimSpace(claudeCtxSuffixRE.ReplaceAllString(strings.TrimSpace(value), ""))
}

// stripClaudeBackendDecoration strips Bedrock region/version prefixes and Vertex @date suffixes
// so canonical first-party slugs can map to backend-routed wire IDs.
func stripClaudeBackendDecoration(wireModel string) string {
	s := strings.TrimSpace(wireModel)
	if s == "" {
		return ""
	}
	s = claudeBedrockPrefRE.ReplaceAllString(s, "")
	s = claudeBedrockVerRE.ReplaceAllString(s, "")
	s = claudeVertexDateRE.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

func claudeClampPercent(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func claudeScopedWindow(displayName string, usedPercent float64, resetsAt string) kongproto.LimitWindow {
	tok := strings.Trim(claudeScopeTokenRE.ReplaceAllString(strings.ToLower(displayName), "_"), "_")
	return kongproto.LimitWindow{
		ID:                 "seven_day_" + tok,
		Kind:               kongproto.LimitWindowWeekly,
		Label:              "Weekly · " + displayName,
		WindowDurationMins: 7 * 24 * 60,
		UsedPercent:        claudeClampPercent(usedPercent),
		ResetsAt:           resetsAt,
	}
}

// parseClaudeUsageProbeResponse decodes `get_usage` (`skip_behaviors: true`) matching T3 Code claudeUsageLimits.ts.
func parseClaudeUsageProbeResponse(raw json.RawMessage, out *agentproto.ClaudeCapabilitiesProbe) {
	var resp struct {
		RateLimitsAvailable bool `json:"rate_limits_available"`
		RateLimits          *struct {
			FiveHour *struct {
				Utilization *float64 `json:"utilization"`
				ResetsAt    string   `json:"resets_at"`
			} `json:"five_hour"`
			SevenDay *struct {
				Utilization *float64 `json:"utilization"`
				ResetsAt    string   `json:"resets_at"`
			} `json:"seven_day"`
			ModelScoped []struct {
				DisplayName string   `json:"display_name"`
				Utilization *float64 `json:"utilization"`
				ResetsAt    string   `json:"resets_at"`
			} `json:"model_scoped"`
			Spend *struct {
				Enabled bool `json:"enabled"`
				Used    struct {
					AmountMinor float64 `json:"amount_minor"`
					Currency    string  `json:"currency"`
					Exponent    int     `json:"exponent"`
				} `json:"used"`
				Limit struct {
					AmountMinor float64 `json:"amount_minor"`
					Currency    string  `json:"currency"`
					Exponent    int     `json:"exponent"`
				} `json:"limit"`
			} `json:"spend"`
			ExtraUsage *struct {
				IsEnabled    bool     `json:"is_enabled"`
				UsedCredits  *float64 `json:"used_credits"`
				MonthlyLimit *float64 `json:"monthly_limit"`
				Utilization  *float64 `json:"utilization"`
			} `json:"extra_usage"`
		} `json:"rate_limits"`
	}
	if json.Unmarshal(raw, &resp) != nil {
		out.UnavailableReason = "probeFailed"
		return
	}
	if !resp.RateLimitsAvailable || resp.RateLimits == nil {
		out.UnavailableReason = "unsupported"
		return
	}
	rl := resp.RateLimits
	var windows []kongproto.LimitWindow
	if rl.FiveHour != nil && rl.FiveHour.Utilization != nil {
		windows = append(windows, kongproto.LimitWindow{
			ID:                 "five_hour",
			Kind:               kongproto.LimitWindowSession,
			Label:              "Session",
			WindowDurationMins: 5 * 60,
			UsedPercent:        claudeClampPercent(*rl.FiveHour.Utilization),
			ResetsAt:           strings.TrimSpace(rl.FiveHour.ResetsAt),
		})
	}
	if rl.SevenDay != nil && rl.SevenDay.Utilization != nil {
		windows = append(windows, kongproto.LimitWindow{
			ID:                 "seven_day",
			Kind:               kongproto.LimitWindowWeekly,
			Label:              "Weekly",
			WindowDurationMins: 7 * 24 * 60,
			UsedPercent:        claudeClampPercent(*rl.SevenDay.Utilization),
			ResetsAt:           strings.TrimSpace(rl.SevenDay.ResetsAt),
		})
	}
	for _, ms := range rl.ModelScoped {
		if strings.TrimSpace(ms.DisplayName) == "" || ms.Utilization == nil {
			continue
		}
		windows = append(windows, claudeScopedWindow(strings.TrimSpace(ms.DisplayName), *ms.Utilization, strings.TrimSpace(ms.ResetsAt)))
		if out.ScopedLimitName == "" {
			out.ScopedLimitName = strings.TrimSpace(ms.DisplayName)
		}
	}

	var spendPct *float64
	if rl.Spend != nil && rl.Spend.Enabled && strings.TrimSpace(rl.Spend.Used.Currency) != "" &&
		strings.TrimSpace(rl.Spend.Used.Currency) == strings.TrimSpace(rl.Spend.Limit.Currency) &&
		rl.Spend.Used.Exponent == rl.Spend.Limit.Exponent && rl.Spend.Limit.AmountMinor > 0 && rl.Spend.Used.AmountMinor >= 0 {
		pct := claudeClampPercent((rl.Spend.Used.AmountMinor / rl.Spend.Limit.AmountMinor) * 100)
		spendPct = &pct
	} else if rl.ExtraUsage != nil && rl.ExtraUsage.IsEnabled {
		if rl.ExtraUsage.UsedCredits != nil && rl.ExtraUsage.MonthlyLimit != nil && *rl.ExtraUsage.MonthlyLimit > 0 && *rl.ExtraUsage.UsedCredits >= 0 {
			pct := claudeClampPercent((*rl.ExtraUsage.UsedCredits / *rl.ExtraUsage.MonthlyLimit) * 100)
			spendPct = &pct
		} else if rl.ExtraUsage.Utilization != nil && *rl.ExtraUsage.Utilization >= 0 {
			pct := claudeClampPercent(*rl.ExtraUsage.Utilization)
			spendPct = &pct
		}
	}
	if spendPct != nil {
		windows = append(windows, kongproto.LimitWindow{
			ID:          "monthly_spend",
			Kind:        kongproto.LimitWindowKind("monthly"),
			Label:       "Monthly spend",
			UsedPercent: *spendPct,
		})
	}

	zeroCap := rl.ExtraUsage != nil && rl.ExtraUsage.IsEnabled && rl.ExtraUsage.MonthlyLimit != nil && *rl.ExtraUsage.MonthlyLimit == 0
	out.UsageLimits = &kongproto.ProviderAccountLimits{
		Driver:       kongproto.ProviderClaude,
		CheckedAt:    time.Now().UTC().Format(time.RFC3339),
		Windows:      windows,
		ZeroSpendCap: zeroCap,
	}
}

// ParseClaudeRateLimitEventWindow converts a streamed `rate_limit_event` payload (`utilization` in 0..1)
// into a LimitWindow update matching T3 Code's claudeRateLimitEventToUpdate.
func ParseClaudeRateLimitEventWindow(raw json.RawMessage, scopedLimitName string) (kongproto.LimitWindow, bool) {
	var ev struct {
		RateLimitInfo *struct {
			RateLimitType string   `json:"rateLimitType"`
			Utilization   *float64 `json:"utilization"`
			ResetsAt      *float64 `json:"resetsAt"`
		} `json:"rate_limit_info"`
	}
	if json.Unmarshal(raw, &ev) != nil || ev.RateLimitInfo == nil || ev.RateLimitInfo.Utilization == nil {
		return kongproto.LimitWindow{}, false
	}
	info := ev.RateLimitInfo
	pct := claudeClampPercent(*info.Utilization * 100)
	resetsAt := ""
	if info.ResetsAt != nil && *info.ResetsAt > 0 && !math.IsNaN(*info.ResetsAt) && !math.IsInf(*info.ResetsAt, 0) {
		resetsAt = time.Unix(int64(*info.ResetsAt), 0).UTC().Format(time.RFC3339)
	}
	switch strings.TrimSpace(info.RateLimitType) {
	case "five_hour":
		return kongproto.LimitWindow{
			ID:                 "five_hour",
			Kind:               kongproto.LimitWindowSession,
			Label:              "Session",
			WindowDurationMins: 5 * 60,
			UsedPercent:        pct,
			ResetsAt:           resetsAt,
		}, true
	case "seven_day":
		return kongproto.LimitWindow{
			ID:                 "seven_day",
			Kind:               kongproto.LimitWindowWeekly,
			Label:              "Weekly",
			WindowDurationMins: 7 * 24 * 60,
			UsedPercent:        pct,
			ResetsAt:           resetsAt,
		}, true
	case "seven_day_overage_included":
		if strings.TrimSpace(scopedLimitName) != "" {
			return claudeScopedWindow(strings.TrimSpace(scopedLimitName), pct, resetsAt), true
		}
	}
	return kongproto.LimitWindow{}, false
}

var (
	envChdirOnce      sync.Once
	envChdirSupported bool
	envChdirBin       string
)

// BuildEnvChdirTrampoline wraps a child launch in `/usr/bin/env -C <cwd> -- <cmd> <args...>`
// on Unix when `env -C` is supported (matching T3 Code envTrampoline), keeping stale NFS/FUSE
// mount `chdir`/`stat` calls off kongd's main goroutine.
func BuildEnvChdirTrampoline(command string, args []string, cwd string) (string, []string, bool) {
	if runtime.GOOS == "windows" || strings.TrimSpace(cwd) == "" {
		return command, args, false
	}
	envChdirOnce.Do(func() {
		bin, err := exec.LookPath("env")
		if err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if exec.CommandContext(ctx, bin, "-C", ".", "--", "true").Run() == nil {
			envChdirBin = bin
			envChdirSupported = true
		}
	})
	if !envChdirSupported || envChdirBin == "" {
		return command, args, false
	}
	outArgs := make([]string, 0, len(args)+4)
	outArgs = append(outArgs, "-C", cwd, "--", command)
	outArgs = append(outArgs, args...)
	return envChdirBin, outArgs, true
}

// ResolveClaudeUpdateRequiredModels returns non-legacy built-in models from the manifest whose
// `MinCLIVersion` exceeds the installed Claude CLI version (matching T3 Code ClaudeModelCatalog:326-345).
func ResolveClaudeUpdateRequiredModels(version string) []agentproto.ClaudeUpdateRequiredModel {
	v := strings.TrimSpace(version)
	if v == "" {
		return nil
	}
	var out []agentproto.ClaudeUpdateRequiredModel
	for _, m := range agentproto.BuiltInClaudeModels() {
		if m.MinCLIVersion == "" || strings.EqualFold(m.Status, "legacy") {
			continue
		}
		if agentsvc.CompareSemverStrings(v, m.MinCLIVersion) < 0 {
			out = append(out, agentproto.ClaudeUpdateRequiredModel{
				Slug:       m.Model,
				Name:       m.DisplayName,
				MinVersion: m.MinCLIVersion,
				Badge:      m.Badge,
			})
		}
	}
	return out
}

// FormatClaudeVersionUpgradeMessage builds a concise upgrade advisory when the local CLI is older
// than the minimum version required by newer Claude models (matching T3 Code ClaudeModelCatalog.ts).
func FormatClaudeVersionUpgradeMessage(version string) string {
	return FormatClaudeVersionUpgradeMessageForChannel(version, "", "")
}

// FormatClaudeVersionUpgradeMessageForChannel scopes upgrade guidance to the user's install channel
// (matching T3 Code ClaudeModelCatalog:352-378): picks the lowest unavailable minVersion, instructs
// `brew uninstall --cask claude-code && brew install --cask claude-code@latest` when Homebrew stable
// lags behind, and surfaces lagging non-Homebrew channel info when applicable.
func FormatClaudeVersionUpgradeMessageForChannel(version, installSource, channelLatest string) string {
	reqs := ResolveClaudeUpdateRequiredModels(version)
	if len(reqs) == 0 {
		return ""
	}
	lowest := reqs[0].MinVersion
	names := make([]string, 0, len(reqs))
	for _, r := range reqs {
		names = append(names, r.Name)
		if agentsvc.CompareSemverStrings(r.MinVersion, lowest) < 0 {
			lowest = r.MinVersion
		}
	}
	if channelLatest != "" && agentsvc.CompareSemverStrings(channelLatest, lowest) < 0 {
		if strings.EqualFold(installSource, agentproto.BinarySourceHomebrew) {
			return "Switch to `brew uninstall --cask claude-code && brew install --cask claude-code@latest` (v" + lowest + "+) to unlock " + strings.Join(names, ", ") + "."
		}
		return "Claude Code v" + lowest + "+ is required for " + strings.Join(names, ", ") + " (your current channel's latest is v" + channelLatest + ")."
	}
	return "Update Claude Code CLI to v" + lowest + "+ to unlock " + strings.Join(names, ", ") + "."
}

func claudeManagedDirectories() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{"/Library/Application Support/ClaudeCode"}
	case "windows":
		pd := os.Getenv("PROGRAMDATA")
		if pd == "" {
			pd = `C:\ProgramData`
		}
		pf := os.Getenv("PROGRAMFILES")
		if pf == "" {
			pf = `C:\Program Files`
		}
		first := filepath.Join(pd, "ClaudeCode")
		second := filepath.Join(pf, "ClaudeCode")
		if strings.EqualFold(second, first) {
			return []string{first}
		}
		return []string{first, second}
	default:
		return []string{"/etc/claude-code"}
	}
}

func claudeHasManagedMCPConfig() bool {
	for _, dir := range claudeManagedDirectories() {
		p := filepath.Join(dir, "managed-mcp.json")
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

func claudeSettingsFiles(configDir, cwd string) []string {
	var paths []string
	seen := make(map[string]bool)
	addPath := func(p string) {
		clean := filepath.Clean(p)
		if clean == "" || seen[clean] {
			return
		}
		seen[clean] = true
		paths = append(paths, clean)
	}
	if dir := strings.TrimSpace(configDir); dir != "" {
		addPath(filepath.Join(dir, "settings.json"))
		addPath(filepath.Join(dir, "remote-settings.json"))
	}
	if c := strings.TrimSpace(cwd); c != "" {
		addPath(filepath.Join(c, ".claude", "settings.json"))
		addPath(filepath.Join(c, ".claude", "settings.local.json"))
		if mainRoot := pathfmt.MainCheckoutRoot(c); mainRoot != "" && filepath.Clean(mainRoot) != filepath.Clean(c) {
			addPath(filepath.Join(mainRoot, ".claude", "settings.local.json"))
		}
	}
	for _, managedDir := range claudeManagedDirectories() {
		addPath(filepath.Join(managedDir, "managed-settings.json"))
		if dropIns, err := os.ReadDir(filepath.Join(managedDir, "managed-settings.d")); err == nil {
			var names []string
			for _, e := range dropIns {
				n := e.Name()
				if !e.IsDir() && strings.HasSuffix(n, ".json") && !strings.HasPrefix(n, ".") {
					names = append(names, n)
				}
			}
			sort.Strings(names)
			for _, n := range names {
				addPath(filepath.Join(managedDir, "managed-settings.d", n))
			}
		}
	}
	return paths
}

func stringifySettingsScalar(v any) (string, bool) {
	switch tv := v.(type) {
	case string:
		return tv, true
	case bool:
		return strconv.FormatBool(tv), true
	case float64:
		return strconv.FormatFloat(tv, 'f', -1, 64), true
	case int:
		return strconv.Itoa(tv), true
	case int64:
		return strconv.FormatInt(tv, 10), true
	case json.Number:
		return tv.String(), true
	default:
		return "", false
	}
}

func readClaudeSettingsEnvFiles(paths []string) map[string]string {
	out := make(map[string]string)
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var doc struct {
			Env map[string]any `json:"env"`
		}
		if pathfmt.UnmarshalLenientJSON(raw, &doc) != nil {
			continue
		}
		for k, rawVal := range doc.Env {
			ck := strings.TrimSpace(k)
			if ck == "" {
				continue
			}
			if s, ok := stringifySettingsScalar(rawVal); ok {
				out[ck] = s
			}
		}
	}
	return out
}

func claudeModelSettingsFingerprint(configDir, cwd string) string {
	type snapshot struct {
		AvailableModels any               `json:"availableModels,omitempty"`
		ModelOverrides  any               `json:"modelOverrides,omitempty"`
		Env             map[string]string `json:"env,omitempty"`
	}
	snap := snapshot{Env: make(map[string]string)}
	for _, p := range claudeSettingsFiles(configDir, cwd) {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var doc map[string]any
		if pathfmt.UnmarshalLenientJSON(raw, &doc) != nil || doc == nil {
			continue
		}
		if v, ok := doc["availableModels"]; ok {
			snap.AvailableModels = v
		}
		if v, ok := doc["modelOverrides"]; ok {
			snap.ModelOverrides = v
		}
		if envObj, ok := doc["env"].(map[string]any); ok {
			for k, rv := range envObj {
				ku := strings.ToUpper(strings.TrimSpace(k))
				if strings.HasPrefix(ku, "ANTHROPIC_") ||
					strings.HasPrefix(ku, "CLAUDE_CODE_USE_") ||
					strings.HasPrefix(ku, "AWS_") ||
					strings.HasPrefix(ku, "CLOUD_ML_") ||
					strings.HasPrefix(ku, "VERTEX_") {
					if s, okS := stringifySettingsScalar(rv); okS {
						snap.Env[ku] = s
					}
				}
			}
		}
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

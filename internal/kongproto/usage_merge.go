package kongproto

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// EnvSummaryInput pairs one connected Kong host with its usage summary.
type EnvSummaryInput struct {
	ServerID    string
	ServerLabel string
	Summary     Summary
}

// ContractMismatch records a host whose usage contract version is incompatible.
type ContractMismatch struct {
	ServerID        string
	ServerLabel     string
	ContractVersion int
	Reason          string // "serverBehind" or "clientBehind"
}

// MergedCategoryCost adds unsplit provider-reported cost to channel totals.
type MergedCategoryCost struct {
	Input      float64
	CacheRead  float64
	CacheWrite float64
	Output     float64
	Unsplit    float64
}

// MergedSpeedCost splits cost across standard, fast, and ultrafast speeds.
type MergedSpeedCost struct {
	Standard  float64
	Fast      float64
	Ultrafast float64
	Premium   float64
}

// MergedProviderTotal aggregates usage for one provider across hosts.
type MergedProviderTotal struct {
	Provider        ProviderKind
	Totals          TokenTotals
	CostUSD         float64
	CacheSavingsUSD float64
	Sessions        int
	Records         int
	UnpricedRecords int
	UnpricedTokens  int64
}

// MergedModelTotal aggregates usage for one (provider, model) pair.
type MergedModelTotal struct {
	Provider        ProviderKind
	Model           string
	Totals          TokenTotals
	CostUSD         float64
	CacheSavingsUSD float64
	CategoryCost    MergedCategoryCost
	SpeedCost       MergedSpeedCost
	Records         int
	UnpricedRecords int
	UnpricedTokens  int64
}

// IsCostUnknown reports whether every record for this model lacked pricing.
func (m MergedModelTotal) IsCostUnknown() bool {
	return m.Records > 0 && m.UnpricedRecords >= m.Records
}

// Per1MTokensUSD returns the effective blended price per 1M priced tokens.
func (m MergedModelTotal) Per1MTokensUSD() (float64, bool) {
	if m.IsCostUnknown() {
		return 0, false
	}
	pricedTokens := m.Totals.Total() - m.UnpricedTokens
	if pricedTokens <= 0 {
		return 0, false
	}
	return (m.CostUSD / float64(pricedTokens)) * 1_000_000.0, true
}

// CacheHitShare returns cachedInputTokens / totalPromptTokens in [0..1].
func (m MergedModelTotal) CacheHitShare() (float64, bool) {
	prompt := m.Totals.UncachedInputTokens + m.Totals.CachedInputTokens + m.Totals.CacheCreationTokens
	if prompt <= 0 {
		return 0, false
	}
	return float64(m.Totals.CachedInputTokens) / float64(prompt), true
}

// MergedPeriodProvider stores one provider's metrics inside a single day/hour period.
type MergedPeriodProvider struct {
	Totals  TokenTotals
	CostUSD float64
}

// MergedPeriodTotal stores all providers' totals for a single day or hour bucket.
type MergedPeriodTotal struct {
	PeriodKey  string // Day ("YYYY-MM-DD") or HourStart (RFC3339)
	Day        string
	HourStart  string
	Totals     TokenTotals
	CostUSD    float64
	ByProvider map[ProviderKind]MergedPeriodProvider
}

// MergedUsage holds deduplicated multi-host totals, series, and breakdowns.
type MergedUsage struct {
	Buckets            []UsageBucket
	Totals             TokenTotals
	CostUSD            float64
	CacheSavingsUSD    float64
	CategoryCost       MergedCategoryCost
	SpeedCost          MergedSpeedCost
	Sessions           int
	Records            int
	UnpricedRecords    int
	UnpricedTokens     int64
	UnpricedShare      float64
	Providers          map[ProviderKind]MergedProviderTotal
	ActiveProviders    []ProviderKind
	Models             []MergedModelTotal
	Periods            map[string]MergedPeriodTotal
	Warnings           []string
	DuplicateSources   []string
	ContractMismatches []ContractMismatch
}

func sourceFingerprintKey(fp SourceFingerprint) string {
	return fp.HostID + "\x00" + string(fp.Provider) + "\x00" + fp.ResolvedHomePath + "\x00" + fp.VolumeID
}

// MergeSummaries merges usage summaries across multiple hosts, deduplicating shared
// filesystem sources and respecting hidden providers and optional model filtering.
func MergeSummaries(envs []EnvSummaryInput, hiddenProviders map[ProviderKind]bool) MergedUsage {
	return mergeSummariesFiltered(envs, hiddenProviders, "", "")
}

// MergeModelSummary merges summaries filtered to a single (provider, model) pair.
func MergeModelSummary(envs []EnvSummaryInput, provider ProviderKind, model string) MergedUsage {
	return mergeSummariesFiltered(envs, nil, provider, model)
}

type mergedModelKey struct {
	provider ProviderKind
	model    string
}

func mergeSummariesFiltered(envs []EnvSummaryInput, hiddenProviders map[ProviderKind]bool, onlyProvider ProviderKind, onlyModel string) MergedUsage {
	out := MergedUsage{
		Providers: make(map[ProviderKind]MergedProviderTotal),
		Periods:   make(map[string]MergedPeriodTotal),
	}

	compatible := filterAndSortCompatibleMergeEnvs(envs, &out)
	ownedProvidersByEnv := claimOwnedUsageSources(compatible, hiddenProviders, onlyProvider, &out)

	// Collect owned source diagnostics and distinct sessions.
	for _, env := range compatible {
		ownedProvs := ownedProvidersByEnv[env.ServerID]
		for _, src := range env.Summary.Sources {
			if !ownedProvs[src.Fingerprint.Provider] {
				continue
			}
			// Only count sessions when not filtering to a single model.
			if onlyModel == "" {
				pt := out.Providers[src.Fingerprint.Provider]
				pt.Provider = src.Fingerprint.Provider
				pt.Sessions += src.DistinctSessions
				out.Providers[src.Fingerprint.Provider] = pt
				out.Sessions += src.DistinctSessions
			}
			if src.MalformedRecords > 0 || src.SkippedFiles > 0 || src.Status == SourceStatusPartial || src.Message != "" {
				if src.Message != "" {
					out.Warnings = append(out.Warnings, fmt.Sprintf("%s (%s): %s", env.ServerLabel, src.Fingerprint.Provider, src.Message))
				}
			}
		}
	}

	modelMap := make(map[mergedModelKey]*MergedModelTotal)
	seenProvider := make(map[ProviderKind]bool)

	for _, env := range compatible {
		ownedProvs := ownedProvidersByEnv[env.ServerID]
		for _, b := range env.Summary.Buckets {
			if hiddenProviders[b.Provider] {
				continue
			}
			// Include buckets if the provider has an owned source on this host (or if host reported no sources list).
			if len(env.Summary.Sources) > 0 && !ownedProvs[b.Provider] {
				continue
			}
			if onlyProvider != "" && b.Provider != onlyProvider {
				continue
			}
			if onlyModel != "" && b.Model != onlyModel {
				continue
			}
			accumulateMergedSummaryBucket(b, modelMap, seenProvider, &out)
		}
	}

	for _, prov := range AllProviders {
		if seenProvider[prov] {
			out.ActiveProviders = append(out.ActiveProviders, prov)
		}
	}

	out.Models = make([]MergedModelTotal, 0, len(modelMap))
	for _, mm := range modelMap {
		out.Models = append(out.Models, *mm)
	}
	sort.Slice(out.Models, func(i, j int) bool {
		aTok, bTok := out.Models[i].Totals.Total(), out.Models[j].Totals.Total()
		if aTok != bTok {
			return aTok > bTok
		}
		if math.Abs(out.Models[i].CostUSD-out.Models[j].CostUSD) > 1e-9 {
			return out.Models[i].CostUSD > out.Models[j].CostUSD
		}
		if out.Models[i].Provider != out.Models[j].Provider {
			return out.Models[i].Provider < out.Models[j].Provider
		}
		return out.Models[i].Model < out.Models[j].Model
	})

	if out.Records > 0 && out.UnpricedRecords > 0 {
		out.UnpricedShare = float64(out.UnpricedRecords) / float64(out.Records)
	}

	return out
}

func filterAndSortCompatibleMergeEnvs(envs []EnvSummaryInput, out *MergedUsage) []EnvSummaryInput {
	var compatible []EnvSummaryInput
	for _, env := range envs {
		v := env.Summary.ContractVersion
		if v < MergeCompatibleSince {
			out.ContractMismatches = append(out.ContractMismatches, ContractMismatch{
				ServerID:        env.ServerID,
				ServerLabel:     env.ServerLabel,
				ContractVersion: v,
				Reason:          "serverBehind",
			})
			continue
		}
		if v > ContractVersion {
			out.ContractMismatches = append(out.ContractMismatches, ContractMismatch{
				ServerID:        env.ServerID,
				ServerLabel:     env.ServerLabel,
				ContractVersion: v,
				Reason:          "clientBehind",
			})
			continue
		}
		compatible = append(compatible, env)
	}

	// Sort freshest ReadAt first, tie-break by ServerID so source claims are deterministic.
	sort.SliceStable(compatible, func(i, j int) bool {
		if compatible[i].Summary.ReadAt != compatible[j].Summary.ReadAt {
			return compatible[i].Summary.ReadAt > compatible[j].Summary.ReadAt
		}
		return compatible[i].ServerID < compatible[j].ServerID
	})
	return compatible
}

func claimOwnedUsageSources(
	compatible []EnvSummaryInput,
	hiddenProviders map[ProviderKind]bool,
	onlyProvider ProviderKind,
	out *MergedUsage,
) map[string]map[ProviderKind]bool {
	// Claim each (hostId, provider, resolvedHomePath, volumeId) source once across priorities ok -> partial -> failed.
	ownedSources := make(map[string]string) // fingerprintKey -> owner ServerID
	ownedProvidersByEnv := make(map[string]map[ProviderKind]bool)
	dupSet := make(map[string]bool)
	for _, status := range []SourceStatus{SourceStatusOK, SourceStatusPartial, SourceStatusFailed} {
		for _, env := range compatible {
			for _, src := range env.Summary.Sources {
				if src.Status != status {
					continue
				}
				if onlyProvider != "" && src.Fingerprint.Provider != onlyProvider {
					continue
				}
				if hiddenProviders[src.Fingerprint.Provider] {
					continue
				}
				fk := sourceFingerprintKey(src.Fingerprint)
				if owner, taken := ownedSources[fk]; taken {
					if owner != env.ServerID {
						dupLabel := fmt.Sprintf("%s: %s", env.ServerLabel, src.Fingerprint.ResolvedHomePath)
						if !dupSet[dupLabel] {
							dupSet[dupLabel] = true
							out.DuplicateSources = append(out.DuplicateSources, dupLabel)
						}
					}
					continue
				}
				ownedSources[fk] = env.ServerID
				if ownedProvidersByEnv[env.ServerID] == nil {
					ownedProvidersByEnv[env.ServerID] = make(map[ProviderKind]bool)
				}
				ownedProvidersByEnv[env.ServerID][src.Fingerprint.Provider] = true
			}
		}
	}
	return ownedProvidersByEnv
}

func accumulateMergedSummaryBucket(
	b UsageBucket,
	modelMap map[mergedModelKey]*MergedModelTotal,
	seenProvider map[ProviderKind]bool,
	out *MergedUsage,
) {
	out.Buckets = append(out.Buckets, b)
	out.Totals.Add(b.Totals)
	out.CostUSD += b.CostUSD
	out.CacheSavingsUSD += b.CacheSavingsUSD
	out.Records += b.Records
	out.UnpricedRecords += b.UnpricedRecords
	out.UnpricedTokens += b.UnpricedTokens

	var catIn, catCR, catCW, catOut float64
	if b.CategoryCostUSD != nil {
		catIn = b.CategoryCostUSD.Input
		catCR = b.CategoryCostUSD.CacheRead
		catCW = b.CategoryCostUSD.CacheWrite
		catOut = b.CategoryCostUSD.Output
	}
	unsplit := max(0, b.CostUSD-catIn-catCR-catCW-catOut)
	out.CategoryCost.Input += catIn
	out.CategoryCost.CacheRead += catCR
	out.CategoryCost.CacheWrite += catCW
	out.CategoryCost.Output += catOut
	out.CategoryCost.Unsplit += unsplit

	fast := b.FastCostUSD
	ultra := b.UltrafastCostUSD
	stdCost := max(0, b.CostUSD-fast-ultra)
	out.SpeedCost.Standard += stdCost
	out.SpeedCost.Fast += fast
	out.SpeedCost.Ultrafast += ultra
	out.SpeedCost.Premium += b.SpeedPremiumUSD

	pt := out.Providers[b.Provider]
	pt.Provider = b.Provider
	pt.Totals.Add(b.Totals)
	pt.CostUSD += b.CostUSD
	pt.CacheSavingsUSD += b.CacheSavingsUSD
	pt.Records += b.Records
	pt.UnpricedRecords += b.UnpricedRecords
	pt.UnpricedTokens += b.UnpricedTokens
	out.Providers[b.Provider] = pt
	seenProvider[b.Provider] = true

	mk := mergedModelKey{provider: b.Provider, model: b.Model}
	mm := modelMap[mk]
	if mm == nil {
		mm = &MergedModelTotal{Provider: b.Provider, Model: b.Model}
		modelMap[mk] = mm
	}
	mm.Totals.Add(b.Totals)
	mm.CostUSD += b.CostUSD
	mm.CacheSavingsUSD += b.CacheSavingsUSD
	mm.CategoryCost.Input += catIn
	mm.CategoryCost.CacheRead += catCR
	mm.CategoryCost.CacheWrite += catCW
	mm.CategoryCost.Output += catOut
	mm.CategoryCost.Unsplit += unsplit
	mm.SpeedCost.Standard += stdCost
	mm.SpeedCost.Fast += fast
	mm.SpeedCost.Ultrafast += ultra
	mm.SpeedCost.Premium += b.SpeedPremiumUSD
	mm.Records += b.Records
	mm.UnpricedRecords += b.UnpricedRecords
	mm.UnpricedTokens += b.UnpricedTokens

	pk := b.Day
	if b.HourStart != "" {
		pk = b.HourStart
	}
	per, ok := out.Periods[pk]
	if !ok {
		per = MergedPeriodTotal{
			PeriodKey:  pk,
			Day:        b.Day,
			HourStart:  b.HourStart,
			ByProvider: make(map[ProviderKind]MergedPeriodProvider),
		}
	}
	per.Totals.Add(b.Totals)
	per.CostUSD += b.CostUSD
	pp := per.ByProvider[b.Provider]
	pp.Totals.Add(b.Totals)
	pp.CostUSD += b.CostUSD
	per.ByProvider[b.Provider] = pp
	out.Periods[pk] = per
}

// RankProvidersByMetric sorts active providers descending by cost or tokens, keeping AllProviders order on ties.
func RankProvidersByMetric(merged MergedUsage, metric string) []MergedProviderTotal {
	orderIdx := make(map[ProviderKind]int, len(AllProviders))
	for i, p := range AllProviders {
		orderIdx[p] = i
	}
	out := make([]MergedProviderTotal, 0, len(merged.ActiveProviders))
	for _, p := range merged.ActiveProviders {
		if pt, ok := merged.Providers[p]; ok {
			out = append(out, pt)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if strings.EqualFold(metric, "tokens") {
			ti, tj := out[i].Totals.Total(), out[j].Totals.Total()
			if ti != tj {
				return ti > tj
			}
		} else {
			if math.Abs(out[i].CostUSD-out[j].CostUSD) > 1e-9 {
				return out[i].CostUSD > out[j].CostUSD
			}
			ti, tj := out[i].Totals.Total(), out[j].Totals.Total()
			if ti != tj {
				return ti > tj
			}
		}
		return orderIdx[out[i].Provider] < orderIdx[out[j].Provider]
	})
	return out
}

// SortModelsByMetric sorts model rows descending by selected metric (cost or tokens).
func SortModelsByMetric(models []MergedModelTotal, metric string) []MergedModelTotal {
	out := append([]MergedModelTotal(nil), models...)
	sort.Slice(out, func(i, j int) bool {
		if strings.EqualFold(metric, "cost") {
			ui, uj := out[i].IsCostUnknown(), out[j].IsCostUnknown()
			if ui != uj {
				return !ui
			}
			if !ui && math.Abs(out[i].CostUSD-out[j].CostUSD) > 1e-9 {
				return out[i].CostUSD > out[j].CostUSD
			}
		}
		ti, tj := out[i].Totals.Total(), out[j].Totals.Total()
		if ti != tj {
			return ti > tj
		}
		return out[i].Model < out[j].Model
	})
	return out
}

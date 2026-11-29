package usagesvc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"kong/internal/kongproto"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	litellmRatesURL       = "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"
	litellmRatesBackupURL = "https://api.github.com/repos/BerriAI/litellm/contents/model_prices_and_context_window.json"
	ratesCacheFilename    = "usage-model-rates.json"
	ratesTTL              = 24 * time.Hour
	ratesRefreshFloor     = 60 * time.Second
)

// TokenRates holds per-token USD prices across all prompt/output billing channels.
type TokenRates struct {
	InputCostPerToken           float64
	OutputCostPerToken          float64
	CacheReadCostPerToken       float64
	CacheCreationCostPerToken   float64
	CacheCreation1hCostPerToken float64
}

// SpeedRates extends TokenRates with fast and ultrafast speed tiers.
type SpeedRates struct {
	TokenRates
	Fast      *TokenRates
	Ultrafast *TokenRates
}

// ContextTier applies elevated rates when prompt tokens exceed ThresholdTokens.
type ContextTier struct {
	ThresholdTokens int64
	Rate            SpeedRates
}

// ModelRate holds base, speed-tiered, and context-tiered rates for one model.
type ModelRate struct {
	SpeedRates
	ContextTiers []ContextTier // sorted descending by ThresholdTokens
}

// RateTable maps normalized model keys to ModelRate entries.
type RateTable map[string]ModelRate

var firstPartyProviders = map[string]bool{
	"anthropic": true,
	"deepseek":  true,
	"gemini":    true,
	"meta":      true,
	"mistral":   true,
	"openai":    true,
	"xai":       true,
}

var unpriceableModels = map[string]bool{
	"<synthetic>": true,
	"synthetic":   true,
	"opus":        true,
	"sonnet":      true,
	"haiku":       true,
	"fable":       true,
}

var contextTierInputKeyRe = regexp.MustCompile(`^input_cost_per_token_above_(\d{1,7})k_tokens(?:_priority|_ultrafast)?$`)

// CreateOverrideRateTable converts user per-million-token overrides into a RateTable.
func CreateOverrideRateTable(overrides map[string]kongproto.ModelPriceOverride) RateTable {
	if len(overrides) == 0 {
		return nil
	}
	out := make(RateTable, len(overrides))
	for model, prices := range overrides {
		key := strings.TrimSpace(model)
		if key == "" {
			continue
		}
		in := max(0, prices.InputCostPerMillionTokens) / 1_000_000.0
		outRate := max(0, prices.OutputCostPerMillionTokens) / 1_000_000.0
		cacheRead := in
		if prices.CacheReadCostPerMillionTokens != nil {
			cacheRead = max(0, *prices.CacheReadCostPerMillionTokens) / 1_000_000.0
		}
		cacheWrite := in
		if prices.CacheWriteCostPerMillionTokens != nil {
			cacheWrite = max(0, *prices.CacheWriteCostPerMillionTokens) / 1_000_000.0
		}
		out[key] = ModelRate{
			SpeedRates: SpeedRates{
				TokenRates: TokenRates{
					InputCostPerToken:           in,
					OutputCostPerToken:          outRate,
					CacheReadCostPerToken:       cacheRead,
					CacheCreationCostPerToken:   cacheWrite,
					CacheCreation1hCostPerToken: cacheWrite,
				},
			},
		}
	}
	return out
}

func finiteNum(m map[string]any, key string) (float64, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return n, true
	case int64:
		return float64(n), true
	case int:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func readTokenRates(entry map[string]any, suffix string, standard *TokenRates, outputFallback *float64) (*TokenRates, bool) {
	input, ok := finiteNum(entry, "input_cost_per_token"+suffix)
	if !ok {
		return nil, false
	}
	output, ok := finiteNum(entry, "output_cost_per_token"+suffix)
	if !ok {
		if outputFallback == nil {
			return nil, false
		}
		output = *outputFallback
	}
	cacheRate := func(name string, getStd func(TokenRates) float64, fallback float64) float64 {
		if v, exists := finiteNum(entry, name+suffix); exists {
			return v
		}
		if standard != nil && standard.InputCostPerToken > 0 {
			return (getStd(*standard) / standard.InputCostPerToken) * input
		}
		return fallback
	}
	cc := cacheRate("cache_creation_input_token_cost", func(t TokenRates) float64 { return t.CacheCreationCostPerToken }, input)
	return &TokenRates{
		InputCostPerToken:           input,
		OutputCostPerToken:          output,
		CacheReadCostPerToken:       cacheRate("cache_read_input_token_cost", func(t TokenRates) float64 { return t.CacheReadCostPerToken }, input),
		CacheCreationCostPerToken:   cc,
		CacheCreation1hCostPerToken: cacheRate("cache_creation_input_token_cost_above_1hr", func(t TokenRates) float64 { return t.CacheCreation1hCostPerToken }, cc),
	}, true
}

func scaleTokenRates(r TokenRates, mul float64) *TokenRates {
	return &TokenRates{
		InputCostPerToken:           r.InputCostPerToken * mul,
		OutputCostPerToken:          r.OutputCostPerToken * mul,
		CacheReadCostPerToken:       r.CacheReadCostPerToken * mul,
		CacheCreationCostPerToken:   r.CacheCreationCostPerToken * mul,
		CacheCreation1hCostPerToken: r.CacheCreation1hCostPerToken * mul,
	}
}

func fastMultiplier(entry map[string]any) (float64, bool) {
	raw, ok := entry["provider_specific_entry"].(map[string]any)
	if !ok {
		return 0, false
	}
	f, ok := finiteNum(raw, "fast")
	if !ok || f <= 0 {
		return 0, false
	}
	return f, true
}

func readSpeedRates(entry map[string]any, standard TokenRates, suffix string) SpeedRates {
	var fast *TokenRates
	if mul, ok := fastMultiplier(entry); ok {
		fast = scaleTokenRates(standard, mul)
	} else if f, ok := readTokenRates(entry, suffix+"_priority", &standard, nil); ok {
		fast = f
	}
	var ultrafast *TokenRates
	if u, ok := readTokenRates(entry, suffix+"_ultrafast", &standard, nil); ok {
		ultrafast = u
	}
	return SpeedRates{
		TokenRates: standard,
		Fast:       fast,
		Ultrafast:  ultrafast,
	}
}

func readContextTiers(entry map[string]any, base TokenRates) []ContextTier {
	seen := make(map[string]int64)
	for k := range entry {
		m := contextTierInputKeyRe.FindStringSubmatch(k)
		if len(m) != 2 {
			continue
		}
		n, err := strconv.ParseInt(m[1], 10, 64)
		if err == nil && n > 0 {
			seen[m[1]] = n
		}
	}
	if len(seen) == 0 {
		return nil
	}
	tiers := make([]ContextTier, 0, len(seen))
	for rawThresh, kVal := range seen {
		suffix := "_above_" + rawThresh + "k_tokens"
		stdPtr, ok := readTokenRates(entry, suffix, &base, &base.OutputCostPerToken)
		std := base
		if ok && stdPtr != nil {
			std = *stdPtr
		}
		tiers = append(tiers, ContextTier{
			ThresholdTokens: kVal * 1_000,
			Rate:            readSpeedRates(entry, std, suffix),
		})
	}
	sort.Slice(tiers, func(i, j int) bool {
		return tiers[i].ThresholdTokens > tiers[j].ThresholdTokens
	})
	return tiers
}

func sameTokenRatesPtr(a, b *TokenRates) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func mergeSpeedRates(a, b SpeedRates) (SpeedRates, bool) {
	fast := a.Fast
	if fast == nil {
		fast = b.Fast
	}
	ultra := a.Ultrafast
	if ultra == nil {
		ultra = b.Ultrafast
	}
	bFast := b.Fast
	if bFast == nil {
		bFast = fast
	}
	bUltra := b.Ultrafast
	if bUltra == nil {
		bUltra = ultra
	}
	if a.TokenRates != b.TokenRates || !sameTokenRatesPtr(fast, bFast) || !sameTokenRatesPtr(ultra, bUltra) {
		return SpeedRates{}, false
	}
	return SpeedRates{
		TokenRates: a.TokenRates,
		Fast:       fast,
		Ultrafast:  ultra,
	}, true
}

func mergeContextTiers(a, b []ContextTier) ([]ContextTier, bool) {
	if len(a) == 0 {
		return b, true
	}
	if len(b) == 0 {
		return a, true
	}
	if len(a) != len(b) {
		return nil, false
	}
	out := make([]ContextTier, len(a))
	for i := range a {
		if a[i].ThresholdTokens != b[i].ThresholdTokens {
			return nil, false
		}
		sr, ok := mergeSpeedRates(a[i].Rate, b[i].Rate)
		if !ok {
			return nil, false
		}
		out[i] = ContextTier{ThresholdTokens: a[i].ThresholdTokens, Rate: sr}
	}
	return out, true
}

func mergeAliasRate(a, b ModelRate) (ModelRate, bool) {
	sr, ok := mergeSpeedRates(a.SpeedRates, b.SpeedRates)
	if !ok {
		return ModelRate{}, false
	}
	tiers, ok := mergeContextTiers(a.ContextTiers, b.ContextTiers)
	if !ok {
		return ModelRate{}, false
	}
	return ModelRate{SpeedRates: sr, ContextTiers: tiers}, true
}

// ParseLiteLLMRateTable parses LiteLLM's model_prices_and_context_window.json document.
func ParseLiteLLMRateTable(raw []byte) (RateTable, error) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	table := make(RateTable, len(doc))
	for name, val := range doc {
		entry, ok := val.(map[string]any)
		if !ok {
			continue
		}
		std, ok := readTokenRates(entry, "", nil, nil)
		if !ok || std == nil {
			continue
		}
		key := normalizeRateKey(name)
		if key == "" {
			continue
		}
		table[key] = ModelRate{
			SpeedRates:   readSpeedRates(entry, *std, ""),
			ContextTiers: readContextTiers(entry, *std),
		}
	}

	type aliasCandidate struct {
		rate       ModelRate
		valid      bool
		firstParty bool
		thirdParty []ModelRate
	}
	candidates := make(map[string]aliasCandidate)
	keys := make([]string, 0, len(table))
	for k := range table {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		rate := table[key]
		slash := strings.IndexByte(key, '/')
		alias := bedrockBaseModelName(key)
		if slash != -1 {
			alias = bareModelName(key)
		}
		if alias == "" || alias == key {
			continue
		}
		if _, exists := table[alias]; exists {
			continue
		}
		firstParty := slash != -1 && firstPartyProviders[key[:slash]]
		held, exists := candidates[alias]
		if !exists || (firstParty && !held.firstParty) {
			cand := aliasCandidate{rate: rate, valid: true, firstParty: firstParty}
			if !firstParty {
				cand.thirdParty = []ModelRate{rate}
			}
			candidates[alias] = cand
		} else if firstParty == held.firstParty {
			if !firstParty {
				held.thirdParty = append(held.thirdParty, rate)
			}
			if held.valid {
				merged, ok := mergeAliasRate(held.rate, rate)
				held.rate = merged
				held.valid = ok
			}
			candidates[alias] = held
		}
	}
	for alias, cand := range candidates {
		if cand.valid {
			table[alias] = cand.rate
		} else if !cand.firstParty && len(cand.thirdParty) > 0 {
			if picked, ok := pickConsensusThirdPartyRate(cand.thirdParty); ok {
				table[alias] = picked
			}
		}
	}
	return table, nil
}

// pickConsensusThirdPartyRate resolves a bare model alias when only third-party hosts
// exist in LiteLLM and their listed prices differ (e.g. open-weight models like DeepSeek).
// It prefers the most frequent positive (input, output) pair, breaking ties by median input rate.
func pickConsensusThirdPartyRate(rates []ModelRate) (ModelRate, bool) {
	positive := make([]ModelRate, 0, len(rates))
	for _, r := range rates {
		if r.InputCostPerToken > 0 && r.OutputCostPerToken > 0 {
			positive = append(positive, r)
		}
	}
	if len(positive) == 0 {
		return ModelRate{}, false
	}
	type pairKey struct {
		in  int64
		out int64
	}
	counts := make(map[pairKey]int, len(positive))
	bestCount := 0
	for _, r := range positive {
		k := pairKey{
			in:  int64(math.Round(r.InputCostPerToken * 1e12)),
			out: int64(math.Round(r.OutputCostPerToken * 1e12)),
		}
		counts[k]++
		if counts[k] > bestCount {
			bestCount = counts[k]
		}
	}
	pool := positive
	if bestCount > 1 {
		modePool := make([]ModelRate, 0, bestCount)
		for _, r := range positive {
			k := pairKey{
				in:  int64(math.Round(r.InputCostPerToken * 1e12)),
				out: int64(math.Round(r.OutputCostPerToken * 1e12)),
			}
			if counts[k] == bestCount {
				modePool = append(modePool, r)
			}
		}
		if len(modePool) > 0 {
			pool = modePool
		}
	}
	sort.Slice(pool, func(i, j int) bool {
		if pool[i].InputCostPerToken != pool[j].InputCostPerToken {
			return pool[i].InputCostPerToken < pool[j].InputCostPerToken
		}
		if pool[i].OutputCostPerToken != pool[j].OutputCostPerToken {
			return pool[i].OutputCostPerToken < pool[j].OutputCostPerToken
		}
		return pool[i].CacheReadCostPerToken < pool[j].CacheReadCostPerToken
	})
	return pool[len(pool)/2], true
}

func normalizeRateKey(model string) string {
	return strings.ToLower(strings.TrimSpace(model))
}

func bareModelName(key string) string {
	if idx := strings.LastIndexByte(key, '/'); idx != -1 {
		return key[idx+1:]
	}
	return key
}

func bedrockBaseModelName(key string) string {
	return strings.TrimPrefix(key, "anthropic.")
}

func stripVariantSuffix(key string) string {
	if idx := strings.IndexByte(key, '['); idx != -1 {
		return key[:idx]
	}
	return key
}

// LookupRate finds a model's rate entry, ignoring unpriceable placeholder names.
func LookupRate(table RateTable, model string) (ModelRate, bool) {
	if len(table) == 0 {
		return ModelRate{}, false
	}
	key := stripVariantSuffix(normalizeRateKey(model))
	bare := bareModelName(key)
	if bare == "" || unpriceableModels[bare] {
		return ModelRate{}, false
	}
	r, ok := table[key]
	if ok {
		return r, true
	}
	if bare != key {
		if r, ok := table[bare]; ok {
			return r, true
		}
	}
	return ModelRate{}, false
}

// IsUnlistedModel reports whether model looks priceable but is missing from table.
func IsUnlistedModel(table RateTable, model string) bool {
	bare := bareModelName(stripVariantSuffix(normalizeRateKey(model)))
	if bare == "" || unpriceableModels[bare] {
		return false
	}
	_, ok := LookupRate(table, model)
	return !ok
}

func ratesAt(rate ModelRate, speed kongproto.Speed, totals kongproto.TokenTotals) TokenRates {
	prompt := totals.UncachedInputTokens + totals.CachedInputTokens + totals.CacheCreationTokens
	var tier *SpeedRates
	for i := range rate.ContextTiers {
		if prompt > rate.ContextTiers[i].ThresholdTokens {
			tier = &rate.ContextTiers[i].Rate
			break
		}
	}
	base := rate.TokenRates
	if tier != nil {
		base = tier.TokenRates
	}
	if speed == kongproto.SpeedStandard {
		return base
	}
	if tier != nil {
		if speed == kongproto.SpeedFast && tier.Fast != nil {
			return *tier.Fast
		}
		if speed == kongproto.SpeedUltrafast && tier.Ultrafast != nil {
			return *tier.Ultrafast
		}
	}
	if speed == kongproto.SpeedFast && rate.Fast != nil {
		return *rate.Fast
	}
	if speed == kongproto.SpeedUltrafast && rate.Ultrafast != nil {
		return *rate.Ultrafast
	}
	return base
}

// PricedUsage holds computed USD cost and channel breakdown for one usage record.
type PricedUsage struct {
	CostUSD         float64
	CostSource      kongproto.CostSource
	CategoryCostUSD *kongproto.CategoryCost
	SpeedPremiumUSD float64
}

func costByCategory(totals kongproto.TokenTotals, cacheCreation1hTokens int64, rates TokenRates) kongproto.CategoryCost {
	oneHour := min(max(0, cacheCreation1hTokens), max(0, totals.CacheCreationTokens))
	fiveMin := max(0, totals.CacheCreationTokens) - oneHour
	return kongproto.CategoryCost{
		Input:      float64(max(0, totals.UncachedInputTokens)) * rates.InputCostPerToken,
		CacheRead:  float64(max(0, totals.CachedInputTokens)) * rates.CacheReadCostPerToken,
		CacheWrite: float64(fiveMin)*rates.CacheCreationCostPerToken + float64(oneHour)*rates.CacheCreation1hCostPerToken,
		Output:     float64(max(0, totals.OutputTokens)) * rates.OutputCostPerToken,
	}
}

func resolveRecordRate(table RateTable, rec UsageRecord) (ModelRate, bool) {
	if rec.RateModel != "" {
		if r, ok := LookupRate(table, rec.RateModel); ok {
			return r, true
		}
	}
	return LookupRate(table, rec.Model)
}

// PriceRecord evaluates USD cost using T3 Code's precedence:
// 1. User price overrides
// 2. Provider-reported costUSD (scaled across categories if list rate exists)
// 3. List rate table
// 4. Unpriced
func PriceRecord(table RateTable, rec UsageRecord, overrides RateTable) PricedUsage {
	trimmed := strings.TrimSpace(rec.Model)
	var rate ModelRate
	hasRate := false
	hasOverride := false
	if len(overrides) > 0 {
		if r, ok := overrides[trimmed]; ok {
			rate = r
			hasRate = true
			hasOverride = true
		}
	}
	var reported *float64
	if !hasOverride && rec.ReportedCostUSD != nil && !math.IsNaN(*rec.ReportedCostUSD) && !math.IsInf(*rec.ReportedCostUSD, 0) {
		v := max(0, *rec.ReportedCostUSD)
		reported = &v
	}
	if !hasRate {
		rate, hasRate = resolveRecordRate(table, rec)
	}
	if !hasRate {
		if reported != nil {
			return PricedUsage{CostUSD: *reported, CostSource: kongproto.CostSourceProviderReported}
		}
		return PricedUsage{CostSource: kongproto.CostSourceUnpriced}
	}

	activeRates := ratesAt(rate, rec.Speed, rec.Totals)
	listCat := costByCategory(rec.Totals, rec.CacheCreation1hTokens, activeRates)
	listCostUSD := listCat.Sum()
	if reported != nil && listCostUSD <= 0 {
		return PricedUsage{CostUSD: *reported, CostSource: kongproto.CostSourceProviderReported}
	}

	var premiumUSD float64
	if rec.Speed != kongproto.SpeedStandard {
		stdCat := costByCategory(rec.Totals, rec.CacheCreation1hTokens, ratesAt(rate, kongproto.SpeedStandard, rec.Totals))
		premiumUSD = listCostUSD - stdCat.Sum()
	}

	scale := 1.0
	costUSD := listCostUSD
	source := kongproto.CostSourceModelPriced
	if reported != nil {
		costUSD = *reported
		source = kongproto.CostSourceProviderReported
		scale = *reported / listCostUSD
	}
	cat := &kongproto.CategoryCost{
		Input:      listCat.Input * scale,
		CacheRead:  listCat.CacheRead * scale,
		CacheWrite: listCat.CacheWrite * scale,
		Output:     listCat.Output * scale,
	}
	return PricedUsage{
		CostUSD:         costUSD,
		CostSource:      source,
		CategoryCostUSD: cat,
		SpeedPremiumUSD: premiumUSD * scale,
	}
}

// CacheSavingsUSD computes USD saved from cached input tokens relative to uncached input pricing.
func CacheSavingsUSD(table RateTable, rec UsageRecord, overrides RateTable) float64 {
	trimmed := strings.TrimSpace(rec.Model)
	var rate ModelRate
	hasRate := false
	if len(overrides) > 0 {
		if r, ok := overrides[trimmed]; ok {
			rate = r
			hasRate = true
		}
	}
	if !hasRate {
		rate, hasRate = resolveRecordRate(table, rec)
	}
	if !hasRate || rec.Totals.CachedInputTokens <= 0 {
		return 0
	}
	rates := ratesAt(rate, rec.Speed, rec.Totals)
	diff := rates.InputCostPerToken - rates.CacheReadCostPerToken
	if diff <= 0 {
		return 0
	}
	return float64(rec.Totals.CachedInputTokens) * diff
}

// EstimateTokensCost evaluates USD cost and cache savings for aggregate token totals
// at a representative per-call prompt size so long-context tiers apply accurately
// without falsely triggering on cumulative multi-call token sums.
func EstimateTokensCost(table RateTable, model string, totals kongproto.TokenTotals, samplePromptTokens int64) (costUSD float64, cacheSavingsUSD float64, ok bool) {
	rate, found := LookupRate(table, model)
	if !found {
		return 0, 0, false
	}
	activeRates := ratesAt(rate, kongproto.SpeedStandard, kongproto.TokenTotals{UncachedInputTokens: max(0, samplePromptTokens)})
	costUSD = costByCategory(totals, 0, activeRates).Sum()
	if totals.CachedInputTokens > 0 {
		diff := activeRates.InputCostPerToken - activeRates.CacheReadCostPerToken
		if diff > 0 {
			cacheSavingsUSD = float64(totals.CachedInputTokens) * diff
		}
	}
	return costUSD, cacheSavingsUSD, true
}

type diskRatesDocument struct {
	FetchedAt string         `json:"fetchedAt"`
	Source    string         `json:"source"`
	Document  map[string]any `json:"document"`
}

func loadRatesFromDisk(path string) (RateTable, kongproto.UsagePricing, time.Time, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, kongproto.UsagePricing{}, time.Time{}, err
	}
	var envelope diskRatesDocument
	if err := json.Unmarshal(raw, &envelope); err == nil && len(envelope.Document) > 0 {
		docBytes, mErr := json.Marshal(envelope.Document)
		if mErr == nil {
			if tbl, pErr := ParseLiteLLMRateTable(docBytes); pErr == nil && len(tbl) > 0 {
				var fetched time.Time
				if t, tErr := time.Parse(time.RFC3339, envelope.FetchedAt); tErr == nil {
					fetched = t
				}
				src := envelope.Source
				if src == "" {
					src = "litellm"
				}
				return tbl, kongproto.UsagePricing{
					Status:      "cached",
					Source:      src,
					FetchedAt:   envelope.FetchedAt,
					KnownModels: len(tbl),
				}, fetched, nil
			}
		}
	}
	tbl, err := ParseLiteLLMRateTable(raw)
	if err != nil {
		return nil, kongproto.UsagePricing{}, time.Time{}, err
	}
	info, _ := os.Stat(path)
	var fetched time.Time
	fetchedStr := ""
	if info != nil {
		fetched = info.ModTime().UTC()
		fetchedStr = fetched.Format(time.RFC3339)
	}
	return tbl, kongproto.UsagePricing{
		Status:      "cached",
		Source:      "litellm",
		FetchedAt:   fetchedStr,
		KnownModels: len(tbl),
	}, fetched, nil
}

func fetchLiteLLMRates(ctx context.Context, client *http.Client) ([]byte, error) {
	if client == nil {
		client = &http.Client{Timeout: 12 * time.Second}
	}
	fetchOne := func(url string, accept string) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		req.Header.Set("User-Agent", "Kong-Usage/1.0")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, errors.New(resp.Status)
		}
		return io.ReadAll(io.LimitReader(resp.Body, 24*1024*1024))
	}
	raw, err := fetchOne(litellmRatesURL, "application/json")
	if err == nil {
		return raw, nil
	}
	rawBackup, err2 := fetchOne(litellmRatesBackupURL, "application/vnd.github.raw")
	if err2 == nil {
		return rawBackup, nil
	}
	return nil, err
}

type cachedEffectiveRates struct {
	path  string
	size  int64
	mtime int64
	table RateTable
}

var (
	effectiveRatesMu    sync.Mutex
	effectiveRatesCache cachedEffectiveRates
)

// LoadEffectiveRateTable returns the merged built-in + on-disk LiteLLM rate table for stateDir,
// cached by the disk file's size and mtime so callers can price live records at near-zero cost.
func LoadEffectiveRateTable(stateDir string) RateTable {
	base := builtinRates()
	dir := strings.TrimSpace(stateDir)
	if dir == "" {
		return base
	}
	diskPath := filepath.Join(dir, ratesCacheFilename)
	st, err := os.Stat(diskPath)
	if err != nil {
		return base
	}
	size := st.Size()
	mtime := st.ModTime().UnixNano()
	effectiveRatesMu.Lock()
	if effectiveRatesCache.path == diskPath && effectiveRatesCache.size == size && effectiveRatesCache.mtime == mtime && len(effectiveRatesCache.table) > 0 {
		tbl := effectiveRatesCache.table
		effectiveRatesMu.Unlock()
		return tbl
	}
	effectiveRatesMu.Unlock()

	if diskTbl, _, _, lErr := loadRatesFromDisk(diskPath); lErr == nil && len(diskTbl) > 0 {
		merged := mergeRateTables(base, diskTbl)
		effectiveRatesMu.Lock()
		effectiveRatesCache = cachedEffectiveRates{
			path:  diskPath,
			size:  size,
			mtime: mtime,
			table: merged,
		}
		effectiveRatesMu.Unlock()
		return merged
	}
	return base
}

func saveRatesToDisk(stateDir string, rawLiteLLM []byte, fetchedAt time.Time) error {
	if stateDir == "" {
		return nil
	}
	var doc map[string]any
	if err := json.Unmarshal(rawLiteLLM, &doc); err != nil {
		return err
	}
	out, err := json.Marshal(diskRatesDocument{
		FetchedAt: fetchedAt.UTC().Format(time.RFC3339),
		Source:    "litellm",
		Document:  doc,
	})
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(stateDir, ratesCacheFilename), out, 0o600)
}

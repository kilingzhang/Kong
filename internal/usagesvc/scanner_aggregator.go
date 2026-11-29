package usagesvc

import (
	"crypto/rand"
	"encoding/hex"
	"kong/internal/kongproto"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type aggregateConfig struct {
	loc            *time.Location
	sinceDay       string
	untilDay       string
	resolution     kongproto.Resolution
	sinceTimeMs    int64
	untilTimeMs    int64
	rates          RateTable
	priceOverrides RateTable
	modelAliases   map[string]string
	modelFilter    *kongproto.UsageModelFilter
}

type bucketKey struct {
	day       string
	hourStart string
	provider  kongproto.ProviderKind
	model     string
}

type mutableBucket struct {
	key              bucketKey
	totals           kongproto.TokenTotals
	costUSD          float64
	cacheSavingsUSD  float64
	categoryCost     *kongproto.CategoryCost
	fastCostUSD      float64
	ultrafastCostUSD float64
	speedPremiumUSD  float64
	records          int
	unpricedRecords  int
	unpricedTokens   int64
	providerReported int
	sessions         map[string]struct{}
}

type seenCopy struct {
	rec    UsageRecord
	bucket *mutableBucket
}

type aggregator struct {
	cfg          aggregateConfig
	seen         map[string]*seenCopy
	buckets      map[bucketKey]*mutableBucket
	hasDayStart  bool
	dayStartMs   int64
	hasDayEnd    bool
	dayEndExclMs int64
	hourDayCache map[int64]string
}

func newAggregator(cfg aggregateConfig) *aggregator {
	loc := cfg.loc
	if loc == nil {
		loc = time.UTC
	}
	var hasDayStart, hasDayEnd bool
	var dayStartMs, dayEndExclMs int64
	if cfg.sinceDay != "" {
		if t, err := time.ParseInLocation("2006-01-02", cfg.sinceDay, loc); err == nil {
			hasDayStart = true
			dayStartMs = t.UnixMilli()
		}
	}
	if cfg.untilDay != "" {
		if t, err := time.ParseInLocation("2006-01-02", cfg.untilDay, loc); err == nil {
			hasDayEnd = true
			dayEndExclMs = t.AddDate(0, 0, 1).UnixMilli()
		}
	}
	return &aggregator{
		cfg:          cfg,
		seen:         make(map[string]*seenCopy),
		buckets:      make(map[bucketKey]*mutableBucket),
		hasDayStart:  hasDayStart,
		dayStartMs:   dayStartMs,
		hasDayEnd:    hasDayEnd,
		dayEndExclMs: dayEndExclMs,
		hourDayCache: make(map[int64]string),
	}
}

func (a *aggregator) dayForTimestampMs(tsMs int64) string {
	loc := a.cfg.loc
	if loc == nil {
		loc = time.UTC
	}
	hourKey := tsMs / 3_600_000
	if tsMs < 0 && tsMs%3_600_000 != 0 {
		hourKey--
	}
	if cached, ok := a.hourDayCache[hourKey]; ok {
		if cached != "" {
			return cached
		}
		return time.UnixMilli(tsMs).In(loc).Format("2006-01-02")
	}
	startMs := hourKey * 3_600_000
	d0 := time.UnixMilli(startMs).In(loc).Format("2006-01-02")
	d1 := time.UnixMilli(startMs + 3_599_999).In(loc).Format("2006-01-02")
	if d0 == d1 {
		a.hourDayCache[hourKey] = d0
		return d0
	}
	a.hourDayCache[hourKey] = ""
	return time.UnixMilli(tsMs).In(loc).Format("2006-01-02")
}

func resolveModelAliases(aliases map[string]string) map[string]string {
	if len(aliases) == 0 {
		return nil
	}
	memo := make(map[string]*string, len(aliases))
	for model := range aliases {
		if _, done := memo[model]; done {
			continue
		}
		var path []string
		cur := model
		for {
			next, hasAlias := aliases[cur]
			if !hasAlias {
				term := cur
				for _, p := range path {
					t := term
					memo[p] = &t
				}
				break
			}
			if cached, seen := memo[cur]; seen {
				for _, p := range path {
					memo[p] = cached
				}
				break
			}
			memo[cur] = nil // cycle guard
			path = append(path, cur)
			cur = next
		}
	}
	out := make(map[string]string, len(aliases))
	for model, target := range memo {
		if target != nil {
			out[model] = *target
		}
	}
	return out
}

func (a *aggregator) mapModel(rec UsageRecord) UsageRecord {
	if len(a.cfg.modelAliases) == 0 {
		return rec
	}
	mapped, ok := a.cfg.modelAliases[rec.Model]
	if !ok || mapped == "" || mapped == rec.Model {
		return rec
	}
	cp := rec
	cp.Model = mapped
	if _, hasRate := LookupRate(a.cfg.rates, mapped); hasRate {
		cp.RateModel = ""
	} else if cp.Provider == kongproto.ProviderPi {
		if idx := strings.IndexByte(mapped, '/'); idx != -1 {
			cp.RateModel = mapped[idx+1:]
		}
	} else if cp.Provider == kongproto.ProviderAntigravity {
		if rm := antigravityRateModel(mapped); rm != mapped {
			cp.RateModel = rm
		} else {
			cp.RateModel = ""
		}
	} else if cp.Provider == kongproto.ProviderCursor {
		if rm := cursorRateModel(mapped); rm != mapped {
			cp.RateModel = rm
		} else {
			cp.RateModel = ""
		}
	} else {
		cp.RateModel = ""
	}
	return cp
}

func keepsUsageRecord(filter *kongproto.UsageModelFilter, provider kongproto.ProviderKind, rawModel string) bool {
	if filter == nil {
		return true
	}
	canonical := strings.ToLower(strings.TrimSpace(rawModel))
	matches := func(sel kongproto.UsageModelSelector) bool {
		if sel.Provider != "" && kongproto.ProviderKind(strings.TrimSpace(sel.Provider)) != provider {
			return false
		}
		return strings.ToLower(strings.TrimSpace(sel.Model)) == canonical
	}
	for _, ex := range filter.Exclude {
		if matches(ex) {
			return false
		}
	}
	if len(filter.Include) == 0 {
		return true
	}
	for _, inc := range filter.Include {
		if matches(inc) {
			return true
		}
	}
	return false
}

func mergeUsageCopies(held, copy UsageRecord) UsageRecord {
	out := held
	out.Totals.UncachedInputTokens = max(held.Totals.UncachedInputTokens, copy.Totals.UncachedInputTokens)
	out.Totals.CachedInputTokens = max(held.Totals.CachedInputTokens, copy.Totals.CachedInputTokens)
	out.Totals.CacheCreationTokens = max(held.Totals.CacheCreationTokens, copy.Totals.CacheCreationTokens)
	out.Totals.OutputTokens = max(held.Totals.OutputTokens, copy.Totals.OutputTokens)
	out.Totals.ReasoningTokens = max(held.Totals.ReasoningTokens, copy.Totals.ReasoningTokens)
	out.CacheCreation1hTokens = max(held.CacheCreation1hTokens, copy.CacheCreation1hTokens)
	if held.ReportedCostUSD == nil {
		out.ReportedCostUSD = copy.ReportedCostUSD
	} else if copy.ReportedCostUSD != nil {
		v := max(*held.ReportedCostUSD, *copy.ReportedCostUSD)
		out.ReportedCostUSD = &v
	}
	return out
}

func smallestGrokCopy(held, copy UsageRecord) UsageRecord {
	aTot := held.Totals.Total()
	bTot := copy.Totals.Total()
	if bTot < aTot {
		return copy
	}
	if bTot == aTot && copy.ReportedCostUSD != nil {
		if held.ReportedCostUSD == nil || *copy.ReportedCostUSD < *held.ReportedCostUSD {
			return copy
		}
	}
	return held
}

func (a *aggregator) bucketFor(rec UsageRecord) *mutableBucket {
	if a.cfg.resolution == kongproto.ResolutionHour {
		if rec.TimestampMs < a.cfg.sinceTimeMs || rec.TimestampMs >= a.cfg.untilTimeMs {
			return nil
		}
		day := a.dayForTimestampMs(rec.TimestampMs)
		hourIdx := (rec.TimestampMs - a.cfg.sinceTimeMs) / int64(time.Hour/time.Millisecond)
		hs := time.UnixMilli(a.cfg.sinceTimeMs).UTC().Add(time.Duration(hourIdx) * time.Hour).Format(time.RFC3339)
		k := bucketKey{day: day, hourStart: hs, provider: rec.Provider, model: rec.Model}
		if b, ok := a.buckets[k]; ok {
			return b
		}
		b := &mutableBucket{key: k, sessions: make(map[string]struct{})}
		a.buckets[k] = b
		return b
	}

	if (a.hasDayStart && rec.TimestampMs < a.dayStartMs) || (a.hasDayEnd && rec.TimestampMs >= a.dayEndExclMs) {
		return nil
	}
	day := a.dayForTimestampMs(rec.TimestampMs)
	if (a.cfg.sinceDay != "" && day < a.cfg.sinceDay) || (a.cfg.untilDay != "" && day > a.cfg.untilDay) {
		return nil
	}
	k := bucketKey{day: day, provider: rec.Provider, model: rec.Model}
	if b, ok := a.buckets[k]; ok {
		return b
	}
	b := &mutableBucket{key: k, sessions: make(map[string]struct{})}
	a.buckets[k] = b
	return b
}

func (a *aggregator) add(input UsageRecord) bool {
	if !keepsUsageRecord(a.cfg.modelFilter, input.Provider, input.Model) {
		return false
	}
	rec := a.mapModel(input)
	if rec.DedupeKey != "" {
		if held, ok := a.seen[rec.DedupeKey]; ok {
			if held.bucket != nil {
				if rec.Provider == kongproto.ProviderGrok {
					held.rec = smallestGrokCopy(held.rec, rec)
				} else {
					held.rec = mergeUsageCopies(held.rec, rec)
				}
			}
			return false
		}
	}
	b := a.bucketFor(rec)
	if rec.DedupeKey != "" {
		a.seen[rec.DedupeKey] = &seenCopy{rec: rec, bucket: b}
	}
	if b == nil {
		return false
	}
	if rec.DedupeKey == "" {
		a.accumulate(b, rec)
	}
	if rec.SessionID != "" {
		b.sessions[rec.SessionID] = struct{}{}
	}
	return true
}

func (a *aggregator) accumulate(b *mutableBucket, rec UsageRecord) {
	priced := PriceRecord(a.cfg.rates, rec, a.cfg.priceOverrides)
	b.totals.Add(rec.Totals)
	b.costUSD += priced.CostUSD
	if priced.CategoryCostUSD != nil {
		if b.categoryCost == nil {
			cp := *priced.CategoryCostUSD
			b.categoryCost = &cp
		} else {
			b.categoryCost.Add(*priced.CategoryCostUSD)
		}
	}
	switch rec.Speed {
	case kongproto.SpeedFast:
		b.fastCostUSD += priced.CostUSD
	case kongproto.SpeedUltrafast:
		b.ultrafastCostUSD += priced.CostUSD
	}
	b.speedPremiumUSD += priced.SpeedPremiumUSD
	b.cacheSavingsUSD += CacheSavingsUSD(a.cfg.rates, rec, a.cfg.priceOverrides)
	b.records++
	if priced.CostSource == kongproto.CostSourceUnpriced {
		b.unpricedRecords++
		b.unpricedTokens += rec.Totals.Total()
	}
	if priced.CostSource == kongproto.CostSourceProviderReported {
		b.providerReported++
	}
}

func (a *aggregator) finish() []kongproto.UsageBucket {
	for _, sc := range a.seen {
		if sc.bucket != nil {
			a.accumulate(sc.bucket, sc.rec)
		}
	}
	out := make([]kongproto.UsageBucket, 0, len(a.buckets))
	for _, b := range a.buckets {
		cs := kongproto.CostSourceModelPriced
		if b.records > 0 && b.unpricedRecords >= b.records {
			cs = kongproto.CostSourceUnpriced
		} else if b.providerReported > 0 {
			cs = kongproto.CostSourceProviderReported
		}
		out = append(out, kongproto.UsageBucket{
			Day:              b.key.day,
			HourStart:        b.key.hourStart,
			Provider:         b.key.provider,
			Model:            b.key.model,
			Totals:           b.totals,
			CostUSD:          b.costUSD,
			CacheSavingsUSD:  b.cacheSavingsUSD,
			CategoryCostUSD:  b.categoryCost,
			FastCostUSD:      b.fastCostUSD,
			UltrafastCostUSD: b.ultrafastCostUSD,
			SpeedPremiumUSD:  b.speedPremiumUSD,
			CostSource:       cs,
			Records:          b.records,
			UnpricedRecords:  b.unpricedRecords,
			UnpricedTokens:   b.unpricedTokens,
			Sessions:         len(b.sessions),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Day != out[j].Day {
			return out[i].Day < out[j].Day
		}
		if out[i].HourStart != out[j].HourStart {
			return out[i].HourStart < out[j].HourStart
		}
		if out[i].Provider != out[j].Provider {
			return out[i].Provider < out[j].Provider
		}
		return out[i].Model < out[j].Model
	})
	return out
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	tmp := filepath.Join(dir, "."+filepath.Base(path)+".tmp-"+hex.EncodeToString(rnd[:]))
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

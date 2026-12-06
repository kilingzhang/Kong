package kongproto

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"pgregory.net/rapid"
)

func propCheckFormatCount(t interface{ Fatalf(string, ...any) }, v int64) {
	got := FormatCount(v)
	if strings.ReplaceAll(got, ",", "") != strconv.FormatInt(v, 10) {
		t.Fatalf("FormatCount(%d) = %q does not spell the same number", v, got)
	}
	groups := strings.Split(strings.TrimPrefix(got, "-"), ",")
	for i, g := range groups {
		if (i == 0 && (len(g) < 1 || len(g) > 3)) || (i > 0 && len(g) != 3) {
			t.Fatalf("FormatCount(%d) = %q has a malformed digit group %q", v, got, g)
		}
	}
}

func propParseTokens(t interface{ Fatalf(string, ...any) }, s string) (number float64, unit string) {
	trimmed := strings.TrimPrefix(s, "-")
	unit = strings.TrimLeft(trimmed, "0123456789.")
	number, err := strconv.ParseFloat(strings.TrimSuffix(trimmed, unit), 64)
	if err != nil {
		t.Fatalf("FormatTokens produced %q, which has no leading number", s)
	}
	return number, unit
}

func propCheckFormatTokens(t interface{ Fatalf(string, ...any) }, v int64) {
	got := FormatTokens(v)
	if (v < 0) != strings.HasPrefix(got, "-") {
		t.Fatalf("FormatTokens(%d) = %q has the wrong sign", v, got)
	}
	number, unit := propParseTokens(t, got)
	scale, ok := map[string]float64{"": 1, "K": 1e3, "M": 1e6, "B": 1e9, "T": 1e12}[unit]
	if !ok {
		t.Fatalf("FormatTokens(%d) = %q uses the unknown unit %q", v, got, unit)
	}
	magnitude := math.Abs(float64(v))
	if magnitude < 1000 && number != magnitude {
		t.Fatalf("FormatTokens(%d) = %q, small values must be exact", v, got)
	}
	if diff := math.Abs(number*scale - magnitude); diff > magnitude*0.005+0.5 {
		t.Fatalf("FormatTokens(%d) = %q is off by %.0f (more than half a percent)", v, got, diff)
	}
	if magnitude < 999.5e12 && number >= 1000 {
		t.Fatalf("FormatTokens(%d) = %q shows four digits before a unit that has a larger neighbour", v, got)
	}
}

// Counts keep every digit and group them in threes; token figures stay within
// half a percent of the true value and never show "1000K"-style overflow.
// Both hold for every int64, including the two extremes.
func TestProp_CountAndTokenFormatting(t *testing.T) {
	gen := rapid.OneOf(rapid.Int64Range(-2000, 2000), rapid.Int64Range(990_000, 1_010_000), rapid.Int64(),
		rapid.Map(rapid.IntRange(0, 18), func(e int) int64 { return int64(math.Pow10(e)) - 1 }),
		rapid.Map(rapid.IntRange(3, 15), func(e int) int64 { return int64(math.Pow10(e)) - int64(math.Pow10(e-3))/2 }))
	rapid.Check(t, func(t *rapid.T) {
		v := gen.Draw(t, "value")
		propCheckFormatCount(t, v)
		propCheckFormatTokens(t, v)
	})
}

// Counterexample found by reading FormatCount and FormatTokens: both negate a
// negative input and recurse, and the smallest int64 negates to itself, so the
// call never returned and the process died with a stack overflow. A usage
// summary received from another device is enough to carry that number.
func TestFormattersHandleIntegerExtremes(t *testing.T) {
	for _, v := range []int64{math.MinInt64, math.MinInt64 + 1, -1, 0, 1, 999, 1000, 999_999, math.MaxInt64 - 1, math.MaxInt64} {
		propCheckFormatCount(t, v)
		propCheckFormatTokens(t, v)
	}
	if got := FormatCount(math.MinInt64); got != "-9,223,372,036,854,775,808" {
		t.Fatalf("FormatCount(MinInt64) = %q", got)
	}
	if got := FormatTokens(999_999); got != "1M" {
		t.Fatalf("FormatTokens(999999) = %q, want 1M", got)
	}
	if got := FormatUSD(math.Inf(1)); got != "$0.00" {
		t.Fatalf("FormatUSD(+Inf) = %q", got)
	}
}

// A masked address shows at most the first two characters of the name, never
// the whole name, keeps the domain, and stays valid text for any script.
func TestProp_MaskEmailHidesLocalPart(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		local := rapid.StringOfN(rapid.RuneFrom([]rune("abzAZ09._+-éß中日😀")), 1, 12, -1).Draw(t, "local")
		domain := rapid.SampledFrom([]string{"example.com", "例え.jp", "x.io"}).Draw(t, "domain")
		got := MaskEmail(propPadGen().Draw(t, "pad") + local + "@" + domain + " ")
		if !utf8.ValidString(got) {
			t.Fatalf("MaskEmail(%q@%s) = %q is not valid UTF-8", local, domain, got)
		}
		shown, rest, ok := strings.Cut(got, "***")
		if !ok || rest != "@"+domain {
			t.Fatalf("MaskEmail(%q@%s) = %q", local, domain, got)
		}
		runes := []rune(local)
		wantShown := 2
		if len(runes) <= 2 {
			wantShown = 1
		}
		if shown != string(runes[:wantShown]) {
			t.Fatalf("MaskEmail(%q@%s) shows %q, want the first %d characters", local, domain, shown, wantShown)
		}
		if len(runes) > 1 && strings.Contains(got, local+"@") {
			t.Fatalf("MaskEmail(%q@%s) = %q reveals the whole name", local, domain, got)
		}
	})
	if got := MaskEmail("é@example.com"); got != "é***@example.com" {
		t.Fatalf("MaskEmail of a one-character non-ASCII name = %q", got)
	}
	if got := MaskEmail("no-at-sign"); got != "no-at-sign" {
		t.Fatalf("MaskEmail without @ = %q", got)
	}
}

// Settings sent to a client never carry a hub management key, still say
// whether one is stored, and redacting or cloning never alters the original.
func TestProp_UsageSettingsRedactedDropsManagementKeys(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		cacheRead := rapid.Float64Range(0, 10).Draw(t, "cacheRead")
		settings := UsageSettings{
			RetentionDays:  rapid.IntRange(-1, 400).Draw(t, "retention"),
			PriceOverrides: map[string]ModelPriceOverride{"m": {InputCostPerMillionTokens: 1, CacheReadCostPerMillionTokens: &cacheRead}},
			ModelAliases:   map[string]string{"a": "b"},
			ModelFilter:    &UsageModelFilter{Include: []UsageModelSelector{{Model: "m"}}},
			LimitSources:   map[string]LimitSourceConfig{},
		}
		wantHasKey := map[string]bool{}
		for i := 0; i < rapid.IntRange(0, 4).Draw(t, "sources"); i++ {
			id := fmt.Sprintf("hub-%d", i)
			src := LimitSourceConfig{
				Kind: "cliproxy", URL: "https://hub.example",
				ManagementKey: rapid.SampledFrom([]string{"", "sk-secret-1", "sk-secret-2"}).Draw(t, "key"),
				HasKey:        rapid.Bool().Draw(t, "hasKey"),
				Enabled:       rapid.Bool().Draw(t, "enabled"),
			}
			settings.LimitSources[id] = src
			wantHasKey[id] = src.HasKey || src.ManagementKey != ""
		}
		before := propJSON(t, settings)

		redacted := settings.Redacted()
		if strings.Contains(propJSON(t, redacted), "sk-secret") {
			t.Fatalf("redacted settings still contain a management key: %s", propJSON(t, redacted))
		}
		for id, src := range redacted.LimitSources {
			if src.ManagementKey != "" || src.HasKey != wantHasKey[id] {
				t.Fatalf("redacted source %s = %+v, want HasKey=%v and no key", id, src, wantHasKey[id])
			}
		}
		if len(redacted.LimitSources) != len(settings.LimitSources) {
			t.Fatal("redaction changed the number of sources")
		}

		clone := settings.Clone()
		clone.ModelAliases["a"] = "changed"
		clone.ModelFilter.Include[0].Model = "changed"
		*clone.PriceOverrides["m"].CacheReadCostPerMillionTokens = -1
		for id := range clone.LimitSources {
			delete(clone.LimitSources, id)
		}
		if after := propJSON(t, settings); after != before {
			t.Fatalf("redacting or editing a clone changed the original:\n before %s\n after  %s", before, after)
		}
	})
}

type propUsageEnv struct {
	env       EnvSummaryInput
	providers []ProviderKind
}

func propUsageEnvGen(index int) *rapid.Generator[propUsageEnv] {
	providers := []ProviderKind{ProviderCodex, ProviderClaude, ProviderCursor}
	return rapid.Custom(func(t *rapid.T) propUsageEnv {
		out := propUsageEnv{env: EnvSummaryInput{
			ServerID:    fmt.Sprintf("server-%d", index),
			ServerLabel: fmt.Sprintf("Server %d", index),
			Summary: Summary{
				ContractVersion: rapid.SampledFrom([]int{MergeCompatibleSince - 1, MergeCompatibleSince, ContractVersion, ContractVersion, ContractVersion + 1}).Draw(t, "contract"),
				ReadAt:          fmt.Sprintf("2026-01-01T00:00:%02dZ", rapid.IntRange(0, 59).Draw(t, "readAt")),
			},
		}}
		for _, provider := range providers {
			if !rapid.Bool().Draw(t, "has-"+string(provider)) {
				continue
			}
			out.providers = append(out.providers, provider)
			// One source per provider and host: the disk the buckets were read from.
			out.env.Summary.Sources = append(out.env.Summary.Sources, UsageSource{
				Fingerprint: SourceFingerprint{
					HostID:           rapid.SampledFrom([]string{"host-a", "host-b", fmt.Sprintf("host-%d", index)}).Draw(t, "disk"),
					Provider:         provider,
					ResolvedHomePath: "/home/dev",
					VolumeID:         "vol-1",
				},
				Status:           rapid.SampledFrom([]SourceStatus{SourceStatusOK, SourceStatusOK, SourceStatusPartial, SourceStatusFailed, SourceStatusMissing}).Draw(t, "status"),
				DistinctSessions: rapid.IntRange(0, 9).Draw(t, "sessions"),
			})
			for b := 0; b < rapid.IntRange(0, 3).Draw(t, "buckets"); b++ {
				cents := rapid.IntRange(0, 500).Draw(t, "cents")
				records := rapid.IntRange(1, 20).Draw(t, "records")
				out.env.Summary.Buckets = append(out.env.Summary.Buckets, UsageBucket{
					Day:      rapid.SampledFrom([]string{"2026-01-01", "2026-01-02"}).Draw(t, "day"),
					Provider: provider,
					Model:    rapid.SampledFrom([]string{"model-x", "model-y"}).Draw(t, "model"),
					Totals: TokenTotals{
						UncachedInputTokens: rapid.Int64Range(0, 1_000_000).Draw(t, "in"),
						CachedInputTokens:   rapid.Int64Range(0, 1_000_000).Draw(t, "cached"),
						CacheCreationTokens: rapid.Int64Range(0, 1000).Draw(t, "created"),
						OutputTokens:        rapid.Int64Range(0, 100_000).Draw(t, "out"),
					},
					CostUSD:         float64(cents) / 100,
					Records:         records,
					UnpricedRecords: rapid.IntRange(0, records).Draw(t, "unpriced"),
				})
			}
		}
		return out
	})
}

func propSumBuckets(buckets []UsageBucket) (totals TokenTotals, cost float64, records int) {
	for _, b := range buckets {
		totals.Add(b.Totals)
		cost += b.CostUSD
		records += b.Records
	}
	return totals, cost, records
}

func propSameUsage(t interface{ Fatalf(string, ...any) }, what string, a, b MergedUsage) {
	if a.Totals != b.Totals || a.Records != b.Records || a.Sessions != b.Sessions || math.Abs(a.CostUSD-b.CostUSD) > 1e-6 {
		t.Fatalf("%s: totals %+v/$%.2f/%d records/%d sessions vs %+v/$%.2f/%d records/%d sessions",
			what, a.Totals, a.CostUSD, a.Records, a.Sessions, b.Totals, b.CostUSD, b.Records, b.Sessions)
	}
}

// Merged usage adds up: the grand total equals the sum of the buckets it kept,
// and the per-provider, per-model and per-period views each add up to the same
// total. Nothing is invented, the order hosts are listed in does not matter,
// hiding a provider removes exactly that provider, and a second server reading
// the same disk does not count that usage twice.
func TestProp_MergeSummariesConservesUsage(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		count := rapid.IntRange(1, 4).Draw(t, "hosts")
		var envs []EnvSummaryInput
		for i := 0; i < count; i++ {
			envs = append(envs, propUsageEnvGen(i).Draw(t, "env").env)
		}
		merged := MergeSummaries(envs, nil)

		totals, cost, records := propSumBuckets(merged.Buckets)
		if merged.Totals != totals || merged.Records != records || math.Abs(merged.CostUSD-cost) > 1e-6 {
			t.Fatalf("grand total %+v/$%.2f/%d differs from its buckets %+v/$%.2f/%d", merged.Totals, merged.CostUSD, merged.Records, totals, cost, records)
		}
		var byProvider, byModel, byPeriod TokenTotals
		for _, p := range merged.Providers {
			byProvider.Add(p.Totals)
		}
		for _, m := range merged.Models {
			byModel.Add(m.Totals)
		}
		for _, p := range merged.Periods {
			byPeriod.Add(p.Totals)
			var inPeriod TokenTotals
			for _, pp := range p.ByProvider {
				inPeriod.Add(pp.Totals)
			}
			if inPeriod != p.Totals {
				t.Fatalf("period %s: providers add up to %+v, period says %+v", p.PeriodKey, inPeriod, p.Totals)
			}
		}
		if byProvider != totals || byModel != totals || byPeriod != totals {
			t.Fatalf("views disagree: providers %+v, models %+v, periods %+v, total %+v", byProvider, byModel, byPeriod, totals)
		}

		available := map[string]int{}
		for _, env := range envs {
			if v := env.Summary.ContractVersion; v < MergeCompatibleSince || v > ContractVersion {
				continue
			}
			for _, b := range env.Summary.Buckets {
				available[fmt.Sprintf("%+v", b)]++
			}
		}
		for _, b := range merged.Buckets {
			key := fmt.Sprintf("%+v", b)
			if available[key] == 0 {
				t.Fatalf("merged usage contains a bucket no compatible host reported: %+v", b)
			}
			available[key]--
		}
		incompatible := 0
		for _, env := range envs {
			if v := env.Summary.ContractVersion; v < MergeCompatibleSince || v > ContractVersion {
				incompatible++
			}
		}
		if len(merged.ContractMismatches) != incompatible {
			t.Fatalf("%d contract mismatches reported for %d incompatible hosts", len(merged.ContractMismatches), incompatible)
		}

		propSameUsage(t, "host order", merged, MergeSummaries(rapid.Permutation(envs).Draw(t, "order"), nil))

		hidden := rapid.SampledFrom([]ProviderKind{ProviderCodex, ProviderClaude, ProviderCursor}).Draw(t, "hidden")
		without := MergeSummaries(envs, map[ProviderKind]bool{hidden: true})
		wantTotals := merged.Totals
		gone := merged.Providers[hidden].Totals
		wantTotals.UncachedInputTokens -= gone.UncachedInputTokens
		wantTotals.CachedInputTokens -= gone.CachedInputTokens
		wantTotals.CacheCreationTokens -= gone.CacheCreationTokens
		wantTotals.OutputTokens -= gone.OutputTokens
		if without.Totals != wantTotals {
			t.Fatalf("hiding %s: total %+v, want %+v", hidden, without.Totals, wantTotals)
		}
		if slices.ContainsFunc(without.Buckets, func(b UsageBucket) bool { return b.Provider == hidden }) {
			t.Fatalf("hidden provider %s still has buckets", hidden)
		}

		model := MergeModelSummary(envs, hidden, "model-x")
		var wantModel TokenTotals
		for _, m := range merged.Models {
			if m.Provider == hidden && m.Model == "model-x" {
				wantModel = m.Totals
			}
		}
		if model.Totals != wantModel {
			t.Fatalf("model view of %s/model-x = %+v, the full merge says %+v", hidden, model.Totals, wantModel)
		}

		twin := envs[rapid.IntRange(0, count-1).Draw(t, "twinOf")]
		twin.ServerID, twin.ServerLabel = "server-twin", "Twin"
		propSameUsage(t, "second server on the same disk", merged, MergeSummaries(append(slices.Clone(envs), twin), nil))
	})
}

func propLimitAccountGen(now time.Time) *rapid.Generator[HostLimitAccount] {
	return rapid.Custom(func(t *rapid.T) HostLimitAccount {
		driver := rapid.SampledFrom([]ProviderKind{ProviderCodex, ProviderClaude, ProviderCursor}).Draw(t, "driver")
		person := rapid.IntRange(0, 2).Draw(t, "person")
		used := rapid.OneOf(rapid.Float64Range(-20, 130), rapid.SampledFrom([]float64{0, 100, math.NaN(), math.Inf(1)}))
		reset := func(label string) string {
			return now.Add(time.Duration(rapid.IntRange(-600, 6000).Draw(t, label)) * time.Minute).UTC().Format(time.RFC3339)
		}
		acc := ProviderAccountLimits{
			Driver:     driver,
			AccountKey: fmt.Sprintf("%s-acct-%d", driver, person),
			Email:      fmt.Sprintf("person%d@example.com", person),
			PlanType:   rapid.SampledFrom([]string{"", "plus", "pro", "max"}).Draw(t, "plan"),
			CheckedAt:  now.Add(-time.Duration(rapid.IntRange(0, 3000).Draw(t, "checkedAgo")) * time.Millisecond).UTC().Format(time.RFC3339Nano),
		}
		acc.Windows = append(acc.Windows, LimitWindow{ID: "five_hour", Kind: LimitWindowSession, UsedPercent: used.Draw(t, "sessionUsed"), WindowDurationMins: 300, ResetsAt: reset("sessionReset")})
		if rapid.Bool().Draw(t, "weekly") {
			acc.Windows = append(acc.Windows, LimitWindow{ID: "seven_day", Kind: LimitWindowWeekly, UsedPercent: used.Draw(t, "weeklyUsed"), WindowDurationMins: 10080, ResetsAt: reset("weeklyReset")})
		}
		server := rapid.IntRange(0, 2).Draw(t, "server")
		return HostLimitAccount{ServerID: fmt.Sprintf("srv-%d", server), ServerLabel: fmt.Sprintf("Server %d", server), Account: acc}
	})
}

func propPoolShape(pools []LimitPool) []string {
	var shape []string
	for _, pool := range pools {
		line := fmt.Sprintf("%s accounts=%d", pool.Driver, len(pool.Accounts))
		for _, w := range pool.Windows {
			line += fmt.Sprintf(" %s:%d%%/%d", w.PoolKey, w.RemainingPercent, len(w.Segments))
		}
		shape = append(shape, line)
	}
	return shape
}

// Pooled limits show percentages a bar can draw (0 to 100, never NaN), the
// pooled figure lies between its accounts' figures, one account is counted once
// however many hosts report it, and reporting the same snapshot from one more
// host changes nothing on screen.
func TestProp_CollectLimitPoolsBoundsAndDedup(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	rapid.Check(t, func(t *rapid.T) {
		raw := rapid.SliceOfN(propLimitAccountGen(now), 1, 6).Draw(t, "accounts")
		pools := CollectLimitPools(raw, now)

		identities := map[string]bool{}
		for _, item := range raw {
			identities[string(item.Account.Driver)+"|"+item.Account.Email] = true
		}
		listed := 0
		for _, pool := range pools {
			listed += len(pool.Accounts)
			for _, w := range pool.Windows {
				if w.RemainingPercent < 0 || w.RemainingPercent > 100 || w.NextRefillPct < 0 || w.NextRefillPct > 100 {
					t.Fatalf("pool window %s out of range: %+v", w.PoolKey, w)
				}
				low, high := 100, 0
				for _, seg := range w.Segments {
					if math.IsNaN(seg.UsedPercent) || seg.UsedPercent < 0 || seg.UsedPercent > 100 ||
						seg.RemainingPercent < 0 || seg.RemainingPercent > 100 || seg.RefillPercent < 0 || seg.RefillPercent > 100 {
						t.Fatalf("segment out of range: %+v", seg)
					}
					if seg.Pace.Valid && (seg.Pace.ElapsedShare < 0 || seg.Pace.ElapsedShare > 1 || seg.Pace.PaceRemainingPercent < 0 || seg.Pace.PaceRemainingPercent > 100 || math.IsNaN(seg.Pace.Gap)) {
						t.Fatalf("segment pace out of range: %+v", seg.Pace)
					}
					low, high = min(low, seg.RemainingPercent), max(high, seg.RemainingPercent)
				}
				if len(w.Segments) > 0 && (w.RemainingPercent < low-1 || w.RemainingPercent > high+1) {
					t.Fatalf("pooled %d%% lies outside its accounts' range [%d, %d]", w.RemainingPercent, low, high)
				}
			}
		}
		if listed != len(identities) {
			t.Fatalf("%d accounts listed for %d distinct sign-ins", listed, len(identities))
		}

		echo := raw[rapid.IntRange(0, len(raw)-1).Draw(t, "echoOf")]
		echo.ServerID, echo.ServerLabel = "srv-echo", "Echo"
		withEcho := CollectLimitPools(append(slices.Clone(raw), echo), now)
		if a, b := propPoolShape(pools), propPoolShape(withEcho); !slices.Equal(a, b) {
			t.Fatalf("the same snapshot from one more host changed the pools:\n %q\n %q", a, b)
		}
	})
}

// Percent and pace helpers stay inside their documented ranges for any input,
// and a credit balance keeps its value once normalised.
func TestProp_PercentPaceAndCreditsBounds(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	anyFloat := rapid.OneOf(rapid.Float64(), rapid.Float64Range(-10, 110), rapid.SampledFrom([]float64{math.NaN(), math.Inf(1), math.Inf(-1), 0}))
	rapid.Check(t, func(t *rapid.T) {
		v := anyFloat.Draw(t, "percent")
		if c := ClampPercent(v); math.IsNaN(c) || c < 0 || c > 100 || (v >= 0 && v <= 100 && c != v) {
			t.Fatalf("ClampPercent(%v) = %v", v, c)
		}
		mins := rapid.OneOf(rapid.Int64Range(-5, 20000), rapid.Int64()).Draw(t, "mins")
		resets := rapid.OneOf(
			rapid.Map(rapid.IntRange(-100000, 100000), func(m int) string { return now.Add(time.Duration(m) * time.Minute).Format(time.RFC3339) }),
			rapid.SampledFrom([]string{"", "soon", "2026-06-01T12:00:00.5Z", "9999-12-31T23:59:59Z", "0001-01-01T00:00:00Z"}),
		).Draw(t, "resets")
		pace := ComputePace(v, mins, resets, now)
		if pace.Valid {
			if pace.ElapsedShare < 0 || pace.ElapsedShare > 1 || pace.PaceRemainingPercent < 0 || pace.PaceRemainingPercent > 100 ||
				math.IsNaN(pace.Gap) || pace.Gap < -100 || pace.Gap > 100 {
				t.Fatalf("ComputePace(%v, %d, %q) = %+v", v, mins, resets, pace)
			}
			want := PaceOn
			if pace.Gap > 5 {
				want = PaceAhead
			} else if pace.Gap < -5 {
				want = PaceUnder
			}
			if pace.Direction != want {
				t.Fatalf("gap %.1f reported as %q", pace.Gap, pace.Direction)
			}
		} else if pace != (PaceInfo{}) {
			t.Fatalf("invalid pace carries data: %+v", pace)
		}

		cents := rapid.Int64Range(-1_000_000, 100_000_000_000).Draw(t, "cents")
		raw := strconv.FormatFloat(float64(cents)/100+rapid.Float64Range(0, 0.004).Draw(t, "dust"), 'f', -1, 64)
		norm := NormalizeCreditsBalance(" " + raw + " ")
		if again := NormalizeCreditsBalance(norm); again != norm {
			t.Fatalf("NormalizeCreditsBalance(%q) = %q, then %q", raw, norm, again)
		}
		value, err := strconv.ParseFloat(norm, 64)
		if err != nil || value < 0 || math.Abs(value-math.Max(0, float64(cents)/100)) > 0.0051 {
			t.Fatalf("NormalizeCreditsBalance(%q) = %q moved the balance", raw, norm)
		}
		shown := FormatCreditsBalance(raw)
		back, err := strconv.ParseFloat(strings.ReplaceAll(shown, ",", ""), 64)
		if err != nil || math.Abs(back-value) > 0.0051 {
			t.Fatalf("FormatCreditsBalance(%q) = %q does not show the balance %v", raw, shown, value)
		}
		if parsePositiveCredits(raw) != (value > 0) {
			t.Fatalf("parsePositiveCredits(%q) disagrees with the displayed balance %q", raw, norm)
		}
	})
}

// A reporting window lists exactly the days it was asked for, ends on today's
// date in the chosen time zone, and the one-day view always has 24 hourly
// slots, whatever the time zone or time of day.
func TestProp_MakeWindowEnumeratesRequestedSpan(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		offset := rapid.IntRange(-12*60, 14*60).Draw(t, "offsetMinutes")
		loc := time.FixedZone("test", offset*60)
		now := time.Unix(rapid.Int64Range(946684800, 4102444800).Draw(t, "now"), int64(rapid.IntRange(0, 999_999_999).Draw(t, "nanos")))
		days := rapid.OneOf(rapid.IntRange(2, 120), rapid.IntRange(2, 730)).Draw(t, "days")

		w := MakeWindow(days, now, loc)
		list := EnumerateDays(w.SinceDay, w.UntilDay)
		if len(list) != days || w.Resolution != ResolutionDay {
			t.Fatalf("MakeWindow(%d) covers %d days (%s..%s)", days, len(list), w.SinceDay, w.UntilDay)
		}
		if today := now.In(loc).Format("2006-01-02"); w.UntilDay != today || list[len(list)-1] != today || list[0] != w.SinceDay {
			t.Fatalf("window %s..%s does not end today (%s)", w.SinceDay, w.UntilDay, today)
		}
		if !slices.IsSorted(list) || len(slices.Compact(slices.Clone(list))) != len(list) {
			t.Fatalf("days are not strictly increasing: %v", list)
		}

		hourly := MakeWindow(1, now, loc)
		slots := EnumerateHourStarts(hourly.SinceTime, hourly.UntilTime)
		if len(slots) != 24 || hourly.Resolution != ResolutionHour || hourly.UntilTime.Sub(hourly.SinceTime) != 24*time.Hour {
			t.Fatalf("one-day window has %d hourly slots over %v", len(slots), hourly.UntilTime.Sub(hourly.SinceTime))
		}
		if hourly.UntilTime.After(now) || now.Sub(hourly.UntilTime) >= time.Minute {
			t.Fatalf("one-day window ends at %v for now=%v", hourly.UntilTime, now)
		}
		in := hourly.ToInput(false)
		if in.SinceTime != slots[0] || in.UntilTime != hourly.UntilTime.Format(time.RFC3339) {
			t.Fatalf("RPC input %+v does not match the window", in)
		}
	})
}

package kongproto

import (
	"cmp"
	"errors"
	"maps"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// magpiePort is the port of a Magpie nobody gave another one.
const magpiePort = "3425"

// MagpieDefaultEndpoint is where a Magpie serves the computer it runs on.
const MagpieDefaultEndpoint = "http://127.0.0.1:" + magpiePort

// NormalizeMagpieEndpoint reads the address of a Magpie as people write it: a
// port, a host with or without one, or a URL, also the one that apps are given,
// which ends in /v1. An empty address is allowed: Kong then looks by itself.
func NormalizeMagpieEndpoint(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", nil
	}
	if strings.Trim(text, "0123456789") == "" {
		text = "127.0.0.1:" + text
	}
	bare := !strings.Contains(text, "://")
	if bare {
		text = "http://" + text
	}
	u, err := url.Parse(text)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "http" && u.Scheme != "https" || strings.ContainsAny(u.Host, " %") {
		return "", errors.New("this is not the address of a Magpie: write it like " + MagpieDefaultEndpoint)
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return "", errors.New("a port is a number from 1 to 65535")
		}
	} else if bare {
		u.Host = net.JoinHostPort(u.Hostname(), magpiePort)
	}
	path := strings.TrimRight(u.Path, "/")
	path = strings.TrimRight(strings.TrimSuffix(path, "/v1"), "/")
	return (&url.URL{Scheme: u.Scheme, Host: strings.ToLower(u.Host), Path: path}).String(), nil
}

// MagpieState says whether a Magpie, the gateway that agents and apps send
// their model requests through, is set up on a computer, and whether it answers.
type MagpieState string

const (
	MagpieMissing MagpieState = "missing"
	MagpieStopped MagpieState = "stopped"
	MagpieOther   MagpieState = "other"  // another program answers at its address
	MagpieLocked  MagpieState = "locked" // it wants a gateway key, or another one
	MagpieFailed  MagpieState = "failed" // it runs, but gave no usable answer
	MagpieRunning MagpieState = "running"
)

// MagpieUsageInput selects the period of usage.magpie: the days from SinceDay
// to UntilDay (YYYY-MM-DD), or the last Hours when it is set. Model, Provider
// and App are IDs of the rows of an earlier answer; one that is set leaves only
// what belongs to it.
type MagpieUsageInput struct {
	SinceDay string `json:"sinceDay,omitempty"`
	UntilDay string `json:"untilDay,omitempty"`
	Hours    int    `json:"hours,omitempty"`
	Model    string `json:"model,omitempty"`
	Provider string `json:"provider,omitempty"`
	App      string `json:"app,omitempty"`
}

// MagpieTotals counts requests that went through a Magpie. InputTokens leaves
// out the cached ones, and Unpriced counts requests without a known price.
type MagpieTotals struct {
	Requests          int64   `json:"requests"`
	Failed            int64   `json:"failed,omitempty"`
	InputTokens       int64   `json:"inputTokens,omitempty"`
	CachedInputTokens int64   `json:"cachedInputTokens,omitempty"`
	CacheWriteTokens  int64   `json:"cacheWriteTokens,omitempty"`
	OutputTokens      int64   `json:"outputTokens,omitempty"`
	CostUSD           float64 `json:"costUsd,omitempty"`
	Unpriced          int64   `json:"unpriced,omitempty"`
}

// Tokens is every token of the requests.
func (t MagpieTotals) Tokens() int64 {
	return t.InputTokens + t.CachedInputTokens + t.CacheWriteTokens + t.OutputTokens
}

func (t *MagpieTotals) add(o MagpieTotals) {
	t.Requests += o.Requests
	t.Failed += o.Failed
	t.InputTokens += o.InputTokens
	t.CachedInputTokens += o.CachedInputTokens
	t.CacheWriteTokens += o.CacheWriteTokens
	t.OutputTokens += o.OutputTokens
	t.CostUSD += o.CostUSD
	t.Unpriced += o.Unpriced
}

// MagpieUsageRow is the share of one model, provider or app. Provider names
// who served a model.
type MagpieUsageRow struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Provider string `json:"provider,omitempty"`
	MagpieTotals
}

// MagpieBucket is how much time one MagpieUsagePoint covers.
type MagpieBucket string

const (
	MagpieBucketHour MagpieBucket = "hour"
	MagpieBucketDay  MagpieBucket = "day"
	MagpieBucketWeek MagpieBucket = "week"
)

// MagpieUsagePoint counts one bucket of the period. Start is the bucket's first
// day (YYYY-MM-DD, where the computer is), or its hour in UTC (RFC 3339).
type MagpieUsagePoint struct {
	Start string `json:"start"`
	MagpieTotals
}

// MagpieUsage is the usage.magpie result: what went through the Magpie of one
// computer in a period. Endpoint is where that Magpie is or should be, Chosen
// when a user set it, and HasKey when Kong has a gateway key for it. Problem
// says why one failed; everything after it is empty unless the Magpie is
// running.
type MagpieUsage struct {
	State     MagpieState        `json:"state"`
	Endpoint  string             `json:"endpoint,omitempty"`
	Chosen    bool               `json:"chosen,omitempty"`
	HasKey    bool               `json:"hasKey,omitempty"`
	Problem   string             `json:"problem,omitempty"`
	Version   string             `json:"version,omitempty"`
	Totals    MagpieTotals       `json:"totals"`
	Bucket    MagpieBucket       `json:"bucket,omitempty"`
	Points    []MagpieUsagePoint `json:"points,omitempty"`
	Models    []MagpieUsageRow   `json:"models,omitempty"`
	Providers []MagpieUsageRow   `json:"providers,omitempty"`
	Apps      []MagpieUsageRow   `json:"apps,omitempty"`
}

// MergeMagpieUsage adds up what went through the Magpies of several computers,
// the most expensive rows first.
func MergeMagpieUsage(list []MagpieUsage) MagpieUsage {
	var out MagpieUsage
	points := make(map[string]MagpieTotals)
	for _, u := range list {
		out.Totals.add(u.Totals)
		out.Bucket = cmp.Or(out.Bucket, u.Bucket)
		for _, pt := range u.Points {
			sum := points[pt.Start]
			sum.add(pt.MagpieTotals)
			points[pt.Start] = sum
		}
		out.Models = append(out.Models, u.Models...)
		out.Providers = append(out.Providers, u.Providers...)
		out.Apps = append(out.Apps, u.Apps...)
	}
	for _, start := range slices.Sorted(maps.Keys(points)) {
		out.Points = append(out.Points, MagpieUsagePoint{Start: start, MagpieTotals: points[start]})
	}
	out.Models = mergeMagpieRows(out.Models)
	out.Providers = mergeMagpieRows(out.Providers)
	out.Apps = mergeMagpieRows(out.Apps)
	return out
}

func mergeMagpieRows(rows []MagpieUsageRow) []MagpieUsageRow {
	at := make(map[string]int, len(rows))
	var out []MagpieUsageRow
	for _, r := range rows {
		i, ok := at[r.ID]
		if !ok {
			at[r.ID] = len(out)
			out = append(out, r)
			continue
		}
		out[i].add(r.MagpieTotals)
	}
	slices.SortStableFunc(out, func(a, b MagpieUsageRow) int {
		return cmp.Or(cmp.Compare(b.CostUSD, a.CostUSD), cmp.Compare(b.Tokens(), a.Tokens()),
			cmp.Compare(b.Requests, a.Requests), cmp.Compare(a.Name, b.Name))
	})
	return out
}

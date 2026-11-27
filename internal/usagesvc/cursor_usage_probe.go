package usagesvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func fetchCursorAccountUsage(ctx context.Context, client *http.Client, sess *cursorSession, sinceMs, untilMs int64) ([]UsageRecord, error) {
	if sinceMs < 0 || sinceMs > untilMs {
		return nil, errors.New("invalid cursor date window")
	}

	scopes := make([]*int64, 0, 1+len(sess.TeamIDs))
	scopes = append(scopes, nil)
	for _, tid := range sess.TeamIDs {
		t := tid
		scopes = append(scopes, &t)
	}

	readScope := func(teamID *int64) ([]UsageRecord, error) {
		type pageSpan struct {
			start   int
			end     int
			overlap int
		}
		var normalized []*UsageRecord
		var pages []pageSpan
		var prevEvents []map[string]any
		var total *int

		fetchPage := func(pageNum int) (int, []map[string]any, bool, error) {
			reqMap := map[string]any{
				"page":      pageNum,
				"pageSize":  cursorPageSize,
				"startDate": strconv.FormatInt(sinceMs, 10),
				"endDate":   strconv.FormatInt(untilMs, 10),
			}
			if teamID != nil {
				reqMap["teamId"] = *teamID
				reqMap["userId"] = sess.UserID
			}
			reqBytes, _ := json.Marshal(reqMap)
			pCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			raw, code, err := cursorDashboardPost(pCtx, client, sess.Endpoint, "GetFilteredUsageEvents", sess.AccessToken, reqBytes)
			cancel()
			if code == http.StatusUnauthorized || code == http.StatusForbidden {
				return 0, nil, false, errors.New("Sign in to Cursor again to read account usage.")
			}
			if err != nil || code < 200 || code >= 300 {
				return 0, nil, false, errors.New("Account usage request failed")
			}
			var body map[string]any
			if json.Unmarshal(raw, &body) != nil || body == nil {
				return 0, nil, false, errors.New("Invalid account usage page")
			}
			if _, hasErr := body["error"]; hasErr {
				return 0, nil, false, errors.New("Account usage error response")
			}
			if _, hasMsg := body["message"]; hasMsg {
				return 0, nil, false, errors.New("Account usage error response")
			}
			if _, hasCode := body["code"]; hasCode {
				return 0, nil, false, errors.New("Account usage error response")
			}
			count := -1
			if rawCnt, hasCnt := body["totalUsageEventsCount"]; hasCnt && rawCnt != nil {
				c, okC := strictInt64(rawCnt)
				if !okC {
					return 0, nil, false, errors.New("Inconsistent account usage page")
				}
				count = int(c)
			}
			var rawEvs []any
			if len(body) == 0 || (len(body) == 1 && count >= 0) {
				rawEvs = nil
			} else {
				arr, okArr := body["usageEventsDisplay"].([]any)
				if !okArr || len(arr) > cursorPageSize {
					return 0, nil, false, errors.New("Inconsistent account usage page")
				}
				rawEvs = arr
			}
			evs := make([]map[string]any, 0, len(rawEvs))
			for _, item := range rawEvs {
				if m, okM := item.(map[string]any); okM {
					evs = append(evs, m)
				} else {
					evs = append(evs, map[string]any{})
				}
			}
			return count, evs, count >= 0, nil
		}

		// Fetch page 1 first to learn total count, then prefetch in batches of up to 6 pages.
		type pageRes struct {
			cnt    int
			hasCnt bool
			evs    []map[string]any
			err    error
		}
		prefetch := make(map[int]chan pageRes)
		sem := make(chan struct{}, cursorPagePrefetch)
		startPrefetch := func(p int) {
			if _, exists := prefetch[p]; exists {
				return
			}
			ch := make(chan pageRes, 1)
			prefetch[p] = ch
			go func() {
				sem <- struct{}{}
				cnt, evs, hasCnt, err := fetchPage(p)
				<-sem
				ch <- pageRes{cnt: cnt, hasCnt: hasCnt, evs: evs, err: err}
			}()
		}

		for pageNum := 1; ; pageNum++ {
			maxPages := 1000
			if total != nil {
				maxPages = int(math.Ceil(float64(*total)/cursorPageSize))*2 + 1
			}
			if pageNum > maxPages {
				return nil, errors.New("Account usage page limit exceeded")
			}
			var pr pageRes
			if ch, ok := prefetch[pageNum]; ok {
				pr = <-ch
				delete(prefetch, pageNum)
			} else {
				pr.cnt, pr.evs, pr.hasCnt, pr.err = fetchPage(pageNum)
			}
			if pr.err != nil {
				return nil, pr.err
			}
			if pr.hasCnt {
				if total != nil && *total != pr.cnt {
					return nil, errors.New("Inconsistent account usage page")
				}
				c := pr.cnt
				total = &c
			}
			if total != nil && len(pr.evs) == cursorPageSize {
				estTotalPages := int(math.Ceil(float64(*total) / cursorPageSize))
				for p := pageNum + 1; p <= estTotalPages && p <= pageNum+cursorPagePrefetch; p++ {
					startPrefetch(p)
				}
			}

			start := len(normalized)
			mayOverlap := len(pr.evs) > 0 && len(prevEvents) > 0
			if mayOverlap {
				firstTS := pr.evs[0]["timestamp"]
				match := false
				for _, pe := range prevEvents {
					if fmt.Sprint(pe["timestamp"]) == fmt.Sprint(firstTS) {
						match = true
						break
					}
				}
				mayOverlap = match
			}
			overlap := 0
			if mayOverlap {
				prevCanon := make([]string, len(prevEvents))
				for i, pe := range prevEvents {
					prevCanon[i] = canonicalCursorJSON(pe)
				}
				curCanon := make([]string, len(pr.evs))
				for i, ce := range pr.evs {
					curCanon[i] = canonicalCursorJSON(ce)
				}
				overlap = cursorBoundaryOverlap(prevCanon, curCanon)
			}
			prevEvents = pr.evs

			for _, ev := range pr.evs {
				tu, hasTU := ev["tokenUsage"].(map[string]any)
				if !hasTU || tu == nil {
					normalized = append(normalized, nil)
					continue
				}
				tsMs, okTS := parseCursorEventTS(ev["timestamp"])
				model, _ := ev["model"].(string)
				if !okTS || model == "" {
					return nil, errors.New("Invalid account usage event")
				}
				if tsMs < sinceMs || tsMs > untilMs {
					normalized = append(normalized, nil)
					continue
				}
				inTok := nonNegInt64(tu["inputTokens"])
				cachedTok := nonNegInt64(tu["cacheReadTokens"])
				cwTok := nonNegInt64(tu["cacheWriteTokens"])
				outTok := nonNegInt64(tu["outputTokens"])
				totals := TokenTotals{
					UncachedInputTokens: inTok,
					CachedInputTokens:   cachedTok,
					CacheCreationTokens: cwTok,
					OutputTokens:        outTok,
				}
				var repCost *float64
				if cents := optFloat64(tu["totalCents"]); cents != nil && *cents >= 0 {
					v := *cents / 100.0
					repCost = &v
				}
				sid, _ := ev["conversationId"].(string)
				ident, _ := json.Marshal([]any{teamID, tsMs, model, sid, totals, repCost})
				normalized = append(normalized, &UsageRecord{
					Provider:        ProviderCursor,
					TimestampMs:     tsMs,
					Model:           model,
					RateModel:       cursorRateModel(model),
					SessionID:       sid,
					Totals:          totals,
					ReportedCostUSD: repCost,
					Speed:           SpeedStandard,
					DedupeKey:       sha256HexString(string(ident)),
				})
			}
			pages = append(pages, pageSpan{start: start, end: len(normalized), overlap: overlap})
			if len(pr.evs) < cursorPageSize {
				break
			}
		}

		rawCount := len(normalized)
		if total != nil && rawCount < *total {
			return nil, errors.New("Incomplete account usage pages")
		}
		removalsRemaining := 0
		if total != nil {
			removalsRemaining = rawCount - *total
		}
		occurrences := make(map[string]int)
		var records []UsageRecord
		for _, pg := range pages {
			rem := pg.overlap
			if removalsRemaining < rem {
				rem = removalsRemaining
			}
			removalsRemaining -= rem
			for idx := pg.start; idx < pg.end; idx++ {
				rec := normalized[idx]
				normalized[idx] = nil
				if idx < pg.start+rem || rec == nil {
					continue
				}
				occ := occurrences[rec.DedupeKey]
				occurrences[rec.DedupeKey] = occ + 1
				cp := *rec
				cp.DedupeKey = fmt.Sprintf("cursor-account:%s:%s:%d", sess.AccountKey, rec.DedupeKey, occ)
				records = append(records, cp)
			}
		}
		if removalsRemaining != 0 {
			return nil, errors.New("Inconsistent account usage boundaries")
		}
		return records, nil
	}

	var allRecords []UsageRecord
	for _, tid := range scopes {
		recs, err := readScope(tid)
		if err != nil {
			return nil, err
		}
		allRecords = append(allRecords, recs...)
	}
	return allRecords, nil
}

func parseCursorEventTS(raw any) (int64, bool) {
	switch v := raw.(type) {
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return 0, false
		}
		if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil && n >= 0 {
			return n, true
		}
		if f, err := strconv.ParseFloat(trimmed, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f >= 0 {
			return int64(f), true
		}
		return 0, false
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return 0, false
		}
		return int64(v), true
	case json.Number:
		if n, err := v.Int64(); err == nil && n >= 0 {
			return n, true
		}
	}
	return 0, false
}

func (s *Service) loadCursorAccountCacheLocked() {
	if s.quotas.cursorCacheLoaded {
		return
	}
	s.quotas.cursorCacheLoaded = true
	if s.stateDir == "" {
		return
	}
	raw, err := os.ReadFile(filepath.Join(s.stateDir, cursorAccountCacheFile))
	if err != nil {
		return
	}
	var disk cursorAccountCacheDisk
	if json.Unmarshal(raw, &disk) != nil || disk.Version != 1 || disk.Entries == nil {
		return
	}
	s.quotas.cursorCache = disk.Entries
}

func (s *Service) saveCursorAccountCacheLocked() {
	if s.stateDir == "" {
		return
	}
	data, err := json.Marshal(cursorAccountCacheDisk{
		Version: 1,
		Entries: s.quotas.cursorCache,
	})
	if err != nil {
		return
	}
	_ = writeFileAtomic(filepath.Join(s.stateDir, cursorAccountCacheFile), data, 0o600)
}

func (s *Service) scanCursor(
	ctx context.Context,
	agg *aggregator,
	windowStartMs int64,
	retentionCutoffMs int64,
	forceRefresh bool,
) []UsageSource {
	creds := discoverCursorCredentials(s)
	if len(creds) == 0 {
		return nil
	}
	s.mu.Lock()
	allowNet := s.allowNetworkFetch || s.httpClient != nil
	baseClient := s.httpClient
	s.loadCursorAccountCacheLocked()
	if s.quotas.cursorCache == nil {
		s.quotas.cursorCache = make(map[string]*cursorAccountCacheEntry)
	}
	if s.quotas.cursorLastFail == nil {
		s.quotas.cursorLastFail = make(map[string]time.Time)
	}
	s.mu.Unlock()

	if !allowNet {
		return nil
	}
	client := cursorNoRedirectClient(baseClient)
	now := s.now()
	nowMs := now.UnixMilli()
	retStartMs := retentionCutoffMs
	if retStartMs <= 0 && windowStartMs > 0 {
		retStartMs = windowStartMs
	}

	byAccount := make(map[string]UsageSource)
	for _, cred := range creds {
		s.mu.Lock()
		cached := s.quotas.cursorCache[cred.CacheKey]
		failAt := s.quotas.cursorLastFail[cred.CacheKey]
		s.mu.Unlock()

		isFresh := cached != nil &&
			cached.SinceMs <= retStartMs &&
			nowMs-cached.FetchedAtMs < cursorAccountTTL.Milliseconds()
		recentFail := !failAt.IsZero() && now.Sub(failAt) < cursorAccountTTL

		var fetchErr string
		if forceRefresh || (!isFresh && !recentFail) {
			sess, err := s.ensureCursorSession(ctx, client, cred)
			if err != nil {
				fetchErr = err.Error()
			} else {
				if cached != nil && cached.AccountKey != sess.AccountKey {
					cached = nil
				}
				fetchSince := retStartMs
				if cached != nil && cached.SinceMs <= retStartMs && cached.UntilMs-cursorRefetchOverlap.Milliseconds() >= retStartMs {
					fetchSince = cached.UntilMs - cursorRefetchOverlap.Milliseconds()
				}
				fetched, fErr := fetchCursorAccountUsage(ctx, client, sess, fetchSince, nowMs)
				if fErr != nil {
					fetchErr = fErr.Error()
				} else {
					var merged []UsageRecord
					if cached != nil {
						for _, rec := range cached.Records {
							if rec.TimestampMs >= retStartMs && (rec.TimestampMs < fetchSince || rec.TimestampMs > nowMs) {
								merged = append(merged, rec)
							}
						}
					}
					for _, rec := range fetched {
						if rec.TimestampMs >= fetchSince && rec.TimestampMs <= nowMs {
							merged = append(merged, rec)
						}
					}
					nextEntry := &cursorAccountCacheEntry{
						AccountKey:  sess.AccountKey,
						SinceMs:     retStartMs,
						UntilMs:     nowMs,
						FetchedAtMs: nowMs,
						Records:     merged,
					}
					s.mu.Lock()
					s.quotas.cursorCache[cred.CacheKey] = nextEntry
					delete(s.quotas.cursorLastFail, cred.CacheKey)
					s.saveCursorAccountCacheLocked()
					s.mu.Unlock()
					cached = nextEntry
				}
			}
			if fetchErr != "" {
				s.mu.Lock()
				s.quotas.cursorLastFail[cred.CacheKey] = now
				s.mu.Unlock()
			}
		}

		if cached == nil {
			if fetchErr != "" {
				byAccount["cursor-account"] = UsageSource{
					Fingerprint: SourceFingerprint{
						HostID:           "cursor.com",
						Provider:         ProviderCursor,
						ResolvedHomePath: "cursor-account",
					},
					Status:  SourceStatusFailed,
					Message: fetchErr,
				}
			}
			continue
		}

		sourcePath := "cursor-account:" + cached.AccountKey
		sessions := make(map[string]struct{})
		for _, rec := range cached.Records {
			if windowStartMs > 0 && rec.TimestampMs < windowStartMs {
				continue
			}
			if agg.add(rec) && rec.SessionID != "" {
				sessions[rec.SessionID] = struct{}{}
			}
		}
		status := SourceStatusOK
		if fetchErr != "" {
			status = SourceStatusPartial
		}
		byAccount[sourcePath] = UsageSource{
			Fingerprint: SourceFingerprint{
				HostID:           "cursor.com",
				Provider:         ProviderCursor,
				ResolvedHomePath: sourcePath,
				VolumeID:         cached.AccountKey,
			},
			Status:           status,
			ScannedFiles:     1,
			DistinctSessions: len(sessions),
			Message:          fetchErr,
		}
	}

	out := make([]UsageSource, 0, len(byAccount))
	for _, src := range byAccount {
		out = append(out, src)
	}
	return out
}

func (s *Service) probeCursorLimits(ctx context.Context, refresh bool) []ProviderAccountLimits {
	creds := discoverCursorCredentials(s)
	if len(creds) == 0 {
		return nil
	}
	now := s.now().UTC()
	checkedAt := now.Format(time.RFC3339)

	s.mu.Lock()
	allowNet := s.allowNetworkFetch || s.httpClient != nil
	baseClient := s.httpClient
	if !refresh && !s.quotas.cursorLimitsAt.IsZero() && now.Sub(s.quotas.cursorLimitsAt) < 60*time.Second && s.quotas.cursorLastLimits != nil {
		cached := append([]ProviderAccountLimits(nil), s.quotas.cursorLastLimits...)
		s.mu.Unlock()
		return cached
	}
	s.mu.Unlock()
	if !allowNet {
		return nil
	}

	client := cursorNoRedirectClient(baseClient)
	var out []ProviderAccountLimits
	for _, cred := range creds {
		accKey := cred.Email
		if accKey == "" {
			accKey = cred.CacheKey
		}
		accessToken := cred.AccessToken
		if accessToken == "" && cred.APIKey != "" {
			if cred.Endpoint != defaultCursorEndpoint {
				out = append(out, ProviderAccountLimits{
					Driver:            ProviderCursor,
					AccountKey:        accKey,
					Email:             cred.Email,
					PlanType:          cred.PlanType,
					CheckedAt:         checkedAt,
					UnavailableReason: "unsupported",
					Message:           "Cursor usage for an API key requires the default Cursor endpoint.",
				})
				continue
			}
			var err error
			accessToken, err = exchangeCursorAPIKey(ctx, client, cred.Endpoint, cred.APIKey)
			if err != nil {
				out = append(out, ProviderAccountLimits{
					Driver:            ProviderCursor,
					AccountKey:        accKey,
					Email:             cred.Email,
					PlanType:          cred.PlanType,
					CheckedAt:         checkedAt,
					UnavailableReason: "probeFailed",
					Message:           "Cursor could not read usage limits.",
				})
				continue
			}
		}

		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, cred.Endpoint+"/aiserver.v1.DashboardService/GetCurrentPeriodUsage", bytes.NewReader([]byte("{}")))
		req.Header.Set("Authorization", "Bearer "+accessToken)
		req.Header.Set("connect-protocol-version", "1")
		req.Header.Set("x-cursor-client-type", "cli")
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
			if resp != nil {
				_ = resp.Body.Close()
			}
			out = append(out, ProviderAccountLimits{
				Driver:            ProviderCursor,
				AccountKey:        accKey,
				Email:             cred.Email,
				PlanType:          cred.PlanType,
				CheckedAt:         checkedAt,
				UnavailableReason: "probeFailed",
				Message:           "Cursor could not read usage limits.",
			})
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		var body struct {
			BillingCycleStart any `json:"billingCycleStart"`
			BillingCycleEnd   any `json:"billingCycleEnd"`
			PlanUsage         *struct {
				TotalPercentUsed *float64 `json:"totalPercentUsed"`
				AutoPercentUsed  *float64 `json:"autoPercentUsed"`
				ApiPercentUsed   *float64 `json:"apiPercentUsed"`
			} `json:"planUsage"`
		}
		if json.Unmarshal(raw, &body) != nil || body.PlanUsage == nil {
			out = append(out, ProviderAccountLimits{
				Driver:            ProviderCursor,
				AccountKey:        accKey,
				Email:             cred.Email,
				PlanType:          cred.PlanType,
				CheckedAt:         checkedAt,
				UnavailableReason: "unsupported",
			})
			continue
		}
		startMs, okS := parseCursorEventTS(body.BillingCycleStart)
		endMs, okE := parseCursorEventTS(body.BillingCycleEnd)
		resetsAt := ""
		var durMins int64
		if okE && endMs > 0 {
			resetsAt = time.UnixMilli(endMs).UTC().Format(time.RFC3339)
			if okS && startMs > 0 && endMs > startMs {
				durMins = int64(math.Round(float64(endMs-startMs) / 60000.0))
			}
		}

		type wSpec struct {
			id    string
			label string
			val   *float64
		}
		specs := []wSpec{
			{id: "totalPercentUsed", label: "Overall", val: body.PlanUsage.TotalPercentUsed},
			{id: "autoPercentUsed", label: "Cursor Models", val: body.PlanUsage.AutoPercentUsed},
			{id: "apiPercentUsed", label: "Other Models", val: body.PlanUsage.ApiPercentUsed},
		}
		var windows []LimitWindow
		for _, ws := range specs {
			if ws.val == nil || math.IsNaN(*ws.val) || math.IsInf(*ws.val, 0) {
				continue
			}
			windows = append(windows, LimitWindow{
				ID:                 ws.id,
				Kind:               LimitWindowMonthly,
				Label:              ws.label,
				UsedPercent:        ClampPercent(*ws.val),
				WindowDurationMins: durMins,
				ResetsAt:           resetsAt,
			})
		}
		if len(windows) == 0 {
			out = append(out, ProviderAccountLimits{
				Driver:            ProviderCursor,
				AccountKey:        accKey,
				Email:             cred.Email,
				PlanType:          cred.PlanType,
				CheckedAt:         checkedAt,
				UnavailableReason: "unsupported",
			})
			continue
		}
		out = append(out, ProviderAccountLimits{
			Driver:     ProviderCursor,
			AccountKey: accKey,
			Email:      cred.Email,
			PlanType:   cred.PlanType,
			CheckedAt:  checkedAt,
			Windows:    windows,
		})
	}

	s.mu.Lock()
	s.quotas.cursorLastLimits = append([]ProviderAccountLimits(nil), out...)
	s.quotas.cursorLimitsAt = now
	s.mu.Unlock()
	return out
}

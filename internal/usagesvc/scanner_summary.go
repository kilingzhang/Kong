package usagesvc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"kong/internal/kongproto"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

type providerDirSpec struct {
	provider kongproto.ProviderKind
	homePath string
	scanDir  string
	fileName string // optional exact basename filter (e.g. "updates.jsonl")
	ext      string // ".jsonl" (plus ".jsonl.zst") or ".json"
}

func (s *Service) providerDirs() []providerDirSpec {
	var specs []providerDirSpec

	// 1. Codex
	codexHome := s.getenv("CODEX_HOME")
	if codexHome == "" {
		codexHome = filepath.Join(s.homeDir, ".codex")
	} else {
		codexHome = s.expandPath(codexHome)
	}
	specs = append(specs, providerDirSpec{
		provider: kongproto.ProviderCodex,
		homePath: codexHome,
		scanDir:  filepath.Join(codexHome, "sessions"),
		ext:      ".jsonl",
	})

	// 2. Claude Code (default/env dir + all configured multi-instance CLAUDE_CONFIG_DIRs)
	claudeHome := s.getenv("CLAUDE_CONFIG_DIR")
	if claudeHome == "" {
		claudeHome = filepath.Join(s.homeDir, ".claude")
	} else {
		claudeHome = s.expandPath(claudeHome)
	}
	seenClaudeHomes := make(map[string]bool)
	addClaudeHome := func(dir string) {
		clean := strings.TrimSpace(dir)
		if clean == "" {
			return
		}
		clean = filepath.Clean(s.expandPath(clean))
		if seenClaudeHomes[clean] {
			return
		}
		seenClaudeHomes[clean] = true
		specs = append(specs, providerDirSpec{
			provider: kongproto.ProviderClaude,
			homePath: clean,
			scanDir:  filepath.Join(clean, "projects"),
			ext:      ".jsonl",
		})
	}
	addClaudeHome(claudeHome)
	if s.claudeConfigDirsFunc != nil {
		for _, extra := range s.claudeConfigDirsFunc() {
			addClaudeHome(extra)
		}
	}

	// 3. Grok
	grokHome := s.getenv("GROK_HOME")
	if grokHome == "" {
		grokHome = filepath.Join(s.homeDir, ".grok")
	} else {
		grokHome = s.expandPath(grokHome)
	}
	specs = append(specs, providerDirSpec{
		provider: kongproto.ProviderGrok,
		homePath: grokHome,
		scanDir:  filepath.Join(grokHome, "sessions"),
		fileName: "updates.jsonl",
		ext:      ".jsonl",
	})

	// 4. Pi
	piHome := s.homeDir
	if runtime.GOOS == "windows" {
		if up := s.getenv("USERPROFILE"); up != "" {
			piHome = up
		}
	} else if h := s.getenv("HOME"); h != "" {
		piHome = h
	}
	piSessions := s.getenv("PI_CODING_AGENT_SESSION_DIR")
	if piSessions != "" {
		piSessions = s.expandPath(piSessions)
	} else {
		piAgentDir := s.getenv("PI_CODING_AGENT_DIR")
		if piAgentDir != "" {
			piAgentDir = s.expandPath(piAgentDir)
		} else {
			piAgentDir = filepath.Join(piHome, ".pi", "agent")
		}
		piSessions = filepath.Join(piAgentDir, "sessions")
	}
	specs = append(specs, providerDirSpec{
		provider: kongproto.ProviderPi,
		homePath: filepath.Dir(piSessions),
		scanDir:  piSessions,
		ext:      ".jsonl",
	})

	// 5. Muse
	museHome := s.getenv("MUSE_HOME")
	if !strings.EqualFold(museHome, "off") && !strings.EqualFold(museHome, "none") {
		if museHome != "" {
			museHome = s.expandPath(museHome)
		} else {
			defMuse := filepath.Join(s.homeDir, ".muse")
			if fi, err := os.Stat(defMuse); err == nil && fi.IsDir() {
				museHome = defMuse
			} else {
				cfgHome := strings.TrimSpace(s.getenv("XDG_CONFIG_HOME"))
				if cfgHome == "" || !filepath.IsAbs(cfgHome) {
					cfgHome = filepath.Join(s.homeDir, ".config")
				}
				altMuse := filepath.Join(cfgHome, "muse")
				if fi, err := os.Stat(altMuse); err == nil && fi.IsDir() {
					museHome = altMuse
				} else {
					museHome = defMuse
				}
			}
		}
		specs = append(specs, providerDirSpec{
			provider: kongproto.ProviderMuse,
			homePath: museHome,
			scanDir:  filepath.Join(museHome, "sessions"),
			fileName: "session.jsonl",
			ext:      ".jsonl",
		})
	}

	return specs
}

type transcriptFileCandidate struct {
	path      string
	size      int64
	mtimeNano int64
}

func collectProviderFiles(spec providerDirSpec, sinceMs int64) (candidates []transcriptFileCandidate, volumeID string, status kongproto.SourceStatus, msg string) {
	info, err := os.Stat(spec.scanDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, "", kongproto.SourceStatusMissing, ""
		}
		return nil, "", kongproto.SourceStatusFailed, err.Error()
	}
	if !info.IsDir() {
		return nil, "", kongproto.SourceStatusMissing, ""
	}
	volumeID = statVolumeID(spec.scanDir, info)

	type rawEntry struct {
		path string
		info fs.FileInfo
	}
	var rawFiles []rawEntry
	walkErr := filepath.WalkDir(spec.scanDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if spec.fileName != "" {
			if name != spec.fileName {
				return nil
			}
		} else if spec.ext == ".jsonl" {
			lower := strings.ToLower(name)
			if !strings.HasSuffix(lower, ".jsonl") && !strings.HasSuffix(lower, ".jsonl.zst") {
				return nil
			}
		} else if spec.ext != "" {
			if !strings.HasSuffix(strings.ToLower(name), spec.ext) {
				return nil
			}
		}
		fi, fErr := d.Info()
		if fErr != nil {
			return nil
		}
		if sinceMs > 0 && fi.ModTime().UnixMilli() < sinceMs {
			return nil
		}
		rawFiles = append(rawFiles, rawEntry{path: path, info: fi})
		return nil
	})
	if walkErr != nil {
		msg = walkErr.Error()
		status = kongproto.SourceStatusPartial
	} else {
		status = kongproto.SourceStatusOK
	}
	sort.Slice(rawFiles, func(i, j int) bool {
		return rawFiles[i].path < rawFiles[j].path
	})
	candidates = make([]transcriptFileCandidate, len(rawFiles))
	for i, rf := range rawFiles {
		candidates[i] = transcriptFileCandidate{
			path:      rf.path,
			size:      rf.info.Size(),
			mtimeNano: rf.info.ModTime().UnixNano(),
		}
	}
	return candidates, volumeID, status, msg
}

func scanKey(in kongproto.SummaryInput, st kongproto.UsageSettings) string {
	b, _ := json.Marshal([]any{in.SinceDay, in.UntilDay, in.TimeZone, in.Resolution, in.SinceTime, in.UntilTime, in.ModelFilter, st.RetentionDays, st.PriceOverrides, st.ModelAliases, st.ModelFilter})
	return string(b)
}

// GetSummary scans/reads usage transcripts for the requested window and returns host buckets.
func (s *Service) GetSummary(ctx context.Context, in kongproto.SummaryInput) (kongproto.Summary, error) {
	if in.ForceRefresh {
		_, _ = s.RefreshRates(ctx)
	} else {
		s.maybeEnsureFreshRates(ctx)
	}

	s.mu.Lock()
	settings := s.settings.Clone()
	key := scanKey(in, settings)
	if !in.ForceRefresh {
		if flight, ok := s.inflight[key]; ok {
			s.mu.Unlock()
			select {
			case <-flight.done:
				return flight.res, flight.err
			case <-ctx.Done():
				return kongproto.Summary{}, ctx.Err()
			}
		}
	}
	flight := &inflightScan{done: make(chan struct{})}
	s.inflight[key] = flight
	s.mu.Unlock()

	res, err := s.computeSummary(ctx, in, settings)

	s.mu.Lock()
	if cur, ok := s.inflight[key]; ok && cur == flight {
		delete(s.inflight, key)
	}
	flight.res = res
	flight.err = err
	close(flight.done)
	s.mu.Unlock()

	return res, err
}

func (s *Service) computeSummary(ctx context.Context, in kongproto.SummaryInput, settings kongproto.UsageSettings) (kongproto.Summary, error) {
	if err := ctx.Err(); err != nil {
		return kongproto.Summary{}, err
	}
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	if err := ctx.Err(); err != nil {
		return kongproto.Summary{}, err
	}
	scanCtx, cancelScan := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancelScan()

	startedAt := s.now()
	loc, tzName := kongproto.ResolveLocation(in.TimeZone)

	resMode := in.Resolution
	if resMode == "" {
		resMode = kongproto.ResolutionDay
	}
	var sinceTimeMs, untilTimeMs int64
	var windowStartMs int64
	if resMode == kongproto.ResolutionHour {
		t1, err1 := time.Parse(time.RFC3339, in.SinceTime)
		t2, err2 := time.Parse(time.RFC3339, in.UntilTime)
		if err1 != nil || err2 != nil || !t2.After(t1) {
			w := kongproto.MakeWindow(1, startedAt, loc)
			t1, t2 = w.SinceTime, w.UntilTime
			in.SinceDay, in.UntilDay = w.SinceDay, w.UntilDay
		}
		sinceTimeMs = t1.UnixMilli()
		untilTimeMs = t2.UnixMilli()
		windowStartMs = sinceTimeMs
	} else {
		if t, err := time.ParseInLocation("2006-01-02", in.SinceDay, loc); err == nil {
			windowStartMs = t.UnixMilli()
		}
	}

	mtimeSinceMs := int64(0)
	if windowStartMs > 0 {
		mtimeSinceMs = max(0, windowStartMs-mtimeSlack.Milliseconds())
	}

	s.mu.Lock()
	s.loadScanCacheLocked()
	rates := s.rates
	pricing := s.pricing
	s.mu.Unlock()

	effectiveFilter := settings.ModelFilter
	if in.ModelFilter != nil {
		effectiveFilter = in.ModelFilter
	}

	specs := s.providerDirs()
	sources := make([]kongproto.UsageSource, 0, len(specs))
	agg := newAggregator(aggregateConfig{
		loc:            loc,
		sinceDay:       in.SinceDay,
		untilDay:       in.UntilDay,
		resolution:     resMode,
		sinceTimeMs:    sinceTimeMs,
		untilTimeMs:    untilTimeMs,
		rates:          rates,
		priceOverrides: CreateOverrideRateTable(settings.PriceOverrides),
		modelAliases:   resolveModelAliases(settings.ModelAliases),
		modelFilter:    effectiveFilter,
	})

	var retentionCutoffMs int64
	if settings.RetentionDays > 0 {
		retentionCutoffMs = startedAt.Add(-time.Duration(settings.RetentionDays) * 24 * time.Hour).UnixMilli()
	}

	scanIn := summaryProviderScanInput{
		scanCtx:           scanCtx,
		agg:               agg,
		mtimeSinceMs:      mtimeSinceMs,
		retentionCutoffMs: retentionCutoffMs,
	}
	for _, spec := range specs {
		sources = append(sources, s.scanProviderTranscriptSource(spec, scanIn))
	}

	if ocSources := s.scanOpenCode(scanCtx, agg, mtimeSinceMs, retentionCutoffMs, in.ForceRefresh); len(ocSources) > 0 {
		sources = append(sources, ocSources...)
	}
	if agSources := s.scanAntigravity(scanCtx, agg, in.ForceRefresh); len(agSources) > 0 {
		sources = append(sources, agSources...)
	}
	if curSources := s.scanCursor(ctx, agg, windowStartMs, retentionCutoffMs, in.ForceRefresh); len(curSources) > 0 {
		sources = append(sources, curSources...)
	}

	s.mu.Lock()
	if s.caches.coveredSinceMs == nil || windowStartMs < *s.caches.coveredSinceMs {
		v := windowStartMs
		s.caches.coveredSinceMs = &v
	}
	syncFlush := s.shouldSyncSaveScanCacheLocked()
	s.scheduleSaveScanCacheLocked()
	s.mu.Unlock()
	if syncFlush {
		s.FlushCache()
	}
	if err := ctx.Err(); err != nil {
		return kongproto.Summary{}, err
	}
	if err := scanCtx.Err(); err != nil {
		return kongproto.Summary{}, err
	}

	buckets := agg.finish()
	elapsedMs := s.now().Sub(startedAt).Milliseconds()
	return kongproto.Summary{
		ContractVersion: kongproto.ContractVersion,
		ReadAt:          s.now().UTC().Format(time.RFC3339Nano),
		TimeZone:        tzName,
		SinceDay:        in.SinceDay,
		UntilDay:        in.UntilDay,
		Resolution:      resMode,
		SinceTime:       in.SinceTime,
		UntilTime:       in.UntilTime,
		Buckets:         buckets,
		Sources:         sources,
		Pricing:         pricing,
		ScanDurationMs:  elapsedMs,
		Settings:        settings.Redacted(),
	}, nil
}

type transcriptScanJob struct {
	idx      int
	cand     transcriptFileCandidate
	provider kongproto.ProviderKind
	prev     *cachedTranscriptFile
}

type transcriptScanOutput struct {
	idx      int
	path     string
	provider kongproto.ProviderKind
	size     int64
	mtime    int64
	res      transcriptReadOutput
	cached   *cachedTranscriptFile
	err      error
}

type summaryProviderScanInput struct {
	scanCtx           context.Context
	agg               *aggregator
	mtimeSinceMs      int64
	retentionCutoffMs int64
}

func (s *Service) scanProviderTranscriptSource(spec providerDirSpec, in summaryProviderScanInput) kongproto.UsageSource {
	cands, volID, status, statusMsg := collectProviderFiles(spec, in.mtimeSinceMs)
	src := kongproto.UsageSource{
		Fingerprint: kongproto.SourceFingerprint{
			HostID:           s.hostID,
			Provider:         spec.provider,
			ResolvedHomePath: spec.homePath,
			VolumeID:         volID,
		},
		Status:  status,
		Message: statusMsg,
	}
	if status == kongproto.SourceStatusMissing || status == kongproto.SourceStatusFailed {
		return src
	}

	// Collect live paths so retained deleted files within retentionDays remain counted.
	livePaths := make(map[string]bool, len(cands))
	for _, c := range cands {
		livePaths[c.path] = true
	}

	var jobs []transcriptScanJob
	cachedResults := make([]*cachedTranscriptFile, len(cands))

	s.mu.Lock()
	for i, c := range cands {
		prev := s.caches.fileCache[c.path]
		if prev != nil && prev.Provider == spec.provider && prev.Size == c.size && prev.MtimeNano == c.mtimeNano {
			cachedResults[i] = prev
		} else {
			jobs = append(jobs, transcriptScanJob{
				idx:      i,
				cand:     c,
				provider: spec.provider,
				prev:     prev,
			})
		}
	}
	// Include deleted files still within retention window.
	var retainedFiles []*cachedTranscriptFile
	for path, entry := range s.caches.fileCache {
		if entry == nil || entry.Provider != spec.provider || livePaths[path] {
			continue
		}
		// If .jsonl was compressed into .jsonl.zst, evict the .jsonl cache entry.
		if strings.HasSuffix(strings.ToLower(path), ".jsonl") && livePaths[path+".zst"] {
			delete(s.caches.fileCache, path)
			s.caches.cacheDirty = true
			continue
		}
		mtimeMs := entry.MtimeNano / int64(time.Millisecond)
		if in.retentionCutoffMs > 0 && mtimeMs < in.retentionCutoffMs {
			delete(s.caches.fileCache, path)
			s.caches.cacheDirty = true
			continue
		}
		if in.mtimeSinceMs == 0 || mtimeMs >= in.mtimeSinceMs {
			retainedFiles = append(retainedFiles, entry)
		}
	}
	s.mu.Unlock()

	outputs := runTranscriptScanWorkers(in.scanCtx, jobs)
	src.SkippedFiles += s.commitScannedTranscriptOutputs(outputs, cachedResults)

	providerSessions := make(map[string]struct{})
	feedRecords := func(recs []UsageRecord) {
		for _, rec := range recs {
			if s.tierResolver != nil && rec.Provider == kongproto.ProviderCodex && rec.Speed == "" && rec.UnresolvedServiceTierTurnID != "" {
				if sp := s.tierResolver(rec.SessionID, rec.UnresolvedServiceTierTurnID, rec.Model); sp != "" {
					rec.Speed = sp
				}
			}
			if in.agg.add(rec) && rec.SessionID != "" {
				providerSessions[rec.SessionID] = struct{}{}
			}
		}
	}
	for _, entry := range cachedResults {
		if entry == nil {
			continue
		}
		src.ScannedFiles++
		if entry.AgentState != nil {
			src.MalformedRecords += entry.AgentState.MalformedRecords
		}
		feedRecords(entry.Records)
		feedRecords(entry.TailRecords)
	}
	for _, entry := range retainedFiles {
		src.ScannedFiles++
		feedRecords(entry.Records)
		feedRecords(entry.TailRecords)
	}
	src.DistinctSessions = len(providerSessions)
	if src.SkippedFiles > 0 && src.Status == kongproto.SourceStatusOK {
		src.Status = kongproto.SourceStatusPartial
	}
	return src
}

func runTranscriptScanWorkers(scanCtx context.Context, jobs []transcriptScanJob) []transcriptScanOutput {
	outputs := make([]transcriptScanOutput, len(jobs))
	if len(jobs) == 0 {
		return outputs
	}
	jobCh := make(chan int, len(jobs))
	for j := range jobs {
		jobCh <- j
	}
	close(jobCh)

	var wg sync.WaitGroup
	workers := min(defaultScanWorkers(), len(jobs))
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobCh {
				if scanCtx.Err() != nil {
					outputs[j] = transcriptScanOutput{idx: jobs[j].idx, err: scanCtx.Err()}
					continue
				}
				job := jobs[j]
				res, rErr := readTranscriptFile(job.cand.path, job.provider, job.cand.size, job.prev)
				outputs[j] = transcriptScanOutput{
					idx:      job.idx,
					path:     job.cand.path,
					provider: job.provider,
					size:     job.cand.size,
					mtime:    job.cand.mtimeNano,
					res:      res,
					cached:   job.prev,
					err:      rErr,
				}
			}
		}()
	}
	wg.Wait()
	return outputs
}

func (s *Service) commitScannedTranscriptOutputs(outputs []transcriptScanOutput, cachedResults []*cachedTranscriptFile) int {
	skipped := 0
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, out := range outputs {
		if out.err != nil {
			skipped++
			continue
		}
		var combined []UsageRecord
		if out.res.resumed && out.cached != nil && len(out.cached.Records) > 0 {
			combined = make([]UsageRecord, 0, len(out.cached.Records)+len(out.res.records))
			combined = append(combined, out.cached.Records...)
			combined = append(combined, out.res.records...)
		} else {
			combined = out.res.records
		}
		combined = compactUsageRecords(combined)
		if s.tierResolver != nil && out.provider == kongproto.ProviderCodex {
			for k := range combined {
				if combined[k].UnresolvedServiceTierTurnID != "" {
					sp := s.tierResolver(combined[k].SessionID, combined[k].UnresolvedServiceTierTurnID, combined[k].Model)
					if sp != "" {
						combined[k].Speed = sp
					}
				}
			}
			for k := range out.res.tailRecords {
				if out.res.tailRecords[k].UnresolvedServiceTierTurnID != "" {
					sp := s.tierResolver(out.res.tailRecords[k].SessionID, out.res.tailRecords[k].UnresolvedServiceTierTurnID, out.res.tailRecords[k].Model)
					if sp != "" {
						out.res.tailRecords[k].Speed = sp
					}
				}
			}
		}
		entry := &cachedTranscriptFile{
			Provider:     out.provider,
			Size:         out.size,
			MtimeNano:    out.mtime,
			ResumeOffset: out.res.resumeOffset,
			GuardLen:     out.res.guardLen,
			GuardHash:    out.res.guardHash,
			AgentState:   out.res.agentState,
			PiState:      out.res.piState,
			Records:      combined,
			TailRecords:  out.res.tailRecords,
		}
		s.caches.fileCache[out.path] = entry
		s.caches.cacheDirty = true
		cachedResults[out.idx] = entry
	}
	return skipped
}

// Limits returns live quota limits for all configured providers and CLIProxyAPI hubs on this host.
func (s *Service) Limits(ctx context.Context, refresh bool) kongproto.LimitsSnapshot {
	now := s.now().UTC().Format(time.RFC3339Nano)
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	var (
		codexAccounts    []kongproto.ProviderAccountLimits
		claudeAccounts   []kongproto.ProviderAccountLimits
		cursorAccounts   []kongproto.ProviderAccountLimits
		grokAccounts     []kongproto.ProviderAccountLimits
		openCodeAccounts []kongproto.ProviderAccountLimits
		hubAccounts      []kongproto.ProviderAccountLimits
		hubErrors        []string
	)
	var wg sync.WaitGroup

	wg.Add(6)
	go func() {
		defer wg.Done()
		if s.limitsProvider != nil {
			codexAccounts = s.limitsProvider(probeCtx, refresh)
			needsFallback := false
			for _, acc := range codexAccounts {
				if acc.Driver == kongproto.ProviderCodex &&
					(acc.UnavailableReason == "probeFailed" || acc.UnavailableReason == "unavailable") &&
					len(acc.Windows) == 0 && !kongproto.HasDisplayableCredits(acc.Credits) {
					needsFallback = true
					break
				}
			}
			if needsFallback {
				codexAccounts = applyCodexRolloutFallback(codexAccounts, s.readFallbackCodexRolloutLimits(), s.now().UTC())
			}
		} else {
			codexAccounts = s.readFallbackCodexRolloutLimits()
		}
	}()
	go func() {
		defer wg.Done()
		claudeAccounts = s.probeClaudeLimits(probeCtx, refresh)
	}()
	go func() {
		defer wg.Done()
		cursorAccounts = s.probeCursorLimits(probeCtx, refresh)
	}()
	go func() {
		defer wg.Done()
		grokAccounts = s.probeGrokLimits(probeCtx, refresh)
	}()
	go func() {
		defer wg.Done()
		openCodeAccounts = s.probeOpenCodeGoLimits(probeCtx, refresh)
	}()
	go func() {
		defer wg.Done()
		hubAccounts, hubErrors = s.probeCliproxyLimitSources(probeCtx, refresh)
	}()
	wg.Wait()

	var accounts []kongproto.ProviderAccountLimits
	for _, list := range [][]kongproto.ProviderAccountLimits{
		codexAccounts, claudeAccounts, grokAccounts, cursorAccounts, openCodeAccounts, hubAccounts,
	} {
		for _, a := range list {
			if a.Driver != "" {
				accounts = append(accounts, a)
			}
		}
	}
	return kongproto.LimitsSnapshot{
		HostID:       s.hostID,
		ReadAt:       now,
		Accounts:     accounts,
		SourceErrors: hubErrors,
	}
}

// ConsumeResetCredit redeems a rate-limit reset credit for a native provider or CLIProxyAPI hub.
func (s *Service) ConsumeResetCredit(ctx context.Context, in kongproto.ConsumeResetCreditInput) (kongproto.ConsumeResetCreditResult, error) {
	s.quotas.redeemMu.Lock()
	defer s.quotas.redeemMu.Unlock()

	if in.SourceID != "" {
		return s.consumeCliproxyResetCredit(ctx, in)
	}
	reqID := strings.TrimSpace(in.RequestID)
	if reqID == "" {
		var b [16]byte
		_, _ = rand.Read(b[:])
		reqID = hex.EncodeToString(b[:])
	}
	switch in.Driver {
	case kongproto.ProviderCodex:
		if s.codexRedeemFunc == nil {
			return kongproto.ConsumeResetCreditResult{}, errors.New("Codex reset credit redemption is unavailable.")
		}
		outcome, err := s.codexRedeemFunc(ctx, reqID)
		if err != nil {
			return kongproto.ConsumeResetCreditResult{}, err
		}
		return kongproto.ConsumeResetCreditResult{Outcome: outcome}, nil
	case kongproto.ProviderClaude:
		return s.consumeClaudeResetCredit(ctx, in.CreditID, reqID)
	default:
		return kongproto.ConsumeResetCreditResult{}, fmt.Errorf("reset credits are not supported for %s", in.Driver)
	}
}

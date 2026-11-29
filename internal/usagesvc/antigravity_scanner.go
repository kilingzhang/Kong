package usagesvc

import (
	"context"
	"fmt"
	"io/fs"
	"kong/internal/kongproto"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

func (s *Service) antigravityDirs() []antigravityDirSpec {
	var roots []string
	configured := strings.TrimSpace(s.getenv("ANTIGRAVITY_DATA_DIR"))
	if strings.EqualFold(configured, "none") || strings.EqualFold(configured, "off") {
		return nil
	}
	if configured != "" {
		for _, part := range strings.Split(configured, ",") {
			if p := strings.TrimSpace(part); p != "" {
				roots = append(roots, s.expandPath(p))
			}
		}
	} else {
		for _, name := range []string{"antigravity", "antigravity-cli", "antigravity-ide", "antigravity-backup"} {
			roots = append(roots, filepath.Join(s.homeDir, ".gemini", name))
		}
		roots = append(roots, filepath.Join(s.homeDir, ".config", "antigravity"))
	}

	appendACPDirs := func(pattern string) {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			return
		}
		sort.Strings(matches)
		roots = append(roots, matches...)
	}
	if s.stateDir != "" {
		appendACPDirs(filepath.Join(s.stateDir, "providers", "antigravity", "*", "antigravity-acp"))
	}

	seen := make(map[string]bool)
	var specs []antigravityDirSpec
	for _, root := range roots {
		abs, err := filepath.Abs(root)
		if err != nil {
			abs = filepath.Clean(root)
		}
		resolvedRoot := abs
		if real, err := filepath.EvalSymlinks(abs); err == nil {
			resolvedRoot = real
		}
		scanDir := resolvedRoot
		nested := filepath.Join(resolvedRoot, "conversations")
		if info, err := os.Stat(nested); err == nil && info.IsDir() {
			scanDir = nested
			if real, err := filepath.EvalSymlinks(nested); err == nil {
				scanDir = real
			}
		}
		if seen[scanDir] {
			continue
		}
		seen[scanDir] = true
		specs = append(specs, antigravityDirSpec{
			homePath: resolvedRoot,
			scanDir:  scanDir,
		})
	}
	return specs
}

type agyFileCandidate struct {
	root        string
	path        string
	canonical   string
	size        int64
	mtimeNano   int64
	fingerprint string
}

type agyGroup struct {
	antigravityCandidate
	parent    int
	size      int
	owner     int
	fileIndex int
}

type agyDirScanMeta struct {
	spec       antigravityDirSpec
	volumeID   string
	status     kongproto.SourceStatus
	msg        string
	fileCount  int
	skippedCnt int
	sessions   map[string]struct{}
}

func collectAntigravityCandidates(specs []antigravityDirSpec) ([]*agyDirScanMeta, []agyFileCandidate, map[string]bool) {
	visitedDBs := make(map[string]bool)
	visitedDirs := make(map[string]bool)
	dirMetas := make([]*agyDirScanMeta, len(specs))
	var cands []agyFileCandidate

	for dirIdx, spec := range specs {
		meta := &agyDirScanMeta{
			spec:     spec,
			sessions: make(map[string]struct{}),
		}
		dirMetas[dirIdx] = meta

		info, err := os.Stat(spec.scanDir)
		if err != nil {
			if os.IsNotExist(err) {
				meta.status = kongproto.SourceStatusMissing
			} else {
				meta.status = kongproto.SourceStatusFailed
				meta.msg = err.Error()
			}
			continue
		}
		if !info.IsDir() {
			meta.status = kongproto.SourceStatusMissing
			continue
		}
		meta.volumeID = statVolumeID(spec.scanDir, info)
		meta.status = kongproto.SourceStatusOK

		var walkDir func(dir string)
		walkDir = func(dir string) {
			if visitedDirs[dir] {
				return
			}
			visitedDirs[dir] = true
			entries, err := os.ReadDir(dir)
			if err != nil {
				if !os.IsNotExist(err) {
					meta.status = kongproto.SourceStatusPartial
					if meta.msg == "" {
						meta.msg = err.Error()
					}
				}
				return
			}
			sort.Slice(entries, func(i, j int) bool {
				return entries[i].Name() < entries[j].Name()
			})
			for _, ent := range entries {
				full := filepath.Join(dir, ent.Name())
				linfo, err := os.Lstat(full)
				if err != nil || linfo.Mode()&fs.ModeSymlink != 0 {
					continue
				}
				if linfo.IsDir() {
					walkDir(full)
					continue
				}
				if !strings.HasSuffix(strings.ToLower(ent.Name()), ".db") {
					continue
				}
				canonical := full
				if real, err := filepath.EvalSymlinks(full); err == nil {
					canonical = real
				}
				if visitedDBs[canonical] {
					continue
				}
				visitedDBs[canonical] = true

				sz, mtNano, dbPart, err := statDBFingerprintPart(full)
				if err != nil {
					meta.skippedCnt++
					continue
				}
				walPart := "-"
				if _, _, wp, wErr := statDBFingerprintPart(full + "-wal"); wErr == nil {
					walPart = wp
				}
				cands = append(cands, agyFileCandidate{
					root:        spec.scanDir,
					path:        full,
					canonical:   canonical,
					size:        sz,
					mtimeNano:   mtNano,
					fingerprint: dbPart + "/" + walPart,
				})
			}
		}
		walkDir(spec.scanDir)
	}
	return dirMetas, cands, visitedDBs
}

func (s *Service) loadAntigravityDecodedDBs(
	ctx context.Context,
	cands []agyFileCandidate,
	dirByScanPath map[string]*agyDirScanMeta,
	visitedDBs map[string]bool,
) []*cachedAntigravityDB {
	type agyJob struct {
		idx  int
		cand agyFileCandidate
	}
	type agyOut struct {
		idx int
		db  *cachedAntigravityDB
		err error
	}

	decoded := make([]*cachedAntigravityDB, len(cands))
	var jobs []agyJob

	s.mu.Lock()
	for i, c := range cands {
		prev := s.caches.antigravityCache[c.canonical]
		if prev != nil && prev.Fingerprint == c.fingerprint {
			decoded[i] = prev
		} else {
			jobs = append(jobs, agyJob{idx: i, cand: c})
		}
	}
	for k := range s.caches.antigravityCache {
		if !visitedDBs[k] {
			delete(s.caches.antigravityCache, k)
			s.caches.cacheDirty = true
		}
	}
	s.mu.Unlock()

	if len(jobs) == 0 {
		return decoded
	}

	outs := make([]agyOut, len(jobs))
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
				if ctx.Err() != nil {
					outs[j] = agyOut{idx: jobs[j].idx, err: ctx.Err()}
					continue
				}
				c := jobs[j].cand
				sessionID := strings.TrimSuffix(filepath.Base(c.path), filepath.Ext(c.path))
				fallbackMs := c.mtimeNano / int64(timeMS)
				res, err := readAntigravityDB(c.path, sessionID, fallbackMs)
				if err == nil && res != nil {
					res.Fingerprint = c.fingerprint
					res.MtimeNano = c.mtimeNano
				}
				outs[j] = agyOut{idx: jobs[j].idx, db: res, err: err}
			}
		}()
	}
	wg.Wait()

	s.mu.Lock()
	for _, out := range outs {
		c := cands[out.idx]
		if out.err != nil || out.db == nil {
			if dm := dirByScanPath[c.root]; dm != nil {
				dm.skippedCnt++
			}
			continue
		}
		s.caches.antigravityCache[c.canonical] = out.db
		s.caches.cacheDirty = true
		decoded[out.idx] = out.db
	}
	s.mu.Unlock()
	return decoded
}

func mergeAntigravityCandidateGroups(
	decoded []*cachedAntigravityDB,
	cands []agyFileCandidate,
	dirByScanPath map[string]*agyDirScanMeta,
	models map[int64]*string,
) []agyGroup {
	identities := make(map[string]int)
	var groups []agyGroup

	var find func(int) int
	find = func(idx int) int {
		root := idx
		for groups[root].parent != root {
			root = groups[root].parent
		}
		for idx != root {
			parent := groups[idx].parent
			groups[idx].parent = root
			idx = parent
		}
		return root
	}

	merge := func(left, right int) int {
		a, b := find(left), find(right)
		if a == b {
			return a
		}
		if groups[a].size < groups[b].size {
			a, b = b, a
		}
		target, source := &groups[a], &groups[b]
		first := target
		if source.owner < target.owner {
			first = source
		}
		bestModel := first
		if source.ModelQuality != target.ModelQuality {
			if source.ModelQuality > target.ModelQuality {
				bestModel = source
			} else {
				bestModel = target
			}
		}
		bestTime := target
		if source.TimestampQuality > target.TimestampQuality ||
			(source.TimestampQuality == target.TimestampQuality && source.Record.TimestampMs < target.Record.TimestampMs) {
			bestTime = source
		}
		merged := first.Record
		merged.Model = bestModel.Record.Model
		merged.TimestampMs = bestTime.Record.TimestampMs
		x, y := target.Record.Totals, source.Record.Totals
		merged.Totals = kongproto.TokenTotals{
			UncachedInputTokens: max(x.UncachedInputTokens, y.UncachedInputTokens),
			CachedInputTokens:   max(x.CachedInputTokens, y.CachedInputTokens),
			CacheCreationTokens: max(x.CacheCreationTokens, y.CacheCreationTokens),
			OutputTokens:        max(x.OutputTokens, y.OutputTokens),
			ReasoningTokens:     max(x.ReasoningTokens, y.ReasoningTokens),
		}
		target.Record = merged
		target.TimestampQuality = bestTime.TimestampQuality
		target.ModelQuality = bestModel.ModelQuality
		target.owner = first.owner
		target.fileIndex = first.fileIndex
		target.size += source.size
		source.parent = a
		return a
	}

	for fileIdx, db := range decoded {
		if db == nil {
			continue
		}
		if dm := dirByScanPath[cands[fileIdx].root]; dm != nil {
			dm.fileCount++
		}
		for _, cand := range db.Candidates {
			learnedPtr, hasLearned := models[cand.ModelID]
			learned := ""
			if learnedPtr != nil {
				learned = *learnedPtr
			}
			fallback := ""
			if !hasLearned || learnedPtr != nil {
				fallback = antigravityModelIDs[cand.ModelID]
			}
			model := ""
			if cand.ModelQuality == 4 {
				model = cand.Record.Model
			}
			model = firstNonEmptyStr(model, learned, fallback, cand.Record.Model)
			if model == "" {
				if cand.ModelID > 0 {
					model = fmt.Sprintf("antigravity-model-%d", cand.ModelID)
				} else {
					model = "antigravity-unknown"
				}
			}
			mq := cand.ModelQuality
			if mq != 4 {
				if learned != "" {
					mq = 3
				} else if fallback != "" {
					mq = 2
				}
			}
			resolvedCand := cand
			resolvedCand.Record.Model = model
			resolvedCand.ModelQuality = mq

			gIdx := len(groups)
			groups = append(groups, agyGroup{
				antigravityCandidate: resolvedCand,
				parent:               gIdx,
				size:                 1,
				owner:                gIdx,
				fileIndex:            fileIdx,
			})
			for _, key := range resolvedCand.Keys {
				if existing, ok := identities[key]; ok {
					merge(gIdx, existing)
				}
				identities[key] = gIdx
			}
		}
	}
	return groups
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func (s *Service) scanAntigravity(ctx context.Context, agg *aggregator, forceRefresh bool) []kongproto.UsageSource {
	specs := s.antigravityDirs()
	if len(specs) == 0 {
		return nil
	}
	dirMetas, cands, visitedDBs := collectAntigravityCandidates(specs)
	dirByScanPath := make(map[string]*agyDirScanMeta, len(dirMetas))
	for _, dm := range dirMetas {
		dirByScanPath[dm.spec.scanDir] = dm
	}
	decoded := s.loadAntigravityDecodedDBs(ctx, cands, dirByScanPath, visitedDBs)

	models := make(map[int64]*string)
	for _, db := range decoded {
		if db == nil {
			continue
		}
		for id, model := range db.Models {
			rememberAntigravityModel(models, id, model)
		}
	}

	groups := mergeAntigravityCandidateGroups(decoded, cands, dirByScanPath, models)
	for i := range groups {
		if groups[i].parent != i {
			continue
		}
		rec := groups[i].Record
		if rm := antigravityRateModel(rec.Model); rm != rec.Model {
			rec.RateModel = rm
		}
		if agg.add(rec) && rec.SessionID != "" {
			if dm := dirByScanPath[cands[groups[i].fileIndex].root]; dm != nil {
				dm.sessions[rec.SessionID] = struct{}{}
			}
		}
	}

	sources := make([]kongproto.UsageSource, 0, len(dirMetas))
	for _, dm := range dirMetas {
		st := dm.status
		msg := dm.msg
		if dm.skippedCnt > 0 && st == kongproto.SourceStatusOK {
			st = kongproto.SourceStatusPartial
			if msg == "" {
				msg = "Some Antigravity history could not be read."
			}
		}
		sources = append(sources, kongproto.UsageSource{
			Fingerprint: kongproto.SourceFingerprint{
				HostID:           s.hostID,
				Provider:         kongproto.ProviderAntigravity,
				ResolvedHomePath: dm.spec.homePath,
				VolumeID:         dm.volumeID,
			},
			Status:           st,
			ScannedFiles:     dm.fileCount,
			SkippedFiles:     dm.skippedCnt,
			DistinctSessions: len(dm.sessions),
			Message:          msg,
		})
	}
	return sources
}

const timeMS = int64(1_000_000)

// AntigravityRateModel maps an Antigravity model name (which may carry effort/tier suffixes)
// to its corresponding pricing table key.
func AntigravityRateModel(model string) string {
	return antigravityRateModel(model)
}

// AntigravityStepUsage represents one deduplicated LLM generation call recorded in an Antigravity trajectory DB.
type AntigravityStepUsage struct {
	StepIdx      int64
	HasStepIdx   bool
	DurationNs   int64
	IsCompaction bool
	IsImageGen   bool
	TimestampMs  int64
	Model        string
	RateModel    string
	Totals       kongproto.TokenTotals
}

type agyStepUsageGroup struct {
	parent       int
	size         int
	order        int
	stepIdx      int64
	hasStepIdx   bool
	durationNs   int64
	isCompaction bool
	isImageGen   bool
	modelQuality int
	tsQuality    int
	rec          UsageRecord
}

func resolveAntigravityStepCandidateModel(cand antigravityCandidate, models map[int64]*string) (string, int) {
	learnedPtr, hasLearned := models[cand.ModelID]
	learned := ""
	if learnedPtr != nil {
		learned = *learnedPtr
	}
	fallback := ""
	if !hasLearned || learnedPtr != nil {
		fallback = antigravityModelIDs[cand.ModelID]
	}
	model := ""
	if cand.ModelQuality == 4 {
		model = cand.Record.Model
	}
	if model == "" {
		model = learned
	}
	if model == "" {
		model = fallback
	}
	if model == "" {
		model = cand.Record.Model
	}
	if model == "" && cand.ModelID > 0 {
		model = fmt.Sprintf("model-%d", cand.ModelID)
	}
	mq := cand.ModelQuality
	if isAntigravityConcreteModel(model) {
		mq = 4
	}
	return model, mq
}

// LoadAntigravityConversationUsage reads deduplicated per-call token usage and model metadata
// from one Antigravity conversation SQLite DB (including its active WAL).
func LoadAntigravityConversationUsage(dbPath string) ([]AntigravityStepUsage, error) {
	p := strings.TrimSpace(dbPath)
	if p == "" {
		return nil, nil
	}
	st, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	sessionID := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
	fallbackMs := st.ModTime().UnixNano() / timeMS
	dbRes, err := readAntigravityDB(p, sessionID, fallbackMs)
	if err != nil {
		return nil, err
	}
	if dbRes == nil || len(dbRes.Candidates) == 0 {
		return nil, nil
	}

	identities := make(map[string]int, len(dbRes.Candidates))
	groups := make([]agyStepUsageGroup, 0, len(dbRes.Candidates))

	var find func(int) int
	find = func(idx int) int {
		root := idx
		for groups[root].parent != root {
			root = groups[root].parent
		}
		for idx != root {
			parent := groups[idx].parent
			groups[idx].parent = root
			idx = parent
		}
		return root
	}
	merge := func(left, right int) int {
		a := find(left)
		b := find(right)
		if a == b {
			return a
		}
		if groups[a].size < groups[b].size {
			a, b = b, a
		}
		t := &groups[a]
		s := &groups[b]
		if s.modelQuality > t.modelQuality || (s.modelQuality == t.modelQuality && t.rec.Model == "" && s.rec.Model != "") {
			t.rec.Model = s.rec.Model
			t.modelQuality = s.modelQuality
		}
		if s.tsQuality > t.tsQuality || (s.tsQuality == t.tsQuality && s.rec.TimestampMs > 0 && (t.rec.TimestampMs == 0 || s.rec.TimestampMs < t.rec.TimestampMs)) {
			t.rec.TimestampMs = s.rec.TimestampMs
			t.tsQuality = s.tsQuality
		}
		if !t.hasStepIdx && s.hasStepIdx {
			t.stepIdx = s.stepIdx
			t.hasStepIdx = true
		} else if t.hasStepIdx && s.hasStepIdx && s.stepIdx < t.stepIdx {
			t.stepIdx = s.stepIdx
		}
		if t.durationNs <= 0 && s.durationNs > 0 {
			t.durationNs = s.durationNs
		}
		t.isCompaction = t.isCompaction || s.isCompaction
		t.isImageGen = t.isImageGen || s.isImageGen
		if s.order < t.order {
			t.order = s.order
		}
		x := t.rec.Totals
		y := s.rec.Totals
		t.rec.Totals = kongproto.TokenTotals{
			UncachedInputTokens: max(x.UncachedInputTokens, y.UncachedInputTokens),
			CachedInputTokens:   max(x.CachedInputTokens, y.CachedInputTokens),
			CacheCreationTokens: max(x.CacheCreationTokens, y.CacheCreationTokens),
			OutputTokens:        max(x.OutputTokens, y.OutputTokens),
			ReasoningTokens:     max(x.ReasoningTokens, y.ReasoningTokens),
		}
		t.size += s.size
		s.parent = a
		return a
	}

	for i, cand := range dbRes.Candidates {
		model, mq := resolveAntigravityStepCandidateModel(cand, dbRes.Models)
		rec := cand.Record
		rec.Model = model

		idx := len(groups)
		groups = append(groups, agyStepUsageGroup{
			parent:       idx,
			size:         1,
			order:        i,
			stepIdx:      cand.StepIdx,
			hasStepIdx:   cand.HasStepIdx,
			durationNs:   cand.DurationNs,
			isCompaction: cand.IsCompaction,
			isImageGen:   cand.IsImageGen,
			modelQuality: mq,
			tsQuality:    cand.TimestampQuality,
			rec:          rec,
		})
		root := idx
		for _, key := range cand.Keys {
			if existing, ok := identities[key]; ok {
				root = merge(root, existing)
			} else {
				identities[key] = root
			}
		}
	}

	out := make([]AntigravityStepUsage, 0, len(groups))
	for i := range groups {
		if groups[i].parent != i {
			continue
		}
		g := groups[i]
		m := strings.TrimSpace(g.rec.Model)
		if m == "" {
			m = "unknown"
		}
		out = append(out, AntigravityStepUsage{
			StepIdx:      g.stepIdx,
			HasStepIdx:   g.hasStepIdx,
			DurationNs:   g.durationNs,
			IsCompaction: g.isCompaction,
			IsImageGen:   g.isImageGen,
			TimestampMs:  g.rec.TimestampMs,
			Model:        m,
			RateModel:    antigravityRateModel(m),
			Totals:       g.rec.Totals,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].HasStepIdx && out[j].HasStepIdx && out[i].StepIdx != out[j].StepIdx {
			return out[i].StepIdx < out[j].StepIdx
		}
		if out[i].TimestampMs != out[j].TimestampMs {
			return out[i].TimestampMs < out[j].TimestampMs
		}
		return out[i].StepIdx < out[j].StepIdx
	})
	return out, nil
}

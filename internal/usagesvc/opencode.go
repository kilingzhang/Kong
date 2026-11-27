package usagesvc

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var openCodeDBNameRE = regexp.MustCompile(`^opencode(?:-[a-zA-Z0-9_-]+)?\.db$`)

type cachedOpenCodeDB struct {
	Fingerprint    string        `json:"fp"`
	CoveredSinceMs int64         `json:"coveredSinceMs,omitempty"`
	Records        []UsageRecord `json:"records,omitempty"`
}

type openCodeRowCacheEntry struct {
	Updated  int64
	HasUpd   bool
	DataSize int
	Created  int64
	Record   *UsageRecord
}

type openCodeTableRowCache struct {
	Version string
	Rows    map[int64]openCodeRowCacheEntry
}

func (s *Service) openCodeDataDirs() []string {
	raw := strings.TrimSpace(s.getenv("OPENCODE_DATA_DIR"))
	if strings.EqualFold(raw, "off") || strings.EqualFold(raw, "none") {
		return nil
	}
	var candidates []string
	if raw != "" {
		for _, part := range strings.Split(raw, ",") {
			p := s.expandPath(part)
			if p != "" {
				candidates = append(candidates, p)
			}
		}
	} else {
		dataHome := strings.TrimSpace(s.getenv("XDG_DATA_HOME"))
		if dataHome == "" || !filepath.IsAbs(dataHome) {
			dataHome = filepath.Join(s.homeDir, ".local", "share")
		} else {
			dataHome = filepath.Clean(dataHome)
		}
		candidates = append(candidates, filepath.Join(dataHome, "opencode"))
	}
	seen := make(map[string]bool, len(candidates))
	var out []string
	for _, root := range candidates {
		resolved := root
		if rp, err := filepath.EvalSymlinks(root); err == nil && rp != "" {
			resolved = rp
		}
		if seen[resolved] {
			continue
		}
		seen[resolved] = true
		out = append(out, resolved)
	}
	return out
}

func (s *Service) scanOpenCode(
	ctx context.Context,
	agg *aggregator,
	mtimeSinceMs int64,
	retentionCutoffMs int64,
	forceRefresh bool,
) []UsageSource {
	roots := s.openCodeDataDirs()
	if len(roots) == 0 {
		return nil
	}
	out := make([]UsageSource, 0, len(roots))
	for _, root := range roots {
		if ctx.Err() != nil {
			break
		}
		src := s.scanOpenCodeRoot(ctx, root, agg, mtimeSinceMs, retentionCutoffMs, forceRefresh)
		out = append(out, src)
	}
	return out
}

type openCodeForkRule struct {
	Parent        string
	LastCopiedSeq int64
	Created       int64
}

func (s *Service) scanOpenCodeRoot(
	ctx context.Context,
	root string,
	agg *aggregator,
	mtimeSinceMs int64,
	retentionCutoffMs int64,
	forceRefresh bool,
) UsageSource {
	src := UsageSource{
		Fingerprint: SourceFingerprint{
			HostID:           s.hostID,
			Provider:         ProviderOpenCode,
			ResolvedHomePath: root,
		},
		Status: SourceStatusMissing,
	}

	info, err := os.Stat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return src
		}
		src.Status = SourceStatusFailed
		src.Message = err.Error()
		return src
	}
	if !info.IsDir() {
		return src
	}
	src.Fingerprint.VolumeID = statVolumeID(root, info)

	entries, err := os.ReadDir(root)
	if err != nil {
		src.Status = SourceStatusPartial
		src.Message = err.Error()
		return src
	}

	var dbNames []string
	for _, d := range entries {
		name := d.Name()
		if !openCodeDBNameRE.MatchString(name) {
			continue
		}
		p := filepath.Join(root, name)
		li, lErr := os.Lstat(p)
		if lErr != nil || !li.Mode().IsRegular() {
			continue
		}
		dbNames = append(dbNames, name)
	}
	sort.Slice(dbNames, func(i, j int) bool {
		if dbNames[i] == "opencode.db" {
			return true
		}
		if dbNames[j] == "opencode.db" {
			return false
		}
		return dbNames[i] < dbNames[j]
	})

	effectiveSince := mtimeSinceMs
	if retentionCutoffMs > 0 && (effectiveSince == 0 || retentionCutoffMs < effectiveSince) {
		effectiveSince = retentionCutoffMs
	}

	found := false
	hadErr := false
	seenDedupe := make(map[string]bool)
	sessions := make(map[string]struct{})
	var msgErr string

	for _, name := range dbNames {
		if ctx.Err() != nil {
			hadErr = true
			break
		}
		dbPath := filepath.Join(root, name)
		found = true

		_, _, mainStat, mErr := statDBFingerprintPart(dbPath)
		if mErr != nil {
			mainStat = "none"
		}
		_, _, walStat, wErr := statDBFingerprintPart(dbPath + "-wal")
		if wErr != nil {
			walStat = "none"
		}
		fp := mainStat + "|" + walStat

		s.mu.Lock()
		cached := s.caches.openCodeCache[dbPath]
		s.mu.Unlock()

		var recs []UsageRecord
		if cached != nil && cached.Fingerprint == fp && (cached.CoveredSinceMs == 0 || (effectiveSince > 0 && cached.CoveredSinceMs <= effectiveSince)) {
			recs = cached.Records
		} else {
			var rErr error
			recs, rErr = s.readOpenCodeDB(ctx, dbPath, mainStat, walStat, effectiveSince, retentionCutoffMs, forceRefresh)
			if rErr != nil {
				src.SkippedFiles++
				hadErr = true
				if msgErr == "" {
					msgErr = rErr.Error()
				}
				continue
			}
			s.mu.Lock()
			if s.caches.openCodeCache == nil {
				s.caches.openCodeCache = make(map[string]*cachedOpenCodeDB)
			}
			s.caches.openCodeCache[dbPath] = &cachedOpenCodeDB{
				Fingerprint:    fp,
				CoveredSinceMs: effectiveSince,
				Records:        recs,
			}
			s.caches.cacheDirty = true
			s.mu.Unlock()
		}

		src.ScannedFiles++
		for _, rec := range recs {
			if rec.DedupeKey != "" {
				if seenDedupe[rec.DedupeKey] {
					continue
				}
				seenDedupe[rec.DedupeKey] = true
			}
			if mtimeSinceMs > 0 && rec.TimestampMs < mtimeSinceMs {
				continue
			}
			if agg.add(rec) && rec.SessionID != "" {
				sessions[rec.SessionID] = struct{}{}
			}
		}
	}

	// Legacy storage/message/**/*.json files (deduped against DB messages by opencode:<id>).
	legacyDir := filepath.Join(root, "storage", "message")
	if lfi, lErr := os.Lstat(legacyDir); lErr == nil && lfi.IsDir() {
		found = true
		var legacyFiles []string
		_ = filepath.WalkDir(legacyDir, func(path string, d fs.DirEntry, wErr error) error {
			if wErr != nil {
				hadErr = true
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".json") {
				return nil
			}
			id := strings.TrimSuffix(d.Name(), filepath.Ext(d.Name()))
			if seenDedupe["opencode:"+id] {
				return nil
			}
			fi, iErr := d.Info()
			if iErr != nil {
				hadErr = true
				return nil
			}
			if mtimeSinceMs > 0 && fi.ModTime().UnixMilli() < mtimeSinceMs {
				return nil
			}
			legacyFiles = append(legacyFiles, path)
			return nil
		})
		sort.Strings(legacyFiles)
		for _, path := range legacyFiles {
			if ctx.Err() != nil {
				hadErr = true
				break
			}
			raw, rErr := os.ReadFile(path)
			if rErr != nil {
				src.SkippedFiles++
				hadErr = true
				continue
			}
			src.ScannedFiles++
			base := filepath.Base(path)
			id := strings.TrimSuffix(base, filepath.Ext(base))
			rec := parseOpenCodeMessageWithFallback(raw, openCodeMessageFallback{ID: id})
			if rec == nil {
				continue
			}
			if rec.DedupeKey != "" {
				if seenDedupe[rec.DedupeKey] {
					continue
				}
				seenDedupe[rec.DedupeKey] = true
			}
			if mtimeSinceMs > 0 && rec.TimestampMs < mtimeSinceMs {
				continue
			}
			if agg.add(*rec) && rec.SessionID != "" {
				sessions[rec.SessionID] = struct{}{}
			}
		}
	}

	if !found && !hadErr {
		return src
	}
	src.DistinctSessions = len(sessions)
	if hadErr {
		src.Status = SourceStatusPartial
		src.Message = msgErr
	} else {
		src.Status = SourceStatusOK
	}
	return src
}

func (s *Service) readOpenCodeDB(
	ctx context.Context,
	dbPath string,
	mainStat string,
	walStat string,
	sinceMs int64,
	retentionCutoffMs int64,
	forceRefresh bool,
) ([]UsageRecord, error) {
	db, err := openSQLiteRO(dbPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	msgTbl, hasMsg := db.table("message")
	smTbl, hasSM := db.table("session_message")
	if !hasMsg && !hasSM {
		return nil, fmt.Errorf("missing message/session_message tables in %s", filepath.Base(dbPath))
	}

	// Build fork dedupe rules when session_v2 + session_message(seq) are present.
	forks := make(map[string]openCodeForkRule)
	if sv2Tbl, hasSV2 := db.table("session_v2"); hasSV2 && hasSM {
		seqCol, hasSeqCol := smTbl.colIndex["seq"]
		smIDCol, hasSMIDCol := smTbl.colIndex["id"]
		smSidCol, hasSMSidCol := smTbl.colIndex["session_id"]
		sv2IDCol, ok1 := sv2Tbl.colIndex["id"]
		sv2ParentCol, ok2 := sv2Tbl.colIndex["fork_session_id"]
		sv2CreatedCol, ok3 := sv2Tbl.colIndex["time_created"]
		sv2BoundaryCol, ok4 := sv2Tbl.colIndex["fork_boundary"]
		if hasSeqCol && hasSMIDCol && hasSMSidCol && ok1 && ok2 && ok3 && ok4 {
			type rawFork struct {
				id       string
				parent   string
				created  int64
				bType    string
				msgID    string
				hasMatch bool
				bSeq     int64
				maxSeq   int64
				hasMax   bool
			}
			rawForks := make([]*rawFork, 0)
			neededParents := make(map[string]bool)
			neededMsgIDs := make(map[string]bool)
			maxSV2Col := max(max(sv2IDCol, sv2ParentCol), max(sv2CreatedCol, sv2BoundaryCol))
			_ = db.scanTableCols(sv2Tbl.rootPage, maxSV2Col, sv2Tbl.rowidAliasCol, func(_ int64, cols []sqliteValue) error {
				parent, okP := safeTextCol(cols, sv2ParentCol)
				if !okP || parent == "" {
					return nil
				}
				id, okI := safeTextCol(cols, sv2IDCol)
				created, okC := safeIntCol(cols, sv2CreatedCol)
				bStr, okB := safeTextCol(cols, sv2BoundaryCol)
				if !okI || !okC || !okB || id == "" {
					return nil
				}
				var bObj struct {
					Type      string `json:"type"`
					MessageID string `json:"messageID"`
				}
				if json.Unmarshal([]byte(bStr), &bObj) != nil || bObj.MessageID == "" {
					return nil
				}
				if bObj.Type != "through" && bObj.Type != "before" {
					return nil
				}
				rf := &rawFork{id: id, parent: parent, created: created, bType: bObj.Type, msgID: bObj.MessageID}
				rawForks = append(rawForks, rf)
				neededParents[parent] = true
				neededMsgIDs[bObj.MessageID] = true
				return nil
			})
			if len(rawForks) > 0 {
				parentSeqs := make(map[string][]int64)
				boundarySeqByKey := make(map[string]int64)
				// Only scan seq when session_message matches a needed parent; skip data column if seq precedes data, else read up to seq.
				maxSMForkCol := max(max(smIDCol, smSidCol), seqCol)
				_ = db.scanTableCols(smTbl.rootPage, maxSMForkCol, smTbl.rowidAliasCol, func(_ int64, cols []sqliteValue) error {
					sid, _ := safeTextCol(cols, smSidCol)
					if !neededParents[sid] {
						return nil
					}
					seq, okSeq := safeIntCol(cols, seqCol)
					if !okSeq {
						return nil
					}
					parentSeqs[sid] = append(parentSeqs[sid], seq)
					mid, _ := safeTextCol(cols, smIDCol)
					if neededMsgIDs[mid] {
						boundarySeqByKey[sid+"\x00"+mid] = seq
					}
					return nil
				})
				for _, rf := range rawForks {
					bSeq, okB := boundarySeqByKey[rf.parent+"\x00"+rf.msgID]
					if !okB {
						continue
					}
					var best int64
					hasBest := false
					for _, sq := range parentSeqs[rf.parent] {
						okCmp := sq <= bSeq
						if rf.bType == "before" {
							okCmp = sq < bSeq
						}
						if okCmp && (!hasBest || sq > best) {
							best = sq
							hasBest = true
						}
					}
					if hasBest {
						forks[rf.id] = openCodeForkRule{
							Parent:        rf.parent,
							LastCopiedSeq: best,
							Created:       rf.created,
						}
					}
				}
			}
		}
	}

	resolveOriginal := func(sessionID string, seq int64, created int64) string {
		visited := make(map[string]bool)
		cur := sessionID
		for {
			f, ok := forks[cur]
			if !ok || seq > f.LastCopiedSeq || created >= f.Created || visited[cur] {
				break
			}
			visited[cur] = true
			cur = f.Parent
		}
		return fmt.Sprintf("%s:%d", cur, seq)
	}

	originals := make(map[string]bool)
	var out []UsageRecord

	type tableSpec struct {
		name string
		info sqliteTableInfo
	}
	var tables []tableSpec
	if hasMsg {
		tables = append(tables, tableSpec{name: "message", info: msgTbl})
	}
	if hasSM {
		tables = append(tables, tableSpec{name: "session_message", info: smTbl})
	}

	for _, tbl := range tables {
		if ctx.Err() != nil {
			break
		}
		ci := tbl.info.colIndex
		idCol, hasID := ci["id"]
		sidCol, hasSID := ci["session_id"]
		dataCol, hasData := ci["data"]
		if !hasData {
			continue
		}
		createdCol, hasCreated := ci["time_created"]
		updatedCol, hasUpdated := ci["time_updated"]
		typeCol, hasType := ci["type"]
		seqCol, hasSeq := ci["seq"]

		// Prefix columns MUST stop strictly before dataCol so skipped/cached rows avoid reading data overflow pages.
		prefixMaxCol := -1
		considerPrefix := func(col int, ok bool) {
			if ok && col < dataCol && col > prefixMaxCol {
				prefixMaxCol = col
			}
		}
		considerPrefix(idCol, hasID)
		considerPrefix(sidCol, hasSID)
		considerPrefix(createdCol, hasCreated)
		considerPrefix(updatedCol, hasUpdated)
		if tbl.name == "session_message" {
			considerPrefix(typeCol, hasType)
		}

		fullMaxCol := dataCol
		if tbl.name == "session_message" && len(forks) > 0 && hasSeq && seqCol > fullMaxCol {
			fullMaxCol = seqCol
		}
		if hasID && idCol > fullMaxCol {
			fullMaxCol = idCol
		}
		if hasSID && sidCol > fullMaxCol {
			fullMaxCol = sidCol
		}
		if hasCreated && createdCol > fullMaxCol {
			fullMaxCol = createdCol
		}
		if hasUpdated && updatedCol > fullMaxCol {
			fullMaxCol = updatedCol
		}

		version := mainStat
		if !hasUpdated {
			version = mainStat + "/" + walStat
		}
		cacheKey := dbPath + "\x00" + tbl.name
		s.mu.Lock()
		if s.caches.openCodeRowCache == nil {
			s.caches.openCodeRowCache = make(map[string]*openCodeTableRowCache)
		}
		prevTable := s.caches.openCodeRowCache[cacheKey]
		s.mu.Unlock()

		var reusable map[int64]openCodeRowCacheEntry
		if prevTable != nil && prevTable.Version == version {
			reusable = prevTable.Rows
		}
		nextRows := make(map[int64]openCodeRowCacheEntry)

		type collectedRow struct {
			rec    *UsageRecord
			seq    int64
			hasSeq bool
		}
		var tableRows []collectedRow

		err := db.scanTableFiltered(
			tbl.info.rootPage,
			prefixMaxCol,
			fullMaxCol,
			tbl.info.rowidAliasCol,
			func(rowID int64, prefix []sqliteValue, serialSizes []int) bool {
				if tbl.name == "session_message" && hasType && typeCol < len(prefix) {
					tp, _ := prefix[typeCol].textVal()
					if tp != "assistant" && tp != "compaction" {
						return false
					}
				}
				if sinceMs > 0 && hasCreated && createdCol < len(prefix) {
					if cr, ok := prefix[createdCol].int64Val(); ok && cr < sinceMs {
						return false
					}
				}
				if reusable != nil && dataCol < len(serialSizes) {
					if hit, ok := reusable[rowID]; ok {
						curSize := serialSizes[dataCol]
						updOK := !hasUpdated || (updatedCol < len(prefix) && func() bool {
							u, okU := prefix[updatedCol].int64Val()
							return okU && hit.HasUpd && hit.Updated == u
						}())
						// Only reuse directly when fork seq isn't needed or record was nil.
						if updOK && hit.DataSize == curSize && (tbl.name != "session_message" || len(forks) == 0 || hit.Record == nil) {
							nextRows[rowID] = hit
							if hit.Record != nil {
								tableRows = append(tableRows, collectedRow{rec: hit.Record})
							}
							return false
						}
					}
				}
				return true
			},
			func(rowID int64, cols []sqliteValue) error {
				if tbl.name == "session_message" && hasType {
					tp, _ := safeTextCol(cols, typeCol)
					if tp != "assistant" && tp != "compaction" {
						return nil
					}
				}
				var created int64
				if hasCreated {
					created, _ = safeIntCol(cols, createdCol)
					if sinceMs > 0 && created > 0 && created < sinceMs {
						return nil
					}
				}
				var upd int64
				var hasU bool
				if hasUpdated {
					upd, hasU = safeIntCol(cols, updatedCol)
				}
				dataBytes, okData := safeBlobOrTextCol(cols, dataCol)
				var rec *UsageRecord
				if okData && len(dataBytes) > 0 {
					id, _ := safeTextCol(cols, idCol)
					sid, _ := safeTextCol(cols, sidCol)
					rec = parseOpenCodeMessageWithFallback(dataBytes, openCodeMessageFallback{
						ID:               id,
						SessionID:        sid,
						TimestampMs:      created,
						HasTimestamp:     created > 0,
						AllowMissingRole: true,
					})
				}
				dataSize := len(dataBytes)
				nextRows[rowID] = openCodeRowCacheEntry{
					Updated:  upd,
					HasUpd:   hasU,
					DataSize: dataSize,
					Created:  created,
					Record:   rec,
				}
				if rec != nil {
					var seq int64
					var okSeq bool
					if tbl.name == "session_message" && len(forks) > 0 && hasSeq {
						seq, okSeq = safeIntCol(cols, seqCol)
					}
					tableRows = append(tableRows, collectedRow{rec: rec, seq: seq, hasSeq: okSeq})
				}
				return nil
			},
		)
		if err != nil {
			return nil, err
		}

		// Retain older cached rows within retentionCutoffMs so widening the period doesn't re-read.
		for rid, entry := range reusable {
			if _, exists := nextRows[rid]; exists {
				continue
			}
			if entry.Created > 0 && (sinceMs == 0 || entry.Created < sinceMs) && (retentionCutoffMs <= 0 || entry.Created >= retentionCutoffMs) {
				nextRows[rid] = entry
			}
		}

		s.mu.Lock()
		s.caches.openCodeRowCache[cacheKey] = &openCodeTableRowCache{
			Version: version,
			Rows:    nextRows,
		}
		s.mu.Unlock()

		for _, tr := range tableRows {
			if tr.rec == nil {
				continue
			}
			if tr.hasSeq && len(forks) > 0 {
				copyOf := resolveOriginal(tr.rec.SessionID, tr.seq, tr.rec.TimestampMs)
				if originals[copyOf] {
					continue
				}
				originals[copyOf] = true
			}
			out = append(out, *tr.rec)
		}
	}

	return out, nil
}

func safeTextCol(cols []sqliteValue, idx int) (string, bool) {
	if idx < 0 || idx >= len(cols) {
		return "", false
	}
	return cols[idx].textVal()
}

func safeIntCol(cols []sqliteValue, idx int) (int64, bool) {
	if idx < 0 || idx >= len(cols) {
		return 0, false
	}
	return cols[idx].int64Val()
}

func safeBlobOrTextCol(cols []sqliteValue, idx int) ([]byte, bool) {
	if idx < 0 || idx >= len(cols) {
		return nil, false
	}
	return cols[idx].blobVal()
}

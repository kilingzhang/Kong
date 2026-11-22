package usagesvc

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

var (
	antigravityParenRe            = regexp.MustCompile(`\s*\(([^)]*)\)\s*$`)
	antigravitySpaceRe            = regexp.MustCompile(`\s+`)
	antigravityClaudeVersionRe    = regexp.MustCompile(`^claude-(\d+(?:\.\d+)?)-(sonnet|opus|haiku)`)
	antigravityConcreteModelRe    = regexp.MustCompile(`^(?:gemini-\d|claude-(?:sonnet|opus|haiku)-\d|gpt-)`)
	antigravityFlashAgentRe       = regexp.MustCompile(`^gemini-3-flash-(?:agent(?:-[ab])?|[ab])$`)
	antigravityPlaceholderModelRe = regexp.MustCompile(`^model[_-]`)
	antigravityEffortSuffixRe     = regexp.MustCompile(`-(?:extra-low|xhigh|low|medium|high|tiered|control|thinking|agent|orchestrator)$`)
)

// Offline fallback for records without names. Concrete names learned across scanned DBs take precedence.
var antigravityModelIDs = map[int64]string{
	246:  "gemini-2.5-pro",
	281:  "claude-sonnet-4",
	282:  "claude-sonnet-4",
	290:  "claude-opus-4",
	291:  "claude-opus-4",
	312:  "gemini-2.5-flash",
	313:  "gemini-2.5-flash-thinking",
	329:  "gemini-2.5-flash-thinking",
	330:  "gemini-2.5-flash-lite",
	333:  "claude-sonnet-4-5",
	334:  "claude-sonnet-4-5",
	340:  "claude-haiku-4-5",
	341:  "claude-haiku-4-5",
	342:  "gpt-oss-120b-medium",
	1016: "gemini-3.1-pro",
	1018: "gemini-3-flash-preview",
	1020: "gemini-3.5-flash-medium",
	1021: "gemini-3.1-flash-image",
	1026: "claude-opus-4-6",
	1035: "claude-sonnet-4-6",
	1036: "gemini-3.1-pro",
	1037: "gemini-3.1-pro",
	1047: "gemini-3-flash-preview",
	1050: "gemini-3.1-flash-lite",
	1071: "gemini-3.6-flash-high",
	1072: "gemini-3.6-flash-medium",
	1073: "gemini-3.6-flash-low",
	1084: "gemini-3-flash-preview",
	1132: "gemini-3.5-flash-high",
	1133: "gemini-3.5-flash-high",
	1187: "gemini-3.5-flash-extra-low",
	1196: "gemini-3.6-flash",
	1266: "gemini-3.6-flash",
	1298: "gemini-3.7-flash-high",
	1299: "gemini-3.7-flash-medium",
	1300: "gemini-3.7-flash-low",
	1301: "gemini-3.7-flash-tiered",
	1318: "gemini-3.8-flash-high",
	1319: "gemini-3.8-flash-medium",
	1320: "gemini-3.8-flash-low",
	1322: "gemini-3.8-flash-tiered",
	1402: "claude-opus-5-5",
	1417: "gemini-4-argon",
	1418: "gemini-4-argon",
	1419: "gemini-4-argon",
	1427: "gemini-4-carbon",
	1437: "gemini-4-carbon",
	1526: "gemini-4-hydrogen",
	1667: "gemini-4-carbon",
	1669: "gemini-4-hydrogen",
}

func antigravityRateModel(model string) string {
	base := antigravityEffortSuffixRe.ReplaceAllString(model, "")
	switch {
	case antigravityFlashAgentRe.MatchString(model):
		return "gemini-3.5-flash"
	case model == "gemini-3.7-flash-safety-le":
		return "gemini-3.7-flash"
	case base == "gemini-pro-orchestrator" || base == "orchestrator-carbon" || model == "orchestrator-carbon":
		return "gemini-4-carbon"
	case base == "gemini-flash-worker-agy" || base == "gemini-flash":
		return "gemini-4-hydrogen"
	case base == "gemini-3-flash":
		return "gemini-3-flash-preview"
	default:
		return base
	}
}

func antigravityModelName(name string) string {
	if name == "" {
		return ""
	}
	normalized := strings.ToLower(name)
	normalized = antigravityParenRe.ReplaceAllString(normalized, "-$1")
	normalized = antigravitySpaceRe.ReplaceAllString(normalized, "-")
	if strings.HasPrefix(normalized, "claude-") {
		normalized = antigravityClaudeVersionRe.ReplaceAllString(normalized, "claude-$2-$1")
		normalized = strings.ReplaceAll(normalized, ".", "-")
	}
	return normalized
}

func isAntigravityConcreteModel(model string) bool {
	return antigravityConcreteModelRe.MatchString(model) && !antigravityFlashAgentRe.MatchString(model)
}

func rememberAntigravityModel(models map[int64]*string, id int64, model *string) {
	prev, exists := models[id]
	if !exists {
		if model == nil {
			models[id] = nil
		} else {
			cp := *model
			models[id] = &cp
		}
		return
	}
	if prev != nil && model != nil && *prev == *model {
		return
	}
	models[id] = nil
}

type protoFieldVal struct {
	numVal int64
	isNum  bool
	bytes  []byte
	isByte bool
}

type protoFieldMap map[int][]protoFieldVal

func readProtoVarint(b []byte, offset *int) (int64, bool, error) {
	var val uint64
	for shift := 0; shift < 70; shift += 7 {
		if *offset >= len(b) || (shift == 63 && b[*offset] > 1) {
			return 0, false, fmt.Errorf("invalid antigravity protobuf varint")
		}
		by := b[*offset]
		*offset++
		val |= uint64(by&0x7f) << shift
		if by < 0x80 {
			const maxSafeJS = uint64(1)<<53 - 1
			if val > maxSafeJS {
				return 0, false, nil
			}
			return int64(val), true, nil
		}
	}
	return 0, false, fmt.Errorf("invalid antigravity protobuf varint")
}

func parseProtoFields(b []byte) (protoFieldMap, error) {
	out := make(protoFieldMap)
	off := 0
	for off < len(b) {
		tag, ok, err := readProtoVarint(b, &off)
		if err != nil {
			return nil, err
		}
		if !ok || tag <= 0 {
			return nil, fmt.Errorf("invalid protobuf field tag")
		}
		num := int(tag >> 3)
		wire := int(tag & 7)
		if num <= 0 {
			return nil, fmt.Errorf("invalid protobuf field number")
		}
		switch wire {
		case 0:
			v, vOK, err := readProtoVarint(b, &off)
			if err != nil {
				return nil, err
			}
			out[num] = append(out[num], protoFieldVal{numVal: v, isNum: vOK})
		case 1, 5, 2:
			var length int
			if wire == 2 {
				l, lOK, err := readProtoVarint(b, &off)
				if err != nil {
					return nil, err
				}
				if !lOK || l < 0 {
					return nil, fmt.Errorf("invalid protobuf field length")
				}
				length = int(l)
			} else if wire == 1 {
				length = 8
			} else {
				length = 4
			}
			if length > len(b)-off {
				return nil, fmt.Errorf("truncated protobuf field")
			}
			sub := b[off : off+length]
			off += length
			if wire != 2 {
				continue
			}
			out[num] = append(out[num], protoFieldVal{bytes: sub, isByte: true})
		default:
			return nil, fmt.Errorf("unsupported protobuf wire type %d", wire)
		}
	}
	return out, nil
}

func protoNumberAt(m protoFieldMap, key int) int64 {
	entries := m[key]
	if len(entries) > 0 && entries[0].isNum {
		return entries[0].numVal
	}
	return 0
}

func protoBytesAt(m protoFieldMap, key int) []byte {
	entries := m[key]
	if len(entries) > 0 && entries[0].isByte {
		return entries[0].bytes
	}
	return nil
}

func protoNested(m protoFieldMap, key int) (protoFieldMap, error) {
	b := protoBytesAt(m, key)
	if b == nil {
		return nil, nil
	}
	return parseProtoFields(b)
}

func protoTextAt(m protoFieldMap, key int) (string, error) {
	b := protoBytesAt(m, key)
	if b == nil {
		return "", nil
	}
	if !utf8.Valid(b) {
		return "", fmt.Errorf("invalid utf-8 in antigravity protobuf string")
	}
	return strings.TrimSpace(string(b)), nil
}

func protoTimestampMs(m protoFieldMap) *int64 {
	if m == nil {
		return nil
	}
	sec := protoNumberAt(m, 1)
	if sec <= 0 {
		return nil
	}
	ms := sec*1000 + protoNumberAt(m, 2)/1_000_000
	return &ms
}

type antigravityMeta struct {
	model       string
	modelID     int64
	timestampMs *int64
	usages      []protoFieldMap
}

func decodeAntigravityMetadata(raw []byte, step bool) (antigravityMeta, error) {
	root, err := parseProtoFields(raw)
	if err != nil {
		return antigravityMeta{}, err
	}
	if !step && protoBytesAt(root, 1) == nil {
		return antigravityMeta{}, fmt.Errorf("missing antigravity generation metadata")
	}
	data := root
	if !step {
		data, err = protoNested(root, 1)
		if err != nil {
			return antigravityMeta{}, err
		}
	}
	modelMsg := data
	if step {
		modelMsg, err = protoNested(data, 24)
		if err != nil {
			return antigravityMeta{}, err
		}
	}

	usageFieldNum := 4
	retryFieldNum := 17
	if step {
		usageFieldNum = 9
		retryFieldNum = 28
	}

	var primaryUsage protoFieldMap
	if ub := protoBytesAt(data, usageFieldNum); ub != nil {
		primaryUsage, err = parseProtoFields(ub)
		if err != nil {
			return antigravityMeta{}, err
		}
	}
	var usages []protoFieldMap
	if primaryUsage != nil {
		usages = append(usages, primaryUsage)
	}
	for _, retry := range data[retryFieldNum] {
		if !retry.isByte {
			return antigravityMeta{}, fmt.Errorf("invalid retry metadata")
		}
		rf, err := parseProtoFields(retry.bytes)
		if err != nil {
			return antigravityMeta{}, err
		}
		if rb := protoBytesAt(rf, 2); rb != nil {
			ru, err := parseProtoFields(rb)
			if err != nil {
				return antigravityMeta{}, err
			}
			usages = append(usages, ru)
		}
	}

	nameField1, nameField2 := 19, 21
	modelIDField := 3
	if step {
		nameField1, nameField2 = 12, 8
		modelIDField = 1
	}
	rawName1, err := protoTextAt(modelMsg, nameField1)
	if err != nil {
		return antigravityMeta{}, err
	}
	rawName2, err := protoTextAt(modelMsg, nameField2)
	if err != nil {
		return antigravityMeta{}, err
	}
	names := []string{antigravityModelName(rawName1), antigravityModelName(rawName2)}
	chosenName := ""
	for _, n := range names {
		if isAntigravityConcreteModel(n) {
			chosenName = n
			break
		}
	}
	if chosenName == "" {
		for _, n := range names {
			if n != "" && !antigravityPlaceholderModelRe.MatchString(n) {
				chosenName = n
				break
			}
		}
	}

	modelID := protoNumberAt(modelMsg, modelIDField)
	if modelID == 0 && primaryUsage != nil {
		modelID = protoNumberAt(primaryUsage, 1)
	}

	var tsMs *int64
	if step {
		if tsMsg, err := protoNested(data, 8); err == nil {
			tsMs = protoTimestampMs(tsMsg)
		} else {
			return antigravityMeta{}, err
		}
		if tsMs == nil {
			if tsMsg, err := protoNested(data, 1); err == nil {
				tsMs = protoTimestampMs(tsMsg)
			} else {
				return antigravityMeta{}, err
			}
		}
	} else {
		sub, err := protoNested(data, 9)
		if err != nil {
			return antigravityMeta{}, err
		}
		tsMsg, err := protoNested(sub, 4)
		if err != nil {
			return antigravityMeta{}, err
		}
		tsMs = protoTimestampMs(tsMsg)
	}

	return antigravityMeta{
		model:       chosenName,
		modelID:     modelID,
		timestampMs: tsMs,
		usages:      usages,
	}, nil
}

type antigravityCandidate struct {
	Record           UsageRecord `json:"rec"`
	StepIdx          int64       `json:"stepIdx,omitempty"`
	HasStepIdx       bool        `json:"hasStepIdx,omitempty"`
	ModelID          int64       `json:"mid,omitempty"`
	ModelQuality     int         `json:"mq"`
	Keys             []string    `json:"keys,omitempty"`
	TimestampQuality int         `json:"tq"`
}

type cachedAntigravityDB struct {
	Fingerprint string                 `json:"fp"`
	MtimeNano   int64                  `json:"mtimeNano"`
	Models      map[int64]*string      `json:"models,omitempty"`
	Candidates  []antigravityCandidate `json:"cands,omitempty"`
}

type antigravityIndexedMeta struct {
	idx   int64
	entry antigravityMeta
}

func readAntigravityDB(path, sessionID string, fallbackTimestampMs int64) (*cachedAntigravityDB, error) {
	db, err := openSQLiteRO(path)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	genTbl, hasGen := db.table("gen_metadata")
	stepsTbl, hasSteps := db.table("steps")
	if !hasGen && !hasSteps {
		return nil, fmt.Errorf("missing gen_metadata and steps tables in %s", path)
	}

	readMetaTable := func(tbl sqliteTableInfo, dataColName string, step bool) ([]antigravityIndexedMeta, error) {
		idxCol, okIdx := tbl.colIndex["idx"]
		dataCol, okData := tbl.colIndex[dataColName]
		if !okIdx || !okData {
			return nil, fmt.Errorf("missing columns in %s", path)
		}
		maxCol := max(idxCol, dataCol)
		var out []antigravityIndexedMeta
		err := db.scanTableCols(tbl.rootPage, maxCol, tbl.rowidAliasCol, func(rowID int64, cols []sqliteValue) error {
			if dataCol >= len(cols) || cols[dataCol].isNull() {
				if step {
					return nil
				}
				return fmt.Errorf("missing metadata in %s", path)
			}
			var idxVal int64
			var ok bool
			if idxCol < len(cols) && !cols[idxCol].isNull() {
				idxVal, ok = cols[idxCol].int64Val()
			} else if idxCol == tbl.rowidAliasCol {
				idxVal, ok = rowID, true
			}
			if !ok {
				return fmt.Errorf("non-numeric idx in %s", path)
			}
			raw, ok := cols[dataCol].blobVal()
			if !ok {
				return fmt.Errorf("non-blob metadata in %s", path)
			}
			meta, err := decodeAntigravityMetadata(raw, step)
			if err != nil {
				return err
			}
			out = append(out, antigravityIndexedMeta{idx: idxVal, entry: meta})
			return nil
		})
		if err != nil {
			return nil, err
		}
		sort.SliceStable(out, func(i, j int) bool {
			return out[i].idx < out[j].idx
		})
		return out, nil
	}

	var generations []antigravityIndexedMeta
	if hasGen {
		generations, err = readMetaTable(genTbl, "data", false)
		if err != nil {
			return nil, err
		}
	}

	var trajectoryTs *int64
	if trajTbl, hasTraj := db.table("trajectory_metadata_blob"); hasTraj {
		if dataCol, ok := trajTbl.colIndex["data"]; ok {
			if err := db.scanTableCols(trajTbl.rootPage, dataCol, trajTbl.rowidAliasCol, func(_ int64, cols []sqliteValue) error {
				if trajectoryTs != nil || dataCol >= len(cols) {
					return nil
				}
				raw, ok := cols[dataCol].blobVal()
				if !ok {
					return fmt.Errorf("invalid trajectory_metadata_blob in %s", path)
				}
				msg, err := parseProtoFields(raw)
				if err != nil {
					return err
				}
				nestedMsg, err := protoNested(msg, 2)
				if err != nil {
					return err
				}
				trajectoryTs = protoTimestampMs(nestedMsg)
				return nil
			}); err != nil {
				return nil, err
			}
		}
	}

	var steps []antigravityIndexedMeta
	if hasSteps {
		steps, err = readMetaTable(stepsTbl, "metadata", true)
		if err != nil {
			return nil, err
		}
	}

	models := make(map[int64]*string)
	for _, list := range [][]antigravityIndexedMeta{generations, steps} {
		for _, item := range list {
			if item.entry.modelID > 0 && isAntigravityConcreteModel(item.entry.model) {
				m := item.entry.model
				rememberAntigravityModel(models, item.entry.modelID, &m)
			}
		}
	}

	cands := buildAntigravityCandidates(sessionID, generations, steps, trajectoryTs, fallbackTimestampMs)
	return &cachedAntigravityDB{
		Models:     models,
		Candidates: cands,
	}, nil
}

func buildAntigravityCandidates(
	sessionID string,
	generations []antigravityIndexedMeta,
	steps []antigravityIndexedMeta,
	trajectoryTs *int64,
	fallbackTimestampMs int64,
) []antigravityCandidate {
	genMap := make(map[int64]antigravityMeta, len(generations))
	for _, g := range generations {
		genMap[g.idx] = g.entry
	}

	var records []antigravityCandidate
	type sourceGroup struct {
		name    string
		entries []antigravityIndexedMeta
	}
	for _, src := range []sourceGroup{
		{name: "step", entries: steps},
		{name: "generation", entries: generations},
	} {
		for idxPos, item := range src.entries {
			entry := item.entry
			for uIdx, usage := range entry.usages {
				modelID := protoNumberAt(usage, 1)
				if modelID == 0 {
					modelID = entry.modelID
				}
				matches := func(m antigravityMeta) bool {
					return modelID == 0 || m.modelID == modelID
				}
				model := ""
				if matches(entry) && entry.model != "" {
					model = entry.model
				} else if src.name == "step" {
					if gen, ok := genMap[item.idx]; ok && matches(gen) && gen.model != "" {
						model = gen.model
					}
				}

				outTok := max(protoNumberAt(usage, 3), protoNumberAt(usage, 9)+protoNumberAt(usage, 10))
				totals := TokenTotals{
					UncachedInputTokens: protoNumberAt(usage, 2),
					CachedInputTokens:   protoNumberAt(usage, 5),
					CacheCreationTokens: protoNumberAt(usage, 4),
					OutputTokens:        outTok,
					ReasoningTokens:     min(outTok, protoNumberAt(usage, 9)),
				}
				if totals.UncachedInputTokens+totals.CachedInputTokens+totals.CacheCreationTokens+totals.OutputTokens == 0 {
					continue
				}

				var keys []string
				for _, kField := range []int{11, 12, 7} {
					if id, err := protoTextAt(usage, kField); err == nil && id != "" {
						keys = append(keys, fmt.Sprintf("antigravity:%d:%s", kField, id))
					}
				}

				tsMs := fallbackTimestampMs
				tsQuality := 0
				if entry.timestampMs != nil {
					tsMs = *entry.timestampMs
					tsQuality = 2
				} else if trajectoryTs != nil {
					tsMs = *trajectoryTs
					tsQuality = 1
				}

				dk := fmt.Sprintf("antigravity:%s:%s:%d:%d", sessionID, src.name, idxPos, uIdx)
				if len(keys) > 0 {
					dk = keys[0]
				}
				mq := 0
				if isAntigravityConcreteModel(model) {
					mq = 4
				} else if model != "" {
					mq = 1
				}

				stepIdx := int64(0)
				hasStepIdx := false
				if src.name == "step" {
					stepIdx = item.idx
					hasStepIdx = true
				}
				records = append(records, antigravityCandidate{
					Record: UsageRecord{
						Provider:    ProviderAntigravity,
						TimestampMs: tsMs,
						Model:       model,
						SessionID:   sessionID,
						Totals:      totals,
						Speed:       SpeedStandard,
						DedupeKey:   dk,
					},
					StepIdx:          stepIdx,
					HasStepIdx:       hasStepIdx,
					ModelID:          modelID,
					ModelQuality:     mq,
					Keys:             keys,
					TimestampQuality: tsQuality,
				})
			}
		}
	}
	return records
}

type antigravityDirSpec struct {
	homePath string
	scanDir  string
}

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

func (s *Service) scanAntigravity(ctx context.Context, agg *aggregator, forceRefresh bool) []UsageSource {
	specs := s.antigravityDirs()
	if len(specs) == 0 {
		return nil
	}

	visitedDBs := make(map[string]bool)
	visitedDirs := make(map[string]bool)

	type dirScanMeta struct {
		spec       antigravityDirSpec
		volumeID   string
		status     SourceStatus
		msg        string
		fileCount  int
		skippedCnt int
		sessions   map[string]struct{}
	}
	dirMetas := make([]*dirScanMeta, len(specs))
	var cands []agyFileCandidate

	for dirIdx, spec := range specs {
		meta := &dirScanMeta{
			spec:     spec,
			sessions: make(map[string]struct{}),
		}
		dirMetas[dirIdx] = meta

		info, err := os.Stat(spec.scanDir)
		if err != nil {
			if os.IsNotExist(err) {
				meta.status = SourceStatusMissing
			} else {
				meta.status = SourceStatusFailed
				meta.msg = err.Error()
			}
			continue
		}
		if !info.IsDir() {
			meta.status = SourceStatusMissing
			continue
		}
		meta.volumeID = statVolumeID(spec.scanDir, info)
		meta.status = SourceStatusOK

		var walkDir func(dir string)
		walkDir = func(dir string) {
			if visitedDirs[dir] {
				return
			}
			visitedDirs[dir] = true
			entries, err := os.ReadDir(dir)
			if err != nil {
				if !os.IsNotExist(err) {
					meta.status = SourceStatusPartial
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
				if err != nil {
					continue
				}
				if linfo.Mode()&fs.ModeSymlink != 0 {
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

	dirByScanPath := make(map[string]*dirScanMeta, len(dirMetas))
	for _, dm := range dirMetas {
		dirByScanPath[dm.spec.scanDir] = dm
	}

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
		prev := s.antigravityCache[c.canonical]
		if prev != nil && prev.Fingerprint == c.fingerprint {
			decoded[i] = prev
		} else {
			jobs = append(jobs, agyJob{idx: i, cand: c})
		}
	}
	for k := range s.antigravityCache {
		if !visitedDBs[k] {
			delete(s.antigravityCache, k)
			s.cacheDirty = true
		}
	}
	s.mu.Unlock()

	if len(jobs) > 0 {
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
			s.antigravityCache[c.canonical] = out.db
			s.cacheDirty = true
			decoded[out.idx] = out.db
		}
		s.mu.Unlock()
	}

	// Merge learned modelId -> model across all scanned Antigravity DBs.
	models := make(map[int64]*string)
	for _, db := range decoded {
		if db == nil {
			continue
		}
		for id, model := range db.Models {
			rememberAntigravityModel(models, id, model)
		}
	}

	// Cross-DB Union-Find deduplication across antigravity:{11,12,7}:<id>.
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
		a := find(left)
		b := find(right)
		if a == b {
			return a
		}
		if groups[a].size < groups[b].size {
			a, b = b, a
		}
		target := &groups[a]
		source := &groups[b]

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
		x := target.Record.Totals
		y := source.Record.Totals
		merged.Totals = TokenTotals{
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
			if model == "" {
				model = learned
			}
			if model == "" {
				model = fallback
			}
			if model == "" {
				model = cand.Record.Model
			}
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

	sources := make([]UsageSource, 0, len(dirMetas))
	for _, dm := range dirMetas {
		st := dm.status
		msg := dm.msg
		if dm.skippedCnt > 0 && st == SourceStatusOK {
			st = SourceStatusPartial
			if msg == "" {
				msg = "Some Antigravity history could not be read."
			}
		}
		sources = append(sources, UsageSource{
			Fingerprint: SourceFingerprint{
				HostID:           s.hostID,
				Provider:         ProviderAntigravity,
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
	StepIdx     int64
	HasStepIdx  bool
	TimestampMs int64
	Model       string
	RateModel   string
	Totals      TokenTotals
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

	type group struct {
		parent       int
		size         int
		order        int
		stepIdx      int64
		hasStepIdx   bool
		modelQuality int
		tsQuality    int
		rec          UsageRecord
	}
	identities := make(map[string]int, len(dbRes.Candidates))
	groups := make([]group, 0, len(dbRes.Candidates))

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
		if s.order < t.order {
			t.order = s.order
		}
		x := t.rec.Totals
		y := s.rec.Totals
		t.rec.Totals = TokenTotals{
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
		learnedPtr, hasLearned := dbRes.Models[cand.ModelID]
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
		rec := cand.Record
		rec.Model = model
		mq := cand.ModelQuality
		if isAntigravityConcreteModel(model) {
			mq = 4
		}

		idx := len(groups)
		groups = append(groups, group{
			parent:       idx,
			size:         1,
			order:        i,
			stepIdx:      cand.StepIdx,
			hasStepIdx:   cand.HasStepIdx,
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
			StepIdx:     g.stepIdx,
			HasStepIdx:  g.hasStepIdx,
			TimestampMs: g.rec.TimestampMs,
			Model:       m,
			RateModel:   antigravityRateModel(m),
			Totals:      g.rec.Totals,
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

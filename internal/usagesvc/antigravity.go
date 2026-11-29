package usagesvc

import (
	"fmt"
	"kong/internal/kongproto"
	"regexp"
	"sort"
	"strings"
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

const (
	agyCheckpointStepType    = 23
	agyGenerateImageStepType = 91
	agyStepStatusDone        = 3
	agyStepStatusCleared     = 5
)

func protoTimestampNs(m protoFieldMap) *int64 {
	if m == nil {
		return nil
	}
	sec := protoNumberAt(m, 1)
	if sec <= 0 {
		return nil
	}
	ns := sec*1_000_000_000 + protoNumberAt(m, 2)
	return &ns
}

type antigravityMeta struct {
	model           string
	modelID         int64
	timestampMs     *int64
	createdAtNs     *int64
	finishedGenAtNs *int64
	completedAtNs   *int64
	usages          []protoFieldMap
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

	var tsMs, createdAtNs, finishedGenAtNs, completedAtNs *int64
	if step {
		createdMsg, err := protoNested(data, 1)
		if err != nil {
			return antigravityMeta{}, err
		}
		finishedMsg, err := protoNested(data, 7)
		if err != nil {
			return antigravityMeta{}, err
		}
		completedMsg, err := protoNested(data, 8)
		if err != nil {
			return antigravityMeta{}, err
		}
		createdAtNs = protoTimestampNs(createdMsg)
		finishedGenAtNs = protoTimestampNs(finishedMsg)
		completedAtNs = protoTimestampNs(completedMsg)
		tsMs = protoTimestampMs(completedMsg)
		if tsMs == nil {
			tsMs = protoTimestampMs(createdMsg)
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
		model:           chosenName,
		modelID:         modelID,
		timestampMs:     tsMs,
		createdAtNs:     createdAtNs,
		finishedGenAtNs: finishedGenAtNs,
		completedAtNs:   completedAtNs,
		usages:          usages,
	}, nil
}

type antigravityCandidate struct {
	Record           UsageRecord `json:"rec"`
	StepIdx          int64       `json:"stepIdx,omitempty"`
	HasStepIdx       bool        `json:"hasStepIdx,omitempty"`
	DurationNs       int64       `json:"durNs,omitempty"`
	IsCompaction     bool        `json:"comp,omitempty"`
	IsImageGen       bool        `json:"img,omitempty"`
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
	idx        int64
	stepType   int64
	stepStatus int64
	entry      antigravityMeta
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
		typeCol, hasType := -1, false
		statusCol, hasStatus := -1, false
		if step {
			typeCol, hasType = tbl.colIndex["step_type"]
			statusCol, hasStatus = tbl.colIndex["status"]
		}
		maxCol := max(idxCol, dataCol)
		if hasType {
			maxCol = max(maxCol, typeCol)
		}
		if hasStatus {
			maxCol = max(maxCol, statusCol)
		}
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
			var stepType, stepStatus int64
			if hasType && typeCol < len(cols) && !cols[typeCol].isNull() {
				if v, ok := cols[typeCol].int64Val(); ok {
					stepType = v
				}
			}
			if hasStatus && statusCol < len(cols) && !cols[statusCol].isNull() {
				if v, ok := cols[statusCol].int64Val(); ok {
					stepStatus = v
				}
			}
			out = append(out, antigravityIndexedMeta{
				idx:        idxVal,
				stepType:   stepType,
				stepStatus: stepStatus,
				entry:      meta,
			})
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
				totals := kongproto.TokenTotals{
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
				var durNs int64
				var isCompaction, isImageGen bool
				if src.name == "step" {
					stepIdx = item.idx
					hasStepIdx = true
					if uIdx == 0 {
						durNs, isCompaction, isImageGen = antigravityStepTiming(item)
					}
				}
				records = append(records, antigravityCandidate{
					Record: UsageRecord{
						Provider:    kongproto.ProviderAntigravity,
						TimestampMs: tsMs,
						Model:       model,
						SessionID:   sessionID,
						Totals:      totals,
						Speed:       kongproto.SpeedStandard,
						DedupeKey:   dk,
					},
					StepIdx:          stepIdx,
					HasStepIdx:       hasStepIdx,
					DurationNs:       durNs,
					IsCompaction:     isCompaction,
					IsImageGen:       isImageGen,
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

func antigravityStepTiming(item antigravityIndexedMeta) (durNs int64, isCompaction, isImageGen bool) {
	isCompaction = item.stepType == agyCheckpointStepType
	isImageGen = item.stepType == agyGenerateImageStepType
	validStatus := item.stepStatus == 0 || item.stepStatus == agyStepStatusDone || item.stepStatus == agyStepStatusCleared
	if !validStatus || item.entry.createdAtNs == nil {
		return 0, isCompaction, isImageGen
	}
	endNs := item.entry.finishedGenAtNs
	if endNs == nil && item.stepStatus != agyStepStatusCleared {
		endNs = item.entry.completedAtNs
	}
	if endNs != nil && *endNs > *item.entry.createdAtNs {
		durNs = *endNs - *item.entry.createdAtNs
	}
	return durNs, isCompaction, isImageGen
}

type antigravityDirSpec struct {
	homePath string
	scanDir  string
}

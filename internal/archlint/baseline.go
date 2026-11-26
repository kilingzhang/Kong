package archlint

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
)

// Default thresholds applied to newly created files, functions, and structs.
// Pre-existing legacy items exceeding these caps are frozen in .arch-baseline.json
// and ratcheted strictly downward over time.
const (
	DefaultMaxFileLines    = 1000
	LegacyFileHeadroom     = 30 // small headroom for in-place bugfixes in legacy oversized files
	DefaultMaxFuncLines    = 180
	LegacyFuncHeadroom     = 15 // small headroom for in-place bugfixes in legacy oversized functions
	DefaultMaxFuncParams   = 7
	DefaultMaxStructFields = 45
	DefaultMaxStructBools  = 6
	DefaultMaxStructSyncs  = 2
)

// StructLimit records frozen field counts for a legacy struct above default caps.
type StructLimit struct {
	Fields int `json:"fields"`
	Bools  int `json:"bools"`
	Syncs  int `json:"syncs"`
}

// Baseline holds the repository's frozen legacy architectural debt snapshot.
// All keys use stable package/symbol/file identifiers (never line numbers) so
// ordinary edits in unrelated lines never cause baseline churn or merge conflicts.
type Baseline struct {
	Version int `json:"version"`

	FileLineLimits  map[string]int         `json:"file_line_limits,omitempty"`
	FuncLineLimits  map[string]int         `json:"func_line_limits,omitempty"`
	FuncParamLimits map[string]int         `json:"func_param_limits,omitempty"`
	StructLimits    map[string]StructLimit `json:"struct_limits,omitempty"`

	LegacyLayerEdges      []string `json:"legacy_layer_edges,omitempty"`
	LegacyPatchFiles      []string `json:"legacy_patch_files,omitempty"`
	LegacyPatchSymbols    []string `json:"legacy_patch_symbols,omitempty"`
	LegacyWrapperFiles    []string `json:"legacy_wrapper_files,omitempty"`
	LegacyGlobalMaps      []string `json:"legacy_global_maps,omitempty"`
	LegacySubprocCalls    []string `json:"legacy_subproc_calls,omitempty"`
	LegacyTCCUsages       []string `json:"legacy_tcc_usages,omitempty"`
	LegacyDeadSymbols     []string `json:"legacy_dead_symbols,omitempty"`
	LegacyTestOnlySymbols []string `json:"legacy_test_only_symbols,omitempty"`
	LegacyOrphanPkgs      []string `json:"legacy_orphan_pkgs,omitempty"`
}

// NewEmptyBaseline returns an initialized empty Baseline.
func NewEmptyBaseline() *Baseline {
	return &Baseline{
		Version:         1,
		FileLineLimits:  make(map[string]int),
		FuncLineLimits:  make(map[string]int),
		FuncParamLimits: make(map[string]int),
		StructLimits:    make(map[string]StructLimit),
	}
}

// LoadBaseline reads and normalizes a JSON baseline file from disk.
func LoadBaseline(path string) (*Baseline, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read architecture baseline %s: %w", path, err)
	}
	var b Baseline
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, fmt.Errorf("parse architecture baseline %s: %w", path, err)
	}
	b.ensureMaps()
	return &b, nil
}

// SaveBaseline writes a deterministically sorted JSON baseline file to disk.
func SaveBaseline(path string, b *Baseline) error {
	b.Normalize()
	raw, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal architecture baseline: %w", err)
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		return fmt.Errorf("write architecture baseline %s: %w", path, err)
	}
	return nil
}

func (b *Baseline) ensureMaps() {
	if b.Version == 0 {
		b.Version = 1
	}
	if b.FileLineLimits == nil {
		b.FileLineLimits = make(map[string]int)
	}
	if b.FuncLineLimits == nil {
		b.FuncLineLimits = make(map[string]int)
	}
	if b.FuncParamLimits == nil {
		b.FuncParamLimits = make(map[string]int)
	}
	if b.StructLimits == nil {
		b.StructLimits = make(map[string]StructLimit)
	}
}

// Normalize deduplicates and sorts all slice fields for deterministic diffs.
func (b *Baseline) Normalize() {
	b.ensureMaps()
	b.LegacyLayerEdges = uniqueSorted(b.LegacyLayerEdges)
	b.LegacyPatchFiles = uniqueSorted(b.LegacyPatchFiles)
	b.LegacyPatchSymbols = uniqueSorted(b.LegacyPatchSymbols)
	b.LegacyWrapperFiles = uniqueSorted(b.LegacyWrapperFiles)
	b.LegacyGlobalMaps = uniqueSorted(b.LegacyGlobalMaps)
	b.LegacySubprocCalls = uniqueSorted(b.LegacySubprocCalls)
	b.LegacyTCCUsages = uniqueSorted(b.LegacyTCCUsages)
	b.LegacyDeadSymbols = uniqueSorted(b.LegacyDeadSymbols)
	b.LegacyTestOnlySymbols = uniqueSorted(b.LegacyTestOnlySymbols)
	b.LegacyOrphanPkgs = uniqueSorted(b.LegacyOrphanPkgs)

	for k, v := range b.FileLineLimits {
		if v <= DefaultMaxFileLines {
			delete(b.FileLineLimits, k)
		}
	}
	for k, v := range b.FuncLineLimits {
		if v <= DefaultMaxFuncLines {
			delete(b.FuncLineLimits, k)
		}
	}
	for k, v := range b.FuncParamLimits {
		if v <= DefaultMaxFuncParams {
			delete(b.FuncParamLimits, k)
		}
	}
	for k, v := range b.StructLimits {
		if v.Fields <= DefaultMaxStructFields && v.Bools <= DefaultMaxStructBools && v.Syncs <= DefaultMaxStructSyncs {
			delete(b.StructLimits, k)
		}
	}
}

// TightenBaseline ratchets prev strictly downward against observed current snapshot:
//   - Removes legacy exemptions that have been fixed/deleted in current.
//   - Lowers numeric limits where current metrics decreased.
//   - Never adds new exemptions or raises any limit (so agents cannot bypass failures
//     by running --update-baseline).
func TightenBaseline(prev, current *Baseline) (tightened *Baseline, changes int) {
	out := NewEmptyBaseline()
	out.Version = prev.Version

	for k, prevLim := range prev.FileLineLimits {
		cur, ok := current.FileLineLimits[k]
		if !ok || cur <= DefaultMaxFileLines {
			changes++
			continue
		}
		if cur < prevLim {
			out.FileLineLimits[k] = cur
			changes++
		} else {
			out.FileLineLimits[k] = prevLim
		}
	}

	for k, prevLim := range prev.FuncLineLimits {
		cur, ok := current.FuncLineLimits[k]
		if !ok || cur <= DefaultMaxFuncLines {
			changes++
			continue
		}
		if cur < prevLim {
			out.FuncLineLimits[k] = cur
			changes++
		} else {
			out.FuncLineLimits[k] = prevLim
		}
	}

	for k, prevLim := range prev.FuncParamLimits {
		cur, ok := current.FuncParamLimits[k]
		if !ok || cur <= DefaultMaxFuncParams {
			changes++
			continue
		}
		if cur < prevLim {
			out.FuncParamLimits[k] = cur
			changes++
		} else {
			out.FuncParamLimits[k] = prevLim
		}
	}

	for k, prevLim := range prev.StructLimits {
		cur, ok := current.StructLimits[k]
		if !ok {
			changes++
			continue
		}
		next := prevLim
		if cur.Fields < next.Fields {
			next.Fields = cur.Fields
			changes++
		}
		if cur.Bools < next.Bools {
			next.Bools = cur.Bools
			changes++
		}
		if cur.Syncs < next.Syncs {
			next.Syncs = cur.Syncs
			changes++
		}
		if next.Fields <= DefaultMaxStructFields && next.Bools <= DefaultMaxStructBools && next.Syncs <= DefaultMaxStructSyncs {
			changes++
			continue
		}
		out.StructLimits[k] = next
	}

	intersect := func(oldList, curList []string) []string {
		curSet := toSet(curList)
		var kept []string
		for _, item := range uniqueSorted(oldList) {
			if curSet[item] {
				kept = append(kept, item)
			} else {
				changes++
			}
		}
		return kept
	}

	out.LegacyLayerEdges = intersect(prev.LegacyLayerEdges, current.LegacyLayerEdges)
	out.LegacyPatchFiles = intersect(prev.LegacyPatchFiles, current.LegacyPatchFiles)
	out.LegacyPatchSymbols = intersect(prev.LegacyPatchSymbols, current.LegacyPatchSymbols)
	out.LegacyWrapperFiles = intersect(prev.LegacyWrapperFiles, current.LegacyWrapperFiles)
	out.LegacyGlobalMaps = intersect(prev.LegacyGlobalMaps, current.LegacyGlobalMaps)
	out.LegacySubprocCalls = intersect(prev.LegacySubprocCalls, current.LegacySubprocCalls)
	out.LegacyTCCUsages = intersect(prev.LegacyTCCUsages, current.LegacyTCCUsages)
	out.LegacyDeadSymbols = intersect(prev.LegacyDeadSymbols, current.LegacyDeadSymbols)
	out.LegacyTestOnlySymbols = intersect(prev.LegacyTestOnlySymbols, current.LegacyTestOnlySymbols)
	out.LegacyOrphanPkgs = intersect(prev.LegacyOrphanPkgs, current.LegacyOrphanPkgs)

	out.Normalize()
	return out, changes
}

func uniqueSorted(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	cp := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		cp = append(cp, s)
	}
	sort.Strings(cp)
	if len(cp) == 0 {
		return nil
	}
	return cp
}

func toSet(in []string) map[string]bool {
	m := make(map[string]bool, len(in))
	for _, s := range in {
		m[s] = true
	}
	return m
}

package kongrpc

import (
	"bytes"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"sort"
	"strings"

	"kong/internal/kongproto"
	"kong/internal/pathfmt"
)

const maxTranslationSessionOverrides = 256

func normalizeThemeDeletedIDs(src map[string]int64) map[string]int64 {
	if len(src) == 0 {
		return nil
	}
	clean := make(map[string]int64, len(src))
	for rawID, ts := range src {
		id := strings.TrimSpace(rawID)
		if id == "" || ts <= 0 {
			continue
		}
		if ts > clean[id] {
			clean[id] = ts
		}
	}
	if len(clean) == 0 {
		return nil
	}
	return clean
}

// normalizeTranslationSessionOverrides strips @host/ prefixes from session
// translation override keys and deterministically bounds the map size.
func normalizeTranslationSessionOverrides(src map[string]bool) map[string]bool {
	if len(src) == 0 {
		return nil
	}
	rawKeys := make([]string, 0, len(src))
	for k := range src {
		rawKeys = append(rawKeys, k)
	}
	// '@' (64) sorts before alphanumeric IDs so unprefixed keys override stale qualified duplicates.
	sort.Strings(rawKeys)
	clean := make(map[string]bool, min(len(src), maxTranslationSessionOverrides))
	for _, rawKey := range rawKeys {
		_, sid := pathfmt.SplitServerEntityID(rawKey)
		sid = strings.TrimSpace(sid)
		if sid == "" {
			continue
		}
		clean[sid] = src[rawKey]
	}
	if len(clean) == 0 {
		return nil
	}
	if len(clean) > maxTranslationSessionOverrides {
		keys := make([]string, 0, len(clean))
		for k := range clean {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		capped := make(map[string]bool, maxTranslationSessionOverrides)
		for _, k := range keys[len(keys)-maxTranslationSessionOverrides:] {
			capped[k] = clean[k]
		}
		return capped
	}
	return clean
}

func meshProfileNormalizedContentEqual(a, b kongproto.MeshProfile) bool {
	NormalizeMeshProfile(&a)
	NormalizeMeshProfile(&b)
	a.Revision, b.Revision = 0, 0
	a.UpdatedAtUnixMs, b.UpdatedAtUnixMs = 0, 0
	a.OriginHostID, b.OriginHostID = "", ""
	a.Interface.SidebarSessionGroupsUpdatedAtMs, b.Interface.SidebarSessionGroupsUpdatedAtMs = 0, 0
	ab, errA := json.Marshal(a)
	bb, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(ab, bb)
}

func applyChangedInterfaceScalars(out *kongproto.MeshInterfaceConfig, base, next kongproto.MeshInterfaceConfig) {
	if out == nil {
		return
	}
	outVal := reflect.ValueOf(out).Elem()
	bVal := reflect.ValueOf(base)
	nVal := reflect.ValueOf(next)
	typ := outVal.Type()
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		if f.PkgPath != "" || f.Type.Kind() == reflect.Map {
			continue
		}
		switch f.Name {
		case "SidebarSessionGroupsUpdatedAtMs", "FavoriteModels", "OnboardingCompleted":
			continue
		}
		bField := bVal.Field(i)
		nField := nVal.Field(i)
		outField := outVal.Field(i)
		if !reflect.DeepEqual(bField.Interface(), nField.Interface()) {
			outField.Set(nField)
		}
	}
}

func customThemesByID(list []kongproto.MeshCustomTheme) map[string]kongproto.MeshCustomTheme {
	out := make(map[string]kongproto.MeshCustomTheme, len(list))
	for _, th := range list {
		id := strings.TrimSpace(th.ID)
		if id != "" && len(th.Data) > 0 {
			th.ID = id
			out[id] = th
		}
	}
	return out
}

func reconcileClientThemes(cur, base, next kongproto.MeshThemesConfig) kongproto.MeshThemesConfig {
	out := cur
	if base.LightExtended != next.LightExtended {
		out.LightExtended = next.LightExtended
	}
	if base.DarkExtended != next.DarkExtended {
		out.DarkExtended = next.DarkExtended
	}
	if base.LightID != next.LightID {
		out.LightID = next.LightID
	}
	if base.DarkID != next.DarkID {
		out.DarkID = next.DarkID
	}

	mergedDeleted := maps.Clone(cur.DeletedIDs)
	for id, nTs := range next.DeletedIDs {
		if nTs > base.DeletedIDs[id] && nTs > mergedDeleted[id] {
			if mergedDeleted == nil {
				mergedDeleted = make(map[string]int64)
			}
			mergedDeleted[id] = nTs
		}
	}
	for id, bTs := range base.DeletedIDs {
		if _, ok := next.DeletedIDs[id]; !ok {
			if curTs, exists := mergedDeleted[id]; exists && curTs == bTs {
				delete(mergedDeleted, id)
			}
		}
	}

	curByID := customThemesByID(cur.Custom)
	baseByID := customThemesByID(base.Custom)
	nextByID := customThemesByID(next.Custom)
	for id, bTh := range baseByID {
		nTh, ok := nextByID[id]
		if !ok {
			if curTh, exists := curByID[id]; exists && bytes.Equal(curTh.Data, bTh.Data) {
				delete(curByID, id)
			}
			continue
		}
		if !bytes.Equal(bTh.Data, nTh.Data) {
			curByID[id] = nTh
			delete(mergedDeleted, id)
		}
	}
	for id, nTh := range nextByID {
		if _, wasInBase := baseByID[id]; !wasInBase {
			curByID[id] = nTh
			delete(mergedDeleted, id)
		}
	}

	custom := make([]kongproto.MeshCustomTheme, 0, len(curByID))
	for id, th := range curByID {
		if mergedDeleted[id] > 0 {
			continue
		}
		custom = append(custom, th)
	}
	sort.Slice(custom, func(i, j int) bool { return custom[i].ID < custom[j].ID })
	if len(custom) == 0 {
		custom = nil
	}
	out.Custom = custom
	if len(mergedDeleted) == 0 {
		out.DeletedIDs = nil
	} else {
		out.DeletedIDs = mergedDeleted
	}
	return out
}

func reconcileLegacyNilBase(cur, next kongproto.MeshProfile) kongproto.MeshProfile {
	if next.Revision == 0 || next.Revision >= cur.Revision {
		return next
	}
	if len(next.Interface.SidebarSessionGroups) == 0 && len(cur.Interface.SidebarSessionGroups) > 0 {
		next.Interface.SidebarSessionGroups = maps.Clone(cur.Interface.SidebarSessionGroups)
		next.Interface.SidebarSessionGroupsUpdatedAtMs = cur.Interface.SidebarSessionGroupsUpdatedAtMs
	}
	if len(next.Network.IrohRelays) == 0 && !next.Network.IrohDisableDefaultRelays && next.Network.IrohRelaysUpdatedAtUnix == 0 &&
		(len(cur.Network.IrohRelays) > 0 || cur.Network.IrohDisableDefaultRelays || cur.Network.IrohRelaysUpdatedAtUnix > 0) {
		next.Network = kongproto.MeshNetworkConfig{
			IrohRelays:               slices.Clone(cur.Network.IrohRelays),
			IrohDisableDefaultRelays: cur.Network.IrohDisableDefaultRelays,
			IrohRelaysUpdatedAtUnix:  cur.Network.IrohRelaysUpdatedAtUnix,
		}
	}
	if len(cur.Themes.DeletedIDs) > 0 || len(cur.Themes.Custom) > 0 {
		mergedDel := make(map[string]int64, len(cur.Themes.DeletedIDs)+len(next.Themes.DeletedIDs))
		for id, ts := range cur.Themes.DeletedIDs {
			if ts > 0 {
				mergedDel[id] = ts
			}
		}
		for id, ts := range next.Themes.DeletedIDs {
			if ts > mergedDel[id] {
				mergedDel[id] = ts
			}
		}
		byID := customThemesByID(cur.Themes.Custom)
		for id, th := range customThemesByID(next.Themes.Custom) {
			if mergedDel[id] == 0 {
				byID[id] = th
			}
		}
		var mergedCustom []kongproto.MeshCustomTheme
		for id, th := range byID {
			if mergedDel[id] == 0 {
				mergedCustom = append(mergedCustom, th)
			}
		}
		sort.Slice(mergedCustom, func(i, j int) bool { return mergedCustom[i].ID < mergedCustom[j].ID })
		next.Themes.Custom = mergedCustom
		if len(mergedDel) > 0 {
			next.Themes.DeletedIDs = mergedDel
		} else {
			next.Themes.DeletedIDs = nil
		}
	}
	if len(cur.Composer.Projects) > 0 {
		merged := maps.Clone(cur.Composer.Projects)
		for k, v := range next.Composer.Projects {
			if merged == nil {
				merged = make(map[string]kongproto.MeshComposerProjectSelection)
			}
			merged[k] = v
		}
		next.Composer.Projects = merged
	}
	return next
}

func reconcileMeshComposer(winner, loser kongproto.MeshComposerPrefs) kongproto.MeshComposerPrefs {
	out := winner
	if len(loser.Projects) == 0 {
		out.Projects = maps.Clone(winner.Projects)
		return out
	}
	merged := maps.Clone(loser.Projects)
	for pid, sel := range winner.Projects {
		if merged == nil {
			merged = make(map[string]kongproto.MeshComposerProjectSelection, len(winner.Projects))
		}
		merged[pid] = sel
	}
	out.Projects = merged
	return out
}

func mergeThemesWithTombstones(local, incoming, winner, loser kongproto.MeshProfile) ([]kongproto.MeshCustomTheme, map[string]int64) {
	mergedDeleted := make(map[string]int64)
	for id, ts := range local.Themes.DeletedIDs {
		if ts > 0 {
			mergedDeleted[id] = ts
		}
	}
	for id, ts := range incoming.Themes.DeletedIDs {
		if ts > mergedDeleted[id] {
			mergedDeleted[id] = ts
		}
	}

	winnerByID := customThemesByID(winner.Themes.Custom)
	for id := range winnerByID {
		if winner.Themes.DeletedIDs[id] == 0 && winner.UpdatedAtUnixMs > mergedDeleted[id] {
			delete(mergedDeleted, id)
		}
	}

	byID := make(map[string]kongproto.MeshCustomTheme, len(winner.Themes.Custom)+len(loser.Themes.Custom))
	for _, th := range loser.Themes.Custom {
		if mergedDeleted[th.ID] == 0 {
			byID[th.ID] = th
		}
	}
	for _, th := range winner.Themes.Custom {
		if mergedDeleted[th.ID] == 0 {
			byID[th.ID] = th
		}
	}
	mergedCustom := make([]kongproto.MeshCustomTheme, 0, len(byID))
	for _, th := range byID {
		mergedCustom = append(mergedCustom, th)
	}
	sort.Slice(mergedCustom, func(i, j int) bool { return mergedCustom[i].ID < mergedCustom[j].ID })
	if len(mergedDeleted) == 0 {
		mergedDeleted = nil
	}
	return mergedCustom, mergedDeleted
}

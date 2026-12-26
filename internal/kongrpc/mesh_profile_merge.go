package kongrpc

import (
	"encoding/json"
	"kong/internal/agentproto"
	"maps"
	"math"
	"slices"
	"sort"
	"strings"

	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"kong/internal/transport/meshconn"
)

const maxSidebarSessionGroups = 512

// NormalizeSidebarSessionGroups strips server prefixes, drops invalid or self-referential
// entries, and deterministically bounds the persisted sidebar folder override map.
func NormalizeSidebarSessionGroups(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	rawKeys := make([]string, 0, len(src))
	for k := range src {
		rawKeys = append(rawKeys, k)
	}
	// '@' (64) sorts before alphanumeric IDs so unprefixed keys override stale qualified duplicates deterministically.
	sort.Strings(rawKeys)
	clean := make(map[string]string, min(len(src), maxSidebarSessionGroups))
	for _, rawChild := range rawKeys {
		_, childID := pathfmt.SplitServerEntityID(rawChild)
		childID = strings.TrimSpace(childID)
		if childID == "" || childID == kongproto.SidebarSessionGroupDetached {
			continue
		}
		parentVal := strings.TrimSpace(src[rawChild])
		if parentVal != kongproto.SidebarSessionGroupDetached {
			_, parentVal = pathfmt.SplitServerEntityID(parentVal)
			parentVal = strings.TrimSpace(parentVal)
		}
		if parentVal == "" || parentVal == childID {
			continue
		}
		clean[childID] = parentVal
	}
	if len(clean) == 0 {
		return nil
	}
	if len(clean) > maxSidebarSessionGroups {
		keys := make([]string, 0, len(clean))
		for k := range clean {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		capped := make(map[string]string, maxSidebarSessionGroups)
		for _, k := range keys[len(keys)-maxSidebarSessionGroups:] {
			capped[k] = clean[k]
		}
		return capped
	}
	return clean
}

// NormalizeMeshProfile clamps and canonicalizes all MeshProfile fields.
func NormalizeMeshProfile(p *kongproto.MeshProfile) {
	if p == nil {
		return
	}
	if p.Version == 0 {
		p.Version = 2
	}
	p.OriginHostID = strings.TrimSpace(p.OriginHostID)

	normalizeMeshProfileInterfaceAndThemes(p)
	normalizeMeshProfileTerminal(p)
	normalizeMeshProfileUsageAndNetwork(p)
}

func normalizeMeshProfileInterfaceAndThemes(p *kongproto.MeshProfile) {
	// Interface
	iface := &p.Interface
	iface.Scheme = max(0, min(2, iface.Scheme))
	iface.Material = max(0, min(1, iface.Material))
	iface.Motion = max(0, min(3, iface.Motion))
	iface.StreamRevealEffect = kongproto.NormalizeStreamRevealEffect(iface.StreamRevealEffect)
	iface.StreamRevealUnit = kongproto.NormalizeStreamRevealUnit(iface.StreamRevealUnit)
	iface.FontFamily = strings.TrimSpace(iface.FontFamily)
	iface.MonoFontFamily = strings.TrimSpace(iface.MonoFontFamily)
	if iface.FontSize <= 0 {
		iface.FontSize = 14
	}
	iface.FontSize = max(12, min(20, math.Round(iface.FontSize)))
	if iface.LineHeight <= 0 {
		iface.LineHeight = 1.62
	}
	iface.LineHeight = max(1.2, min(2.0, math.Round(iface.LineHeight*100)/100))
	switch strings.ToLower(strings.TrimSpace(iface.DefaultGitAction)) {
	case "commit", "create_pr":
		iface.DefaultGitAction = strings.ToLower(strings.TrimSpace(iface.DefaultGitAction))
	default:
		iface.DefaultGitAction = "commit_push"
	}
	switch strings.ToLower(strings.TrimSpace(iface.FollowUpBehavior)) {
	case "queue":
		iface.FollowUpBehavior = "queue"
	default:
		iface.FollowUpBehavior = "steer"
	}
	// Onboarding completion and model favorites are strictly per-device and must
	// never replicate via kongproto.MeshProfile.
	iface.OnboardingCompleted = false
	iface.FavoriteModels = nil
	iface.SidebarSessionGroups = NormalizeSidebarSessionGroups(iface.SidebarSessionGroups)
	if iface.SidebarSessionGroupsUpdatedAtMs < 0 {
		iface.SidebarSessionGroupsUpdatedAtMs = 0
	}

	// Themes
	p.Themes.DeletedIDs = normalizeThemeDeletedIDs(p.Themes.DeletedIDs)
	if len(p.Themes.Custom) > 0 {
		seen := make(map[string]bool, len(p.Themes.Custom))
		clean := make([]kongproto.MeshCustomTheme, 0, len(p.Themes.Custom))
		for _, th := range p.Themes.Custom {
			id := strings.TrimSpace(th.ID)
			if id == "" || seen[id] || len(th.Data) == 0 {
				continue
			}
			if p.Themes.DeletedIDs[id] > 0 {
				continue
			}
			seen[id] = true
			th.ID = id
			clean = append(clean, th)
		}
		sort.Slice(clean, func(i, j int) bool { return clean[i].ID < clean[j].ID })
		p.Themes.Custom = clean
	}
}

func normalizeMeshProfileTerminal(p *kongproto.MeshProfile) {
	// Terminal rendering
	term := &p.Terminal
	if term.FontSize <= 0 {
		term.FontSize = 13
	}
	term.FontSize = max(9, min(32, term.FontSize))
	if term.LineHeight <= 0 {
		term.LineHeight = 1.15
	}
	term.LineHeight = max(0.9, min(2.0, term.LineHeight))
	switch strings.ToLower(strings.TrimSpace(term.CursorStyle)) {
	case "bar", "underline":
		term.CursorStyle = strings.ToLower(strings.TrimSpace(term.CursorStyle))
	default:
		term.CursorStyle = "block"
	}
}

func normalizeMeshProfileUsageAndNetwork(p *kongproto.MeshProfile) {
	// Usage
	switch strings.ToLower(strings.TrimSpace(p.Usage.Metric)) {
	case "cost", "tokens", "magpie":
		p.Usage.Metric = strings.ToLower(strings.TrimSpace(p.Usage.Metric))
	default:
		p.Usage.Metric = "limits"
	}
	switch p.Usage.WindowDays {
	case 1, 7, 30, 90:
	default:
		p.Usage.WindowDays = 30
	}
	switch strings.ToLower(strings.TrimSpace(p.Usage.BreakdownTab)) {
	case "time":
		p.Usage.BreakdownTab = "time"
	default:
		p.Usage.BreakdownTab = "model"
	}

	// Archive
	p.Archive.AutoArchiveSettledAfter = agentproto.NormalizeAutoArchiveSettledAfter(p.Archive.AutoArchiveSettledAfter)

	// Network (personal Iroh relay list replicated across all mesh nodes/clients)
	if len(p.Network.IrohRelays) > 0 {
		if norm, _, err := meshconn.NormalizeCustomIrohRelays(p.Network.IrohRelays, ""); err == nil {
			p.Network.IrohRelays = norm
		}
	}
	if p.Network.IrohRelaysUpdatedAtUnix < 0 {
		p.Network.IrohRelaysUpdatedAtUnix = 0
	}
}

// NormalizeNodeConfig clamps and sanitizes node-local settings.
func NormalizeNodeConfig(c *kongproto.NodeConfig) {
	if c == nil {
		return
	}
	if c.Version == 0 {
		c.Version = 2
	}
	integ := &c.Integrations
	// Everything but "manual" is automatic: "check" was the default before
	// that, never a choice anyone had to make.
	switch strings.ToLower(strings.TrimSpace(integ.RuntimeUpdatePolicy)) {
	case "manual", "off":
		integ.RuntimeUpdatePolicy = "manual"
	default:
		integ.RuntimeUpdatePolicy = "auto"
	}
	if integ.RuntimeCheckIntervalHours <= 0 {
		integ.RuntimeCheckIntervalHours = 1
	}
	integ.RuntimeCheckIntervalHours = max(1, min(24, math.Round(integ.RuntimeCheckIntervalHours)))
	switch strings.ToLower(strings.TrimSpace(integ.AgentMode)) {
	case "managed", "custom":
		integ.AgentMode = strings.ToLower(strings.TrimSpace(integ.AgentMode))
	default:
		integ.AgentMode = "auto"
	}
	switch strings.ToLower(strings.TrimSpace(integ.AgentChannel)) {
	case "beta", "prerelease", "pre-release":
		integ.AgentChannel = "beta"
	default:
		integ.AgentChannel = "stable"
	}
	switch strings.ToLower(strings.TrimSpace(integ.AntigravityMode)) {
	case "managed", "custom":
		integ.AntigravityMode = strings.ToLower(strings.TrimSpace(integ.AntigravityMode))
	default:
		integ.AntigravityMode = "auto"
	}
	switch strings.ToLower(strings.TrimSpace(integ.AntigravityChannel)) {
	case "beta", "prerelease", "pre-release":
		integ.AntigravityChannel = "beta"
	default:
		integ.AntigravityChannel = "stable"
	}
	integ.CodexBinaryPath = strings.TrimSpace(integ.CodexBinaryPath)
	integ.AntigravityBinaryPath = strings.TrimSpace(integ.AntigravityBinaryPath)
	integ.ClaudeBinaryPath = strings.TrimSpace(integ.ClaudeBinaryPath)
	integ.CursorBinaryPath = strings.TrimSpace(integ.CursorBinaryPath)
	integ.OpenCodeBinaryPath = strings.TrimSpace(integ.OpenCodeBinaryPath)
	integ.GrokBinaryPath = strings.TrimSpace(integ.GrokBinaryPath)
	integ.PiBinaryPath = strings.TrimSpace(integ.PiBinaryPath)
	integ.KimiBinaryPath = strings.TrimSpace(integ.KimiBinaryPath)
	if len(integ.FavoriteModels) > 0 {
		clean := make([]string, 0, len(integ.FavoriteModels))
		seen := make(map[string]bool, len(integ.FavoriteModels))
		for _, raw := range integ.FavoriteModels {
			v := strings.TrimSpace(raw)
			if v == "" {
				continue
			}
			k := strings.ToLower(v)
			if seen[k] {
				continue
			}
			seen[k] = true
			clean = append(clean, v)
		}
		if len(clean) == 0 {
			integ.FavoriteModels = nil
		} else {
			integ.FavoriteModels = clean
		}
	} else {
		integ.FavoriteModels = nil
	}

	switch strings.ToLower(strings.TrimSpace(c.Terminal.ShellMode)) {
	case "zsh", "bash", "powershell", "cmd", "custom":
		c.Terminal.ShellMode = strings.ToLower(strings.TrimSpace(c.Terminal.ShellMode))
	default:
		c.Terminal.ShellMode = "system"
	}
	c.Terminal.CustomShell = strings.TrimSpace(c.Terminal.CustomShell)

	c.Translation.ProviderID = strings.TrimSpace(c.Translation.ProviderID)
	c.Translation.BaseURL = strings.TrimSpace(c.Translation.BaseURL)
	if c.Translation.BaseURL == "" {
		c.Translation.BaseURL = kongproto.DefaultTranslateBaseURL
	}
	c.Translation.Model = strings.TrimSpace(c.Translation.Model)
	NormalizeNodeTranslationPlugin(&c.Translation.Plugin)
	NormalizeNodeAIConfig(&c.AI)

	if c.Usage.LimitsRefreshMinutes <= 0 {
		c.Usage.LimitsRefreshMinutes = kongproto.DefaultLimitsRefreshMinutes
	}
	c.Usage.LimitsRefreshMinutes = min(c.Usage.LimitsRefreshMinutes, kongproto.MaxLimitsRefreshMinutes)

	switch strings.ToLower(strings.TrimSpace(c.Proxy.Mode)) {
	case kongproto.ProxyModeOff:
		c.Proxy.Mode = kongproto.ProxyModeOff
	case kongproto.ProxyModeManual:
		c.Proxy.Mode = kongproto.ProxyModeManual
	default:
		c.Proxy.Mode = kongproto.ProxyModeSystem
	}
	c.Proxy.URL = strings.TrimSpace(c.Proxy.URL)
	c.Proxy.NoProxy = strings.TrimSpace(c.Proxy.NoProxy)
}

// NormalizeNodeTranslationPlugin clamps the per-device Phrase Translate
// presentation settings owned by one node.
func NormalizeNodeTranslationPlugin(tr *kongproto.NodeTranslationPluginConfig) {
	if tr == nil {
		return
	}
	tr.SourceLang = strings.TrimSpace(tr.SourceLang)
	if tr.SourceLang == "" {
		tr.SourceLang = "zh-CN"
	}
	tr.TargetLang = strings.TrimSpace(tr.TargetLang)
	if tr.TargetLang == "" {
		tr.TargetLang = "en"
	}
	switch strings.ToLower(strings.TrimSpace(tr.ReadingMode)) {
	case "chinese", "english":
		tr.ReadingMode = strings.ToLower(strings.TrimSpace(tr.ReadingMode))
	default:
		tr.ReadingMode = "bilingual"
	}
	if len(tr.AgentOverrides) > 0 {
		clean := make(map[string]bool, len(tr.AgentOverrides))
		for k, v := range tr.AgentOverrides {
			if nk := agentproto.NormalizeEngine(k); nk != "" {
				clean[nk] = v
			}
		}
		if len(clean) == 0 {
			clean = nil
		}
		tr.AgentOverrides = clean
	} else {
		tr.AgentOverrides = nil
	}
	tr.SessionOverrides = normalizeTranslationSessionOverrides(tr.SessionOverrides)
}

// NormalizeNodeAIConfig deduplicates configured AI providers, canonicalizes
// protocols/defaults, and clamps SystemOne settings.
func NormalizeNodeAIConfig(ai *kongproto.NodeAIConfig) {
	if ai == nil {
		return
	}
	var clean []kongproto.AIProviderConfig
	var firstEnabledID string
	var firstID string
	seen := make(map[string]bool, len(ai.Providers))
	for _, raw := range ai.Providers {
		id := strings.TrimSpace(raw.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		p := raw
		p.ID = id
		p.Name = strings.TrimSpace(p.Name)
		if p.Name == "" {
			p.Name = id
		}
		switch strings.ToLower(strings.TrimSpace(p.Protocol)) {
		case kongproto.AIProtocolOpenAICompatible, "":
			p.Protocol = kongproto.AIProtocolOpenAICompatible
		default:
			p.Protocol = kongproto.AIProtocolOpenAICompatible
		}
		p.BaseURL = strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
		p.DefaultModel = strings.TrimSpace(p.DefaultModel)
		p.BackgroundModel = strings.TrimSpace(p.BackgroundModel)
		if firstID == "" {
			firstID = id
		}
		if p.Enabled && firstEnabledID == "" {
			firstEnabledID = id
		}
		clean = append(clean, p)
	}
	if len(clean) == 0 {
		ai.Providers = nil
		ai.DefaultProviderID = ""
	} else {
		ai.Providers = clean
		defID := strings.TrimSpace(ai.DefaultProviderID)
		if defID == "" || !seen[defID] {
			if firstEnabledID != "" {
				defID = firstEnabledID
			} else {
				defID = ""
			}
		}
		ai.DefaultProviderID = defID
	}

	ai.SystemOne.Endpoint = strings.TrimRight(strings.TrimSpace(ai.SystemOne.Endpoint), "/")
	if ai.SystemOne.Endpoint == "" {
		ai.SystemOne.Endpoint = kongproto.DefaultSystemOneURL
	}
	ai.SystemOne.Model = strings.TrimSpace(ai.SystemOne.Model)
	if ai.SystemOne.Model == "" {
		ai.SystemOne.Model = kongproto.DefaultSystemOneModel
	}
	if ai.SystemOne.TimeoutMs <= 0 {
		ai.SystemOne.TimeoutMs = kongproto.DefaultSystemOneTimeoutMs
	}
	ai.SystemOne.TimeoutMs = max(kongproto.MinSystemOneTimeoutMs, min(kongproto.MaxSystemOneTimeoutMs, ai.SystemOne.TimeoutMs))
}

func meshProfileWins(candidate, current kongproto.MeshProfile) bool {
	if candidate.UpdatedAtUnixMs != current.UpdatedAtUnixMs {
		return candidate.UpdatedAtUnixMs > current.UpdatedAtUnixMs
	}
	if candidate.Revision != current.Revision {
		return candidate.Revision > current.Revision
	}
	return candidate.OriginHostID > current.OriginHostID
}

func meshSectionJSONEqual(a, b any) bool {
	ab, errA := json.Marshal(a)
	bb, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(ab) == string(bb)
}

func mergeChangedMapEntries[K comparable, V comparable](cur, base, next map[K]V) map[K]V {
	out := maps.Clone(cur)
	for k, bVal := range base {
		if nVal, ok := next[k]; !ok {
			if curVal, exists := out[k]; exists && curVal == bVal {
				delete(out, k)
			}
		} else if nVal != bVal {
			if out == nil {
				out = make(map[K]V)
			}
			out[k] = nVal
		}
	}
	for k, nVal := range next {
		if _, wasInBase := base[k]; !wasInBase {
			if out == nil {
				out = make(map[K]V)
			}
			out[k] = nVal
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ReconcileClientMeshProfileSet merges a client's kongproto.MeshProfile update against the
// server's authoritative current profile when the client edited on top of an older
// snapshot (e.g., mobile waking from background or concurrent client changes).
// Only sections and map entries actually modified between base and next are applied
// onto cur, preventing unrelated client actions (such as Composer model selection)
// from resetting sibling sections set on another device.
func ReconcileClientMeshProfileSet(cur kongproto.MeshProfile, base *kongproto.MeshProfile, next kongproto.MeshProfile) kongproto.MeshProfile {
	NormalizeMeshProfile(&cur)
	NormalizeMeshProfile(&next)
	if base == nil {
		return reconcileLegacyNilBase(cur, next)
	}

	b := *base
	NormalizeMeshProfile(&b)
	if b.Revision == cur.Revision && meshProfileNormalizedContentEqual(b, cur) {
		return next
	}

	out := cur
	bIfaceCmp, nextIfaceCmp := b.Interface, next.Interface
	bIfaceCmp.SidebarSessionGroupsUpdatedAtMs = 0
	nextIfaceCmp.SidebarSessionGroupsUpdatedAtMs = 0
	if !meshSectionJSONEqual(bIfaceCmp, nextIfaceCmp) {
		applyChangedInterfaceScalars(&out.Interface, b.Interface, next.Interface)
		out.Interface.ThreadDetailsItems = mergeChangedMapEntries(cur.Interface.ThreadDetailsItems, b.Interface.ThreadDetailsItems, next.Interface.ThreadDetailsItems)
		out.Interface.PreferredScriptByProject = mergeChangedMapEntries(cur.Interface.PreferredScriptByProject, b.Interface.PreferredScriptByProject, next.Interface.PreferredScriptByProject)
		out.Interface.SidebarSessionGroups = mergeChangedMapEntries(cur.Interface.SidebarSessionGroups, b.Interface.SidebarSessionGroups, next.Interface.SidebarSessionGroups)
		out.Interface.SidebarSessionGroupsUpdatedAtMs = cur.Interface.SidebarSessionGroupsUpdatedAtMs
	}
	if !meshSectionJSONEqual(b.Themes, next.Themes) {
		out.Themes = reconcileClientThemes(cur.Themes, b.Themes, next.Themes)
	}
	if !meshSectionJSONEqual(b.Terminal, next.Terminal) {
		out.Terminal = next.Terminal
	}
	if !meshSectionJSONEqual(b.Developer, next.Developer) {
		out.Developer = next.Developer
	}
	if !meshSectionJSONEqual(b.Usage, next.Usage) {
		out.Usage = next.Usage
	}
	if !meshSectionJSONEqual(b.Archive, next.Archive) {
		out.Archive = next.Archive
	}
	if !meshSectionJSONEqual(b.Network, next.Network) {
		out.Network = next.Network
	}
	if !meshSectionJSONEqual(b.Composer, next.Composer) {
		mergedProj := maps.Clone(cur.Composer.Projects)
		for pid, bSel := range b.Composer.Projects {
			if nSel, ok := next.Composer.Projects[pid]; !ok {
				if curSel, exists := mergedProj[pid]; exists && meshSectionJSONEqual(curSel, bSel) {
					delete(mergedProj, pid)
				}
			} else if !meshSectionJSONEqual(bSel, nSel) {
				if mergedProj == nil {
					mergedProj = make(map[string]kongproto.MeshComposerProjectSelection)
				}
				mergedProj[pid] = nSel
			}
		}
		for pid, nSel := range next.Composer.Projects {
			if _, wasInBase := b.Composer.Projects[pid]; !wasInBase {
				if mergedProj == nil {
					mergedProj = make(map[string]kongproto.MeshComposerProjectSelection)
				}
				mergedProj[pid] = nSel
			}
		}
		if len(mergedProj) == 0 {
			out.Composer.Projects = nil
		} else {
			out.Composer.Projects = mergedProj
		}
	}
	NormalizeMeshProfile(&out)
	return out
}

func reconcileMeshSidebarSessionGroups(local, incoming kongproto.MeshInterfaceConfig, out *kongproto.MeshInterfaceConfig) {
	localHas := len(local.SidebarSessionGroups) > 0
	incomingHas := len(incoming.SidebarSessionGroups) > 0
	switch {
	case incoming.SidebarSessionGroupsUpdatedAtMs > local.SidebarSessionGroupsUpdatedAtMs:
		out.SidebarSessionGroups = maps.Clone(incoming.SidebarSessionGroups)
		out.SidebarSessionGroupsUpdatedAtMs = incoming.SidebarSessionGroupsUpdatedAtMs
	case local.SidebarSessionGroupsUpdatedAtMs > incoming.SidebarSessionGroupsUpdatedAtMs:
		out.SidebarSessionGroups = maps.Clone(local.SidebarSessionGroups)
		out.SidebarSessionGroupsUpdatedAtMs = local.SidebarSessionGroupsUpdatedAtMs
	case incomingHas && !localHas:
		out.SidebarSessionGroups = maps.Clone(incoming.SidebarSessionGroups)
		out.SidebarSessionGroupsUpdatedAtMs = incoming.SidebarSessionGroupsUpdatedAtMs
	case localHas && !incomingHas:
		out.SidebarSessionGroups = maps.Clone(local.SidebarSessionGroups)
		out.SidebarSessionGroupsUpdatedAtMs = local.SidebarSessionGroupsUpdatedAtMs
	default:
		out.SidebarSessionGroups = maps.Clone(out.SidebarSessionGroups)
	}
}

// MergeMeshProfiles reconciles a local kongproto.MeshProfile with an incoming peer
// kongproto.MeshProfile deterministically via (Revision, UpdatedAtUnixMs, OriginHostID)
// while union-merging custom themes and respecting theme deletion tombstones.
func MergeMeshProfiles(local, incoming kongproto.MeshProfile) (kongproto.MeshProfile, bool) {
	NormalizeMeshProfile(&local)
	NormalizeMeshProfile(&incoming)

	// Decide winner for scalar fields.
	winner := local
	loser := incoming
	wonByIncoming := meshProfileWins(incoming, local)
	if wonByIncoming {
		winner = incoming
		loser = local
	}

	mergedCustom, mergedDeleted := mergeThemesWithTombstones(local, incoming, winner, loser)

	out := winner
	if loser.Revision > out.Revision {
		out.Revision = loser.Revision
	}
	if loser.UpdatedAtUnixMs > out.UpdatedAtUnixMs {
		out.UpdatedAtUnixMs = loser.UpdatedAtUnixMs
	}
	out.Themes.Custom = mergedCustom
	out.Themes.DeletedIDs = mergedDeleted

	// Reconcile personal Iroh relay config by its own timestamp so a node with
	// unconfigured relays never wipes another node's relays due to unrelated edits.
	localHasRelays := len(local.Network.IrohRelays) > 0 || local.Network.IrohDisableDefaultRelays
	incomingHasRelays := len(incoming.Network.IrohRelays) > 0 || incoming.Network.IrohDisableDefaultRelays
	switch {
	case incoming.Network.IrohRelaysUpdatedAtUnix > local.Network.IrohRelaysUpdatedAtUnix:
		out.Network = kongproto.MeshNetworkConfig{
			IrohRelays:               slices.Clone(incoming.Network.IrohRelays),
			IrohDisableDefaultRelays: incoming.Network.IrohDisableDefaultRelays,
			IrohRelaysUpdatedAtUnix:  incoming.Network.IrohRelaysUpdatedAtUnix,
		}
	case local.Network.IrohRelaysUpdatedAtUnix > incoming.Network.IrohRelaysUpdatedAtUnix:
		out.Network = kongproto.MeshNetworkConfig{
			IrohRelays:               slices.Clone(local.Network.IrohRelays),
			IrohDisableDefaultRelays: local.Network.IrohDisableDefaultRelays,
			IrohRelaysUpdatedAtUnix:  local.Network.IrohRelaysUpdatedAtUnix,
		}
	case incomingHasRelays && !localHasRelays:
		out.Network = kongproto.MeshNetworkConfig{
			IrohRelays:               slices.Clone(incoming.Network.IrohRelays),
			IrohDisableDefaultRelays: incoming.Network.IrohDisableDefaultRelays,
			IrohRelaysUpdatedAtUnix:  incoming.Network.IrohRelaysUpdatedAtUnix,
		}
	case localHasRelays && !incomingHasRelays:
		out.Network = kongproto.MeshNetworkConfig{
			IrohRelays:               slices.Clone(local.Network.IrohRelays),
			IrohDisableDefaultRelays: local.Network.IrohDisableDefaultRelays,
			IrohRelaysUpdatedAtUnix:  local.Network.IrohRelaysUpdatedAtUnix,
		}
	}

	out.Composer = reconcileMeshComposer(winner.Composer, loser.Composer)

	reconcileMeshSidebarSessionGroups(local.Interface, incoming.Interface, &out.Interface)

	NormalizeMeshProfile(&out)

	sidebarGroupsChanged := !maps.Equal(local.Interface.SidebarSessionGroups, out.Interface.SidebarSessionGroups) ||
		local.Interface.SidebarSessionGroupsUpdatedAtMs != out.Interface.SidebarSessionGroupsUpdatedAtMs
	composerChanged := !meshSectionJSONEqual(local.Composer.Projects, out.Composer.Projects)

	changed := wonByIncoming ||
		out.Revision != local.Revision ||
		out.UpdatedAtUnixMs != local.UpdatedAtUnixMs ||
		sidebarGroupsChanged ||
		composerChanged ||
		!slices.EqualFunc(local.Themes.Custom, out.Themes.Custom, func(a, b kongproto.MeshCustomTheme) bool {
			return a.ID == b.ID && string(a.Data) == string(b.Data)
		}) ||
		!maps.Equal(local.Themes.DeletedIDs, out.Themes.DeletedIDs) ||
		!slices.Equal(local.Network.IrohRelays, out.Network.IrohRelays) ||
		local.Network.IrohDisableDefaultRelays != out.Network.IrohDisableDefaultRelays ||
		local.Network.IrohRelaysUpdatedAtUnix != out.Network.IrohRelaysUpdatedAtUnix
	return out, changed
}

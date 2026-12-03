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
	normalizeMeshProfileTerminalAndUpdates(p)
	normalizeMeshProfileUsageAndNetwork(p)
}

func normalizeMeshProfileInterfaceAndThemes(p *kongproto.MeshProfile) {
	// Interface
	iface := &p.Interface
	iface.Scheme = max(0, min(2, iface.Scheme))
	iface.Material = max(0, min(1, iface.Material))
	if iface.MobileMaterial != nil {
		v := max(0, min(1, *iface.MobileMaterial))
		iface.MobileMaterial = &v
	}
	iface.Density = max(0, min(1, iface.Density))
	iface.Motion = max(0, min(3, iface.Motion))
	iface.Layout = max(0, min(2, iface.Layout))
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
	if iface.UIScale <= 0 {
		iface.UIScale = 100
	}
	iface.UIScale = max(80, min(150, math.Round(iface.UIScale/5)*5))
	if iface.ContentMaxWidth <= 0 {
		iface.ContentMaxWidth = 840
	}
	iface.ContentMaxWidth = max(640, min(1400, math.Round(iface.ContentMaxWidth/20)*20))
	if iface.SidebarWidth <= 0 {
		iface.SidebarWidth = 288
	}
	iface.SidebarWidth = max(220, min(380, iface.SidebarWidth))
	if iface.SidebarText <= 0 {
		iface.SidebarText = 13
	}
	iface.SidebarText = max(13, min(20, iface.SidebarText))
	iface.TabIcons = max(0, min(3, iface.TabIcons))
	iface.PaddingX = max(0, min(80, iface.PaddingX))
	iface.PaddingY = max(0, min(80, iface.PaddingY))
	switch iface.IconLocation {
	case "Dock and menu bar", "Dock only", "Menu bar only":
	default:
		iface.IconLocation = "Dock and menu bar"
	}
	if strings.TrimSpace(iface.ShellTheme) == "" {
		iface.ShellTheme = "Use theme"
	}
	if strings.TrimSpace(iface.FillProgram) == "" {
		iface.FillProgram = "Automatic"
	}
	if strings.TrimSpace(iface.DefaultOpenInApp) == "" {
		iface.DefaultOpenInApp = "finder"
	} else {
		iface.DefaultOpenInApp = strings.ToLower(strings.TrimSpace(iface.DefaultOpenInApp))
	}
	switch strings.ToLower(strings.TrimSpace(iface.DefaultGitAction)) {
	case "commit", "create_pr":
		iface.DefaultGitAction = strings.ToLower(strings.TrimSpace(iface.DefaultGitAction))
	default:
		iface.DefaultGitAction = "commit_push"
	}
	switch strings.ToLower(strings.TrimSpace(iface.FollowUpBehavior)) {
	case "steer":
		iface.FollowUpBehavior = "steer"
	default:
		iface.FollowUpBehavior = "queue"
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

func normalizeMeshProfileTerminalAndUpdates(p *kongproto.MeshProfile) {
	// Terminal display
	term := &p.Terminal
	switch strings.ToLower(strings.TrimSpace(term.ExitBehavior)) {
	case "close-clean", "close-always":
		term.ExitBehavior = strings.ToLower(strings.TrimSpace(term.ExitBehavior))
	default:
		term.ExitBehavior = "keep"
	}
	if term.FontSize <= 0 {
		term.FontSize = 13
	}
	term.FontSize = max(9, min(32, term.FontSize))
	if term.LineHeight <= 0 {
		term.LineHeight = 1.15
	}
	term.LineHeight = max(0.9, min(2.0, term.LineHeight))
	if term.CellWidth <= 0 {
		term.CellWidth = 1.0
	}
	term.CellWidth = max(0.7, min(1.5, term.CellWidth))
	switch strings.ToLower(strings.TrimSpace(term.CursorStyle)) {
	case "bar", "underline":
		term.CursorStyle = strings.ToLower(strings.TrimSpace(term.CursorStyle))
	default:
		term.CursorStyle = "block"
	}
	switch strings.ToLower(strings.TrimSpace(term.RightClick)) {
	case "copy-or-paste", "paste":
		term.RightClick = strings.ToLower(strings.TrimSpace(term.RightClick))
	default:
		term.RightClick = "menu"
	}
	if term.ScrollbackMB <= 0 {
		term.ScrollbackMB = 10
	}
	term.ScrollbackMB = max(1, min(256, term.ScrollbackMB))
	if term.ScrollSpeed <= 0 {
		term.ScrollSpeed = 1.0
	}
	term.ScrollSpeed = max(0.25, min(4.0, term.ScrollSpeed))
	if term.MinContrast <= 0 {
		term.MinContrast = 1.0
	}
	term.MinContrast = max(1.0, min(21.0, term.MinContrast))

	// Updates
	switch strings.ToLower(strings.TrimSpace(p.Updates.Automation)) {
	case "check", "notify":
		p.Updates.Automation = "check"
	case "manual", "off":
		p.Updates.Automation = "manual"
	default:
		p.Updates.Automation = "auto"
	}
	switch strings.ToLower(strings.TrimSpace(p.Updates.Channel)) {
	case "beta", "prerelease", "pre-release":
		p.Updates.Channel = "beta"
	default:
		p.Updates.Channel = "stable"
	}
	if p.Updates.IntervalHours <= 0 {
		p.Updates.IntervalHours = 4
	}
	p.Updates.IntervalHours = max(1, min(24, math.Round(p.Updates.IntervalHours)))
}

func normalizeMeshProfileUsageAndNetwork(p *kongproto.MeshProfile) {
	// Usage
	switch strings.ToLower(strings.TrimSpace(p.Usage.Metric)) {
	case "cost", "tokens":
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

	// Remote Desktop
	switch p.RemoteDesktop.MaxFPS {
	case 60, 120, 144:
	default:
		p.RemoteDesktop.MaxFPS = 0
	}
	switch strings.ToLower(strings.TrimSpace(p.RemoteDesktop.CloseWindowAction)) {
	case "pip", "disconnect":
		p.RemoteDesktop.CloseWindowAction = strings.ToLower(strings.TrimSpace(p.RemoteDesktop.CloseWindowAction))
	case "background", "":
		p.RemoteDesktop.CloseWindowAction = ""
	default:
		p.RemoteDesktop.CloseWindowAction = ""
	}
	if p.RemoteDesktop.UpdatedAtMs < 0 {
		p.RemoteDesktop.UpdatedAtMs = 0
	}

	// Archive
	p.Archive.AutoArchiveSettledAfter = agentproto.NormalizeAutoArchiveSettledAfter(p.Archive.AutoArchiveSettledAfter)

	// Translation display prefs (no URL/model/secret)
	tr := &p.Translation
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
		tr.AgentOverrides = clean
	}
	tr.SessionOverrides = normalizeTranslationSessionOverrides(tr.SessionOverrides)
	if tr.UpdatedAtMs < 0 {
		tr.UpdatedAtMs = 0
	}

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
	switch strings.ToLower(strings.TrimSpace(integ.RuntimeUpdatePolicy)) {
	case "auto":
		integ.RuntimeUpdatePolicy = "auto"
		integ.AutoUpdateEngines = true
	case "manual", "off":
		integ.RuntimeUpdatePolicy = "manual"
		integ.AutoUpdateEngines = false
	case "check", "notify":
		integ.RuntimeUpdatePolicy = "check"
		integ.AutoUpdateEngines = false
	default:
		if integ.AutoUpdateEngines {
			integ.RuntimeUpdatePolicy = "auto"
		} else {
			integ.RuntimeUpdatePolicy = "check"
		}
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

	c.Translation.BaseURL = strings.TrimSpace(c.Translation.BaseURL)
	if c.Translation.BaseURL == "" {
		c.Translation.BaseURL = kongproto.DefaultTranslateBaseURL
	}
	c.Translation.Model = strings.TrimSpace(c.Translation.Model)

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
// from resetting Translation toggles or overrides set on another device.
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
	if !meshSectionJSONEqual(b.Shortcuts, next.Shortcuts) {
		out.Shortcuts = next.Shortcuts
	}
	if !meshSectionJSONEqual(b.Notifications, next.Notifications) {
		out.Notifications = next.Notifications
	}
	if !meshSectionJSONEqual(b.Terminal, next.Terminal) {
		out.Terminal = next.Terminal
	}
	if !meshSectionJSONEqual(b.Updates, next.Updates) {
		out.Updates = next.Updates
	}
	if !meshSectionJSONEqual(b.Developer, next.Developer) {
		out.Developer = next.Developer
	}
	if !meshSectionJSONEqual(b.Usage, next.Usage) {
		out.Usage = next.Usage
	}
	out.RemoteDesktop = reconcileClientRemoteDesktop(cur.RemoteDesktop, b.RemoteDesktop, next.RemoteDesktop)
	if !meshSectionJSONEqual(b.Archive, next.Archive) {
		out.Archive = next.Archive
	}
	if !meshSectionJSONEqual(b.Network, next.Network) {
		out.Network = next.Network
	}
	bTrCmp, nTrCmp := b.Translation, next.Translation
	bTrCmp.UpdatedAtMs, nTrCmp.UpdatedAtMs = 0, 0
	if !meshSectionJSONEqual(bTrCmp, nTrCmp) {
		if b.Translation.Enabled != next.Translation.Enabled {
			out.Translation.Enabled = next.Translation.Enabled
		}
		if b.Translation.DefaultEnabled != next.Translation.DefaultEnabled {
			out.Translation.DefaultEnabled = next.Translation.DefaultEnabled
		}
		if b.Translation.SourceLang != next.Translation.SourceLang {
			out.Translation.SourceLang = next.Translation.SourceLang
		}
		if b.Translation.TargetLang != next.Translation.TargetLang {
			out.Translation.TargetLang = next.Translation.TargetLang
		}
		if b.Translation.ReadingMode != next.Translation.ReadingMode {
			out.Translation.ReadingMode = next.Translation.ReadingMode
		}
		if b.Translation.LearningEnabled != next.Translation.LearningEnabled {
			out.Translation.LearningEnabled = next.Translation.LearningEnabled
		}
		if b.Translation.LearningExpanded != next.Translation.LearningExpanded {
			out.Translation.LearningExpanded = next.Translation.LearningExpanded
		}
		out.Translation.AgentOverrides = mergeChangedMapEntries(cur.Translation.AgentOverrides, b.Translation.AgentOverrides, next.Translation.AgentOverrides)
		out.Translation.SessionOverrides = mergeChangedMapEntries(cur.Translation.SessionOverrides, b.Translation.SessionOverrides, next.Translation.SessionOverrides)
	}
	out.Translation.UpdatedAtMs = cur.Translation.UpdatedAtMs
	if !meshSectionJSONEqual(b.Composer, next.Composer) {
		if b.Composer.LastProjectID != next.Composer.LastProjectID {
			out.Composer.LastProjectID = next.Composer.LastProjectID
		}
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

	out.Translation = reconcileMeshTranslation(local.Translation, incoming.Translation, winner.Translation, loser.Translation)
	out.RemoteDesktop = reconcileMeshRemoteDesktop(local.RemoteDesktop, incoming.RemoteDesktop, winner.RemoteDesktop, loser.RemoteDesktop)
	out.Composer = reconcileMeshComposer(winner.Composer, loser.Composer)
	if out.Interface.MobileMaterial == nil && loser.Interface.MobileMaterial != nil {
		out.Interface.MobileMaterial = cloneIntPtr(loser.Interface.MobileMaterial)
	}

	reconcileMeshSidebarSessionGroups(local.Interface, incoming.Interface, &out.Interface)

	NormalizeMeshProfile(&out)

	translationChanged := local.Translation.Enabled != out.Translation.Enabled ||
		local.Translation.DefaultEnabled != out.Translation.DefaultEnabled ||
		local.Translation.SourceLang != out.Translation.SourceLang ||
		local.Translation.TargetLang != out.Translation.TargetLang ||
		local.Translation.ReadingMode != out.Translation.ReadingMode ||
		local.Translation.LearningEnabled != out.Translation.LearningEnabled ||
		local.Translation.LearningExpanded != out.Translation.LearningExpanded ||
		local.Translation.UpdatedAtMs != out.Translation.UpdatedAtMs ||
		!maps.Equal(local.Translation.AgentOverrides, out.Translation.AgentOverrides) ||
		!maps.Equal(local.Translation.SessionOverrides, out.Translation.SessionOverrides)
	sidebarGroupsChanged := !maps.Equal(local.Interface.SidebarSessionGroups, out.Interface.SidebarSessionGroups) ||
		local.Interface.SidebarSessionGroupsUpdatedAtMs != out.Interface.SidebarSessionGroupsUpdatedAtMs
	remoteDesktopChanged := !meshSectionJSONEqual(local.RemoteDesktop, out.RemoteDesktop)
	composerChanged := local.Composer.LastProjectID != out.Composer.LastProjectID ||
		!meshSectionJSONEqual(local.Composer.Projects, out.Composer.Projects)
	mobileMaterialChanged := !intPtrEqual(local.Interface.MobileMaterial, out.Interface.MobileMaterial)

	changed := wonByIncoming ||
		out.Revision != local.Revision ||
		out.UpdatedAtUnixMs != local.UpdatedAtUnixMs ||
		translationChanged ||
		sidebarGroupsChanged ||
		remoteDesktopChanged ||
		composerChanged ||
		mobileMaterialChanged ||
		!slices.EqualFunc(local.Themes.Custom, out.Themes.Custom, func(a, b kongproto.MeshCustomTheme) bool {
			return a.ID == b.ID && string(a.Data) == string(b.Data)
		}) ||
		!maps.Equal(local.Themes.DeletedIDs, out.Themes.DeletedIDs) ||
		!slices.Equal(local.Network.IrohRelays, out.Network.IrohRelays) ||
		local.Network.IrohDisableDefaultRelays != out.Network.IrohDisableDefaultRelays ||
		local.Network.IrohRelaysUpdatedAtUnix != out.Network.IrohRelaysUpdatedAtUnix
	return out, changed
}

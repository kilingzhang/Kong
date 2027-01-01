package settings

import (
	"context"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	ResourceProtectionPage = "resource_protection"
	resourceProtectionGiB  = 1 << 30
)

type ResourceProtectionBudget struct {
	Mode          string  `json:"mode"`
	CPUPercent    float64 `json:"cpu_percent,omitempty"`
	WindowSeconds int64   `json:"cpu_window_seconds,omitempty"`
	MemoryBytes   uint64  `json:"memory_bytes,omitempty"`
}

type ResourceProtectionPolicy struct {
	Default  ResourceProtectionBudget            `json:"default"`
	Sessions map[string]ResourceProtectionBudget `json:"sessions"`
}

type ResourceProtectionEdit struct {
	SessionID string                    `json:"session_id,omitempty"`
	Limits    *ResourceProtectionBudget `json:"limits,omitempty"`
	Inherit   bool                      `json:"inherit,omitempty"`
}

type ResourceProtectionDraft struct {
	mode, cpu, window, memory string
}

func BudgetDraft(b ResourceProtectionBudget) ResourceProtectionDraft {
	memory := new(big.Rat).SetFrac(new(big.Int).SetUint64(b.MemoryBytes), big.NewInt(resourceProtectionGiB))
	var gib string
	for precision := 0; precision <= 10; precision++ {
		gib = memory.FloatString(precision)
		if bytes, ok := resourceProtectionMemoryBytes(gib); ok && bytes == b.MemoryBytes {
			break
		}
	}
	return ResourceProtectionDraft{
		mode:   b.Mode,
		cpu:    strconv.FormatFloat(b.CPUPercent, 'g', -1, 64),
		window: strconv.FormatInt(b.WindowSeconds, 10),
		memory: gib,
	}
}

func (d ResourceProtectionDraft) budget() (ResourceProtectionBudget, bool) {
	cpu, cpuErr := strconv.ParseFloat(strings.TrimSpace(d.cpu), 64)
	window, windowErr := strconv.ParseInt(strings.TrimSpace(d.window), 10, 64)
	memory, memoryOK := resourceProtectionMemoryBytes(strings.TrimSpace(d.memory))
	if cpuErr != nil || cpu < 0 || math.IsNaN(cpu) || math.IsInf(cpu, 0) ||
		windowErr != nil || window < 0 || window > int64(math.MaxInt64)/int64(time.Second) ||
		(cpu > 0) != (window > 0) || !memoryOK || (d.mode != "off" && cpu == 0 && memory == 0) {
		return ResourceProtectionBudget{}, false
	}
	return ResourceProtectionBudget{Mode: d.mode, CPUPercent: cpu, WindowSeconds: window, MemoryBytes: memory}, true
}

func resourceProtectionMemoryBytes(gib string) (uint64, bool) {
	if len(gib) > 48 || strings.ContainsAny(gib, "/eExXoObB_") {
		return 0, false
	}
	value, ok := new(big.Rat).SetString(gib)
	if !ok || value.Sign() < 0 {
		return 0, false
	}
	value.Mul(value, big.NewRat(resourceProtectionGiB, 1))
	positive := value.Sign() > 0
	value.Add(value, big.NewRat(1, 2))
	bytes := new(big.Int).Quo(value.Num(), value.Denom())
	return bytes.Uint64(), bytes.IsUint64() && (bytes.Sign() > 0 || !positive)
}

type ResourceProtectionHostSettings struct {
	gw        any
	gen       uint64
	loaded    bool
	busy      bool
	failed    bool
	saved     bool
	SessionID string
	policy    ResourceProtectionPolicy
	Draft     ResourceProtectionDraft
	committed ResourceProtectionDraft
}

func (h *ResourceProtectionHostSettings) effectiveBudget() (ResourceProtectionBudget, bool) {
	if limits, ok := h.policy.Sessions[h.SessionID]; h.SessionID != "" && ok {
		return limits, true
	}
	return h.policy.Default, false
}

func (h *ResourceProtectionHostSettings) resetDraft() {
	limits, _ := h.effectiveBudget()
	h.committed = BudgetDraft(limits)
	h.Draft = h.committed
}

type ResourceProtectionState struct {
	Hosts        map[string]*ResourceProtectionHostSettings
	DispatchMain func(func())
}

func (s *Controller) renderResourceProtectionSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	host := s.EffectiveSettingsTarget()
	states := &s.ResourceProtection
	if !s.host.HasControlBackendFor(host) {
		kit.SettingsFootnote(c, p, tx.ResourceProtectionSettingsOffline())
		return
	}
	gw := s.host.GatewayKey()
	state := states.Hosts[host]
	gen := s.host.ServerGenFor(host)
	if state == nil || state.gen != gen || state.gw != gw {
		if states.Hosts == nil {
			states.Hosts = make(map[string]*ResourceProtectionHostSettings)
		}
		state = &ResourceProtectionHostSettings{gw: gw, gen: gen}
		states.Hosts[host] = state
		s.requestResourceProtectionSettings(host, state, nil)
	}
	kit.SettingsCard(c, card, func() {
		ui.Row(c).FillWidth().Padding(9, 0).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.ResourceProtectionSettingsSummary()).FontSize(kit.FontLabel).TextColor(p.Muted).Grow(1).MinWidth(0)
			kit.SettingsIconButton(c, "resource-protection-refresh", p, tx.ResourceProtectionSettingsRefresh(), kit.RefreshIcon).
				Disabled(state.busy).OnClick(func() { s.requestResourceProtectionSettings(host, state, nil) })
		})
		if !state.loaded {
			if state.failed {
				kit.SettingsFootnote(c, p, tx.ResourceProtectionSettingsFailed())
			} else {
				kit.SettingsFootnote(c, p, tx.ResourceProtectionSettingsLoading())
			}
			return
		}
		kit.SettingsRule(c, p)
		s.renderResourceProtectionBudget(c, p, host, state)
	})
}

func (s *Controller) renderResourceProtectionBudget(c *ui.Context, p kit.Palette, host string, state *ResourceProtectionHostSettings) {
	tx := s.host.Tx(c)
	limits, overridden := state.effectiveBudget()
	options := s.resourceProtectionScopeOptions(tx, host, state.policy)
	scopeDetail := tx.ResourceProtectionSettingsDefaultDetail()
	if state.SessionID != "" {
		scopeDetail = tx.ResourceProtectionSettingsInherited()
		if overridden {
			scopeDetail = tx.ResourceProtectionSettingsOverridden()
		}
	}
	kit.SettingsRow(c, p, tx.ResourceProtectionSettingsScope(), scopeDetail, func() {
		kit.SettingsSelect(c.Key("resource-protection-scope"), &state.SessionID, options).
			Label(tx.ResourceProtectionSettingsScope()).MaxWidth(260).Disabled(state.busy).OnChange(func() {
			state.resetDraft()
			state.failed, state.saved = false, false
		})
	})
	kit.SettingsRule(c, p)
	modes := []kit.SelectOption{
		{Value: "off", Label: tx.ResourceProtectionSettingsOff()},
		{Value: "observe", Label: tx.ResourceProtectionSettingsObserve()},
		{Value: "enforce", Label: tx.ResourceProtectionSettingsEnforce()},
	}
	kit.SettingsRow(c, p, tx.ResourceProtectionSettingsMode(), tx.ResourceProtectionSettingsModeDetail(), func() {
		kit.SettingsSelect(c.Key("resource-protection-mode"), &state.Draft.mode, modes).
			Label(tx.ResourceProtectionSettingsMode()).Disabled(state.busy)
	})
	if state.Draft.mode != "off" {
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.ResourceProtectionSettingsCPU(), tx.ResourceProtectionSettingsCPUDetail(), func() {
			kit.SettingsTextField(c, "resource-protection-cpu/"+state.SessionID, &state.Draft.cpu, tx.ResourceProtectionSettingsCPU(), "", 132).Disabled(state.busy)
		})
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.ResourceProtectionSettingsWindow(), "", func() {
			kit.SettingsTextField(c, "resource-protection-window/"+state.SessionID, &state.Draft.window, tx.ResourceProtectionSettingsWindow(), "", 132).Disabled(state.busy)
		})
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.ResourceProtectionSettingsMemory(), tx.ResourceProtectionSettingsMemoryDetail(), func() {
			kit.SettingsTextField(c, "resource-protection-memory/"+state.SessionID, &state.Draft.memory, tx.ResourceProtectionSettingsMemory(), "", 132).Disabled(state.busy)
		})
	}
	kit.SettingsRule(c, p)
	budget, valid := limits, true
	changed := state.Draft != state.committed
	if changed {
		budget, valid = state.Draft.budget()
	}
	status := ""
	switch {
	case state.busy:
		status = tx.ResourceProtectionSettingsLoading()
	case changed && !valid:
		status = tx.ResourceProtectionSettingsInvalid()
	case state.failed:
		status = tx.ResourceProtectionSettingsFailed()
	case state.saved && !changed:
		status = tx.ResourceProtectionSettingsSaved()
	}
	ui.Row(c).FillWidth().Padding(9, 0).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, status).FontSize(kit.FontLabel).TextColor(p.Muted).Grow(1).MinWidth(0)
		if overridden {
			kit.SettingsButton(c, "resource-protection-inherit", p, tx.ResourceProtectionSettingsRestore()).
				Disabled(state.busy).OnClick(func() {
				s.requestResourceProtectionSettings(host, state, &ResourceProtectionEdit{SessionID: state.SessionID, Inherit: true})
			})
		}
		canSave := valid && (budget != limits || (state.SessionID != "" && !overridden))
		kit.SettingsPrimaryButton(c, "resource-protection-save", p, tx.ResourceProtectionSettingsSave()).
			Disabled(state.busy || !canSave).OnClick(func() {
			s.requestResourceProtectionSettings(host, state, &ResourceProtectionEdit{SessionID: state.SessionID, Limits: &budget})
		})
	})
}

// resourceProtectionScopeOptions lists the chats that can have limits of their
// own. A Bot's chat is one; the chats that something opens for its work come and
// go.
func (s *Controller) resourceProtectionScopeOptions(tx locales.Messages, host string, policy ResourceProtectionPolicy) []kit.SelectOption {
	options := []kit.SelectOption{{Label: tx.ResourceProtectionSettingsDefault()}}
	seen := make(map[string]bool)
	addSessions := func(sessions []agentproto.Session, onlyOverrides bool) {
		for _, session := range sessions {
			owner, id := kit.SplitServerEntityID(session.ID)
			_, overridden := policy.Sessions[id]
			if owner != host || id == "" || seen[id] || (onlyOverrides && !overridden) ||
				(!overridden && (session.IsHelper() && !session.IsBotChat() || session.IsCreation())) {
				continue
			}
			title := strings.TrimSpace(session.Title)
			if title == "" {
				title = tx.AgentUntitledSession()
			} else {
				title = cleanAgentLabel(title)
			}
			seen[id] = true
			options = append(options, kit.SelectOption{Value: id, Label: title})
		}
	}
	active, archived := s.host.AllSessionsIndex()
	addSessions(active, false)
	addSessions(archived, true)
	for id := range policy.Sessions {
		if !seen[id] {
			options = append(options, kit.SelectOption{Value: id, Label: id})
		}
	}
	titleCounts := make(map[string]int)
	for _, option := range options {
		titleCounts[option.Label]++
	}
	for i := 1; i < len(options); i++ {
		if titleCounts[options[i].Label] > 1 {
			options[i].Label += " · " + options[i].Value
		}
	}
	sort.Slice(options[1:], func(i, j int) bool { return options[i+1].Label < options[j+1].Label })
	return options
}

func (s *Controller) requestResourceProtectionSettings(host string, state *ResourceProtectionHostSettings, edit *ResourceProtectionEdit) {
	if state.busy || !s.host.HasControlBackendFor(host) || state.gw != s.host.GatewayKey() || state.gen != s.host.ServerGenFor(host) {
		return
	}
	state.busy, state.failed, state.saved = true, false, false
	dispatch := s.ResourceProtection.DispatchMain
	if dispatch == nil {
		dispatch = s.host.RunServerMain
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var policy ResourceProtectionPolicy
		var err error
		if edit == nil {
			err = s.host.CallResourceProtection(ctx, host, "resource.protection.get", nil, &policy)
		} else {
			err = s.host.CallResourceProtection(ctx, host, "resource.protection.set", edit, &policy)
		}
		dispatch(func() {
			if s.ResourceProtection.Hosts[host] != state {
				return
			}
			state.busy = false
			state.failed = err != nil
			if err == nil {
				state.loaded = true
				state.saved = edit != nil
				state.policy = policy
				state.resetDraft()
			}
			if s.Nav.Subpage == ResourceProtectionPage && host == s.EffectiveSettingsTarget() {
				s.host.InvalidateAllWindows()
			}
		})
	}()
}

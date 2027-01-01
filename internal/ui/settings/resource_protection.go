package settings

import (
	"context"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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

// wanted is what the draft asks for. ok is false while it says nothing that can
// be kept.
func (h *ResourceProtectionHostSettings) wanted() (budget ResourceProtectionBudget, changed, ok bool) {
	if h.Draft == h.committed {
		limits, _ := h.effectiveBudget()
		return limits, false, true
	}
	budget, ok = h.Draft.budget()
	return budget, true, ok
}

type ResourceProtectionState struct {
	Hosts        map[string]*ResourceProtectionHostSettings
	DispatchMain func(func())
}

// loadProtection asks a computer for its limits, and again once it was connected
// to anew.
func (s *Controller) loadProtection(host string) {
	states := &s.ResourceProtection
	gw, gen := s.host.GatewayKey(), s.host.ServerGenFor(host)
	if state := states.Hosts[host]; state != nil && state.gen == gen && state.gw == gw {
		return
	}
	if states.Hosts == nil {
		states.Hosts = make(map[string]*ResourceProtectionHostSettings)
	}
	state := &ResourceProtectionHostSettings{gw: gw, gen: gen}
	states.Hosts[host] = state
	s.requestResourceProtectionSettings(host, state, nil)
}

func (s *page) resourceProtectionSettings(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	online := live.Of(func() bool { return s.host.HasControlBackendFor(s.target) })
	ui.Show(online, func() {
		live.Sync(func() {
			if online() {
				s.loadProtection(s.target)
			}
		})
		live.View(func() {
			state := live.Which(func() *ResourceProtectionHostSettings { return s.ResourceProtection.Hosts[s.target] })
			if state == nil {
				return
			}
			kit.SettingsCard(card, func() {
				ui.Row().Style(style.Width(style.Fill), style.Padding(9, 0), style.Gap(8)).Children(func() {
					ui.Text(tx.ResourceProtectionSettingsSummary()).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.Grow(1), style.MinWidth(0))
					kit.SettingsIconButton("resource-protection-refresh", p, tx.ResourceProtectionSettingsRefresh(), kit.RefreshIcon).
						Disabled(live.Of(func() bool { return state.busy })).OnClick(func() { s.requestResourceProtectionSettings(s.target, state, nil) })
				})
				live.Show(func() bool { return state.loaded }, func() {
					kit.SettingsRule(p)
					s.resourceBudget(p, state)
				}, func() {
					kit.SettingsFootnote(p, live.Of(func() string {
						if state.failed {
							return tx.ResourceProtectionSettingsFailed()
						}
						return tx.ResourceProtectionSettingsLoading()
					}))
				})
			})
		})
	}, func() { kit.SettingsFootnote(p, tx.ResourceProtectionSettingsOffline()) })
}

func (s *page) resourceBudget(p kit.Palette, state *ResourceProtectionHostSettings) {
	tx := s.host.Tx()
	busy := live.Of(func() bool { return state.busy })
	limits, overridden := live.Two(state.effectiveBudget)
	whole := live.Of(func() bool { return state.SessionID == "" })
	kit.SettingsRow(p, tx.ResourceProtectionSettingsScope(), func() string {
		switch {
		case whole():
			return tx.ResourceProtectionSettingsDefaultDetail()
		case overridden():
			return tx.ResourceProtectionSettingsOverridden()
		}
		return tx.ResourceProtectionSettingsInherited()
	}, func() {
		pick("resource-protection-scope", tx.ResourceProtectionSettingsScope(), func() string { return state.SessionID }, live.Memo(func() []kit.SelectOption {
			return s.resourceProtectionScopeOptions(tx, s.target, state.policy)
		}), func(id string) {
			state.SessionID = id
			state.resetDraft()
			state.failed, state.saved = false, false
		}).Style(style.MaxWidth(260)).Disabled(busy)
	})
	kit.SettingsRule(p)
	kit.SettingsRow(p, tx.ResourceProtectionSettingsMode(), tx.ResourceProtectionSettingsModeDetail(), func() {
		kit.SettingsSelect(live.Field(func() *string { return &state.Draft.mode }), func() []kit.SelectOption {
			return []kit.SelectOption{
				{Value: "off", Label: tx.ResourceProtectionSettingsOff()},
				{Value: "observe", Label: tx.ResourceProtectionSettingsObserve()},
				{Value: "enforce", Label: tx.ResourceProtectionSettingsEnforce()},
			}
		}).Key("resource-protection-mode").Label(tx.ResourceProtectionSettingsMode()).Disabled(busy)
	})
	live.Show(func() bool { return state.Draft.mode != "off" }, func() {
		limit := func(key, title, detail string, value *string) {
			kit.SettingsRule(p)
			kit.SettingsRow(p, title, detail, func() {
				kit.SettingsTextField("resource-protection-"+key, live.Field(func() *string { return value }), title, "", 132).Disabled(busy)
			})
		}
		limit("cpu", tx.ResourceProtectionSettingsCPU(), tx.ResourceProtectionSettingsCPUDetail(), &state.Draft.cpu)
		limit("window", tx.ResourceProtectionSettingsWindow(), "", &state.Draft.window)
		limit("memory", tx.ResourceProtectionSettingsMemory(), tx.ResourceProtectionSettingsMemoryDetail(), &state.Draft.memory)
	})
	kit.SettingsRule(p)
	budget, changed, valid := live.Three(state.wanted)
	ui.Row().Style(style.Width(style.Fill), style.Padding(9, 0), style.Gap(8)).Children(func() {
		ui.Text(live.Of(func() string {
			switch {
			case state.busy:
				return tx.ResourceProtectionSettingsLoading()
			case !valid():
				return tx.ResourceProtectionSettingsInvalid()
			case state.failed:
				return tx.ResourceProtectionSettingsFailed()
			case state.saved && !changed():
				return tx.ResourceProtectionSettingsSaved()
			}
			return ""
		})).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.Grow(1), style.MinWidth(0))
		ui.Show(overridden, func() {
			kit.SettingsButton("resource-protection-inherit", p, tx.ResourceProtectionSettingsRestore()).Disabled(busy).OnClick(func() {
				s.requestResourceProtectionSettings(s.target, state, &ResourceProtectionEdit{SessionID: state.SessionID, Inherit: true})
			})
		})
		kit.SettingsPrimaryButton("resource-protection-save", p, tx.ResourceProtectionSettingsSave()).Disabled(func() bool {
			return busy() || !valid() || budget() == limits() && (whole() || overridden())
		}).OnClick(func() {
			limits, _, _ := state.wanted()
			s.requestResourceProtectionSettings(s.target, state, &ResourceProtectionEdit{SessionID: state.SessionID, Limits: &limits})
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
			s.host.InvalidateAllWindows()
		})
	}()
}

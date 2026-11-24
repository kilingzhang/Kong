package main

import (
	"context"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/locales"
)

const (
	resourceProtectionSettingsPage = "resource_protection"
	resourceProtectionGiB          = 1 << 30
)

type resourceProtectionBudget struct {
	Mode          string  `json:"mode"`
	CPUPercent    float64 `json:"cpu_percent,omitempty"`
	WindowSeconds int64   `json:"cpu_window_seconds,omitempty"`
	MemoryBytes   uint64  `json:"memory_bytes,omitempty"`
}

type resourceProtectionPolicy struct {
	Default  resourceProtectionBudget            `json:"default"`
	Sessions map[string]resourceProtectionBudget `json:"sessions"`
}

type resourceProtectionEdit struct {
	SessionID string                    `json:"session_id,omitempty"`
	Limits    *resourceProtectionBudget `json:"limits,omitempty"`
	Inherit   bool                      `json:"inherit,omitempty"`
}

type resourceProtectionDraft struct {
	mode, cpu, window, memory string
}

func budgetDraft(b resourceProtectionBudget) resourceProtectionDraft {
	memory := new(big.Rat).SetFrac(new(big.Int).SetUint64(b.MemoryBytes), big.NewInt(resourceProtectionGiB))
	// Keep the shortest decimal that round-trips to the same byte budget.
	// Ten places are enough because 10⁻¹⁰ GiB is less than one byte.
	var gib string
	for precision := 0; precision <= 10; precision++ {
		gib = memory.FloatString(precision)
		if bytes, ok := resourceProtectionMemoryBytes(gib); ok && bytes == b.MemoryBytes {
			break
		}
	}
	return resourceProtectionDraft{
		mode:   b.Mode,
		cpu:    strconv.FormatFloat(b.CPUPercent, 'g', -1, 64),
		window: strconv.FormatInt(b.WindowSeconds, 10),
		memory: gib,
	}
}

func (d resourceProtectionDraft) budget() (resourceProtectionBudget, bool) {
	cpu, cpuErr := strconv.ParseFloat(strings.TrimSpace(d.cpu), 64)
	window, windowErr := strconv.ParseInt(strings.TrimSpace(d.window), 10, 64)
	memory, memoryOK := resourceProtectionMemoryBytes(strings.TrimSpace(d.memory))
	if cpuErr != nil || cpu < 0 || math.IsNaN(cpu) || math.IsInf(cpu, 0) ||
		windowErr != nil || window < 0 || window > int64(math.MaxInt64)/int64(time.Second) ||
		(cpu > 0) != (window > 0) || !memoryOK || (d.mode != "off" && cpu == 0 && memory == 0) {
		return resourceProtectionBudget{}, false
	}
	return resourceProtectionBudget{Mode: d.mode, CPUPercent: cpu, WindowSeconds: window, MemoryBytes: memory}, true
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

type resourceProtectionHostSettings struct {
	client    *kongd.Client
	gen       uint64
	loaded    bool
	busy      bool
	failed    bool
	saved     bool
	sessionID string
	policy    resourceProtectionPolicy
	draft     resourceProtectionDraft
	committed resourceProtectionDraft
}

func (s *resourceProtectionHostSettings) effectiveBudget() (resourceProtectionBudget, bool) {
	if limits, ok := s.policy.Sessions[s.sessionID]; s.sessionID != "" && ok {
		return limits, true
	}
	return s.policy.Default, false
}

func (s *resourceProtectionHostSettings) resetDraft() {
	limits, _ := s.effectiveBudget()
	s.committed = budgetDraft(limits)
	s.draft = s.committed
}

type resourceProtectionSettingsState struct {
	hosts        map[string]*resourceProtectionHostSettings
	dispatchMain func(func())
}

func (a *app) renderResourceProtectionSettingsEntry(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	title := tx.ResourceProtectionSettingsTitle()
	settingsCard(c, card, func() {
		settingsDisclosureCustomRow(c, "resource-protection-settings", p, title, func() {
			a.settings.navigateSubpage(resourceProtectionSettingsPage)
		}, func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(13).TextColor(p.Text)
				ui.Text(c, tx.ResourceProtectionSettingsSummary()).FontSize(11.5).TextColor(p.Muted)
			})
		})
	})
	settingsCardGap(c)
}

func (a *app) renderResourceProtectionSettings(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	host := a.effectiveSettingsTarget()
	client := a.serverClientFor(host)
	states := &a.settings.resourceProtection
	if client == nil {
		settingsFootnote(c, p, tx.ResourceProtectionSettingsOffline())
		return
	}
	state := states.hosts[host]
	gen := a.serverGenFor(host)
	if state == nil || state.gen != gen || state.client != client {
		if states.hosts == nil {
			states.hosts = make(map[string]*resourceProtectionHostSettings)
		}
		state = &resourceProtectionHostSettings{client: client, gen: gen}
		states.hosts[host] = state
		a.requestResourceProtectionSettings(host, state, nil)
	}
	settingsCard(c, card, func() {
		ui.Row(c).FillWidth().Padding(9, 0).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.ResourceProtectionSettingsSummary()).FontSize(11.5).TextColor(p.Muted).Grow(1).MinWidth(0)
			settingsIconButton(c, "resource-protection-refresh", p, tx.ResourceProtectionSettingsRefresh(), refreshIcon).
				Disabled(state.busy).OnClick(func() { a.requestResourceProtectionSettings(host, state, nil) })
		})
		if !state.loaded {
			if state.failed {
				settingsFootnote(c, p, tx.ResourceProtectionSettingsFailed())
			} else {
				settingsFootnote(c, p, tx.ResourceProtectionSettingsLoading())
			}
			return
		}
		settingsRule(c, p)
		a.renderResourceProtectionBudget(c, p, host, state)
	})
}

func (a *app) renderResourceProtectionBudget(c *ui.Context, p uiPalette, host string, state *resourceProtectionHostSettings) {
	tx := a.tx(c)
	limits, overridden := state.effectiveBudget()
	options := a.resourceProtectionScopeOptions(tx, host, state.policy)
	scopeDetail := tx.ResourceProtectionSettingsDefaultDetail()
	if state.sessionID != "" {
		scopeDetail = tx.ResourceProtectionSettingsInherited()
		if overridden {
			scopeDetail = tx.ResourceProtectionSettingsOverridden()
		}
	}
	settingsRow(c, p, tx.ResourceProtectionSettingsScope(), scopeDetail, func() {
		settingsSelect(c.Key("resource-protection-scope"), &state.sessionID, options).
			Label(tx.ResourceProtectionSettingsScope()).MaxWidth(260).Disabled(state.busy).OnChange(func() {
			state.resetDraft()
			state.failed, state.saved = false, false
		})
	})
	settingsRule(c, p)
	modes := []selectOption{
		{Value: "off", Label: tx.ResourceProtectionSettingsOff()},
		{Value: "observe", Label: tx.ResourceProtectionSettingsObserve()},
		{Value: "enforce", Label: tx.ResourceProtectionSettingsEnforce()},
	}
	settingsRow(c, p, tx.ResourceProtectionSettingsMode(), tx.ResourceProtectionSettingsModeDetail(), func() {
		settingsSelect(c.Key("resource-protection-mode"), &state.draft.mode, modes).
			Label(tx.ResourceProtectionSettingsMode()).Disabled(state.busy)
	})
	if state.draft.mode != "off" {
		settingsRule(c, p)
		settingsRow(c, p, tx.ResourceProtectionSettingsCPU(), tx.ResourceProtectionSettingsCPUDetail(), func() {
			settingsTextField(c, "resource-protection-cpu/"+state.sessionID, &state.draft.cpu, tx.ResourceProtectionSettingsCPU(), "", 132).Disabled(state.busy)
		})
		settingsRule(c, p)
		settingsRow(c, p, tx.ResourceProtectionSettingsWindow(), "", func() {
			settingsTextField(c, "resource-protection-window/"+state.sessionID, &state.draft.window, tx.ResourceProtectionSettingsWindow(), "", 132).Disabled(state.busy)
		})
		settingsRule(c, p)
		settingsRow(c, p, tx.ResourceProtectionSettingsMemory(), tx.ResourceProtectionSettingsMemoryDetail(), func() {
			settingsTextField(c, "resource-protection-memory/"+state.sessionID, &state.draft.memory, tx.ResourceProtectionSettingsMemory(), "", 132).Disabled(state.busy)
		})
	}
	settingsRule(c, p)
	budget, valid := limits, true
	changed := state.draft != state.committed
	if changed {
		budget, valid = state.draft.budget()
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
		ui.Text(c, status).FontSize(11.5).TextColor(p.Muted).Grow(1).MinWidth(0)
		if overridden {
			settingsButton(c, "resource-protection-inherit", p, tx.ResourceProtectionSettingsRestore()).
				Disabled(state.busy).OnClick(func() {
				a.requestResourceProtectionSettings(host, state, &resourceProtectionEdit{SessionID: state.sessionID, Inherit: true})
			})
		}
		// An inherited budget can be saved explicitly so later host-default edits do not alter it.
		canSave := valid && (budget != limits || (state.sessionID != "" && !overridden))
		settingsPrimaryButton(c, "resource-protection-save", p, tx.ResourceProtectionSettingsSave()).
			Disabled(state.busy || !canSave).OnClick(func() {
			a.requestResourceProtectionSettings(host, state, &resourceProtectionEdit{SessionID: state.sessionID, Limits: &budget})
		})
	})
}

func (a *app) resourceProtectionScopeOptions(tx locales.Messages, host string, policy resourceProtectionPolicy) []selectOption {
	options := []selectOption{{Label: tx.ResourceProtectionSettingsDefault()}}
	seen := make(map[string]bool)
	addSessions := func(sessions []agentsvc.Session, onlyOverrides bool) {
		for _, session := range sessions {
			owner, id := splitServerEntityID(session.ID)
			_, overridden := policy.Sessions[id]
			if owner != host || id == "" || seen[id] || (onlyOverrides && !overridden) ||
				(!overridden && (session.IsHiddenChild() || session.IsCreation())) {
				continue
			}
			title := strings.TrimSpace(session.Title)
			if title == "" {
				title = tx.AgentUntitledSession()
			}
			seen[id] = true
			options = append(options, selectOption{Value: id, Label: title})
		}
	}
	addSessions(a.agent.index.Sessions, false)
	addSessions(a.agent.index.ArchivedSessions, true)
	for id := range policy.Sessions {
		if !seen[id] {
			options = append(options, selectOption{Value: id, Label: id})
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

func (a *app) requestResourceProtectionSettings(host string, state *resourceProtectionHostSettings, edit *resourceProtectionEdit) {
	if state.busy || state.client != a.serverClientFor(host) || state.gen != a.serverGenFor(host) {
		return
	}
	state.busy, state.failed, state.saved = true, false, false
	dispatch := a.settings.resourceProtection.dispatchMain
	if dispatch == nil {
		dispatch = a.runServerMain
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var policy resourceProtectionPolicy
		var err error
		if edit == nil {
			_, err = state.client.Call(ctx, "resource.protection.get", nil, &policy)
		} else {
			_, err = state.client.Call(ctx, "resource.protection.set", edit, &policy)
		}
		dispatch(func() {
			if a.settings.resourceProtection.hosts[host] != state {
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
			if a.settings.subpage == resourceProtectionSettingsPage && host == a.effectiveSettingsTarget() {
				if w := a.settingsWin; w != nil && !w.IsDestroyed() && w.IsVisible() {
					w.Invalidate()
				}
				if w := a.win; a.settings.inWindowOpen && w != nil && !w.IsDestroyed() && w.IsVisible() {
					w.Invalidate()
				}
			}
		})
	}()
}

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/egoist/mygo/ui"
	"math"
	"os"
	"path/filepath"
	"strings"
)

type integrationPreferences struct {
	Enabled                   bool    `json:"enabled"`
	LetAgentsNameSessions     bool    `json:"letAgentsNameSessions"`
	AutoUpdateEngines         bool    `json:"autoUpdateEngines"`
	RuntimeUpdatePolicy       string  `json:"runtimeUpdatePolicy,omitempty"`
	RuntimeCheckIntervalHours float64 `json:"runtimeCheckIntervalHours,omitempty"`
	AgentMode                 string  `json:"codexMode,omitempty"`
	CodexBinaryPath           string  `json:"codexBinaryPath,omitempty"`
	AgentChannel              string  `json:"codexChannel,omitempty"`
	AntigravityMode           string  `json:"antigravityMode,omitempty"`
	AntigravityBinaryPath     string  `json:"antigravityBinaryPath,omitempty"`
	AntigravityChannel        string  `json:"antigravityChannel,omitempty"`
	ClaudeBinaryPath          string  `json:"claudeBinaryPath,omitempty"`
	OpenCodeBinaryPath        string  `json:"openCodeBinaryPath,omitempty"`
	GrokBinaryPath            string  `json:"grokBinaryPath,omitempty"`
	PiBinaryPath              string  `json:"piBinaryPath,omitempty"`
}

func defaultIntegrationPreferences() integrationPreferences {
	return integrationPreferences{
		Enabled:                   false,
		LetAgentsNameSessions:     false,
		AutoUpdateEngines:         false,
		RuntimeUpdatePolicy:       "check",
		RuntimeCheckIntervalHours: 1,
		AgentMode:                 "auto",
		AgentChannel:              "stable",
		AntigravityMode:           "auto",
		AntigravityChannel:        "stable",
	}
}

func (p *integrationPreferences) normalize() {
	switch strings.ToLower(strings.TrimSpace(p.RuntimeUpdatePolicy)) {
	case "auto":
		p.RuntimeUpdatePolicy = "auto"
		p.AutoUpdateEngines = true
	case "manual", "off":
		p.RuntimeUpdatePolicy = "manual"
		p.AutoUpdateEngines = false
	case "check", "notify":
		p.RuntimeUpdatePolicy = "check"
		p.AutoUpdateEngines = false
	default:
		if p.AutoUpdateEngines {
			p.RuntimeUpdatePolicy = "auto"
		} else {
			p.RuntimeUpdatePolicy = "check"
		}
	}
	if p.RuntimeCheckIntervalHours <= 0 {
		p.RuntimeCheckIntervalHours = 1
	}
	p.RuntimeCheckIntervalHours = max(1, min(24, math.Round(p.RuntimeCheckIntervalHours)))

	switch strings.ToLower(strings.TrimSpace(p.AgentMode)) {
	case "managed":
		p.AgentMode = "managed"
	case "custom":
		p.AgentMode = "custom"
	default:
		p.AgentMode = "auto"
	}
	switch strings.ToLower(strings.TrimSpace(p.AgentChannel)) {
	case "beta", "prerelease", "pre-release":
		p.AgentChannel = "beta"
	default:
		p.AgentChannel = "stable"
	}
	p.CodexBinaryPath = strings.TrimSpace(p.CodexBinaryPath)

	switch strings.ToLower(strings.TrimSpace(p.AntigravityMode)) {
	case "managed":
		p.AntigravityMode = "managed"
	case "custom":
		p.AntigravityMode = "custom"
	default:
		p.AntigravityMode = "auto"
	}
	switch strings.ToLower(strings.TrimSpace(p.AntigravityChannel)) {
	case "beta", "prerelease", "pre-release":
		p.AntigravityChannel = "beta"
	default:
		p.AntigravityChannel = "stable"
	}
	p.AntigravityBinaryPath = strings.TrimSpace(p.AntigravityBinaryPath)
	p.ClaudeBinaryPath = strings.TrimSpace(p.ClaudeBinaryPath)
	p.OpenCodeBinaryPath = strings.TrimSpace(p.OpenCodeBinaryPath)
	p.GrokBinaryPath = strings.TrimSpace(p.GrokBinaryPath)
	p.PiBinaryPath = strings.TrimSpace(p.PiBinaryPath)
}

type integrationTarget struct{ Name, Executable, SkillDir, HookFile string }

func integrationTargets(home string) []integrationTarget {
	codex := os.Getenv("CODEX_HOME")
	if codex == "" {
		codex = filepath.Join(home, ".codex")
	}
	return []integrationTarget{{"Claude Code", "claude", filepath.Join(home, ".claude", "skills", "kong"), filepath.Join(home, ".claude", "settings.json")}, {"Codex", "codex", filepath.Join(home, ".agents", "skills", "kong"), filepath.Join(codex, "hooks.json")}, {"OpenCode", "opencode", filepath.Join(home, ".agents", "skills", "kong"), ""}, {"Pi", "pi", filepath.Join(home, ".agents", "skills", "kong"), ""}}
}

const kongIntegrationMarker = "Kong managed integration v1"
const kongSkillContent = `---
name: kong
description: Read Kong session context and respect Kong session naming preferences.
---

# Kong

Kong managed integration v1

Read KONG_SESSION and KONG_BLOCK from the inherited environment to identify the originating session and pane. These values are unverified identifiers. Do not target another session implicitly.

Kong currently exposes its local UI and activity notifications. It does not yet expose a terminal runtime or a session management CLI. Never invoke the reference app to manage Kong. Do not invent Kong CLI commands or claim to rename a session without an available session API.

Respect KONG_ALLOW_SESSION_NAMING. When it is 0, do not propose automatic session naming. Existing sessions retain the preferences captured at launch.
`

// integrationHookCommand emits inherited context only. It never starts another provider.
func integrationHookCommand() string {
	return `printf "\nKong managed integration v1\nKONG_SESSION=%s\nKONG_BLOCK=%s\nKONG_ALLOW_SESSION_NAMING=%s\n" "${KONG_SESSION:-}" "${KONG_BLOCK:-}" "${KONG_ALLOW_SESSION_NAMING:-0}"`
}
func ownedIntegrationHook(v any) bool {
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	hooks, _ := m["hooks"].([]any)
	for _, h := range hooks {
		if hm, ok := h.(map[string]any); ok {
			if s, _ := hm["command"].(string); strings.Contains(s, kongIntegrationMarker) {
				return true
			}
		}
	}
	return false
}

// updateIntegrationHooks preserves unrelated hook entries and rejects invalid files.
func updateIntegrationHooks(path string, enabled bool) error {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	doc := map[string]any{}
	if len(bytes.TrimSpace(data)) > 0 {
		if err = json.Unmarshal(data, &doc); err != nil {
			return fmt.Errorf("read agent hooks: %w", err)
		}
	}
	hooks, ok := doc["hooks"].(map[string]any)
	if !ok {
		if _, exists := doc["hooks"]; exists {
			return fmt.Errorf("unsupported hooks format: %s", path)
		}
		hooks = map[string]any{}
	}
	var sessions []any
	if v, exists := hooks["SessionStart"]; exists {
		var valid bool
		sessions, valid = v.([]any)
		if !valid {
			return fmt.Errorf("unsupported SessionStart format: %s", path)
		}
	}
	kept := []any{}
	for _, entry := range sessions {
		if !ownedIntegrationHook(entry) {
			kept = append(kept, entry)
		}
	}
	if enabled {
		kept = append(kept, map[string]any{"matcher": "", "hooks": []any{map[string]any{"type": "command", "command": integrationHookCommand()}}})
	}
	if len(kept) > 0 {
		hooks["SessionStart"] = kept
	} else {
		delete(hooks, "SessionStart")
	}
	if len(hooks) > 0 {
		doc["hooks"] = hooks
	} else {
		delete(doc, "hooks")
	}
	if !enabled && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return writeIntegrationFile(path, append(out, 10))
}
func writeIntegrationFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".kong-integration-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err = tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
func configureAgentIntegration(t integrationTarget, enabled bool) error {
	path := filepath.Join(t.SkillDir, "SKILL.md")
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil && !bytes.Contains(data, []byte(kongIntegrationMarker)) {
		return fmt.Errorf("existing skill is not managed by Kong: %s", path)
	}
	if enabled {
		if err = writeIntegrationFile(path, []byte(kongSkillContent)); err != nil {
			return err
		}
	} else if err == nil {
		if err = os.Remove(path); err != nil {
			return err
		}
		_ = os.Remove(t.SkillDir)
	}
	if t.HookFile != "" {
		return updateIntegrationHooks(t.HookFile, enabled)
	}
	return nil
}

// syncAgentIntegrations restores the original files if any selected agent cannot be configured.
func syncAgentIntegrations(home string, enabled bool, available func(string) bool) error {
	type snapshot struct {
		path   string
		data   []byte
		exists bool
	}
	var targets []integrationTarget
	var originals []snapshot
	seen := map[string]bool{}
	for _, target := range integrationTargets(home) {
		if enabled && !available(target.Executable) {
			continue
		}
		if seen[target.SkillDir] {
			continue
		}
		seen[target.SkillDir] = true
		targets = append(targets, target)
		paths := []string{filepath.Join(target.SkillDir, "SKILL.md")}
		if target.HookFile != "" {
			paths = append(paths, target.HookFile)
		}
		for _, path := range paths {
			data, err := os.ReadFile(path)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			originals = append(originals, snapshot{path, data, err == nil})
		}
	}
	if enabled && len(targets) == 0 {
		return errors.New("No supported coding agent was found on this machine.")
	}
	for _, target := range targets {
		if err := configureAgentIntegration(target, enabled); err != nil {
			all := []error{err}
			for _, original := range originals {
				var rollback error
				if original.exists {
					rollback = writeIntegrationFile(original.path, original.data)
				} else {
					rollback = os.Remove(original.path)
					if errors.Is(rollback, os.ErrNotExist) {
						rollback = nil
					}
				}
				if rollback != nil {
					all = append(all, fmt.Errorf("restore %s: %w", original.path, rollback))
				}
			}
			return errors.Join(all...)
		}
	}
	return nil
}
func (a *app) integrationSettings(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	unavailable := false
	a.codexBinarySettingsSection(c, p, card)
	a.executionProfilesSettingsSection(c, p, card)
	settingsHeading(c, p, tx.IntegrationsHeading(), false)
	settingsCard(c, card, func() {
		settingsRow(c, p, tx.IntegrationsEnableTitle(), tx.IntegrationsEnableDesc(), func() {
			settingsSwitch(c.Key("integrations-enable"), &unavailable).Label(tx.IntegrationsEnableTitle()).Disabled(true)
		})
	})
	settingsFootnote(c, p, tx.IntegrationsEnableFooter())
	settingsHeading(c, p, tx.IntegrationsBehaviorHeading())
	settingsCard(c, card, func() {
		settingsRow(c, p, tx.IntegrationsNameSessionsTitle(), tx.IntegrationsNameSessionsDesc(), func() {
			settingsSwitch(c.Key("integrations-name-sessions"), &unavailable).Label(tx.IntegrationsNameSessionsTitle()).Disabled(true)
		})
	})
	settingsFootnote(c, p, tx.IntegrationsNameSessionsFooter())
}

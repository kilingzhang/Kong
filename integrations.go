package main

import (
	"github.com/egoist/mygo/ui"
	"math"
	"strings"
)

type integrationPreferences struct {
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

func (a *app) integrationSettings(c *ui.Context, p uiPalette, card ui.Color) {
	a.codexBinarySettingsSection(c, p, card)
	a.executionProfilesSettingsSection(c, p, card)
	a.integrationConversationSettingsSection(c, p, card)
	a.historyImportSection(c, p, card)
}

func (a *app) integrationConversationSettingsSection(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	f := &a.prefs.Interface
	settingsHeading(c, p, tx.InterfaceConversationHeading())
	settingsCard(c, card, func() {
		a.switchSetting(c, p, "integrations-hide-model-service-tier-warnings",
			tx.InterfaceHideModelServiceTierWarnings(), tx.InterfaceHideModelServiceTierWarningsDesc(),
			&f.HideModelServiceTierWarnings)
		settingsRule(c, p)
		a.switchSetting(c, p, "integrations-auto-continue-restarted-sessions",
			tx.InterfaceAutoContinueRestartedSessions(), tx.InterfaceAutoContinueRestartedSessionsDesc(),
			&f.AutoContinueRestartedSessions)
	})
}

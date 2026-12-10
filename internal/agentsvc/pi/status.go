//go:build !ios && !android

package pi

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

var _ agentsvc.StatusProvider = (*Driver)(nil)

func (d *Driver) Status(ctx context.Context, opts agentproto.ProviderStatusOptions) (agentproto.ProviderStatusSnapshot, error) {
	if opts.Force || opts.RefreshModels {
		return d.RefreshStatus(ctx, opts)
	}
	return d.piStatusSnapshot(ctx, false), nil
}

func (d *Driver) RefreshStatus(ctx context.Context, opts agentproto.ProviderStatusOptions) (agentproto.ProviderStatusSnapshot, error) {
	return d.piStatusSnapshot(ctx, opts.Force || opts.RefreshModels), nil
}

func (d *Driver) Configure(_ context.Context, _ json.RawMessage) (agentproto.ProviderStatusSnapshot, error) {
	return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
}

func (d *Driver) piStatusSnapshot(ctx context.Context, refreshModels bool) agentproto.ProviderStatusSnapshot {
	st := readPiStatus()
	binAuth := d.applyPiBinaryStatus(ctx, &st)

	if len(st.AuthProviders) > 0 || piModelProviderHasAPIKey(st.ModelProviders) {
		st.AuthStatus = agentproto.ExternalCLIAuthAuthenticated
	} else {
		st.AuthStatus = binAuth
	}
	if st.AuthStatus == "" && st.Installed {
		st.AuthStatus = agentproto.ExternalCLIAuthUnauthenticated
	}
	if refreshModels && len(st.Models) == 0 {
		if models, err := d.ListModels(ctx, "pi:default"); err == nil && len(models) > 0 {
			st.Models = models
		} else if err != nil && !errors.Is(err, agentsvc.ErrUnsupportedCapability) {
			st.Warnings = append(st.Warnings, err.Error())
		}
	}
	return agentproto.BuildPiProviderStatusSnapshot(st)
}

func (d *Driver) applyPiBinaryStatus(ctx context.Context, st *agentproto.PiStatus) string {
	if ctx == nil {
		ctx = context.Background()
	}
	binAuth := ""
	if d != nil && d.svc != nil {
		bin, err := d.svc.ExternalCLIBinaryStatus(ctx, agentproto.EnginePi)
		if err != nil {
			st.Error = err.Error()
		} else {
			st.Installed = bin.Installed
			st.Version = strings.TrimSpace(bin.InstalledVersion)
			st.BinaryPath = strings.TrimSpace(firstNonEmpty(bin.ExecutablePath, bin.RealExecutablePath))
			st.Error = strings.TrimSpace(bin.ErrorDetail)
			binAuth = strings.TrimSpace(bin.AuthStatus)
		}
	}
	if st.Installed {
		return binAuth
	}
	if d != nil {
		if path := strings.TrimSpace(d.exePath); path != "" {
			if info, err := os.Stat(path); err == nil && !info.IsDir() {
				st.Installed = true
				st.BinaryPath = path
			}
		}
	}
	return binAuth
}

func readPiStatus() agentproto.PiStatus {
	dir := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR"))
	if dir == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			dir = filepath.Join(home, ".pi", "agent")
		}
	}
	dir = filepath.Clean(dir)
	st := agentproto.PiStatus{ConfigDir: dir}
	if dir == "" || dir == "." {
		st.Warnings = append(st.Warnings, "Pi config directory is unavailable")
		return st
	}
	st.AuthPath = filepath.Join(dir, "auth.json")
	st.SettingsPath = filepath.Join(dir, "settings.json")
	st.ModelsPath = filepath.Join(dir, "models.json")
	readPiAuth(st.AuthPath, &st)
	readPiSettings(st.SettingsPath, &st)
	readPiModels(st.ModelsPath, &st)
	return st
}

func readPiAuth(path string, st *agentproto.PiStatus) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			st.Warnings = append(st.Warnings, "auth.json: "+err.Error())
		}
		return
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		st.Warnings = append(st.Warnings, "auth.json: "+err.Error())
		return
	}
	names := make([]string, 0, len(entries))
	for name := range entries {
		name = strings.TrimSpace(name)
		if name != "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		entry := entries[name]
		typ := ""
		var obj map[string]any
		if json.Unmarshal(entry, &obj) == nil {
			for _, key := range []string{"type", "authType", "method"} {
				if v, ok := obj[key].(string); ok && strings.TrimSpace(v) != "" {
					typ = strings.TrimSpace(v)
					break
				}
			}
			if typ == "" {
				if _, ok := obj["api_key"]; ok {
					typ = "api_key"
				} else if _, ok := obj["key"]; ok {
					typ = "api_key"
				}
			}
		} else {
			var s string
			if json.Unmarshal(entry, &s) == nil && strings.TrimSpace(s) != "" {
				typ = "api_key"
			}
		}
		st.AuthProviders = append(st.AuthProviders, agentproto.PiAuthProvider{Provider: name, Type: safePiAuthType(typ)})
	}
}

func readPiSettings(path string, st *agentproto.PiStatus) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			st.Warnings = append(st.Warnings, "settings.json: "+err.Error())
		}
		return
	}
	var settings struct {
		DefaultProvider      string `json:"defaultProvider"`
		DefaultModel         string `json:"defaultModel"`
		DefaultThinkingLevel string `json:"defaultThinkingLevel"`
	}
	if err := json.Unmarshal(raw, &settings); err != nil {
		st.Warnings = append(st.Warnings, "settings.json: "+err.Error())
		return
	}
	st.DefaultProvider = strings.TrimSpace(settings.DefaultProvider)
	st.DefaultModel = strings.TrimSpace(settings.DefaultModel)
	st.DefaultThinking = strings.TrimSpace(settings.DefaultThinkingLevel)
}

func readPiModels(path string, st *agentproto.PiStatus) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			st.Warnings = append(st.Warnings, "models.json: "+err.Error())
		}
		return
	}
	var doc struct {
		Providers map[string]struct {
			Name       string          `json:"name"`
			API        string          `json:"api"`
			BaseURL    string          `json:"baseUrl"`
			BaseURLAlt string          `json:"baseURL"`
			APIKey     json.RawMessage `json:"apiKey"`
			Models     []piModelEntry  `json:"models"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		st.Warnings = append(st.Warnings, "models.json: "+err.Error())
		return
	}
	names := make([]string, 0, len(doc.Providers))
	for name := range doc.Providers {
		names = append(names, name)
	}
	sort.Strings(names)
	seen := make(map[string]bool)
	for _, name := range names {
		provider := doc.Providers[name]
		displayName := strings.TrimSpace(provider.Name)
		if displayName == "" {
			displayName = strings.TrimSpace(name)
		}
		baseURL := strings.TrimSpace(firstNonEmpty(provider.BaseURL, provider.BaseURLAlt))
		st.ModelProviders = append(st.ModelProviders, agentproto.PiModelProvider{
			Name:       displayName,
			API:        strings.TrimSpace(provider.API),
			BaseURL:    baseURL,
			ModelCount: len(provider.Models),
			HasAPIKey:  jsonValuePresent(provider.APIKey),
		})
		for _, entry := range provider.Models {
			id := strings.TrimSpace(entry.ID)
			if id == "" {
				continue
			}
			slug := id
			if displayName != "" && !strings.Contains(id, "/") {
				slug = displayName + "/" + id
			}
			if seen[slug] {
				continue
			}
			seen[slug] = true
			display := strings.TrimSpace(entry.Name)
			if display == "" {
				display = slug
			} else if displayName != "" && !strings.Contains(strings.ToLower(display), strings.ToLower(displayName)) {
				display += " (" + displayName + ")"
			}
			var efforts []string
			defaultEffort := ""
			if entry.Reasoning {
				efforts = []string{"off", "minimal", "low", "medium", "high", "xhigh"}
				defaultEffort = "medium"
			}
			modalities := entry.Input
			if len(modalities) == 0 {
				modalities = []string{"text"}
			}
			st.Models = append(st.Models, agentproto.ModelOption{
				ID:                     slug,
				Model:                  slug,
				DisplayName:            display,
				SupportedEfforts:       efforts,
				DefaultReasoningEffort: defaultEffort,
				InputModalities:        modalities,
			})
		}
	}
}

func piModelProviderHasAPIKey(providers []agentproto.PiModelProvider) bool {
	for _, provider := range providers {
		if provider.HasAPIKey {
			return true
		}
	}
	return false
}

func jsonValuePresent(raw json.RawMessage) bool {
	value := strings.TrimSpace(string(raw))
	return value != "" && value != "null" && value != `""` && value != "{}"
}

func safePiAuthType(raw string) string {
	typ := strings.ToLower(strings.TrimSpace(raw))
	switch typ {
	case "api", "api_key", "apikey", "key":
		return "api_key"
	case "oauth", "oauth2", "oidc", "token", "bearer":
		return typ
	}
	if typ == "" || len(typ) > 24 {
		return ""
	}
	for _, r := range typ {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' && r != '-' {
			return ""
		}
	}
	return typ
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

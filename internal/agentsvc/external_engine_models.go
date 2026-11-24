//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	externalEngineModelsCacheTTL = 5 * time.Minute
)

type cachedExtEngineModels struct {
	Models   []ModelOption `json:"models,omitempty"`
	ProbedAt time.Time     `json:"probed_at,omitempty"`
	BinPath  string        `json:"bin_path,omitempty"`
}

type persistedExtEngineModelsDoc struct {
	Engines map[string]cachedExtEngineModels `json:"engines,omitempty"`
}

var (
	ansiEscapeRE = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)
	// Matches lines like: "auto - Auto (default)" or "gpt-5.3-codex - Codex 5.3"
	cliModelDashLineRE = regexp.MustCompile(`^([A-Za-z0-9._:/@+-]+)\s+-\s+(.+)$`)
	// Matches plain slug lines like "openai/gpt-5.4" or "grok-4.7"
	cliModelSlugLineRE = regexp.MustCompile(`^([A-Za-z0-9._-]+/[A-Za-z0-9._:@+-]+)$`)
)

func (s *Service) externalModelsCacheFilePath() string {
	if strings.TrimSpace(s.stateDir) == "" {
		return ""
	}
	return filepath.Join(s.stateDir, "ext_models_cache.json")
}

func (s *Service) loadExternalModelsDiskCacheLocked() {
	if s.extModelsDiskLoaded {
		return
	}
	s.extModelsDiskLoaded = true
	path := s.externalModelsCacheFilePath()
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return
	}
	var doc persistedExtEngineModelsDoc
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc.Engines) == 0 {
		return
	}
	if s.extModelsCache == nil {
		s.extModelsCache = make(map[string]cachedExtEngineModels, len(doc.Engines))
	}
	for eng, entry := range doc.Engines {
		if _, exists := s.extModelsCache[eng]; !exists && len(entry.Models) > 0 {
			s.extModelsCache[eng] = entry
		}
	}
}

func (s *Service) saveExternalModelsDiskCache(snapshot map[string]cachedExtEngineModels) {
	path := s.externalModelsCacheFilePath()
	if path == "" || len(snapshot) == 0 {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	data, err := json.MarshalIndent(persistedExtEngineModelsDoc{Engines: snapshot}, "", "  ")
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".ext-models-*")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return
	}
	if err := tmp.Close(); err != nil {
		return
	}
	_ = os.Rename(tmpName, path)
}

// ResolveExternalCLIBinaryPath returns the resolved executable path for a managed external CLI driver
// (claude, cursor, pi, opencode, grok, kimi), or empty string if not currently installed.
func (s *Service) ResolveExternalCLIBinaryPath(ctx context.Context, driver string) string {
	drv := NormalizeEngine(driver)
	if !IsExternalCLIDriver(drv) {
		return ""
	}
	st, err := s.ExternalCLIBinaryStatus(ctx, drv)
	if err != nil || !st.Installed {
		return ""
	}
	return strings.TrimSpace(st.ExecutablePath)
}

// ExternalEngineModels discovers available models for secondary/external engines
// (cursor, pi, opencode, grok, kimi) using the registered ProviderDriver first and
// falling back to lightweight cached CLI probing where supported.
func (s *Service) ExternalEngineModels(ctx context.Context, engine string, refresh bool) ([]ModelOption, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	eng := NormalizeEngine(engine)
	if !IsExternalCLIDriver(eng) || eng == EngineClaude {
		return nil, ErrUnsupportedCapability
	}

	drvName, instID := DriverAndInstanceForEngine(eng)
	binPath := s.ResolveExternalCLIBinaryPath(ctx, eng)

	// 1. Check in-memory + lazily loaded disk cache first when not forced and binary path unchanged.
	var staleFallback []ModelOption
	s.extModelsMu.Lock()
	s.loadExternalModelsDiskCacheLocked()
	if cached, ok := s.extModelsCache[eng]; ok && cached.BinPath == binPath && len(cached.Models) > 0 {
		if !refresh && time.Since(cached.ProbedAt) < externalEngineModelsCacheTTL {
			out := make([]ModelOption, len(cached.Models))
			copy(out, cached.Models)
			s.extModelsMu.Unlock()
			return out, nil
		}
		staleFallback = make([]ModelOption, len(cached.Models))
		copy(staleFallback, cached.Models)
	}
	s.extModelsMu.Unlock()

	// 2. Ask the registered ProviderDriver (returns models discovered from live sessions or Pi RPC).
	if drv, ok := s.Driver(drvName); ok && drv != nil {
		if models, err := drv.ListModels(ctx, instID); err == nil && len(models) > 0 {
			s.cacheExternalEngineModels(eng, binPath, models)
			return models, nil
		} else if err != nil && !errors.Is(err, ErrUnsupportedCapability) && binPath == "" {
			return nil, err
		}
	}

	if binPath == "" {
		return nil, nil
	}

	// 3. Lightweight CLI fallback probe for CLIs that expose a read-only `models` subcommand.
	var probeArgs []string
	switch eng {
	case EngineCursor, EngineGrok, EngineOpenCode:
		probeArgs = []string{"models"}
	default:
		if len(staleFallback) > 0 {
			return staleFallback, nil
		}
		return nil, nil
	}

	baseEnv, _ := s.buildBaseEnvironment(ctx)
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, binPath, probeArgs...)
	hideCmdWindow(cmd)
	cmd.Env = baseEnv
	cmd.Stdin = nil
	raw, err := cmd.Output()
	if err != nil {
		if len(staleFallback) > 0 {
			return staleFallback, nil
		}
		return nil, err
	}
	models := parseCLIModelsOutput(string(raw))
	if len(models) > 0 {
		s.cacheExternalEngineModels(eng, binPath, models)
		return models, nil
	}
	if len(staleFallback) > 0 {
		return staleFallback, nil
	}
	return models, nil
}

func (s *Service) cacheExternalEngineModels(eng, binPath string, models []ModelOption) {
	cp := make([]ModelOption, len(models))
	copy(cp, models)
	s.extModelsMu.Lock()
	s.loadExternalModelsDiskCacheLocked()
	if s.extModelsCache == nil {
		s.extModelsCache = make(map[string]cachedExtEngineModels)
	}
	s.extModelsCache[eng] = cachedExtEngineModels{
		Models:   cp,
		ProbedAt: time.Now(),
		BinPath:  binPath,
	}
	snap := make(map[string]cachedExtEngineModels, len(s.extModelsCache))
	for k, v := range s.extModelsCache {
		mc := make([]ModelOption, len(v.Models))
		copy(mc, v.Models)
		v.Models = mc
		snap[k] = v
	}
	s.extModelsMu.Unlock()
	s.saveExternalModelsDiskCache(snap)
}

// detectExternalCLIAuthStatus performs a zero-subprocess passive check of environment
// variables and local credential files for secondary coding-agent CLIs.
// Returns ExternalCLIAuthAuthenticated, ExternalCLIAuthUnauthenticated, or "" (unknown).
func detectExternalCLIAuthStatus(driver string, baseEnv []string) string {
	drv := NormalizeEngine(driver)
	home := userHomeFromEnv(baseEnv)

	switch drv {
	case EngineGrok:
		if hasAnyEnvKey(baseEnv, "XAI_API_KEY", "GROK_CODE_XAI_API_KEY", "GROK_API_KEY") {
			return ExternalCLIAuthAuthenticated
		}
		grokHome := strings.TrimSpace(envLookupSlice(baseEnv, "GROK_HOME"))
		if grokHome == "" && home != "" {
			grokHome = filepath.Join(home, ".grok")
		}
		if grokHome != "" && jsonFileHasAnyNonEmptyKey(filepath.Join(grokHome, "auth.json"),
			"api_key", "apiKey", "access_token", "accessToken", "refresh_token", "refreshToken", "token") {
			return ExternalCLIAuthAuthenticated
		}
		return ExternalCLIAuthUnauthenticated

	case EngineCursor:
		if hasAnyEnvKey(baseEnv, "CURSOR_API_KEY", "CURSOR_AUTH_TOKEN") {
			return ExternalCLIAuthAuthenticated
		}
		if home != "" {
			for _, p := range []string{
				filepath.Join(home, ".cursor", "auth.json"),
				filepath.Join(home, ".config", "cursor", "auth.json"),
			} {
				if jsonFileHasAnyNonEmptyKey(p, "accessToken", "access_token", "refreshToken", "refresh_token", "apiKey", "api_key", "token") {
					return ExternalCLIAuthAuthenticated
				}
			}
		}
		// Cursor CLI on macOS commonly stores tokens in the system Keychain rather than plaintext files.
		// Never falsely flag macOS users as unauthenticated without spawning subprocesses.
		if runtime.GOOS == "darwin" {
			return ""
		}
		if home != "" {
			var vscdb string
			if runtime.GOOS == "windows" {
				if appData := strings.TrimSpace(envLookupSlice(baseEnv, "APPDATA")); appData != "" {
					vscdb = filepath.Join(appData, "Cursor", "User", "globalStorage", "state.vscdb")
				}
			} else {
				vscdb = filepath.Join(home, ".config", "Cursor", "User", "globalStorage", "state.vscdb")
			}
			if vscdb != "" {
				if st, err := os.Stat(vscdb); err == nil && st.Size() > 0 {
					return ""
				}
			}
		}
		return ExternalCLIAuthUnauthenticated

	case EngineOpenCode:
		if hasAnyEnvKey(baseEnv,
			"OPENCODE_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "OPENROUTER_API_KEY",
			"GEMINI_API_KEY", "GOOGLE_API_KEY", "XAI_API_KEY", "DEEPSEEK_API_KEY", "GROQ_API_KEY") {
			return ExternalCLIAuthAuthenticated
		}
		xdgData := strings.TrimSpace(envLookupSlice(baseEnv, "XDG_DATA_HOME"))
		if xdgData == "" && home != "" {
			xdgData = filepath.Join(home, ".local", "share")
		}
		if xdgData != "" && jsonFileIsNonEmptyObject(filepath.Join(xdgData, "opencode", "auth.json")) {
			return ExternalCLIAuthAuthenticated
		}
		xdgCfg := strings.TrimSpace(envLookupSlice(baseEnv, "XDG_CONFIG_HOME"))
		if xdgCfg == "" && home != "" {
			xdgCfg = filepath.Join(home, ".config")
		}
		if xdgCfg != "" {
			for _, name := range []string{"opencode.json", "config.json"} {
				if jsonFileHasNonEmptySubObject(filepath.Join(xdgCfg, "opencode", name), "provider") {
					return ExternalCLIAuthAuthenticated
				}
			}
		}
		return ExternalCLIAuthUnauthenticated

	case EnginePi:
		if hasAnyEnvKey(baseEnv,
			"PI_API_KEY", "ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY",
			"GOOGLE_API_KEY", "OPENROUTER_API_KEY", "XAI_API_KEY", "GROQ_API_KEY",
			"MISTRAL_API_KEY", "DEEPSEEK_API_KEY") {
			return ExternalCLIAuthAuthenticated
		}
		piDir := strings.TrimSpace(envLookupSlice(baseEnv, "PI_CODING_AGENT_DIR"))
		if piDir == "" && home != "" {
			piDir = filepath.Join(home, ".pi", "agent")
		}
		if piDir != "" {
			if jsonFileIsNonEmptyObject(filepath.Join(piDir, "auth.json")) {
				return ExternalCLIAuthAuthenticated
			}
			if jsonFileHasNonEmptySubObject(filepath.Join(piDir, "models.json"), "providers") {
				return ExternalCLIAuthAuthenticated
			}
		}
		return ExternalCLIAuthUnauthenticated

	case EngineKimi:
		if hasAnyEnvKey(baseEnv, "KIMI_API_KEY", "MOONSHOT_API_KEY", "OPENAI_API_KEY") {
			return ExternalCLIAuthAuthenticated
		}
		kimiDir := strings.TrimSpace(envLookupSlice(baseEnv, "KIMI_HOME"))
		if kimiDir == "" && home != "" {
			kimiDir = filepath.Join(home, ".kimi")
		}
		if kimiDir != "" {
			if jsonFileHasAnyNonEmptyKey(filepath.Join(kimiDir, "credentials.json"),
				"api_key", "apiKey", "access_token", "accessToken", "refresh_token", "refreshToken", "token") {
				return ExternalCLIAuthAuthenticated
			}
			if tomlFileLooksAuthenticated(filepath.Join(kimiDir, "config.toml")) {
				return ExternalCLIAuthAuthenticated
			}
		}
		return ExternalCLIAuthUnauthenticated
	}
	return ""
}

func envLookupSlice(env []string, key string) string {
	prefix := key + "="
	for i := len(env) - 1; i >= 0; i-- {
		if strings.HasPrefix(env[i], prefix) {
			return env[i][len(prefix):]
		}
	}
	return ""
}

func hasAnyEnvKey(env []string, keys ...string) bool {
	for _, k := range keys {
		if strings.TrimSpace(envLookupSlice(env, k)) != "" {
			return true
		}
	}
	return false
}

func userHomeFromEnv(env []string) string {
	if h := strings.TrimSpace(envLookupSlice(env, "HOME")); h != "" {
		return h
	}
	if h := strings.TrimSpace(envLookupSlice(env, "USERPROFILE")); h != "" {
		return h
	}
	if h, err := os.UserHomeDir(); err == nil {
		return h
	}
	return ""
}

func jsonFileIsNonEmptyObject(path string) bool {
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return false
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}
	return len(m) > 0
}

func jsonFileHasNonEmptySubObject(path, key string) bool {
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return false
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}
	if sub, ok := m[key].(map[string]any); ok && len(sub) > 0 {
		return true
	}
	return false
}

func jsonFileHasAnyNonEmptyKey(path string, keys ...string) bool {
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return false
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}
	return mapHasAnyNonEmptyKey(m, keys...)
}

func mapHasAnyNonEmptyKey(m map[string]any, keys ...string) bool {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return true
			}
		}
	}
	for _, v := range m {
		if sub, ok := v.(map[string]any); ok {
			if mapHasAnyNonEmptyKey(sub, keys...) {
				return true
			}
		}
	}
	return false
}

func tomlFileLooksAuthenticated(path string) bool {
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, "api_key") || strings.HasPrefix(lower, "access_token") || strings.HasPrefix(lower, "refresh_token") {
			if idx := strings.IndexByte(trimmed, '='); idx >= 0 {
				val := strings.TrimSpace(trimmed[idx+1:])
				val = strings.Trim(val, `"'`)
				if val != "" {
					return true
				}
			}
		}
	}
	return false
}

func cleanModelDisplayString(raw string) string {
	s := ansiEscapeRE.ReplaceAllString(raw, "")
	s = strings.Map(func(r rune) rune {
		switch r {
		case '\u200b', '\u200c', '\u200d', '\ufeff':
			return -1
		default:
			return r
		}
	}, s)
	return strings.TrimSpace(s)
}

func parseCLIModelsOutput(raw string) []ModelOption {
	lines := strings.Split(raw, "\n")
	seen := make(map[string]bool)
	var out []ModelOption
	for _, line := range lines {
		clean := cleanModelDisplayString(line)
		if clean == "" {
			continue
		}
		lower := strings.ToLower(clean)
		if strings.HasPrefix(lower, "available models") ||
			strings.HasPrefix(lower, "tip:") ||
			strings.HasPrefix(lower, "usage:") ||
			strings.HasPrefix(clean, "---") {
			continue
		}

		var id, display string
		isDefault := false
		if m := cliModelDashLineRE.FindStringSubmatch(clean); len(m) == 3 {
			id = strings.TrimSpace(m[1])
			display = strings.TrimSpace(m[2])
			if strings.HasSuffix(strings.ToLower(display), "(default)") {
				isDefault = true
				display = strings.TrimSpace(display[:len(display)-len("(default)")])
			}
			if strings.HasSuffix(strings.ToLower(display), "(current)") {
				display = strings.TrimSpace(display[:len(display)-len("(current)")])
			}
			// Collapse repeated spaces (e.g. "Grok 4.7  Low").
			display = strings.Join(strings.Fields(display), " ")
		} else if m := cliModelSlugLineRE.FindStringSubmatch(clean); len(m) == 2 {
			id = strings.TrimSpace(m[1])
			display = id
		} else {
			continue
		}

		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if display == "" {
			display = id
		}
		out = append(out, ModelOption{
			ID:              id,
			Model:           id,
			DisplayName:     display,
			IsDefault:       isDefault,
			InputModalities: []string{"text", "image"},
		})
	}
	return out
}

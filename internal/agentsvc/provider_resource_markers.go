//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
)

// AntigravityProfileRootDir returns the default Antigravity profile config root inside stateDir.
func AntigravityProfileRootDir(stateDir string) string {
	if strings.TrimSpace(stateDir) == "" {
		return ""
	}
	return filepath.Join(filepath.Clean(stateDir), "providers", "antigravity", "default")
}

// AntigravityProfileRootDir returns Service's Antigravity profile root directory.
func (s *Service) AntigravityProfileRootDir() string {
	if s == nil {
		return ""
	}
	return AntigravityProfileRootDir(s.stateDir)
}

// WriteAtomicSecretFile writes a 0600 file atomically: temp file, fsync, rename. Credentials and bot files use it.
func WriteAtomicSecretFile(path string, data []byte) error {
	clean := filepath.Clean(path)
	if err := os.MkdirAll(filepath.Dir(clean), 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(clean), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, clean); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// UpdateAntigravityResourceHook installs or removes Kong's session resource marker hook in profileDir.
func UpdateAntigravityResourceHook(profileDir string, enable bool) error {
	return updateAntigravityResourceHook(profileDir, enable)
}

// ConfigureAntigravityResourceHook attaches Kong's resource marker hook env vars to spec when enabled.
func (s *Service) ConfigureAntigravityResourceHook(spec *agentproto.AntigravitySpawnSpec) {
	s.configureAntigravityResourceHook(spec)
}

// BindAntigravityResourceMarker associates a native Antigravity thread ID with sessionID's resource marker.
func (s *Service) BindAntigravityResourceMarker(sessionID, nativeID string) {
	s.bindAntigravityResourceMarker(sessionID, nativeID)
}

func (s *Service) addCodexResourceMarker(env map[string]string, sessionID string) {
	if s.resourceMarkers == nil || sessionID == "" || !s.resourceMarkers.Enabled(sessionID) {
		return
	}
	if shell := os.Getenv("SHELL"); shell != "" && filepath.Base(shell) != "zsh" {
		return
	}
	marker, err := s.resourceMarkers.SessionPath(agentproto.EngineCodex, sessionID)
	if err != nil {
		s.diagEvent("resources", "codex_marker_unavailable", map[string]any{"session_id": sessionID})
		return
	}
	startupDir, err := s.resourceMarkers.CodexZshStartupDir()
	if err != nil {
		s.diagEvent("resources", "codex_marker_unavailable", map[string]any{"session_id": sessionID})
		return
	}
	zdotdir, set := os.LookupEnv("ZDOTDIR")
	env["ZDOTDIR"] = startupDir
	env["KONG_ZSH_RESOURCE_MARKER"] = marker
	env["KONG_ZSH_ORIGINAL_ZDOTDIR"] = zdotdir
	env["KONG_ZSH_ORIGINAL_ZDOTDIR_SET"] = "0"
	if set {
		env["KONG_ZSH_ORIGINAL_ZDOTDIR_SET"] = "1"
	}
}

const antigravityResourceHookKey = "kong-session-resource-markers"
const antigravityResourceHook = `{"PreToolUse":[{"matcher":"run_command","hooks":[{"type":"command","command":"if [ -n \"$KONG_AGY_RESOURCE_HELPER\" ] && [ -f \"$KONG_AGY_RESOURCE_ALIASES/enabled\" ]; then exec \"$KONG_AGY_RESOURCE_HELPER\" __internal resource-mark-antigravity \"$KONG_AGY_RESOURCE_ALIASES\"; fi","timeout":2}]}]}`

func (s *Service) configureAntigravityResourceHook(spec *agentproto.AntigravitySpawnSpec) {
	if spec.ProfileDir == "" {
		return
	}
	var helper, aliases string
	if s.resourceMarkers != nil {
		helper = s.resourceActions.toolHelper
		if helper == "" {
			helper, _ = os.Executable()
		}
		aliases, _ = s.resourceMarkers.AntigravityAliasDir()
		if !filepath.IsAbs(helper) || aliases == "" {
			s.diagEvent("resources", "antigravity_hook_unavailable", nil)
			return
		}
	}
	enable := s.resourceMarkers != nil
	if err := updateAntigravityResourceHook(spec.ProfileDir, enable); err != nil {
		s.diagEvent("resources", "antigravity_hook_unavailable", nil)
		return
	}
	if enable {
		spec.Env = replaceOrSetEnv(spec.Env, "KONG_AGY_RESOURCE_HELPER", helper)
		spec.Env = replaceOrSetEnv(spec.Env, "KONG_AGY_RESOURCE_ALIASES", aliases)
	}
}

func updateAntigravityResourceHook(profileDir string, enable bool) error {
	path := filepath.Join(profileDir, "config", "hooks.json")
	info, err := os.Lstat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil && !info.Mode().IsRegular() {
		return errors.New("Antigravity hooks config is not a regular file")
	}
	if !enable && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var raw []byte
	if info != nil {
		raw, err = os.ReadFile(path)
		if err != nil {
			return err
		}
	}
	merged, changed, err := mergeAntigravityResourceHook(raw, enable)
	if err != nil || !changed {
		return err
	}
	return WriteAtomicSecretFile(path, merged)
}

func mergeAntigravityResourceHook(raw []byte, enable bool) ([]byte, bool, error) {
	// Antigravity can also initialize an empty hook file.
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = []byte("{}")
	}
	if !json.Valid(raw) {
		return nil, false, errors.New("invalid Antigravity hooks config")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return nil, false, errors.New("Antigravity hooks config must be a JSON object")
	}
	// Preserve the order of other hooks. Their approval and rewrite actions
	// can depend on their relative order.
	var output strings.Builder
	output.WriteString("{")
	count := 0
	writeEntry := func(key string, value []byte) {
		if count > 0 {
			output.WriteByte(',')
		}
		output.WriteString("\n  ")
		encoded, _ := json.Marshal(key)
		output.Write(encoded)
		output.WriteString(": ")
		output.Write(value)
		count++
	}
	present := false
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, false, err
		}
		key := token.(string)
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, false, err
		}
		if key != antigravityResourceHookKey {
			writeEntry(key, value)
			continue
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, value); err != nil || compact.String() != antigravityResourceHook || present {
			return nil, false, errors.New("Antigravity hook name already in use")
		}
		present = true
	}
	if present == enable {
		return raw, false, nil
	}
	if enable {
		writeEntry(antigravityResourceHookKey, []byte(antigravityResourceHook))
	}
	output.WriteString("\n}\n")
	return []byte(output.String()), true, nil
}

func (s *Service) bindAntigravityResourceMarker(sessionID, nativeID string) {
	if s.resourceMarkers != nil && s.resourceMarkers.Enabled(sessionID) {
		if err := s.resourceMarkers.BindAntigravity(nativeID, sessionID); err != nil {
			s.diagEvent("resources", "antigravity_marker_unavailable", map[string]any{"session_id": sessionID})
		}
	}
}

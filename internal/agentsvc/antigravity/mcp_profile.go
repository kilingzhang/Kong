//go:build !ios && !android

package antigravity

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"kong/internal/agentsvc"
)

const maxSyncedAntigravityConfigBytes = 16 << 20

// reconcileAntigravityUserMCPProfile brings user-managed MCP server definitions,
// MCP OAuth tokens, and plugin enablement flags from ~/.gemini into Kong's
// conversational Antigravity profile while keeping hooks, sidecars, and IDE UI
// settings isolated.
func reconcileAntigravityUserMCPProfile(userGemini, profileDir, baseACPDir string) {
	reconcileAntigravityConfigFileLink(
		filepath.Join(userGemini, "config", "mcp_config.json"),
		filepath.Join(profileDir, "config", "mcp_config.json"),
	)
	syncAntigravityMCPOAuthTokens(
		filepath.Join(userGemini, "antigravity", "mcp_oauth_tokens.json"),
		filepath.Join(baseACPDir, "mcp_oauth_tokens.json"),
	)
	syncAntigravityPluginEnablement(
		filepath.Join(userGemini, "config", "config.json"),
		filepath.Join(profileDir, "config", "config.json"),
	)
}

func removeDanglingSymlink(path string) {
	if li, lErr := os.Lstat(path); lErr == nil && li.Mode()&os.ModeSymlink != 0 {
		if _, sErr := os.Stat(path); sErr != nil {
			_ = os.Remove(path)
		}
	}
}

// reconcileAntigravityConfigFileLink symlinks dstFile to srcFile when supported,
// replacing any zero-byte or stale regular file created by prior launches. When
// symlink creation is unavailable (such as Windows without symlink privilege),
// it falls back to copying srcFile cleanly when contents differ.
func reconcileAntigravityConfigFileLink(srcFile, dstFile string) {
	info, err := os.Stat(srcFile)
	if err != nil || info.IsDir() {
		removeDanglingSymlink(dstFile)
		return
	}
	if li, lErr := os.Lstat(dstFile); lErr == nil {
		if li.Mode()&os.ModeSymlink != 0 {
			if dest, rErr := os.Readlink(dstFile); rErr == nil {
				resolved := dest
				if !filepath.IsAbs(resolved) {
					resolved = filepath.Join(filepath.Dir(dstFile), resolved)
				}
				if filepath.Clean(resolved) == filepath.Clean(srcFile) {
					return
				}
			}
		} else if li.IsDir() {
			return
		}
	}
	if err := os.MkdirAll(filepath.Dir(dstFile), 0700); err != nil {
		return
	}
	tmpLink := filepath.Join(filepath.Dir(dstFile), fmt.Sprintf(".link-%d-%d.tmp", os.Getpid(), time.Now().UnixNano()))
	_ = os.Remove(tmpLink)
	if os.Symlink(srcFile, tmpLink) == nil {
		if os.Rename(tmpLink, dstFile) == nil {
			return
		}
		_ = os.Remove(dstFile)
		if os.Rename(tmpLink, dstFile) == nil {
			return
		}
		_ = os.Remove(tmpLink)
	}
	copyFileIfChanged600(srcFile, dstFile)
}

func readBoundedConfigFile(path string) ([]byte, bool) {
	in, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer in.Close()
	raw, err := io.ReadAll(io.LimitReader(in, maxSyncedAntigravityConfigBytes+1))
	if err != nil || len(raw) > maxSyncedAntigravityConfigBytes {
		return nil, false
	}
	return raw, true
}

func copyFileIfChanged600(src, dst string) {
	raw, ok := readBoundedConfigFile(src)
	if !ok {
		return
	}
	if cur, ok := readBoundedConfigFile(dst); ok && bytes.Equal(cur, raw) {
		return
	}
	_ = os.MkdirAll(filepath.Dir(dst), 0700)
	_ = agentsvc.WriteAtomicSecretFile(dst, raw)
}

// syncAntigravityMCPOAuthTokens links dstFile to srcFile initially, and merges
// per-server token entries by expiry/ModTime when dstFile is already a regular
// file (such as on Windows copy fallback or after agy replaces a symlink during
// an in-place OAuth token refresh).
func syncAntigravityMCPOAuthTokens(srcFile, dstFile string) {
	srcInfo, err := os.Stat(srcFile)
	if err != nil || srcInfo.IsDir() {
		removeDanglingSymlink(dstFile)
		return
	}
	dstInfo, lErr := os.Lstat(dstFile)
	if lErr != nil || dstInfo.Mode()&os.ModeSymlink != 0 || (dstInfo.Mode().IsRegular() && dstInfo.Size() == 0) {
		reconcileAntigravityConfigFileLink(srcFile, dstFile)
		return
	}
	if dstInfo.IsDir() {
		return
	}

	srcRaw, ok := readBoundedConfigFile(srcFile)
	if !ok || len(bytes.TrimSpace(srcRaw)) == 0 {
		return
	}
	dstRaw, ok := readBoundedConfigFile(dstFile)
	if !ok {
		return
	}
	if bytes.Equal(srcRaw, dstRaw) {
		return
	}

	var srcMap map[string]json.RawMessage
	if json.Unmarshal(srcRaw, &srcMap) != nil || srcMap == nil {
		return
	}
	var dstMap map[string]json.RawMessage
	if json.Unmarshal(dstRaw, &dstMap) != nil || dstMap == nil {
		_ = agentsvc.WriteAtomicSecretFile(dstFile, srcRaw)
		return
	}

	merged := make(map[string]json.RawMessage, len(dstMap)+len(srcMap))
	for k, v := range dstMap {
		merged[k] = v
	}
	changed := false
	for srv, srcVal := range srcMap {
		dstVal, exists := merged[srv]
		if !exists {
			merged[srv] = srcVal
			changed = true
			continue
		}
		if bytes.Equal(dstVal, srcVal) {
			continue
		}
		if shouldPreferSrcMCPOAuthEntry(srcVal, dstVal, srcInfo.ModTime(), dstInfo.ModTime()) {
			merged[srv] = srcVal
			changed = true
		}
	}
	if !changed {
		return
	}
	out, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return
	}
	_ = agentsvc.WriteAtomicSecretFile(dstFile, append(out, '\n'))
}

type mcpOAuthTokenEnvelope struct {
	Token struct {
		AccessToken string `json:"access_token"`
		Expiry      string `json:"expiry"`
	} `json:"token"`
}

func shouldPreferSrcMCPOAuthEntry(srcVal, dstVal json.RawMessage, srcMod, dstMod time.Time) bool {
	var srcEnv, dstEnv mcpOAuthTokenEnvelope
	_ = json.Unmarshal(srcVal, &srcEnv)
	_ = json.Unmarshal(dstVal, &dstEnv)

	srcHasTok := strings.TrimSpace(srcEnv.Token.AccessToken) != ""
	dstHasTok := strings.TrimSpace(dstEnv.Token.AccessToken) != ""
	if srcHasTok != dstHasTok {
		return srcHasTok
	}
	srcExp, srcExpOK := parseMCPOAuthExpiry(srcEnv.Token.Expiry)
	dstExp, dstExpOK := parseMCPOAuthExpiry(dstEnv.Token.Expiry)
	if srcExpOK && dstExpOK && !srcExp.Equal(dstExp) {
		return srcExp.After(dstExp)
	}
	if srcExpOK != dstExpOK {
		return srcExpOK
	}
	return srcMod.After(dstMod)
}

func parseMCPOAuthExpiry(raw string) (time.Time, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, false
	}
	if ts, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return ts, true
	}
	if ts, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return ts, true
	}
	return time.Time{}, false
}

// syncAntigravityPluginEnablement merges only the top-level `plugins` object
// from ~/.gemini/config/config.json into Kong's profile config.json, leaving
// `sidecars`, `userSettings`, and Kong-only plugin keys untouched.
func syncAntigravityPluginEnablement(srcConfigFile, dstConfigFile string) {
	srcRaw, ok := readBoundedConfigFile(srcConfigFile)
	if !ok || len(bytes.TrimSpace(srcRaw)) == 0 {
		return
	}
	var srcRoot map[string]json.RawMessage
	if json.Unmarshal(srcRaw, &srcRoot) != nil || srcRoot == nil {
		return
	}
	rawSrcPlugins, hasPlugins := srcRoot["plugins"]
	if !hasPlugins || len(bytes.TrimSpace(rawSrcPlugins)) == 0 || string(bytes.TrimSpace(rawSrcPlugins)) == "null" {
		return
	}
	var srcPlugins map[string]json.RawMessage
	if json.Unmarshal(rawSrcPlugins, &srcPlugins) != nil || len(srcPlugins) == 0 {
		return
	}

	dstRoot := make(map[string]json.RawMessage)
	if dstRaw, err := os.ReadFile(dstConfigFile); err == nil && len(bytes.TrimSpace(dstRaw)) > 0 {
		if json.Unmarshal(dstRaw, &dstRoot) != nil || dstRoot == nil {
			return
		}
	}

	dstPlugins := make(map[string]json.RawMessage)
	if rawDstPlugins, exists := dstRoot["plugins"]; exists && len(bytes.TrimSpace(rawDstPlugins)) > 0 && string(bytes.TrimSpace(rawDstPlugins)) != "null" {
		if json.Unmarshal(rawDstPlugins, &dstPlugins) != nil || dstPlugins == nil {
			return
		}
	}

	changed := false
	for k, srcVal := range srcPlugins {
		if prevVal, exists := dstPlugins[k]; !exists || !jsonRawValuesEqual(prevVal, srcVal) {
			dstPlugins[k] = srcVal
			changed = true
		}
	}
	if !changed {
		return
	}

	encodedPlugins, err := json.Marshal(dstPlugins)
	if err != nil {
		return
	}
	dstRoot["plugins"] = encodedPlugins
	out, err := json.MarshalIndent(dstRoot, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(dstConfigFile), 0700)
	_ = agentsvc.WriteAtomicSecretFile(dstConfigFile, append(out, '\n'))
}

func jsonRawValuesEqual(a, b json.RawMessage) bool {
	ta := bytes.TrimSpace(a)
	tb := bytes.TrimSpace(b)
	if bytes.Equal(ta, tb) {
		return true
	}
	var va, vb any
	if json.Unmarshal(ta, &va) != nil || json.Unmarshal(tb, &vb) != nil {
		return false
	}
	return reflect.DeepEqual(va, vb)
}

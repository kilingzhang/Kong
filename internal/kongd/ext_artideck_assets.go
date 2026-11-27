//go:build !ios && !android

package kongd

import (
	"archive/tar"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// BuildRyugiOverlayManifest constructs the official Kong ExtensionManifest for an upstream Innei/ryugi version.
// All upstream skills/*/SKILL.md files and LICENSE + Exhibit B remain untouched.
func BuildRyugiOverlayManifest(upstreamVersion string) ExtensionManifest {
	up := strings.TrimPrefix(strings.TrimSpace(upstreamVersion), "v")
	ver := up
	if !strings.Contains(ver, "-kong.") {
		ver = up + "-kong.1"
	}
	return ExtensionManifest{
		SchemaVersion:   ExtensionSchemaVersion,
		Mechanism:       "plugin",
		Surfaces:        []string{"agent", "server", "web"},
		Runtime:         "bundle",
		ID:              "ryugi",
		Name:            "Ryugi",
		Description:     "Interactive artifacts (Artboard, Document, Whiteboard, HTML, Slides, Verify, Storyboard) and engineering workflows by Innei, deeply integrated for Kong.",
		Version:         ver,
		UpstreamVersion: up,
		Publisher: ExtensionPublisher{
			ID:           "kong-integrations",
			Name:         "Kong Official Integration (Upstream Author: Innei)",
			UpstreamName: "Innei",
			TrustTier:    ExtTrustOfficial,
			Homepage:     "https://github.com/Innei/ryugi",
			License:      "Ryugi-1.0 AND MIT",
		},
		Compatibility: ExtensionCompatibility{
			MinKongVersion: "0.2.0",
			MinAPIRevision: 1,
			OS:             []string{"darwin", "linux"},
			Arch:           []string{"arm64", "amd64"},
			RuntimeRequirements: map[string]string{
				"node": ">=20.0.0",
			},
		},
		CLI: []ExtensionCLISpec{
			{
				Name:        "ryugi",
				Path:        "kong/ryugi-wrapper.sh",
				Description: "Ryugi interactive artifacts and review workflow CLI",
			},
		},
		Skills: &ExtensionSkillsSpec{
			Root:           "skills",
			BootstrapSkill: "skills/using-ryugi/SKILL.md",
			ToolMapping:    "kong/kong-tools.md",
			Profiles: map[string]ExtensionSkillProfile{
				"full_workflow": {
					Label:           "Full Workflow (All 10 Skills)",
					Include:         []string{"*"},
					InjectBootstrap: true,
				},
				"artifacts_only": {
					Label:           "Artifacts Only",
					Include:         []string{"artifacts", "interface-craft"},
					InjectBootstrap: false,
				},
			},
			DefaultProfile: "full_workflow",
		},
		MCP: &ExtensionMCPSpec{
			Enabled: false,
		},
		Service: &ExtensionServiceSpec{
			Mode:             "external_state_file",
			ProjectStateFile: ".ryugi/artifacts/.state/server-info",
			StopCommand:      []string{"kong/ryugi-wrapper.sh", "stop"},
			ProxyRoutes: map[string]string{
				"hub":      "/ext/ryugi/hub/",
				"artboard": "/ext/ryugi/board/",
			},
		},
		Hooks: &ExtensionHooksSpec{
			Driver:              "ryugi_native_bridge",
			ProjectActiveMarker: ".ryugi/artifacts/.state/server-info",
			ProjectGitignore: &ExtensionGitignoreSpec{
				Dir:   ".ryugi",
				Rules: []string{"*", "!.gitignore"},
			},
			Subscriptions: []ExtensionHookSub{
				{
					Event:       "session_bootstrap",
					Mode:        "sync",
					WakeService: "never",
				},
				{
					Event:           "before_turn_start",
					Command:         []string{"node", "hooks/selection-context.cjs"},
					Mode:            "sync",
					WakeService:     "when_marker_present",
					TimeoutMs:       800,
					MaxContextBytes: 8192,
					OnError:         "fail_open",
				},
				{
					Event:       "on_step_observed",
					Mode:        "async",
					WakeService: "never",
					CoalesceMs:  200,
					OnError:     "ignore",
				},
				{
					Event:       "on_approval_request",
					Mode:        "async",
					WakeService: "never",
					OnError:     "ignore",
				},
				{
					Event:       "on_turn_settled",
					Mode:        "async",
					WakeService: "when_marker_present",
					OnError:     "ignore",
				},
			},
		},
		Monitors: []ExtensionMonitorSpec{
			{
				ID:          "artifact-comments",
				Driver:      "in_process_socket",
				Activation:  "when_marker_present",
				Description: "Delivers Ryugi comments, artboard choices, and document answers to the owning Kong session over the local Hub Unix socket",
			},
		},
		UI: &ExtensionUISpec{
			DefaultSurface:         "right_panel_webview",
			SandboxUntrustedFrames: true,
			TimelineCardTypes:      []string{"artifact_ready", "artifact_review_submitted"},
			SettingsSchema:         BuiltInExtensionCatalog()[0].SettingsSchema,
			SidebarActions:         []ExtensionSidebarAction{ryugiSidebarHomeAction},
		},
		Permissions: BuiltInExtensionCatalog()[0].RequestedPermissions,
	}
}

// RenderRyugiWrapperScript returns the POSIX wrapper script placed at kong/ryugi-wrapper.sh.
// It isolates all Ryugi state/cache/socket paths inside Kong's extension data directory,
// intercepts external browser popups when open_mode != external_browser, ensures .ryugi/.gitignore,
// and preserves stdout/stderr/exit-code byte-for-byte for Agent CLI invocations.
func RenderRyugiWrapperScript() string {
	return `#!/bin/sh
# Kong Official Integration Wrapper for Ryugi (https://github.com/Innei/ryugi)
set -eu

SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
PLUGIN_ROOT="$(CDPATH= cd -- "${SCRIPT_DIR}/.." && pwd)"
export PLUGIN_ROOT

if [ -n "${KONG_EXT_DATA_DIR:-}" ]; then
  export PLUGIN_DATA="${KONG_EXT_DATA_DIR}/data"
  export XDG_CACHE_HOME="${KONG_EXT_DATA_DIR}/cache"
  export RYUGI_SERVER_HOME="${KONG_EXT_DATA_DIR}/server"
  export RYUGI_HOSTS_CONFIG="${KONG_EXT_DATA_DIR}/hosts.json"
  mkdir -p "$PLUGIN_DATA" "$XDG_CACHE_HOME" "$RYUGI_SERVER_HOME" 2>/dev/null || true
fi

if [ -n "${KONG_EXT_RUNTIME_DIR:-}" ]; then
  export RYUGI_RUNTIME_DIR="${KONG_EXT_RUNTIME_DIR}"
  mkdir -p "$RYUGI_RUNTIME_DIR" 2>/dev/null || true
  chmod 700 "$RYUGI_RUNTIME_DIR" 2>/dev/null || true
fi

# Resolve node executable reliably even in GUI-launched environments.
NODE_BIN="${KONG_EXT_NODE_BIN:-}"
if [ -z "$NODE_BIN" ] || [ ! -x "$NODE_BIN" ]; then
  if command -v node >/dev/null 2>&1; then
    NODE_BIN="$(command -v node)"
  else
    for cand in /opt/homebrew/bin/node /usr/local/bin/node "$HOME/.volta/bin/node" "$HOME/.local/share/mise/shims/node" "$HOME/.fnm/current/bin/node"; do
      if [ -x "$cand" ]; then
        NODE_BIN="$cand"
        break
      fi
    done
  fi
fi

if [ -z "$NODE_BIN" ] || [ ! -x "$NODE_BIN" ]; then
  echo "ryugi: Node.js (>= 20) is required but was not found on PATH." >&2
  exit 127
fi

OPEN_MODE="${KONG_EXT_OPEN_MODE:-timeline_card_only}"
if [ "$OPEN_MODE" != "external_browser" ] && [ -n "${KONG_STATE_DIR:-}" ] && [ -x "${KONG_STATE_DIR}/bin/__kong_ext_open" ]; then
  export BROWSER="${KONG_STATE_DIR}/bin/__kong_ext_open"
fi

# Intercept browser auto-open on "start" / "open" when open_mode suppresses external browsers.
SUBCMD="${1:-}"
INJECT_NO_OPEN=0
if [ "$OPEN_MODE" != "external_browser" ]; then
  case "$SUBCMD" in
    start|open)
      INJECT_NO_OPEN=1
      for arg in "$@"; do
        case "$arg" in
          --no-open|--open) INJECT_NO_OPEN=0 ;;
        esac
      done
      ;;
  esac
fi

LAUNCHER="${PLUGIN_ROOT}/skills/artifacts/app/ryugi.cjs"
if [ ! -f "$LAUNCHER" ]; then
  echo "ryugi: launcher missing at $LAUNCHER" >&2
  exit 1
fi
export AI_AGENT="${AI_AGENT:-Kong}"
export KONG_RYUGI_WRAPPER_ACTIVE=1
if [ -r "${PLUGIN_ROOT}/kong/runtime-version" ]; then
  if [ ! -f "${PLUGIN_ROOT}/skills/artifacts/app/cli.cjs" ]; then
    echo "ryugi: managed canvas runtime is missing." >&2
    exit 1
  fi
  IFS= read -r RYUGI_ARTIFACTS_VERSION < "${PLUGIN_ROOT}/kong/runtime-version"
  export RYUGI_ARTIFACTS_VERSION
  export RYUGI_NO_UPDATE_CHECK=1
  if [ -n "${KONG_STATE_DIR:-}" ] && [ -x "${KONG_STATE_DIR}/bin/__kong_ryugi_hook" ]; then
    export RYUGI_HOOK_BIN="${KONG_STATE_DIR}/bin/__kong_ryugi_hook"
  elif [ -z "${RYUGI_HOOK_BIN:-}" ] && [ -x "${PLUGIN_ROOT}/hook/target/release/ryugi-hook" ]; then
    export RYUGI_HOOK_BIN="${PLUGIN_ROOT}/hook/target/release/ryugi-hook"
  fi
fi

run_ryugi() {
  if [ "$INJECT_NO_OPEN" -eq 1 ]; then
    sub="$1"
    shift
    "$NODE_BIN" "$LAUNCHER" "$sub" --no-open "$@"
  else
    "$NODE_BIN" "$LAUNCHER" "$@"
  fi
}

set +e
run_ryugi "$@"
EXIT_CODE=$?
set -e

# Ensure .ryugi/.gitignore keeps git status clean when .ryugi directory exists in cwd/project.
TARGET_DIR="${KONG_PROJECT_ROOT:-$PWD}"
if [ -d "${TARGET_DIR}/.ryugi" ] && [ ! -f "${TARGET_DIR}/.ryugi/.gitignore" ]; then
  printf '*\n!.gitignore\n' > "${TARGET_DIR}/.ryugi/.gitignore" 2>/dev/null || true
fi

# Notify Kong timeline asynchronously on successful artifact creation/update without touching stdout.
if [ "$EXIT_CODE" -eq 0 ] && [ -n "${KONG_STATE_DIR:-}" ] && [ -x "${KONG_STATE_DIR}/bin/kong" ]; then
  case "$SUBCMD" in
    start|update|write|create|verify|open)
      "${KONG_STATE_DIR}/bin/kong" plugin notify-artifact --plugin ryugi --cwd "$TARGET_DIR" -- "$@" >/dev/null 2>&1 &
      ;;
  esac
fi

exit "$EXIT_CODE"
`
}

// RenderRyugiKongToolsMD returns the Kong multi-engine tool mapping document appended to
// using-ryugi bootstrap per upstream docs/porting-to-a-new-harness.md.
func RenderRyugiKongToolsMD() string {
	return `# Using Ryugi in Kong (Tool Mapping Reference)

You are running inside **Kong** with the official **Ryugi** integration enabled.
The ` + "`ryugi`" + ` CLI is already installed on your ` + "`PATH`" + ` and isolated to this Kong instance.

## Action-to-Tool Mapping by Active Engine

- **Invoke ` + "`ryugi`" + ` CLI**: Run ` + "`ryugi ...`" + ` directly via your shell command tool (` + "`Bash`" + ` on Claude Code, ` + "`exec_command` / shell" + ` on Codex, ` + "`run_command`" + ` on Antigravity). Never prefix with ` + "`npx ryugi-artifacts`" + ` or invoke ` + "`node .../skills/artifacts/app/ryugi.cjs`" + ` directly.
- **Load another Ryugi skill**:
  - **Claude Code**: Call the ` + "`Skill`" + ` tool (or read ` + "`<skill-dir>/SKILL.md`" + `).
  - **Codex / Antigravity / ACP**: Read the skill's ` + "`SKILL.md`" + ` file directly using your file-reading tool (` + "`read_file`" + ` / shell).
- **Read / Write / Edit files**: Use your native file tools (` + "`Read`/`Write`/`Edit`" + ` on Claude, ` + "`apply_patch`" + ` on Codex, ` + "`read_file`/`write_file`/`edit_file`" + ` on Antigravity).
- **Dispatch a subagent** (for ` + "`executing-specs`" + ` independent review or parallel exploration):
  - **Claude Code**: Use ` + "`Task`" + ` / ` + "`Agent`" + `.
  - **Antigravity**: Use ` + "`invoke_subagent`" + `.
  - **Codex**: Use subagent delegation if enabled; otherwise execute the review pass inline as documented in the skill's fallback rule.
- **Artifact display in Kong**:
  - Kong automatically renders an interactive **Artifact Card** in the chat timeline and routes user comments, Artboard choices, and Document answers straight back into this session automatically—you do NOT need to ask the user to manually paste feedback into chat.
- **Coordination with Kong Built-In Schedulers**:
  - When Kong's built-in **Goal**, **Orchestrator**, or **Swarm** mode is active in this session, defer worktree lifecycle and turn-continuation gating to Kong's native scheduler tools while still using Ryugi's interactive artifacts for visual design, review, and verification.
`
}

// ApplyRyugiOverlay writes Kong's official plugin.json, kong/ryugi-wrapper.sh, and kong/kong-tools.md
// onto an unpacked upstream Innei/ryugi directory without modifying any upstream skill or license file.
func ApplyRyugiOverlay(bundleDir, upstreamVersion string) (ExtensionManifest, error) {
	if _, err := os.Stat(filepath.Join(bundleDir, "skills", "using-ryugi", "SKILL.md")); err != nil {
		return ExtensionManifest{}, fmt.Errorf("upstream ryugi skills/using-ryugi/SKILL.md not found: %w", err)
	}
	if _, err := os.Stat(filepath.Join(bundleDir, "LICENSE")); err != nil {
		return ExtensionManifest{}, fmt.Errorf("upstream ryugi LICENSE file is required for attribution compliance: %w", err)
	}

	if strings.TrimSpace(upstreamVersion) == "" {
		upstreamVersion = upstreamRyugiBundleVersion(bundleDir)
	}
	if strings.TrimSpace(upstreamVersion) == "" {
		return ExtensionManifest{}, errors.New("upstream Ryugi version was not found")
	}

	mf := BuildRyugiOverlayManifest(upstreamVersion)
	if err := mf.Validate(); err != nil {
		return ExtensionManifest{}, err
	}

	kongDir := filepath.Join(bundleDir, "kong")
	if err := os.MkdirAll(kongDir, 0755); err != nil {
		return ExtensionManifest{}, err
	}
	wrapperPath := filepath.Join(kongDir, "ryugi-wrapper.sh")
	if err := os.WriteFile(wrapperPath, []byte(RenderRyugiWrapperScript()), 0755); err != nil {
		return ExtensionManifest{}, err
	}
	toolsPath := filepath.Join(kongDir, "kong-tools.md")
	if err := os.WriteFile(toolsPath, []byte(RenderRyugiKongToolsMD()), 0644); err != nil {
		return ExtensionManifest{}, err
	}
	mfBytes, err := json.MarshalIndent(mf, "", "  ")
	if err != nil {
		return ExtensionManifest{}, err
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "plugin.json"), append(mfBytes, '\n'), 0644); err != nil {
		return ExtensionManifest{}, err
	}
	return mf, nil
}

func upstreamRyugiBundleVersion(bundleDir string) string {
	for _, rel := range []string{filepath.Join(".claude-plugin", "plugin.json"), "package.json"} {
		raw, err := os.ReadFile(filepath.Join(bundleDir, rel))
		if err != nil {
			continue
		}
		var meta struct{ Version string }
		if json.Unmarshal(raw, &meta) == nil && strings.TrimSpace(meta.Version) != "" {
			return strings.TrimPrefix(strings.TrimSpace(meta.Version), "v")
		}
	}
	return ""
}

// BuildSignedExtensionArchive packages srcDir into <outDir>/<id>-<ver>-<os>-<arch>.tar.gz
// and writes a matching Ed25519-signed <archive>.attestation.json envelope.
func BuildSignedExtensionArchive(
	srcDir, outDir, keyID string,
	priv ed25519.PrivateKey,
	targetOS, targetArch string,
) (archivePath string, attPath string, att ReleaseAttestation, err error) {
	mfRaw, err := os.ReadFile(filepath.Join(srcDir, "plugin.json"))
	if err != nil {
		return "", "", ReleaseAttestation{}, fmt.Errorf("read plugin.json in %s: %w", srcDir, err)
	}
	var mf ExtensionManifest
	if err := json.Unmarshal(mfRaw, &mf); err != nil {
		return "", "", ReleaseAttestation{}, fmt.Errorf("parse plugin.json: %w", err)
	}
	if err := mf.Validate(); err != nil {
		return "", "", ReleaseAttestation{}, err
	}
	if strings.TrimSpace(targetOS) == "" {
		targetOS = "any"
	}
	if strings.TrimSpace(targetArch) == "" {
		targetArch = "any"
	}
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return "", "", ReleaseAttestation{}, err
	}

	archiveName := fmt.Sprintf("%s-%s-%s-%s.tar.gz", mf.ID, mf.Version, targetOS, targetArch)
	archivePath = filepath.Join(outDir, archiveName)
	f, err := os.Create(archivePath)
	if err != nil {
		return "", "", ReleaseAttestation{}, err
	}
	hasher := sha256.New()
	mw := io.MultiWriter(f, hasher)
	gzw := gzip.NewWriter(mw)
	tw := tar.NewWriter(gzw)

	walkErr := filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil || rel == "." {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if strings.HasPrefix(relSlash, ".git/") || relSlash == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		var linkTarget string
		if info.Mode()&os.ModeSymlink != 0 {
			linkTarget, err = os.Readlink(path)
			if err != nil {
				return err
			}
		}
		hdr, err := tar.FileInfoHeader(info, linkTarget)
		if err != nil {
			return err
		}
		hdr.Name = relSlash
		hdr.ModTime = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			rf, err := os.Open(path)
			if err != nil {
				return err
			}
			_, cErr := io.Copy(tw, rf)
			_ = rf.Close()
			return cErr
		}
		return nil
	})
	if walkErr != nil {
		_ = tw.Close()
		_ = gzw.Close()
		_ = f.Close()
		_ = os.Remove(archivePath)
		return "", "", ReleaseAttestation{}, walkErr
	}
	if err := tw.Close(); err != nil {
		_ = gzw.Close()
		_ = f.Close()
		return "", "", ReleaseAttestation{}, err
	}
	if err := gzw.Close(); err != nil {
		_ = f.Close()
		return "", "", ReleaseAttestation{}, err
	}
	if err := f.Close(); err != nil {
		return "", "", ReleaseAttestation{}, err
	}
	st, err := os.Stat(archivePath)
	if err != nil {
		return "", "", ReleaseAttestation{}, err
	}

	att = ReleaseAttestation{
		SchemaVersion:  ExtensionSchemaVersion,
		KeyID:          keyID,
		PluginID:       mf.ID,
		Version:        mf.Version,
		OS:             targetOS,
		Arch:           targetArch,
		ArchiveName:    archiveName,
		ArchiveSHA256:  hex.EncodeToString(hasher.Sum(nil)),
		ArchiveSize:    st.Size(),
		MinKongVersion: mf.Compatibility.MinKongVersion,
		PublishedAt:    time.Now().UTC().Format(time.RFC3339),
	}
	if len(priv) == ed25519.PrivateKeySize {
		if err := SignAttestation(&att, priv); err != nil {
			return "", "", ReleaseAttestation{}, err
		}
	}
	attBytes, err := json.MarshalIndent(att, "", "  ")
	if err != nil {
		return "", "", ReleaseAttestation{}, err
	}
	attPath = archivePath + ".attestation.json"
	if err := os.WriteFile(attPath, append(attBytes, '\n'), 0644); err != nil {
		return "", "", ReleaseAttestation{}, err
	}
	return archivePath, attPath, att, nil
}

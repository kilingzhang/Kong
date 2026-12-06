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
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const artideckBootstrapSkill = "skills/route/SKILL.md"

// buildArtideckOverlayManifest constructs Kong's manifest without modifying upstream skills or license files.
func buildArtideckOverlayManifest(upstreamVersion string) kongrpc.ExtensionManifest {
	up := strings.TrimPrefix(strings.TrimSpace(upstreamVersion), "v")
	ver := up
	if !strings.Contains(ver, "-kong.") {
		ver = up + "-kong.1"
	}
	return kongrpc.ExtensionManifest{
		SchemaVersion:   kongrpc.ExtensionSchemaVersion,
		Mechanism:       "plugin",
		Surfaces:        []string{"agent", "server", "web"},
		Runtime:         "bundle",
		ID:              "artideck",
		Name:            "Artideck",
		Description:     "Interactive artifacts (Artboard, Document, Whiteboard, HTML, Slides, Verify, Storyboard) and engineering workflows by Innei, deeply integrated for Kong.",
		Version:         ver,
		UpstreamVersion: up,
		Publisher: kongrpc.ExtensionPublisher{
			ID:           "kong-integrations",
			Name:         "Kong Official Integration (Upstream Author: Innei)",
			UpstreamName: "Innei",
			TrustTier:    kongrpc.ExtTrustOfficial,
			Homepage:     "https://github.com/Innei/artideck",
			License:      "Artideck-1.1 AND MIT",
		},
		Compatibility: kongrpc.ExtensionCompatibility{
			MinKongVersion: "0.2.0",
			MinAPIRevision: 1,
			OS:             []string{"darwin", "linux"},
			Arch:           []string{"arm64", "amd64"},
			RuntimeRequirements: map[string]string{
				"node": ">=20.0.0",
			},
		},
		CLI: []kongrpc.ExtensionCLISpec{
			{
				Name:        "artideck",
				Aliases:     []string{"adeck"},
				Path:        "kong/artideck-wrapper.sh",
				Description: "Artideck interactive artifacts and review workflow CLI",
			},
		},
		Skills: &kongrpc.ExtensionSkillsSpec{
			Root:           "skills",
			BootstrapSkill: artideckBootstrapSkill,
			ToolMapping:    "kong/kong-tools.md",
			Profiles: map[string]kongrpc.ExtensionSkillProfile{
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
		MCP: &kongrpc.ExtensionMCPSpec{
			Enabled: false,
		},
		Service: &kongrpc.ExtensionServiceSpec{
			Mode:             "external_state_file",
			ProjectStateFile: ".artideck/artifacts/.state/server-info",
			StopCommand:      []string{"kong/artideck-wrapper.sh", "stop"},
			ProxyRoutes: map[string]string{
				"hub":      "/ext/artideck/hub/",
				"artboard": "/ext/artideck/board/",
			},
		},
		Hooks: &kongrpc.ExtensionHooksSpec{
			Driver:              "artideck_native_bridge",
			ProjectActiveMarker: ".artideck/artifacts/.state/server-info",
			ProjectGitignore: &kongrpc.ExtensionGitignoreSpec{
				Dir:   ".artideck",
				Rules: []string{"*", "!.gitignore"},
			},
			Subscriptions: []kongrpc.ExtensionHookSub{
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
		Monitors: []kongrpc.ExtensionMonitorSpec{
			{
				ID:          "artifact-comments",
				Driver:      "in_process_socket",
				Activation:  "when_marker_present",
				Description: "Delivers Artideck comments, artboard choices, and document answers to the owning Kong session over the local Hub Unix socket",
			},
		},
		UI: &kongrpc.ExtensionUISpec{
			DefaultSurface:         "right_panel_webview",
			SandboxUntrustedFrames: true,
			TimelineCardTypes:      []string{"artifact_ready", "artifact_review_submitted"},
			SettingsSchema:         kongrpc.BuiltInExtensionCatalog()[0].SettingsSchema,
			SidebarActions:         []kongrpc.ExtensionSidebarAction{artideckSidebarHomeAction},
		},
		Permissions: kongrpc.BuiltInExtensionCatalog()[0].RequestedPermissions,
	}
}

// RenderArtideckWrapperScript returns the POSIX wrapper script placed at kong/artideck-wrapper.sh.
// It isolates all Artideck state/cache/socket paths inside Kong's extension data directory,
// intercepts external browser popups when open_mode != external_browser, ensures the store directory's .gitignore,
// and preserves stdout/stderr/exit-code byte-for-byte for Agent CLI invocations.
func RenderArtideckWrapperScript() string {
	return `#!/bin/sh
# Kong Official Integration Wrapper for Artideck (https://github.com/Innei/artideck)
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
  echo "artideck: Node.js (>= 20) is required but was not found on PATH." >&2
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
  echo "artideck: launcher missing at $LAUNCHER" >&2
  exit 1
fi
export AI_AGENT="${AI_AGENT:-Kong}"
export KONG_ARTIDECK_WRAPPER_ACTIVE=1
if [ -r "${PLUGIN_ROOT}/kong/runtime-version" ]; then
  if [ ! -f "${PLUGIN_ROOT}/skills/artifacts/app/cli.cjs" ]; then
    echo "artideck: managed canvas runtime is missing." >&2
    exit 1
  fi
  IFS= read -r RYUGI_ARTIFACTS_VERSION < "${PLUGIN_ROOT}/kong/runtime-version"
  export RYUGI_ARTIFACTS_VERSION
  export RYUGI_NO_UPDATE_CHECK=1
  DAEMON="${PLUGIN_ROOT}/` + artideckNativeDaemonPath + `"
  if [ -x "$DAEMON" ]; then
    export RYUGI_DAEMON_BIN="$DAEMON"
  fi
  if [ -n "${KONG_STATE_DIR:-}" ] && [ -x "${KONG_STATE_DIR}/bin/__kong_artideck_hook" ]; then
    export RYUGI_HOOK_BIN="${KONG_STATE_DIR}/bin/__kong_artideck_hook"
  elif [ -z "${RYUGI_HOOK_BIN:-}" ] && [ -x "${PLUGIN_ROOT}/` + artideckNativeHookPath + `" ]; then
    export RYUGI_HOOK_BIN="${PLUGIN_ROOT}/` + artideckNativeHookPath + `"
  fi
fi

configure_managed_browser() {
  case "$SUBCMD" in
    ''|start|open|browse|-*) ;;
    *) [ -d "$SUBCMD" ] || return 0 ;;
  esac
  explicit_open=0
  artifact=0
  foreground=0
  for arg in "$@"; do
    case "$arg" in
      --) break ;;
      --no-open|--help|-h|--version|-v) return 0 ;;
      --open) explicit_open=1 ;;
      --artifact|--artifact=*) artifact=1 ;;
      --foreground) foreground=1 ;;
    esac
  done
  # Keep the upstream opener (including macOS tab focus) when LAN access is off.
  "$ARTIDECK_OPEN_HELPER" --enabled || return 0
  export ARTIFACTS_OPEN_CMD="$ARTIDECK_OPEN_HELPER"
  if [ "$SUBCMD" = start ] && [ "$explicit_open" -eq 1 ] && [ "$artifact" -eq 1 ] && [ "$foreground" -eq 0 ]; then
    # Artideck only calls openCmd on a new mount. Schedule one open after a
    # successful explicit background start so reused mounts open too.
    export ARTIFACTS_OPEN_CMD=/usr/bin/true
    OPEN_AFTER_START=1
  fi
}

ARTIDECK_OPEN_HELPER="${KONG_STATE_DIR:-}/bin/` + extArtideckOpenHelperName + `"
OPEN_AFTER_START=0
if [ "$OPEN_MODE" = external_browser ] && [ -n "${KONG_EXT_DATA_DIR:-}" ] &&
   [ -n "${KONG_STATE_DIR:-}" ] && [ -r "${PLUGIN_ROOT}/kong/runtime-version" ] && [ -x "$ARTIDECK_OPEN_HELPER" ]; then
  configure_managed_browser "$@"
fi

run_artideck() {
  if [ "$INJECT_NO_OPEN" -eq 1 ]; then
    sub="$1"
    shift
    "$NODE_BIN" "$LAUNCHER" "$sub" --no-open "$@"
  else
    "$NODE_BIN" "$LAUNCHER" "$@"
  fi
}

set +e
run_artideck "$@"
EXIT_CODE=$?
set -e

# Ensure the Artideck store directory's .gitignore keeps git status clean.
TARGET_DIR="${KONG_PROJECT_ROOT:-$PWD}"
STORE_DIR="` + pathfmt.ArtideckWorkspaceDotDir + `"
if [ -d "${TARGET_DIR}/${STORE_DIR}" ] && [ ! -f "${TARGET_DIR}/${STORE_DIR}/.gitignore" ]; then
  printf '*\n!.gitignore\n' > "${TARGET_DIR}/${STORE_DIR}/.gitignore" 2>/dev/null || true
fi

# Notify Kong timeline asynchronously on successful artifact creation/update without touching stdout.
if [ "$EXIT_CODE" -eq 0 ] && [ -n "${KONG_STATE_DIR:-}" ] && [ -x "${KONG_STATE_DIR}/bin/kong" ]; then
  case "$SUBCMD" in
    start|update|write|create|verify|open)
      "${KONG_STATE_DIR}/bin/kong" plugin notify-artifact --plugin artideck --cwd "$TARGET_DIR" -- "$@" >/dev/null 2>&1 &
      ;;
  esac
fi

if [ "$EXIT_CODE" -eq 0 ] && [ "$OPEN_AFTER_START" -eq 1 ]; then
  "$ARTIDECK_OPEN_HELPER" --after-start -- "$@" || true
fi

exit "$EXIT_CODE"
`
}

// RenderArtideckKongToolsMD returns the Kong tool mapping appended to the upstream bootstrap skill.
func RenderArtideckKongToolsMD() string {
	return `# Using Artideck in Kong (Tool Mapping Reference)

You are running inside **Kong** with the official **Artideck** integration enabled.
The ` + "`artideck`" + ` CLI is already installed on your ` + "`PATH`" + ` and isolated to this Kong instance.

## Action-to-Tool Mapping by Active Engine

- **Invoke ` + "`artideck`" + ` CLI**: Run ` + "`artideck ...`" + ` (or ` + "`adeck ...`" + `) directly via your shell command tool (` + "`Bash`" + ` on Claude Code, ` + "`exec_command` / shell" + ` on Codex, ` + "`run_command`" + ` on Antigravity). Never prefix it with ` + "`npx`" + ` or invoke the launcher with ` + "`node`" + ` directly.
- **Load another Artideck skill**:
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
  - When Kong's built-in **Goal**, **Orchestrator**, or **Swarm** mode is active in this session, defer worktree lifecycle and turn-continuation gating to Kong's native scheduler tools while still using Artideck's interactive artifacts for visual design, review, and verification.
`
}

// ApplyArtideckOverlay writes Kong's official plugin.json, kong/artideck-wrapper.sh, and kong/kong-tools.md
// onto an unpacked upstream Innei/artideck directory without modifying any upstream skill or license file.
func ApplyArtideckOverlay(bundleDir, upstreamVersion string) (kongrpc.ExtensionManifest, error) {
	if !fileExists(filepath.Join(bundleDir, artideckBootstrapSkill)) {
		return kongrpc.ExtensionManifest{}, errors.New("upstream Artideck bootstrap skill is missing")
	}
	if _, err := os.Stat(filepath.Join(bundleDir, "LICENSE")); err != nil {
		return kongrpc.ExtensionManifest{}, fmt.Errorf("upstream artideck LICENSE file is required for attribution compliance: %w", err)
	}

	if strings.TrimSpace(upstreamVersion) == "" {
		upstreamVersion = upstreamArtideckBundleVersion(bundleDir)
	}
	if strings.TrimSpace(upstreamVersion) == "" {
		return kongrpc.ExtensionManifest{}, errors.New("upstream Artideck version was not found")
	}

	mf := buildArtideckOverlayManifest(upstreamVersion)
	if err := mf.Validate(); err != nil {
		return kongrpc.ExtensionManifest{}, err
	}

	kongDir := filepath.Join(bundleDir, "kong")
	if err := os.MkdirAll(kongDir, 0755); err != nil {
		return kongrpc.ExtensionManifest{}, err
	}
	wrapperPath := filepath.Join(kongDir, "artideck-wrapper.sh")
	if err := os.WriteFile(wrapperPath, []byte(RenderArtideckWrapperScript()), 0755); err != nil {
		return kongrpc.ExtensionManifest{}, err
	}
	toolsPath := filepath.Join(kongDir, "kong-tools.md")
	if err := os.WriteFile(toolsPath, []byte(RenderArtideckKongToolsMD()), 0644); err != nil {
		return kongrpc.ExtensionManifest{}, err
	}
	mfBytes, err := json.MarshalIndent(mf, "", "  ")
	if err != nil {
		return kongrpc.ExtensionManifest{}, err
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "plugin.json"), append(mfBytes, '\n'), 0644); err != nil {
		return kongrpc.ExtensionManifest{}, err
	}
	return mf, nil
}

func upstreamArtideckBundleVersion(bundleDir string) string {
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
) (archivePath string, attPath string, att kongrpc.ReleaseAttestation, err error) {
	mfRaw, err := os.ReadFile(filepath.Join(srcDir, "plugin.json"))
	if err != nil {
		return "", "", kongrpc.ReleaseAttestation{}, fmt.Errorf("read plugin.json in %s: %w", srcDir, err)
	}
	var mf kongrpc.ExtensionManifest
	if err := json.Unmarshal(mfRaw, &mf); err != nil {
		return "", "", kongrpc.ReleaseAttestation{}, fmt.Errorf("parse plugin.json: %w", err)
	}
	if err := mf.Validate(); err != nil {
		return "", "", kongrpc.ReleaseAttestation{}, err
	}
	if strings.TrimSpace(targetOS) == "" {
		targetOS = "any"
	}
	if strings.TrimSpace(targetArch) == "" {
		targetArch = "any"
	}
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return "", "", kongrpc.ReleaseAttestation{}, err
	}

	archiveName := fmt.Sprintf("%s-%s-%s-%s.tar.gz", mf.ID, mf.Version, targetOS, targetArch)
	archivePath = filepath.Join(outDir, archiveName)
	f, err := os.Create(archivePath)
	if err != nil {
		return "", "", kongrpc.ReleaseAttestation{}, err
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
		return "", "", kongrpc.ReleaseAttestation{}, walkErr
	}
	if err := tw.Close(); err != nil {
		_ = gzw.Close()
		_ = f.Close()
		return "", "", kongrpc.ReleaseAttestation{}, err
	}
	if err := gzw.Close(); err != nil {
		_ = f.Close()
		return "", "", kongrpc.ReleaseAttestation{}, err
	}
	if err := f.Close(); err != nil {
		return "", "", kongrpc.ReleaseAttestation{}, err
	}
	st, err := os.Stat(archivePath)
	if err != nil {
		return "", "", kongrpc.ReleaseAttestation{}, err
	}

	att = kongrpc.ReleaseAttestation{
		SchemaVersion:  kongrpc.ExtensionSchemaVersion,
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
		if err := kongrpc.SignAttestation(&att, priv); err != nil {
			return "", "", kongrpc.ReleaseAttestation{}, err
		}
	}
	attBytes, err := json.MarshalIndent(att, "", "  ")
	if err != nil {
		return "", "", kongrpc.ReleaseAttestation{}, err
	}
	attPath = archivePath + ".attestation.json"
	if err := os.WriteFile(attPath, append(attBytes, '\n'), 0644); err != nil {
		return "", "", kongrpc.ReleaseAttestation{}, err
	}
	return archivePath, attPath, att, nil
}

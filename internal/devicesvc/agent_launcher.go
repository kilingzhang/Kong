//go:build !ios && !android

package devicesvc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"kong/internal/kongproto"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	staleRuntimeMsg = "This agent-device command is out of date because Kong moved or updated its runtime. Call device_open again for a fresh one."
)

var (
	reSafeShellWord = regexp.MustCompile(`^[a-zA-Z0-9_./:-]+$`)
	agentValueFlags = []string{
		"--activity", "--all", "--android-device-allowlist", "--app", "--appium-version",
		"--artifact", "--artifacts-dir", "--aws-app-arn", "--aws-device-arn",
		"--aws-interaction-mode", "--aws-project-arn", "--aws-region", "-b", "--baseline",
		"--bearer-token", "--bundle-url", "--button", "--config", "--count", "--crop-on",
		"--custom-network", "-d", "--daemon-auth-token", "--daemon-base-url",
		"--daemon-server-mode", "--daemon-transport", "--delay-ms", "--depth", "--device",
		"--device-baseline", "--device-mode", "--device-orientation", "--dsym", "--duration-ms",
		"-e", "--env", "--fps", "--from", "--geo-location", "--github-actions-artifact",
		"--header", "--hold-ms", "--host", "--image-tag", "--in-app", "--include",
		"--interval-ms", "--ios-simulator-device-set", "--ios-xctest-derived-data-path",
		"--ios-xctest-env-dir", "--ios-xctestrun-file", "--jitter-px", "--keyframes", "--kind",
		"--language", "--launch-args", "--launch-console", "--launch-url", "--lease-backend",
		"--lease-id", "--level", "--listen-host", "--locale", "--max-passes", "--max-steps",
		"--metro-host", "--metro-kind", "--metro-port", "--network-profile", "--on-error",
		"--os", "--os-version", "--out", "--pattern", "--pause-ms", "--pick",
		"--pixel-density", "--pixels", "--plan-digest", "--platform", "--pointer-count",
		"--port", "--probe-timeout-ms", "--project-root", "--provider", "--provider-app",
		"--provider-appium-version", "--provider-build", "--provider-custom-network",
		"--provider-device-orientation", "--provider-device-type", "--provider-geo-location",
		"--provider-language", "--provider-locale", "--provider-network-hosts",
		"--provider-network-profile", "--provider-os-version", "--provider-project",
		"--provider-session", "--provider-session-name", "--provider-timezone",
		"--proxy-base-url", "--public-base-url", "--public-origin", "--quality",
		"--record-as", "--remote-config", "--reporter", "--report-junit", "--retention-ms",
		"--retries", "--run-id", "--runtime-file", "-s", "--scale", "--scope",
		"--search-path", "--serial", "--session", "--session-isolation", "--session-lock",
		"--settle-quiet", "--shard-all", "--shard-split", "--startup-timeout-ms",
		"--state-dir", "--status-host", "--steps", "--steps-file", "--surface", "--system",
		"--target", "--target-app", "--template", "--tenant", "--threshold", "--timeout",
		"--timezone", "--udid", "--until", "--wait",
	}
)

func shortSHA256(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])[:24]
}

func AgentDeviceSessionName(threadID, hostID, deviceID string) string {
	b, _ := json.Marshal([]string{threadID, hostID, deviceID})
	return "kong-" + shortSHA256(string(b))
}

func AgentDeviceConfigPath(stateDir, hostID string) string {
	return filepath.Join(stateDir, "device", "hosts", shortSHA256(hostID)+".json")
}

func WriteAgentDeviceConfig(filePath string, endpoint AgentEndpoint) error {
	if err := os.MkdirAll(filepath.Dir(filePath), 0o700); err != nil {
		return err
	}
	payload := map[string]string{
		"daemonBaseUrl":   endpoint.BaseURL,
		"daemonAuthToken": endpoint.Token,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if prev, err := os.ReadFile(filePath); err == nil && bytes.Equal(prev, raw) {
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(filePath), ".endpoint-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	_ = tmp.Chmod(0o600)
	_, wErr := tmp.Write(raw)
	cErr := tmp.Close()
	if wErr != nil || cErr != nil {
		_ = os.Remove(tmpName)
		if wErr != nil {
			return wErr
		}
		return cErr
	}
	if err := os.Rename(tmpName, filePath); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// ReleaseAgentDeviceSession ends an agent-device session on a running daemon.
func ReleaseAgentDeviceSession(ctx context.Context, client *http.Client, endpoint AgentEndpoint, session string) error {
	if client == nil {
		client = &http.Client{}
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      session,
		"method":  "agent_device.command",
		"params": map[string]any{
			"command":     "close",
			"session":     session,
			"positionals": []string{},
			"flags":       map[string]any{},
		},
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, strings.TrimRight(endpoint.BaseURL, "/")+"/rpc", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+endpoint.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || (resp.StatusCode >= 200 && resp.StatusCode < 300) {
		return nil
	}
	return fmt.Errorf("release agent-device session HTTP %d", resp.StatusCode)
}

func quotePOSIX(v string) string {
	return "'" + strings.ReplaceAll(v, "'", `'"'"'`) + "'"
}

func shellWord(v string) string {
	if reSafeShellWord.MatchString(v) {
		return v
	}
	return quotePOSIX(v)
}

func buildLauncherSource(nodePath, entryPath string, boundArgs []string) string {
	entryJSON, _ := json.Marshal(entryPath)
	boundJSON, _ := json.Marshal(boundArgs)
	flagsJSON, _ := json.Marshal(agentValueFlags)
	staleJSON, _ := json.Marshal(staleRuntimeMsg)
	nodeJSON, _ := json.Marshal(nodePath)
	return fmt.Sprintf(`import { spawn } from "node:child_process";
import { existsSync, readFileSync } from "node:fs";
import { connect } from "node:net";
const entry = %s;
const bound = %s;
const refused = new Map([["cdp", ["--platform", "--udid", "--config", "--session"]], ["connection", ["--platform", "--udid"]]]);
const managed = ["connect", "disconnect", "auth", "daemon"];
const args = process.argv.slice(2);
const end = args.indexOf("--");
const options = end < 0 ? args : args.slice(0, end);
const valued = new Set(%s);
let name = "";
for (let index = 0; index < args.length; index++) {
  const arg = args[index];
  if (arg === "--") { name = args[index + 1] ?? ""; break; }
  if (!arg.startsWith("-")) { name = arg; break; }
  if (!arg.includes("=") && valued.has(arg)) index++;
}
const informational = args.length === 0 || ["help", "--help", "-h", "--version", "version"].includes(args[0]) || options.includes("--help") || options.includes("-h");
if (!informational && managed.includes(name)) {
  console.error("Kong manages this command's connection to the device, so '" + name + "' is not available through it.");
  process.exit(1);
}
if (!informational && name === "device") {
  console.error("'device status' reads this machine's device claims, not those on the device's host, so it is not available through this command.");
  process.exit(1);
}
const skip = refused.get(name) ?? [];
if (!informational) for (let index = 0; index + 1 < bound.length; index += 2) if (!skip.includes(bound[index]) && !options.some(arg => arg === bound[index] || arg.startsWith(bound[index] + "="))) options.push(bound[index], bound[index + 1]);
const command = end < 0 ? options : [...options, ...args.slice(end)];
const hasValue = flag => { const index = options.indexOf(flag); return options.some(arg => arg.startsWith(flag + "=") && arg.length > flag.length + 1) || (index >= 0 && !!options[index + 1] && !options[index + 1].startsWith("--")); };
if (!informational && !skip.includes("--session") && !(hasValue("--config") && hasValue("--session"))) {
  console.error("Call device_open first and run the agent-device command it returns.");
  process.exit(1);
}
if (!existsSync(entry)) {
  console.error(%s);
  process.exit(1);
}
const valueOf = flag => { const inline = options.find(arg => arg.startsWith(flag + "=")); if (inline) return inline.slice(flag.length + 1); const index = options.indexOf(flag); return index >= 0 ? options[index + 1] : undefined; };
const endpoint = () => { try { const url = new URL(valueOf("--daemon-base-url") ?? JSON.parse(readFileSync(valueOf("--config"), "utf8")).daemonBaseUrl); return ["127.0.0.1", "localhost", "[::1]"].includes(url.hostname) && url.port ? url : undefined; } catch { return undefined; } };
const local = informational || refused.has(name) ? undefined : endpoint();
if (local) {
  const failure = await new Promise(resolve => {
    const socket = connect({ host: local.hostname.replace(/^\[|\]$/g, ""), port: Number(local.port) });
    socket.setTimeout(3000, () => { socket.destroy(); resolve("ETIMEDOUT"); });
    socket.once("connect", () => { socket.destroy(); resolve(undefined); });
    socket.once("error", error => resolve(error.code ?? "ERROR"));
  });
  if (failure === "EPERM" || failure === "EACCES") {
    console.error("This shell cannot reach Kong's device connection at " + local.host + " (connect " + failure + "): a network sandbox is blocking localhost. Run this command again with network access, outside the sandbox.");
    process.exit(1);
  }
  if (failure) {
    console.error("Kong's device connection at " + local.host + " is not reachable from this shell (connect " + failure + "). Call device_open again to reconnect.");
    process.exit(1);
  }
}
const env = { ...process.env };
delete env.AGENT_DEVICE_DAEMON_BASE_URL;
delete env.AGENT_DEVICE_DAEMON_AUTH_TOKEN;
delete env.AGENT_DEVICE_CONFIG;
const child = spawn(%s, [entry, ...command], { stdio: "inherit", env });
child.on("error", error => { console.error(error.message); process.exitCode = 1; });
child.on("exit", code => { process.exitCode = code ?? 1; });
`, entryJSON, boundJSON, flagsJSON, staleJSON, nodeJSON)
}

func BindAgentDeviceLauncher(stateDir, nodePath, entryPath, session string, targetArgs []string) (string, error) {
	dir := filepath.Join(stateDir, "device", "targets", session)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	launcherPath := filepath.Join(dir, "agent-device-launcher.mjs")
	if err := os.WriteFile(launcherPath, []byte(buildLauncherSource(nodePath, entryPath, targetArgs)), 0o644); err != nil {
		return "", err
	}
	if runtime.GOOS == "windows" {
		script := fmt.Sprintf("@echo off\r\nsetlocal EnableExtensions DisableDelayedExpansion\r\nif not exist \"%s\" (echo %s 1>&2 & exit /b 1)\r\n\"%s\" \"%s\" %%*\r\n",
			nodePath, staleRuntimeMsg, nodePath, launcherPath)
		scriptPath := filepath.Join(dir, "agent-device.cmd")
		if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
			return "", err
		}
		return scriptPath, nil
	}
	script := fmt.Sprintf("#!/bin/sh\n[ -x %s ] || { echo %s >&2; exit 1; }\nexec %s %s \"$@\"\n",
		quotePOSIX(nodePath), quotePOSIX(staleRuntimeMsg), quotePOSIX(nodePath), quotePOSIX(launcherPath))
	scriptPath := filepath.Join(dir, "agent-device")
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		return "", err
	}
	return scriptPath, nil
}

func PruneAgentDeviceLaunchers(stateDir string, liveSessions map[string]struct{}) {
	dir := filepath.Join(stateDir, "device", "targets")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if _, ok := liveSessions[ent.Name()]; !ok {
			_ = os.RemoveAll(filepath.Join(dir, ent.Name()))
		}
	}
}

func AgentDeviceTargetArgs(device kongproto.DeviceSummary) []string {
	if device.Platform == kongproto.PlatformIOS {
		return []string{"--platform", "ios", "--udid", device.ID}
	}
	return []string{"--platform", "android", "--serial", device.ID}
}

func AgentDeviceQuickStart(device kongproto.DeviceSummary, command string) string {
	exe := shellWord(command)
	run := func(args string) string { return exe + " " + args }
	platformNote := "The Android snapshot helper installs itself on first use."
	screenshotExtra := ""
	if device.Platform == kongproto.PlatformIOS {
		platformNote = "First use builds an XCTest runner and can take a couple of minutes; later commands are fast."
		screenshotExtra = "iOS saves 1x points; add --pixel-density <n> (3 on most iPhones) for device resolution, "
	}
	lines := []string{
		fmt.Sprintf("The user is watching %s (%s) in the Device panel.", device.Name, device.Version),
		fmt.Sprintf("Drive it with %s. It is bound to this device and session, so it needs no --platform, --udid, --serial, --config or --session flags. Use this exact path; login shells may reset PATH.", exe),
		"Every app launch, deep link, tap, text entry, alert, setting, screenshot and recording on this device goes through it. Run open <bundle-or-package-id> (apps lists them) before snapshots, CLI screenshots or input; it starts the session they need. Use device_screenshot just to look.",
		"  " + run("open <bundle-or-package-id> --relaunch") + "  # restarts the app; Expo dev clients connect to their Metro, --metro-port <port> picks it",
		"  " + run("open <bundle-or-package-id> <deep-link-url>"),
		"  " + run("snapshot -i") + "  # accessibility tree with @eN refs",
		"  " + run("press @e3 --settle"),
		"  " + run(`fill @e5 "text" --settle`),
		"  " + run("alert accept"),
		"  " + run("settings appearance dark") + "  # also text-size, permission grant <name>",
		fmt.Sprintf("  %s  # %sor call device_screenshot to look", run("screenshot /tmp/shot.png"), screenshotExtra),
		"  " + run("record start --scope device /tmp/run.mp4") + "  # then record stop",
		"  " + run("install <app> <path-to-.app-or-.apk>"),
		fmt.Sprintf("Prefer snapshot refs over coordinates. Run %s help <command> for flags and %s help workflow for guides.", exe, exe),
		"Do not use simctl, idb, adb or ssh for those actions. They stay fine for builds, installs, code sync, Metro, port forwards, logs, test runners and what this command cannot do; come back to it for every UI action and screenshot so the user can watch.",
		"Each device_open returns its own command; opening another device does not retarget this one.",
		"The command is removed when the device closes or Kong Server restarts. If it is missing, call device_open again.",
		platformNote,
	}
	return strings.Join(lines, "\n")
}

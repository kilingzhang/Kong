//go:build !ios && !android

package servercli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// updateInstallResult is the machine-readable outcome of `kong update install`.
type updateInstallResult struct {
	Installed            string `json:"installed"`
	Replaced             bool   `json:"replaced"`
	RelaunchRequested    bool   `json:"relaunch_requested"`
	RelaunchFallbackOpen bool   `json:"relaunch_fallback_open"`
	ServerRunning        bool   `json:"server_running"`
	ServerPID            int    `json:"server_pid,omitempty"`
	ServerUpdateRequired bool   `json:"server_update_required"`
	AppServerDomain      string `json:"app_server_domain,omitempty"`
	RunningServerDomain  string `json:"running_server_domain,omitempty"`
	ActiveTurns          int    `json:"active_turns"`
	Note                 string `json:"note,omitempty"`
}

func dispatchUpdateGroup(target cliTarget, args []string) int {
	if len(args) == 0 {
		printUpdateUsage(os.Stderr)
		return 2
	}
	switch args[0] {
	case "install":
		return updateInstallCommand(args[1:])
	case "push":
		return updatePushCommand(target, args[1:])
	case "-h", "--help", "help":
		printUpdateUsage(os.Stdout)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown update subcommand %q\n\n", args[0])
		printUpdateUsage(os.Stderr)
		return 2
	}
}

func printUpdateUsage(w io.Writer) {
	fmt.Fprintln(w, "Install a new Kong.app locally or push it across mesh hosts")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  Kong update install --bundle <Kong.app> [--target /Applications/Kong.app] [--state-dir DIR] [--no-relaunch] [--json]")
	fmt.Fprintln(w, "  Kong [-S <host>] update push [--bundle /Applications/Kong.app] [--ios-app <Kong.app|kong.ipa>] [--ios-only] [--ios-device <udid|name>]... [--host <label>]... [--force] [--no-relaunch] [--state-dir DIR] [--json]")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "The running server is never stopped here. After the app relaunches, it")
	fmt.Fprintln(w, "compares its server build with the running one: an unchanged server keeps")
	fmt.Fprintln(w, "running, a changed one restarts when every session is idle or after the")
	fmt.Fprintln(w, "user confirms interrupting running turns.")
}

func updateInstallCommand(args []string) int {
	fs := flag.NewFlagSet("update install", flag.ContinueOnError)
	bundle := fs.String("bundle", "", "path to the new Kong.app build")
	target := fs.String("target", "/Applications/Kong.app", "installed app bundle path")
	stateDir := fs.String("state-dir", "", "persistent state directory")
	noRelaunch := fs.Bool("no-relaunch", false, "replace the bundle without relaunching the app")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*bundle) == "" {
		fmt.Fprintln(os.Stderr, "update install: --bundle is required")
		return 2
	}

	src, err := filepath.Abs(*bundle)
	if err != nil {
		fmt.Fprintf(os.Stderr, "update install: resolve bundle: %v\n", err)
		return 1
	}
	dst, err := filepath.Abs(*target)
	if err != nil {
		fmt.Fprintf(os.Stderr, "update install: resolve target: %v\n", err)
		return 1
	}
	appDomain, err := inspectAppBundle(src)
	if err != nil {
		fmt.Fprintf(os.Stderr, "update install: %v\n", err)
		return 1
	}

	res := updateInstallResult{Installed: dst, AppServerDomain: appDomain}

	// Inspect the running server before touching the app bundle. The control
	// client stays open so the app can be asked to relaunch after the swap.
	cfg := daemonctl.Config{StateDir: strings.TrimSpace(*stateDir)}
	status, client, probeErr := probeLocalServer(cfg)
	if probeErr == nil {
		defer client.Close(context.Background())
		res.ServerRunning = status.Running
		res.ServerPID = status.PID
		res.RunningServerDomain = strings.TrimSpace(status.ServerDomain)
		res.ActiveTurns = status.ActiveTurns
		if appDomain != "" && res.RunningServerDomain != "" {
			res.ServerUpdateRequired = appDomain != res.RunningServerDomain
		}
	}

	if filepath.Clean(src) != filepath.Clean(dst) {
		if err := installAppBundle(src, dst); err != nil {
			fmt.Fprintf(os.Stderr, "update install: %v\n", err)
			return 1
		}
		res.Replaced = true
		_ = pruneDuplicateDockRecentApps("app.kong", dst)
	}

	if !*noRelaunch {
		if client != nil {
			if err := requestAppRelaunch(client); err == nil {
				res.RelaunchRequested = true
			}
		}
		if !res.RelaunchRequested {
			if err := openAppBundle(dst); err == nil {
				res.RelaunchFallbackOpen = true
			} else {
				fmt.Fprintf(os.Stderr, "update install: relaunch: %v\n", err)
			}
		}
	}

	switch {
	case !res.ServerRunning:
		res.Note = "server was not running; the relaunched app starts it from the new bundle"
	case !res.ServerUpdateRequired:
		res.Note = "server build unchanged; the running server keeps serving"
	case res.ActiveTurns > 0:
		res.Note = "server build changed; the app asks before interrupting running sessions"
	default:
		res.Note = "server build changed; the app restarts the idle server automatically"
	}

	if *jsonOut {
		_ = json.NewEncoder(os.Stdout).Encode(res)
		return 0
	}
	fmt.Printf("Installed %s\n", dst)
	if res.Replaced {
		fmt.Println("Replaced the previous app bundle.")
	}
	if res.RelaunchRequested {
		fmt.Println("Asked the running app to relaunch into the new build.")
	} else if res.RelaunchFallbackOpen {
		fmt.Println("Opened the app bundle.")
	}
	if res.ServerRunning {
		fmt.Printf("Kong Server running (pid %d), active turns: %d, server build changed: %t\n",
			res.ServerPID, res.ActiveTurns, res.ServerUpdateRequired)
	} else {
		fmt.Println("Kong Server was not running.")
	}
	fmt.Println(res.Note)
	return 0
}

// probeLocalServer connects to the local control socket without starting a server.
func probeLocalServer(cfg daemonctl.Config) (kongproto.ServerStatus, *kongrpc.Client, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	client, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:      cfg,
		ClientLabel: "kong-update",
		ClientKind:  "cli",
	})
	if err != nil {
		return kongproto.ServerStatus{}, nil, err
	}
	st, err := client.ServerStatus(ctx)
	if err != nil {
		client.Close(context.Background())
		return kongproto.ServerStatus{}, nil, err
	}
	return st, client, nil
}

func requestAppRelaunch(client *kongrpc.Client) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var out map[string]any
	_, err := client.Call(ctx, "client.perform", kongproto.ClientPerformInput{Action: "relaunch_app"}, &out)
	return err
}

func openAppBundle(path string) error {
	return exec.Command("/usr/bin/open", path).Run()
}

// inspectAppBundle validates a Kong.app build and returns its server domain.
func inspectAppBundle(path string) (string, error) {
	return inspectAppBundleWith(path, true)
}

func inspectAppBundleWith(path string, verifySignature bool) (string, error) {
	info := filepath.Join(path, "Contents", "Info.plist")
	exe := filepath.Join(path, "Contents", "MacOS", "Kong")
	if _, err := os.Stat(info); err != nil {
		return "", fmt.Errorf("%s is not an app bundle (missing Contents/Info.plist)", path)
	}
	if _, err := os.Stat(exe); err != nil {
		return "", fmt.Errorf("%s is not a Kong.app build (missing Contents/MacOS/Kong)", path)
	}
	if got := plistValue(info, "CFBundleIdentifier"); got != "app.kong" {
		return "", fmt.Errorf("%s has bundle identifier %q, expected app.kong", path, got)
	}
	if verifySignature {
		if err := exec.Command("/usr/bin/codesign", "--verify", "--strict", path).Run(); err != nil {
			return "", fmt.Errorf("%s does not pass code signature verification: %w", path, err)
		}
	}
	domain := plistValue(info, "KongServerDomainSHA256")
	if domain != "" && (strings.ContainsAny(domain, " \n\t") || len(domain) < 32) {
		return "", fmt.Errorf("%s has a malformed KongServerDomainSHA256", path)
	}
	return domain, nil
}

func plistValue(plistPath, key string) string {
	out, err := exec.Command("/usr/bin/plutil", "-extract", key, "raw", plistPath).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// installAppBundle copies src into dst with a same-volume rename swap so a
// failed copy never leaves a half-written app behind.
func installAppBundle(src, dst string) error {
	parent := filepath.Dir(dst)
	base := filepath.Base(dst)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return fmt.Errorf("prepare %s: %w", parent, err)
	}
	staging, err := os.MkdirTemp(parent, "."+base+".new-")
	if err != nil {
		return fmt.Errorf("stage %s: %w", dst, err)
	}
	defer os.RemoveAll(staging)
	staged := filepath.Join(staging, base)
	if out, err := exec.Command("/usr/bin/ditto", src, staged).CombinedOutput(); err != nil {
		return fmt.Errorf("copy %s: %w: %s", src, err, strings.TrimSpace(string(out)))
	}
	if _, err := inspectAppBundleWith(staged, false); err != nil {
		return fmt.Errorf("staged bundle failed verification: %w", err)
	}

	if swapped, err := swapBundleContents(staged, dst); err != nil {
		return err
	} else if swapped {
		return nil
	}

	backup, err := os.MkdirTemp(parent, "."+base+".old-")
	if err != nil {
		return fmt.Errorf("prepare backup for %s: %w", dst, err)
	}
	backupPath := filepath.Join(backup, base)
	existed := false
	if _, err := os.Stat(dst); err == nil {
		if err := os.Rename(dst, backupPath); err != nil {
			_ = os.RemoveAll(backup)
			return fmt.Errorf("move previous bundle aside: %w", err)
		}
		existed = true
	}
	if err := os.Rename(staged, dst); err != nil {
		if existed {
			_ = os.Rename(backupPath, dst)
		}
		_ = os.RemoveAll(backup)
		return fmt.Errorf("publish %s: %w", dst, err)
	}
	_ = os.RemoveAll(backup)
	return nil
}

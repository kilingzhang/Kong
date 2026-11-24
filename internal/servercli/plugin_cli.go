//go:build !ios && !android

package servercli

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
)

func dispatchPluginSubcommands(target cliTarget, args []string) int {
	if len(args) == 0 {
		printPluginUsage()
		return 2
	}
	switch args[0] {
	case "list", "ls":
		return callControlJSON(target, "plugin.list", nil, args[1:])
	case "catalog":
		return callControlJSON(target, "plugin.catalog", nil, args[1:])
	case "reload":
		return callControlJSON(target, "plugin.reload", nil, args[1:])
	case "status":
		return runPluginSimpleIDCmd(target, "plugin.status", "status", args[1:])
	case "enable":
		return runPluginSimpleIDCmd(target, "plugin.enable", "enable", args[1:])
	case "disable":
		return runPluginSimpleIDCmd(target, "plugin.disable", "disable", args[1:])
	case "rollback":
		return runPluginSimpleIDCmd(target, "plugin.rollback", "rollback", args[1:])
	case "doctor":
		fs := flag.NewFlagSet("plugin doctor", flag.ContinueOnError)
		stateDir := fs.String("state-dir", "", "state dir")
		serverFlag := fs.String("server", target.serverSelector, "target host")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		var in kongd.PluginDoctorInput
		if fs.NArg() > 0 {
			in.ID = fs.Arg(0)
		}
		return callControlWithTarget(*stateDir, *serverFlag, "plugin.doctor", in)
	case "logs":
		fs := flag.NewFlagSet("plugin logs", flag.ContinueOnError)
		stateDir := fs.String("state-dir", "", "state dir")
		serverFlag := fs.String("server", target.serverSelector, "target host")
		maxBytes := fs.Int("bytes", 65536, "max tail bytes")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() < 1 {
			fmt.Fprintln(os.Stderr, "Usage: Kong plugin logs [--bytes N] <plugin-id>")
			return 2
		}
		return callControlWithTarget(*stateDir, *serverFlag, "plugin.logs", kongd.PluginLogsInput{ID: fs.Arg(0), MaxBytes: *maxBytes})
	case "install", "upgrade":
		method := "plugin." + args[0]
		fs := flag.NewFlagSet("plugin "+args[0], flag.ContinueOnError)
		stateDir := fs.String("state-dir", "", "state dir")
		serverFlag := fs.String("server", target.serverSelector, "target host")
		version := fs.String("version", "", "specific version")
		allowLocal := fs.Bool("allow-local", false, "allow unsigned local bundle directory or archive")
		allowDowngrade := fs.Bool("allow-downgrade", false, "allow installing an older version")
		skipPrewarm := fs.Bool("skip-prewarm", false, "skip runtime cache prewarm")
		yes := fs.Bool("yes", true, "grant declared manifest permissions")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() < 1 {
			fmt.Fprintf(os.Stderr, "Usage: Kong plugin %s [--version VER] [--allow-local] [--allow-downgrade] <id-or-source>\n", args[0])
			return 2
		}
		in := kongd.PluginInstallInput{
			Source:         fs.Arg(0),
			Version:        *version,
			AllowLocal:     *allowLocal,
			AllowDowngrade: *allowDowngrade,
			AutoGrant:      *yes,
			SkipPrewarm:    *skipPrewarm,
		}
		if fs.Arg(0) == "ryugi" {
			in.ID = "ryugi"
		}
		raw, _ := json.Marshal(in)
		return callControlWithTargetLong(*stateDir, *serverFlag, method, raw, 120*time.Second)
	case "uninstall", "rm", "remove":
		fs := flag.NewFlagSet("plugin uninstall", flag.ContinueOnError)
		stateDir := fs.String("state-dir", "", "state dir")
		serverFlag := fs.String("server", target.serverSelector, "target host")
		purge := fs.Bool("purge", true, "remove plugin data/cache directory as well")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() < 1 {
			fmt.Fprintln(os.Stderr, "Usage: Kong plugin uninstall [--purge=true|false] <plugin-id>")
			return 2
		}
		raw, _ := json.Marshal(kongd.PluginUninstallInput{ID: fs.Arg(0), Purge: *purge})
		return callControlWithTargetLong(*stateDir, *serverFlag, "plugin.uninstall", raw, 30*time.Second)
	case "configure":
		fs := flag.NewFlagSet("plugin configure", flag.ContinueOnError)
		stateDir := fs.String("state-dir", "", "state dir")
		serverFlag := fs.String("server", target.serverSelector, "target host")
		projectID := fs.String("project", "", "optional project ID for per-project override")
		clearProj := fs.Bool("clear-project", false, "clear per-project override")
		profile := fs.String("profile", "", "skills_profile (full_workflow or artifacts_only)")
		openMode := fs.String("open-mode", "", "open_mode (timeline_card_only, right_panel, external_browser)")
		enabledFlag := fs.String("enabled", "", "optional project-level enabled override (true/false)")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() < 1 {
			fmt.Fprintln(os.Stderr, "Usage: Kong plugin configure [--project ID] [--profile MODE] [--open-mode MODE] [--enabled true|false] <plugin-id>")
			return 2
		}
		settings := make(map[string]string)
		if *profile != "" {
			settings["skills_profile"] = *profile
		}
		if *openMode != "" {
			settings["open_mode"] = *openMode
		}
		in := kongd.PluginConfigureInput{
			ID:           fs.Arg(0),
			ProjectID:    *projectID,
			ClearProject: *clearProj,
		}
		if *projectID != "" && !*clearProj {
			ov := &kongd.ExtensionProjectOverride{Settings: settings}
			if *enabledFlag != "" {
				v := strings.EqualFold(*enabledFlag, "true") || *enabledFlag == "1"
				ov.Enabled = &v
			}
			in.ProjectOverride = ov
		} else {
			in.Settings = settings
		}
		return callControlWithTarget(*stateDir, *serverFlag, "plugin.configure", in)
	case "deliver-event":
		return runPluginDeliverEventCLI(target, args[1:])
	case "notify-artifact":
		return runPluginNotifyArtifactCLI(target, args[1:])
	case "notify-url":
		return runPluginNotifyURLCLI(target, args[1:])
	case "pack":
		return runPluginPackCLI(args[1:])
	case "-h", "--help", "help":
		printPluginUsage()
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown plugin subcommand %q\n", args[0])
		printPluginUsage()
		return 2
	}
}

func printPluginUsage() {
	fmt.Fprintln(os.Stderr, "Usage: Kong plugin <catalog|list|status|install|upgrade|rollback|enable|disable|configure|uninstall|doctor|logs|pack|reload> [args]")
}

func runPluginSimpleIDCmd(target cliTarget, method, sub string, args []string) int {
	fs := flag.NewFlagSet("plugin "+sub, flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "state dir")
	serverFlag := fs.String("server", target.serverSelector, "target host")
	if err := fs.Parse(args); err != nil || fs.NArg() < 1 {
		fmt.Fprintf(os.Stderr, "Usage: Kong plugin %s [--state-dir DIR] <plugin-id>\n", sub)
		return 2
	}
	return callControlWithTarget(*stateDir, *serverFlag, method, map[string]string{"id": fs.Arg(0)})
}

func callControlWithTargetLong(stateDir, serverSel, method string, payload json.RawMessage, timeout time.Duration) int {
	opts, err := resolveClientOptions(stateDir, serverSel)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if opts.AutoStart {
		if _, err := kongd.Start(ctx, opts.Config); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	c, err := kongd.ConnectControl(ctx, opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer c.Close(ctx)

	var out any
	if _, err := c.Call(ctx, method, payload, &out); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	enc, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(enc))
	return 0
}

// runPluginDeliverEventCLI implements `Kong plugin deliver-event --plugin <id>`.
// It reads Ryugi cmd-comment-watch.cjs Protocol v1 JSON from stdin and returns exit code 10
// when the owning session has closed/archived so the watcher unsubscribes cleanly.
func runPluginDeliverEventCLI(target cliTarget, args []string) int {
	fs := flag.NewFlagSet("plugin deliver-event", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "state dir")
	serverFlag := fs.String("server", target.serverSelector, "target host")
	pluginID := fs.String("plugin", "ryugi", "plugin ID")
	sessionID := fs.String("session", "", "optional explicit session ID")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	stdinBytes, _ := io.ReadAll(io.LimitReader(os.Stdin, 256<<10))
	var ev agentsvc.DeliverExtensionEventInput
	if len(strings.TrimSpace(string(stdinBytes))) > 0 {
		if err := json.Unmarshal(stdinBytes, &ev); err != nil {
			ev.Body = strings.TrimSpace(string(stdinBytes))
		}
	}
	if *sessionID != "" && ev.SessionID == "" {
		ev.SessionID = *sessionID
	}
	if ev.Session == "" && os.Getenv("RYUGI_SESSION") != "" {
		ev.Session = os.Getenv("RYUGI_SESSION")
	}
	if ev.Project == "" && os.Getenv("RYUGI_PROJECT") != "" {
		ev.Project = os.Getenv("RYUGI_PROJECT")
	}
	if ev.Artifact == "" && os.Getenv("RYUGI_ARTIFACT") != "" {
		ev.Artifact = os.Getenv("RYUGI_ARTIFACT")
	}
	if ev.Type == "" && os.Getenv("RYUGI_EVENT_TYPE") != "" {
		ev.Type = os.Getenv("RYUGI_EVENT_TYPE")
	}

	opts, err := resolveClientOptions(*stateDir, *serverFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	c, err := kongd.ConnectControl(ctx, opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer c.Close(ctx)

	var out agentsvc.DeliverExtensionEventOutput
	_, err = c.Call(ctx, "plugin.deliver_event", kongd.PluginDeliverEventRPCInput{
		PluginID: *pluginID,
		Event:    ev,
	}, &out)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if out.Unsubscribe || out.SessionClosed {
		return agentsvc.ExitCodeExtensionUnsubscribe
	}
	enc, _ := json.Marshal(out)
	fmt.Println(string(enc))
	return 0
}

func runPluginNotifyArtifactCLI(target cliTarget, args []string) int {
	fs := flag.NewFlagSet("plugin notify-artifact", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "state dir")
	serverFlag := fs.String("server", target.serverSelector, "target host")
	pluginID := fs.String("plugin", "ryugi", "plugin ID")
	cwd := fs.String("cwd", "", "project cwd")
	rawArgs := fs.String("args", "", "cli args")
	if err := fs.Parse(args); err != nil {
		return 0
	}
	var kind, slug string
	fields := strings.Fields(*rawArgs)
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if strings.HasPrefix(f, "-") {
			if (f == "--artifact" || f == "--id") && i+1 < len(fields) {
				parts := strings.SplitN(fields[i+1], "/", 2)
				if len(parts) == 2 {
					kind, slug = parts[0], parts[1]
				} else {
					slug = fields[i+1]
				}
				i++
			}
			continue
		}
		switch f {
		case "artboard", "document", "whiteboard", "html", "slides", "verify", "storyboard":
			if kind == "" {
				kind = f
			}
		case "start", "update", "write", "create":
		default:
			if slug == "" {
				slug = f
			}
		}
	}
	in := agentsvc.NotifyArtifactInput{
		PluginID:    *pluginID,
		SessionID:   os.Getenv("KONG_SESSION_ID"),
		ProjectRoot: *cwd,
		Artifact: agentsvc.ArtifactCardMeta{
			PluginID: *pluginID,
			Kind:     kind,
			Slug:     slug,
		},
	}
	opts, err := resolveClientOptions(*stateDir, *serverFlag)
	if err != nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, err := kongd.ConnectControl(ctx, opts)
	if err != nil {
		return 0
	}
	defer c.Close(ctx)
	var out any
	_, _ = c.Call(ctx, "plugin.notify_artifact", in, &out)
	return 0
}

func runPluginNotifyURLCLI(target cliTarget, args []string) int {
	fs := flag.NewFlagSet("plugin notify-url", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "state dir")
	serverFlag := fs.String("server", target.serverSelector, "target host")
	if err := fs.Parse(args); err != nil || fs.NArg() < 1 {
		return 0
	}
	opts, err := resolveClientOptions(*stateDir, *serverFlag)
	if err != nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, err := kongd.ConnectControl(ctx, opts)
	if err != nil {
		return 0
	}
	defer c.Close(ctx)
	pwd, _ := os.Getwd()
	var out any
	_, _ = c.Call(ctx, "plugin.notify_url", map[string]string{
		"url":          fs.Arg(0),
		"session_id":   os.Getenv("KONG_SESSION_ID"),
		"project_root": os.Getenv("KONG_PROJECT_ROOT") + strings.Repeat("", len(pwd)),
	}, &out)
	return 0
}

func runPluginPackCLI(args []string) int {
	fs := flag.NewFlagSet("plugin pack", flag.ContinueOnError)
	outDir := fs.String("out", ".", "output directory")
	keyID := fs.String("key-id", "kong-ext-local", "attestation key ID")
	privHex := fs.String("signing-key-hex", "", "optional 64-byte hex Ed25519 private key (generates ephemeral if omitted)")
	targetOS := fs.String("os", "any", "target OS")
	targetArch := fs.String("arch", "any", "target arch")
	applyRyugi := fs.Bool("ryugi-overlay", false, "apply official Kong Ryugi overlay before packing")
	if err := fs.Parse(args); err != nil || fs.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "Usage: Kong plugin pack [--ryugi-overlay] [--out DIR] [--key-id ID] [--signing-key-hex HEX] <src-dir>")
		return 2
	}
	srcDir := fs.Arg(0)
	if *applyRyugi {
		if _, err := kongd.ApplyRyugiOverlay(srcDir, ""); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	var priv ed25519.PrivateKey
	var pubHex string
	if *privHex != "" {
		b, err := hex.DecodeString(strings.TrimSpace(*privHex))
		if err != nil || len(b) != ed25519.PrivateKeySize {
			fmt.Fprintln(os.Stderr, "invalid --signing-key-hex (expected 128 hex chars)")
			return 2
		}
		priv = ed25519.PrivateKey(b)
		pubHex = hex.EncodeToString(priv.Public().(ed25519.PublicKey))
	} else {
		pub, p, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		priv = p
		pubHex = hex.EncodeToString(pub)
	}
	archPath, attPath, att, err := kongd.BuildSignedExtensionArchive(srcDir, *outDir, *keyID, priv, *targetOS, *targetArch)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	enc, _ := json.MarshalIndent(map[string]any{
		"archive":     archPath,
		"attestation": attPath,
		"public_key":  pubHex,
		"metadata":    att,
	}, "", "  ")
	fmt.Println(string(enc))
	return 0
}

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
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/daemonctl"
	"kong/internal/kongd"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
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
	case "doctor":
		fs := flag.NewFlagSet("plugin doctor", flag.ContinueOnError)
		stateDir := fs.String("state-dir", "", "state dir")
		serverFlag := fs.String("server", target.serverSelector, "target host")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		var in kongrpc.PluginDoctorInput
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
		return callControlWithTarget(*stateDir, *serverFlag, "plugin.logs", kongrpc.PluginLogsInput{ID: fs.Arg(0), MaxBytes: *maxBytes})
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
		in := kongrpc.PluginInstallInput{
			Source:         fs.Arg(0),
			Version:        *version,
			AllowLocal:     *allowLocal,
			AllowDowngrade: *allowDowngrade,
			AutoGrant:      *yes,
			SkipPrewarm:    *skipPrewarm,
		}
		if arg := strings.TrimSpace(fs.Arg(0)); arg == "artideck" || arg == "ryugi" {
			in.ID = "artideck"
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
		raw, _ := json.Marshal(kongrpc.PluginUninstallInput{ID: fs.Arg(0), Purge: *purge})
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
		in := kongrpc.PluginConfigureInput{
			ID:           fs.Arg(0),
			ProjectID:    *projectID,
			ClearProject: *clearProj,
		}
		if *projectID != "" && !*clearProj {
			ov := &kongrpc.ExtensionProjectOverride{Settings: settings}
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
	case "artideck-open":
		return runArtideckOpenCLI(args[1:])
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
	fmt.Fprintln(os.Stderr, "Usage: Kong plugin <catalog|list|status|install|upgrade|enable|disable|configure|uninstall|doctor|logs|pack|reload> [args]")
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
		if _, err := daemonctl.Start(ctx, opts.Config); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	c, err := kongrpc.ConnectControl(ctx, opts)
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
// It reads Artideck cmd-comment-watch.cjs Protocol v1 JSON from stdin and returns exit code 10
// when the owning session has closed/archived so the watcher unsubscribes cleanly.
func runPluginDeliverEventCLI(target cliTarget, args []string) int {
	fs := flag.NewFlagSet("plugin deliver-event", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "state dir")
	serverFlag := fs.String("server", target.serverSelector, "target host")
	pluginID := fs.String("plugin", "artideck", "plugin ID")
	sessionID := fs.String("session", "", "optional explicit session ID")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	stdinBytes, _ := io.ReadAll(io.LimitReader(os.Stdin, 256<<10))
	var ev agentproto.DeliverExtensionEventInput
	if len(strings.TrimSpace(string(stdinBytes))) > 0 {
		if err := json.Unmarshal(stdinBytes, &ev); err != nil {
			ev.Body = strings.TrimSpace(string(stdinBytes))
		}
	}
	if *sessionID != "" && ev.SessionID == "" {
		ev.SessionID = *sessionID
	}
	if ev.ProviderThreadID == "" {
		ev.ProviderThreadID = detectProviderThreadEnv()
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
	c, err := kongrpc.ConnectControl(ctx, opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer c.Close(ctx)

	var out agentproto.DeliverExtensionEventOutput
	_, err = c.Call(ctx, "plugin.deliver_event", kongrpc.PluginDeliverEventRPCInput{
		PluginID: *pluginID,
		Event:    ev,
	}, &out)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if out.Unsubscribe || out.SessionClosed {
		return agentproto.ExitCodeExtensionUnsubscribe
	}
	enc, _ := json.Marshal(out)
	fmt.Println(string(enc))
	return 0
}

func detectProviderThreadEnv() string {
	for _, key := range []string{
		"ANTIGRAVITY_CONVERSATION_ID",
		"CODEX_THREAD_ID",
		"CODEX_SESSION_ID",
		"CLAUDE_CODE_SESSION_ID",
	} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return ""
}

type artideckHookPreparePayload struct {
	Kong             int      `json:"kong"`
	Cwd              string   `json:"cwd,omitempty"`
	SessionID        string   `json:"session_id,omitempty"`
	ProviderThreadID string   `json:"provider_thread_id,omitempty"`
	Argv             []string `json:"argv,omitempty"`
}

func parseArtideckNotifyArgv(defaultCwd string, argv []string) (cwd, kind, slug string) {
	cwd = strings.TrimSpace(defaultCwd)
	applyArtifactVal := func(val string) {
		val = strings.Trim(strings.TrimSpace(val), "/")
		if val == "" {
			return
		}
		parts := strings.SplitN(val, "/", 2)
		if len(parts) == 2 {
			kind, slug = parts[0], parts[1]
		} else {
			slug = val
		}
	}
	for i := 0; i < len(argv); i++ {
		f := strings.TrimSpace(argv[i])
		if f == "" {
			continue
		}
		if strings.HasPrefix(f, "-") {
			flagName, eqVal, hasEq := strings.Cut(f, "=")
			switch flagName {
			case "--artifact", "--id":
				if hasEq {
					applyArtifactVal(eqVal)
				} else if i+1 < len(argv) {
					applyArtifactVal(argv[i+1])
					i++
				}
			case "--project-dir":
				if hasEq {
					if strings.TrimSpace(eqVal) != "" {
						cwd = strings.TrimSpace(eqVal)
					}
				} else if i+1 < len(argv) {
					if strings.TrimSpace(argv[i+1]) != "" {
						cwd = strings.TrimSpace(argv[i+1])
					}
					i++
				}
			case "--port", "--host", "--url-host", "--format", "--section", "--sections",
				"--status", "--kind", "--from", "--block", "--thread", "--ask", "--round",
				"--choice", "--text", "--ryugi-session":
				if !hasEq && i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "-") {
					i++
				}
			}
			continue
		}
		switch f {
		case "artboard", "document", "whiteboard", "html", "slides", "verify", "storyboard", "report", "preview":
			if kind == "" {
				kind = f
			}
		case "start", "update", "write", "create", "open":
		default:
			if slug == "" {
				slug = f
			}
		}
	}
	return cwd, kind, slug
}

func runPluginNotifyArtifactCLI(target cliTarget, args []string) int {
	fs := flag.NewFlagSet("plugin notify-artifact", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "state dir")
	serverFlag := fs.String("server", target.serverSelector, "target host")
	pluginID := fs.String("plugin", "artideck", "plugin ID")
	cwd := fs.String("cwd", "", "project cwd")
	rawArgs := fs.String("args", "", "cli args")
	prepare := fs.Bool("prepare", false, "emit hook subscription JSON for ryugi.cjs launch-prepare")
	hookJSON := fs.String("hook-json", "", "hook subscription JSON passed to subscribe")
	if err := fs.Parse(args); err != nil {
		return 0
	}
	if *prepare {
		payload := artideckHookPreparePayload{
			Kong:             1,
			Cwd:              strings.TrimSpace(*cwd),
			SessionID:        strings.TrimSpace(os.Getenv("KONG_SESSION_ID")),
			ProviderThreadID: detectProviderThreadEnv(),
			Argv:             fs.Args(),
		}
		enc, _ := json.Marshal(payload)
		fmt.Println(string(enc))
		return 0
	}

	sessionID := strings.TrimSpace(os.Getenv("KONG_SESSION_ID"))
	providerThreadID := detectProviderThreadEnv()
	var argv []string
	baseCwd := strings.TrimSpace(*cwd)
	if strings.TrimSpace(*hookJSON) != "" {
		var hp artideckHookPreparePayload
		if json.Unmarshal([]byte(*hookJSON), &hp) == nil {
			if hp.Cwd != "" {
				baseCwd = hp.Cwd
			}
			if sessionID == "" && hp.SessionID != "" {
				sessionID = hp.SessionID
			}
			if providerThreadID == "" && hp.ProviderThreadID != "" {
				providerThreadID = hp.ProviderThreadID
			}
			argv = hp.Argv
		}
	}
	if len(argv) == 0 && fs.NArg() > 0 {
		argv = fs.Args()
	}
	if len(argv) == 0 && strings.TrimSpace(*rawArgs) != "" {
		argv = strings.Fields(*rawArgs)
	}
	resolvedCwd, kind, slug := parseArtideckNotifyArgv(baseCwd, argv)
	in := agentproto.NotifyArtifactInput{
		PluginID:         *pluginID,
		SessionID:        sessionID,
		ProviderThreadID: providerThreadID,
		ProjectRoot:      resolvedCwd,
		Artifact: agentproto.ArtifactCardMeta{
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
	c, err := kongrpc.ConnectControl(ctx, opts)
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
	c, err := kongrpc.ConnectControl(ctx, opts)
	if err != nil {
		return 0
	}
	defer c.Close(ctx)
	projectRoot := strings.TrimSpace(os.Getenv("KONG_PROJECT_ROOT"))
	if projectRoot == "" {
		projectRoot, _ = os.Getwd()
	}
	var out any
	_, _ = c.Call(ctx, "plugin.notify_url", map[string]string{
		"url":                fs.Arg(0),
		"session_id":         strings.TrimSpace(os.Getenv("KONG_SESSION_ID")),
		"provider_thread_id": detectProviderThreadEnv(),
		"project_root":       projectRoot,
	}, &out)
	return 0
}

// runArtideckOpenCLI is private to the managed wrapper and Artideck's openCmd hook.
// Both the RPC result and browser diagnostics may contain the one-time link.
func runArtideckOpenCLI(args []string) int {
	fs := flag.NewFlagSet("plugin artideck-open", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	stateDir := fs.String("state-dir", "", "owning state directory")
	server := fs.String("server", "local", "owning Unix control endpoint")
	enabled := fs.Bool("enabled", false, "check if Artideck LAN access is enabled")
	afterStart := fs.Bool("after-start", false, "open an explicitly requested artifact after start")
	if err := fs.Parse(args); err != nil || !filepath.IsAbs(*stateDir) {
		return 2
	}
	cfg := daemonctl.Config{StateDir: *stateDir}
	if *server != "local" {
		socket, err := kongproto.ParseUnixEndpoint(*server)
		if err != nil || !filepath.IsAbs(socket) {
			return 2
		}
		cfg.Endpoint = *server
	}

	localURL := strings.TrimSpace(fs.Arg(0))
	var in kongrpc.ArtideckLANLinkInput
	if !*enabled {
		if *afterStart {
			localURL = artideckStartedBrowserURL(fs.Args())
		}
		kind, id, ok := kongproto.ParseArtideckArtifactURLInternal(localURL, true)
		if !ok {
			return 2
		}
		if kind != "library" {
			in.Subpath = kind + "/" + id
		}
		u, _ := url.Parse(localURL)
		view := u.Query()
		view.Del("key")
		in.ViewQuery = view.Encode()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: cfg, ClientLabel: "kong-cli", ClientKind: "cli"})
	if err != nil {
		return 1
	}
	defer client.Close(ctx)
	if *enabled {
		var status kongrpc.ExtensionStatusInfo
		_, err := client.Call(ctx, "plugin.status", map[string]string{"id": "artideck"}, &status)
		if err != nil || status.ArtideckLAN == nil || !status.ArtideckLAN.Enabled {
			return 1
		}
		return 0
	}

	var out kongrpc.ArtideckLANLinkOutput
	if _, err := client.Call(ctx, "plugin.artideck_lan_link", in, &out); err != nil {
		return 1
	}
	if out.URL != "" {
		u, err := url.Parse(out.URL)
		if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return 1
		}
		localURL = out.URL
	}
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	if err := exec.CommandContext(ctx, opener, localURL).Run(); err != nil {
		return 1
	}
	return 0
}

func artideckStartedBrowserURL(argv []string) string {
	cwd, _ := os.Getwd()
	project, kind, slug := parseArtideckNotifyArgv(cwd, argv)
	ref := kind + "/" + slug
	if _, _, ok := kongproto.ParseArtideckArtifactPath("/" + ref); !ok {
		return ""
	}
	project = artideckStartWorkspace(project)
	if project == "" || !filepath.IsAbs(os.Getenv("RYUGI_SERVER_HOME")) {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(os.Getenv("RYUGI_SERVER_HOME"), "server-info"))
	var info struct{ URL string }
	if err != nil || json.Unmarshal(raw, &info) != nil {
		return ""
	}
	artifactRoot, err := os.OpenRoot(filepath.Join(project, pathfmt.ArtideckWorkspaceDotDir(project), "artifacts"))
	if err != nil {
		return ""
	}
	defer artifactRoot.Close()
	idFile := filepath.Join(ref, ".artifact-id")
	if stat, err := artifactRoot.Stat(idFile); err != nil || !stat.Mode().IsRegular() || stat.Size() > 128 {
		return ""
	}
	id, err := artifactRoot.ReadFile(idFile)
	u, parseErr := url.Parse(info.URL)
	if err != nil || parseErr != nil {
		return ""
	}
	u.Path, u.RawPath = "/"+kind+"/"+strings.TrimSpace(string(id)), ""
	return u.String()
}

// Artideck prefers the nearest workspace with artifacts inside a Git checkout.
func artideckStartWorkspace(dir string) string {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return ""
	}
	home, _ := os.UserHomeDir()
	home, _ = filepath.EvalSymlinks(home)
	var nearest string
	for current := dir; filepath.Dir(current) != current; current = filepath.Dir(current) {
		if nearest == "" {
			if info, err := os.Stat(filepath.Join(current, pathfmt.ArtideckWorkspaceDotDir(current), "artifacts")); err == nil && info.IsDir() {
				nearest = current
			}
		}
		if _, err := os.Stat(filepath.Join(current, ".git")); err == nil && (current != home || current == dir) {
			if nearest != "" {
				return nearest
			}
			return current
		}
	}
	return dir
}

func runPluginPackCLI(args []string) int {
	fs := flag.NewFlagSet("plugin pack", flag.ContinueOnError)
	outDir := fs.String("out", ".", "output directory")
	keyID := fs.String("key-id", "kong-ext-local", "attestation key ID")
	privHex := fs.String("signing-key-hex", "", "optional 64-byte hex Ed25519 private key (generates ephemeral if omitted)")
	targetOS := fs.String("os", "any", "target OS")
	targetArch := fs.String("arch", "any", "target arch")
	applyArtideck := fs.Bool("artideck-overlay", false, "apply official Kong Artideck overlay before packing")
	if err := fs.Parse(args); err != nil || fs.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "Usage: Kong plugin pack [--artideck-overlay] [--out DIR] [--key-id ID] [--signing-key-hex HEX] <src-dir>")
		return 2
	}
	srcDir := fs.Arg(0)
	if *applyArtideck {
		if _, err := kongd.ApplyArtideckOverlay(srcDir, ""); err != nil {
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

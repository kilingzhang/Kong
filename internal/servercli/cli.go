package servercli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"kong/internal/agentinspect"
	"kong/internal/creation"
	"kong/internal/remotehost"
	"kong/internal/remotehostsvc"
	"kong/internal/resourcediag"
	"kong/internal/kongd"
	"kong/internal/kongd/sshaskpass"
	"kong/internal/kongd/sshtunnel"
	"kong/internal/serverui"
)

type stringSliceFlag []string

func (s *stringSliceFlag) String() string     { return strings.Join(*s, ",") }
func (s *stringSliceFlag) Set(v string) error { *s = append(*s, v); return nil }

type cliTarget struct {
	serverSelector string
	stateDir       string
}

func parseLeadingGlobalFlags(args []string) (cliTarget, []string, bool) {
	var target cliTarget
	rest := args
	for len(rest) > 0 {
		arg := rest[0]
		switch {
		case arg == "-S" || arg == "--server":
			if len(rest) < 2 {
				return target, nil, false
			}
			target.serverSelector = strings.TrimSpace(rest[1])
			rest = rest[2:]
		case strings.HasPrefix(arg, "--server="):
			target.serverSelector = strings.TrimSpace(strings.TrimPrefix(arg, "--server="))
			rest = rest[1:]
		case strings.HasPrefix(arg, "-S") && len(arg) > 2:
			target.serverSelector = strings.TrimSpace(arg[2:])
			rest = rest[1:]
		default:
			return target, rest, true
		}
	}
	return target, rest, true
}

func isCLIGroup(cmd string) bool {
	switch cmd {
	case "server", "api", "plugin", "hosts", "login-server", "relay", "inspect", "creation", "update", "state", "__internal":
		return true
	default:
		return false
	}
}

// Run dispatches server, api, plugin, hosts, login-server, creation, inspect, state, and __internal CLI subcommands
// and returns whether args matched.
func Run(args []string) (bool, int) {
	if os.Getenv(sshaskpass.EnvInternalMode) == "askpass" {
		var promptArgs []string
		if len(args) > 1 {
			promptArgs = args[1:]
		}
		return true, sshaskpass.RunHelperClient(promptArgs, os.Stdout, os.Stderr)
	}
	if len(args) < 2 {
		return false, 0
	}
	target, rest, ok := parseLeadingGlobalFlags(args[1:])
	if !ok {
		fmt.Fprintln(os.Stderr, "kong: -S/--server requires a host label or endpoint")
		return true, 2
	}
	if len(rest) == 0 || !isCLIGroup(rest[0]) {
		return false, 0
	}

	switch rest[0] {
	case "__internal":
		return true, dispatchInternalGroup(rest[1:])
	case "server":
		return true, dispatchServerGroup(target, rest[1:])
	case "api":
		return true, dispatchAPIGroup(target, rest[1:])
	case "plugin":
		return true, dispatchPluginGroup(target, rest[1:])
	case "hosts":
		return true, dispatchHostsGroup(target, rest[1:])
	case "login-server":
		return true, runLoginServerCommand(rest[1:])
	case "relay":
		return true, dispatchRelayGroup(rest[1:])
	case "update":
		return true, dispatchUpdateGroup(target, rest[1:])
	case "state":
		return true, dispatchStateGroup(rest[1:])
	case "inspect":
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := agentinspect.Run(ctx, rest[1:]); err != nil {
			if errors.Is(err, agentinspect.ErrUsage) {
				return true, 2
			}
			fmt.Fprintf(os.Stderr, "kong inspect: %v\n", err)
			return true, 1
		}
		return true, 0
	case "creation":
		if err := creation.RunCLI(context.Background(), rest[1:]); err != nil {
			if errors.Is(err, creation.ErrCLIUsage) {
				return true, 2
			}
			fmt.Fprintf(os.Stderr, "kong creation: %v\n", err)
			return true, 1
		}
		return true, 0
	default:
		return false, 0
	}
}

func effectiveServerSelector(stateDir, explicitSelector string) string {
	if sel := strings.TrimSpace(explicitSelector); sel != "" {
		return sel
	}
	if strings.TrimSpace(stateDir) != "" {
		return ""
	}
	envSrv := strings.TrimSpace(os.Getenv("KONG_SERVER"))
	if !kongd.ShouldUseEnvServerSelector(envSrv) {
		return ""
	}
	return envSrv
}

func buildClientOptionsForCandidate(resolvedLocal kongd.Config, selector string, cand kongd.HostCandidate) (kongd.ClientOptions, error) {
	endpoint := strings.TrimSpace(cand.Endpoint)
	if endpoint == "" {
		endpoint = selector
	}
	isLocalUnix := strings.HasPrefix(endpoint, "unix://")
	cfg := kongd.Config{
		StateDir: resolvedLocal.StateDir,
		Endpoint: endpoint,
		StageBin: isLocalUnix && endpoint == resolvedLocal.Endpoint,
	}
	if isLocalUnix {
		if sockPath, pErr := kongd.ParseUnixEndpoint(endpoint); pErr == nil {
			cfg.SocketPath = sockPath
		}
	}
	var askpass sshaskpass.PromptHandler
	if strings.HasPrefix(endpoint, "ssh://") {
		askpass = cliTTYAskpassHandler()
	}
	opts := kongd.ClientOptions{
		Config:          cfg,
		Endpoint:        endpoint,
		HostLabel:       selector,
		TLSFingerprint:  cand.TLSFingerprint,
		IrohRelayURL:    cand.IrohRelayURL,
		IrohDirectAddrs: append([]string(nil), cand.IrohDirectAddrs...),
		SSHAgent:        cand.SSHAgent,
		AskpassHandler:  askpass,
		ClientLabel:     "kong-cli",
		ClientKind:      "cli",
		BearerToken:     cand.Token,
		AutoStart:       isLocalUnix && endpoint == resolvedLocal.Endpoint,
	}
	return configureP2PClientOptions(opts, resolvedLocal, selector, defaultP2PClientDependencies())
}

func resolveClientCandidates(stateDir, serverSelector string) ([]kongd.ClientOptions, error) {
	resolvedLocal, err := kongd.ResolveConfig(kongd.Config{StateDir: stateDir, StageBin: true})
	if err != nil {
		return nil, err
	}
	selector := effectiveServerSelector(stateDir, serverSelector)
	if selector == "" || strings.EqualFold(selector, "local") {
		return []kongd.ClientOptions{{
			Config:      resolvedLocal,
			Endpoint:    resolvedLocal.Endpoint,
			ClientLabel: "kong-cli",
			ClientKind:  "cli",
			AutoStart:   true,
		}}, nil
	}
	candidates, resolveErr := kongd.ResolveHostCandidates(resolvedLocal.StateDir, selector)
	if resolveErr != nil {
		return nil, resolveErr
	}
	if len(candidates) == 0 {
		candidates = []kongd.HostCandidate{{Endpoint: selector}}
	}
	out := make([]kongd.ClientOptions, 0, len(candidates))
	var firstErr error
	for _, cand := range candidates {
		opts, cErr := buildClientOptionsForCandidate(resolvedLocal, selector, cand)
		if cErr != nil {
			if firstErr == nil {
				firstErr = cErr
			}
			continue
		}
		out = append(out, opts)
	}
	if len(out) == 0 {
		if firstErr != nil {
			return nil, firstErr
		}
		return nil, fmt.Errorf("no usable endpoints for %q", selector)
	}
	return out, nil
}

func resolveClientOptions(stateDir, serverSelector string) (kongd.ClientOptions, error) {
	candidates, err := resolveClientCandidates(stateDir, serverSelector)
	if err != nil {
		return kongd.ClientOptions{}, err
	}
	return candidates[0], nil
}

// connectControlCandidates dials each resolved candidate in preference order
// (LAN -> Tailscale -> Iroh P2P -> Relay -> SSH) and returns the first live control client.
func connectControlCandidates(ctx context.Context, candidates []kongd.ClientOptions) (*kongd.Client, kongd.ClientOptions, error) {
	if len(candidates) == 0 {
		return nil, kongd.ClientOptions{}, fmt.Errorf("no target endpoints configured")
	}
	var lastErr error
	for i, opts := range candidates {
		attCtx := ctx
		var cancel context.CancelFunc
		if len(candidates) > 1 && i < len(candidates)-1 {
			perTimeout := 3 * time.Second
			if strings.HasPrefix(opts.Endpoint, "p2p://") {
				perTimeout = 8 * time.Second
			} else if strings.HasPrefix(opts.Endpoint, "relay://") {
				perTimeout = 6 * time.Second
			}
			attCtx, cancel = context.WithTimeout(ctx, perTimeout)
		}
		c, err := kongd.ConnectControl(attCtx, opts)
		if cancel != nil {
			cancel()
		}
		if err == nil {
			return c, opts, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	return nil, candidates[0], lastErr
}

func dispatchServerGroup(target cliTarget, args []string) int {
	if len(args) == 0 {
		printServerUsage(os.Stderr)
		return 2
	}
	switch args[0] {
	case "run":
		return runServerCommand(args[1:])
	case "start":
		return startServerCommand(args[1:])
	case "status":
		return statusServerCommand(target, args[1:])
	case "p2p":
		return p2pServerCommand(target, args[1:])
	case "stop":
		return stopServerCommand(args[1:])
	case "reload":
		return callControlJSON(target, "server.config_reload", nil, args[1:])
	case "install":
		return installServerCommand(args[1:])
	case "-h", "--help", "help":
		printServerUsage(os.Stdout)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown server subcommand %q\n\n", args[0])
		printServerUsage(os.Stderr)
		return 2
	}
}

func printServerUsage(w io.Writer) {
	fmt.Fprintln(w, "Manage the persistent Kong server, remote hosts, API, and Go/moejs plugins")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  Kong [-S <host|endpoint>] server  <run|start|status|p2p|stop|reload|install> [flags]")
	fmt.Fprintln(w, "  Kong [-S <host|endpoint>] hosts   <list|add|remove|check> [flags]")
	fmt.Fprintln(w, "  Kong [-S <host|endpoint>] plugin  <list|reload> [flags]")
	fmt.Fprintln(w, "  Kong [-S <host|endpoint>] api     <list|call|llms> [flags]")
	fmt.Fprintln(w, "  Kong login-server [flags]")
	fmt.Fprintln(w, "  Kong creation <pack-source|bootstrap|toolchain-setup|verify-and-build|status> [flags]")
	fmt.Fprintln(w, "  Kong inspect  <status|config|store|logs> [flags]")
}

func runServerCommand(args []string) int {
	fs := flag.NewFlagSet("server run", flag.ContinueOnError)
	listen := fs.String("listen", "", "primary unix socket endpoint")
	stateDir := fs.String("state-dir", "", "persistent state directory")
	exitEmpty := fs.Bool("exit-empty", false, "exit when all clients disconnect")
	allowAnon := fs.Bool("allow-anonymous", false, "allow anonymous connections on extra TCP listeners")
	tailscaledSock := fs.String("tailscaled-socket", "", "override host tailscaled Unix socket path")
	loginSecret := fs.String("login-server-secret", "", "shared HMAC secret for login-server:// listeners")
	loginSecretFile := fs.String("login-server-secret-file", "", "path to file containing shared HMAC secret for login-server:// listeners")
	ui := fs.Bool("ui", false, "run the hidden menu-bar UI that owns screen sharing and permission guides")
	var extra stringSliceFlag
	var originPatterns stringSliceFlag
	fs.Var(&extra, "extra-listen", "additional listener (tcp://, tailnet://, tailnet-serve://unix/..., login-server://...)")
	fs.Var(&originPatterns, "websocket-origin-pattern", "allowed Origin host glob pattern for WebSocket upgrades")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	resolvedSecret := strings.TrimSpace(*loginSecret)
	if *loginSecretFile != "" {
		b, err := os.ReadFile(*loginSecretFile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "read --login-server-secret-file: %v\n", err)
			return 2
		}
		resolvedSecret = strings.TrimSpace(string(b))
	}

	cfg := kongd.Config{
		StateDir:                *stateDir,
		ExtraListeners:          extra,
		WebSocketOriginPatterns: originPatterns,
		AllowAnonymous:          *allowAnon,
		ExitEmpty:               *exitEmpty,
		TailscaledSocket:        *tailscaledSock,
		LoginServerSecret:       resolvedSecret,
		RemoteHostFactory:          remotehostsvc.New,
	}
	if *listen != "" {
		sockPath, err := kongd.ParseUnixEndpoint(*listen)
		if err != nil {
			fmt.Fprintf(os.Stderr, "invalid --listen %q: %v\n", *listen, err)
			return 2
		}
		cfg.SocketPath = sockPath
		cfg.Endpoint = *listen
	}

	var srv *kongd.Server
	uiOptions := serverui.Options{
		OnStopAll: func() {
			if srv != nil {
				srv.RemoteHostStopAll()
			}
		},
		OnQuit: func() {
			if srv != nil {
				srv.Shutdown()
			}
			serverui.Quit()
		},
		OnReady: func() {
			if srv != nil {
				srv.SetRemoteHostIndicatorReady(true)
			}
		},
	}
	if *ui {
		cfg.ServerUI = true
		cfg.RemoteHostEnv = &kongd.RemoteHostEnvironment{
			Indicator: serverui.NewIndicator(uiOptions),
			Confirmer: serverui.Confirmer{},
			ScreenLocked: func() bool {
				locked, _ := remotehostsvc.Security()
				return locked
			},
			SecureInput: func() bool {
				_, secure := remotehostsvc.Security()
				return secure
			},
		}
	}

	srv, err := kongd.NewServer(cfg, log.New(os.Stderr, "", log.LstdFlags))
	if err != nil {
		fmt.Fprintf(os.Stderr, "init server: %v\n", err)
		return 1
	}
	if *ui {
		// The event loop may already be live when a second endpoint starts, so
		// report readiness synchronously as well as from OnReady.
		if serverui.Ready() {
			srv.SetRemoteHostIndicatorReady(true)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		runErr := make(chan error, 1)
		go func() {
			runErr <- srv.Run(ctx)
			cancel()
			serverui.Quit()
		}()
		if err := serverui.Run(ctx, uiOptions); err != nil {
			// No usable GUI session: keep serving terminals and agents
			// headless. Desktop sharing stays unavailable until the helper can
			// show its local indicator.
			fmt.Fprintf(os.Stderr, "server ui unavailable, continuing headless: %v\n", err)
			srv.SetRemoteHostIndicatorReady(false)
			if err := <-runErr; err != nil {
				fmt.Fprintf(os.Stderr, "server error: %v\n", err)
				return 1
			}
			return 0
		}
		srv.Shutdown()
		cancel()
		if err := <-runErr; err != nil {
			fmt.Fprintf(os.Stderr, "server error: %v\n", err)
			return 1
		}
		return 0
	}
	if err := srv.Run(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		return 1
	}
	return 0
}

func parseStartServerArgs(args []string) (kongd.Config, bool, int) {
	fs := flag.NewFlagSet("server start", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "persistent state directory")
	exitEmpty := fs.Bool("exit-empty", false, "exit when all clients disconnect")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return kongd.Config{}, false, 2
	}
	return kongd.Config{
		StateDir:  *stateDir,
		StageBin:  true,
		ExitEmpty: *exitEmpty,
		// The user's own daemon self-heals after crashes; isolated
		// state dirs (tests, experiments) stay plain processes.
		KeepAlive: !kongd.IsIsolatedStateDir(*stateDir),
	}, *jsonOut, 0
}

func startServerCommand(args []string) int {
	cfg, jsonOut, code := parseStartServerArgs(args)
	if code != 0 {
		return code
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := kongd.Start(ctx, cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "start failed: %v\n", err)
		return 1
	}
	if jsonOut {
		_ = json.NewEncoder(os.Stdout).Encode(res)
		return 0
	}
	if res.Adopted {
		fmt.Printf("Kong server already running (pid=%d, instance=%s, endpoint=%s)\n",
			res.Status.PID, res.Status.InstanceID, res.Status.Endpoint)
	} else {
		fmt.Printf("Started Kong server (pid=%d, instance=%s, endpoint=%s)\n",
			res.Status.PID, res.Status.InstanceID, res.Status.Endpoint)
	}
	return 0
}

func statusServerCommand(target cliTarget, args []string) int {
	fs := flag.NewFlagSet("server status", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "persistent state directory")
	serverFlag := fs.String("server", target.serverSelector, "target host label or endpoint")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if sel := effectiveServerSelector(*stateDir, *serverFlag); sel != "" && !strings.EqualFold(sel, "local") && !strings.HasPrefix(sel, "unix://") {
		candidates, err := resolveClientCandidates(*stateDir, sel)
		if err != nil {
			fmt.Fprintf(os.Stderr, "resolve target: %v\n", err)
			return 1
		}
		c, opts, err := connectControlCandidates(ctx, candidates)
		if err != nil {
			if *jsonOut {
				_ = json.NewEncoder(os.Stdout).Encode(kongd.ServerStatus{Running: false, Endpoint: opts.Endpoint})
			} else {
				fmt.Printf("Kong remote server unreachable (%s): %v\n", opts.Endpoint, err)
			}
			return 1
		}
		defer c.Close(ctx)
		st, err := c.ServerStatus(ctx)
		if err != nil {
			fmt.Fprintf(os.Stderr, "status failed: %v\n", err)
			return 1
		}
		if *jsonOut {
			_ = json.NewEncoder(os.Stdout).Encode(st)
			return 0
		}
		fmt.Printf("Kong server is running\n  host_id: %s\n  pid: %d\n  instance_id: %s\n  endpoint: %s\n  clients: %d\n  state_rev: %d\n  moejs_plugins: %d\n",
			st.HostID, st.PID, st.InstanceID, opts.Endpoint, st.ClientCount, st.StateRevision, st.Config.PluginCount)
		return 0
	}

	st, err := kongd.Status(ctx, kongd.Config{StateDir: *stateDir})
	if *jsonOut {
		_ = json.NewEncoder(os.Stdout).Encode(st)
		if err != nil {
			return 1
		}
		return 0
	}
	if err != nil || !st.Running {
		fmt.Printf("Kong server is stopped (%s)\n", st.SocketPath)
		return 1
	}
	fmt.Printf("Kong server is running\n  host_id: %s\n  pid: %d\n  instance_id: %s\n  endpoint: %s\n  clients: %d\n  state_rev: %d\n  moejs_plugins: %d\n",
		st.HostID, st.PID, st.InstanceID, st.Endpoint, st.ClientCount, st.StateRevision, st.Config.PluginCount)
	return 0
}

func p2pServerCommand(target cliTarget, args []string) int {
	if len(args) > 0 && args[0] == "relays" {
		return p2pRelaysCommand(target, args[1:])
	}
	fs := flag.NewFlagSet("server p2p", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "persistent state directory")
	serverFlag := fs.String("server", target.serverSelector, "target host label or endpoint")
	force := fs.Bool("force", true, "run active per-relay latency and DNS diagnostics")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	sel := effectiveServerSelector(*stateDir, *serverFlag)
	candidates, err := resolveClientCandidates(*stateDir, sel)
	if err != nil {
		fmt.Fprintf(os.Stderr, "resolve target: %v\n", err)
		return 1
	}
	c, _, err := connectControlCandidates(ctx, candidates)
	if err != nil {
		fmt.Fprintf(os.Stderr, "connect server: %v\n", err)
		return 1
	}
	defer c.Close(ctx)

	res, err := c.ProbeP2P(ctx, *force)
	if err != nil {
		fmt.Fprintf(os.Stderr, "p2p.probe failed: %v\n", err)
		return 1
	}
	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		return 0
	}

	fmt.Printf("Iroh P2P Diagnostics\n")
	fmt.Printf("  endpoint_id:      %s\n", res.IrohEndpointID)
	fmt.Printf("  home_relay:       %s (connected=%t)\n", res.IrohRelayURL, res.RelayConnected)
	if res.RelayError != "" {
		fmt.Printf("  relay_error:      %s\n", res.RelayError)
	}
	if res.ActiveProxyURL != "" {
		fmt.Printf("  relay_proxy:      %s\n", res.ActiveProxyURL)
	} else {
		fmt.Printf("  relay_proxy:      direct (OS route)\n")
	}
	fmt.Printf("  hole_punch_ready: %t (public_addrs=%d, fake_ip_tun=%t)\n", res.HolePunchReady, len(res.PublicAddrs), res.FakeIPTUNDetected)
	if len(res.PublicAddrs) > 0 {
		fmt.Printf("  public_addrs:     %s\n", strings.Join(res.PublicAddrs, ", "))
	}
	if len(res.DirectAddrs) > 0 {
		fmt.Printf("  direct_addrs:     %s\n", strings.Join(res.DirectAddrs, ", "))
	}
	if len(res.Warnings) > 0 {
		fmt.Printf("  warnings:         %s\n", strings.Join(res.Warnings, ", "))
	}
	if len(res.RelayProbes) > 0 {
		fmt.Printf("  relay_probes:\n")
		for _, pr := range res.RelayProbes {
			tags := ""
			if pr.FakeIP {
				tags += " [FAKE-IP]"
			}
			if pr.ResolvedIP != "" {
				tags += " ip=" + pr.ResolvedIP
			}
			if pr.Reachable {
				fmt.Printf("    - %s: %dms%s\n", pr.URL, pr.RTTMs, tags)
			} else {
				fmt.Printf("    - %s: UNREACHABLE (%s)%s\n", pr.URL, pr.Error, tags)
			}
		}
	}
	return 0
}

func p2pRelaysCommand(target cliTarget, args []string) int {
	action := "list"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action = args[0]
		rest = args[1:]
	}
	fs := flag.NewFlagSet("server p2p relays "+action, flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "persistent state directory")
	serverFlag := fs.String("server", target.serverSelector, "target host label or endpoint")
	nameFlag := fs.String("name", "", "friendly alias for relay (for add)")
	tokenFlag := fs.String("token", "", "optional shared_token for relay auth (for add)")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(rest); err != nil {
		return 2
	}
	pos := fs.Args()

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	sel := effectiveServerSelector(*stateDir, *serverFlag)
	candidates, err := resolveClientCandidates(*stateDir, sel)
	if err != nil {
		fmt.Fprintf(os.Stderr, "resolve target: %v\n", err)
		return 1
	}
	c, _, err := connectControlCandidates(ctx, candidates)
	if err != nil {
		fmt.Fprintf(os.Stderr, "connect server: %v\n", err)
		return 1
	}
	defer c.Close(ctx)

	st, err := c.ServerStatus(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "server status failed: %v\n", err)
		return 1
	}
	relays, _, err := kongd.NormalizeCustomIrohRelays(st.Settings.IrohRelays, st.Settings.IrohRelayURL)
	if err != nil {
		fmt.Fprintf(os.Stderr, "normalize relays: %v\n", err)
		return 1
	}

	switch action {
	case "list":
		if *jsonOut {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(map[string]any{
				"relays":                 relays,
				"disable_default_relays": st.Settings.IrohDisableDefaultRelays,
			})
			return 0
		}
		if len(relays) == 0 {
			fmt.Println("No personal Iroh relays configured (using default global relays).")
			return 0
		}
		for _, r := range relays {
			state := "on"
			if !r.Enabled {
				state = "off"
			}
			label := r.Name
			if label == "" {
				label = kongd.FormatIrohRelayHost(r.URL)
			}
			tokBadge := ""
			if strings.TrimSpace(r.Token) != "" {
				tokBadge = " [token]"
			}
			fmt.Printf("  [%s] %s  %s%s  (id=%s)\n", state, label, r.URL, tokBadge, r.ID)
		}
		fmt.Printf("  merge_global: %t\n", !st.Settings.IrohDisableDefaultRelays)
		return 0
	case "add":
		if len(pos) == 0 {
			fmt.Fprintln(os.Stderr, "usage: kong server p2p relays add [--name <alias>] [--token <secret>] <https://relay:port/>")
			return 2
		}
		normURL, vErr := kongd.ValidateIrohRelayURL(pos[0])
		if vErr != nil {
			fmt.Fprintf(os.Stderr, "invalid relay URL: %v\n", vErr)
			return 2
		}
		name := strings.TrimSpace(*nameFlag)
		token := strings.TrimSpace(*tokenFlag)
		updated := false
		for i := range relays {
			if kongd.FormatIrohRelayHost(relays[i].URL) == kongd.FormatIrohRelayHost(normURL) {
				relays[i].URL = normURL
				if name != "" {
					relays[i].Name = name
				}
				if token != "" {
					relays[i].Token = token
				}
				relays[i].Enabled = true
				updated = true
				break
			}
		}
		if !updated {
			relays = append(relays, kongd.CustomIrohRelay{Name: name, URL: normURL, Token: token, Enabled: true})
		}
	case "remove", "rm", "delete":
		if len(pos) == 0 {
			fmt.Fprintln(os.Stderr, "usage: kong server p2p relays remove <id|url|name>")
			return 2
		}
		targetKey := strings.TrimSpace(pos[0])
		next := make([]kongd.CustomIrohRelay, 0, len(relays))
		for _, r := range relays {
			if r.ID == targetKey || strings.EqualFold(r.Name, targetKey) || r.URL == targetKey ||
				kongd.FormatIrohRelayHost(r.URL) == kongd.FormatIrohRelayHost(targetKey) {
				continue
			}
			next = append(next, r)
		}
		relays = next
		if len(relays) == 0 {
			st.Settings.IrohDisableDefaultRelays = false
		}
	case "enable", "disable":
		if len(pos) == 0 {
			fmt.Fprintf(os.Stderr, "usage: kong server p2p relays %s <id|url|name>\n", action)
			return 2
		}
		targetKey := strings.TrimSpace(pos[0])
		want := action == "enable"
		found := false
		for i := range relays {
			if relays[i].ID == targetKey || strings.EqualFold(relays[i].Name, targetKey) || relays[i].URL == targetKey ||
				kongd.FormatIrohRelayHost(relays[i].URL) == kongd.FormatIrohRelayHost(targetKey) {
				relays[i].Enabled = want
				found = true
			}
		}
		if !found {
			fmt.Fprintf(os.Stderr, "relay %q not found\n", targetKey)
			return 1
		}
	case "merge-global":
		if len(pos) == 0 {
			fmt.Fprintln(os.Stderr, "usage: kong server p2p relays merge-global <true|false>")
			return 2
		}
		switch strings.ToLower(strings.TrimSpace(pos[0])) {
		case "true", "on", "1", "yes":
			st.Settings.IrohDisableDefaultRelays = false
		case "false", "off", "0", "no":
			st.Settings.IrohDisableDefaultRelays = true
		default:
			fmt.Fprintf(os.Stderr, "invalid boolean %q\n", pos[0])
			return 2
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown relays action %q (expected list|add|remove|enable|disable|merge-global)\n", action)
		return 2
	}

	norm, csv, nErr := kongd.NormalizeCustomIrohRelays(relays, "")
	if nErr != nil {
		fmt.Fprintf(os.Stderr, "validate relays: %v\n", nErr)
		return 1
	}
	nextSettings := st.Settings
	nextSettings.IrohRelays = norm
	nextSettings.IrohRelayURL = csv
	updatedSt, uErr := c.UpdateSettings(ctx, nextSettings)
	if uErr != nil {
		fmt.Fprintf(os.Stderr, "update settings failed: %v\n", uErr)
		return 1
	}
	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"relays":                 updatedSt.Settings.IrohRelays,
			"iroh_relay_url":         updatedSt.Settings.IrohRelayURL,
			"disable_default_relays": updatedSt.Settings.IrohDisableDefaultRelays,
		})
		return 0
	}
	fmt.Printf("Updated personal Iroh relays (%d configured, active=%q, merge_global=%t)\n",
		len(updatedSt.Settings.IrohRelays), updatedSt.Settings.IrohRelayURL, !updatedSt.Settings.IrohDisableDefaultRelays)
	return 0
}

func stopServerCommand(args []string) int {
	fs := flag.NewFlagSet("server stop", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "persistent state directory")
	ifIdle := fs.Bool("if-idle", false, "stop only when no active clients remain")
	force := fs.Bool("force", false, "stop even while sessions have running turns")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cfg := kongd.Config{StateDir: *stateDir}
	if !*force {
		if st, err := kongd.Status(ctx, cfg); err == nil && st.ActiveTurns > 0 {
			// A deliberate stop must never cut live sessions silently: ask
			// once more, and in scripts require the explicit flag.
			interactive := false
			if fi, statErr := os.Stdin.Stat(); statErr == nil {
				interactive = fi.Mode()&os.ModeCharDevice != 0
			}
			if !interactive {
				fmt.Fprintf(os.Stderr, "Kong Server has %d active turn(s). Stopping would interrupt them; re-run with --force to confirm.\n", st.ActiveTurns)
				return 1
			}
			fmt.Printf("Kong Server has %d active turn(s). Stopping now will interrupt them.\nStop anyway? [y/N] ", st.ActiveTurns)
			line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
			switch strings.ToLower(strings.TrimSpace(line)) {
			case "y", "yes":
				*force = true
			default:
				fmt.Println("Aborted; Kong Server keeps running.")
				return 1
			}
		}
	}

	if err := kongd.Stop(ctx, cfg, kongd.StopOptions{IfIdle: *ifIdle, Force: *force}); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			fmt.Fprintln(os.Stderr, "stop timed out")
			return 1
		}
		fmt.Fprintf(os.Stderr, "stop failed: %v\n", err)
		return 1
	}
	fmt.Println("Kong server stopped")
	return 0
}

func dispatchHostsGroup(target cliTarget, args []string) int {
	if len(args) == 0 {
		printHostsUsage(os.Stderr)
		return 2
	}
	switch args[0] {
	case "list", "ls":
		return hostsListCommand(target, args[1:])
	case "add", "put":
		return hostsAddCommand(target, args[1:])
	case "remove", "rm", "delete":
		return hostsRemoveCommand(target, args[1:])
	case "check", "ping":
		return hostsCheckCommand(target, args[1:])
	case "-h", "--help", "help":
		printHostsUsage(os.Stdout)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown hosts subcommand %q\n\n", args[0])
		printHostsUsage(os.Stderr)
		return 2
	}
}

func printHostsUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  Kong hosts list   [--json] [--state-dir DIR]")
	fmt.Fprintln(w, "  Kong hosts add    [--id ID] [--label LABEL] [--token TOKEN] [--host-id HID] [--ssh-agent PATH] [--disabled] [--json] [--state-dir DIR] <endpoint...>")
	fmt.Fprintln(w, "  Kong hosts remove [--json] [--state-dir DIR] <id|label>")
	fmt.Fprintln(w, "  Kong hosts check  [--json] [--state-dir DIR] [id|label|endpoint]")
}

func hostsListCommand(target cliTarget, args []string) int {
	fs := flag.NewFlagSet("hosts list", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "persistent state directory")
	serverFlag := fs.String("server", target.serverSelector, "target server")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	candidates, err := resolveClientCandidates(*stateDir, *serverFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "resolve target: %v\n", err)
		return 1
	}
	c, _, err := connectControlCandidates(ctx, candidates)
	if err != nil {
		fmt.Fprintf(os.Stderr, "connect failed: %v\n", err)
		return 1
	}
	defer c.Close(ctx)
	out, err := c.ListHosts(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "hosts list: %v\n", err)
		return 1
	}
	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(out)
		return 0
	}
	if len(out.Hosts) == 0 {
		fmt.Println("No remote hosts configured.")
		return 0
	}
	for _, h := range out.Hosts {
		state := "enabled"
		if h.Disabled {
			state = "disabled"
		}
		ep := strings.Join(h.Endpoints, ",")
		fmt.Printf("%-24s  %-18s  %-36s  [%s, %s]\n", h.ID, h.Label, ep, h.Source, state)
	}
	return 0
}

func hostsAddCommand(target cliTarget, args []string) int {
	fs := flag.NewFlagSet("hosts add", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "persistent state directory")
	serverFlag := fs.String("server", target.serverSelector, "target server")
	id := fs.String("id", "", "explicit host ID")
	label := fs.String("label", "", "display label")
	var endpointsFlag stringSliceFlag
	fs.Var(&endpointsFlag, "endpoint", "remote endpoint URL (repeatable)")
	token := fs.String("token", "", "bearer token for paired endpoints")
	hostID := fs.String("host-id", "", "expected server host_id")
	sshAgent := fs.String("ssh-agent", "", "SSH agent socket path or mode")
	disabled := fs.Bool("disabled", false, "save host as disabled")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	endpoints := append([]string(nil), endpointsFlag...)
	for _, pos := range fs.Args() {
		if trimmed := strings.TrimSpace(pos); trimmed != "" {
			endpoints = append(endpoints, trimmed)
		}
	}
	if len(endpoints) == 0 {
		printHostsUsage(os.Stderr)
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	opts, err := resolveClientOptions(*stateDir, *serverFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "resolve target: %v\n", err)
		return 1
	}
	c, err := kongd.ConnectControl(ctx, opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "connect failed: %v\n", err)
		return 1
	}
	defer c.Close(ctx)
	out, err := c.PutHost(ctx, kongd.HostRecord{
		ID:        *id,
		Label:     *label,
		Endpoints: endpoints,
		Token:     *token,
		HostID:    *hostID,
		SSHAgent:  *sshAgent,
		Disabled:  *disabled,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "hosts add: %v\n", err)
		return 1
	}
	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(out.Host)
		return 0
	}
	fmt.Printf("Saved host %s (%s -> %s)\n", out.Host.ID, out.Host.Label, strings.Join(out.Host.Endpoints, ", "))
	return 0
}

func hostsRemoveCommand(target cliTarget, args []string) int {
	fs := flag.NewFlagSet("hosts remove", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "persistent state directory")
	serverFlag := fs.String("server", target.serverSelector, "target server")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil || fs.NArg() < 1 {
		printHostsUsage(os.Stderr)
		return 2
	}
	selector := strings.TrimSpace(fs.Arg(0))

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	opts, err := resolveClientOptions(*stateDir, *serverFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "resolve target: %v\n", err)
		return 1
	}
	c, err := kongd.ConnectControl(ctx, opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "connect failed: %v\n", err)
		return 1
	}
	defer c.Close(ctx)

	removeID := selector
	removeLabel := selector
	if list, lErr := c.ListHosts(ctx); lErr == nil {
		for _, h := range list.Hosts {
			if h.ID == selector || strings.EqualFold(h.Label, selector) || slices.Contains(h.Endpoints, selector) {
				removeID = h.ID
				removeLabel = ""
				break
			}
		}
	}
	out, err := c.RemoveHost(ctx, removeID, removeLabel)
	if err != nil {
		fmt.Fprintf(os.Stderr, "hosts remove: %v\n", err)
		return 1
	}
	if *jsonOut {
		_ = json.NewEncoder(os.Stdout).Encode(out)
		return 0
	}
	if !out.Removed {
		fmt.Fprintf(os.Stderr, "host %q not found\n", selector)
		return 1
	}
	fmt.Printf("Removed host %s\n", selector)
	return 0
}

type hostCheckResult struct {
	ID         string `json:"id,omitempty"`
	Label      string `json:"label,omitempty"`
	Endpoint   string `json:"endpoint"`
	Reachable  bool   `json:"reachable"`
	RTTMs      int64  `json:"rtt_ms"`
	HostID     string `json:"host_id,omitempty"`
	InstanceID string `json:"instance_id,omitempty"`
	Admission  string `json:"admission,omitempty"`
	Error      string `json:"error,omitempty"`
}

func hostsCheckCommand(target cliTarget, args []string) int {
	fs := flag.NewFlagSet("hosts check", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "persistent state directory")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	resolvedLocal, err := kongd.ResolveConfig(kongd.Config{StateDir: *stateDir, StageBin: true})
	if err != nil {
		fmt.Fprintf(os.Stderr, "resolve config: %v\n", err)
		return 1
	}
	records, _ := kongd.LoadEffectiveHostRecords(resolvedLocal.StateDir, true)

	var targets []kongd.HostRecord
	if fs.NArg() > 0 {
		sel := strings.TrimSpace(fs.Arg(0))
		matched := false
		for _, r := range records {
			if r.ID == sel || strings.EqualFold(r.Label, sel) || slices.Contains(r.Endpoints, sel) {
				targets = append(targets, r)
				matched = true
				break
			}
		}
		if !matched {
			targets = append(targets, kongd.HostRecord{Label: sel, Endpoints: []string{sel}})
		}
	} else if target.serverSelector != "" {
		endpoint, token, sshAgent, rErr := kongd.ResolveHostSelector(resolvedLocal.StateDir, target.serverSelector)
		if rErr != nil {
			fmt.Fprintf(os.Stderr, "%v\n", rErr)
			return 1
		}
		if endpoint == "" {
			endpoint = target.serverSelector
		}
		targets = append(targets, kongd.HostRecord{Label: target.serverSelector, Endpoints: []string{endpoint}, Token: token, SSHAgent: sshAgent})
	} else {
		targets = records
	}

	var results []hostCheckResult
	anyFailed := false
	for _, h := range targets {
		if len(h.Endpoints) == 0 {
			continue
		}
		ep := h.Endpoints[0]
		start := time.Now()
		res := hostCheckResult{
			ID:       h.ID,
			Label:    h.Label,
			Endpoint: ep,
		}
		timeout := 5 * time.Second
		var askpass sshaskpass.PromptHandler
		if strings.HasPrefix(ep, "ssh://") {
			timeout = 12 * time.Second
			askpass = cliTTYAskpassHandler()
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		c, err := kongd.ConnectControl(ctx, kongd.ClientOptions{
			Config:         kongd.Config{StateDir: resolvedLocal.StateDir},
			Endpoint:       ep,
			HostLabel:      h.Label,
			SSHAgent:       h.SSHAgent,
			AskpassHandler: askpass,
			ClientLabel:    "kong-hosts-check",
			ClientKind:     "cli",
			BearerToken:    h.Token,
			AutoStart:      false,
		})
		if err != nil {
			cancel()
			res.RTTMs = time.Since(start).Milliseconds()
			res.Error = err.Error()
			anyFailed = true
			results = append(results, res)
			continue
		}
		st, err := c.ServerStatus(ctx)
		c.Close(ctx)
		cancel()
		res.RTTMs = time.Since(start).Milliseconds()
		if err != nil {
			res.Error = err.Error()
			anyFailed = true
		} else {
			res.Reachable = true
			res.HostID = st.HostID
			res.InstanceID = st.InstanceID
			if st.You != nil {
				res.Admission = st.You.Admission
			}
		}
		results = append(results, res)
	}

	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(results)
	} else if len(results) == 0 {
		fmt.Println("No hosts to check.")
	} else {
		for _, r := range results {
			if r.Reachable {
				fmt.Printf("OK    %-20s  %-34s  %4dms  host_id=%s  admission=%s\n", r.Label, r.Endpoint, r.RTTMs, r.HostID, r.Admission)
			} else {
				fmt.Printf("FAIL  %-20s  %-34s  %4dms  %s\n", r.Label, r.Endpoint, r.RTTMs, r.Error)
			}
		}
	}
	if anyFailed {
		return 1
	}
	return 0
}

func dispatchPluginGroup(target cliTarget, args []string) int {
	return dispatchPluginSubcommands(target, args)
}

func dispatchAPIGroup(target cliTarget, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Usage: Kong api <list|call|llms> [args]")
		return 2
	}
	switch args[0] {
	case "list":
		return callControlJSON(target, "help.all", nil, args[1:])
	case "call":
		fs := flag.NewFlagSet("api call", flag.ContinueOnError)
		stateDir := fs.String("state-dir", "", "state dir")
		serverFlag := fs.String("server", target.serverSelector, "target host label or endpoint")
		input := fs.String("input", "", "JSON payload")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() < 1 {
			fmt.Fprintln(os.Stderr, "Usage: Kong [-S <host>] api call [--input JSON] <method>")
			return 2
		}
		method := fs.Arg(0)
		var raw json.RawMessage
		if *input != "" {
			raw = json.RawMessage(*input)
		}
		return callControlWithTarget(*stateDir, *serverFlag, method, raw)
	case "llms":
		fs := flag.NewFlagSet("api llms", flag.ContinueOnError)
		stateDir := fs.String("state-dir", "", "state dir")
		serverFlag := fs.String("server", target.serverSelector, "target host label or endpoint")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		opts, err := resolveClientOptions(*stateDir, *serverFlag)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		if opts.AutoStart {
			if _, err := kongd.Start(ctx, opts.Config); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
		}
		var hc *http.Client
		var baseURL string
		if strings.HasPrefix(opts.Endpoint, "ssh://") {
			c, cErr := kongd.ConnectControl(ctx, opts)
			if cErr != nil {
				fmt.Fprintln(os.Stderr, cErr)
				return 1
			}
			defer c.Close(ctx)
			hc, baseURL = c.HTTPClient(4 * time.Second)
		} else {
			hc, baseURL, err = kongd.HTTPClientForOptions(opts, 4*time.Second)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/llms.txt", nil)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if opts.BearerToken != "" {
			req.Header.Set("Authorization", "Bearer "+opts.BearerToken)
		}
		resp, err := hc.Do(req)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		defer resp.Body.Close()
		_, _ = io.Copy(os.Stdout, resp.Body)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown api subcommand %q\n", args[0])
		return 2
	}
}

func callControlJSON(target cliTarget, method string, payload any, args []string) int {
	fs := flag.NewFlagSet(method, flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "persistent state directory")
	serverFlag := fs.String("server", target.serverSelector, "target host label or endpoint")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	return callControlWithTarget(*stateDir, *serverFlag, method, payload)
}

func callControlWithTarget(stateDir, serverSelector, method string, payload any) int {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	candidates, err := resolveClientCandidates(stateDir, serverSelector)
	if err != nil {
		fmt.Fprintf(os.Stderr, "resolve target: %v\n", err)
		return 1
	}
	c, _, err := connectControlCandidates(ctx, candidates)
	if err != nil {
		fmt.Fprintf(os.Stderr, "connect failed: %v\n", err)
		return 1
	}
	defer c.Close(ctx)

	raw, err := c.CallRaw(ctx, method, payload)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		return 1
	}
	var pretty any
	if json.Unmarshal(raw, &pretty) == nil {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(pretty)
	} else {
		fmt.Println(string(raw))
	}
	return 0
}

func runLoginServerCommand(args []string) int {
	fs := flag.NewFlagSet("login-server", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:8422", "HTTP listen address for the login-server gateway")
	upstream := fs.String("upstream", "", "kongd login-server endpoint (unix:///path/to.sock or tcp://127.0.0.1:port)")
	secret := fs.String("secret", "", "shared HMAC-SHA256 secret (or KONG_LOGIN_SERVER_SECRET)")
	secretFile := fs.String("secret-file", "", "path to file containing shared HMAC-SHA256 secret")
	trustedHeader := fs.String("trusted-user-header", "", "upstream SSO reverse proxy user header (e.g. X-Forwarded-Email)")
	trustedDisplay := fs.String("trusted-display-header", "", "upstream SSO reverse proxy display name header")
	var staticTokens stringSliceFlag
	fs.Var(&staticTokens, "static-token", "grant static bearer/cookie token in user=token form (repeatable)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*upstream) == "" {
		fmt.Fprintln(os.Stderr, "kong login-server: --upstream is required")
		return 2
	}

	resolvedSecret := strings.TrimSpace(*secret)
	if resolvedSecret == "" {
		resolvedSecret = strings.TrimSpace(os.Getenv(kongd.EnvLoginServerSecret))
	}
	if *secretFile != "" {
		b, err := os.ReadFile(*secretFile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "kong login-server: read --secret-file: %v\n", err)
			return 2
		}
		resolvedSecret = strings.TrimSpace(string(b))
	}

	tokMap := make(map[string]string, len(staticTokens))
	for _, entry := range staticTokens {
		parts := strings.SplitN(entry, "=", 2)
		if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
			fmt.Fprintf(os.Stderr, "kong login-server: invalid --static-token (expected user=token)\n")
			return 2
		}
		tokMap[strings.TrimSpace(parts[1])] = strings.TrimSpace(parts[0])
	}

	gw, err := kongd.NewLoginServerGateway(kongd.LoginServerGatewayOptions{
		UpstreamEndpoint:     *upstream,
		Secret:               resolvedSecret,
		StaticTokens:         tokMap,
		TrustedUserHeader:    *trustedHeader,
		TrustedDisplayHeader: *trustedDisplay,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "kong login-server: %v\n", err)
		return 1
	}

	srv := &http.Server{
		Addr:              *listen,
		Handler:           gw,
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("kong login-server listening addr=%s upstream=%s", *listen, *upstream)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(os.Stderr, "kong login-server: %v\n", err)
		return 1
	}
	return 0
}

func dispatchInternalGroup(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Usage: Kong __internal <askpass|dial-stdio|ssh-tunnel> [flags]")
		return 2
	}
	switch args[0] {
	case "resource-exec":
		return resourcediag.RunLimitedTool(args[1:], os.Stderr)
	case "resource-mark-antigravity":
		if len(args) != 2 {
			return 2
		}
		if err := resourcediag.RunAntigravityMarkerHook(args[1], os.Stdin, os.Stdout); err != nil {
			return 1
		}
		return 0
	case "askpass":
		return sshaskpass.RunHelperClient(args[1:], os.Stdout, os.Stderr)
	case "mcp-bridge":
		return runMCPBridgeCommand(args[1:])
	case "display-set-mode":
		// Short-lived helper subprocess for Snug VirtualDisplayService.runHelper:
		// applies CGDisplaySetDisplayMode outside the process owning CGVirtualDisplay.
		fs := flag.NewFlagSet("display-set-mode", flag.ContinueOnError)
		dispID := fs.Uint("display", 0, "target CGDirectDisplayID")
		width := fs.Int("width", 0, "logical width in points")
		height := fs.Int("height", 0, "logical height in points")
		hidpi := fs.Bool("hidpi", true, "enable 2x HiDPI mode")
		if err := fs.Parse(args[1:]); err != nil || *dispID == 0 || *width <= 0 || *height <= 0 {
			fmt.Fprintln(os.Stderr, "Usage: Kong __internal display-set-mode --display <id> --width <w> --height <h> [--hidpi=true]")
			return 2
		}
		svc, err := remotehost.New()
		if err != nil {
			fmt.Fprintf(os.Stderr, "display-set-mode: %v\n", err)
			return 1
		}
		defer func() { _ = svc.Close() }()
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if err := svc.SetDisplayMode(ctx, uint32(*dispID), *width, *height, *hidpi); err != nil {
			fmt.Fprintf(os.Stderr, "display-set-mode: %v\n", err)
			return 1
		}
		return 0
	case "dial-stdio":
		fs := flag.NewFlagSet("dial-stdio", flag.ContinueOnError)
		sock := fs.String("socket", "", "remote kongd unix socket path")
		if err := fs.Parse(args[1:]); err != nil || strings.TrimSpace(*sock) == "" {
			fmt.Fprintln(os.Stderr, "Usage: Kong __internal dial-stdio --socket <path>")
			return 2
		}
		if err := sshtunnel.RunDialStdio(*sock, os.Stdin, os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "dial-stdio: %v\n", err)
			return 1
		}
		return 0
	case "ssh-tunnel":
		fs := flag.NewFlagSet("ssh-tunnel", flag.ContinueOnError)
		endpoint := fs.String("endpoint", "", "ssh://[user@]host[:port]")
		sshAgent := fs.String("ssh-agent", "", "optional IdentityAgent socket")
		forceStdio := fs.Bool("force-stdio", false, "force zero-reauth dial-stdio bridge")
		if err := fs.Parse(args[1:]); err != nil || strings.TrimSpace(*endpoint) == "" {
			fmt.Fprintln(os.Stderr, "Usage: Kong __internal ssh-tunnel --endpoint <ssh://host> [--ssh-agent PATH]")
			return 2
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		tun, err := sshtunnel.Open(ctx, sshtunnel.Options{
			Endpoint:       *endpoint,
			SSHAgent:       *sshAgent,
			ForceStdioMode: *forceStdio,
			AskpassHandler: cliTTYAskpassHandler(),
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "ssh-tunnel: %v\n", err)
			return 1
		}
		defer tun.Close()
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"local_socket":  tun.LocalSocketPath(),
			"remote_socket": tun.RemoteSocketPath(),
			"host_id":       tun.RemoteHostID(),
			"mode":          tun.Mode(),
		})
		<-ctx.Done()
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown __internal subcommand %q\n", args[0])
		return 2
	}
}

func installServerCommand(args []string) int {
	fs := flag.NewFlagSet("server install", flag.ContinueOnError)
	tarball := fs.String("tarball", "", "path to offline kong-server-<ver>-<os>-<arch>.tar.gz bundle")
	version := fs.String("version", kongd.Version, "Kong server release version")
	releaseBase := fs.String("release-base-url", "", "override release download base URL")
	label := fs.String("label", "", "host label to register in local hosts store")
	sshAgent := fs.String("ssh-agent", "", "SSH agent socket path")
	noRegister := fs.Bool("no-register", false, "do not add installed host to local hosts store")
	stateDir := fs.String("state-dir", "", "local persistent state directory")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil || fs.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "Usage: Kong server install [--tarball FILE] [--version VER] [--label LABEL] [--ssh-agent PATH] [--no-register] [--json] <ssh://[user@]host[:port]>")
		return 2
	}
	endpoint := strings.TrimSpace(fs.Arg(0))
	if !strings.Contains(endpoint, "://") {
		endpoint = "ssh://" + endpoint
	}
	target, err := sshtunnel.ParseTarget(endpoint)
	if err != nil {
		fmt.Fprintf(os.Stderr, "server install: %v\n", err)
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := sshtunnel.Install(ctx, sshtunnel.InstallOptions{
		Endpoint:       endpoint,
		Version:        *version,
		TarballPath:    *tarball,
		ReleaseBaseURL: *releaseBase,
		SSHAgent:       *sshAgent,
		AskpassHandler: cliTTYAskpassHandler(),
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "server install: %v\n", err)
		return 1
	}

	if !*noRegister {
		hostLabel := strings.TrimSpace(*label)
		if hostLabel == "" {
			hostLabel = target.Host
		}
		localOpts, rErr := resolveClientOptions(*stateDir, "local")
		if rErr == nil {
			if c, cErr := kongd.ConnectControl(ctx, localOpts); cErr == nil {
				_, _ = c.PutHost(ctx, kongd.HostRecord{
					Label:     hostLabel,
					Endpoints: []string{endpoint},
					HostID:    res.HostID,
					SSHAgent:  strings.TrimSpace(*sshAgent),
				})
				c.Close(ctx)
			}
		}
	}

	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		return 0
	}
	fmt.Printf("Installed Kong server v%s on %s (%s/%s, service=%s, host_id=%s)\n",
		res.Version, res.Endpoint, res.OS, res.Arch, res.ServiceKind, res.HostID)
	return 0
}

func cliTTYAskpassHandler() sshaskpass.PromptHandler {
	if os.Getenv("KONG_CLI_BATCH") == "1" {
		return nil
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil
	}
	_ = tty.Close()

	return func(ctx context.Context, p sshaskpass.Prompt) (sshaskpass.Response, error) {
		f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
		if err != nil {
			return sshaskpass.Response{Canceled: true}, err
		}
		defer f.Close()

		if p.TouchOnly {
			fmt.Fprintf(f, "[Kong SSH %s] %s\n", p.HostLabel, p.RawPrompt)
			return sshaskpass.Response{Value: ""}, nil
		}
		fmt.Fprintf(f, "[Kong SSH %s] %s ", p.HostLabel, p.RawPrompt)
		lineCh := make(chan string, 1)
		errCh := make(chan error, 1)
		go func() {
			r := bufio.NewReader(f)
			line, rErr := r.ReadString('\n')
			if rErr != nil && len(line) == 0 {
				errCh <- rErr
				return
			}
			lineCh <- strings.TrimRight(line, "\r\n")
		}()

		select {
		case <-ctx.Done():
			return sshaskpass.Response{Canceled: true}, ctx.Err()
		case rErr := <-errCh:
			return sshaskpass.Response{Canceled: true}, rErr
		case ans := <-lineCh:
			return sshaskpass.Response{Value: ans}, nil
		}
	}
}

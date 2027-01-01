//go:build !ios && !android

package servercli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"kong/internal/agentinspect"
	"kong/internal/creation"
	"kong/internal/daemonctl"
	"kong/internal/kongd"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/lightvideo"
	"kong/internal/pathfmt"
	"kong/internal/remotehostsvc"
	"kong/internal/serverui"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/sshaskpass"
	"log"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

type stringSliceFlag []string

func (s *stringSliceFlag) String() string { return strings.Join(*s, ",") }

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
	if isCapabilityCLIDomain(cmd) {
		return true
	}
	switch cmd {
	case "server", "api", "mcp", "devices", "mesh", "relay", "inspect", "remote", "creation", "update", "state", "__internal":
		return true
	default:
		return false
	}
}

// Run dispatches server, api, devices, creation, inspect, state, and __internal CLI subcommands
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
		fmt.Fprintln(os.Stderr, "kong: -S/--server requires a device name or endpoint")
		return true, 2
	}
	if len(rest) == 0 || !isCLIGroup(rest[0]) {
		return false, 0
	}

	if isCapabilityCLIDomain(rest[0]) {
		return true, dispatchCapabilityDomainGroup(target, rest[0], rest[1:])
	}
	switch rest[0] {
	case "__internal":
		return true, dispatchInternalGroup(rest[1:])
	case "mcp":
		return true, dispatchMCPGroup(target, rest[1:])
	case "server":
		return true, dispatchServerGroup(target, rest[1:])
	case "api":
		return true, dispatchAPIGroup(target, rest[1:])
	case "devices":
		return true, dispatchDevicesGroup(target, rest[1:])
	case "mesh":
		return true, dispatchMeshGroup(target, rest[1:])
	case "relay":
		return true, dispatchRelayGroup(rest[1:])
	case "update":
		return true, dispatchUpdateGroup(target, rest[1:])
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
	case "remote":
		return true, dispatchRemoteGroup(target, rest[1:])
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
	if !daemonctl.ShouldUseEnvServerSelector(envSrv) {
		return ""
	}
	return envSrv
}

func buildClientOptionsForCandidate(resolvedLocal daemonctl.Config, selector string, cand kongd.HostCandidate) (kongrpc.ClientOptions, error) {
	endpoint := strings.TrimSpace(cand.Endpoint)
	if endpoint == "" {
		endpoint = selector
	}
	if strings.HasPrefix(endpoint, "p2p://") {
		if _, ok := kongproto.ParseP2PEndpoint(endpoint); !ok {
			return kongrpc.ClientOptions{}, fmt.Errorf("%q is not a device endpoint; update Kong on that device", endpoint)
		}
		// Another of your devices: this computer's server reaches it over its
		// own link, so the request carries this computer's device key, the
		// one in your devices (docs/specs/devices.md 3.8).
		node := strings.TrimSpace(cand.HostID)
		if rec, found, err := kongd.LookupHostRecord(resolvedLocal.StateDir, selector); err == nil && found {
			node = pathfmt.FirstNonEmptyString(rec.ID, rec.HostID, node)
		}
		if node == "" {
			return kongrpc.ClientOptions{}, fmt.Errorf("%q is not one of your devices on this computer; see kong devices", selector)
		}
		return kongrpc.ClientOptions{
			Config:      resolvedLocal,
			Endpoint:    resolvedLocal.Endpoint,
			Node:        node,
			HostLabel:   selector,
			ClientLabel: "kong-cli",
			ClientKind:  "cli",
			AutoStart:   true,
		}, nil
	}
	isLocalUnix := strings.HasPrefix(endpoint, "unix://")
	cfg := daemonctl.Config{
		StateDir: resolvedLocal.StateDir,
		Endpoint: endpoint,
		StageBin: isLocalUnix && endpoint == resolvedLocal.Endpoint,
	}
	if isLocalUnix {
		if sockPath, pErr := kongproto.ParseUnixEndpoint(endpoint); pErr == nil {
			cfg.SocketPath = sockPath
		}
	}
	var askpass sshaskpass.PromptHandler
	if strings.HasPrefix(endpoint, "ssh://") {
		askpass = cliTTYAskpassHandler()
	}
	return kongrpc.ClientOptions{
		Config:         cfg,
		Endpoint:       endpoint,
		HostLabel:      selector,
		Card:           cand.Card,
		SSHAgent:       cand.SSHAgent,
		AskpassHandler: askpass,
		ClientLabel:    "kong-cli",
		ClientKind:     "cli",
		AutoStart:      isLocalUnix && endpoint == resolvedLocal.Endpoint,
	}, nil
}

func isLocalServerSelector(stateDir, selector string) bool {
	s := strings.TrimSpace(selector)
	if s == "" || strings.EqualFold(s, "local") {
		return true
	}
	localHID, ok := kongd.LocalHostID(stateDir)
	return ok && strings.EqualFold(localHID, s)
}

func resolveClientCandidates(stateDir, serverSelector string) ([]kongrpc.ClientOptions, error) {
	resolvedLocal, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: stateDir, StageBin: true})
	if err != nil {
		return nil, err
	}
	selector := effectiveServerSelector(stateDir, serverSelector)
	if isLocalServerSelector(resolvedLocal.StateDir, selector) {
		return []kongrpc.ClientOptions{{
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
	out := make([]kongrpc.ClientOptions, 0, len(candidates))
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

func resolveClientOptions(stateDir, serverSelector string) (kongrpc.ClientOptions, error) {
	candidates, err := resolveClientCandidates(stateDir, serverSelector)
	if err != nil {
		return kongrpc.ClientOptions{}, err
	}
	return candidates[0], nil
}

// connectControlCandidates dials each resolved candidate in preference order
// (LAN -> Tailscale -> Iroh P2P -> Relay -> SSH) and returns the first live control client.
func connectControlCandidates(ctx context.Context, candidates []kongrpc.ClientOptions) (*kongrpc.Client, kongrpc.ClientOptions, error) {
	if len(candidates) == 0 {
		return nil, kongrpc.ClientOptions{}, fmt.Errorf("no target endpoints configured")
	}
	var lastErr error
	for i, opts := range candidates {
		attCtx := ctx
		var cancel context.CancelFunc
		if len(candidates) > 1 && i < len(candidates)-1 {
			perTimeout := 3 * time.Second
			if strings.HasPrefix(opts.Endpoint, "p2p://") {
				perTimeout = 8 * time.Second
			}
			attCtx, cancel = context.WithTimeout(ctx, perTimeout)
		}
		c, err := kongrpc.ConnectControl(attCtx, opts)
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
	case "memory":
		// kong server memory [profile]
		profile := len(args) > 1 && args[1] == "profile"
		if profile {
			args = args[1:]
		}
		return callControlJSON(target, "server.memory", kongrpc.ServerMemoryInput{Profile: profile}, args[1:])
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
	fmt.Fprintln(w, "Manage the persistent Kong server, your devices, and API")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  Kong [-S <device>] server  <run|start|status|memory [profile]|p2p|stop|reload|install> [flags]")
	fmt.Fprintln(w, "  Kong [-S <device>] mesh    doctor [flags]")
	fmt.Fprintln(w, "  Kong [-S <device>] api     <list|call|llms> [flags]")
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
	ui := fs.Bool("ui", false, "run the hidden menu-bar UI that owns screen sharing and permission guides")
	var extra stringSliceFlag
	var originPatterns stringSliceFlag
	fs.Var(&extra, "extra-listen", "additional listener (tcp://, tailnet://, tailnet-serve://unix/...)")
	fs.Var(&originPatterns, "websocket-origin-pattern", "allowed Origin host glob pattern for WebSocket upgrades")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	daemonctl.LiftToNormalPriority()
	ensureBundledWinHostLib()

	cfg := daemonctl.Config{
		StateDir:                *stateDir,
		ExtraListeners:          extra,
		WebSocketOriginPatterns: originPatterns,
		AllowAnonymous:          *allowAnon,
		ExitEmpty:               *exitEmpty,
		TailscaledSocket:        *tailscaledSock,
	}
	deps := kongd.ServerDeps{
		RemoteHostFactory: remotehostsvc.New,
		Videos:            lightvideo.New(remotehostsvc.NewVideoMaker),
	}
	if *listen != "" {
		sockPath, err := kongproto.ParseUnixEndpoint(*listen)
		if err != nil {
			fmt.Fprintf(os.Stderr, "invalid --listen %q: %v\n", *listen, err)
			return 2
		}
		cfg.SocketPath = sockPath
		cfg.Endpoint = *listen
	}

	var srv *kongd.Server
	var asked atomic.Bool // The user quit it from its menu.
	uiOptions := serverui.Options{
		OnStopAll: func() {
			if srv != nil {
				srv.RemoteHostStopAll()
			}
		},
		OnQuit: func() {
			asked.Store(true)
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
		deps.RemoteHostEnv = &kongproto.RemoteHostEnvironment{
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
			PasswordFor: remotehostsvc.PasswordFor,
		}
	}

	srv, err := kongd.NewServer(cfg, log.New(os.Stderr, "", log.LstdFlags), kongd.WithServerDeps(deps))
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
		code := exitCodeAfterUI(ctx, asked.Load())
		if code == exitRestart {
			srv.ShutdownWithReason(kongproto.StopReasonRestarting)
		} else {
			srv.Shutdown()
		}
		cancel()
		if err := <-runErr; err != nil {
			fmt.Fprintf(os.Stderr, "server error: %v\n", err)
			return 1
		}
		return code
	}
	if err := srv.Run(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		return 1
	}
	return 0
}

// exitRestart ends the server with the wish to be started again: launchd leaves
// a job alone that ends with 0.
const exitRestart = 75

// exitCodeAfterUI is what the server ends with once its event loop has ended.
// Quit by neither its menu nor itself, it was quit by the system, which does so
// with "Quit & Reopen" after the user allowed it to record the screen, and
// which cannot open it again with what it was started with.
func exitCodeAfterUI(ctx context.Context, asked bool) int {
	if asked || ctx.Err() != nil {
		return 0
	}
	fmt.Fprintln(os.Stderr, "server quit by the system: starting again")
	return exitRestart
}

func parseStartServerArgs(args []string) (daemonctl.Config, bool, int) {
	fs := flag.NewFlagSet("server start", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "persistent state directory")
	exitEmpty := fs.Bool("exit-empty", false, "exit when all clients disconnect")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return daemonctl.Config{}, false, 2
	}
	return daemonctl.Config{
		StateDir:  *stateDir,
		StageBin:  true,
		ExitEmpty: *exitEmpty,
		// The user's own daemon self-heals after crashes; isolated
		// state dirs (tests, experiments) stay plain processes.
		KeepAlive: !pathfmt.IsIsolatedStateDir(*stateDir),
	}, *jsonOut, 0
}

func startServerCommand(args []string) int {
	cfg, jsonOut, code := parseStartServerArgs(args)
	if code != 0 {
		return code
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := daemonctl.Start(ctx, cfg)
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
	if sel := effectiveServerSelector(*stateDir, *serverFlag); !isLocalServerSelector(*stateDir, sel) && !strings.HasPrefix(sel, "unix://") {
		candidates, err := resolveClientCandidates(*stateDir, sel)
		if err != nil {
			fmt.Fprintf(os.Stderr, "resolve target: %v\n", err)
			return 1
		}
		c, opts, err := connectControlCandidates(ctx, candidates)
		if err != nil {
			if *jsonOut {
				_ = json.NewEncoder(os.Stdout).Encode(kongproto.ServerStatus{Running: false, Endpoint: opts.Endpoint})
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
		fmt.Printf("Kong server is running\n  host_id: %s\n  pid: %d\n  instance_id: %s\n  endpoint: %s\n  clients: %d\n",
			st.HostID, st.PID, st.InstanceID, opts.Endpoint, st.ClientCount)
		return 0
	}

	st, err := daemonctl.Status(ctx, daemonctl.Config{StateDir: *stateDir})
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
	fmt.Printf("Kong server is running\n  host_id: %s\n  pid: %d\n  instance_id: %s\n  endpoint: %s\n  clients: %d\n",
		st.HostID, st.PID, st.InstanceID, st.Endpoint, st.ClientCount)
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
	for i, r := range res.Relays {
		label := "relay:           "
		if i == 0 {
			label = "nearest_relay:   "
		}
		fmt.Printf("  %s %s (connected=%t, %d ms)\n", label, r.URL, r.Connected, r.LatencyMs)
		if r.Error != "" {
			fmt.Printf("    error:          %s\n", r.Error)
		}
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
	relays, _, err := meshconn.NormalizeCustomIrohRelays(st.Settings.IrohRelays, st.Settings.IrohRelayURL)
	if err != nil {
		fmt.Fprintf(os.Stderr, "normalize relays: %v\n", err)
		return 1
	}

	if action == "list" {
		return printP2PRelaysList(relays, st.Settings.IrohDisableDefaultRelays, *jsonOut)
	}
	nextRelays, exitCode := applyP2PRelayAction(action, pos, *nameFlag, *tokenFlag, relays, &st)
	if exitCode != 0 {
		return exitCode
	}
	relays = nextRelays

	norm, csv, nErr := meshconn.NormalizeCustomIrohRelays(relays, "")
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

func printP2PRelaysList(relays []kongproto.CustomIrohRelay, disableDefaultRelays, jsonOut bool) int {
	if jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"relays":                 relays,
			"disable_default_relays": disableDefaultRelays,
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
			label = meshconn.FormatIrohRelayHost(r.URL)
		}
		tokBadge := ""
		if strings.TrimSpace(r.Token) != "" {
			tokBadge = " [token]"
		}
		fmt.Printf("  [%s] %s  %s%s  (id=%s)\n", state, label, r.URL, tokBadge, r.ID)
	}
	fmt.Printf("  merge_global: %t\n", !disableDefaultRelays)
	return 0
}

func applyP2PRelayAction(action string, pos []string, nameFlag, tokenFlag string, relays []kongproto.CustomIrohRelay, st *kongproto.ServerStatus) ([]kongproto.CustomIrohRelay, int) {
	switch action {
	case "add":
		if len(pos) == 0 {
			fmt.Fprintln(os.Stderr, "usage: kong server p2p relays add [--name <alias>] [--token <secret>] <https://relay:port/>")
			return nil, 2
		}
		normURL, vErr := meshconn.ValidateIrohRelayURL(pos[0])
		if vErr != nil {
			fmt.Fprintf(os.Stderr, "invalid relay URL: %v\n", vErr)
			return nil, 2
		}
		name := strings.TrimSpace(nameFlag)
		token := strings.TrimSpace(tokenFlag)
		updated := false
		for i := range relays {
			if meshconn.FormatIrohRelayHost(relays[i].URL) == meshconn.FormatIrohRelayHost(normURL) {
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
			relays = append(relays, kongproto.CustomIrohRelay{Name: name, URL: normURL, Token: token, Enabled: true})
		}
	case "remove", "rm", "delete":
		if len(pos) == 0 {
			fmt.Fprintln(os.Stderr, "usage: kong server p2p relays remove <id|url|name>")
			return nil, 2
		}
		targetKey := strings.TrimSpace(pos[0])
		next := make([]kongproto.CustomIrohRelay, 0, len(relays))
		for _, r := range relays {
			if r.ID == targetKey || strings.EqualFold(r.Name, targetKey) || r.URL == targetKey ||
				meshconn.FormatIrohRelayHost(r.URL) == meshconn.FormatIrohRelayHost(targetKey) {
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
			return nil, 2
		}
		targetKey := strings.TrimSpace(pos[0])
		want := action == "enable"
		found := false
		for i := range relays {
			if relays[i].ID == targetKey || strings.EqualFold(relays[i].Name, targetKey) || relays[i].URL == targetKey ||
				meshconn.FormatIrohRelayHost(relays[i].URL) == meshconn.FormatIrohRelayHost(targetKey) {
				relays[i].Enabled = want
				found = true
			}
		}
		if !found {
			fmt.Fprintf(os.Stderr, "relay %q not found\n", targetKey)
			return nil, 1
		}
	case "merge-global":
		if len(pos) == 0 {
			fmt.Fprintln(os.Stderr, "usage: kong server p2p relays merge-global <true|false>")
			return nil, 2
		}
		switch strings.ToLower(strings.TrimSpace(pos[0])) {
		case "true", "on", "1", "yes":
			st.Settings.IrohDisableDefaultRelays = false
		case "false", "off", "0", "no":
			st.Settings.IrohDisableDefaultRelays = true
		default:
			fmt.Fprintf(os.Stderr, "invalid boolean %q\n", pos[0])
			return nil, 2
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown relays action %q (expected list|add|remove|enable|disable|merge-global)\n", action)
		return nil, 2
	}
	return relays, 0
}

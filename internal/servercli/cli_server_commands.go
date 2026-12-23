//go:build !ios && !android

package servercli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/remotehost"
	"kong/internal/resourcediag"
	"kong/internal/transport/sshaskpass"
	"kong/internal/transport/sshtunnel"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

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

	cfg := daemonctl.Config{StateDir: *stateDir}
	if !*force {
		if st, err := daemonctl.Status(ctx, cfg); err == nil && st.ActiveTurns > 0 {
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

	if err := daemonctl.Stop(ctx, cfg, daemonctl.StopOptions{IfIdle: *ifIdle, Force: *force}); err != nil {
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
			fmt.Fprintln(os.Stderr, "Usage: Kong [-S <device>] api call [--input JSON] <method>")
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
			if _, err := daemonctl.Start(ctx, opts.Config); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
		}
		var hc *http.Client
		var baseURL string
		if strings.HasPrefix(opts.Endpoint, "ssh://") {
			c, cErr := kongrpc.ConnectControl(ctx, opts)
			if cErr != nil {
				fmt.Fprintln(os.Stderr, cErr)
				return 1
			}
			defer c.Close(ctx)
			hc, baseURL = c.HTTPClient(4 * time.Second)
		} else {
			hc, baseURL, err = kongrpc.HTTPClientForOptions(opts, 4*time.Second)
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
	case "project-hook":
		return runProjectHookCommand(args[1:], os.Stdin, os.Stdout, os.Stderr)
	case "project-server":
		return runProjectServerCommand(args[1:], os.Stdin, os.Stdout, os.Stderr)
	case "preview-html":
		return runPreviewHTMLCommand(args[1:])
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
	case "privacy-guard":
		return runPrivacyGuardCommand(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "unknown __internal subcommand %q\n", args[0])
		return 2
	}
}

func installServerCommand(args []string) int {
	fs := flag.NewFlagSet("server install", flag.ContinueOnError)
	tarball := fs.String("tarball", "", "path to offline kong-server-<ver>-<os>-<arch>.tar.gz bundle")
	version := fs.String("version", kongproto.Version, "Kong server release version")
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
			if c, cErr := kongrpc.ConnectControl(ctx, localOpts); cErr == nil {
				_, _ = c.PutHost(ctx, kongproto.HostRecord{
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

		hostLabel := pathfmt.DisplayHostLabel(p.HostLabel)
		if hostLabel == "" {
			hostLabel = p.HostLabel
		}
		if p.TouchOnly {
			fmt.Fprintf(f, "[Kong SSH %s] %s\n", hostLabel, p.RawPrompt)
			return sshaskpass.Response{Value: ""}, nil
		}
		fmt.Fprintf(f, "[Kong SSH %s] %s ", hostLabel, p.RawPrompt)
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

//go:build !ios && !android

package servercli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/transport/portfwd"
)

const (
	remoteExitOK                = 0
	remoteExitError             = 1
	remoteExitUsage             = 2
	remoteExitUnauthorized      = 101
	remoteExitOffline           = 102
	remoteExitUnsupported       = 103
	remoteExitPortForwardPolicy = 104

	remoteRPCTimeout = 10 * time.Second
)

type remoteStatusReport struct {
	kongproto.RemoteHostDoctorReport
	Privacy *kongproto.RemoteHostPrivacyState `json:"privacy,omitempty"`
}

type remoteWakeResponse struct {
	OK           bool     `json:"ok"`
	TargetNodeID string   `json:"target_node_id"`
	TargetLabel  string   `json:"target_label,omitempty"`
	RelayedVia   string   `json:"relayed_via,omitempty"`
	PacketsSent  int      `json:"packets_sent"`
	MACs         []string `json:"macs,omitempty"`
	Broadcasts   []string `json:"broadcasts,omitempty"`
}

func dispatchRemoteGroup(target cliTarget, args []string) int {
	return dispatchRemoteGroupWithIO(target, args, os.Stdout, os.Stderr)
}

func dispatchRemoteGroupWithIO(target cliTarget, args []string, out, errOut io.Writer) int {
	if len(args) == 0 {
		printRemoteUsage(errOut)
		return remoteExitUsage
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	rest := args[1:]
	switch sub {
	case "help", "-h", "--help":
		printRemoteUsage(out)
		return remoteExitOK
	case "status":
		return remoteStatusCommand(target, rest, out, errOut)
	case "port-forward":
		return remotePortForwardCommand(target, rest, out, errOut)
	case "wake":
		return remoteWakeCommand(target, rest, out, errOut)
	case "exec":
		return remoteExecCommand(target, rest, os.Stdin, out, errOut)
	case "trust":
		return remoteTrustCommand(target, rest, true, out, errOut)
	case "untrust":
		return remoteTrustCommand(target, rest, false, out, errOut)
	default:
		fmt.Fprintf(errOut, "unknown remote subcommand %q\n", args[0])
		printRemoteUsage(errOut)
		return remoteExitUsage
	}
}

func printRemoteUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  kong [-S <host>] remote status [--json]")
	fmt.Fprintln(w, "  kong [-S <host>] remote port-forward <[localHost:]localPort:[targetHost:]targetPort> [--node ID] [--idle-timeout 10m] [--json]")
	fmt.Fprintln(w, "  kong [-S <host>] remote wake <node_id_or_label> [--json]")
	fmt.Fprintln(w, "  kong [-S <host>] remote exec [--server <device>] [options] [--] <command...>")
	fmt.Fprintln(w, "  kong [-S <host>] remote trust [--list] [<device>] [--json]")
	fmt.Fprintln(w, "  kong [-S <host>] remote untrust <device> [--json]")
}

func remoteStatusCommand(target cliTarget, args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("remote status", flag.ContinueOnError)
	fs.SetOutput(errOut)
	stateDir := target.stateDir
	serverSel := target.serverSelector
	fs.StringVar(&stateDir, "state-dir", target.stateDir, "persistent state directory")
	fs.StringVar(&serverSel, "server", target.serverSelector, "target host label or endpoint")
	fs.StringVar(&serverSel, "S", target.serverSelector, "target host label or endpoint")
	jsonOut := fs.Bool("json", false, "output JSON")

	normalized := reorderRemoteArgs(args, map[string]bool{
		"--state-dir": true, "-state-dir": true,
		"--server": true, "-server": true,
		"--S": true, "-S": true,
	})
	if err := fs.Parse(normalized); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return remoteExitOK
		}
		return remoteExitUsage
	}
	if len(fs.Args()) > 0 {
		fmt.Fprintf(errOut, "unexpected arguments for remote status: %v\n", fs.Args())
		return remoteExitUsage
	}

	ctx, cancel := context.WithTimeout(context.Background(), remoteRPCTimeout)
	defer cancel()
	client, err := connectRemoteClient(ctx, stateDir, serverSel)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return classifyRemoteCLIExitCode(err, false)
	}
	defer client.Close(context.Background())

	var doctor kongproto.RemoteHostDoctorReport
	if _, err := client.Call(ctx, "remotehost.doctor", struct{}{}, &doctor); err != nil {
		fmt.Fprintln(errOut, err)
		return classifyRemoteCLIExitCode(err, false)
	}
	report := remoteStatusReport{RemoteHostDoctorReport: doctor}

	var privacy kongproto.RemoteHostPrivacyState
	if _, err := client.Call(ctx, "remotehost.privacy.status", struct{}{}, &privacy); err == nil {
		report.Privacy = &privacy
	} else if !isOptionalPrivacyStatusError(err) {
		fmt.Fprintln(errOut, err)
		return classifyRemoteCLIExitCode(err, false)
	}

	if *jsonOut {
		return writeRemoteJSON(out, errOut, report)
	}
	printRemoteStatusSummary(out, report)
	return remoteExitOK
}

func remotePortForwardCommand(target cliTarget, args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("remote port-forward", flag.ContinueOnError)
	fs.SetOutput(errOut)
	stateDir := target.stateDir
	serverSel := target.serverSelector
	fs.StringVar(&stateDir, "state-dir", target.stateDir, "persistent state directory")
	fs.StringVar(&serverSel, "server", target.serverSelector, "target host label or endpoint")
	fs.StringVar(&serverSel, "S", target.serverSelector, "target host label or endpoint")
	nodeFlag := fs.String("node", "", "optional mesh node ID behind ingress server")
	idleFlag := fs.Duration("idle-timeout", portfwd.DefaultIdleTimeout, "idle stream timeout")
	bindFlag := fs.String("bind", "", "local loopback bind address (host:port or port)")
	targetFlag := fs.String("target", "", "remote target address (host:port or port)")
	jsonOut := fs.Bool("json", false, "output JSON status line")

	normalized := reorderRemoteArgs(args, map[string]bool{
		"--state-dir": true, "-state-dir": true,
		"--server": true, "-server": true,
		"--S": true, "-S": true,
		"--node": true, "-node": true,
		"--idle-timeout": true, "-idle-timeout": true,
		"--bind": true, "-bind": true,
		"--target": true, "-target": true,
	})
	if err := fs.Parse(normalized); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return remoteExitOK
		}
		return remoteExitUsage
	}

	spec, err := resolvePortForwardSpec(fs.Args(), *bindFlag, *targetFlag)
	if err != nil {
		fmt.Fprintln(errOut, err)
		printRemoteUsage(errOut)
		return remoteExitUsage
	}

	localBind, targetHost, targetPort, err := ParsePortForwardArg(spec)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return classifyRemoteCLIExitCode(err, true)
	}

	connectCtx, connectCancel := context.WithTimeout(context.Background(), remoteRPCTimeout)
	client, err := connectRemoteClient(connectCtx, stateDir, serverSel)
	connectCancel()
	if err != nil {
		fmt.Fprintln(errOut, err)
		return classifyRemoteCLIExitCode(err, true)
	}
	defer client.Close(context.Background())

	preflightCtx, preflightCancel := context.WithTimeout(context.Background(), remoteRPCTimeout)
	_, ticketErr := client.PortForwardTicket(preflightCtx, strings.TrimSpace(*nodeFlag), targetHost, targetPort)
	preflightCancel()
	if ticketErr != nil && !isMethodNotFoundError(ticketErr) {
		fmt.Fprintln(errOut, ticketErr)
		return classifyRemoteCLIExitCode(ticketErr, true)
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	opts := PortForwardCLIOptions{
		LocalBind:   localBind,
		TargetHost:  targetHost,
		TargetPort:  targetPort,
		NodeID:      strings.TrimSpace(*nodeFlag),
		IdleTimeout: *idleFlag,
		JSON:        *jsonOut,
	}
	if err := RunPortForwardSession(sigCtx, client, opts, out, errOut); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(errOut, err)
		return classifyRemoteCLIExitCode(err, true)
	}
	return remoteExitOK
}

func remoteWakeCommand(target cliTarget, args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("remote wake", flag.ContinueOnError)
	fs.SetOutput(errOut)
	stateDir := target.stateDir
	serverSel := target.serverSelector
	fs.StringVar(&stateDir, "state-dir", target.stateDir, "persistent state directory")
	fs.StringVar(&serverSel, "server", target.serverSelector, "target host label or endpoint")
	fs.StringVar(&serverSel, "S", target.serverSelector, "target host label or endpoint")
	jsonOut := fs.Bool("json", false, "output JSON")

	normalized := reorderRemoteArgs(args, map[string]bool{
		"--state-dir": true, "-state-dir": true,
		"--server": true, "-server": true,
		"--S": true, "-S": true,
	})
	if err := fs.Parse(normalized); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return remoteExitOK
		}
		return remoteExitUsage
	}

	pos := fs.Args()
	if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
		fmt.Fprintln(errOut, "Usage: kong [-S <host>] remote wake <node_id_or_label> [--json]")
		return remoteExitUsage
	}
	targetNode := strings.TrimSpace(pos[0])

	ctx, cancel := context.WithTimeout(context.Background(), remoteRPCTimeout)
	defer cancel()
	client, err := connectRemoteClient(ctx, stateDir, serverSel)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return classifyRemoteCLIExitCode(err, false)
	}
	defer client.Close(context.Background())

	var resp remoteWakeResponse
	if _, err := client.Call(ctx, "mesh.wol.wake", map[string]any{"node_id": targetNode}, &resp); err != nil {
		fmt.Fprintln(errOut, err)
		return classifyRemoteCLIExitCode(err, false)
	}
	if *jsonOut {
		return writeRemoteJSON(out, errOut, resp)
	}
	label := resp.TargetNodeID
	if displayLabel := pathfmt.DisplayHostLabel(resp.TargetLabel); displayLabel != "" && displayLabel != resp.TargetNodeID {
		label = fmt.Sprintf("%s (%s)", displayLabel, resp.TargetNodeID)
	}
	if resp.RelayedVia != "" {
		fmt.Fprintf(out, "sent %d wake packet(s) to %s via relay %s\n", resp.PacketsSent, label, resp.RelayedVia)
		return remoteExitOK
	}
	fmt.Fprintf(out, "sent %d wake packet(s) to %s\n", resp.PacketsSent, label)
	return remoteExitOK
}

func resolvePortForwardSpec(pos []string, bindFlag, targetFlag string) (string, error) {
	bindVal := strings.TrimSpace(bindFlag)
	targetVal := strings.TrimSpace(targetFlag)
	if bindVal != "" || targetVal != "" {
		if len(pos) > 0 {
			return "", fmt.Errorf("cannot mix --bind/--target flags with positional forward spec")
		}
		if bindVal == "" || targetVal == "" {
			return "", fmt.Errorf("both --bind and --target are required when using flags")
		}
		return bindVal + ":" + targetVal, nil
	}
	if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
		return "", fmt.Errorf("expected forward spec <[localHost:]localPort:[targetHost:]targetPort>")
	}
	return strings.TrimSpace(pos[0]), nil
}

func connectRemoteClient(ctx context.Context, stateDir, serverSelector string) (*kongrpc.Client, error) {
	selector := effectiveServerSelector(stateDir, serverSelector)
	candidates, err := resolveClientCandidates(stateDir, selector)
	if err != nil {
		return nil, err
	}
	for i := range candidates {
		candidates[i].AutoStart = false
	}
	client, _, err := connectControlCandidates(ctx, candidates)
	if err != nil {
		return nil, err
	}
	return client, nil
}

func classifyRemoteCLIExitCode(err error, isPortForward bool) int {
	if err == nil {
		return remoteExitOK
	}
	if errors.Is(err, portfwd.ErrInvalidTarget) {
		return remoteExitUsage
	}
	if errors.Is(err, portfwd.ErrPolicyDenied) {
		return remoteExitPortForwardPolicy
	}

	var apiErr *kongproto.APIError
	if errors.As(err, &apiErr) {
		if code, ok := classifyRemoteAPIError(apiErr, isPortForward); ok {
			return code
		}
	}

	if isNetworkOfflineError(err) {
		return remoteExitOffline
	}

	msg := strings.ToLower(err.Error())
	if isPortForward && isPortForwardPolicyMessage("", msg) {
		return remoteExitPortForwardPolicy
	}
	if containsAny(msg,
		"remote_host_unsupported",
		"permission_required",
		"permission_denied",
		"permission_needs_restart",
		"not_supported",
		"unsupported",
	) {
		return remoteExitUnsupported
	}
	if containsAny(msg,
		"connection refused",
		"no such file or directory",
		"client_unavailable",
		"offline",
		"unreachable",
		"timed out",
		"i/o timeout",
		"deadline exceeded",
		"connection reset",
		"broken pipe",
		"unexpected eof",
	) {
		return remoteExitOffline
	}
	if containsAny(msg,
		"unauthorized",
		"unpaired",
		"pairing",
		"forbidden",
		"invalid_ticket",
		"desktop_identity_required",
		"remote_disabled",
		"local_action_required",
		"401",
		"403",
		"refused",
	) {
		return remoteExitUnauthorized
	}
	return remoteExitError
}

func classifyRemoteAPIError(apiErr *kongproto.APIError, isPortForward bool) (int, bool) {
	if apiErr == nil {
		return 0, false
	}
	code := strings.ToLower(strings.TrimSpace(apiErr.Code))
	msg := strings.ToLower(apiErr.Message)

	if isPortForward && isPortForwardPolicyMessage(code, msg) {
		return remoteExitPortForwardPolicy, true
	}

	switch code {
	case kongproto.ErrCodeRemoteHostUnsupported,
		kongproto.ErrCodeNotSupported,
		kongproto.ErrCodePermissionRequired,
		kongproto.ErrCodePermissionDenied,
		kongproto.ErrCodePermissionNeedsRestart:
		return remoteExitUnsupported, true
	case kongproto.ErrCodeClientUnavailable,
		kongproto.ErrCodeTargetNotFound:
		return remoteExitOffline, true
	case kongproto.ErrCodeRefused,
		kongproto.ErrCodeDesktopIdentityRequired,
		kongproto.ErrCodeRemoteDisabled,
		kongproto.ErrCodeLocalActionRequired,
		kongproto.ErrCodeInvalidTicket:
		return remoteExitUnauthorized, true
	}

	if apiErr.Status == 401 || apiErr.Status == 403 {
		return remoteExitUnauthorized, true
	}
	if containsAny(msg, "remote_host_unsupported", "permission_required", "permission_denied", "permission_needs_restart", "unsupported") {
		return remoteExitUnsupported, true
	}
	if containsAny(msg, "offline", "unavailable", "not connected") {
		return remoteExitOffline, true
	}
	if containsAny(msg, "unauthorized", "unpaired", "pairing", "forbidden", "refused") {
		return remoteExitUnauthorized, true
	}
	return 0, false
}

func isPortForwardPolicyMessage(code, msg string) bool {
	if code == kongproto.ErrCodeBadRequest || code == kongproto.ErrCodeRefused || code == kongproto.ErrCodeNotSupported || code == "" {
		return containsAny(msg,
			"policy denied",
			"port_forward_allow_lan",
			"listening port",
			"loopback",
			"169.254",
			"metadata",
			"link-local",
			"non-lan",
			"multicast",
			"broadcast",
			"unspecified",
			"zoned",
			"allow_lan",
			"target host",
			"forbidden",
		)
	}
	return false
}

func isNetworkOfflineError(err error) bool {
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func isOptionalPrivacyStatusError(err error) bool {
	var apiErr *kongproto.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.Code {
	case kongproto.ErrCodeDesktopIdentityRequired,
		kongproto.ErrCodeRemoteHostUnsupported,
		kongproto.ErrCodeMethodNotFound,
		kongproto.ErrCodeNotSupported:
		return true
	default:
		return false
	}
}

func isMethodNotFoundError(err error) bool {
	var apiErr *kongproto.APIError
	return errors.As(err, &apiErr) && apiErr.Code == kongproto.ErrCodeMethodNotFound
}

func containsAny(haystack string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(haystack, needle) {
			return true
		}
	}
	return false
}

func reorderRemoteArgs(args []string, valueFlags map[string]bool) []string {
	flagsPart := make([]string, 0, len(args))
	posPart := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			posPart = append(posPart, args[i+1:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			flagsPart = append(flagsPart, arg)
			if !strings.Contains(arg, "=") && valueFlags[arg] && i+1 < len(args) {
				i++
				flagsPart = append(flagsPart, args[i])
			}
			continue
		}
		posPart = append(posPart, arg)
	}
	return append(flagsPart, posPart...)
}

func writeRemoteJSON(out, errOut io.Writer, value any) int {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		fmt.Fprintf(errOut, "encode json: %v\n", err)
		return remoteExitError
	}
	_, _ = fmt.Fprintln(out, string(data))
	return remoteExitOK
}

func printRemoteStatusSummary(out io.Writer, report remoteStatusReport) {
	fmt.Fprintf(out, "Platform:      %s\n", report.Platform)
	fmt.Fprintf(out, "Backend:       %s\n", report.Backend)
	fmt.Fprintf(out, "Hardware Enc:  %s\n", report.HardwareEncoder)
	fmt.Fprintf(out, "HEVC/444/HDR:  %t/%t/%t\n", report.Capabilities.HEVC, report.Capabilities.Chroma444, report.Capabilities.HDR)
	fmt.Fprintf(out, "Virtual Disp:  %t\n", report.Capabilities.VirtualDisplay)
	fmt.Fprintf(out, "Port Forward:  %t\n", report.PortForwardReady)
	fmt.Fprintf(out, "Guard Healthy: %t\n", report.GuardHealthy)
	fmt.Fprintf(out, "Sessions:      %d (leases: %d)\n", report.ActiveSessions, report.ActiveLeases)
	if len(report.Permissions) > 0 {
		fmt.Fprintf(out, "Permissions:   screen_recording=%s accessibility=%s\n",
			report.Permissions["screen_recording"], report.Permissions["accessibility"])
	}
	if report.Privacy != nil {
		fmt.Fprintf(out, "Privacy:       mode=%s muted=%t guard=%t\n", report.Privacy.Mode, report.Privacy.HostMuted, report.Privacy.GuardActive)
	}
}

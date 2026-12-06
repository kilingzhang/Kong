//go:build !ios && !android

package servercli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

const (
	remoteExecToolName = "remote_exec"

	// remoteExecCLITimeoutCode is the exit code of the timeout(1) command,
	// used when the remote command was killed by its own time limit.
	remoteExecCLITimeoutCode = 124

	// remoteExecRPCTimeoutSlack covers connection setup and the target's
	// process teardown on top of the command's own time limit.
	remoteExecRPCTimeoutSlack = 30 * time.Second

	remoteExecDefaultMaxOutput = "1MiB"
)

var remoteExecSizePattern = regexp.MustCompile(`^(\d+)\s*(kib|mib|gib|k|m|g)?$`)

var errRemoteExecHelp = errors.New("remote exec help requested")

type remoteExecOptions struct {
	device    string
	cwd       string
	shell     bool
	env       []string
	timeout   time.Duration
	maxOutput string
	json      bool
	stateDir  string
}

// remoteExecCommand runs kong remote exec: one non-interactive command on this
// device or on another connected Kong device, over the connection Kong already
// has for it. The remote exit code becomes the exit code of this command.
func remoteExecCommand(target cliTarget, args []string, stdin io.Reader, out, errOut io.Writer) int {
	opts, command, err := parseRemoteExecArgs(args)
	if errors.Is(err, errRemoteExecHelp) {
		printRemoteExecUsage(out)
		return remoteExitOK
	}
	if err != nil {
		fmt.Fprintln(errOut, err)
		printRemoteExecUsage(errOut)
		return remoteExitUsage
	}
	in, err := opts.input(command)
	if err != nil {
		fmt.Fprintln(errOut, err)
		printRemoteExecUsage(errOut)
		return remoteExitUsage
	}
	if in.Stdin, err = readRemoteExecStdin(stdin); err != nil {
		fmt.Fprintln(errOut, err)
		return remoteExitUsage
	}

	timeLimit := time.Duration(in.TimeoutMs) * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), timeLimit+remoteExecRPCTimeoutSlack)
	defer cancel()
	stateDir := target.stateDir
	if opts.stateDir != "" {
		stateDir = opts.stateDir
	}
	client, err := connectRemoteClient(ctx, stateDir, target.serverSelector)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return classifyRemoteCLIExitCode(err, false)
	}
	defer client.Close(context.Background())

	rawArgs, err := json.Marshal(struct {
		kongproto.RemoteExecInput
		Host string `json:"host,omitempty"`
	}{RemoteExecInput: in, Host: opts.device})
	if err != nil {
		fmt.Fprintf(errOut, "encode remote exec request: %v\n", err)
		return remoteExitError
	}
	var result agentproto.CapabilityInvokeResult
	req := agentproto.CapabilityInvokeRequest{Name: remoteExecToolName, Domain: "remote", Action: "exec", Args: rawArgs}
	if _, err := client.Call(ctx, "capability.invoke", req, &result); err != nil {
		fmt.Fprintln(errOut, err)
		return remoteExecRPCExitCode(err)
	}
	var res kongproto.RemoteExecOutput
	if err := json.Unmarshal(result.Result, &res); err != nil {
		fmt.Fprintf(errOut, "decode remote exec result: %v\n", err)
		return remoteExitError
	}
	return printRemoteExecResult(res, in.MaxOutputBytes, timeLimit, opts.json, out, errOut)
}

func parseRemoteExecArgs(args []string) (remoteExecOptions, []string, error) {
	var opts remoteExecOptions
	var envFlags stringSliceFlag
	fs := flag.NewFlagSet("remote exec", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&opts.stateDir, "state-dir", "", "persistent state directory")
	fs.StringVar(&opts.device, "server", "", "target device ID, host ID or label (default: this device)")
	fs.StringVar(&opts.device, "device", "", "alias for --server")
	fs.StringVar(&opts.cwd, "cwd", "", "absolute working directory on the target device")
	fs.BoolVar(&opts.shell, "shell", false, "run the single command element as a script through the default shell of the target device")
	fs.Var(&envFlags, "env", "extra environment variable KEY=VALUE (repeatable)")
	fs.DurationVar(&opts.timeout, "timeout", 0, "overall time limit from 1s to 10m (default 2m)")
	fs.StringVar(&opts.maxOutput, "max-output", remoteExecDefaultMaxOutput, "per-stream output cap from 1KiB to 8MiB")
	fs.BoolVar(&opts.json, "json", false, "output the full result as JSON")

	flagArgs, command := splitRemoteExecArgs(args, map[string]bool{
		"--state-dir": true, "-state-dir": true,
		"--server": true, "-server": true,
		"--device": true, "-device": true,
		"--cwd": true, "-cwd": true,
		"--env": true, "-env": true,
		"--timeout": true, "-timeout": true,
		"--max-output": true, "-max-output": true,
	})
	if err := fs.Parse(flagArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return opts, nil, errRemoteExecHelp
		}
		return opts, nil, err
	}
	opts.env = envFlags
	if len(command) == 0 || strings.TrimSpace(command[0]) == "" {
		return opts, nil, errors.New("a command is required")
	}
	return opts, command, nil
}

// splitRemoteExecArgs separates kong flags from the command. Everything from
// the first token that is not a kong flag belongs to the command, so a command
// keeps its own flags without --. A -- right before the command is dropped.
func splitRemoteExecArgs(args []string, valueFlags map[string]bool) (flags, command []string) {
	flags = make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return flags, append([]string(nil), args[i+1:]...)
		}
		if !strings.HasPrefix(arg, "-") || len(arg) == 1 {
			return flags, append([]string(nil), args[i:]...)
		}
		flags = append(flags, arg)
		if !strings.Contains(arg, "=") && valueFlags[arg] && i+1 < len(args) {
			i++
			flags = append(flags, args[i])
		}
	}
	return flags, nil
}

// input turns the parsed flags into the validated wire input, with every
// limit written out explicitly so the target does not apply its own defaults.
func (opts remoteExecOptions) input(command []string) (kongproto.RemoteExecInput, error) {
	env := make(map[string]string, len(opts.env))
	for _, entry := range opts.env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || strings.TrimSpace(key) == "" {
			return kongproto.RemoteExecInput{}, fmt.Errorf("--env expects KEY=VALUE, got %q", entry)
		}
		env[key] = value
	}
	maxOutput, err := parseRemoteExecByteSize(opts.maxOutput)
	if err != nil {
		return kongproto.RemoteExecInput{}, err
	}
	in := kongproto.RemoteExecInput{
		Command:        command,
		Cwd:            strings.TrimSpace(opts.cwd),
		Env:            env,
		TimeoutMs:      int(opts.timeout / time.Millisecond),
		MaxOutputBytes: maxOutput,
	}
	if opts.shell {
		in.Shell = kongproto.RemoteExecDefaultShell
		in.Command = []string{strings.Join(command, " ")}
	}
	resolved, err := in.Resolve(kongproto.RemoteExecCLIDefaultOutputBytes)
	if err != nil {
		return kongproto.RemoteExecInput{}, err
	}
	in.TimeoutMs = int(resolved.Timeout / time.Millisecond)
	if len(env) == 0 {
		in.Env = nil
	}
	return in, nil
}

// parseRemoteExecByteSize accepts a plain byte count or a K/M/G suffix, where
// K, M and G mean 1024-based units just like KiB, MiB and GiB.
func parseRemoteExecByteSize(raw string) (int, error) {
	match := remoteExecSizePattern.FindStringSubmatch(strings.ToLower(strings.TrimSpace(raw)))
	if match == nil {
		return 0, fmt.Errorf("invalid size %q; use bytes or a K/M/G suffix such as 64KiB or 2MiB", raw)
	}
	value, err := strconv.ParseFloat(match[1], 64)
	if err != nil {
		return 0, fmt.Errorf("invalid size %q", raw)
	}
	var unit float64 = 1
	switch match[2] {
	case "k", "kib":
		unit = 1024
	case "m", "mib":
		unit = 1024 * 1024
	case "g", "gib":
		unit = 1024 * 1024 * 1024
	}
	return int(math.Round(value * unit)), nil
}

// readRemoteExecStdin returns the text piped into this command. A terminal is
// left alone so an interactive call never waits for typed input.
func readRemoteExecStdin(in io.Reader) (string, error) {
	if in == nil {
		return "", nil
	}
	if file, ok := in.(*os.File); ok {
		if info, err := file.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
			return "", nil
		}
	}
	data, err := io.ReadAll(io.LimitReader(in, kongproto.RemoteExecMaxStdinBytes+1))
	if err != nil {
		return "", fmt.Errorf("read stdin: %w", err)
	}
	if len(data) > kongproto.RemoteExecMaxStdinBytes {
		return "", fmt.Errorf("stdin exceeds %d bytes", kongproto.RemoteExecMaxStdinBytes)
	}
	return string(data), nil
}

// remoteExecRPCExitCode keeps the existing remote CLI codes for transport and
// permission failures. An unknown device or a rejected request is a usage error.
func remoteExecRPCExitCode(err error) int {
	var apiErr *kongproto.APIError
	if errors.As(err, &apiErr) && (apiErr.Code == kongproto.ErrCodeNotFound || apiErr.Code == kongproto.ErrCodeBadRequest) {
		return remoteExitUsage
	}
	return classifyRemoteCLIExitCode(err, false)
}

// remoteExecCLICode maps the remote result onto this process's exit code.
func remoteExecCLICode(res kongproto.RemoteExecOutput) int {
	switch {
	case res.TimedOut:
		return remoteExecCLITimeoutCode
	case res.ExitCode < 0 || res.ExitCode > 255:
		return remoteExitError
	default:
		return res.ExitCode
	}
}

func printRemoteExecResult(res kongproto.RemoteExecOutput, maxOutputBytes int, timeLimit time.Duration, jsonOut bool, out, errOut io.Writer) int {
	if jsonOut {
		return writeRemoteJSON(out, errOut, res)
	}
	_, _ = io.WriteString(out, res.Stdout)
	_, _ = io.WriteString(errOut, res.Stderr)
	if res.TimedOut {
		fmt.Fprintf(errOut, "[kong] command timed out after %s\n", timeLimit)
	}
	if res.Truncated {
		fmt.Fprintf(errOut, "[kong] output truncated at %s per stream\n", remoteExecFormatByteSize(maxOutputBytes))
	}
	return remoteExecCLICode(res)
}

func remoteExecFormatByteSize(n int) string {
	switch {
	case n >= 1024*1024 && n%(1024*1024) == 0:
		return fmt.Sprintf("%dMiB", n/(1024*1024))
	case n >= 1024 && n%1024 == 0:
		return fmt.Sprintf("%dKiB", n/1024)
	default:
		return fmt.Sprintf("%dB", n)
	}
}

func printRemoteExecUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  kong [-S <host>] remote exec [options] [--] <command...>")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Options:")
	fmt.Fprintln(w, "  --server <device>   target device ID, host ID or label (default: this device)")
	fmt.Fprintln(w, "  --cwd DIR           absolute working directory on the target device")
	fmt.Fprintln(w, "  --shell             run the single command element as a script in the default shell of the target device")
	fmt.Fprintln(w, "  --env KEY=VALUE     extra environment variable (repeatable)")
	fmt.Fprintln(w, "  --timeout 2m        overall time limit from 1s to 10m")
	fmt.Fprintln(w, "  --max-output 1MiB   per-stream output cap from 1KiB to 8MiB")
	fmt.Fprintln(w, "  --json              output the full result as JSON")
	fmt.Fprintln(w, "  --state-dir DIR     persistent state directory of the kong server to talk to")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Everything after the options is the command and keeps its own flags.")
	fmt.Fprintln(w, "Add -- before a command that starts with a dash.")
	fmt.Fprintln(w, "The exit code of the remote command becomes the exit code of this command; 124 means the time limit hit.")
	fmt.Fprintln(w, "Devices paired through iCloud or manually are allowed without extra setup. A device known")
	fmt.Fprintln(w, "only from the Tailscale mesh must first be trusted on the target device: kong remote trust <device>")
}

type remoteTrustCLIOutput struct {
	Host         string   `json:"host,omitempty"`
	HostID       string   `json:"host_id,omitempty"`
	Label        string   `json:"label,omitempty"`
	Trusted      bool     `json:"trusted"`
	TrustedHosts []string `json:"trusted_hosts"`
}

// remoteTrustCommand runs kong remote trust or kong remote untrust against the
// kong server this CLI is connected to, which is the device that will run the
// commands.
func remoteTrustCommand(target cliTarget, args []string, trusted bool, out, errOut io.Writer) int {
	name := "remote trust"
	if !trusted {
		name = "remote untrust"
	}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	stateDir := target.stateDir
	fs.StringVar(&stateDir, "state-dir", target.stateDir, "persistent state directory")
	jsonOut := fs.Bool("json", false, "output JSON")
	list := fs.Bool("list", false, "list the devices trusted on this device")

	normalized := reorderRemoteArgs(args, map[string]bool{
		"--state-dir": true, "-state-dir": true,
		"--list": true, "-list": true,
	})
	if err := fs.Parse(normalized); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printRemoteTrustUsage(out)
			return remoteExitOK
		}
		fmt.Fprintln(errOut, err)
		printRemoteTrustUsage(errOut)
		return remoteExitUsage
	}
	pos := fs.Args()
	if !trusted && *list {
		fmt.Fprintln(errOut, "--list cannot be combined with remote untrust")
		printRemoteTrustUsage(errOut)
		return remoteExitUsage
	}
	if len(pos) > 1 || (!trusted && len(pos) == 0) {
		printRemoteTrustUsage(errOut)
		return remoteExitUsage
	}
	input := map[string]any{}
	switch {
	case *list || len(pos) == 0:
		input["list"] = true
	default:
		input["host"] = strings.TrimSpace(pos[0])
		input["trusted"] = trusted
	}

	ctx, cancel := context.WithTimeout(context.Background(), remoteRPCTimeout)
	defer cancel()
	client, err := connectRemoteClient(ctx, stateDir, target.serverSelector)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return classifyRemoteCLIExitCode(err, false)
	}
	defer client.Close(context.Background())

	var res remoteTrustCLIOutput
	if _, err := client.Call(ctx, "remote.trust", input, &res); err != nil {
		fmt.Fprintln(errOut, err)
		return remoteExecRPCExitCode(err)
	}
	if *jsonOut {
		return writeRemoteJSON(out, errOut, res)
	}
	printRemoteTrustSummary(res, trusted, out)
	return remoteExitOK
}

func printRemoteTrustUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  kong [-S <host>] remote trust [--list] [<device>] [--json]")
	fmt.Fprintln(w, "  kong [-S <host>] remote untrust <device> [--json]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "  --list           list the devices trusted on this device")
	fmt.Fprintln(w, "  --json           output JSON")
	fmt.Fprintln(w, "  --state-dir DIR  persistent state directory of the kong server to talk to")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Trust is set on the device that will run the commands.")
	fmt.Fprintln(w, "Only a device known from the Tailscale mesh needs it. Devices paired through")
	fmt.Fprintln(w, "iCloud or manually are allowed without extra setup.")
}

func printRemoteTrustSummary(res remoteTrustCLIOutput, trusted bool, out io.Writer) {
	if res.Host == "" {
		if len(res.TrustedHosts) == 0 {
			fmt.Fprintln(out, "No device is trusted for remote command execution.")
			fmt.Fprintln(out, "Devices paired through iCloud or manually never need trust.")
			return
		}
		fmt.Fprintln(out, "Devices allowed to run commands here through the Tailscale mesh:")
		for _, hostID := range res.TrustedHosts {
			fmt.Fprintf(out, "  %s\n", hostID)
		}
		return
	}
	if trusted {
		fmt.Fprintf(out, "%s is now allowed to run commands on this device.\n", res.Host)
		return
	}
	fmt.Fprintf(out, "%s is no longer allowed to run commands on this device.\n", res.Host)
}

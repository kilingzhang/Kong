//go:build !ios && !android

package servercli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"kong/internal/kongproto"
)

func dispatchDevicesGroup(target cliTarget, args []string) int {
	return dispatchDevicesGroupWithIO(target, args, os.Stdout, os.Stderr)
}

func dispatchDevicesGroupWithIO(target cliTarget, args []string, out, errOut io.Writer) int {
	sub := "list"
	var rest []string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = strings.ToLower(strings.TrimSpace(args[0]))
		rest = args[1:]
	} else {
		rest = args
	}
	switch sub {
	case "help":
		printDevicesUsage(out)
		return remoteExitOK
	case "list":
		return devicesListCommand(target, rest, out, errOut)
	case "add":
		return devicesAddCommand(target, rest, out, errOut)
	case "join":
		return devicesJoinCommand(target, rest, out, errOut)
	case "remove":
		return devicesChangeCommand(target, "remove", rest, out, errOut)
	case "rename":
		return devicesChangeCommand(target, "rename", rest, out, errOut)
	default:
		fmt.Fprintf(errOut, "unknown devices subcommand %q\n", args[0])
		printDevicesUsage(errOut)
		return remoteExitUsage
	}
}

func printDevicesUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  kong [-S <device>] devices [--all] [--json]       your devices")
	fmt.Fprintln(w, "  kong devices add [--json]                         show a code and a link for a new device")
	fmt.Fprintln(w, "  kong devices add <device> [--json]                add back a device your account shows")
	fmt.Fprintln(w, "  kong devices join <code|link> [--via <device>] [--json]")
	fmt.Fprintln(w, "  kong [-S <device>] devices remove <device> [--json]")
	fmt.Fprintln(w, "  kong [-S <device>] devices rename <device> <name> [--json]")
}

func devicesFlags(name string, target cliTarget, errOut io.Writer) (*flag.FlagSet, *string, *bool) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(errOut)
	stateDir := new(string)
	*stateDir = target.stateDir
	fs.StringVar(stateDir, "state-dir", target.stateDir, "persistent state directory")
	jsonOut := fs.Bool("json", false, "output JSON")
	return fs, stateDir, jsonOut
}

func devicesListCommand(target cliTarget, args []string, out, errOut io.Writer) int {
	fs, stateDir, jsonOut := devicesFlags("devices", target, errOut)
	all := fs.Bool("all", false, "include removed devices")
	if err := fs.Parse(reorderRemoteArgs(args, map[string]bool{"--state-dir": true, "-state-dir": true})); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return remoteExitOK
		}
		return remoteExitUsage
	}
	if fs.NArg() > 0 {
		printDevicesUsage(errOut)
		return remoteExitUsage
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteRPCTimeout)
	defer cancel()
	client, err := connectRemoteClient(ctx, *stateDir, target.serverSelector)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return classifyRemoteCLIExitCode(err, false)
	}
	defer client.Close(context.Background())
	var list kongproto.DevicesListOutput
	if err := client.Call(ctx, kongproto.DevicesListMethod, struct{}{}, &list); err != nil {
		fmt.Fprintln(errOut, err)
		return remoteExecRPCExitCode(err)
	}
	if *jsonOut {
		return writeRemoteJSON(out, errOut, list)
	}
	writeDevicesTable(out, list, *all)
	return remoteExitOK
}

// writeDevicesTable prints one line per device: name, kind, how it was
// added, and the start of its key.
func writeDevicesTable(out io.Writer, list kongproto.DevicesListOutput, all bool) {
	rows := [][4]string{{"NAME", "KIND", "ADDED", "KEY"}}
	for _, e := range list.Devices {
		if e.Removed && !all {
			continue
		}
		name := e.Name
		if name == "" {
			name = "(unnamed)"
		}
		if e.Key == list.Self {
			name += " (this device)"
		}
		added := e.AddedVia
		if e.Removed {
			added = "removed"
		}
		key := e.Key
		if len(key) > 12 {
			key = key[:12]
		}
		rows = append(rows, [4]string{name, e.Kind, added, key})
	}
	var widths [4]int
	for _, r := range rows {
		for i, c := range r {
			if n := len([]rune(c)); n > widths[i] {
				widths[i] = n
			}
		}
	}
	for _, r := range rows {
		fmt.Fprintf(out, "%-*s  %-*s  %-*s  %s\n", widths[0], r[0], widths[1], r[1], widths[2], r[2], r[3])
	}
}

func devicesChangeCommand(target cliTarget, verb string, args []string, out, errOut io.Writer) int {
	fs, stateDir, jsonOut := devicesFlags("devices "+verb, target, errOut)
	if err := fs.Parse(reorderRemoteArgs(args, map[string]bool{"--state-dir": true, "-state-dir": true})); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return remoteExitOK
		}
		return remoteExitUsage
	}
	pos := fs.Args()
	var method string
	var input any
	switch verb {
	case "remove":
		if len(pos) != 1 {
			printDevicesUsage(errOut)
			return remoteExitUsage
		}
		method, input = kongproto.DevicesRemoveMethod, kongproto.DevicesRemoveInput{Device: pos[0]}
	default:
		if len(pos) != 2 {
			printDevicesUsage(errOut)
			return remoteExitUsage
		}
		method, input = kongproto.DevicesRenameMethod, kongproto.DevicesRenameInput{Device: pos[0], Name: pos[1]}
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteRPCTimeout)
	defer cancel()
	client, err := connectRemoteClient(ctx, *stateDir, target.serverSelector)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return classifyRemoteCLIExitCode(err, false)
	}
	defer client.Close(context.Background())
	var res kongproto.DevicesChangeOutput
	if err := client.Call(ctx, method, input, &res); err != nil {
		fmt.Fprintln(errOut, err)
		return remoteExecRPCExitCode(err)
	}
	if *jsonOut {
		return writeRemoteJSON(out, errOut, res)
	}
	name := res.Device.Name
	if name == "" {
		name = res.Device.Key
	}
	if verb == "remove" {
		fmt.Fprintf(out, "Removed %s from your devices.\n", name)
	} else {
		fmt.Fprintf(out, "Renamed to %s.\n", name)
	}
	return remoteExitOK
}

// devicesAddCommand shows a code and a link another device joins with, or
// adds back a device the user's account shows.
func devicesAddCommand(target cliTarget, args []string, out, errOut io.Writer) int {
	fs, stateDir, jsonOut := devicesFlags("devices add", target, errOut)
	if err := fs.Parse(reorderRemoteArgs(args, map[string]bool{"--state-dir": true, "-state-dir": true})); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return remoteExitOK
		}
		return remoteExitUsage
	}
	if fs.NArg() > 1 {
		printDevicesUsage(errOut)
		return remoteExitUsage
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteRPCTimeout)
	defer cancel()
	client, err := connectRemoteClient(ctx, *stateDir, target.serverSelector)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return classifyRemoteCLIExitCode(err, false)
	}
	defer client.Close(context.Background())
	if fs.NArg() == 1 {
		var res kongproto.DevicesChangeOutput
		if err := client.Call(ctx, kongproto.DevicesAddMethod, kongproto.DevicesAddInput{Device: fs.Arg(0)}, &res); err != nil {
			fmt.Fprintln(errOut, err)
			return remoteExecRPCExitCode(err)
		}
		if *jsonOut {
			return writeRemoteJSON(out, errOut, res)
		}
		name := res.Device.Name
		if name == "" {
			name = res.Device.Key
		}
		fmt.Fprintf(out, "Added %s back to your devices.\n", name)
		return remoteExitOK
	}
	var code kongproto.DevicesCode
	if err := client.Call(ctx, kongproto.DevicesCodeMethod, struct{}{}, &code); err != nil {
		fmt.Fprintln(errOut, err)
		return remoteExecRPCExitCode(err)
	}
	if *jsonOut {
		return writeRemoteJSON(out, errOut, code)
	}
	writeDevicesCode(out, code, time.Now())
	return remoteExitOK
}

// writeDevicesCode prints a code the way the Add device sheet shows it.
func writeDevicesCode(out io.Writer, code kongproto.DevicesCode, now time.Time) {
	digits := code.Code
	if len(digits) == 6 {
		digits = digits[:3] + " " + digits[3:]
	}
	fmt.Fprintf(out, "Code: %s\n", digits)
	fmt.Fprintf(out, "Link: %s\n", code.Link)
	if left := code.ExpiresAt.Sub(now).Round(time.Minute); left > 0 {
		fmt.Fprintf(out, "Valid for %d minutes.\n", int(left.Minutes()))
	}
	fmt.Fprintln(out, "On the other device, open Kong, choose Join with a Code, and enter this code, or paste the link.")
	fmt.Fprintln(out, "From its command line: kong devices join <code> --via <this device>, or kong devices join <link>.")
}

// devicesJoinCommand makes this device join the user's devices with a code
// shown on a nearby device, or with a link.
func devicesJoinCommand(target cliTarget, args []string, out, errOut io.Writer) int {
	fs, stateDir, jsonOut := devicesFlags("devices join", target, errOut)
	via := fs.String("via", "", "the nearby device that shows the code")
	if err := fs.Parse(reorderRemoteArgs(args, map[string]bool{"--state-dir": true, "-state-dir": true, "--via": true, "-via": true})); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return remoteExitOK
		}
		return remoteExitUsage
	}
	if fs.NArg() < 1 {
		printDevicesUsage(errOut)
		return remoteExitUsage
	}
	if target.serverSelector != "" {
		fmt.Fprintln(errOut, "Run kong devices join on the device that joins, without -S.")
		return remoteExitUsage
	}
	raw := strings.TrimSpace(strings.Join(fs.Args(), ""))
	ctx, cancel := context.WithTimeout(context.Background(), devicesJoinTimeout)
	defer cancel()
	client, err := connectRemoteClient(ctx, *stateDir, "")
	if err != nil {
		fmt.Fprintln(errOut, err)
		return classifyRemoteCLIExitCode(err, false)
	}
	defer client.Close(context.Background())
	var in kongproto.DevicesJoinInput
	if _, linkErr := kongproto.ParseJoinLink(raw); linkErr == nil {
		in.Link = raw
	} else {
		code := normalizeJoinCode(raw)
		if !kongproto.ValidJoinCode(code) {
			fmt.Fprintln(errOut, "Enter the 6-digit code or the link shown on the other device.")
			return remoteExitUsage
		}
		var nearby kongproto.HostsDiscoverOutput
		if err := client.Call(ctx, "hosts.discover", struct{}{}, &nearby); err != nil {
			fmt.Fprintln(errOut, err)
			return remoteExecRPCExitCode(err)
		}
		card, err := pickNearbyForJoin(nearby.Hosts, *via)
		if err != nil {
			fmt.Fprintln(errOut, err)
			return remoteExitUsage
		}
		in.Card = &card
		in.Code = code
	}
	var list kongproto.DevicesListOutput
	if err := client.Call(ctx, kongproto.DevicesJoinMethod, in, &list); err != nil {
		fmt.Fprintln(errOut, err)
		return remoteExecRPCExitCode(err)
	}
	if *jsonOut {
		return writeRemoteJSON(out, errOut, list)
	}
	fmt.Fprintln(out, "Joined your devices.")
	writeDevicesTable(out, list, false)
	return remoteExitOK
}

// devicesJoinTimeout covers bringing up a link to a device seen only nearby
// before the join itself.
const devicesJoinTimeout = 45 * time.Second

// normalizeJoinCode drops the spaces and dashes people type in a code.
func normalizeJoinCode(s string) string {
	return strings.Map(func(r rune) rune {
		if r == ' ' || r == '-' {
			return -1
		}
		return r
	}, s)
}

// pickNearbyForJoin returns the card of the nearby device a code belongs to:
// the one via names, or the only one nearby.
func pickNearbyForJoin(hosts []kongproto.DiscoveredHost, via string) (kongproto.NodeCard, error) {
	var candidates []kongproto.DiscoveredHost
	for _, h := range hosts {
		if h.LinkCard().DeviceKey() != "" {
			candidates = append(candidates, h)
		}
	}
	names := func() string {
		var out []string
		for _, h := range candidates {
			out = append(out, h.Label)
		}
		return strings.Join(out, ", ")
	}
	via = strings.ToLower(strings.TrimSpace(via))
	if via == "" {
		switch len(candidates) {
		case 0:
			return kongproto.NodeCard{}, errors.New("No device nearby. Use the link from Add Device instead of the code.")
		case 1:
			return candidates[0].LinkCard(), nil
		default:
			return kongproto.NodeCard{}, fmt.Errorf("Several devices are nearby (%s). Name the one that shows the code with --via.", names())
		}
	}
	for _, h := range candidates {
		key := h.LinkCard().DeviceKey()
		if strings.EqualFold(strings.TrimSpace(h.Label), via) || key == via || (len(via) >= 8 && strings.HasPrefix(key, via)) {
			return h.LinkCard(), nil
		}
	}
	if len(candidates) == 0 {
		return kongproto.NodeCard{}, fmt.Errorf("%s isn't nearby. Use the link from Add Device instead of the code.", via)
	}
	return kongproto.NodeCard{}, fmt.Errorf("%s isn't nearby. Nearby: %s.", via, names())
}

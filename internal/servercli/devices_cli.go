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

	"github.com/skip2/go-qrcode"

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
	case "asks":
		return devicesAsksCommand(target, rest, out, errOut)
	case "accept", "decline":
		return devicesAnswerCommand(target, sub == "accept", rest, out, errOut)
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
	fmt.Fprintln(w, "  kong devices add [--json]                         print a link and its QR code")
	fmt.Fprintln(w, "  kong devices add <device> [--json]                add back a device your account shows")
	fmt.Fprintln(w, "  kong devices join <link> [--json]                 join with a link")
	fmt.Fprintln(w, "  kong devices join <nearby device> [--json]        ask a nearby device; prints the number to check")
	fmt.Fprintln(w, "  kong [-S <device>] devices asks [--json]          questions waiting on this device")
	fmt.Fprintln(w, "  kong [-S <device>] devices accept|decline [<number>]")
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
	for _, e := range list.Devices {
		if e.Key == list.Self && e.Removed {
			fmt.Fprintln(out, "\nThis device was removed from your devices. To come back: kong devices join <device or link>, or add it on one of them.")
		}
	}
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

// devicesAddCommand prints a link another device joins with, or adds back a
// device the user's account shows.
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
	var link kongproto.DevicesLink
	if err := client.Call(ctx, kongproto.DevicesLinkMethod, struct{}{}, &link); err != nil {
		fmt.Fprintln(errOut, err)
		return remoteExecRPCExitCode(err)
	}
	if *jsonOut {
		return writeRemoteJSON(out, errOut, link)
	}
	writeDevicesLink(out, link, time.Now())
	return remoteExitOK
}

// writeDevicesLink prints a link and its QR code the way Add Device shows
// them.
func writeDevicesLink(out io.Writer, link kongproto.DevicesLink, now time.Time) {
	if qr, err := qrcode.New(link.Link, qrcode.Low); err == nil {
		fmt.Fprint(out, qr.ToSmallString(false))
	}
	fmt.Fprintf(out, "Link: %s\n", link.Link)
	if left := link.ExpiresAt.Sub(now).Round(time.Minute); left > 0 {
		fmt.Fprintf(out, "Works once, for %d minutes.\n", int(left.Minutes()))
	}
	fmt.Fprintln(out, "On the other device, scan the QR code or open the link, then click Join.")
	fmt.Fprintln(out, "From its command line: kong devices join <link>.")
}

//go:build !ios && !android

package servercli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"kong/internal/kongproto"
)

// devicesJoinTimeout covers bringing up a link to a device seen only nearby
// before the ask or join itself.
const devicesJoinTimeout = 45 * time.Second

// devicesJoinCommand joins the user's devices with a link, or asks a nearby
// device to add this one and waits for its person to click Add (or Join).
func devicesJoinCommand(target cliTarget, args []string, out, errOut io.Writer) int {
	fs, stateDir, jsonOut := devicesFlags("devices join", target, errOut)
	if err := fs.Parse(reorderRemoteArgs(args, map[string]bool{"--state-dir": true, "-state-dir": true})); err != nil {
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
	raw := strings.TrimSpace(strings.Join(fs.Args(), " "))
	ctx, cancel := context.WithTimeout(context.Background(), devicesJoinTimeout)
	defer cancel()
	client, err := connectRemoteClient(ctx, *stateDir, "")
	if err != nil {
		fmt.Fprintln(errOut, err)
		return classifyRemoteCLIExitCode(err, false)
	}
	defer client.Close(context.Background())
	if l, linkErr := kongproto.ParseJoinLink(raw); linkErr == nil {
		list, err := client.DevicesJoin(ctx, kongproto.DevicesJoinInput{Link: raw})
		if err != nil {
			fmt.Fprintln(errOut, err)
			return remoteExecRPCExitCode(err)
		}
		if *jsonOut {
			return writeRemoteJSON(out, errOut, list)
		}
		fmt.Fprintf(out, "Joined %s's devices.\n", l.Card.Label)
		writeDevicesTable(out, list, false)
		return remoteExitOK
	}
	if strings.HasPrefix(strings.ToLower(raw), "kong://") {
		fmt.Fprintln(errOut, kongproto.ErrInvalidJoinLink.Error()+".")
		return remoteExitUsage
	}
	var nearby kongproto.HostsDiscoverOutput
	if err := client.Call(ctx, "hosts.discover", struct{}{}, &nearby); err != nil {
		fmt.Fprintln(errOut, err)
		return remoteExecRPCExitCode(err)
	}
	card, err := pickNearbyDevice(nearby.Hosts, raw)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return remoteExitUsage
	}
	ask, err := client.DevicesAskStart(ctx, card)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return remoteExecRPCExitCode(err)
	}
	if ask.Number != "" && !*jsonOut {
		button := "Add"
		if ask.Joining {
			button = "Join"
		}
		fmt.Fprintf(out, "Check that %s shows %s, then click %s on it.\n", ask.Name, kongproto.FormatAskNumber(ask.Number), button)
	}
	waitCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	for !ask.Done() {
		callCtx, cancelCall := context.WithTimeout(waitCtx, 40*time.Second)
		next, err := client.DevicesAskWait(callCtx, ask.ID)
		cancelCall()
		if waitCtx.Err() != nil {
			cctx, ccancel := context.WithTimeout(context.Background(), 10*time.Second)
			_ = client.DevicesAskCancel(cctx, ask.ID)
			ccancel()
			fmt.Fprintln(errOut, "Stopped asking.")
			return remoteExitUsage
		}
		if err != nil {
			fmt.Fprintln(errOut, err)
			return remoteExecRPCExitCode(err)
		}
		ask = next
	}
	if *jsonOut {
		return writeRemoteJSON(out, errOut, ask)
	}
	if ask.State == kongproto.AskAdded {
		if ask.Joining {
			fmt.Fprintf(out, "%s joined your devices.\n", ask.Name)
		} else {
			fmt.Fprintf(out, "%s added this device. It is one of your devices now.\n", ask.Name)
		}
		return remoteExitOK
	}
	fmt.Fprintln(errOut, askEndedText(ask))
	return remoteExitUsage
}

// askEndedText says how an ask that added nothing ended.
func askEndedText(ask kongproto.DevicesAskOutgoing) string {
	switch ask.State {
	case kongproto.AskDeclined:
		return fmt.Sprintf("%s didn't add this device.", ask.Name)
	case kongproto.AskExpired:
		return fmt.Sprintf("%s didn't answer in time.", ask.Name)
	case kongproto.AskCanceled:
		return "Stopped asking."
	}
	return ask.Error
}

// pickNearbyDevice returns the card of the nearby device a name, a key, or
// the start of a key names.
func pickNearbyDevice(hosts []kongproto.DiscoveredHost, name string) (kongproto.NodeCard, error) {
	var candidates []kongproto.DiscoveredHost
	for _, h := range hosts {
		if h.LinkCard().DeviceKey() != "" {
			candidates = append(candidates, h)
		}
	}
	want := strings.ToLower(strings.TrimSpace(name))
	for _, h := range candidates {
		key := h.LinkCard().DeviceKey()
		if strings.EqualFold(strings.TrimSpace(h.Label), want) || key == want || (len(want) >= 8 && strings.HasPrefix(key, want)) {
			return h.LinkCard(), nil
		}
	}
	if len(candidates) == 0 {
		return kongproto.NodeCard{}, fmt.Errorf("%s isn't nearby. Open Kong on it, or use a link from kong devices add.", name)
	}
	names := make([]string, 0, len(candidates))
	for _, h := range candidates {
		names = append(names, h.Label)
	}
	return kongproto.NodeCard{}, fmt.Errorf("%s isn't nearby. Nearby: %s.", name, strings.Join(names, ", "))
}

// devicesAsksCommand prints the questions waiting on a device.
func devicesAsksCommand(target cliTarget, args []string, out, errOut io.Writer) int {
	fs, stateDir, jsonOut := devicesFlags("devices asks", target, errOut)
	if err := fs.Parse(reorderRemoteArgs(args, map[string]bool{"--state-dir": true, "-state-dir": true})); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return remoteExitOK
		}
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
	asks, err := client.DevicesAsks(ctx)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return remoteExecRPCExitCode(err)
	}
	if *jsonOut {
		return writeRemoteJSON(out, errOut, asks)
	}
	writeDevicesQuestions(out, asks.Questions, time.Now())
	return remoteExitOK
}

// writeDevicesQuestions prints each question with its number and how to
// answer it.
func writeDevicesQuestions(out io.Writer, questions []kongproto.DevicesAskQuestion, now time.Time) {
	if len(questions) == 0 {
		fmt.Fprintln(out, "No device is asking.")
		return
	}
	for _, q := range questions {
		fmt.Fprintf(out, "%s  Number %s  (%s left)\n", askQuestionText(q), kongproto.FormatAskNumber(q.Number), q.ExpiresAt.Sub(now).Round(time.Second))
	}
	fmt.Fprintln(out, "Check that the other device shows the same number, then: kong devices accept <number>, or kong devices decline.")
}

func askQuestionText(q kongproto.DevicesAskQuestion) string {
	if q.Joining {
		return fmt.Sprintf("Join %s's devices?", q.Name)
	}
	return fmt.Sprintf("Add %s to your devices?", q.Name)
}

// devicesAnswerCommand adds the device that asks, or turns it away.
func devicesAnswerCommand(target cliTarget, accept bool, args []string, out, errOut io.Writer) int {
	verb := "decline"
	if accept {
		verb = "accept"
	}
	fs, stateDir, jsonOut := devicesFlags("devices "+verb, target, errOut)
	if err := fs.Parse(reorderRemoteArgs(args, map[string]bool{"--state-dir": true, "-state-dir": true})); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return remoteExitOK
		}
		return remoteExitUsage
	}
	number := kongproto.NormalizeAskNumber(strings.Join(fs.Args(), ""))
	ctx, cancel := context.WithTimeout(context.Background(), remoteRPCTimeout)
	defer cancel()
	client, err := connectRemoteClient(ctx, *stateDir, target.serverSelector)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return classifyRemoteCLIExitCode(err, false)
	}
	defer client.Close(context.Background())
	before, err := client.DevicesAsks(ctx)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return remoteExecRPCExitCode(err)
	}
	if len(before.Questions) == 0 {
		fmt.Fprintln(errOut, "No device is asking.")
		return remoteExitUsage
	}
	q := before.Questions[0]
	if number != "" && number != q.Number {
		fmt.Fprintf(errOut, "No question has the number %s. The one from %s shows %s.\n",
			kongproto.FormatAskNumber(number), q.Name, kongproto.FormatAskNumber(q.Number))
		return remoteExitUsage
	}
	after, err := client.DevicesAskAnswer(ctx, kongproto.DevicesAskAnswerInput{ID: q.ID, Number: number, Accept: accept})
	if err != nil {
		fmt.Fprintln(errOut, err)
		return remoteExecRPCExitCode(err)
	}
	if *jsonOut {
		return writeRemoteJSON(out, errOut, after)
	}
	switch {
	case accept && q.Joining:
		fmt.Fprintf(out, "Joined %s's devices.\n", q.Name)
	case accept:
		fmt.Fprintf(out, "Added %s to your devices.\n", q.Name)
	default:
		fmt.Fprintf(out, "Didn't add %s.\n", q.Name)
	}
	return remoteExitOK
}

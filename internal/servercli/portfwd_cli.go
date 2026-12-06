//go:build !ios && !android

package servercli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/portfwd"
)

// PortForwardCLIOptions configures an interactive or scripted TCP port forward session.
type PortForwardCLIOptions struct {
	LocalBind   string
	TargetHost  string
	TargetPort  int
	NodeID      string
	IdleTimeout time.Duration
	JSON        bool
	OnReady     func(kongproto.PortForwardRuleStatus)
}

// ParsePortForwardArg parses a port-forwarding spec in any of the forms:
//   - <port>
//   - <localPort>:<targetPort>
//   - <localPort>:<targetHost>:<targetPort>
//   - <localHost>:<localPort>:<targetHost>:<targetPort>
func ParsePortForwardArg(raw string) (localBind, targetHost string, targetPort int, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", 0, errors.New("port-forward spec is required (expected [localHost:]localPort:[targetHost:]targetPort)")
	}
	parts, err := splitColonOutsideBrackets(trimmed)
	if err != nil {
		return "", "", 0, err
	}

	var localHost, localPortStr, rawTargetHost, targetPortStr string
	switch len(parts) {
	case 1:
		localHost = "127.0.0.1"
		localPortStr = parts[0]
		rawTargetHost = "127.0.0.1"
		targetPortStr = parts[0]
	case 2:
		localHost = "127.0.0.1"
		localPortStr = parts[0]
		rawTargetHost = "127.0.0.1"
		targetPortStr = parts[1]
	case 3:
		localHost = "127.0.0.1"
		localPortStr = parts[0]
		rawTargetHost = parts[1]
		targetPortStr = parts[2]
	case 4:
		localHost = parts[0]
		localPortStr = parts[1]
		rawTargetHost = parts[2]
		targetPortStr = parts[3]
	default:
		return "", "", 0, fmt.Errorf("invalid port-forward spec %q (expected [localHost:]localPort:[targetHost:]targetPort)", raw)
	}

	if _, err := parsePortRange(localPortStr, 0, 65535); err != nil {
		return "", "", 0, fmt.Errorf("invalid local port %q: %w", localPortStr, err)
	}
	targetPort, err = parsePortRange(targetPortStr, 1, 65535)
	if err != nil {
		return "", "", 0, fmt.Errorf("invalid target port %q: %w", targetPortStr, err)
	}

	normLocalHost := portfwd.NormalizeHost(localHost)
	if normLocalHost == "" {
		normLocalHost = "127.0.0.1"
	}
	localBind, err = portfwd.NormalizeLocalBind(net.JoinHostPort(normLocalHost, strings.TrimSpace(localPortStr)), 0)
	if err != nil {
		return "", "", 0, err
	}

	targetHost = portfwd.NormalizeHost(rawTargetHost)
	if targetHost == "" {
		targetHost = "127.0.0.1"
	}
	if err := portfwd.ValidateTarget(targetHost, targetPort, true); err != nil {
		return "", "", 0, err
	}
	return localBind, targetHost, targetPort, nil
}

func splitColonOutsideBrackets(raw string) ([]string, error) {
	var parts []string
	start := 0
	depth := 0
	for i := 0; i < len(raw); i++ {
		switch raw[i] {
		case '[':
			if depth > 0 {
				return nil, fmt.Errorf("nested brackets in %q", raw)
			}
			depth++
		case ']':
			if depth == 0 {
				return nil, fmt.Errorf("unmatched ']' in %q", raw)
			}
			depth--
		case ':':
			if depth == 0 {
				parts = append(parts, raw[start:i])
				start = i + 1
			}
		}
	}
	if depth != 0 {
		return nil, fmt.Errorf("unclosed '[' in %q", raw)
	}
	parts = append(parts, raw[start:])
	return parts, nil
}

func parsePortRange(raw string, minPort, maxPort int) (int, error) {
	p, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || p < minPort || p > maxPort {
		return 0, fmt.Errorf("port must be between %d and %d", minPort, maxPort)
	}
	return p, nil
}

// RunPortForwardSession binds a local loopback listener backed by client and
// serves forwarded connections until ctx is cancelled.
func RunPortForwardSession(
	ctx context.Context,
	client *kongrpc.Client,
	opts PortForwardCLIOptions,
	out, errOut io.Writer,
) error {
	if client == nil {
		return kongrpc.ErrNotConnected
	}
	lm := portfwd.NewListenerManager(portfwd.ListenerManagerOptions{
		DialTunnel:  kongrpc.PortForwardDialFunc(client),
		IdleTimeout: opts.IdleTimeout,
	})
	status, err := lm.Open(kongproto.PortForwardSpec{
		RuleID:     "cli-portfwd",
		LocalBind:  opts.LocalBind,
		TargetHost: opts.TargetHost,
		TargetPort: opts.TargetPort,
		NodeID:     strings.TrimSpace(opts.NodeID),
	})
	if err != nil {
		if errOut != nil {
			fmt.Fprintf(errOut, "port-forward open failed: %v\n", err)
		}
		return err
	}
	defer lm.CloseAll()

	if opts.OnReady != nil {
		opts.OnReady(status)
	}
	if out != nil {
		if opts.JSON {
			_ = json.NewEncoder(out).Encode(status)
		} else {
			fmt.Fprintf(out, "Forwarding %s -> %s:%d\n", status.LocalAddr, status.TargetHost, status.TargetPort)
		}
	}

	<-ctx.Done()
	lm.CloseAll()
	return nil
}

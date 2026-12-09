//go:build !ios && !android

package kongd

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// listeningLocalPorts returns the unprivileged TCP ports that answer on this
// computer's localhost, without Kong's own.
func listeningLocalPorts(ctx context.Context) []int {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var ports []int
	switch runtime.GOOS {
	case "linux":
		for _, name := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
			raw, err := os.ReadFile(name)
			if err == nil {
				ports = append(ports, parseProcNetListeners(string(raw))...)
			}
		}
	case "windows":
		cmd := exec.CommandContext(ctx, "netstat", "-an")
		hideConsole(cmd)
		if raw, err := cmd.Output(); err == nil {
			ports = parseNetstatListeners(string(raw))
		}
	default:
		// lsof exits 1 when some process cannot be inspected; its output holds.
		raw, _ := exec.CommandContext(ctx, "lsof", "-nP", "-iTCP", "-sTCP:LISTEN", "-Fpcn").Output()
		ports = parseLsofListeners(string(raw))
	}
	slices.Sort(ports)
	return slices.Compact(ports)
}

// localhostPort returns the port of a listening address "host:port" that
// localhost reaches.
func localhostPort(address string) (int, bool) {
	i := strings.LastIndexByte(address, ':')
	if i < 0 {
		return 0, false
	}
	switch host := address[:i]; {
	case host == "*", host == "0.0.0.0", host == "[::]", host == "[::1]", strings.HasPrefix(host, "127."):
	default:
		return 0, false
	}
	port, err := strconv.Atoi(address[i+1:])
	return port, err == nil && port >= 1024 && port <= 65535
}

// parseLsofListeners reads `lsof -Fpcn` output.
func parseLsofListeners(out string) []int {
	var ports []int
	kong := false
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		switch line[0] {
		case 'p':
			kong = false
		case 'c':
			kong = strings.EqualFold(line[1:], "kong")
		case 'n':
			if port, ok := localhostPort(line[1:]); ok && !kong {
				ports = append(ports, port)
			}
		}
	}
	return ports
}

// parseNetstatListeners reads Windows `netstat -an`. A listener is a line with
// no peer, which holds whatever language names the state.
func parseNetstatListeners(out string) []int {
	var ports []int
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || !strings.HasPrefix(f[0], "TCP") || (f[2] != "0.0.0.0:0" && f[2] != "[::]:0") {
			continue
		}
		if port, ok := localhostPort(f[1]); ok {
			ports = append(ports, port)
		}
	}
	return ports
}

// parseProcNetListeners reads /proc/net/tcp and tcp6, whose addresses are the
// kernel's words in hex.
func parseProcNetListeners(table string) []int {
	var ports []int
	for _, line := range strings.Split(table, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 || f[3] != "0A" { // TCP_LISTEN
			continue
		}
		ip, portHex, ok := strings.Cut(f[1], ":")
		if !ok {
			continue
		}
		anyOrLoopback := strings.Trim(ip, "0") == "" ||
			(len(ip) == 8 && strings.HasSuffix(ip, "7F")) ||
			ip == "00000000000000000000000001000000"
		port, err := strconv.ParseUint(portHex, 16, 16)
		if anyOrLoopback && err == nil && port >= 1024 {
			ports = append(ports, int(port))
		}
	}
	return ports
}

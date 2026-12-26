//go:build windows

package resourcediag

import (
	"context"
	"strconv"
	"strings"
	"time"

	"kong/internal/childproc"
)

func discoverWindowsListeningPorts(ctx context.Context) []ListeningPort {
	entries, _ := discoverWindowsListeningPortsWithStatus(ctx, false)
	return entries
}

func discoverWindowsListeningPortsWithStatus(ctx context.Context, safetyProbe bool) ([]ListeningPort, bool) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := childproc.Command(ctx, "netstat", "-ano", "-p", "TCP").Output()
	if err != nil {
		return nil, false
	}
	seen := make(map[int]bool)
	var entries []ListeningPort
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 || !strings.EqualFold(fields[len(fields)-2], "LISTENING") {
			continue
		}
		pid, pErr := strconv.Atoi(fields[len(fields)-1])
		if pErr != nil || pid <= 1 {
			continue
		}
		local := fields[1]
		idx := strings.LastIndexByte(local, ':')
		if idx < 0 {
			continue
		}
		port, pErr := strconv.Atoi(local[idx+1:])
		if pErr != nil || port < minListeningPort(safetyProbe) || port > 65535 || seen[port] {
			continue
		}
		seen[port] = true
		entries = append(entries, ListeningPort{PID: pid, Port: port, Command: "tcp"})
	}
	return entries, true
}

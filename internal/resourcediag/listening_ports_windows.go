//go:build windows

package resourcediag

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"kong/internal/childproc"
)

func discoverWindowsListeningPorts(ctx context.Context, safetyProbe bool) ([]ListeningPort, bool) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// Without "-p TCP", which leaves out what listens on IPv6 alone.
	out, err := childproc.Command(ctx, "netstat", "-ano").Output()
	if err != nil {
		return nil, false
	}
	names := make(map[int]string)
	if table, err := SnapshotProcessTable(false); err == nil {
		for _, entry := range table {
			name := filepath.Base(entry.Comm)
			names[entry.PID] = strings.TrimSuffix(name, filepath.Ext(name))
		}
	}
	var listeners listenerSet
	for line := range strings.SplitSeq(string(out), "\n") {
		// A listener is a line with no peer, whatever language names its state.
		fields := strings.Fields(line)
		if len(fields) < 4 || !strings.HasPrefix(fields[0], "TCP") || (fields[2] != "0.0.0.0:0" && fields[2] != "[::]:0") {
			continue
		}
		pid, err := strconv.Atoi(fields[len(fields)-1])
		if err != nil || pid <= 1 {
			continue
		}
		name := names[pid]
		if !safetyProbe && strings.EqualFold(name, "kong") {
			continue
		}
		idx := strings.LastIndexByte(fields[1], ':')
		if idx < 0 {
			continue
		}
		port, err := strconv.Atoi(fields[1][idx+1:])
		if err != nil || port < minListeningPort(safetyProbe) || port > 65535 {
			continue
		}
		listeners.add(ListeningPort{PID: pid, Port: port, Command: name, Localhost: localhostReaches(fields[1][:idx])})
	}
	return listeners.ports, true
}

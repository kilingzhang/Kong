//go:build !ios && !android

package daemonctl

import (
	"context"
	"fmt"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"kong/internal/resourcediag"
	"os"
	"strings"
	"time"
)

var (
	processCommandLineLookup   = resourcediag.ProcessCommandLine
	unresponsiveConfirmTimeout = 1500 * time.Millisecond
	evictGracefulWait          = 600 * time.Millisecond
	evictKillWait              = 2 * time.Second
)

func splitCommandLine(cmdline string) []string {
	var tokens []string
	var cur strings.Builder
	inToken := false
	var quote byte
	for i := 0; i < len(cmdline); i++ {
		ch := cmdline[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
				continue
			}
			if quote == '"' && ch == '\\' && i+1 < len(cmdline) && cmdline[i+1] == '"' {
				cur.WriteByte('"')
				i++
				continue
			}
			cur.WriteByte(ch)
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			inToken = true
			continue
		}
		if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' {
			if inToken {
				tokens = append(tokens, cur.String())
				cur.Reset()
				inToken = false
			}
			continue
		}
		cur.WriteByte(ch)
		inToken = true
	}
	if inToken {
		tokens = append(tokens, cur.String())
	}
	return tokens
}

func pathBaseAny(p string) string {
	p = strings.TrimRight(strings.TrimSpace(p), `/\`)
	if idx := strings.LastIndexAny(p, `/\`); idx >= 0 {
		return p[idx+1:]
	}
	return p
}

func isKongServerCommandLine(cmdline string, resolved Config) bool {
	tokens := splitCommandLine(cmdline)
	if len(tokens) < 3 {
		return false
	}
	serverIdx := -1
	for i := 1; i+1 < len(tokens); i++ {
		if tokens[i] == "server" && tokens[i+1] == "run" {
			serverIdx = i
			break
		}
	}
	if serverIdx < 1 {
		return false
	}

	var hasStateDir, hasListen bool
	var stateDirVal, listenVal string
	for i := serverIdx + 2; i < len(tokens); i++ {
		tok := tokens[i]
		switch {
		case tok == "--state-dir" && i+1 < len(tokens):
			hasStateDir = true
			stateDirVal = tokens[i+1]
			i++
		case strings.HasPrefix(tok, "--state-dir="):
			hasStateDir = true
			stateDirVal = strings.TrimPrefix(tok, "--state-dir=")
		case tok == "--listen" && i+1 < len(tokens):
			hasListen = true
			listenVal = tokens[i+1]
			i++
		case strings.HasPrefix(tok, "--listen="):
			hasListen = true
			listenVal = strings.TrimPrefix(tok, "--listen=")
		}
	}

	stateDirMatches := false
	if hasStateDir && resolved.StateDir != "" {
		stateDirMatches = pathfmt.SameStateDir(stateDirVal, resolved.StateDir)
		if !stateDirMatches {
			return false
		}
	}
	if hasListen && resolved.Endpoint != "" {
		if strings.TrimSpace(listenVal) != strings.TrimSpace(resolved.Endpoint) {
			return false
		}
	}
	base := strings.TrimSuffix(strings.ToLower(pathBaseAny(tokens[0])), ".exe")
	return stateDirMatches || strings.Contains(base, "kong")
}

func waitProcessExit(ctx context.Context, pid int, maxWait time.Duration) bool {
	deadline := time.Now().Add(maxWait)
	for {
		if !ProcessAlive(pid) {
			return true
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return !ProcessAlive(pid)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func terminateAndWaitProcess(ctx context.Context, pid int) bool {
	if pid <= 1 || pid == os.Getpid() {
		return !ProcessAlive(pid)
	}
	terminateProcess(pid)
	if waitProcessExit(ctx, pid, evictGracefulWait) {
		return true
	}
	forceKillProcess(pid)
	return waitProcessExit(ctx, pid, evictKillWait)
}

func verifyRuntimePIDBelongsToServer(rec kongproto.RuntimeRecord, resolved Config) (bool, error) {
	if rec.PID <= 0 {
		return false, nil
	}
	if rec.PID == os.Getpid() {
		return false, fmt.Errorf("existing server pid %d is current process", rec.PID)
	}
	if rec.Endpoint != "" && resolved.Endpoint != "" && rec.Endpoint != resolved.Endpoint {
		return false, fmt.Errorf("runtime record at %s belongs to endpoint %q, not %q", resolved.RuntimePath(), rec.Endpoint, resolved.Endpoint)
	}
	cmdline, ok := processCommandLineLookup(rec.PID)
	if !ok || !isKongServerCommandLine(cmdline, resolved) {
		return false, nil
	}
	return true, nil
}

func removeStaleServerFiles(resolved Config, checkSocketAlive bool) {
	_ = os.Remove(resolved.RuntimePath())
	if !checkSocketAlive || isDeadUnixSocket(resolved.SocketPath) {
		_ = os.Remove(resolved.SocketPath)
	}
}

func reconcileExistingDaemonBeforeStart(ctx context.Context, resolved Config, expectedHID string) (*kongproto.StartResult, error) {
	rec, recErr := ReadRuntimeRecord(resolved.RuntimePath())
	if recErr != nil {
		if _, statErr := os.Lstat(resolved.SocketPath); statErr == nil {
			_ = os.Remove(resolved.SocketPath)
		}
		return nil, nil
	}
	if !ProcessAlive(rec.PID) {
		removeStaleServerFiles(resolved, false)
		return nil, nil
	}

	probeCtx, cancelProbe := context.WithTimeout(ctx, unresponsiveConfirmTimeout)
	st, err := ProbeStatus(probeCtx, resolved.SocketPath)
	cancelProbe()
	if err == nil && st.Running {
		if statusMatchesExpectedHostID(expectedHID, st) {
			return &kongproto.StartResult{Started: false, Adopted: true, Status: st}, nil
		}
		if !pathfmt.SameStateDir(st.StateDir, resolved.StateDir) {
			return nil, fmt.Errorf("refusing to take over %s: %w (serves %q, host %s)", resolved.SocketPath, ErrForeignServer, st.StateDir, st.HostID)
		}
		evictForeignSocketDaemon(ctx, resolved, st)
		return nil, nil
	}

	matched, err := verifyRuntimePIDBelongsToServer(rec, resolved)
	if err != nil {
		return nil, err
	}
	if !matched {
		// Recorded PID is no longer a Kong server for this state dir (e.g. OS PID reuse).
		removeStaleServerFiles(resolved, true)
		return nil, nil
	}

	_ = launchctlBootout(ctx, resolved.Endpoint)
	if !terminateAndWaitProcess(ctx, rec.PID) {
		return nil, fmt.Errorf("unresponsive Kong server pid %d did not exit", rec.PID)
	}
	removeStaleServerFiles(resolved, false)
	return nil, nil
}

// CleanupUnresponsiveServerForRun evicts an unresponsive Kong server recorded in
// runtime.json before removing a stale socket file during direct `server run`.
func CleanupUnresponsiveServerForRun(ctx context.Context, cfg Config) error {
	resolved, err := ResolveConfig(cfg)
	if err != nil {
		return err
	}
	rec, recErr := ReadRuntimeRecord(resolved.RuntimePath())
	if recErr != nil || rec.PID <= 0 || rec.PID == os.Getpid() || !ProcessAlive(rec.PID) {
		return nil
	}

	probeCtx, cancelProbe := context.WithTimeout(ctx, unresponsiveConfirmTimeout)
	st, err := ProbeStatus(probeCtx, resolved.SocketPath)
	cancelProbe()
	if err == nil && st.Running {
		return fmt.Errorf("server already running at %s", resolved.SocketPath)
	}

	matched, err := verifyRuntimePIDBelongsToServer(rec, resolved)
	if err != nil {
		return err
	}
	if !matched {
		removeStaleServerFiles(resolved, true)
		return nil
	}

	_ = launchctlBootout(ctx, resolved.Endpoint)
	if !terminateAndWaitProcess(ctx, rec.PID) {
		return fmt.Errorf("unresponsive Kong server pid %d did not exit", rec.PID)
	}
	removeStaleServerFiles(resolved, false)
	return nil
}

func evictUnresponsiveOnStop(ctx context.Context, resolved Config) {
	rec, recErr := ReadRuntimeRecord(resolved.RuntimePath())
	if recErr == nil && ProcessAlive(rec.PID) {
		if matched, err := verifyRuntimePIDBelongsToServer(rec, resolved); err == nil && matched {
			_ = launchctlBootout(ctx, resolved.Endpoint)
			_ = terminateAndWaitProcess(ctx, rec.PID)
			removeStaleServerFiles(resolved, false)
			return
		}
	}
	_ = launchctlBootout(ctx, resolved.Endpoint)
}

// stopOutdatedServer stops a server from before this protocol, which takes
// no server.stop (kongproto.ErrOutdatedServer). Its status page st still
// counts what server.stop refuses to cut, so the same refusals apply; then
// its process ends the way an unresponsive server's does.
func stopOutdatedServer(ctx context.Context, resolved Config, st kongproto.ServerStatus, opts StopOptions) error {
	if !opts.Force {
		if st.ActiveTurns > 0 {
			return kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, fmt.Sprintf("server has %d active turn(s); stopping requires confirmation (force)", st.ActiveTurns))
		}
		if st.ScreenViewers > 0 || st.ControlLeases > 0 {
			return kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, fmt.Sprintf("server is sharing the desktop (%d screen session(s), %d control lease(s)); stopping requires confirmation (force)", st.ScreenViewers, st.ControlLeases))
		}
	}
	if opts.IfIdle {
		active := 0
		for _, c := range st.Clients {
			if c.Connected {
				active++
			}
		}
		if active > 0 {
			return kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, fmt.Sprintf("server is busy (%d other active clients)", active))
		}
	}
	rec := kongproto.RuntimeRecord{PID: st.PID, Endpoint: resolved.Endpoint}
	if rec.PID <= 0 {
		if r, err := ReadRuntimeRecord(resolved.RuntimePath()); err == nil {
			rec = r
		}
	}
	_ = launchctlBootout(ctx, resolved.Endpoint)
	if matched, err := verifyRuntimePIDBelongsToServer(rec, resolved); err == nil && matched {
		_ = terminateAndWaitProcess(ctx, rec.PID)
	}
	if rec.PID > 0 && ProcessAlive(rec.PID) {
		return fmt.Errorf("the older Kong Server (pid %d) did not stop", rec.PID)
	}
	removeStaleServerFiles(resolved, true)
	return nil
}

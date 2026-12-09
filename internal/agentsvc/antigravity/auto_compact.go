//go:build !ios && !android

package antigravity

import (
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"kong/internal/agentproto"
)

// applyAntigravityAutoCompactWindowEnv returns env with the agy auto-compaction threshold set to
// window. A zero window drops any inherited override so the agy default applies.
func applyAntigravityAutoCompactWindowEnv(env []string, window int64) []string {
	key := agentproto.AntigravityAutoCompactEnvKey
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if k, _, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, key) {
			continue
		}
		out = append(out, kv)
	}
	if window > 0 {
		out = append(out, key+"="+strconv.FormatInt(window, 10))
	}
	return out
}

// antigravityAutoCompactWindowFromEnv reports the auto-compaction threshold a process was spawned
// with, or 0 when it inherited the agy default.
func antigravityAutoCompactWindowFromEnv(env []string) int64 {
	key := agentproto.AntigravityAutoCompactEnvKey
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !strings.EqualFold(k, key) {
			continue
		}
		window, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			return 0
		}
		return agentproto.NormalizeAntigravityAutoCompactWindow(window)
	}
	return 0
}

// antigravityClientNeedsRespawnLocked reports whether cur must be replaced before reuse: it was
// spawned for another workspace or with a different auto-compaction window.
func (d *Driver) antigravityClientNeedsRespawnLocked(cur *agyACPClient, wantDir string) bool {
	if antigravityClientBehindWindow(cur, agentproto.NormalizeAntigravityAutoCompactWindow(d.agy.auth.persisted.AutoCompactWindow)) {
		return true
	}
	wantDir = strings.TrimSpace(wantDir)
	return wantDir != "" && filepath.Clean(cur.spec.Dir) != filepath.Clean(wantDir)
}

// antigravityClientBehindWindow reports whether a spawned agy process still uses a different
// auto-compaction window than the saved one.
func antigravityClientBehindWindow(client *agyACPClient, window int64) bool {
	return client != nil && antigravityAutoCompactWindowFromEnv(client.spec.Env) != window
}

// recycleIdleAntigravityClients replaces spawned agy processes that have no work in flight. Busy
// processes keep serving until their turn ends; the next client request respawns them.
func (d *Driver) recycleIdleAntigravityClients() (restarted, deferred bool) {
	if d.hasAntigravityBackgroundWork(time.Now()) {
		return false, true
	}
	d.agy.rt.mu.Lock()
	clients := []*agyACPClient{d.agy.rt.client, d.agy.rt.restrictedClient}
	d.agy.rt.mu.Unlock()
	for _, client := range clients {
		clientRestarted, clientDeferred := d.recycleAntigravityClientIf(client, "")
		restarted = restarted || clientRestarted
		deferred = deferred || clientDeferred
	}
	return restarted, deferred
}

// RestartRuntime implements agentsvc.RuntimeRestarter. Without force it only recycles when
// no work is in flight; with force it tears both client slots down the same way a credential
// change does, so the next request respawns with fresh settings.
func (d *Driver) RestartRuntime(force bool) (restarted bool, deferred bool) {
	d.agy.rt.mu.Lock()
	hasClient := d.hasAnyAntigravityClientLocked()
	closing := d.agy.rt.closing
	d.agy.rt.mu.Unlock()
	if !hasClient || closing {
		return false, false
	}
	if !force && d.hasAntigravityBackgroundWork(time.Now()) {
		return false, true
	}
	if force {
		return d.recycleAntigravityClient()
	}
	return d.recycleIdleAntigravityClients()
}

package gateway

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/client/prefs"
	"kong/internal/kongproto"
)

type nodeConfigTask struct {
	nodeID      string
	gatewayGen  uint64
	replaceNC   *kongproto.NodeConfig
	mutate      func(*kongproto.NodeConfig)
	apiKey      *string
	clearAPIKey bool
	onDone      func(kongproto.NodeConfig, error)
}

// nodeConfigQueue serializes per-node config.node.get / config.node.set mutations
// so concurrent edits on the same host never race or overwrite each other.
type nodeConfigQueue struct {
	mu        sync.Mutex
	running   map[string]bool
	pending   map[string][]nodeConfigTask
	confirmed map[string]kongproto.NodeConfig
}

func newNodeConfigQueue() *nodeConfigQueue {
	return &nodeConfigQueue{
		running:   make(map[string]bool),
		pending:   make(map[string][]nodeConfigTask),
		confirmed: make(map[string]kongproto.NodeConfig),
	}
}

func (q *nodeConfigQueue) reset() {
	if q == nil {
		return
	}
	q.mu.Lock()
	clear(q.pending)
	clear(q.running)
	clear(q.confirmed)
	q.mu.Unlock()
}

func (q *nodeConfigQueue) noteConfirmed(qKey string, nc kongproto.NodeConfig) {
	if q == nil {
		return
	}
	nc = kongproto.CloneNodeConfig(nc)
	kongproto.StripNodeConfigSecrets(&nc)
	q.mu.Lock()
	if q.confirmed == nil {
		q.confirmed = make(map[string]kongproto.NodeConfig)
	}
	q.confirmed[qKey] = nc
	q.mu.Unlock()
}

func (q *nodeConfigQueue) enqueue(qKey string, seed *kongproto.NodeConfig, task nodeConfigTask) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.running == nil {
		q.running = make(map[string]bool)
	}
	if q.pending == nil {
		q.pending = make(map[string][]nodeConfigTask)
	}
	if q.confirmed == nil {
		q.confirmed = make(map[string]kongproto.NodeConfig)
	}
	if seed != nil {
		if _, ok := q.confirmed[qKey]; !ok {
			cp := kongproto.CloneNodeConfig(*seed)
			kongproto.StripNodeConfigSecrets(&cp)
			q.confirmed[qKey] = cp
		}
	}
	q.pending[qKey] = append(q.pending[qKey], task)
	if q.running[qKey] {
		return false
	}
	q.running[qKey] = true
	return true
}

func (q *nodeConfigQueue) popLocked(qKey string) (nodeConfigTask, bool) {
	list := q.pending[qKey]
	if len(list) == 0 {
		delete(q.running, qKey)
		return nodeConfigTask{}, false
	}
	task := list[0]
	if len(list) == 1 {
		delete(q.pending, qKey)
	} else {
		q.pending[qKey] = list[1:]
	}
	return task, true
}

// NoteServerNodeConfig records an authoritative server-delivered NodeConfig snapshot
// for nodeID so queued local mutations compose on top of current server state.
func (s *ProfileSync) NoteServerNodeConfig(nodeID string, nc kongproto.NodeConfig) {
	if s == nil || s.host == nil || s.nodeQueue == nil {
		return
	}
	s.nodeQueue.noteConfirmed(s.host.TargetNodeID(nodeID), nc)
}

// MutateNodeConfigAsync safely fetches (if uncached), mutates, and persists
// target nodeID's NodeConfig serially without clobbering sibling fields.
func (s *ProfileSync) MutateNodeConfigAsync(nodeID string, mutate func(*kongproto.NodeConfig), apiKey *string, clearAPIKey bool, onDone func(kongproto.NodeConfig, error)) {
	s.enqueueNodeConfigTask(nodeID, nil, mutate, apiKey, clearAPIKey, onDone)
}

// PushNodeConfigAsync replaces machine-local NodeConfig on target nodeID via
// config.node.set, serialized through the per-node mutation queue.
func (s *ProfileSync) PushNodeConfigAsync(nodeID string, nc kongproto.NodeConfig, apiKey *string, clearAPIKey bool, onDone func(kongproto.NodeConfig, error)) {
	cp := kongproto.CloneNodeConfig(nc)
	kongproto.StripNodeConfigSecrets(&cp)
	s.enqueueNodeConfigTask(nodeID, &cp, nil, apiKey, clearAPIKey, onDone)
}

func (s *ProfileSync) enqueueNodeConfigTask(nodeID string, replaceNC *kongproto.NodeConfig, mutate func(*kongproto.NodeConfig), apiKey *string, clearAPIKey bool, onDone func(kongproto.NodeConfig, error)) {
	if s == nil || s.host == nil {
		return
	}
	gw := s.host.Gateway()
	if gw == nil {
		if onDone != nil {
			s.host.PostUIUpdate(func() {
				onDone(kongproto.NodeConfig{}, context.Canceled)
			})
		}
		return
	}
	if s.nodeQueue == nil {
		s.mu.Lock()
		if s.nodeQueue == nil {
			s.nodeQueue = newNodeConfigQueue()
		}
		s.mu.Unlock()
	}
	qKey := s.host.TargetNodeID(nodeID)

	var seedPtr *kongproto.NodeConfig
	if replaceNC == nil && mutate != nil {
		if cached, ok := s.host.NodeConfigFor(nodeID); ok {
			seedCopy := kongproto.CloneNodeConfig(cached)
			seedPtr = &seedCopy
			opt := kongproto.CloneNodeConfig(cached)
			mutate(&opt)
			kongproto.StripNodeConfigSecrets(&opt)
			s.host.StoreNodeConfig(nodeID, opt)
		}
	}

	task := nodeConfigTask{
		nodeID:      nodeID,
		gatewayGen:  s.currentGatewayGen(),
		replaceNC:   replaceNC,
		mutate:      mutate,
		apiKey:      apiKey,
		clearAPIKey: clearAPIKey,
		onDone:      onDone,
	}
	if !s.nodeQueue.enqueue(qKey, seedPtr, task) {
		return
	}
	if s.host.IsInlineTestGateway() {
		s.drainNodeConfigQueue(s.nodeQueue, qKey)
		return
	}
	s.host.RunAgentRPC(func() {
		s.drainNodeConfigQueue(s.nodeQueue, qKey)
	})
}

func (s *ProfileSync) drainNodeConfigQueue(q *nodeConfigQueue, qKey string) {
	for {
		q.mu.Lock()
		task, ok := q.popLocked(qKey)
		if !ok {
			q.mu.Unlock()
			return
		}
		base, hasConfirmed := q.confirmed[qKey]
		q.mu.Unlock()

		out, err := s.executeNodeConfigTask(q, qKey, task, base, hasConfirmed)

		q.mu.Lock()
		sameGen := s.currentGatewayGen() == task.gatewayGen
		if err == nil && sameGen {
			out = kongproto.CloneNodeConfig(out)
			kongproto.StripNodeConfigSecrets(&out)
			q.confirmed[qKey] = kongproto.CloneNodeConfig(out)
		}
		rollbackNC, hasRollback := q.confirmed[qKey]
		rollbackNC = kongproto.CloneNodeConfig(rollbackNC)
		morePending := len(q.pending[qKey]) > 0
		if !morePending {
			delete(q.running, qKey)
		}
		q.mu.Unlock()

		if !sameGen {
			if task.onDone != nil {
				doneFn := task.onDone
				s.host.PostUIUpdate(func() {
					doneFn(kongproto.NodeConfig{}, context.Canceled)
				})
			}
			continue
		}
		if err == nil {
			if !morePending {
				s.host.StoreNodeConfig(task.nodeID, out)
			}
			applied := out
			doneFn := task.onDone
			isLocal := qKey == ""
			if isLocal || doneFn != nil {
				s.host.PostUIUpdate(func() {
					if isLocal && !morePending {
						s.host.OnLocalNodeConfigUpdated(applied)
					}
					if doneFn != nil {
						doneFn(applied, nil)
					}
				})
			}
			continue
		}
		if !morePending && hasRollback && task.replaceNC == nil {
			s.host.StoreNodeConfig(task.nodeID, rollbackNC)
			rev := rollbackNC
			doneFn := task.onDone
			isLocal := qKey == ""
			errCopy := err
			if isLocal || doneFn != nil {
				s.host.PostUIUpdate(func() {
					if isLocal {
						s.host.OnLocalNodeConfigUpdated(rev)
					}
					if doneFn != nil {
						doneFn(rev, errCopy)
					}
				})
			}
			continue
		}
		if task.onDone != nil {
			doneFn := task.onDone
			errCopy := err
			outCopy := out
			s.host.PostUIUpdate(func() {
				doneFn(outCopy, errCopy)
			})
		}
	}
}

func (s *ProfileSync) executeNodeConfigTask(q *nodeConfigQueue, qKey string, task nodeConfigTask, base kongproto.NodeConfig, hasConfirmed bool) (kongproto.NodeConfig, error) {
	if s.currentGatewayGen() != task.gatewayGen {
		return kongproto.NodeConfig{}, context.Canceled
	}
	gw := s.host.Gateway()
	if gw == nil {
		return kongproto.NodeConfig{}, context.Canceled
	}
	if task.replaceNC != nil {
		base = *task.replaceNC
	} else if !hasConfirmed {
		if cNC, cOK := s.host.NodeConfigFor(task.nodeID); cOK {
			base = cNC
		} else {
			ctxGet, cancelGet := context.WithTimeout(context.Background(), 6*time.Second)
			var fetched kongproto.NodeConfig
			_, getErr := gw.CallNode(ctxGet, qKey, "config.node.get", struct{}{}, &fetched)
			cancelGet()
			if getErr != nil {
				return kongproto.NodeConfig{}, getErr
			}
			if s.currentGatewayGen() != task.gatewayGen {
				return kongproto.NodeConfig{}, context.Canceled
			}
			fetched = kongproto.CloneNodeConfig(fetched)
			kongproto.StripNodeConfigSecrets(&fetched)
			q.noteConfirmed(qKey, fetched)
			base = kongproto.CloneNodeConfig(fetched)
		}
	}

	wireNC := kongproto.CloneNodeConfig(base)
	kongproto.StripNodeConfigSecrets(&wireNC)
	if task.mutate != nil {
		task.mutate(&wireNC)
	}
	if task.apiKey != nil && strings.TrimSpace(*task.apiKey) != "" {
		wireNC.Translation.APIKey = strings.TrimSpace(*task.apiKey)
	}
	if task.clearAPIKey {
		wireNC.Translation.ClearAPIKey = true
	}

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var out kongproto.NodeConfig
	_, err := gw.CallNode(ctx, qKey, "config.node.set", kongproto.NodeConfigSetInput{Config: wireNC}, &out)
	return out, err
}

// FetchNodeConfigAsync fetches authoritative NodeConfig for target nodeID via config.node.get.
func (s *ProfileSync) FetchNodeConfigAsync(nodeID string, onDone func(kongproto.NodeConfig, error)) {
	if s == nil || s.host == nil {
		return
	}
	gw := s.host.Gateway()
	if gw == nil {
		return
	}
	target := s.host.TargetNodeID(nodeID)
	gen := s.currentGatewayGen()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var out kongproto.NodeConfig
		_, err := gw.CallNode(ctx, target, "config.node.get", struct{}{}, &out)
		if s.currentGatewayGen() != gen {
			return
		}
		if err == nil {
			out = kongproto.CloneNodeConfig(out)
			kongproto.StripNodeConfigSecrets(&out)
			s.host.StoreNodeConfig(nodeID, out)
			s.NoteServerNodeConfig(nodeID, out)
		}
		if err == nil && target == "" {
			applied := out
			s.host.PostUIUpdate(func() {
				s.host.OnLocalNodeConfigUpdated(applied)
				if onDone != nil {
					onDone(applied, nil)
				}
			})
			return
		}
		if onDone != nil {
			s.host.PostUIUpdate(func() {
				onDone(out, err)
			})
		}
	}()
}

// EnsureNodeConfigLoadedAsync fetches serverID's NodeConfig when missing or forced.
func (s *ProfileSync) EnsureNodeConfigLoadedAsync(serverID string, force bool) {
	if s == nil || s.host == nil {
		return
	}
	sid := strings.TrimSpace(serverID)
	if sid == "" {
		sid = LocalServerID
	}
	if !s.host.HasControlBackendFor(sid) {
		return
	}
	if !force {
		if _, ok := s.host.NodeConfigFor(sid); ok {
			return
		}
	}
	s.FetchNodeConfigAsync(sid, nil)
}

// ApplyLocalNodeConfigToPrefs mirrors the ingress node's machine-local NodeConfig
// fields into in-memory Preferences so client settings screens reflect server state.
func ApplyLocalNodeConfigToPrefs(p *prefs.Preferences, nc kongproto.NodeConfig) {
	if p == nil {
		return
	}
	p.Interface.FavoriteModels = slices.Clone(nc.Integrations.FavoriteModels)
	p.Integrations.AutoUpdateEngines = nc.Integrations.AutoUpdateEngines
	p.Integrations.RuntimeUpdatePolicy = nc.Integrations.RuntimeUpdatePolicy
	p.Integrations.RuntimeCheckIntervalHours = nc.Integrations.RuntimeCheckIntervalHours
	p.Integrations.AgentMode = nc.Integrations.AgentMode
	p.Integrations.CodexBinaryPath = nc.Integrations.CodexBinaryPath
	p.Integrations.AgentChannel = nc.Integrations.AgentChannel
	p.Integrations.AntigravityMode = nc.Integrations.AntigravityMode
	p.Integrations.AntigravityBinaryPath = nc.Integrations.AntigravityBinaryPath
	p.Integrations.AntigravityChannel = nc.Integrations.AntigravityChannel
	p.Integrations.ClaudeBinaryPath = nc.Integrations.ClaudeBinaryPath
	p.Integrations.CursorBinaryPath = nc.Integrations.CursorBinaryPath
	p.Integrations.OpenCodeBinaryPath = nc.Integrations.OpenCodeBinaryPath
	p.Integrations.GrokBinaryPath = nc.Integrations.GrokBinaryPath
	p.Integrations.PiBinaryPath = nc.Integrations.PiBinaryPath
	p.Integrations.KimiBinaryPath = nc.Integrations.KimiBinaryPath
	if nc.Terminal.ShellMode != "" {
		p.Terminal.ShellMode = nc.Terminal.ShellMode
	}
	p.Terminal.CustomShell = nc.Terminal.CustomShell
	p.Network.IrohFixedRelayURL = strings.TrimSpace(nc.Network.IrohFixedRelayURL)
	if nc.ClientState.SkippedVersion != "" || p.Updates.SkippedVersion != "" {
		p.Updates.SkippedVersion = nc.ClientState.SkippedVersion
	}
	if nc.ClientState.LastCheckedAt != "" || p.Updates.LastCheckedAt != "" {
		p.Updates.LastCheckedAt = nc.ClientState.LastCheckedAt
	}
	if nc.ClientState.LastReportedCrashKey != "" || p.Developer.LastReportedCrashKey != "" {
		p.Developer.LastReportedCrashKey = nc.ClientState.LastReportedCrashKey
	}
}

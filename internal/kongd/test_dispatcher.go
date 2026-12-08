//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/antigravity"
	"kong/internal/agentsvc/codex"
	"kong/internal/agentsvc/fake"
	"kong/internal/agentsvc/sched/goal"
	"kong/internal/agentsvc/sched/orchestrator"
	"kong/internal/agentsvc/sched/swarm"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// InMemoryAgentDispatcher dispatches Kong Server agent/CLI/FS/Git/draft/config RPCs
// directly against an in-memory *agentsvc.Service with zero sockets, goroutines, or
// disk server bootstrap. Intended strictly for pure in-memory FakeGateway UI tests.
type InMemoryAgentDispatcher struct {
	srv         *Server
	mu          sync.Mutex
	meshProfile kongproto.MeshProfile
	nodeConfig  kongproto.NodeConfig
	wsLayout    kongproto.WorkspaceLayoutDocument
}

// NewInMemoryAgentDispatcher creates a lightweight in-memory RPC dispatcher over svc.
func NewInMemoryAgentDispatcher(svc *agentsvc.Service) *InMemoryAgentDispatcher {
	srv := &Server{
		agent:     svc,
		goMethods: make(map[string]goMethodEntry),
		clients:   make(map[string]*clientState),
		agentSubState: agentSubscriptionState{
			agentSubs:  make(map[string]map[*clientState]struct{}),
			clientSubs: make(map[*clientState]map[string]struct{}),
		},
	}
	if svc != nil {
		goalMod := goal.New(svc)
		orcMod := orchestrator.New(svc)
		swarmMod := swarm.New(svc)
		goalMod.SetSwarmPendingInspector(swarmMod)
		srv.sched = &SchedulingRuntime{
			Goal:         goalMod,
			Orchestrator: orcMod,
			Swarm:        swarmMod,
		}
		if _, hasCodex := svc.DriverForEngine(agentproto.EngineCodex); !hasCodex {
			svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
		}
		if _, hasAgy := svc.DriverForEngine(agentproto.EngineAntigravity); !hasAgy {
			svc.RegisterDriver(antigravity.NewDriver(antigravity.Options{Service: svc}))
		}
		if _, hasFake := svc.DriverForEngine(agentproto.EngineFake); !hasFake {
			var fakeAssetsDir string
			if strings.TrimSpace(svc.StateDir()) != "" {
				fakeAssetsDir = filepath.Join(svc.StateDir(), "fake-demo-assets")
			}
			svc.RegisterDriver(fake.NewDemoDriver(svc, fakeAssetsDir, 0))
		}
	}
	srv.registerFSMethods()
	srv.registerWorktreeMethods()
	srv.registerWorkspacePortMethods()
	srv.registerResourceProtectionMethods()
	return &InMemoryAgentDispatcher{
		srv:         srv,
		meshProfile: kongproto.DefaultMeshProfile(),
		nodeConfig:  kongproto.DefaultNodeConfig(kongproto.ServerSettings{}),
	}
}

// AttachFakeClient registers an in-memory fakeagent ProviderDriver onto the wrapped agentsvc.Service
// so integration tests can drive turns with EngineFake without real CLIs.
func (d *InMemoryAgentDispatcher) AttachFakeClient(client any) *fake.Driver {
	if d == nil || d.srv == nil || d.srv.agent == nil {
		return nil
	}
	drv := fake.NewDriverWithClientAny(d.srv.agent, client)
	d.srv.agent.RegisterDriver(drv)
	return drv
}

// Dispatch executes one Kong Server RPC method against the wrapped *agentsvc.Service.
func (d *InMemoryAgentDispatcher) Dispatch(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	if d == nil || d.srv == nil || d.srv.agent == nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "agent service unavailable")
	}
	owner := kongproto.Principal{
		Kind:      "peer",
		Admission: kongproto.AdmissionPeerCredentials,
		Transport: "internal",
		Display:   "in-memory-test",
	}
	caller := newClientState("in-memory", owner, nil, nil)
	var (
		raw    json.RawMessage
		apiErr *kongproto.APIError
	)
	switch {
	case method == "config.mesh.get":
		d.mu.Lock()
		mp := d.meshProfile
		d.mu.Unlock()
		raw, apiErr = marshalResp(mp)
	case method == "config.mesh.set":
		var in kongproto.MeshProfileSetInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		d.mu.Lock()
		cur := d.meshProfile
		next := kongrpc.ReconcileClientMeshProfileSet(cur, in.Base, in.Profile)
		nowMs := time.Now().UnixMilli()
		applyMeshProfileCommitMetadata(cur, &next, nowMs)
		if !meshProfileContentEqual(cur, next) {
			next.Revision = cur.Revision + 1
			next.UpdatedAtUnixMs = nowMs
			d.meshProfile = next
		} else {
			next = cur
		}
		d.mu.Unlock()
		d.srv.applyMeshProfileSideEffects(next)
		raw, apiErr = marshalResp(next)
	case method == "config.node.get":
		d.mu.Lock()
		nc := d.nodeConfig
		d.mu.Unlock()
		raw, apiErr = marshalResp(nc)
	case method == "config.node.set":
		var in kongproto.NodeConfigSetInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		next := kongproto.CloneNodeConfig(in.Config)
		kongproto.StripNodeConfigSecrets(&next)
		kongrpc.NormalizeNodeConfig(&next)
		d.mu.Lock()
		next.Revision = d.nodeConfig.Revision + 1
		d.nodeConfig = next
		d.mu.Unlock()
		raw, apiErr = marshalResp(next)
	case method == "workspace.layout.get":
		d.mu.Lock()
		wl := d.wsLayout
		d.mu.Unlock()
		raw, apiErr = marshalResp(wl)
	case method == "workspace.layout.put":
		var in kongproto.WorkspaceLayoutDocument
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		d.mu.Lock()
		in.Revision = d.wsLayout.Revision + 1
		d.wsLayout = in
		d.mu.Unlock()
		raw, apiErr = marshalResp(in)
	case strings.HasPrefix(method, "provider."):
		raw, apiErr = d.srv.dispatchProviderMethod(ctx, caller, method, params)
	case strings.HasPrefix(method, "kong.cli."):
		raw, apiErr = d.srv.dispatchCLIRuntimeMethod(ctx, caller, method, params)
	case method == "draft.list":
		raw, apiErr = marshalResp(DraftListOutput{Drafts: d.srv.agent.ListDrafts()})
	case method == "draft.get":
		var in DraftGetInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		if dr, ok := d.srv.agent.GetDraft(strings.TrimSpace(in.Key)); ok {
			raw, apiErr = marshalResp(DraftGetOutput{Found: true, Draft: &dr})
		} else {
			raw, apiErr = marshalResp(DraftGetOutput{})
		}
	case method == "draft.put":
		var in DraftPutInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		saved, changed, err := d.srv.agent.PutDraft(in.Draft)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		raw, apiErr = marshalResp(DraftPutOutput{Saved: true, Changed: changed, Draft: saved})
	case method == "draft.delete":
		var in DraftDeleteInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		deleted, err := d.srv.agent.DeleteDraft(strings.TrimSpace(in.Key))
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
		}
		raw, apiErr = marshalResp(DraftDeleteOutput{Deleted: deleted, Key: strings.TrimSpace(in.Key)})
	case method == "usage.limits":
		snap := kongproto.LimitsSnapshot{
			HostID: "host:test-local",
			ReadAt: time.Now().Format(time.RFC3339),
		}
		snap.Accounts = append(snap.Accounts, d.srv.agent.CachedDriverUsageLimits()...)
		raw, apiErr = marshalResp(snap)
	default:
		if entry, ok := d.srv.goMethods[method]; ok && entry.handler != nil {
			res, gErr := entry.handler(ctx, owner, params)
			if gErr != nil {
				apiErr = gErr
			} else {
				raw, apiErr = marshalResp(res)
			}
		} else {
			raw, apiErr = d.srv.dispatchAgentMethod(ctx, caller, method, params)
		}
	}
	if apiErr != nil {
		return nil, apiErr
	}
	return raw, nil
}

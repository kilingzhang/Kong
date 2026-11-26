//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/sched/goal"
	"kong/internal/agentsvc/sched/orchestrator"
	"kong/internal/agentsvc/sched/swarm"
)

// InMemoryAgentDispatcher dispatches Kong Server agent/CLI/FS/Git/draft/config RPCs
// directly against an in-memory *agentsvc.Service with zero sockets, goroutines, or
// disk server bootstrap. Intended strictly for pure in-memory FakeGateway UI tests.
type InMemoryAgentDispatcher struct {
	srv         *Server
	mu          sync.Mutex
	meshProfile MeshProfile
	nodeConfig  NodeConfig
	wsLayout    WorkspaceLayoutDocument
}

// NewInMemoryAgentDispatcher creates a lightweight in-memory RPC dispatcher over svc.
func NewInMemoryAgentDispatcher(svc *agentsvc.Service) *InMemoryAgentDispatcher {
	srv := &Server{
		agent:     svc,
		goMethods: make(map[string]goMethodEntry),
		agentSubs: make(map[string]map[*controlConn]struct{}),
		connSubs:  make(map[*controlConn]map[string]struct{}),
		clients:   make(map[string]*clientState),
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
	}
	srv.registerFSMethods()
	srv.registerWorktreeMethods()
	srv.registerWorkspacePortMethods()
	srv.registerResourceProtectionMethods()
	return &InMemoryAgentDispatcher{
		srv:         srv,
		meshProfile: DefaultMeshProfile(),
		nodeConfig:  DefaultNodeConfig(ServerSettings{}),
	}
}

// Dispatch executes one Kong Server RPC method against the wrapped *agentsvc.Service.
func (d *InMemoryAgentDispatcher) Dispatch(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	if d == nil || d.srv == nil || d.srv.agent == nil {
		return nil, NewAPIError(ErrCodeInternal, 500, "agent service unavailable")
	}
	owner := Principal{
		Kind:      "peer",
		Admission: AdmissionPeerCredentials,
		Transport: "internal",
		Display:   "in-memory-test",
	}
	cc := &controlConn{principal: owner}
	var (
		raw    json.RawMessage
		apiErr *APIError
	)
	switch {
	case method == "config.mesh.get":
		d.mu.Lock()
		mp := d.meshProfile
		d.mu.Unlock()
		raw, apiErr = marshalResp(mp)
	case method == "config.mesh.set":
		var in MeshProfileSetInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		d.mu.Lock()
		next := ReconcileClientMeshProfileSet(d.meshProfile, in.Base, in.Profile)
		next.Revision = d.meshProfile.Revision + 1
		d.meshProfile = next
		d.mu.Unlock()
		d.srv.applyMeshProfileSideEffects(next)
		raw, apiErr = marshalResp(next)
	case method == "config.node.get":
		d.mu.Lock()
		nc := d.nodeConfig
		d.mu.Unlock()
		raw, apiErr = marshalResp(nc)
	case method == "config.node.set":
		var in NodeConfigSetInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		next := in.Config
		NormalizeNodeConfig(&next)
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
		var in WorkspaceLayoutDocument
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		d.mu.Lock()
		in.Revision = d.wsLayout.Revision + 1
		d.wsLayout = in
		d.mu.Unlock()
		raw, apiErr = marshalResp(in)
	case strings.HasPrefix(method, "claude."):
		raw, apiErr = d.srv.dispatchClaudeMethod(ctx, cc, method, params)
	case strings.HasPrefix(method, "antigravity."):
		raw, apiErr = d.srv.dispatchAntigravityMethod(ctx, cc, method, params)
	case strings.HasPrefix(method, "cli.runtime.") || strings.HasPrefix(method, "kong.cli."):
		raw, apiErr = d.srv.dispatchCLIRuntimeMethod(ctx, cc, method, params)
	case method == "draft.list":
		raw, apiErr = marshalResp(DraftListOutput{Drafts: d.srv.agent.ListDrafts()})
	case method == "draft.get":
		var in DraftGetInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		if dr, ok := d.srv.agent.GetDraft(strings.TrimSpace(in.Key)); ok {
			raw, apiErr = marshalResp(DraftGetOutput{Found: true, Draft: &dr})
		} else {
			raw, apiErr = marshalResp(DraftGetOutput{})
		}
	case method == "draft.put":
		var in DraftPutInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		saved, changed, err := d.srv.agent.PutDraft(in.Draft)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		raw, apiErr = marshalResp(DraftPutOutput{Saved: true, Changed: changed, Draft: saved})
	case method == "draft.delete":
		var in DraftDeleteInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		deleted, err := d.srv.agent.DeleteDraft(strings.TrimSpace(in.Key))
		if err != nil {
			return nil, NewAPIError(ErrCodeInternal, 500, err.Error())
		}
		raw, apiErr = marshalResp(DraftDeleteOutput{Deleted: deleted, Key: strings.TrimSpace(in.Key)})
	default:
		if entry, ok := d.srv.goMethods[method]; ok && entry.handler != nil {
			res, gErr := entry.handler(ctx, owner, params)
			if gErr != nil {
				apiErr = gErr
			} else {
				raw, apiErr = marshalResp(res)
			}
		} else {
			raw, apiErr = d.srv.dispatchAgentMethod(ctx, cc, method, params)
		}
	}
	if apiErr != nil {
		return nil, apiErr
	}
	return raw, nil
}

//go:build !ios && !android

package ctrlmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"slices"
	"strings"
)

const (
	// ErrCodeConfirmationRequired is returned when a confirm-level capability is invoked without explicit confirmation.
	ErrCodeConfirmationRequired = "confirmation_required"
)

// ErrConfirmationRequired is returned when a confirm-risk capability lacks explicit user confirmation.
var ErrConfirmationRequired = errors.New(ErrCodeConfirmationRequired)

// IsConfirmationRequired reports whether err indicates a confirm-level capability needs confirmation.
func IsConfirmationRequired(err error) bool {
	return errors.Is(err, ErrConfirmationRequired)
}

func confirmationRequired(toolName, msg string) error {
	return &GatewayError{
		Code:    ErrCodeConfirmationRequired,
		Message: msg,
		Tool:    toolName,
	}
}

func inferDomainAction(name string) (string, string) {
	trimmed := strings.TrimSpace(name)
	trimmed = strings.TrimPrefix(trimmed, "kong_")
	if domain, action, ok := strings.Cut(trimmed, "_"); ok && domain != "" && action != "" {
		return domain, action
	}
	return trimmed, ""
}

func normalizeToolDecl(decl ToolDecl) ToolDecl {
	decl.Name = strings.TrimSpace(decl.Name)
	decl.Domain = strings.ToLower(strings.TrimSpace(decl.Domain))
	decl.Action = strings.ToLower(strings.TrimSpace(decl.Action))
	if decl.Domain == "" || decl.Action == "" {
		d, a := inferDomainAction(decl.Name)
		if decl.Domain == "" {
			decl.Domain = d
		}
		if decl.Action == "" {
			decl.Action = a
		}
	}
	if !decl.Risk.IsValid() {
		decl.Risk = agentproto.CapabilityRiskWrite
	}
	return decl
}

func descriptorFromDecl(decl ToolDecl) agentproto.CapabilityDescriptor {
	schema := decl.InputSchema
	if len(schema) == 0 {
		schema = json.RawMessage(`{"type":"object"}`)
	}
	return agentproto.CapabilityDescriptor{
		Name:        decl.Name,
		Domain:      decl.Domain,
		Action:      decl.Action,
		Description: decl.Description,
		Risk:        agentproto.NormalizeCapabilityRisk(decl.Risk),
		CLIExposed:  decl.CLIExposed,
		InputSchema: slices.Clone(schema),
	}
}

// ListCapabilities returns registered capability descriptors from the unified registry.
func (g *Gateway) ListCapabilities(req agentproto.CapabilityListRequest) agentproto.CapabilityListResult {
	filterDomain := strings.ToLower(strings.TrimSpace(req.Domain))

	g.mu.RLock()
	order := slices.Clone(g.toolOrder)
	out := make([]agentproto.CapabilityDescriptor, 0, len(order))
	for _, name := range order {
		entry := g.tools[name]
		if entry == nil {
			continue
		}
		desc := descriptorFromDecl(entry.decl)
		if req.CLIOnly && !desc.CLIExposed {
			continue
		}
		if filterDomain != "" && desc.Domain != filterDomain {
			continue
		}
		out = append(out, desc)
	}
	g.mu.RUnlock()

	return agentproto.CapabilityListResult{Capabilities: out}
}

// LookupCapability finds a registered capability by canonical tool name or (domain, action).
func (g *Gateway) LookupCapability(name, domain, action string) (agentproto.CapabilityDescriptor, bool) {
	entry, ok := g.findRegisteredTool(name, domain, action)
	if !ok || entry == nil {
		return agentproto.CapabilityDescriptor{}, false
	}
	return descriptorFromDecl(entry.decl), true
}

func (g *Gateway) findRegisteredTool(name, domain, action string) (*registeredTool, bool) {
	key := strings.TrimSpace(name)
	dom := strings.ToLower(strings.TrimSpace(domain))
	act := strings.ToLower(strings.TrimSpace(action))

	g.mu.RLock()
	defer g.mu.RUnlock()

	if key != "" {
		if entry, ok := g.tools[key]; ok && entry != nil {
			return entry, true
		}
	}
	if dom != "" && act != "" {
		if entry, ok := g.tools[dom+"_"+act]; ok && entry != nil {
			return entry, true
		}
		for _, toolName := range g.toolOrder {
			entry := g.tools[toolName]
			if entry != nil && entry.decl.Domain == dom && entry.decl.Action == act {
				return entry, true
			}
		}
	}
	return nil, false
}

// InvokeCapability executes a registered capability from a trusted local/paired RPC caller (such as the kong CLI).
func (g *Gateway) InvokeCapability(ctx context.Context, req agentproto.CapabilityInvokeRequest) (agentproto.CapabilityInvokeResult, error) {
	entry, ok := g.findRegisteredTool(req.Name, req.Domain, req.Action)
	if !ok || entry == nil {
		target := strings.TrimSpace(req.Name)
		if target == "" {
			target = strings.TrimSpace(req.Domain) + " " + strings.TrimSpace(req.Action)
		}
		return agentproto.CapabilityInvokeResult{}, &GatewayError{
			Code:    ErrCodeToolNotFound,
			Message: fmt.Sprintf("capability %q is not registered", strings.TrimSpace(target)),
			Tool:    strings.TrimSpace(req.Name),
		}
	}

	decl := entry.decl
	handler := entry.handler
	if !decl.CLIExposed {
		return agentproto.CapabilityInvokeResult{}, capabilityDenied(decl.Name, fmt.Sprintf("capability %q is only available inside an active agent MCP session", decl.Name))
	}
	if handler == nil {
		return agentproto.CapabilityInvokeResult{}, &GatewayError{
			Code:    ErrCodeHandlerNotRegistered,
			Message: fmt.Sprintf("capability %q has no handler registered", decl.Name),
			Tool:    decl.Name,
		}
	}

	args := req.Args
	if len(strings.TrimSpace(string(args))) == 0 {
		args = json.RawMessage(`{}`)
	}

	var liveSess *agentproto.Session
	sid := strings.TrimSpace(req.SessionID)
	if sid != "" {
		if s, found := g.resolveLiveSession(sid); found {
			liveSess = s
		}
	}

	risk := agentproto.NormalizeCapabilityRisk(decl.Risk)
	if decl.ResolveRisk != nil {
		risk = agentproto.NormalizeCapabilityRisk(decl.ResolveRisk(liveSess, args))
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if risk == agentproto.CapabilityRiskConfirm {
		if req.Confirmed {
			ctx = agentsvc.WithPreconfirmedCapability(ctx)
		} else if liveSess == nil {
			return agentproto.CapabilityInvokeResult{}, confirmationRequired(decl.Name, fmt.Sprintf("capability %q requires explicit confirmation (--yes)", decl.Name))
		}
	}

	caller := CallerIdentity{SessionID: sid}
	if liveSess != nil {
		caller = buildCallerIdentity(sid, liveSess)
	}
	raw, err := handler(ctx, caller, args)
	if err != nil {
		return agentproto.CapabilityInvokeResult{}, err
	}
	return agentproto.CapabilityInvokeResult{
		Name:   decl.Name,
		Domain: decl.Domain,
		Action: decl.Action,
		Risk:   risk,
		Result: raw,
	}, nil
}

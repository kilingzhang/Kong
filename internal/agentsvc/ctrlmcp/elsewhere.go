//go:build !ios && !android

package ctrlmcp

import (
	"context"
	"encoding/json"
	"strings"

	"kong/internal/agentproto"
)

// A chat, its project and its Bot can be on three computers. This file says
// which of them runs a tool the chat's agent calls (docs/specs/chat-home.md).

// runsElsewhere returns what has another computer run a tool for sess, or nil
// when it runs here. checked tells that the other computer checks what a Bot
// does.
func (g *Gateway) runsElsewhere(sess *agentproto.Session, decl ToolDecl, name string) (run ToolHandler, checked bool) {
	g.mu.RLock()
	project, owner := g.attachedForwarder, g.ownerForwarder
	g.mu.RUnlock()
	switch {
	case project != nil && RunsOnProjectHost(sess, name):
		return func(ctx context.Context, caller CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
			return project(ctx, caller, name, args)
		}, false
	case owner != nil && RunsOnBotHost(sess, decl):
		return func(ctx context.Context, caller CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
			return owner(ctx, caller.SessionID, name, args)
		}, true
	}
	return nil, false
}

// SetAttachedCapabilityForwarder installs what has the computer that lends a
// session its project's folder run a tool.
func (g *Gateway) SetAttachedCapabilityForwarder(fn func(ctx context.Context, caller CallerIdentity, name string, args json.RawMessage) (json.RawMessage, error)) {
	g.mu.Lock()
	g.attachedForwarder = fn
	g.mu.Unlock()
}

// ToolPaths translates file paths between a chat's agent, which may work in a
// mount of the project, and the rest of Kong, which names the project's own
// files. Both leave a chat of a project on this computer as it is.
type ToolPaths interface {
	ShownToolCall(sessionID string, args json.RawMessage) json.RawMessage
	GivenToolResult(sessionID string, result json.RawMessage) json.RawMessage
}

// SetToolPaths installs the translation of the paths in tool calls.
func (g *Gateway) SetToolPaths(p ToolPaths) {
	g.mu.Lock()
	g.paths = p
	g.mu.Unlock()
}

// worksInMount reports whether a tool takes and gives the paths of the mount
// itself, because the project's computer translates them.
func worksInMount(name string) bool {
	return strings.HasPrefix(name, "workspace_") || LentFolderTool(name)
}

// RunsOnProjectHost reports whether a tool that the agent of sess calls runs on
// the computer that lends the project's folder. What belongs to the folder does:
// services and devices. What belongs to the chat stays with the chat.
func RunsOnProjectHost(sess *agentproto.Session, name string) bool {
	return sess != nil && sess.BorrowsProject() && LentFolderTool(name)
}

// LentFolderTool reports whether a chat on another computer may run a tool
// here, on the computer that holds its project.
func LentFolderTool(name string) bool {
	return strings.HasPrefix(name, "service_") || strings.HasPrefix(name, "device_")
}

// RunsOnBotHost reports whether a tool that the agent of sess calls runs on the
// computer of the Bot that started sess: its browser, its apps and its secrets
// are there.
func RunsOnBotHost(sess *agentproto.Session, decl ToolDecl) bool {
	return sess != nil && sess.BotHost != "" && decl.Domain == "bot"
}

// SetOwnerForwarder installs what has the computer of a session's Bot run a
// tool.
func (g *Gateway) SetOwnerForwarder(fn func(ctx context.Context, sessionID, tool string, args json.RawMessage) (json.RawMessage, error)) {
	g.mu.Lock()
	g.ownerForwarder = fn
	g.mu.Unlock()
}

// ownerRuns reports whether a tool is one that the Bot, the hive, or the
// Workflow run of a chat runs for it, on the computer the owner is on.
func ownerRuns(decl ToolDecl, name string) bool {
	return decl.Domain == "bot" || IsRoomTool(name) || name == ToolFlow
}

// CallForChatElsewhere runs a tool of a Bot, a hive, or a run here for a chat of
// it on another computer. That computer knows the session and has let the call
// through.
func (g *Gateway) CallForChatElsewhere(ctx context.Context, sess *agentproto.Session, name string, args json.RawMessage) (json.RawMessage, error) {
	g.mu.RLock()
	entry, check := g.tools[name], g.botCheck
	g.mu.RUnlock()
	if entry == nil || entry.handler == nil || !ownerRuns(entry.decl, name) || entry.decl.ExposeToModel == nil || !entry.decl.ExposeToModel(sess) {
		return nil, capabilityDenied(name, "it does not run here for a session on another computer")
	}
	// The computer of a Bot checks what the Bot does, and it opens hives there.
	if check != nil && !entry.decl.NoBotCheck && !IsRoomTool(name) {
		risk := entry.decl.Risk
		if entry.decl.ResolveRisk != nil {
			risk = entry.decl.ResolveRisk(sess, args)
		}
		if err := check(ctx, sess.ID, name, agentproto.NormalizeCapabilityRisk(risk), args); err != nil {
			return nil, capabilityDenied(name, err.Error())
		}
	}
	return entry.handler(ctx, buildCallerIdentity(sess.ID), args)
}

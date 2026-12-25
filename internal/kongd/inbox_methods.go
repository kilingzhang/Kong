//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// dispatchBotInboxMethod serves what of this computer goes to the primary bot:
// notifications and mail. No answer has a password in it. ok is false for
// another method.
func (s *Server) dispatchBotInboxMethod(ctx context.Context, method string, payload json.RawMessage) (out json.RawMessage, apiErr *kongproto.APIError, ok bool) {
	switch method {
	case "agent.bots.inbox.get":
		out, apiErr = marshalResp(s.agent.BotInbox())
	case "agent.bots.inbox.set":
		out, apiErr = quietCall(payload, s.agent.SetBotInbox)
	case "agent.bots.inbox.check":
		out, apiErr = quietCall(payload, func(in agentproto.InboxCheckInput) (agentproto.BotInbox, error) {
			if in.OpenSettings {
				s.askForFiles()
			}
			return s.agent.CheckBotNotices(), nil
		})
	case "agent.bots.mail.save":
		out, apiErr = quietCall(payload, func(in agentproto.MailAccountInput) (agentproto.BotInbox, error) { return s.agent.SaveMailbox(ctx, in) })
	case "agent.bots.mail.remove":
		out, apiErr = quietCall(payload, func(in agentproto.MailRemoveInput) (agentproto.BotInbox, error) {
			return s.agent.RemoveMailbox(in.ID)
		})
	default:
		return nil, nil, false
	}
	return out, apiErr, true
}

// permissionFullDisk is the permission to read what macOS keeps from apps.
const permissionFullDisk kongproto.RemoteHostPermission = "full_disk_access"

// askForFiles helps the user of this Mac let Kong read its notifications.
func (s *Server) askForFiles() {
	if m := s.remoteHost; m != nil && m.serverUI && m.env.Permissions != nil && m.BeginPermissionFlow(permissionFullDisk) {
		m.startPermissionGuide(permissionFullDisk)
	}
}

// askForScreen has macOS ask the user whether Kong may see the screen, and
// helps them find the setting when macOS asked before.
func (s *Server) askForScreen() {
	const p = kongproto.RemoteHostPermissionScreenRecording
	if m := s.remoteHost; m != nil && m.serverUI && m.env.Permissions != nil && m.BeginPermissionFlow(p) {
		m.startPermissionRequest(p)
	}
}

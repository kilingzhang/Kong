//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/agentsvc/sched/room"
)

// roomMemberStarter starts the session of a member Kong adds to a room: the
// agent and model asked for, or the user's model slot for its kind of work,
// placed by Kong's device rules, in the caller's project and permission mode.
func roomMemberStarter(svc *agentsvc.Service) room.MemberStarter {
	return func(ctx context.Context, caller agentproto.Session, w room.With, title string) (agentproto.Session, error) {
		var sel agentproto.ExecutionProfile
		if strings.TrimSpace(w.Agent) == "" {
			slot := w.Work
			if slot == "" {
				slot = agentproto.ProfileSlotExecutor
			}
			prof, err := svc.ResolveProfile(slot, caller, nil)
			if err != nil {
				return agentproto.Session{}, err
			}
			sel = prof
		} else {
			sel = agentproto.NewUserSelectionProfile(w.Agent, w.Model, "", "")
		}
		sess, _, err := svc.CreateSessionWithContext(ctx, agentproto.CreateSessionOptions{
			ProjectID:     caller.ProjectID,
			Title:         title,
			RuntimeMode:   caller.RuntimeModeFor(""),
			UserSelection: &sel,
			Lineage: &agentproto.SessionLineage{
				Kind:               agentproto.LineageKindRoomMember,
				SpawnedBySessionID: caller.ID,
			},
		})
		return sess, err
	}
}

// registerRoomTools routes the room tools to the room module; `kong room
// <action>` reaches the same handlers through the capability registry.
func registerRoomTools(gw *ctrlmcp.Gateway, roomMod *room.Module) {
	for tool, name := range map[string]string{
		ctrlmcp.ToolRoomOpen:   room.ToolOpen,
		ctrlmcp.ToolRoomInvite: room.ToolInvite,
		ctrlmcp.ToolRoomSay:    room.ToolSay,
		ctrlmcp.ToolRoomTask:   room.ToolTask,
		ctrlmcp.ToolRoomRead:   room.ToolRead,
	} {
		_ = gw.SetToolHandler(tool, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
			return roomMod.HandleTool(ctx, caller.SessionID, name, args)
		})
	}
}

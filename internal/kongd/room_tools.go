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
	"kong/internal/kongdb"
	"kong/internal/kongproto"
)

// RoomRuntimeOptions wire rooms to the server.
type RoomRuntimeOptions struct {
	// DB is kong.db, where rooms keep their records.
	DB *kongdb.DB
	// Computers says which of the user's computers rooms can reach; nil
	// keeps members here.
	Computers room.Computers
	// OnChanged hears each room whose records grew, under the room
	// module's lock: it must not block.
	OnChanged func(roomID string)
}

// newRoomModule is the rooms' organizer on this computer, with members'
// own copies from Kong's worktree engine.
func newRoomModule(svc *agentsvc.Service, opts SchedulingRuntimeOptions) *room.Module {
	return room.New(svc, room.Options{
		DB:          opts.Rooms.DB,
		StartMember: roomMemberStarter(svc),
		Copies:      roomCopies{svc: svc},
		Computers:   opts.Rooms.Computers,
		OnChanged:   opts.Rooms.OnChanged,
		TellBot:     svc.TellBotAboutRoom,
	})
}

// roomMemberStarter starts the session of a member Kong adds to a room: the
// agent and model asked for, or the user's model slot for its kind of work,
// placed by Kong's device rules, in the caller's project and permission mode.
// A bot's member is the bot's work, as the room is (docs/specs/hive.md 7.6).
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
			sel = svc.RunnableProfile(ctx, prof, caller)
		} else {
			sel = agentproto.NewUserSelectionProfile(w.Agent, w.Model, "", "")
		}
		// A member on another computer works on this one's files through
		// Kong's network (docs/specs/remote-attached-workspaces.md 8.3).
		if w.Computer != "" {
			sel.ServerID = w.Computer
			sel.WorkspaceAttachMode = kongproto.WorkspaceAttachModeAttach
		}
		sess, _, err := svc.CreateSessionWithContext(ctx, agentproto.CreateSessionOptions{
			ProjectID:     caller.ProjectID,
			Title:         title,
			RuntimeMode:   caller.RuntimeModeFor(""),
			UserSelection: &sel,
			BotID:         caller.BotID,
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

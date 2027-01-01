//go:build !ios && !android

package kongd

import (
	"cmp"
	"context"
	"encoding/json"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/agentsvc/sched/goal"
	"kong/internal/agentsvc/sched/room"
	"kong/internal/kongdb"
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
// own copies from Kong's worktree engine. moved hears a room that changed,
// under the module's lock, and rested how the turn of a member ended.
func newRoomModule(svc *agentsvc.Service, goalMod *goal.Module, opts SchedulingRuntimeOptions, moved func(roomID string), rested func(roomID, sessionID string, end agentproto.RoomTurnEnd)) *room.Module {
	changed := func(roomID string) {
		svc.HiveChanged(roomID)
		moved(roomID)
		if opts.Rooms.OnChanged != nil {
			opts.Rooms.OnChanged(roomID)
		}
	}
	mod := room.New(svc, room.Options{
		OnRested:    rested,
		DB:          opts.Rooms.DB,
		StartMember: roomMemberStarter(svc),
		Copies:      roomCopies{svc: svc},
		Computers:   opts.Rooms.Computers,
		Link:        svc.RoomLink(),
		OnChanged:   changed,
		TellBot:     svc.TellBotAboutRoom,
		Goals:       roomGoals{svc: svc, goal: goalMod},
		IssueOf:     svc.IssueOfHive,
	})
	svc.SetRooms(mod)
	return mod
}

// roomGoals is the Goal module as a room's lead uses it.
type roomGoals struct {
	svc  *agentsvc.Service
	goal *goal.Module
}

func (g roomGoals) Prepare(text string) (string, func(context.Context, string) error, error) {
	cmd, err := goal.ParseCommand("/goal set "+text, false)
	if err != nil {
		return "", nil, err
	}
	return cmd.Objective, func(ctx context.Context, sessionID string) error {
		// The room's first wake starts the turn, so StartPrompt is not used.
		res, err := g.goal.ApplyCommand(ctx, sessionID, cmd)
		if err == nil {
			g.svc.EmitGoalState(sessionID, res.Goal)
		}
		return err
	}, nil
}

func (g roomGoals) Pause(ctx context.Context, sessionID string) {
	sess, _, ok := g.svc.FindSession(sessionID)
	if !ok || sess.Schedulers.Goal == nil || sess.Schedulers.Goal.Status != goal.StatusActive {
		return
	}
	if res, err := g.goal.PauseGoal(ctx, sessionID, agentproto.GoalPausedHiveEnded); err == nil {
		g.svc.EmitGoalState(sessionID, res.Goal)
	}
}

// roomMemberStarter starts the session of a member Kong adds to a room, on the
// computer that runs its agent: the agent and model settled on for it, in the
// opener's project and permission mode.
// A bot's member is the bot's work, as the room is (docs/specs/hive.md 7.6).
func roomMemberStarter(svc *agentsvc.Service) room.MemberStarter {
	return func(ctx context.Context, opener room.Opener, w room.With, title string) (agentproto.Session, error) {
		sel := agentproto.NewUserSelectionProfile(w.Agent, w.Model, w.ReasoningEffort, w.ServiceTier)
		// The opener's own agent runs with the opener's account.
		own := opener.EffectiveUserSelection()
		if strings.EqualFold(w.Computer, cmp.Or(opener.Computer, own.ServerID)) && agentproto.EngineForProfile(own) == w.Agent {
			sel.ProviderInstanceID = agentproto.NormalizeExecutionProfile(own).ProviderInstanceID
		}
		in := agentproto.RoomMemberStart{
			ProjectID:   opener.ProjectID,
			Title:       title,
			RuntimeMode: opener.RuntimeModeFor(""),
			Selection:   sel,
			BotID:       opener.BotID,
			BotHost:     opener.BotHost,
			SpawnedBy:   agentproto.SessionRef{Device: opener.Computer, SessionID: opener.ID},
			Issue:       opener.Issue,
		}
		if opener.ID == "" {
			in.SpawnedBy = opener.Home
		}
		if in.BotID != "" { // a chat names the bot's computer when that is not its own
			in.BotHost = cmp.Or(in.BotHost, opener.Computer)
		}
		if w.Computer != "" {
			return svc.StartRoomMemberOn(ctx, w.Computer, in)
		}
		return svc.StartRoomMember(ctx, in)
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

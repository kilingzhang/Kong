//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/sched/room"
	"kong/internal/kongproto"
)

// dispatchAgentRoomMethod serves the person's side of rooms
// (docs/specs/hive.md 8.3).
func (s *Server) dispatchAgentRoomMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if !strings.HasPrefix(method, "agent.room.") {
		return nil, errAgentMethodUnhandled
	}
	if s.sched == nil || s.sched.Room == nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "rooms unavailable")
	}
	rooms := s.sched.Room
	// roomResp answers a change with the room as it is after it.
	roomResp := func(roomID string, err error) (json.RawMessage, *kongproto.APIError) {
		if err != nil {
			return nil, mapAgentError(err)
		}
		r, ok := rooms.Room(roomID)
		if !ok {
			return marshalResp(map[string]any{"ok": true})
		}
		return marshalResp(map[string]any{"room": r})
	}

	switch method {
	case "agent.room.list":
		var in struct {
			ProjectID string `json:"project_id"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		list, err := rooms.Rooms(in.ProjectID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"rooms": list})

	case "agent.room.open":
		var in room.PersonOpen
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		if strings.TrimSpace(in.ProjectID) == "" && strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "project_id or session_id is required")
		}
		r, err := rooms.OpenByPerson(ctx, in)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"room": r})

	case "agent.room.delta":
		var in struct {
			RoomID   string `json:"room_id"`
			AfterSeq int64  `json:"after_seq"`
			MaxBytes int    `json:"max_bytes"`
		}
		if apiErr := roomPayload(json.Unmarshal(payload, &in), in.RoomID); apiErr != nil {
			return nil, apiErr
		}
		d, err := rooms.Delta(in.RoomID, in.AfterSeq, in.MaxBytes)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(d)

	case "agent.room.say":
		var in struct {
			RoomID string   `json:"room_id"`
			Text   string   `json:"text"`
			To     string   `json:"to"`
			Task   string   `json:"task"`
			Files  []string `json:"files"`
		}
		if apiErr := roomPayload(json.Unmarshal(payload, &in), in.RoomID); apiErr != nil {
			return nil, apiErr
		}
		say := agentproto.RoomSay{Text: in.Text, Task: in.Task}
		for _, p := range in.Files {
			say.Files = append(say.Files, agentproto.RoomFile{Name: filepath.Base(p), Path: p})
		}
		return roomResp(in.RoomID, rooms.PersonSay(ctx, in.RoomID, in.To, say))

	case "agent.room.task":
		var in struct {
			RoomID string                   `json:"room_id"`
			Action string                   `json:"action"` // add, assign, or answer
			Tasks  []agentproto.RoomTaskAdd `json:"tasks"`
			Task   string                   `json:"task"`
			Member string                   `json:"member"`
			Answer string                   `json:"answer"`
		}
		if apiErr := roomPayload(json.Unmarshal(payload, &in), in.RoomID); apiErr != nil {
			return nil, apiErr
		}
		switch in.Action {
		case "add":
			if len(in.Tasks) == 0 {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "tasks are required")
			}
			_, err := rooms.AddTasks(ctx, in.RoomID, agentproto.RoomAuthorPerson, in.Tasks)
			return roomResp(in.RoomID, err)
		case "assign":
			return roomResp(in.RoomID, rooms.PersonAssign(ctx, in.RoomID, in.Task, in.Member))
		case "answer":
			return roomResp(in.RoomID, rooms.PersonAnswer(ctx, in.RoomID, in.Task, in.Answer))
		}
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "action is add, assign, or answer")

	case "agent.room.members":
		var in struct {
			RoomID string      `json:"room_id"`
			Action string      `json:"action"` // invite or remove
			With   []room.With `json:"with"`
			Member string      `json:"member"`
			Why    string      `json:"why"`
		}
		if apiErr := roomPayload(json.Unmarshal(payload, &in), in.RoomID); apiErr != nil {
			return nil, apiErr
		}
		switch in.Action {
		case "invite":
			_, err := rooms.PersonInvite(ctx, in.RoomID, in.With)
			return roomResp(in.RoomID, err)
		case "remove":
			return roomResp(in.RoomID, rooms.PersonRemove(ctx, in.RoomID, in.Member, in.Why))
		}
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "action is invite or remove")

	case "agent.room.pause":
		var in struct {
			RoomID string `json:"room_id"`
			Why    string `json:"why"`
		}
		if apiErr := roomPayload(json.Unmarshal(payload, &in), in.RoomID); apiErr != nil {
			return nil, apiErr
		}
		return roomResp(in.RoomID, rooms.Pause(in.RoomID, in.Why))

	case "agent.room.resume":
		var in struct {
			RoomID string `json:"room_id"`
		}
		if apiErr := roomPayload(json.Unmarshal(payload, &in), in.RoomID); apiErr != nil {
			return nil, apiErr
		}
		return roomResp(in.RoomID, rooms.Resume(ctx, in.RoomID))

	case "agent.room.end":
		var in struct {
			RoomID string `json:"room_id"`
		}
		if apiErr := roomPayload(json.Unmarshal(payload, &in), in.RoomID); apiErr != nil {
			return nil, apiErr
		}
		return roomResp(in.RoomID, rooms.End(ctx, in.RoomID))

	case "agent.room.delete":
		var in struct {
			RoomID string `json:"room_id"`
		}
		if apiErr := roomPayload(json.Unmarshal(payload, &in), in.RoomID); apiErr != nil {
			return nil, apiErr
		}
		return s.deleteRoom(ctx, rooms, in.RoomID)

	case "agent.room.diff", "agent.room.bring":
		return roomBranchMethod(ctx, rooms, method, payload)
	}
	return nil, kongproto.NewAPIError(kongproto.ErrCodeMethodNotFound, 404, "unknown method "+method)
}

// deleteRoom deletes a room and archives the sessions Kong started for its
// members. The chat that opened the room stays as it is.
func (s *Server) deleteRoom(ctx context.Context, rooms *room.Module, roomID string) (json.RawMessage, *kongproto.APIError) {
	r, err := rooms.Delete(ctx, roomID)
	if err != nil {
		return nil, mapAgentError(err)
	}
	for _, mem := range r.Members {
		sess, _, ok := s.agent.FindSessionAndProject(mem.SessionID)
		if !ok || sess.ArchivedAt != nil || sess.Lineage.Kind != agentproto.LineageKindRoomMember {
			continue
		}
		if _, err := s.agent.ArchiveSession(ctx, mem.SessionID); err != nil {
			s.logger.Printf("room %s: archive member session %s: %v", roomID, mem.SessionID, err)
		}
	}
	s.mu.Lock()
	s.broadcastAllLocked("agent_room_changed", agentproto.Room{ID: roomID, ProjectID: r.ProjectID, State: agentproto.RoomStateDeleted})
	s.mu.Unlock()
	return marshalResp(map[string]any{"ok": true})
}

// roomPayload checks a decoded payload that names a room.
func roomPayload(err error, roomID string) *kongproto.APIError {
	if err != nil {
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if strings.TrimSpace(roomID) == "" {
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "room_id is required")
	}
	return nil
}

// roomBranchMethod serves a room branch: what it changed, and Bring into my
// branch, which only the person does, confirming in the app
// (docs/specs/hive.md 4.5).
func roomBranchMethod(ctx context.Context, rooms *room.Module, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	var in struct {
		RoomID string `json:"room_id"`
	}
	if apiErr := roomPayload(json.Unmarshal(payload, &in), in.RoomID); apiErr != nil {
		return nil, apiErr
	}
	if method == "agent.room.diff" {
		d, err := rooms.Diff(ctx, in.RoomID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(d)
	}
	res, err := rooms.BringIn(ctx, in.RoomID)
	if err != nil {
		return nil, mapAgentError(err)
	}
	return marshalResp(map[string]any{"commit": res.Commit, "files": res.Files, "conflicts": res.Conflicts})
}

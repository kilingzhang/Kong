//go:build !ios && !android

package room

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"kong/internal/agentproto"
)

// Copies keeps a room's branch and its members' own copies
// (docs/specs/hive.md 4.5) with Kong's worktree engine. It is plain Git and
// never changes the person's branch on its own.
type Copies interface {
	// Ready returns the checkout a project's room branch starts from: the one
	// the session from works in, or else the project's folder. It fails with
	// why when the project cannot have own copies.
	Ready(ctx context.Context, projectID, from string) (dir string, err error)
	// Branch makes the room branch from what dir has checked out and returns
	// where it started: a branch name, or a commit.
	Branch(ctx context.Context, dir, branch string) (base string, err error)
	// Give moves a member's session into its own copy on branch, made from
	// the room branch, and returns the copy's folder.
	Give(ctx context.Context, sessionID, member, branch, roomBranch string) (string, error)
	// Refresh moves a member's copy up to the room branch.
	Refresh(ctx context.Context, sessionID, roomBranch string) error
	// Finish commits what a member's copy left uncommitted and merges its
	// branch into the room branch as one commit named message. On a clean
	// merge the copy moves up to the room branch.
	Finish(ctx context.Context, sessionID, roomBranch, message string) (Merge, error)
	// Diff is what branch changed since it left base.
	Diff(ctx context.Context, projectID, base, branch string) (agentproto.RoomDiff, error)
	// BringIn merges branch into the person's checkout of base, the branch
	// the room started from (the project's folder when base is a commit).
	BringIn(ctx context.Context, projectID, base, branch, message string) (Merge, error)
}

// Merge is what merging a branch came to: a commit (empty when there was
// nothing new) and the files it changed, or the files that conflict.
type Merge struct {
	Commit    string
	Files     []string
	Conflicts []string
}

// roomBranch and memberBranch name a room's branches. A member's branch sits
// beside the room's, not under it: Git cannot keep a branch and branches
// below it at once.
func roomBranch(roomID string) string { return "kong/" + roomID }

func memberBranch(roomID, memberID string) string { return "kong/" + roomID + "-" + memberID }

// planFiles decides how a room's members share files (docs/specs/hive.md
// 4.5): own copies when the project can have them and nobody asked for one
// shared folder. It returns the checkout the room branch starts from.
func (m *Module) planFiles(ctx context.Context, opts *OpenOptions) (string, error) {
	if opts.Mode == agentproto.RoomModeEach {
		if opts.Files == agentproto.RoomFilesOwn {
			return "", errors.New("room: in Each on their own nobody changes files, so there are no own copies")
		}
		opts.Files = agentproto.RoomFilesShared
		return "", nil
	}
	switch opts.Files {
	case agentproto.RoomFilesShared:
		return "", nil
	case "", agentproto.RoomFilesOwn:
	default:
		return "", fmt.Errorf("room: files is own or shared, not %q", opts.Files)
	}
	if m.copies == nil {
		if opts.Files == agentproto.RoomFilesOwn {
			return "", errors.New("room: own copies are not available here")
		}
		opts.Files = agentproto.RoomFilesShared
		return "", nil
	}
	dir, err := m.copies.Ready(ctx, opts.ProjectID, opts.From)
	if err != nil {
		if opts.Files == agentproto.RoomFilesOwn {
			return "", fmt.Errorf("room: own copies: %w", err)
		}
		opts.Files = agentproto.RoomFilesShared
		return "", nil
	}
	opts.Files = agentproto.RoomFilesOwn
	return dir, nil
}

// giveCopies gives each member without one its own copy of the room branch,
// before any of them is woken. A member whose copy cannot be made cannot go
// on, and says why.
func (m *Module) giveCopies(ctx context.Context, roomID string, members []agentproto.RoomMember) {
	m.mu.Lock()
	lr := m.rooms[roomID]
	if lr == nil || m.copies == nil || lr.state.open.Files != agentproto.RoomFilesOwn {
		m.mu.Unlock()
		return
	}
	branch := lr.state.open.Branch
	m.mu.Unlock()
	var recs []agentproto.RoomRecord
	for _, mem := range members {
		if _, err := m.copies.Give(ctx, mem.SessionID, mem.Name, memberBranch(roomID, mem.ID), branch); err != nil {
			recs = append(recs, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordTrouble, Trouble: &agentproto.RoomTrouble{
				Member: mem.ID, Why: agentproto.TruncateRunes("its own copy could not be made: "+err.Error(), 200),
			}})
		}
	}
	if len(recs) == 0 {
		return
	}
	m.mu.Lock()
	if lr := m.rooms[roomID]; lr != nil {
		for _, rec := range recs {
			_ = m.commitLocked(lr, rec)
		}
	}
	m.mu.Unlock()
}

// refresh moves a member's copy up to the room's newest work before it
// starts on a task, so a task always starts from the results it needs. It
// returns what the member should know when that was not possible.
func (m *Module) refresh(ctx context.Context, rc refreshCall) string {
	if m.copies == nil || rc.sessionID == "" {
		return ""
	}
	if err := m.copies.Refresh(ctx, rc.sessionID, rc.branch); err != nil {
		return fmt.Sprintf("Kong could not move your copy up to the room's newest work (%s). Bring it in with `git merge %s` before you start.", agentproto.TruncateRunes(err.Error(), 200), rc.branch)
	}
	m.mu.Lock()
	if lr := m.rooms[rc.roomID]; lr != nil {
		delete(lr.behind, rc.member)
	}
	m.mu.Unlock()
	return ""
}

// refreshFor is the refresh a member needs before it works on a task.
func refreshFor(lr *liveRoom, member string) refreshCall {
	if lr.state.open.Files != agentproto.RoomFilesOwn {
		return refreshCall{}
	}
	mem, ok := lr.state.member(member)
	if !ok {
		return refreshCall{}
	}
	return refreshCall{roomID: lr.state.id, member: member, sessionID: mem.SessionID, branch: lr.state.open.Branch}
}

// mergeTask brings a finished task's work into the room branch
// (docs/specs/hive.md 4.5). A clean merge is recorded on the task; a conflict
// gives the task back to its holder with the files. With wake set, the holder
// is woken about a conflict; a holder whose own done call merged hears of it
// in the call's reply instead.
func (m *Module) mergeTask(ctx context.Context, roomID, taskID string, wake bool) (Merge, error) {
	m.mu.Lock()
	lr := m.rooms[roomID]
	if lr == nil || m.copies == nil || lr.state.open.Files != agentproto.RoomFilesOwn || lr.merging[taskID] {
		m.mu.Unlock()
		return Merge{}, nil
	}
	t, ok := lr.state.task(taskID)
	if !ok || t.State != agentproto.RoomTaskDone || t.Merged {
		m.mu.Unlock()
		return Merge{}, nil
	}
	mem, _ := lr.state.member(t.Holder)
	sessionID, branch := mem.SessionID, lr.state.open.Branch
	msg := fmt.Sprintf("%s (%s, %s)", t.Title, t.ID, mem.Name)
	lr.merging[taskID] = true
	m.mu.Unlock()

	res, err := m.copies.Finish(ctx, sessionID, branch, msg)

	m.mu.Lock()
	delete(lr.merging, taskID)
	if m.rooms[roomID] != lr {
		m.mu.Unlock()
		return res, err
	}
	var fx effects
	switch {
	case err != nil:
		// Kong could not merge at all: the person looks, and Kong tries
		// again when the room goes on.
		why := agentproto.TruncateRunes(fmt.Sprintf("Kong could not merge %s: %v", taskID, err), 300)
		recs := []agentproto.RoomRecord{{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: taskID, Action: agentproto.RoomTaskNote, Note: why}}}
		if !lr.state.paused {
			recs = append(recs, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordPause, Pause: &agentproto.RoomPause{On: true, By: agentproto.RoomAuthorKong, Why: why}})
		}
		_ = m.commitLocked(lr, recs...)
	case len(res.Conflicts) > 0:
		if m.commitLocked(lr, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordConflict, Conflict: &agentproto.RoomConflict{Task: taskID, Files: res.Conflicts}}) == nil {
			lr.reminded[mem.ID] = false
			// Resolving the conflict is work on the task again.
			if t, ok := lr.state.task(taskID); ok && t.State == agentproto.RoomTaskDoing {
				m.holdLocked(lr, t.Holder, taskID)
			}
			if t, _ := lr.state.task(taskID); wake && t.State == agentproto.RoomTaskDoing {
				if w, ok := m.wakeLocked(lr, t.Holder, conflictNote(t, branch), agentproto.KongWake(agentproto.RoomWakeConflict, t.Title)); ok {
					fx.add(w)
				}
			}
		}
	default:
		_ = m.commitLocked(lr, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordMerged, Merged: &agentproto.RoomMerged{Task: taskID, Commit: res.Commit, Files: res.Files}})
	}
	m.mu.Unlock()
	m.apply(ctx, fx)
	return res, err
}

func conflictNote(t *agentproto.RoomTask, branch string) string {
	return fmt.Sprintf("Your work on task %s did not merge with the room's: %s. Bring the room's work into your copy with `git merge %s`, resolve, and finish the task again.", t.ID, strings.Join(t.Conflicts, ", "), branch)
}

// mergeReply is what a member's done call tells it about its merge.
func mergeReply(res Merge, err error, t agentproto.RoomTask, branch string) string {
	switch {
	case err != nil:
		return " Kong could not merge it yet, and the room waits for the person."
	case len(res.Conflicts) > 0:
		return " " + conflictNote(&t, branch)
	case res.Commit == "":
		return " It changed no files."
	}
	return fmt.Sprintf(" Kong merged it into the room branch as %s.", shortCommit(res.Commit))
}

func shortCommit(c string) string {
	if len(c) > 10 {
		return c[:10]
	}
	return c
}

// Diff is what a room with own copies changed since it started
// (docs/specs/hive.md 4.5).
func (m *Module) Diff(ctx context.Context, roomID string) (agentproto.RoomDiff, error) {
	room, err := m.roomAnyState(roomID)
	if err != nil {
		return agentproto.RoomDiff{}, err
	}
	if room.Files != agentproto.RoomFilesOwn || m.copies == nil {
		return agentproto.RoomDiff{}, errors.New("room: only a room with own copies has a branch to compare")
	}
	d, err := m.copies.Diff(ctx, room.ProjectID, room.BaseBranch, room.Branch)
	d.RoomID, d.Base, d.Branch = room.ID, room.BaseBranch, room.Branch
	return d, err
}

// BringIn merges the room's work into the person's checkout of the project.
// Only the person does it, by confirming in the app (docs/specs/hive.md 4.5).
func (m *Module) BringIn(ctx context.Context, roomID string) (Merge, error) {
	room, err := m.roomAnyState(roomID)
	if err != nil {
		return Merge{}, err
	}
	if room.Files != agentproto.RoomFilesOwn || m.copies == nil {
		return Merge{}, errors.New("room: only a room with own copies has work to bring in")
	}
	for _, t := range room.Tasks {
		if t.State == agentproto.RoomTaskDone && !t.Merged {
			return Merge{}, fmt.Errorf("room: %s is not merged into the room branch yet", t.ID)
		}
	}
	res, err := m.copies.BringIn(ctx, room.ProjectID, room.BaseBranch, room.Branch, fmt.Sprintf("Bring in %s (%s)", room.Title, room.ID))
	if err == nil && len(res.Conflicts) == 0 {
		m.recordBrought(roomID, res)
	}
	return res, err
}

// roomAnyState is a room, live or ended.
func (m *Module) roomAnyState(roomID string) (agentproto.Room, error) {
	if r, ok := m.Room(roomID); ok {
		return r, nil
	}
	if m.db == nil {
		return agentproto.Room{}, ErrNoRoom
	}
	st, err := Load(m.db, roomID)
	if err != nil {
		return agentproto.Room{}, err
	}
	return st.View(), nil
}

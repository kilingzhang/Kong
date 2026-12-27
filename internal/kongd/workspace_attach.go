//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"kong/internal/projectsetup"
	"kong/internal/wsfs"
	"kong/internal/wsfsclient"
	"kong/internal/wsfsmount"
)

// A chat lives on the computer that runs its agent, and works in the folder of
// the computer that holds the project (docs/specs/chat-home.md). This file has
// the calls between the two.

func (s *Server) registerChatHomeMethods() {
	register := func(name string, call func(ctx context.Context, payload json.RawMessage) (any, error)) {
		s.RegisterMethod(name, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
			if apiErr := yourDeviceRequired(p); apiErr != nil {
				return nil, apiErr
			}
			if s.agent == nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, "agent service unavailable")
			}
			out, err := call(ctx, payload)
			if err != nil {
				return nil, mapAgentError(err)
			}
			return out, nil
		})
	}
	register("workspace.attach", func(ctx context.Context, payload json.RawMessage) (any, error) {
		var in agentproto.AttachWorkspaceInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		return s.lendFolder(ctx, in)
	})
	register("workspace.worktree.create", func(ctx context.Context, payload json.RawMessage) (any, error) {
		var in agentproto.CreateWorktreeInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		return s.agent.NewWorktreeFor(ctx, in)
	})
	register("workspace.checkout", func(ctx context.Context, payload json.RawMessage) (any, error) {
		var in agentproto.CheckoutInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		return s.agent.CheckoutFor(ctx, in)
	})
	register("workspace.files", func(ctx context.Context, payload json.RawMessage) (any, error) {
		var in agentproto.WorkspaceFilesInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		return s.agent.WorkspaceFilesFor(ctx, in)
	})
	register("workspace.loan.check", func(_ context.Context, payload json.RawMessage) (any, error) {
		var in agentproto.LoanCheckInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		return s.agent.LoanState(strings.TrimSpace(in.SessionID)), nil
	})
	register("session.tool", func(ctx context.Context, payload json.RawMessage) (any, error) {
		var in agentproto.SessionToolInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		return s.runSessionTool(ctx, in)
	})
	register("session.owner_tool", func(ctx context.Context, payload json.RawMessage) (any, error) {
		var in agentproto.SessionToolInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		return s.runOwnerTool(ctx, in)
	})
	register("session.owner_turn", func(ctx context.Context, payload json.RawMessage) (any, error) {
		var in agentproto.OwnerTurnInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		return s.agent.OwnerTurn(ctx, in)
	})
	register("session.room_start", func(ctx context.Context, payload json.RawMessage) (any, error) {
		var in agentproto.RoomMemberStart
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		return s.agent.StartRoomMember(ctx, in)
	})
	register("session.room_state", func(_ context.Context, payload json.RawMessage) (any, error) {
		var in agentproto.RoomChat
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		return s.agent.RoomChatState(in), nil
	})
	register("session.flow_start", func(ctx context.Context, payload json.RawMessage) (any, error) {
		var in agentproto.FlowChatStart
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		return s.agent.StartFlowChat(ctx, in)
	})
	scheduledRun := func(ctx context.Context, payload json.RawMessage) (any, error) {
		var in agentproto.ScheduledRun
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		return s.agent.StartScheduledRun(ctx, in)
	}
	register("session.scheduled_run", scheduledRun)
	register("session.scheduled_flow", scheduledRun)
	register("peer.notes.deliver", func(ctx context.Context, payload json.RawMessage) (any, error) {
		var in agentproto.DeliverPeerNotesInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		applied, err := s.agent.ApplyPeerNotes(ctx, in)
		return agentproto.DeliverPeerNotesOutput{AppliedSeq: applied}, err
	})
}

// lendFolder gives a chat on another computer the folder of a project here.
func (s *Server) lendFolder(ctx context.Context, in agentproto.AttachWorkspaceInput) (agentproto.AttachWorkspaceOutput, error) {
	store, apiErr := s.wsfsStore()
	if apiErr != nil {
		return agentproto.AttachWorkspaceOutput{}, apiErr
	}
	out, err := s.agent.LendWorkspace(ctx, in)
	if err != nil {
		return agentproto.AttachWorkspaceOutput{}, err
	}
	lease, err := store.LendLease(wsfs.CreateLeaseOptions{
		HostDeviceKey: s.hostID,
		SessionID:     in.SessionID,
		WorktreeID:    in.WorktreeLeaseID,
		RepoName:      firstNonEmptyString(strings.TrimSpace(in.RepoName), strings.TrimSpace(out.Project.Name), filepath.Base(out.Checkout)),
		RootPath:      out.Checkout,
		RuntimeMode:   in.RuntimeMode,
		ExtraRoots:    out.Project.ExtraRoots,
		Withhold:      projectsetup.Withheld(out.Checkout),
	})
	if err != nil {
		return agentproto.AttachWorkspaceOutput{}, err
	}
	out.Attachment = *lease.Wire()
	if in.Engine != "" {
		setup := s.projectOfLease(ctx, lease, in.MountRoot).setup(in.Engine)
		out.Setup = &setup
	}
	return out, nil
}

// borrowedFolderPath is where the folder that device lends to a session is
// mounted here.
func (s *Server) borrowedFolderPath(device, sessionID, name string) string {
	if s.transports.wsfsMounts == nil || s.transports.wsfsMounts.mounter == nil {
		return ""
	}
	return s.transports.wsfsMounts.mounter.TargetPath(wsfs.AttachmentID(device, sessionID), name)
}

// borrowFolder asks device for the folder of a session here and mounts it.
func (s *Server) borrowFolder(ctx context.Context, device string, in agentproto.AttachWorkspaceInput) (agentsvc.BorrowedFolder, error) {
	mounts := s.transports.wsfsMounts
	if mounts == nil || mounts.mounter == nil {
		return agentsvc.BorrowedFolder{}, fmt.Errorf("%w: workspace mounter unavailable", wsfsmount.ErrMountUnavailable)
	}
	access := s.systemAccess()
	if !access.files {
		access = s.findSystemAccess()
	}
	if !access.files {
		return agentsvc.BorrowedFolder{}, fmt.Errorf("%w: %s", wsfsmount.ErrMountUnavailable, access.filesStatus)
	}
	out, err := s.askForFolder(ctx, device, in)
	if err != nil {
		return agentsvc.BorrowedFolder{}, err
	}
	root, err := mounts.borrow(ctx, device, in.SessionID, out.Attachment)
	if err != nil {
		return agentsvc.BorrowedFolder{}, err
	}
	return agentsvc.BorrowedFolder{AttachWorkspaceOutput: out, MountRoot: root}, nil
}

// folderThere reports whether a session here can go on with the folder that
// device lends it, without asking for it again.
func (s *Server) folderThere(device, sessionID string) bool {
	mounts := s.transports.wsfsMounts
	client := mounts.clientForSession(sessionID)
	if client == nil || !client.InTouch() {
		return false
	}
	// The client goes on when the system takes the mount away, and the folder
	// is empty then.
	if !mounts.handleForSession(sessionID).Mounted() {
		return false
	}
	_, online := s.peerClientForAttachedHost(device)
	return online
}

func (s *Server) askForFolder(ctx context.Context, device string, in agentproto.AttachWorkspaceInput) (agentproto.AttachWorkspaceOutput, error) {
	var out agentproto.AttachWorkspaceOutput
	in.ChatHost = s.hostID
	err := s.callProjectHost(ctx, device, "workspace.attach", in, &out)
	return out, err
}

// newWorktreeOn has device make a worktree of its project for a session here.
func (s *Server) newWorktreeOn(ctx context.Context, device string, in agentproto.CreateWorktreeInput) (agentproto.CreateWorktreeOutput, error) {
	var out agentproto.CreateWorktreeOutput
	in.Chat.ChatHost = s.hostID
	err := s.callProjectHost(ctx, device, "workspace.worktree.create", in, &out)
	return out, err
}

// checkoutOn has device do something with a checkout of its project.
func (s *Server) checkoutOn(ctx context.Context, device string, in agentproto.CheckoutInput) (agentproto.CheckoutOutput, error) {
	var out agentproto.CheckoutOutput
	in.Chat.ChatHost = s.hostID
	err := s.callProjectHost(ctx, device, "workspace.checkout", in, &out)
	return out, err
}

// filesOn has device record or take back the files of a session here.
func (s *Server) filesOn(ctx context.Context, device string, in agentproto.WorkspaceFilesInput) (agentproto.WorkspaceFilesOutput, error) {
	var out agentproto.WorkspaceFilesOutput
	in.Chat.ChatHost = s.hostID
	err := s.callProjectHost(ctx, device, "workspace.files", in, &out)
	return out, err
}

func (s *Server) callProjectHost(ctx context.Context, device, method string, in, out any) error {
	cli, ok := s.peerClientForAttachedHost(device)
	if !ok {
		return s.projectHostOffline(device)
	}
	return cli.Call(ctx, method, in, out)
}

// projectHostOffline is the reason nothing can be done with a project whose
// computer is not connected.
func (s *Server) projectHostOffline(device string) error {
	return &kongproto.APIError{
		Code: kongproto.ErrCodeFilesOffline, Status: http.StatusServiceUnavailable, Device: device,
		Message: fmt.Sprintf("The project's files are on %s, which is offline.", s.deviceName(device)),
	}
}

// deviceName is what the user calls one of their computers.
func (s *Server) deviceName(device string) string {
	if s.transports.peerHub != nil {
		if p := s.transports.peerHub.resolveDirectPeer(device); p != nil {
			p.mu.RLock()
			defer p.mu.RUnlock()
			if name := pathfmt.DisplayHostLabel(firstNonEmptyString(p.label, p.record.Label)); name != "" {
				return name
			}
		}
	}
	return "another computer"
}

// projectOnPeer returns a reference to the project that device holds, as this
// server knows it from that computer's lists.
func (s *Server) projectOnPeer(ctx context.Context, device, projectID string) (agentproto.Project, error) {
	device, projectID = strings.TrimSpace(device), strings.TrimSpace(projectID)
	if s.transports.peerHub == nil {
		return agentproto.Project{}, s.projectHostOffline(device)
	}
	p := s.transports.peerHub.resolveDirectPeer(device)
	if p == nil {
		return agentproto.Project{}, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "The computer that holds this project is not one of your devices.")
	}
	find := func() (agentproto.Project, bool) {
		p.mu.RLock()
		defer p.mu.RUnlock()
		projects, os := p.idx.log.Index.Projects, ""
		if p.caps.capabilities != nil {
			os = p.caps.capabilities.OS
		}
		at := slices.IndexFunc(projects, func(proj agentproto.Project) bool { return proj.ID == projectID && proj.ArchivedAt == nil })
		if at < 0 || p.hostID == "" {
			return agentproto.Project{}, false
		}
		return agentproto.NewProjectReference(projects[at], p.hostID, os), true
	}
	if proj, ok := find(); ok {
		return proj, nil
	}
	p.mu.RLock()
	cli := p.client
	if !p.online {
		cli = nil
	}
	p.mu.RUnlock()
	if cli == nil {
		return agentproto.Project{}, s.projectHostOffline(device)
	}
	// The project may be so new that its computer has not announced it yet.
	if err := s.transports.peerHub.fetchPeerIndex(ctx, p, cli); err != nil {
		return agentproto.Project{}, err
	}
	if proj, ok := find(); ok {
		return proj, nil
	}
	return agentproto.Project{}, agentsvc.ErrProjectNotFound
}

// checkLoan asks device what its chat does with a folder of this computer.
func (s *Server) checkLoan(ctx context.Context, device, sessionID string) (agentproto.LentStateInput, error) {
	var out agentproto.LentStateInput
	cli, ok := s.peerClientForAttachedHost(device)
	if !ok {
		return out, agentsvc.ErrPeerOffline
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	err := cli.Call(ctx, "workspace.loan.check", agentproto.LoanCheckInput{SessionID: sessionID}, &out)
	return out, err
}

// deliverPeerNotes hands notes to one of the user's computers.
func (s *Server) deliverPeerNotes(ctx context.Context, device string, notes []agentproto.PeerNote) (int64, error) {
	cli, ok := s.peerClientForAttachedHost(device)
	if !ok {
		return 0, agentsvc.ErrPeerOffline
	}
	var out agentproto.DeliverPeerNotesOutput
	err := cli.Call(ctx, "peer.notes.deliver", agentproto.DeliverPeerNotesInput{From: s.hostID, Notes: notes}, &out)
	return out.AppliedSeq, err
}

// borrow mounts the folder that device lends to a session here. A session whose
// folder is mounted goes on with that mount: the agent works in it. A mount the
// system took away is made anew, so that the agent never starts in an empty
// folder.
func (m *runnerMountManager) borrow(ctx context.Context, device, sessionID string, att kongproto.WorkspaceAttachment) (string, error) {
	defer m.change(att.AttachmentID)()
	if existing := m.mounted(att.AttachmentID, ""); existing != nil {
		if existing.Client != nil && !existing.Client.Ended() && existing.Mounted() {
			existing.Client.Reuse(att)
			existing.Client.ExpectAgent()
			m.mu.Lock()
			m.bySess[sessionID] = att.AttachmentID
			m.mu.Unlock()
			return existing.MountRoot, nil
		}
		m.unmount(att.AttachmentID, true)
	}
	srv := m.srv
	client := wsfsclient.New(wsfsclient.Options{
		Attachment: att,
		Transport:  &peerHubWSFSTransport{srv: srv, hostKey: device},
		Reattach: func(ctx context.Context) (kongproto.WorkspaceAttachment, error) {
			in, ok := srv.agent.LoanRequest(sessionID)
			if !ok {
				return kongproto.WorkspaceAttachment{}, wsfs.ErrLeaseNotFound
			}
			out, err := srv.askForFolder(ctx, device, in)
			return out.Attachment, err
		},
		Working:   func() bool { return srv.agent.LoanState(sessionID).Working },
		OnRevoked: func() { srv.folderWithdrawn(device, sessionID, att.AttachmentID) },
	})
	client.ExpectAgent() // Mounting takes longer than fetching what the agent needs first.
	handle, err := m.mounter.Mount(ctx, client, att.RepoName)
	if err != nil {
		client.Close(true)
		return "", err
	}
	m.mu.Lock()
	m.byAttID[att.AttachmentID] = handle
	m.bySess[sessionID] = att.AttachmentID
	m.mu.Unlock()
	return handle.MountRoot, nil
}

// folderWithdrawn unmounts a folder its computer does not lend any more. The
// chat stays and asks again with its next message.
func (s *Server) folderWithdrawn(device, sessionID, attID string) {
	s.agent.ProjectFolderWithdrawn(sessionID, s.deviceName(device))
	mounts := s.transports.wsfsMounts
	defer mounts.change(attID)()
	if existing := mounts.mounted(attID, ""); existing != nil && existing.Client != nil && !existing.Client.Ended() {
		return // It was lent again since.
	}
	mounts.unmount(attID, true)
}

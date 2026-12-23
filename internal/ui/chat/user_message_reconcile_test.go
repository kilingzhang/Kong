package chat

import (
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/gateway"
	"kong/internal/kongrpc"
	translationui "kong/internal/ui/chat/translation"
)

type reconcileTestHost struct {
	*fakeChatHost
	trans *translationui.Controller
}

func (h *reconcileTestHost) Translation() *translationui.Controller { return h.trans }

// onHost names the computer that ctrl is connected to.
func onHost(ctrl *Controller, hostID string) {
	ctrl.gw.Nodes["self"] = &gateway.MeshNodeState{Summary: kongrpc.MeshNodeSummary{HostID: hostID, IsIngress: true}}
}

func TestOptimisticUserItemReconcilesRemoteAttachmentRewrite(t *testing.T) {
	const (
		sessionID = "sess-remote-image"
		turnID    = "turn-1"
		itemID    = "user-1"
	)
	text := "The home page layout is clearly broken: everything is tiny, it wastes space, and it does not use the safe area."
	localPrompt := citation.Serialize(citation.Citation{
		Version:   citation.Version,
		Path:      "/private/var/mobile/tmp/0-IMG_6680.png",
		MediaKind: agentproto.MediaKindLocalImage,
		Name:      "0-IMG_6680.png",
		Detail:    agentproto.ImageDetailAuto,
	}) + " " + text
	remotePrompt := citation.Serialize(citation.Citation{
		Version:   citation.Version,
		Path:      "/Users/dev/Library/Application Support/Kong/uploads/0-IMG_6680.png",
		MediaKind: agentproto.MediaKindLocalImage,
		Name:      "0-IMG_6680.png",
		Detail:    agentproto.ImageDetailAuto,
	}) + " " + text

	for _, tc := range []struct {
		name         string
		userEventSeq uint64
		turnStartSeq uint64
	}{
		{name: "turn started first", userEventSeq: 2, turnStartSeq: 1},
		{name: "user item first", userEventSeq: 1, turnStartSeq: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeHost := newFakeChatHost()
			ctrl, _ := newTestChatController(fakeHost)
			ctrl.Host = &reconcileTestHost{fakeChatHost: fakeHost, trans: &translationui.Controller{}}
			sv := ctrl.State.EnsureSessionView(sessionID)
			opt := &AgentRenderItem{
				ID:         "optimistic-user-1",
				UIKey:      "optimistic-user-1",
				Kind:       "user",
				Text:       localPrompt,
				Status:     "completed",
				Completed:  true,
				Optimistic: true,
				Media: []agentproto.MediaInput{{
					Kind: agentproto.MediaKindLocalImage,
					Path: "/private/var/mobile/tmp/0-IMG_6680.png",
					Name: "0-IMG_6680.png",
				}},
			}
			sv.Items = append(sv.Items, opt)
			sv.IndexRenderItem(opt)

			events := []agentproto.SessionEvent{
				{
					Seq:       tc.turnStartSeq,
					SessionID: sessionID,
					TurnID:    turnID,
					Type:      "turn_started",
					Status:    "running",
				},
				{
					Seq:       tc.userEventSeq,
					SessionID: sessionID,
					TurnID:    turnID,
					ItemID:    itemID,
					Type:      "item_completed",
					Status:    "completed",
					Text:      remotePrompt,
					Item:      &agentproto.TurnItem{ID: itemID, Kind: "user", Text: remotePrompt, Status: "completed"},
				},
				{
					Seq:       3,
					SessionID: sessionID,
					TurnID:    turnID,
					Type:      "turn_completed",
					Status:    "completed",
					TurnItems: []agentproto.TurnItem{{ID: itemID, Kind: "user", Text: remotePrompt, Status: "completed"}},
				},
			}
			for _, ev := range events {
				ctrl.ApplyAgentSessionEvent(ev)
			}

			var users []*AgentRenderItem
			for _, it := range sv.Items {
				if it != nil && it.Kind == "user" {
					users = append(users, it)
				}
			}
			if len(users) != 1 {
				t.Fatalf("expected one user bubble after remote attachment rewrite, got %d: %+v", len(users), users)
			}
			if users[0].Optimistic {
				t.Fatalf("user bubble stayed optimistic: %+v", users[0])
			}
		})
	}
}

func TestAgentUserItemMatchesOptimisticTextNormalizesMediaPaths(t *testing.T) {
	text := "The home page layout is clearly broken."
	media := func(path, name, kind string) string {
		return citation.Serialize(citation.Citation{
			Version:   citation.Version,
			Path:      path,
			MediaKind: kind,
			Name:      name,
			Detail:    agentproto.ImageDetailAuto,
		})
	}
	local := media("/private/var/mobile/tmp/0-IMG_6680.png", "0-IMG_6680.png", agentproto.MediaKindLocalImage) + " " + text
	remote := media("/Users/dev/Kong/uploads/0-IMG_6680.png", "0-IMG_6680.png", agentproto.MediaKindLocalImage) + " " + text
	if !agentUserItemMatchesOptimisticText(local, remote, nil, agentproto.Session{}) {
		t.Fatal("same attachment moved to a remote path should match")
	}
	otherName := media("/Users/dev/Kong/uploads/0-IMG_6681.png", "0-IMG_6681.png", agentproto.MediaKindLocalImage) + " " + text
	if agentUserItemMatchesOptimisticText(local, otherName, nil, agentproto.Session{}) {
		t.Fatal("a different attachment name must not match")
	}
	otherKind := media("/Users/dev/Kong/uploads/0-IMG_6680.png", "0-IMG_6680.png", agentproto.MediaKindLocalVideo) + " " + text
	if agentUserItemMatchesOptimisticText(local, otherKind, nil, agentproto.Session{}) {
		t.Fatal("a different attachment kind must not match")
	}
	fileLocal := media("/private/var/mobile/tmp/report.pdf", "report.pdf", agentproto.MediaKindFile) + " " + text
	fileRemote := media("/Users/dev/Kong/uploads/20261210/upload-report.pdf", "report.pdf", agentproto.MediaKindFile) + " " + text
	if !agentUserItemMatchesOptimisticText(fileLocal, fileRemote, nil, agentproto.Session{}) {
		t.Fatal("a plain file attachment moved to a remote path should match")
	}
	multiLocal := media("/private/var/mobile/tmp/0-IMG_6680.png", "0-IMG_6680.png", agentproto.MediaKindLocalImage) +
		" " + media("/private/var/mobile/tmp/notes.txt", "notes.txt", agentproto.MediaKindFile) + " " + text
	multiRemote := media("/Users/dev/Kong/uploads/20261210/upload-0-IMG_6680.png", "0-IMG_6680.png", agentproto.MediaKindLocalImage) +
		" " + media("/private/var/mobile/tmp/notes.txt", "notes.txt", agentproto.MediaKindFile) + " " + text
	if !agentUserItemMatchesOptimisticText(multiLocal, multiRemote, nil, agentproto.Session{}) {
		t.Fatal("a partially rewritten multi-attachment message should match")
	}
	withoutMedia := text
	if agentUserItemMatchesOptimisticText(local, withoutMedia, nil, agentproto.Session{}) {
		t.Fatal("a message without the attachment must not match")
	}
	if !agentUserItemMatchesOptimisticText(text, text, nil, agentproto.Session{}) {
		t.Fatal("identical plain text should match")
	}
}

func TestHydrateReconcilesOptimisticUserItemWithRemoteAttachmentRewrite(t *testing.T) {
	const (
		sessionID = "sess-hydrate-remote-image"
		turnID    = "turn-1"
		itemID    = "user-1"
	)
	text := "The home page layout is clearly broken."
	localPrompt := citation.Serialize(citation.Citation{
		Version:   citation.Version,
		Path:      "/private/var/mobile/tmp/0-IMG_6680.png",
		MediaKind: agentproto.MediaKindLocalImage,
		Name:      "0-IMG_6680.png",
		Detail:    agentproto.ImageDetailAuto,
	}) + " " + text
	remotePrompt := citation.Serialize(citation.Citation{
		Version:   citation.Version,
		Path:      "/Users/dev/Library/Application Support/Kong/uploads/0-IMG_6680.png",
		MediaKind: agentproto.MediaKindLocalImage,
		Name:      "0-IMG_6680.png",
		Detail:    agentproto.ImageDetailAuto,
	}) + " " + text

	fakeHost := newFakeChatHost()
	ctrl, _ := newTestChatController(fakeHost)
	ctrl.Host = &reconcileTestHost{fakeChatHost: fakeHost, trans: &translationui.Controller{}}
	sv := ctrl.State.EnsureSessionView(sessionID)
	opt := &AgentRenderItem{
		ID:         "optimistic-user-1",
		UIKey:      "optimistic-user-1",
		Kind:       "user",
		Text:       localPrompt,
		Status:     "completed",
		Completed:  true,
		Optimistic: true,
		Media: []agentproto.MediaInput{{
			Kind: agentproto.MediaKindLocalImage,
			Path: "/private/var/mobile/tmp/0-IMG_6680.png",
			Name: "0-IMG_6680.png",
		}},
	}
	sv.Items = append(sv.Items, opt)
	sv.IndexRenderItem(opt)

	ctrl.ApplyAgentHydrateResultWithOptions(agentproto.HydrateResult{
		LastSeq:      4,
		ActiveTurnID: turnID,
		Session: agentproto.Session{
			ID:     sessionID,
			Status: "running",
		},
		Turns: []agentproto.HydrateTurn{{
			TurnID: turnID,
			Status: "inProgress",
			Items: []agentproto.TurnItem{{
				ID:     itemID,
				Kind:   "user",
				Text:   remotePrompt,
				Status: "completed",
			}},
		}},
	}, false, false)

	var users []*AgentRenderItem
	for _, it := range sv.Items {
		if it != nil && it.Kind == "user" {
			users = append(users, it)
		}
	}
	if len(users) != 1 {
		t.Fatalf("expected one user bubble after hydrate with remote attachment rewrite, got %d: %+v", len(users), users)
	}
	if users[0].Optimistic {
		t.Fatalf("user bubble stayed optimistic: %+v", users[0])
	}
}

func TestNewOptimisticAgentUserItemCanonicalizesSessionReference(t *testing.T) {
	const hostID = "hostid:test-host"
	fakeHost := newFakeChatHost()
	ctrl, _ := newTestChatController(fakeHost)
	ctrl.Host = &reconcileTestHost{fakeChatHost: fakeHost, trans: &translationui.Controller{}}
	onHost(ctrl, hostID)

	rawRef := AgentSessionReference{SessionID: "sess-ref", AgentType: "codex", ServerID: "local", Title: "Referenced"}
	canonicalRef := rawRef
	canonicalRef.ServerID = hostID
	rawPrompt := rawRef.PromptText() + " continue from here"
	canonicalPrompt := canonicalRef.PromptText() + " continue from here"
	if got := ctrl.CanonicalizeSessionReferences(rawPrompt); got != canonicalPrompt {
		t.Fatalf("test setup: canonical prompt = %q, want %q", got, canonicalPrompt)
	}

	opt := ctrl.NewOptimisticAgentUserItem(rawPrompt, strings.TrimSpace(rawPrompt), nil, nil, nil, nil)
	if opt.Text != canonicalPrompt {
		t.Fatalf("optimistic text = %q, want canonical %q", opt.Text, canonicalPrompt)
	}
}

func TestOptimisticUserItemReconcilesCanonicalizedSessionReference(t *testing.T) {
	const (
		sessionID = "sess-canonical-ref"
		turnID    = "turn-1"
		itemID    = "user-1"
		hostID    = "hostid:test-host"
	)
	rawRef := AgentSessionReference{SessionID: "sess-ref", AgentType: "codex", ServerID: "local", Title: "Referenced"}
	canonicalRef := rawRef
	canonicalRef.ServerID = hostID
	rawPrompt := rawRef.PromptText() + " continue from here"
	canonicalPrompt := canonicalRef.PromptText() + " continue from here"

	for _, tc := range []struct {
		name         string
		userEventSeq uint64
		turnStartSeq uint64
	}{
		{name: "turn started first", userEventSeq: 2, turnStartSeq: 1},
		{name: "user item first", userEventSeq: 1, turnStartSeq: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeHost := newFakeChatHost()
			ctrl, _ := newTestChatController(fakeHost)
			ctrl.Host = &reconcileTestHost{fakeChatHost: fakeHost, trans: &translationui.Controller{}}
			onHost(ctrl, hostID)
			sv := ctrl.State.EnsureSessionView(sessionID)
			opt := ctrl.NewOptimisticAgentUserItem(rawPrompt, strings.TrimSpace(rawPrompt), nil, nil, nil, nil)
			sv.Items = append(sv.Items, opt)
			sv.IndexRenderItem(opt)

			events := []agentproto.SessionEvent{
				{
					Seq:       tc.turnStartSeq,
					SessionID: sessionID,
					TurnID:    turnID,
					Type:      "turn_started",
					Status:    "running",
				},
				{
					Seq:       tc.userEventSeq,
					SessionID: sessionID,
					TurnID:    turnID,
					ItemID:    itemID,
					Type:      "item_completed",
					Status:    "completed",
					Text:      canonicalPrompt,
					Item:      &agentproto.TurnItem{ID: itemID, Kind: "user", Text: canonicalPrompt, Status: "completed"},
				},
				{
					Seq:       3,
					SessionID: sessionID,
					TurnID:    turnID,
					Type:      "turn_completed",
					Status:    "completed",
					TurnItems: []agentproto.TurnItem{{ID: itemID, Kind: "user", Text: canonicalPrompt, Status: "completed"}},
				},
			}
			for _, ev := range events {
				ctrl.ApplyAgentSessionEvent(ev)
			}

			var users []*AgentRenderItem
			for _, it := range sv.Items {
				if it != nil && it.Kind == "user" {
					users = append(users, it)
				}
			}
			if len(users) != 1 {
				t.Fatalf("expected one user bubble after session reference rewrite, got %d: %+v", len(users), users)
			}
			if users[0].Optimistic {
				t.Fatalf("user bubble stayed optimistic: %+v", users[0])
			}
		})
	}
}

// TestOptimisticUserItemReconcilesByClientMessageID covers the message
// identity: the server's copy replaces the optimistic bubble of the same send
// even when its text differs (a translated prompt), and never the bubble of a
// different send with the same text.
func TestOptimisticUserItemReconcilesByClientMessageID(t *testing.T) {
	const (
		sessionID = "sess-client-message-id"
		turnID    = "turn-1"
	)
	newCtrl := func(t *testing.T, optText, optClientID string) (*Controller, *SessionView) {
		t.Helper()
		fakeHost := newFakeChatHost()
		ctrl, _ := newTestChatController(fakeHost)
		ctrl.Host = &reconcileTestHost{fakeChatHost: fakeHost, trans: &translationui.Controller{}}
		sv := ctrl.State.EnsureSessionView(sessionID)
		opt := &AgentRenderItem{
			ID: "optimistic-user-1", UIKey: "optimistic-user-1", Kind: "user", Text: optText,
			Status: "completed", Completed: true, Optimistic: true, ClientMessageID: optClientID,
		}
		sv.Items = append(sv.Items, opt)
		sv.IndexRenderItem(opt)
		return ctrl, sv
	}
	userEvent := func(text, clientID string) agentproto.SessionEvent {
		return agentproto.SessionEvent{
			Seq: 2, SessionID: sessionID, TurnID: turnID, ItemID: "user-1", Type: "item_completed", Status: "completed", Text: text,
			Item: &agentproto.TurnItem{ID: "user-1", Kind: "user", Text: text, Status: "completed", ClientMessageID: clientID},
		}
	}
	hydrate := func(text, clientID string) agentproto.HydrateResult {
		return agentproto.HydrateResult{
			LastSeq: 4, ActiveTurnID: turnID,
			Session: agentproto.Session{ID: sessionID, Status: "running"},
			Turns: []agentproto.HydrateTurn{{TurnID: turnID, Status: "inProgress", Items: []agentproto.TurnItem{{
				ID: "user-1", Kind: "user", Text: text, Status: "completed", ClientMessageID: clientID,
			}}}},
		}
	}
	users := func(sv *SessionView) (all, optimistic int) {
		for _, it := range sv.Items {
			if it != nil && it.Kind == "user" {
				all++
				if it.Optimistic {
					optimistic++
				}
			}
		}
		return all, optimistic
	}

	t.Run("event with rewritten text", func(t *testing.T) {
		ctrl, sv := newCtrl(t, "服务器保留旧对话并拼接", "cmid-a")
		ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{Seq: 1, SessionID: sessionID, TurnID: turnID, Type: "turn_started", Status: "running"})
		ctrl.ApplyAgentSessionEvent(userEvent("Keep old conversations on the server and join them", "cmid-a"))
		if all, opt := users(sv); all != 1 || opt != 0 {
			t.Fatalf("users = %d (optimistic %d), want the server's copy only", all, opt)
		}
	})
	t.Run("event from another send with the same text", func(t *testing.T) {
		ctrl, sv := newCtrl(t, "ok", "cmid-b")
		ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{Seq: 1, SessionID: sessionID, TurnID: turnID, Type: "turn_started", Status: "running"})
		ctrl.ApplyAgentSessionEvent(userEvent("ok", "cmid-a"))
		if all, opt := users(sv); all != 2 || opt != 1 {
			t.Fatalf("users = %d (optimistic %d), want the other send's bubble kept", all, opt)
		}
	})
	t.Run("hydrate with rewritten text", func(t *testing.T) {
		ctrl, sv := newCtrl(t, "服务器保留旧对话并拼接", "cmid-a")
		ctrl.ApplyAgentHydrateResultWithOptions(hydrate("Keep old conversations on the server and join them", "cmid-a"), false, false)
		if all, opt := users(sv); all != 1 || opt != 0 {
			t.Fatalf("users = %d (optimistic %d), want the server's copy only", all, opt)
		}
	})
	t.Run("hydrate from another send with the same text", func(t *testing.T) {
		ctrl, sv := newCtrl(t, "ok", "cmid-b")
		ctrl.ApplyAgentHydrateResultWithOptions(hydrate("ok", "cmid-a"), false, false)
		if all, opt := users(sv); all != 2 || opt != 1 {
			t.Fatalf("users = %d (optimistic %d), want the other send's bubble kept", all, opt)
		}
	})
}

func TestOptimisticUserItemReconcilesWindowsRemoteAttachmentRewrite(t *testing.T) {
	const (
		sessionID = "sess-win-reconcile"
		turnID    = "turn-1"
		itemID    = "user-win-1"
	)
	localCit := citation.Citation{
		Version:   citation.Version,
		Path:      "/private/var/mobile/tmp/shot.png",
		MediaKind: agentproto.MediaKindLocalImage,
		Detail:    agentproto.ImageDetailAuto,
	}
	remoteCit := citation.Citation{
		Version:   citation.Version,
		Path:      `C:\Users\dev\.kong\uploads\shot.png`,
		MediaKind: agentproto.MediaKindLocalImage,
		Detail:    agentproto.ImageDetailAuto,
	}
	localPrompt := citation.Serialize(localCit) + " check this"
	remotePrompt := citation.Serialize(remoteCit) + " check this"

	fakeHost := newFakeChatHost()
	ctrl, _ := newTestChatController(fakeHost)
	ctrl.Host = &reconcileTestHost{fakeChatHost: fakeHost, trans: &translationui.Controller{}}
	sv := ctrl.State.EnsureSessionView(sessionID)
	opt := ctrl.NewOptimisticAgentUserItem(localPrompt, "check this", nil, []agentproto.MediaInput{{
		Kind: agentproto.MediaKindLocalImage,
		Path: "/private/var/mobile/tmp/shot.png",
	}}, nil, nil)
	sv.Items = append(sv.Items, opt)
	sv.IndexRenderItem(opt)

	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{
		Seq: 1, SessionID: sessionID, TurnID: turnID, Type: "turn_started", Status: "running",
	})
	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{
		Seq: 2, SessionID: sessionID, TurnID: turnID, ItemID: itemID, Type: "item_completed",
		Status: "completed", Text: remotePrompt,
		Item: &agentproto.TurnItem{ID: itemID, Kind: "user", Text: remotePrompt, Status: "completed"},
	})

	var users []*AgentRenderItem
	for _, it := range sv.Items {
		if it != nil && it.Kind == "user" {
			users = append(users, it)
		}
	}
	if len(users) != 1 || users[0].Optimistic {
		t.Fatalf("expected Windows remote echo to reconcile into 1 non-optimistic user bubble, got %d: %+v", len(users), users)
	}
}

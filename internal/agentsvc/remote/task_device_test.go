//go:build !ios && !android

package remote

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"testing"
	"time"
)

func TestTaskDeviceSelectionReachesRemoteDriverAcrossTurns(t *testing.T) {
	for _, variable := range []string{"KONG_SERVER", "KONG_SERVER_SOCK", "KONG_STATE_DIR"} {
		t.Setenv(variable, "")
	}
	client := newFakeControlClient()
	probes := 0
	root := t.TempDir()
	service, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir(), SelectTaskDevice: func(_ context.Context, _ kongproto.DeviceRequirements, cwd string) (string, error) {
		probes++
		if cwd != root {
			t.Fatalf("workspace=%q want %q", cwd, root)
		}
		return "peer-gpu", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	service.SetAttachedWorkspaceHooks(agentsvc.AttachedWorkspaceHooks{
		AttachLease: func(_ context.Context, sessionID, runtimeMode, workRoot, _ string, _ []kongproto.ExtraRoot) (*kongproto.WorkspaceAttachment, error) {
			if workRoot != root {
				t.Errorf("shared %q, want %q", workRoot, root)
			}
			return &kongproto.WorkspaceAttachment{AttachmentID: "att-1", SessionID: sessionID, RuntimeMode: runtimeMode}, nil
		},
	})
	dialed := ""
	service.RegisterDriver(NewDriver(Options{Dial: func(_ context.Context, serverID string) (ControlClient, error) { dialed = serverID; return client, nil }}))
	project, _, err := service.AddProject("task", root)
	if err != nil {
		t.Fatal(err)
	}
	root = project.RootPath
	session, _, err := service.CreateSessionWithContext(context.Background(), agentproto.CreateSessionOptions{ProjectID: project.ID, Engine: agentproto.EngineCodex, Model: "gpt-test", RuntimeMode: agentproto.RuntimeModeWorkspaceWrite, DeviceRequirements: &kongproto.DeviceRequirements{}})
	if err != nil {
		t.Fatal(err)
	}
	for _, prompt := range []string{"first", "following", "override"} {
		override := agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "gpt-override", "high", "fast")
		override.ServerID = "local"
		options := agentproto.TurnOptions{Engine: agentproto.EngineCodex, SkipTranslation: true}
		if prompt == "override" {
			options.ProfileOverride = &override
		}
		_, turnID, err := service.StartTurnWithOptions(context.Background(), session.ID, prompt, options)
		if err != nil {
			t.Fatalf("%s turn: %v", prompt, err)
		}
		if turnID == "" {
			t.Fatal("no remote turn ID")
		}
		client.emit("rsess-101", agentproto.SessionEvent{Type: "turn_completed", SessionID: "rsess-101", TurnID: turnID, Status: "completed"})
		deadline := time.Now().Add(time.Second)
		for {
			current, _, ok := service.FindSession(session.ID)
			if ok && current.Status != "running" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("remote completion did not settle")
			}
			time.Sleep(time.Millisecond)
		}
	}
	if probes != 1 || dialed != "peer-gpu" {
		t.Fatalf("probes=%d dialed=%q", probes, dialed)
	}
	current, _, _ := service.FindSession(session.ID)
	if current.UserSelection.ServerID != "peer-gpu" {
		t.Fatal("turn override changed persisted device")
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	starts, creates := 0, 0
	for _, call := range client.calls {
		switch call.Method {
		case "agent.project.add":
			t.Fatal("a shared project was added on the other computer")
		case "agent.session.create":
			creates++
			if call.Params["runtime_mode"] != agentproto.RuntimeModeWorkspaceWrite {
				t.Fatal("remote create lost runtime mode")
			}
			sel, _ := call.Params["user_selection"].(map[string]any)
			if sel["model"] != "gpt-test" || sel["provider_instance_id"] != "codex:default" || sel["server_id"] != nil || sel["device_requirements"] != nil {
				t.Fatalf("remote create selection=%+v", sel)
			}
		case "agent.turn.start":
			starts++
			wantModel := "gpt-test"
			if starts == 3 {
				wantModel = "gpt-override"
			}
			if call.Params["session_id"] != "rsess-101" || call.Params["model"] != wantModel || call.Params["runtime_mode"] != agentproto.RuntimeModeWorkspaceWrite {
				t.Fatalf("remote turn options=%+v", call.Params)
			}
		}
	}
	if starts != 3 || creates != 1 {
		t.Fatalf("remote calls: starts=%d creates=%d", starts, creates)
	}
}

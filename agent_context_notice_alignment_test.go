package main

import (
	chat "kong/internal/ui/chat"
	"image/png"
	"kong/internal/agentproto"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func TestAgentContextSystemLinesCenterInPane(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Context notices", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	parent, _, err := h.svc.CreateSession(proj.ID, "Parent thread", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	side, snap, err := h.svc.CreateSideChat(agentproto.CreateSideChatOptions{
		ParentSessionID: parent.ID,
		Title:           "Side thread",
	})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	sub, snap, _, err := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: parent.ID,
		ParentThreadID:  parent.ActiveNativeThreadID(),
		ThreadID:        "sub-thread",
		SubagentID:      "codex:sub-thread",
		AgentPath:       "/root/context_check",
		Role:            "worker",
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          agentproto.SubagentStatusCompleted,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	for _, sessionID := range []string{side.ID, sub.ID} {
		sv := a.chatCtrl().State.EnsureSessionView(sessionID)
		sv.Hydration.Hydrated = true
		sv.Items = []*chat.AgentRenderItem{{
			ID: "context-user-" + sessionID, TurnID: "context-turn-" + sessionID,
			Kind: "user", Text: "hello", Status: "completed", Completed: true,
		}}
	}

	wl := a.wsCtrl().EnsureLayout()
	blk := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	tt := newTester(t, a)
	tx := a.msg()
	for _, size := range [][2]int{{1100, 760}, {720, 480}} {
		tt.SetSize(size[0], size[1])
		for _, tc := range []struct {
			name        string
			sessionID   string
			label       string
			parentTitle string
			iconWidth   float32
		}{
			{name: "sidechat", sessionID: side.ID, label: tx.AgentSideChatContextFrom(), parentTitle: parent.Title, iconWidth: kit.UIIconSize},
			{name: "subagent", sessionID: sub.ID, label: tx.AgentSubagentSpawnedBy(), parentTitle: parent.Title, iconWidth: 13},
		} {
			blk.SessionID = tc.sessionID
			tt.Frame()
			saveAgentContextLineSnapshot(t, tt, tc.name, size)
			requireAgentContextLineCentered(t, tt, tx.ContentPaneLabel(), tc.label, tc.parentTitle, tc.iconWidth)
		}
	}
}

func saveAgentContextLineSnapshot(t *testing.T, tt *testpreview.Tester, name string, size [2]int) {
	t.Helper()
	dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name+"-"+strconv.Itoa(size[0])+"x"+strconv.Itoa(size[1])+".png")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func requireAgentContextLineCentered(
	t *testing.T,
	tt *testpreview.Tester,
	paneLabel, label, parentTitle string,
	iconWidth float32,
) {
	t.Helper()
	pane, ok := tt.Find(paneLabel)
	if !ok {
		t.Fatalf("missing content pane %q", paneLabel)
	}
	line, ok := tt.Find(label)
	if !ok {
		t.Fatalf("missing context line %q; texts=%v", label, tt.Texts())
	}
	var parentBtn ui.AccessInfo
	foundBtn := false
	for _, info := range tt.AccessAll() {
		if info.Role != ui.RoleButton || info.Name != parentTitle {
			continue
		}
		if info.Bounds.X < pane.X || info.Bounds.X+info.Bounds.W > pane.X+pane.W+1 {
			continue
		}
		if math.Abs(float64(info.Bounds.Y+info.Bounds.H/2-(line.Y+line.H/2))) > 2 {
			continue
		}
		parentBtn, foundBtn = info, true
		break
	}
	if !foundBtn {
		t.Fatalf("missing clickable parent %q on context line %q", parentTitle, label)
	}

	contentLeft := line.X - 6 - iconWidth
	contentRight := parentBtn.Bounds.X + parentBtn.Bounds.W
	gotCenter := contentLeft + (contentRight-contentLeft)/2
	wantCenter := pane.X + pane.W/2
	if math.Abs(float64(gotCenter-wantCenter)) > 1 {
		t.Fatalf(
			"context line %q off-center at %.0fx%.0f: content center=%.1f pane center=%.1f (line=%+v button=%+v)",
			label, pane.W, pane.H, gotCenter, wantCenter, line, parentBtn.Bounds,
		)
	}
}

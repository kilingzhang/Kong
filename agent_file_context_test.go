package main

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/internal/ui/workspace"
)

// Files and selections picked in the file preview or the file tree become
// chips in the composer and reach the model with the message.
func TestAgentFileContextAttachAndSend(t *testing.T) {
	var turns []mockTurnStartParams
	var h *agentTestHarness
	h = newAgentTestHarness(t, func(_ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		var result any = map[string]any{}
		switch req.Method {
		case "thread/start":
			result = map[string]any{
				"approvalPolicy": "on-request", "approvalsReviewer": "user",
				"cwd": h.repoDir, "model": "gpt-5.4", "modelProvider": "openai",
				"sandbox": map[string]any{"type": "workspaceWrite"},
				"thread": map[string]any{
					"id": "thr-file-context", "projectId": nil, "sessionId": "sess-wire", "cliVersion": "1.0.0",
					"createdAt": 1700000000, "cwd": h.repoDir, "modelProvider": "openai", "preview": "",
					"source": "exec", "status": map[string]any{"type": "idle"}, "turns": []any{},
					"updatedAt": 1700000000, "ephemeral": false,
				},
			}
		case "turn/start":
			var params mockTurnStartParams
			if err := json.Unmarshal(req.Params, &params); err != nil {
				t.Errorf("turn/start params: %v", err)
			}
			turns = append(turns, params)
			result = map[string]any{"turn": map[string]any{"id": "turn-1", "status": "inProgress", "items": []any{}}}
		}
		b, _ := json.Marshal(result)
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
	})
	root, err := filepath.EvalSymlinks(h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	srcDir := explorerTestTree(t, root)
	mainGo := filepath.Join(srcDir, "main.go")

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Kong", root)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "File context", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	tt.SetSize(1400, 900)
	if os.Getenv("KONG_RENDER_DIR") != "" {
		tt.SetScale(2)
	}
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(chatID)

	// attached returns what the composer holds, in the order it was added.
	attached := func() []citation.Citation {
		var out []citation.Citation
		for _, m := range citation.Collect(pv.Draft) {
			out = append(out, m.Citation)
		}
		return out
	}
	settle := func() {
		for range 3 {
			tt.Frame()
		}
	}

	// The header button attaches the whole file.
	a.explorer().OpenFilePreviewFromBlock(chatID, root, kit.FilePreviewTarget{Path: mainGo})
	settle()
	click(t, tt, a.msg().FilePreviewAddFileToChat())
	settle()
	if got := attached(); len(got) != 1 || got[0].Path != mainGo || got[0].Text != "" || got[0].StartLine != 0 {
		t.Fatalf("header button attached %+v, draft %q", got, pv.Draft)
	}

	// A selection in the code offers Add to Chat and keeps its line.
	saveCitationSnapshot(t, tt, "file-preview")
	var code ui.Rect
	for _, info := range tt.AccessAll() {
		if info.Name == "Code editor" {
			code = info.Bounds
		}
	}
	if code.W == 0 {
		t.Fatalf("code editor not found: %v", tt.Texts())
	}
	preview := rightPanelTab(a, workspace.RPKindFile)
	if preview == nil {
		t.Fatal("missing preview tab")
	}
	// Drag leftwards from past the end of line 1 into the line numbers.
	lineY := code.Y + 10
	tt.Press(code.X+code.W-12, lineY)
	tt.Move(code.X+2, lineY)
	tt.Release(code.X+2, lineY)
	settle()
	saveCitationSnapshot(t, tt, "file-selection")
	click(t, tt, a.msg().AgentAddToChat())
	settle()
	got := attached()
	if len(got) != 2 || got[1].Path != mainGo || got[1].StartLine != 1 || got[1].EndLine != 1 ||
		got[1].Text != "package main" {
		t.Fatalf("selection attached %+v, draft %q", got, pv.Draft)
	}

	// The file tree's context menu attaches a folder.
	a.explorer().OpenExplorerInWorkspace(chatID, "")
	settle()
	row, ok := tt.Find("src")
	if !ok {
		t.Fatalf("file tree row not found: %v", tt.Texts())
	}
	tt.RightClickAt(row.X+row.W/2, row.Y+row.H/2)
	settle()
	if err := tt.ChooseMenuItem(a.msg().AgentAddToChat()); err != nil {
		t.Fatalf("tree menu: %v %v", err, tt.Menu())
	}
	settle()
	if got := attached(); len(got) != 3 || got[2].Path != srcDir+"/" {
		t.Fatalf("tree menu attached %+v, draft %q", got, pv.Draft)
	}

	for _, label := range []string{"main.go", "main.go:1", "src/"} {
		if _, ok := tt.AccessByRole(ui.RoleLink, label); !ok {
			t.Fatalf("composer chip %q did not render", label)
		}
	}
	saveCitationSnapshot(t, tt, "file-composer")

	draft := pv.Draft + "what does this do?"
	a.chatCtrl().AgentSubmitOrSteer(chatID, draft)
	settle()
	if len(turns) != 1 {
		t.Fatalf("sent %d turns", len(turns))
	}
	var wire string
	for _, in := range turns[0].Input {
		wire += in.Text
	}
	for _, want := range []string{
		"[attached-file-1]", "[attached-file-2]", "[attached-file-3]",
		`"path": "` + mainGo + `"`, `"startLine": 1`, `"path": "` + srcDir + `/"`,
	} {
		if !strings.Contains(wire, want) {
			t.Fatalf("model input lacks %q:\n%s", want, wire)
		}
	}
	if strings.TrimSpace(citation.RestoreInPrompt(wire)) != strings.TrimSpace(draft) {
		t.Fatalf("sent text does not restore to the draft:\n%q\n%q", citation.RestoreInPrompt(wire), draft)
	}
	// Finish the first turn so the picture submit starts a new turn instead of
	// steering the running one.
	h.tr.emitNotify(context.Background(), "turn/completed", map[string]any{
		"threadId": "thr-file-context",
		"turn":     map[string]any{"id": "turn-1", "status": "completed", "items": []any{}},
	})
	h.pump(a, tt)
	if pv.Draft != "" {
		t.Fatalf("composer kept %q", pv.Draft)
	}
	for _, label := range []string{"main.go:1", "src/"} {
		if _, ok := tt.AccessByRole(ui.RoleLink, label); !ok {
			t.Fatalf("sent message chip %q did not render", label)
		}
	}
	saveCitationSnapshot(t, tt, "file-sent")

	// A rendered document has no line numbers, so the excerpt names itself.
	readme := filepath.Join(root, "README.md")
	if err := os.WriteFile(readme, []byte("# Guide\n\nAlpha beta gamma delta epsilon zeta eta theta.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(chatID, root, kit.FilePreviewTarget{Path: readme})
	settle()
	var para ui.Rect
	for _, info := range tt.AccessAll() {
		if strings.HasPrefix(info.Name, "Alpha beta gamma") {
			para = info.Bounds
		}
	}
	if para.W == 0 {
		t.Fatalf("rendered paragraph not found: %v", tt.Texts())
	}
	tt.Press(para.X+1, para.Y+8)
	tt.Move(para.X+para.W*0.4, para.Y+8)
	tt.Release(para.X+para.W*0.4, para.Y+8)
	settle()
	saveCitationSnapshot(t, tt, "file-markdown")
	click(t, tt, a.msg().AgentAddToChat())
	settle()
	if got := attached(); len(got) != 1 || got[0].Path != readme || got[0].StartLine != 0 ||
		!strings.HasPrefix(got[0].Text, "Alpha beta") || strings.Contains(got[0].Text, "theta") {
		t.Fatalf("document selection attached %+v, draft %q", got, pv.Draft)
	}

	// A picture goes along as a real attachment, so the model can see it.
	picture := filepath.Join(root, "shot.png")
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(picture, encoded.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(chatID, root, kit.FilePreviewTarget{Path: picture})
	settle()
	click(t, tt, a.msg().FilePreviewAddFileToChat())
	settle()
	if len(pv.Attachments) != 0 || len(pv.Media) != 0 {
		t.Fatalf("picture kept legacy top attachments=%v media=%+v", pv.Attachments, pv.Media)
	}
	got = attached()
	if len(got) != 2 || got[1].Path != picture || got[1].MediaKind != agentproto.MediaKindLocalImage {
		t.Fatalf("picture inline citations = %+v, draft %q", got, pv.Draft)
	}
	saveCitationSnapshot(t, tt, "file-picture")

	a.chatCtrl().AgentSubmitOrSteer(chatID, pv.Draft)
	settle()
	if len(turns) != 2 {
		t.Fatalf("sent %d turns, want 2", len(turns))
	}
	if !slices.ContainsFunc(turns[1].Input, func(in mockTurnInput) bool {
		return in.Type == "localImage" && in.Path == picture
	}) {
		t.Fatalf("sent turn missing structured localImage input for %q: %+v", picture, turns[1].Input)
	}
}

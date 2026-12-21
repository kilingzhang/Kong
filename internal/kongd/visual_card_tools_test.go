//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/genui"
)

func TestRenderHTMLToolSavesFragmentAndReturnsCard(t *testing.T) {
	gw, err := ctrlmcp.NewGateway(ctrlmcp.Options{DisableHTTP: true})
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	defer func() { _ = gw.Close() }()

	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("agentsvc.New: %v", err)
	}
	defer svc.Close()

	proj, _, err := svc.AddProject("Render fixture", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Render fixture",
		Engine:    agentproto.EngineAntigravity,
		Model:     "gemini-3-pro",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	if _, _, err := gw.AttachSession(&sess); err != nil {
		t.Fatalf("AttachSession: %v", err)
	}

	registerVisualCardTools(gw, svc, "")

	// An agent that still sends the retired mode field is not refused.
	args, _ := json.Marshal(map[string]string{
		"html":  `<div class="viz-stat">42</div>`,
		"title": "Answer",
		"mode":  "wide",
	})
	res, err := gw.CallTool(context.Background(), sess.ID, ctrlmcp.ToolRenderHTML, args)
	if err != nil {
		t.Fatalf("render_html: %v", err)
	}
	var saved genui.SavedFragment
	if err := json.Unmarshal(res, &saved); err != nil {
		t.Fatalf("result %s: %v", res, err)
	}
	if saved.Title != "Answer" {
		t.Errorf("saved = %+v", saved)
	}
	if !strings.HasPrefix(saved.Path, filepath.Join(svc.StateDir(), "cards")+string(os.PathSeparator)) {
		t.Errorf("path = %q, want under the state dir's cards", saved.Path)
	}
	raw, err := os.ReadFile(saved.Path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `<div class="viz-stat">42</div>` {
		t.Errorf("saved content = %q", raw)
	}

	bad, _ := json.Marshal(map[string]string{"html": "<html><body>x</body></html>"})
	if _, err := gw.CallTool(context.Background(), sess.ID, ctrlmcp.ToolRenderHTML, bad); err == nil {
		t.Fatal("a whole document was accepted")
	}

	uiRes, err := gw.CallTool(context.Background(), sess.ID, ctrlmcp.ToolRenderUI,
		json.RawMessage(`{"title":"Q4","mode":"wide","blocks":[{"type":"metrics","items":[{"label":"Users","value":"42"}]}]}`))
	if err != nil {
		t.Fatalf("render_ui: %v", err)
	}
	var savedUI genui.SavedFragment
	if err := json.Unmarshal(uiRes, &savedUI); err != nil {
		t.Fatalf("decode render_ui: %v", err)
	}
	if savedUI.Kind != genui.FragmentKindUI || savedUI.Title != "Q4" || !strings.HasSuffix(savedUI.Path, ".json") {
		t.Fatalf("unexpected render_ui saved: %+v", savedUI)
	}

	pvRes, err := gw.CallTool(context.Background(), sess.ID, ctrlmcp.ToolPreviewHTML,
		json.RawMessage(`{"html":"<p>42</p>","width":640,"appearance":"dark"}`))
	if err != nil {
		t.Fatalf("preview_html: %v", err)
	}
	var pv genui.PreviewResult
	if err := json.Unmarshal(pvRes, &pv); err != nil {
		t.Fatalf("decode preview_html: %v", err)
	}
	if pv.Width != 640 {
		t.Fatalf("preview width = %d, want 640", pv.Width)
	}
}

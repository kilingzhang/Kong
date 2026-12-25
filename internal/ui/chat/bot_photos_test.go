package chat

import (
	"testing"

	"kong/locales"
)

func TestBotPhotoPath(t *testing.T) {
	step := func(name, query, output, status string) *AgentRenderItem {
		return &AgentRenderItem{Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: name, Query: query, Output: output, Status: status, Completed: status != "running"}
	}
	took := `{"file":"photos/selfie-1.jpg","path":"/state/bots/b1/photos/selfie-1.jpg","shown":true}`
	if got := botPhotoPath(step("bot_photo", `{"action":"take"}`, took, "completed")); got != "/state/bots/b1/photos/selfie-1.jpg" {
		t.Fatalf("the photo is at %q", got)
	}
	for name, it := range map[string]*AgentRenderItem{
		"while it takes it": step("bot_photo", `{"action":"take"}`, "", "running"),
		"when it failed":    step("bot_photo", `{"action":"take"}`, "offline", "failed"),
		"the album":         step("bot_photo", `{"action":"list"}`, `{"album":[],"last_photos":[]}`, "completed"),
		"another tool":      step("bot_life", `{}`, took, "completed"),
	} {
		if got := botPhotoPath(it); got != "" {
			t.Errorf("%s there is a photo at %q", name, got)
		}
	}
	tx := locales.In("en")
	if got, _ := ControlMCPToolStepLabel(tx, step("bot_photo", `{"action":"take"}`, "", "running"), true); got != tx.BotsPhotoTaking() {
		t.Errorf("meanwhile it says %q", got)
	}
}

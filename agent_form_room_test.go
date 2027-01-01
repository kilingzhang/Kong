package main

import (
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
)

// A long form leaves the message box whole in a low window, and a field's badge
// stands beside its name.
func TestAFormLeavesTheMessageBoxItsRoom(t *testing.T) {
	a, _, _, sess, _, sv := newMobileAdaptiveTestApp(t, true)
	a.prefs.Interface.Language = "en"
	tx := a.tx()
	sv.PendingRequests = []agentproto.PendingRequest{{
		ID: "form", SessionID: sess.ID, Kind: agentproto.PendingRequestMcpElicitation, ServerName: "linear",
		Reason: "Provide Linear MCP sync parameters to continue this turn.", ElicitationURL: "https://linear.app/settings/api",
		ElicitationFields: []agentproto.ElicitationField{
			{Name: "team", Title: "Target Team", Description: "Choose the destination team", Type: "string", Required: true,
				Options: []agentproto.ElicitationOption{{Value: "a", Label: "Core"}, {Value: "b", Label: "Desktop"}}},
			{Name: "environment", Title: "Environment", Description: "Deployment target", Type: "string", Required: true},
			{Name: "notify", Title: "Notify Watchers", Description: "Send updates after sync completes", Type: "boolean"},
			{Name: "scopes", Title: "Permission Scopes", Description: "Select what to grant", Type: "array",
				Options: []agentproto.ElicitationOption{{Value: "r", Label: "Issues Read"}, {Value: "w", Label: "Comments Write"}}},
		},
	}}
	for _, height := range []float32{675, 800} {
		tt := ui.NewTesterWith(a.inWindow(), 1024, height, ui.TesterOptions{Now: time.Now(), Preferences: ui.Preferences{ReduceMotion: true}})
		t.Cleanup(tt.Close)
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		saveMobileRenderPNG(t, os.Getenv("KONG_RENDER_DIR"), "form-room-"+strconv.Itoa(int(height)), tt)
		name, named := tt.Find("Target Team")
		badge, marked := tt.Find(tx.AgentReqRequiredBadge())
		if !named || !marked {
			t.Fatalf("no form at %v: %v", height, tt.Texts())
		}
		if badge.Y > name.Y+name.H/2 {
			t.Errorf("at %v the badge is below its name: %v and %v", height, badge, name)
		}
		if access, ok := tt.Find("Full access"); !ok || access.Y+access.H > height-8 {
			t.Errorf("at %v the line under the message box is cut: %v", height, access)
		}
	}
}

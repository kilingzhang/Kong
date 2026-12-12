//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/genui"
)

// registerVisualCardTools wires the built-in render tool: an agent hands
// over an HTML fragment, and Kong stores it so the conversation shows it as
// an interactive card without depending on a provider's own visual tool.
func registerVisualCardTools(gw *ctrlmcp.Gateway, svc *agentsvc.Service) {
	_ = gw.SetToolHandler(ctrlmcp.ToolRenderHTML, func(_ context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		var in struct {
			HTML  string `json:"html"`
			Title string `json:"title"`
			Mode  string `json:"mode"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, err
		}
		sessionID := strings.TrimSpace(caller.SessionID)
		if sessionID == "" {
			return nil, errors.New("render_html requires a session")
		}
		saved, err := genui.SaveFragment(svc.StateDir(), sessionID, in.HTML, in.Title, in.Mode)
		if err != nil {
			return nil, err
		}
		return json.Marshal(saved)
	})
}

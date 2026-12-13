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

// registerVisualCardTools wires the built-in render and preview tools: an agent
// hands over native UI blocks (render_ui) or an HTML fragment (render_html,
// optionally checked first with preview_html), and Kong validates/stores it so
// the conversation shows it as an interactive card without depending on a
// provider's own visual tool.
func registerVisualCardTools(gw *ctrlmcp.Gateway, svc *agentsvc.Service, kongExe string) {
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

	_ = gw.SetToolHandler(ctrlmcp.ToolRenderUI, func(_ context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		var header struct {
			Title string `json:"title"`
			Mode  string `json:"mode"`
		}
		_ = json.Unmarshal(args, &header)
		sessionID := strings.TrimSpace(caller.SessionID)
		if sessionID == "" {
			return nil, errors.New("render_ui requires a session")
		}
		saved, err := genui.SaveUISpec(svc.StateDir(), sessionID, string(args), header.Title, header.Mode)
		if err != nil {
			return nil, err
		}
		return json.Marshal(saved)
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolPreviewHTML, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		var in struct {
			HTML       string `json:"html"`
			Title      string `json:"title"`
			Width      int    `json:"width"`
			Appearance string `json:"appearance"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, err
		}
		if strings.TrimSpace(caller.SessionID) == "" {
			return nil, errors.New("preview_html requires a session")
		}
		res, err := genui.RunPreviewSubprocess(ctx, kongExe, genui.PreviewRequest{
			HTML:  in.HTML,
			Title: in.Title,
			Width: in.Width,
			Dark:  strings.EqualFold(strings.TrimSpace(in.Appearance), "dark"),
		})
		if err != nil {
			return nil, err
		}
		return json.Marshal(res)
	})
}

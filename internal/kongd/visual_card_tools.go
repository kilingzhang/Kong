//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/genui"
	"kong/internal/genui/answerui"
	"kong/internal/kongproto"
)

// registerVisualCardTools wires the built-in visual tools: an agent hands over
// an HTML fragment (render_html, optionally checked first with preview_html),
// and Kong validates and stores it so the conversation shows it as an
// interactive card without depending on a provider's own visual tool; and
// preview_ui draws a kong-ui block before the agent writes it in the answer.
func registerVisualCardTools(gw *ctrlmcp.Gateway, svc *agentsvc.Service, kongExe string) {
	_ = gw.SetToolHandler(ctrlmcp.ToolRenderHTML, func(_ context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		var in struct {
			HTML  string `json:"html"`
			Title string `json:"title"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, err
		}
		sessionID := strings.TrimSpace(caller.SessionID)
		if sessionID == "" {
			return nil, errors.New("render_html requires a session")
		}
		saved, err := genui.SaveFragment(svc.StateDir(), sessionID, in.HTML, in.Title)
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

	_ = gw.SetToolHandler(ctrlmcp.ToolPreviewUI, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		var in struct {
			Source     string `json:"source"`
			Width      int    `json:"width"`
			Appearance string `json:"appearance"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, err
		}
		if strings.TrimSpace(caller.SessionID) == "" {
			return nil, errors.New("preview_ui requires a session")
		}
		res, err := answerui.RunPreviewSubprocess(ctx, os.Getenv(kongproto.EnvAppExecutable), answerui.PreviewRequest{
			Source: in.Source,
			Width:  in.Width,
			Dark:   strings.EqualFold(strings.TrimSpace(in.Appearance), "dark"),
		})
		if err != nil {
			return nil, err
		}
		return json.Marshal(res)
	})
}

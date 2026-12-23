//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/workspace"
)

// TestBotChatLinksItsFiles has a Bot name a file in the folder bots work in,
// whose path has a space, and opens it from the bubble.
func TestBotChatLinksItsFiles(t *testing.T) {
	const path = "/Users/dev/Library/Application Support/Kong/bots/workspace/letter/dossier.md"
	for name, open := range map[string]func(t *testing.T) *botsScene{
		"mac":   func(t *testing.T) *botsScene { return newBotsScene(t, 1280, 900, nil) },
		"phone": func(t *testing.T) *botsScene { return newPhoneBotsScene(t, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			s.gw.Handle("fs.stat", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
				var in kongrpc.FSStatInput
				_ = json.Unmarshal(raw, &in)
				if in.Path != path {
					return kongrpc.FSStatOutput{Path: in.Path, Kind: "missing"}, nil
				}
				return kongrpc.FSStatOutput{Path: path, Exists: true, Kind: "text", Size: 10}, nil
			})
			s.gw.Handle("fs.read", func(context.Context, string, json.RawMessage) (any, error) {
				return kongrpc.FSReadOutput{Path: path, Content: "# The year\n", Size: 11, EOF: true}, nil
			})
			openDesktopBotChat(s.a, s.gw, s.tt, "", agentproto.HydrateTurn{TurnID: "t1", Status: "completed", Items: []agentproto.TurnItem{
				userWrites("t1-user", "Write me the letter.", s.at(9, 0)),
				botSays("t1-last", "The sources are in `"+path+"`.", s.at(9, 1)),
			}})
			s.shot(t, "17-link-"+name)
			if err := s.tt.Click(path); err != nil {
				t.Fatalf("the path is no link: %v", err)
			}
			s.shot(t, "17-link-open-"+name)
			wl := s.a.wsCtrl().EnsureLayout()
			found := false
			for id, blk := range wl.Blocks {
				if blk.Kind != blockKindRightPanel {
					continue
				}
				for _, tab := range s.a.wsCtrl().EnsureRightPanelPane(id).Surfaces {
					found = found || tab.Kind == workspace.RPKindFile && tab.FilePath == path
				}
			}
			if !found {
				t.Error("the file did not open")
			}
			if !s.tt.HasText("The year") {
				t.Errorf("the file does not show: %q", s.tt.Texts())
			}
		})
	}
}

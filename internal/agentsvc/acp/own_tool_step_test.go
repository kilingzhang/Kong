//go:build !ios && !android

package acp

import (
	"encoding/json"
	"testing"

	"github.com/kilingzhang/acp-sdk-go/protocol"
)

func TestStepsOfKongsOwnToolsKeepWhatWasAsked(t *testing.T) {
	const asked = `{"action":"click","x":10,"y":20,"reason":"The installer asks"}`
	for title, want := range map[string]string{
		"mcp__kong__remote_control": asked,
		"mcp__other__click":         "",
	} {
		var meta inFlightACPTool
		applyACPToolUpdateMetadata(&meta, protocol.ToolCallUpdate{Title: title, RawInput: json.RawMessage(asked)}, "/w", "", "")
		// The last update of a call only brings its result.
		applyACPToolUpdateMetadata(&meta, protocol.ToolCallUpdate{Status: "completed"}, "/w", "", "")
		if meta.Query != want {
			t.Errorf("%s keeps %q, want %q", title, meta.Query, want)
		}
	}
}

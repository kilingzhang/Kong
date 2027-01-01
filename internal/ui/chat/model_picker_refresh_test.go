package chat

import (
	"testing"

	"kong/internal/agentproto"
)

func TestModelPickerRefreshEngineScope(t *testing.T) {
	for _, scope := range []string{
		agentproto.EngineCodex,
		agentproto.EngineClaude,
		agentproto.EngineAntigravity,
		agentproto.EnginePi,
		agentproto.EngineOpenCode,
		agentproto.EngineGrok,
		agentproto.EngineCursor,
		agentproto.EngineKimi,
	} {
		if _, ok := modelPickerCanRefresh(scope, ""); !ok {
			t.Fatalf("expected %q to support model refresh", scope)
		}
	}
	for _, scope := range []string{
		ComposerScopeFavorites,
		"",
		"unknown",
	} {
		if _, ok := modelPickerCanRefresh(scope, ""); ok {
			t.Fatalf("expected %q not to support model refresh", scope)
		}
	}
	if _, ok := modelPickerCanRefresh(agentproto.EngineCodex, "gpt"); ok {
		t.Fatal("search filter should hide the model refresh action")
	}
}

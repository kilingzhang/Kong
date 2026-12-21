//go:build !ios && !android

package ctrlmcp

import (
	"encoding/json"
	"testing"

	"kong/internal/agentproto"
)

func TestRenderHTMLDecl(t *testing.T) {
	decl, ok := builtInDeclByName(ToolRenderHTML)
	if !ok {
		t.Fatalf("%s is not a built-in tool", ToolRenderHTML)
	}
	if decl.Domain != "ui" || decl.Action != "render" {
		t.Errorf("domain/action = %q/%q", decl.Domain, decl.Action)
	}
	if decl.Risk != agentproto.CapabilityRiskRead {
		t.Errorf("risk = %q, want read", decl.Risk)
	}
	if decl.CLIExposed {
		t.Error("render_html should not be exposed as a CLI command")
	}
	if decl.TargetCheck != TargetCallerSelf {
		t.Errorf("target check = %v, want TargetCallerSelf", decl.TargetCheck)
	}

	var schema struct {
		Required   []string                   `json:"required"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(decl.InputSchema, &schema); err != nil {
		t.Fatalf("schema: %v", err)
	}
	if len(schema.Required) != 1 || schema.Required[0] != "html" {
		t.Errorf("required = %v, want [html]", schema.Required)
	}
	for _, key := range []string{"html", "title"} {
		if _, ok := schema.Properties[key]; !ok {
			t.Errorf("schema misses %q", key)
		}
	}
	if _, ok := schema.Properties["mode"]; ok {
		t.Error("cards open full screen at any width, so the schema has no mode")
	}

	root := &agentproto.Session{ID: "sess-root"}
	if !decl.ExposeToModel(root) {
		t.Error("root sessions should see render_html")
	}
	sidechat := &agentproto.Session{ID: "sess-side", Lineage: agentproto.SessionLineage{ParentSessionID: "sess-root", Kind: agentproto.LineageKindSideChatFleeting}}
	if decl.ExposeToModel(sidechat) {
		t.Error("sidechats keep their narrower tool set")
	}
	parented := &agentproto.Session{ID: "sess-parented", Lineage: agentproto.SessionLineage{ParentSessionID: "sess-root", Kind: agentproto.LineageKindRoot}}
	if decl.ExposeToModel(parented) {
		t.Error("non-root children should not see render_html")
	}
	hidden := &agentproto.Session{
		ID:               "sess-hidden",
		Lineage:          agentproto.SessionLineage{ParentSessionID: "sess-root", Kind: agentproto.LineageKindSubagent},
		ProviderSubagent: &agentproto.ProviderSubagentMeta{Origin: agentproto.SubagentOriginAppOwned},
	}
	if decl.ExposeToModel(hidden) {
		t.Error("hidden children should not see render_html")
	}
}

//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"kong/internal/agentproto"

	"pgregory.net/rapid"
)

// TestProp_SteerDirectiveOnlyDuringOrchestratorExecute covers 32227f65. A user
// message steered into a running turn carries the hand-back directive exactly
// when the session's orchestrator is enabled and executing (and the session is
// not a pass-through swarm coordinator). The directive only ever goes in front
// of the user's words, and stripping Kong context from the wire text gives the
// user's message back, so chat history shows what the user typed.
func TestProp_SteerDirectiveOnlyDuringOrchestratorExecute(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		prompt := rapid.StringMatching(`[A-Za-z0-9][A-Za-z0-9 ,.!?\n]{0,40}`).Draw(t, "prompt")
		var sess agentproto.Session
		executing := false
		if rapid.Bool().Draw(t, "hasOrchestrator") {
			enabled := rapid.Bool().Draw(t, "enabled")
			phase := rapid.SampledFrom([]string{"", "plan", "execute", " Execute ", "EXECUTE", "review", "executed"}).Draw(t, "phase")
			sess.Schedulers.Orchestrator = &agentproto.OrchestratorState{Enabled: enabled, Phase: phase}
			executing = enabled && strings.ToLower(strings.TrimSpace(phase)) == "execute"
		}
		passthrough := false
		if rapid.Bool().Draw(t, "hasSwarm") {
			passthrough = rapid.Bool().Draw(t, "coordinatorPassthrough")
			sess.Schedulers.Swarm = &agentproto.SwarmBinding{CoordinatorPassthrough: passthrough}
		}

		wire := orchestratorExecuteSteerDirective(sess, prompt)
		if !executing || passthrough {
			if wire != prompt {
				t.Fatalf("steer text changed outside orchestrator execution: %q", wire)
			}
			return
		}
		if !strings.HasPrefix(wire, schedulerContextOpenTag) || !strings.HasSuffix(wire, schedulerContextCloseTag+"\n\n"+prompt) {
			t.Fatalf("directive is not a context block in front of the user's message: %q", wire)
		}
		if !strings.Contains(wire, "plan_enter") {
			t.Fatalf("directive does not ask for the hand-back tool: %q", wire)
		}
		if strings.Count(wire, schedulerContextOpenTag) != 1 || strings.Count(wire, schedulerContextCloseTag) != 1 {
			t.Fatalf("directive block is not well formed: %q", wire)
		}
		if shown := agentproto.StripConversationContext(wire, sess); strings.TrimSpace(shown) != strings.TrimSpace(prompt) {
			t.Fatalf("history would show %q for the user message %q", shown, prompt)
		}
	})
}

// TestProp_VisibleToolsSignatureIgnoresOrder covers 2893ca60: the signature that
// decides whether a thread must be re-attached depends only on the set of tool
// names, never on the order the gateway lists them in.
func TestProp_VisibleToolsSignatureIgnoresOrder(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		names := rapid.SliceOfNDistinct(rapid.StringMatching(`[a-z_]{1,8}`), 0, 6, rapid.ID[string]).Draw(t, "names")
		tools := make([]agentproto.ToolDescriptor, 0, len(names)+2)
		for _, n := range names {
			tools = append(tools, agentproto.ToolDescriptor{Name: n})
		}
		sig := VisibleToolsSignature(tools)
		shuffled := rapid.Permutation(tools).Draw(t, "shuffled")
		padded := append([]agentproto.ToolDescriptor{{Name: "  "}}, shuffled...)
		for i := range padded {
			if rapid.Bool().Draw(t, "padName") {
				padded[i].Name = " " + padded[i].Name + "\t"
			}
		}
		if got := VisibleToolsSignature(padded); got != sig {
			t.Fatalf("signature changed with order or padding: %q vs %q", got, sig)
		}
		if (sig == "") != (len(names) == 0) {
			t.Fatalf("signature %q for %d tools", sig, len(names))
		}
		if len(names) > 0 {
			extra := append(append([]agentproto.ToolDescriptor(nil), tools...), agentproto.ToolDescriptor{Name: "zz_new_tool_9"})
			if VisibleToolsSignature(extra) == sig {
				t.Fatalf("adding a tool did not change the signature %q", sig)
			}
			if VisibleToolsSignature(tools[1:]) == sig {
				t.Fatalf("removing a tool did not change the signature %q", sig)
			}
		}
	})
}

// TestProp_CodexThreadConfigCarriesGatewayToken covers 2893ca60: the per-thread
// Codex config names the control gateway with its bearer token exactly when
// both an endpoint and a token exist, and never emits a half-configured server.
func TestProp_CodexThreadConfigCarriesGatewayToken(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		pad := rapid.SampledFrom([]string{"", " ", "\n"})
		effort := rapid.SampledFrom([]string{"", "low", "high"}).Draw(t, "effort")
		endpoint := rapid.SampledFrom([]string{"", "http://127.0.0.1:7/mcp"}).Draw(t, "endpoint")
		token := rapid.StringMatching(`[A-Za-z0-9]{0,12}`).Draw(t, "token")
		raw := buildCodexThreadConfig(pad.Draw(t, "p1")+effort+pad.Draw(t, "p2"), pad.Draw(t, "p3")+endpoint, token+pad.Draw(t, "p4"))

		wantMCP := endpoint != "" && token != ""
		if effort == "" && !wantMCP {
			if raw != nil {
				t.Fatalf("empty settings produced config %s", raw)
			}
			return
		}
		var cfg struct {
			Effort  string `json:"model_reasoning_effort"`
			Servers map[string]struct {
				URL            string            `json:"url"`
				ToolTimeoutSec int               `json:"tool_timeout_sec"`
				EnabledTools   []string          `json:"enabled_tools"`
				DisabledTools  []string          `json:"disabled_tools"`
				OmitToolsFrom  []string          `json:"omit_tools_from"`
				Headers        map[string]string `json:"http_headers"`
			} `json:"mcp_servers"`
		}
		if err := json.Unmarshal(raw, &cfg); err != nil {
			t.Fatalf("config is not JSON: %v (%s)", err, raw)
		}
		if cfg.Effort != effort {
			t.Fatalf("effort = %q, want %q", cfg.Effort, effort)
		}
		if !wantMCP {
			if len(cfg.Servers) != 0 {
				t.Fatalf("gateway configured without both endpoint and token: %s", raw)
			}
			return
		}
		srv, ok := cfg.Servers["kong-ctrlmcp"]
		direct, okDirect := cfg.Servers["kong-ctrlmcp-direct"]
		if !ok || !okDirect || len(cfg.Servers) != 2 ||
			srv.URL != endpoint || srv.ToolTimeoutSec != 3900 || srv.Headers["Authorization"] != "Bearer "+token ||
			srv.Headers["X-Kong-Exclude-Direct-Tools"] != "1" || len(srv.DisabledTools) == 0 ||
			direct.URL != endpoint || direct.ToolTimeoutSec != 3900 || direct.Headers["Authorization"] != "Bearer "+token ||
			direct.Headers["X-Kong-Direct-Tools"] != "1" || len(direct.EnabledTools) == 0 {
			t.Fatalf("gateway entries = %+v, want dual ctrl-mcp servers for %s with bearer %s", cfg.Servers, endpoint, token)
		}
	})
}

// TestProp_SharedMCPAttachmentMatchesExactly covers 2893ca60: a loaded Codex
// thread may be reused without a resume only if the gateway attachment recorded
// for that exact session and thread has the same endpoint, token and tool set.
func TestProp_SharedMCPAttachmentMatchesExactly(t *testing.T) {
	svc := newPropService(t, Options{})
	seq := 0
	rapid.Check(t, func(t *rapid.T) {
		seq++
		sid := fmt.Sprintf("mcp-session-%d", seq)
		val := func(label string) string { return rapid.SampledFrom([]string{"a", "b"}).Draw(t, label) }
		thread, endpoint, token, sig := "thr-"+val("thread"), "http://"+val("endpoint"), "tok-"+val("token"), val("sig")

		if svc.isSharedMCPAttached(sid, thread, endpoint, token, sig) {
			t.Fatalf("attachment reported before anything was recorded")
		}
		if !svc.isSharedMCPAttached(sid, thread, "", "", "") {
			t.Fatalf("a thread with no gateway wanted and none attached must be reusable")
		}
		svc.recordSharedMCPAttachment(sid, thread, endpoint, token, sig)

		askThread, askEndpoint, askToken, askSig := "thr-"+val("askThread"), "http://"+val("askEndpoint"), "tok-"+val("askToken"), val("askSig")
		want := askThread == thread && askEndpoint == endpoint && askToken == token && askSig == sig
		if got := svc.isSharedMCPAttached(sid, askThread, askEndpoint, askToken, askSig); got != want {
			t.Fatalf("attached(%s,%s,%s,%s) = %v after recording (%s,%s,%s,%s)", askThread, askEndpoint, askToken, askSig, got, thread, endpoint, token, sig)
		}
		if svc.isSharedMCPAttached(sid, thread, "", "", "") {
			t.Fatalf("a thread that still carries a gateway was reported clean")
		}
		if svc.isSharedMCPAttached(sid+"-other", thread, endpoint, token, sig) {
			t.Fatalf("attachment leaked to another session")
		}
		svc.clearSharedMCPAttachment(sid)
		if svc.isSharedMCPAttached(sid, thread, endpoint, token, sig) {
			t.Fatalf("attachment survived a clear")
		}
	})
}

package chat

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/locales"
)

const testSessionReferenceWire = `<session_reference>{"session_id":"s-1","thread_id":"t-1","agent_type":"codex","server_id":"local","title":"排查设备卡死"}</session_reference>`

func TestGoalPresentationHidesSessionReferenceWireText(t *testing.T) {
	ctrl := &Controller{}
	pres := ctrl.agentGoalPresentationAt(locales.In("en"), &agentproto.GoalState{
		Status:    "active",
		Objective: testSessionReferenceWire + " 再检查日志",
	}, false, time.Unix(0, 0))
	if strings.Contains(pres.objective, "session_") {
		t.Fatalf("goal objective leaked wire text: %q", pres.objective)
	}
	if want := "排查设备卡死 再检查日志"; pres.objective != want {
		t.Fatalf("goal objective = %q, want %q", pres.objective, want)
	}
}

func TestAgentDisplayTurnPreviewLabelHidesSessionReferenceWireText(t *testing.T) {
	turn := []agentchat.TurnSegment{{
		UserItem: &agentchat.RenderItem{Kind: "user", Text: testSessionReferenceWire + "\n第二行"},
	}}
	got := AgentDisplayTurnPreviewLabel(turn)
	if strings.Contains(got, "session_") {
		t.Fatalf("turn preview label leaked wire text: %q", got)
	}
	if want := "排查设备卡死"; got != want {
		t.Fatalf("turn preview label = %q, want %q", got, want)
	}
}

func TestCleanAgentLabelHidesSessionReferenceWireText(t *testing.T) {
	got := cleanAgentLabel(testSessionReferenceWire + " 的日志")
	if strings.Contains(got, "session_") {
		t.Fatalf("label leaked wire text: %q", got)
	}
	if want := "排查设备卡死 的日志"; got != want {
		t.Fatalf("label = %q, want %q", got, want)
	}
}

// A reference created before titles were cleaned stores the referenced
// session's title verbatim, so the outer wire text carries a reference inside
// its own title.
func legacyNestedSessionReference(t *testing.T) string {
	t.Helper()
	return serializeSessionReferenceTitle(t, testSessionReferenceWire+" 的日志")
}

func TestAgentSessionTitleTextResolvesNestedReference(t *testing.T) {
	got := AgentSessionTitleText("对比 " + legacyNestedSessionReference(t) + " 后续")
	if want := "对比 排查设备卡死 的日志 后续"; got != want {
		t.Fatalf("AgentSessionTitleText() = %q, want %q", got, want)
	}
}

func TestAgentDisplayTitleResolvesNestedReference(t *testing.T) {
	ref := AgentSessionReference{SessionID: "s-2", AgentType: "codex", ServerID: "local", Title: legacyNestedSessionReference(t)}
	if got, want := ref.displayTitle(locales.In("en")), "排查设备卡死 的日志"; got != want {
		t.Fatalf("displayTitle() = %q, want %q", got, want)
	}
}

func TestAgentSessionTitleTextNeverLeaksReferencesNestedPastPassBudget(t *testing.T) {
	wire := testSessionReferenceWire
	for range maxSessionTitlePasses + 2 {
		wire = serializeSessionReferenceTitle(t, wire)
	}
	got := AgentSessionTitleText("对比 " + wire + " 后续")
	if strings.Contains(got, "session_") || !strings.HasPrefix(got, "对比") {
		t.Fatalf("AgentSessionTitleText() leaked wire markers past the pass budget: %q", got)
	}
}

func serializeSessionReferenceTitle(t *testing.T, title string) string {
	t.Helper()
	data, err := json.Marshal(AgentSessionReference{
		SessionID: "s-2", AgentType: "codex", ServerID: "local", Title: title,
	})
	if err != nil {
		t.Fatal(err)
	}
	return sessionReferenceOpen + string(data) + sessionReferenceClose
}

func TestNewAgentSessionReferenceEmbedsDisplayTitle(t *testing.T) {
	sess := agentproto.Session{
		ID:            "@local/session-1",
		UserSelection: agentproto.ExecutionProfile{Driver: agentproto.DriverACP, ProviderInstanceID: "acp:antigravity"},
		Title:         testSessionReferenceWire + " 的日志",
	}
	sess.BindProviderThread(agentproto.DriverACP, "acp:antigravity", "", "provider-7", 1)
	ref := NewAgentSessionReference(sess, "Kong")
	want := "排查设备卡死 的日志"
	if ref.Title != want {
		t.Fatalf("reference title = %q, want %q", ref.Title, want)
	}
	prompt := "Compare " + ref.PromptText()
	refs := CollectAgentPromptReferences(prompt)
	if len(refs) != 1 || refs[0].Session == nil || refs[0].Session.Title != want {
		t.Fatalf("serialized reference did not round trip with a display title: %+v", refs)
	}
}

// A replayed event or an older remote daemon can still deliver a title that
// carries prompt wire text.
func TestThreadNameUpdatedEventHidesPromptReferences(t *testing.T) {
	ctrl, _ := newTestChatController(newFakeChatHost())
	ctrl.State.Index = agentproto.IndexSnapshot{
		Sessions: []agentproto.Session{{ID: "sess-title", ProjectID: "proj-1", Title: "旧标题"}},
	}
	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{
		SessionID: "sess-title",
		Type:      "thread_name_updated",
		Title:     "排查 " + testSessionReferenceWire + " 的日志",
	})
	if got := ctrl.State.Index.Sessions[0].Title; got != "排查 排查设备卡死 的日志" {
		t.Fatalf("session title = %q, want the readable upstream name", got)
	}
}

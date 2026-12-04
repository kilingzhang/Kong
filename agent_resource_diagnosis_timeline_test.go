package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/resourcediag"
	"kong/internal/ui/kit"
)

const testResourceDiagnosticID = "resource-1234567890abcdef"

const testResourceSafeVerdict = "KONG_RESOURCE_DIAGNOSIS " + testResourceDiagnosticID + " safe_to_continue"
const testResourceReviewVerdict = "KONG_RESOURCE_DIAGNOSIS " + testResourceDiagnosticID + " needs_review"

func TestSessionResourceDiagnosticHistoryUI(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	setTestTranslationEnabled(a, true)
	setTestTranslationReadingMode(a, prefs.TranslationModeChinese)
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "诊断记录", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	const legacyPrompt = "Kong paused the previous work at 2026-11-24T09:00:00Z because this session exceeded its resource limit: CPU 180.0% (limit 75.0%; 100% = one logical core). The original conversation has been reopened for diagnosis only. Do not repeat the interrupted command, make changes, or resume ordinary work. Inspect existing history and evidence to identify the resource use, what operations and side effects already happened, and a corrected next step. If evidence is incomplete or any side effect is uncertain, request human review. Explain your findings, then end with exactly one verdict line:\n" + testResourceSafeVerdict + "\n" + testResourceReviewVerdict
	const findings = "执行已停止，没有写入文件。"
	const rawAnswer = findings + "\n\n" + testResourceSafeVerdict
	a.chatCtrl().ApplyAgentHydrateResultWithOptions(agentproto.HydrateResult{Session: sess, Turns: []agentproto.HydrateTurn{
		{TurnID: "original", Status: "interrupted", Items: []agentproto.TurnItem{
			{ID: "human", Kind: "user", Text: "检查这个会话的资源用量", Status: "completed"},
			{ID: testResourceDiagnosticID + "-pending", Kind: "scheduler_event", Status: "completed",
				SchedulerEvent: &agentproto.SchedulerEventMeta{Module: "resource_protection", EventKind: "resource_pending", TargetTurnID: "original",
					ResourceUsage: &resourcediag.Exceedance{TurnID: "original", CPUExceeded: true, CPUPercent: 180, Limits: resourcediag.Limits{CPUPercent: 75}}}},
		}},
		{TurnID: "diagnosis", Status: "completed", Items: []agentproto.TurnItem{
			{ID: "request", Kind: "user", Text: legacyPrompt, Status: "completed"},
			{ID: "diagnostic-answer", Kind: "assistant", Phase: "final_answer", Text: rawAnswer, Status: "completed"},
		}},
	}}, true, true)
	tt.Frame()
	visible := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{"检查这个会话的资源用量", a.msg().ResourceLimitExceeded(), findings} {
		if !strings.Contains(visible, want) {
			t.Fatalf("missing %q from rendered session %q", want, visible)
		}
	}
	for _, internal := range []string{"Kong paused the previous work", "KONG_RESOURCE_DIAGNOSIS", "safe_to_continue"} {
		if strings.Contains(visible, internal) {
			t.Fatalf("visible internal text %q in %q", internal, visible)
		}
	}
	sv := a.chatCtrl().State.Sessions[sess.ID]
	raw := sv.LookupRenderItem("diagnosis", "diagnostic-answer")
	if raw.Text != rawAnswer {
		t.Fatalf("hydrated history was modified: %+v", raw)
	}
}

func TestSessionResourceDiagnosticItemTextForTranslationStripsOnlyLinkedVerdict(t *testing.T) {
	const sessionID = "resource-diagnostic-translation"
	const enFindings = "The operation stopped before it could write any files."
	const enBody = enFindings + "\n" + testResourceSafeVerdict
	const zhFindings = "执行已停止，没有写入文件。"
	const zhBody = zhFindings + "\n" + testResourceSafeVerdict
	a := &app{prefs: prefs.Default()}
	setTestTranslationEnabled(a, true)
	setTestTranslationDefaultEnabled(a, true)
	a.chatCtrl().State.Index.Sessions = []agentproto.Session{{ID: sessionID, ResourceProtection: &agentproto.ResourceProtection{
		ID: testResourceDiagnosticID, DiagnosticTurnID: "diagnosis",
	}}}
	sv := a.chatCtrl().State.EnsureSessionView(sessionID)
	diagnosticEN := &chat.AgentRenderItem{ID: "diag-en", TurnID: "diagnosis", Kind: "assistant", Text: enBody, Completed: true}
	ordinary := &chat.AgentRenderItem{ID: "ordinary", TurnID: "human-turn", Kind: "assistant", Text: enBody, Completed: true}
	sv.Items = []*chat.AgentRenderItem{diagnosticEN, ordinary}

	// Linked English diagnostic answer strips the machine verdict line before translation.
	if got := a.chatCtrl().ItemTextForTranslation(sessionID, sv, diagnosticEN); got != enFindings {
		t.Fatalf("itemTextForTranslation(diagnosticEN) = %q, want %q", got, enFindings)
	}
	// Ordinary reply quoting the same verdict line stays untouched.
	if got := a.chatCtrl().ItemTextForTranslation(sessionID, sv, ordinary); got != enBody {
		t.Fatalf("itemTextForTranslation(ordinary) = %q, want %q", got, enBody)
	}

	// Linked Chinese diagnostic answer strips the verdict line and naturally needs no en->zh translation.
	diagnosticZH := &chat.AgentRenderItem{ID: "diag-zh", TurnID: "diagnosis", Kind: "assistant", Text: zhBody, Completed: true}
	sv.Items = []*chat.AgentRenderItem{diagnosticZH}
	if len(a.translation().InFlightItems) != 0 || len(diagnosticZH.ExtensionOverlays) != 0 || diagnosticZH.Text != zhBody {
		t.Fatal("Chinese diagnostic reply should not trigger en->zh translation or mutate stored text")
	}
}

func TestSessionResourceDiagnosticLiveProjection(t *testing.T) {
	const sessionID = "resource-diagnosis-stream"
	const prompt = "KONG_RESOURCE_DIAGNOSTIC_REQUEST " + testResourceDiagnosticID + "\nDiagnose only.\n" + testResourceSafeVerdict + "\n" + testResourceReviewVerdict
	const findings = "无法确认是否写入，需要人工复核。"
	a := &app{prefs: prefs.Default()}
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{SessionID: sessionID, TurnID: "diagnosis", Type: "item_completed", ItemID: "request", Text: prompt,
		Item: &agentproto.TurnItem{Kind: "user", Text: prompt}})
	sv := a.chatCtrl().State.Sessions[sessionID]
	assertAnswer := func(want string) {
		t.Helper()
		for _, turn := range sv.CachedDisplayTurnsFor("diagnosis", nil) {
			for _, seg := range turn {
				if seg.AnswerItem != nil && seg.AnswerItem.ID == "answer" {
					if seg.AnswerItem.Text != want {
						t.Fatalf("projected answer = %q, want %q", seg.AnswerItem.Text, want)
					}
					return
				}
			}
		}
		t.Fatal("diagnostic answer missing from display turns")
	}
	for _, delta := range []string{findings + "\nKONG_RES", "OURCE_DIAGNOSIS " + testResourceDiagnosticID, " needs_review"} {
		a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{SessionID: sessionID, TurnID: "diagnosis", ItemID: "answer", Type: "agent_delta", Phase: "final_answer", Delta: delta})
		assertAnswer(findings)
	}
	const rawAnswer = findings + "\n" + testResourceReviewVerdict
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{SessionID: sessionID, TurnID: "diagnosis", ItemID: "answer", Type: "item_completed", Phase: "final_answer", Text: rawAnswer,
		Item: &agentproto.TurnItem{Kind: "assistant", Status: "completed"}})
	assertAnswer(findings)
	if got := sv.LookupRenderItem("diagnosis", "answer").Text; got != rawAnswer {
		t.Fatalf("streamed history was modified: %q", got)
	}
	if got := sv.LookupRenderItem("diagnosis", "request").Text; got != prompt || !chat.IsInternalSchedulerHandoffPrompt(got) {
		t.Fatalf("prompt lost from history or visible as a human message: %q", got)
	}
}

func TestSessionResourceDiagnosticPreservesUnrelatedText(t *testing.T) {
	const lookalike = "KONG_RESOURCE_DIAGNOSTIC_REQUEST " + testResourceDiagnosticID + "\nWhat is this marker?"
	if chat.IsInternalSchedulerHandoffPrompt(lookalike) {
		t.Fatal("a human question about the marker was hidden")
	}
	const findings = "请人工复核。"
	card := &chat.AgentRenderItem{ID: testResourceDiagnosticID + "-paused", Kind: "scheduler_event", TurnID: "diagnosis",
		SchedulerEvent: &agentproto.SchedulerEventMeta{Module: "resource_protection", EventKind: "resource_paused", TargetTurnID: "diagnosis",
			ResourceUsage: &resourcediag.Exceedance{TurnID: "original"}}}
	for _, tc := range []struct{ name, text, want string }{
		{"terminal line", findings + "\n" + testResourceReviewVerdict, findings},
		{"terminal whitespace", findings + "\n" + testResourceReviewVerdict + "  \r\n", findings},
		{"different incident", findings + "\nKONG_RESOURCE_DIAGNOSIS resource-1111111111111111 needs_review", ""},
		{"quoted line", findings + "\n> " + testResourceReviewVerdict, ""},
		{"trailing prose", findings + "\n" + testResourceReviewVerdict + "\nPlease review this.", ""},
		{"duplicate verdict", findings + "\n" + testResourceSafeVerdict + "\n" + testResourceReviewVerdict, findings + "\n" + testResourceSafeVerdict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			unrelated := &chat.AgentRenderItem{Kind: "assistant", TurnID: "ordinary", Text: testResourceReviewVerdict, Completed: true}
			earlier := &chat.AgentRenderItem{Kind: "assistant", TurnID: "diagnosis", Text: testResourceReviewVerdict, Completed: true}
			final := &chat.AgentRenderItem{Kind: "assistant", TurnID: "diagnosis", Text: tc.text, Completed: true}
			visible := chat.ProjectResourceDiagnosticAnswers([]*chat.AgentRenderItem{unrelated, earlier, final, card}, chat.AgentResourceDiagnosis{})
			want := tc.want
			if want == "" {
				want = tc.text
			}
			if visible[0] != unrelated || visible[1] != earlier || visible[2].Text != want || final.Text != tc.text {
				t.Fatalf("unrelated history changed or final answer = %q, want %q", visible[2].Text, want)
			}
		})
	}
}

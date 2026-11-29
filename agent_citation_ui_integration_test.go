package main

import (
	"image/png"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestAgentCitationCardRevealsSource(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("kong-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Citation card", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)
	tt := newTester(t, a)
	a.bindActivePaneToSession(sess.ID)
	tt.Frame()

	citation := assistantCitation{
		Version:       assistantCitationVersion,
		EnvironmentID: localServerID,
		ThreadID:      sess.ID,
		MessageID:     "a0",
		Text:          "quoted answer from the earlier reply",
		Start:         0,
		End:           assistantCitationRuneLen("quoted answer from the earlier reply"),
	}
	sv := a.agent.ensureSessionView(sess.ID)
	sv.items = []*agentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Explain this."},
		{ID: "a0", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			Text: "quoted answer from the earlier reply"},
		{ID: "u2", TurnID: "t2", Kind: "user", Completed: true, Status: "completed", Text: "And this?"},
		{ID: "a2", TurnID: "t2", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			Text: "Here is the follow-up.\n\n" + serializeAssistantCitation(citation) + "\n\nDone."},
	}
	sv.contentSeq++
	tt.Frame()

	if !hasAccessContaining(tt, "quoted answer from the earlier reply") {
		t.Fatal("citation card quote did not render")
	}
	info, ok := tt.AccessByRole(ui.RoleLink, "Citation")
	if !ok {
		t.Fatal("citation card link did not render")
	}
	tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
	tt.Frame()
	blockID := a.ensureLayout().activeWindow().FocusedBlockID
	pv := a.agent.panes[blockID]
	if pv == nil || pv.citations.citationHighlight.MessageID != "a0" {
		t.Fatalf("citation did not reveal its source: %#v", pv)
	}
	if parts := tt.SelectedTexts(pv.mdLayout.chatColID); len(parts) != 0 {
		t.Fatalf("revealing a citation changed text selection: %#v", parts)
	}
	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "citation-reveal.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAgentHydrationRestoresCitationLinks(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("kong-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Citation hydration", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)

	citation := assistantCitation{
		Version:       assistantCitationVersion,
		EnvironmentID: localServerID,
		ThreadID:      sess.ID,
		MessageID:     "a0",
		Text:          "quoted answer",
		Start:         0,
		End:           assistantCitationRuneLen("quoted answer"),
	}
	link := serializeAssistantCitation(citation)
	original := "Compare " + link + " with this."
	expanded := expandAssistantCitationsForProvider(original)

	sv := a.agent.ensureSessionView(sess.ID)
	sv.items = []*agentRenderItem{{
		ID: "u1", Kind: "user", Text: original, Completed: true, Status: "completed", optimistic: true,
	}}
	a.applyAgentHydrateResult(agentproto.HydrateResult{
		Session: sess,
		Turns: []agentproto.HydrateTurn{{
			TurnID: "t1",
			Items: []agentproto.TurnItem{{
				ID: "u1", Kind: "user", Text: expanded,
			}},
		}},
	})

	var got string
	for _, item := range sv.items {
		if item != nil && item.ID == "u1" && item.Kind == "user" {
			got = item.Text
			break
		}
	}
	if got != original {
		t.Fatalf("hydrated user text:\n got %q\nwant %q", got, original)
	}
}

func TestAgentCitationEchoReconcilesSentMessage(t *testing.T) {
	for _, delivery := range []struct {
		name       string
		itemEvents []string
		phase      string
	}{
		{name: "live", itemEvents: []string{"item_started", "item_completed"}},
		{name: "completed item only", itemEvents: []string{"item_completed"}},
		{name: "turn snapshot only"},
		{name: "steer", itemEvents: []string{"item_completed"}, phase: "steer"},
	} {
		t.Run(delivery.name, func(t *testing.T) {
			a := newApp()
			const sessionID, turnID = "citation-session", "citation-turn"
			citation := assistantCitationTestValue()
			comment := "Does this also apply to the other setting?"
			citation.Comment = &comment
			prompt := serializeAssistantCitation(citation)
			wire := expandAssistantCitationsForProvider(prompt)

			sv := a.agent.ensureSessionView(sessionID)
			pending := a.newOptimisticAgentUserItem(prompt, prompt, nil, nil, nil, nil)
			pending.TurnID, pending.Phase = turnID, delivery.phase
			sv.items = append(sv.items, pending)
			sv.indexRenderItem(pending)
			originalKey := agentItemKey(pending)
			item := agentproto.TurnItem{ID: "confirmed-user", Kind: "user", Phase: delivery.phase, Text: wire}

			checkEcho := func(event string) {
				t.Helper()
				if len(sv.items) != 1 || sv.items[0] != pending || pending.Text != prompt ||
					pending.optimistic || pending.ID != item.ID || agentItemKey(pending) != originalKey {
					t.Fatalf("%s: expected one confirmed citation on the original row, got %d items and %+v", event, len(sv.items), pending)
				}
			}
			for _, event := range delivery.itemEvents {
				text := wire
				if event == "item_completed" {
					text = ""
				}
				a.applyAgentSessionEvent(agentproto.SessionEvent{
					Type: event, SessionID: sessionID, TurnID: turnID, ItemID: item.ID, Phase: item.Phase, Item: &item,
					Text: text,
				})
				checkEcho(event)
			}
			items := []agentproto.TurnItem{item}
			a.applyAgentSessionEvent(agentproto.SessionEvent{
				Type: "turn_completed", SessionID: sessionID, TurnID: turnID, Status: "completed", TurnItems: items,
			})
			checkEcho("turn_completed")
			if item.Text != wire || items[0].Text != wire {
				t.Fatal("reconciliation modified the original event payload")
			}
		})
	}
}

func TestAgentSentCitationCard(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("kong-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Sent citation", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)
	tt := newTester(t, a)
	a.bindActivePaneToSession(sess.ID)
	tt.Frame()

	const prefix = "Context before "
	const quote = "the marked passage"
	const suffix = ", alongside additional detail."
	comment := "Explain the reason for that choice."
	citation := assistantCitation{
		Version:       assistantCitationVersion,
		EnvironmentID: localServerID,
		ThreadID:      sess.ID,
		MessageID:     "source",
		Text:          quote,
		Comment:       &comment,
		Start:         len(prefix),
		End:           len(prefix + quote),
		Prefix:        prefix,
		Suffix:        suffix,
	}
	sv := a.agent.ensureSessionView(sess.ID)
	sv.items = []*agentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "First question"},
		{ID: "source", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: prefix + quote + suffix},
		{ID: "u2", TurnID: "t2", Kind: "user", Completed: true, Status: "completed", Text: "Follow-up " + serializeAssistantCitation(citation) + " Additional request"},
	}
	sv.contentSeq++
	tt.Frame()

	before, okBefore := findAccessContaining(tt, "Follow-up")
	card, okCard := tt.AccessByRole(ui.RoleLink, "Citation")
	commentText, okComment := findAccessContaining(tt, comment)
	after, okAfter := findAccessContaining(tt, "Additional request")
	if !okBefore || !okCard || !okComment || !okAfter || hasAccessContaining(tt, assistantCitationHrefPrefix) {
		t.Fatal("sent message must render text, a citation card, and a comment without exposing the encoded link")
	}
	if before.Bounds.Y >= card.Bounds.Y || card.Bounds.Y+card.Bounds.H > commentText.Bounds.Y || commentText.Bounds.Y >= after.Bounds.Y {
		t.Fatalf("sent citation reading order: before %v, card %v, comment %v, after %v", before.Bounds, card.Bounds, commentText.Bounds, after.Bounds)
	}
	blockID := a.ensureLayout().activeWindow().FocusedBlockID
	pv := a.agent.panes[blockID]
	tt.ClickAt(commentText.Bounds.X+3, commentText.Bounds.Y+commentText.Bounds.H/2)
	tt.Frame()
	if pv.citations.citationHighlight.MessageID != "" {
		t.Fatal("clicking the comment followed the citation")
	}
	tt.ClickAt(card.Bounds.X+card.Bounds.W/2, card.Bounds.Y+card.Bounds.H/2)
	tt.Frame()
	if pv.citations.citationHighlight.MessageID != citation.MessageID {
		t.Fatalf("sent citation did not reveal the source: %q", pv.citations.citationHighlight.MessageID)
	}
	tt.Advance(325 * time.Millisecond)
	saveCitationSnapshot(t, tt, "sent-en")
}

func TestAgentHydrateRestoresProviderCitationPrompt(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("kong-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Citation hydrate", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)
	tt := newTester(t, a)
	tt.SetSize(1100, 780)
	a.bindActivePaneToSession(sess.ID)
	tt.Frame()

	citation := assistantCitationTestValue()
	comment := "Yes, use this approach."
	citation.Comment = &comment
	prompt := serializeAssistantCitation(citation)
	wire := expandAssistantCitationsForProvider(prompt)

	const turnID = "turn-1"
	sv := a.agent.ensureSessionView(sess.ID)
	item := &agentRenderItem{ID: "user-1", TurnID: turnID, Kind: "user", Text: wire, Status: "completed", Completed: true}
	sv.items = []*agentRenderItem{item}
	sv.indexRenderItem(item)

	a.applyAgentHydrateResult(agentproto.HydrateResult{
		Session: sess,
		Turns: []agentproto.HydrateTurn{{
			TurnID: turnID, Status: "running",
			Items: []agentproto.TurnItem{{ID: "user-1", Kind: "user", Text: wire, Status: "completed"}},
		}},
	})

	got := sv.items[0].Text
	if strings.Contains(got, "<assistant_citations>") || !strings.Contains(got, assistantCitationHrefPrefix) {
		t.Fatalf("hydrate kept the provider prompt instead of restoring the citation link: %q", got)
	}
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleLink, "Citation"); !ok {
		t.Fatalf("hydrated citation prompt did not render a citation card; texts=%v", tt.Texts())
	}
}

func TestAgentQueuedDispatchRestoresProviderCitationPrompt(t *testing.T) {
	citation := assistantCitationTestValue()
	comment := "Yes, use this approach."
	citation.Comment = &comment
	prompt := serializeAssistantCitation(citation)
	wire := expandAssistantCitationsForProvider(prompt)

	a := newApp()
	const sessionID = "citation-queue"
	sv := a.agent.ensureSessionView(sessionID)
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "queued_turn_dispatched",
		SessionID: sessionID,
		ItemID:    "queued-1",
		Text:      wire,
		Item:      &agentproto.TurnItem{ID: "queued-1", Kind: "user", Text: wire, Status: "completed"},
	})

	var got string
	for _, item := range sv.items {
		if item.ID == "queued-1" {
			got = item.Text
			break
		}
	}
	if got == "" || strings.Contains(got, "<assistant_citations>") || !strings.Contains(got, assistantCitationHrefPrefix) {
		t.Fatalf("queued dispatch rendered the provider prompt instead of the citation link: %q", got)
	}
}

func assistantCitationTestValue() assistantCitation {
	return assistantCitation{
		Version:       assistantCitationVersion,
		EnvironmentID: "environment/remote",
		ThreadID:      "thread:one",
		MessageID:     "assistant?one",
		Text:          "Use `cache[key]` and \"quoted\" values.\n  日本語 🚀 (a & b) </assistant_citations>",
		Start:         42,
		End:           118,
		Prefix:        "Before the quote. ",
		Suffix:        " After the quote.",
	}
}

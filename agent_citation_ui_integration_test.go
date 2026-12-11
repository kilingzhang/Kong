package main

import (
	"image/png"
	"kong/internal/agentproto"
	citpkg "kong/internal/citation"
	"kong/internal/client/agentchat"
	chat "kong/internal/ui/chat"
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
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	citation := citpkg.Citation{
		Version:       citpkg.Version,
		EnvironmentID: localServerID,
		ThreadID:      sess.ID,
		MessageID:     "a0",
		Text:          "quoted answer from the earlier reply",
		Start:         0,
		End:           citpkg.RuneLen("quoted answer from the earlier reply"),
	}
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Explain this."},
		{ID: "a0", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			Text: "quoted answer from the earlier reply"},
		{ID: "u2", TurnID: "t2", Kind: "user", Completed: true, Status: "completed", Text: "And this?"},
		{ID: "a2", TurnID: "t2", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			Text: "Here is the follow-up.\n\n" + citpkg.Serialize(citation) + "\n\nDone."},
	}
	sv.ContentSeq++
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
	blockID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.Panes[blockID]
	if pv == nil || pv.Citations.CitationHighlight.MessageID != "a0" {
		t.Fatalf("citation did not reveal its source: %#v", pv)
	}
	if parts := tt.SelectedTexts(pv.MdLayout.ChatColID); len(parts) != 0 {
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
	a.chatCtrl().ApplyAgentIndex(snap)

	citation := citpkg.Citation{
		Version:       citpkg.Version,
		EnvironmentID: localServerID,
		ThreadID:      sess.ID,
		MessageID:     "a0",
		Text:          "quoted answer",
		Start:         0,
		End:           citpkg.RuneLen("quoted answer"),
	}
	link := citpkg.Serialize(citation)
	original := "Compare " + link + " with this."
	expanded := citpkg.ExpandForProvider(original)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Items = []*chat.AgentRenderItem{{
		ID: "u1", Kind: "user", Text: original, Completed: true, Status: "completed", Optimistic: true,
	}}
	a.chatCtrl().ApplyAgentHydrateResult(agentproto.HydrateResult{
		Session: sess,
		Turns: []agentproto.HydrateTurn{{
			TurnID: "t1",
			Items: []agentproto.TurnItem{{
				ID: "u1", Kind: "user", Text: expanded,
			}},
		}},
	})

	var got string
	for _, item := range sv.Items {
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
			prompt := citpkg.Serialize(citation)
			wire := citpkg.ExpandForProvider(prompt)

			sv := a.chatCtrl().State.EnsureSessionView(sessionID)
			pending := a.chatCtrl().NewOptimisticAgentUserItem(prompt, prompt, nil, nil, nil, nil)
			pending.TurnID, pending.Phase = turnID, delivery.phase
			sv.Items = append(sv.Items, pending)
			sv.IndexRenderItem(pending)
			originalKey := agentchat.ItemKey(pending)
			item := agentproto.TurnItem{ID: "confirmed-user", Kind: "user", Phase: delivery.phase, Text: wire}

			checkEcho := func(event string) {
				t.Helper()
				if len(sv.Items) != 1 || sv.Items[0] != pending || pending.Text != prompt ||
					pending.Optimistic || pending.ID != item.ID || agentchat.ItemKey(pending) != originalKey {
					t.Fatalf("%s: expected one confirmed citation on the original row, got %d items and %+v", event, len(sv.Items), pending)
				}
			}
			for _, event := range delivery.itemEvents {
				text := wire
				if event == "item_completed" {
					text = ""
				}
				a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
					Type: event, SessionID: sessionID, TurnID: turnID, ItemID: item.ID, Phase: item.Phase, Item: &item,
					Text: text,
				})
				checkEcho(event)
			}
			items := []agentproto.TurnItem{item}
			a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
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
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	const prefix = "Context before "
	const quote = "the marked passage"
	const suffix = ", alongside additional detail."
	comment := "Explain the reason for that choice."
	citation := citpkg.Citation{
		Version:       citpkg.Version,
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
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "First question"},
		{ID: "source", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: prefix + quote + suffix},
		{ID: "u2", TurnID: "t2", Kind: "user", Completed: true, Status: "completed", Text: "Follow-up " + citpkg.Serialize(citation) + " Additional request"},
	}
	sv.ContentSeq++
	tt.Frame()

	before, okBefore := findAccessContaining(tt, "Follow-up")
	card, okCard := tt.AccessByRole(ui.RoleLink, "Citation")
	commentText, okComment := findAccessContaining(tt, comment)
	after, okAfter := findAccessContaining(tt, "Additional request")
	if !okBefore || !okCard || !okComment || !okAfter || hasAccessContaining(tt, citpkg.HrefPrefix) {
		t.Fatal("sent message must render text, a citation card, and a comment without exposing the encoded link")
	}
	if before.Bounds.Y >= card.Bounds.Y || card.Bounds.Y+card.Bounds.H > commentText.Bounds.Y || commentText.Bounds.Y >= after.Bounds.Y {
		t.Fatalf("sent citation reading order: before %v, card %v, comment %v, after %v", before.Bounds, card.Bounds, commentText.Bounds, after.Bounds)
	}
	blockID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.Panes[blockID]
	tt.ClickAt(commentText.Bounds.X+3, commentText.Bounds.Y+commentText.Bounds.H/2)
	tt.Frame()
	if pv.Citations.CitationHighlight.MessageID != "" {
		t.Fatal("clicking the comment followed the citation")
	}
	tt.ClickAt(card.Bounds.X+card.Bounds.W/2, card.Bounds.Y+card.Bounds.H/2)
	tt.Frame()
	if pv.Citations.CitationHighlight.MessageID != citation.MessageID {
		t.Fatalf("sent citation did not reveal the source: %q", pv.Citations.CitationHighlight.MessageID)
	}
	tt.Advance(325 * time.Millisecond)
	saveCitationSnapshot(t, tt, "sent-en")
}

func TestAgentSentFileCitationShowsFullComment(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("kong-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Sent file citation", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	comment := "Keep this signature and preserve the existing error wrapping."
	citation := citpkg.Citation{
		Version: citpkg.Version,
		Path:    filepath.Join(h.repoDir, "main.go"),
		Comment: &comment,
	}
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed",
			Text: "Review " + citpkg.Serialize(citation) + " before shipping."},
	}
	sv.ContentSeq++
	tt.Frame()

	chip, okChip := tt.AccessByRole(ui.RoleLink, "main.go")
	commentText, okComment := findAccessContaining(tt, comment)
	if !okChip || !okComment {
		t.Fatalf("sent file citation must show its chip and full comment: %v", tt.Texts())
	}
	if hasAccessContaining(tt, citpkg.HrefPrefix) {
		t.Fatalf("sent file citation exposed its encoded link: %v", tt.Texts())
	}
	if chip.Bounds.Y >= commentText.Bounds.Y {
		t.Fatalf("file comment must render below its chip: chip %v, comment %v", chip.Bounds, commentText.Bounds)
	}
	prose, okProse := findAccessContaining(tt, "before shipping")
	if !okProse {
		t.Fatalf("trailing prose missing: %v", tt.Texts())
	}
	gap := prose.Bounds.X - (chip.Bounds.X + chip.Bounds.W)
	dy := prose.Bounds.Y - chip.Bounds.Y
	if dy < 0 {
		dy = -dy
	}
	if gap > 24 || dy > 20 {
		t.Fatalf("inline file comment pushed trailing prose away: chip %v, prose %v", chip.Bounds, prose.Bounds)
	}
	saveCitationSnapshot(t, tt, "sent-file-comment")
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
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	tt.SetSize(1100, 780)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	citation := assistantCitationTestValue()
	comment := "Yes, use this approach."
	citation.Comment = &comment
	prompt := citpkg.Serialize(citation)
	wire := citpkg.ExpandForProvider(prompt)

	const turnID = "turn-1"
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	item := &chat.AgentRenderItem{ID: "user-1", TurnID: turnID, Kind: "user", Text: wire, Status: "completed", Completed: true}
	sv.Items = []*chat.AgentRenderItem{item}
	sv.IndexRenderItem(item)

	a.chatCtrl().ApplyAgentHydrateResult(agentproto.HydrateResult{
		Session: sess,
		Turns: []agentproto.HydrateTurn{{
			TurnID: turnID, Status: "running",
			Items: []agentproto.TurnItem{{ID: "user-1", Kind: "user", Text: wire, Status: "completed"}},
		}},
	})

	got := sv.Items[0].Text
	if strings.Contains(got, "<assistant_citations>") || !strings.Contains(got, citpkg.HrefPrefix) {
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
	prompt := citpkg.Serialize(citation)
	wire := citpkg.ExpandForProvider(prompt)

	a := newApp()
	const sessionID = "citation-queue"
	sv := a.chatCtrl().State.EnsureSessionView(sessionID)
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "queued_turn_dispatched",
		SessionID: sessionID,
		ItemID:    "queued-1",
		Text:      wire,
		Item:      &agentproto.TurnItem{ID: "queued-1", Kind: "user", Text: wire, Status: "completed"},
	})

	var got string
	for _, item := range sv.Items {
		if item.ID == "queued-1" {
			got = item.Text
			break
		}
	}
	if got == "" || strings.Contains(got, "<assistant_citations>") || !strings.Contains(got, citpkg.HrefPrefix) {
		t.Fatalf("queued dispatch rendered the provider prompt instead of the citation link: %q", got)
	}
}

func assistantCitationTestValue() citpkg.Citation {
	return citpkg.Citation{
		Version:       citpkg.Version,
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

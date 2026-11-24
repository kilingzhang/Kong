package main

import (
	"testing"

	"kong/internal/agentsvc"
)

func TestSessionRyugiReviewTimeline(t *testing.T) {
	link := "http://localhost:27320/document/old-doc"
	old := &agentRenderItem{Kind: "assistant", ID: "answer", TurnID: "1", Text: "[Review](" + link + ") " + link + " and `http://localhost:27320/document/example`", Completed: true}
	card := &agentRenderItem{Kind: agentsvc.TurnItemKindExtensionArtifact, ID: "card", TurnID: "2", Completed: true, ArtifactCard: &agentsvc.ArtifactCardMeta{PluginID: "ryugi", Kind: "document", Slug: "old-doc", Title: "Review", Status: "review_requested"}}
	v := newAgentSessionView()
	v.items = []*agentRenderItem{old}
	v.cachedDisplayTurnsFor("")
	inline := v.ryugiReviewItem("document", "old-doc")
	if inline == nil || v.latestRyugiReview != inline || v.ryugiReviewItem("document", "example") != nil {
		t.Fatal("a legacy artifact link should yield one inline review, and code samples should remain text")
	}
	v.items = append(v.items, &agentRenderItem{Kind: "user", ID: "followup", TurnID: "2", Completed: true, Text: "continue"})
	v.contentSeq++
	v.cachedDisplayTurnsFor("")
	if v.latestRyugiReview != nil {
		t.Fatal("history opened an old review after a new user turn")
	}
	v.items = append(v.items, card)
	v.contentSeq++
	turns := v.cachedDisplayTurnsFor("")
	count := 0
	for _, turn := range turns {
		for _, seg := range turn {
			for _, item := range seg.traceItems {
				if item.ArtifactCard != nil {
					count++
					if item.TurnID != old.TurnID || item.ArtifactCard.Title != "Review" {
						t.Fatalf("updated card moved or lost its metadata: %+v", item)
					}
				}
			}
		}
	}
	if count != 1 || v.latestRyugiReview == nil {
		t.Fatalf("wanted one updated active review, got %d", count)
	}
	card.ArtifactCard.Status = "submitted"
	v.contentSeq++
	v.cachedDisplayTurnsFor("")
	if v.latestRyugiReview != nil {
		t.Fatal("submitted review reopened")
	}
}

func TestSessionRyugiReviewLegacyReceipt(t *testing.T) {
	const opaque = "SdS69lmT5fQoRBwZzVboX"
	legacy := &agentRenderItem{Kind: "assistant", TurnID: "1", ID: "msg", Completed: true,
		Text: "http://localhost:27320/document/" + opaque}
	receipt := &agentsvc.ArtifactCardMeta{PluginID: "ryugi", Kind: "document", Slug: "design", OpaqueID: opaque,
		Status: "submitted", Feedback: &agentsvc.ArtifactFeedbackReceipt{Summary: "B", SubmittedAtMs: 20}}
	notice := &agentRenderItem{Kind: agentsvc.TurnItemKindExtensionEvent, Completed: true,
		ExtensionEvent: &agentsvc.ExtensionEventMeta{Artifact: receipt}}
	v := newAgentSessionView()
	v.items = []*agentRenderItem{legacy, notice}
	items := v.projectRyugiReviews()
	inline := v.ryugiReviewItem("document", opaque)
	if len(items) != 2 || inline == nil || inline != v.ryugiReviewItem("document", "design") ||
		inline.ArtifactCard.Feedback == nil || inline.ArtifactCard.Feedback.Summary != "B" || v.latestRyugiReview != nil {
		t.Fatalf("legacy bare URL and its receipt should form one confirmed review: %+v", items)
	}
	if legacy.legacyReviewCards()[0].ArtifactCard.Feedback != nil {
		t.Fatal("a receipt mutated the original message cache")
	}
	receipt.Feedback.EventType = "ryugi-answers"
	receipt.Feedback.SubmissionID = "ask-1"
	withdrawn := receipt.Clone()
	withdrawn.Status, withdrawn.Feedback, withdrawn.UpdatedAtMs = "review_requested", nil, 25
	withdrawal := &agentRenderItem{Kind: agentsvc.TurnItemKindExtensionEvent, Completed: true,
		ExtensionEvent: &agentsvc.ExtensionEventMeta{Artifact: withdrawn, Withdrawal: receipt.Feedback}}
	v.items = append(v.items, withdrawal)
	v.projectRyugiReviews()
	if v.latestRyugiReview == nil || v.latestRyugiReview.ArtifactCard.Feedback != nil {
		t.Fatal("withdrawing the confirmed answer should reopen the original legacy review")
	}
	// A later accepted submit supersedes the old withdrawal. Its wire notice
	// must not surface internal watcher instructions in the conversation.
	second := receipt.Clone()
	second.Feedback.SubmissionID = "ask-2"
	second.Feedback.SubmittedAtMs = 28
	v.items = []*agentRenderItem{legacy, {Kind: agentsvc.TurnItemKindExtensionEvent,
		ExtensionEvent: &agentsvc.ExtensionEventMeta{Artifact: second}}, withdrawal}
	if got := v.projectRyugiReviews(); len(got) != 2 || got[1].ArtifactCard.Feedback.SubmissionID != "ask-2" {
		t.Fatal("an older withdrawal displaced a confirmed answer or added a redundant notice")
	}
	fresh := &agentRenderItem{Kind: agentsvc.TurnItemKindExtensionArtifact, ID: "new", TurnID: "2",
		ArtifactCard: &agentsvc.ArtifactCardMeta{PluginID: "ryugi", Kind: "document", Slug: "design",
			OpaqueID: opaque, Status: "review_requested", UpdatedAtMs: 30}}
	v.items = []*agentRenderItem{legacy, fresh, notice}
	v.projectRyugiReviews()
	inline = v.ryugiReviewItem("document", "design")
	if inline == nil || inline != v.latestRyugiReview || inline != v.ryugiReviewItem("document", opaque) ||
		inline.ArtifactCard.Feedback != nil || inline.TurnID != "1" {
		t.Fatal("a delayed receipt hid a more recent review or detached its original URL")
	}
}

func TestSessionRyugiReviewNewRoundOnOriginalCard(t *testing.T) {
	v := newAgentSessionView()
	review := &agentsvc.ArtifactCardMeta{PluginID: "ryugi", Kind: "artboard", Slug: "layout", Status: "review_requested", UpdatedAtMs: 12}
	v.items = []*agentRenderItem{
		{Kind: agentsvc.TurnItemKindExtensionArtifact, TurnID: "1", ArtifactCard: review},
		{Kind: "user", TurnID: "2", SentAtMs: 20, Text: "再给我一版"},
	}
	v.projectRyugiReviews()
	if v.latestRyugiReview != nil {
		t.Fatal("an older round should remain collapsed")
	}
	review.UpdatedAtMs = 30
	v.projectRyugiReviews()
	if v.latestRyugiReview == nil || v.latestRyugiReview.ArtifactCard != review {
		t.Fatal("the new round on the original timeline card should open")
	}
}

func TestSessionRyugiApprovalOfOlderReviewKeepsCurrentDraftOpen(t *testing.T) {
	v := newAgentSessionView()
	older := &agentsvc.ArtifactCardMeta{PluginID: "ryugi", Kind: "document", Slug: "first",
		CreatedAtMs: 10, UpdatedAtMs: 30, Status: "submitted",
		Feedback: &agentsvc.ArtifactFeedbackReceipt{SubmittedAtMs: 30}}
	current := &agentsvc.ArtifactCardMeta{PluginID: "ryugi", Kind: "document", Slug: "second", CreatedAtMs: 20, UpdatedAtMs: 20, Status: "review_requested"}
	v.items = []*agentRenderItem{
		{Kind: agentsvc.TurnItemKindExtensionArtifact, TurnID: "1", ArtifactCard: older},
		{Kind: agentsvc.TurnItemKindExtensionArtifact, TurnID: "1", ArtifactCard: current},
	}
	v.projectRyugiReviews()
	if v.latestRyugiReview == nil || v.latestRyugiReview.ArtifactCard != current {
		t.Fatal("another device submitting an older review must not hide the current draft")
	}
}

func TestSessionRyugiReviewAliasesFromLaterReceipt(t *testing.T) {
	v := newAgentSessionView()
	doc := &agentsvc.ArtifactCardMeta{PluginID: "ryugi", Kind: "document", Slug: "layout", Status: "ready"}
	rec := doc.Clone()
	rec.OpaqueID, rec.Status = "AbCd1234", "submitted"
	rec.Feedback = &agentsvc.ArtifactFeedbackReceipt{Summary: "Layout B", SubmittedAtMs: 3}
	v.items = []*agentRenderItem{
		{Kind: "assistant", TurnID: "1", Completed: true, Text: "http://localhost:27320/document/AbCd1234"},
		{Kind: agentsvc.TurnItemKindExtensionArtifact, TurnID: "2", ArtifactCard: doc},
		{Kind: agentsvc.TurnItemKindExtensionEvent, ExtensionEvent: &agentsvc.ExtensionEventMeta{Artifact: rec}},
	}
	items := v.projectRyugiReviews()
	if len(items) != 2 || items[1].TurnID != "1" || items[1].ArtifactCard.Feedback == nil ||
		v.ryugiReviewItem("document", "layout") != items[1] || v.ryugiReviewItem("document", "AbCd1234") != items[1] {
		t.Fatal("a receipt identifying old URLs and old structured cards must reconcile both into their earliest slot")
	}
}

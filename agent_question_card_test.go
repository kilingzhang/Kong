package main

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
)

// The typed-answer field must stay on screen below a long option list, and
// Enter on an empty field must not send an empty answer.
func TestQuestionCardTypedAnswerStaysVisible(t *testing.T) {
	h, a, tt, _, sess, _ := newM2AppHarness(t, nil)
	tx := a.tx()

	option := func(label string) any {
		return map[string]any{
			"label":       label,
			"description": "A longer explanation of this choice, so that four of them overflow the scrolling list.",
		}
	}
	type reply struct {
		resp agentsvc.MockJSONRPCResponse
		err  error
	}
	replies := make(chan reply, 1)
	go func() {
		r, e := emitM2ServerRequest(h.tr, 301, "item/tool/requestUserInput", map[string]any{
			"threadId":   "thr-m2",
			"turnId":     "turn-m2-1",
			"itemId":     "ui-item-typed",
			"isBlocking": true,
			"questions": []any{map[string]any{
				"id":       "q1",
				"header":   "Repository",
				"question": "Where should the code be pushed?",
				"isOther":  true,
				"options": []any{
					option("New private keelkit"),
					option("New private keel"),
					option("New public keelkit"),
					option("Keep it local"),
				},
			}},
		})
		replies <- reply{r, e}
	}()
	waitForPendingReqUI(t, h, a, tt, sess.ID)
	saveSnapshot(t, tt, "question-card-typed-answer")

	field, ok := tt.AccessByRole(ui.RoleTextField, tx.AgentOtherAnswer())
	if !ok {
		t.Fatalf("missing typed-answer field, texts=%v", tt.Texts())
	}
	submit, ok := tt.Find(tx.AgentSubmit())
	if !ok {
		t.Fatal("missing submit button")
	}
	if field.Bounds.H <= 0 || field.Bounds.Y+field.Bounds.H > submit.Y {
		t.Fatalf("typed-answer field must sit fully above the footer: field=%+v submit=%+v", field.Bounds, submit)
	}

	tt.ClickAt(ui.Point{X: field.Bounds.X + field.Bounds.W/2, Y: field.Bounds.Y + field.Bounds.H/2})
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	select {
	case r := <-replies:
		t.Fatalf("Enter on an empty field answered the question: %s", r.resp.Result)
	default:
	}

	tt.Type("kilingzhang/keelkit already exists")
	tt.Frame()
	saveSnapshot(t, tt, "question-card-typed-answer-filled")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()

	r := <-replies
	if r.err != nil {
		t.Fatal(r.err)
	}
	var decoded struct {
		Answers map[string]struct {
			Answers []string `json:"answers"`
		} `json:"answers"`
	}
	if err := json.Unmarshal(r.resp.Result, &decoded); err != nil {
		t.Fatal(err)
	}
	if got := decoded.Answers["q1"].Answers; !slices.Equal(got, []string{"kilingzhang/keelkit already exists"}) {
		t.Fatalf("answers = %v", got)
	}
}

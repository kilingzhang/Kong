package agentsvc

import (
	"encoding/json"
	"testing"
)

func TestApprovalQuestionsOfferTypedAnswerByDefault(t *testing.T) {
	got := parseApprovalUserQuestions(json.RawMessage(`{"questions":[
		{"question":"Where to push?","options":[{"label":"keel"}]},
		{"question":"Continue?","options":[{"label":"Confirm"}],"choicesOnly":true}
	]}`))
	if len(got) != 2 {
		t.Fatalf("questions = %+v", got)
	}
	if !got[0].IsOther {
		t.Fatal("a question that does not restrict answers must accept a typed one")
	}
	if got[1].IsOther {
		t.Fatal("a choices-only question must not accept a typed answer")
	}
}

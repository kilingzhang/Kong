//go:build !ios && !android

package codex

import (
	"encoding/json"
	"testing"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentproto"
)

func finalAnswerPhase() *protocol.MessagePhase {
	phase := protocol.MessagePhaseFinalAnswer
	return &phase
}

// A presented answer may carry a wellbeing helpline annotation. The provider sends
// only the subject, so the item keeps its text and names the note by source.
func TestPresentedAnswerSource(t *testing.T) {
	t.Parallel()

	version := uint8(1)
	show := func(annotation *protocol.AnswerAnnotation) *protocol.AgentMessageModeration {
		skip := protocol.TrustedContactsSkip
		return &protocol.AgentMessageModeration{
			Display: &protocol.AgentMessageDisplay{
				Mode:            protocol.AgentMessageDisplayModeShow,
				Version:         &version,
				TrustedContacts: &skip,
				Annotation:      annotation,
			},
		}
	}
	cases := []struct {
		name       string
		moderation *protocol.AgentMessageModeration
		wantSource string
	}{
		{name: "no moderation"},
		{name: "show without an annotation", moderation: show(nil)},
		{
			name:       "annotation about the prompt",
			moderation: show(&protocol.AnswerAnnotation{Kind: "wellbeingHelpline", Subject: protocol.HelplineSubjectPrompt}),
			wantSource: agentproto.TurnItemSourceWellbeingPrompt,
		},
		{
			name:       "annotation about the answer",
			moderation: show(&protocol.AnswerAnnotation{Kind: "wellbeingHelpline", Subject: protocol.HelplineSubjectAnswer}),
			wantSource: agentproto.TurnItemSourceWellbeingAnswer,
		},
		{
			name:       "annotation of another kind",
			moderation: show(&protocol.AnswerAnnotation{Kind: "futureNote", Subject: protocol.HelplineSubjectAnswer}),
		},
		{
			name:       "annotation with another subject",
			moderation: show(&protocol.AnswerAnnotation{Kind: "wellbeingHelpline", Subject: "futureSubject"}),
		},
		{
			name: "a hidden answer carries no presented note",
			moderation: &protocol.AgentMessageModeration{
				Display: &protocol.AgentMessageDisplay{
					Mode:        protocol.AgentMessageDisplayModeHide,
					Version:     &version,
					Replacement: &protocol.AnswerReplacement{Kind: "wellbeingPromptHelpline"},
				},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if source := presentedAnswerSource(tc.moderation); source != tc.wantSource {
				t.Fatalf("presented answer source = %q, want %q", source, tc.wantSource)
			}
		})
	}
}

func TestConvertWellbeingModeratedAnswers(t *testing.T) {
	t.Parallel()

	version := uint8(1)
	for _, tc := range []struct {
		name       string
		subject    protocol.HelplineSubject
		wantSource string
	}{
		{name: "note about the prompt", subject: protocol.HelplineSubjectPrompt, wantSource: agentproto.TurnItemSourceWellbeingPrompt},
		{name: "note about the answer", subject: protocol.HelplineSubjectAnswer, wantSource: agentproto.TurnItemSourceWellbeingAnswer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check := protocol.TrustedContactsCheck
			ti, ok := convertThreadItem(&protocol.AgentMessageThreadItem{
				ID:    "msg-note-1",
				Text:  "the answer the provider presents",
				Phase: finalAnswerPhase(),
				Moderation: &protocol.AgentMessageModeration{
					Display: &protocol.AgentMessageDisplay{
						Mode:            protocol.AgentMessageDisplayModeShow,
						Version:         &version,
						TrustedContacts: &check,
						Annotation:      &protocol.AnswerAnnotation{Kind: "wellbeingHelpline", Subject: tc.subject},
					},
				},
			})
			if !ok {
				t.Fatal("expected the presented answer to convert")
			}
			if agentproto.IsRestrictedAnswer(ti) || ti.Kind != "assistant" || ti.Text != "the answer the provider presents" {
				t.Fatalf("a presented answer must stay a normal answer with its text: %+v", ti)
			}
			if ti.Source != tc.wantSource {
				t.Fatalf("note source = %q, want %q", ti.Source, tc.wantSource)
			}
		})
	}

	ti, ok := convertThreadItem(&protocol.AgentMessageThreadItem{
		ID:         "msg-hidden-1",
		Text:       "raw answer behind the helpline note",
		Phase:      finalAnswerPhase(),
		Moderation: &protocol.AgentMessageModeration{Display: wellbeingReplacement(version)},
	})
	if !ok || !agentproto.IsRestrictedAnswer(ti) || ti.Source != agentproto.TurnItemSourceAnswerWellbeing {
		t.Fatalf("a hidden answer with a helpline replacement must be a restricted wellbeing notice: %+v", ti)
	}
	if ti.Text != "" || ti.Phase != "" {
		t.Fatalf("the hidden answer must carry no content: %+v", ti)
	}
}

// The wire instruction reaches the driver through SDK admission for both notes.
func TestWellbeingModeratedWireItemsDecodeThroughSDKAdmission(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		display      string
		wantSource   string
		restricted   bool
		presentedSrc string
	}{
		{
			name:       "hidden answer with a helpline replacement",
			display:    `"mode":"hide","version":1,"replacement":{"kind":"wellbeingPromptHelpline"}`,
			wantSource: agentproto.TurnItemSourceAnswerWellbeing,
			restricted: true,
		},
		{
			name:         "presented answer with a note about the prompt",
			display:      `"mode":"show","version":1,"trustedContacts":"check","annotation":{"kind":"wellbeingHelpline","subject":"prompt"}`,
			presentedSrc: agentproto.TurnItemSourceWellbeingPrompt,
		},
		{
			name:         "presented answer with a note about the answer",
			display:      `"mode":"show","version":1,"trustedContacts":"skip","annotation":{"kind":"wellbeingHelpline","subject":"answer"}`,
			presentedSrc: agentproto.TurnItemSourceWellbeingAnswer,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := `{"threadId":"thr","turnId":"turn-1","completedAtMs":1500,"item":{"type":"agentMessage","id":"msg-1","text":"raw","phase":"final_answer",` +
				`"moderation":{"moderated":true,"display":{` + tc.display + `}}}}`
			var notif protocol.ItemCompletedNotification
			if err := json.Unmarshal([]byte(raw), &notif); err != nil {
				t.Fatalf("decode item/completed: %v", err)
			}
			item, ok := notif.Item.Value.(*protocol.AgentMessageThreadItem)
			if !ok || item == nil || item.Moderation == nil || item.Moderation.Display == nil {
				t.Fatalf("expected a moderated agentMessage item, got %#v", notif.Item.Value)
			}
			source, restricted := restrictedAnswerSource(item.Moderation)
			if restricted != tc.restricted || source != tc.wantSource {
				t.Fatalf("restricted source = %q, %v; want %q, %v", source, restricted, tc.wantSource, tc.restricted)
			}
			if source := presentedAnswerSource(item.Moderation); source != tc.presentedSrc {
				t.Fatalf("presented source = %q, want %q", source, tc.presentedSrc)
			}
		})
	}
}

func wellbeingReplacement(version uint8) *protocol.AgentMessageDisplay {
	return &protocol.AgentMessageDisplay{
		Mode:        protocol.AgentMessageDisplayModeHide,
		Version:     &version,
		Replacement: &protocol.AnswerReplacement{Kind: "wellbeingPromptHelpline"},
	}
}

package protocol

import (
	"encoding/json"
	"testing"
)

const fallbackAnswerText = "raw answer that must not be presented"

func completedAgentMessageJSON(item string) json.RawMessage {
	return json.RawMessage(`{"threadId":"thr","turnId":"turn-1","completedAtMs":1500,"item":` + item + `}`)
}

func decodeCompletedAgentMessage(t *testing.T, item string) (*AgentMessageThreadItem, error) {
	t.Helper()
	var notif ItemCompletedNotification
	if err := json.Unmarshal(completedAgentMessageJSON(item), &notif); err != nil {
		return nil, err
	}
	decoded, ok := notif.Item.Value.(*AgentMessageThreadItem)
	if !ok {
		t.Fatalf("item = %T, want *AgentMessageThreadItem", notif.Item.Value)
	}
	return decoded, nil
}

// An app-server may send a presentation instruction this client cannot read. The
// answer then stays restricted, exactly as the app-server reports its own
// unreadable stored instruction, and the item still reaches the client so the
// turn can end. Any other decoding failure stays strict.
func TestUnreadableAgentModerationRestrictsTheAnswer(t *testing.T) {
	const itemHead = `{"type":"agentMessage","id":"msg-1","text":"` + fallbackAnswerText + `","phase":"final_answer"`
	cases := []struct {
		name       string
		item       string
		restricted bool
	}{
		{name: "unknown mode", item: itemHead + `,"moderation":{"moderated":true,"display":{"mode":"future","version":1}}}`, restricted: true},
		{name: "unsupported version", item: itemHead + `,"moderation":{"moderated":false,"display":{"mode":"show","version":2,"trustedContacts":"skip"}}}`, restricted: true},
		{name: "missing version", item: itemHead + `,"moderation":{"moderated":false,"display":{"mode":"show","trustedContacts":"skip"}}}`, restricted: true},
		{name: "unknown block reason", item: itemHead + `,"moderation":{"moderated":true,"display":{"mode":"block","version":1,"reason":{"kind":"future","futureField":"x"}}}}`, restricted: true},
		{name: "block reason without protection type", item: itemHead + `,"moderation":{"moderated":true,"display":{"mode":"block","version":1,"reason":{"kind":"protection"}}}}`, restricted: true},
		{name: "hide with unknown replacement", item: itemHead + `,"moderation":{"moderated":true,"display":{"mode":"hide","version":1,"replacement":{"kind":"futureReplacement"}}}}`, restricted: true},
		{name: "show without trusted contacts", item: itemHead + `,"moderation":{"moderated":false,"display":{"mode":"show","version":1}}}`, restricted: true},
		{name: "moderated is null", item: itemHead + `,"moderation":{"moderated":null,"display":{"mode":"show","version":1,"trustedContacts":"skip"}}}`, restricted: true},
		{name: "moderation is not an object", item: itemHead + `,"moderation":"hidden"}`, restricted: true},
		{name: "display is not an object", item: itemHead + `,"moderation":{"moderated":true,"display":"hidden"}}`, restricted: true},
		{name: "version has the wrong type", item: itemHead + `,"moderation":{"moderated":true,"display":{"mode":"hide","version":"1","replacement":{"kind":"wellbeingPromptHelpline"}}}}`, restricted: true},
		{name: "annotation has the wrong type", item: itemHead + `,"moderation":{"moderated":false,"display":{"mode":"show","version":1,"trustedContacts":"skip","annotation":"wellbeingHelpline"}}}`, restricted: true},
		{name: "moderated has the wrong type", item: itemHead + `,"moderation":{"moderated":"yes","display":{"mode":"show","version":1,"trustedContacts":"skip"}}}`, restricted: true},
		{name: "legacy display without action", item: itemHead + `,"moderation":{"moderated":true,"display":{"action":null}}}`, restricted: true},

		{name: "show", item: itemHead + `,"moderation":{"moderated":false,"display":{"mode":"show","version":1,"trustedContacts":"skip"}}}`},
		{name: "show with helpline annotation", item: itemHead + `,"moderation":{"moderated":false,"display":{"mode":"show","version":1,"trustedContacts":"check","annotation":{"kind":"wellbeingHelpline","subject":"answer"}}}}`},
		{name: "hide", item: itemHead + `,"moderation":{"moderated":true,"display":{"mode":"hide","version":1,"replacement":{"kind":"wellbeingPromptHelpline"}}}}`},
		{name: "block", item: itemHead + `,"moderation":{"moderated":true,"display":{"mode":"block","version":1,"reason":{"kind":"cyber","trustedAccess":false}}}}`},
		{name: "legacy show action", item: itemHead + `,"moderation":{"moderated":false,"display":{"action":"show"}}}`},
		{name: "legacy hide action", item: itemHead + `,"moderation":{"moderated":true,"display":{"action":"hide"}}}`},
		{name: "without moderation", item: itemHead + `}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			item, err := decodeCompletedAgentMessage(t, tc.item)
			if err != nil {
				t.Fatalf("decode item/completed: %v", err)
			}
			if item.ID != "msg-1" || item.Text != fallbackAnswerText {
				t.Fatalf("identity and text must survive: %+v", item)
			}
			if !tc.restricted {
				return
			}
			if item.Moderation == nil || !item.Moderation.Moderated || item.Moderation.Display != nil {
				t.Fatalf("unreadable moderation must restrict the answer, got %+v", item.Moderation)
			}
		})
	}
}

func TestUnreadableAgentModerationKeepsOtherFailuresStrict(t *testing.T) {
	const unreadable = `"moderation":{"moderated":true,"display":{"mode":"future","version":1}}`
	cases := []struct {
		name string
		item string
	}{
		{
			name: "text has the wrong type",
			item: `{"type":"agentMessage","id":"msg-1","text":5,` + unreadable + `}`,
		},
		{
			name: "phase has the wrong type",
			item: `{"type":"agentMessage","id":"msg-1","text":"raw","phase":5,` + unreadable + `}`,
		},
		{
			name: "unknown delivery",
			item: `{"type":"agentMessage","id":"msg-1","text":"raw","delivery":"futureDelivery",` + unreadable + `}`,
		},
		{
			name: "citation with a null thread id",
			item: `{"type":"agentMessage","id":"msg-1","text":"raw","memoryCitation":{"threadIds":[null]},` + unreadable + `}`,
		},
		{
			name: "citation that is not an object",
			item: `{"type":"agentMessage","id":"msg-1","text":"raw","memoryCitation":"citation",` + unreadable + `}`,
		},
		{
			name: "missing text",
			item: `{"type":"agentMessage","id":"msg-1",` + unreadable + `}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := decodeCompletedAgentMessage(t, tc.item); err == nil {
				t.Fatal("expected the item to be rejected")
			}
		})
	}
}

// The typed listeners are the path an app uses. Both must receive the
// notification, and neither may report a handler error.
func TestUnreadableAgentModerationReachesCompletionListeners(t *testing.T) {
	const item = `{"type":"agentMessage","id":"msg-1","text":"` + fallbackAnswerText + `","phase":"final_answer",` +
		`"moderation":{"moderated":true,"display":{"mode":"future","version":1,"futureHint":"new"}}}`
	var (
		handlerErrors []string
		completed     *AgentMessageThreadItem
		turnItem      ThreadItem
	)
	tr := &testProtocolTransport{}
	c := NewClient(tr, WithHandlerErrorCallback(func(method string, err error) {
		handlerErrors = append(handlerErrors, method+": "+err.Error())
	}))
	t.Cleanup(c.AddItemCompletedListener(func(n ItemCompletedNotification) {
		completed, _ = n.Item.Value.(*AgentMessageThreadItem)
	}))
	t.Cleanup(c.AddTurnCompletedListener(func(n TurnCompletedNotification) {
		if n.Turn.ID == "turn-1" && len(n.Turn.Items) == 1 {
			turnItem = n.Turn.Items[0].Value
		}
	}))

	tr.emit(Notification{Method: notifyItemCompleted, Params: completedAgentMessageJSON(item)})
	tr.emit(Notification{
		Method: notifyTurnCompleted,
		Params: json.RawMessage(`{"threadId":"thr","turn":{"id":"turn-1","status":"completed","items":[` + item + `]}}`),
	})

	if len(handlerErrors) != 0 {
		t.Fatalf("unreadable moderation must not report a handler error, got %v", handlerErrors)
	}
	if completed == nil || turnItem == nil {
		t.Fatalf("both completion notifications must reach their listeners, got item=%v turn=%v", completed, turnItem)
	}
	for name, decoded := range map[string]*AgentMessageThreadItem{
		"item/completed": completed,
		"turn/completed": turnItem.(*AgentMessageThreadItem),
	} {
		if decoded.Moderation == nil || !decoded.Moderation.Moderated || decoded.Moderation.Display != nil {
			t.Fatalf("%s: expected a restricted answer, got %+v", name, decoded.Moderation)
		}
	}
}

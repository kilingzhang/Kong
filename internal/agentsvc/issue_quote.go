//go:build !ios && !android

package agentsvc

import (
	"errors"
	"fmt"
	"strings"

	"kong/internal/agentproto"
)

// An agent closes a task, opens it again, or records a decision only on the
// user's word (docs/specs/tasks.md 9.1). It quotes that word, and Kong looks it
// up in what the user wrote.

// maxQuoteChats is how many chats back a quote is looked up: the user may have
// said it in the chat that started this one.
const maxQuoteChats = 4

// quote is the user's word the call shows, or nothing when the user makes the
// call themselves.
func (c issueCall) quote(what string) (*agentproto.IssueQuote, error) {
	if c.caller == nil {
		return nil, nil
	}
	said := strings.TrimSpace(c.in.Said)
	if said == "" {
		return nil, fmt.Errorf("only the person can %s. When they asked for it, give their own words in said, exactly as they wrote them", what)
	}
	if from := callFromElsewhere(c.ctx); from != nil {
		// Its computer has the chat, and has looked there.
		if from.Said == nil {
			return nil, errNotSaid
		}
		return from.Said, nil
	}
	sess := *c.caller
	for range maxQuoteChats {
		q, err := c.userSaid(sess, said)
		if q != nil || err != nil {
			return q, err
		}
		next, _, ok := c.store.FindSessionAny(sess.Lineage.SpawnedBySessionID)
		if !ok || sess.Lineage.SpawnedByDevice != "" && sess.Lineage.SpawnedByDevice != c.thisComputer() {
			break
		}
		sess = next
	}
	return nil, errNotSaid
}

var errNotSaid = errors.New("the person did not write that in this chat. Quote them exactly, or ask them")

// userSaid finds the user's message in a chat that holds these words, the
// latest first.
func (c issueCall) userSaid(sess agentproto.Session, said string) (*agentproto.IssueQuote, error) {
	turns, err := c.loadTurnsForThreadRead(c.ctx, sess)
	if err != nil {
		return nil, fmt.Errorf("the chat could not be read to look the quote up: %w", err)
	}
	briefed := briefedTurn(sess, turns)
	want := oneSpaced(said)
	for i := len(turns) - 1; i >= 0; i-- {
		for at, item := range turns[i].Items {
			if i == briefed && at == 0 {
				continue
			}
			for _, text := range userTexts(item) {
				if strings.Contains(oneSpaced(text), want) {
					return &agentproto.IssueQuote{Device: c.thisComputer(), SessionID: sess.ID, TurnID: turns[i].TurnID, Text: said}, nil
				}
			}
		}
	}
	return nil, nil
}

// briefedTurn is the turn of a chat whose first message is another chat's, or
// -1: that of the agent which started this one.
func briefedTurn(sess agentproto.Session, turns []agentproto.HydrateTurn) int {
	if sess.Lineage.SpawnedBySessionID == "" {
		return -1
	}
	for i, t := range turns {
		// A copy begins with the turns of its original.
		if t.StartedAtMs == 0 || t.StartedAtMs >= sess.CreatedAt {
			return i
		}
	}
	return -1
}

// userTexts is what the user wrote in an item: a message, in their words and
// translated for the agent, or an answer to a question.
func userTexts(item agentproto.TurnItem) []string {
	var out []string
	switch item.Kind {
	case "user":
		text := agentproto.StripPortableContextHandoffPrefix(agentproto.StripHandoffContext(item.Text))
		if _, event := agentproto.ParseSystemEventPrompts(text); event {
			return nil
		}
		out = append(out, text)
	case "answered_input":
		if item.AnsweredInput != nil {
			for _, answers := range item.AnsweredInput.Answers {
				out = append(out, answers...)
			}
		}
	default:
		return nil
	}
	for _, o := range item.ExtensionOverlays {
		if o != nil {
			out = append(out, o.OriginalText, o.Translated)
		}
	}
	return out
}

func oneSpaced(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

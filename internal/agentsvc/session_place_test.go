//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// When the answer of another computer gets lost, the chat may be at work there.
// The agent hears that, so it does not start the same work twice.
func TestALostAnswerDoesNotReadAsNotDone(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()
	proj, _, err := svc.AddProject("Demo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	caller, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, RuntimeMode: agentproto.RuntimeModeWorkspaceWrite})
	if err != nil {
		t.Fatal(err)
	}
	var answer error
	svc.SetSessionDirectory(SessionDirectory{
		Self:      "here",
		Computers: func() []SessionComputer { return []SessionComputer{{HostID: "pc", Name: "PC", Online: true}} },
		Call: func(context.Context, string, agentproto.SessionToolInput) (json.RawMessage, error) {
			return nil, answer
		},
	})
	for _, tc := range []struct {
		err  error
		open bool
	}{
		{kongproto.ErrDeadlineExceeded("PC did not answer in time"), true},
		{kongproto.NewAPIError(kongproto.ErrCodeLinkLost, 503, "the connection broke"), true},
		{kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "no such project"), false},
	} {
		answer = tc.err
		_, err := svc.HandleSessionStartMCP(t.Context(), caller.ID, json.RawMessage(`{"title":"Maker","prompt":"make it","server_id":"pc"}`))
		if err == nil || strings.Contains(err.Error(), "may have been done there") != tc.open {
			t.Errorf("after %v the agent hears %v", tc.err, err)
		}
	}
}

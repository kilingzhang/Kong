//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"kong/internal/agentproto"
)

func newTranslatedChat(t *testing.T, transform TurnPromptTransform) (*Service, *crossEngineSteerMockDriver, agentproto.Session) {
	t.Helper()
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	drv := &crossEngineSteerMockDriver{name: agentproto.EngineCodex}
	svc.RegisterDriver(drv)
	svc.SetTurnPromptTransform(transform)
	proj, _, err := svc.AddProject("Translated", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineCodex})
	if err != nil {
		t.Fatal(err)
	}
	return svc, drv, sess
}

func (d *crossEngineSteerMockDriver) sent() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.startedPrompts)
}

func TestAgentStartsWhileTheMessageIsTranslated(t *testing.T) {
	t.Parallel()
	opened := make(chan struct{})
	svc, drv, sess := newTranslatedChat(t, func(ctx context.Context, _, _, _ string, _ bool) (string, bool, error) {
		// The translation ends only once the agent is up, so a start that
		// waits for it first never gets here.
		select {
		case <-opened:
			return "fix the cache", true, nil
		case <-time.After(10 * time.Second):
			return "", false, errors.New("the agent did not start meanwhile")
		}
	})
	drv.onOpenHook = func() { close(opened) }
	got, turnID, err := svc.StartTurnWithOptions(t.Context(), sess.ID, "修复缓存", agentproto.TurnOptions{Translation: agentproto.TranslationOnStart})
	if err != nil || turnID == "" {
		t.Fatalf("turn = %q, %v", turnID, err)
	}
	if sent := drv.sent(); !slices.Equal(sent, []string{"fix the cache"}) {
		t.Fatalf("sent = %q", sent)
	}
	if got.Title != "修复缓存" {
		t.Fatalf("title = %q, want the user's own words", got.Title)
	}
}

func TestFailedTranslationSendsNothingAndLeavesTheChat(t *testing.T) {
	t.Parallel()
	fail := true
	svc, drv, sess := newTranslatedChat(t, func(_ context.Context, _, _, prompt string, _ bool) (string, bool, error) {
		if fail {
			return prompt, false, errors.New("quota used up")
		}
		return "fix the cache", true, nil
	})
	if _, _, err := svc.StartTurnWithOptions(t.Context(), sess.ID, "修复缓存", agentproto.TurnOptions{Translation: agentproto.TranslationOnStart}); err == nil || err.Error() != "quota used up" {
		t.Fatalf("err = %v", err)
	}
	if sent := drv.sent(); len(sent) != 0 {
		t.Fatalf("sent = %q", sent)
	}
	latest, _, _ := svc.FindSession(sess.ID)
	if latest.Status == "error" || latest.LastError != "" || len(latest.ProviderThreads) != 0 || latest.MessageCount != 0 {
		t.Fatalf("the chat changed: %+v", latest)
	}
	if svc.hasLiveProviderSession(sess.ID) || svc.isSessionBusyForQueue(sess.ID, latest) {
		t.Fatal("the agent opened for the message is still there")
	}
	fail = false
	if _, _, err := svc.StartTurnWithOptions(t.Context(), sess.ID, "修复缓存", agentproto.TurnOptions{Translation: agentproto.TranslationOnStart}); err != nil {
		t.Fatal(err)
	}
	if sent := drv.sent(); !slices.Equal(sent, []string{"fix the cache"}) {
		t.Fatalf("sent = %q", sent)
	}
}

func TestOnlyTurnsThatAskAreTranslated(t *testing.T) {
	t.Parallel()
	svc, drv, sess := newTranslatedChat(t, func(context.Context, string, string, string, bool) (string, bool, error) {
		return "translated", true, nil
	})
	for _, opts := range []agentproto.TurnOptions{{}, {Translation: agentproto.TranslationSkip}} {
		if _, _, err := svc.StartTurnWithOptions(t.Context(), sess.ID, "原文", opts); err != nil {
			t.Fatal(err)
		}
		drv.mu.Lock()
		ps := drv.activeSessions[sess.ID]
		drv.mu.Unlock()
		ps.finishTurn("completed")
		waitUntilWake(t, 3*time.Second, func() bool {
			latest, _, _ := svc.FindSession(sess.ID)
			return !svc.isSessionBusyForQueue(sess.ID, latest)
		}, "the turn did not end")
	}
	if sent := drv.sent(); !slices.Equal(sent, []string{"原文", "原文"}) {
		t.Fatalf("sent = %q", sent)
	}
}

// A message that finds the chat busy waits as written and is translated when
// its turn comes.
func TestBusyChatQueuesTheMessageUntranslated(t *testing.T) {
	t.Parallel()
	svc, drv, sess := newTranslatedChat(t, func(_ context.Context, _, _, prompt string, _ bool) (string, bool, error) {
		return "en:" + prompt, true, nil
	})
	if _, err := svc.StartTurnWithClientMessageID(t.Context(), sess.ID, "一", agentproto.TurnOptions{ClientMessageID: "m1", Translation: agentproto.TranslationOnStart}); err != nil {
		t.Fatal(err)
	}
	res, err := svc.StartTurnWithClientMessageID(t.Context(), sess.ID, "二", agentproto.TurnOptions{ClientMessageID: "m2", Translation: agentproto.TranslationOnStart})
	if err != nil || res.Queued == nil || res.Queued.Prompt != "二" || res.Queued.SkipTranslation {
		t.Fatalf("queued = %+v, %v", res.Queued, err)
	}
	drv.mu.Lock()
	ps := drv.activeSessions[sess.ID]
	drv.mu.Unlock()
	ps.finishTurn("completed")
	waitUntilWake(t, 5*time.Second, func() bool { return len(drv.sent()) == 2 }, "the queued message was not sent")
	if sent := drv.sent(); !slices.Equal(sent, []string{"en:一", "en:二"}) {
		t.Fatalf("sent = %q", sent)
	}
}

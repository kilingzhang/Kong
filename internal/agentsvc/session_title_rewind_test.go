//go:build !ios && !android

package agentsvc

import (
	"context"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// answeringTitler takes messages and writes titles.
type answeringTitler struct {
	crossEngineSteerMockDriver
	*titlingDriver
}

func (d *answeringTitler) Name() string { return d.crossEngineSteerMockDriver.Name() }
func (d *answeringTitler) Close() error { return nil }
func (d *answeringTitler) OpenSession(ctx context.Context, cfg ProviderSessionConfig) (ProviderSession, error) {
	return d.crossEngineSteerMockDriver.OpenSession(ctx, cfg)
}
func (d *answeringTitler) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	return nil, nil
}
func (d *answeringTitler) ListSkills(context.Context, string) ([]agentproto.SkillMeta, error) {
	return nil, nil
}

type rewoundChat struct {
	t   *testing.T
	svc *Service
	drv *answeringTitler
	id  string
}

// newRewoundChat is a chat of two messages whose agent writes titles.
func newRewoundChat(t *testing.T) *rewoundChat {
	t.Helper()
	svc, sess := rollbackChat(t, t.TempDir())
	t.Cleanup(func() { _ = svc.Close() })
	svc.turnRT.titleWait = 10 * time.Millisecond
	drv := &answeringTitler{crossEngineSteerMockDriver{name: agentproto.DriverACP}, newTitlingDriver(agentproto.DriverACP)}
	svc.RegisterDriver(drv)
	return &rewoundChat{t: t, svc: svc, drv: drv, id: sess.ID}
}

func (c *rewoundChat) session() agentproto.Session {
	c.t.Helper()
	sess, _, ok := c.svc.store.FindSession(c.id)
	if !ok {
		c.t.Fatal("the chat is gone")
	}
	return sess
}

func (c *rewoundChat) change(fn func(*agentproto.Session)) {
	c.t.Helper()
	if _, _, err := c.svc.store.UpdateSession(c.id, fn); err != nil {
		c.t.Fatal(err)
	}
}

func (c *rewoundChat) rewind(messages uint32) {
	c.t.Helper()
	if _, err := c.svc.RollbackSession(context.Background(), c.id, messages); err != nil {
		c.t.Fatal(err)
	}
}

func (c *rewoundChat) send(prompt string) {
	c.t.Helper()
	if _, _, err := c.svc.StartTurn(context.Background(), c.id, prompt, "", ""); err != nil {
		c.t.Fatal(err)
	}
}

// A title Kong wrote belongs to the messages it was made from. Without them the
// next message names the chat, first by its own words and then by a new title.
func TestRewindToTheStartGetsANewTitle(t *testing.T) {
	for name, before := range map[string]func(*agentproto.Session){
		"a written title": func(st *agentproto.Session) { st.SetTitle("Login redirect loop", true) },
		"a placeholder":   func(st *agentproto.Session) { st.SetPlaceholderTitle("one") },
	} {
		t.Run(name, func(t *testing.T) {
			c := newRewoundChat(t)
			c.change(before)
			old := c.session().Title
			c.rewind(2)
			if got := c.session(); got.Title != old || !got.WantsPlaceholderTitle() {
				t.Fatalf("after the rewind: title %q, outdated %t", got.Title, got.TitleOutdated)
			}
			hold := make(chan struct{})
			c.drv.titlingDriver.answer = func(context.Context, string) (string, error) { <-hold; return "Release notes", nil }
			c.send("Write the notes for the release")
			if got := c.session(); got.Title != "Write the notes for the release" || !got.TitleAuto {
				t.Fatalf("after the new message: title %q, auto %t", got.Title, got.TitleAuto)
			}
			close(hold)
			auxWaitFor(t, "the new title", func() bool { return c.session().Title == "Release notes" })
			if got := c.session(); got.TitleAuto || !got.TitleWritten || got.TitleOutdated {
				t.Fatalf("the new title is not a written one: %+v", got)
			}
		})
	}
}

// A name the user typed is theirs, whatever happens to the messages.
func TestRewindKeepsATypedTitle(t *testing.T) {
	c := newRewoundChat(t)
	c.change(func(st *agentproto.Session) { st.SetTitle("Login redirect loop", true) })
	if _, _, err := c.svc.RenameSession(context.Background(), c.id, "My login work"); err != nil {
		t.Fatal(err)
	}
	c.rewind(2)
	c.send("Write the notes for the release")
	time.Sleep(50 * time.Millisecond)
	if got := c.session(); got.Title != "My login work" || got.TitleAuto || len(c.drv.titlePrompts()) != 0 {
		t.Fatalf("title %q, auto %t, asked %d times", got.Title, got.TitleAuto, len(c.drv.titlePrompts()))
	}
}

// The title goes only with the first message, and an undo brings both back. A
// name typed in between stays.
func TestTitleAfterAPartRewindAndAnUndo(t *testing.T) {
	c := newRewoundChat(t)
	c.change(func(st *agentproto.Session) { st.SetTitle("Login redirect loop", true) })
	c.rewind(1)
	if got := c.session(); got.WantsPlaceholderTitle() {
		t.Fatal("the first message is still there, and so is what the title says")
	}
	undo := func() {
		t.Helper()
		if _, err := c.svc.UndoRollback(context.Background(), c.id); err != nil {
			t.Fatal(err)
		}
	}
	undo()
	c.rewind(2)
	undo()
	if got := c.session(); got.Title != "Login redirect loop" || !got.TitleWritten || got.TitleOutdated {
		t.Fatalf("after the undo: title %q, written %t, outdated %t", got.Title, got.TitleWritten, got.TitleOutdated)
	}
	c.rewind(2)
	if _, _, err := c.svc.RenameSession(context.Background(), c.id, "My login work"); err != nil {
		t.Fatal(err)
	}
	undo()
	if got := c.session(); got.Title != "My login work" || got.TitleWritten || got.WantsPlaceholderTitle() {
		t.Fatalf("a name typed after the rewind: %q, written %t", got.Title, got.TitleWritten)
	}
}

// A title still being written says what the removed messages were about.
func TestRewindStopsATitleBeingWritten(t *testing.T) {
	c := newRewoundChat(t)
	c.change(func(st *agentproto.Session) { st.SetPlaceholderTitle("one") })
	stopped := make(chan struct{})
	c.drv.titlingDriver.answer = func(ctx context.Context, _ string) (string, error) {
		<-ctx.Done()
		close(stopped)
		return "Login redirect loop", nil
	}
	c.svc.titleAfterTurn(c.id, TurnOutcome{TurnID: "two", Status: "completed"})
	auxWaitFor(t, "the title request", func() bool { return len(c.drv.titlePrompts()) == 1 })
	c.rewind(2)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the title was still being written")
	}
	c.svc.turnRT.runtimeMu.Lock()
	attempts := c.svc.turnRT.titleAttempts[c.id]
	c.svc.turnRT.runtimeMu.Unlock()
	if got := c.session(); got.Title != "one" || got.TitlePending || attempts != 0 {
		t.Fatalf("title %q, pending %t, %d attempts spent", got.Title, got.TitlePending, attempts)
	}
	c.svc.titleAfterTurn(c.id, TurnOutcome{TurnID: "two", Status: "interrupted"})
	if len(c.drv.titlePrompts()) != 1 {
		t.Fatal("a title was asked for a chat without messages")
	}
}

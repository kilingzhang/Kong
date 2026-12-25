package kongd

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// askedOfProject has what the chat's computer asks the project's computer about
// folders, and can hold the answers back.
type askedOfProject struct {
	mu    sync.Mutex
	names []string
	hold  chan struct{}
}

func watchProject(p *chatHomePair) *askedOfProject {
	a := &askedOfProject{}
	p.project.mu.Lock()
	defer p.project.mu.Unlock()
	for _, name := range []string{"workspace.attach", "workspace.setup"} {
		handler := p.project.goMethods[name].handler
		p.project.goMethods[name] = goMethodEntry{handler: func(ctx context.Context, who kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
			a.mu.Lock()
			a.names = append(a.names, name)
			hold := a.hold
			a.mu.Unlock()
			if hold != nil {
				select {
				case <-hold:
				case <-ctx.Done():
				}
			}
			return handler(ctx, who, payload)
		}}
	}
	return a
}

// since returns what was asked since the last call.
func (a *askedOfProject) since() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	names := strings.Join(a.names, " ")
	a.names = nil
	return names
}

func (a *askedOfProject) holdBack() (release func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	hold := make(chan struct{})
	a.hold = hold
	return sync.OnceFunc(func() {
		a.mu.Lock()
		a.hold = nil
		a.mu.Unlock()
		close(hold)
	})
}

// A message to a chat that has its folder goes to the agent at once, however
// far the computer with the project is. Only an agent that has to start asks for
// something, and that once: the folder and the project's settings come together.
func TestAMessageDoesNotAskForAFolderThatIsThere(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	asked := watchProject(p)
	withheld := func() []string {
		if project := p.chat.engine.lastProject(); project != nil {
			return project.Setup.Withheld
		}
		return nil
	}

	p.write(t, ".mcp.json", "{}")
	sess := p.create(t, ctx, nil)
	p.send(t, ctx, sess.ID, "first")
	if got := asked.since(); got != "workspace.attach" {
		t.Errorf("the first message asked for %q", got)
	}
	if got := withheld(); !slices.Equal(got, []string{".mcp.json"}) {
		t.Errorf("the agent knows of the withheld files %q", got)
	}

	release := asked.holdBack()
	defer release()
	p.send(t, ctx, sess.ID, "second")
	p.sentOnce(t, "second")
	if got := asked.since(); got != "" {
		t.Errorf("a message to an agent that is there asked for %q", got)
	}
	release()

	p.chat.agent.CloseLiveProviderSession(sess.ID)
	p.write(t, ".claude/settings.json", "{}")
	p.send(t, ctx, sess.ID, "third")
	if got := asked.since(); got != "workspace.attach" {
		t.Errorf("a message whose agent had to start asked for %q", got)
	}
	if got := withheld(); !slices.Equal(got, []string{".claude/settings.json", ".mcp.json"}) {
		t.Errorf("the new agent knows of the withheld files %q", got)
	}

	p.settle(t, ctx, sess.ID)
	eventually(t, "the folder to be given back", func() bool { return !p.mounted(sess.ID) })
	p.send(t, ctx, sess.ID, "fourth")
	if got := asked.since(); got != "workspace.attach" || !p.mounted(sess.ID) {
		t.Errorf("after Settle the message asked for %q; mounted: %v", got, p.mounted(sess.ID))
	}
}

// A message is translated while its folder is on the way, and once only.
func TestAMessageIsTranslatedWhileItsFolderIsTaken(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	asked := watchProject(p)
	translating := make(chan string, 8)
	finished := make(chan error, 8)
	p.chat.agent.SetTurnPromptTransform(func(ctx context.Context, _, _, prompt string, _ bool) (string, bool, error) {
		translating <- prompt
		select {
		case <-time.After(300 * time.Millisecond):
		case <-ctx.Done():
		}
		finished <- ctx.Err()
		return "in English: " + prompt, true, nil
	})

	release := asked.holdBack()
	defer release()
	done := make(chan agentproto.Session, 1)
	go func() {
		var created struct {
			Session agentproto.Session `json:"session"`
		}
		callInto(t, ctx, p.chat.rpc, "agent.session.create", map[string]any{
			"project_id": p.projectID, "project_host": p.project.hostID, "engine": agentproto.EngineFake,
			"initial_turn": map[string]any{"prompt": "hello there"},
		}, &created)
		done <- created.Session
	}()
	select {
	case <-translating:
	case <-ctx.Done():
		t.Fatal("the message is not translated before its folder is there")
	}
	release()
	sess := <-done
	p.sentOnce(t, "in English: hello there")
	if err := <-finished; err != nil || len(translating) != 0 {
		t.Errorf("the translation ended with %v, and %d more began", err, len(translating))
	}

	// A folder that does not come soon leaves the message waiting. What was
	// translated until then is not thrown away.
	p.settle(t, ctx, sess.ID)
	eventually(t, "the folder to be given back", func() bool { return !p.mounted(sess.ID) })
	release = asked.holdBack()
	defer release()
	var sent agentproto.EnqueueTurnResult
	callInto(t, ctx, p.chat.rpc, "agent.turn.start", map[string]any{"session_id": sess.ID, "prompt": "and again"}, &sent)
	if sent.Queued == nil {
		t.Fatalf("the message does not wait: %+v", sent)
	}
	<-translating
	if err := <-finished; err != nil {
		t.Errorf("the translation of a message that waits was cut off: %v", err)
	}
	release()
	p.sentOnce(t, "in English: and again")
}

// What an agent reads when it starts comes in one reply, chosen by the computer
// that has the project. The files it may not see are not among it.
func TestWhatAnAgentReadsFirstComesInOneReply(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	p.write(t, "AGENTS.md", "Be kind.")
	p.write(t, ".claude/skills/one/SKILL.md", "one")
	p.write(t, ".claude/skills/one/more.md", "more")
	p.write(t, ".mcp.json", "{}")
	sess := p.create(t, ctx, nil)
	p.send(t, ctx, sess.ID, "first")
	var out kongproto.WSFSReadFilesOutput
	if err := p.ask(t, ctx, sess.ID, "wsfs.read_files", map[string]any{"at_start": true}, &out); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, file := range out.Files {
		got = append(got, file.Path)
	}
	slices.Sort(got)
	if want := []string{".claude/skills/one/SKILL.md", ".git/HEAD", ".git/config", "AGENTS.md"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if err := p.ask(t, ctx, sess.ID, "wsfs.read_files", map[string]any{"at_start": true, "capability_token": "guess"}, &out); err == nil {
		t.Error("a caller without the lease got files")
	}
}

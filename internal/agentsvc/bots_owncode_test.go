//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botpersona"
)

// fakeCopies keeps copies in memory. kongd's are tested with real Git.
type fakeCopies struct {
	root string
	mu   sync.Mutex
	open []string // changed and not committed
	did  []string
	gone bool // the user took the branch over
}

func (c *fakeCopies) note(what string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.did = append(c.did, what)
}

func (c *fakeCopies) done() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.did)
}

func (c *fakeCopies) change(files ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.open = files
}

func (c *fakeCopies) Dir(id string) (string, error) { return filepath.Join(c.root, id), nil }

func (c *fakeCopies) Make(_ context.Context, id string, p agentproto.Project, branch string) (agentproto.OwnWorkCopy, error) {
	c.note("make " + branch)
	return agentproto.OwnWorkCopy{ProjectID: p.ID, Project: p.Name, Path: filepath.Join(c.root, id, p.Name), Lease: "lease", Branch: branch, Base: "main"}, nil
}

func (c *fakeCopies) Restore(_ context.Context, _ string, at agentproto.OwnWorkCopy) (agentproto.OwnWorkCopy, error) {
	c.mu.Lock()
	gone := c.gone
	c.mu.Unlock()
	if gone {
		return at, errors.New("the branch is gone")
	}
	c.note("restore " + at.Branch)
	at.Lease = "again"
	return at, nil
}

func (c *fakeCopies) Open(context.Context, agentproto.OwnWorkCopy) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.open), nil
}

func (c *fakeCopies) Commit(_ context.Context, _ agentproto.OwnWorkCopy, message string) ([]string, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	files := c.open
	c.open = nil
	c.did = append(c.did, "commit "+message)
	return files, len(files) > 0, nil
}

func (c *fakeCopies) Drop(_ context.Context, _ string, at agentproto.OwnWorkCopy) error {
	c.note("drop " + at.Branch)
	return nil
}

func (c *fakeCopies) Waits(context.Context, agentproto.OwnWorkCopy) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.gone, nil
}

// codeEnv has a bot that is on slow releases, an engine that can be held, and
// something that makes copies.
func codeEnv(t *testing.T) (*ownEnv, *fakeCopies) {
	t.Helper()
	env := newOwnEnv(t)
	env.own.holds = true
	copies := &fakeCopies{root: t.TempDir()}
	env.svc.SetOwnCopies(copies)
	env.own.chooses = func(q string) string { return chosen(t, q, "Slow releases", "Faster releases") }
	return env, copies
}

// scripts changes what the bot does from now on.
func (e *ownEnv) scripts(change func(d *ownDriver)) {
	e.own.interestsDriver.mu.Lock()
	defer e.own.interestsDriver.mu.Unlock()
	change(e.own)
}

func (e *ownEnv) copies(sessionID, project string) (map[string]string, error) {
	raw, _ := json.Marshal(ownCopyArgs{Project: project, Subject: "Sign once!"})
	out, err := e.svc.HandleOwnCopy(context.Background(), sessionID, raw)
	got := map[string]string{}
	if err == nil {
		err = json.Unmarshal(out, &got)
	}
	return got, err
}

// A change to the user's code is made in a copy, over several steps, in a
// lock. Kong commits it, removes the folder, and leaves the branch.
func TestAChangeIsMadeInACopy(t *testing.T) {
	env, copies := codeEnv(t)
	const branch = "bot/assistant/sign-once"
	env.own.steps = func(work string, n int, _ string) botTurnStep {
		return botTurnStep{during: func(id string) {
			sess, proj, _ := env.svc.store.FindSessionAny(id)
			folder := env.svc.ownWorkFolder(agentproto.OwnWork{ID: work, BotID: env.bot.ID})
			if got := env.svc.resolveSessionCwd(sess, proj); got != folder {
				t.Errorf("a step begins in %s, want %s", got, folder)
			}
			lock := env.svc.StepLock(id)
			if lock == nil || len(lock.Folders) != 2 || !strings.HasSuffix(lock.Folders[0], filepath.Join(ownWorkDir, work)) || filepath.Base(lock.Folders[1]) != work {
				t.Errorf("the lock of step %d = %+v", n, lock)
				return
			}
			if tools := env.svc.sessionToolEnvironment(id); tools["GIT_SSH_COMMAND"] != "/usr/bin/false" || strings.Contains(tools["KONG_STATE_DIR"], env.stateDir) {
				t.Errorf("the commands of a step get %v", tools)
			}
			if n == 1 {
				if _, err := env.svc.HandleBotKeep(context.Background(), id, json.RawMessage(`{"commit":"Sign once"}`)); err == nil {
					t.Error("a commit without a copy")
				}
				if _, err := env.copies(id, "Nothing"); err == nil || !strings.Contains(err.Error(), "no project") {
					t.Errorf("a copy of a project that is not there: %v", err)
				}
				at, err := env.copies(id, "kong")
				if err != nil || at["branch"] != branch || filepath.Base(at["path"]) != "Kong" {
					t.Errorf("the copy = %v, %v", at, err)
				}
				copies.change("release.sh")
				env.keeps(t, id, map[string]any{"brought": "It signs once", "next_step": "Run its checks."})
				return
			}
			if at, err := env.copies(id, "Kong"); err != nil || at["branch"] != branch {
				t.Errorf("the next step gets %v, %v", at, err)
			}
			if _, err := env.svc.HandleBotKeep(context.Background(), id, json.RawMessage(`{"end":"finished","brought":"Releases take 35 minutes"}`)); err == nil || !strings.Contains(err.Error(), "not committed: release.sh") {
				t.Errorf("it ended with a change that is not committed: %v", err)
			}
			mustContain(t, "the answer to keep", env.keeps(t, id, map[string]any{"commit": "Sign once", "end": "finished", "brought": "Releases take 35 minutes"}),
				"Kong committed it on "+branch, "1 in all: release.sh")
			if err := env.says(id, agentproto.BotSay{Decision: agentproto.BotSayNow, Text: "It is on a branch.", Reason: "It matters to them."}); err != nil {
				t.Error(err)
			}
		}}
	}
	env.learned(t, "Slow releases")
	w := env.rests(t, agentproto.OwnWorkFinished)
	looks, taken, _ := env.own.seen()
	mustContain(t, "the look", looks[0], "A working change to a project of theirs, on a branch of its own")
	mustContain(t, "the first step", taken[0], "get a copy of it with own_copy")
	mustContain(t, "the second step", taken[1], "The copy of Kong to change is "+w.Copy.Path+", on the branch "+branch)
	env.until(t, "the folder to go", func() bool { w = env.pieces(t)[0]; return w.Copy.Lease == "" })
	if w.Copy.Files != 1 || w.Copy.Branch != branch {
		t.Fatalf("the copy = %+v", w.Copy)
	}
	if got, want := copies.done(), []string{"make " + branch, "commit Sign once", "drop " + branch}; !slices.Equal(got, want) {
		t.Fatalf("it did %q, want %q", got, want)
	}
	mustContain(t, "what the bot knows", strings.Join(env.svc.ownWorkLines(env.bot.Bot, env.svc.botNow()), "\n"), "Its change is on the branch "+branch+" of Kong")

	// They want more of it, so the folder comes back. Once they took the branch
	// over, the work begins a new one.
	for i, gone := range []bool{false, true} {
		copies.mu.Lock()
		copies.gone = gone
		copies.mu.Unlock()
		env.scripts(func(d *ownDriver) {
			d.steps = func(string, int, string) botTurnStep {
				return botTurnStep{during: func(id string) {
					if _, err := env.copies(id, "Kong"); err != nil {
						t.Error(err)
					}
					env.keeps(t, id, map[string]any{"end": "given_up", "reason": "They have it."})
				}}
			}
		})
		chat, _, _ := env.svc.store.FindSession(env.bot.ChatSessionID)
		if _, err := env.svc.tellOwnWork(context.Background(), env.bot.Bot, chat, w.ID, "Make it faster still."); err != nil {
			t.Fatal(err)
		}
		env.rests(t, agentproto.OwnWorkGivenUp)
		_, taken, _ = env.own.seen()
		mustContain(t, "the step after the word", taken[2+i], "own_copy")
		env.until(t, "the folder to go again", func() bool { c := env.pieces(t)[0].Copy; return c == nil || c.Lease == "" })
	}
	if got := copies.done()[3:]; !slices.Equal(got, []string{"restore " + branch, "drop " + branch, "make " + branch, "drop " + branch}) {
		t.Fatalf("it did %q", got)
	}
	if c := env.pieces(t)[0].Copy; c != nil {
		t.Fatalf("a branch without a commit is kept: %+v", c)
	}
}

// Where the computer cannot hold an agent, its work changes no code and is
// told so from the beginning.
func TestAnAgentNothingHoldsChangesNoCode(t *testing.T) {
	env, copies := codeEnv(t)
	env.own.holds = false
	env.own.steps = func(string, int, string) botTurnStep {
		return botTurnStep{during: func(id string) {
			if lock := env.svc.StepLock(id); lock != nil {
				t.Errorf("locked: %+v", lock)
			}
			if _, err := env.copies(id, "Kong"); err == nil || !strings.Contains(err.Error(), "End it with a draft") {
				t.Errorf("a copy for an agent nothing holds: %v", err)
			}
			env.keeps(t, id, map[string]any{"end": "given_up", "reason": "Nothing to do."})
		}}
	}
	env.learned(t, "Slow releases")
	env.rests(t, agentproto.OwnWorkGivenUp)
	looks, taken, _ := env.own.seen()
	mustContain(t, "the look", looks[0], "you do not make it there")
	if strings.Contains(looks[0], "on a branch of its own") || strings.Contains(taken[0], "own_copy") {
		t.Fatalf("it is told of a copy it cannot have:\n%s", taken[0])
	}
	if got := copies.done(); len(got) != 0 {
		t.Fatalf("it did %q", got)
	}
	if lock := env.svc.StepLock(env.work.ID); lock != nil {
		t.Fatal("a session of the user is locked")
	}
}

// An agent that runs in the lock with all it is may not get through a step
// there. Then the work goes on without the lock, and without code. Once one
// got through, a step that breaks off has another cause.
func TestAnAgentThatBreaksOffInTheLock(t *testing.T) {
	env, _ := codeEnv(t)
	env.own.whole = true
	var mu sync.Mutex
	var locked []bool
	fails := true
	env.own.steps = func(string, int, string) botTurnStep {
		mu.Lock()
		defer mu.Unlock()
		broken := fails
		step := botTurnStep{during: func(id string) {
			in := env.svc.StepLock(id) != nil
			mu.Lock()
			locked = append(locked, in)
			mu.Unlock()
			if !broken {
				env.keeps(t, id, map[string]any{"brought": "More", "next_step": "Go on.", "next_look": 60})
			}
		}}
		if broken {
			step.status, step.errText = "failed", "Operation not permitted"
		}
		return step
	}
	breaks := func(now bool) {
		mu.Lock()
		defer mu.Unlock()
		fails = now
	}
	tried := func(n int, inLock bool) agentproto.OwnWork {
		t.Helper()
		w := env.rests(t, agentproto.OwnWorkResting)
		mu.Lock()
		defer mu.Unlock()
		if len(locked) != n || locked[n-1] != inLock {
			t.Fatalf("the tries in the lock: %v, want %d with %v last", locked, n, inLock)
		}
		return w
	}
	env.learned(t, "Slow releases")
	if w := tried(1, true); !w.Loose {
		t.Fatalf("the next try is in the lock again: %+v", w)
	}
	breaks(false)
	env.clock.Advance(30 * time.Minute)
	env.until(t, "the second try", func() bool { return len(env.pieces(t)[0].Steps) == 1 })
	if w := tried(2, false); !w.Loose || w.Failed != 0 {
		t.Fatalf("the work = %+v", w)
	}
	_, taken, _ := env.own.seen()
	mustContain(t, "the first try", taken[0], "own_copy")
	if strings.Contains(taken[1], "own_copy") {
		t.Fatal("a step without the lock is told of a copy")
	}

	// Another piece of work: this time it gets through, and what breaks off
	// later has nothing to do with the lock.
	env.scripts(func(d *ownDriver) {
		d.chooses = func(q string) string { return chosen(t, q, "A second monitor", "Which monitor") }
	})
	env.svc.giveUpOwnWork(env.pieces(t)[0], "Enough.", "")
	env.learned(t, "A second monitor")
	env.until(t, "the new work", func() bool { w := env.pieces(t)[0]; return w.Title == "Which monitor" && len(w.Steps) == 1 })
	if w := tried(3, true); w.Loose {
		t.Fatalf("the new work = %+v", w)
	}
	breaks(true)
	env.clock.Advance(time.Hour)
	env.until(t, "the step that breaks off", func() bool { return env.pieces(t)[0].Failed == 1 })
	if w := tried(4, true); w.Loose {
		t.Fatalf("it leaves the lock although it works: %+v", w)
	}
}

// A branch the user left for two weeks is mentioned once, in a check-in.
func TestAnOldBranchIsMentionedOnce(t *testing.T) {
	env, copies := codeEnv(t)
	env.own.steps = func(string, int, string) botTurnStep {
		return botTurnStep{during: func(id string) {
			if _, err := env.copies(id, "Kong"); err != nil {
				t.Error(err)
			}
			copies.change("release.sh")
			env.keeps(t, id, map[string]any{"commit": "Sign once", "end": "finished", "brought": "Releases take 35 minutes"})
			if err := env.says(id, agentproto.BotSay{Decision: agentproto.BotSayNow, Text: "It is on a branch.", Reason: "It matters to them."}); err != nil {
				t.Error(err)
			}
		}}
	}
	env.learned(t, "Slow releases")
	env.rests(t, agentproto.OwnWorkFinished)
	env.scripts(func(d *ownDriver) {
		d.chooses = func(string) string { return `{"nothing":"Nothing is worth it."}` }
	})
	told := func() (n int) {
		for _, p := range env.driver.allPrompts() {
			if strings.Contains(p, botpersona.OldBranches) {
				mustContain(t, "the check-in", p, "- bot/assistant/sign-once in Kong, from Mon 12-14: Releases take 35 minutes")
				n++
			}
		}
		return n
	}
	checkIn := func(want int) {
		t.Helper()
		before := len(env.driver.allPrompts())
		m := env.svc.bots
		m.mu.Lock()
		m.checkInStateLocked(env.bot.ID).askedAt = time.Time{}
		m.mu.Unlock()
		if err := env.svc.CheckBotIn(env.bot.ID); err != nil {
			t.Fatal(err)
		}
		botWait(t, "the check-in", func() bool { return len(env.driver.allPrompts()) > before })
		if n := told(); n != want {
			t.Fatalf("it is mentioned %d times, want %d", n, want)
		}
	}
	env.clock.Advance(13 * 24 * time.Hour)
	checkIn(0)
	env.clock.Advance(2 * 24 * time.Hour)
	checkIn(1)
	env.until(t, "the note that they were told", func() bool { return env.pieces(t)[0].Copy.Reminded })
	checkIn(1)
}

func TestOwnBranchNames(t *testing.T) {
	for _, c := range []struct{ name, subject, want string }{
		{"Scout", "Sign once!", "bot/scout/sign-once"},
		{"\u5fc3\u7406", "Faster / better", "bot/58ca7/faster-better"},
		{"08", "", "bot/08/change"},
	} {
		if got := ownBranch(agentproto.Bot{ID: "bot_58ca7", Name: c.name}, c.subject); got != c.want {
			t.Errorf("%s, %s = %s, want %s", c.name, c.subject, got, c.want)
		}
	}
}

//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"iter"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/kongproto"
)

// agentScreen is a computer with a real picture and a password window.
type agentScreen struct {
	*glanceFakeBackend
	jpeg     []byte
	saved    string
	rejected int64
	asleep   bool
}

func (f *agentScreen) Displays(ctx context.Context) ([]kongproto.RemoteHostDisplay, error) {
	if f.asleep {
		return nil, nil
	}
	return f.glanceFakeBackend.Displays(ctx)
}

func (f *agentScreen) Capture(ctx context.Context, id string, opts kongproto.RemoteHostCaptureOptions, limits kongproto.RemoteHostStreamLimits) iter.Seq2[kongproto.RemoteHostFrame, error] {
	if f.refused != nil {
		return f.glanceFakeBackend.Capture(ctx, id, opts, limits)
	}
	f.asked = append(f.asked, opts)
	return func(yield func(kongproto.RemoteHostFrame, error) bool) {
		yield(kongproto.RemoteHostFrame{Data: f.jpeg, Codec: kongproto.RemoteHostCodecJPEG}, nil)
	}
}

func (f *agentScreen) SaveUnlockPassword(_ context.Context, _, password string) error {
	f.saved = password
	return nil
}

func (f *agentScreen) LoadUnlockPassword(context.Context, string) (string, error) {
	return f.saved, nil
}
func (f *agentScreen) DeleteUnlockPassword(context.Context, string) error {
	f.saved = ""
	return nil
}

// typed is what the keyboard sent, with named keys in brackets.
func (f *agentScreen) typed() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var b strings.Builder
	for _, e := range f.inputs {
		switch e.Kind {
		case "text":
			b.WriteString(e.Text)
		case "key_down":
			b.WriteString("[" + strings.Join(append(slices.Clone(e.Modifiers), e.Key), "+") + "]")
		}
	}
	return b.String()
}

func (f *agentScreen) kinds() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, e := range f.inputs {
		out = append(out, e.Kind)
	}
	return out
}

func newAgentScreen(t *testing.T) (*RemoteHostManager, *remoteHostTestEnv, *agentScreen) {
	t.Helper()
	var picture bytes.Buffer
	if err := jpeg.Encode(&picture, image.NewGray(image.Rect(0, 0, 1000, 500)), nil); err != nil {
		t.Fatal(err)
	}
	screen := &agentScreen{jpeg: picture.Bytes()}
	mgr, env, fake := newGlanceTestManager(t, func(b kongproto.RemoteHostBackend) kongproto.RemoteHostBackend {
		screen.glanceFakeBackend = b.(*glanceFakeBackend)
		return screen
	})
	fake.unused = time.Hour
	return mgr, env, screen
}

func act(t *testing.T, m *RemoteHostManager, subj remoteHostSubject, in kongproto.RemoteHostAgentInput) kongproto.RemoteHostAgentResult {
	t.Helper()
	in.Chat, in.Title = "sess-1", "Game"
	out, err := m.AgentAct(t.Context(), subj, in)
	if err != nil {
		t.Fatalf("%+v: %v", in, err)
	}
	return out
}

var agentHere = remoteHostSubject{kind: remoteHostSubjectAgent, key: "agent:sess-1", label: "Game"}

func TestAnAgentClicksAndSeesWhatCameOfIt(t *testing.T) {
	mgr, env, screen := newAgentScreen(t)
	for name, subj := range map[string]remoteHostSubject{"on this computer": agentHere, "from another one": env.desktop(mgr, "desk")} {
		screen.inputs = nil
		out := act(t, mgr, subj, kongproto.RemoteHostAgentInput{Action: agentproto.RemoteControlClick, X: 0.25, Y: 0.5, Times: 2})
		if out.Width != 1000 || out.Height != 500 || !bytes.Equal(out.JPEG, screen.jpeg) || out.Display != 1 || out.Displays != 1 {
			t.Errorf("%s: a picture of %dx%d, screen %d of %d", name, out.Width, out.Height, out.Display, out.Displays)
		}
		if want := []string{"mouse_move", "mouse_down", "mouse_up", "mouse_down", "mouse_up"}; !slices.Equal(screen.kinds(), want) {
			t.Errorf("%s sent %v", name, screen.kinds())
		}
		if last := screen.inputs[len(screen.inputs)-1]; last.X != 0.25 || last.Y != 0.5 || last.Clicks != 2 || last.Button != "left" || last.DisplayID != 1 {
			t.Errorf("%s: the last one = %+v", name, last)
		}
	}
	if !strings.Contains(strings.Join(append(env.indicator.summary.Viewers, env.indicator.summary.Controllers...), " "), "Game") {
		t.Errorf("the menu bar does not name the chat: %+v", env.indicator.summary)
	}
}

func TestAnAgentWakesASleepingScreen(t *testing.T) {
	mgr, _, screen := newAgentScreen(t)
	screen.asleep = true
	screen.inputHook = func() { screen.asleep = false }
	out := act(t, mgr, agentHere, kongproto.RemoteHostAgentInput{Action: agentproto.RemoteControlLook})
	if !bytes.Equal(out.JPEG, screen.jpeg) {
		t.Error("the agent got no picture")
	}
	if want := []string{"mouse_move"}; !slices.Equal(screen.kinds(), want) {
		t.Errorf("waking it sent %v", screen.kinds())
	}
}

func TestOnlyTheUsersOwnMayUseTheScreen(t *testing.T) {
	mgr, _, screen := newAgentScreen(t)
	_, err := mgr.AgentAct(t.Context(), remoteHostSubject{kind: remoteHostSubjectUnverified, key: "x"}, kongproto.RemoteHostAgentInput{Action: agentproto.RemoteControlLook})
	if err == nil || len(screen.asked) != 0 {
		t.Fatalf("a program without a name saw the screen: %v", err)
	}
}

func TestAgentScreensAreNumberedFromTheMainOne(t *testing.T) {
	mgr, _, screen := newAgentScreen(t)
	screen.displays = []kongproto.RemoteHostDisplay{{ID: 7, X: -1920}, {ID: 9, X: 1728}, {ID: 1, IsMain: true}}
	for number, id := range map[int]uint32{0: 1, 1: 1, 2: 7, 3: 9} {
		screen.asked = nil
		if out := act(t, mgr, agentHere, kongproto.RemoteHostAgentInput{Action: agentproto.RemoteControlLook, Display: number}); out.Displays != 3 || screen.asked[0].Target.DisplayID != id {
			t.Errorf("screen %d is %d of %d", number, screen.asked[0].Target.DisplayID, out.Displays)
		}
	}
	if _, err := mgr.AgentAct(t.Context(), agentHere, kongproto.RemoteHostAgentInput{Action: agentproto.RemoteControlLook, Display: 4}); err == nil {
		t.Error("a fourth screen of three")
	}
}

func TestAnAgentNeverTakesThePointerFromSomebody(t *testing.T) {
	mgr, _, screen := newAgentScreen(t)
	screen.unused = 0
	click := kongproto.RemoteHostAgentInput{Action: agentproto.RemoteControlClick, X: 0.5, Y: 0.5}
	ctx, cancel := context.WithTimeout(t.Context(), 600*time.Millisecond)
	defer cancel()
	if _, err := mgr.AgentAct(ctx, agentHere, click); err == nil || len(screen.kinds()) != 0 {
		t.Fatalf("it clicked while somebody works there: %v, %v", err, screen.kinds())
	}
	// Looking disturbs nobody.
	act(t, mgr, agentHere, kongproto.RemoteHostAgentInput{Action: agentproto.RemoteControlLook})
}

func (f *agentScreen) Diagnostics(context.Context, string) (kongproto.RemoteHostDiagnostics, error) {
	return kongproto.RemoteHostDiagnostics{Input: kongproto.RemoteHostInputDiagnostics{Rejected: f.rejected, LastRejectReason: "targetReadOnly"}}, nil
}

func TestAnAgentHearsThatItsClickWasRefused(t *testing.T) {
	mgr, _, screen := newAgentScreen(t)
	click := kongproto.RemoteHostAgentInput{Action: agentproto.RemoteControlClick, X: 0.5, Y: 0.5}
	screen.rejected = 3 // some time ago
	act(t, mgr, agentHere, click)
	screen.inputHook = func() { screen.rejected++ }
	if _, err := mgr.AgentAct(t.Context(), agentHere, click); err == nil || !strings.Contains(err.Error(), "nothing was pressed") {
		t.Fatalf("a refused click = %v", err)
	}
}

func TestStoppingRemoteControlStopsTheAgent(t *testing.T) {
	mgr, env, _ := newAgentScreen(t)
	look := kongproto.RemoteHostAgentInput{Action: agentproto.RemoteControlLook}
	act(t, mgr, agentHere, look)
	if !mgr.agentWorks() {
		t.Fatal("the agent does not count as working there")
	}
	if err := mgr.StopAll(env.localUI(mgr)); err != nil {
		t.Fatal(err)
	}
	if mgr.agentWorks() {
		t.Error("it still counts as working there")
	}
	if _, err := mgr.AgentAct(t.Context(), agentHere, look); err == nil {
		t.Fatal("it went on right after the person stopped it")
	}
	env.clock.Advance(remoteHostAgentStopped + time.Second)
	act(t, mgr, agentHere, look)
}

const macPasswordWindow = "/System/Library/Frameworks/Security.framework/Versions/A/MachServices/SecurityAgent.bundle/Contents/MacOS/SecurityAgent"

func TestAPasswordGoesOnlyIntoTheSystemsWindow(t *testing.T) {
	for program, want := range map[string]bool{
		macPasswordWindow:                                true,
		`C:\Windows\System32\consent.exe`:                true,
		`c:\windows\system32\CREDENTIALUIBROKER.EXE`:     true,
		"/Applications/Safari.app/Contents/MacOS/Safari": false,
		"/tmp/System/Library/SecurityAgent":              false,
		"/Users/a/SecurityAgent":                         false,
		`C:\Users\a\Windows\System32\consent.exe`:        false,
		`C:\Users\a\consent.exe`:                         false,
		"SecurityAgent":                                  false,
		"":                                               false,
	} {
		if remoteHostAsksPassword(program) != want {
			t.Errorf("%q asks for the password: %v", program, !want)
		}
	}

	mgr, _, screen := newAgentScreen(t)
	screen.saved = "secret"
	front := "/Applications/Safari.app/Contents/MacOS/Safari"
	mgr.env.PasswordFor = func() (string, bool) { return front, false }
	in := kongproto.RemoteHostAgentInput{Action: agentproto.RemoteControlPassword}
	if _, err := mgr.AgentAct(t.Context(), agentHere, in); err == nil || len(screen.kinds()) != 0 {
		t.Fatalf("typed into Safari: %v, %q", err, screen.typed())
	}
}

func TestTheUserEntersAPasswordOnce(t *testing.T) {
	mgr, _, screen := newAgentScreen(t)
	// The window closes for the right password only. It lets go of the keyboard
	// for a moment while it checks one.
	entered, checks := 0, 0
	mgr.env.PasswordFor = func() (string, bool) {
		if n := strings.Count(screen.typed(), "[enter]"); n > entered {
			if checks++; checks <= 3 {
				return "", true
			}
			entered, checks = n, 0
		}
		if strings.HasSuffix(screen.typed(), "right one[enter]") {
			return "", false
		}
		return macPasswordWindow, true
	}
	in := kongproto.RemoteHostAgentInput{Action: agentproto.RemoteControlPassword}
	if out := act(t, mgr, agentHere, in); out.Needs != kongproto.RemoteHostNeedsPassword || out.Refused || len(screen.kinds()) != 0 {
		t.Fatalf("without a password: %+v", out)
	}
	in.Password = "wrong"
	if out := act(t, mgr, agentHere, in); !out.Refused || screen.saved != "" {
		t.Fatalf("a wrong one: %+v, saved %q", out, screen.saved)
	}
	in.Password = "the right one"
	if out := act(t, mgr, agentHere, in); out.Needs != "" || screen.saved != "the right one" {
		t.Fatalf("the right one: %+v, saved %q", out, screen.saved)
	}
	if want := "[cmd+a]wrong[enter][cmd+a]the right one[enter]"; screen.typed() != want {
		t.Fatalf("typed %q", screen.typed())
	}
	// The next window needs nobody.
	screen.inputs, in.Password, entered = nil, "", 0
	if out := act(t, mgr, agentHere, in); out.Needs != "" || screen.typed() != "[cmd+a]the right one[enter]" {
		t.Fatalf("the next time: %+v, %q", out, screen.typed())
	}
}

func TestASavedPasswordNeverGoesToAProgram(t *testing.T) {
	mgr, _, screen := newAgentScreen(t)
	screen.saved = "secret"
	mgr.env.PasswordFor = func() (string, bool) {
		if strings.HasSuffix(screen.typed(), "[enter]") {
			return "", false
		}
		return `C:\Windows\System32\CredentialUIBroker.exe`, false
	}
	in := kongproto.RemoteHostAgentInput{Action: agentproto.RemoteControlPassword}
	if out := act(t, mgr, agentHere, in); out.Needs != kongproto.RemoteHostNeedsProgramPassword || screen.typed() != "" {
		t.Fatalf("without the user: %+v, typed %q", out, screen.typed())
	}
	in.Password = "for the share"
	if out := act(t, mgr, agentHere, in); out.Needs != "" || !strings.HasSuffix(screen.typed(), "for the share[enter]") || screen.saved != "secret" {
		t.Fatalf("with it: %+v, typed %q, saved %q", out, screen.typed(), screen.saved)
	}
}

func TestAPasswordWaitsForItsWindow(t *testing.T) {
	mgr, env, screen := newAgentScreen(t)
	front := ""
	mgr.env.PasswordFor = func() (string, bool) {
		if strings.HasSuffix(screen.typed(), "[enter]") {
			return "", false
		}
		return front, front == macPasswordWindow
	}
	step := func(password string) (kongproto.RemoteHostAgentResult, error) {
		return mgr.AgentAct(t.Context(), agentHere, kongproto.RemoteHostAgentInput{Action: agentproto.RemoteControlPassword, Password: password})
	}
	// Whoever enters it at that computer has the keyboard in Kong's window.
	front = "/Applications/Kong.app/Contents/MacOS/Kong"
	if _, err := step("secret"); err == nil || !strings.Contains(err.Error(), "not asked twice") || screen.typed() != "" {
		t.Fatalf("without its window: %v, typed %q", err, screen.typed())
	}
	env.clock.Advance(time.Minute)
	front = macPasswordWindow
	if out, err := step(""); err != nil || out.Needs != "" || screen.typed() != "[cmd+a]secret[enter]" || screen.saved != "secret" {
		t.Fatalf("once it is back: %+v, %v, typed %q", out, err, screen.typed())
	}

	// One that was never used is forgotten.
	screen.inputs, screen.saved = nil, ""
	mgr.unlockState.unlockPassword = ""
	front = ""
	_, _ = step("secret")
	env.clock.Advance(remoteHostPasswordKept + time.Second)
	front = macPasswordWindow
	if out, err := step(""); err != nil || out.Needs != kongproto.RemoteHostNeedsPassword {
		t.Fatalf("much later: %+v, %v", out, err)
	}
}

func TestKeysAreReadAsPeopleWriteThem(t *testing.T) {
	for text, want := range map[string]string{
		"Enter": "enter", "Return": "enter", "Esc": "escape", "Cmd+A": "cmd+a", "ctrl + shift + Tab": "ctrl+shift+tab", "Win+R": "cmd+r", "F5": "f5", "Option+Left": "alt+left", "/": "/",
		"": "", "Hyper+A": "", "Enter+A": "", "f13": "", "word": "",
	} {
		key, modifiers, ok := remoteHostKeyChord(text)
		if read := strings.Join(append(modifiers, key), "+"); ok != (want != "") || ok && read != want {
			t.Errorf("%q = %q, %v; want %q", text, read, ok, want)
		}
	}
}

// remoteControlWorld is the tool with a fake chat, user and screen.
type remoteControlWorld struct {
	*remoteControlTool
	steps   []kongproto.RemoteHostAgentInput
	hosts   []string
	allowed error
	allows  int
	needs   []kongproto.RemoteHostAgentResult // what the next steps answer
	asks    []agentsvc.ComputerPasswordQuestion
}

func newRemoteControlWorld() *remoteControlWorld {
	w := &remoteControlWorld{}
	devices := []remoteExecDevice{{ID: "host-win", HostID: "host-win", Label: "win-box"}, {ID: "host-old", HostID: "host-old", Label: "old", Removed: true}}
	w.remoteControlTool = &remoteControlTool{
		plan: func() remoteExecPlanner {
			return remoteExecPlanner{selfID: "host-here", devices: func() []remoteExecDevice { return devices }}
		},
		chat: func(id string) (agentproto.Session, bool) {
			return agentproto.Session{ID: id, Title: " Game ", RuntimeMode: agentproto.RuntimeModeWorkspaceWrite}, id != "gone"
		},
		allow: func(context.Context, string, string, bool) error { w.allows++; return w.allowed },
		ask: func(_ context.Context, _ string, q agentsvc.ComputerPasswordQuestion) (string, error) {
			w.asks = append(w.asks, q)
			return "secret", nil
		},
		save: func(string, []byte) (string, bool) { return "/media/remote-1.jpg", true },
		act: func(_ context.Context, device remoteExecDevice, here bool, in kongproto.RemoteHostAgentInput) (kongproto.RemoteHostAgentResult, error) {
			w.steps, w.hosts = append(w.steps, in), append(w.hosts, device.HostID)
			if len(w.needs) > 0 {
				out := w.needs[0]
				w.needs = w.needs[1:]
				return out, nil
			}
			return kongproto.RemoteHostAgentResult{Display: max(1, in.Display), Displays: 2, Width: 1000, Height: 500, JPEG: []byte("jpeg")}, nil
		},
		seen: map[string]remoteControlView{},
	}
	return w
}

func (w *remoteControlWorld) call(chat, args string) (string, error) {
	raw, err := w.handle(context.Background(), ctrlmcp.CallerIdentity{SessionID: chat}, json.RawMessage(args))
	var out struct{ Text, Picture string }
	_ = json.Unmarshal(raw, &out)
	return out.Text, err
}

func TestRemoteControlTool(t *testing.T) {
	w := newRemoteControlWorld()
	refuses := func(what, chat, args, want string) {
		t.Helper()
		before := len(w.steps)
		if _, err := w.call(chat, args); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s = %v, want %q", what, err, want)
		}
		if len(w.steps) != before {
			t.Errorf("%s reached the screen", what)
		}
	}
	refuses("a step without a reason", "a", `{"action":"look"}`, "reason")
	refuses("a chat that is gone", "gone", `{"action":"look","reason":"r"}`, "caller session")
	refuses("a computer nobody has", "a", `{"action":"look","reason":"r","host":"nowhere"}`, "nowhere")
	refuses("a computer that was removed", "a", `{"action":"look","reason":"r","host":"old"}`, "removed")
	refuses("a click before a look", "a", `{"action":"click","x":1,"y":1,"reason":"r","host":"win-box"}`, "look")
	if w.allows != 0 {
		t.Errorf("the user was asked %d times about steps that make no sense", w.allows)
	}

	text, err := w.call("a", `{"action":"look","reason":"r","host":"win-box"}`)
	if err != nil || !strings.Contains(text, "win-box, 1000 by 500 pixels") || !strings.Contains(text, "2 screens") || !strings.HasSuffix(text, agentproto.RemoteControlPictureLine+"/media/remote-1.jpg") {
		t.Fatalf("look = %q, %v", text, err)
	}
	refuses("a click on a computer it did not look at", "a", `{"action":"click","x":1,"y":1,"reason":"r"}`, "look")
	refuses("a click by a chat that did not look", "b", `{"action":"click","x":1,"y":1,"reason":"r","host":"win-box"}`, "look")
	refuses("a click outside", "a", `{"action":"click","x":1001,"y":1,"reason":"r","host":"win-box"}`, "1000 by 500")
	refuses("a click nowhere", "a", `{"action":"click","reason":"r","host":"win-box"}`, "x and y")
	refuses("a click on another screen", "a", `{"action":"click","x":1,"y":1,"display":2,"reason":"r","host":"win-box"}`, "screen 2")
	if _, err := w.call("a", `{"action":"click","x":250,"y":250,"reason":"r","host":"win-box"}`); err != nil {
		t.Fatal(err)
	}
	if in := w.steps[len(w.steps)-1]; in.X != 0.25 || in.Y != 0.5 || in.Display != 1 || in.Chat != "a" || in.Title != "Game" || w.hosts[len(w.hosts)-1] != "host-win" {
		t.Fatalf("the step = %+v on %v", in, w.hosts)
	}

	w.allowed = agentsvc.ErrRemoteControlDeclined
	refuses("a click after a no", "a", `{"action":"click","x":1,"y":1,"reason":"r","host":"win-box"}`, "does not want")
}

func TestRemoteControlAsksForAPasswordItLacks(t *testing.T) {
	needs := kongproto.RemoteHostAgentResult{Needs: kongproto.RemoteHostNeedsPassword}
	wrong := kongproto.RemoteHostAgentResult{Needs: kongproto.RemoteHostNeedsPassword, Refused: true}
	password := `{"action":"password","reason":"r","host":"win-box"}`
	w := newRemoteControlWorld()
	if _, err := w.call("a", `{"action":"look","reason":"r","host":"win-box"}`); err != nil {
		t.Fatal(err)
	}
	w.needs = []kongproto.RemoteHostAgentResult{needs, wrong}
	text, err := w.call("a", password)
	if err != nil || strings.Contains(text, "secret") || len(w.asks) != 2 || w.asks[0].Refused || !w.asks[1].Refused || w.asks[0].Computer != "win-box" || w.asks[0].Unlock {
		t.Fatalf("%q, %v, asked %+v", text, err, w.asks)
	}
	if last := w.steps[len(w.steps)-1]; last.Password != "secret" {
		t.Fatalf("the last step = %+v", last)
	}

	w.needs = []kongproto.RemoteHostAgentResult{needs, wrong, wrong, wrong}
	if _, err := w.call("a", password); err == nil || !strings.Contains(err.Error(), "3 times") || len(w.asks) != 5 {
		t.Fatalf("a password that is never right: %v after %d questions", err, len(w.asks)-2)
	}

	w.ask = func(context.Context, string, agentsvc.ComputerPasswordQuestion) (string, error) {
		return "", agentsvc.ErrNoComputerPassword
	}
	w.needs = []kongproto.RemoteHostAgentResult{{Needs: kongproto.RemoteHostNeedsUnlockPassword}}
	if _, err := w.call("a", password); !errors.Is(err, agentsvc.ErrNoComputerPassword) {
		t.Fatalf("a user who gives none: %v", err)
	}
}

// guardedScreen is a computer that keeps some windows from Kong until its
// helper is there, as Windows does.
type guardedScreen struct {
	*agentScreen
	mu        sync.Mutex
	installed bool
	asked     int
	answer    func() error // what the person at the computer does
}

func (g *guardedScreen) Reach(context.Context) (ready, needed bool, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.installed, true, nil
}

func (g *guardedScreen) SetUpReach(context.Context) error {
	g.mu.Lock()
	g.asked++
	g.mu.Unlock()
	if err := g.answer(); err != nil {
		return err
	}
	g.mu.Lock()
	g.installed = true
	g.mu.Unlock()
	return nil
}

func newGuardedScreen(t *testing.T, answer func() error) (*RemoteHostManager, *remoteHostTestEnv, *guardedScreen) {
	t.Helper()
	mgr, env, screen := newAgentScreen(t)
	guarded := &guardedScreen{agentScreen: screen, answer: answer}
	mgr.mu.Lock()
	mgr.env.Backend = guarded
	mgr.mu.Unlock()
	return mgr, env, guarded
}

func TestTheHelperComesWhenAWindowNeedsIt(t *testing.T) {
	mgr, _, screen := newGuardedScreen(t, func() error { return nil })
	if mgr.reachesEverywhere() {
		t.Fatal("nothing is installed yet")
	}
	for range 2 {
		act(t, mgr, agentHere, kongproto.RemoteHostAgentInput{Action: agentproto.RemoteControlClick, X: 0.5, Y: 0.5})
	}
	if screen.asked != 1 || len(screen.kinds()) != 6 {
		t.Fatalf("installed %d times, sent %v", screen.asked, screen.kinds())
	}
	if !mgr.reachesEverywhere() {
		t.Fatal("the helper is there now")
	}
}

func TestANoToTheHelperHoldsForAWhile(t *testing.T) {
	mgr, env, screen := newGuardedScreen(t, func() error { return errors.New("canceled") })
	step := func() error {
		_, err := mgr.AgentAct(t.Context(), agentHere, kongproto.RemoteHostAgentInput{Chat: "sess-1", Title: "Game", Action: agentproto.RemoteControlLook})
		return err
	}
	for range 2 {
		if err := step(); err == nil || !strings.Contains(err.Error(), "said no") {
			t.Fatalf("got %v", err)
		}
	}
	if screen.asked != 1 {
		t.Fatalf("the person was asked %d times", screen.asked)
	}
	env.clock.Advance(remoteHostReachDeclined + time.Second)
	_ = step()
	if screen.asked != 2 {
		t.Fatalf("asked %d times after a while", screen.asked)
	}
}

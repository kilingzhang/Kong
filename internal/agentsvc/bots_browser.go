//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/botbrowser"
	"kong/internal/pathfmt"
)

// Bots use websites in the browser of this computer, through the browser tool:
// in the user's Keel, or in a browser Kong starts for them. Package botbrowser
// runs it. This file is what a bot does there;
// what the user is asked to do there is in bots_handover.go.

const (
	botBrowserDir      = "bot-browser"
	botBrowserProfile  = "browser"
	botDownloadsFolder = "Downloads"

	// botBrowserInstallWait is how long a bot waits for the first download of
	// the browser before it hears that it goes on in the background.
	botBrowserInstallWait = 90 * time.Second
	// botScreenNews gathers changes of a screen before the apps hear of them.
	botScreenNews = 150 * time.Millisecond

	// userHasBrowser is what a step hears while the user is in control.
	userHasBrowser = "The user has taken over your browser. Do everything that does not need it, then end your turn. They tell you when they are done."
)

// botBrowserState is the browser with what Kong knows about it.
type botBrowserState struct {
	engine *botbrowser.Browser

	mu       sync.Mutex
	news     map[string]*time.Timer // by session: a change the apps hear of soon
	install  chan struct{}          // closed when the running download ended
	done     int64
	total    int64
	problem  string
	checking bool
}

// openBotBrowser prepares the browser without starting it. exe is the one to
// use instead of the computer's, with args, for tests. Only the user's own
// Kong works in the user's Keel, and never one with another state folder.
func (s *Service) openBotBrowser(exe string, args ...string) {
	m := s.bots
	st := &botBrowserState{news: map[string]*time.Timer{}}
	m.browser = st
	if m.files.root == "" {
		return
	}
	var keel *botbrowser.Keel
	if exe == "" && !pathfmt.IsIsolatedStateDir(s.stateDir) {
		keel = botbrowser.UsersKeel()
	}
	st.engine = botbrowser.New(botbrowser.Options{
		Keel:       keel,
		Name:       s.botScreenName,
		Returned:   s.botScreenReturned,
		Ended:      s.botScreenEnded,
		ToolDir:    filepath.Join(filepath.Dir(codexManagedRootDir(s.stateDir)), botBrowserDir),
		ProfileDir: filepath.Join(m.files.root, botBrowserProfile),
		FilesDir:   filepath.Join(m.files.root, agentproto.BotWorkspaceDir, botDownloadsFolder),
		Client:     s.httpClientOrDefault(),
		Language:   s.currentLocale,
		Changed:    s.botScreenChanged,
		Exe:        exe,
		Args:       args,
	})
}

// botScreenName is what the Space of a session is called in Keel.
func (s *Service) botScreenName(sessionID string) string {
	sess, ok := s.botSession(context.Background(), sessionID)
	if !ok {
		return ""
	}
	b, ok := s.Bot(sess.BotID)
	if !ok {
		return ""
	}
	name := b.Name
	if b.ChatSessionID != sessionID && sess.Title != "" {
		name += ": " + sess.Title
	}
	return agentproto.TruncateRunes(name, 60)
}

// botScreenReturned lets the bot go on when the user gave its page back in
// the browser itself rather than in Kong.
func (s *Service) botScreenReturned(sessionID string) {
	if s.bots.ctx.Err() != nil {
		return
	}
	s.bots.wg.Add(1)
	go func() {
		defer s.bots.wg.Done()
		s.handoverDone(s.bots.ctx, sessionID)
	}()
}

// botScreenEnded stops a bot when the user ended its work in the browser
// itself, as the stop button of the chat does.
func (s *Service) botScreenEnded(sessionID string) {
	if s.bots.ctx.Err() != nil {
		return
	}
	s.bots.wg.Add(1)
	go func() {
		defer s.bots.wg.Done()
		s.closeHandovers(sessionID)
		_ = s.InterruptTurn(s.bots.ctx, sessionID)
	}()
}

func (st *botBrowserState) close() {
	if st == nil {
		return
	}
	st.mu.Lock()
	for id, t := range st.news {
		t.Stop()
		delete(st.news, id)
	}
	st.mu.Unlock()
	if st.engine != nil {
		st.engine.Close()
	}
}

// readyBotBrowser installs the browser the first time it is needed, and keeps
// it up to date afterwards.
func (s *Service) readyBotBrowser(ctx context.Context) error {
	st := s.bots.browser
	if st == nil || st.engine == nil {
		return errors.New("bots need a state folder")
	}
	if st.engine.Installed() {
		s.updateBotBrowser()
		return nil
	}
	st.mu.Lock()
	if st.install == nil {
		st.install, st.problem, st.done, st.total = make(chan struct{}), "", 0, 0
		s.bots.wg.Add(1)
		go s.installBotBrowser(st.install)
	}
	wait := st.install
	st.mu.Unlock()
	select {
	case <-wait:
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(botBrowserInstallWait):
		st.mu.Lock()
		defer st.mu.Unlock()
		return fmt.Errorf("your browser is being installed for the first time (%d of %d MB). Do something else and try again in a minute, or tell the user", st.done>>20, st.total>>20)
	}
	if st.engine.Installed() {
		return nil
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return errors.New("the browser could not be installed: " + st.problem)
}

func (s *Service) installBotBrowser(done chan struct{}) {
	defer s.bots.wg.Done()
	st := s.bots.browser
	s.notifyBotScreen(agentproto.BotScreen{})
	last := time.Now()
	err := st.engine.Install(s.bots.ctx, func(now, total int64) {
		st.mu.Lock()
		st.done, st.total = now, total
		st.mu.Unlock()
		if time.Since(last) > time.Second {
			last = time.Now()
			s.notifyBotScreen(agentproto.BotScreen{})
		}
	})
	st.mu.Lock()
	if err != nil {
		st.problem = err.Error()
	}
	st.install, st.total = nil, 0
	st.mu.Unlock()
	close(done)
	if err != nil {
		s.diagEvent("agent", "bots.browser_install_failed", map[string]any{"error": err.Error()})
	}
	s.notifyBotScreen(agentproto.BotScreen{})
}

// updateBotBrowser looks for a newer browser in the background. The engine
// does so once a day, and uses the new one from its next start on.
func (s *Service) updateBotBrowser() {
	st := s.bots.browser
	st.mu.Lock()
	busy := st.checking
	st.checking = true
	st.mu.Unlock()
	if busy {
		return
	}
	s.bots.wg.Add(1)
	go func() {
		defer s.bots.wg.Done()
		if err := st.engine.Update(s.bots.ctx); err != nil && s.bots.ctx.Err() == nil {
			s.diagEvent("agent", "bots.browser_update_failed", map[string]any{"error": err.Error()})
		}
		st.mu.Lock()
		st.checking = false
		st.mu.Unlock()
	}()
}

type browserArgs struct {
	Action    string   `json:"action"`
	Address   string   `json:"address"`
	NewTab    bool     `json:"new_tab"`
	Ref       string   `json:"ref"`
	X         *float64 `json:"x"`
	Y         *float64 `json:"y"`
	Text      string   `json:"text"`
	Add       bool     `json:"add"`
	Submit    bool     `json:"submit"`
	Options   []string `json:"options"`
	Key       string   `json:"key"`
	Times     int      `json:"times"`
	Direction string   `json:"direction"`
	Files     []string `json:"files"`
	Yes       bool     `json:"yes"`
	Tab       int      `json:"tab"`
	Seconds   int      `json:"seconds"`
	Find      string   `json:"find"`
	Links     bool     `json:"links"`
	Picture   bool     `json:"picture"`
	Offset    int      `json:"offset"`
	Reason    string   `json:"reason"`
}

func parseBrowserArgs(raw json.RawMessage) (browserArgs, error) {
	var in browserArgs
	if err := json.Unmarshal(raw, &in); err != nil {
		return in, &agentproto.BotInvalidError{Field: "args", Reason: err.Error()}
	}
	in.Action = strings.TrimSpace(in.Action)
	return in, nil
}

// HandleBrowser does one step in the bot's browser and returns what the page
// says afterwards.
func (s *Service) HandleBrowser(ctx context.Context, sessionID string, raw json.RawMessage) (json.RawMessage, error) {
	if _, err := s.botOfSession(ctx, sessionID, "browser"); err != nil {
		return nil, err
	}
	in, err := parseBrowserArgs(raw)
	if err != nil {
		return nil, err
	}
	if err := s.readyBotBrowser(ctx); err != nil {
		return nil, err
	}
	scr := s.bots.browser.engine.Screen(sessionID)
	var res botbrowser.Result
	switch in.Action {
	case "open":
		res, err = scr.Open(ctx, in.Address, in.NewTab)
	case "look":
		res, err = scr.Look(ctx, botbrowser.Look{Ref: in.Ref, Find: in.Find, Links: in.Links, Picture: in.Picture})
	case "read":
		res, err = scr.Read(ctx, in.Offset)
	default:
		step := botbrowser.Step{
			Do: in.Action, Ref: in.Ref, X: in.X, Y: in.Y, Text: in.Text, Add: in.Add, Submit: in.Submit, Pick: in.Options, Key: in.Key,
			Times: in.Times, Dir: in.Direction, Tab: in.Tab, Yes: in.Yes, Wait: time.Duration(in.Seconds) * time.Second,
		}
		if in.Action == "upload" {
			if step.Files, err = s.botUploads(ctx, sessionID, in.Files); err != nil {
				return nil, err
			}
		}
		res, err = scr.Do(ctx, step)
	}
	if err != nil {
		msg := err.Error()
		if errors.Is(err, botbrowser.ErrUserHasIt) {
			msg = userHasBrowser
		}
		if note := strings.TrimSpace(res.Text); note != "" {
			msg += "\n" + note
		}
		return nil, errors.New(msg)
	}
	out := map[string]any{"text": res.Text}
	if len(res.Picture) > 0 {
		out["picture"] = base64.StdEncoding.EncodeToString(res.Picture)
	}
	files := slices.DeleteFunc(scr.TakeFiles(), func(f string) bool { return !strings.Contains(res.Text, f) })
	if len(files) > 0 && callFromElsewhere(ctx) != nil {
		out["files"] = files
	}
	return json.Marshal(out)
}

// botUploads resolves the files a bot gives to a page.
func (s *Service) botUploads(ctx context.Context, sessionID string, files []string) ([]string, error) {
	folder, err := s.botWorkFolder(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(files))
	for _, f := range files {
		path := strings.TrimSpace(f)
		if !filepath.IsAbs(path) {
			path = filepath.Join(folder, path)
		}
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
			return nil, &agentproto.BotInvalidError{Field: "files", Reason: "there is no file " + path}
		}
		out = append(out, path)
	}
	return out, nil
}

// BotScreens lists what a bot has open in its browser, the last used first.
func (s *Service) BotScreens(botID string) agentproto.BotScreensResult {
	out := agentproto.BotScreensResult{Screens: []agentproto.BotScreen{}}
	st := s.bots.browser
	if st == nil || st.engine == nil {
		return out
	}
	for _, id := range st.engine.ScreenIDs() {
		if scr, ok := s.botScreen(id); ok && scr.Open && scr.BotID == botID {
			out.Screens = append(out.Screens, scr)
		}
	}
	slices.SortStableFunc(out.Screens, func(a, b agentproto.BotScreen) int { return int(min(max(b.LastUsedMs-a.LastUsedMs, -1), 1)) })
	return out
}

func (s *Service) botScreen(sessionID string) (agentproto.BotScreen, bool) {
	out := agentproto.BotScreen{SessionID: sessionID}
	if sess, ok := s.botSession(context.Background(), sessionID); ok {
		out.BotID = sess.BotID
	}
	scr, ok := s.bots.browser.engine.Find(sessionID)
	if !ok {
		return out, false
	}
	st := scr.State()
	out.Open, out.URL, out.Title, out.Loading, out.User, out.LastUsedMs = st.Open, st.URL, st.Title, st.Loading, st.User, st.Used.UnixMilli()
	for _, t := range st.Tabs {
		out.Tabs = append(out.Tabs, agentproto.BotScreenTab(t))
	}
	out.Browser, out.Elsewhere = s.bots.browser.engine.Name(), st.Away
	if st.Dialog != nil {
		out.Question, out.Prompts = st.Dialog.Text, st.Dialog.Kind == "prompt"
	}
	out.Ask = s.openHandover(sessionID)
	return out, true
}

// openBotScreen returns the screen of a bot's session, for the user.
func (s *Service) openBotScreen(ctx context.Context, sessionID string) (*botbrowser.Screen, error) {
	if _, err := s.botOfSession(ctx, sessionID, "browser"); err != nil {
		return nil, err
	}
	if st := s.bots.browser; st != nil && st.engine != nil {
		if scr, ok := st.engine.Find(sessionID); ok {
			return scr, nil
		}
	}
	return nil, &agentproto.BotInvalidError{Field: "session_id", Reason: "nothing is open there"}
}

// maxBotFrameWait keeps a wait for a picture below the deadline of its call.
const maxBotFrameWait = 8 * time.Second

// BotScreenFrame returns the newest picture of a screen.
func (s *Service) BotScreenFrame(ctx context.Context, in agentproto.BotScreenFrameInput) (agentproto.BotScreenFrame, error) {
	out := agentproto.BotScreenFrame{Width: botbrowser.ScreenWidth, Height: botbrowser.ScreenHeight}
	scr, err := s.openBotScreen(ctx, in.SessionID)
	if err != nil {
		return out, err
	}
	wait := min(time.Duration(max(in.WaitMs, 0))*time.Millisecond, maxBotFrameWait)
	f, err := scr.Frame(ctx, botbrowser.Watch{Who: in.Viewer, After: in.After, Wait: wait})
	out.Screen, _ = s.botScreen(in.SessionID)
	if at := scr.Pointer(); at.On {
		out.Pointer = &agentproto.BotPointer{X: at.X, Y: at.Y, Clicks: at.Clicks}
	}
	if err != nil {
		// Without a page there is no picture, and the state says so.
		return out, ctx.Err()
	}
	out.JPEG, out.Seq, out.Turn, out.HeldMs = f.JPEG, f.Seq, f.Turn, int(f.Held.Milliseconds())
	return out, nil
}

// TakeBotScreen gives a screen to the user. When they give it back, the bot
// that asked for their help goes on.
func (s *Service) TakeBotScreen(ctx context.Context, in agentproto.BotScreenTakeInput) error {
	if in.Decline {
		s.closeHandovers(in.SessionID)
		return nil
	}
	scr, err := s.openBotScreen(ctx, in.SessionID)
	if err != nil {
		return err
	}
	if err := scr.Take(ctx, in.User); err != nil {
		return err
	}
	if !in.User {
		s.handoverDone(ctx, in.SessionID)
	}
	return nil
}

// maxBotScreenEvents caps what one call brings.
const maxBotScreenEvents = 200

// UseBotScreen does what the user did on a screen they took over.
func (s *Service) UseBotScreen(ctx context.Context, in agentproto.BotScreenInput) (agentproto.BotScreenInputResult, error) {
	var out agentproto.BotScreenInputResult
	scr, err := s.openBotScreen(ctx, in.SessionID)
	if err != nil {
		return out, err
	}
	if len(in.Events) > maxBotScreenEvents {
		return out, &agentproto.BotInvalidError{Field: "events", Reason: "too many at once"}
	}
	err = scr.InTurn(ctx, in.Series, in.Turn, func() error {
		for _, e := range in.Events {
			do := e.Do
			if do == "answer" {
				do = "dialog"
			}
			err := scr.User(ctx, botbrowser.Input{
				Do: do, X: e.X, Y: e.Y, DX: e.DX, DY: e.DY, Button: e.Button, Clicks: e.Clicks, Text: e.Text, Tab: e.Tab, Yes: e.Yes,
				Mods: botbrowser.Mods(e.Alt, e.Ctrl, e.Meta, e.Shift),
			})
			if err != nil {
				return err
			}
		}
		if slices.ContainsFunc(in.Events, func(e agentproto.BotScreenEvent) bool { return e.Do == "up" }) {
			out.Typing, _ = scr.Typing(ctx)
		}
		if in.Copy {
			out.Copied, _ = scr.Selected(ctx)
		}
		return nil
	})
	if err != nil {
		return out, &agentproto.BotInvalidError{Field: "events", Reason: err.Error()}
	}
	return out, nil
}

// botScreenChanged tells the apps about a screen, a moment later and once.
func (s *Service) botScreenChanged(sessionID string) {
	st := s.bots.browser
	if st == nil {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.news[sessionID] != nil || s.bots.ctx.Err() != nil {
		return
	}
	st.news[sessionID] = time.AfterFunc(botScreenNews, func() {
		st.mu.Lock()
		delete(st.news, sessionID)
		st.mu.Unlock()
		scr, _ := s.botScreen(sessionID)
		s.notifyBotScreen(scr)
	})
}

func (s *Service) notifyBotScreen(scr agentproto.BotScreen) {
	if send := s.callbacks.onBotScreen; send != nil && s.bots.ctx.Err() == nil {
		send(scr)
	}
}

// closeBotScreen ends what a deleted session had open.
func (s *Service) closeBotScreen(sessionID string) {
	if s.bots == nil || s.bots.browser == nil || s.bots.browser.engine == nil {
		return
	}
	if scr, ok := s.bots.browser.engine.Find(sessionID); ok {
		go scr.CloseAll()
	}
}

// BotComputer says what this computer keeps for bots.
func (s *Service) BotComputer() agentproto.BotComputer {
	out := agentproto.BotComputer{BotComputerAccess: s.BotComputerAccess()}
	st := s.bots.browser
	if st == nil || st.engine == nil {
		return out
	}
	b := st.engine.Status()
	out.Browser, out.BrowserShared, out.Running, out.BrowserBytes = b.Name, b.Shared, b.Running, b.Bytes
	if dir, err := s.bots.files.ensureWorkspace(); err == nil {
		out.Folder, out.FolderBytes = dir, folderBytes(dir)
	}
	st.mu.Lock()
	out.InstallDone, out.InstallTotal, out.InstallProblem = st.done, st.total, st.problem
	st.mu.Unlock()
	return out
}

func folderBytes(dir string) (n int64) {
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

// ResetBotComputer signs the browser out everywhere, or empties the folder
// all bots share.
func (s *Service) ResetBotComputer(in agentproto.BotComputerResetInput) error {
	st := s.bots.browser
	if st == nil || st.engine == nil {
		return errors.New("bots need a state folder")
	}
	if in.Browser {
		if err := st.engine.Reset(); err != nil {
			return err
		}
	}
	if in.Folder {
		dir, err := s.bots.files.ensureWorkspace()
		if err != nil {
			return err
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

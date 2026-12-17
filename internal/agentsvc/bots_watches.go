//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// A watch trigger compares a web page's text or a command's output with what
// it last saw, on its own pace and without a model. Only a change starts the
// routine.

const (
	botWatchTimeout = 60 * time.Second
	// maxBotWatchRead caps what one check reads, and maxBotWatchText what it keeps to compare.
	maxBotWatchRead = 4 << 20
	maxBotWatchText = 64 * 1024
	// maxBotWatchLines caps the changed lines a run is told about, on each side.
	maxBotWatchLines = 40
	// botWatchFailsShown is how many checks in a row fail before the routine shows it.
	botWatchFailsShown = 3
)

// botWatchState is what a watch trigger last saw.
type botWatchState struct {
	Text   string `json:"text"`
	NextMs int64  `json:"next_ms"`
	Fails  int    `json:"fails,omitempty"`
	Error  string `json:"error,omitempty"`
}

func newBotWatchState(text string, now time.Time, t agentproto.BotTrigger) *botWatchState {
	return &botWatchState{Text: text, NextMs: now.Add(time.Duration(t.EveryMinutes) * time.Minute).UnixMilli()}
}

// checkDueBotWatches starts a check of every watch that is due. Each runs on
// its own, so a slow page holds up nothing else.
func (s *Service) checkDueBotWatches(now time.Time) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, r := range m.routines {
		if !r.Routine.Enabled {
			continue
		}
		for _, t := range r.Routine.Triggers {
			st := r.Watches[t.ID]
			key := id + "/" + t.ID
			if st == nil || st.NextMs > now.UnixMilli() || m.engine.checking[key] {
				continue
			}
			if m.engine.checking == nil {
				m.engine.checking = map[string]bool{}
			}
			m.engine.checking[key] = true
			m.wg.Add(1)
			go func() {
				defer m.wg.Done()
				s.checkBotWatch(id, t)
				m.mu.Lock()
				delete(m.engine.checking, key)
				m.mu.Unlock()
			}()
		}
	}
}

func (s *Service) checkBotWatch(routineID string, t agentproto.BotTrigger) {
	text, err := s.readBotWatch(s.bots.ctx, t)
	m := s.bots
	m.mu.Lock()
	r := m.routines[routineID]
	if r == nil || r.Watches[t.ID] == nil || m.closed {
		m.mu.Unlock()
		return
	}
	st := r.Watches[t.ID]
	st.NextMs = newBotWatchState("", s.currentTime(), t).NextMs
	before, changed, failing := st.Text, false, st.Fails >= botWatchFailsShown
	if err != nil {
		st.Fails++
		st.Error = agentproto.TruncateRunes(firstLine(err.Error()), botChangeDetailRunes)
	} else {
		changed = text != st.Text
		st.Text, st.Fails, st.Error = text, 0, ""
	}
	if err != nil || changed || failing {
		s.saveBotRoutineLocked(r)
	}
	failsNow := st.Fails >= botWatchFailsShown
	m.mu.Unlock()
	if failing != failsNow {
		s.notifyBotsChanged()
	}
	if !changed {
		return
	}
	added, removed := diffBotWatchLines(before, text)
	if !s.passesBotFilter(t.Filter, map[string]any{"watched": watchedName(t), "new": added, "gone": removed}) {
		return
	}
	_ = s.startBotRun(routineID, botRunCause{kind: agentproto.BotTriggerWatch, text: describeBotWatchChange(t, added, removed), outside: true})
}

// readBotWatch returns the text a watch compares now.
func (s *Service) readBotWatch(ctx context.Context, t agentproto.BotTrigger) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, botWatchTimeout)
	defer cancel()
	var text string
	var err error
	if t.App != "" {
		text, err = s.askBotWatchApp(ctx, t)
	} else if t.InBrowser {
		if err = s.readyBotBrowser(ctx); err == nil {
			text, err = s.bots.browser.engine.Glance(ctx, t.URL)
		}
	} else if t.URL != "" {
		text, err = fetchBotWatchPage(ctx, t.URL)
	} else {
		text, err = s.runBotWatchCommand(ctx, t.Command)
	}
	if err != nil {
		return "", err
	}
	if t.Pattern != "" {
		re, err := regexp.Compile(t.Pattern)
		if err != nil {
			return "", err
		}
		text = strings.Join(re.FindAllString(text, -1), "\n")
	}
	lines := strings.Split(text, "\n")
	kept := lines[:0]
	for _, line := range lines {
		if line = strings.Join(strings.Fields(line), " "); line != "" {
			kept = append(kept, line)
		}
	}
	return agentproto.TruncateUTF8Bytes(strings.Join(kept, "\n"), maxBotWatchText), nil
}

// askBotWatchApp reads an app's answer for a watch. Each check runs
// unattended, so only a tool that reads will do.
func (s *Service) askBotWatchApp(ctx context.Context, t agentproto.BotTrigger) (string, error) {
	apps, err := s.bots.apps.List()
	if err != nil {
		return "", err
	}
	a, ok := agentproto.FindBotApp(apps, t.App)
	if !ok {
		return "", fmt.Errorf("%s is not among the apps", t.App)
	}
	acc, err := accountByLabel(a, t.AppAccount)
	if err != nil {
		return "", err
	}
	info, err := s.bots.apps.Tool(ctx, a.ID, acc, t.AppTool)
	if err != nil {
		return "", err
	}
	if !info.SaysReads {
		return "", fmt.Errorf("%s changes things, so it cannot be watched", t.AppTool)
	}
	out, err := s.bots.apps.Call(ctx, "", a.ID, acc, t.AppTool, t.AppInput)
	if err != nil {
		return "", err
	}
	if out.Error {
		return "", errors.New(firstNonEmptyString(firstLine(out.Text), a.Name+" did not answer"))
	}
	return indentJSON(out.Text), nil
}

// indentJSON puts each value of a JSON answer on its own line, so a change
// names the value and not the whole answer.
func indentJSON(text string) string {
	var b bytes.Buffer
	if json.Indent(&b, []byte(text), "", " ") != nil {
		return text
	}
	return b.String()
}

// botShell prepares a shell command of a bot in the folder all bots share.
func (s *Service) botShell(ctx context.Context, command string) (*exec.Cmd, error) {
	name, args := "/bin/sh", []string{"-c", command}
	if runtime.GOOS == "windows" {
		name, args = firstNonEmptyString(os.Getenv("COMSPEC"), "cmd.exe"), []string{"/d", "/s", "/c", command}
	}
	cmd := exec.CommandContext(ctx, name, args...)
	hideCmdWindow(cmd)
	dir, err := s.bots.files.ensureWorkspace()
	if err != nil {
		return nil, err
	}
	cmd.Dir = dir
	cmd.Env, _ = s.buildBaseEnvironment(ctx)
	cmd.WaitDelay = 2 * time.Second
	return cmd, nil
}

func (s *Service) runBotWatchCommand(ctx context.Context, command string) (string, error) {
	// A watch runs without a reviewer, so where bots may change nothing only a
	// command that looks runs, however its routine was saved.
	if s.BotComputerAccess().Access == agentproto.BotsNever && !lineReads(command) {
		return "", errors.New("Bots may not change anything on this computer, so this command does not run. Watch with a command that only reads")
	}
	cmd, err := s.botShell(ctx, command)
	if err != nil {
		return "", err
	}
	var out, errOut limitedBotOutput
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("the command took longer than %s", botWatchTimeout)
		}
		if msg := firstLine(errOut.String()); msg != "" {
			return "", fmt.Errorf("%s (%w)", msg, err)
		}
		return "", err
	}
	return out.String(), nil
}

// limitedBotOutput keeps the first maxBotWatchRead bytes of a command's output.
type limitedBotOutput struct{ bytes.Buffer }

func (b *limitedBotOutput) Write(p []byte) (int, error) {
	if room := maxBotWatchRead - b.Len(); room > 0 {
		b.Buffer.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func fetchBotWatchPage(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	// Some sites answer only what looks like a browser.
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Kong)")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/json,text/plain;q=0.9,*/*;q=0.5")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the page answered %s", resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBotWatchRead))
	if err != nil {
		return "", err
	}
	if bytes.IndexByte(raw, 0) >= 0 {
		return "", errors.New("the address is a file, not a page")
	}
	if !strings.Contains(resp.Header.Get("Content-Type"), "html") {
		return string(raw), nil
	}
	return botPageText(raw)
}

// botPageText is the text a reader sees on a page, one block to a line.
func botPageText(raw []byte) (string, error) {
	root, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	var sb strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			sb.WriteString(n.Data)
			return
		}
		block := false
		switch n.DataAtom {
		case atom.Script, atom.Style, atom.Noscript, atom.Template, atom.Svg, atom.Head:
			return
		case atom.A, atom.Span, atom.B, atom.I, atom.Em, atom.Strong, atom.Code, atom.Small, atom.Sup, atom.Sub, atom.Time, atom.Label:
		default:
			block = n.Type == html.ElementNode
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if block {
			sb.WriteString("\n")
		} else {
			sb.WriteString(" ")
		}
	}
	walk(root)
	return sb.String(), nil
}

// diffBotWatchLines lists the lines that are new and those that are gone.
func diffBotWatchLines(before, after string) (added, removed []string) {
	count := func(text string) map[string]int {
		out := map[string]int{}
		for _, line := range strings.Split(text, "\n") {
			if line != "" {
				out[line]++
			}
		}
		return out
	}
	pick := func(text string, other map[string]int) []string {
		var out []string
		for _, line := range strings.Split(text, "\n") {
			if line == "" {
				continue
			}
			if other[line] > 0 {
				other[line]--
			} else if len(out) < maxBotWatchLines {
				out = append(out, agentproto.TruncateRunes(line, botChangeDetailRunes))
			}
		}
		return out
	}
	return pick(after, count(before)), pick(before, count(after))
}

// watchedName says what a watch looks at.
func watchedName(t agentproto.BotTrigger) string {
	if t.App != "" {
		return t.App + ": " + t.AppTool
	}
	return t.URL + t.Command
}

func describeBotWatchChange(t agentproto.BotTrigger, added, removed []string) string {
	var sb strings.Builder
	if t.App != "" {
		fmt.Fprintf(&sb, "What %s answers to %s changed.", t.App, t.AppTool)
	} else if t.URL != "" {
		fmt.Fprintf(&sb, "The page %s changed.", t.URL)
	} else {
		fmt.Fprintf(&sb, "The output of `%s` changed.", t.Command)
	}
	list := func(title string, lines []string) {
		if len(lines) > 0 {
			sb.WriteString("\n  " + title + "\n    " + strings.Join(lines, "\n    "))
		}
	}
	list("New:", added)
	list("Gone:", removed)
	if len(added)+len(removed) == 0 {
		sb.WriteString("\n  The same lines are in another order.")
	}
	if t.Filter != "" {
		fmt.Fprintf(&sb, "\n  The trigger only wants: %s. If this is not that, end quietly.", t.Filter)
	}
	return sb.String()
}

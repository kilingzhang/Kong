//go:build !ios && !android

package agentsvc

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"kong/internal/agentproto"

	"pgregory.net/rapid"
)

// Covers a73d7707: the setup script runner reads raw PTY bytes and must strip
// APC / DCS / PM / SOS string escapes in addition to CSI and OSC.

// genPrintableText produces text free of control bytes and of ESC, so it is a
// fixed point of terminal stripping.
func genPrintableText() *rapid.Generator[string] {
	return rapid.StringMatching(`[ -~\x{a1}-\x{ff}\x{4e00}-\x{4e40}]{0,24}`)
}

// genTerminalEscape produces one complete, well-formed terminal escape sequence
// of a kind a shell prompt or a terminal-aware tool emits.
func genTerminalEscape() *rapid.Generator[string] {
	params := rapid.StringMatching(`[0-9;?]{0,8}`)
	body := rapid.StringMatching(`[a-zA-Z0-9=,;:/+. -]{0,16}`)
	return rapid.OneOf(
		// CSI: ESC [ params final
		rapid.Custom(func(t *rapid.T) string {
			return "\x1b[" + params.Draw(t, "csiParams") + string(rapid.RuneFrom([]rune("mKHJhlABCDfsu")).Draw(t, "csiFinal"))
		}),
		// OSC terminated by BEL or by ST
		rapid.Custom(func(t *rapid.T) string {
			term := rapid.SampledFrom([]string{"\x07", "\x1b\\"}).Draw(t, "oscTerm")
			return "\x1b]" + body.Draw(t, "oscBody") + term
		}),
		// APC (kitty graphics), DCS (XTGETTCAP replies), PM, SOS: terminated by ST
		rapid.Custom(func(t *rapid.T) string {
			intro := rapid.SampledFrom([]string{"_", "P", "^", "X"}).Draw(t, "stringIntro")
			return "\x1b" + intro + body.Draw(t, "stringBody") + "\x1b\\"
		}),
		// Two-byte escapes such as ESC = and ESC >
		rapid.SampledFrom([]string{"\x1b=", "\x1b>", "\x1b7", "\x1b8", "\x1b(B"}),
	)
}

// TestProp_StripTerminalControlRemovesWholeEscapes: interleaving complete escape
// sequences between printable chunks never changes the stripped text, so a
// sentinel line survives whatever the shell decorates it with.
func TestProp_StripTerminalControlRemovesWholeEscapes(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(1, 6).Draw(t, "chunks")
		var raw, want strings.Builder
		for i := 0; i < n; i++ {
			raw.WriteString(genTerminalEscape().Draw(t, "esc"))
			chunk := genPrintableText().Draw(t, "text")
			raw.WriteString(chunk)
			want.WriteString(chunk)
		}
		raw.WriteString(genTerminalEscape().Draw(t, "trailingEsc"))
		if got := StripTerminalControl(raw.String()); got != want.String() {
			t.Fatalf("StripTerminalControl(%q) = %q, want %q", raw.String(), got, want.String())
		}
	})
}

// TestProp_StripTerminalControlOutputIsClean: for arbitrary bytes the output
// holds no ESC and no ASCII control byte except tab, and stripping is idempotent.
func TestProp_StripTerminalControlOutputIsClean(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		in := string(rapid.SliceOfN(rapid.Byte(), 0, 96).Draw(t, "raw"))
		assertStrippedClean(t, in)
	})
}

func assertStrippedClean(t interface{ Fatalf(string, ...any) }, in string) {
	out := StripTerminalControl(in)
	for i := 0; i < len(out); i++ {
		if c := out[i]; (c < 0x20 && c != '\t') || c == 0x7f {
			t.Fatalf("StripTerminalControl(%q) kept control byte %#x in %q", in, c, out)
		}
	}
	if again := StripTerminalControl(out); again != out {
		t.Fatalf("StripTerminalControl is not idempotent: %q -> %q -> %q", in, out, again)
	}
	if len(out) > len(in) {
		t.Fatalf("StripTerminalControl grew its input: %q -> %q", in, out)
	}
}

func FuzzStripTerminalControl(f *testing.F) {
	f.Add("\x1b_Ga=d,d=A,q=2\x1b\\\x1b[32m[setup] ok\x1b[0m\x1bP+q544e\x1b\\")
	f.Add("plain line")
	f.Add("\x1b]0;title\x07done")
	f.Add("\x1b[")
	f.Add("\x1bP unterminated")
	f.Fuzz(func(t *testing.T, in string) {
		assertStrippedClean(t, in)
	})
}

type propSetupPTY struct {
	mu       sync.Mutex
	onOutput func([]byte)
	written  []byte
	closed   []string
	detached []string
}

func (p *propSetupPTY) CreateAndBind(_, _, _, _ string, _ map[string]string, onOutput func([]byte)) error {
	p.mu.Lock()
	p.onOutput = onOutput
	p.mu.Unlock()
	return nil
}

func (p *propSetupPTY) Write(_ string, data []byte) error {
	p.mu.Lock()
	p.written = append(p.written, data...)
	p.mu.Unlock()
	return nil
}

func (p *propSetupPTY) Close(id string) {
	p.mu.Lock()
	p.closed = append(p.closed, id)
	p.mu.Unlock()
}

func (p *propSetupPTY) DetachOutput(id string) {
	p.mu.Lock()
	p.detached = append(p.detached, id)
	p.mu.Unlock()
}

var propSetupSentinelRE = regexp.MustCompile(regexp.QuoteMeta(setupCompletionSentinelPrefix) + `_[0-9a-f]+`)

// splitAt cuts data at the given sorted offsets.
func splitAt(data []byte, cuts []int) [][]byte {
	var out [][]byte
	prev := 0
	for _, c := range cuts {
		if c <= prev || c >= len(data) {
			continue
		}
		out = append(out, data[prev:c])
		prev = c
	}
	return append(out, data[prev:])
}

type setupRunResult struct {
	lines    []string
	exitCode *int
	detached int
}

// setupOutputLine is one line of script output: a terminal escape followed by
// the visible text the user should see.
type setupOutputLine struct {
	esc  string
	text string
}

func runSetupScriptWithChunks(t *rapid.T, lines []setupOutputLine, exitCode int, cutSeed []int) setupRunResult {
	pty := &propSetupPTY{}
	runner := NewWorktreeSetupScriptRunner(pty)
	var got []string
	run, err := runner.Start(context.Background(), WorktreeSetupScriptInput{
		SessionID:    "sess-setup",
		WorktreePath: "/work",
		Script:       agentproto.ProjectScript{Name: "setup", Command: "make setup"},
		OnOutputLine: func(line string) { got = append(got, line) },
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	marker := propSetupSentinelRE.FindString(string(pty.written))
	if marker == "" {
		t.Fatalf("wrapper command carries no sentinel: %q", pty.written)
	}
	var stream strings.Builder
	for _, ln := range lines {
		stream.WriteString(ln.esc)
		stream.WriteString(ln.text)
		stream.WriteString("\r\n")
	}
	stream.WriteString("\x1b_Gi=1\x1b\\" + marker + ":" + strconv.Itoa(exitCode) + "\x1b[0m\r\n")
	data := []byte(stream.String())
	cuts := make([]int, 0, len(cutSeed))
	for _, c := range cutSeed {
		if len(data) > 0 {
			cuts = append(cuts, c%len(data))
		}
	}
	sortInts(cuts)
	for _, chunk := range splitAt(data, cuts) {
		pty.onOutput(chunk)
	}
	select {
	case done, ok := <-run.Done:
		if !ok {
			t.Fatalf("Done closed without a completion")
		}
		if _, more := <-run.Done; more {
			t.Fatalf("Done delivered a second completion")
		}
		return setupRunResult{lines: got, exitCode: done.ExitCode, detached: len(pty.detached)}
	case <-time.After(5 * time.Second):
		t.Fatalf("setup script never completed for stream %q", data)
		return setupRunResult{}
	}
}

func sortInts(v []int) {
	for i := 1; i < len(v); i++ {
		for j := i; j > 0 && v[j-1] > v[j]; j-- {
			v[j-1], v[j] = v[j], v[j-1]
		}
	}
}

// TestProp_SetupScriptRunnerIsChunkBoundaryIndependent: however the PTY byte
// stream is split into reads, the runner reports the same output lines and the
// same exit code as when it arrives in one piece, completes exactly once, and
// detaches its output hook exactly once.
func TestProp_SetupScriptRunnerIsChunkBoundaryIndependent(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		lineGen := rapid.Custom(func(t *rapid.T) setupOutputLine {
			return setupOutputLine{
				esc:  genTerminalEscape().Draw(t, "esc"),
				text: rapid.StringMatching(`[a-zA-Z0-9 ./:=-]{1,30}`).Draw(t, "text"),
			}
		})
		lines := rapid.SliceOfN(lineGen, 0, 6).Draw(t, "lines")
		exitCode := rapid.IntRange(-2, 255).Draw(t, "exitCode")
		cuts := rapid.SliceOfN(rapid.IntRange(0, 4096), 0, 12).Draw(t, "cuts")

		whole := runSetupScriptWithChunks(t, lines, exitCode, nil)
		split := runSetupScriptWithChunks(t, lines, exitCode, cuts)

		if whole.exitCode == nil || *whole.exitCode != exitCode {
			t.Fatalf("exit code = %v, want %d", whole.exitCode, exitCode)
		}
		if split.exitCode == nil || *split.exitCode != exitCode {
			t.Fatalf("chunked exit code = %v, want %d", split.exitCode, exitCode)
		}
		if strings.Join(whole.lines, "\n") != strings.Join(split.lines, "\n") {
			t.Fatalf("chunking changed output lines:\nwhole=%q\nsplit=%q", whole.lines, split.lines)
		}
		var want []string
		for _, ln := range lines {
			if clean := strings.TrimSpace(ln.text); clean != "" {
				want = append(want, clean)
			}
		}
		if strings.Join(whole.lines, "\n") != strings.Join(want, "\n") {
			t.Fatalf("output lines = %q, want %q", whole.lines, want)
		}
		if whole.detached != 1 || split.detached != 1 {
			t.Fatalf("DetachOutput calls = %d / %d, want exactly 1 each", whole.detached, split.detached)
		}
	})
}

// TestProp_SetupScriptCompletionReachesTheConsumer: the exit code a script
// reports must reach the reader of Done under every scheduling order, including
// the one where the runner's own context watchdog is already parked when the
// sentinel arrives. Regression for the watchdog receiving from Done itself and
// leaving the real reader a zero completion, which reported a successful setup
// script as failed.
func TestProp_SetupScriptCompletionReachesTheConsumer(t *testing.T) {
	for _, exitCode := range []int{0, 1, 2, 127, 255} {
		synctest.Test(t, func(t *testing.T) {
			pty := &propSetupPTY{}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			run, err := NewWorktreeSetupScriptRunner(pty).Start(ctx, WorktreeSetupScriptInput{
				SessionID:    "sess-setup",
				WorktreePath: "/work",
				Script:       agentproto.ProjectScript{Name: "setup", Command: "make setup"},
			})
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			// Every goroutine the runner started is now parked.
			synctest.Wait()
			marker := propSetupSentinelRE.FindString(string(pty.written))
			pty.onOutput([]byte(marker + ":" + strconv.Itoa(exitCode) + "\n"))
			done, ok := <-run.Done
			if !ok || done.ExitCode == nil || *done.ExitCode != exitCode {
				t.Fatalf("consumer received ok=%v exit=%v, want exit code %d", ok, done.ExitCode, exitCode)
			}
		})
	}
}

// TestProp_SetupScriptCancelCompletesWithoutExitCode: cancelling the launch
// context completes the run exactly once with an unknown exit code, and output
// that arrives afterwards cannot complete it a second time.
func TestProp_SetupScriptCancelCompletesWithoutExitCode(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pty := &propSetupPTY{}
		ctx, cancel := context.WithCancel(context.Background())
		run, err := NewWorktreeSetupScriptRunner(pty).Start(ctx, WorktreeSetupScriptInput{
			SessionID:    "sess-setup",
			WorktreePath: "/work",
			Script:       agentproto.ProjectScript{Name: "setup", Command: "make setup"},
		})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		cancel()
		synctest.Wait()
		marker := propSetupSentinelRE.FindString(string(pty.written))
		pty.onOutput([]byte(marker + ":0\n"))
		done, ok := <-run.Done
		if !ok || done.ExitCode != nil {
			t.Fatalf("cancelled run delivered ok=%v exit=%v, want a completion without an exit code", ok, done.ExitCode)
		}
		if _, more := <-run.Done; more {
			t.Fatalf("Done delivered a second completion after cancel")
		}
		if len(pty.detached) != 1 {
			t.Fatalf("DetachOutput calls = %d, want 1", len(pty.detached))
		}
	})
}

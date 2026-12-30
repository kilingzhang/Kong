package answerui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/childproc"
	"kong/internal/genui"
)

// PreviewArg is the argument that starts Kong's app as the headless renderer
// of one block: it reads a PreviewRequest on stdin, writes a PreviewResult
// on stdout and exits, opening no window.
const PreviewArg = "__preview-ui"

const (
	// DefaultPreviewWidth is a desktop answer's width; 393 is a phone's.
	DefaultPreviewWidth = 760
	// MinPreviewWidth and MaxPreviewWidth bound the width a preview draws at.
	MinPreviewWidth = 280
	MaxPreviewWidth = 1440
	// previewTimeout bounds the renderer: it starts the app's code and
	// draws a few frames.
	previewTimeout = 20 * time.Second
	// previewOutputBytes bounds what the renderer may answer with: a
	// screenshot of a tall block is a few hundred KiB.
	previewOutputBytes = 16 << 20
)

// PreviewRequest asks how a block looks: its source, the width of the answer
// it shows in, and the appearance.
type PreviewRequest struct {
	Source string `json:"source"`
	Width  int    `json:"width,omitempty"`
	Dark   bool   `json:"dark,omitempty"`
}

// PreviewResult is what a preview found: warnings to fix, the block's
// console, and a screenshot when Kong's app could draw it.
type PreviewResult struct {
	// Available tells that the block was drawn; without Kong's app on the
	// computer only the script ran, and Note says so.
	Available     bool     `json:"available"`
	Note          string   `json:"note,omitempty"`
	Width         int      `json:"width"`
	ContentHeight int      `json:"contentHeight,omitempty"`
	Warnings      []string `json:"warnings"`
	Console       []string `json:"console,omitempty"`
	ScreenshotB64 string   `json:"screenshotBase64,omitempty"`
}

// NormalizePreviewRequest takes the block's source with or without its
// fence, checks its size and clamps the width.
func NormalizePreviewRequest(req PreviewRequest) (PreviewRequest, error) {
	req.Source = unfence(req.Source)
	if strings.TrimSpace(req.Source) == "" {
		return PreviewRequest{}, errors.New("answerui: the block is empty")
	}
	if len(req.Source) > MaxSourceBytes {
		return PreviewRequest{}, ErrTooLarge
	}
	if req.Width <= 0 {
		req.Width = DefaultPreviewWidth
	}
	req.Width = max(MinPreviewWidth, min(MaxPreviewWidth, req.Width))
	return req, nil
}

// unfence drops a ```kong-ui fence around src, as an agent may pass the
// block as it wrote it in the answer.
func unfence(src string) string {
	t := strings.TrimSpace(src)
	if !strings.HasPrefix(t, "```") {
		return src
	}
	first, rest, ok := strings.Cut(t, "\n")
	if !ok || strings.TrimSpace(strings.TrimLeft(first, "`")) != Language {
		return src
	}
	rest = strings.TrimRight(rest, " \t\n")
	return strings.TrimSuffix(rest, "```")
}

// undefinedTag finds a capitalized name the script used but nothing
// declared, as a component Kong does not have.
var undefinedTag = regexp.MustCompile(`ReferenceError: ([A-Z][A-Za-z0-9]*) is not defined`)

// Check runs a block as the answer would, without drawing it, and returns
// what an agent should fix: a block that does not compile, a script that
// fails or runs out of time or memory, components Kong does not have,
// attributes a component ignores, and data components with nothing to
// draw. The console holds what the script logged.
func Check(src string) (warnings, console []string) {
	if _, err := Compile(src, false); err != nil {
		return []string{"The block does not compile: " + err.Error()}, nil
	}
	host := &checkHost{}
	s := NewSession(host, DefaultBudgets)
	defer s.Close()
	s.Update(src, false)
	snap := s.Snapshot()
	switch {
	case snap.Stopped:
		warnings = append(warnings, "The block stopped: its script used more than its time or memory budget.")
	case snap.Err != nil:
		if m := undefinedTag.FindStringSubmatch(snap.Err.Error()); m != nil {
			if _, ok := Lookup(m[1]); !ok {
				warnings = append(warnings, fmt.Sprintf("<%s> is not a Kong component; use the components the guidance lists.", m[1]))
				break
			}
		}
		warnings = append(warnings, "The script failed: "+snap.Err.Error())
	}
	if snap.Render != nil {
		if snap.Render.Truncated {
			warnings = append(warnings, fmt.Sprintf("The block renders more than %d components or nests deeper than %d; the rest is not shown.", MaxNodes, MaxDepth))
		}
		warnings = append(warnings, checkNodes(snap.Render.Nodes)...)
	} else if snap.Err == nil && !snap.Stopped {
		warnings = append(warnings, "The block renders nothing.")
	}
	return dedupe(warnings), host.lines()
}

func checkNodes(nodes []Node) []string {
	var out []string
	for i := range nodes {
		n := &nodes[i]
		if n.IsText() {
			continue
		}
		c, ok := Lookup(n.Type)
		if !ok {
			out = append(out, fmt.Sprintf("<%s> is not a Kong component and draws nothing.", n.Type))
			continue
		}
		for name := range n.Props {
			if name != "key" && !slices.Contains(c.Attrs, name) {
				out = append(out, fmt.Sprintf("<%s> has no attribute %q; it is ignored.", n.Type, name))
			}
		}
		if c.Kind == KindData && n.Block() == nil {
			out = append(out, fmt.Sprintf("<%s> has nothing to draw: check its attributes against the guidance.", n.Type))
		}
		if n.Type == "List" && n.String("variant") != "checklist" {
			if b := n.Block(); b != nil && slices.ContainsFunc(b.Items, func(it genui.UIBlockItem) bool { return it.Checked }) {
				out = append(out, "<List> shows checked only with variant=\"checklist\".")
			}
		}
		if n.Type == "Image" {
			if src := strings.TrimSpace(n.String("src")); !strings.HasPrefix(src, "https://") {
				out = append(out, fmt.Sprintf("<Image> needs an https src; %q does not load.", src))
			}
		}
		out = append(out, checkNodes(n.Children)...)
	}
	slices.Sort(out)
	return out
}

func dedupe(lines []string) []string {
	var out []string
	for _, l := range lines {
		if !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}

// checkHost keeps what a checked block logs; its timers never fire and its
// kong calls do nothing.
type checkHost struct {
	mu  sync.Mutex
	log []string
}

func (h *checkHost) Act(Action)                        {}
func (h *checkHost) Schedule(int, time.Duration, bool) {}
func (h *checkHost) Cancel(int)                        {}
func (h *checkHost) Log(level, text string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.log) < 20 {
		h.log = append(h.log, level+": "+text)
	}
}

func (h *checkHost) lines() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.log)
}

// RunPreviewSubprocess draws a block with Kong's app at appExe, started
// headless as `<appExe> __preview-ui`. Without the app, or when it fails,
// the block is only checked (Check) and the result says it was not drawn.
func RunPreviewSubprocess(ctx context.Context, appExe string, req PreviewRequest) (PreviewResult, error) {
	norm, err := NormalizePreviewRequest(req)
	if err != nil {
		return PreviewResult{}, err
	}
	checkOnly := func(note string) PreviewResult {
		warnings, console := Check(norm.Source)
		if warnings == nil {
			warnings = []string{}
		}
		return PreviewResult{Note: note, Width: norm.Width, Warnings: warnings, Console: console}
	}
	if strings.TrimSpace(appExe) == "" {
		return checkOnly("Kong's app is not on this computer, so the block was run but not drawn."), nil
	}
	payload, err := json.Marshal(norm)
	if err != nil {
		return PreviewResult{}, err
	}
	runCtx, cancel := context.WithTimeout(ctx, previewTimeout)
	defer cancel()
	cmd := childproc.Command(runCtx, appExe, PreviewArg)
	cmd.Stdin = bytes.NewReader(payload)
	var stdout, stderr limitedBuffer
	stdout.max, stderr.max = previewOutputBytes, 64<<10
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return checkOnly("The block was run but not drawn: " + firstNonEmptyLine(stderr.String(), err.Error())), nil
	}
	var res PreviewResult
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		return checkOnly("The block was run but not drawn: the renderer answered " + err.Error()), nil
	}
	if res.Warnings == nil {
		res.Warnings = []string{}
	}
	return res, nil
}

type limitedBuffer struct {
	bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.Len(); room < len(p) {
		b.Buffer.Write(p[:max(room, 0)])
		return len(p), nil
	}
	return b.Buffer.Write(p)
}

func firstNonEmptyLine(texts ...string) string {
	for _, t := range texts {
		for _, l := range strings.Split(t, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				return l
			}
		}
	}
	return ""
}

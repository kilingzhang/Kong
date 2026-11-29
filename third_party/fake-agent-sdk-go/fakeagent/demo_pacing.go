package fakeagent

import (
	"context"
	"strings"
)

type demoCommandSpec struct {
	ItemID     string
	Command    string
	Cwd        string
	Lines      []string
	Output     string
	DurationMs int64
	Actions    []CommandAction
}

func (d *DemoSuite) simWait(ctx context.Context, ctrl *TurnController, ticks int) (*TurnInput, error) {
	tick := d.StreamTick()
	if tick <= 0 || ticks <= 1 {
		return ctrl.StepDelay(ctx, tick)
	}
	for range ticks {
		if steer, err := ctrl.StepDelay(ctx, tick); err != nil || steer != nil {
			return steer, err
		}
	}
	return nil, nil
}

func demoStreamChunks(s string, minChunkRunes, maxChunks int) []string {
	if len(s) == 0 {
		return nil
	}
	runes := []rune(s)
	chunkSize := minChunkRunes
	if chunkSize <= 0 {
		chunkSize = 12
	}
	if maxChunks > 0 {
		if need := (len(runes) + maxChunks - 1) / maxChunks; need > chunkSize {
			chunkSize = need
		}
	}
	out := make([]string, 0, (len(runes)+chunkSize-1)/chunkSize)
	for i := 0; i < len(runes); i += chunkSize {
		end := min(i+chunkSize, len(runes))
		out = append(out, string(runes[i:end]))
	}
	return out
}

func (d *DemoSuite) streamThought(ctx context.Context, ctrl *TurnController, itemID, summary, fullText string, durMs int64) (*TurnInput, error) {
	ctrl.EmitThoughtDelta(itemID, summary, "")
	if steer, err := d.simWait(ctx, ctrl, 6); err != nil || steer != nil {
		return steer, err
	}
	for _, chunk := range demoStreamChunks(fullText, 10, 18) {
		ctrl.EmitThoughtDelta(itemID, summary, chunk)
		if steer, err := d.simWait(ctx, ctrl, 1); err != nil || steer != nil {
			return steer, err
		}
	}
	ctrl.CompleteThought(itemID, summary, fullText, durMs)
	return d.simWait(ctx, ctrl, 2)
}

func (d *DemoSuite) streamMarkdown(ctx context.Context, ctrl *TurnController, itemID, phase, fullText string) (*TurnInput, error) {
	return d.streamMarkdownWithCitations(ctx, ctrl, itemID, phase, fullText, nil)
}

func (d *DemoSuite) streamMarkdownWithCitations(ctx context.Context, ctrl *TurnController, itemID, phase, fullText string, citations []CitationEntry) (*TurnInput, error) {
	for _, chunk := range demoStreamChunks(fullText, 12, 28) {
		ctrl.EmitTextDelta(itemID, phase, chunk)
		if steer, err := d.simWait(ctx, ctrl, 1); err != nil || steer != nil {
			return steer, err
		}
	}
	ctrl.CompleteTextWithCitations(itemID, phase, fullText, citations)
	return nil, nil
}

func (d *DemoSuite) runCommand(ctx context.Context, ctrl *TurnController, spec demoCommandSpec) (*TurnInput, error) {
	ctrl.EmitCommand(CommandEvent{
		ItemID:  spec.ItemID,
		Command: spec.Command,
		Cwd:     spec.Cwd,
		Status:  "running",
	})
	if steer, err := d.simWait(ctx, ctrl, 7); err != nil || steer != nil {
		return steer, err
	}
	for _, line := range spec.Lines {
		ctrl.EmitCommandOutputDelta(spec.ItemID, line)
		if steer, err := d.simWait(ctx, ctrl, 6); err != nil || steer != nil {
			return steer, err
		}
	}
	exitZero := int32(0)
	ctrl.EmitCommand(CommandEvent{
		ItemID:     spec.ItemID,
		Command:    spec.Command,
		Cwd:        spec.Cwd,
		Status:     "completed",
		ExitCode:   &exitZero,
		DurationMs: spec.DurationMs,
		Output:     spec.Output,
		Actions:    spec.Actions,
	})
	return d.simWait(ctx, ctrl, 3)
}

func (d *DemoSuite) runFileChange(ctx context.Context, ctrl *TurnController, itemID string, changes []FileDiff) (*TurnInput, error) {
	ctrl.EmitFileChange(FileChangeEvent{
		ItemID:  itemID,
		Status:  "running",
		Changes: changes,
	})
	if steer, err := d.simWait(ctx, ctrl, 12); err != nil || steer != nil {
		return steer, err
	}
	ctrl.EmitFileChange(FileChangeEvent{
		ItemID:  itemID,
		Status:  "completed",
		Changes: changes,
	})
	return d.simWait(ctx, ctrl, 3)
}

func (d *DemoSuite) runMCPTool(ctx context.Context, ctrl *TurnController, ev MCPToolEvent) (*TurnInput, error) {
	ctrl.EmitMCPTool(MCPToolEvent{
		ItemID: ev.ItemID,
		Server: ev.Server,
		Tool:   ev.Tool,
		Query:  ev.Query,
		Status: "running",
	})
	if steer, err := d.simWait(ctx, ctrl, 11); err != nil || steer != nil {
		return steer, err
	}
	ev.Status = "completed"
	ctrl.EmitMCPTool(ev)
	return d.simWait(ctx, ctrl, 3)
}

func (d *DemoSuite) runWebSearch(ctx context.Context, ctrl *TurnController, itemID, query, output string, durMs int64) (*TurnInput, error) {
	ctrl.EmitWebSearch(itemID, query, "", "running", 0)
	if steer, err := d.simWait(ctx, ctrl, 10); err != nil || steer != nil {
		return steer, err
	}
	ctrl.EmitWebSearch(itemID, query, output, "completed", durMs)
	return d.simWait(ctx, ctrl, 3)
}

func (d *DemoSuite) runPlan(ctx context.Context, ctrl *TurnController, itemID, text string) (*TurnInput, error) {
	ctrl.EmitPlan(itemID, text, "running")
	if steer, err := d.simWait(ctx, ctrl, 8); err != nil || steer != nil {
		return steer, err
	}
	ctrl.EmitPlan(itemID, text, "completed")
	return d.simWait(ctx, ctrl, 3)
}

func demoChildScript(d *DemoSuite, thSum, thBody string, cmd demoCommandSpec, changes []FileDiff, reportMD string) TurnScript {
	return func(ctx context.Context, ctrl *TurnController) {
		tid := ctrl.TurnID()
		if thSum != "" {
			if _, err := d.streamThought(ctx, ctrl, tid+"-th", thSum, thBody, 760); err != nil {
				ctrl.CompleteInterrupted()
				return
			}
		}
		if cmd.Command != "" {
			c := cmd
			if c.ItemID == "" {
				c.ItemID = tid + "-cmd"
			}
			if _, err := d.runCommand(ctx, ctrl, c); err != nil {
				ctrl.CompleteInterrupted()
				return
			}
		}
		if len(changes) > 0 {
			if _, err := d.runFileChange(ctx, ctrl, tid+"-diff", changes); err != nil {
				ctrl.CompleteInterrupted()
				return
			}
		}
		if reportMD != "" {
			if _, err := d.streamMarkdown(ctx, ctrl, tid+"-msg", "", reportMD); err != nil {
				ctrl.CompleteInterrupted()
				return
			}
		}
		ctrl.EmitTokenUsage(1100, 260, 200, 200000)
		ctrl.Complete()
	}
}

func firstNonEmptyDemo(values ...string) string {
	for _, v := range values {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

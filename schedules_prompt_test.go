//go:build !ios && !android

package main

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestAScheduledPromptIsWrittenFormatted shows the prompt of a scheduled task as
// it reads, and changes it there: what is stored stays the Markdown it was.
func TestAScheduledPromptIsWrittenFormatted(t *testing.T) {
	const prompt = "## Read first\nOpen `/etc/hosts`\nthen <name> with {{body.path}}\n\n- **Libraries**\n- [Notes](https://example.com)\n\n| Name | Count |\n| - | - |\n| Berlin | 2 |\n\n```sh\ngh pr list\n```\n"
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	serveFlows(gw)
	serveTasks(t, a, gw, tt)
	serveDependencies(gw).task.Prompt = prompt
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleTab, tx.SidesSchedules())
	waitTasks(t, tt, "the scheduled task", func() bool { return tt.HasText("Dependencies") })
	if err := tt.Click("Dependencies"); err != nil {
		t.Fatal(err)
	}
	field := func() ui.AccessInfo {
		in, _ := tt.AccessByRole(ui.RoleTextField, tx.SchedTaskFieldPrompt())
		return in
	}
	waitTasks(t, tt, "the prompt", func() bool { return field().Value == prompt })
	settleTasks(tt)
	shotTasks(tt, "schedule-prompt")
	if !tt.HasText("Berlin") {
		t.Error("the table is not drawn")
	}
	for _, mode := range []string{tx.SchedTaskEditAction(), tx.FilePreviewModeRendered()} {
		if _, ok := tt.AccessByRole(ui.RoleButton, mode); ok {
			t.Errorf("the prompt has a button %q", mode)
		}
	}
	draft := &a.settingsCtrl().SchedTasks.EditorUI.Draft
	at := field().Bounds
	tt.ClickAt(ui.Point{X: at.X + at.W/2, Y: at.Y + 12})
	settleTasks(tt)
	shotTasks(tt, "schedule-prompt-heading")
	tt.Type(" **please**")
	settleTasks(tt)
	shotTasks(tt, "schedule-prompt-typed")
	if want := strings.Replace(prompt, "first", "first **please**", 1); draft.Prompt != want {
		t.Errorf("the prompt is %q, want %q", draft.Prompt, want)
	}
	tt.Key(ui.Cmd, ui.KeyZ)
	settleTasks(tt)
	if !strings.HasPrefix(draft.Prompt, "## Read first") || strings.Contains(draft.Prompt, "please**") {
		t.Errorf("undo leaves %q", draft.Prompt)
	}
}

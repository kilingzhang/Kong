package main

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
)

// TestTheTextOfATaskIsWrittenFormatted presses a word in the description of a
// task: the caret is in that word, and what is written there is kept as Markdown.
func TestTheTextOfATaskIsWrittenFormatted(t *testing.T) {
	const text = "## What happens\n\nThe app closes **right after** signing in, on every phone we tried so far.\n\n- [ ] Read the log of the phone\n- [x] Ask who saw it\n\nThe second paragraph names the `login` screen.\n"
	for _, phone := range []bool{false, true} {
		open, name := newTasksTestApp, "task-text"
		if phone {
			open, name = newPhoneTasksTestApp, "task-text-phone"
		}
		_, home, tt, tx := open(t)
		told := text
		if err := home.add("i1", agentproto.IssueRecord{Kind: agentproto.IssueRecordEdit, Edit: &agentproto.IssueEdit{Description: &told}}); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		clickNamed(t, tt, ui.RoleTab, tx.IssuesTitle())
		settleTasks(tt)
		if err := tt.Click("The phone app closes after signing in"); err != nil {
			t.Fatal(err)
		}
		waitTasks(t, tt, "the text", func() bool { return tt.HasText("What happens") })
		settleTasks(tt)
		shotTasks(tt, name)
		line := ""
		for _, shown := range tt.Texts() {
			if strings.HasPrefix(shown, "The second paragraph") {
				line = shown
			}
		}
		at, ok := tt.Find(line)
		if !ok {
			t.Fatalf("no line to press among %q", tt.Texts())
		}
		tt.ClickAt(ui.Point{X: at.X + at.W - 1, Y: at.Y + at.H/2})
		settleTasks(tt)
		shotTasks(tt, name+"-press")
		tt.Type(" **now**")
		settleTasks(tt)
		shotTasks(tt, name+"-typed")
		clickNamed(t, tt, ui.RoleButton, tx.IssueSave())
		want := strings.Replace(text, "screen.", "screen. **now**", 1)
		waitTasks(t, tt, "the kept text", func() bool {
			return home.view("i1").Description == want
		})

		field, ok := tt.AccessByRole(ui.RoleTextField, tx.IssueCommentHint())
		if !ok {
			t.Fatal("no box for a comment")
		}
		tt.ClickAt(ui.Point{X: field.Bounds.X + 20, Y: field.Bounds.Y + field.Bounds.H/2})
		settleTasks(tt)
		tt.Type("On a phone")
		tt.Key(0, ui.KeyEnter)
		tt.Type("Seen **twice**:")
		tt.Key(0, ui.KeyEnter)
		tt.Type("- at home")
		tt.Key(0, ui.KeyEnter)
		tt.Type("in the train")
		settleTasks(tt)
		shotTasks(tt, name+"-comment")
		tt.Key(ui.Cmd, ui.KeyEnter)
		waitTasks(t, tt, "the comment", func() bool {
			for _, cm := range home.view("i1").Comments {
				if cm.Text == "On a phone\nSeen **twice**:\n- at home\n- in the train" {
					return true
				}
			}
			return false
		})
		settleTasks(tt)
		shotTasks(tt, name+"-commented")
		// It reads on the lines it was written on.
		if tt.HasText("On a phone Seen twice:") {
			t.Errorf("the lines of the comment run together: %q", tt.Texts())
		}
	}
}

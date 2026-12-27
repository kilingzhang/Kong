//go:build !ios && !android

package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
)

// TestWorkflowNodeIsGivenToAHive picks who does a node in the window of the
// app: an agent of the computer with its effort, and two more that make it a
// hive.
func TestWorkflowNodeIsGivenToAHive(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	seedPhoneBots(a, gw, testAssistant())
	h := serveFlows(gw)
	settleTasks(tt)
	// press presses what the user would: the last one of that name is the
	// one that lies on top.
	press := func(name string) {
		t.Helper()
		var at *ui.AccessInfo
		for _, n := range tt.AccessAll() {
			if n.Name == name && !n.Disabled && n.Bounds.W > 0 {
				switch n.Role {
				case ui.RoleButton, ui.RoleMenuItem, ui.RoleMenuItemRadio, ui.RoleMenuItemCheckBox, ui.RoleMenuButton, ui.RolePopUpButton:
					at = &n
				}
			}
		}
		if at == nil {
			t.Fatalf("nothing to press named %q; texts=%v", name, tt.Texts())
		}
		tt.ClickAt(at.Bounds.X+at.Bounds.W/2, at.Bounds.Y+at.Bounds.H/2)
		settleTasks(tt)
	}
	choose := func(label string) {
		t.Helper()
		if err := tt.ChooseMenuItem(label); err != nil {
			t.Fatalf("%v: %v", err, tt.Menu())
		}
		settleTasks(tt)
	}
	saved := func(words, has string) {
		t.Helper()
		if got := h.wait(t, "flow.template.save"); !strings.HasSuffix(got, `"changed":"`+words+`"}`) || !strings.Contains(got, has) {
			t.Fatalf("kept as %s", got)
		}
	}

	clickNamed(t, tt, ui.RoleTab, tx.FlowTitle())
	waitTasks(t, tt, "the Workflows of Kong", func() bool { return tt.HasText(tx.FlowWordSmallFix()) })
	press(tx.FlowWordSmallFix())
	press(tx.FlowAddNode())
	waitTasks(t, tt, "the kinds of node", func() bool { return tt.HasText(tx.FlowKindCheck()) })
	press(tx.FlowKindAgent())
	press(tx.FlowPlaceOnly("Kong"))
	saved(agentproto.FlowChangedForProject, `"kind":"agent"`)
	waitTasks(t, tt, "who does it", func() bool { return tt.HasText(tx.FlowPanelWho()) && tt.HasText(tx.FlowWhoRunAgent()) })

	// Which agents the computer has is asked when the panel opens.
	waitTasks(t, tt, "the agents of the computer", func() bool {
		return slices.Contains((&workflowsUIHost{a: a}).Agents(localServerID), agentproto.EngineCodex)
	})
	press(tx.FlowPanelWho() + ": " + tx.FlowWhoRunAgent())
	choose("Codex")
	saved("Changed who does a node.", `"who":{"agent":"codex"}`)
	waitTasks(t, tt, "the agent", func() bool { return tt.HasText("Codex") })

	press(tx.FlowWhoHiveAdd())
	choose(tx.FlowWhoHiveSame())
	saved("Changed who does a node.", `"who":{"agent":"codex","hive":[{}]}`)
	press(tx.FlowWhoHiveMore())
	choose("Codex")
	saved("Changed who does a node.", `"who":{"agent":"codex","hive":[{},{"agent":"codex"}]}`)
	waitTasks(t, tt, "the hive", func() bool { return tt.HasText(tx.FlowWhoLeads("Codex", 3)) })
	shotTasks(tt, "who-hive-app")
}

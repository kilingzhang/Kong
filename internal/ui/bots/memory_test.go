package bots

import (
	"fmt"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

func TestMemoryPage(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", primary))
	app.memory = agentproto.BotMemoriesResult{
		Memories: []agentproto.BotMemory{{ID: "m1", Content: "User lives in Osaka"}, {ID: "m2", Content: "Exam on Friday", Temporary: true}},
		People:   []agentproto.BotPerson{{Name: "Mei", File: "people/Mei.md", Facts: []string{"the user's sister", "a vet"}}},
	}
	ctl := New(app)
	ctl.SetProfileOpen(true)
	tt := show(t, app, ctl, "chat-b1")
	if !tt.HasText(tx.BotsMemoryCount(4)) {
		t.Fatalf("no gist: %v", tt.Texts())
	}
	click(t, tt, ui.RoleButton, tx.BotsMemory())
	for _, want := range []string{tx.BotsMemoryAboutYou(), "User lives in Osaka", tx.BotsMemoryForNow(), "Exam on Friday", tx.BotsMemoryPeople(), "Mei"} {
		if !tt.HasText(want) {
			t.Errorf("the page misses %q: %v", want, tt.Texts())
		}
	}
	run(t, app.menus["bot-memory-menu-m1"](), tx.BotsMemoryForget())
	frames(tt)
	if calls := app.takeCalls(); !slices.Equal(calls, []string{`forget {"id":"b1","memory_id":"m1"}`}) || tt.HasText("User lives in Osaka") {
		t.Fatalf("calls = %q, texts = %v", calls, tt.Texts())
	}

	for i := range memorySearchFrom {
		app.memory.Memories = append(app.memory.Memories, agentproto.BotMemory{ID: fmt.Sprint("x", i), Content: fmt.Sprintf("Fact %d", i)})
	}
	st := ctl.pages[kit.LocalServerID+"/b1"]
	st.memory.have = ""
	frames(tt)
	retype(t, tt, tx.BotsMemorySearch(), "fact 7")
	if !tt.HasText("Fact 7") || tt.HasText("Fact 3") || tt.HasText("Mei") {
		t.Fatalf("the search shows %v", tt.Texts())
	}
	retype(t, tt, tx.BotsMemorySearch(), "zebra")
	if !tt.HasText(tx.BotsMemoryNoMatch()) {
		t.Fatalf("no word about no match: %v", tt.Texts())
	}
	click(t, tt, ui.RoleButton, tx.BotsBack())
	if !tt.HasText(tx.BotsRoutines()) {
		t.Fatalf("back goes to the Bot: %v", tt.Texts())
	}
}

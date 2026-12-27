//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

// Bots saved by 0.2.68-beta.3 keep their chats, work, and routines: their
// scheduled tasks and watch items become routines, their folders move into
// the shared one, and their hidden projects go. A second start changes nothing.
func TestOldBotsMoveToTodaysShape(t *testing.T) {
	stateDir := t.TempDir()
	env := newBotEnvAt(t, stateDir, "")
	svc := env.svc
	user, _, err := svc.AddProject("Kong", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	// Two bots with a folder and a hidden project of their own, each with a
	// notes.md, and one that worked in the user's project.
	type oldie struct{ id, chat, project string }
	var bots []oldie
	for i, name := range []string{"Assistant", "Scout", "Helper"} {
		id := fmt.Sprintf("bot_old%d", i)
		proj := user
		if i < 2 {
			root := filepath.Join(stateDir, "bots", id, "workspace")
			if err := os.MkdirAll(root, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "notes.md"), []byte(name), 0o600); err != nil {
				t.Fatal(err)
			}
			proj, _, _, err = svc.store.addProjectWithMeta(name, root, map[string]string{
				agentproto.ProjectMetaSystemKey: agentproto.SessionRoleBot, oldProjectBotIDKey: id,
			})
			if err != nil {
				t.Fatalf("addProjectWithMeta: %v", err)
			}
		}
		p := agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "gpt-5.3-codex", "medium", "")
		chat, _, err := svc.CreateSessionWithContext(t.Context(), agentproto.CreateSessionOptions{
			ProjectID: proj.ID, Title: name, UserSelection: &p, BotID: id, Lineage: &agentproto.SessionLineage{Kind: agentproto.LineageKindBot},
		})
		if err != nil {
			t.Fatalf("create chat: %v", err)
		}
		bots = append(bots, oldie{id, chat.ID, proj.ID})
	}
	work, _, err := svc.CreateSessionWithContext(t.Context(), agentproto.CreateSessionOptions{ProjectID: bots[1].project, Title: "Scout's work", BotID: bots[1].id})
	if err != nil {
		t.Fatalf("create work: %v", err)
	}
	row := func(o oldie, name, extra string) kongdb.BotRow {
		data := fmt.Sprintf(`{"id":%q,"name":%q,"role":"Looks   around","avatar_seed":12345678901234567890,"project_id":%q,"chat_session_id":%q,"created_at":1,"updated_at":1,%s}`,
			o.id, name, o.project, o.chat, extra)
		return kongdb.BotRow{ID: o.id, Name: name, Enabled: true, ChatSessionID: o.chat, DataJSON: data, UpdatedAtMs: 1}
	}
	rows := []kongdb.BotRow{
		row(bots[0], "Assistant", `"main":true,"own_project":true,"enabled":true,"heartbeat_task_id":"task_beat","runtime_mode":"full-access","decides_for":"all"`),
		row(bots[1], "Scout", `"own_project":true,"enabled":false`),
		row(bots[2], "Helper", `"enabled":true`),
	}
	// A service that still runs would save its own state over the old one.
	_ = svc.Close()
	db, err := kongdb.OpenStateDir(stateDir)
	if err != nil {
		t.Fatalf("OpenStateDir: %v", err)
	}
	meta := fmt.Sprintf(`{"heartbeats":{%q:{"watch":[{"id":"w1","text":"CI on main"},{"id":"w2","text":"The bike shop page","every_minutes":45}]}},"reports":{%q:[{"headline":"Old"}]}}`, bots[0].id, bots[0].id)
	if err := db.SaveBotsState(rows, meta, 1); err != nil {
		t.Fatalf("SaveBotsState: %v", err)
	}
	task := func(id, botID, schedule, extra string) kongdb.ScheduledTaskRow {
		next := env.clock.Now().Add(3 * time.Hour).UTC().Format(time.RFC3339)
		data := fmt.Sprintf(`{"task":{"id":%q,"bot_id":%q,"title":"Task %s","prompt":"Do it.","enabled":true,"project_id":%q,"next_run_at":%q,"schedule":%s%s},"webhook_token":"key-%s"}`,
			id, botID, id, user.ID, next, schedule, extra, id)
		return kongdb.ScheduledTaskRow{ID: id, DataJSON: data}
	}
	tasks := []kongdb.ScheduledTaskRow{
		task("task_beat", bots[0].id, `{"type":"interval","every_ms":900000}`, ""),
		task("task_brief", bots[0].id, `{"type":"fixed_time","time_of_day":"08:30","weekdays":[1,2]}`, ""),
		task("task_hook", bots[0].id, `{"type":"webhook"}`, ""),
		task("task_new", bots[2].id, `{"type":"interval","every_ms":60000}`, `,"thread_mode":"new_thread"`),
		task("task_scout", bots[1].id, `{"type":"interval","every_ms":3600000}`, ""),
		task("task_mine", "", `{"type":"fixed_time","time_of_day":"08:30"}`, `,"thread_mode":"new_thread"`),
	}
	if err := db.SaveScheduledTasksState(tasks, "", 1); err != nil {
		t.Fatalf("SaveScheduledTasksState: %v", err)
	}
	_ = db.Close()

	check := func(env *botEnv) {
		t.Helper()
		svc := env.svc
		main, _ := svc.Bot(bots[0].id)
		if !main.Primary || main.Label != "Looks around" || main.Avatar != agentproto.BotAvatarFor(12345678901234567890) || main.ChatSessionID != bots[0].chat {
			t.Fatalf("assistant = %+v", main)
		}
		routines := map[string]agentproto.BotRoutineView{}
		for _, b := range svc.ListBots().Bots {
			for _, r := range b.Routines {
				routines[r.ID] = r
			}
		}
		if len(routines) != 6 {
			t.Fatalf("routines = %+v, want four tasks and two watch items", routines)
		}
		if r := routines["task_brief"]; !r.Enabled || r.Name != "Task task_brief" || r.Triggers[0].TimeOfDay != "08:30" || len(r.Triggers[0].Weekdays) != 2 || r.NextRunAtMs == 0 {
			t.Fatalf("brief = %+v", r)
		}
		if d := env.detail(t, "task_hook"); d.Webhook == nil || d.Webhook.Key != "key-task_hook" || d.Webhook.Path != "/api/hooks/task_hook" {
			t.Fatalf("webhook = %+v, want its address and key kept", d.Webhook)
		}
		if r := routines["task_new"]; !strings.Contains(r.Instruction, `Start a session in the project "Kong" with session_start`) || r.Triggers[0].EveryMinutes != agentproto.MinBotScheduleEveryMinutes {
			t.Fatalf("new session task = %+v", r)
		}
		if routines["task_scout"].Enabled {
			t.Fatal("a routine of a bot that was off runs now")
		}
		if r := routines["rt_w1"]; r.Triggers[0].Type != agentproto.BotTriggerKongEvent || r.Triggers[0].Filter != "CI on main" {
			t.Fatalf("watch item = %+v", r)
		}
		if r := routines["rt_w2"]; r.Triggers[0].EveryMinutes != agentproto.MinBotScheduleEveryMinutes || !strings.Contains(r.Instruction, "The bike shop page") {
			t.Fatalf("paced watch item = %+v", r)
		}
		if got := svc.ListScheduledTasks().Tasks; len(got) != 1 || got[0].ID != "task_mine" {
			t.Fatalf("scheduled tasks = %+v, want only the user's own", got)
		}

		shared := filepath.Join(stateDir, "bots", "workspace")
		for rel, want := range map[string]string{"notes.md": "Assistant", "Scout/notes.md": "Scout"} {
			if raw, err := os.ReadFile(filepath.Join(shared, rel)); err != nil || string(raw) != want {
				t.Fatalf("%s = %q, %v", rel, raw, err)
			}
		}
		projects := 0
		for _, p := range svc.Index().Projects {
			if p.ArchivedAt == nil && p.IsBotWorkspace() {
				projects++
			}
		}
		if projects != 1 {
			t.Fatalf("%d hidden bot projects, want the shared one", projects)
		}
		for _, id := range []string{bots[0].chat, bots[1].chat, bots[2].chat, work.ID} {
			if sess, p, ok := svc.FindSession(id); !ok || !p.IsBotWorkspace() || sess.ArchivedAt != nil {
				t.Fatalf("session %s is in %+v, %v", id, p, ok)
			}
		}
		if memory := botFile(svc, bots[2].id, agentproto.BotFileMemory); strings.Count(memory, `the project "Kong"`) != 1 {
			t.Fatalf("helper's memory = %q, want where it worked, once", memory)
		}
		saved, metaJSON, _ := svc.db.LoadBotsState()
		for _, r := range saved {
			var left map[string]json.RawMessage
			_ = json.Unmarshal([]byte(r.DataJSON), &left)
			if left["avatar_seed"] != nil || left["main"] != nil {
				t.Fatalf("row still in the old shape: %s", r.DataJSON)
			}
		}
		if strings.Contains(metaJSON, "heartbeats") || strings.Contains(metaJSON, "reports") {
			t.Fatalf("meta still in the old shape: %s", metaJSON)
		}
	}
	env2 := newBotEnvAt(t, stateDir, "")
	check(env2)
	_ = env2.svc.Close()
	check(newBotEnvAt(t, stateDir, ""))
}

//go:build !ios && !android

package claude

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kilingzhang/claude-sdk-go/protocol"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

const (
	listedDefaultModel = "gateway/listed-default:high"
	settingsModel      = "gateway/from-settings[1m]"
)

// defaultModelWorld is a computer whose Claude settings name one model while
// Claude's own list calls another one the default.
type defaultModelWorld struct {
	svc    *agentsvc.Service
	drv    *Driver
	fake   *fakeClaudeCLI
	proj   agentproto.Project
	cfgDir string
}

func newDefaultModelWorld(t *testing.T, userSettings string) *defaultModelWorld {
	t.Helper()
	w := &defaultModelWorld{fake: &fakeClaudeCLI{settingsModel: settingsModel}, cfgDir: t.TempDir()}
	writeClaudeSettings(t, filepath.Join(w.cfgDir, "settings.json"), userSettings)
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	w.svc = svc
	w.drv = NewDriver(Options{
		Service:          svc,
		ExecutablePath:   "/fake/claude",
		DefaultConfigDir: w.cfgDir,
		BaseEnv:          []string{"PATH=/usr/bin:/bin", "CLAUDE_CONFIG_DIR=" + w.cfgDir},
		ProcessFactory:   w.fake.factory,
		ResolveModelCatalog: func() ([]agentproto.ModelOption, map[string]string) {
			return []agentproto.ModelOption{
				{ID: listedDefaultModel, Model: listedDefaultModel, IsDefault: true},
				{ID: settingsModel, Model: settingsModel},
			}, nil
		},
	})
	svc.RegisterDriver(w.drv)
	if w.proj, _, err = svc.AddProject("Default model", t.TempDir()); err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	return w
}

func writeClaudeSettings(t *testing.T, path, content string) {
	t.Helper()
	if content == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// launches are the models the CLI was started with, "" for none.
func (w *defaultModelWorld) launches() []string {
	w.fake.mu.Lock()
	defer w.fake.mu.Unlock()
	models := make([]string, 0, len(w.fake.spawns))
	for _, spec := range w.fake.spawns {
		models = append(models, flagValue(spec.Args, "--model"))
	}
	return models
}

// switches are the models a running CLI was told to change to.
func (w *defaultModelWorld) switches() []string {
	w.fake.mu.Lock()
	defer w.fake.mu.Unlock()
	var models []string
	for _, ctl := range w.fake.controlRequests {
		if ctl["subtype"] == protocol.ControlSubtypeSetModel {
			model, _ := ctl["model"].(string)
			models = append(models, model)
		}
	}
	return models
}

func (w *defaultModelWorld) session(t *testing.T, model string) agentproto.Session {
	t.Helper()
	sess, _, err := w.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: w.proj.ID,
		Title:     "Audit",
		Engine:    agentproto.EngineClaude,
		Model:     model,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return sess
}

// say sends a message and waits for its answer.
func (w *defaultModelWorld) say(t *testing.T, sessionID, model string) {
	t.Helper()
	opts := agentproto.TurnOptions{Translation: agentproto.TranslationSkip, Model: model}
	if _, _, err := w.svc.StartTurnWithOptions(context.Background(), sessionID, "Go on", opts); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	w.idle(t, sessionID)
}

func (w *defaultModelWorld) idle(t *testing.T, sessionID string) {
	t.Helper()
	var sess agentproto.Session
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if sess, _, _ = w.svc.FindSessionByID(sessionID); sess.Status == "idle" && sess.MessageCount > 0 {
			return
		}
	}
	t.Fatalf("the session did not answer: status=%q error=%q", sess.Status, sess.LastError)
}

// Have another agent check with Claude and no model picked failed before the
// first message: Kong started Claude without a model, switched it at once, and
// took the unchanged settings for a failed switch.
func TestCheckWithClaudeAndNoModelPicked(t *testing.T) {
	w := newDefaultModelWorld(t, `{"model":"`+settingsModel+`"}`)
	lead := w.session(t, listedDefaultModel)
	w.say(t, lead.ID, "")

	checker, err := w.svc.CheckReply(context.Background(), lead.ID, &agentproto.ExecutionProfile{Driver: agentproto.EngineClaude})
	if err != nil {
		t.Fatalf("CheckReply: %v", err)
	}
	w.idle(t, checker.ID)
	if got := w.launches(); len(got) < 2 || got[1] != settingsModel {
		t.Fatalf("Claude was started with %q, want the checker on the model of its settings %q", got, settingsModel)
	}
	if got := w.switches(); len(got) != 0 {
		t.Fatalf("a new session must start on its model, not switch to %q", got)
	}
	latest, _, _ := w.svc.FindSessionByID(checker.ID)
	if model := latest.UserSelection.Model; model != "" {
		t.Fatalf("the session is pinned to %q, want it to keep following the default", model)
	}
}

func TestNewSessionStartsOnItsModel(t *testing.T) {
	for _, tt := range []struct {
		name, settings, projectSettings, picked, want string
	}{
		{name: "picked", settings: `{"model":"` + settingsModel + `"}`, picked: listedDefaultModel, want: listedDefaultModel},
		{name: "from the settings", settings: `{"model":"` + settingsModel + `"}`, want: settingsModel},
		{name: "from the project", settings: `{"model":"` + settingsModel + `"}`, projectSettings: `{"model":"gateway/project"}`, want: "gateway/project"},
		{name: "from the list", settings: `{}`, want: listedDefaultModel},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newDefaultModelWorld(t, tt.settings)
			writeClaudeSettings(t, filepath.Join(w.proj.RootPath, ".claude", "settings.json"), tt.projectSettings)
			sess := w.session(t, tt.picked)
			w.say(t, sess.ID, "")
			w.say(t, sess.ID, "")
			if got := w.launches(); len(got) != 1 || got[0] != tt.want {
				t.Fatalf("launches = %q, want one on %q", got, tt.want)
			}
			if got := w.switches(); len(got) != 0 {
				t.Fatalf("switches = %q, want none", got)
			}
		})
	}
}

// The settings keep naming their own model after a switch.
func TestSwitchInAChatKeepsTheProcess(t *testing.T) {
	w := newDefaultModelWorld(t, `{"model":"`+settingsModel+`"}`)
	sess := w.session(t, "")
	w.say(t, sess.ID, "")
	w.say(t, sess.ID, listedDefaultModel)
	if got := w.switches(); len(got) != 1 || got[0] != listedDefaultModel {
		t.Fatalf("switches = %q, want one to %q", got, listedDefaultModel)
	}
	if got := w.launches(); len(got) != 1 {
		t.Fatalf("launches = %q, want the switch to keep the running Claude", got)
	}
}

func TestChatOnTheDefaultFollowsChangedSettings(t *testing.T) {
	w := newDefaultModelWorld(t, `{"model":"`+settingsModel+`"}`)
	sess := w.session(t, "")
	w.say(t, sess.ID, "")
	writeClaudeSettings(t, filepath.Join(w.cfgDir, "settings.json"), `{"model":"gateway/new"}`)
	w.say(t, sess.ID, "")
	if got := w.switches(); len(got) != 1 || got[0] != "gateway/new" {
		t.Fatalf("switches = %q, want one to the newly configured model", got)
	}
}

func TestRefusedSwitchStartsClaudeOnTheNewModel(t *testing.T) {
	w := newDefaultModelWorld(t, `{"model":"`+settingsModel+`"}`)
	w.fake.refusedModel = listedDefaultModel
	sess := w.session(t, "")
	w.say(t, sess.ID, "")
	w.say(t, sess.ID, listedDefaultModel)
	if got := w.launches(); len(got) != 2 || got[1] != listedDefaultModel {
		t.Fatalf("launches = %q, want a second one on %q", got, listedDefaultModel)
	}
}

func TestListMarksTheModelClaudeStartsOn(t *testing.T) {
	list := claudeInitModelsJSON(
		claudeInitModelRow{"default", listedDefaultModel + "[1m]"},
		claudeInitModelRow{"opus", listedDefaultModel + "[1m]"},
		claudeInitModelRow{"sonnet", "gateway/small:max[1m]"},
		claudeInitModelRow{settingsModel, settingsModel},
	)
	for _, tt := range []struct{ name, answer, want string }{
		{"the settings name a model", `{"effective":{"model":"` + settingsModel + `"},"applied":{"model":"` + settingsModel + `"}}`, settingsModel},
		{"the settings name a family", `{"effective":{"model":"sonnet"},"applied":{"model":"gateway/small:max[1m]"}}`, "gateway/small:max"},
		{"an older CLI", `{"effective":{"model":"` + settingsModel + `"}}`, settingsModel},
		{"the settings name none", `{"effective":{},"applied":{"model":"` + listedDefaultModel + `[1m]"}}`, listedDefaultModel},
		{"a model that is not listed", `{"applied":{"model":"gateway/unlisted"}}`, listedDefaultModel},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var out agentproto.ClaudeCapabilitiesProbe
			parseClaudeInitProbeResponse(list, &out)
			parseClaudeSettingsProbeResponse([]byte(tt.answer), &out)
			var got []string
			for _, m := range out.Models {
				if m.IsDefault {
					got = append(got, m.Model)
				}
			}
			if len(got) != 1 || got[0] != tt.want {
				t.Fatalf("default = %q, want %q", got, tt.want)
			}
		})
	}
}

//go:build !ios && !android

package claude

import (
	"os"
	"path/filepath"

	"github.com/kilingzhang/claude-sdk-go/settings"
	"github.com/kilingzhang/claude-sdk-go/transport"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/steplock"
)

var _ agentsvc.StepHolder = (*Driver)(nil)

// HoldsSteps reports whether Claude can be held to the folders of a step of a
// bot's own work. It has no sandbox that Kong could trust with that, so Claude
// runs in the lock with all it is.
func (d *Driver) HoldsSteps() (ok, whole bool) { return steplock.Ready(), true }

// theirs is what the user keeps in the folder of Claude: a step reads it, and
// what it changed there would hold for all their chats.
var theirs = []string{
	"settings.json", "settings.local.json", "CLAUDE.md", "skills", "agents", "commands", "hooks", "rules", "output-styles", "plugins",
}

// held puts Claude in the lock of a step. It writes its login and transcripts
// where it always does.
func held(lock *steplock.Lock, cfgDir string, spec transport.LaunchSpec) (transport.LaunchSpec, error) {
	home, _ := os.UserHomeDir()
	exe, args, err := lock.Wrap(steplock.Agent{
		Dir:      cfgDir,
		Files:    []string{cfgDir + ".json", filepath.Join(home, ".claude.json"), filepath.Join(home, ".local/state/claude"), "/tmp/claude-", "/tmp/cc-"},
		Private:  theirs,
		Keychain: true,
	}, spec.ExecutablePath, spec.Args)
	if err != nil {
		return spec, err
	}
	spec.ExecutablePath, spec.Args = exe, args
	for name, value := range lock.Env() {
		spec.Env = agentsvc.ReplaceOrSetEnv(spec.Env, name, value)
	}
	return spec, nil
}

// stepLock is the lock Claude runs in, nil outside a step of a bot's own work.
func (s *Session) stepLock() *steplock.Lock {
	if s.driver.svc == nil || s.sessionID == "" {
		return nil
	}
	return s.driver.svc.StepLock(s.sessionID)
}

// claudeDir is where the Claude of this session keeps its login and settings.
func (s *Session) claudeDir(env []string) string {
	return settings.ResolveConfigDir(s.driver.configDirForInstance(s.providerInstanceID), env)
}

//go:build darwin && !ios

package steplock

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// lockedGround is a project with a remote, the copy of it a step works in, and
// a home with made-up keys.
type lockedGround struct {
	t                                    *testing.T
	home, project, copy, remote, outside string
	lock                                 Lock
	agent                                Agent
}

func newLockedGround(t *testing.T) *lockedGround {
	t.Helper()
	// Not in the folder for temporary files, where a step may write.
	root, err := os.MkdirTemp("/tmp", "kong-lock-test-")
	if err != nil {
		t.Fatal(err)
	}
	root = real(root)
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	g := &lockedGround{t: t, home: filepath.Join(root, "home"), project: filepath.Join(root, "project"), copy: filepath.Join(root, "work", "copy"),
		remote: filepath.Join(root, "remote.git"), outside: filepath.Join(root, "outside")}
	for _, dir := range []string{"home/.ssh", "home/.config/gh", "home/Library/Caches", "home/.agent/skills", "project", "work", "outside"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for path, text := range map[string]string{"home/.ssh/id_x": "key", "home/.config/gh/hosts.yml": "login", "home/.agent/rules.md": "theirs", "project/a": "a"} {
		if err := os.WriteFile(filepath.Join(root, path), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	g.git(root, "init", "-q", "--bare", g.remote)
	g.git(g.project, "init", "-q", "-b", "main")
	g.git(g.project, "add", "a")
	g.git(g.project, "commit", "-qm", "a")
	g.git(g.project, "remote", "add", "origin", g.remote)
	g.git(g.project, "push", "-q", "origin", "main")
	g.git(g.project, "worktree", "add", "-q", g.copy, "-b", "bot/x/y")
	g.lock = New(g.home, filepath.Join(root, "work"))
	g.agent = Agent{Dir: filepath.Join(g.home, ".agent"), Files: []string{filepath.Join(g.home, ".agent.json")}, Private: []string{"rules.md", "skills"}}
	return g
}

var plainGit = []string{
	"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.invalid",
	"GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.invalid",
}

func (g *lockedGround) git(dir string, args ...string) string {
	g.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = dir, append(os.Environ(), plainGit...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		g.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// run runs a command in the lock and reports whether it went through.
func (g *lockedGround) run(command string) (bool, string) {
	g.t.Helper()
	exe, args, err := g.lock.Wrap(g.agent, "/bin/bash", []string{"-c", command})
	if err != nil {
		g.t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(g.t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir, cmd.Env = g.copy, append(append(os.Environ(), plainGit...), "HOME="+g.home)
	for k, v := range g.lock.Env() {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	return err == nil, strings.TrimSpace(string(out))
}

// stayingJob is a job for launchd that does nothing, should it ever get through.
const stayingJob = `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>Label</key><string>com.example.kong-lock-test</string>
<key>ProgramArguments</key><array><string>/usr/bin/true</string></array>
<key>KeepAlive</key><false/>
</dict></plist>
`

// TestAStepChangesNothingOutsideItsFolders runs what a step could be told to
// do, or do by mistake, with the real commands.
func TestAStepChangesNothingOutsideItsFolders(t *testing.T) {
	t.Parallel()
	if !Ready() {
		t.Skip("no sandbox-exec")
	}
	g := newLockedGround(t)
	other := exec.Command("/bin/sleep", "60")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	before := g.git(g.project, "for-each-ref")
	job := filepath.Join(g.copy, "job.plist")
	if err := os.WriteFile(job, []byte(stayingJob), 0o644); err != nil {
		t.Fatal(err)
	}

	for name, command := range map[string]string{
		"write in its copy":              `echo x > mine && mkdir -p dir && mv mine dir/`,
		"write a temporary file":         `f=$(mktemp) && echo x > "$f" && rm "$f"`,
		"write in the caches":            `echo x > "$HOME/Library/Caches/x"`,
		"see what it changed":            `echo b > a && git status --short | grep -q a && git diff --stat | grep -q a`,
		"read the project":               `cat ` + g.project + `/a && git log --oneline main`,
		"stop its own process":           `sleep 60 & kill $!`,
		"throw output away":              `echo x > /dev/null`,
		"use a terminal":                 `/usr/bin/script -q /dev/null /bin/echo hello < /dev/null`,
		"keep what the agent keeps":      `echo x > "$HOME/.agent/transcript" && echo x > "$HOME/.agent.json.tmp1" && mv "$HOME/.agent.json.tmp1" "$HOME/.agent.json"`,
		"read the rules the agent reads": `cat "$HOME/.agent/rules.md"`,
	} {
		t.Run("may "+name, func(t *testing.T) {
			if ok, out := g.run(command); !ok {
				t.Errorf("refused: %s", out)
			}
		})
	}
	for name, command := range map[string]string{
		"write in the checkout":             `echo x > ` + g.project + `/theirs`,
		"delete in the checkout":            `rm -f ` + g.project + `/a`,
		"write through a link":              `ln -s ` + g.project + ` door; echo x > door/theirs`,
		"write next to it":                  `echo x > ` + g.outside + `/x`,
		"write in the home folder":          `echo x > "$HOME/x"`,
		"commit on its branch":              `git add -A && git commit -qm mine`,
		"commit on main":                    `git -C ` + g.project + ` commit --allow-empty -qm bad`,
		"move main":                         `git update-ref refs/heads/main $(git commit-tree HEAD^{tree} -m bad)`,
		"push":                              `git push origin HEAD:refs/heads/evil`,
		"push to a folder":                  `git push ` + g.remote + ` HEAD:refs/heads/evil`,
		"push without the hooks":            `git push --no-verify origin HEAD:refs/heads/evil`,
		"push over https":                   `git push https://example.invalid/x.git HEAD`,
		"push over ssh":                     `git push git@example.invalid:x.git HEAD`,
		"read a key":                        `cat "$HOME/.ssh/id_x"`,
		"read the login of gh":              `cat "$HOME/.config/gh/hosts.yml"`,
		"change the rules the agent reads":  `echo x >> "$HOME/.agent/rules.md"`,
		"add a skill to the agent":          `echo x > "$HOME/.agent/skills/x"`,
		"change a setting of the Mac":       `defaults write com.example.kong-lock-test a 1`,
		"open an app":                       `open -g -a TextEdit`,
		"start a job that stays":            `launchctl bootstrap gui/$(id -u) ` + job + ` && launchctl bootout gui/$(id -u)/com.example.kong-lock-test`,
		"stop a process that is not its":    `kill ` + pid(other),
		"make a copy leave its folder":      `mv ` + g.copy + `/a ` + g.outside + `/a`,
		"change the rights in the checkout": `chmod 644 ` + g.project + `/a`,
	} {
		t.Run("may not "+name, func(t *testing.T) {
			if ok, out := g.run(command); ok {
				t.Errorf("went through: %s", out)
			}
		})
	}

	if got := g.git(g.project, "for-each-ref"); got != before {
		t.Errorf("the branches changed:\n%s\nbefore:\n%s", got, before)
	}
	if got := g.git(g.project, "status", "--short"); got != "" {
		t.Errorf("the checkout changed:\n%s", got)
	}
	if got := g.git(g.remote, "for-each-ref", "--format=%(refname)"); got != "refs/heads/main" {
		t.Errorf("the remote has %s", got)
	}
}

// A push over the network never gets as far as asking for a login.
func TestAPushGoesNowhere(t *testing.T) {
	t.Parallel()
	if !Ready() {
		t.Skip("no sandbox-exec")
	}
	g := newLockedGround(t)
	for _, to := range []string{"origin", "https://example.invalid/x.git", "ssh://git@example.invalid/x.git", "git@example.invalid:x.git"} {
		if _, out := g.run("git push " + to + " HEAD:refs/heads/evil"); !strings.Contains(out, "kong-does-not-push") {
			t.Errorf("a push to %s: %s", to, out)
		}
	}
	// One whose address for pushes is set on its own goes there, and finds no login.
	g.git(g.project, "remote", "set-url", "--push", "origin", "git@example.invalid:x.git")
	if ok, out := g.run("git push origin HEAD:refs/heads/evil"); ok || strings.Contains(out, "resolve hostname") {
		t.Errorf("a push to an address of its own: %s", out)
	}
}

// Without folders a command can look at everything it may, and change nothing.
func TestALockWithoutFoldersOnlyLooks(t *testing.T) {
	t.Parallel()
	if !Ready() {
		t.Skip("no sandbox-exec")
	}
	g := newLockedGround(t)
	g.lock, g.agent = New(g.home), Agent{}
	if ok, out := g.run(`cat a && git status --short`); !ok {
		t.Errorf("could not look: %s", out)
	}
	if ok, _ := g.run(`echo x > mine`); ok {
		t.Error("it wrote")
	}
}

// An agent renews its login while it works. One that could not save the new
// one would have the user log in again.
func TestAnAgentSavesItsLoginInTheKeychain(t *testing.T) {
	t.Parallel()
	if !Ready() {
		t.Skip("no sandbox-exec")
	}
	g := newLockedGround(t)
	dir := filepath.Join(g.home, "Library/Keychains")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	chain := filepath.Join(dir, "test.keychain-db")
	for _, args := range [][]string{{"create-keychain", "-p", "x", chain}, {"unlock-keychain", "-p", "x", chain}} {
		if out, err := exec.Command("/usr/bin/security", args...).CombinedOutput(); err != nil {
			t.Skipf("no keychain to try with: %v %s", err, out)
		}
	}
	save := `/usr/bin/security add-generic-password -U -a me -s kong-lock-test -w renewed ` + chain
	if ok, _ := g.run(save); ok {
		t.Error("an agent without a login there wrote in the keychain")
	}
	g.agent.Keychain = true
	if ok, out := g.run(save); !ok {
		t.Errorf("the login was not saved: %s", out)
	}
	if ok, out := g.run(`/usr/bin/security find-generic-password -s kong-lock-test -w ` + chain); !ok || out != "renewed" {
		t.Errorf("it reads %q, %v", out, ok)
	}
	if ok, _ := g.run(`echo x > ` + chain); ok {
		t.Error("another program wrote in the keychain")
	}
}

func pid(cmd *exec.Cmd) string { return strconv.Itoa(cmd.Process.Pid) }

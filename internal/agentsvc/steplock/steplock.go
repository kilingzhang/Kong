// Package steplock holds a step of a Bot's own work to its own folders. The
// step may read and run what it likes, but it changes nothing outside them,
// and it publishes nothing: no push, no release, no login of the user
// (docs/specs/bot-initiative.md, section 5). It is held by the computer and
// not by a sentence, whatever a model decides to do.
//
// An agent that runs commands in a sandbox of its own (Codex) is given the
// folders. Any other agent runs in the lock as a whole, with Wrap, and so does
// a single command on another computer.
package steplock

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// ErrNoLock says that this computer has nothing to hold a step with.
var ErrNoLock = errors.New("this computer cannot hold a step to its folders")

// nowhere is an address that Git sends every push to. No remote helper of this
// name exists, so the push ends there.
const nowhere = "kong-does-not-push://"

// locked stands in for the login of a tool that publishes. The tool uses it in
// place of the saved one, and the server refuses it.
const locked = "locked-by-kong"

// Lock is where a step may write, and what keeps it from publishing.
type Lock struct {
	// Folders are the step's own.
	Folders []string
	// Caches are where tools keep what they downloaded and built, and their
	// temporary files. Without them the checks of a project would begin from
	// nothing each time, or not run at all.
	Caches []string
	home   string
}

// caches are the folders in a home that tools keep downloads and builds in.
var caches = []string{
	"Library/Caches", ".cache", ".npm", ".yarn/berry", ".bun/install/cache", "Library/pnpm", ".cargo/registry", ".cargo/git",
	".gradle/caches", ".m2/repository", "go/pkg/mod", ".nuget/packages", ".pub-cache", ".gem", ".composer/cache",
}

// logins are the files and folders in a home with keys and logins that publish
// something, or that reach other computers.
var logins = []string{
	".ssh", ".gnupg", ".netrc", ".git-credentials", ".config/git/credentials", ".config/gh", ".config/glab-cli", "Library/Application Support/glab-cli",
	".aws", ".azure", ".config/gcloud", ".kube", ".docker/config.json", ".pypirc", ".cargo/credentials", ".cargo/credentials.toml", ".gem/credentials",
	".config/.wrangler", ".wrangler", "Library/Preferences/.wrangler", "Library/Application Support/com.vercel.cli", ".fly", ".terraform.d/credentials.tfrc.json",
}

// New makes the lock of a step that writes in folders. home is the user's.
// Without folders a command can only look.
func New(home string, folders ...string) Lock {
	l := Lock{home: home}
	for _, f := range folders {
		if f = real(f); f != "" && !slices.Contains(l.Folders, f) {
			l.Folders = append(l.Folders, f)
		}
	}
	keep := temporary()
	for _, c := range caches {
		keep = append(keep, filepath.Join(home, filepath.FromSlash(c)))
	}
	for _, dir := range keep {
		if dir = real(dir); isDir(dir) {
			l.Caches = append(l.Caches, dir)
		}
	}
	return l
}

// temporary are the user's own folders for temporary files. On a Mac the tools
// of the system use them whatever TMPDIR says, and keep a cache next to them.
// /tmp is none of them: people leave things there.
func temporary() []string {
	dir := filepath.Clean(os.TempDir())
	if dir == "/tmp" {
		return nil
	}
	if filepath.Base(dir) == "T" {
		return []string{dir, filepath.Join(filepath.Dir(dir), "C")}
	}
	return []string{dir}
}

// Writable are all folders the step may write in.
func (l Lock) Writable() []string { return slices.Concat(l.Folders, l.Caches) }

// Env is what the step's commands find in their environment. Git has no login
// and sends a push nowhere, the tools of GitHub and GitLab have a login no
// server takes, and Kong's own command line finds no Kong.
func (l Lock) Env() map[string]string {
	no := "/usr/bin/false"
	env := map[string]string{
		"GIT_TERMINAL_PROMPT": "0", "GIT_ASKPASS": no, "SSH_ASKPASS": no, "SSH_AUTH_SOCK": "", "GIT_SSH_COMMAND": no,
		"GH_TOKEN": locked, "GITHUB_TOKEN": locked, "GH_ENTERPRISE_TOKEN": locked, "GITLAB_TOKEN": locked,
		"NODE_AUTH_TOKEN": locked, "NPM_TOKEN": locked, "CARGO_REGISTRY_TOKEN": locked, "TWINE_PASSWORD": locked,
		"KONG_SERVER": "", "KONG_SERVER_SOCK": "/nonexistent/kong.sock", "KONG_STATE_DIR": "/nonexistent",
	}
	config := [][2]string{
		{"credential.helper", ""}, // forgets the helpers named before it
		{"url." + nowhere + ".pushInsteadOf", ""},
	}
	env["GIT_CONFIG_COUNT"] = strconv.Itoa(len(config))
	for i, c := range config {
		n := strconv.Itoa(i)
		env["GIT_CONFIG_KEY_"+n], env["GIT_CONFIG_VALUE_"+n] = c[0], c[1]
	}
	return env
}

// Agent is what an agent that runs in the lock as a whole needs for itself.
type Agent struct {
	Dir     string   // where it keeps its login, settings, and transcripts
	Files   []string // files next to that folder it writes, by the beginning of their path
	Private []string // what in Dir is the user's own: read, never written
	// Keychain says that it keeps its login in the keychain of the user. It
	// renews the login there, and one that is not saved is a login lost.
	Keychain bool
}

// real is a path without links: the lock compares real paths only.
func real(path string) string {
	if path = strings.TrimSpace(path); path == "" || !filepath.IsAbs(path) {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	// What is not there yet may be in a folder that is a link.
	parent := filepath.Dir(path)
	if parent == path {
		return path
	}
	return filepath.Join(real(parent), filepath.Base(path))
}

func isDir(path string) bool {
	st, err := os.Stat(path)
	return path != "" && err == nil && st.IsDir()
}

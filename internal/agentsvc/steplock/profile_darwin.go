//go:build darwin && !ios

package steplock

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const sandboxExec = "/usr/bin/sandbox-exec"

// Ready reports whether this computer can hold an agent in the lock.
func Ready() bool {
	st, err := os.Stat(sandboxExec)
	return err == nil && !st.IsDir()
}

// Wrap returns the command that runs an agent in the lock.
func (l Lock) Wrap(agent Agent, exe string, args []string) (string, []string, error) {
	if !Ready() {
		return "", nil, ErrNoLock
	}
	return sandboxExec, append([]string{"-p", l.profile(agent), exe}, args...), nil
}

// profile is the lock in the language of macOS. The last rule that fits wins.
func (l Lock) profile(agent Agent) string {
	var sb strings.Builder
	rule := func(verb string, paths ...string) {
		if len(paths) > 0 {
			sb.WriteString("(" + verb + "\n  " + strings.Join(paths, "\n  ") + ")\n")
		}
	}
	under := func(paths []string) (out []string) {
		for _, p := range paths {
			if p != "" {
				out = append(out, `(subpath "`+quoted(p)+`")`)
			}
		}
		return out
	}
	sb.WriteString("(version 1)\n(allow default)\n")
	// Files, settings of the Mac, jobs that outlive the step, and other apps.
	sb.WriteString("(deny file-write* user-preference-write job-creation lsopen appleevent-send)\n")
	sb.WriteString("(deny signal)\n(allow signal (target same-sandbox))\n")
	rule("allow file-write*", under(l.Writable())...)
	rule("allow file-write*", `(literal "/dev/null")`, `(literal "/dev/zero")`, `(literal "/dev/ptmx")`, `(literal "/dev/dtracehelper")`, `(regex #"^/dev/tty")`, `(subpath "/dev/fd")`)
	own := under([]string{real(agent.Dir)})
	for _, f := range agent.Files {
		if f = real(f); f != "" {
			own = append(own, `(regex #"^`+strings.ReplaceAll(regexp.QuoteMeta(f), `"`, `\"`)+`")`)
		}
	}
	rule("allow file-write*", own...)
	if agent.Keychain { // through the tool of the Mac, and no other program
		rule("allow file-write*", `(require-all (process-path "/usr/bin/security") (subpath "`+quoted(real(filepath.Join(l.home, "Library/Keychains")))+`"))`)
	}
	var private []string
	for _, p := range agent.Private {
		private = append(private, filepath.Join(real(agent.Dir), p))
	}
	rule("deny file-write*", under(private)...)
	var secret []string
	for _, p := range logins {
		secret = append(secret, real(filepath.Join(l.home, filepath.FromSlash(p))))
	}
	rule("deny file-read* file-write*", under(secret)...)
	// The saved logins of Git, which it is told to forget, cannot be asked for.
	rule("deny process-exec*", `(regex #"/git-credential-[a-z]+$")`)
	return sb.String()
}

func quoted(path string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(path)
}

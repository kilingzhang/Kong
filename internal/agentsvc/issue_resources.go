//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/gitfacts"
	"kong/internal/codehost"
)

// What a person or an agent names, as the resource a task links
// (docs/specs/tasks.md 3.2 and 6.2). What is on a device is looked up there,
// and what is on a code host by a device that is signed in to it.

// issueResolveWait bounds how long finding out what a text names may take.
const issueResolveWait = 30 * time.Second

var (
	commitHashRE = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)
	codePlaceRE  = regexp.MustCompile(`^(.+?)(?::|#L)(\d+)(?:-L?(\d+))?$`)
)

// errNotRecognized is said of a text that names nothing Kong can find.
func errNotRecognized(text string) error {
	return fmt.Errorf("Kong finds nothing called %q. Give a full address, an ID, or a full path, and say what kind of thing it is", text)
}

// ResolveForIssue finds what a text names.
func (s *Service) ResolveForIssue(ctx context.Context, in agentproto.IssueResolveInput) (agentproto.IssueResolveOutput, error) {
	in.Text = strings.TrimSpace(in.Text)
	if in.Text == "" {
		return agentproto.IssueResolveOutput{}, errors.New("nothing is named")
	}
	if in.Kind != "" && !slices.Contains(agentproto.ResourceKinds, in.Kind) {
		return agentproto.IssueResolveOutput{}, fmt.Errorf("a task cannot link a %q. It links %s", in.Kind, strings.Join(agentproto.ResourceKinds, ", "))
	}
	ctx, cancel := context.WithTimeout(ctx, issueResolveWait)
	defer cancel()
	found := func(l agentproto.ResourceLink) (agentproto.IssueResolveOutput, error) {
		return agentproto.IssueResolveOutput{Link: l}, nil
	}
	may := func(kind string) bool { return in.Kind == "" || in.Kind == kind }

	if ref, ok := codehost.ParseAddress(in.Text); ok && in.Kind != agentproto.ResourceWeb {
		return s.resolveOnHost(ctx, ref, in.Here), nil
	}
	if strings.HasPrefix(in.Text, "https://") || strings.HasPrefix(in.Text, "http://") {
		_, title, _ := strings.Cut(in.Text, "://")
		return found(agentproto.ResourceLink{
			Resource:     agentproto.Resource{Kind: agentproto.ResourceWeb, ID: in.Text},
			ResourceSeen: agentproto.ResourceSeen{Title: strings.TrimSuffix(title, "/"), SeenAtMs: s.nowMs()},
		})
	}
	if may(agentproto.ResourceIssue) && !in.Here {
		if l, ok, err := s.resolveIssue(ctx, in.Text); ok || err != nil {
			return agentproto.IssueResolveOutput{Link: l}, err
		}
	}
	if l, ok := s.resolveOwned(ctx, in); ok {
		return found(l)
	}
	out, tried, err := s.resolveInProject(ctx, in)
	if tried {
		return out, err
	}
	return agentproto.IssueResolveOutput{}, errNotRecognized(in.Text)
}

func (s *Service) nowMs() int64 { return s.currentTime().UnixMilli() }

// resolveIssue finds another task by its name.
func (s *Service) resolveIssue(ctx context.Context, text string) (agentproto.ResourceLink, bool, error) {
	names := issueNames(text, s.allComputers())
	if len(names) != 1 || !sameWords(names[0].text, text) {
		return agentproto.ResourceLink{}, false, nil
	}
	sum, err := s.issueCalled(ctx, names[0], text)
	if err != nil {
		return agentproto.ResourceLink{}, false, err
	}
	ref := sum.Ref()
	return agentproto.ResourceLink{
		Resource:     agentproto.Resource{Kind: agentproto.ResourceIssue, Device: ref.Device, ID: ref.ID},
		ResourceSeen: sum.Seen(s.nowMs()),
	}, true, nil
}

// sameWords compares two ways of writing a task's name, with or without the dot
// between the number and the device.
func sameWords(a, b string) bool {
	words := func(s string) string {
		return strings.ToLower(strings.Join(strings.Fields(strings.NewReplacer("·", " ", "•", " ").Replace(s)), " "))
	}
	return words(a) == words(b)
}

// resolveOwned finds what a device of the user's keeps under an ID: a chat, a
// hive, a run of a Workflow, a Bot, a scheduled task, or a project.
func (s *Service) resolveOwned(ctx context.Context, in agentproto.IssueResolveInput) (agentproto.ResourceLink, bool) {
	may := func(kind string) bool { return in.Kind == "" || in.Kind == kind }
	link := func(kind, device string, id string, seen agentproto.ResourceSeen) (agentproto.ResourceLink, bool) {
		return agentproto.ResourceLink{Resource: agentproto.Resource{Kind: kind, Device: device, ID: id}, ResourceSeen: seen}, true
	}
	here, now := s.thisComputer(), s.nowMs()
	if may(agentproto.ResourceSession) {
		if sess, _, ok := s.store.FindSessionAny(in.Text); ok {
			return link(agentproto.ResourceSession, here, sess.ID, agentproto.SessionSeen(sess, now))
		}
		if at, sess, ok := s.chatElsewhere(ctx, in.Text); ok {
			return link(agentproto.ResourceSession, at.HostID, sess.ID, agentproto.SessionSeen(sess, now))
		}
	}
	if rooms := s.roomsHere(); rooms != nil && may(agentproto.ResourceHive) {
		if room, ok := rooms.Room(in.Text); ok {
			return link(agentproto.ResourceHive, here, room.ID, agentproto.RoomSeen(room, now))
		}
	}
	if flows := s.Flows(); flows != nil && may(agentproto.ResourceFlow) {
		if f, err := flows.Flow(in.Text); err == nil {
			return link(agentproto.ResourceFlow, here, f.ID, agentproto.FlowSeen(f.FlowSummary, now))
		}
	}
	if b, ok := s.Bot(in.Text); ok && may(agentproto.ResourceBot) {
		return link(agentproto.ResourceBot, here, b.ID, agentproto.ResourceSeen{Title: b.Name, SeenAtMs: now})
	}
	if t, ok := s.findScheduledTask(in.Text); ok && may(agentproto.ResourceSchedule) {
		return link(agentproto.ResourceSchedule, here, t.ID, agentproto.ResourceSeen{Title: t.Title, SeenAtMs: now})
	}
	if may(agentproto.ResourceProject) {
		if p, ok := s.store.FindProject(in.Text); ok && !p.IsElsewhere() {
			l, _ := link(agentproto.ResourceProject, here, p.ID, agentproto.ResourceSeen{Title: p.Name, SeenAtMs: now})
			l.Repo = repoAddress(ctx, p.RootPath)
			return l, true
		}
		for _, c := range s.otherComputers() {
			if i := slices.IndexFunc(c.Projects, func(p agentproto.Project) bool { return p.ID == in.Text }); i >= 0 {
				return link(agentproto.ResourceProject, c.HostID, in.Text, agentproto.ResourceSeen{Title: c.Projects[i].Name, SeenAtMs: now})
			}
		}
	}
	asksOthers := in.Kind == "" || slices.Contains([]string{agentproto.ResourceHive, agentproto.ResourceFlow, agentproto.ResourceBot, agentproto.ResourceSchedule}, in.Kind)
	if in.Here || !asksOthers || strings.ContainsAny(in.Text, "/\\ ") || commitHashRE.MatchString(in.Text) {
		return agentproto.ResourceLink{}, false
	}
	out, err := s.resolveElsewhere(ctx, agentproto.IssueResolveInput{Text: in.Text, Kind: in.Kind})
	return out.Link, err == nil
}

// repoAddress is the address of the repository a folder is in, by which the same
// project is known on another device. It is empty without a remote.
func repoAddress(ctx context.Context, dir string) string {
	repo, err := gitfacts.Open(ctx, dir)
	if err != nil {
		return ""
	}
	if remotes := codehost.Remotes(ctx, repo.Remotes); len(remotes) > 0 {
		return remotes[0].Address()
	}
	return ""
}

// issueProject names a project for a task.
func (s *Service) issueProject(ctx context.Context, p agentproto.Project) *agentproto.IssueProject {
	out := &agentproto.IssueProject{Device: s.thisComputer(), ID: p.ID, Name: p.Name}
	if !p.IsElsewhere() {
		out.Repo = repoAddress(ctx, p.RootPath)
		return out
	}
	out.Device = p.Host.Device
	var found agentproto.IssueResolveOutput
	ctx, cancel := context.WithTimeout(ctx, issueAskWait)
	defer cancel()
	if err := s.callAgentAPI(ctx, out.Device, "agent.issue.resolve", agentproto.IssueResolveInput{Text: p.ID, Kind: agentproto.ResourceProject, Here: true}, &found); err == nil {
		out.Repo = found.Link.Repo
	}
	return out
}

// CreateIssue makes a task here, for the user or for an agent. The project's
// name and repository are filled in.
func (s *Service) CreateIssue(ctx context.Context, change string, by agentproto.IssueAuthor, open agentproto.IssueOpen, records []agentproto.IssueRecord) (agentproto.Issue, error) {
	if s.issues.mod == nil {
		return agentproto.Issue{}, ErrPeerOffline
	}
	open.Project = s.knownProject(ctx, open.Project)
	return s.issues.mod.Create(change, by, open, records...)
}

// knownProject completes a project a task names, as far as this computer knows
// it.
func (s *Service) knownProject(ctx context.Context, p *agentproto.IssueProject) *agentproto.IssueProject {
	if p == nil || p.ID == "" || p.Repo != "" {
		return p
	}
	if known, ok := s.store.FindProject(p.ID); ok && (p.Device == "" || p.Device == s.thisComputer() || known.IsElsewhere() && known.Host.Device == p.Device) {
		return s.issueProject(ctx, known)
	}
	return p
}

// resolveElsewhere asks the user's other computers, and takes the first answer.
func (s *Service) resolveElsewhere(ctx context.Context, in agentproto.IssueResolveInput) (agentproto.IssueResolveOutput, error) {
	in.Here = true
	out, err := askComputers(ctx, s, "agent.issue.resolve", in, func(out agentproto.IssueResolveOutput) bool { return out.Note == "" })
	if errors.Is(err, errNoAnswer) {
		err = errNotRecognized(in.Text)
	}
	return out, err
}

var errNoAnswer = errors.New("no other computer has an answer")

// askComputers makes one call on every other computer that is connected, and
// returns the first good answer, or else any.
func askComputers[Out any](ctx context.Context, s *Service, method string, in any, good func(Out) bool) (last Out, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type answer struct {
		out Out
		err error
	}
	answers, asked := make(chan answer), 0
	for _, c := range s.otherComputers() {
		if !c.Online {
			continue
		}
		asked++
		go func() {
			var a answer
			a.err = s.callAgentAPI(ctx, c.HostID, method, in, &a.out)
			select {
			case answers <- a:
			case <-ctx.Done():
			}
		}()
	}
	err = errNoAnswer
	for range asked {
		select {
		case a := <-answers:
			if a.err == nil && good(a.out) {
				return a.out, nil
			}
			if a.err == nil {
				last, err = a.out, nil
			}
		case <-ctx.Done():
			return last, ctx.Err()
		}
	}
	return last, err
}

// resolveOnHost reads something on a code host. When this computer is not
// signed in there, another one that is does it. An address nobody can read is
// linked all the same, with a note that says what is missing.
func (s *Service) resolveOnHost(ctx context.Context, ref codehost.Ref, here bool) agentproto.IssueResolveOutput {
	seen, err := s.issues.hosts.Read(ctx, ref)
	if err == nil {
		return agentproto.IssueResolveOutput{Link: hostLink(seen.Ref, seen.ResourceSeen)}
	}
	if !here {
		if out, elsewhere := s.resolveElsewhere(ctx, agentproto.IssueResolveInput{Text: ref.Address()}); elsewhere == nil && out.Note == "" {
			return out
		}
	}
	out := agentproto.IssueResolveOutput{Link: hostLink(ref, agentproto.ResourceSeen{Number: ref.Number})}
	if ref.Kind != codehost.Branch && ref.Kind != codehost.Code { // of these there is nothing to read
		out.Note = err.Error()
	}
	return out
}

// hostLink is the link to something on a code host.
func hostLink(ref codehost.Ref, seen agentproto.ResourceSeen) agentproto.ResourceLink {
	r := agentproto.Resource{ID: ref.Address()}
	switch ref.Kind {
	case codehost.Request:
		r.Kind = agentproto.ResourceRequest
	case codehost.Issue:
		r.Kind = agentproto.ResourceHostIssue
	case codehost.Commit:
		r = agentproto.Resource{Kind: agentproto.ResourceCommit, ID: ref.Name, Repo: ref.Repo.Address()}
	case codehost.Branch:
		r = agentproto.Resource{Kind: agentproto.ResourceBranch, ID: ref.Name, Repo: ref.Repo.Address()}
	case codehost.Code:
		r = agentproto.Resource{Kind: agentproto.ResourceCode, ID: ref.Name, Repo: ref.Repo.Address()}
	}
	if seen.Title == "" {
		seen.Title = ref.Short()
		if ref.Kind == codehost.Code {
			_, seen.Title, _ = strings.Cut(ref.Name, ":")
		}
	}
	return agentproto.ResourceLink{Resource: r, ResourceSeen: seen}
}

// resolveInProject finds what a text names in a project: #12, a commit, a
// branch, a worktree, a file, or a place in one. The computer that has the
// project looks. tried is false when the text can name none of these.
func (s *Service) resolveInProject(ctx context.Context, in agentproto.IssueResolveInput) (out agentproto.IssueResolveOutput, tried bool, err error) {
	if p := in.Project; p != nil && p.Device != "" && p.Device != s.thisComputer() && !in.Here {
		err := s.callAgentAPI(ctx, p.Device, "agent.issue.resolve", in, &out)
		if errors.Is(err, ErrPeerOffline) {
			err = fmt.Errorf("%s has the project and is not connected", s.computerName(p.Device))
		}
		return out, true, err
	}
	dir := in.Dir
	if dir == "" && in.Project != nil {
		if p, ok := s.store.FindProject(in.Project.ID); ok {
			dir = p.RootPath
		}
	}
	path := in.Text
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, filepath.FromSlash(path))
	}
	may := func(kinds ...string) bool { return in.Kind == "" || slices.Contains(kinds, in.Kind) }
	now := s.nowMs()

	if may(agentproto.ResourceFile, agentproto.ResourceWorktree) && (dir != "" || filepath.IsAbs(in.Text)) {
		if info, err := os.Stat(path); err == nil {
			kind := agentproto.ResourceFile
			if _, err := os.Lstat(filepath.Join(path, ".git")); info.IsDir() && err == nil {
				kind = agentproto.ResourceWorktree
			}
			if in.Kind == "" || in.Kind == kind {
				return agentproto.IssueResolveOutput{Link: agentproto.ResourceLink{
					Resource:     agentproto.Resource{Kind: kind, Device: s.thisComputer(), ID: path},
					ResourceSeen: agentproto.ResourceSeen{Title: filepath.Base(path), SeenAtMs: now},
				}}, true, nil
			}
		}
	}
	repo, err := gitfacts.Open(ctx, dir)
	if dir == "" || err != nil {
		return out, false, nil
	}
	remotes := codehost.Remotes(ctx, repo.Remotes)
	inRepo := func(kind, id, title string) (agentproto.IssueResolveOutput, bool, error) {
		r := agentproto.Resource{Kind: kind, ID: id, Device: s.thisComputer()}
		if len(remotes) > 0 {
			r.Repo = remotes[0].Address()
		}
		return agentproto.IssueResolveOutput{Link: agentproto.ResourceLink{Resource: r, ResourceSeen: agentproto.ResourceSeen{Title: title, SeenAtMs: now}}}, true, nil
	}
	if len(remotes) > 0 && may(agentproto.ResourceRequest, agentproto.ResourceHostIssue) && strings.ContainsAny(in.Text[:1], "#!") {
		site, known := s.issues.hosts.Site(remotes[0].Host)
		if ref, ok := codehost.ParseShort(in.Text, remotes[0], cmp.Or(site, codehost.GitHub)); ok {
			if !known {
				return out, true, &codehost.ErrSignIn{Host: remotes[0].Host, Site: codehost.GitHub}
			}
			return s.resolveOnHost(ctx, ref, in.Here), true, nil
		}
	}
	if commitHashRE.MatchString(in.Text) && may(agentproto.ResourceCommit) {
		if c, err := gitfacts.Read(ctx, dir, in.Text); err == nil {
			return inRepo(agentproto.ResourceCommit, c.ID, c.Subject)
		}
	}
	if may(agentproto.ResourceBranch) && gitfacts.HasBranch(ctx, dir, in.Text) {
		return inRepo(agentproto.ResourceBranch, in.Text, in.Text)
	}
	if m := codePlaceRE.FindStringSubmatch(in.Text); m != nil && may(agentproto.ResourceCode) {
		file := m[1]
		if !filepath.IsAbs(file) {
			file = filepath.Join(dir, filepath.FromSlash(file))
		}
		rel, err := filepath.Rel(repo.Root, file)
		head, headErr := gitfacts.Read(ctx, dir, "HEAD")
		if _, statErr := os.Stat(file); err == nil && headErr == nil && statErr == nil && filepath.IsLocal(rel) {
			place := filepath.ToSlash(rel) + "#L" + m[2]
			if m[3] != "" {
				place += "-L" + m[3]
			}
			return inRepo(agentproto.ResourceCode, head.ID+":"+place, place)
		}
	}
	return out, false, nil
}

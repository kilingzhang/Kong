package chat

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// linkPlace is where the files are that a text names.
type linkPlace struct {
	// files is the computer with the folder at root, and chat the one that
	// keeps the chat, where the agent has files of its own.
	files, chat, root string
	// remote says that the files are read through that computer's server.
	remote bool
}

type linkAnswer struct {
	url string
	ok  bool
}

// placeLinks is where the texts at a place lead, and a number that is another
// one whenever some of them may lead elsewhere.
type placeLinks struct {
	rev   uint32
	known map[string]linkAnswer
	// waiting has the texts that the computer was asked about.
	waiting map[string]bool
}

// linkStore keeps where texts lead, as the same ones show again and again.
type linkStore struct {
	places map[linkPlace]*placeLinks
	revs   uint32
}

const linkPlacesKept, linksKept = 64, 2048

func (k *linkStore) at(place linkPlace) *placeLinks {
	if known := k.places[place]; known != nil {
		return known
	}
	if k.places == nil || len(k.places) >= linkPlacesKept {
		k.places = map[linkPlace]*placeLinks{}
	}
	k.revs++
	known := &placeLinks{rev: k.revs, known: map[string]linkAnswer{}, waiting: map[string]bool{}}
	k.places[place] = known
	return known
}

// InvalidateCodeLinkCachesForServer has texts about a computer's files looked at
// again, as some of them may lead elsewhere than they did.
func (a *Controller) InvalidateCodeLinkCachesForServer(serverID string) {
	if a == nil {
		return
	}
	sid := pathfmt.NormalizeServerID(serverID)
	for place := range a.links.places {
		if place.files == sid || place.chat == sid {
			delete(a.links.places, place)
		}
	}
}

// linksNow is what the links of a text go by. It is another value as soon as one
// of them may lead elsewhere.
type linksNow struct {
	linkPlace
	rev   uint32
	tasks uint64
}

func (n linksNow) number() int { return int(uint64(n.rev)<<32 | n.tasks&0xffffffff) }

// linksOf follows where the files are that the texts of a block name. Root is the
// folder they are in, that of the block's project if empty.
func (a *Controller) linksOf(blockID, root string) func() linksNow {
	return ui.NewMemo(live.Of(func() linksNow {
		files, chat := a.blockServers(blockID)
		place := linkPlace{
			files: pathfmt.NormalizeServerID(files), chat: pathfmt.NormalizeServerID(chat),
			root: root, remote: a.gwMgr.UsesGatewayFS(files),
		}
		if root == "" && blockID != "" {
			place.root = a.agentBlockProjectRoot(blockID, "")
		}
		now := linksNow{linkPlace: place, rev: a.linksSettled(place)}
		if issues := a.Host.Issues(); issues != nil {
			now.tasks = issues.Rev()
		}
		return now
	})).Get
}

// textLink returns where text written in a chat leads, in code or outside it. An
// address of a task leads there when the task does, which is how a link to one
// that is not there becomes plain text (workbench.LiveLinks).
func (a *Controller) textLink(at linkPlace, text string) (string, bool) {
	if address, ok := a.Host.TaskNamed(text); ok {
		return address, true
	}
	if _, ok := agentproto.ParseIssueURI(text); ok {
		_, there := a.Host.TaskAt(text)
		return text, there
	}
	links := a.links.at(at)
	if known, ok := links.known[text]; ok {
		return known.url, known.ok
	}
	dest, ok, pending := a.resolveLink(at, text)
	if len(links.known)+len(links.waiting) >= linksKept {
		clear(links.known)
		clear(links.waiting)
	}
	if pending {
		links.waiting[text] = true
	} else {
		links.known[text] = linkAnswer{dest, ok}
	}
	return dest, ok
}

func (a *Controller) resolveLink(at linkPlace, text string) (dest string, ok, pending bool) {
	return kit.TextLinkResolver{
		Roots:  []string{at.root},
		Remote: at.remote,
		Probe: func(path string) (pathfmt.PathStat, bool) {
			_, stat, pending := a.pathServer(at.files, at.chat, at.root, path)
			return stat, pending
		},
	}.Resolve(text)
}

// linksSettled takes in what computers answered about the texts at a place, and
// returns the number of its links now.
func (a *Controller) linksSettled(at linkPlace) uint32 {
	links := a.links.at(at)
	for text := range links.waiting {
		dest, ok, pending := a.resolveLink(at, text)
		if pending {
			continue
		}
		delete(links.waiting, text)
		if links.known[text] = (linkAnswer{dest, ok}); ok {
			a.links.revs++
			links.rev = a.links.revs
		}
	}
	return links.rev
}

// findLinks finds the paths and the names of tasks in prose that lead somewhere.
// A place in it can be read in several ways: the first that leads somewhere is
// the link.
func (a *Controller) findLinks(at linkPlace, text string) (found []markdown.Found) {
	for _, readings := range append(kit.ScanTextTasks(text), kit.ScanTextPaths(text)...) {
		for _, part := range readings {
			if dest, ok := a.textLink(at, text[part.Start:part.End]); ok {
				found = append(found, markdown.Found{Start: part.Start, End: part.End, Dest: dest})
				break
			}
		}
	}
	return found
}

// linkTip is what shows while the pointer rests on a link to a task, whose
// address says nothing to a person: its title, its name and its stage. Other
// links have none, and show their address.
func (a *Controller) linkTip(dest string) func(tip ui.Element) {
	task, ok := a.Host.TaskAt(dest)
	if !ok {
		return nil
	}
	return func(tip ui.Element) {
		tone := kit.TooltipLook(tip)
		tip.Style(s.Direction(s.Vertical), s.Gap(1)).Children(func() {
			ui.Text(task.Title).Style(s.MaxLines(2))
			name := task.Name
			if task.Standing != "" {
				name += " · " + task.Standing
			}
			ui.Text(name).Style(s.TextColor(tone.Alpha(0.7)), s.SingleLine(true))
		})
	}
}

// recheckTextLinks looks again for what a session's computer did not have,
// once a turn that may have made it ends.
func (a *Controller) recheckTextLinks(sessionID string) {
	chatServerID, _ := kit.SplitServerEntityID(sessionID)
	serverID := chatServerID
	if sess, ok := a.AgentFindSession(sessionID); ok && sess.ProjectHost != "" {
		serverID = kit.SessionFilesServerID(sess)
		a.gwMgr.ForgetMissingPaths(chatServerID)
	}
	a.gwMgr.ForgetMissingPaths(serverID)
	a.InvalidateCodeLinkCachesForServer(serverID)
}

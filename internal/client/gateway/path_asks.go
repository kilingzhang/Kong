package gateway

import (
	"context"
	"slices"
	"sync"
	"time"

	"kong/internal/client/agentchat"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
)

const (
	// pathAskWait is how long a question about a path waits for others: a
	// frame asks about all paths it draws within it.
	pathAskWait = 4 * time.Millisecond
	pathsPerAsk = 200
)

// pathAsks gathers the paths whose state the windows want to know, so that
// one request brings the answers to all of them. On a long road each request
// takes a fifth of a second.
type pathAsks struct {
	mu      sync.Mutex
	waiting map[string]*pathAsk // by server
}

type pathAsk struct {
	gen   uint64
	paths []string
}

type pathAnswer struct {
	path string
	stat pathfmt.PathStat
	// never means that the path cannot name anything on that computer, such as
	// a Windows path on a Mac.
	never bool
	err   error
}

// askAboutPath sends a question off together with those that follow at once.
func (g *Manager) askAboutPath(sid, path string, gen uint64) {
	asks := &g.pathAsks
	asks.mu.Lock()
	defer asks.mu.Unlock()
	if ask := asks.waiting[sid]; ask != nil && ask.gen == gen {
		ask.paths = append(ask.paths, path)
		return
	}
	ask := &pathAsk{gen: gen, paths: []string{path}}
	if asks.waiting == nil {
		asks.waiting = make(map[string]*pathAsk)
	}
	asks.waiting[sid] = ask
	time.AfterFunc(pathAskWait, func() {
		asks.mu.Lock()
		if asks.waiting[sid] == ask {
			delete(asks.waiting, sid)
		}
		paths := ask.paths
		asks.mu.Unlock()
		for part := range slices.Chunk(paths, pathsPerAsk) {
			go func() {
				answers := g.askAboutPaths(context.Background(), sid, part)
				g.host.PostHubUIUpdate(func() { g.keepPathAnswers(sid, gen, answers) })
			}()
		}
	})
}

// askAboutPaths asks a server what paths name.
func (g *Manager) askAboutPaths(ctx context.Context, sid string, paths []string) []pathAnswer {
	var out kongrpc.FSStatOutput
	err := g.CallServerNode(ctx, sid, "fs.stat", kongrpc.FSStatInput{Path: paths[0], Paths: paths[1:]}, &out)
	answers := make([]pathAnswer, len(paths))
	answers[0] = pathAnswer{
		path:  paths[0],
		stat:  pathStatOf(out.Exists, out.IsDir || out.Kind == "directory", out.Path),
		never: err == nil && out.Kind == "missing" && out.Path == "",
		err:   err,
	}
	rest := answers[1:]
	for i := range rest {
		rest[i].path = paths[i+1]
	}
	switch {
	case err != nil && !isTerminalBadStatError(err):
		for i := range rest {
			rest[i].err = err
		}
	case len(out.Paths) == len(rest):
		for i, named := range out.Paths {
			rest[i].stat = pathStatOf(named.Kind != "missing", named.Kind == "directory", named.Path)
			rest[i].never = named.Kind == "missing" && named.Path == ""
		}
	default:
		// An older Kong answers for the first path only.
		var asking sync.WaitGroup
		for i := range rest {
			asking.Go(func() {
				remoteCodeLinkStatSem <- struct{}{}
				defer func() { <-remoteCodeLinkStatSem }()
				rest[i] = g.askAboutPaths(ctx, sid, []string{rest[i].path})[0]
			})
		}
		asking.Wait()
	}
	return answers
}

func pathStatOf(exists, isDir bool, path string) pathfmt.PathStat {
	switch {
	case !exists:
		return pathfmt.PathStat{}
	case isDir:
		return pathfmt.PathStat{Kind: pathfmt.PathDir, Path: path}
	}
	return pathfmt.PathStat{Kind: pathfmt.PathFile, Path: path}
}

// keepPathAnswers puts what a server said about paths where the windows look.
func (g *Manager) keepPathAnswers(sid string, gen uint64, answers []pathAnswer) {
	if g.fsCache.RemoteCodeLinkStatCache == nil {
		g.fsCache.RemoteCodeLinkStatCache = make(map[string]*agentchat.RemoteStatEntry)
	}
	known := g.fsCache.RemoteCodeLinkStatCache
	if g.ServerGenFor(sid) != gen {
		for _, answer := range answers {
			if cur := known[pathfmt.QualifyServerEntityID(sid, answer.path)]; cur != nil {
				cur.Loading = false
			}
		}
		return
	}
	now := time.Now()
	changed, first := false, false
	for _, answer := range answers {
		key := pathfmt.QualifyServerEntityID(sid, answer.path)
		var before agentchat.RemoteStatEntry
		if cur := known[key]; cur != nil {
			before = *cur
		}
		if answer.err != nil && !isTerminalBadStatError(answer.err) {
			fails := before.FailCount + 1
			known[key] = &agentchat.RemoteStatEntry{
				Stat:        before.Stat,
				Loaded:      before.Loaded,
				CheckedAt:   now,
				NextCheckAt: now.Add(min(remoteCodeLinkStatMinBackoff<<min(fails-1, 8), remoteCodeLinkStatMaxBackoff)),
				FailCount:   fails,
			}
			continue
		}
		ttl := remoteCodeLinkStatOKTTL
		if answer.err == nil && answer.stat.Kind == pathfmt.PathMissing {
			ttl = remoteCodeLinkStatMissingTTL
		}
		next := now.Add(ttl)
		if answer.never {
			next = time.Time{}
		}
		known[key] = &agentchat.RemoteStatEntry{Stat: answer.stat, Loaded: true, CheckedAt: now, NextCheckAt: next}
		first = first || !before.Loaded
		changed = changed || before.Stat.Kind != answer.stat.Kind
	}
	if changed {
		g.host.InvalidateAgentCodeLinkCachesForServer(sid)
	}
	// The first "not there" sends PathOnEither to the other computer.
	if changed || first {
		g.host.InvalidateAllWindows()
	}
}

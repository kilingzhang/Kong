//go:build !ios && !android

package agentsvc

import (
	"context"
	"reflect"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// Codex runs a hook of a project only after the user approved it. For a project
// on another computer Kong keeps the approvals with its reference to the
// project, and shows the project's own hooks in place of the Kong commands that
// stand for them.

// projectHooks asks the project's computer for the hooks the project has now.
func (s *Service) projectHooks(ctx context.Context, q hooksQuery) ([]kongproto.ProjectHook, error) {
	ask := s.attachedHooks().ProjectSetup
	if ask == nil {
		return nil, ErrUnsupportedCapability
	}
	var setup kongproto.ProjectSetup
	err := s.withProjectFolder(ctx, *q.borrower, q.project, func(sess agentproto.Session, _ agentproto.Project) (err error) {
		setup, err = ask(ctx, sess.ID, q.engine)
		return err
	})
	if err != nil {
		return nil, err
	}
	if p := s.borrowedProject(q.borrower.ID); p != nil && p.Engine == q.engine && !reflect.DeepEqual(p.Setup.Hooks, setup.Hooks) {
		p.changed.Store(true)
	}
	return setup.Hooks, nil
}

func isProjectHook(hooks []kongproto.ProjectHook, id string) bool {
	return slices.ContainsFunc(hooks, func(h kongproto.ProjectHook) bool { return h.ID == id })
}

// chooseProjectHooks keeps what the user decided. Agents that work on the
// project get it with their next turn.
func (s *Service) chooseProjectHooks(q hooksQuery, choose func(map[string]agentproto.HookChoice)) error {
	snap, err := s.store.ChooseProjectHooks(q.project.ID, choose)
	if err != nil {
		return err
	}
	s.notifyIndexChanged(snap)
	s.elsewhere.borrowed.mu.Lock()
	defer s.elsewhere.borrowed.mu.Unlock()
	for _, p := range s.elsewhere.borrowed.byID {
		if p.ProjectID == q.project.ID && p.Engine == agentproto.EngineCodex {
			p.changed.Store(true)
		}
	}
	return nil
}

// withProjectHooks puts the hooks of the project into what the agent lists.
// listErr is why they could not be asked for.
func (s *Service) withProjectHooks(q hooksQuery, res agentproto.HooksListResult, hooks []kongproto.ProjectHook, listErr error) agentproto.HooksListResult {
	for i := range res.Data {
		res.Data[i].Hooks = slices.DeleteFunc(res.Data[i].Hooks, func(h agentproto.HookInfo) bool {
			return strings.Contains(h.Command, projectHookCommand)
		})
	}
	entry := agentproto.HooksListEntry{Cwd: q.project.OwnRoot(), Hooks: []agentproto.HookInfo{}}
	if listErr != nil {
		entry.Errors = []agentproto.HooksErrorInfo{{Message: listErr.Error()}}
	}
	var choices map[string]agentproto.HookChoice
	if ref, ok := s.store.ProjectReference(q.project.ID); ok {
		choices = ref.Host.Hooks
	}
	for _, h := range hooks {
		kind, _ := h.Handler["type"].(string)
		info := agentproto.HookInfo{
			Key:         h.ID,
			EventName:   strings.ToLower(h.Event[:1]) + h.Event[1:],
			HandlerType: firstNonEmptyString(kind, "command"),
			Command:     h.Shows,
			Matcher:     h.Matcher,
			Source:      "project",
			Enabled:     !choices[h.ID].Off,
			CurrentHash: h.ID,
			TrustStatus: agentproto.HookTrustUntrusted,
		}
		if choices[h.ID].Approved {
			info.TrustStatus = agentproto.HookTrustTrusted
		}
		info.StatusMessage, _ = h.Handler["statusMessage"].(string)
		if seconds, ok := h.Handler["timeout"].(float64); ok && seconds > 0 {
			info.TimeoutSec = uint64(seconds)
		}
		entry.Hooks = append(entry.Hooks, info)
	}
	res.Data = append([]agentproto.HooksListEntry{entry}, res.Data...)
	return res
}

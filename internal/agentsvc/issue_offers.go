//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/gitfacts"
	"kong/internal/codehost"
)

// maxIssueOffers is how many commits or files a list offers to pick from.
const maxIssueOffers = 30

// OffersForIssue lists what a project has of a kind that a task can link. The
// computer that has the project looks.
func (s *Service) OffersForIssue(ctx context.Context, in agentproto.IssueOffersInput) (agentproto.IssueOffersOutput, error) {
	var out agentproto.IssueOffersOutput
	if in.Project == nil {
		return out, errors.New("the task belongs to no project")
	}
	if in.Project.Device != "" && in.Project.Device != s.thisComputer() {
		return out, s.callAgentAPI(ctx, in.Project.Device, "agent.issue.offers", in, &out)
	}
	proj, ok := s.store.FindProject(in.Project.ID)
	if !ok || proj.IsElsewhere() {
		return out, errors.New("this computer does not have the project any more")
	}
	ctx, cancel := context.WithTimeout(ctx, issueResolveWait)
	defer cancel()
	repo, err := gitfacts.Open(ctx, proj.RootPath)
	if err != nil {
		return out, err
	}
	words, now := strings.Fields(in.Text), s.nowMs()
	switch in.Kind {
	case agentproto.ResourceCommit:
		all, err := gitfacts.Recent(ctx, repo.Root, words, maxIssueOffers)
		if err != nil {
			return out, err
		}
		address := ""
		if remotes := codehost.Remotes(ctx, repo.Remotes); len(remotes) > 0 {
			address = remotes[0].Address()
		}
		for _, c := range all {
			out.Links = append(out.Links, agentproto.ResourceLink{
				Resource:     agentproto.Resource{Kind: agentproto.ResourceCommit, Device: s.thisComputer(), ID: c.ID, Repo: address},
				ResourceSeen: agentproto.ResourceSeen{Title: c.Subject, SeenAtMs: c.AtMs},
			})
		}
	case agentproto.ResourceFile:
		all, err := gitfacts.FilesNamed(ctx, repo.Root, words, maxIssueOffers)
		if err != nil {
			return out, err
		}
		for _, rel := range all {
			out.Links = append(out.Links, agentproto.ResourceLink{
				Resource:     agentproto.Resource{Kind: agentproto.ResourceFile, Device: s.thisComputer(), ID: filepath.Join(repo.Root, filepath.FromSlash(rel))},
				ResourceSeen: agentproto.ResourceSeen{Title: rel, SeenAtMs: now},
			})
		}
	default:
		return out, errors.New("only commits and files are listed")
	}
	return out, nil
}

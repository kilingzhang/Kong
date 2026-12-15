//go:build !ios && !android

package remote

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

func buildRemotePrompt(req agentsvc.ProviderTurnRequest) string {
	var buf bytes.Buffer
	if req.Handoff != nil {
		buf.WriteString(agentsvc.FormatHandoffContext(*req.Handoff))
		buf.WriteString("\n\n")
	}
	for _, extra := range req.AppendContext {
		if trimmed := strings.TrimSpace(extra); trimmed != "" {
			if !strings.Contains(trimmed, "<kong_scheduler_context>") {
				buf.WriteString("<kong_scheduler_context>\n")
				buf.WriteString(trimmed)
				buf.WriteString("\n</kong_scheduler_context>\n\n")
			} else {
				buf.WriteString(trimmed)
				buf.WriteString("\n\n")
			}
		}
	}
	buf.WriteString(req.Prompt)
	return buf.String()
}

// attachedMediaLimit is what the files of one message may hold together. They
// travel as text in one request, which kongproto.MaxRequestBytes bounds.
const attachedMediaLimit = 11 << 20

// attachedMedia makes the files of a turn reach the computer that runs the
// agent: one inside the workspace by its relative path, since the workspace is
// mounted there, and any other with its content.
func attachedMedia(cwd string, media []agentproto.MediaInput) ([]agentproto.MediaInput, error) {
	out := make([]agentproto.MediaInput, 0, len(media))
	left := int64(attachedMediaLimit)
	for _, m := range media {
		if m.Path == "" || strings.Contains(m.Path, "://") {
			out = append(out, m)
			continue
		}
		if rel, ok := workspacePath(cwd, m.Path); ok {
			m.Path = rel
			out = append(out, m)
			continue
		}
		name := filepath.Base(m.Path)
		info, err := os.Stat(m.Path)
		if err != nil {
			return nil, fmt.Errorf("attached file %q: %w", name, err)
		}
		if left -= info.Size(); left < 0 {
			return nil, fmt.Errorf("the attached files are too large to send to the other computer (%d MB at most in one message); put %q into the project folder instead", attachedMediaLimit>>20, name)
		}
		raw, err := os.ReadFile(m.Path)
		if err != nil {
			return nil, fmt.Errorf("attached file %q: %w", name, err)
		}
		m.Name = firstNonEmpty(m.Name, name)
		m.URL = "data:" + firstNonEmpty(m.MimeType, "application/octet-stream") + ";base64," + base64.StdEncoding.EncodeToString(raw)
		m.Path = ""
		out = append(out, m)
	}
	return out, nil
}

// workspacePath returns path relative to the workspace, which the computer that
// runs the agent mounts somewhere else.
func workspacePath(cwd, path string) (string, bool) {
	rel := filepath.Clean(path)
	if filepath.IsAbs(rel) {
		var err error
		if rel, err = filepath.Rel(cwd, rel); err != nil {
			return "", false
		}
	}
	return filepath.ToSlash(rel), filepath.IsLocal(rel)
}

// attachedSkills names the skills of a turn without their paths. The computer
// that runs the agent finds a skill of the project in the mounted workspace and
// a personal one among its own.
func attachedSkills(skills []agentproto.SkillInput) []agentproto.SkillInput {
	out := make([]agentproto.SkillInput, 0, len(skills))
	for _, sk := range skills {
		known := slices.ContainsFunc(out, func(o agentproto.SkillInput) bool { return strings.EqualFold(o.Name, sk.Name) })
		if strings.TrimSpace(sk.Name) != "" && !known {
			sk.Path = ""
			out = append(out, sk)
		}
	}
	return out
}

// attachedMentions gives mentioned files as paths relative to the workspace. A
// file outside it does not exist on the other computer, so it stays a name in
// the prompt.
func attachedMentions(cwd string, mentions []agentproto.MentionInput) []agentproto.MentionInput {
	out := make([]agentproto.MentionInput, 0, len(mentions))
	for _, m := range mentions {
		if !strings.Contains(m.Path, "://") {
			rel, ok := workspacePath(cwd, m.Path)
			if !ok {
				continue
			}
			m.Path = rel
		}
		out = append(out, m)
	}
	return out
}

func buildRemoteUserInputArguments(questions []agentproto.PendingQuestion) json.RawMessage {
	type optJSON struct {
		Label       string `json:"label"`
		Description string `json:"description,omitempty"`
		Preview     string `json:"preview,omitempty"`
	}
	type questionJSON struct {
		ID          string    `json:"id"`
		Header      string    `json:"header,omitempty"`
		Question    string    `json:"question"`
		MultiSelect bool      `json:"multiSelect,omitempty"`
		ChoicesOnly bool      `json:"choicesOnly,omitempty"`
		Options     []optJSON `json:"options,omitempty"`
	}
	out := make([]questionJSON, 0, len(questions))
	for _, q := range questions {
		opts := make([]optJSON, 0, len(q.Options))
		for _, o := range q.Options {
			opts = append(opts, optJSON{
				Label:       o.Label,
				Description: o.Description,
				Preview:     o.Preview,
			})
		}
		out = append(out, questionJSON{
			ID:          q.ID,
			Header:      q.Header,
			Question:    q.Question,
			MultiSelect: q.IsMultiSelect,
			ChoicesOnly: !q.AllowsTypedAnswer(),
			Options:     opts,
		})
	}
	raw, _ := json.Marshal(map[string]any{"questions": out})
	return raw
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

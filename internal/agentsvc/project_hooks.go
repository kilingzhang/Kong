//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// blockingEvents are those where a hook can stop what the agent is about to do.
var blockingEvents = []string{"PreToolUse", "PermissionRequest", "UserPromptSubmit"}

// RunProjectHook runs a hook of the project of a session on the project's
// computer. input is what the agent wrote to the hook, and the answer is what
// the agent would get from it.
func (s *Service) RunProjectHook(ctx context.Context, sessionID, hookID, input string) (kongproto.ProjectHookOutput, error) {
	run := s.attachedHooks().ProjectHook
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok || sess.ProjectHost == "" || run == nil {
		return kongproto.ProjectHookOutput{}, fmt.Errorf("session %q does not work in a project of another computer", sessionID)
	}
	p := s.borrowedProject(sessionID)
	if p == nil {
		return kongproto.ProjectHookOutput{}, fmt.Errorf("the agent of session %q does not run", sessionID)
	}
	at := slices.IndexFunc(p.Setup.Hooks, func(h kongproto.ProjectHook) bool { return h.ID == hookID })
	if at < 0 {
		return kongproto.ProjectHookOutput{}, fmt.Errorf("the project has no hook %q", hookID)
	}
	hook := p.Setup.Hooks[at]
	input, original, wanted := p.hookInput(hook, input)
	if !wanted {
		return kongproto.ProjectHookOutput{}, nil
	}
	out, err := run(ctx, sessionID, kongproto.ProjectHookInput{Engine: p.Engine, ID: hookID, Input: input})
	if err != nil {
		if apiErr, ok := kongproto.AsAPIError(err); ok && apiErr.Status == http.StatusNotFound {
			// The agent starts again with the hooks the project has now.
			p.changed.Store(true)
		}
		// What a hook could have stopped does not happen without it.
		code := 1
		if slices.Contains(blockingEvents, hook.Event) {
			code = 2
		}
		return kongproto.ProjectHookOutput{ExitCode: code, Stderr: "A hook of the project did not run on the project's computer: " + err.Error()}, nil
	}
	if out.Before != "" || hook.Event == "SessionStart" {
		p.mu.Lock()
		if p.before == nil {
			p.before = make(map[string]string)
		}
		p.before[hookID] = out.Before
		p.mu.Unlock()
	}
	if original != nil {
		out.Stdout = hookAnswer(out.Stdout, original)
	}
	return out, nil
}

// hookInput writes a call of one of the workspace tools as the call it stands
// for, which is the one the hook knows. original is then the call as it was.
// wanted is false when the hook does not ask for such a call.
func (p *BorrowedProject) hookInput(h kongproto.ProjectHook, input string) (out string, original map[string]any, wanted bool) {
	var event map[string]any
	if json.Unmarshal([]byte(input), &event) != nil {
		return input, nil, true
	}
	tool, _ := event["tool_name"].(string)
	args, _ := event["tool_input"].(map[string]any)
	call, ok := p.Call(tool, args)
	if !ok {
		return input, nil, true
	}
	if !hookMatches(h.Matcher, call.Tool) {
		return "", nil, false
	}
	if condition, _ := h.Handler["if"].(string); condition != "" && !call.Matches(condition, true) {
		return "", nil, false
	}
	event["tool_name"], event["tool_input"] = call.Tool, call.Input
	if call.Cwd != "" {
		event["cwd"] = call.Cwd
	}
	if answer, ok := event["tool_response"]; ok {
		event["tool_response"] = p.toolResponse(call.Tool, answer)
	}
	raw, err := json.Marshal(event)
	if err != nil {
		return input, nil, true
	}
	return string(raw), args, true
}

// toolResponse is the answer of a workspace tool as the tool it stands for
// gives it.
func (p *BorrowedProject) toolResponse(tool string, answer any) any {
	result := toolResult(answer)
	if result == nil {
		return answer
	}
	textOf := func(key string) string { s, _ := result[key].(string); return s }
	if tool == "Bash" {
		if p.Engine == agentproto.EngineCodex {
			return textOf("stdout") + textOf("stderr")
		}
		timedOut, _ := result["timed_out"].(bool)
		return map[string]any{"stdout": textOf("stdout"), "stderr": textOf("stderr"), "interrupted": timedOut, "isImage": false}
	}
	var lines, files []string
	matches, _ := result["matches"].([]any)
	for _, one := range matches {
		match, _ := one.(map[string]any)
		file, _ := match["path"].(string)
		if !slices.Contains(files, file) {
			files = append(files, file)
		}
		lines = append(lines, fmt.Sprintf("%s:%v:%v", file, match["line"], match["text"]))
	}
	if tool == "Glob" {
		return map[string]any{"filenames": files, "numFiles": len(files), "truncated": result["truncated"] == true}
	}
	return map[string]any{"mode": "content", "filenames": files, "numFiles": len(files), "content": strings.Join(lines, "\n")}
}

// toolResult finds the JSON object a workspace tool answered with, in whatever
// the agent wrapped it.
func toolResult(v any) map[string]any {
	switch v := v.(type) {
	case string:
		var out map[string]any
		if json.Unmarshal([]byte(v), &out) == nil {
			return toolResult(out)
		}
	case []any:
		for _, one := range v {
			if out := toolResult(one); out != nil {
				return out
			}
		}
	case map[string]any:
		for _, key := range []string{"exit_code", "matches", "action", "output"} {
			if _, ok := v[key]; ok {
				return v
			}
		}
		for _, key := range []string{"text", "content", "structuredContent"} {
			if out := toolResult(v[key]); out != nil {
				return out
			}
		}
	}
	return nil
}

// hookAnswer puts a call that a hook changed into the words of the workspace
// tool again. original is the call as the agent made it.
func hookAnswer(stdout string, original map[string]any) string {
	var answer map[string]any
	if json.Unmarshal([]byte(stdout), &answer) != nil {
		return stdout
	}
	specific, _ := answer["hookSpecificOutput"].(map[string]any)
	decision, _ := specific["decision"].(map[string]any)
	found := false
	for _, holder := range []map[string]any{specific, decision} {
		changed, ok := holder["updatedInput"].(map[string]any)
		if !ok {
			continue
		}
		found = true
		if own := changedCall(original, changed); own != nil {
			holder["updatedInput"] = own
		} else {
			delete(holder, "updatedInput")
		}
	}
	if !found {
		return stdout
	}
	raw, err := json.Marshal(answer)
	if err != nil {
		return stdout
	}
	return string(raw)
}

// changedCall is original with the changes of a hook, or nil when the tool has
// no words for them.
func changedCall(original, changed map[string]any) map[string]any {
	out := maps.Clone(original)
	if command, ok := changed["command"].(string); ok {
		if original["action"] != nil {
			return nil
		}
		delete(out, "argv")
		out["command"] = command
		if ms, ok := changed["timeout"]; ok {
			out["timeout_ms"] = ms
		}
		return out
	}
	if pattern, ok := changed["pattern"].(string); ok {
		out["query"] = pattern
		for _, key := range []string{"path", "glob"} {
			if value, ok := changed[key]; ok {
				out[key] = value
			}
		}
		return out
	}
	return nil
}

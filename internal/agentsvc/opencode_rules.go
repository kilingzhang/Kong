//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
)

// openCodeRule is one permission rule of an OpenCode project. The last rule
// that is about a call decides.
type openCodeRule struct {
	Action   string `json:"action"`
	Resource string `json:"resource"`
	Effect   string `json:"effect"` // "allow", "ask" or "deny"
}

func (r openCodeRule) String() string { return r.Action + ": " + r.Resource }

// openCodeRules reads the rules of a project's settings the way OpenCode does:
// first the tools that are switched on or off, then "permission", then
// "permissions".
func openCodeRules(settings map[string]json.RawMessage) []openCodeRule {
	var out []openCodeRule
	eachMember(settings["tools"], func(tool string, raw json.RawMessage) {
		var on bool
		if json.Unmarshal(raw, &on) != nil {
			return
		}
		effect := "deny"
		if on {
			effect = "allow"
		}
		out = append(out, openCodeRule{Action: tool, Resource: "*", Effect: effect})
	})
	var all string
	if json.Unmarshal(settings["permission"], &all) == nil {
		out = append(out, openCodeRule{Action: "*", Resource: "*", Effect: all})
	}
	eachMember(settings["permission"], func(action string, raw json.RawMessage) {
		var effect string
		if json.Unmarshal(raw, &effect) == nil {
			out = append(out, openCodeRule{Action: action, Resource: "*", Effect: effect})
			return
		}
		eachMember(raw, func(resource string, raw json.RawMessage) {
			var effect string
			if json.Unmarshal(raw, &effect) == nil {
				out = append(out, openCodeRule{Action: action, Resource: resource, Effect: effect})
			}
		})
	})
	var written []openCodeRule
	if json.Unmarshal(settings["permissions"], &written) == nil {
		out = append(out, written...)
	}
	for i := range out {
		if out[i].Action == "bash" {
			out[i].Action = "shell"
		}
	}
	return out
}

// eachMember calls do for each entry of a JSON object, in the order they are
// written.
func eachMember(raw json.RawMessage, do func(name string, value json.RawMessage)) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if open, err := dec.Token(); err != nil || open != json.Delim('{') {
		return
	}
	for dec.More() {
		token, err := dec.Token()
		name, ok := token.(string)
		var value json.RawMessage
		if err != nil || !ok || dec.Decode(&value) != nil {
			return
		}
		do(name, value)
	}
}

// openCodePattern matches the patterns OpenCode writes its rules with: "*" is
// any text, and "git push *" is also "git push" alone.
func openCodePattern(pattern, text string, ignoreCase bool) bool {
	expr := regexp.QuoteMeta(strings.ReplaceAll(pattern, `\`, "/"))
	expr = strings.NewReplacer(`\*`, ".*", `\?`, ".").Replace(expr)
	if start, ok := strings.CutSuffix(expr, " .*"); ok {
		expr = start + "( .*)?"
	}
	flags := "(?s)"
	if ignoreCase {
		flags = "(?si)"
	}
	matched, _ := regexp.MatchString(flags+"^"+expr+"$", strings.ReplaceAll(text, `\`, "/"))
	return matched
}

// decideOpenCode says what the rules make of a call: "deny", "ask", "allow", or
// "" when they say nothing. rule is the one that decided.
func decideOpenCode(rules []openCodeRule, c ProjectCall) (decision, rule string) {
	action, sure := strings.ToLower(c.Tool), true
	pattern, _ := c.Input["pattern"].(string)
	about := []string{pattern}
	if c.Tool == "Bash" {
		action = "shell"
		about, sure = commandParts(c.OS, c.Command())
	}
	worse := map[string]int{"": 0, "allow": 1, "ask": 2, "deny": 3}
	for _, one := range about {
		for i := len(rules) - 1; i >= 0; i-- {
			if r := rules[i]; openCodePattern(r.Action, action, false) && openCodePattern(r.Resource, one, c.OS == "windows") {
				if worse[r.Effect] > worse[decision] {
					decision, rule = r.Effect, r.String()
				}
				break
			}
		}
	}
	if sure || decision == "ask" || decision == "deny" {
		return decision, rule
	}
	// The parts of the command are only a guess, so a rule that could be about
	// one of them has the user asked.
	for _, r := range rules {
		if r.Effect != "allow" && openCodePattern(r.Action, action, false) {
			return "ask", r.String()
		}
	}
	return decision, rule
}

package agentproto

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// What a custom rule of Auto Review does with an action it matches.
const (
	BotReviewAskFirst = "ask_first"
	BotReviewAllow    = "allow"
)

const (
	// MaxBotReviewRules is how many rules of each kind the user can keep.
	MaxBotReviewRules = 20
	// MaxBotReviewRuleRunes caps one rule.
	MaxBotReviewRuleRunes = 1000
	// BotReviewWaitMinutes is how long a card waits that work the user did not start raised.
	BotReviewWaitMinutes = 30
)

// Warnings an approval card can carry.
const (
	BotReviewCannotUndo = "cannot_undo"
	BotReviewSecurity   = "security"
	BotReviewSharesData = "shares_data"
)

// HandledByAutoReview marks an approval Auto Review answered, where
// HandlerAttribution says who did.
const HandledByAutoReview = "auto_review"

// BotReviewWarnings lists the warnings in display order.
var BotReviewWarnings = []string{BotReviewCannotUndo, BotReviewSecurity, BotReviewSharesData}

// How an approval card, or an action that never got one, ended.
const (
	BotReviewAllowed = "allowed"
	BotReviewSaved   = "saved" // allowed, and a rule allows the next one
	BotReviewDenied  = "denied"
	BotReviewExpired = "expired" // nobody answered, so the bot did not do it
	BotReviewClosed  = "closed"  // the user wrote something new, or changed Auto Review
	BotReviewBlocked = "blocked" // Auto Review stopped it without asking
)

// BotReviewRule is one custom rule in the user's own words.
type BotReviewRule struct {
	ID          string `json:"id"`
	Text        string `json:"text"`
	Action      string `json:"action"` // BotReviewAskFirst | BotReviewAllow
	CreatedAtMs int64  `json:"created_at_ms,omitempty"`
}

// BotReviewSettings is Auto Review as the user set it. All the user's
// computers keep the same one: the newest wins.
type BotReviewSettings struct {
	Off         bool            `json:"off,omitempty"`
	Rules       []BotReviewRule `json:"rules,omitempty"` // oldest first; kept, and not used, while off
	UpdatedAtMs int64           `json:"updated_at_ms,omitempty"`
}

// RulesFor lists the rules of one kind, oldest first.
func (s BotReviewSettings) RulesFor(action string) []BotReviewRule {
	var out []BotReviewRule
	for _, r := range s.Rules {
		if r.Action == action {
			out = append(out, r)
		}
	}
	return out
}

// LoosensOnly reports whether next differs from s only in Allow rules it adds.
func (s BotReviewSettings) LoosensOnly(next BotReviewSettings) bool {
	if s.Off != next.Off {
		return false
	}
	for _, r := range s.Rules {
		if have, ok := next.Rule(r.ID); !ok || have.Text != r.Text || have.Action != r.Action {
			return false
		}
	}
	return len(next.RulesFor(BotReviewAskFirst)) == len(s.RulesFor(BotReviewAskFirst))
}

// Rule finds a rule by its ID.
func (s BotReviewSettings) Rule(id string) (BotReviewRule, bool) {
	i := slices.IndexFunc(s.Rules, func(r BotReviewRule) bool { return r.ID == id })
	if i < 0 || id == "" {
		return BotReviewRule{}, false
	}
	return s.Rules[i], true
}

// Allows reports whether an Allow rule with exactly this text exists.
func (s BotReviewSettings) Allows(text string) bool {
	return text != "" && slices.ContainsFunc(s.Rules, func(r BotReviewRule) bool { return r.Action == BotReviewAllow && r.Text == text })
}

// WithRule returns the settings with r added, or changed when its ID is
// known. The rules of one kind are full at MaxBotReviewRules.
func (s BotReviewSettings) WithRule(r BotReviewRule) (BotReviewSettings, error) {
	r.Text = strings.TrimSpace(r.Text)
	if err := r.validate(); err != nil {
		return s, err
	}
	s.Rules = slices.Clone(s.Rules)
	i := slices.IndexFunc(s.Rules, func(o BotReviewRule) bool { return o.ID == r.ID })
	if (i < 0 || s.Rules[i].Action != r.Action) && len(s.RulesFor(r.Action)) >= MaxBotReviewRules {
		return s, &BotInvalidError{Field: "rules", Reason: fmt.Sprintf("at most %d rules of each kind", MaxBotReviewRules)}
	}
	if i < 0 {
		s.Rules = append(s.Rules, r)
	} else {
		r.CreatedAtMs = s.Rules[i].CreatedAtMs
		s.Rules[i] = r
	}
	return s, nil
}

// WithoutRule returns the settings without one rule.
func (s BotReviewSettings) WithoutRule(id string) BotReviewSettings {
	s.Rules = slices.DeleteFunc(slices.Clone(s.Rules), func(r BotReviewRule) bool { return r.ID == id })
	return s
}

// WithAlwaysAllow returns the settings with the Allow rule an approval card
// offered. A full list loses its oldest Allow rule.
func (s BotReviewSettings) WithAlwaysAllow(r BotReviewRule) (BotReviewSettings, error) {
	if s.Allows(r.Text) {
		return s, nil
	}
	r.Action = BotReviewAllow
	if have := s.RulesFor(BotReviewAllow); len(have) >= MaxBotReviewRules {
		s = s.WithoutRule(have[0].ID)
	}
	return s.WithRule(r)
}

// Validate checks settings an app sent.
func (s BotReviewSettings) Validate() error {
	seen := map[string]bool{}
	for _, r := range s.Rules {
		if r.ID == "" || seen[r.ID] {
			return &BotInvalidError{Field: "rules", Reason: "every rule needs its own id"}
		}
		seen[r.ID] = true
		if err := r.validate(); err != nil {
			return err
		}
	}
	for _, action := range []string{BotReviewAskFirst, BotReviewAllow} {
		if len(s.RulesFor(action)) > MaxBotReviewRules {
			return &BotInvalidError{Field: "rules", Reason: fmt.Sprintf("at most %d rules of each kind", MaxBotReviewRules)}
		}
	}
	return nil
}

func (r BotReviewRule) validate() error {
	if r.Action != BotReviewAskFirst && r.Action != BotReviewAllow {
		return &BotInvalidError{Field: "action", Reason: "use ask_first or allow"}
	}
	if strings.TrimSpace(r.Text) == "" {
		return &BotInvalidError{Field: "text", Reason: "say which action"}
	}
	if utf8.RuneCountInString(r.Text) > MaxBotReviewRuleRunes {
		return &BotInvalidError{Field: "text", Reason: fmt.Sprintf("at most %d characters", MaxBotReviewRuleRunes)}
	}
	return nil
}

// RequestReview is what Auto Review says about an approval it leaves to the user.
type RequestReview struct {
	Title    string   `json:"title,omitempty"` // what the bot wants to do, in the user's language
	Why      string   `json:"why,omitempty"`   // why it asks
	Warnings []string `json:"warnings,omitempty"`
	// Rule is what Always allow saves. Empty when there is no rule to offer.
	Rule string `json:"rule,omitempty"`
	// AskRuleID and AskRule are the Ask first rule that stopped the action.
	AskRuleID string `json:"ask_rule_id,omitempty"`
	AskRule   string `json:"ask_rule,omitempty"`
	// ExpiresAtMs is when the card closes by itself, 0 for never.
	ExpiresAtMs int64 `json:"expires_at_ms,omitempty"`
	// Must asks the user whatever Auto Review would say, also when it is off.
	Must bool `json:"-"`
	// Computer is set on a card that asks whether bots may use a computer.
	Computer *ReviewComputer `json:"computer,omitempty"`
}

// BotReviewRecord is how the review of one action ended, as the chat keeps it.
type BotReviewRecord struct {
	Outcome string `json:"outcome"` // BotReviewAllowed and its siblings
	Title   string `json:"title,omitempty"`
	Detail  string `json:"detail,omitempty"` // the command, the files, or the operation
	Why     string `json:"why,omitempty"`
	Rule    string `json:"rule,omitempty"` // the rule on offer
	// Computer is the one the user opened to bots, or closed, with the answer.
	Computer *ReviewComputer `json:"computer,omitempty"`
}

// CloneRequestReview returns a deep copy of r or nil.
func CloneRequestReview(r *RequestReview) *RequestReview {
	if r == nil {
		return nil
	}
	cp := *r
	cp.Warnings = slices.Clone(r.Warnings)
	if r.Computer != nil {
		computer := *r.Computer
		cp.Computer = &computer
	}
	return &cp
}

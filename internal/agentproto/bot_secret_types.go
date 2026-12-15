package agentproto

import (
	"errors"
	"regexp"
	"slices"
	"strings"
)

// BotSecret is an API key or another secret bots use in commands, by the
// name of its environment variable. Its value never leaves the computer.
type BotSecret struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	UpdatedAtMs int64  `json:"updated_at_ms,omitempty"`
}

// BotSecretSaveInput saves a secret. BotID and AskID name the card it answers.
type BotSecretSaveInput struct {
	Name        string  `json:"name"`
	Value       *string `json:"value,omitempty"`
	Description *string `json:"description,omitempty"`
	BotID       string  `json:"bot_id,omitempty"`
	AskID       string  `json:"ask_id,omitempty"`
}

// BotSecretNameInput names one secret.
type BotSecretNameInput struct {
	Name string `json:"name"`
}

// BotSecretAsk is the card that asks the user for a secret.
type BotSecretAsk struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// URL is the page where the user gets it.
	URL         string `json:"url,omitempty"`
	Saved       bool   `json:"saved,omitempty"`
	CreatedAtMs int64  `json:"created_at_ms,omitempty"`
}

// MaxBotSecrets and MaxBotSecretAsks cap what a computer keeps.
const (
	MaxBotSecrets    = 200
	MaxBotSecretAsks = 20 // per bot
)

// ErrBotSecretNotFound reports a secret that is not there.
var ErrBotSecretNotFound = errors.New("there is no such secret")

// Limits on what a secret holds.
const (
	maxSecretValueRunes       = 4000
	maxSecretDescriptionRunes = 300
)

var secretNamePattern = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{1,79}$`)

// NormalizeSecretName returns the name of an environment variable, or a
// BotInvalidError for one that is not a name or that a system relies on.
func NormalizeSecretName(raw string) (string, error) {
	name := strings.ToUpper(strings.TrimSpace(raw))
	if !secretNamePattern.MatchString(name) {
		return "", &BotInvalidError{Field: "name", Reason: "use the name of an environment variable, such as LINEAR_API_KEY"}
	}
	for _, prefix := range []string{"LD_", "DYLD_", "KONG_"} {
		if strings.HasPrefix(name, prefix) {
			return "", &BotInvalidError{Field: "name", Reason: "this name is taken by the system"}
		}
	}
	if slices.Contains([]string{"PATH", "HOME", "SHELL", "USER", "IFS", "ENV", "BASH_ENV", "TMPDIR", "PWD", "PATHEXT", "COMSPEC", "NODE_OPTIONS", "PYTHONPATH", "PYTHONSTARTUP"}, name) {
		return "", &BotInvalidError{Field: "name", Reason: "this name is taken by the system"}
	}
	return name, nil
}

// NormalizeSecretValue trims a value: a pasted key often brings a line break along.
func NormalizeSecretValue(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if len([]rune(raw)) > maxSecretValueRunes {
		return "", &BotInvalidError{Field: "value", Reason: "this is too long"}
	}
	return raw, nil
}

// NormalizeSecretDescription puts what a secret is for on one line.
func NormalizeSecretDescription(raw string) (string, error) {
	raw = strings.Join(strings.Fields(raw), " ")
	if len([]rune(raw)) > maxSecretDescriptionRunes {
		return "", &BotInvalidError{Field: "description", Reason: "this is too long"}
	}
	return raw, nil
}

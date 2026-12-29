package aiprovider

import (
	"context"
	"errors"
	"net/url"
	"strings"
)

var (
	ErrProviderNotFound    = errors.New("ai provider not found")
	ErrProviderDisabled    = errors.New("ai provider is disabled")
	ErrUnsupportedProtocol = errors.New("unsupported ai provider protocol")
	ErrCircuitOpen         = errors.New("systemone circuit breaker open")
)

// ProbeResult reports the outcome of a live provider connectivity check.
type ProbeResult struct {
	OK        bool
	Endpoint  string
	Model     string
	Models    []string
	LatencyMs int64
}

// ChatMessage is a single message in a protocol-neutral chat completion request.
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatRequest carries a protocol-neutral chat completion request.
type ChatRequest struct {
	Model          string
	Messages       []ChatMessage
	MaxTokens      int
	Temperature    *float64
	ResponseFormat map[string]any
	// Quick asks a model that thinks before it answers not to. Without it such
	// a model may think for a minute about a short question.
	Quick bool
}

// ChatResponse carries the text returned by a chat completion provider.
type ChatResponse struct {
	Model string
	Text  string
}

// NoulQuestion describes one binary/probability question sent to SystemOne.
type NoulQuestion struct {
	Type         string            `json:"type"`
	Instructions string            `json:"instructions"`
	Criteria     map[string]string `json:"criteria,omitempty"`
}

// NoulRequest asks SystemOne to score one or more structured questions against State.
type NoulRequest struct {
	Model     string
	State     any
	Questions map[string]NoulQuestion
}

// NoulAnswer holds one scored SystemOne answer.
type NoulAnswer struct {
	Type string  `json:"type"`
	Noul float64 `json:"noul"`
}

// NoulResponse holds all scored answers returned by SystemOne.
type NoulResponse struct {
	Model     string
	Answers   map[string]NoulAnswer
	LatencyMs int64
}

// Provider is the common management contract implemented by every AI backend driver.
type Provider interface {
	ID() string
	Protocol() string
	TestConnection(ctx context.Context) (ProbeResult, error)
}

// ChatCompleter is implemented by chat/completion API drivers (OpenAI-compatible, and future protocols).
type ChatCompleter interface {
	Provider
	ListModels(ctx context.Context) ([]string, error)
	Complete(ctx context.Context, req ChatRequest) (ChatResponse, error)
}

// NoulEvaluator is implemented by SystemOne-style structured probability evaluation drivers.
type NoulEvaluator interface {
	Provider
	EvaluateNoul(ctx context.Context, req NoulRequest) (NoulResponse, error)
}

// ValidateEndpointURL verifies raw is a clean http(s) endpoint URL without
// embedded credentials, query string, or fragment, returning it without trailing slashes.
func ValidateEndpointURL(raw, fieldName string) (string, error) {
	label := strings.TrimSpace(fieldName)
	if label == "" {
		label = "endpoint URL"
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New(label + " is required")
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", errors.New(label + " is invalid")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", errors.New(label + " must use http or https")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New(label + " must not contain credentials, query, or fragment")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func redactSecret(msg, secret string, maxLen int) string {
	out := strings.TrimSpace(msg)
	if s := strings.TrimSpace(secret); s != "" {
		out = strings.ReplaceAll(out, s, "[REDACTED]")
		out = strings.ReplaceAll(out, "Bearer "+s, "Bearer [REDACTED]")
	}
	if maxLen > 0 && len(out) > maxLen {
		out = strings.TrimSpace(out[:maxLen]) + "..."
	}
	return out
}

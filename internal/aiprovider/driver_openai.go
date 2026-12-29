package aiprovider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
)

const (
	openAIListModelsTimeout = 10 * time.Second
	// openAIProbeTimeout is how long a test of the connection waits for a word.
	openAIProbeTimeout = 45 * time.Second
	// openAICompleteTimeout is how long a model may take until its answer comes.
	// The answer comes whole, so nothing says before that whether the model
	// still works; one that thinks takes minutes. Who asks may wait for less.
	openAICompleteTimeout = kongproto.ModelReplyBudget
)

// OpenAICompatibleConfig configures one OpenAI-compatible Chat Completions endpoint.
type OpenAICompatibleConfig struct {
	ID           string
	BaseURL      string
	DefaultModel string
	APIKey       string
	HTTPClient   *http.Client
}

// OpenAICompatibleProvider implements ChatCompleter for OpenAI-compatible HTTP gateways.
type OpenAICompatibleProvider struct {
	id           string
	baseURL      string
	defaultModel string
	apiKey       string
	httpClient   *http.Client

	// efforts is what each model takes for "do not think", by model.
	mu      sync.Mutex
	efforts map[string]string
}

// quickEfforts are the words for "do not think", the best first. Models differ
// in which they take, and one that never thinks may refuse to hear of it.
var quickEfforts = []string{"none", "low", ""}

// NewOpenAICompatibleProvider constructs a validated OpenAI-compatible provider driver.
func NewOpenAICompatibleProvider(cfg OpenAICompatibleConfig) (*OpenAICompatibleProvider, error) {
	base, err := ValidateEndpointURL(cfg.BaseURL, "base URL")
	if err != nil {
		return nil, err
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{}
	}
	id := strings.TrimSpace(cfg.ID)
	if id == "" {
		id = kongproto.AIProtocolOpenAICompatible
	}
	return &OpenAICompatibleProvider{
		id:           id,
		baseURL:      base,
		defaultModel: strings.TrimSpace(cfg.DefaultModel),
		apiKey:       strings.TrimSpace(cfg.APIKey),
		httpClient:   hc,
	}, nil
}

func (p *OpenAICompatibleProvider) ID() string       { return p.id }
func (p *OpenAICompatibleProvider) Protocol() string { return kongproto.AIProtocolOpenAICompatible }

func (p *OpenAICompatibleProvider) ListModels(ctx context.Context) ([]string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, openAIListModelsTimeout)
	defer cancel()

	endpoint := p.baseURL + "/models"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "kong-aiprovider/1.0")
	if p.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+p.apiKey)
	}
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %s", p.baseURL, redactSecret(err.Error(), p.apiKey, 300))
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("read /models response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, redactSecret(string(body), p.apiKey, 300))
	}
	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("parse /models response: %w", err)
	}
	out := make([]string, 0, len(parsed.Data))
	seen := make(map[string]bool, len(parsed.Data))
	for _, item := range parsed.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out, nil
}

func (p *OpenAICompatibleProvider) Complete(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = p.defaultModel
	}
	if model == "" {
		return ChatResponse{}, errors.New("model is required")
	}
	reqCtx, cancel := context.WithTimeout(ctx, openAICompleteTimeout)
	defer cancel()
	if !req.Quick {
		return p.complete(reqCtx, model, "", req)
	}
	p.mu.Lock()
	knows, known := p.efforts[model]
	p.mu.Unlock()
	if known {
		return p.complete(reqCtx, model, knows, req)
	}
	var res ChatResponse
	var err error
	for _, effort := range quickEfforts {
		if res, err = p.complete(reqCtx, model, effort, req); err == nil {
			p.mu.Lock()
			if p.efforts == nil {
				p.efforts = map[string]string{}
			}
			p.efforts[model] = effort
			p.mu.Unlock()
			return res, nil
		}
		var said *statusError
		if !errors.As(err, &said) || said.code != http.StatusBadRequest && said.code != http.StatusUnprocessableEntity {
			break // it has nothing to do with the word
		}
	}
	return res, err
}

// statusError is an answer that says the request failed.
type statusError struct {
	code int
	text string
}

func (e *statusError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.code, e.text) }

// complete asks once. effort is what the model is told about thinking, "" for
// nothing.
func (p *OpenAICompatibleProvider) complete(ctx context.Context, model, effort string, req ChatRequest) (ChatResponse, error) {
	bodyMap := map[string]any{
		"model":    model,
		"messages": req.Messages,
	}
	if req.MaxTokens > 0 {
		bodyMap["max_tokens"] = req.MaxTokens
	}
	if req.Temperature != nil {
		bodyMap["temperature"] = *req.Temperature
	}
	if len(req.ResponseFormat) > 0 {
		bodyMap["response_format"] = req.ResponseFormat
	}
	if effort != "" {
		bodyMap["reasoning_effort"] = effort
	}
	payload, err := json.Marshal(bodyMap)
	if err != nil {
		return ChatResponse{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return ChatResponse{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("User-Agent", "kong-aiprovider/1.0")
	if p.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+p.apiKey)
	}
	resp, err := p.httpClient.Do(httpReq)
	if errors.Is(err, context.DeadlineExceeded) {
		return ChatResponse{}, fmt.Errorf("the model %s took too long to answer: %w", model, context.DeadlineExceeded)
	}
	if err != nil {
		return ChatResponse{}, fmt.Errorf("connect to %s: %s", p.baseURL, redactSecret(err.Error(), p.apiKey, 300))
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return ChatResponse{}, fmt.Errorf("read chat completion response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ChatResponse{}, &statusError{code: resp.StatusCode, text: redactSecret(string(raw), p.apiKey, 300)}
	}
	var parsed struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return ChatResponse{}, fmt.Errorf("parse chat completion response: %w", err)
	}
	text := ""
	if len(parsed.Choices) > 0 {
		text = parsed.Choices[0].Message.Content
	}
	resolvedModel := strings.TrimSpace(parsed.Model)
	if resolvedModel == "" {
		resolvedModel = model
	}
	return ChatResponse{Model: resolvedModel, Text: text}, nil
}

func (p *OpenAICompatibleProvider) TestConnection(ctx context.Context) (ProbeResult, error) {
	started := time.Now()
	models, err := p.ListModels(ctx)
	if err == nil {
		chosen := p.defaultModel
		if chosen == "" {
			if len(models) == 0 {
				return ProbeResult{Endpoint: p.baseURL, Models: models, LatencyMs: time.Since(started).Milliseconds()},
					errors.New("gateway /models returned no models; specify a default model")
			}
			chosen = models[0]
		}
		return ProbeResult{
			OK:        true,
			Endpoint:  p.baseURL,
			Model:     chosen,
			Models:    models,
			LatencyMs: max(int64(1), time.Since(started).Milliseconds()),
		}, nil
	}
	if p.defaultModel != "" {
		ctx, cancel := context.WithTimeout(ctx, openAIProbeTimeout)
		defer cancel()
		resp, cErr := p.Complete(ctx, ChatRequest{
			Model:     p.defaultModel,
			Messages:  []ChatMessage{{Role: "user", Content: "ping"}},
			MaxTokens: 1,
		})
		if cErr == nil {
			return ProbeResult{
				OK:        true,
				Endpoint:  p.baseURL,
				Model:     resp.Model,
				LatencyMs: max(int64(1), time.Since(started).Milliseconds()),
			}, nil
		}
	}
	return ProbeResult{
		Endpoint:  p.baseURL,
		LatencyMs: time.Since(started).Milliseconds(),
	}, err
}

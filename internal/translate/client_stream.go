package translate

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

// extractJSONStringFieldPartial incrementally decodes the string value of top-level
// JSON key `fieldName` from a partially streamed JSON object (optionally wrapped in
// a markdown ```json fence). It stops safely before any incomplete escape sequence
// or partial UTF-8 rune at the end of raw.
func extractJSONStringFieldPartial(raw, fieldName string) (val string, complete bool, found bool) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "```") {
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = strings.TrimSpace(s[nl+1:])
		} else {
			return "", false, false
		}
	}
	brace := strings.IndexByte(s, '{')
	if brace < 0 {
		return "", false, false
	}
	s = s[brace:]

	needle := `"` + fieldName + `"`
	searchFrom := 0
	valStart := -1
	for {
		idx := strings.Index(s[searchFrom:], needle)
		if idx < 0 {
			return "", false, false
		}
		pos := searchFrom + idx + len(needle)
		for pos < len(s) && (s[pos] == ' ' || s[pos] == '\t' || s[pos] == '\r' || s[pos] == '\n') {
			pos++
		}
		if pos >= len(s) {
			return "", false, false
		}
		if s[pos] != ':' {
			searchFrom += idx + len(needle)
			continue
		}
		pos++
		for pos < len(s) && (s[pos] == ' ' || s[pos] == '\t' || s[pos] == '\r' || s[pos] == '\n') {
			pos++
		}
		if pos >= len(s) {
			return "", false, false
		}
		if s[pos] == '"' {
			valStart = pos + 1
			break
		}
		searchFrom += idx + len(needle)
	}
	if valStart < 0 {
		return "", false, false
	}

	var out strings.Builder
	i := valStart
	for i < len(s) {
		ch := s[i]
		if ch == '"' {
			return out.String(), true, true
		}
		if ch == '\\' {
			if i+1 >= len(s) {
				break
			}
			esc := s[i+1]
			switch esc {
			case '"', '\\', '/':
				out.WriteByte(esc)
				i += 2
			case 'b':
				out.WriteByte('\b')
				i += 2
			case 'f':
				out.WriteByte('\f')
				i += 2
			case 'n':
				out.WriteByte('\n')
				i += 2
			case 'r':
				out.WriteByte('\r')
				i += 2
			case 't':
				out.WriteByte('\t')
				i += 2
			case 'u':
				if i+6 > len(s) {
					return out.String(), false, true
				}
				u1, err := strconv.ParseUint(s[i+2:i+6], 16, 16)
				if err != nil {
					out.WriteByte('u')
					i += 2
					continue
				}
				r1 := rune(u1)
				if utf16.IsSurrogate(r1) {
					if i+12 > len(s) {
						return out.String(), false, true
					}
					if s[i+6] == '\\' && s[i+7] == 'u' {
						if u2, err2 := strconv.ParseUint(s[i+8:i+12], 16, 16); err2 == nil {
							out.WriteRune(utf16.DecodeRune(r1, rune(u2)))
							i += 12
							continue
						}
					}
				}
				out.WriteRune(r1)
				i += 6
			default:
				out.WriteByte(esc)
				i += 2
			}
			continue
		}
		if ch < utf8.RuneSelf {
			out.WriteByte(ch)
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 && !utf8.FullRuneInString(s[i:]) {
			break
		}
		out.WriteRune(r)
		i += size
	}
	return out.String(), false, true
}

func filterValidPhrases(original, markerPrefix string, raw []Phrase) []Phrase {
	out := make([]Phrase, 0, 3)
	seen := make(map[string]bool, 3)
	for _, p := range raw {
		expr := strings.TrimSpace(p.Expression)
		meaning := strings.TrimSpace(p.Meaning)
		example := strings.TrimSpace(p.Example)
		if expr == "" || meaning == "" || example == "" {
			continue
		}
		if len(expr) > 100 || strings.ContainsAny(expr, "\n`*_[]<>") {
			continue
		}
		if markerPrefix != "" && strings.Contains(expr, markerPrefix) {
			continue
		}
		if !HasLatinWord(expr) {
			continue
		}
		low := strings.ToLower(expr)
		if seen[low] {
			continue
		}
		// Must appear verbatim in highlightable prose of the original text.
		if HighlightExpressions(original, []Phrase{{Expression: expr}}) == original {
			continue
		}
		seen[low] = true
		out = append(out, Phrase{
			Expression: expr,
			Meaning:    meaning,
			Example:    example,
		})
		if len(out) == 3 {
			break
		}
	}
	return out
}

func (c *Client) runChatWithEffortFallback(ctx context.Context, attempt func(base, model, effort string) (string, error)) (string, error) {
	base, err := ValidateBaseURL(c.cfg.BaseURL)
	if err != nil {
		return "", err
	}
	model, err := c.ResolveModel(ctx)
	if err != nil {
		return "", err
	}
	candidates := resolveEffortCandidates(base, model, c.cfg.ReasoningEffort)
	var lastErr error
	for idx, effort := range candidates {
		out, attemptErr := attempt(base, model, effort)
		if attemptErr == nil {
			rememberAcceptedEffort(base, model, c.cfg.ReasoningEffort, effort)
			return out, nil
		}
		lastErr = attemptErr
		if idx+1 < len(candidates) && isUnsupportedReasoningEffortError(attemptErr) {
			continue
		}
		return "", attemptErr
	}
	return "", lastErr
}

func (c *Client) newChatHTTPRequest(ctx context.Context, base, model, effort, system, user string, stream bool) (*http.Request, string, error) {
	endpoint := base + "/chat/completions"
	bodyMap := map[string]any{
		"model": model,
		"messages": []map[string]string{
			{"role": "system", "content": system},
			{"role": "user", "content": user},
		},
	}
	if stream {
		bodyMap["stream"] = true
	}
	applyReasoningEffort(bodyMap, model, effort)
	rawReq, err := json.Marshal(bodyMap)
	if err != nil {
		return nil, endpoint, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawReq))
	if err != nil {
		return nil, endpoint, err
	}
	req.Header.Set("Content-Type", "application/json")
	if stream {
		req.Header.Set("Accept", "text/event-stream, application/json")
	}
	req.Header.Set("User-Agent", "kong-translation/1.0")
	if key := strings.TrimSpace(c.cfg.APIKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	return req, endpoint, nil
}

type chatCallParams struct {
	Base          string
	Model         string
	Effort        string
	Op            string
	System        string
	User          string
	Timeout       time.Duration
	IdleTimeout   time.Duration
	TotalTimeout  time.Duration
	Secrets       []string
	OnAccumulated func(string)
}

func (c *Client) chatJSON(ctx context.Context, op, system, user string, timeout time.Duration, secrets []string) (string, error) {
	return c.runChatWithEffortFallback(ctx, func(base, model, effort string) (string, error) {
		return c.chatJSONOnce(ctx, chatCallParams{
			Base: base, Model: model, Effort: effort, Op: op, System: system, User: user, Timeout: timeout, Secrets: secrets,
		})
	})
}

func (c *Client) chatJSONOnce(ctx context.Context, p chatCallParams) (string, error) {
	base, model, effort, op := p.Base, p.Model, p.Effort, p.Op
	system, user, timeout, secrets := p.System, p.User, p.Timeout, p.Secrets
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, endpoint, err := c.newChatHTTPRequest(reqCtx, base, model, effort, system, user, false)
	if err != nil {
		return "", err
	}

	allSecrets := append([]string{strings.TrimSpace(c.cfg.APIKey)}, secrets...)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		msg := safeDetail(err.Error(), allSecrets, 400)
		c.logFailure(op, model, endpoint, msg, allSecrets)
		return "", fmt.Errorf("translation gateway request failed: %s", msg)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		detail := extractProviderError(respBytes)
		msg := fmt.Sprintf("HTTP %d: %s", resp.StatusCode, safeDetail(detail, allSecrets, 400))
		c.logFailure(op, model, endpoint, msg, allSecrets)
		return "", &gatewayStatusError{statusCode: resp.StatusCode, detail: detail, msg: msg}
	}

	var completion struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(respBytes, &completion); err != nil {
		msg := safeDetail("invalid gateway JSON response: "+err.Error(), allSecrets, 400)
		c.logFailure(op, model, endpoint, msg, allSecrets)
		return "", errors.New(msg)
	}
	if len(completion.Choices) == 0 || strings.TrimSpace(completion.Choices[0].Message.Content) == "" {
		msg := "translation gateway returned empty completion"
		c.logFailure(op, model, endpoint, msg, allSecrets)
		return "", errors.New(msg)
	}
	return completion.Choices[0].Message.Content, nil
}

func (c *Client) chatStream(ctx context.Context, p chatCallParams) (string, error) {
	return c.runChatWithEffortFallback(ctx, func(base, model, effort string) (string, error) {
		once := p
		once.Base, once.Model, once.Effort = base, model, effort
		return c.chatStreamOnce(ctx, once)
	})
}

type chatSSEStreamSpec struct {
	op             string
	model          string
	endpoint       string
	allSecrets     []string
	resetIdle      func()
	isIdleTimedOut func() bool
	onAccumulated  func(string)
}

func (c *Client) chatStreamOnce(ctx context.Context, p chatCallParams) (string, error) {
	base, model, effort, op := p.Base, p.Model, p.Effort, p.Op
	system, user, idleTimeout, totalTimeout := p.System, p.User, p.IdleTimeout, p.TotalTimeout
	secrets, onAccumulated := p.Secrets, p.OnAccumulated
	if totalTimeout <= 0 {
		totalTimeout = streamTotalTimeout
	}
	if idleTimeout <= 0 {
		idleTimeout = streamIdleTimeout
	}

	reqCtx, cancel := context.WithTimeout(ctx, totalTimeout)
	defer cancel()

	var idleMu sync.Mutex
	idleTimedOut := false
	idleTimer := time.AfterFunc(idleTimeout, func() {
		idleMu.Lock()
		idleTimedOut = true
		idleMu.Unlock()
		cancel()
	})
	defer idleTimer.Stop()
	resetIdle := func() {
		idleTimer.Reset(idleTimeout)
	}
	isIdleTimedOut := func() bool {
		idleMu.Lock()
		wasIdle := idleTimedOut
		idleMu.Unlock()
		return wasIdle
	}

	req, endpoint, err := c.newChatHTTPRequest(reqCtx, base, model, effort, system, user, true)
	if err != nil {
		return "", err
	}

	allSecrets := append([]string{strings.TrimSpace(c.cfg.APIKey)}, secrets...)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		if isIdleTimedOut() {
			msg := "translation stream timed out waiting for gateway response"
			c.logFailure(op, model, endpoint, msg, allSecrets)
			return "", errors.New(msg)
		}
		msg := safeDetail(err.Error(), allSecrets, 400)
		c.logFailure(op, model, endpoint, msg, allSecrets)
		return "", fmt.Errorf("translation gateway request failed: %s", msg)
	}
	defer resp.Body.Close()
	resetIdle()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		detail := extractProviderError(respBytes)
		msg := fmt.Sprintf("HTTP %d: %s", resp.StatusCode, safeDetail(detail, allSecrets, 400))
		c.logFailure(op, model, endpoint, msg, allSecrets)
		return "", &gatewayStatusError{statusCode: resp.StatusCode, detail: detail, msg: msg}
	}

	// Graceful fallback if the gateway ignored stream:true and returned standard JSON.
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") && !strings.Contains(ct, "text/event-stream") {
		return c.decodeNonStreamingJSONCompletion(op, model, endpoint, allSecrets, resp.Body, onAccumulated)
	}

	return c.consumeChatSSEStream(ctx, resp.Body, chatSSEStreamSpec{
		op:             op,
		model:          model,
		endpoint:       endpoint,
		allSecrets:     allSecrets,
		resetIdle:      resetIdle,
		isIdleTimedOut: isIdleTimedOut,
		onAccumulated:  onAccumulated,
	})
}

func (c *Client) decodeNonStreamingJSONCompletion(
	op, model, endpoint string,
	allSecrets []string,
	respBody io.Reader,
	onAccumulated func(string),
) (string, error) {
	respBytes, rErr := io.ReadAll(io.LimitReader(respBody, 4<<20))
	if rErr != nil {
		msg := safeDetail(rErr.Error(), allSecrets, 400)
		c.logFailure(op, model, endpoint, msg, allSecrets)
		return "", fmt.Errorf("translation gateway read failed: %s", msg)
	}
	var completion struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(respBytes, &completion); err != nil {
		msg := safeDetail("invalid gateway JSON response: "+err.Error(), allSecrets, 400)
		c.logFailure(op, model, endpoint, msg, allSecrets)
		return "", errors.New(msg)
	}
	if len(completion.Choices) == 0 || strings.TrimSpace(completion.Choices[0].Message.Content) == "" {
		msg := "translation gateway returned empty completion"
		c.logFailure(op, model, endpoint, msg, allSecrets)
		return "", errors.New(msg)
	}
	full := completion.Choices[0].Message.Content
	if onAccumulated != nil {
		onAccumulated(full)
	}
	return full, nil
}

func (c *Client) consumeChatSSEStream(ctx context.Context, body io.Reader, spec chatSSEStreamSpec) (string, error) {
	// Parse OpenAI SSE stream (`data: {...}` lines), also handling gateways that omit
	// Content-Type: application/json and emit a single raw JSON object directly.
	scanner := bufio.NewScanner(io.LimitReader(body, 8<<20))
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)

	var acc strings.Builder
	var rawNonSSE strings.Builder
	sawSSE := false

	for scanner.Scan() {
		spec.resetIdle()
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "data:") {
			sawSSE = true
			payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if payload == "" || payload == "[DONE]" {
				if payload == "[DONE]" {
					break
				}
				continue
			}
			var chunk struct {
				Choices []struct {
					Delta struct {
						Content string `json:"content"`
					} `json:"delta"`
					Message struct {
						Content string `json:"content"`
					} `json:"message"`
				} `json:"choices"`
				Error any `json:"error"`
			}
			if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
				continue
			}
			if chunk.Error != nil {
				detail := extractProviderError([]byte(payload))
				msg := safeDetail(detail, spec.allSecrets, 400)
				c.logFailure(spec.op, spec.model, spec.endpoint, msg, spec.allSecrets)
				return "", errors.New(msg)
			}
			if len(chunk.Choices) == 0 {
				continue
			}
			delta := chunk.Choices[0].Delta.Content
			if delta == "" {
				delta = chunk.Choices[0].Message.Content
			}
			if delta != "" {
				acc.WriteString(delta)
				if spec.onAccumulated != nil {
					spec.onAccumulated(acc.String())
				}
			}
			continue
		}
		if !sawSSE {
			rawNonSSE.WriteString(line)
			rawNonSSE.WriteByte('\n')
		}
	}
	if err := scanner.Err(); err != nil {
		if spec.isIdleTimedOut() {
			msg := "translation stream timed out waiting for tokens"
			c.logFailure(spec.op, spec.model, spec.endpoint, msg, spec.allSecrets)
			return "", errors.New(msg)
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return "", ctx.Err()
		}
		msg := safeDetail(err.Error(), spec.allSecrets, 400)
		c.logFailure(spec.op, spec.model, spec.endpoint, msg, spec.allSecrets)
		return "", fmt.Errorf("translation stream failed: %s", msg)
	}
	if !sawSSE && rawNonSSE.Len() > 0 {
		var completion struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(rawNonSSE.String()), &completion); err == nil &&
			len(completion.Choices) > 0 && strings.TrimSpace(completion.Choices[0].Message.Content) != "" {
			full := completion.Choices[0].Message.Content
			if spec.onAccumulated != nil {
				spec.onAccumulated(full)
			}
			return full, nil
		}
	}
	full := acc.String()
	if strings.TrimSpace(full) == "" {
		msg := "translation gateway returned empty completion"
		c.logFailure(spec.op, spec.model, spec.endpoint, msg, spec.allSecrets)
		return "", errors.New(msg)
	}
	return full, nil
}

func extractProviderError(body []byte) string {
	var parsed struct {
		Error any `json:"error"`
	}
	if json.Unmarshal(body, &parsed) == nil && parsed.Error != nil {
		switch v := parsed.Error.(type) {
		case string:
			if strings.TrimSpace(v) != "" {
				return v
			}
		case map[string]any:
			if msg, ok := v["message"].(string); ok && strings.TrimSpace(msg) != "" {
				return msg
			}
		}
	}
	return strings.TrimSpace(string(body))
}

var reJSONFence = regexp.MustCompile("(?is)^```(?:json)?\\s+([\\s\\S]*?)\\s*```$")

func parseJSONObject(content string, dst any) error {
	raw := strings.TrimSpace(content)
	if raw == "" {
		return errors.New("translation service returned empty output")
	}
	if m := reJSONFence.FindStringSubmatch(raw); len(m) == 2 {
		raw = strings.TrimSpace(m[1])
	}
	if err := json.Unmarshal([]byte(raw), dst); err != nil {
		// Some models put real line breaks inside the JSON string instead of \n,
		// which strict JSON rejects. Escape them and try once more.
		if repairErr := json.Unmarshal([]byte(escapeRawControlsInStrings(raw)), dst); repairErr != nil {
			return errors.New("translation service returned invalid JSON")
		}
	}
	return nil
}

// escapeRawControlsInStrings escapes unescaped control characters (line breaks,
// tabs) that appear inside JSON string literals. Text outside strings and
// already-escaped sequences are left untouched.
func escapeRawControlsInStrings(raw string) string {
	var b strings.Builder
	b.Grow(len(raw) + 16)
	inString, escaped := false, false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case escaped:
			escaped = false
			b.WriteByte(c)
		case !inString:
			if c == '"' {
				inString = true
			}
			b.WriteByte(c)
		case c == '\\':
			escaped = true
			b.WriteByte(c)
		case c == '"':
			inString = false
			b.WriteByte(c)
		case c < 0x20:
			switch c {
			case '\n':
				b.WriteString(`\n`)
			case '\r':
				b.WriteString(`\r`)
			case '\t':
				b.WriteString(`\t`)
			default:
				fmt.Fprintf(&b, `\u%04x`, c)
			}
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

var reBearer = regexp.MustCompile(`(?i)Bearer\s+\S+`)

func safeDetail(raw string, secrets []string, limit int) string {
	s := strings.TrimSpace(raw)
	for _, sec := range secrets {
		if sec != "" {
			s = strings.ReplaceAll(s, sec, "[redacted]")
		}
	}
	s = reBearer.ReplaceAllString(s, "Bearer [redacted]")
	s = reURL.ReplaceAllStringFunc(s, func(uStr string) string {
		u, err := url.Parse(uStr)
		if err != nil {
			return uStr
		}
		u.User = nil
		u.RawQuery = ""
		u.Fragment = ""
		return u.String()
	})
	if limit > 0 && len(s) > limit {
		cut := limit
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut] + "…"
	}
	return s
}

func (c *Client) logFailure(op, model, endpoint, errMsg string, secrets []string) {
	path := strings.TrimSpace(c.cfg.LogFile)
	if path == "" {
		return
	}
	c.logMu.Lock()
	defer c.logMu.Unlock()

	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return
	}
	if st, err := os.Stat(path); err == nil && st.Size() >= maxLogBytes {
		_ = os.Rename(path, path+".1")
	}
	entry := map[string]any{
		"ts":       time.Now().UTC().Format(time.RFC3339),
		"op":       op,
		"model":    model,
		"endpoint": safeDetail(endpoint, secrets, 200),
		"error":    safeDetail(errMsg, secrets, 500),
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(line, '\n'))
}

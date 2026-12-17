package ai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"whatsapp-gpt-bot/types"
	"whatsapp-gpt-bot/utils"

	"github.com/rs/zerolog/log"
)

// errClientSide marks failures caused by the request itself rather than by the
// provider. Errors wrapping it never count toward the circuit breaker.
var errClientSide = errors.New("client-side error")

const (
	GEMINI_API_BASE     = "https://generativelanguage.googleapis.com/v1/models/"
	OPENAI_API_BASE     = "https://api.openai.org/v1/"
	GROQ_API_BASE       = "https://api.groq.com/openai/v1/"
	OPENROUTER_API_BASE = "https://openrouter.ai/api/v1/"
	NVIDIA_API_BASE     = "https://integrate.api.nvidia.com/v1/"
	// Workers AI REST (called over HTTPS from the bot host; there is no
	// "binding" when the bot runs on Enzonic/VPS — it needs an account id +
	// API token).
	WORKERSAI_API_BASE = "https://api.cloudflare.com/client/v4/accounts/"
)

// workersAI router: pick the Workers AI model by task, per the routing scheme.
// Env overrides:
//
//	WORKERSAI_MODEL         default small model for normal turns
//	WORKERSAI_BIG_MODEL     big model for escalation/complex
//	WORKERSAI_VISION_MODEL  vision model when an image is attached
//	WORKERSAI_FLUX_MODEL    image-generation model (Flux)
//	WORKERSAI_ACCOUNT_ID    Cloudflare account id (or WORKERSAI_ACCOUNT)
//	WORKERSAI_API_TOKEN     Cloudflare API token with Workers AI permission
func workersAIRouteModel(prompt string, mediaData []byte, mimeType string) string {
	if len(mediaData) > 0 && strings.HasPrefix(mimeType, "image/") {
		if m := os.Getenv("WORKERSAI_VISION_MODEL"); m != "" {
			return m
		}
		// gemma-4-26b-a4b-it is vision-capable and does NOT require the extra
		// per-model "agree" prompt that llama-3.2-11b-vision-instruct needs.
		return "@cf/google/gemma-4-26b-a4b-it"
	}
	// Escalation heuristic: long prompt / reasoning-ish keyword -> big model.
	if len(prompt) > 4000 || strings.Contains(strings.ToLower(prompt), "reason") ||
		strings.Contains(strings.ToLower(prompt), "analyze") {
		if m := os.Getenv("WORKERSAI_BIG_MODEL"); m != "" {
			return m
		}
		return "@cf/meta/llama-3.3-70b-instruct-fp8-fast"
	}
	if m := os.Getenv("WORKERSAI_MODEL"); m != "" {
		return m
	}
	return "@cf/google/gemma-4-26b-a4b-it"
}

// Workers AI provider — Cloudflare Workers AI over HTTPS.
type workersAIProvider struct{}

func (w *workersAIProvider) Name() string { return "workersai" }

func workersAICredentials() (accountID, token string, ok bool) {
	accountID = os.Getenv("WORKERSAI_ACCOUNT_ID")
	if accountID == "" {
		accountID = os.Getenv("WORKERSAI_ACCOUNT")
	}
	token = os.Getenv("WORKERSAI_API_TOKEN")
	return accountID, token, accountID != "" && token != ""
}

// workersAIRun calls a Workers AI model and returns the assistant text.
func workersAIRun(ctx context.Context, model, prompt string, mediaData []byte, mimeType string, timeout time.Duration) (string, int, time.Duration, error) {
	accountID, token, ok := workersAICredentials()
	if !ok {
		return "", 0, 0, fmt.Errorf("WORKERSAI_ACCOUNT_ID and WORKERSAI_API_TOKEN not configured")
	}
	url := WORKERSAI_API_BASE + accountID + "/ai/run/" + model

	content := []map[string]interface{}{{"type": "text", "text": prompt}}
	if len(mediaData) > 0 {
		if strings.HasPrefix(mimeType, "image/") {
			b64 := base64.StdEncoding.EncodeToString(mediaData)
			content = append(content, map[string]interface{}{
				"type":      "image_url",
				"image_url": map[string]string{"url": fmt.Sprintf("data:%s;base64,%s", mimeType, b64)},
			})
		} else if strings.HasPrefix(mimeType, "audio/") {
			// Workers AI REST has no generic audio-in here; fail loudly rather
			// than silently treat the voice note as text.
			return "", 0, 0, fmt.Errorf("workersai: audio input not supported via REST; use STT_WHISPER path (errClientSide: %w)", errClientSide)
		}
	}

	// Workers AI "run" accepts {"messages":[...]} for chat models.
	body := map[string]interface{}{
		"messages": []map[string]interface{}{
			{"role": "user", "content": content},
		},
	}

	headers := map[string]string{"Authorization": "Bearer " + token}
	start := time.Now()
	bodyBytes, err := client.PostJSON(ctx, url, headers, body)
	latency := time.Since(start)
	if err != nil {
		return "", 0, latency, fmt.Errorf("Workers AI request failed: %w; body: %s", err, string(bodyBytes))
	}

	var parsed struct {
		Result struct {
			// Chat/completion models return OpenAI-style choices; some
			// models return a flat "response" string. Support both.
			Response string `json:"response"`
			Choices  []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		} `json:"result"`
		Errors []struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(bodyBytes, &parsed); err != nil {
		return "", 0, latency, fmt.Errorf("failed to parse Workers AI response: %w; body: %s", err, string(bodyBytes))
	}
	if len(parsed.Errors) > 0 {
		msgs := make([]string, 0, len(parsed.Errors))
		for _, e := range parsed.Errors {
			msgs = append(msgs, fmt.Sprintf("%d: %s", e.Code, e.Message))
		}
		return "", 0, latency, fmt.Errorf("Workers AI errors: %s", strings.Join(msgs, "; "))
	}
	text := parsed.Result.Response
	if text == "" && len(parsed.Result.Choices) > 0 {
		text = parsed.Result.Choices[0].Message.Content
	}
	if text == "" {
		return "", 0, latency, fmt.Errorf("Workers AI produced no text; body: %s", string(bodyBytes))
	}
	tokens := len(strings.Fields(text))
	utils.RecordLatency(latency)
	return text, tokens, latency, nil
}

func (w *workersAIProvider) Generate(ctx context.Context, prompt string, mediaData []byte, mimeType string, timeout time.Duration) (string, int, time.Duration, error) {
	model := workersAIRouteModel(prompt, mediaData, mimeType)
	return workersAIRun(ctx, model, prompt, mediaData, mimeType, timeout)
}

// ---------- provider fallback + circuit breaker ----------
// Provider is an abstraction for AI model providers.
type Provider interface {
	// Name returns the provider name.
	Name() string
	// Generate returns (text, estimatedTokens, latency, error)
	Generate(ctx context.Context, prompt string, mediaData []byte, mimeType string, timeout time.Duration) (string, int, time.Duration, error)
}

var client = NewAIClient()

// selectProvider chooses an implementation based on environment variables.
func selectProvider() Provider {
	// Explicit override first
	if p := os.Getenv("AI_PROVIDER"); p != "" {
		switch strings.ToLower(p) {
		case "local", "lmstudio":
			return &localProvider{}
		case "openrouter":
			return &openRouterProvider{}
		case "openai":
			return &openaiProvider{}
		case "nvidia":
			return &nvidiaProvider{}
		case "gemini":
			return &geminiProvider{}
		case "groq":
			return &groqProvider{}
		case "workersai", "workers-ai":
			return &workersAIProvider{}
		}
	}
	// If AI_ENDPOINT is set and AI_PROVIDER is not specified, prefer local provider
	if os.Getenv("AI_ENDPOINT") != "" {
		return &localProvider{}
	}
	// Fallback to Groq if GROQ_API_KEY exists (fast and free)
	if os.Getenv("GROQ_API_KEY") != "" {
		return &groqProvider{}
	}
	// Fallback to OpenAI if OPENAI_API_KEY exists
	if os.Getenv("OPENAI_API_KEY") != "" {
		return &openaiProvider{}
	}
	// Fallback to Gemini if GEMINI_API_KEY exists
	if os.Getenv(types.GEMINI_API_KEY_ENV) != "" {
		return &geminiProvider{}
	}
	return nil
}

// ---------- provider fallback + circuit breaker ----------

// breaker tracks consecutive failures per provider so a persistently broken
// provider is skipped rather than retried on every single request.
type breaker struct {
	mu        sync.Mutex
	failures  map[string]int
	openUntil map[string]time.Time
}

// isProviderFault reports whether an error indicates a problem with the
// provider itself (outage, rate limit, server error) as opposed to a client-side
// problem (bad request, unsupported media, malformed prompt).
//
// Only provider faults should count toward the circuit breaker. Counting client
// errors would penalise a healthy provider for a fault that every provider would
// hit identically, tripping the breaker on requests that were never going to
// succeed anywhere.
//
// Classification is structural where possible: an *HTTPStatusError carries the
// real status code, so no guessing is required. String matching is retained only
// for transport-level failures (DNS, refused connections, TLS), which arrive as
// opaque *url.Error values with no status code to inspect.
func isProviderFault(err error) bool {
	if err == nil {
		return false
	}

	// Local pre-flight refusals are never the provider's fault.
	if errors.Is(err, errClientSide) {
		return false
	}

	// Structural classification: trust the status code when we have one.
	var statusErr *HTTPStatusError
	if errors.As(err, &statusErr) {
		// 4xx (except 408/429) means the request itself was bad; every provider
		// would reject it identically, so it is not a provider fault.
		return statusErr.IsRetryable()
	}

	// Context cancellation and deadline expiry are transport-level timeouts.
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}

	// Transport-level failures have no status code, so fall back to matching.
	msg := strings.ToLower(err.Error())
	for _, s := range []string{
		"timeout", "deadline exceeded", "connection refused", "connection reset",
		"no such host", "temporary failure", "broken pipe", "network is unreachable",
		"eof", "tls handshake", "server misbehaving",
	} {
		if strings.Contains(msg, s) {
			return true
		}
	}

	// Unknown errors count as provider faults: the breaker is a safety valve, and
	// an unrecognised failure is more likely transient than a persistent client bug.
	return true
}

var providerBreaker = &breaker{
	failures:  make(map[string]int),
	openUntil: make(map[string]time.Time),
}

const (
	breakerThreshold = 3               // consecutive failures before opening
	breakerCooldown  = 2 * time.Minute // how long to skip a tripped provider
)

// allow reports whether a provider may be attempted right now.
func (b *breaker) allow(name string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if until, ok := b.openUntil[name]; ok {
		if time.Now().Before(until) {
			return false
		}
		// cooldown elapsed — half-open: allow one probe
		delete(b.openUntil, name)
		delete(b.failures, name)
	}
	return true
}

// recordSuccess resets a provider's failure count.
func (b *breaker) recordSuccess(name string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.failures, name)
	delete(b.openUntil, name)
}

// recordFailure increments failures and trips the breaker at the threshold.
func (b *breaker) recordFailure(name string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures[name]++
	if b.failures[name] >= breakerThreshold {
		b.openUntil[name] = time.Now().Add(breakerCooldown)
		log.Warn().Str("provider", name).Int("failures", b.failures[name]).
			Msg("Circuit breaker tripped; skipping provider during cooldown")
	}
}

// breakerSnapshot reports which providers are currently tripped (for alerting).
func (b *breaker) trippedProviders() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	var out []string
	for name, until := range b.openUntil {
		if now.Before(until) {
			out = append(out, name)
		}
	}
	return out
}

// textProviders returns the ordered list of text providers to try, skipping any
// whose breaker is open. The explicit AI_PROVIDER override is tried first.
func textProviders() []Provider {
	var candidates []Provider

	if override := strings.ToLower(os.Getenv("AI_PROVIDER")); override != "" {
		switch override {
		case "local", "lmstudio":
			candidates = append(candidates, &localProvider{})
		case "openrouter":
			candidates = append(candidates, &openRouterProvider{})
		case "openai":
			candidates = append(candidates, &openaiProvider{})
		case "nvidia":
			candidates = append(candidates, &nvidiaProvider{})
		case "gemini":
			candidates = append(candidates, &geminiProvider{})
		case "groq":
			candidates = append(candidates, &groqProvider{})
		case "workersai", "workers-ai":
			candidates = append(candidates, &workersAIProvider{})
		}
	}

	// Secondary providers, ordered by speed/cost. NVIDIA sits ahead of the local
	// LM Studio fallback so an overloaded local model is bypassed in favour of the
	// cloud, with LM Studio retained only as the final fallback.
	if os.Getenv("GROQ_API_KEY") != "" {
		candidates = append(candidates, &groqProvider{})
	}
	if os.Getenv("NVIDIA_API_KEY") != "" {
		candidates = append(candidates, &nvidiaProvider{})
	}
	if os.Getenv("OPENAI_API_KEY") != "" {
		candidates = append(candidates, &openaiProvider{})
	}
	if os.Getenv("GEMINI_API_KEY") != "" {
		candidates = append(candidates, &geminiProvider{})
	}
	if os.Getenv("OPENROUTER_ENABLED") == "true" {
		candidates = append(candidates, &openRouterProvider{})
	}
	if os.Getenv("AI_ENDPOINT") != "" {
		candidates = append(candidates, &localProvider{})
	}
	// Workers AI as an additional fallback (used by the local/wb1 deployment:
	// local primary, Cloudflare Workers AI fallback). On cloud-hosted the
	// override above already makes it primary, so we skip it here to avoid a
	// duplicate entry.
	if !strings.Contains(strings.ToLower(os.Getenv("AI_PROVIDER")), "workers") {
		if _, _, ok := workersAICredentials(); ok {
			candidates = append(candidates, &workersAIProvider{})
		}
	}

	// Dedupe by name (the override may repeat a secondary provider) and filter
	// out anything whose breaker is currently open.
	seen := make(map[string]bool)
	var out []Provider
	for _, p := range candidates {
		name := p.Name()
		if seen[name] || !providerBreaker.allow(name) {
			continue
		}
		seen[name] = true
		out = append(out, p)
	}
	return out
}

// generateWithFallback tries each available text provider in order, returning the
// first success. This is what keeps the bot answering when the primary provider
// is rate-limited or down — previously a single provider failure failed the request.
func generateWithFallback(ctx context.Context, prompt string, timeout time.Duration) (string, int, time.Duration, error) {
	providers := textProviders()
	if len(providers) == 0 {
		return "", 0, 0, fmt.Errorf("no AI provider available (all tripped or unconfigured)")
	}

	var lastErr error
	start := time.Now()
	for _, p := range providers {
		res, tokens, latency, err := p.Generate(ctx, prompt, nil, "", timeout)
		if err == nil && strings.TrimSpace(res) != "" {
			providerBreaker.recordSuccess(p.Name())
			return res, tokens, latency, nil
		}
		if err == nil {
			err = fmt.Errorf("provider returned empty response")
		}
		lastErr = err
		if isProviderFault(err) {
			providerBreaker.recordFailure(p.Name())
		} else {
			log.Warn().Err(err).Str("provider", p.Name()).
				Msg("Provider error classified as client-side; not counting toward circuit breaker")
		}
		log.Warn().Err(err).Str("provider", p.Name()).Msg("Provider failed; trying next")
	}

	return "", 0, time.Since(start), fmt.Errorf("all providers failed, last error: %w", lastErr)
}

// whisperLocalProvider uses a local whisper.cpp server or CLI for transcription
type whisperLocalProvider struct{}

func (w *whisperLocalProvider) Name() string { return "whisper-local" }

func (w *whisperLocalProvider) Generate(ctx context.Context, prompt string, mediaData []byte, mimeType string, timeout time.Duration) (string, int, time.Duration, error) {
	sttEndpoint := os.Getenv("STT_ENDPOINT")
	if sttEndpoint == "" {
		sttEndpoint = "http://localhost:9095/inference" // Default whisper.cpp server endpoint
	}

	start := time.Now()
	var transcription string

	if len(mediaData) > 0 && strings.HasPrefix(mimeType, "audio/") {
		log.Debug().Msg("Audio detected. Using local Whisper for transcription.")

		// Use multipart/form-data for whisper.cpp server
		headers := make(map[string]string)
		fields := map[string]string{
			"temperature": "0.0",
		}

		respBody, err := client.PostMultipart(ctx, sttEndpoint, headers, "audio.wav", mediaData, fields)
		if err != nil {
			return "", 0, time.Since(start), fmt.Errorf("local Whisper transcription failed: %w; body: %s", err, string(respBody))
		}

		var whisperResp struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(respBody, &whisperResp); err != nil {
			// Try parsing as alternative format if whisper.cpp server uses different schema
			var altResp map[string]interface{}
			if err2 := json.Unmarshal(respBody, &altResp); err2 == nil {
				if t, ok := altResp["text"].(string); ok {
					transcription = t
				}
			}
			if transcription == "" {
				return "", 0, time.Since(start), fmt.Errorf("failed to decode local Whisper response: %w; body: %s", err, string(respBody))
			}
		} else {
			transcription = whisperResp.Text
		}

		log.Debug().Str("text", transcription).Msg("Local Whisper transcription successful")
		prompt = fmt.Sprintf("%s\n\nUser's voice note content: \"%s\"", prompt, transcription)
	}

	// After transcription, delegate to the primary LLM provider
	p := selectProvider()
	if p == nil {
		return transcription, 0, time.Since(start), fmt.Errorf("no LLM provider available after local transcription")
	}

	return p.Generate(ctx, prompt, nil, "", timeout)
}

// Local OpenAI-compatible provider
type localProvider struct{}

func (l *localProvider) Name() string { return "local" }

// isRateLimitFailure reports whether an error represents provider throttling.
//
// The status code is read structurally when the error carries one. The string
// check is a fallback for transport-level failures that surface the code only in
// the error text.
func isRateLimitFailure(err error) bool {
	if err == nil {
		return false
	}
	var statusErr *HTTPStatusError
	if errors.As(err, &statusErr) {
		return statusErr.IsRateLimit()
	}
	// Transport-level: no status code available, so inspect the message.
	return hasRateLimitPhrase(err.Error())
}

func callLMStudio(ctx context.Context, prompt string, mediaData []byte, mimeType string, _ time.Duration) (string, int, time.Duration, error) {
	endpoint := os.Getenv("LMSTUDIO_ENDPOINT")
	modelName := os.Getenv("LMSTUDIO_MODEL")
	if endpoint == "" {
		return "", 0, 0, fmt.Errorf("LMSTUDIO_ENDPOINT not configured")
	}

	var body interface{}
	if strings.Contains(strings.ToLower(endpoint), "/chat") {
		content := []map[string]interface{}{
			{"type": "text", "text": prompt},
		}
		if len(mediaData) > 0 {
			if strings.HasPrefix(mimeType, "image/") {
				b64Img := base64.StdEncoding.EncodeToString(mediaData)
				content = append(content, map[string]interface{}{
					"type": "image_url",
					"image_url": map[string]string{
						"url": fmt.Sprintf("data:%s;base64,%s", mimeType, b64Img),
					},
				})
			} else if strings.HasPrefix(mimeType, "audio/") {
				prompt = "[VOICE NOTE RECEIVED] " + prompt
				content[0]["text"] = prompt
			}
		}
		body = map[string]interface{}{
			"model":    modelName,
			"messages": []map[string]interface{}{{"role": "user", "content": content}},
			"stream":   false,
		}
	} else {
		body = map[string]interface{}{
			"model": modelName,
			"input": prompt,
		}
	}

	headers := make(map[string]string)
	start := time.Now()
	bodyBytes, err := client.PostJSON(ctx, endpoint, headers, body)
	latency := time.Since(start)
	if err != nil {
		return "", 0, latency, fmt.Errorf("LM Studio request failed: %w; body: %s", err, string(bodyBytes))
	}

	var parsed map[string]interface{}
	if err := json.Unmarshal(bodyBytes, &parsed); err != nil {
		return "", 0, latency, fmt.Errorf("failed to parse LM Studio response: %w; body: %s", err, string(bodyBytes))
	}

	var text string
	if choices, ok := parsed["choices"].([]interface{}); ok && len(choices) > 0 {
		if c0, ok := choices[0].(map[string]interface{}); ok {
			if msg, ok := c0["message"].(map[string]interface{}); ok {
				if content, ok := msg["content"].(string); ok {
					text = content
				}
			}
			if text == "" {
				if t, ok := c0["text"].(string); ok {
					text = t
				}
			}
		}
	}
	if text == "" {
		if s, ok := parsed["response"].(string); ok {
			text = s
		}
	}

	tokens := 0
	if usage, ok := parsed["usage"].(map[string]interface{}); ok {
		if tt, ok := usage["total_tokens"].(float64); ok {
			tokens = int(tt)
		}
	}

	utils.RecordLMStudioMetrics(latency, tokens)
	if text == "" {
		return "", tokens, latency, fmt.Errorf("LM Studio produced no text; body: %s", string(bodyBytes))
	}
	return text, tokens, latency, nil
}

func callOpenRouter(ctx context.Context, prompt string, mediaData []byte, mimeType string, timeout time.Duration) (string, int, time.Duration, error) {
	endpoint := os.Getenv("OPENROUTER_ENDPOINT")
	modelName := os.Getenv("OPENROUTER_MODEL")
	if endpoint == "" {
		endpoint = OPENROUTER_API_BASE + "chat/completions"
	}
	if modelName == "" {
		modelName = "google/gemma-4-26b-a4b-it:free"
	}

	var body interface{}
	if len(mediaData) > 0 && strings.HasPrefix(mimeType, "image/") {
		b64Img := base64.StdEncoding.EncodeToString(mediaData)
		body = map[string]interface{}{
			"model": modelName,
			"messages": []map[string]interface{}{
				{"role": "user", "content": []map[string]interface{}{
					{"type": "text", "text": prompt},
					{"type": "image_url", "image_url": map[string]string{"url": fmt.Sprintf("data:%s;base64,%s", mimeType, b64Img)}},
				}},
			},
		}
	} else if len(mediaData) > 0 {
		// Non-image media (e.g. audio). This provider cannot forward it, and
		// silently sending the prompt alone would make the model answer as if no
		// media had been attached. Fail so the caller tries a provider that can
		// handle it, or reports the failure honestly.
		return "", 0, 0, fmt.Errorf("openrouter: unsupported media type %q (%d bytes); refusing to send text-only: %w", mimeType, len(mediaData), errClientSide)
	} else {
		body = map[string]interface{}{
			"model":    modelName,
			"messages": []map[string]interface{}{{"role": "user", "content": prompt}},
		}
	}

	headers := make(map[string]string)
	if k := os.Getenv("OPENROUTER_API_KEY"); k != "" {
		headers["Authorization"] = "Bearer " + k
	} else if k := os.Getenv("OPENAI_API_KEY"); k != "" {
		headers["Authorization"] = "Bearer " + k
	} else if k := os.Getenv("AI_API_KEY"); k != "" {
		headers["Authorization"] = "Bearer " + k
	}

	start := time.Now()
	bodyBytes, err := client.PostJSON(ctx, endpoint, headers, body)
	latency := time.Since(start)
	if err != nil {
		// A rate limit is a provider fault worth falling back for. The status
		// code is read structurally when present; transport-level 429s (where the
		// code only appears in the error text) are caught by the helper.
		if isRateLimitFailure(err) {
			log.Warn().Str("endpoint", endpoint).Msg("OpenRouter rate-limited — attempting fallback to LM Studio")
			lmText, lmTokens, lmLatency, lmErr := callLMStudio(ctx, prompt, mediaData, mimeType, timeout)
			if lmErr == nil {
				return lmText, lmTokens, lmLatency, nil
			}
			log.Warn().Err(lmErr).Msg("LM Studio fallback also failed")
		}
		return "", 0, latency, fmt.Errorf("OpenRouter request failed: %w; body: %s", err, string(bodyBytes))
	}

	// Some providers return HTTP 200 with a rate-limit error in the payload, so
	// the body is inspected for a throttling signal.
	if bodyIndicatesRateLimit(bodyBytes) {
		log.Warn().Str("endpoint", endpoint).Msg("OpenRouter rate-limited (in body) — attempting fallback to LM Studio")
		lmText, lmTokens, lmLatency, lmErr := callLMStudio(ctx, prompt, mediaData, mimeType, timeout)
		if lmErr == nil {
			return lmText, lmTokens, lmLatency, nil
		}
		log.Warn().Err(lmErr).Msg("LM Studio fallback also failed")
	}

	var parsed map[string]interface{}
	if err := json.Unmarshal(bodyBytes, &parsed); err != nil {
		return "", 0, latency, fmt.Errorf("failed to parse OpenRouter response: %w; body: %s", err, string(bodyBytes))
	}

	var text string
	if choices, ok := parsed["choices"].([]interface{}); ok && len(choices) > 0 {
		if c0, ok := choices[0].(map[string]interface{}); ok {
			if msg, ok := c0["message"].(map[string]interface{}); ok {
				if content, ok := msg["content"].(string); ok {
					text = content
				}
			}
			if text == "" {
				if t, ok := c0["text"].(string); ok {
					text = t
				}
			}
		}
	}
	if text == "" {
		if s, ok := parsed["response"].(string); ok {
			text = s
		}
	}

	tokens := 0
	if usage, ok := parsed["usage"].(map[string]interface{}); ok {
		if tt, ok := usage["total_tokens"].(float64); ok {
			tokens = int(tt)
		}
	}

	utils.RecordLMStudioMetrics(latency, tokens)
	if text == "" {
		return "", tokens, latency, fmt.Errorf("OpenRouter produced no text; body: %s", string(bodyBytes))
	}
	return text, tokens, latency, nil
}

type openRouterProvider struct{}

func (o *openRouterProvider) Name() string { return "openrouter" }

func (o *openRouterProvider) Generate(ctx context.Context, prompt string, mediaData []byte, mimeType string, timeout time.Duration) (string, int, time.Duration, error) {
	return callOpenRouter(ctx, prompt, mediaData, mimeType, timeout)
}

func (l *localProvider) Generate(ctx context.Context, prompt string, mediaData []byte, mimeType string, timeout time.Duration) (string, int, time.Duration, error) {
	aiEndpoint := os.Getenv("AI_ENDPOINT")
	modelName := os.Getenv("MODEL_NAME")
	if aiEndpoint == "" {
		return "", 0, 0, fmt.Errorf("AI_ENDPOINT not configured for local provider")
	}

	var body interface{}
	if strings.Contains(strings.ToLower(aiEndpoint), "/chat") {
		content := []map[string]interface{}{
			{"type": "text", "text": prompt},
		}
		// Local providers typically only support image media in chat format
		if len(mediaData) > 0 {
			if strings.HasPrefix(mimeType, "image/") {
				b64Img := base64.StdEncoding.EncodeToString(mediaData)
				content = append(content, map[string]interface{}{
					"type": "image_url",
					"image_url": map[string]string{
						"url": fmt.Sprintf("data:%s;base64,%s", mimeType, b64Img),
					},
				})
			} else if strings.HasPrefix(mimeType, "audio/") {
				// If it's audio, most local providers don't support it directly.
				// We append a note to the prompt so the user knows it was a voice note.
				prompt = "[VOICE NOTE RECEIVED] " + prompt
				content[0]["text"] = prompt
			}
		}

		body = map[string]interface{}{
			"model":    modelName,
			"messages": []map[string]interface{}{{"role": "user", "content": content}},
		}
	} else {
		body = map[string]interface{}{
			"model": modelName,
			"input": prompt,
		}
	}

	headers := make(map[string]string)
	if k := os.Getenv("OPENROUTER_API_KEY"); k != "" {
		headers["Authorization"] = "Bearer " + k
	} else if k := os.Getenv("OPENAI_API_KEY"); k != "" {
		headers["Authorization"] = "Bearer " + k
	} else if k := os.Getenv("AI_API_KEY"); k != "" {
		headers["Authorization"] = "Bearer " + k
	}

	start := time.Now()
	bodyBytes, err := client.PostJSON(ctx, aiEndpoint, headers, body)
	latency := time.Since(start)
	if err != nil {
		if os.Getenv("LMSTUDIO_ENABLED") == "true" {
			log.Warn().Err(err).Str("endpoint", aiEndpoint).Msg("Primary AI failed; falling back to LM Studio")
			if lmText, lmTokens, lmLatency, lmErr := callLMStudio(ctx, prompt, mediaData, mimeType, timeout); lmErr == nil {
				return lmText, lmTokens, lmLatency, nil
			} else {
				log.Warn().Err(lmErr).Msg("LM Studio fallback failed")
			}
		}
		if os.Getenv("OPENROUTER_ENABLED") == "true" {
			log.Warn().Err(err).Str("endpoint", aiEndpoint).Msg("Primary AI failed; falling back to OpenRouter")
			if orText, orTokens, orLatency, orErr := callOpenRouter(ctx, prompt, mediaData, mimeType, timeout); orErr == nil {
				return orText, orTokens, orLatency, nil
			} else {
				log.Warn().Err(orErr).Msg("OpenRouter fallback failed")
			}
		}
		return "", 0, latency, fmt.Errorf("local AI request failed: %w; body: %s", err, string(bodyBytes))
	}

	var parsed map[string]interface{}
	if err := json.Unmarshal(bodyBytes, &parsed); err != nil {
		return "", 0, latency, fmt.Errorf("failed to parse local AI response: %w; body: %s", err, string(bodyBytes))
	}

	// Extract text (simplified)
	var text string
	if choices, ok := parsed["choices"].([]interface{}); ok && len(choices) > 0 {
		if c0, ok := choices[0].(map[string]interface{}); ok {
			if msg, ok := c0["message"].(map[string]interface{}); ok {
				if content, ok := msg["content"].(string); ok {
					text = content
				}
			}
			if text == "" {
				if t, ok := c0["text"].(string); ok {
					text = t
				}
			}
		}
	}
	if text == "" {
		if s, ok := parsed["response"].(string); ok {
			text = s
		}
	}

	tokens := 0
	if usage, ok := parsed["usage"].(map[string]interface{}); ok {
		if tt, ok := usage["total_tokens"].(float64); ok {
			tokens = int(tt)
		}
	}

	utils.RecordLMStudioMetrics(latency, tokens)

	if text == "" {
		return "", tokens, latency, fmt.Errorf("local AI produced no text; body: %s", string(bodyBytes))
	}
	return text, tokens, latency, nil
}

// OpenAI provider
type openaiProvider struct{}

func (o *openaiProvider) Name() string { return "openai" }

func (o *openaiProvider) Generate(ctx context.Context, prompt string, mediaData []byte, mimeType string, timeout time.Duration) (string, int, time.Duration, error) {
	apiKey := os.Getenv("OPENAI_API_KEY")
	if apiKey == "" {
		return "", 0, 0, fmt.Errorf("OPENAI_API_KEY environment variable not set")
	}

	headers := map[string]string{
		"Authorization": "Bearer " + apiKey,
	}

	start := time.Now()
	var transcription string
	var tokens int
	var latency time.Duration

	// Handle Audio via Whisper
	if len(mediaData) > 0 && strings.HasPrefix(mimeType, "audio/") {
		log.Debug().Msg("Audio detected. Using Whisper for transcription.")

		fileName := "audio.mp3"
		if strings.Contains(mimeType, "ogg") {
			fileName = "audio.ogg"
		} else if strings.Contains(mimeType, "wav") {
			fileName = "audio.wav"
		}

		fields := map[string]string{
			"model": "whisper-1",
		}

		respBody, err := client.PostMultipart(ctx, OPENAI_API_BASE+"audio/transcriptions", headers, fileName, mediaData, fields)
		if err != nil {
			return "", 0, time.Since(start), fmt.Errorf("Whisper transcription failed: %w; body: %s", err, string(respBody))
		}

		var whisperResp struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(respBody, &whisperResp); err != nil {
			return "", 0, time.Since(start), fmt.Errorf("failed to decode Whisper response: %w", err)
		}

		transcription = whisperResp.Text
		log.Debug().Str("text", transcription).Msg("Whisper transcription successful")

		// Use transcription as the new prompt or part of it
		prompt = fmt.Sprintf("%s\n\nUser's voice note content: \"%s\"", prompt, transcription)
		// We don't return here, we proceed to GPT for a response
	}

	// Handle Chat Completion (Text and/or Images)
	model := os.Getenv("OPENAI_MODEL")
	if model == "" {
		model = "gpt-4o" // Default to gpt-4o which supports vision
	}

	content := []map[string]interface{}{
		{"type": "text", "text": prompt},
	}

	// Handle Images
	if len(mediaData) > 0 && strings.HasPrefix(mimeType, "image/") {
		b64Img := base64.StdEncoding.EncodeToString(mediaData)
		content = append(content, map[string]interface{}{
			"type": "image_url",
			"image_url": map[string]string{
				"url": fmt.Sprintf("data:%s;base64,%s", mimeType, b64Img),
			},
		})
	}

	reqBody := map[string]interface{}{
		"model":    model,
		"messages": []map[string]interface{}{{"role": "user", "content": content}},
	}

	respBody, err := client.PostJSON(ctx, OPENAI_API_BASE+"chat/completions", headers, reqBody)
	latency = time.Since(start)
	if err != nil {
		return "", 0, latency, fmt.Errorf("OpenAI chat completion failed: %w; body: %s", err, string(respBody))
	}

	var chatResp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(respBody, &chatResp); err != nil {
		return "", 0, latency, fmt.Errorf("failed to decode OpenAI response: %w", err)
	}

	if len(chatResp.Choices) == 0 {
		return "", 0, latency, fmt.Errorf("no choices in OpenAI response")
	}

	text := chatResp.Choices[0].Message.Content
	tokens = chatResp.Usage.TotalTokens

	utils.RecordLMStudioMetrics(latency, tokens)
	return text, tokens, latency, nil
}

// NVIDIA Build provider — OpenAI-compatible API hosted at integrate.api.nvidia.com.
// Used as a cloud fallback when the local LM Studio model is overloaded. Model is
// configured via NVIDIA_MODEL (default a capable free-tier instruct model).
type nvidiaProvider struct{}

func (n *nvidiaProvider) Name() string { return "nvidia" }

func (n *nvidiaProvider) Generate(ctx context.Context, prompt string, mediaData []byte, mimeType string, timeout time.Duration) (string, int, time.Duration, error) {
	apiKey := os.Getenv("NVIDIA_API_KEY")
	if apiKey == "" {
		return "", 0, 0, fmt.Errorf("NVIDIA_API_KEY environment variable not set")
	}

	headers := map[string]string{
		"Authorization": "Bearer " + apiKey,
	}

	start := time.Now()

	model := os.Getenv("NVIDIA_MODEL")
	if model == "" {
		model = "meta/llama-3.1-8b-instruct" // Strong free-tier instruct model on integrate.api.nvidia.com
	}

	content := []map[string]interface{}{
		{"type": "text", "text": prompt},
	}

	// Handle Images (vision-capable NVIDIA models)
	if len(mediaData) > 0 && strings.HasPrefix(mimeType, "image/") {
		b64Img := base64.StdEncoding.EncodeToString(mediaData)
		content = append(content, map[string]interface{}{
			"type": "image_url",
			"image_url": map[string]string{
				"url": fmt.Sprintf("data:%s;base64,%s", mimeType, b64Img),
			},
		})
	}

	// NVIDIA cannot forward raw audio; refuse to silently drop it.
	if len(mediaData) > 0 && strings.HasPrefix(mimeType, "audio/") {
		return "", 0, 0, fmt.Errorf("NVIDIA: unsupported media type %q (%d bytes); refusing to send text-only: %w", mimeType, len(mediaData), errClientSide)
	}

	reqBody := map[string]interface{}{
		"model":    model,
		"messages": []map[string]interface{}{{"role": "user", "content": content}},
	}

	respBody, err := client.PostJSON(ctx, NVIDIA_API_BASE+"chat/completions", headers, reqBody)
	latency := time.Since(start)
	if err != nil {
		return "", 0, latency, fmt.Errorf("NVIDIA chat completion failed: %w; body: %s", err, string(respBody))
	}

	var chatResp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(respBody, &chatResp); err != nil {
		return "", 0, latency, fmt.Errorf("failed to decode NVIDIA response: %w", err)
	}

	if len(chatResp.Choices) == 0 {
		return "", 0, latency, fmt.Errorf("no choices in NVIDIA response; body: %s", string(respBody))
	}

	text := chatResp.Choices[0].Message.Content
	tokens := chatResp.Usage.TotalTokens

	utils.RecordNVIDIAMetrics(latency, tokens)
	if text == "" {
		return "", tokens, latency, fmt.Errorf("NVIDIA produced no text; body: %s", string(respBody))
	}
	return text, tokens, latency, nil
}

// Groq provider (fast and free tier available)
type groqProvider struct{}

func (g *groqProvider) Name() string { return "groq" }

func (g *groqProvider) Generate(ctx context.Context, prompt string, mediaData []byte, mimeType string, timeout time.Duration) (string, int, time.Duration, error) {
	apiKey := os.Getenv("GROQ_API_KEY")
	if apiKey == "" {
		return "", 0, 0, fmt.Errorf("GROQ_API_KEY environment variable not set")
	}

	headers := map[string]string{
		"Authorization": "Bearer " + apiKey,
	}

	start := time.Now()
	var transcription string
	var tokens int
	var latency time.Duration

	// Handle Audio via Groq Whisper
	if len(mediaData) > 0 && strings.HasPrefix(mimeType, "audio/") {
		log.Debug().Msg("Audio detected. Using Groq Whisper for transcription.")

		fileName := "audio.mp3"
		if strings.Contains(mimeType, "ogg") {
			fileName = "audio.ogg"
		} else if strings.Contains(mimeType, "wav") {
			fileName = "audio.wav"
		}

		fields := map[string]string{
			"model": "whisper-large-v3",
		}

		respBody, err := client.PostMultipart(ctx, GROQ_API_BASE+"audio/transcriptions", headers, fileName, mediaData, fields)
		if err != nil {
			return "", 0, time.Since(start), fmt.Errorf("Groq Whisper failed: %w; body: %s", err, string(respBody))
		}

		var whisperResp struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(respBody, &whisperResp); err != nil {
			return "", 0, time.Since(start), fmt.Errorf("failed to decode Groq Whisper response: %w", err)
		}

		transcription = whisperResp.Text
		log.Debug().Str("text", transcription).Msg("Groq Whisper transcription successful")
		prompt = fmt.Sprintf("%s\n\nUser's voice note content: \"%s\"", prompt, transcription)
	}

	// Handle Chat Completion (Text and/or Images)
	model := os.Getenv("GROQ_MODEL")
	if model == "" {
		// Use a capable vision model as default if images are present
		if len(mediaData) > 0 && strings.HasPrefix(mimeType, "image/") {
			model = "llama-3.2-11b-vision-preview"
		} else {
			model = "llama-3.3-70b-specdec" // Default powerful text model
		}
	}

	content := []map[string]interface{}{
		{"type": "text", "text": prompt},
	}

	// Handle Images for Groq Vision models
	if len(mediaData) > 0 && strings.HasPrefix(mimeType, "image/") {
		b64Img := base64.StdEncoding.EncodeToString(mediaData)
		content = append(content, map[string]interface{}{
			"type": "image_url",
			"image_url": map[string]string{
				"url": fmt.Sprintf("data:%s;base64,%s", mimeType, b64Img),
			},
		})
	}

	reqBody := map[string]interface{}{
		"model":    model,
		"messages": []map[string]interface{}{{"role": "user", "content": content}},
	}

	respBody, err := client.PostJSON(ctx, GROQ_API_BASE+"chat/completions", headers, reqBody)
	latency = time.Since(start)
	if err != nil {
		return "", 0, latency, fmt.Errorf("Groq chat completion failed: %w; body: %s", err, string(respBody))
	}

	var chatResp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(respBody, &chatResp); err != nil {
		return "", 0, latency, fmt.Errorf("failed to decode Groq response: %w", err)
	}

	if len(chatResp.Choices) == 0 {
		return "", 0, latency, fmt.Errorf("no choices in Groq response")
	}

	text := chatResp.Choices[0].Message.Content
	tokens = chatResp.Usage.TotalTokens

	utils.RecordLMStudioMetrics(latency, tokens)
	return text, tokens, latency, nil
}

// OpenAI provider
type geminiProvider struct{}

func (g *geminiProvider) Name() string { return "gemini" }

func (g *geminiProvider) Generate(ctx context.Context, prompt string, mediaData []byte, mimeType string, timeout time.Duration) (string, int, time.Duration, error) {
	// Construction of the Gemini content parts
	var parts []map[string]interface{}

	// Text part
	parts = append(parts, map[string]interface{}{
		"text": prompt,
	})

	// Media part
	if len(mediaData) > 0 {
		cleanMime := mimeType
		if idx := strings.Index(cleanMime, ";"); idx != -1 {
			cleanMime = strings.TrimSpace(cleanMime[:idx])
		}

		// Map common aliases
		if cleanMime == "audio/mp3" {
			cleanMime = "audio/mpeg"
		}

		b64Data := base64.StdEncoding.EncodeToString(mediaData)

		parts = append(parts, map[string]interface{}{
			"inline_data": map[string]interface{}{
				"mime_type": cleanMime,
				"data":      b64Data,
			},
		})

		log.Debug().
			Str("mime", cleanMime).
			Int("data_len", len(b64Data)).
			Msg("Constructed inline_data part")
	}

	reqBody := map[string]interface{}{
		"contents": []map[string]interface{}{
			{
				"role":  "user",
				"parts": parts,
			},
		},
	}

	geminiAPIKey := os.Getenv(types.GEMINI_API_KEY_ENV)
	if geminiAPIKey == "" {
		return "", 0, 0, fmt.Errorf("GEMINI_API_KEY environment variable not set")
	}

	// Try latest and stable model names
	// Order: gemini-1.5-flash (stable), gemini-1.5-pro (stable), gemini-1.5-flash-8b, gemini-2.0-flash (experimental)
	candidates := []string{"gemini-1.5-flash", "gemini-1.5-pro", "gemini-1.5-flash-8b", "gemini-2.0-flash"}
	if custom := os.Getenv("GEMINI_MODEL"); custom != "" {
		candidates = append([]string{custom}, candidates...)
	}

	var lastErr error
	for _, m := range candidates {
		apiURL := GEMINI_API_BASE + m + ":generateContent?key=" + geminiAPIKey

		log.Debug().Str("model", m).Str("url_base", GEMINI_API_BASE).Msg("Attempting Gemini request")

		start := time.Now()
		var bodyBytes []byte
		var err error

		// Retry with backoff on 429 (Rate Limit)
		for retry := 0; retry < 3; retry++ {
			bodyBytes, err = client.PostJSON(ctx, apiURL, nil, reqBody)
			if err == nil {
				break
			}

			// If it's a 429, wait and retry. The status code is read structurally
			// where available, so a "429" appearing incidentally in a prompt or a
			// model name can no longer be mistaken for throttling.
			if isRateLimitFailure(err) {
				backoff := time.Duration(1<<retry) * 2 * time.Second
				log.Warn().Str("model", m).Msgf("Gemini rate limited (429). Retrying in %v...", backoff)
				time.Sleep(backoff)
				continue
			}
			break // For other errors, don't retry the same model
		}

		latency := time.Since(start)

		if err != nil {
			lastErr = fmt.Errorf("Gemini %s failed: %w; body: %s", m, err, string(bodyBytes))
			log.Warn().Err(err).Str("model", m).Msg("Gemini candidate failed")
			continue
		}

		var geminiResp struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						Text string `json:"text"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
		}
		if err := json.Unmarshal(bodyBytes, &geminiResp); err != nil {
			return "", 0, latency, fmt.Errorf("failed to decode response: %w; body: %s", err, string(bodyBytes))
		}

		if len(geminiResp.Candidates) > 0 && len(geminiResp.Candidates[0].Content.Parts) > 0 {
			text := geminiResp.Candidates[0].Content.Parts[0].Text
			tokens := len(strings.Fields(text))
			utils.RecordLMStudioMetrics(latency, tokens)
			return text, tokens, latency, nil
		}
		return "", 0, latency, fmt.Errorf("no content in response")
	}
	return "", 0, 0, lastErr
}

// GenerateImage produces an image via a Workers AI Flux model and returns it as
// a data URL (data:image/png;base64,...). Requires WORKERSAI_ACCOUNT_ID and
// WORKERSAI_API_TOKEN; the model defaults to WORKERSAI_FLUX_MODEL.
func GenerateImage(ctx context.Context, prompt string, timeout time.Duration) (string, time.Duration, error) {
	accountID, token, ok := workersAICredentials()
	if !ok {
		return "", 0, fmt.Errorf("WORKERSAI_ACCOUNT_ID and WORKERSAI_API_TOKEN not configured")
	}
	model := os.Getenv("WORKERSAI_FLUX_MODEL")
	if model == "" {
		model = "@cf/black-forest-labs/flux-1-schnell"
	}
	url := WORKERSAI_API_BASE + accountID + "/ai/run/" + model

	// flux-1-schnell only accepts "prompt" at the root (width/height/steps
	// are rejected as additional properties by this model's schema).
	body := map[string]interface{}{
		"prompt": prompt,
	}
	headers := map[string]string{"Authorization": "Bearer " + token}
	start := time.Now()
	bodyBytes, err := client.PostJSON(ctx, url, headers, body)
	latency := time.Since(start)
	if err != nil {
		return "", latency, fmt.Errorf("Workers AI image request failed: %w; body: %s", err, string(bodyBytes))
	}
	var parsed struct {
		Result struct {
			Image json.RawMessage `json:"image"`
		} `json:"result"`
		Errors []struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(bodyBytes, &parsed); err != nil {
		return "", latency, fmt.Errorf("failed to parse Workers AI image response: %w; body: %s", err, string(bodyBytes))
	}
	if len(parsed.Errors) > 0 {
		msgs := make([]string, 0, len(parsed.Errors))
		for _, e := range parsed.Errors {
			msgs = append(msgs, fmt.Sprintf("%d: %s", e.Code, e.Message))
		}
		return "", latency, fmt.Errorf("Workers AI image errors: %s", strings.Join(msgs, "; "))
	}
	// Flux returns the image as a base64 string (sometimes an array). Handle both.
	var b64 string
	if len(parsed.Result.Image) == 0 {
		return "", latency, fmt.Errorf("Workers AI image: no image in response; body: %s", string(bodyBytes))
	}
	trimmed := strings.TrimSpace(string(parsed.Result.Image))
	if strings.HasPrefix(trimmed, "[") {
		var arr []string
		if err := json.Unmarshal(parsed.Result.Image, &arr); err != nil || len(arr) == 0 {
			return "", latency, fmt.Errorf("Workers AI image: could not read image array; body: %s", string(bodyBytes))
		}
		b64 = arr[0]
	} else {
		b64 = trimmed
	}
	b64 = strings.TrimPrefix(b64, "data:image/png;base64,")
	b64 = strings.TrimPrefix(b64, "data:image/jpeg;base64,")
	b64 = strings.TrimPrefix(b64, "data:image/webp;base64,")
	// Detect format from base64 magic so the data URL type matches the bytes.
	mediaType := "image/png"
	if strings.HasPrefix(b64, "/9j/") { // JPEG
		mediaType = "image/jpeg"
	} else if strings.HasPrefix(b64, "R0lGOD") { // GIF
		mediaType = "image/gif"
	} else if strings.HasPrefix(b64, "UklGR") { // WebP
		mediaType = "image/webp"
	}
	return "data:" + mediaType + ";base64," + b64, latency, nil
}

package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"whatsabladerunner/pkg/llm"
)

const DefaultBaseURL = "http://127.0.0.1:8080/v1"

// ClientConfig configures an OpenAI-compatible /v1 LLM client (Gufo, llama.cpp, Ollama, etc.).
type ClientConfig struct {
	BaseURL         string
	APIKey          string
	Model           string
	Temperature     *float64
	MaxTokens       int
	ReasoningEffort string
	Timeout         time.Duration
	ProviderName    string
}

// Client talks to any OpenAI-compatible v1 server (/v1/chat/completions, /v1/models).
type Client struct {
	BaseURL         string
	APIKey          string
	Model           string
	Temperature     *float64
	MaxTokens       int
	ReasoningEffort string
	ProviderName    string
	Client          *http.Client
	ErrorHandler    func(error)
}

// NormalizeBaseURL normalizes user-supplied server URLs to a clean .../v1 base URL.
func NormalizeBaseURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return DefaultBaseURL
	}
	if !strings.HasPrefix(s, "http://") && !strings.HasPrefix(s, "https://") {
		s = "http://" + s
	}
	s = strings.TrimRight(s, "/")
	s = strings.TrimSuffix(s, "/chat/completions")
	s = strings.TrimSuffix(s, "/models")
	s = strings.TrimRight(s, "/")
	if !strings.HasSuffix(s, "/v1") && !strings.Contains(s, "/v1/") {
		s += "/v1"
	}
	return s
}

// NewClient creates a new OpenAI-compatible v1 client.
func NewClient(cfg ClientConfig) *Client {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 180 * time.Second
	}
	provider := strings.TrimSpace(cfg.ProviderName)
	if provider == "" {
		provider = "openai"
	}
	return &Client{
		BaseURL:         NormalizeBaseURL(cfg.BaseURL),
		APIKey:          strings.TrimSpace(cfg.APIKey),
		Model:           strings.TrimSpace(cfg.Model),
		Temperature:     cfg.Temperature,
		MaxTokens:       cfg.MaxTokens,
		ReasoningEffort: strings.TrimSpace(cfg.ReasoningEffort),
		ProviderName:    provider,
		Client:          &http.Client{Timeout: timeout},
	}
}

type chatRequest struct {
	Model           string        `json:"model,omitempty"`
	Messages        []llm.Message `json:"messages"`
	Stream          bool          `json:"stream"`
	Temperature     *float64      `json:"temperature,omitempty"`
	MaxTokens       int           `json:"max_tokens,omitempty"`
	ReasoningEffort string        `json:"reasoning_effort,omitempty"`
}

type chatResponse struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		Index   int `json:"index"`
		Message struct {
			Role             string `json:"role"`
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content,omitempty"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
}

func (c *Client) providerName() string {
	if c.ProviderName != "" {
		return c.ProviderName
	}
	return "openai"
}

// Chat sends a chat completion request to POST <BaseURL>/chat/completions.
func (c *Client) Chat(ctx context.Context, messages []llm.Message, options map[string]interface{}) (*llm.Message, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	defaultTemp := 0.2
	temp := c.Temperature
	if temp == nil {
		temp = &defaultTemp
	}
	maxTokens := c.MaxTokens
	reasoningEffort := c.ReasoningEffort

	if options != nil {
		if v, ok := options["temperature"].(float64); ok {
			t := v
			temp = &t
		}
		if v, ok := options["max_tokens"].(int); ok && v > 0 {
			maxTokens = v
		}
		if v, ok := options["reasoning_effort"].(string); ok {
			reasoningEffort = strings.TrimSpace(v)
		}
	}

	reqBody := chatRequest{
		Model:           c.Model,
		Messages:        messages,
		Stream:          false,
		Temperature:     temp,
		MaxTokens:       maxTokens,
		ReasoningEffort: reasoningEffort,
	}

	jsonData, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request: %w", err)
	}

	endpoint := NormalizeBaseURL(c.BaseURL) + "/chat/completions"
	pName := c.providerName()
	var resp *http.Response
	var lastErr error

	for attempt := 1; attempt <= 3; attempt++ {
		fmt.Printf("[%s] Attempt %d/3: Sending request to %s (model=%s, messages=%d)...\n", pName, attempt, endpoint, c.Model, len(messages))

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewBuffer(jsonData))
		if err != nil {
			return nil, fmt.Errorf("failed to create request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		if c.APIKey != "" {
			req.Header.Set("Authorization", "Bearer "+c.APIKey)
		}

		resp, lastErr = c.Client.Do(req)

		if lastErr == nil && resp.StatusCode == http.StatusOK {
			defer resp.Body.Close()

			var parsed chatResponse
			if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
				return nil, fmt.Errorf("failed to decode response: %w", err)
			}
			if len(parsed.Choices) == 0 {
				return nil, fmt.Errorf("no choices in response")
			}

			choice := parsed.Choices[0].Message
			if strings.TrimSpace(choice.Content) == "" && strings.TrimSpace(choice.ReasoningContent) != "" {
				return nil, fmt.Errorf("model returned reasoning_content without final content (increase max_tokens or set reasoning_effort=none)")
			}

			role := choice.Role
			if role == "" {
				role = "assistant"
			}
			res := &llm.Message{
				Role:    role,
				Content: choice.Content,
			}
			fmt.Printf("[%s] Success! Response received (length: %d chars).\n", pName, len(res.Content))
			logTag, _ := options["log_tag"].(string)
			llm.LogLLM(pName, logTag, messages, res)
			return res, nil
		}

		if resp != nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
			resp.Body.Close()

			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				authErr := &llm.AuthError{
					Provider:   pName,
					StatusCode: resp.StatusCode,
					Message:    strings.TrimSpace(string(body)),
				}
				if c.ErrorHandler != nil {
					c.ErrorHandler(authErr)
				}
				logTag, _ := options["log_tag"].(string)
				llm.LogLLM(pName, logTag, messages, nil)
				return nil, authErr
			}
			lastErr = fmt.Errorf("HTTP %s: %s", resp.Status, strings.TrimSpace(string(body)))
		}

		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		if attempt < 3 {
			backoff := 2 * time.Second
			if attempt == 2 {
				backoff = 5 * time.Second
			}
			fmt.Printf("[%s] Attempt %d failed: %v. Retrying in %v...\n", pName, attempt, lastErr, backoff)
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		} else {
			fmt.Printf("[%s] Attempt %d failed: %v.\n", pName, attempt, lastErr)
		}
	}

	finalErr := fmt.Errorf("failed after 3 attempts. Last error: %w", lastErr)
	if c.ErrorHandler != nil {
		c.ErrorHandler(finalErr)
	}
	logTag, _ := options["log_tag"].(string)
	llm.LogLLM(pName, logTag, messages, nil)
	return nil, finalErr
}

// ListModels queries GET <BaseURL>/models and returns sorted model IDs.
func (c *Client) ListModels(ctx context.Context) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	endpoint := NormalizeBaseURL(c.BaseURL) + "/models"
	req, err := http.NewRequestWithContext(checkCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create models request: %w", err)
	}
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}

	resp, err := c.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s models check failed: %w", c.providerName(), err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, &llm.AuthError{
			Provider:   c.providerName(),
			StatusCode: resp.StatusCode,
			Message:    strings.TrimSpace(string(body)),
		}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s models check returned HTTP %s: %s", c.providerName(), resp.Status, strings.TrimSpace(string(body)))
	}

	seen := map[string]struct{}{}
	var openAIResp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &openAIResp); err == nil {
		for _, m := range openAIResp.Data {
			if m.ID != "" {
				seen[m.ID] = struct{}{}
			}
		}
		for _, m := range openAIResp.Models {
			if m.Name != "" {
				seen[m.Name] = struct{}{}
			}
		}
	}

	models := make([]string, 0, len(seen))
	for id := range seen {
		models = append(models, id)
	}
	sort.Strings(models)
	return models, nil
}

// CheckHealth probes the OpenAI-compatible v1 server via GET /models.
func (c *Client) CheckHealth(ctx context.Context) error {
	_, err := c.ListModels(ctx)
	return err
}

package ollama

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

type Client struct {
	BaseURL        string
	Model          string
	Client         *http.Client
	DefaultOptions map[string]interface{}
	ErrorHandler   func(error)
}

func NewClient(baseURL, model string) *Client {
	if baseURL == "" {
		baseURL = "http://localhost:11434"
	}
	return &Client{
		BaseURL: baseURL,
		Model:   model,
		Client:  &http.Client{Timeout: 222 * time.Second},
		DefaultOptions: map[string]interface{}{
			"temperature": 0.13,
			"num_ctx":     9000,
			"think":       false,
		},
	}
}

type ChatRequest struct {
	Model    string                 `json:"model"`
	Messages []llm.Message          `json:"messages"`
	Stream   bool                   `json:"stream"`
	Options  map[string]interface{} `json:"options,omitempty"`
}

type ChatResponse struct {
	Model   string      `json:"model"`
	Created string      `json:"created_at"`
	Message llm.Message `json:"message"`
	Done    bool        `json:"done"`
}

func (c *Client) Chat(ctx context.Context, messages []llm.Message, options map[string]interface{}) (*llm.Message, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	finalOptions := make(map[string]interface{})
	for k, v := range c.DefaultOptions {
		finalOptions[k] = v
	}
	for k, v := range options {
		finalOptions[k] = v
	}

	reqBody := ChatRequest{
		Model:    c.Model,
		Messages: messages,
		Stream:   false,
		Options:  finalOptions,
	}

	jsonData, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request: %w", err)
	}

	var resp *http.Response
	var lastErr error

	for attempt := 1; attempt <= 3; attempt++ {
		fmt.Printf("[Ollama] Attempt %d/3: Sending request to model %s with %d messages...\n", attempt, c.Model, len(messages))

		req, err := http.NewRequestWithContext(ctx, "POST", c.BaseURL+"/api/chat", bytes.NewBuffer(jsonData))
		if err != nil {
			return nil, fmt.Errorf("failed to create request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, lastErr = c.Client.Do(req)

		if lastErr == nil && resp.StatusCode == http.StatusOK {
			// Success
			defer resp.Body.Close()

			var chatResp ChatResponse
			if err := json.NewDecoder(resp.Body).Decode(&chatResp); err != nil {
				return nil, fmt.Errorf("failed to decode response: %w", err)
			}

			fmt.Printf("[Ollama] Success! Response received (length: %d chars).\n", len(chatResp.Message.Content))
			logTag, _ := options["log_tag"].(string)
			llm.LogLLM("ollama", logTag, messages, &chatResp.Message)
			return &chatResp.Message, nil
		}

		if resp != nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
			resp.Body.Close()
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				authErr := &llm.AuthError{
					Provider:   "ollama",
					StatusCode: resp.StatusCode,
					Message:    strings.TrimSpace(string(body)),
				}
				if c.ErrorHandler != nil {
					c.ErrorHandler(authErr)
				}
				logTag, _ := options["log_tag"].(string)
				llm.LogLLM("ollama", logTag, messages, nil)
				return nil, authErr
			}
			lastErr = fmt.Errorf("HTTP %s: %s", resp.Status, string(body))
		}

		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		if attempt < 3 {
			fmt.Printf("[Ollama] Attempt %d failed: %v. Retrying in 2s...\n", attempt, lastErr)
			select {
			case <-time.After(2 * time.Second):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		} else {
			fmt.Printf("[Ollama] Attempt %d failed: %v.\n", attempt, lastErr)
		}
	}

	finalErr := fmt.Errorf("failed after 3 attempts. Last error: %w", lastErr)
	if c.ErrorHandler != nil {
		c.ErrorHandler(finalErr)
	}
	logTag, _ := options["log_tag"].(string)
	llm.LogLLM("ollama", logTag, messages, nil)
	return nil, finalErr
}

// ListModels queries Ollama /api/tags and returns sorted installed model names.
func (c *Client) ListModels(ctx context.Context) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(checkCtx, http.MethodGet, strings.TrimRight(c.BaseURL, "/")+"/api/tags", nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create ollama health request: %w", err)
	}
	resp, err := c.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ollama health check failed: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, &llm.AuthError{
			Provider:   "ollama",
			StatusCode: resp.StatusCode,
			Message:    strings.TrimSpace(string(body)),
		}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ollama health check returned HTTP %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}

	var parsed struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return []string{}, nil
	}
	models := make([]string, 0, len(parsed.Models))
	for _, m := range parsed.Models {
		if m.Name != "" {
			models = append(models, m.Name)
		}
	}
	sort.Strings(models)
	return models, nil
}

// CheckHealth probes the Ollama server via /api/tags.
func (c *Client) CheckHealth(ctx context.Context) error {
	_, err := c.ListModels(ctx)
	return err
}

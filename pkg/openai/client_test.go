package openai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"whatsabladerunner/pkg/llm"
)

func TestNormalizeBaseURL(t *testing.T) {
	cases := map[string]string{
		"":                                       DefaultBaseURL,
		"http://127.0.0.1:8080":                  "http://127.0.0.1:8080/v1",
		"127.0.0.1:8080":                         "http://127.0.0.1:8080/v1",
		"http://127.0.0.1:8080/v1":               "http://127.0.0.1:8080/v1",
		"http://127.0.0.1:8080/v1/":              "http://127.0.0.1:8080/v1",
		"http://127.0.0.1:8080/v1/chat/completions": "http://127.0.0.1:8080/v1",
		"http://localhost:11434":                 "http://localhost:11434/v1",
	}
	for in, want := range cases {
		if got := NormalizeBaseURL(in); got != want {
			t.Errorf("NormalizeBaseURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOpenAIClient_ChatModelsAndFastFail401(t *testing.T) {
	llm.SetLoggingEnabled(false)
	t.Cleanup(func() { llm.SetLoggingEnabled(true) })

	var authMode int32 // 0=ok, 1=401
	var attempts int32
	var lastReq map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.LoadInt32(&authMode) == 1 {
			atomic.AddInt32(&attempts, 1)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"invalid_api_key"}`))
			return
		}
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"flash-next"},{"id":"qwen3-coder"}]}`))
			return
		}
		if r.URL.Path == "/v1/chat/completions" {
			_ = json.NewDecoder(r.Body).Decode(&lastReq)
			_, _ = w.Write([]byte(`{"id":"1","choices":[{"index":0,"message":{"role":"assistant","content":"{\"actions\":[]}","reasoning_content":"thought"}}]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	client := NewClient(ClientConfig{
		BaseURL:         srv.URL,
		Model:           "flash-next",
		ReasoningEffort: "none",
	})

	models, err := client.ListModels(context.Background())
	if err != nil || len(models) != 2 || models[0] != "flash-next" {
		t.Fatalf("ListModels: models=%v err=%v", models, err)
	}

	res, err := client.Chat(context.Background(), []llm.Message{{Role: "user", Content: "hi"}}, nil)
	if err != nil || res.Content != `{"actions":[]}` {
		t.Fatalf("Chat: res=%+v err=%v", res, err)
	}
	if lastReq["reasoning_effort"] != "none" {
		t.Fatalf("expected reasoning_effort=none in payload, got %+v", lastReq)
	}
	if _, hasMax := lastReq["max_tokens"]; hasMax {
		t.Fatalf("expected max_tokens omitted when 0, got %+v", lastReq)
	}

	// 401 should fail fast in 1 attempt
	atomic.StoreInt32(&authMode, 1)
	_, err = client.Chat(context.Background(), []llm.Message{{Role: "user", Content: "hi"}}, nil)
	if !llm.IsAuthError(err) {
		t.Fatalf("expected llm.AuthError on 401, got %v", err)
	}
	if got := atomic.LoadInt32(&attempts); got != 1 {
		t.Fatalf("expected 1 attempt on 401, got %d", got)
	}
}

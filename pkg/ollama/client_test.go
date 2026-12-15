package ollama

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"whatsabladerunner/pkg/llm"
)

func TestOllama_FastFailOn401AndCheckHealth(t *testing.T) {
	var attempts int32
	var tagsStatus int32 = http.StatusOK

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tags" {
			w.WriteHeader(int(atomic.LoadInt32(&tagsStatus)))
			_, _ = w.Write([]byte(`{"models":[]}`))
			return
		}
		atomic.AddInt32(&attempts, 1)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`unauthorized`))
	}))
	defer srv.Close()

	client := NewClient(srv.URL, "qwen3:8b")
	_, err := client.Chat(context.Background(), []llm.Message{{Role: "user", Content: "hi"}}, nil)
	if !llm.IsAuthError(err) {
		t.Fatalf("expected AuthError, got %v", err)
	}
	if got := atomic.LoadInt32(&attempts); got != 1 {
		t.Fatalf("expected 1 attempt on 401, got %d", got)
	}

	if err := client.CheckHealth(context.Background()); err != nil {
		t.Fatalf("expected nil on 200 /api/tags, got %v", err)
	}
	atomic.StoreInt32(&tagsStatus, http.StatusUnauthorized)
	if err := client.CheckHealth(context.Background()); !llm.IsAuthError(err) {
		t.Fatalf("expected AuthError on 401 /api/tags, got %v", err)
	}
}

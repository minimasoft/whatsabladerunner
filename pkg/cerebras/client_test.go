package cerebras

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"whatsabladerunner/pkg/llm"
)

func TestCerebras_FastFailOn401And403(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		var attempts int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&attempts, 1)
			w.WriteHeader(code)
			_, _ = w.Write([]byte(`{"error":"invalid_api_key"}`))
		}))
		defer srv.Close()

		var handlerCalled bool
		client, err := NewClientWithKey("csk-dead-key-1234567890", "gpt-oss-120b")
		if err != nil {
			t.Fatalf("NewClientWithKey: %v", err)
		}
		client.BaseURL = srv.URL + "/v1/chat/completions"
		client.ErrorHandler = func(err error) {
			handlerCalled = llm.IsAuthError(err)
		}

		_, err = client.Chat(context.Background(), []llm.Message{{Role: "user", Content: "hi"}}, nil)
		if !llm.IsAuthError(err) {
			t.Fatalf("HTTP %d: expected llm.AuthError, got %v", code, err)
		}
		if got := atomic.LoadInt32(&attempts); got != 1 {
			t.Fatalf("HTTP %d: expected fast-fail in 1 attempt, got %d", code, got)
		}
		if !handlerCalled {
			t.Fatalf("HTTP %d: expected ErrorHandler to receive AuthError", code)
		}
	}
}

func TestCerebras_CheckAuth(t *testing.T) {
	var status int32 = http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(int(atomic.LoadInt32(&status)))
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer srv.Close()

	client, _ := NewClientWithKey("csk-test-key-1234567890", "gpt-oss-120b")
	client.BaseURL = srv.URL + "/v1/chat/completions"

	if err := client.CheckAuth(context.Background()); err != nil {
		t.Fatalf("expected nil on 200, got %v", err)
	}

	atomic.StoreInt32(&status, http.StatusUnauthorized)
	err := client.CheckAuth(context.Background())
	if !llm.IsAuthError(err) {
		t.Fatalf("expected AuthError on 401, got %v", err)
	}
}

package safety

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDeterministicGuard_RateLimitsAndSecrets(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	g := NewDeterministicGuard(GuardConfig{
		PerChatLimit:     2,
		PerChatWindow:    10 * time.Second,
		GlobalLimit:      3,
		GlobalWindow:     10 * time.Second,
		MaxMessageLength: 50,
		Secrets:          []string{"super-secret-api-key-1234"},
	})
	g.nowFunc = func() time.Time { return now }

	// Empty response blocked
	if ok, _ := g.CheckOutbound("chat1", "response", "   "); ok {
		t.Fatal("expected empty response to be blocked")
	}

	// Overlong message blocked
	if ok, _ := g.CheckOutbound("chat1", "response", strings.Repeat("a", 51)); ok {
		t.Fatal("expected overlong message to be blocked")
	}

	// Configured secret blocked
	if ok, _ := g.CheckOutbound("chat1", "response", "key is super-secret-api-key-1234"); ok {
		t.Fatal("expected configured secret leak to be blocked")
	}

	// Token pattern blocked
	if ok, _ := g.CheckOutbound("chat1", "response", "Bearer abcdefghijklmnopqrstuvwxyz123456"); ok {
		t.Fatal("expected bearer token pattern to be blocked")
	}

	// Per-chat limit (2)
	if ok, reason := g.CheckOutbound("chat1", "response", "msg 1"); !ok {
		t.Fatalf("expected msg 1 allowed, got: %s", reason)
	}
	if ok, reason := g.CheckOutbound("chat1", "response", "msg 2"); !ok {
		t.Fatalf("expected msg 2 allowed, got: %s", reason)
	}
	if ok, _ := g.CheckOutbound("chat1", "response", "msg 3"); ok {
		t.Fatal("expected msg 3 to hit per-chat rate limit")
	}

	// Different chat still allowed up to global limit (3)
	if ok, reason := g.CheckOutbound("chat2", "response", "msg 1"); !ok {
		t.Fatalf("expected chat2 msg 1 allowed, got: %s", reason)
	}
	if ok, _ := g.CheckOutbound("chat3", "response", "msg 1"); ok {
		t.Fatal("expected chat3 msg 1 to hit global rate limit")
	}

	// Advance past window -> allowed again
	now = now.Add(11 * time.Second)
	if ok, reason := g.CheckOutbound("chat1", "response", "after window"); !ok {
		t.Fatalf("expected allowed after window, got: %s", reason)
	}
}

func TestValidateBehaviorName(t *testing.T) {
	valid := []string{"sales_agent", "agenda", "audio-brief-2"}
	for _, name := range valid {
		if err := ValidateBehaviorName(name); err != nil {
			t.Errorf("expected %q valid, got %v", name, err)
		}
	}

	invalid := []string{"", "__base", "../secret", "a/b", "a\\b", "foo.txt", "a b"}
	for _, name := range invalid {
		if err := ValidateBehaviorName(name); err == nil {
			t.Errorf("expected %q invalid", name)
		}
	}
}

func TestSanitizeMediaExt(t *testing.T) {
	cases := map[string]string{
		"image/jpeg":                 "jpg",
		"text/plain; charset=utf-8":  "txt",
		"application/pdf":            "pdf",
		"application/../../etc/evil": "bin",
		"":                           "bin",
		"invalid":                    "bin",
	}
	for mime, want := range cases {
		if got := SanitizeMediaExt(mime); got != want {
			t.Errorf("SanitizeMediaExt(%q) = %q, want %q", mime, got, want)
		}
	}
}

func TestValidateCustomActionURL(t *testing.T) {
	if err := ValidateCustomActionURL("https://api.example.com/hook", nil, false); err != nil {
		t.Errorf("expected public https URL valid, got %v", err)
	}
	if err := ValidateCustomActionURL("file:///etc/passwd", nil, true); err == nil {
		t.Error("expected file:// scheme rejected")
	}
	if err := ValidateCustomActionURL("http://169.254.169.254/latest/meta-data", nil, true); err == nil {
		t.Error("expected metadata IP always rejected")
	}
	if err := ValidateCustomActionURL("http://127.0.0.1:8080/hook", nil, false); err == nil {
		t.Error("expected loopback rejected when allowPrivate=false")
	}
	if err := ValidateCustomActionURL("http://127.0.0.1:8080/hook", nil, true); err != nil {
		t.Errorf("expected loopback allowed when allowPrivate=true, got %v", err)
	}
	if err := ValidateCustomActionURL("https://other.com/hook", []string{"api.example.com"}, false); err == nil {
		t.Error("expected unlisted host rejected when allowedHosts is set")
	}
}

func TestWithheldStore_Concurrent(t *testing.T) {
	store := NewWithheldStore()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id := store.Add("response", "hi", "chat@s.whatsapp.net", func() error { return nil })
			if id <= 0 {
				t.Errorf("expected positive ID, got %d", id)
			}
		}()
	}
	wg.Wait()

	act, ok := store.PopLatest()
	if !ok || act == nil {
		t.Fatal("expected PopLatest to return an action")
	}

	id := store.Add("send_media", "42", "chat@s.whatsapp.net", func() error { return nil })
	byID, ok := store.PopByID(id)
	if !ok || byID.ID != id {
		t.Fatalf("expected PopByID(%d) to succeed", id)
	}
	if _, ok := store.PopByID(id); ok {
		t.Fatal("expected second PopByID to return false")
	}
}

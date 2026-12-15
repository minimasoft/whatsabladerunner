package app

import (
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"

	"whatsabladerunner/pkg/history"
	"whatsabladerunner/pkg/llm"
)

func newTestApp(t *testing.T) *App {
	t.Helper()
	tmp := t.TempDir()
	hist, err := history.New(filepath.Join(tmp, "history.db"))
	if err != nil {
		t.Fatalf("history.New: %v", err)
	}
	t.Cleanup(func() { _ = hist.Close() })
	a := New(nil, hist, filepath.Join(tmp, "config"))
	t.Cleanup(func() { a.Shutdown(2 * time.Second) })
	return a
}

func TestApp_WhatsAppAuthEventsAndLoggedOutRecovery(t *testing.T) {
	a := newTestApp(t)

	var factoryCalls int32
	doneCh := make(chan struct{}, 2)
	a.SetClientFactory(func() (*whatsmeow.Client, error) {
		atomic.AddInt32(&factoryCalls, 1)
		doneCh <- struct{}{}
		return nil, errors.New("test factory stop")
	})

	// Trigger LoggedOut twice concurrently — should deduplicate
	a.HandleEvent(&events.LoggedOut{OnConnect: true, Reason: events.ConnectFailureLoggedOut})
	a.HandleEvent(&events.LoggedOut{OnConnect: true, Reason: events.ConnectFailureLoggedOut})

	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("expected client factory to be invoked on LoggedOut")
	}

	if got := atomic.LoadInt32(&factoryCalls); got != 1 {
		t.Fatalf("expected deduplicated 1 factory call, got %d", got)
	}

	// Test permanent non-logout auth events
	a.HandleEvent(&events.ClientOutdated{})
	if st := a.WhatsAppStatus(); st.AuthState != WAAuthClientOutdated {
		t.Fatalf("expected client_outdated, got %s", st.AuthState)
	}

	a.HandleEvent(&events.StreamReplaced{})
	if st := a.WhatsAppStatus(); st.AuthState != WAAuthStreamReplaced {
		t.Fatalf("expected stream_replaced, got %s", st.AuthState)
	}

	a.HandleEvent(&events.TemporaryBan{Code: events.TempBanSentToTooManyPeople, Expire: time.Minute})
	if st := a.WhatsAppStatus(); st.AuthState != WAAuthTempBanned {
		t.Fatalf("expected temp_banned, got %s", st.AuthState)
	}

	a.HandleEvent(&events.Connected{})
	if st := a.WhatsAppStatus(); st.AuthState != WAAuthConnected || st.LastError != "" {
		t.Fatalf("expected connected with cleared error, got %+v", st)
	}
}

func TestApp_LLMAuthErrorTrackingAndSecretScrubbing(t *testing.T) {
	a := newTestApp(t)
	llm.SetRedactedSecrets("csk-super-secret-dead-token-12345")

	a.RecordLLMError(&llm.AuthError{
		Provider:   "cerebras",
		StatusCode: 401,
		Message:    "invalid key csk-super-secret-dead-token-12345",
	})

	st := a.LLMStatus()
	if !st.AuthDead || st.Status != "auth_error" {
		t.Fatalf("expected auth_dead=true status=auth_error, got %+v", st)
	}
	if strings.Contains(st.LastError, "csk-super-secret-dead-token-12345") {
		t.Fatalf("secret leaked in LLMStatus.LastError: %s", st.LastError)
	}

	a.RecordLLMSuccess()
	st = a.LLMStatus()
	if st.AuthDead || st.Status != "ok" || st.LastError != "" {
		t.Fatalf("expected healthy LLMStatus after success, got %+v", st)
	}
}

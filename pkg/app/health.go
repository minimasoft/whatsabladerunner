package app

import (
	"context"
	"time"

	"whatsabladerunner/pkg/llm"
)

const (
	WAAuthInitializing   = "initializing"
	WAAuthConnecting     = "connecting"
	WAAuthConnected      = "connected"
	WAAuthQRRequired     = "qr_required"
	WAAuthLoggedOut      = "logged_out"
	WAAuthDisconnected   = "disconnected"
	WAAuthError          = "auth_error"
	WAAuthClientOutdated = "client_outdated"
	WAAuthTempBanned     = "temp_banned"
	WAAuthStreamReplaced = "stream_replaced"
)

// WhatsAppHealth tracks the live authentication and connection state of the WhatsApp client.
type WhatsAppHealth struct {
	AuthState   string     `json:"auth_state"`
	LastEvent   string     `json:"last_event,omitempty"`
	LastError   string     `json:"last_error,omitempty"`
	Reason      string     `json:"reason,omitempty"`
	UpdatedAt   time.Time  `json:"updated_at"`
	QRAvailable bool       `json:"qr_available"`
	QRCode      string     `json:"-"`
	QRExpiresAt *time.Time `json:"qr_expires_at,omitempty"`
}

// LLMHealth tracks the active LLM provider's authentication and reachability health.
type LLMHealth struct {
	Status        string     `json:"status"` // unconfigured, checking, ok, auth_error, error
	Provider      string     `json:"provider"`
	Model         string     `json:"model"`
	AuthDead      bool       `json:"auth_dead"`
	LastError     string     `json:"last_error,omitempty"`
	LastErrorAt   *time.Time `json:"last_error_at,omitempty"`
	LastOKAt      *time.Time `json:"last_ok_at,omitempty"`
	LastCheckedAt *time.Time `json:"last_checked_at,omitempty"`
}

// WhatsAppStatus returns a thread-safe snapshot of WhatsApp authentication/connection health.
func (a *App) WhatsAppStatus() WhatsAppHealth {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.waHealth
}

// CurrentQR returns the currently active QR pairing code, if any.
func (a *App) CurrentQR() (string, *time.Time, bool) {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	if !a.waHealth.QRAvailable || a.waHealth.QRCode == "" {
		return "", nil, false
	}
	var exp *time.Time
	if a.waHealth.QRExpiresAt != nil {
		t := *a.waHealth.QRExpiresAt
		exp = &t
	}
	return a.waHealth.QRCode, exp, true
}

// SetQRCode updates the pending QR pairing state (exported for testing and pairing loop).
func (a *App) SetQRCode(code string, expiresAt *time.Time) {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	if code == "" {
		a.waHealth.QRAvailable = false
		a.waHealth.QRCode = ""
		a.waHealth.QRExpiresAt = nil
		a.waHealth.UpdatedAt = time.Now()
		return
	}
	a.waHealth.AuthState = WAAuthQRRequired
	a.waHealth.LastEvent = "qr_code"
	a.waHealth.QRAvailable = true
	a.waHealth.QRCode = code
	a.waHealth.QRExpiresAt = expiresAt
	a.waHealth.UpdatedAt = time.Now()
}

func (a *App) updateWAHealth(fn func(h *WhatsAppHealth)) {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	fn(&a.waHealth)
	a.waHealth.UpdatedAt = time.Now()
}

// LLMStatus returns a thread-safe snapshot of LLM authentication/reachability health.
func (a *App) LLMStatus() LLMHealth {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.llmHealth
}

// RecordLLMSuccess marks the active LLM client as healthy.
func (a *App) RecordLLMSuccess() {
	now := time.Now()
	a.stateMu.Lock()
	a.llmHealth.Status = "ok"
	a.llmHealth.AuthDead = false
	a.llmHealth.LastError = ""
	a.llmHealth.LastOKAt = &now
	a.llmHealth.LastCheckedAt = &now
	a.stateMu.Unlock()
}

// RecordLLMError records an LLM failure and flags dead/invalid API tokens.
func (a *App) RecordLLMError(err error) {
	if err == nil {
		return
	}
	now := time.Now()
	cleanErr := llm.ScrubSecrets(err.Error())
	isAuth := llm.IsAuthError(err)

	a.stateMu.Lock()
	if isAuth {
		a.llmHealth.Status = "auth_error"
		a.llmHealth.AuthDead = true
	} else {
		a.llmHealth.Status = "error"
	}
	a.llmHealth.LastError = cleanErr
	a.llmHealth.LastErrorAt = &now
	a.llmHealth.LastCheckedAt = &now
	a.stateMu.Unlock()
}

// trackedLLMClient wraps an llm.Client to update App's LLMHealth on every Chat call.
type trackedLLMClient struct {
	app   *App
	inner llm.Client
}

func (t *trackedLLMClient) Chat(ctx context.Context, messages []llm.Message, options map[string]interface{}) (*llm.Message, error) {
	res, err := t.inner.Chat(ctx, messages, options)
	if err != nil {
		t.app.RecordLLMError(err)
		return nil, err
	}
	t.app.RecordLLMSuccess()
	return res, nil
}

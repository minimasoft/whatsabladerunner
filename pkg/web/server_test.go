package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"whatsabladerunner/pkg/app"
	"whatsabladerunner/pkg/batata"
	"whatsabladerunner/pkg/history"
	"whatsabladerunner/pkg/llm"
)

func setupTestServer(t *testing.T, token string) (*Server, *app.App, string) {
	t.Helper()
	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, "config")
	logsDir := filepath.Join(tmp, "logs", "llm")
	mediaDir := filepath.Join(tmp, "plain_media")

	// Minimal prompt templates so PreviewPrompt works
	for rel, content := range map[string]string{
		"system/00_main.txt":             "System ({{.Language}}) {{.Date}}",
		"modes/context.txt":              "Mem: {{.Memories}}\nTasks: {{.Tasks}}\nCtx: {{.Context}}\nMsg: {{.Message}}",
		"modes/protocol.txt":             "Actions: {{.AvailableActions}}",
		"modes/command/00_main.txt":      "Command Mode",
		"modes/task/00_main.txt":         "Task Mode: {{.CurrentTask}}",
		"modes/behavior/__base.txt":      "Behavior Mode: {{.EnabledBehaviors}}",
		"modes/behavior/sales_agent.txt": "Be helpful.",
		"watcher/context.txt":            "Proposed: {{.ProposedMessage}}\nCtx: {{.Context}}",
		"watcher/protocol.txt":           "Return JSON proceed/block",
		"watcher/rules/00_basic.txt":     "No secrets.",
		"memories.txt":                   "User likes coffee.",
		"keys/cerebras.txt":              "csk-super-secret-file-key-999999999",
	} {
		full := filepath.Join(cfgDir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}

	hist, err := history.New(filepath.Join(tmp, "history.db"))
	if err != nil {
		t.Fatalf("history.New: %v", err)
	}
	t.Cleanup(func() { _ = hist.Close() })

	now := time.Now().Truncate(time.Second)
	_ = hist.SaveMessage("m1", "12345@s.whatsapp.net", "12345@s.whatsapp.net", "hello bot", now.Add(-2*time.Minute), false)
	_ = hist.SaveMessage("m2", "12345@s.whatsapp.net", "Me", "hi human", now.Add(-1*time.Minute), true)

	imgID, _ := hist.SaveMedia(history.MediaInfo{
		MessageID: "mm1",
		ChatJID:   "12345@s.whatsapp.net",
		SenderJID: "12345@s.whatsapp.net",
		MediaType: "image",
		MimeType:  "image/jpeg",
		Filename:  "jpg",
		Timestamp: now,
	})
	svgID, _ := hist.SaveMedia(history.MediaInfo{
		MessageID: "mm2",
		ChatJID:   "12345@s.whatsapp.net",
		SenderJID: "12345@s.whatsapp.net",
		MediaType: "docs",
		MimeType:  "image/svg+xml",
		Filename:  "svg",
		Timestamp: now,
	})
	audioID, _ := hist.SaveMedia(history.MediaInfo{
		MessageID: "mm3",
		ChatJID:   "12345@s.whatsapp.net",
		SenderJID: "12345@s.whatsapp.net",
		MediaType: "audio",
		MimeType:  "audio/ogg",
		Filename:  "ogg",
		Timestamp: now,
	})

	_ = os.MkdirAll(filepath.Join(mediaDir, "image"), 0755)
	_ = os.MkdirAll(filepath.Join(mediaDir, "docs"), 0755)
	_ = os.MkdirAll(filepath.Join(mediaDir, "audio"), 0755)
	_ = os.WriteFile(filepath.Join(mediaDir, "image", "1.jpg"), []byte("jpegdata"), 0600)
	_ = os.WriteFile(filepath.Join(mediaDir, "docs", "2.svg"), []byte("<svg></svg>"), 0600)
	_ = os.WriteFile(filepath.Join(mediaDir, "audio", "3.ogg"), []byte("oggdata"), 0600)
	_ = os.WriteFile(filepath.Join(mediaDir, "audio", "3.transcript.txt"), []byte("hello from voice note"), 0600)
	_ = imgID
	_ = svgID
	_ = audioID

	// Seed LLM logs including a secret that should be scrubbed on read
	_ = os.MkdirAll(logsDir, 0755)
	_ = os.WriteFile(filepath.Join(logsDir, "2026-01-29T20:19:09.455-cerebras-mode-command-prompt.txt"), []byte("prompt with csk-secret-api-key-1234567890"), 0600)
	_ = os.WriteFile(filepath.Join(logsDir, "2026-01-29T20:19:09.455-cerebras-mode-command-response.txt"), []byte(`{"actions":[]}`), 0600)

	application := app.New(nil, hist, cfgDir)
	application.Batata.Config = batata.Config{
		Language:               batata.LangEnglish,
		BrainProvider:          "cerebras",
		CerebrasKey:            "csk-secret-api-key-1234567890",
		CerebrasModel:          "gpt-oss-120b",
		TranscriptionServer:    "http://localhost:8000",
		TranscriptionServerKey: "tr-secret-transcription-key-987654",
		TranscriptionModel:     "whisper",
	}
	llm.SetRedactedSecrets(application.Batata.Config.CerebrasKey, application.Batata.Config.TranscriptionServerKey)
	application.Withheld.Add("response", "blocked message", "12345@s.whatsapp.net", func() error { return nil })
	_, _ = application.Bot.TaskManager.CreateTask("Ask about dinner", "12345@s.whatsapp.net", "Ask nicely", "")
	_, _ = application.Bot.BehaviorManager.EnableBehavior("12345@s.whatsapp.net", "sales_agent", "test")

	srv := NewServer(application, Config{
		Addr:     "127.0.0.1:0",
		Token:    token,
		LogsDir:  logsDir,
		MediaDir: mediaDir,
	})
	return srv, application, tmp
}

func TestInspectorEndpointsAndSecretRedaction(t *testing.T) {
	srv, _, _ := setupTestServer(t, "")
	h := srv.Handler()

	// 1. Static UI
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "BLADY") {
		t.Fatalf("GET /: code=%d", rec.Code)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header")
	}

	// 2. /api/status
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/status: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// 3. /api/config must redact secrets
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/config", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/config: code=%d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "csk-secret-api-key") || strings.Contains(body, "tr-secret-transcription-key") {
		t.Fatalf("secret leaked in /api/config: %s", body)
	}

	// 4. /api/prompts must not expose config/keys
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/prompts", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/prompts: code=%d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "csk-super-secret-file-key") {
		t.Fatalf("config/keys leaked in /api/prompts")
	}

	// 5. /api/prompts/preview for all modes
	for _, mode := range []string{"command", "task", "behavior", "watcher"} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/prompts/preview?mode="+mode+"&chat_jid=12345@s.whatsapp.net&message=hi", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/prompts/preview?mode=%s: code=%d body=%s", mode, rec.Code, rec.Body.String())
		}
	}

	// 6. Chats, messages, tasks, behaviors, safety, memories, buttons, contacts, media, logs, activity
	for _, ep := range []string{
		"/api/contacts",
		"/api/chats",
		"/api/chats/12345@s.whatsapp.net/messages",
		"/api/tasks?include_deleted=1",
		"/api/behaviors",
		"/api/safety",
		"/api/buttons",
		"/api/memories",
		"/api/media",
		"/api/media/3/transcript",
		"/api/logs/llm",
		"/api/activity",
	} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, ep, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: code=%d body=%s", ep, rec.Code, rec.Body.String())
		}
	}

	// 7. Media Content-Disposition safety (inline for jpeg, attachment for svg)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/media/1/file", nil))
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "inline;") {
		t.Fatalf("expected inline for jpeg, got code=%d cd=%q", rec.Code, rec.Header().Get("Content-Disposition"))
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/media/2/file", nil))
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("expected attachment for svg, got code=%d cd=%q", rec.Code, rec.Header().Get("Content-Disposition"))
	}

	// 8. LLM log detail redacts secrets & rejects traversal
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/logs/llm/2026-01-29T20:19:09.455-cerebras-mode-command", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET log detail: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "csk-secret-api-key") || !strings.Contains(rec.Body.String(), "[REDACTED]") {
		t.Fatalf("expected secret scrubbed in log detail: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/logs/llm/..%2F..%2Fetc%2Fpasswd", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on traversal log id, got %d", rec.Code)
	}
}

func TestInspectorAuthMiddleware(t *testing.T) {
	srv, _, _ := setupTestServer(t, "top-secret-token")
	h := srv.Handler()

	// Unauthenticated API -> 401
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}

	// Static UI still loads -> 200
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for static UI, got %d", rec.Code)
	}

	// Bearer token -> 200
	req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	req.Header.Set("Authorization", "Bearer top-secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with bearer token, got %d", rec.Code)
	}

	// Login via POST /api/auth -> sets cookie -> cookie unlocks /api/status
	loginReq := httptest.NewRequest(http.MethodPost, "/api/auth", bytes.NewBufferString(`{"token":"top-secret-token"}`))
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("POST /api/auth failed: %d", loginRec.Code)
	}
	cookies := loginRec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("expected auth cookie")
	}

	req2 := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	req2.AddCookie(cookies[0])
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 with cookie, got %d", rec2.Code)
	}
}

func TestInspectorSSEStreaming(t *testing.T) {
	srv, application, _ := setupTestServer(t, "")
	if err := srv.Start(); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+srv.Addr()+"/api/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("SSE request failed: %v", err)
	}
	defer resp.Body.Close()

	scanner := bufio.NewScanner(resp.Body)
	gotConnected := false
	gotActivity := false

	go func() {
		time.Sleep(50 * time.Millisecond)
		application.Activity.Publish("message.in", "12345@s.whatsapp.net", "sse test ping", nil)
	}()

	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "event: connected") {
			gotConnected = true
		}
		if strings.HasPrefix(line, "data: ") && strings.Contains(line, "sse test ping") {
			var evt app.ActivityEvent
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &evt); err == nil && evt.Summary == "sse test ping" {
				gotActivity = true
				cancel()
				break
			}
		}
	}

	if !gotConnected || !gotActivity {
		t.Fatalf("SSE failed: gotConnected=%v gotActivity=%v", gotConnected, gotActivity)
	}
}

func TestInspectorWhatsAppQRAndAuthHealth(t *testing.T) {
	srv, application, _ := setupTestServer(t, "")
	h := srv.Handler()

	// No QR active -> 404
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/whatsapp/qr.png", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 when no QR active, got %d", rec.Code)
	}

	// Set active QR + dead LLM token
	exp := time.Now().Add(30 * time.Second)
	application.SetQRCode("2@test-whatsapp-qr-payload-12345", &exp)
	application.RecordLLMError(&llm.AuthError{Provider: "cerebras", StatusCode: 401, Message: "invalid api key"})

	// QR PNG endpoint -> 200 image/png with PNG magic header
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/whatsapp/qr.png", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for QR PNG, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("expected image/png, got %q", rec.Header().Get("Content-Type"))
	}
	if !bytes.HasPrefix(rec.Body.Bytes(), []byte{0x89, 'P', 'N', 'G'}) {
		t.Fatalf("response body does not start with PNG magic bytes")
	}

	// /api/status reports qr_available and llm.auth_dead
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/status: %d", rec.Code)
	}
	var status map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	wa := status["whatsapp"].(map[string]any)
	if wa["qr_available"] != true || wa["auth_state"] != app.WAAuthQRRequired {
		t.Fatalf("unexpected whatsapp status: %+v", wa)
	}
	llmMap := status["llm"].(map[string]any)
	if llmMap["auth_dead"] != true || llmMap["status"] != "auth_error" {
		t.Fatalf("unexpected llm status: %+v", llmMap)
	}
}

func TestInspectorConfigManagementAndCSRF(t *testing.T) {
	srv, application, _ := setupTestServer(t, "")
	h := srv.Handler()

	// 1. CSRF: mutating request without X-Blady-UI -> 403
	req := httptest.NewRequest(http.MethodPut, "/api/config", bytes.NewBufferString(`{"brain_provider":"none"}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without X-Blady-UI, got %d", rec.Code)
	}

	// 2. CSRF: cross-origin Origin header -> 403
	req = httptest.NewRequest(http.MethodPut, "/api/config", bytes.NewBufferString(`{"brain_provider":"none"}`))
	req.Host = "127.0.0.1:8787"
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("X-Blady-UI", "1")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-origin Origin, got %d", rec.Code)
	}

	// 3. Valid PUT /api/config updates fields, preserves existing key when blank, and never leaks key
	req = httptest.NewRequest(http.MethodPut, "/api/config", bytes.NewBufferString(`{
		"brain_provider": "none",
		"language": 1,
		"timeout_seconds": 90,
		"cerebras_key": "",
		"blady_log_llm": false
	}`))
	req.Header.Set("X-Blady-UI", "1")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/config failed: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "csk-secret-api-key") {
		t.Fatalf("secret leaked in PUT /api/config response")
	}
	cfg := application.Batata.GetConfig()
	if cfg.BrainProvider != "none" || cfg.Language != batata.LangSpanish || cfg.TimeoutSeconds != 90 || cfg.CerebrasKey != "csk-secret-api-key-1234567890" {
		t.Fatalf("unexpected updated config: %+v", cfg)
	}

	// 4. Clear cerebras key
	req = httptest.NewRequest(http.MethodPut, "/api/config", bytes.NewBufferString(`{"clear_cerebras_key": true}`))
	req.Header.Set("X-Blady-UI", "1")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || application.Batata.GetConfig().CerebrasKey != "" {
		t.Fatalf("expected cerebras key cleared, code=%d key=%q", rec.Code, application.Batata.GetConfig().CerebrasKey)
	}

	// 5. POST /api/config/test-llm against mock Gufo / OpenAI v1 server
	mockOpenAI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"flash-next"},{"id":"qwen3:8b"}]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer mockOpenAI.Close()

	req = httptest.NewRequest(http.MethodPost, "/api/config/test-llm", bytes.NewBufferString(`{"brain_provider":"openai","openai_base_url":"`+mockOpenAI.URL+`"}`))
	req.Header.Set("X-Blady-UI", "1")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "flash-next") {
		t.Fatalf("POST /api/config/test-llm failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// 6. PUT /api/memories persists atomically
	req = httptest.NewRequest(http.MethodPut, "/api/memories", bytes.NewBufferString(`{"content":"Prefers espresso."}`))
	req.Header.Set("X-Blady-UI", "1")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Prefers espresso.") {
		t.Fatalf("PUT /api/memories failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// 7. Task CRUD + Behavior template validation
	req = httptest.NewRequest(http.MethodPost, "/api/tasks", bytes.NewBufferString(`{"contact":"12345@s.whatsapp.net","objective":"Say hi","original_orders":"Greet politely"}`))
	req.Header.Set("X-Blady-UI", "1")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/tasks failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPut, "/api/behaviors/templates/..bad", bytes.NewBufferString(`{"content":"evil"}`))
	req.Header.Set("X-Blady-UI", "1")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid behavior template name, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPut, "/api/behaviors/templates/concise_reply", bytes.NewBufferString(`{"content":"Keep replies short."}`))
	req.Header.Set("X-Blady-UI", "1")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT behavior template failed: code=%d body=%s", rec.Code, rec.Body.String())
	}
}

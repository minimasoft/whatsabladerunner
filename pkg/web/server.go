package web

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"whatsabladerunner/pkg/app"
)

const (
	DefaultAddr    = "127.0.0.1:8787"
	authCookieName = "blady_inspector_token"
)

// Config configures the read-only web inspector server.
type Config struct {
	Addr     string
	Token    string
	LogsDir  string
	MediaDir string
}

// Server serves the read-only JSON inspection API and embedded web dashboard.
type Server struct {
	app        *app.App
	cfg        Config
	handler    http.Handler
	httpServer *http.Server
	listener   net.Listener
}

// NewServer constructs a new inspector Server for the given App.
func NewServer(a *app.App, cfg Config) *Server {
	if strings.TrimSpace(cfg.Addr) == "" {
		cfg.Addr = DefaultAddr
	}
	if strings.TrimSpace(cfg.LogsDir) == "" {
		cfg.LogsDir = "logs/llm"
	}
	if strings.TrimSpace(cfg.MediaDir) == "" {
		cfg.MediaDir = "plain_media"
	}

	s := &Server{
		app: a,
		cfg: cfg,
	}

	mux := http.NewServeMux()
	// Auth endpoints
	mux.HandleFunc("GET /api/auth/status", s.handleAuthStatus)
	mux.HandleFunc("POST /api/auth", s.handleAuthLogin)
	mux.HandleFunc("POST /api/auth/logout", s.handleAuthLogout)

	// Read-only inspection API
	mux.HandleFunc("GET /api/status", s.handleStatus)
	mux.HandleFunc("GET /api/whatsapp/qr.png", s.handleWhatsAppQR)
	mux.HandleFunc("GET /api/config", s.handleConfig)
	mux.HandleFunc("GET /api/contacts", s.handleContacts)
	mux.HandleFunc("GET /api/chats", s.handleChats)
	mux.HandleFunc("GET /api/chats/{jid}/messages", s.handleChatMessages)
	mux.HandleFunc("GET /api/tasks", s.handleTasks)
	mux.HandleFunc("GET /api/behaviors", s.handleBehaviors)
	mux.HandleFunc("GET /api/safety", s.handleSafety)
	mux.HandleFunc("GET /api/buttons", s.handleButtons)
	mux.HandleFunc("GET /api/memories", s.handleMemories)
	mux.HandleFunc("GET /api/prompts", s.handlePrompts)
	mux.HandleFunc("GET /api/prompts/preview", s.handlePromptPreview)
	mux.HandleFunc("GET /api/media", s.handleMediaList)
	mux.HandleFunc("GET /api/media/{id}/file", s.handleMediaFile)
	mux.HandleFunc("GET /api/media/{id}/transcript", s.handleMediaTranscript)
	mux.HandleFunc("GET /api/logs/llm", s.handleLLMLogsList)
	mux.HandleFunc("GET /api/logs/llm/{id}", s.handleLLMLogDetail)
	mux.HandleFunc("GET /api/activity", s.handleActivity)
	mux.HandleFunc("GET /api/events", s.handleEventsSSE)

	// Embedded static UI
	mux.Handle("GET /", s.staticHandler())

	s.handler = s.withSecurityHeaders(s.withAuth(mux))
	s.httpServer = &http.Server{
		Addr:              cfg.Addr,
		Handler:           s.handler,
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	return s
}

// Handler returns the root http.Handler (useful for httptest).
func (s *Server) Handler() http.Handler {
	return s.handler
}

// Start binds the TCP listener synchronously and begins serving HTTP requests in a goroutine.
func (s *Server) Start() error {
	ln, err := net.Listen("tcp", s.cfg.Addr)
	if err != nil {
		return fmt.Errorf("failed to bind inspector server on %s: %w", s.cfg.Addr, err)
	}
	s.listener = ln

	boundAddr := ln.Addr().String()
	fmt.Printf("[Web] Inspector listening at http://%s\n", boundAddr)
	if !isLoopbackAddr(boundAddr) && s.cfg.Token == "" {
		fmt.Printf("[Web] WARNING: Inspector bound to non-loopback address %s without BLADY_WEB_TOKEN! Set BLADY_WEB_TOKEN to protect your private WhatsApp data.\n", boundAddr)
	}

	go func() {
		if err := s.httpServer.Serve(ln); err != nil && err != http.ErrServerClosed {
			fmt.Printf("[Web] Inspector server error: %v\n", err)
		}
	}()
	return nil
}

// Addr returns the actual bound address if started, or the configured address.
func (s *Server) Addr() string {
	if s.listener != nil {
		return s.listener.Addr().String()
	}
	return s.cfg.Addr
}

// Shutdown gracefully stops the HTTP server.
func (s *Server) Shutdown(ctx context.Context) error {
	if s == nil || s.httpServer == nil {
		return nil
	}
	return s.httpServer.Shutdown(ctx)
}

func (s *Server) withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) isAuthenticated(r *http.Request) bool {
	if s.cfg.Token == "" {
		return true
	}
	expected := []byte(s.cfg.Token)

	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		provided := []byte(strings.TrimSpace(strings.TrimPrefix(auth, "Bearer ")))
		if subtle.ConstantTimeCompare(provided, expected) == 1 {
			return true
		}
	}
	if hdr := strings.TrimSpace(r.Header.Get("X-Blady-Token")); hdr != "" {
		if subtle.ConstantTimeCompare([]byte(hdr), expected) == 1 {
			return true
		}
	}
	if cookie, err := r.Cookie(authCookieName); err == nil && cookie.Value != "" {
		if subtle.ConstantTimeCompare([]byte(cookie.Value), expected) == 1 {
			return true
		}
	}
	return false
}

func (s *Server) withAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.Token == "" {
			next.ServeHTTP(w, r)
			return
		}
		// Allow static UI and auth endpoints without prior authentication.
		if !strings.HasPrefix(r.URL.Path, "/api/") ||
			r.URL.Path == "/api/auth" ||
			r.URL.Path == "/api/auth/logout" ||
			r.URL.Path == "/api/auth/status" {
			next.ServeHTTP(w, r)
			return
		}
		if !s.isAuthenticated(r) {
			writeJSONError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"auth_required": s.cfg.Token != "",
		"authenticated": s.isAuthenticated(r),
	})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Token == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if subtle.ConstantTimeCompare([]byte(body.Token), []byte(s.cfg.Token)) != 1 {
		writeJSONError(w, http.StatusUnauthorized, "invalid token")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    s.cfg.Token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	host = strings.TrimSpace(strings.ToLower(host))
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}

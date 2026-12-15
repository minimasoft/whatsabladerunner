package safety

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	DefaultPerChatLimit    = 10
	DefaultPerChatWindow   = 60 * time.Second
	DefaultGlobalLimit     = 30
	DefaultGlobalWindow    = 60 * time.Second
	DefaultMaxMessageBytes = 4096
)

var (
	behaviorNameRe  = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
	mediaExtRe      = regexp.MustCompile(`^[a-z0-9]{1,10}$`)
	secretPatternRe = regexp.MustCompile(`(?i)\b(?:csk-|sk-|bearer\s+)[A-Za-z0-9._\-]{16,}\b`)
)

// GuardConfig configures deterministic pre-LLM outbound guardrails.
type GuardConfig struct {
	PerChatLimit     int
	PerChatWindow    time.Duration
	GlobalLimit      int
	GlobalWindow     time.Duration
	MaxMessageLength int
	Secrets          []string
}

// DeterministicGuard enforces rate limits, secret leak checks, and message bounds.
type DeterministicGuard struct {
	mu               sync.Mutex
	perChatLimit     int
	perChatWindow    time.Duration
	globalLimit      int
	globalWindow     time.Duration
	maxMessageLength int
	secrets          []string
	chatTimestamps   map[string][]time.Time
	globalTimestamps []time.Time
	nowFunc          func() time.Time
}

// NewDeterministicGuard creates a guard with safe defaults for any zero-valued fields.
func NewDeterministicGuard(cfg GuardConfig) *DeterministicGuard {
	if cfg.PerChatLimit <= 0 {
		cfg.PerChatLimit = DefaultPerChatLimit
	}
	if cfg.PerChatWindow <= 0 {
		cfg.PerChatWindow = DefaultPerChatWindow
	}
	if cfg.GlobalLimit <= 0 {
		cfg.GlobalLimit = DefaultGlobalLimit
	}
	if cfg.GlobalWindow <= 0 {
		cfg.GlobalWindow = DefaultGlobalWindow
	}
	if cfg.MaxMessageLength <= 0 {
		cfg.MaxMessageLength = DefaultMaxMessageBytes
	}

	g := &DeterministicGuard{
		perChatLimit:     cfg.PerChatLimit,
		perChatWindow:    cfg.PerChatWindow,
		globalLimit:      cfg.GlobalLimit,
		globalWindow:     cfg.GlobalWindow,
		maxMessageLength: cfg.MaxMessageLength,
		chatTimestamps:   make(map[string][]time.Time),
		nowFunc:          time.Now,
	}
	g.SetSecrets(cfg.Secrets...)
	return g
}

// SetSecrets replaces the configured list of sensitive tokens to block from outbound messages.
func (g *DeterministicGuard) SetSecrets(secrets ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	filtered := make([]string, 0, len(secrets))
	for _, s := range secrets {
		s = strings.TrimSpace(s)
		if len(s) >= 8 {
			filtered = append(filtered, s)
		}
	}
	g.secrets = filtered
}

// GuardSnapshot is a read-only view of DeterministicGuard limits and current window usage.
type GuardSnapshot struct {
	PerChatLimit           int            `json:"per_chat_limit"`
	PerChatWindowSeconds   int            `json:"per_chat_window_seconds"`
	GlobalLimit            int            `json:"global_limit"`
	GlobalWindowSeconds    int            `json:"global_window_seconds"`
	MaxMessageLength       int            `json:"max_message_length"`
	ConfiguredSecretsCount int            `json:"configured_secrets_count"`
	GlobalUsedInWindow     int            `json:"global_used_in_window"`
	PerChatUsedInWindow    map[string]int `json:"per_chat_used_in_window"`
}

// Snapshot prunes expired timestamps and returns a safe read-only view of guard state.
func (g *DeterministicGuard) Snapshot() GuardSnapshot {
	g.mu.Lock()
	defer g.mu.Unlock()

	now := g.nowFunc()
	g.globalTimestamps = pruneOld(g.globalTimestamps, now.Add(-g.globalWindow))

	perChat := make(map[string]int)
	chatCutoff := now.Add(-g.perChatWindow)
	for chatID, ts := range g.chatTimestamps {
		pruned := pruneOld(ts, chatCutoff)
		if len(pruned) == 0 {
			delete(g.chatTimestamps, chatID)
		} else {
			g.chatTimestamps[chatID] = pruned
			perChat[chatID] = len(pruned)
		}
	}

	return GuardSnapshot{
		PerChatLimit:           g.perChatLimit,
		PerChatWindowSeconds:   int(g.perChatWindow.Seconds()),
		GlobalLimit:            g.globalLimit,
		GlobalWindowSeconds:    int(g.globalWindow.Seconds()),
		MaxMessageLength:       g.maxMessageLength,
		ConfiguredSecretsCount: len(g.secrets),
		GlobalUsedInWindow:     len(g.globalTimestamps),
		PerChatUsedInWindow:    perChat,
	}
}

// CheckOutbound validates an outbound action against deterministic rules before the LLM watcher runs.
func (g *DeterministicGuard) CheckOutbound(chatID, actionType, content string) (bool, string) {
	g.mu.Lock()
	defer g.mu.Unlock()

	trimmed := strings.TrimSpace(content)
	if actionType == "response" && trimmed == "" {
		return false, "outbound response is empty"
	}
	if len(content) > g.maxMessageLength {
		return false, fmt.Sprintf("outbound content exceeds max length (%d > %d)", len(content), g.maxMessageLength)
	}

	for _, secret := range g.secrets {
		if strings.Contains(content, secret) {
			return false, "outbound content contains a configured secret"
		}
	}
	if secretPatternRe.MatchString(content) {
		return false, "outbound content matches an API key or bearer token pattern"
	}

	now := g.nowFunc()

	// Prune global window
	globalCutoff := now.Add(-g.globalWindow)
	g.globalTimestamps = pruneOld(g.globalTimestamps, globalCutoff)
	if len(g.globalTimestamps) >= g.globalLimit {
		return false, fmt.Sprintf("global outbound rate limit exceeded (%d/%s)", g.globalLimit, g.globalWindow)
	}

	// Prune per-chat window
	if chatID != "" {
		chatCutoff := now.Add(-g.perChatWindow)
		ts := pruneOld(g.chatTimestamps[chatID], chatCutoff)
		if len(ts) >= g.perChatLimit {
			g.chatTimestamps[chatID] = ts
			return false, fmt.Sprintf("per-chat outbound rate limit exceeded (%d/%s)", g.perChatLimit, g.perChatWindow)
		}
		g.chatTimestamps[chatID] = append(ts, now)
	}

	g.globalTimestamps = append(g.globalTimestamps, now)
	return true, ""
}

func pruneOld(timestamps []time.Time, cutoff time.Time) []time.Time {
	idx := 0
	for idx < len(timestamps) && timestamps[idx].Before(cutoff) {
		idx++
	}
	if idx == 0 {
		return timestamps
	}
	if idx >= len(timestamps) {
		return timestamps[:0]
	}
	return append([]time.Time(nil), timestamps[idx:]...)
}

// ValidateBehaviorName ensures a behavior template name is a safe single path segment.
func ValidateBehaviorName(name string) error {
	if name == "" {
		return fmt.Errorf("behavior name cannot be empty")
	}
	if strings.HasPrefix(name, "__") {
		return fmt.Errorf("behavior name %q is reserved", name)
	}
	if !behaviorNameRe.MatchString(name) {
		return fmt.Errorf("invalid behavior name %q: must match [a-zA-Z0-9_-]+", name)
	}
	return nil
}

// SanitizeMediaExt safely extracts a file extension from a MIME type string.
func SanitizeMediaExt(mimetype string) string {
	if mimetype == "" {
		return "bin"
	}
	// Strip parameters such as "; charset=utf-8"
	if idx := strings.Index(mimetype, ";"); idx != -1 {
		mimetype = mimetype[:idx]
	}
	mimetype = strings.TrimSpace(strings.ToLower(mimetype))
	parts := strings.Split(mimetype, "/")
	if len(parts) != 2 {
		return "bin"
	}
	subtype := strings.TrimSpace(parts[1])
	switch subtype {
	case "jpeg":
		return "jpg"
	case "plain":
		return "txt"
	case "mpeg":
		return "mp3"
	case "ogg", "pdf", "png", "webp", "mp4", "gif", "csv", "json", "zip":
		return subtype
	}
	if mediaExtRe.MatchString(subtype) {
		return subtype
	}
	return "bin"
}

// ValidateCustomActionURL validates a custom action URL against SSRF and scheme abuse.
func ValidateCustomActionURL(rawURL string, allowedHosts []string, allowPrivate bool) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("unsupported URL scheme %q: only http and https are allowed", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("URL host cannot be empty")
	}

	// Always block cloud metadata endpoints
	lowerHost := strings.ToLower(host)
	if lowerHost == "169.254.169.254" || lowerHost == "169.254.170.2" || lowerHost == "fd00:ec2::254" || lowerHost == "metadata.google.internal" {
		return fmt.Errorf("access to metadata endpoint %q is forbidden", host)
	}

	hostExplicitlyAllowed := false
	if len(allowedHosts) > 0 {
		for _, allowed := range allowedHosts {
			if strings.EqualFold(host, strings.TrimSpace(allowed)) {
				hostExplicitlyAllowed = true
				break
			}
		}
		if !hostExplicitlyAllowed {
			return fmt.Errorf("host %q is not in allowed_hosts", host)
		}
	}

	if !allowPrivate && !hostExplicitlyAllowed {
		if lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".local") {
			return fmt.Errorf("private/local host %q is blocked (set allow_private_networks or allowed_hosts to permit)", host)
		}
		if ip := net.ParseIP(host); ip != nil {
			if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
				return fmt.Errorf("private/loopback IP %q is blocked (set allow_private_networks or allowed_hosts to permit)", host)
			}
		}
	}

	return nil
}

package llm

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	logMu              sync.RWMutex
	logEnabled         = initLogEnabled()
	logRedactedSecrets []string
)

func initLogEnabled() bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv("BLADY_LOG_LLM")))
	if v == "0" || v == "false" || v == "off" || v == "no" {
		return false
	}
	return true
}

// SetLoggingEnabled toggles LLM prompt/response file logging.
func SetLoggingEnabled(enabled bool) {
	logMu.Lock()
	defer logMu.Unlock()
	logEnabled = enabled
}

// IsLoggingEnabled returns whether LLM prompt/response file logging is enabled.
func IsLoggingEnabled() bool {
	logMu.RLock()
	defer logMu.RUnlock()
	return logEnabled
}

// ScrubSecrets redacts currently configured sensitive strings from s.
func ScrubSecrets(s string) string {
	logMu.RLock()
	secrets := append([]string(nil), logRedactedSecrets...)
	logMu.RUnlock()
	return scrubSecrets(s, secrets)
}

// SetRedactedSecrets registers sensitive strings to scrub from LLM logs.
func SetRedactedSecrets(secrets ...string) {
	logMu.Lock()
	defer logMu.Unlock()
	filtered := make([]string, 0, len(secrets))
	for _, s := range secrets {
		s = strings.TrimSpace(s)
		if len(s) >= 8 {
			filtered = append(filtered, s)
		}
	}
	logRedactedSecrets = filtered
}

func scrubSecrets(s string, secrets []string) string {
	for _, sec := range secrets {
		s = strings.ReplaceAll(s, sec, "[REDACTED]")
	}
	return s
}

// LogLLM handles logging of LLM prompts and responses with restrictive permissions.
// Filename convention: ISO8601 date with ms + llm engine [+ tag] + prompt|response.
func LogLLM(engine string, tag string, messages []Message, response *Message) {
	logMu.RLock()
	enabled := logEnabled
	secrets := append([]string(nil), logRedactedSecrets...)
	logMu.RUnlock()

	if !enabled {
		return
	}

	now := time.Now().Format("2006-01-02T15:04:05.000")
	logDir := "logs/llm"

	// Ensure directory exists with owner-only permissions
	if err := os.MkdirAll(logDir, 0700); err != nil {
		fmt.Printf("[Logger] Failed to create log directory: %v\n", err)
		return
	}

	tagSuffix := ""
	if tag != "" {
		tagSuffix = "-" + tag
	}

	// Log Prompt
	promptFilename := fmt.Sprintf("%s-%s%s-prompt.txt", now, engine, tagSuffix)
	promptPath := filepath.Join(logDir, promptFilename)

	var sb strings.Builder
	for _, m := range messages {
		sb.WriteString(fmt.Sprintf("[%s]: %s\n\n", m.Role, m.Content))
		sb.WriteString("------------------------------------------------\n\n")
	}

	promptContent := scrubSecrets(sb.String(), secrets)
	if err := os.WriteFile(promptPath, []byte(promptContent), 0600); err != nil {
		fmt.Printf("[Logger] Failed to write prompt log: %v\n", err)
	}

	// Log Response
	if response != nil {
		responseFilename := fmt.Sprintf("%s-%s%s-response.txt", now, engine, tagSuffix)
		responsePath := filepath.Join(logDir, responseFilename)
		respContent := scrubSecrets(response.Content, secrets)
		if err := os.WriteFile(responsePath, []byte(respContent), 0600); err != nil {
			fmt.Printf("[Logger] Failed to write response log: %v\n", err)
		}
	}
}

package llm

import (
	"context"
	"errors"
	"fmt"
)

// Message represents a chat message with role and content.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Client is the common interface for LLM providers.
type Client interface {
	Chat(ctx context.Context, messages []Message, options map[string]interface{}) (*Message, error)
}

// AuthError indicates a permanent authentication/authorization failure (HTTP 401/403)
// such as a dead, revoked, or invalid API token.
type AuthError struct {
	Provider   string
	StatusCode int
	Message    string
}

func (e *AuthError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("%s authentication failed (HTTP %d): %s", e.Provider, e.StatusCode, e.Message)
	}
	return fmt.Sprintf("%s authentication failed (HTTP %d)", e.Provider, e.StatusCode)
}

// IsAuthError reports whether err (or any wrapped error) is an *AuthError.
func IsAuthError(err error) bool {
	var ae *AuthError
	return errors.As(err, &ae)
}

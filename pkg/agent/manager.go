package agent

import (
	"context"
	"fmt"
	"sort"
	"sync"
)

type activeEntry struct {
	cancel context.CancelFunc
	gen    uint64
}

// ConversationManager handles active workflows for conversations.
type ConversationManager struct {
	mu             sync.Mutex
	nextGen        uint64
	activeContexts map[string]activeEntry
}

func NewConversationManager() *ConversationManager {
	return &ConversationManager{
		activeContexts: make(map[string]activeEntry),
	}
}

// StartWorkflow cancels any existing workflow for the conversation and starts a new one.
func (cm *ConversationManager) StartWorkflow(conversationID string, work func(ctx context.Context)) {
	cm.mu.Lock()

	if existing, exists := cm.activeContexts[conversationID]; exists {
		fmt.Printf("[Agent] Cancelling existing workflow for conversation: %s\n", conversationID)
		existing.cancel()
	}

	cm.nextGen++
	myGen := cm.nextGen
	ctx, cancel := context.WithCancel(context.Background())
	cm.activeContexts[conversationID] = activeEntry{cancel: cancel, gen: myGen}
	cm.mu.Unlock()

	go func() {
		defer func() {
			cancel()
			cm.mu.Lock()
			if cur, exists := cm.activeContexts[conversationID]; exists && cur.gen == myGen {
				delete(cm.activeContexts, conversationID)
			}
			cm.mu.Unlock()
		}()

		fmt.Printf("[Agent] Starting new workflow for conversation: %s\n", conversationID)
		work(ctx)
	}()
}

// CancelAll cancels all active conversation workflows (used during graceful shutdown).
func (cm *ConversationManager) CancelAll() {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	for id, entry := range cm.activeContexts {
		entry.cancel()
		delete(cm.activeContexts, id)
	}
}

// ActiveCount returns the number of currently active workflows.
func (cm *ConversationManager) ActiveCount() int {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	return len(cm.activeContexts)
}

// ActiveConversations returns a sorted slice of currently active conversation IDs.
func (cm *ConversationManager) ActiveConversations() []string {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	ids := make([]string, 0, len(cm.activeContexts))
	for id := range cm.activeContexts {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

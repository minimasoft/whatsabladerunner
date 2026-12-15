package app

import (
	"sync"
	"time"
)

// ActivityEvent represents a runtime event observed by the application.
type ActivityEvent struct {
	ID        uint64         `json:"id"`
	Timestamp time.Time      `json:"timestamp"`
	Type      string         `json:"type"`
	ChatJID   string         `json:"chat_jid,omitempty"`
	Summary   string         `json:"summary"`
	Details   map[string]any `json:"details,omitempty"`
}

// ActivityHub is a bounded, thread-safe ring buffer and fan-out pub/sub hub for live inspection.
type ActivityHub struct {
	mu       sync.RWMutex
	capacity int
	nextID   uint64
	events   []ActivityEvent
	subs     map[uint64]chan ActivityEvent
	nextSub  uint64
}

// NewActivityHub creates a new ActivityHub with the given ring buffer capacity.
func NewActivityHub(capacity int) *ActivityHub {
	if capacity <= 0 {
		capacity = 200
	}
	return &ActivityHub{
		capacity: capacity,
		events:   make([]ActivityEvent, 0, capacity),
		subs:     make(map[uint64]chan ActivityEvent),
	}
}

// Publish records an event and notifies active subscribers without blocking.
func (h *ActivityHub) Publish(eventType, chatJID, summary string, details map[string]any) {
	if h == nil {
		return
	}

	h.mu.Lock()
	h.nextID++
	evt := ActivityEvent{
		ID:        h.nextID,
		Timestamp: time.Now(),
		Type:      eventType,
		ChatJID:   chatJID,
		Summary:   summary,
		Details:   details,
	}
	if len(h.events) >= h.capacity {
		copy(h.events, h.events[1:])
		h.events[len(h.events)-1] = evt
	} else {
		h.events = append(h.events, evt)
	}

	subs := make([]chan ActivityEvent, 0, len(h.subs))
	for _, ch := range h.subs {
		subs = append(subs, ch)
	}
	h.mu.Unlock()

	for _, ch := range subs {
		select {
		case ch <- evt:
		default:
			// Drop if subscriber is slow so WhatsApp event handling never stalls.
		}
	}
}

// Recent returns up to limit recent events, newest first.
func (h *ActivityHub) Recent(limit int) []ActivityEvent {
	if h == nil {
		return []ActivityEvent{}
	}
	h.mu.RLock()
	defer h.mu.RUnlock()

	total := len(h.events)
	if limit <= 0 || limit > total {
		limit = total
	}
	out := make([]ActivityEvent, 0, limit)
	for i := total - 1; i >= total-limit; i-- {
		out = append(out, h.events[i])
	}
	return out
}

// Subscribe returns a channel receiving live events and an unsubscribe function.
func (h *ActivityHub) Subscribe() (<-chan ActivityEvent, func()) {
	ch := make(chan ActivityEvent, 32)
	if h == nil {
		close(ch)
		return ch, func() {}
	}

	h.mu.Lock()
	h.nextSub++
	subID := h.nextSub
	h.subs[subID] = ch
	h.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.subs, subID)
			h.mu.Unlock()
			close(ch)
		})
	}
	return ch, unsub
}

func truncatePreview(s string, maxLen int) string {
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return string(runes[:maxLen]) + "..."
}

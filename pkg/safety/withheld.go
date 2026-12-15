package safety

import (
	"sync"
	"time"
)

const maxWithheldActions = 50

// WithheldAction represents a watcher-blocked action that can be released by the user.
type WithheldAction struct {
	ID           int
	ActionType   string
	Summary      string
	TargetChatID string
	Replay       func() error
	CreatedAt    time.Time
}

// WithheldStore is a bounded, thread-safe store of watcher-blocked actions.
type WithheldStore struct {
	mu      sync.Mutex
	nextID  int
	order   []int
	actions map[int]*WithheldAction
}

// NewWithheldStore creates a new WithheldStore.
func NewWithheldStore() *WithheldStore {
	return &WithheldStore{
		actions: make(map[int]*WithheldAction),
	}
}

// Add stores a blocked action and returns its unique ID.
func (s *WithheldStore) Add(actionType, summary, targetChatID string, replay func() error) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.nextID++
	id := s.nextID
	s.actions[id] = &WithheldAction{
		ID:           id,
		ActionType:   actionType,
		Summary:      summary,
		TargetChatID: targetChatID,
		Replay:       replay,
		CreatedAt:    time.Now(),
	}
	s.order = append(s.order, id)

	for len(s.order) > maxWithheldActions {
		oldest := s.order[0]
		s.order = s.order[1:]
		delete(s.actions, oldest)
	}

	return id
}

// PopLatest removes and returns the most recently withheld action.
func (s *WithheldStore) PopLatest() (*WithheldAction, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for len(s.order) > 0 {
		lastIdx := len(s.order) - 1
		id := s.order[lastIdx]
		s.order = s.order[:lastIdx]
		if act, ok := s.actions[id]; ok {
			delete(s.actions, id)
			return act, true
		}
	}
	return nil, false
}

// PopByID removes and returns a specific withheld action by ID.
func (s *WithheldStore) PopByID(id int) (*WithheldAction, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	act, ok := s.actions[id]
	if !ok {
		return nil, false
	}
	delete(s.actions, id)
	return act, true
}

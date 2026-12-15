package actions

import (
	"encoding/json"
	"fmt"
	"sort"
	"whatsabladerunner/pkg/behaviors"
	"whatsabladerunner/pkg/tasks"
)

// ActionSchema describes the action for the LLM
type ActionSchema struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"` // JSON Schema object
}

// ActionContext holds per-execution context for an action.
type ActionContext struct {
	Mode                   string
	ChatID                 string
	Context                []string
	Task                   *tasks.Task // nil if not in task mode
	BehaviorManager        *behaviors.BehaviorManager
	SendFunc               func(string)
	SendToContact          func(string)
	SendMasterFunc         func(string)
	SendButtonResponseFunc func(displayText, buttonID string)
	SendMediaFunc          func(chatJID string, mediaID int64)
	CheckMediaAccess       func(targetChatID string, mediaID int64) error
	WatcherChecked         bool
	ToolOutputs            *[]string // For returning tool results to the loop
}

// Action represents an executable action
type Action interface {
	GetSchema() ActionSchema
	Execute(ctx ActionContext, payload json.RawMessage) error
}

// Registry manages available actions
type Registry struct {
	actions map[string]Action
}

func NewRegistry() *Registry {
	return &Registry{
		actions: make(map[string]Action),
	}
}

func (r *Registry) Register(a Action) {
	schema := a.GetSchema()
	r.actions[schema.Name] = a
}

func (r *Registry) Get(name string) (Action, bool) {
	a, ok := r.actions[name]
	return a, ok
}

// GetSchemas returns a list of schemas for all registered actions, sorted by name
func (r *Registry) GetSchemas() []ActionSchema {
	return r.GetSchemasFiltered(nil)
}

// GetSchemasFiltered returns a list of schemas for actions NOT in the exclude list, sorted by name
func (r *Registry) GetSchemasFiltered(exclude []string) []ActionSchema {
	schemas := make([]ActionSchema, 0, len(r.actions))
	for name, a := range r.actions {
		excluded := false
		for _, e := range exclude {
			if e == name {
				excluded = true
				break
			}
		}
		if !excluded {
			schemas = append(schemas, a.GetSchema())
		}
	}
	// Sort for deterministic output
	sort.Slice(schemas, func(i, j int) bool {
		return schemas[i].Name < schemas[j].Name
	})
	return schemas
}

// GetSchemasByPredicate returns schemas for actions matching the predicate, sorted by name.
func (r *Registry) GetSchemasByPredicate(allow func(name string, act Action) bool) []ActionSchema {
	schemas := make([]ActionSchema, 0, len(r.actions))
	for name, a := range r.actions {
		if allow == nil || allow(name, a) {
			schemas = append(schemas, a.GetSchema())
		}
	}
	sort.Slice(schemas, func(i, j int) bool {
		return schemas[i].Name < schemas[j].Name
	})
	return schemas
}

// List returns all registered actions sorted by schema name.
func (r *Registry) List() []Action {
	list := make([]Action, 0, len(r.actions))
	for _, a := range r.actions {
		list = append(list, a)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].GetSchema().Name < list[j].GetSchema().Name
	})
	return list
}

// Validate checks if an action exists
func (r *Registry) Validate(name string) error {
	if _, ok := r.actions[name]; !ok {
		return fmt.Errorf("action '%s' is not registered", name)
	}
	return nil
}

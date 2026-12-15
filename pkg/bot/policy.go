package bot

import "whatsabladerunner/pkg/bot/actions"

const (
	ModeCommand  = "command"
	ModeTask     = "task"
	ModeBehavior = "behavior"
)

type modeRestrictedAction interface {
	AllowedModes() []string
}

var builtinAllowedActions = map[string]map[string]bool{
	ModeCommand: {
		"response":             true,
		"memory_update":        true,
		"memory_append":        true,
		"create_task":          true,
		"confirm_task":         true,
		"delete_task":          true,
		"pause_task":           true,
		"resume_task":          true,
		"enable_behavior":      true,
		"disable_behavior":     true,
		"send_media":           true,
		"send_media_to_master": true,
		"search_contacts":      true,
	},
	ModeTask: {
		"response":             true,
		"message_master":       true,
		"button_response":      true,
		"pause_task":           true,
		"send_media":           true,
		"send_media_to_master": true,
	},
	ModeBehavior: {
		"response":             true,
		"message_master":       true,
		"button_response":      true,
		"send_media_to_master": true,
	},
}

// IsActionAllowed enforces an explicit per-mode allowlist (deny-by-default).
func IsActionAllowed(mode string, actionName string, act actions.Action) bool {
	if act != nil {
		if restricted, ok := act.(modeRestrictedAction); ok {
			for _, allowedMode := range restricted.AllowedModes() {
				if allowedMode == mode {
					return true
				}
			}
			return false
		}
	}
	allowed, ok := builtinAllowedActions[mode]
	if !ok {
		return false
	}
	return allowed[actionName]
}

// RequiresWatcher returns true for all external or side-effecting actions in non-command modes.
func RequiresWatcher(mode string, actionName string, act actions.Action) bool {
	if mode == ModeCommand {
		return false
	}
	switch actionName {
	case "response", "button_response", "send_media":
		return true
	}
	if _, isCustom := act.(*actions.CustomAction); isCustom {
		return true
	}
	return false
}

package actions

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"whatsabladerunner/pkg/safety"
	"whatsabladerunner/pkg/tasks"
)

var defaultMemoryMu sync.Mutex

// --- EnableBehaviorAction ---

type EnableBehaviorAction struct {
	BehaviorsTemplatesDir string
}

func (a *EnableBehaviorAction) GetSchema() ActionSchema {
	return ActionSchema{
		Name:        "enable_behavior",
		Description: "Enable a behavior for a contact. The behavior file must exist in config/modes/behavior/ (without extension).",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"contact": {"type": "string", "description": "The contact JID or number."},
				"behavior": {"type": "string", "description": "The name of the behavior file (e.g. 'sales_agent')."},
				"comments": {"type": "string", "description": "Additional context or comments."}
			},
			"required": ["contact", "behavior"]
		}`),
	}
}

func (a *EnableBehaviorAction) Execute(ctx ActionContext, payload json.RawMessage) error {
	if ctx.BehaviorManager == nil {
		return fmt.Errorf("behavior manager not available in context")
	}

	var input struct {
		Contact  string `json:"contact"`
		Behavior string `json:"behavior"`
		Comments string `json:"comments"`
	}

	// Handle stringified JSON
	var contentStr string
	if err := json.Unmarshal(payload, &contentStr); err == nil {
		if err := json.Unmarshal([]byte(contentStr), &input); err != nil {
			return fmt.Errorf("failed to parse stringified enable_behavior content: %w", err)
		}
	} else {
		if err := json.Unmarshal(payload, &input); err != nil {
			return fmt.Errorf("failed to parse enable_behavior content: %w", err)
		}
	}

	if err := safety.ValidateBehaviorName(input.Behavior); err != nil {
		return fmt.Errorf("invalid behavior name: %w", err)
	}
	if a.BehaviorsTemplatesDir != "" {
		tmplPath := filepath.Join(a.BehaviorsTemplatesDir, input.Behavior+".txt")
		if _, err := os.Stat(tmplPath); err != nil {
			return fmt.Errorf("behavior template '%s' does not exist", input.Behavior)
		}
	}

	b, err := ctx.BehaviorManager.EnableBehavior(input.Contact, input.Behavior, input.Comments)
	if err != nil {
		return fmt.Errorf("failed to enable behavior: %w", err)
	}

	if ctx.ToolOutputs != nil {
		*ctx.ToolOutputs = append(*ctx.ToolOutputs, fmt.Sprintf("Behavior %d ('%s') enabled for %s.", b.ID, b.Name, b.Contact))
	}
	return nil
}

// --- DisableBehaviorAction ---

type DisableBehaviorAction struct{}

func (a *DisableBehaviorAction) GetSchema() ActionSchema {
	return ActionSchema{
		Name:        "disable_behavior",
		Description: "Disable (remove) a behavior by ID.",
		Parameters:  json.RawMessage(`{"type": "string", "description": "The Behavior ID."}`),
	}
}

func (a *DisableBehaviorAction) Execute(ctx ActionContext, payload json.RawMessage) error {
	if ctx.BehaviorManager == nil {
		return fmt.Errorf("behavior manager not available in context")
	}

	var idStr string
	if err := json.Unmarshal(payload, &idStr); err != nil {
		var idInt int
		if err := json.Unmarshal(payload, &idInt); err != nil {
			return fmt.Errorf("invalid payload for disable_behavior: %w", err)
		}
		idStr = strconv.Itoa(idInt)
	}

	id, err := strconv.Atoi(idStr)
	if err != nil {
		return fmt.Errorf("invalid behavior ID: %w", err)
	}

	if err := ctx.BehaviorManager.DisableBehavior(id); err != nil {
		return err
	}

	if ctx.ToolOutputs != nil {
		*ctx.ToolOutputs = append(*ctx.ToolOutputs, fmt.Sprintf("Behavior %d disabled.", id))
	}
	return nil
}

// --- MemoryUpdateAction ---

type MemoryUpdateAction struct {
	MemoriesPath string
	Mu           *sync.Mutex
}

func (a *MemoryUpdateAction) lock() *sync.Mutex {
	if a.Mu != nil {
		return a.Mu
	}
	return &defaultMemoryMu
}

func (a *MemoryUpdateAction) GetSchema() ActionSchema {
	return ActionSchema{
		Name:        "memory_update",
		Description: "The **full, updated version** of the Global Memory. Use this ONLY to REWRITE the entire memory. For adding lines, use memory_append. Global memory IS NOT FOR TASKS.",
		Parameters:  json.RawMessage(`{"type": "string", "description": "The full memory text."}`),
	}
}

func (a *MemoryUpdateAction) Execute(ctx ActionContext, payload json.RawMessage) error {
	var contentStr string
	if err := json.Unmarshal(payload, &contentStr); err != nil {
		// Try treating the payload itself as the string if it's not a JSON string (unlikely given how we parse)
		// But usually payload is the "content" field value.
		// If the LLM sends a string, it comes as a JSON string.
		return fmt.Errorf("invalid payload for memory_update: %w", err)
	}

	mu := a.lock()
	mu.Lock()
	defer mu.Unlock()

	if err := safety.WriteFileAtomic(a.MemoriesPath, []byte(contentStr), 0600); err != nil {
		return fmt.Errorf("failed to write memories: %w", err)
	}
	fmt.Println("Memories updated.")
	return nil
}

// --- MemoryAppendAction ---

type MemoryAppendAction struct {
	MemoriesPath string
	Mu           *sync.Mutex
}

func (a *MemoryAppendAction) lock() *sync.Mutex {
	if a.Mu != nil {
		return a.Mu
	}
	return &defaultMemoryMu
}

func (a *MemoryAppendAction) GetSchema() ActionSchema {
	return ActionSchema{
		Name:        "memory_append",
		Description: "Append a new line or lines to the Global Memory. Use this for incremental updates. Global memory IS NOT FOR TASKS.",
		Parameters:  json.RawMessage(`{"type": "string", "description": "The text to append."}`),
	}
}

func (a *MemoryAppendAction) Execute(ctx ActionContext, payload json.RawMessage) error {
	var contentStr string
	if err := json.Unmarshal(payload, &contentStr); err != nil {
		return fmt.Errorf("invalid payload for memory_append: %w", err)
	}

	mu := a.lock()
	mu.Lock()
	defer mu.Unlock()

	existing, err := os.ReadFile(a.MemoriesPath)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to read memories for append: %w", err)
	}

	var updated string
	if len(existing) > 0 {
		updated = string(existing) + "\n" + contentStr
	} else {
		updated = contentStr
	}

	if err := safety.WriteFileAtomic(a.MemoriesPath, []byte(updated), 0600); err != nil {
		return fmt.Errorf("failed to append to memories: %w", err)
	}

	fmt.Println("Memories appended.")
	return nil
}

// --- ResponseAction ---

type ResponseAction struct {
	SendFunc       func(string)
	CheckMessage   func(proposedMsg string, context []string) (bool, string, error)
	SendMasterFunc func(string)
	OnWatcherBlock func(blockedMsg string, targetChatJID string, sendFunc func(string))
	TaskManager    *tasks.TaskManager
}

func (a *ResponseAction) GetSchema() ActionSchema {
	return ActionSchema{
		Name:        "response",
		Description: "A message sent to the 3rd party (as the Master).",
		Parameters:  json.RawMessage(`{"type": "string", "description": "The message text."}`),
	}
}

func (a *ResponseAction) Execute(ctx ActionContext, payload json.RawMessage) error {
	var contentStr string
	if err := json.Unmarshal(payload, &contentStr); err != nil {
		return fmt.Errorf("invalid payload for response: %w", err)
	}

	sendMaster := ctx.SendMasterFunc
	if sendMaster == nil {
		sendMaster = a.SendMasterFunc
	}

	// Helper to send feedback to master
	logToMaster := func(msg string) {
		if sendMaster != nil {
			if ctx.Task != nil {
				sendMaster(fmt.Sprintf("[Blady][Task %d] : %s", ctx.Task.ID, msg))
			} else {
				sendMaster(fmt.Sprintf("[Blady] : %s", msg))
			}
		}
	}

	isExternal := ctx.Mode == "task" || ctx.Mode == "behavior" || ctx.Task != nil
	if isExternal {
		// Fallback Watcher check only if centralized Bot watcher did not already run
		if !ctx.WatcherChecked && a.CheckMessage != nil {
			proceed, reason, err := a.CheckMessage(contentStr, ctx.Context)
			if err != nil {
				logToMaster(fmt.Sprintf("Error in Watcher check: %v", err))
				return fmt.Errorf("watcher check error: %w", err)
			}

			if !proceed {
				fmt.Printf("Watcher BLOCKED message: %s. Reason: %s\n", contentStr, reason)
				logToMaster(fmt.Sprintf("[Watcher] : Blocked: \"%s\". Reason: %s ('LET IT BE' cancels block)", contentStr, reason))

				targetChat := ctx.ChatID
				if targetChat == "" && ctx.Task != nil {
					targetChat = ctx.Task.ChatID
				}
				if a.OnWatcherBlock != nil && ctx.SendToContact != nil {
					a.OnWatcherBlock(contentStr, targetChat, ctx.SendToContact)
				}
				return nil // Blocked, so we don't send
			}
		}

		// Send to contact (works for both Task and Behavior modes)
		if ctx.SendToContact != nil {
			ctx.SendToContact(contentStr)
		}

		// Transition task from pending to running on first response
		if ctx.Task != nil && ctx.Task.Status == tasks.StatusPending && a.TaskManager != nil {
			if err := a.TaskManager.SetTaskRunning(ctx.Task.ID); err != nil {
				fmt.Printf("Failed to set task running: %v\n", err)
			} else {
				ctx.Task.Status = tasks.StatusRunning
			}
		}
	} else {
		// Command Mode (Response to Master/Self)
		sendFn := ctx.SendFunc
		if sendFn == nil {
			sendFn = a.SendFunc
		}
		if sendFn != nil {
			sendFn("[Blady] : " + contentStr)
		}
	}
	return nil
}

// --- MessageMasterAction ---

type MessageMasterAction struct {
	SendMasterFunc func(string)
}

func (a *MessageMasterAction) GetSchema() ActionSchema {
	return ActionSchema{
		Name:        "message_master",
		Description: "A private note or summary for the Master.",
		Parameters:  json.RawMessage(`{"type": "string", "description": "The message content."}`),
	}
}

func (a *MessageMasterAction) Execute(ctx ActionContext, payload json.RawMessage) error {
	var contentStr string
	if err := json.Unmarshal(payload, &contentStr); err != nil {
		return fmt.Errorf("invalid payload for message_master: %w", err)
	}

	sendMaster := ctx.SendMasterFunc
	if sendMaster == nil {
		sendMaster = a.SendMasterFunc
	}
	if sendMaster != nil {
		if ctx.Task != nil {
			sendMaster(fmt.Sprintf("[Blady][Task %d] : %s", ctx.Task.ID, contentStr))
		} else {
			sendMaster(contentStr)
		}
	}
	return nil
}

// --- CreateTaskAction ---

type CreateTaskAction struct {
	TaskManager *tasks.TaskManager
	GetContacts func() string
	SendFunc    func(string) // for feedback in command mode
}

func (a *CreateTaskAction) GetSchema() ActionSchema {
	return ActionSchema{
		Name:        "create_task",
		Description: "A new task to be added to the task list. Contains objective and contact.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"objective": {"type": "string"},
				"contact": {"type": "string", "description": "The contact number (e.g. 12345@whats.me)"},
				"original_orders": {"type": "string"},
				"schedule_datetime": {"type": "string", "description": "ISO 8601 format without timezone (e.g. 2024-12-31T23:59), optional"}
			},
			"required": ["objective", "contact", "original_orders"]
		}`),
	}
}

func (a *CreateTaskAction) Execute(ctx ActionContext, payload json.RawMessage) error {
	var input tasks.CreateTaskContent
	// Handle string payload (if LLM messes up and sends stringified JSON)
	var contentStr string
	if err := json.Unmarshal(payload, &contentStr); err == nil {
		if err := json.Unmarshal([]byte(contentStr), &input); err != nil {
			return fmt.Errorf("failed to parse stringified create_task content: %w", err)
		}
	} else {
		if err := json.Unmarshal(payload, &input); err != nil {
			return fmt.Errorf("failed to parse create_task content: %w", err)
		}
	}

	sendFn := ctx.SendFunc
	if sendFn == nil {
		sendFn = a.SendFunc
	}

	// Validate contact
	if !a.isValidContact(input.Contact) {
		msg := fmt.Sprintf("Error: contact '%s' not found.", input.Contact)
		if sendFn != nil {
			sendFn("[Blady] : " + msg)
		}
		return fmt.Errorf("%s", msg)
	}

	task, err := a.TaskManager.CreateTask(input.Objective, input.Contact, input.OriginalOrders, input.ScheduleDatetime)
	if err != nil {
		msg := fmt.Sprintf("Error creating task: %v", err)
		if sendFn != nil {
			sendFn("[Blady] : " + msg)
		}
		return err
	}

	if sendFn != nil {
		taskJSON, _ := json.MarshalIndent(task, "", "  ")
		sendFn(fmt.Sprintf("[Blady] : Tarea creada:\n```json\n%s\n```", string(taskJSON)))
	}
	return nil
}

func (a *CreateTaskAction) isValidContact(contact string) bool {
	if contact == "" || a.GetContacts == nil {
		return false
	}
	contactsJSON := a.GetContacts()
	if contactsJSON == "" || contactsJSON == "[]" {
		return false
	}
	var entries []struct {
		Number string `json:"num"`
	}
	if err := json.Unmarshal([]byte(contactsJSON), &entries); err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.Number == contact {
			return true
		}
	}
	return false
}

// --- Task Management Actions ---

type TaskActionType string

const (
	TaskDelete  TaskActionType = "delete_task"
	TaskConfirm TaskActionType = "confirm_task"
	TaskPause   TaskActionType = "pause_task"
	TaskResume  TaskActionType = "resume_task"
)

type TaskManagementAction struct {
	Type               TaskActionType
	TaskManager        *tasks.TaskManager
	StartTaskCallback  func(*tasks.Task) // For confirm_task
	ResumeTaskCallback func(*tasks.Task) // For resume_task
}

func (a *TaskManagementAction) GetSchema() ActionSchema {
	desc := ""
	switch a.Type {
	case TaskDelete:
		desc = "Delete a task. Content is ID. ONLY BY USER REQUEST."
	case TaskConfirm:
		desc = "Confirm a newly created task to start working. Content is ID."
	case TaskPause:
		desc = "Pause a task. Content is ID."
	case TaskResume:
		desc = "Resume a task. Content is ID."
	}

	// Just accept ID as string or int, schema says string/int but we usually get string representation
	return ActionSchema{
		Name:        string(a.Type),
		Description: desc,
		Parameters:  json.RawMessage(`{"type": "string", "description": "The Task ID."}`),
	}
}

func (a *TaskManagementAction) Execute(ctx ActionContext, payload json.RawMessage) error {
	var idStr string
	if err := json.Unmarshal(payload, &idStr); err != nil {
		// Maybe it's an int
		var idInt int
		if err := json.Unmarshal(payload, &idInt); err != nil {
			return fmt.Errorf("invalid payload for %s: %w", a.Type, err)
		}
		idStr = strconv.Itoa(idInt)
	}

	id, err := parseTaskID(idStr)
	if err != nil {
		return fmt.Errorf("invalid ID for %s: %w", a.Type, err)
	}

	switch a.Type {
	case TaskDelete:
		return a.TaskManager.DeleteTask(id)
	case TaskConfirm:
		task, err := a.TaskManager.ConfirmTaskAndGet(id)
		if err != nil {
			return err
		}
		if a.StartTaskCallback != nil {
			a.StartTaskCallback(task)
		}
	case TaskPause:
		if ctx.Mode == "task" && ctx.Task != nil && id != ctx.Task.ID {
			return fmt.Errorf("cannot pause task %d from task %d", id, ctx.Task.ID)
		}
		return a.TaskManager.PauseTask(id)
	case TaskResume:
		if err := a.TaskManager.ResumeTask(id); err != nil {
			return err
		}
		if a.ResumeTaskCallback != nil {
			task, err := a.TaskManager.LoadTask(id)
			if err == nil {
				a.ResumeTaskCallback(task)
			}
		}
		return nil
	}
	return nil
}

func parseTaskID(s string) (int, error) {
	s = strings.Trim(s, `"`)
	s = strings.TrimSpace(s)
	return strconv.Atoi(s)
}

// --- SendMediaAction ---

type SendMediaAction struct {
	SendMediaFunc func(chatJID string, mediaID int64)
	ToMaster      bool
}

func (a *SendMediaAction) GetSchema() ActionSchema {
	name := "send_media"
	desc := "Send a media file back to the contact (in task mode) or to the current conversation."
	if a.ToMaster {
		name = "send_media_to_master"
		desc = "Send a media file private to the master."
	}
	return ActionSchema{
		Name:        name,
		Description: desc,
		Parameters:  json.RawMessage(`{"type": "string", "description": "The Media ID."}`),
	}
}

func (a *SendMediaAction) Execute(ctx ActionContext, payload json.RawMessage) error {
	var idStr string
	if err := json.Unmarshal(payload, &idStr); err != nil {
		var idInt int64
		if err := json.Unmarshal(payload, &idInt); err != nil {
			return fmt.Errorf("invalid payload: %w", err)
		}
		idStr = strconv.FormatInt(idInt, 10)
	}

	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid media ID: %w", err)
	}

	sendMediaFn := ctx.SendMediaFunc
	if sendMediaFn == nil {
		sendMediaFn = a.SendMediaFunc
	}
	if sendMediaFn != nil {
		target := ""
		if a.ToMaster {
			target = "master"
		} else {
			if ctx.Task != nil {
				target = ctx.Task.ChatID
			} else if ctx.ChatID != "" {
				target = ctx.ChatID
			}
			if ctx.CheckMediaAccess != nil {
				if err := ctx.CheckMediaAccess(target, id); err != nil {
					return fmt.Errorf("media access denied for ID %d: %w", id, err)
				}
			}
		}
		sendMediaFn(target, id)
	}
	return nil
}

// --- ButtonResponseAction ---

type ButtonResponseAction struct {
	SendButtonResponseFunc func(displayText, buttonID string)
	TaskManager            *tasks.TaskManager // needed for side-effect?
}

func (a *ButtonResponseAction) GetSchema() ActionSchema {
	return ActionSchema{
		Name:        "button_response",
		Description: "Click a button option.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"displayText": {"type": "string"},
				"buttonID": {"type": "string"}
			},
			"required": ["displayText"]
		}`),
	}
}

func (a *ButtonResponseAction) Execute(ctx ActionContext, payload json.RawMessage) error {
	var btnResp struct {
		DisplayText string `json:"displayText"`
		ButtonID    string `json:"buttonID"`
	}

	// Handle stringified JSON or direct object
	var contentStr string
	if err := json.Unmarshal(payload, &contentStr); err == nil {
		if err := json.Unmarshal([]byte(contentStr), &btnResp); err != nil {
			// Fallback: simple string
			btnResp.DisplayText = contentStr
		}
	} else {
		if err := json.Unmarshal(payload, &btnResp); err != nil {
			return fmt.Errorf("invalid payload for button_response: %w", err)
		}
	}

	sendBtnFn := ctx.SendButtonResponseFunc
	if sendBtnFn == nil {
		sendBtnFn = a.SendButtonResponseFunc
	}
	if sendBtnFn != nil {
		sendBtnFn(btnResp.DisplayText, btnResp.ButtonID)
	}

	// Side-effect: Transition task to running if pending
	if ctx.Task != nil && ctx.Task.Status == tasks.StatusPending && a.TaskManager != nil {
		if err := a.TaskManager.SetTaskRunning(ctx.Task.ID); err != nil {
			fmt.Printf("Failed to set task running: %v\n", err)
		}
	}
	return nil
}

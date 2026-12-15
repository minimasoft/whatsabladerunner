package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"whatsabladerunner/pkg/behaviors"
	"whatsabladerunner/pkg/bot/actions"
	"whatsabladerunner/pkg/llm"
	"whatsabladerunner/pkg/prompt"
	"whatsabladerunner/pkg/safety"
	"whatsabladerunner/pkg/tasks"
)

type Bot struct {
	clientMu        sync.RWMutex
	Client          llm.Client
	PromptManager   *prompt.PromptManager
	TaskManager     *tasks.TaskManager
	BehaviorManager *behaviors.BehaviorManager
	ActionRegistry  *actions.Registry
	ConfigDir       string

	SendFunc               func(string)
	SendMasterFunc         func(string)
	SendButtonResponseFunc func(displayText, buttonID string)
	SendMediaFunc          func(chatJID string, mediaID int64)
	Contacts               string
	ContactsFunc           func() string
	StartTaskCallback      func(*tasks.Task)
	ResumeTaskCallback     func(*tasks.Task)
	LanguageFunc           func() string

	// Guard provides deterministic pre-LLM outbound safety checks.
	Guard *safety.DeterministicGuard

	// OnWatcherBlock is called when watcher blocks an action, allowing the caller to store a replay closure for LET IT BE override.
	OnWatcherBlock func(actionType string, summary string, targetChatJID string, replay func() error)

	// CheckMediaAccess validates whether a target chat is allowed to receive a given media ID.
	CheckMediaAccess func(targetChatID string, mediaID int64) error

	SearchContactsFunc func(query string) string
}

func NewBot(client llm.Client, configDir string, sendFunc func(string), sendMasterFunc func(string), contacts string, reporter tasks.Reporter) *Bot {
	b := &Bot{
		Client:          client,
		PromptManager:   prompt.NewPromptManager(configDir),
		TaskManager:     tasks.NewTaskManager(filepath.Join(configDir, "tasks")),
		BehaviorManager: behaviors.NewBehaviorManager(filepath.Join(configDir, "behaviors")),
		ActionRegistry:  actions.NewRegistry(),
		ConfigDir:       configDir,
		SendFunc:        sendFunc,
		SendMasterFunc:  sendMasterFunc,
		Contacts:        contacts,
		Guard:           safety.NewDeterministicGuard(safety.GuardConfig{}),
	}
	b.TaskManager.Reporter = reporter
	b.TaskManager.SendFunc = sendMasterFunc

	b.registerActions()
	return b
}

// SetClient safely replaces the active LLM client.
func (b *Bot) SetClient(c llm.Client) {
	b.clientMu.Lock()
	defer b.clientMu.Unlock()
	b.Client = c
}

// GetClient safely retrieves the active LLM client.
func (b *Bot) GetClient() llm.Client {
	b.clientMu.RLock()
	defer b.clientMu.RUnlock()
	return b.Client
}

// RegisterSearchContacts registers the search_contacts action with the given lookup function.
func (b *Bot) RegisterSearchContacts(fn func(query string) string) {
	if fn == nil {
		return
	}
	b.SearchContactsFunc = fn
	b.ActionRegistry.Register(&actions.SearchContactsAction{
		SearchFunc: fn,
	})
}

func (b *Bot) promptLanguage() string {
	if b.LanguageFunc != nil {
		if lang := strings.TrimSpace(b.LanguageFunc()); lang != "" {
			return lang
		}
	}
	return "English"
}

func (b *Bot) getContactsJSON() string {
	if b.ContactsFunc != nil {
		return b.ContactsFunc()
	}
	return b.Contacts
}

func (b *Bot) registerActions() {
	b.ActionRegistry.Register(&actions.EnableBehaviorAction{
		BehaviorsTemplatesDir: filepath.Join(b.ConfigDir, "modes", "behavior"),
	})
	b.ActionRegistry.Register(&actions.DisableBehaviorAction{})

	memMu := &sync.Mutex{}
	b.ActionRegistry.Register(&actions.MemoryUpdateAction{
		MemoriesPath: filepath.Join(b.ConfigDir, "memories.txt"),
		Mu:           memMu,
	})
	b.ActionRegistry.Register(&actions.MemoryAppendAction{
		MemoriesPath: filepath.Join(b.ConfigDir, "memories.txt"),
		Mu:           memMu,
	})

	b.ActionRegistry.Register(&actions.ResponseAction{
		SendFunc:       b.SendFunc,
		CheckMessage:   b.CheckMessage,
		SendMasterFunc: b.SendMasterFunc,
		TaskManager:    b.TaskManager,
	})

	b.ActionRegistry.Register(&actions.MessageMasterAction{
		SendMasterFunc: b.SendMasterFunc,
	})

	b.ActionRegistry.Register(&actions.CreateTaskAction{
		TaskManager: b.TaskManager,
		GetContacts: b.getContactsJSON,
		SendFunc:    b.SendFunc,
	})

	taskActions := []actions.TaskActionType{
		actions.TaskDelete,
		actions.TaskConfirm,
		actions.TaskPause,
		actions.TaskResume,
	}
	for _, t := range taskActions {
		b.ActionRegistry.Register(&actions.TaskManagementAction{
			Type:        t,
			TaskManager: b.TaskManager,
			StartTaskCallback: func(task *tasks.Task) {
				if b.StartTaskCallback != nil {
					b.StartTaskCallback(task)
				}
			},
			ResumeTaskCallback: func(task *tasks.Task) {
				if b.ResumeTaskCallback != nil {
					b.ResumeTaskCallback(task)
				}
			},
		})
	}

	b.ActionRegistry.Register(&actions.SendMediaAction{
		SendMediaFunc: func(chatJID string, mediaID int64) {
			if b.SendMediaFunc != nil {
				b.SendMediaFunc(chatJID, mediaID)
			}
		},
		ToMaster: false,
	})
	b.ActionRegistry.Register(&actions.SendMediaAction{
		SendMediaFunc: func(chatJID string, mediaID int64) {
			if b.SendMediaFunc != nil {
				b.SendMediaFunc(chatJID, mediaID)
			}
		},
		ToMaster: true,
	})

	b.ActionRegistry.Register(&actions.ButtonResponseAction{
		SendButtonResponseFunc: func(displayText, buttonID string) {
			if b.SendButtonResponseFunc != nil {
				b.SendButtonResponseFunc(displayText, buttonID)
			}
		},
		TaskManager: b.TaskManager,
	})

	if b.SearchContactsFunc != nil {
		b.ActionRegistry.Register(&actions.SearchContactsAction{
			SearchFunc: b.SearchContactsFunc,
		})
	}

	actionsDir := filepath.Join(b.ConfigDir, "actions")
	if err := actions.LoadCustomActions(actionsDir, b.ActionRegistry); err != nil {
		fmt.Printf("Error loading custom actions: %v\n", err)
	}
}

// RawAction is used for initial parsing to handle flexible content types.
type RawAction struct {
	Type    string          `json:"type"`
	Content json.RawMessage `json:"content"`
}

type RawBotResponse struct {
	Actions []RawAction `json:"actions"`
}

// Action represents a processed action with string content.
type Action struct {
	Type    string `json:"type"`
	Content string `json:"content"`
}

// BotResponse is the processed response returned to callers.
type BotResponse struct {
	Actions []Action `json:"actions"`
}

type WatcherResponse struct {
	Action string `json:"action"`
	Reason string `json:"reason"`
}

func (b *Bot) CheckMessage(proposedMsg string, contextMsgs []string) (bool, string, error) {
	return b.CheckAction(context.Background(), "response", "", proposedMsg, contextMsgs)
}

func (b *Bot) CheckAction(ctx context.Context, actionType, targetChatID, proposedSummary string, contextMsgs []string) (bool, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if b.Guard != nil {
		if allowed, reason := b.Guard.CheckOutbound(targetChatID, actionType, proposedSummary); !allowed {
			return false, reason, nil
		}
	}

	client := b.GetClient()
	if client == nil {
		return false, "LLM client not configured", fmt.Errorf("LLM client not configured")
	}

	watcherData := prompt.WatcherData{
		ProposedMessage: fmt.Sprintf("[Action: %s]\n%s", actionType, proposedSummary),
		Context:         strings.Join(contextMsgs, "\n"),
	}

	watcherPrompt, err := b.PromptManager.LoadWatcherPrompt(watcherData)
	if err != nil {
		return false, "failed to load watcher prompt", fmt.Errorf("failed to load watcher prompt: %w", err)
	}

	sysPrompt, err := b.PromptManager.LoadSystemPrompt(b.promptLanguage())
	if err != nil {
		return false, "failed to load system prompt", fmt.Errorf("failed to load system prompt: %w", err)
	}

	msgs := []llm.Message{
		{Role: "system", Content: sysPrompt},
		{Role: "user", Content: watcherPrompt},
	}

	respMsg, err := client.Chat(ctx, msgs, map[string]interface{}{"log_tag": "watcher"})
	if err != nil {
		return false, "watcher LLM call failed", fmt.Errorf("watcher chat failed: %w", err)
	}

	content := cleanJSON(respMsg.Content)
	var watcherResp WatcherResponse
	if err := json.Unmarshal([]byte(content), &watcherResp); err != nil {
		return false, "watcher returned invalid JSON", fmt.Errorf("failed to parse watcher response json: %w", err)
	}

	// Fail-closed: only explicit "proceed" allows execution
	if strings.EqualFold(strings.TrimSpace(watcherResp.Action), "proceed") {
		return true, "", nil
	}

	reason := strings.TrimSpace(watcherResp.Reason)
	if reason == "" {
		reason = fmt.Sprintf("watcher denied action (status: %q)", watcherResp.Action)
	}
	return false, reason, nil
}

func (b *Bot) getAvailableActionsJSON(mode string) string {
	schemas := b.ActionRegistry.GetSchemasByPredicate(func(name string, act actions.Action) bool {
		return IsActionAllowed(mode, name, act)
	})
	data, err := json.MarshalIndent(schemas, "", "  ")
	if err != nil {
		return "[]"
	}
	return string(data)
}

// GetAvailableBehaviorsList returns the sorted list of available behavior template names.
func (b *Bot) GetAvailableBehaviorsList() []string {
	dir := filepath.Join(b.ConfigDir, "modes", "behavior")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []string{}
	}

	templates := make([]string, 0)
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".txt") && !strings.HasPrefix(entry.Name(), "__") {
			templates = append(templates, strings.TrimSuffix(entry.Name(), ".txt"))
		}
	}
	return templates
}

func (b *Bot) getAvailableBehaviors() string {
	return strings.Join(b.GetAvailableBehaviorsList(), ", ")
}

func (b *Bot) executeActionWithPolicy(ctx context.Context, mode string, rawAction RawAction, act actions.Action, actCtx actions.ActionContext) {
	if !IsActionAllowed(mode, rawAction.Type, act) {
		fmt.Printf("[Security] Blocked disallowed action '%s' in %s mode\n", rawAction.Type, mode)
		sendMaster := actCtx.SendMasterFunc
		if sendMaster == nil {
			sendMaster = b.SendMasterFunc
		}
		if sendMaster != nil {
			sendMaster(fmt.Sprintf("[Blady][Security] : Blocked disallowed action '%s' in %s mode.", rawAction.Type, mode))
		}
		return
	}

	if RequiresWatcher(mode, rawAction.Type, act) {
		summary := summarizeActionPayload(rawAction.Content)
		targetChat := actCtx.ChatID
		if targetChat == "" && actCtx.Task != nil {
			targetChat = actCtx.Task.ChatID
		}

		proceed, reason, err := b.CheckAction(ctx, rawAction.Type, targetChat, summary, actCtx.Context)
		if err != nil || !proceed {
			if reason == "" && err != nil {
				reason = err.Error()
			}
			fmt.Printf("[Watcher] BLOCKED %s: %s (reason: %s)\n", rawAction.Type, summary, reason)
			sendMaster := actCtx.SendMasterFunc
			if sendMaster == nil {
				sendMaster = b.SendMasterFunc
			}
			if sendMaster != nil {
				prefix := "[Blady][Watcher]"
				if actCtx.Task != nil {
					prefix = fmt.Sprintf("[Blady][Task %d][Watcher]", actCtx.Task.ID)
				}
				sendMaster(fmt.Sprintf("%s : Blocked %s: \"%s\". Reason: %s ('LET IT BE' cancels block)", prefix, rawAction.Type, summary, reason))
			}
			if b.OnWatcherBlock != nil {
				replayCtx := actCtx
				replayCtx.WatcherChecked = true
				payloadCopy := append(json.RawMessage(nil), rawAction.Content...)
				b.OnWatcherBlock(rawAction.Type, summary, targetChat, func() error {
					return act.Execute(replayCtx, payloadCopy)
				})
			}
			return
		}
		actCtx.WatcherChecked = true
	}

	if err := act.Execute(actCtx, rawAction.Content); err != nil {
		fmt.Printf("Error executing action %s: %v\n", rawAction.Type, err)
	}
}

func summarizeActionPayload(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return string(raw)
}

// executionRequest encapsulates all mode-specific inputs for the unified execution loop.
type executionRequest struct {
	Mode               string
	LogTag             string
	ChatID             string
	Message            string
	ContextMsgs        []string
	Task               *tasks.Task
	SendFunc           func(string)
	SendMasterFunc     func(string)
	SendToContact      func(string)
	SendButtonResponse func(displayText, buttonID string)
	BuildPrompt        func(currentMsg string) (string, error)
}

func (b *Bot) execute(ctx context.Context, req executionRequest) (*BotResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	client := b.GetClient()
	if client == nil {
		return nil, fmt.Errorf("LLM client is not configured")
	}

	sysPrompt, err := b.PromptManager.LoadSystemPrompt(b.promptLanguage())
	if err != nil {
		return nil, fmt.Errorf("failed to load system prompt: %w", err)
	}

	botResp := &BotResponse{}
	const maxRecursion = 5
	currentMsg := req.Message

	for recursionDepth := 0; recursionDepth <= maxRecursion; recursionDepth++ {
		if err := ctx.Err(); err != nil {
			return botResp, err
		}

		userPrompt, err := req.BuildPrompt(currentMsg)
		if err != nil {
			return nil, err
		}

		msgs := []llm.Message{
			{Role: "system", Content: sysPrompt},
			{Role: "user", Content: userPrompt},
		}

		respMsg, err := client.Chat(ctx, msgs, map[string]interface{}{"log_tag": req.LogTag})
		if err != nil {
			return nil, fmt.Errorf("LLM chat failed: %w", err)
		}

		content := cleanJSON(respMsg.Content)
		var rawResp RawBotResponse
		if err := json.Unmarshal([]byte(content), &rawResp); err != nil {
			fmt.Printf("Raw response: %s\n", respMsg.Content)
			return nil, fmt.Errorf("failed to parse bot response json: %w", err)
		}

		toolOutputs := []string{}
		sendFn := req.SendFunc
		if sendFn == nil {
			sendFn = b.SendFunc
		}
		sendMasterFn := req.SendMasterFunc
		if sendMasterFn == nil {
			sendMasterFn = b.SendMasterFunc
		}
		btnFn := req.SendButtonResponse
		if btnFn == nil {
			btnFn = b.SendButtonResponseFunc
		}

		for i, rawAction := range rawResp.Actions {
			fmt.Printf("[Bot/%s] Processing action %d: type=%s\n", req.Mode, i+1, rawAction.Type)

			act, ok := b.ActionRegistry.Get(rawAction.Type)
			if !ok {
				fmt.Printf("Warning: received unknown action '%s' in %s mode\n", rawAction.Type, req.Mode)
				continue
			}

			actCtx := actions.ActionContext{
				Mode:                   req.Mode,
				ChatID:                 req.ChatID,
				Context:                req.ContextMsgs,
				Task:                   req.Task,
				BehaviorManager:        b.BehaviorManager,
				SendFunc:               sendFn,
				SendToContact:          req.SendToContact,
				SendMasterFunc:         sendMasterFn,
				SendButtonResponseFunc: btnFn,
				SendMediaFunc:          b.SendMediaFunc,
				CheckMediaAccess:       b.CheckMediaAccess,
				ToolOutputs:            &toolOutputs,
			}

			b.executeActionWithPolicy(ctx, req.Mode, rawAction, act, actCtx)

			var contentStr string
			if rawAction.Content != nil {
				if err := json.Unmarshal(rawAction.Content, &contentStr); err != nil {
					contentStr = string(rawAction.Content)
				}
			}
			botResp.Actions = append(botResp.Actions, Action{Type: rawAction.Type, Content: contentStr})
		}

		if len(toolOutputs) == 0 {
			break
		}

		if recursionDepth == maxRecursion {
			fmt.Printf("Warning: Max recursion depth reached in %s mode\n", req.Mode)
			break
		}
		combinedOutputs := strings.Join(toolOutputs, "\n")
		currentMsg = fmt.Sprintf("%s\n\n[System: Tool Results]\n%s", currentMsg, combinedOutputs)
		fmt.Printf("[Bot/%s] Tool outputs received, recursing (depth %d)...\n", req.Mode, recursionDepth+1)
	}

	return botResp, nil
}

// ReadMemories returns the current contents of memories.txt.
func (b *Bot) ReadMemories() (string, error) {
	memoriesPath := filepath.Join(b.ConfigDir, "memories.txt")
	memoriesContent, err := os.ReadFile(memoriesPath)
	if err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("failed to read memories: %w", err)
	}
	return string(memoriesContent), nil
}

func (b *Bot) readMemories() (string, error) {
	return b.ReadMemories()
}

// PreviewPrompt renders the exact system and user prompts for a given mode without invoking the LLM.
func (b *Bot) PreviewPrompt(mode string, task *tasks.Task, chatID string, activeBehaviors []behaviors.Behavior, sampleMessage string, contextMsgs []string) (string, string, error) {
	sysPrompt, err := b.PromptManager.LoadSystemPrompt(b.promptLanguage())
	if err != nil {
		return "", "", fmt.Errorf("failed to load system prompt: %w", err)
	}

	switch mode {
	case "watcher":
		watcherData := prompt.WatcherData{
			ProposedMessage: sampleMessage,
			Context:         strings.Join(contextMsgs, "\n"),
		}
		userPrompt, err := b.PromptManager.LoadWatcherPrompt(watcherData)
		if err != nil {
			return "", "", fmt.Errorf("failed to load watcher prompt: %w", err)
		}
		return sysPrompt, userPrompt, nil

	case ModeTask:
		memories, err := b.ReadMemories()
		if err != nil {
			return "", "", err
		}
		var currentTaskJSON []byte
		if task != nil {
			currentTaskJSON, err = json.MarshalIndent(task, "", "  ")
			if err != nil {
				currentTaskJSON = []byte("{}")
			}
		} else {
			currentTaskJSON = []byte("{}")
		}
		modeData := prompt.ModeData{
			Memories:         memories,
			Tasks:            "[]",
			Contacts:         "[]",
			Context:          strings.Join(contextMsgs, "\n"),
			Message:          sampleMessage,
			CurrentTask:      string(currentTaskJSON),
			AvailableActions: b.getAvailableActionsJSON(ModeTask),
			ActiveBehaviors:  "[]",
		}
		userPrompt, err := b.PromptManager.LoadModePrompt(ModeTask, modeData)
		if err != nil {
			return "", "", fmt.Errorf("failed to load task mode prompt: %w", err)
		}
		return sysPrompt, userPrompt, nil

	case ModeBehavior:
		memories, err := b.ReadMemories()
		if err != nil {
			return "", "", err
		}
		var behaviorsContent strings.Builder
		for _, behavior := range activeBehaviors {
			if err := safety.ValidateBehaviorName(behavior.Name); err != nil {
				continue
			}
			path := filepath.Join(b.ConfigDir, "modes", "behavior", behavior.Name+".txt")
			content, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			behaviorsContent.WriteString(fmt.Sprintf("\n--- Behavior: %s (Comments: %s) ---\n", behavior.Name, behavior.Comments))
			behaviorsContent.WriteString(string(content))
			behaviorsContent.WriteString("\n-------------------------------------\n")
		}
		behaviorData := prompt.BehaviorData{
			ModeData: prompt.ModeData{
				Memories:         memories,
				Tasks:            "[]",
				Contacts:         "[]",
				Context:          strings.Join(contextMsgs, "\n"),
				Message:          sampleMessage,
				AvailableActions: b.getAvailableActionsJSON(ModeBehavior),
				ActiveBehaviors:  "[]",
			},
			EnabledBehaviors: behaviorsContent.String(),
		}
		userPrompt, err := b.PromptManager.LoadBehaviorPrompt(behaviorData)
		if err != nil {
			return "", "", fmt.Errorf("failed to load behavior prompt: %w", err)
		}
		return sysPrompt, userPrompt, nil

	case ModeCommand, "":
		memories, err := b.ReadMemories()
		if err != nil {
			return "", "", err
		}
		activeTasks, err := b.TaskManager.LoadActiveTasks()
		if err != nil {
			activeTasks = []tasks.Task{}
		}
		tasksJSON, err := json.Marshal(activeTasks)
		if err != nil {
			tasksJSON = []byte("[]")
		}
		activeBehaviorsJSON := "[]"
		if b.BehaviorManager != nil {
			if allBehaviors, err := b.BehaviorManager.GetAllActiveBehaviors(); err == nil {
				if data, err := json.Marshal(allBehaviors); err == nil {
					activeBehaviorsJSON = string(data)
				}
			}
		}
		modeData := prompt.ModeData{
			Memories:         memories,
			Tasks:            string(tasksJSON),
			Contacts:         b.getContactsJSON(),
			Context:          strings.Join(contextMsgs, "\n"),
			Message:          sampleMessage,
			AvailableActions: b.getAvailableActionsJSON(ModeCommand),
			Behaviors:        b.getAvailableBehaviors(),
			ActiveBehaviors:  activeBehaviorsJSON,
		}
		userPrompt, err := b.PromptManager.LoadModePrompt(ModeCommand, modeData)
		if err != nil {
			return "", "", fmt.Errorf("failed to load command mode prompt: %w", err)
		}
		return sysPrompt, userPrompt, nil

	default:
		return "", "", fmt.Errorf("unsupported preview mode %q", mode)
	}
}

// Process processes a message in the given mode (typically ModeCommand).
func (b *Bot) Process(ctx context.Context, mode string, msg string, contextMsgs []string) (*BotResponse, error) {
	return b.ProcessCommand(ctx, mode, msg, contextMsgs, b.SendFunc, b.SendMasterFunc)
}

// ProcessCommand processes a command-mode message with per-call send overrides.
func (b *Bot) ProcessCommand(ctx context.Context, mode string, msg string, contextMsgs []string, sendFunc func(string), sendMasterFunc func(string)) (*BotResponse, error) {
	memories, err := b.readMemories()
	if err != nil {
		return nil, err
	}

	activeTasks, err := b.TaskManager.LoadActiveTasks()
	if err != nil {
		fmt.Printf("Warning: failed to load tasks: %v\n", err)
		activeTasks = []tasks.Task{}
	}
	tasksJSON, err := json.Marshal(activeTasks)
	if err != nil {
		tasksJSON = []byte("[]")
	}

	var activeBehaviorsJSON string
	var behaviorsList string
	if mode == ModeCommand {
		behaviorsList = b.getAvailableBehaviors()
		if b.BehaviorManager != nil {
			activeBehaviors, err := b.BehaviorManager.GetAllActiveBehaviors()
			if err == nil {
				data, _ := json.Marshal(activeBehaviors)
				activeBehaviorsJSON = string(data)
			}
		}
	}

	modeData := prompt.ModeData{
		Memories:         memories,
		Tasks:            string(tasksJSON),
		Contacts:         b.getContactsJSON(),
		Context:          strings.Join(contextMsgs, "\n"),
		AvailableActions: b.getAvailableActionsJSON(mode),
		Behaviors:        behaviorsList,
		ActiveBehaviors:  activeBehaviorsJSON,
	}

	return b.execute(ctx, executionRequest{
		Mode:           mode,
		LogTag:         "mode-" + mode,
		Message:        msg,
		ContextMsgs:    contextMsgs,
		SendFunc:       sendFunc,
		SendMasterFunc: sendMasterFunc,
		BuildPrompt: func(currentMsg string) (string, error) {
			modeData.Message = currentMsg
			p, err := b.PromptManager.LoadModePrompt(mode, modeData)
			if err != nil {
				return "", fmt.Errorf("failed to load mode prompt: %w", err)
			}
			return p, nil
		},
	})
}

// ProcessTask processes a message in task mode for a specific task.
func (b *Bot) ProcessTask(ctx context.Context, task *tasks.Task, msg string, contextMsgs []string, sendToContact func(string), sendButtonResp func(displayText, buttonID string)) (*BotResponse, error) {
	memories, err := b.readMemories()
	if err != nil {
		return nil, err
	}

	currentTaskJSON, err := json.MarshalIndent(task, "", "  ")
	if err != nil {
		currentTaskJSON = []byte("{}")
	}

	modeData := prompt.ModeData{
		Memories:         memories,
		Tasks:            "[]",
		Contacts:         "[]",
		Context:          strings.Join(contextMsgs, "\n"),
		CurrentTask:      string(currentTaskJSON),
		AvailableActions: b.getAvailableActionsJSON(ModeTask),
		ActiveBehaviors:  "[]",
	}

	return b.execute(ctx, executionRequest{
		Mode:               ModeTask,
		LogTag:             "task",
		ChatID:             task.ChatID,
		Message:            msg,
		ContextMsgs:        contextMsgs,
		Task:               task,
		SendToContact:      sendToContact,
		SendButtonResponse: sendButtonResp,
		BuildPrompt: func(currentMsg string) (string, error) {
			modeData.Message = currentMsg
			p, err := b.PromptManager.LoadModePrompt(ModeTask, modeData)
			if err != nil {
				return "", fmt.Errorf("failed to load task mode prompt: %w", err)
			}
			return p, nil
		},
	})
}

// ProcessBehaviors processes a message with active behaviors enabled.
func (b *Bot) ProcessBehaviors(ctx context.Context, activeBehaviors []behaviors.Behavior, chatID string, msg string, contextMsgs []string, sendToContact func(string)) (*BotResponse, error) {
	memories, err := b.readMemories()
	if err != nil {
		return nil, err
	}

	var behaviorsContent strings.Builder
	for _, behavior := range activeBehaviors {
		if err := safety.ValidateBehaviorName(behavior.Name); err != nil {
			fmt.Printf("Warning: skipping invalid behavior name %q: %v\n", behavior.Name, err)
			continue
		}
		path := filepath.Join(b.ConfigDir, "modes", "behavior", behavior.Name+".txt")
		content, err := os.ReadFile(path)
		if err != nil {
			fmt.Printf("Warning: failed to read behavior file %s: %v\n", behavior.Name, err)
			continue
		}
		behaviorsContent.WriteString(fmt.Sprintf("\n--- Behavior: %s (Comments: %s) ---\n", behavior.Name, behavior.Comments))
		behaviorsContent.WriteString(string(content))
		behaviorsContent.WriteString("\n-------------------------------------\n")
	}

	behaviorData := prompt.BehaviorData{
		ModeData: prompt.ModeData{
			Memories:         memories,
			Tasks:            "[]",
			Contacts:         "[]",
			Context:          strings.Join(contextMsgs, "\n"),
			AvailableActions: b.getAvailableActionsJSON(ModeBehavior),
			ActiveBehaviors:  "[]",
		},
		EnabledBehaviors: behaviorsContent.String(),
	}

	return b.execute(ctx, executionRequest{
		Mode:          ModeBehavior,
		LogTag:        "behavior",
		ChatID:        chatID,
		Message:       msg,
		ContextMsgs:   contextMsgs,
		SendToContact: sendToContact,
		BuildPrompt: func(currentMsg string) (string, error) {
			behaviorData.Message = currentMsg
			p, err := b.PromptManager.LoadBehaviorPrompt(behaviorData)
			if err != nil {
				return "", fmt.Errorf("failed to load behavior prompt: %w", err)
			}
			return p, nil
		},
	})
}

func cleanJSON(content string) string {
	content = strings.TrimSpace(content)
	start := strings.Index(content, "{")
	end := strings.LastIndex(content, "}")

	if start != -1 && end != -1 && end > start {
		return content[start : end+1]
	}

	if strings.HasPrefix(content, "```json") {
		content = strings.TrimPrefix(content, "```json")
		content = strings.TrimSuffix(content, "```")
	} else if strings.HasPrefix(content, "```") {
		content = strings.TrimPrefix(content, "```")
		content = strings.TrimSuffix(content, "```")
	}
	return strings.TrimSpace(content)
}

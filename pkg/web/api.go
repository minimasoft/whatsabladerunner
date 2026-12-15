package web

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"rsc.io/qr"

	"whatsabladerunner/pkg/app"
	"whatsabladerunner/pkg/batata"
	"whatsabladerunner/pkg/behaviors"
	"whatsabladerunner/pkg/bot"
	"whatsabladerunner/pkg/bot/actions"
	"whatsabladerunner/pkg/buttons"
	"whatsabladerunner/pkg/history"
	"whatsabladerunner/pkg/llm"
	"whatsabladerunner/pkg/safety"
	"whatsabladerunner/pkg/tasks"
)

var (
	validLogIDRe = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`)

	safeInlineMIMEs = map[string]bool{
		"image/jpeg": true,
		"image/png":  true,
		"image/webp": true,
		"image/gif":  true,
		"audio/ogg":  true,
		"audio/mpeg": true,
		"audio/mp4":  true,
		"video/mp4":  true,
		"video/webm": true,
	}
)

const maxLogReadBytes = 2 * 1024 * 1024

func parseQueryInt(r *http.Request, key string, def, maxVal int) int {
	v := strings.TrimSpace(r.URL.Query().Get(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return def
	}
	if maxVal > 0 && n > maxVal {
		return maxVal
	}
	return n
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	a := s.app
	activeWorkers, workerCap := a.WorkerStats()
	llmProvider, llmModel := a.ActiveLLM()
	waHealth := a.WhatsAppStatus()
	llmHealth := a.LLMStatus()
	wa := a.GetWhatsApp()

	waStatus := map[string]any{
		"available":         wa != nil,
		"connected":         false,
		"logged_in":         false,
		"self_jid":          "",
		"push_name":         "",
		"browser_signature": a.BrowserSignature(),
		"auth_state":        waHealth.AuthState,
		"last_event":        waHealth.LastEvent,
		"last_error":        waHealth.LastError,
		"reason":            waHealth.Reason,
		"qr_available":      waHealth.QRAvailable,
		"qr_expires_at":     waHealth.QRExpiresAt,
	}
	if wa != nil {
		waStatus["connected"] = wa.IsConnected()
		waStatus["logged_in"] = wa.IsLoggedIn()
		if wa.Store != nil {
			waStatus["push_name"] = wa.Store.PushName
			if wa.Store.ID != nil {
				waStatus["self_jid"] = wa.Store.ID.ToNonAD().String()
			}
		}
	}

	batataState := a.Batata.GetState()
	_, cfgStatErr := os.Stat(a.Batata.ConfigPath)
	batataStatus := map[string]any{
		"state":         int(batataState),
		"state_name":    batataState.String(),
		"config_path":   a.Batata.ConfigPath,
		"config_exists": cfgStatErr == nil,
	}

	llmStatus := map[string]any{
		"provider":           llmProvider,
		"model":              llmModel,
		"client_initialized": a.Bot != nil && a.Bot.GetClient() != nil,
		"logging_enabled":    llm.IsLoggingEnabled(),
		"status":             llmHealth.Status,
		"auth_dead":          llmHealth.AuthDead,
		"last_error":         llmHealth.LastError,
		"last_error_at":      llmHealth.LastErrorAt,
		"last_ok_at":         llmHealth.LastOKAt,
		"last_checked_at":    llmHealth.LastCheckedAt,
	}

	activeConvs := a.ConvManager.ActiveConversations()

	tasksByStatus := map[string]int{}
	tasksTotal := 0
	if a.Bot != nil && a.Bot.TaskManager != nil {
		if allTasks, _, err := a.Bot.TaskManager.LoadAllTasks(false); err == nil {
			tasksTotal = len(allTasks)
			for _, t := range allTasks {
				tasksByStatus[t.Status]++
			}
		}
	}

	activeBehaviorsCount := 0
	if a.Bot != nil && a.Bot.BehaviorManager != nil {
		if list, err := a.Bot.BehaviorManager.GetAllActiveBehaviors(); err == nil {
			activeBehaviorsCount = len(list)
		}
	}

	var histStats history.HistoryStats
	if a.History != nil {
		if st, err := a.History.GetStats(); err == nil {
			histStats = st
		}
	}

	var guardSnap safety.GuardSnapshot
	if a.Guard != nil {
		guardSnap = a.Guard.Snapshot()
	}

	withheldCount := 0
	if a.Withheld != nil {
		withheldCount = len(a.Withheld.List())
	}

	buttonCount := 0
	if a.Buttons != nil {
		buttonCount = len(a.Buttons.Snapshot())
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"runtime": map[string]any{
			"started_at":     a.StartedAt,
			"uptime_seconds": int64(time.Since(a.StartedAt).Seconds()),
			"go_version":     runtime.Version(),
			"num_goroutine":  runtime.NumGoroutine(),
			"workers": map[string]any{
				"active":   activeWorkers,
				"capacity": workerCap,
			},
		},
		"whatsapp": waStatus,
		"batata":   batataStatus,
		"llm":      llmStatus,
		"workflows": map[string]any{
			"count":         len(activeConvs),
			"conversations": activeConvs,
		},
		"counts": map[string]any{
			"tasks_total":      tasksTotal,
			"tasks_by_status":  tasksByStatus,
			"active_behaviors": activeBehaviorsCount,
			"withheld_actions": withheldCount,
			"button_contexts":  buttonCount,
		},
		"history": histStats,
		"guard":   guardSnap,
	})
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	cfg := s.app.Batata.GetConfig()

	cerebrasKeySource := "none"
	cerebrasConfigured := false
	if strings.TrimSpace(cfg.CerebrasKey) != "" {
		cerebrasKeySource = "batata.json"
		cerebrasConfigured = true
	} else {
		keyPath := filepath.Join(s.app.ConfigDir, "keys", "cerebras.txt")
		if data, err := os.ReadFile(keyPath); err == nil && strings.TrimSpace(string(data)) != "" {
			cerebrasKeySource = "config/keys/cerebras.txt"
			cerebrasConfigured = true
		}
	}

	openAIBaseURL, openAIKey, openAIModel := cfg.EffectiveOpenAI()

	sanitizedCfg := map[string]any{
		"language":                     int(cfg.Language),
		"language_name":                cfg.Language.PromptName(),
		"brain_provider":               cfg.NormalizedBrainProvider(),
		"openai_base_url":              openAIBaseURL,
		"openai_model":                 openAIModel,
		"openai_api_key_configured":    openAIKey != "",
		"openai_temperature":           cfg.OpenAITemperature,
		"openai_max_tokens":            cfg.OpenAIMaxTokens,
		"openai_reasoning_effort":      cfg.OpenAIReasoningEffort,
		"cerebras_model":               cfg.CerebrasModel,
		"cerebras_key_configured":      cerebrasConfigured,
		"cerebras_key_source":          cerebrasKeySource,
		"timeout_seconds":              cfg.TimeoutSeconds,
		"transcription_server":         cfg.TranscriptionServer,
		"transcription_model":          cfg.TranscriptionModel,
		"transcription_key_configured": strings.TrimSpace(cfg.TranscriptionServerKey) != "",
	}

	modes := []string{bot.ModeCommand, bot.ModeTask, bot.ModeBehavior}
	policyMatrix := make([]map[string]any, 0)
	if s.app.Bot != nil && s.app.Bot.ActionRegistry != nil {
		for _, act := range s.app.Bot.ActionRegistry.List() {
			schema := act.GetSchema()
			modePolicy := make(map[string]any, len(modes))
			for _, m := range modes {
				modePolicy[m] = map[string]any{
					"allowed":          bot.IsActionAllowed(m, schema.Name, act),
					"requires_watcher": bot.RequiresWatcher(m, schema.Name, act),
				}
			}
			entry := map[string]any{
				"name":        schema.Name,
				"description": schema.Description,
				"parameters":  schema.Parameters,
				"is_custom":   false,
				"modes":       modePolicy,
			}
			if customAct, ok := act.(*actions.CustomAction); ok {
				entry["is_custom"] = true
				entry["custom"] = map[string]any{
					"method":                 customAct.Config.Method,
					"url":                    customAct.Config.URL,
					"response_to_llm":        customAct.Config.ResponseToLLM,
					"allowed_modes":          customAct.AllowedModes(),
					"allowed_hosts":          customAct.Config.AllowedHosts,
					"allow_private_networks": customAct.Config.AllowPrivateNetworks,
				}
			}
			policyMatrix = append(policyMatrix, entry)
		}
	}

	supportedLangs := make([]map[string]any, 0, len(batata.SupportedLanguages))
	for i, label := range batata.SupportedLanguages {
		lang := batata.Language(i + 1)
		supportedLangs = append(supportedLangs, map[string]any{
			"id":          i + 1,
			"label":       label,
			"prompt_name": lang.PromptName(),
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"batata": sanitizedCfg,
		"environment": map[string]any{
			"blady_log_llm":        llm.IsLoggingEnabled(),
			"web_addr":             s.Addr(),
			"web_token_configured": s.cfg.Token != "",
		},
		"supported_languages": supportedLangs,
		"openai_presets": []map[string]any{
			{
				"id":               "gufo",
				"label":            "Gufo (gufo-org)",
				"base_url":         "http://127.0.0.1:8080/v1",
				"model":            "Qwen4-35B-A3B",
				"reasoning_effort": "medium",
			},
			{
				"id":               "llama",
				"label":            "llama.cpp (llama-server)",
				"base_url":         "http://127.0.0.1:8080/v1",
				"reasoning_effort": "",
			},
			{
				"id":               "ollama",
				"label":            "Ollama (v1 API)",
				"base_url":         "http://127.0.0.1:11434/v1",
				"reasoning_effort": "",
			},
		},
		"cerebras_preset_models": []string{
			"qwen-3-235b-a22b-instruct-2507",
			"zai-glm-4.6",
			"gpt-oss-120b",
			"llama-3.3-70b",
		},
		"actions": policyMatrix,
	})
}

func (s *Server) handleContacts(w http.ResponseWriter, r *http.Request) {
	all := s.app.GetContactsCtx(r.Context())
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	typ := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("type")))

	filtered := make([]app.ContactEntry, 0, len(all))
	for _, c := range all {
		if typ != "" && c.Type != typ {
			continue
		}
		if q != "" {
			if !strings.Contains(strings.ToLower(c.Number), q) &&
				!strings.Contains(strings.ToLower(c.Name), q) &&
				!strings.Contains(strings.ToLower(c.FullName), q) &&
				!strings.Contains(strings.ToLower(c.PushName), q) &&
				!strings.Contains(strings.ToLower(c.BusinessName), q) &&
				!strings.Contains(strings.ToLower(c.Topic), q) {
				continue
			}
		}
		filtered = append(filtered, c)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"total":    len(all),
		"filtered": len(filtered),
		"contacts": filtered,
	})
}

func (s *Server) contactDisplayMap(r *http.Request) map[string]string {
	m := make(map[string]string)
	for _, c := range s.app.GetContactsCtx(r.Context()) {
		name := c.Name
		if name == "" {
			name = c.FullName
		}
		if name == "" {
			name = c.PushName
		}
		if name == "" {
			name = c.BusinessName
		}
		if name != "" {
			m[c.Number] = name
		}
	}
	return m
}

func (s *Server) handleChats(w http.ResponseWriter, r *http.Request) {
	if s.app.History == nil {
		writeJSON(w, http.StatusOK, map[string]any{"chats": []any{}})
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	limit := parseQueryInt(r, "limit", 100, 500)

	chats, err := s.app.History.ListChats(q, limit)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	names := s.contactDisplayMap(r)

	activeTasksByChat := map[string]int{}
	if s.app.Bot != nil && s.app.Bot.TaskManager != nil {
		if activeTasks, err := s.app.Bot.TaskManager.LoadActiveTasks(); err == nil {
			for _, t := range activeTasks {
				if t.ChatID != "" {
					activeTasksByChat[t.ChatID] = t.ID
				}
				if t.Contact != "" {
					activeTasksByChat[t.Contact] = t.ID
				}
			}
		}
	}

	behaviorsByChat := map[string][]string{}
	if s.app.Bot != nil && s.app.Bot.BehaviorManager != nil {
		if activeBehaviors, err := s.app.Bot.BehaviorManager.GetAllActiveBehaviors(); err == nil {
			for _, b := range activeBehaviors {
				behaviorsByChat[b.Contact] = append(behaviorsByChat[b.Contact], b.Name)
			}
		}
	}

	out := make([]map[string]any, 0, len(chats))
	for _, c := range chats {
		taskID, hasTask := activeTasksByChat[c.ChatJID]
		behavs := behaviorsByChat[c.ChatJID]
		if behavs == nil {
			behavs = []string{}
		}
		hasButtons := s.app.Buttons != nil && s.app.Buttons.SummaryForChat(c.ChatJID) != nil
		out = append(out, map[string]any{
			"chat_jid":             c.ChatJID,
			"display_name":         names[c.ChatJID],
			"message_count":        c.MessageCount,
			"media_count":          c.MediaCount,
			"last_message_at":      c.LastMessageAt,
			"last_sender_jid":      c.LastSenderJID,
			"last_is_from_me":      c.LastIsFromMe,
			"last_content":         c.LastContent,
			"has_active_task":      hasTask,
			"active_task_id":       taskID,
			"active_behaviors":     behavs,
			"has_button_context":   hasButtons,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{"chats": out})
}

func (s *Server) handleChatMessages(w http.ResponseWriter, r *http.Request) {
	chatJID := r.PathValue("jid")
	if chatJID == "" {
		writeJSONError(w, http.StatusBadRequest, "missing chat jid")
		return
	}
	if s.app.History == nil {
		writeJSON(w, http.StatusOK, map[string]any{"chat_jid": chatJID, "messages": []any{}, "llm_context": []string{}})
		return
	}

	limit := parseQueryInt(r, "limit", 50, 500)
	var beforeID int64
	if b := strings.TrimSpace(r.URL.Query().Get("before_id")); b != "" {
		if id, err := strconv.ParseInt(b, 10, 64); err == nil && id > 0 {
			beforeID = id
		}
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))

	msgs, err := s.app.History.GetChatMessages(chatJID, limit, beforeID, q)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	llmContext, err := s.app.History.GetRecentMessages(chatJID, 9)
	if err != nil {
		llmContext = []string{}
	}

	var activeTask *tasks.Task
	var activeBehaviors []behaviors.Behavior
	if s.app.Bot != nil {
		if s.app.Bot.TaskManager != nil {
			activeTask, _ = s.app.Bot.TaskManager.GetTaskByContact(chatJID)
		}
		if s.app.Bot.BehaviorManager != nil {
			activeBehaviors, _ = s.app.Bot.BehaviorManager.GetActiveBehaviors(chatJID)
		}
	}
	if activeBehaviors == nil {
		activeBehaviors = []behaviors.Behavior{}
	}

	var btnSummary *buttons.ButtonContextSummary
	if s.app.Buttons != nil {
		btnSummary = s.app.Buttons.SummaryForChat(chatJID)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"chat_jid":         chatJID,
		"messages":         msgs,
		"llm_context":      llmContext,
		"buttons":          btnSummary,
		"active_task":      activeTask,
		"active_behaviors": activeBehaviors,
	})
}

func (s *Server) handleTasks(w http.ResponseWriter, r *http.Request) {
	if s.app.Bot == nil || s.app.Bot.TaskManager == nil {
		writeJSON(w, http.StatusOK, map[string]any{"tasks": []any{}, "deleted_tasks": []any{}})
		return
	}
	includeDeleted := r.URL.Query().Get("include_deleted") == "1" || strings.EqualFold(r.URL.Query().Get("include_deleted"), "true")
	allTasks, deletedTasks, err := s.app.Bot.TaskManager.LoadAllTasks(includeDeleted)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if deletedTasks == nil {
		deletedTasks = []tasks.Task{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"tasks":         allTasks,
		"deleted_tasks": deletedTasks,
	})
}

func (s *Server) handleBehaviors(w http.ResponseWriter, r *http.Request) {
	active := []behaviors.Behavior{}
	if s.app.Bot != nil && s.app.Bot.BehaviorManager != nil {
		if list, err := s.app.Bot.BehaviorManager.GetAllActiveBehaviors(); err == nil {
			active = list
		}
	}

	behaviorDir := filepath.Join(s.app.ConfigDir, "modes", "behavior")
	templates := make([]map[string]any, 0)
	if s.app.Bot != nil {
		for _, name := range s.app.Bot.GetAvailableBehaviorsList() {
			content, _ := os.ReadFile(filepath.Join(behaviorDir, name+".txt"))
			templates = append(templates, map[string]any{
				"name":    name,
				"content": string(content),
			})
		}
	}

	baseContent, _ := os.ReadFile(filepath.Join(behaviorDir, "__base.txt"))

	writeJSON(w, http.StatusOK, map[string]any{
		"active":        active,
		"templates":     templates,
		"base_template": string(baseContent),
	})
}

func (s *Server) handleSafety(w http.ResponseWriter, r *http.Request) {
	withheld := []safety.WithheldSummary{}
	if s.app.Withheld != nil {
		withheld = s.app.Withheld.List()
	}

	var guardSnap safety.GuardSnapshot
	if s.app.Guard != nil {
		guardSnap = s.app.Guard.Snapshot()
	}

	watcherDir := filepath.Join(s.app.ConfigDir, "watcher")
	contextBytes, _ := os.ReadFile(filepath.Join(watcherDir, "context.txt"))
	protocolBytes, _ := os.ReadFile(filepath.Join(watcherDir, "protocol.txt"))

	rules := make([]map[string]any, 0)
	rulesDir := filepath.Join(watcherDir, "rules")
	if entries, err := os.ReadDir(rulesDir); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".txt") {
				content, _ := os.ReadFile(filepath.Join(rulesDir, entry.Name()))
				rules = append(rules, map[string]any{
					"name":    entry.Name(),
					"content": string(content),
				})
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"withheld": withheld,
		"guard":    guardSnap,
		"watcher": map[string]any{
			"context":  string(contextBytes),
			"protocol": string(protocolBytes),
			"rules":    rules,
		},
	})
}

func (s *Server) handleButtons(w http.ResponseWriter, r *http.Request) {
	if s.app.Buttons == nil {
		writeJSON(w, http.StatusOK, map[string]any{"buttons": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"buttons": s.app.Buttons.Snapshot(),
	})
}

func (s *Server) handleMemories(w http.ResponseWriter, r *http.Request) {
	memPath := filepath.Join(s.app.ConfigDir, "memories.txt")
	info, err := os.Stat(memPath)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusOK, map[string]any{
				"exists":  false,
				"content": "",
				"bytes":   0,
				"lines":   0,
			})
			return
		}
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	data, err := os.ReadFile(memPath)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	content := string(data)
	lines := 0
	if content != "" {
		lines = strings.Count(content, "\n") + 1
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"exists":      true,
		"content":     content,
		"bytes":       len(data),
		"lines":       lines,
		"modified_at": info.ModTime(),
	})
}

func (s *Server) handlePrompts(w http.ResponseWriter, r *http.Request) {
	allowedRoots := []string{"system", "modes", "watcher", "actions"}
	files := make([]map[string]any, 0)

	for _, group := range allowedRoots {
		rootDir := filepath.Join(s.app.ConfigDir, group)
		_ = filepath.WalkDir(rootDir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(s.app.ConfigDir, path)
			if err != nil {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			content, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			files = append(files, map[string]any{
				"path":        filepath.ToSlash(rel),
				"group":       group,
				"size":        info.Size(),
				"modified_at": info.ModTime(),
				"content":     string(content),
			})
			return nil
		})
	}

	sort.Slice(files, func(i, j int) bool {
		return files[i]["path"].(string) < files[j]["path"].(string)
	})

	writeJSON(w, http.StatusOK, map[string]any{"files": files})
}

func (s *Server) handlePromptPreview(w http.ResponseWriter, r *http.Request) {
	if s.app.Bot == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "bot not initialized")
		return
	}

	mode := strings.TrimSpace(r.URL.Query().Get("mode"))
	if mode == "" {
		mode = bot.ModeCommand
	}
	chatJID := strings.TrimSpace(r.URL.Query().Get("chat_jid"))
	sampleMsg := r.URL.Query().Get("message")

	var contextMsgs []string
	if chatJID != "" && s.app.History != nil {
		limit := 9
		if mode == bot.ModeBehavior {
			limit = 10
		}
		if msgs, err := s.app.History.GetRecentMessages(chatJID, limit); err == nil {
			contextMsgs = msgs
		}
	}

	var taskObj *tasks.Task
	if mode == bot.ModeTask {
		if tidStr := strings.TrimSpace(r.URL.Query().Get("task_id")); tidStr != "" {
			if tid, err := strconv.Atoi(tidStr); err == nil && s.app.Bot.TaskManager != nil {
				if loaded, err := s.app.Bot.TaskManager.LoadTask(tid); err == nil {
					taskObj = loaded
					if chatJID == "" && loaded.ChatID != "" && s.app.History != nil {
						if msgs, err := s.app.History.GetRecentMessages(loaded.ChatID, 9); err == nil {
							contextMsgs = msgs
						}
					}
				}
			}
		}
		if taskObj == nil {
			taskObj = &tasks.Task{
				ID:             0,
				Objective:      "(Sample preview task)",
				OriginalOrders: "(Select a task_id to preview a real task)",
				Contact:        chatJID,
				ChatID:         chatJID,
				Status:         tasks.StatusRunning,
			}
		}
	}

	var activeBehaviors []behaviors.Behavior
	if mode == bot.ModeBehavior && s.app.Bot.BehaviorManager != nil {
		if chatJID != "" {
			activeBehaviors, _ = s.app.Bot.BehaviorManager.GetActiveBehaviors(chatJID)
		} else {
			activeBehaviors, _ = s.app.Bot.BehaviorManager.GetAllActiveBehaviors()
		}
	}

	sysPrompt, userPrompt, err := s.app.Bot.PreviewPrompt(mode, taskObj, chatJID, activeBehaviors, sampleMsg, contextMsgs)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	totalChars := len(sysPrompt) + len(userPrompt)
	writeJSON(w, http.StatusOK, map[string]any{
		"mode":                   mode,
		"system_prompt":          sysPrompt,
		"user_prompt":            userPrompt,
		"system_chars":           len(sysPrompt),
		"user_chars":             len(userPrompt),
		"estimated_tokens":       (totalChars + 3) / 4,
		"context_messages_count": len(contextMsgs),
	})
}

func (s *Server) mediaFilePath(info *history.MediaInfo) (string, string, error) {
	ext := info.Filename
	if ext == "" {
		ext = "bin"
		switch info.MediaType {
		case "image":
			ext = "jpg"
		case "video":
			ext = "mp4"
		case "audio":
			ext = "ogg"
		}
	}
	baseDir, err := filepath.Abs(s.cfg.MediaDir)
	if err != nil {
		return "", "", err
	}
	candidate := filepath.Clean(filepath.Join(baseDir, info.MediaType, fmt.Sprintf("%d.%s", info.ID, ext)))
	rel, err := filepath.Rel(baseDir, candidate)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return "", "", fmt.Errorf("invalid media path")
	}
	transcriptPath := filepath.Clean(filepath.Join(baseDir, info.MediaType, fmt.Sprintf("%d.transcript.txt", info.ID)))
	return candidate, transcriptPath, nil
}

func (s *Server) handleMediaList(w http.ResponseWriter, r *http.Request) {
	if s.app.History == nil {
		writeJSON(w, http.StatusOK, map[string]any{"media": []any{}})
		return
	}
	chatJID := strings.TrimSpace(r.URL.Query().Get("chat_jid"))
	mediaType := strings.TrimSpace(r.URL.Query().Get("type"))
	limit := parseQueryInt(r, "limit", 100, 500)

	items, err := s.app.History.ListMedia(chatJID, mediaType, limit)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	out := make([]map[string]any, 0, len(items))
	for _, info := range items {
		filePath, transcriptPath, pathErr := s.mediaFilePath(&info)
		fileExists := false
		var fileSize int64
		transcriptExists := false
		transcriptPreview := ""

		if pathErr == nil {
			if st, err := os.Stat(filePath); err == nil && !st.IsDir() {
				fileExists = true
				fileSize = st.Size()
			}
			if data, err := os.ReadFile(transcriptPath); err == nil {
				transcriptExists = true
				text := strings.TrimSpace(string(data))
				if len(text) > 240 {
					transcriptPreview = text[:240] + "..."
				} else {
					transcriptPreview = text
				}
			}
		}

		out = append(out, map[string]any{
			"id":                 info.ID,
			"message_id":         info.MessageID,
			"chat_jid":           info.ChatJID,
			"sender_jid":         info.SenderJID,
			"media_type":         info.MediaType,
			"mimetype":           info.MimeType,
			"filename":           info.Filename,
			"timestamp":          info.Timestamp,
			"file_exists":        fileExists,
			"file_size":          fileSize,
			"file_url":           fmt.Sprintf("/api/media/%d/file", info.ID),
			"transcript_exists":  transcriptExists,
			"transcript_preview": transcriptPreview,
			"transcript_url":     fmt.Sprintf("/api/media/%d/transcript", info.ID),
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{"media": out})
}

func (s *Server) handleMediaFile(w http.ResponseWriter, r *http.Request) {
	if s.app.History == nil {
		writeJSONError(w, http.StatusNotFound, "media not found")
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid media id")
		return
	}
	info, err := s.app.History.GetMedia(id)
	if err != nil || info == nil {
		writeJSONError(w, http.StatusNotFound, "media not found")
		return
	}

	filePath, _, err := s.mediaFilePath(info)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid media path")
		return
	}
	if _, err := os.Stat(filePath); err != nil {
		writeJSONError(w, http.StatusNotFound, "media file missing on disk")
		return
	}

	mimeType := strings.TrimSpace(info.MimeType)
	if idx := strings.Index(mimeType, ";"); idx != -1 {
		mimeType = strings.TrimSpace(mimeType[:idx])
	}
	if mimeType == "" {
		mimeType = mime.TypeByExtension(filepath.Ext(filePath))
	}
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}

	w.Header().Set("Content-Type", mimeType)
	if safeInlineMIMEs[strings.ToLower(mimeType)] {
		w.Header().Set("Content-Disposition", fmt.Sprintf("inline; filename=%q", filepath.Base(filePath)))
	} else {
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filepath.Base(filePath)))
	}
	http.ServeFile(w, r, filePath)
}

func (s *Server) handleMediaTranscript(w http.ResponseWriter, r *http.Request) {
	if s.app.History == nil {
		writeJSONError(w, http.StatusNotFound, "transcript not found")
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid media id")
		return
	}
	info, err := s.app.History.GetMedia(id)
	if err != nil || info == nil {
		writeJSONError(w, http.StatusNotFound, "media not found")
		return
	}
	_, transcriptPath, err := s.mediaFilePath(info)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid media path")
		return
	}
	data, err := os.ReadFile(transcriptPath)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "transcript not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"media_id":   id,
		"transcript": string(data),
	})
}

type llmLogEntry struct {
	ID           string `json:"id"`
	Timestamp    string `json:"timestamp"`
	Engine       string `json:"engine"`
	Tag          string `json:"tag"`
	HasPrompt    bool   `json:"has_prompt"`
	HasResponse  bool   `json:"has_response"`
	PromptSize   int64  `json:"prompt_size"`
	ResponseSize int64  `json:"response_size"`
}

func parseLLMLogID(id string) (ts, engine, tag string) {
	// Format: 2006-01-02T15:04:05.000-<engine>[-<tag>]
	if len(id) > 24 && id[23] == '-' {
		ts = id[:23]
		rest := id[24:]
		if idx := strings.Index(rest, "-"); idx != -1 {
			engine = rest[:idx]
			tag = rest[idx+1:]
		} else {
			engine = rest
		}
		return
	}
	return "", "", id
}

func (s *Server) handleLLMLogsList(w http.ResponseWriter, r *http.Request) {
	limit := parseQueryInt(r, "limit", 50, 500)
	filterTag := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("tag")))
	filterEngine := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("engine")))

	entries, err := os.ReadDir(s.cfg.LogsDir)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusOK, map[string]any{"logs": []any{}, "total": 0})
			return
		}
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	byID := make(map[string]*llmLogEntry)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		var id string
		var isPrompt bool
		if strings.HasSuffix(name, "-prompt.txt") {
			id = strings.TrimSuffix(name, "-prompt.txt")
			isPrompt = true
		} else if strings.HasSuffix(name, "-response.txt") {
			id = strings.TrimSuffix(name, "-response.txt")
			isPrompt = false
		} else {
			continue
		}

		item, ok := byID[id]
		if !ok {
			ts, engine, tag := parseLLMLogID(id)
			item = &llmLogEntry{
				ID:        id,
				Timestamp: ts,
				Engine:    engine,
				Tag:       tag,
			}
			byID[id] = item
		}
		var size int64
		if info, err := entry.Info(); err == nil {
			size = info.Size()
		}
		if isPrompt {
			item.HasPrompt = true
			item.PromptSize = size
		} else {
			item.HasResponse = true
			item.ResponseSize = size
		}
	}

	list := make([]llmLogEntry, 0, len(byID))
	for _, item := range byID {
		if filterTag != "" && !strings.Contains(strings.ToLower(item.Tag), filterTag) {
			continue
		}
		if filterEngine != "" && strings.ToLower(item.Engine) != filterEngine {
			continue
		}
		list = append(list, *item)
	}

	sort.Slice(list, func(i, j int) bool {
		return list[i].ID > list[j].ID
	})

	total := len(list)
	if len(list) > limit {
		list = list[:limit]
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"total": total,
		"logs":  list,
	})
}

func readBoundedFile(path string, maxBytes int64) (string, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, err
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return "", false, err
	}
	return llm.ScrubSecrets(string(data)), true, nil
}

func (s *Server) handleLLMLogDetail(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" || strings.Contains(id, "..") || strings.Contains(id, "/") || strings.Contains(id, "\\") || !validLogIDRe.MatchString(id) {
		writeJSONError(w, http.StatusBadRequest, "invalid log id")
		return
	}

	promptPath := filepath.Join(s.cfg.LogsDir, id+"-prompt.txt")
	respPath := filepath.Join(s.cfg.LogsDir, id+"-response.txt")

	promptContent, hasPrompt, err := readBoundedFile(promptPath, maxLogReadBytes)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respContent, hasResp, err := readBoundedFile(respPath, maxLogReadBytes)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !hasPrompt && !hasResp {
		writeJSONError(w, http.StatusNotFound, "log entry not found")
		return
	}

	ts, engine, tag := parseLLMLogID(id)
	writeJSON(w, http.StatusOK, map[string]any{
		"id":           id,
		"timestamp":    ts,
		"engine":       engine,
		"tag":          tag,
		"has_prompt":   hasPrompt,
		"has_response": hasResp,
		"prompt":       promptContent,
		"response":     respContent,
	})
}

func (s *Server) handleActivity(w http.ResponseWriter, r *http.Request) {
	limit := parseQueryInt(r, "limit", 100, 200)
	writeJSON(w, http.StatusOK, map[string]any{
		"events": s.app.Activity.Recent(limit),
	})
}

func (s *Server) handleWhatsAppQR(w http.ResponseWriter, r *http.Request) {
	code, _, ok := s.app.CurrentQR()
	if !ok {
		writeJSONError(w, http.StatusNotFound, "no active WhatsApp QR code")
		return
	}
	qrCode, err := qr.Encode(code, qr.L)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to encode QR: %v", err))
		return
	}
	pngBytes := qrCode.PNG()
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(pngBytes)
}

func (s *Server) handleEventsSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	// Disable server WriteTimeout for this long-lived SSE connection.
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	_, _ = fmt.Fprintf(w, "event: connected\ndata: {\"status\":\"ok\"}\n\n")
	flusher.Flush()

	ch, unsub := s.app.Activity.Subscribe()
	defer unsub()

	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case evt, open := <-ch:
			if !open {
				return
			}
			data, err := json.Marshal(evt)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "event: activity\ndata: %s\n\n", data)
			flusher.Flush()
		case <-ticker.C:
			_, _ = fmt.Fprintf(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

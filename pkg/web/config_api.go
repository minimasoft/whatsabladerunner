package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"go.mau.fi/whatsmeow/types"

	"whatsabladerunner/pkg/batata"
	"whatsabladerunner/pkg/cerebras"
	"whatsabladerunner/pkg/llm"
	"whatsabladerunner/pkg/openai"
	"whatsabladerunner/pkg/safety"
	"whatsabladerunner/pkg/tasks"
)

func (s *Server) handleUpdateConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BrainProvider           *string  `json:"brain_provider"`
		Language                *int     `json:"language"`
		OpenAIBaseURL           *string  `json:"openai_base_url"`
		OpenAIModel             *string  `json:"openai_model"`
		OpenAIAPIKey            *string  `json:"openai_api_key"`
		ClearOpenAIAPIKey       bool     `json:"clear_openai_api_key"`
		OpenAITemperature       *float64 `json:"openai_temperature"`
		ClearOpenAITemperature  bool     `json:"clear_openai_temperature"`
		OpenAIMaxTokens         *int     `json:"openai_max_tokens"`
		OpenAIReasoningEffort   *string  `json:"openai_reasoning_effort"`
		CerebrasModel           *string  `json:"cerebras_model"`
		CerebrasKey             *string  `json:"cerebras_key"`
		ClearCerebrasKey        bool     `json:"clear_cerebras_key"`
		TimeoutSeconds          *int     `json:"timeout_seconds"`
		TranscriptionServer     *string  `json:"transcription_server"`
		TranscriptionModel      *string  `json:"transcription_model"`
		TranscriptionServerKey  *string  `json:"transcription_server_key"`
		ClearTranscriptionKey   bool     `json:"clear_transcription_key"`
		BladyLogLLM             *bool    `json:"blady_log_llm"`
	}

	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	_, err := s.app.Batata.UpdateConfig(func(cfg *batata.Config) error {
		if req.BrainProvider != nil {
			p := strings.ToLower(strings.TrimSpace(*req.BrainProvider))
			if p == "ollama" {
				p = "openai"
			}
			if p != "openai" && p != "cerebras" && p != "none" {
				return fmt.Errorf("invalid brain_provider %q (must be openai, cerebras, or none)", p)
			}
			cfg.BrainProvider = p
		}
		if req.Language != nil {
			if *req.Language < 1 || *req.Language > len(batata.SupportedLanguages) {
				return fmt.Errorf("invalid language %d (must be 1..%d)", *req.Language, len(batata.SupportedLanguages))
			}
			cfg.Language = batata.Language(*req.Language)
		}
		if req.OpenAIBaseURL != nil {
			v := strings.TrimSpace(*req.OpenAIBaseURL)
			if v != "" {
				v = openai.NormalizeBaseURL(v)
			}
			cfg.OpenAIBaseURL = v
		}
		if req.OpenAIModel != nil {
			cfg.OpenAIModel = strings.TrimSpace(*req.OpenAIModel)
		}
		if req.ClearOpenAIAPIKey {
			cfg.OpenAIAPIKey = ""
		} else if req.OpenAIAPIKey != nil && strings.TrimSpace(*req.OpenAIAPIKey) != "" {
			cfg.OpenAIAPIKey = strings.TrimSpace(*req.OpenAIAPIKey)
		}
		if req.ClearOpenAITemperature {
			cfg.OpenAITemperature = nil
		} else if req.OpenAITemperature != nil {
			if *req.OpenAITemperature < 0 || *req.OpenAITemperature > 2 {
				return fmt.Errorf("openai_temperature must be between 0 and 2")
			}
			t := *req.OpenAITemperature
			cfg.OpenAITemperature = &t
		}
		if req.OpenAIMaxTokens != nil {
			if *req.OpenAIMaxTokens < 0 {
				return fmt.Errorf("openai_max_tokens must be >= 0")
			}
			cfg.OpenAIMaxTokens = *req.OpenAIMaxTokens
		}
		if req.OpenAIReasoningEffort != nil {
			effort := strings.ToLower(strings.TrimSpace(*req.OpenAIReasoningEffort))
			switch effort {
			case "", "none", "minimal", "low", "medium", "high", "xhigh":
				cfg.OpenAIReasoningEffort = effort
			default:
				return fmt.Errorf("invalid openai_reasoning_effort %q", effort)
			}
		}
		if req.CerebrasModel != nil {
			cfg.CerebrasModel = strings.TrimSpace(*req.CerebrasModel)
		}
		if req.ClearCerebrasKey {
			cfg.CerebrasKey = ""
		} else if req.CerebrasKey != nil && strings.TrimSpace(*req.CerebrasKey) != "" {
			cfg.CerebrasKey = strings.TrimSpace(*req.CerebrasKey)
		}
		if req.TimeoutSeconds != nil {
			if *req.TimeoutSeconds < 5 || *req.TimeoutSeconds > 3600 {
				return fmt.Errorf("timeout_seconds must be between 5 and 3600")
			}
			cfg.TimeoutSeconds = *req.TimeoutSeconds
		}
		if req.TranscriptionServer != nil {
			cfg.TranscriptionServer = strings.TrimSpace(*req.TranscriptionServer)
		}
		if req.TranscriptionModel != nil {
			cfg.TranscriptionModel = strings.TrimSpace(*req.TranscriptionModel)
		}
		if req.ClearTranscriptionKey {
			cfg.TranscriptionServerKey = ""
		} else if req.TranscriptionServerKey != nil && strings.TrimSpace(*req.TranscriptionServerKey) != "" {
			cfg.TranscriptionServerKey = strings.TrimSpace(*req.TranscriptionServerKey)
		}
		return nil
	})
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	if req.BladyLogLLM != nil {
		llm.SetLoggingEnabled(*req.BladyLogLLM)
	}

	s.app.ReinitLLM(types.EmptyJID)
	s.app.Activity.Publish("config.updated", "", "Configuration updated via Web UI", nil)
	s.handleConfig(w, r)
}

func (s *Server) handleTestLLM(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BrainProvider string `json:"brain_provider"`
		OpenAIBaseURL string `json:"openai_base_url"`
		OpenAIAPIKey  string `json:"openai_api_key"`
		OpenAIModel   string `json:"openai_model"`
		CerebrasKey   string `json:"cerebras_key"`
		CerebrasModel string `json:"cerebras_model"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	saved := s.app.Batata.GetConfig()
	provider := strings.ToLower(strings.TrimSpace(req.BrainProvider))
	if provider == "" {
		provider = saved.NormalizedBrainProvider()
	} else if provider == "ollama" {
		provider = "openai"
	}

	switch provider {
	case "none", "":
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"provider":  "none",
			"auth_dead": false,
			"models":    []string{},
		})
		return

	case "cerebras":
		key := strings.TrimSpace(req.CerebrasKey)
		if key == "" {
			key = strings.TrimSpace(saved.CerebrasKey)
		}
		if key == "" {
			if data, err := os.ReadFile(filepath.Join(s.app.ConfigDir, "keys", "cerebras.txt")); err == nil {
				key = strings.TrimSpace(string(data))
			}
		}
		model := strings.TrimSpace(req.CerebrasModel)
		if model == "" {
			model = saved.CerebrasModel
		}
		client, err := cerebras.NewClientWithKey(key, model)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":        false,
				"provider":  "cerebras",
				"auth_dead": true,
				"models":    []string{},
				"error":     err.Error(),
			})
			return
		}
		models, err := client.ListModels(r.Context())
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":        false,
				"provider":  "cerebras",
				"auth_dead": llm.IsAuthError(err),
				"models":    []string{},
				"error":     llm.ScrubSecrets(err.Error()),
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"provider":  "cerebras",
			"auth_dead": false,
			"models":    models,
		})
		return

	case "openai":
		savedURL, savedKey, savedModel := saved.EffectiveOpenAI()
		baseURL := strings.TrimSpace(req.OpenAIBaseURL)
		if baseURL == "" {
			baseURL = savedURL
		}
		apiKey := strings.TrimSpace(req.OpenAIAPIKey)
		if apiKey == "" {
			apiKey = savedKey
		}
		model := strings.TrimSpace(req.OpenAIModel)
		if model == "" {
			model = savedModel
		}
		client := openai.NewClient(openai.ClientConfig{
			BaseURL:      baseURL,
			APIKey:       apiKey,
			Model:        model,
			ProviderName: "openai",
		})
		models, err := client.ListModels(r.Context())
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":        false,
				"provider":  "openai",
				"auth_dead": llm.IsAuthError(err),
				"models":    []string{},
				"error":     llm.ScrubSecrets(err.Error()),
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"provider":  "openai",
			"auth_dead": false,
			"models":    models,
		})
		return

	default:
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("unsupported provider %q", provider))
	}
}

func (s *Server) handleUpdateMemories(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512*1024)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	memPath := filepath.Join(s.app.ConfigDir, "memories.txt")
	if err := os.MkdirAll(filepath.Dir(memPath), 0755); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := safety.WriteFileAtomic(memPath, []byte(req.Content), 0600); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.app.Activity.Publish("memories.updated", "", fmt.Sprintf("Updated memories.txt (%d bytes)", len(req.Content)), nil)
	s.handleMemories(w, r)
}

func (s *Server) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	if s.app.Bot == nil || s.app.Bot.TaskManager == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "task manager unavailable")
		return
	}
	var req struct {
		Objective        string `json:"objective"`
		Contact          string `json:"contact"`
		OriginalOrders   string `json:"original_orders"`
		ScheduleDatetime string `json:"schedule_datetime"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Objective = strings.TrimSpace(req.Objective)
	req.Contact = strings.TrimSpace(req.Contact)
	req.OriginalOrders = strings.TrimSpace(req.OriginalOrders)
	req.ScheduleDatetime = strings.TrimSpace(req.ScheduleDatetime)

	if req.Objective == "" || req.Contact == "" || req.OriginalOrders == "" {
		writeJSONError(w, http.StatusBadRequest, "objective, contact, and original_orders are required")
		return
	}

	task, err := s.app.Bot.TaskManager.CreateTask(req.Objective, req.Contact, req.OriginalOrders, req.ScheduleDatetime)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.app.Activity.Publish("task.created", task.Contact, fmt.Sprintf("Created task #%d via Web UI", task.ID), map[string]any{"task_id": task.ID})
	writeJSON(w, http.StatusCreated, task)
}

func (s *Server) handleConfirmTask(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid task id")
		return
	}
	task, err := s.app.Bot.TaskManager.ConfirmTaskAndGet(id)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if task.Status == tasks.StatusPending {
		s.app.StartTask(task)
	}
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handlePauseTask(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid task id")
		return
	}
	if err := s.app.Bot.TaskManager.PauseTask(id); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleResumeTask(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid task id")
		return
	}
	if err := s.app.Bot.TaskManager.ResumeTask(id); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if task, err := s.app.Bot.TaskManager.LoadTask(id); err == nil && task != nil {
		s.app.ResumeTask(task)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDeleteTask(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid task id")
		return
	}
	if err := s.app.Bot.TaskManager.DeleteTask(id); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleEnableBehavior(w http.ResponseWriter, r *http.Request) {
	if s.app.Bot == nil || s.app.Bot.BehaviorManager == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "behavior manager unavailable")
		return
	}
	var req struct {
		Contact  string `json:"contact"`
		Name     string `json:"name"`
		Comments string `json:"comments"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Contact = strings.TrimSpace(req.Contact)
	req.Name = strings.TrimSpace(req.Name)
	if req.Contact == "" {
		writeJSONError(w, http.StatusBadRequest, "contact is required")
		return
	}
	if err := safety.ValidateBehaviorName(req.Name); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	tplPath := filepath.Join(s.app.ConfigDir, "modes", "behavior", req.Name+".txt")
	if _, err := os.Stat(tplPath); err != nil {
		writeJSONError(w, http.StatusNotFound, fmt.Sprintf("behavior template %q not found", req.Name))
		return
	}

	b, err := s.app.Bot.BehaviorManager.EnableBehavior(req.Contact, req.Name, strings.TrimSpace(req.Comments))
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.app.Activity.Publish("behavior.enabled", b.Contact, fmt.Sprintf("Enabled behavior %s (#%d) via Web UI", b.Name, b.ID), nil)
	writeJSON(w, http.StatusCreated, b)
}

func (s *Server) handleDisableBehavior(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid behavior id")
		return
	}
	if err := s.app.Bot.BehaviorManager.DisableBehavior(id); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.app.Activity.Publish("behavior.disabled", "", fmt.Sprintf("Disabled behavior #%d via Web UI", id), nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSaveBehaviorTemplate(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PathValue("name"))
	if err := safety.ValidateBehaviorName(name); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	dir := filepath.Join(s.app.ConfigDir, "modes", "behavior")
	if err := os.MkdirAll(dir, 0755); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := safety.WriteFileAtomic(filepath.Join(dir, name+".txt"), []byte(req.Content), 0600); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.app.Activity.Publish("behavior_template.updated", "", fmt.Sprintf("Saved behavior template %s.txt", name), nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "name": name})
}

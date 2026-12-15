package batata

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"whatsabladerunner/pkg/safety"
	"whatsabladerunner/pkg/transcription"

	"go.mau.fi/whatsmeow/types"
)

// State enum
type State int

const (
	StateIdle                     State = 0
	StateSetupLanguage            State = 1
	StateSetupIntro               State = 2 // Transition state, shows intro then asks LLM
	StateSetupLLMChoice           State = 3
	StateSetupOllama              State = 4 // Sub-states for Ollama could be handled or just generic input
	StateSetupCerebras            State = 5
	StateMainMenu                 State = 6
	StateConfigMisc               State = 7
	StateSetBrain                 State = 8
	StateSetupTranscription       State = 9
	StateSetupTranscriptionPrompt State = 10
)

// String returns a human-readable name for the Batata state.
func (s State) String() string {
	switch s {
	case StateIdle:
		return "idle"
	case StateSetupLanguage:
		return "setup_language"
	case StateSetupIntro:
		return "setup_intro"
	case StateSetupLLMChoice:
		return "setup_llm_choice"
	case StateSetupOllama:
		return "setup_ollama"
	case StateSetupCerebras:
		return "setup_cerebras"
	case StateMainMenu:
		return "main_menu"
	case StateConfigMisc:
		return "config_misc"
	case StateSetBrain:
		return "set_brain"
	case StateSetupTranscription:
		return "setup_transcription"
	case StateSetupTranscriptionPrompt:
		return "setup_transcription_prompt"
	default:
		return "unknown"
	}
}

// Sub-states or contextual variables might be needed
// For simplicity, we'll store "NextStep" string or similar if deeply nested,
// but for this flow, flat states + a few variables work.

type Config struct {
	Language Language `json:"language"`

	// OpenAI-compatible v1 API (Gufo, llama.cpp, Ollama /v1, etc.)
	OpenAIBaseURL         string   `json:"openai_base_url,omitempty"`
	OpenAIAPIKey          string   `json:"openai_api_key,omitempty"`
	OpenAIModel           string   `json:"openai_model,omitempty"`
	OpenAITemperature     *float64 `json:"openai_temperature,omitempty"`
	OpenAIMaxTokens       int      `json:"openai_max_tokens,omitempty"`
	OpenAIReasoningEffort string   `json:"openai_reasoning_effort,omitempty"`

	// Legacy Ollama fields retained for backwards-compatible loading
	OllamaHost  string `json:"ollama_host,omitempty"`
	OllamaPort  string `json:"ollama_port,omitempty"`
	OllamaModel string `json:"ollama_model,omitempty"`

	CerebrasKey            string `json:"cerebras_key"`
	CerebrasModel          string `json:"cerebras_model"`
	BrainProvider          string `json:"brain_provider"` // "openai" (or legacy "ollama"), "cerebras", "none"
	TimeoutSeconds         int    `json:"timeout_seconds"`
	TranscriptionServer    string `json:"transcription_server"`
	TranscriptionServerKey string `json:"transcription_server_key"`
	TranscriptionModel     string `json:"transcription_model"`
}

// NormalizedBrainProvider maps legacy "ollama" to "openai".
func (c Config) NormalizedBrainProvider() string {
	p := strings.ToLower(strings.TrimSpace(c.BrainProvider))
	if p == "ollama" {
		return "openai"
	}
	if p == "" {
		return "none"
	}
	return p
}

// EffectiveOpenAI resolves the effective OpenAI-compatible v1 base URL, API key, and model,
// falling back to legacy Ollama fields if present.
func (c Config) EffectiveOpenAI() (baseURL, apiKey, model string) {
	baseURL = strings.TrimSpace(c.OpenAIBaseURL)
	if baseURL == "" {
		host := strings.TrimSpace(c.OllamaHost)
		if host != "" {
			if !strings.HasPrefix(host, "http://") && !strings.HasPrefix(host, "https://") {
				host = "http://" + host
			}
			host = strings.TrimRight(host, "/")
			port := strings.TrimSpace(c.OllamaPort)
			if port != "" && !strings.Contains(strings.TrimPrefix(strings.TrimPrefix(host, "http://"), "https://"), ":") {
				baseURL = fmt.Sprintf("%s:%s/v1", host, port)
			} else {
				baseURL = host + "/v1"
			}
		} else {
			baseURL = "http://127.0.0.1:8080/v1"
		}
	}
	apiKey = strings.TrimSpace(c.OpenAIAPIKey)
	model = strings.TrimSpace(c.OpenAIModel)
	if model == "" {
		model = strings.TrimSpace(c.OllamaModel)
	}
	return baseURL, apiKey, model
}

type Kernel struct {
	ConfigPath string
	Config     Config
	State      State
	StateMu    sync.Mutex

	// Temporary state for multi-step inputs
	tempInputStep int
}

func NewKernel(configDir string) *Kernel {
	return &Kernel{
		ConfigPath: filepath.Join(configDir, "batata.json"),
		Config: Config{
			Language:              LangEnglish, // Default fallback
			BrainProvider:         "none",
			TimeoutSeconds:        180,
			OpenAIBaseURL:         "http://127.0.0.1:8080/v1",
			OpenAIModel:           "Qwen4-35B-A3B",
			OpenAIReasoningEffort: "medium",
			CerebrasModel:         "gpt-oss-120b",
			TranscriptionServer:   "http://localhost:8000",
			TranscriptionModel:    "Systran/faster-whisper-large-v3",
		},
		State: StateIdle,
	}
}

func (k *Kernel) Load() error {
	data, err := os.ReadFile(k.ConfigPath)
	if err != nil {
		return err
	}
	var raw struct {
		OpenAIBaseURL string `json:"openai_base_url"`
		OpenAIModel   string `json:"openai_model"`
	}
	_ = json.Unmarshal(data, &raw)

	if err := json.Unmarshal(data, &k.Config); err != nil {
		return err
	}
	// Transparently migrate legacy Ollama settings to OpenAI-compatible v1 fields in memory.
	if strings.EqualFold(k.Config.BrainProvider, "ollama") {
		k.Config.BrainProvider = "openai"
		if strings.TrimSpace(raw.OpenAIBaseURL) == "" && strings.TrimSpace(k.Config.OllamaHost) != "" {
			k.Config.OpenAIBaseURL = ""
		}
		if strings.TrimSpace(raw.OpenAIModel) == "" && strings.TrimSpace(k.Config.OllamaModel) != "" {
			k.Config.OpenAIModel = ""
		}
		baseURL, _, model := k.Config.EffectiveOpenAI()
		if k.Config.OpenAIBaseURL == "" {
			k.Config.OpenAIBaseURL = baseURL
		}
		if k.Config.OpenAIModel == "" {
			k.Config.OpenAIModel = model
		}
	}
	return nil
}

func (k *Kernel) Save() error {
	data, err := json.MarshalIndent(k.Config, "", "  ")
	if err != nil {
		return err
	}
	return safety.WriteFileAtomic(k.ConfigPath, data, 0600)
}

// GetState returns the current Batata state safely.
func (k *Kernel) GetState() State {
	k.StateMu.Lock()
	defer k.StateMu.Unlock()
	return k.State
}

// GetConfig returns a snapshot of the current Batata config safely.
func (k *Kernel) GetConfig() Config {
	k.StateMu.Lock()
	defer k.StateMu.Unlock()
	return k.Config
}

// UpdateConfig atomically validates, persists (0600), and commits changes to Batata config.
func (k *Kernel) UpdateConfig(fn func(*Config) error) (Config, error) {
	k.StateMu.Lock()
	defer k.StateMu.Unlock()

	next := k.Config
	if err := fn(&next); err != nil {
		return k.Config, err
	}

	if dir := filepath.Dir(k.ConfigPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return k.Config, fmt.Errorf("failed to create config dir: %w", err)
		}
	}

	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return k.Config, fmt.Errorf("failed to marshal config: %w", err)
	}
	if err := safety.WriteFileAtomic(k.ConfigPath, data, 0600); err != nil {
		return k.Config, fmt.Errorf("failed to write config: %w", err)
	}

	k.Config = next
	return k.Config, nil
}

func (k *Kernel) StartSetup(sendFunc func(string)) {
	k.StateMu.Lock()
	defer k.StateMu.Unlock()

	k.State = StateSetupLanguage
	sendFunc(menu(LangSelectMenu()))
}

// HandleMessage returns true if the message was consumed by Batata
func (k *Kernel) HandleMessage(msgText string, senderJID, chatJID types.JID, sendFunc func(string), killFunc func()) bool {
	// Only handle if message is "Batata help" OR we are in a non-idle state
	// AND it is a self-chat (sender == chat.User? or just explicitly passed as trusted)
	// For "Note to Self" check:
	isSelfChat := (senderJID.User == chatJID.User)

	// If not self chat, ignore completely (unless we want to support admin from elsewhere, but requirement says self-chat)
	if !isSelfChat {
		return false
	}

	cleanMsg := strings.TrimSpace(msgText)

	k.StateMu.Lock()
	defer k.StateMu.Unlock()

	// Activation trigger
	if strings.EqualFold(cleanMsg, "Batata help") {
		k.State = StateMainMenu
		k.sendMenu(sendFunc)
		return true
	}

	if k.State == StateIdle {
		return false
	}

	// Process input based on state
	switch k.State {
	case StateSetupLanguage:
		choice, err := strconv.Atoi(cleanMsg)
		if err != nil || choice < 1 || choice > len(SupportedLanguages) {
			sendFunc(menu(k.s(func(s Strings) string { return s.InvalidLanguageChoice }) + "\n" + LangSelectMenu()))
			return true
		}
		k.Config.Language = Language(choice)
		k.State = StateSetupLLMChoice

		intro := k.s(func(s Strings) string { return s.Intro })
		prompt := k.s(func(s Strings) string { return s.ChooseLLM + "\n" + s.LLMOptions })

		sendFunc(msg(intro))
		sendFunc(menu(prompt))
		return true

	case StateSetupLLMChoice:
		switch cleanMsg {
		case "1":
			k.Config.BrainProvider = "openai"
			k.State = StateSetupOllama
			k.tempInputStep = 0
			sendFunc(msg(k.s(func(s Strings) string { return s.OllamaHost })))
		case "2":
			k.Config.BrainProvider = "cerebras"
			k.State = StateSetupCerebras
			k.tempInputStep = 0
			sendFunc(msg(k.s(func(s Strings) string { return s.CerebrasConfig })))
			sendFunc(msg(k.s(func(s Strings) string { return s.CerebrasKey })))
		case "3":
			k.Config.BrainProvider = "none"
			k.askTranscriptionConfig(sendFunc)
		default:
			sendFunc(msg(k.s(func(s Strings) string { return s.InvalidInput })))
		}
		return true

	case StateSetupOllama:
		switch k.tempInputStep {
		case 0:
			k.Config.OpenAIBaseURL = cleanMsg
			k.tempInputStep++
			sendFunc(msg(k.s(func(s Strings) string { return s.OllamaPort })))
		case 1:
			if strings.EqualFold(cleanMsg, "none") || strings.EqualFold(cleanMsg, "default") {
				k.Config.OpenAIAPIKey = ""
			} else {
				k.Config.OpenAIAPIKey = cleanMsg
			}
			k.tempInputStep++
			sendFunc(msg(k.s(func(s Strings) string { return s.OllamaModel })))
		case 2:
			k.Config.OpenAIModel = cleanMsg
			k.askTranscriptionConfig(sendFunc)
		}
		return true

	case StateSetupCerebras:
		switch k.tempInputStep {
		case 0:
			if len(cleanMsg) < 20 {
				sendFunc(msg(k.s(func(s Strings) string { return s.InvalidCerebrasKey })))
				k.State = StateSetupLLMChoice
				sendFunc(menu(k.s(func(s Strings) string { return s.ChooseLLM + "\n" + s.LLMOptions })))
				return true
			}
			k.Config.CerebrasKey = cleanMsg
			k.tempInputStep++
			sendFunc(msg(k.s(func(s Strings) string { return s.CerebrasModel })))
		case 1:
			switch cleanMsg {
			case "1":
				k.Config.CerebrasModel = "qwen-3-235b-a22b-instruct-2507"
			case "2":
				k.Config.CerebrasModel = "zai-glm-4.6"
			case "3":
				k.Config.CerebrasModel = "gpt-oss-120b"
			case "4":
				k.Config.CerebrasModel = "llama-3.3-70b"
			default:
				sendFunc(msg(k.s(func(s Strings) string { return s.InvalidInput })))
				sendFunc(msg(k.s(func(s Strings) string { return s.CerebrasModel })))
				return true
			}
			k.askTranscriptionConfig(sendFunc)
		}
		return true

	case StateMainMenu:
		switch cleanMsg {
		case "1":
			k.State = StateSetupLanguage
			sendFunc(menu(LangSelectMenu()))
		case "2":
			k.State = StateSetupLLMChoice
			sendFunc(menu(k.s(func(s Strings) string { return s.ChooseLLM + "\n" + s.LLMOptions })))
		case "3":
			k.State = StateSetBrain
			sendFunc(menu(k.s(func(s Strings) string { return s.SetBrain + "\n1. OpenAI-Compatible (Gufo / llama.cpp / Ollama)\n2. Cerebras\n3. None" })))
		case "4":
			k.State = StateSetupTranscription
			k.tempInputStep = 0
			sendFunc(msg(k.s(func(s Strings) string { return s.TranscriptionConfig + "\n" + s.TranscriptionServerURL })))
		case "5":
			sendFunc(msg(k.s(func(s Strings) string { return s.KillGoodbye })))
			if killFunc != nil {
				killFunc()
			}
		case "6":
			k.State = StateIdle
			sendFunc(msg(k.s(func(s Strings) string { return s.BackToBlady })))
		default:
			sendFunc(msg(k.s(func(s Strings) string { return s.InvalidInput })))
			k.sendMenu(sendFunc)
		}
		return true

	case StateSetBrain:
		switch cleanMsg {
		case "1":
			k.Config.BrainProvider = "openai"
			sendFunc(msg(k.s(func(s Strings) string { return s.BrainSetOllama })))
		case "2":
			k.Config.BrainProvider = "cerebras"
			sendFunc(msg(k.s(func(s Strings) string { return s.BrainSetCerebras })))
		case "3":
			k.Config.BrainProvider = "none"
			sendFunc(msg(k.s(func(s Strings) string { return s.BrainSetNone })))
		default:
			sendFunc(msg(k.s(func(s Strings) string { return s.InvalidInput })))
			return true
		}
		k.Save()
		sendFunc(msg(k.s(func(s Strings) string { return s.BackToBlady })))
		k.State = StateIdle
		return true

	case StateSetupTranscription:
		switch k.tempInputStep {
		case 0:
			if strings.EqualFold(cleanMsg, "default") {
				k.Config.TranscriptionServer = "http://localhost:8000"
				k.Config.TranscriptionModel = "Systran/faster-whisper-large-v3"
				k.tempInputStep = 1 // Skip API key, or go to it? Usually local doesn't need key.
				sendFunc(msg("🔑 Enter API Key / Ingrese API Key (or/o 'none' or/o 'default' for none):"))
			} else {
				k.Config.TranscriptionServer = cleanMsg
				k.tempInputStep++
				sendFunc(msg("🔑 Enter API Key / Ingrese API Key (or/o 'none'):"))
			}
		case 1:
			if strings.EqualFold(cleanMsg, "none") || strings.EqualFold(cleanMsg, "default") {
				k.Config.TranscriptionServerKey = ""
			} else {
				k.Config.TranscriptionServerKey = cleanMsg
			}
			sendFunc(msg(k.s(func(s Strings) string { return s.TranscriptionSaved })))
			k.finishConfig(sendFunc)
		}
		return true

	case StateSetupTranscriptionPrompt:
		if strings.EqualFold(cleanMsg, "y") || strings.EqualFold(cleanMsg, "s") {
			k.State = StateSetupTranscription
			k.tempInputStep = 0
			sendFunc(msg(k.s(func(s Strings) string { return s.TranscriptionConfig + "\n" + s.TranscriptionServerURL })))
		} else {
			k.finishConfig(sendFunc)
		}
		return true
	}

	return true
}

func (k *Kernel) askTranscriptionConfig(sendFunc func(string)) {
	k.State = StateSetupTranscriptionPrompt
	sendFunc(msg(k.s(func(s Strings) string { return s.TranscriptionSetupPrompt })))
}

func (k *Kernel) s(selector func(Strings) string) string {
	return GetString(k.Config.Language, selector)
}

// msg formats a single-line message with [Batata] prefix
func msg(text string) string {
	return "[Batata] " + text
}

// menu formats a multi-choice message with [Batata] prefix and line break
func menu(text string) string {
	return "[Batata]\n" + text
}

func (k *Kernel) sendMenu(sendFunc func(string)) {
	sendFunc(menu(k.s(func(s Strings) string { return s.MenuTitle + "\n" + s.MenuOptions })))
}

func (k *Kernel) finishConfig(sendFunc func(string)) {
	k.Save()

	// Notify about brain setting
	switch k.Config.NormalizedBrainProvider() {
	case "openai":
		sendFunc(msg(k.s(func(s Strings) string { return s.BrainSetOllama })))
	case "cerebras":
		sendFunc(msg(k.s(func(s Strings) string { return s.BrainSetCerebras })))
	case "none":
		sendFunc(msg(k.s(func(s Strings) string { return s.BrainSetNone })))
		sendFunc(msg(k.s(func(s Strings) string { return s.BrainOffline })))
	}

	sendFunc(msg(k.s(func(s Strings) string { return s.ConfigSaved })))

	// Automatically ensure transcription model is downloaded
	if k.Config.TranscriptionServer != "" {
		go func() {
			fmt.Printf("[Batata] Ensuring transcription model is downloaded: %s\n", k.Config.TranscriptionModel)
			if err := transcription.EnsureModelDownloaded(k.Config.TranscriptionServer, k.Config.TranscriptionServerKey, k.Config.TranscriptionModel); err != nil {
				fmt.Printf("[Batata] Failed to trigger model download: %v\n", err)
			} else {
				fmt.Printf("[Batata] Model download triggered successfully: %s\n", k.Config.TranscriptionModel)
			}
		}()
	}

	sendFunc(msg(k.s(func(s Strings) string { return s.BackToBlady })))
	k.State = StateIdle
}

func (k *Kernel) ReportLLMError(err error, sendFunc func(string)) {
	errMsg := fmt.Sprintf(k.s(func(s Strings) string { return s.BrainError }), err.Error())
	suggestion := k.s(func(s Strings) string { return s.BrainErrorSuggest })

	sendFunc(msg(errMsg))
	sendFunc(msg(suggestion))
}

func (k *Kernel) ReportMediaStored(mediaType string, mediaID int64, sendFunc func(string)) {
	report := fmt.Sprintf(k.s(func(s Strings) string { return s.MediaStored }), mediaType, mediaID)
	sendFunc(msg(report))
}

func (k *Kernel) ReportTaskDeleted(id int, sendFunc func(string)) {
	sendFunc(msg(fmt.Sprintf(k.s(func(s Strings) string { return s.TaskDeleted }), id)))
}

func (k *Kernel) ReportTaskPaused(id int, sendFunc func(string)) {
	sendFunc(msg(fmt.Sprintf(k.s(func(s Strings) string { return s.TaskPaused }), id)))
}

func (k *Kernel) ReportTaskResumed(id int, sendFunc func(string)) {
	sendFunc(msg(fmt.Sprintf(k.s(func(s Strings) string { return s.TaskResumed }), id)))
}

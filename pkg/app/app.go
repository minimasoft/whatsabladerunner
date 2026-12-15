package app

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"

	"whatsabladerunner/pkg/agent"
	"whatsabladerunner/pkg/batata"
	"whatsabladerunner/pkg/bot"
	"whatsabladerunner/pkg/buttons"
	"whatsabladerunner/pkg/cerebras"
	"whatsabladerunner/pkg/history"
	"whatsabladerunner/pkg/llm"
	"whatsabladerunner/pkg/locks"
	"whatsabladerunner/pkg/openai"
	"whatsabladerunner/pkg/safety"
	"whatsabladerunner/pkg/whatsapp"
)

const (
	BotPrefix         = "[Blady] : "
	maxConcurrentJobs = 16
)

// App holds all application dependencies without package-level mutable globals.
type App struct {
	WhatsApp    *whatsmeow.Client
	Batata      *batata.Kernel
	Bot         *bot.Bot
	History     *history.HistoryStore
	ConvManager *agent.ConversationManager
	TaskLocks   *locks.KeyedMutex
	Buttons     *buttons.Manager
	Withheld    *safety.WithheldStore
	Guard       *safety.DeterministicGuard
	ConfigDir   string
	StartedAt   time.Time
	Activity    *ActivityHub

	stateMu           sync.RWMutex
	browserSig        string
	activeLLMProvider string
	activeLLMModel    string
	waHealth          WhatsAppHealth
	llmHealth         LLMHealth

	waMu             sync.RWMutex
	newClientFactory func() (*whatsmeow.Client, error)

	repairMu        sync.Mutex
	repairing       bool
	postConnectDone bool

	rootCtx context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	sem     chan struct{}
}

// New constructs and wires an App instance.
func New(waClient *whatsmeow.Client, historyStore *history.HistoryStore, configDir string) *App {
	ctx, cancel := context.WithCancel(context.Background())

	kernel := batata.NewKernel(configDir)
	if err := kernel.Load(); err != nil {
		fmt.Println("No Batata config found (or error), starting in Setup Mode.")
	}

	a := &App{
		WhatsApp:    waClient,
		Batata:      kernel,
		History:     historyStore,
		ConvManager: agent.NewConversationManager(),
		TaskLocks:   locks.New(),
		Buttons:     buttons.NewManager(),
		Withheld:    safety.NewWithheldStore(),
		Guard:       safety.NewDeterministicGuard(safety.GuardConfig{}),
		ConfigDir:   configDir,
		StartedAt:   time.Now(),
		Activity:    NewActivityHub(200),
		waHealth:    WhatsAppHealth{AuthState: WAAuthInitializing, UpdatedAt: time.Now()},
		llmHealth:   LLMHealth{Status: "unconfigured"},
		rootCtx:     ctx,
		cancel:      cancel,
		sem:         make(chan struct{}, maxConcurrentJobs),
	}

	sendMaster := func(msg string) {
		wa := a.GetWhatsApp()
		if wa != nil && wa.Store != nil && wa.Store.ID != nil {
			ownJID := wa.Store.ID.ToNonAD()
			_, err := whatsapp.SendWithStealth(a.rootCtx, wa, ownJID, &waProto.Message{
				Conversation: proto.String(msg),
			})
			if err != nil {
				fmt.Printf("Failed to send master message: %v\n", err)
			}
		}
	}

	b := bot.NewBot(nil, configDir, nil, sendMaster, "[]", kernel)
	b.Guard = a.Guard
	b.ContactsFunc = a.GetAllContactsJSON
	b.SendMediaFunc = a.SendMedia
	b.CheckMediaAccess = a.checkMediaAccess
	b.LanguageFunc = func() string {
		return a.Batata.GetConfig().Language.PromptName()
	}
	b.RegisterSearchContacts(a.SearchContacts)

	b.OnWatcherBlock = func(actionType string, summary string, targetChatID string, replay func() error) {
		id := a.Withheld.Add(actionType, summary, targetChatID, replay)
		fmt.Printf("[Watcher] Stored withheld action #%d (%s) for LET IT BE override\n", id, actionType)
		a.Activity.Publish("watcher.blocked", targetChatID, fmt.Sprintf("Blocked %s (#%d): %s", actionType, id, truncatePreview(summary, 120)), map[string]any{
			"withheld_id": id,
			"action_type": actionType,
		})
	}
	b.StartTaskCallback = a.StartTask
	b.ResumeTaskCallback = a.ResumeTask
	a.Bot = b

	a.ReinitLLM(types.EmptyJID)
	return a
}

// Done returns a channel closed when shutdown is requested.
func (a *App) Done() <-chan struct{} {
	return a.rootCtx.Done()
}

// SetBrowserSignature records the active WhatsApp browser signature string for inspection.
func (a *App) SetBrowserSignature(sig string) {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	a.browserSig = sig
}

// BrowserSignature returns the active WhatsApp browser signature string.
func (a *App) BrowserSignature() string {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.browserSig
}

// ActiveLLM returns the currently initialized LLM provider and model names.
func (a *App) ActiveLLM() (string, string) {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.activeLLMProvider, a.activeLLMModel
}

// WorkerStats returns the current active worker count and max worker pool capacity.
func (a *App) WorkerStats() (int, int) {
	return len(a.sem), cap(a.sem)
}

// RequestShutdown triggers a graceful shutdown (used by Batata kill command).
func (a *App) RequestShutdown() {
	a.cancel()
}

// Shutdown cancels background work, waits up to timeout for goroutines to drain,
// disconnects WhatsApp, and closes SQLite storage.
func (a *App) Shutdown(timeout time.Duration) {
	a.cancel()
	a.ConvManager.CancelAll()

	done := make(chan struct{})
	go func() {
		a.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(timeout):
		fmt.Println("[App] Shutdown timed out waiting for background workers")
	}

	if wa := a.GetWhatsApp(); wa != nil {
		wa.Disconnect()
	}
	if a.History != nil {
		_ = a.History.Close()
	}
}

// spawn runs fn inside a bounded, panic-recovered, WaitGroup-tracked goroutine.
func (a *App) spawn(name string, fn func(ctx context.Context)) {
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				fmt.Printf("[App] Recovered panic in %s: %v\n", name, r)
			}
		}()

		select {
		case a.sem <- struct{}{}:
			defer func() { <-a.sem }()
		case <-a.rootCtx.Done():
			return
		}

		fn(a.rootCtx)
	}()
}

// ReinitLLM initializes or updates the active LLM client based on Batata config.
func (a *App) ReinitLLM(notifyJID types.JID) {
	cfg := a.Batata.GetConfig()
	fmt.Printf("Re-initializing LLM. Provider: %s\n", cfg.BrainProvider)

	llm.SetRedactedSecrets(cfg.CerebrasKey, cfg.OpenAIAPIKey, cfg.TranscriptionServerKey)
	if a.Guard != nil {
		a.Guard.SetSecrets(cfg.CerebrasKey, cfg.OpenAIAPIKey, cfg.TranscriptionServerKey)
	}

	var providerName, modelName string
	var newClient llm.Client

	errorHandler := func(err error) {
		fmt.Printf("LLM Error Handler triggered: %v\n", err)
		a.RecordLLMError(err)
		if llm.IsAuthError(err) {
			a.Activity.Publish("llm.auth_error", "", fmt.Sprintf("LLM authentication failed: %s", llm.ScrubSecrets(err.Error())), nil)
		}
		a.Batata.ReportLLMError(err, func(msg string) {
			wa := a.GetWhatsApp()
			if wa != nil && wa.IsConnected() && wa.Store != nil && wa.Store.ID != nil {
				selfJID := wa.Store.ID.ToNonAD()
				_, _ = whatsapp.SendWithStealth(a.rootCtx, wa, selfJID, &waProto.Message{
					Conversation: proto.String(msg),
				})
			}
		})
	}

	var authProbe func(ctx context.Context) error

	switch cfg.NormalizedBrainProvider() {
	case "cerebras":
		key := cfg.CerebrasKey
		if key == "" {
			content, _ := os.ReadFile("config/keys/cerebras.txt")
			key = strings.TrimSpace(string(content))
		}
		model := cfg.CerebrasModel
		if model == "" {
			model = "gpt-oss-120b"
		}
		providerName = "Cerebras"
		modelName = model

		client, err := cerebras.NewClientWithKey(key, model)
		if err != nil {
			fmt.Printf("Failed to initialize Cerebras client: %v\n", err)
		} else {
			client.ErrorHandler = errorHandler
			newClient = client
			authProbe = client.CheckAuth
		}
	case "openai":
		baseURL, apiKey, model := cfg.EffectiveOpenAI()
		timeout := time.Duration(cfg.TimeoutSeconds) * time.Second
		if timeout <= 0 {
			timeout = 180 * time.Second
		}
		providerName = "OpenAI-v1"
		modelName = model

		client := openai.NewClient(openai.ClientConfig{
			BaseURL:         baseURL,
			APIKey:          apiKey,
			Model:           model,
			Temperature:     cfg.OpenAITemperature,
			MaxTokens:       cfg.OpenAIMaxTokens,
			ReasoningEffort: cfg.OpenAIReasoningEffort,
			Timeout:         timeout,
			ProviderName:    "openai",
		})
		client.ErrorHandler = errorHandler
		newClient = client
		authProbe = client.CheckHealth
	default:
		fmt.Println("LLM Provider is NONE.")
		providerName = "None"
	}

	if a.Bot != nil {
		if newClient != nil {
			a.Bot.SetClient(&trackedLLMClient{app: a, inner: newClient})
		} else {
			a.Bot.SetClient(nil)
		}
	}

	a.stateMu.Lock()
	a.activeLLMProvider = providerName
	a.activeLLMModel = modelName
	a.llmHealth.Provider = providerName
	a.llmHealth.Model = modelName
	a.llmHealth.AuthDead = false
	a.llmHealth.LastError = ""
	if newClient == nil {
		a.llmHealth.Status = "unconfigured"
	} else {
		a.llmHealth.Status = "checking"
	}
	a.stateMu.Unlock()

	a.Activity.Publish("llm.reinit", "", fmt.Sprintf("LLM initialized: %s (%s)", providerName, modelName), map[string]any{
		"provider": providerName,
		"model":    modelName,
	})

	if authProbe != nil {
		probeFn := authProbe
		pName := providerName
		a.spawn("llm-auth-check", func(ctx context.Context) {
			if err := probeFn(ctx); err != nil {
				a.RecordLLMError(err)
				if llm.IsAuthError(err) {
					fmt.Printf("[LLM] DEAD TOKEN DETECTED (%s): %v\n", pName, err)
					a.Activity.Publish("llm.auth_error", "", fmt.Sprintf("Dead %s API token detected: %s", pName, llm.ScrubSecrets(err.Error())), map[string]any{
						"provider": pName,
					})
					errorHandler(err)
				} else {
					fmt.Printf("[LLM] Startup health check warning (%s): %v\n", pName, err)
				}
			} else {
				a.RecordLLMSuccess()
			}
		})
	}

	if !notifyJID.IsEmpty() && cfg.BrainProvider != "none" {
		msgTemplate := batata.GetString(cfg.Language, func(s batata.Strings) string { return s.BladyRunning })
		msgText := fmt.Sprintf(msgTemplate, providerName, modelName)

		a.spawn("notify-llm-init", func(ctx context.Context) {
			select {
			case <-time.After(500 * time.Millisecond):
			case <-ctx.Done():
				return
			}
			if wa := a.GetWhatsApp(); wa != nil {
				if _, err := whatsapp.SendWithStealth(ctx, wa, notifyJID, &waProto.Message{
					Conversation: proto.String(msgText),
				}); err != nil {
					fmt.Printf("Failed to send Blady activation message: %v\n", err)
				}
			}
		})
	}
}

// StartPostConnectSetup checks if Batata setup is needed after WhatsApp connects.
func (a *App) StartPostConnectSetup() {
	wa := a.GetWhatsApp()
	if wa == nil || wa.Store == nil || wa.Store.ID == nil {
		return
	}
	selfJID := wa.Store.ID.ToNonAD()
	sendToSelf := func(msg string) {
		if cur := a.GetWhatsApp(); cur != nil {
			_, _ = whatsapp.SendWithStealth(a.rootCtx, cur, selfJID, &waProto.Message{
				Conversation: proto.String(msg),
			})
		}
	}

	if _, err := os.Stat(a.Batata.ConfigPath); os.IsNotExist(err) {
		fmt.Println("Starting Batata Setup via WhatsApp...")
		a.spawn("batata-setup", func(ctx context.Context) {
			select {
			case <-time.After(5 * time.Second):
			case <-ctx.Done():
				return
			}
			a.Batata.StartSetup(sendToSelf)
		})
	} else {
		a.spawn("llm-startup-notify", func(ctx context.Context) {
			select {
			case <-time.After(5 * time.Second):
			case <-ctx.Done():
				return
			}
			a.ReinitLLM(selfJID)
		})
	}
}

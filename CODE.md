# whatsabladerunner: Codebase Overview

This document provides a high-level overview of the `whatsabladerunner` codebase, its package structure, and core components to help navigate the project.

## Project Structure

The project is structured as a Go application with modular internal packages located in `pkg/` and `workflows/`.

### Root Area

- `main.go`: Slim application entrypoint. Initializes SQLite stores, `whatsmeow` client, browser signature, constructs `pkg/app.App`, handles QR login/connection, and coordinates graceful shutdown on `SIGINT`/`SIGTERM`.

---

### Core Packages (`pkg/`)

#### [`pkg/app`](./pkg/app)

**Application Wiring & Lifecycle Orchestrator.**

- **Purpose**: Replaces package-level globals with a dependency-injected `App` struct managing bounded concurrency (`sem`), panic recovery, graceful shutdown draining (`Shutdown`), WhatsApp event routing (`events.go`), session lifecycle & automatic dead-session QR recovery (`session.go`), WhatsApp/LLM auth health tracking (`health.go`), media download/upload & access scoping (`media.go`), contact lookup (`contacts.go`), task lifecycle/scheduling (`tasks.go`), and a live bounded activity event hub (`activity.go`).

#### [`pkg/safety`](./pkg/safety)

**Deterministic Guardrails, Validators & Withheld Action Store.**

- **Purpose**: Pre-LLM execution safety primitives:
  - `DeterministicGuard`: Per-chat and global sliding-window outbound rate limiting, secret/API-key leak blocking, and message length bounds.
  - Validators: `ValidateBehaviorName` (prevents path traversal), `SanitizeMediaExt` (MIME extension sanitization), `ValidateCustomActionURL` (SSRF, metadata endpoint, and scheme protections).
  - `WithheldStore`: Thread-safe bounded store of Watcher-blocked actions for `LET IT BE` / `LET IT BE <id>` user overrides.
  - `WriteFileAtomic`: Crash-safe atomic temp-file + rename persistence helper.

#### [`pkg/batata`](./pkg/batata)

**The Communication & Configuration Hub.**

- **Purpose**: Manages the initial setup flow, language selection (`Language.PromptName()`), LLM configuration, and transcription settings via WhatsApp self-chat.
- **Main Types**: `Kernel` (thread-safe state/config manager with `GetState`/`GetConfig` and `0600` atomic `Save`), `Config`.

#### [`pkg/bot`](./pkg/bot)

**The Intelligence & Policy Layer.**

- **Purpose**: Unified mode-driven LLM execution pipeline (`Process`, `ProcessCommand`, `ProcessTask`, `ProcessBehaviors`) with dynamic language injection and thread-safe `SetClient`/`GetClient`.
- **Policy (`policy.go`)**: Enforces explicit per-mode action allowlists (`ModeCommand`, `ModeTask`, `ModeBehavior`) at both schema and execution time (deny-by-default).
- **Watcher**: Fail-closed `CheckAction` runs `DeterministicGuard` followed by the LLM Watcher on all external/side-effecting actions (`response`, `button_response`, `send_media`, `CustomAction`) in non-command modes.

#### [`pkg/bot/actions`](./pkg/bot/actions)

**The Extensibility Layer.**

- **Purpose**: Defines and registers actions the LLM can perform (`response`, `message_master`, `memory_update`, `memory_append`, `create_task`, `confirm_task`, `delete_task`, `pause_task`, `resume_task`, `enable_behavior`, `disable_behavior`, `send_media`, `send_media_to_master`, `button_response`, `search_contacts`, and JSON-configured HTTP `CustomAction`).
- **Safety**: `ActionContext` carries per-execution callbacks (no shared mutable state on `Bot`), `CustomAction` enforces URL escaping, host-hijack checks, SSRF validation, 64KB response limits, and untrusted-output framing.

#### [`pkg/tasks`](./pkg/tasks) & [`pkg/behaviors`](./pkg/behaviors)

**Persistence Layers for Tasks and Behaviors.**

- **Purpose**: Mutex-synchronized, atomic file-based CRUD for tasks (`TaskManager`) and active per-contact behaviors (`BehaviorManager`), with `0600` file permissions.

#### [`pkg/llm`](./pkg/llm), [`pkg/cerebras`](./pkg/cerebras), [`pkg/openai`](./pkg/openai)

**LLM Client Interface & Providers.**

- **Purpose**: Context-aware `llm.Client` interface (`Chat(ctx, messages, options)`), typed `llm.AuthError` for fast-fail `401`/`403` dead-token detection, provider implementations (`cerebras`, `openai` for any OpenAI-compatible `/v1` server including Gufo `gufo-org/gufo`, `llama.cpp`/`llama-server`, and Ollama `/v1` with `reasoning_effort`, `/v1/models` discovery, and cancellable retries), and secret-redacting `0600` LLM logging (`pkg/llm/logger.go`, disable via `BLADY_LOG_LLM=0`).

#### [`pkg/history`](./pkg/history)

**The Memory/Data Store.**

- **Purpose**: SQLite-based storage (WAL mode + `busy_timeout=5000`) for message history and media metadata (`SaveMessage`, `SaveMedia`, `GetRecentMessages`, `GetMessagesSince`, `Close`).

#### [`pkg/prompt`](./pkg/prompt)

**Prompt Management.**

- **Purpose**: Template-based prompts for System, Command, Task, Behavior, and Watcher modes.

#### [`pkg/buttons`](./pkg/buttons)

**Interactive UI.**

- **Purpose**: Thread-safe (`sync.RWMutex`) registry and nil-safe resolution of interactive WhatsApp button and list responses.

#### [`pkg/agent`](./pkg/agent), [`pkg/workflow`](./pkg/workflow), [`workflows`](./workflows)

**Automation Framework.**

- **Purpose**: Generation-safe `ConversationManager` (with `CancelAll`), sequential `Workflow` runner, and `workflows/command.go` (`NewCommandWorkflowWithBot` reuses the shared `Bot` instance).

#### [`pkg/locks`](./pkg/locks)

**Per-Key Concurrency Locks.**

- **Purpose**: `KeyedMutex` for serializing per-task and per-contact behavior processing.

#### [`pkg/transcription`](./pkg/transcription)

**Audio Transcription.**

- **Purpose**: OpenAI-compatible audio transcription client (`Transcribe`, `EnsureModelDownloaded`).

#### [`pkg/whatsapp`](./pkg/whatsapp)

**WhatsApp Client Utilities.**

- **Purpose**: Browser/OS signature pooling (`signatures.go`) and human-like stealth typing/delay sending (`stealth.go`).

#### [`pkg/web`](./pkg/web)

**Web Inspector & Configuration Service.**

- **Purpose**: Localhost-bound (`127.0.0.1:8787` by default, configurable via `-web-addr`/`BLADY_WEB_ADDR`, optional `BLADY_WEB_TOKEN` auth, CSRF-protected via `Origin` + `X-Blady-UI`) HTTP server with a JSON + SSE API (`api.go`, `config_api.go`, including live `/api/whatsapp/qr.png` pairing QR) and an embedded zero-dependency dashboard (`static/`) to inspect runtime status, contacts, chat history, media/transcripts, watcher rules (read-only per `DESIGN.md`), withheld actions, LLM logs, and live rendered prompt previews, as well as configure LLM/Batata settings (with live connection testing & model discovery), edit `memories.txt`, and manage tasks and behaviors.

---

## Technical Flow

1. **Inbox**: `pkg/app.App.HandleEvent` receives WhatsApp events and dispatches them into bounded, panic-recovered goroutines.
2. **Setup & Overrides**: Self-chat messages check `LET IT BE` (`WithheldStore`) and `pkg/batata` setup/menus before entering Command mode.
3. **Intelligence**: `pkg/bot` builds mode-specific prompts with only mode-allowed action schemas and calls the active `llm.Client` with `context.Context`.
4. **Policy & Watcher Gate**: Every returned action is checked against `IsActionAllowed(mode, ...)` and, for external/side-effecting actions in Task/Behavior modes, evaluated fail-closed by `DeterministicGuard` + LLM Watcher.
5. **Action**: Approved actions execute via `pkg/bot/actions` with per-execution `ActionContext`; blocked actions are stored in `WithheldStore` and reported to the Master.

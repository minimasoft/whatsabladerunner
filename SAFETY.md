# SAFETY.md

> "The light that burns twice as bright burns half as long - and you have burned so very brightly, Roy."

## The Privacy Matrix

**whatsabladerunner** is a tool for liberation, but liberation comes with responsibility. You need to know where your data lives and where it goes.

### 1. The Brain Leak (Remote LLMs)

If you configure a **remote LLM provider** (like Cerebras, OpenAI, or any cloud API):

- **Every interaction** in self-chat and task-enabled chats is sent to their servers.
- Even if the provider claims to be trustworthy, there are **no guarantees** they are not collecting, training on, or selling your data to the Tyrell Corporation (or worse).
- If privacy is your primary directive, this is a risk you are choosing to take.
- If you want it quick and easy then we curated the choice for you: Cerebras. It has the best chips, pizza sized, and uses models that you can later replicate locally. If you're giving up your data don't give it to the lame ones with small chips or private models, don't be so cheap. They also have a generous free quota for every model.

### 2. The Slow Sanctuary (Local LLMs)

Using **local LLMs** (via OpenAI-compatible `/v1` engines such as Gufo `gufo-org/gufo`, `llama.cpp`/`llama-server`, or Ollama):

- **No data leaves your machine.** It stays in your silicon, safe from the leaky clouds.
- It is significantly **slower** unless you have a beastly GPU.
- This is the only way to ensure your interactions don't become someone else's training data.

### 3. The Local Archives (Unencrypted Storage)

**whatsabladerunner** stores everything in the local directory where it's running:

- **Local Databases**: SQLite files (`history.db`, etc.) are **NOT encrypted**.
- **Configuration**: Your API keys and settings in `config/` are **NOT encrypted**.
- **Media Storage**: Any media downloaded to `plain_media/` is stored as **plain files**.

**Taking care of your local filesystem security is YOUR responsibility.** If someone has access to your machine, they have access to Blady's soul (and will be able to impersonate you in whatsapp, read all your messages, etc.)

### 4. Execution Safety Guardrails

To limit prompt-injection blast radius when Blady talks to untrusted third parties:

- **Per-Mode Action Allowlists**: Task and Behavior modes enforce strict deny-by-default action allowlists at both prompt and execution time (blocking task creation/deletion, behavior changes, global memory edits, and contact search from external chats).
- **Universal Fail-Closed Watcher**: All external/side-effecting actions (`response`, `button_response`, `send_media`, and custom HTTP actions in non-command modes) pass through deterministic guardrails (rate limits, secret-leak checks, message bounds) and the LLM Watcher. Any error or non-`proceed` verdict blocks execution until explicitly released via `LET IT BE` (or `LET IT BE <id>`).
- **Network & Path Hardening**: Custom HTTP actions block cloud metadata endpoints and private/loopback networks by default (opt-in via `allow_private_networks` or `allowed_hosts`), escape URL parameters, cap responses at 64 KB, and frame responses as untrusted data. Behavior names and media extensions are sanitized against path traversal.
- **File Permissions & Logging**: Config, task/behavior state, and LLM logs are written with owner-only `0600` permissions, configured API keys are redacted from LLM logs, and LLM prompt logging can be disabled by setting `BLADY_LOG_LLM=0`.
- **Web Inspector & Config UI**: The built-in web UI binds to `127.0.0.1:8787` by default (disable with `BLADY_WEB_ADDR=off`), redacts configured API keys (write-only inputs), enforces same-origin + `X-Blady-UI` CSRF checks on all mutating endpoints, keeps Watcher rules read-only (per `DESIGN.md`), and supports token authentication via `BLADY_WEB_TOKEN` if exposed beyond localhost.

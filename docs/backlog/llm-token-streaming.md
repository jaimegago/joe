LLM token streaming across the adapter interface
Status: open
Priority: later

No LLM adapter streams tokens. The shared interface carries a single
whole-response method, `Chat` (`internal/llm/adapter.go`), and all three
adapters — the native `claude` and `gemini` clients and the generic
`openai-compat` client — implement only that: each returns once the provider's
full response has arrived.

Nothing in joe consumes token deltas today:

- `POST /api/v1/tasks/stream` emits one `step` frame per agentic-loop iteration
  and a terminal `final` frame, never token deltas
  (`internal/api/tasks_stream.go`, the `sseEventStep` / `sseEventFinal`
  constants).
- The web UI's stream client states that it receives no token-delta events
  (`ui/src/api/taskStream.ts`, header comment).
- Slack and the MCP server never reach the stream route.

Token streaming is therefore a change to the shared adapter interface and to
every adapter at once, not an `openai-compat` follow-up — which is where it was
filed until 2026-12-15 (`done/openai-compat-adapter.md`).

**Trigger.** A transport surface that renders incremental tokens. Until one
exists the work has no consumer, and the whole-response `Chat` is sufficient.

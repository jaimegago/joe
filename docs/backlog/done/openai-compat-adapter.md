Backlog — OpenAI-compatible adapter fast-follows
Status: done — no fast-follow remains open: embeddings capability negotiation is moot (the `Embed` method, the embeddings path and `embedding_model` were deleted with the knowledge store, D-0113); SSE streaming is refiled as the all-adapter item [`llm-token-streaming`](../llm-token-streaming.md); the Azure-style variant is obsolete under Azure OpenAI's v1 API; strict-server hardening was done by `openai-compat-strict-servers`. Disposed of by the joe-pm thread `openai-compat-retire`, archived 2026-12-15.
Priority: now

The generic `openai-compat` adapter (`internal/llm/openaicompat/`, D-0048) ships
non-streaming Chat against any OpenAI Chat Completions endpoint at a
configurable `base_url`, with an optional `OPENAI_API_KEY`.

**Live-verified (2026-06-27, session `openai-compat-adapter-01`).** The adapter is
now live-verified against Google's OpenAI-compatible endpoint
(`https://generativelanguage.googleapis.com/v1beta/openai`, model
`gemini-2.5-flash`) for both **chat** (non-empty content + non-zero token usage)
and **tool_calls** (a `get_weather` tool round-trips: the model emits a
`tool_calls` entry and the adapter parses it back into a `ToolCall` with the
expected name and decoded args). Verification has two layers: a key-gated live
integration test (`internal/llm/openaicompat/openaicompat_live_test.go`, skips
unless `OPENAI_API_KEY` is set) and a full-binary boot — `joe` started with
provider `openai-compat` + the Gemini compat `base_url` answered a chat request
through `POST /api/v1/tasks` end to end. Because the adapter reads its key solely
from `OPENAI_API_KEY`, driving it against Gemini means placing the Gemini key in
`OPENAI_API_KEY`; no Gemini-specific key reading was added to this code path.

## Disposition (2026-12-15)

Ruled in a design session on 2026-12-07: none of the three open fast-follows had
a consumer in joe, so the item is not `now` and nothing of it stays open here.

- **Embeddings capability negotiation — moot.** The `Embed` method, the
  embeddings path and `embedding_model` were deleted with the knowledge store
  (D-0113; `docs/reference/joe-architecture.md` § the LLM adapter states there
  is deliberately no `Embed` method). The bullet below describes code that no
  longer exists. The last residue in `internal/llm/openaicompat/` — a package
  comment naming `/v1/embeddings` and the `asAPIError` helper kept for the
  embeddings path — was removed by the same thread.
- **Streaming — refiled, not an openai-compat follow-up.** The adapter
  interface carries only a whole-response `Chat`, and neither native adapter
  streams either, so token streaming is a change to the shared interface across
  every adapter. Refiled at `later` as
  [`llm-token-streaming`](../llm-token-streaming.md).
- **Azure-style auth/url variant — obsolete.** Azure OpenAI's v1 GA API takes
  the standard OpenAI client shape: base URL
  `https://<resource>.openai.azure.com/openai/v1/`, the key as
  `Authorization: Bearer`, no `api-version`, the deployment name in `model` —
  the shape this adapter already sends. No live run against an Azure deployment
  backs that; none exists in this workstream. The Azure route
  `docs/reference/security-architecture-direction.md` names is API Management's
  OpenAI-compatible AI gateway, whose residual gap (configurable request
  headers) that doc already records.
- **Strict-server hardening — done** by `openai-compat-strict-servers`, as
  recorded below.

## The deferred list as it stood

The following were deliberately deferred and remained open until the
disposition above:

- **Streaming.** The adapter is non-streaming only: it POSTs `/v1/chat/completions`
  and reads a single JSON body. SSE token streaming (`stream: true`) is not
  implemented; the live agent loop consumes the full response. Add streaming when
  the transport surface needs incremental tokens from openai-compat endpoints.

- **Azure-style auth/url variant.** Only the plain OpenAI shape is supported:
  base URL + optional `Authorization: Bearer` header. Azure OpenAI uses a
  different URL layout (`/openai/deployments/{deployment}/chat/completions?api-version=...`)
  and an `api-key` header rather than a Bearer token. Supporting Azure (and
  similar gateway shapes) needs a per-endpoint auth/url strategy, not the single
  generic path shipped here.

- **Embeddings capability negotiation beyond a clear error.** `Embed` posts
  `/v1/embeddings` and returns a clear, actionable error when the endpoint does
  not support embeddings (404 / 501). It does not probe capabilities, fall back
  to an alternate embedding endpoint, or auto-disable embedding-backed features —
  the operator must point `embedding_model` at an embeddings-capable endpoint.
  Richer negotiation (capability discovery, graceful degradation) is deferred.

- **Hardening against stricter generic servers — done (thread
  `openai-compat-strict-servers`, 2026-10-11).** The emitted request shape was
  audited against the OpenAI-compatible servers of Ollama (`openai/openai.go`)
  and vLLM (`vllm/renderers/chat_utils.py`) by source; neither was runnable
  locally, so no live run backs it. One defect found and fixed: `content` was
  `omitempty`, so an empty tool result or empty user turn reached the wire with
  neither `content` nor `tool_calls`, which Ollama rejects (`invalid message
  content type: <nil>`); vLLM tolerates it. `content` is now always emitted — a
  string, or `null` on a tool-call-only assistant turn — pinned by
  `TestChat_ContentAlwaysEmitted`. Checked and left alone: `max_tokens` (both
  accept it; Ollama maps it to `num_predict`), `tools[].function.parameters`
  (always an object; the one array-typed property declares `items`), and the
  response shape (both return `arguments` as a JSON string, `content` null on
  tool-call turns decodes to empty).

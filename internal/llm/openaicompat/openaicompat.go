// Package openaicompat implements the llm.LLMAdapter interface against any
// server that speaks the OpenAI Chat Completions wire protocol — OpenAI
// itself, but also vLLM, llama.cpp, Ollama, LocalAI, text-generation-webui,
// and similar projects that expose /v1/chat/completions and /v1/embeddings.
//
// Unlike the native claude and gemini clients (each bound to a vendor SDK),
// this adapter is deliberately a small, dependency-free HTTP client. Two
// properties make hand-rolling the right call for a GENERIC endpoint:
//
//   - It emits max_tokens (not the newer max_completion_tokens). Generic
//     OpenAI-compatible servers overwhelmingly accept max_tokens; OpenAI's own
//     SDK now defaults to max_completion_tokens, which many compatible servers
//     reject. Owning the wire shape lets us pick the field that works broadly.
//   - The API key is OPTIONAL. Keyless local endpoints (llama.cpp, Ollama)
//     need an empty Authorization. The base URL, by contrast, is REQUIRED and
//     supplied via config (ModelConfig.BaseURL).
package openaicompat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jaimegago/joe/internal/env"
	"github.com/jaimegago/joe/internal/llm"
)

// defaultMaxTokens is used when a ChatRequest does not specify a limit.
const defaultMaxTokens = 4096

// Client implements llm.LLMAdapter against an OpenAI-compatible HTTP endpoint.
type Client struct {
	httpClient *http.Client
	baseURL    string // e.g. "http://localhost:11434/v1" — no trailing slash
	apiKey     string // OPTIONAL: empty is valid for keyless local endpoints
	model      string
}

// APIError carries a structured HTTP error from the compatible endpoint. It
// implements the APICode/APIMessage shape that internal/llm's instrumentation
// reads, so status codes surface in metrics exactly like the native clients.
type APIError struct {
	Code    int
	Message string
	Err     error
}

func (e *APIError) Error() string      { return e.Err.Error() }
func (e *APIError) Unwrap() error      { return e.Err }
func (e *APIError) APICode() int       { return e.Code }
func (e *APIError) APIMessage() string { return e.Message }

// NewClient builds a Client for the given model and base URL. The API key is
// read from OPENAI_API_KEY and is OPTIONAL (empty is permitted for keyless
// endpoints). The base URL is REQUIRED — callers (the factory) gate on its
// presence, and NewClient defends the invariant too.
func NewClient(model, baseURL string) (*Client, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return nil, fmt.Errorf("base_url is required for the openai-compat provider (set it in the model config)")
	}
	return &Client{
		httpClient: &http.Client{Timeout: 120 * time.Second},
		baseURL:    baseURL,
		apiKey:     os.Getenv(env.OpenAIAPIKey), // optional; empty is fine
		model:      model,
	}, nil
}

// --- wire types (OpenAI Chat Completions) ---

// chatMessage.Content is a pointer so it is always emitted: a string on every
// message, or null on an assistant turn that carries only tool calls. Omitting
// it is not portable — Ollama's /v1 rejects a message with neither content nor
// tool_calls ("invalid message content type: <nil>"), which an empty tool
// result or an empty user turn would otherwise produce.
type chatMessage struct {
	Role       string         `json:"role"`
	Content    *string        `json:"content"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
}

type wireToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function wireFunction `json:"function"`
}

type wireFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"` // JSON-encoded string per the OpenAI contract
}

type chatTool struct {
	Type     string           `json:"type"`
	Function chatToolFunction `json:"function"`
}

type chatToolFunction struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters"`
}

type chatRequest struct {
	Model     string        `json:"model"`
	Messages  []chatMessage `json:"messages"`
	Tools     []chatTool    `json:"tools,omitempty"`
	MaxTokens int           `json:"max_tokens,omitempty"`
}

type chatResponse struct {
	// Model is the model the server says generated the completion. The Chat
	// Completions shape carries it; a server that omits it decodes to "".
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content   string         `json:"content"`
			ToolCalls []wireToolCall `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
		// CompletionTokensDetails is optional in the Chat Completions shape.
		// A server that reasons reports how many of completion_tokens were
		// reasoning; one that does not omits the object or the field.
		CompletionTokensDetails *struct {
			ReasoningTokens *int `json:"reasoning_tokens"`
		} `json:"completion_tokens_details"`
	} `json:"usage"`
}

// Chat sends a non-streaming chat completion request and maps the response
// back into Joe's neutral ChatResponse shape.
func (c *Client) Chat(ctx context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	messages := make([]chatMessage, 0, len(req.Messages)+1)

	// The rendered system prompt becomes a leading system-role message. This
	// client has no caching contract, so the segments' stable/volatile marking
	// is ignored here — the seam carries structure, and an adapter that cannot
	// act on it is free to render and move on.
	if systemPrompt := req.System.String(); systemPrompt != "" {
		messages = append(messages, chatMessage{Role: "system", Content: &systemPrompt})
	}

	for _, msg := range req.Messages {
		switch {
		case msg.ToolResultID != "":
			// Tool-result inbound message → tool-role message.
			messages = append(messages, chatMessage{
				Role:       "tool",
				ToolCallID: msg.ToolResultID,
				Content:    textContent(msg.Content),
			})
		case msg.Role == "assistant":
			out := chatMessage{Role: "assistant", Content: textContent(msg.Content)}
			// Replay the assistant's prior tool calls so the server sees its
			// own history (required when a tool result follows).
			for _, tc := range msg.ToolCalls {
				argsJSON, err := json.Marshal(tc.Args)
				if err != nil {
					return nil, fmt.Errorf("failed to marshal tool call args for %q: %w", tc.Name, err)
				}
				out.ToolCalls = append(out.ToolCalls, wireToolCall{
					ID:       tc.ID,
					Type:     "function",
					Function: wireFunction{Name: tc.Name, Arguments: string(argsJSON)},
				})
			}
			if msg.Content == "" && len(out.ToolCalls) > 0 {
				out.Content = nil // tool-call-only turn: null, per the OpenAI contract
			}
			messages = append(messages, out)
		default:
			// "user" and any other role map to a user-role message.
			messages = append(messages, chatMessage{Role: "user", Content: textContent(msg.Content)})
		}
	}

	maxTokens := req.MaxTokens
	if maxTokens == 0 {
		maxTokens = defaultMaxTokens
	}

	body := chatRequest{
		Model:     c.model,
		Messages:  messages,
		MaxTokens: maxTokens,
	}

	for _, tool := range req.Tools {
		body.Tools = append(body.Tools, chatTool{
			Type: "function",
			Function: chatToolFunction{
				Name:        tool.Name,
				Description: tool.Description,
				Parameters:  convertParameters(tool.Parameters),
			},
		})
	}

	var parsed chatResponse
	if err := c.post(ctx, "/chat/completions", body, &parsed); err != nil {
		return nil, err
	}

	result := &llm.ChatResponse{
		// The server's statement, not c.model: see llm.ChatResponse.StatedModel.
		StatedModel: parsed.Model,
		Usage: llm.TokenUsage{
			InputTokens: parsed.Usage.PromptTokens,
			// completion_tokens already counts reasoning tokens, so nothing
			// is added to it.
			OutputTokens: parsed.Usage.CompletionTokens,
		},
	}
	if details := parsed.Usage.CompletionTokensDetails; details != nil {
		result.Usage.ThinkingTokens = details.ReasoningTokens
	}
	// A server that omits total_tokens, or sends zero, stated no total.
	if total := parsed.Usage.TotalTokens; total != 0 {
		result.Usage.ProviderTotalTokens = &total
	}

	if len(parsed.Choices) > 0 {
		choice := parsed.Choices[0].Message
		result.Content = choice.Content
		for _, tc := range choice.ToolCalls {
			args := make(map[string]any)
			if tc.Function.Arguments != "" {
				if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
					// Preserve the tool call even if args fail to parse, so the
					// loop knows the tool was called (mirrors the claude client).
					args = map[string]any{"_parse_error": err.Error()}
				}
			}
			result.ToolCalls = append(result.ToolCalls, llm.ToolCall{
				ID:   tc.ID,
				Name: tc.Function.Name,
				Args: args,
			})
		}
	}

	return result, nil
}

// textContent returns a pointer to s so the content field is emitted even when
// s is empty.
func textContent(s string) *string { return &s }

// --- shared HTTP plumbing ---

// post marshals body, POSTs it to baseURL+path, and decodes a successful
// response into out. Non-2xx responses become *APIError carrying the status
// code and the raw response body.
func (c *Client) post(ctx context.Context, path string, body any, out any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("failed to marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("failed to build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	// API key is optional: only send Authorization when one is configured.
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("openai-compat request to %s failed: %w", c.baseURL+path, err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(respBody))
		return &APIError{
			Code:    resp.StatusCode,
			Message: msg,
			Err:     fmt.Errorf("openai-compat endpoint returned %d: %s", resp.StatusCode, msg),
		}
	}

	if err := json.Unmarshal(respBody, out); err != nil {
		return fmt.Errorf("failed to decode openai-compat response: %w", err)
	}
	return nil
}

// convertParameters turns Joe's neutral ParameterSchema into a JSON-Schema
// object map, as the OpenAI tools[].function.parameters field expects.
func convertParameters(p llm.ParameterSchema) map[string]any {
	properties := make(map[string]any, len(p.Properties))
	for name, prop := range p.Properties {
		properties[name] = convertProperty(prop)
	}

	schemaType := p.Type
	if schemaType == "" {
		schemaType = "object"
	}
	schema := map[string]any{
		"type":       schemaType,
		"properties": properties,
	}
	if len(p.Required) > 0 {
		schema["required"] = p.Required
	}
	return schema
}

func convertProperty(prop llm.Property) map[string]any {
	out := map[string]any{"type": prop.Type}
	if prop.Description != "" {
		out["description"] = prop.Description
	}
	if prop.Type == "array" && prop.Items != nil {
		out["items"] = convertProperty(*prop.Items)
	}
	return out
}

// asAPIError is a tiny errors.As helper kept local so the embeddings path can
// inspect the status code without importing errors at every call site.
func asAPIError(err error, target **APIError) bool {
	for err != nil {
		if ae, ok := err.(*APIError); ok {
			*target = ae
			return true
		}
		type unwrapper interface{ Unwrap() error }
		u, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

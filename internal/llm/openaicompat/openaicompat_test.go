package openaicompat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jaimegago/joe/internal/llm"
)

// newTestClient builds a Client pointed at the given base URL with a fixed
// model and no API key (keyless), mirroring a local compatible endpoint.
func newTestClient(t *testing.T, baseURL string) *Client {
	t.Helper()
	c, err := NewClient("test-model", baseURL)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return c
}

// deref reads a captured message's content, treating null as empty.
func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func TestNewClient_RequiresBaseURL(t *testing.T) {
	if _, err := NewClient("m", ""); err == nil {
		t.Fatal("expected error when base_url is empty")
	}
	if _, err := NewClient("m", "  /  "); err == nil {
		t.Fatal("expected error when base_url trims to empty")
	}
}

// TestChat_RequestMapping asserts the outbound request shape: system prompt
// becomes a leading system message, roles map through, tool results become
// tool-role messages, tools serialize as function tools, and max_tokens is set.
func TestChat_RequestMapping(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-test")

	var captured chatRequest
	var authHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":5,"completion_tokens":7,"total_tokens":12}}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL+"/v1")
	req := llm.ChatRequest{
		System:    llm.StaticSystem("you are joe"),
		MaxTokens: 256,
		Messages: []llm.Message{
			{Role: "user", Content: "hello"},
			{Role: "assistant", Content: "calling tool", ToolCalls: []llm.ToolCall{
				{ID: "call_1", Name: "get_metrics", Args: map[string]any{"service": "api"}},
			}},
			{ToolResultID: "call_1", ToolName: "get_metrics", Content: "cpu=80%"},
		},
		Tools: []llm.ToolDefinition{
			{
				Name:        "get_metrics",
				Description: "fetch metrics",
				Parameters: llm.ParameterSchema{
					Type:       "object",
					Properties: map[string]llm.Property{"service": {Type: "string", Description: "svc name"}},
					Required:   []string{"service"},
				},
			},
		},
	}

	resp, err := c.Chat(context.Background(), req)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}

	// Optional key, when set, is sent as a Bearer token.
	if authHeader != "Bearer sk-test" {
		t.Errorf("Authorization = %q, want Bearer sk-test", authHeader)
	}

	if captured.Model != "test-model" {
		t.Errorf("model = %q, want test-model", captured.Model)
	}
	if captured.MaxTokens != 256 {
		t.Errorf("max_tokens = %d, want 256", captured.MaxTokens)
	}

	// system + user + assistant + tool = 4 messages, system leading.
	if len(captured.Messages) != 4 {
		t.Fatalf("got %d messages, want 4: %+v", len(captured.Messages), captured.Messages)
	}
	if captured.Messages[0].Role != "system" || deref(captured.Messages[0].Content) != "you are joe" {
		t.Errorf("message[0] = %+v, want leading system prompt", captured.Messages[0])
	}
	if captured.Messages[1].Role != "user" || deref(captured.Messages[1].Content) != "hello" {
		t.Errorf("message[1] = %+v, want user/hello", captured.Messages[1])
	}

	// Assistant message replays its tool call (outbound tool mapping).
	asst := captured.Messages[2]
	if asst.Role != "assistant" || len(asst.ToolCalls) != 1 {
		t.Fatalf("message[2] = %+v, want assistant with 1 tool call", asst)
	}
	if asst.ToolCalls[0].ID != "call_1" || asst.ToolCalls[0].Type != "function" || asst.ToolCalls[0].Function.Name != "get_metrics" {
		t.Errorf("assistant tool call = %+v", asst.ToolCalls[0])
	}
	if !strings.Contains(asst.ToolCalls[0].Function.Arguments, `"service":"api"`) {
		t.Errorf("assistant tool call args = %q, want JSON-encoded service=api", asst.ToolCalls[0].Function.Arguments)
	}

	// Tool result becomes a tool-role message referencing the call id.
	tool := captured.Messages[3]
	if tool.Role != "tool" || tool.ToolCallID != "call_1" || deref(tool.Content) != "cpu=80%" {
		t.Errorf("message[3] = %+v, want tool/call_1/cpu=80%%", tool)
	}

	// Tools serialize as type=function with JSON-schema parameters.
	if len(captured.Tools) != 1 {
		t.Fatalf("got %d tools, want 1", len(captured.Tools))
	}
	ft := captured.Tools[0]
	if ft.Type != "function" || ft.Function.Name != "get_metrics" || ft.Function.Description != "fetch metrics" {
		t.Errorf("tool = %+v", ft)
	}
	if ft.Function.Parameters["type"] != "object" {
		t.Errorf("tool parameters type = %v, want object", ft.Function.Parameters["type"])
	}
	props, ok := ft.Function.Parameters["properties"].(map[string]any)
	if !ok || props["service"] == nil {
		t.Errorf("tool parameters properties = %v, want service property", ft.Function.Parameters["properties"])
	}

	// Inbound response mapping.
	if resp.Content != "ok" {
		t.Errorf("content = %q, want ok", resp.Content)
	}
	if resp.Usage.InputTokens != 5 || resp.Usage.OutputTokens != 7 || resp.Usage.Total() != 12 {
		t.Errorf("usage = %+v, want 5/7/12", resp.Usage)
	}
}

// TestChat_NoKey_OmitsAuthHeader proves the key is optional: a keyless client
// sends no Authorization header (required for local keyless endpoints).
func TestChat_NoKey_OmitsAuthHeader(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")

	var hadAuth bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, hadAuth = r.Header["Authorization"]
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"hi"}}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL+"/v1")
	if _, err := c.Chat(context.Background(), llm.ChatRequest{Messages: []llm.Message{{Role: "user", Content: "x"}}}); err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if hadAuth {
		t.Error("Authorization header was sent for a keyless client; want none")
	}
}

// TestChat_ResponseToolCallMapping asserts inbound tool_calls parse into the
// neutral ToolCall shape with arguments decoded from the JSON string.
func TestChat_ResponseToolCallMapping(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"choices":[{"message":{"content":"","tool_calls":[
				{"id":"call_9","type":"function","function":{"name":"github_comment","arguments":"{\"pr_url\":\"https://x/1\",\"body\":\"y\"}"}}
			]}}],
			"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}
		}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL+"/v1")
	resp, err := c.Chat(context.Background(), llm.ChatRequest{Messages: []llm.Message{{Role: "user", Content: "go"}}})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if len(resp.ToolCalls) != 1 {
		t.Fatalf("got %d tool calls, want 1", len(resp.ToolCalls))
	}
	tc := resp.ToolCalls[0]
	if tc.ID != "call_9" || tc.Name != "github_comment" {
		t.Errorf("tool call id/name = %q/%q, want call_9/github_comment", tc.ID, tc.Name)
	}
	if tc.Args["pr_url"] != "https://x/1" || tc.Args["body"] != "y" {
		t.Errorf("tool call args = %+v, want pr_url=https://x/1 body=y", tc.Args)
	}
}

func TestChat_ErrorStatus_CarriesCode(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"bad key"}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL+"/v1")
	_, err := c.Chat(context.Background(), llm.ChatRequest{Messages: []llm.Message{{Role: "user", Content: "x"}}})
	if err == nil {
		t.Fatal("expected error on 401")
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.APICode() != http.StatusUnauthorized {
		t.Fatalf("expected APIError with code 401, got %T: %v", err, err)
	}
}

// The OpenAI-compatible wire declares no cache accounting, so both counts are
// absent — never a defaulted zero.
func TestChat_CacheCountsUnreported(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL+"/v1")
	resp, err := c.Chat(context.Background(), llm.ChatRequest{Messages: []llm.Message{{Role: "user", Content: "go"}}})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Usage.CacheReadTokens != nil || resp.Usage.CacheWriteTokens != nil {
		t.Errorf("cache counts = %v/%v, want both nil", resp.Usage.CacheReadTokens, resp.Usage.CacheWriteTokens)
	}
}

// TestChat_ContentAlwaysEmitted pins the content field on the wire. Ollama's
// /v1 rejects a message carrying neither content nor tool_calls ("invalid
// message content type: <nil>"), so an empty tool result or an empty user turn
// must still send "content":"" rather than omit the key. An assistant turn that
// carries only tool calls sends "content":null, the OpenAI contract's form.
func TestChat_ContentAlwaysEmitted(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")

	var raw struct {
		Messages []map[string]json.RawMessage `json:"messages"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL+"/v1")
	_, err := c.Chat(context.Background(), llm.ChatRequest{Messages: []llm.Message{
		{Role: "user", Content: ""},
		{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "call_1", Name: "run", Args: map[string]any{}}}},
		{ToolResultID: "call_1", ToolName: "run", Content: ""},
		{Role: "assistant", Content: "checking", ToolCalls: []llm.ToolCall{{ID: "call_2", Name: "run", Args: map[string]any{}}}},
		{ToolResultID: "call_2", ToolName: "run", Content: "done"},
		{Role: "assistant", Content: ""},
	}})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}

	want := []string{`""`, `null`, `""`, `"checking"`, `"done"`, `""`}
	if len(raw.Messages) != len(want) {
		t.Fatalf("got %d messages, want %d", len(raw.Messages), len(want))
	}
	for i, w := range want {
		got, ok := raw.Messages[i]["content"]
		if !ok {
			t.Errorf("message[%d] (%s) omits content; want %s", i, raw.Messages[i]["role"], w)
			continue
		}
		if string(got) != w {
			t.Errorf("message[%d] (%s) content = %s, want %s", i, raw.Messages[i]["role"], got, w)
		}
	}
}

// The stated model is the completion's own `model`, verbatim, and never the
// model the client was configured to ask for (D-0173). A server that omits the
// field yields "", not the configured id.
func TestChat_StatedModel(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")

	tests := []struct {
		name string
		body string
		want string
	}{
		{
			name: "the server names another model than the one requested",
			body: `{"model":"some-other-model-001","choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}}`,
			want: "some-other-model-001",
		},
		{
			name: "the server names no model",
			body: `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}}`,
			want: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()

			// newTestClient asks for "test-model".
			c := newTestClient(t, srv.URL+"/v1")
			resp, err := c.Chat(context.Background(), llm.ChatRequest{Messages: []llm.Message{{Role: "user", Content: "go"}}})
			if err != nil {
				t.Fatalf("Chat: %v", err)
			}
			if resp.StatedModel != tt.want {
				t.Errorf("StatedModel = %q, want %q", resp.StatedModel, tt.want)
			}
		})
	}
}

// usageFor runs one Chat against a server answering with the given usage
// object and returns the mapped usage.
func usageFor(t *testing.T, usage string) llm.TokenUsage {
	t.Helper()
	t.Setenv("OPENAI_API_KEY", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}],"usage":` + usage + `}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL+"/v1")
	resp, err := c.Chat(context.Background(), llm.ChatRequest{Messages: []llm.Message{{Role: "user", Content: "go"}}})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	return resp.Usage
}

// completion_tokens already counts reasoning tokens, so output is the server's
// figure unchanged and completion_tokens_details.reasoning_tokens is the
// thinking count inside it — a reported zero included.
func TestChat_ReasoningTokensReported(t *testing.T) {
	for _, reasoning := range []int{0, 192} {
		u := usageFor(t, fmt.Sprintf(`{"prompt_tokens":30,"completion_tokens":250,"total_tokens":280,"completion_tokens_details":{"reasoning_tokens":%d}}`, reasoning))
		if u.InputTokens != 30 || u.OutputTokens != 250 {
			t.Errorf("reasoning=%d: input/output = %d/%d, want 30/250 unchanged", reasoning, u.InputTokens, u.OutputTokens)
		}
		if u.ThinkingTokens == nil || *u.ThinkingTokens != reasoning {
			t.Errorf("reasoning=%d: ThinkingTokens = %v, want %d", reasoning, u.ThinkingTokens, reasoning)
		}
		if got := u.Total(); got != 280 {
			t.Errorf("reasoning=%d: Total() = %d, want 280", reasoning, got)
		}
		if _, disagrees := u.ProviderTotalDisagreement(); disagrees {
			t.Errorf("reasoning=%d: the stated total 280 equals input plus output; no disagreement expected", reasoning)
		}
	}
}

// A server that reports no reasoning breakdown leaves the count nil —
// unreported, never a defaulted zero.
func TestChat_ReasoningTokensUnreported(t *testing.T) {
	for name, usage := range map[string]string{
		"no details object":       `{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}`,
		"details without a count": `{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7,"completion_tokens_details":{}}`,
	} {
		u := usageFor(t, usage)
		if u.ThinkingTokens != nil {
			t.Errorf("%s: ThinkingTokens = %d, want nil", name, *u.ThinkingTokens)
		}
		if u.OutputTokens != 4 {
			t.Errorf("%s: OutputTokens = %d, want 4", name, u.OutputTokens)
		}
	}
}

// The server's total_tokens is kept as evidence and moves nothing: Joe's total
// is input plus output whatever the server states, and a server that states
// none leaves the evidence nil.
func TestChat_StatedTotalIsEvidenceOnly(t *testing.T) {
	disagreeing := usageFor(t, `{"prompt_tokens":3,"completion_tokens":4,"total_tokens":20}`)
	if got := disagreeing.Total(); got != 7 {
		t.Errorf("Total() = %d, want 7 (input plus output wins over the stated 20)", got)
	}
	if stated, disagrees := disagreeing.ProviderTotalDisagreement(); !disagrees || stated != 20 {
		t.Errorf("ProviderTotalDisagreement() = (%d, %v), want (20, true)", stated, disagrees)
	}

	unstated := usageFor(t, `{"prompt_tokens":3,"completion_tokens":4}`)
	if unstated.ProviderTotalTokens != nil {
		t.Errorf("ProviderTotalTokens = %d, want nil when the server states no total", *unstated.ProviderTotalTokens)
	}
	if got := unstated.Total(); got != 7 {
		t.Errorf("Total() = %d, want 7", got)
	}
}

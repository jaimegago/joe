package llm

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"testing"
)

// mockLLMForInstrumentation is a mock LLM for testing instrumentation
type mockLLMForInstrumentation struct {
	shouldError bool
	response    *ChatResponse
}

func (m *mockLLMForInstrumentation) Chat(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	if m.shouldError {
		return nil, errors.New("mock error")
	}
	return m.response, nil
}

func TestNewInstrumentedAdapter(t *testing.T) {
	mock := &mockLLMForInstrumentation{}
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	instrumented := NewInstrumentedAdapter(mock, logger, "test-provider", "test-model")

	if instrumented == nil {
		t.Fatal("NewInstrumentedAdapter returned nil")
	}
	if instrumented.adapter != mock {
		t.Error("Adapter not properly wrapped")
	}
	if instrumented.logger != logger {
		t.Error("Logger not properly set")
	}
}

func TestInstrumentedAdapter_Chat_Success(t *testing.T) {
	mockResponse := &ChatResponse{
		Content: "test response",
		Usage: TokenUsage{
			InputTokens:  10,
			OutputTokens: 20,
		},
	}

	mock := &mockLLMForInstrumentation{
		shouldError: false,
		response:    mockResponse,
	}

	instrumented := NewInstrumentedAdapter(mock, nil, "test-provider", "test-model")
	ctx := context.Background()
	req := ChatRequest{
		Messages: []Message{{Role: "user", Content: "test"}},
	}

	resp, err := instrumented.Chat(ctx, req)

	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}
	if resp.Content != mockResponse.Content {
		t.Errorf("Expected content %q, got %q", mockResponse.Content, resp.Content)
	}

	stats := instrumented.GetStats()
	if stats.TotalCalls != 1 {
		t.Errorf("Expected 1 call, got %d", stats.TotalCalls)
	}
	if stats.TotalErrors != 0 {
		t.Errorf("Expected 0 errors, got %d", stats.TotalErrors)
	}
	if stats.TotalInputTokens != 10 {
		t.Errorf("Expected 10 input tokens, got %d", stats.TotalInputTokens)
	}
	if stats.TotalOutputTokens != 20 {
		t.Errorf("Expected 20 output tokens, got %d", stats.TotalOutputTokens)
	}
	if stats.TotalTokens != 30 {
		t.Errorf("Expected 30 total tokens, got %d", stats.TotalTokens)
	}
}

func TestInstrumentedAdapter_Chat_Error(t *testing.T) {
	mock := &mockLLMForInstrumentation{
		shouldError: true,
	}

	instrumented := NewInstrumentedAdapter(mock, nil, "test-provider", "test-model")
	ctx := context.Background()
	req := ChatRequest{
		Messages: []Message{{Role: "user", Content: "test"}},
	}

	_, err := instrumented.Chat(ctx, req)

	if err == nil {
		t.Fatal("Expected error, got nil")
	}

	stats := instrumented.GetStats()
	if stats.TotalCalls != 1 {
		t.Errorf("Expected 1 call, got %d", stats.TotalCalls)
	}
	if stats.TotalErrors != 1 {
		t.Errorf("Expected 1 error, got %d", stats.TotalErrors)
	}
}

func TestInstrumentedAdapter_MultipleCalls(t *testing.T) {
	mockResponse := &ChatResponse{
		Content: "test response",
		Usage: TokenUsage{
			InputTokens:  5,
			OutputTokens: 10,
		},
	}

	mock := &mockLLMForInstrumentation{
		response: mockResponse,
	}

	instrumented := NewInstrumentedAdapter(mock, nil, "test-provider", "test-model")
	ctx := context.Background()
	req := ChatRequest{
		Messages: []Message{{Role: "user", Content: "test"}},
	}

	// Make 3 successful calls
	for i := 0; i < 3; i++ {
		_, err := instrumented.Chat(ctx, req)
		if err != nil {
			t.Fatalf("Call %d failed: %v", i+1, err)
		}
	}

	stats := instrumented.GetStats()
	if stats.TotalCalls != 3 {
		t.Errorf("Expected 3 calls, got %d", stats.TotalCalls)
	}
	if stats.TotalInputTokens != 15 { // 5 * 3
		t.Errorf("Expected 15 input tokens, got %d", stats.TotalInputTokens)
	}
	if stats.TotalOutputTokens != 30 { // 10 * 3
		t.Errorf("Expected 30 output tokens, got %d", stats.TotalOutputTokens)
	}
}

// mockAPIDetailedError implements APIErrorDetails for testing the api error branch in Chat
type mockAPIDetailedError struct {
	code    int
	message string
}

func (e *mockAPIDetailedError) Error() string      { return e.message }
func (e *mockAPIDetailedError) APICode() int       { return e.code }
func (e *mockAPIDetailedError) APIMessage() string { return e.message }

// mockLLMReturnsAPIError always returns a specific error for all methods
type mockLLMReturnsAPIError struct {
	err error
}

func (m *mockLLMReturnsAPIError) Chat(_ context.Context, _ ChatRequest) (*ChatResponse, error) {
	return nil, m.err
}

func TestInstrumentedAdapter_Chat_WithAPIErrorDetails(t *testing.T) {
	apiErr := &mockAPIDetailedError{code: 401, message: "unauthorized"}
	mock := &mockLLMReturnsAPIError{err: apiErr}

	instrumented := NewInstrumentedAdapter(mock, nil, "test-provider", "test-model")
	ctx := context.Background()
	req := ChatRequest{Messages: []Message{{Role: "user", Content: "test"}}}

	_, err := instrumented.Chat(ctx, req)
	if err == nil {
		t.Fatal("Expected error, got nil")
	}

	stats := instrumented.GetStats()
	if stats.TotalCalls != 1 {
		t.Errorf("Expected 1 call, got %d", stats.TotalCalls)
	}
	if stats.TotalErrors != 1 {
		t.Errorf("Expected 1 error, got %d", stats.TotalErrors)
	}
}

func TestNewInstrumentedAdapter_WithLogger(t *testing.T) {
	mock := &mockLLMForInstrumentation{}
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	instrumented := NewInstrumentedAdapter(mock, logger, "test-provider", "test-model")
	if instrumented == nil {
		t.Fatal("Expected non-nil adapter")
	}
	if instrumented.provider != "test-provider" {
		t.Errorf("provider = %q, want %q", instrumented.provider, "test-provider")
	}
	if instrumented.model != "test-model" {
		t.Errorf("model = %q, want %q", instrumented.model, "test-model")
	}
}

// A provider's stated total that disagrees with input plus output is logged
// with the gap. One that agrees, and a provider that states none, log nothing.
// In every case the adapter's own total stays input plus output.
func TestInstrumentedAdapter_ProviderTotalDisagreement(t *testing.T) {
	total := func(n int) *int { return &n }
	tests := []struct {
		name     string
		usage    TokenUsage
		wantLogs []string
	}{
		{
			name:     "stated total above input plus output",
			usage:    TokenUsage{InputTokens: 100, OutputTokens: 40, ProviderTotalTokens: total(190)},
			wantLogs: []string{"llm_provider_total_disagreement", "joe_total_tokens=140", "provider_total_tokens=190", "uncounted_tokens=50", "provider=test-provider", "model=test-model"},
		},
		{
			name:     "stated total below input plus output",
			usage:    TokenUsage{InputTokens: 100, OutputTokens: 40, ProviderTotalTokens: total(120)},
			wantLogs: []string{"llm_provider_total_disagreement", "uncounted_tokens=-20"},
		},
		{name: "stated total agrees", usage: TokenUsage{InputTokens: 100, OutputTokens: 40, ProviderTotalTokens: total(140)}},
		{name: "no stated total", usage: TokenUsage{InputTokens: 100, OutputTokens: 40}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, nil))
			mock := &mockLLMForInstrumentation{response: &ChatResponse{Content: "ok", Usage: tt.usage}}
			instrumented := NewInstrumentedAdapter(mock, logger, "test-provider", "test-model")

			resp, err := instrumented.Chat(context.Background(), ChatRequest{})
			if err != nil {
				t.Fatalf("Chat: %v", err)
			}
			if got := resp.Usage.Total(); got != 140 {
				t.Errorf("Total() = %d, want 140: the stated total must not be absorbed", got)
			}
			if stats := instrumented.GetStats(); stats.TotalTokens != 140 {
				t.Errorf("stats total = %d, want 140", stats.TotalTokens)
			}
			out := logs.String()
			if len(tt.wantLogs) == 0 && strings.Contains(out, "llm_provider_total_disagreement") {
				t.Errorf("logged a disagreement where there is none: %s", out)
			}
			for _, want := range tt.wantLogs {
				if !strings.Contains(out, want) {
					t.Errorf("log does not carry %q: %s", want, out)
				}
			}
		})
	}
}

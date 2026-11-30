package gemini

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/jaimegago/joe/internal/llm"
	"google.golang.org/genai"
)

// mockRoundTripper intercepts HTTP requests and returns a pre-configured response.
type mockRoundTripper struct {
	body       string
	statusCode int
}

func (m *mockRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: m.statusCode,
		Body:       io.NopCloser(strings.NewReader(m.body)),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Request:    req,
	}, nil
}

// newMockGeminiClient builds a Client backed by a mock HTTP transport.
func newMockGeminiClient(t *testing.T, body string, statusCode int) *Client {
	t.Helper()
	transport := &mockRoundTripper{body: body, statusCode: statusCode}
	httpClient := &http.Client{Transport: transport}

	ctx := context.Background()
	gClient, err := genai.NewClient(ctx, &genai.ClientConfig{
		APIKey:     "fake-key",
		Backend:    genai.BackendGeminiAPI,
		HTTPClient: httpClient,
	})
	if err != nil {
		t.Fatalf("Failed to create mock Gemini client: %v", err)
	}
	return &Client{client: gClient, model: DefaultModel}
}

// The non-streaming generateContent endpoint returns a single JSON object.
// The previous SDK drove the streaming endpoint, whose body is a JSON array of
// chunks; this fixture changed shape with the endpoint, not with the assertion.
const geminiTextResponse = `{
	"candidates":[{
		"content":{"parts":[{"text":"Hello from Gemini!"}],"role":"model"},
		"finishReason":"STOP","index":0
	}],
	"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"totalTokenCount":15}
}`

func TestNewClient(t *testing.T) {
	tests := []struct {
		name      string
		model     string
		geminiKey string
		googleKey string
		wantErr   bool
		wantModel string
	}{
		{
			name:      "creates client with GEMINI_API_KEY",
			model:     "gemini-2.0-flash-exp",
			geminiKey: "test-gemini-api-key-1234567890",
			wantErr:   false,
			wantModel: "gemini-2.0-flash-exp",
		},
		{
			name:      "creates client with GOOGLE_API_KEY fallback",
			model:     "gemini-2.0-flash-exp",
			googleKey: "test-google-api-key-1234567890",
			wantErr:   false,
			wantModel: "gemini-2.0-flash-exp",
		},
		{
			name:      "uses default model when empty",
			model:     "",
			geminiKey: "test-gemini-api-key-1234567890",
			wantErr:   false,
			wantModel: DefaultModel,
		},
		{
			name:    "returns error when no API key",
			model:   "gemini-2.0-flash-exp",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Clean environment
			os.Unsetenv("GEMINI_API_KEY")
			os.Unsetenv("GOOGLE_API_KEY")

			// Set up environment
			if tt.geminiKey != "" {
				os.Setenv("GEMINI_API_KEY", tt.geminiKey)
				defer os.Unsetenv("GEMINI_API_KEY")
			}
			if tt.googleKey != "" {
				os.Setenv("GOOGLE_API_KEY", tt.googleKey)
				defer os.Unsetenv("GOOGLE_API_KEY")
			}

			ctx := context.Background()
			client, err := NewClient(ctx, tt.model)

			if (err != nil) != tt.wantErr {
				t.Errorf("NewClient() error = %v, wantErr %v", err, tt.wantErr)
				return
			}

			if !tt.wantErr {
				if client == nil {
					t.Error("NewClient() returned nil client")
					return
				}
				if client.model != tt.wantModel {
					t.Errorf("NewClient() model = %v, want %v", client.model, tt.wantModel)
				}
				// Clean up
				client.Close()
			}
		})
	}
}

func TestConvertToolDefinition(t *testing.T) {
	// Set up a client for testing
	os.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	defer os.Unsetenv("GEMINI_API_KEY")

	ctx := context.Background()
	client, err := NewClient(ctx, "")
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	defer client.Close()

	tests := []struct {
		name string
		tool llm.ToolDefinition
	}{
		{
			name: "converts simple tool",
			tool: llm.ToolDefinition{
				Name:        "echo",
				Description: "Echoes back the input",
				Parameters: llm.ParameterSchema{
					Type: "object",
					Properties: map[string]llm.Property{
						"message": {
							Type:        "string",
							Description: "Message to echo",
						},
					},
					Required: []string{"message"},
				},
			},
		},
		{
			name: "converts tool with multiple parameters",
			tool: llm.ToolDefinition{
				Name:        "calculate",
				Description: "Performs calculation",
				Parameters: llm.ParameterSchema{
					Type: "object",
					Properties: map[string]llm.Property{
						"operation": {
							Type:        "string",
							Description: "Operation to perform",
						},
						"x": {
							Type:        "number",
							Description: "First operand",
						},
						"y": {
							Type:        "number",
							Description: "Second operand",
						},
					},
					Required: []string{"operation", "x", "y"},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := client.convertToolDefinition(tt.tool)
			if err != nil {
				t.Fatalf("convertToolDefinition() unexpected error: %v", err)
			}

			// Verify the tool was created
			if result == nil {
				t.Fatal("convertToolDefinition() returned nil")
			}

			if len(result.FunctionDeclarations) == 0 {
				t.Fatal("convertToolDefinition() returned no function declarations")
			}

			funcDecl := result.FunctionDeclarations[0]
			if funcDecl.Name != tt.tool.Name {
				t.Errorf("Function name = %v, want %v", funcDecl.Name, tt.tool.Name)
			}

			if funcDecl.Description != tt.tool.Description {
				t.Errorf("Function description = %v, want %v", funcDecl.Description, tt.tool.Description)
			}

			if funcDecl.Parameters == nil {
				t.Error("Function parameters is nil")
			}
		})
	}
}

func TestClose(t *testing.T) {
	os.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	defer os.Unsetenv("GEMINI_API_KEY")

	ctx := context.Background()
	client, err := NewClient(ctx, "")
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}

	// Test that Close doesn't error
	if err := client.Close(); err != nil {
		t.Errorf("Close() returned error: %v", err)
	}
}

func TestNewClient_ShortKey(t *testing.T) {
	os.Unsetenv("GEMINI_API_KEY")
	os.Unsetenv("GOOGLE_API_KEY")
	os.Setenv("GEMINI_API_KEY", "short")
	defer os.Unsetenv("GEMINI_API_KEY")

	ctx := context.Background()
	_, err := NewClient(ctx, "")
	if err == nil {
		t.Fatal("Expected error for short API key")
	}
	if !strings.Contains(err.Error(), "invalid") {
		t.Errorf("Expected 'invalid' in error message, got: %s", err.Error())
	}
}

func TestAPIError_Methods(t *testing.T) {
	underlying := errors.New("underlying error")
	apiErr := &APIError{
		Code:    403,
		Message: "forbidden",
		Err:     underlying,
	}

	if apiErr.Error() != "underlying error" {
		t.Errorf("Error() = %q, want %q", apiErr.Error(), "underlying error")
	}
	if apiErr.APICode() != 403 {
		t.Errorf("APICode() = %d, want 403", apiErr.APICode())
	}
	if apiErr.APIMessage() != "forbidden" {
		t.Errorf("APIMessage() = %q, want %q", apiErr.APIMessage(), "forbidden")
	}
	if !errors.Is(apiErr.Unwrap(), underlying) {
		t.Error("Unwrap() should return the underlying error")
	}
}

func TestConvertToolDefinition_AllTypes(t *testing.T) {
	os.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	defer os.Unsetenv("GEMINI_API_KEY")

	ctx := context.Background()
	client, _ := NewClient(ctx, "")
	defer client.Close()

	tests := []struct {
		name     string
		propType string
	}{
		{"integer type", "integer"},
		{"boolean type", "boolean"},
		{"object type", "object"},
		{"unknown type", "unknown_xyz"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tool := llm.ToolDefinition{
				Name:        "test_tool",
				Description: "Test tool",
				Parameters: llm.ParameterSchema{
					Type: "object",
					Properties: map[string]llm.Property{
						"param": {Type: tt.propType, Description: "Test param"},
					},
				},
			}
			result, err := client.convertToolDefinition(tool)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if result == nil {
				t.Fatal("Expected non-nil tool definition")
			}
		})
	}
}

// TestConvertToolDefinition_ArrayWithoutItems verifies that the converter
// returns a clear, actionable error instead of silently producing an invalid
// schema that Gemini would reject with an opaque 400.
func TestConvertToolDefinition_ArrayWithoutItems(t *testing.T) {
	os.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	defer os.Unsetenv("GEMINI_API_KEY")

	ctx := context.Background()
	client, _ := NewClient(ctx, "")
	defer client.Close()

	tool := llm.ToolDefinition{
		Name:        "port_scan",
		Description: "Scan ports",
		Parameters: llm.ParameterSchema{
			Type: "object",
			Properties: map[string]llm.Property{
				"host":  {Type: "string", Description: "Host to scan."},
				"ports": {Type: "array", Description: "Port numbers."}, // missing Items
			},
			Required: []string{"host", "ports"},
		},
	}

	_, err := client.convertToolDefinition(tool)
	if err == nil {
		t.Fatal("expected error for array property without Items, got nil")
	}
	if !strings.Contains(err.Error(), "ports") {
		t.Errorf("error should mention the offending parameter name, got: %s", err.Error())
	}
	if !strings.Contains(err.Error(), "Items") {
		t.Errorf("error should mention 'Items' to guide the fix, got: %s", err.Error())
	}
}

func TestConvertToolDefinition_ArrayWithItems(t *testing.T) {
	os.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	defer os.Unsetenv("GEMINI_API_KEY")

	ctx := context.Background()
	client, _ := NewClient(ctx, "")
	defer client.Close()

	tool := llm.ToolDefinition{
		Name:        "list_items",
		Description: "Lists items",
		Parameters: llm.ParameterSchema{
			Type: "object",
			Properties: map[string]llm.Property{
				"items": {
					Type:        "array",
					Description: "list of items",
					Items:       &llm.Property{Type: "string", Description: "an item"},
				},
			},
		},
	}

	result, err := client.convertToolDefinition(tool)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result == nil {
		t.Fatal("Expected non-nil tool definition")
	}
	if len(result.FunctionDeclarations) == 0 {
		t.Fatal("Expected at least one function declaration")
	}
	params := result.FunctionDeclarations[0].Parameters
	if params == nil {
		t.Fatal("Parameters should not be nil")
	}
	itemsProp, ok := params.Properties["items"]
	if !ok {
		t.Fatal("Expected 'items' property")
	}
	if itemsProp.Items == nil {
		t.Error("Expected Items schema for array type")
	}
}

func TestConvertToolDefinition_EmptyDescriptions(t *testing.T) {
	os.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	defer os.Unsetenv("GEMINI_API_KEY")

	ctx := context.Background()
	client, _ := NewClient(ctx, "")
	defer client.Close()

	tool := llm.ToolDefinition{
		Name:        "my_tool",
		Description: "", // should default to tool name
		Parameters: llm.ParameterSchema{
			Type: "object",
			Properties: map[string]llm.Property{
				"param": {Type: "string", Description: ""}, // should default to param name
			},
		},
	}

	result, err := client.convertToolDefinition(tool)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result == nil {
		t.Fatal("Expected non-nil tool definition")
	}
	if result.FunctionDeclarations[0].Description != "my_tool" {
		t.Errorf("Description = %q, want %q", result.FunctionDeclarations[0].Description, "my_tool")
	}
}

func TestConvertToolDefinition_ArrayWithItemsAllTypes(t *testing.T) {
	os.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	defer os.Unsetenv("GEMINI_API_KEY")

	ctx := context.Background()
	client, _ := NewClient(ctx, "")
	defer client.Close()

	itemTypes := []string{"number", "integer", "boolean", "object"}
	for _, itemType := range itemTypes {
		t.Run("items_type_"+itemType, func(t *testing.T) {
			tool := llm.ToolDefinition{
				Name:        "tool",
				Description: "a tool",
				Parameters: llm.ParameterSchema{
					Type: "object",
					Properties: map[string]llm.Property{
						"list": {
							Type:  "array",
							Items: &llm.Property{Type: itemType},
						},
					},
				},
			}
			result, err := client.convertToolDefinition(tool)
			if err != nil {
				t.Fatalf("unexpected error for item type %q: %v", itemType, err)
			}
			if result == nil {
				t.Fatalf("Expected non-nil result for item type %q", itemType)
			}
		})
	}
}

func TestConvertResponse_WithText(t *testing.T) {
	os.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	defer os.Unsetenv("GEMINI_API_KEY")

	ctx := context.Background()
	client, _ := NewClient(ctx, "")
	defer client.Close()

	resp := &genai.GenerateContentResponse{
		Candidates: []*genai.Candidate{
			{
				Content: &genai.Content{
					Parts: []*genai.Part{{Text: "Hello from Gemini!"}},
					Role:  genai.RoleModel,
				},
			},
		},
		UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
			PromptTokenCount:     10,
			CandidatesTokenCount: 5,
			TotalTokenCount:      15,
		},
	}

	result := client.convertResponse(resp)

	if result.Content != "Hello from Gemini!" {
		t.Errorf("Content = %q, want %q", result.Content, "Hello from Gemini!")
	}
	if result.Usage.InputTokens != 10 {
		t.Errorf("InputTokens = %d, want 10", result.Usage.InputTokens)
	}
	if result.Usage.OutputTokens != 5 {
		t.Errorf("OutputTokens = %d, want 5", result.Usage.OutputTokens)
	}
	if got := result.Usage.Total(); got != 15 {
		t.Errorf("Total() = %d, want 15", got)
	}
	if result.Usage.ProviderTotalTokens == nil || *result.Usage.ProviderTotalTokens != 15 {
		t.Errorf("ProviderTotalTokens = %v, want the stated 15", result.Usage.ProviderTotalTokens)
	}
}

func TestConvertResponse_WithFunctionCall(t *testing.T) {
	os.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	defer os.Unsetenv("GEMINI_API_KEY")

	ctx := context.Background()
	client, _ := NewClient(ctx, "")
	defer client.Close()

	resp := &genai.GenerateContentResponse{
		Candidates: []*genai.Candidate{
			{
				Content: &genai.Content{
					Parts: []*genai.Part{
						{FunctionCall: &genai.FunctionCall{
							Name: "echo",
							Args: map[string]any{"message": "hello"},
						}},
					},
					Role: genai.RoleModel,
				},
			},
		},
	}

	result := client.convertResponse(resp)

	if len(result.ToolCalls) != 1 {
		t.Fatalf("Expected 1 tool call, got %d", len(result.ToolCalls))
	}
	if result.ToolCalls[0].Name != "echo" {
		t.Errorf("ToolCall name = %q, want %q", result.ToolCalls[0].Name, "echo")
	}
	if result.ToolCalls[0].Args["message"] != "hello" {
		t.Errorf("ToolCall arg = %v, want %q", result.ToolCalls[0].Args["message"], "hello")
	}
}

func TestConvertResponse_NilUsageMetadata(t *testing.T) {
	os.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	defer os.Unsetenv("GEMINI_API_KEY")

	ctx := context.Background()
	client, _ := NewClient(ctx, "")
	defer client.Close()

	resp := &genai.GenerateContentResponse{
		Candidates: []*genai.Candidate{
			{
				Content: &genai.Content{
					Parts: []*genai.Part{{Text: "response"}},
					Role:  genai.RoleModel,
				},
			},
		},
		UsageMetadata: nil,
	}

	result := client.convertResponse(resp)

	if result.Usage.InputTokens != 0 {
		t.Errorf("Expected 0 input tokens with nil usage, got %d", result.Usage.InputTokens)
	}
}

func TestConvertResponse_NilCandidateContent(t *testing.T) {
	os.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	defer os.Unsetenv("GEMINI_API_KEY")

	ctx := context.Background()
	client, _ := NewClient(ctx, "")
	defer client.Close()

	resp := &genai.GenerateContentResponse{
		Candidates: []*genai.Candidate{
			{Content: nil},
		},
	}

	result := client.convertResponse(resp)

	if result.Content != "" {
		t.Errorf("Expected empty content with nil candidate content, got %q", result.Content)
	}
}

func TestEnhanceErrorWithDebug_NonGoogleError(t *testing.T) {
	os.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	defer os.Unsetenv("GEMINI_API_KEY")

	ctx := context.Background()
	client, _ := NewClient(ctx, "")
	defer client.Close()

	err := client.enhanceErrorWithDebug(ctx, errors.New("some unknown error"), "debug info")
	if err == nil {
		t.Fatal("Expected error, got nil")
	}
	if !strings.Contains(err.Error(), "gemini API call failed") {
		t.Errorf("Expected 'gemini API call failed' in error, got: %s", err.Error())
	}
}

func TestEnhanceErrorWithDebug_GoogleAPI403(t *testing.T) {
	os.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	defer os.Unsetenv("GEMINI_API_KEY")

	ctx := context.Background()
	client, _ := NewClient(ctx, "")
	defer client.Close()

	apiErr := genai.APIError{Code: 403, Message: "permission denied"}
	err := client.enhanceErrorWithDebug(ctx, apiErr, "debug info")

	var enhanced *APIError
	if !errors.As(err, &enhanced) {
		t.Fatalf("Expected *APIError, got %T", err)
	}
	if enhanced.Code != 403 {
		t.Errorf("Code = %d, want 403", enhanced.Code)
	}
}

func TestEnhanceErrorWithDebug_GoogleAPI429(t *testing.T) {
	os.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	defer os.Unsetenv("GEMINI_API_KEY")

	ctx := context.Background()
	client, _ := NewClient(ctx, "")
	defer client.Close()

	apiErr := genai.APIError{Code: 429, Message: "quota exceeded"}
	err := client.enhanceErrorWithDebug(ctx, apiErr, "debug info")

	var enhanced *APIError
	if !errors.As(err, &enhanced) {
		t.Fatalf("Expected *APIError, got %T", err)
	}
	if enhanced.Code != 429 {
		t.Errorf("Code = %d, want 429", enhanced.Code)
	}
}

// TestEnhanceErrorWithDebug_ContextOverflow: a 400 whose message names an
// input-token overflow classifies into llm.ErrContextOverflow.
func TestEnhanceErrorWithDebug_ContextOverflow(t *testing.T) {
	os.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	defer os.Unsetenv("GEMINI_API_KEY")

	ctx := context.Background()
	client, _ := NewClient(ctx, "")
	defer client.Close()

	apiErr := genai.APIError{
		Code:    400,
		Message: "The input token count (461428) exceeds the maximum number of tokens allowed (131072).",
	}
	err := client.enhanceErrorWithDebug(ctx, apiErr, "debug info")
	if !errors.Is(err, llm.ErrContextOverflow) {
		t.Errorf("overflow did not classify as ErrContextOverflow: %v", err)
	}
	var enhanced *APIError
	if !errors.As(err, &enhanced) || enhanced.Code != 400 {
		t.Errorf("want *APIError code 400, got %v", err)
	}
}

// TestEnhanceErrorWithDebug_NonOverflow400: an ordinary 400 stays a generic
// error and does NOT classify as overflow.
func TestEnhanceErrorWithDebug_NonOverflow400(t *testing.T) {
	os.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	defer os.Unsetenv("GEMINI_API_KEY")

	ctx := context.Background()
	client, _ := NewClient(ctx, "")
	defer client.Close()

	apiErr := genai.APIError{Code: 400, Message: "Invalid value at 'contents'"}
	err := client.enhanceErrorWithDebug(ctx, apiErr, "debug info")
	if errors.Is(err, llm.ErrContextOverflow) {
		t.Error("non-overflow 400 misclassified as ErrContextOverflow")
	}
	var enhanced *APIError
	if !errors.As(err, &enhanced) || enhanced.Code != 400 {
		t.Errorf("want *APIError code 400, got %v", err)
	}
}

func TestEnhanceErrorWithDebug_GoogleAPIDefault(t *testing.T) {
	os.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	defer os.Unsetenv("GEMINI_API_KEY")

	ctx := context.Background()
	client, _ := NewClient(ctx, "")
	defer client.Close()

	apiErr := genai.APIError{Code: 500, Message: "internal server error"}
	err := client.enhanceErrorWithDebug(ctx, apiErr, "debug info")

	var enhanced *APIError
	if !errors.As(err, &enhanced) {
		t.Fatalf("Expected *APIError, got %T", err)
	}
	if enhanced.Code != 500 {
		t.Errorf("Code = %d, want 500", enhanced.Code)
	}
}

func TestEnhanceErrorWithDebug_GoogleAPI404_ClaudeModel(t *testing.T) {
	os.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	defer os.Unsetenv("GEMINI_API_KEY")

	ctx := context.Background()
	// Use a claude model name to trigger the cross-provider hint
	client, _ := NewClient(ctx, "claude-opus-4")
	defer client.Close()

	apiErr := genai.APIError{Code: 404, Message: "model not found"}
	err := client.enhanceErrorWithDebug(ctx, apiErr, "debug info")

	var enhanced *APIError
	if !errors.As(err, &enhanced) {
		t.Fatalf("Expected *APIError, got %T", err)
	}
	if enhanced.Code != 404 {
		t.Errorf("Code = %d, want 404", enhanced.Code)
	}
}

// routingRoundTripper answers generateContent with one response and every
// other request (the models list) with another, so a test can drive the 404
// branch and the listAvailableModels call it makes independently.
type routingRoundTripper struct {
	generate mockRoundTripper
	models   mockRoundTripper
}

func (r *routingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if strings.Contains(req.URL.Path, ":generateContent") {
		return r.generate.RoundTrip(req)
	}
	return r.models.RoundTrip(req)
}

// TestChat_404SurfacesAPIMessage pins that a 404 from generateContent carries
// the API's own message through to the caller. The fixture is the real case:
// Google retired gemini-2.5-pro for new users, answered generateContent with a
// 404 naming the cause and the replacement, and still advertised the model in
// the models list. joe printed "not found" beside a list containing the
// rejected model and dropped the message that explained both.
func TestChat_404SurfacesAPIMessage(t *testing.T) {
	const model = "gemini-2.5-pro"
	const apiMessage = "This model models/gemini-2.5-pro is no longer available to new users. " +
		"Please update your code to use models/gemini-3.1-pro-preview for the latest features and improvements."
	const notFoundBody = `{"error":{"code":404,"message":"` + apiMessage + `","status":"NOT_FOUND"}}`
	const modelsBody = `{"models":[
		{"name":"models/gemini-2.5-flash","supportedGenerationMethods":["generateContent"]},
		{"name":"models/gemini-2.5-pro","supportedGenerationMethods":["generateContent"]}
	]}`

	tests := []struct {
		name       string
		models     mockRoundTripper
		wantListed bool
	}{
		{
			name:       "models list served",
			models:     mockRoundTripper{body: modelsBody, statusCode: 200},
			wantListed: true,
		},
		{
			name:   "models list unavailable",
			models: mockRoundTripper{body: `{"error":{"code":500,"message":"backend error","status":"INTERNAL"}}`, statusCode: 500},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			gClient, err := genai.NewClient(ctx, &genai.ClientConfig{
				APIKey:  "fake-key",
				Backend: genai.BackendGeminiAPI,
				HTTPClient: &http.Client{Transport: &routingRoundTripper{
					generate: mockRoundTripper{body: notFoundBody, statusCode: 404},
					models:   tt.models,
				}},
			})
			if err != nil {
				t.Fatalf("Failed to create mock Gemini client: %v", err)
			}
			client := &Client{client: gClient, model: model}

			_, err = client.Chat(ctx, llm.ChatRequest{
				Messages: []llm.Message{{Role: "user", Content: "Hello"}},
			})

			var enhanced *APIError
			if !errors.As(err, &enhanced) || enhanced.Code != 404 {
				t.Fatalf("want *APIError code 404, got %v", err)
			}
			got := err.Error()
			msgAt := strings.Index(got, apiMessage)
			if msgAt < 0 {
				t.Fatalf("404 error dropped the API's message.\nwant it to contain: %s\ngot: %s", apiMessage, got)
			}
			listAt := strings.Index(got, "Available models:")
			if tt.wantListed {
				if listAt < 0 || !strings.Contains(got, "  - "+model) {
					t.Fatalf("want the available-models list kept, with %s in it, got: %s", model, got)
				}
				if listAt < msgAt {
					t.Errorf("want the API's message before the available-models list, got: %s", got)
				}
			} else if listAt >= 0 {
				t.Errorf("want no available-models list when the list call fails, got: %s", got)
			}
		})
	}
}

func TestEnhanceErrorWithDebug_GoogleAPI400(t *testing.T) {
	os.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	defer os.Unsetenv("GEMINI_API_KEY")

	ctx := context.Background()
	client, _ := NewClient(ctx, "gemini-1.5-flash-exp")
	defer client.Close()

	apiErr := genai.APIError{Code: 400, Message: "bad request"}
	err := client.enhanceErrorWithDebug(ctx, apiErr, "debug info")

	var enhanced *APIError
	if !errors.As(err, &enhanced) {
		t.Fatalf("Expected *APIError, got %T", err)
	}
	if enhanced.Code != 400 {
		t.Errorf("Code = %d, want 400", enhanced.Code)
	}
}

func TestChat_TextResponse(t *testing.T) {
	client := newMockGeminiClient(t, geminiTextResponse, 200)

	resp, err := client.Chat(context.Background(), llm.ChatRequest{
		Messages: []llm.Message{{Role: "user", Content: "Hello"}},
	})

	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}
	if resp.Content != "Hello from Gemini!" {
		t.Errorf("Content = %q, want %q", resp.Content, "Hello from Gemini!")
	}
	if resp.Usage.InputTokens != 10 {
		t.Errorf("InputTokens = %d, want 10", resp.Usage.InputTokens)
	}
}

func TestChat_WithSystemPromptAndTools(t *testing.T) {
	client := newMockGeminiClient(t, geminiTextResponse, 200)

	resp, err := client.Chat(context.Background(), llm.ChatRequest{
		System:   llm.StaticSystem("You are helpful."),
		Messages: []llm.Message{{Role: "user", Content: "Hello"}},
		Tools: []llm.ToolDefinition{
			{Name: "echo", Description: "Echoes input", Parameters: llm.ParameterSchema{
				Type:       "object",
				Properties: map[string]llm.Property{"message": {Type: "string", Description: "msg"}},
				Required:   []string{"message"},
			}},
		},
	})

	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}
	if resp.Content != "Hello from Gemini!" {
		t.Errorf("Content = %q, want %q", resp.Content, "Hello from Gemini!")
	}
}

func TestChat_AssistantAndToolResultMessages(t *testing.T) {
	client := newMockGeminiClient(t, geminiTextResponse, 200)

	resp, err := client.Chat(context.Background(), llm.ChatRequest{
		Messages: []llm.Message{
			{Role: "user", Content: "use the tool"},
			{
				Role:      "assistant",
				Content:   "calling echo",
				ToolCalls: []llm.ToolCall{{ID: "tc-1", Name: "echo", Args: map[string]any{"message": "hi"}}},
			},
			{Role: "user", ToolResultID: "tc-1", ToolName: "echo", Content: `{"result":"hi"}`},
		},
	})

	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}
	if resp.Content != "Hello from Gemini!" {
		t.Errorf("Content = %q, want %q", resp.Content, "Hello from Gemini!")
	}
}

// TestChat_LastMessageIsAssistant: a conversation ending on an assistant turn
// is sent as itself.
//
// The previous SDK's chat session took the final user message as a separate
// argument, so this case used to synthesise an empty user part to have
// something to send. GenerateContent takes the conversation whole and no
// synthetic part is produced — see buildContents, and
// TestBuildContents_TrailingAssistantTurn for the assertion on the shape.
func TestChat_LastMessageIsAssistant(t *testing.T) {
	client := newMockGeminiClient(t, geminiTextResponse, 200)

	resp, err := client.Chat(context.Background(), llm.ChatRequest{
		Messages: []llm.Message{
			{Role: "user", Content: "first"},
			{Role: "assistant", Content: "response"},
		},
	})

	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}
	if resp.Content != "Hello from Gemini!" {
		t.Errorf("Content = %q, want %q", resp.Content, "Hello from Gemini!")
	}
}

func TestChat_InvalidToolDefinition(t *testing.T) {
	client := newMockGeminiClient(t, geminiTextResponse, 200)

	// A tool with empty name will still be converted (description defaults to name)
	// but we pass a bad tool to trigger the convertToolDefinition nil check path indirectly
	_, err := client.Chat(context.Background(), llm.ChatRequest{
		Messages: []llm.Message{{Role: "user", Content: "Hello"}},
		Tools: []llm.ToolDefinition{
			{Name: "valid", Description: "valid tool", Parameters: llm.ParameterSchema{Type: "object"}},
		},
	})

	if err != nil {
		t.Fatalf("Expected no error with valid tool, got %v", err)
	}
}

func TestChat_ToolResultWithNonJSONContent(t *testing.T) {
	client := newMockGeminiClient(t, geminiTextResponse, 200)

	// Tool result with non-JSON content should be wrapped
	resp, err := client.Chat(context.Background(), llm.ChatRequest{
		Messages: []llm.Message{
			{Role: "user", Content: "use tool"},
			{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "tc-1", Name: "cmd", Args: map[string]any{}}}},
			{Role: "user", ToolResultID: "tc-1", ToolName: "cmd", Content: "plain text result"},
		},
	})

	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}
	if resp.Content != "Hello from Gemini!" {
		t.Errorf("Content = %q, want %q", resp.Content, "Hello from Gemini!")
	}
}

// TestEnhanceErrorWithDebug_GoogleAPI400_EmptyMessage: a 400 carrying no
// message still classifies, and the operator gets the placeholder rather than
// an empty gap where the cause should be.
//
// This test used to build the empty message out of googleapi.Error's nested
// Errors slice, which google.golang.org/genai has no analogue for — its
// APIError carries Code, Message, Status and Details and nothing nested. The
// branch under test was always the "" fallback, so the fixture lost a layer of
// indirection and the assertion gained the substance it was missing.
func TestEnhanceErrorWithDebug_GoogleAPI400_EmptyMessage(t *testing.T) {
	os.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	defer os.Unsetenv("GEMINI_API_KEY")

	ctx := context.Background()
	client, _ := NewClient(ctx, "")
	defer client.Close()

	apiErr := genai.APIError{Code: 400, Message: ""}
	err := client.enhanceErrorWithDebug(ctx, apiErr, "debug info")

	var enhanced *APIError
	if !errors.As(err, &enhanced) {
		t.Fatalf("Expected *APIError, got %T", err)
	}
	if enhanced.Code != 400 {
		t.Errorf("Code = %d, want 400", enhanced.Code)
	}
	if !strings.Contains(err.Error(), "(no error message provided by API)") {
		t.Errorf("empty API message lost its placeholder: %s", err.Error())
	}
}

// TestApplyMaxOutputTokens asserts the agentic path's output cap is wired onto
// the request config, and that a non-positive value leaves the provider
// default in place (no limit set). This is the seam that fixes the prior
// behaviour where the Gemini adapter set NO output limit at all, unlike the
// Claude adapter's 4096 default.
//
// The cap moved from the model object to GenerateContentConfig with the SDK,
// and from *int32 to int32 — so "unset" is now the zero value rather than a
// nil pointer. Both readings mean the same thing on the wire: the field is
// omitempty, so a zero cap sends no maxOutputTokens at all.
func TestApplyMaxOutputTokens(t *testing.T) {
	cfg := &genai.GenerateContentConfig{}
	applyMaxOutputTokens(cfg, 4096)
	if cfg.MaxOutputTokens != 4096 {
		t.Errorf("MaxOutputTokens = %d, want 4096", cfg.MaxOutputTokens)
	}

	zero := &genai.GenerateContentConfig{}
	applyMaxOutputTokens(zero, 0)
	if zero.MaxOutputTokens != 0 {
		t.Errorf("MaxOutputTokens = %d for a zero cap, want unset (provider default)", zero.MaxOutputTokens)
	}
}

// TestConvertResponse_CarriesThoughtSignature is the read half of the round
// trip this migration exists for. A Gemini 3 thinking model returns a
// thoughtSignature alongside each functionCall part; if the adapter drops it
// here there is nothing for the next turn to replay.
func TestConvertResponse_CarriesThoughtSignature(t *testing.T) {
	os.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	defer os.Unsetenv("GEMINI_API_KEY")

	ctx := context.Background()
	client, _ := NewClient(ctx, "")
	defer client.Close()

	sig := []byte("opaque-signature-bytes")
	resp := &genai.GenerateContentResponse{
		Candidates: []*genai.Candidate{
			{
				Content: &genai.Content{
					Role: genai.RoleModel,
					Parts: []*genai.Part{
						{
							FunctionCall:     &genai.FunctionCall{Name: "echo", Args: map[string]any{"m": "hi"}},
							ThoughtSignature: sig,
						},
					},
				},
			},
		},
	}

	result := client.convertResponse(resp)

	if len(result.ToolCalls) != 1 {
		t.Fatalf("Expected 1 tool call, got %d", len(result.ToolCalls))
	}
	if got := string(result.ToolCalls[0].ProviderSignature); got != string(sig) {
		t.Errorf("ProviderSignature = %q, want %q", got, string(sig))
	}
}

// TestConvertResponse_SkipsThoughtParts: a thinking model emits its reasoning
// as a text part flagged Thought. That is not answer text and must not reach
// the operator as though it were.
func TestConvertResponse_SkipsThoughtParts(t *testing.T) {
	os.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	defer os.Unsetenv("GEMINI_API_KEY")

	ctx := context.Background()
	client, _ := NewClient(ctx, "")
	defer client.Close()

	resp := &genai.GenerateContentResponse{
		Candidates: []*genai.Candidate{
			{
				Content: &genai.Content{
					Role: genai.RoleModel,
					Parts: []*genai.Part{
						{Text: "let me think about this", Thought: true},
						{Text: "The pod is OOMKilled."},
					},
				},
			},
		},
	}

	result := client.convertResponse(resp)

	if result.Content != "The pod is OOMKilled." {
		t.Errorf("Content = %q, want the answer text alone", result.Content)
	}
}

// TestBuildContents_ReplaysThoughtSignature is the write half of the round
// trip. A functionCall part echoed back into history unsigned is what Gemini 3
// rejects with "Function call is missing a thought_signature in functionCall
// parts", which is the failure that made every pro-tier model unusable with
// tools.
func TestBuildContents_ReplaysThoughtSignature(t *testing.T) {
	sig := []byte("opaque-signature-bytes")
	contents := buildContents([]llm.Message{
		{Role: "user", Content: "why is it crashing"},
		{
			Role:    "assistant",
			Content: "checking",
			ToolCalls: []llm.ToolCall{{
				ID:                "echo",
				Name:              "echo",
				Args:              map[string]any{"m": "hi"},
				ProviderSignature: sig,
			}},
		},
		{Role: "user", ToolResultID: "echo", ToolName: "echo", Content: `{"result":"hi"}`},
	})

	if len(contents) != 3 {
		t.Fatalf("Expected 3 contents, got %d", len(contents))
	}

	assistant := contents[1]
	if assistant.Role != genai.RoleModel {
		t.Errorf("assistant role = %q, want %q", assistant.Role, genai.RoleModel)
	}

	var found *genai.Part
	for _, p := range assistant.Parts {
		if p.FunctionCall != nil {
			found = p
		}
	}
	if found == nil {
		t.Fatal("no functionCall part in the assistant turn")
	}
	if got := string(found.ThoughtSignature); got != string(sig) {
		t.Errorf("ThoughtSignature = %q, want %q", got, string(sig))
	}
}

// TestBuildContents_NoSignatureStaysNil: an adapter round-tripping a tool call
// that never carried a signature — every Gemini 2.x turn — must not invent one.
func TestBuildContents_NoSignatureStaysNil(t *testing.T) {
	contents := buildContents([]llm.Message{
		{
			Role:      "assistant",
			ToolCalls: []llm.ToolCall{{ID: "echo", Name: "echo", Args: map[string]any{}}},
		},
	})

	if len(contents) != 1 {
		t.Fatalf("Expected 1 content, got %d", len(contents))
	}
	if sig := contents[0].Parts[0].ThoughtSignature; sig != nil {
		t.Errorf("ThoughtSignature = %v, want nil for an unsigned call", sig)
	}
}

// TestBuildContents_TrailingAssistantTurn pins the behaviour change the SDK
// swap made: the conversation is sent whole, with no synthetic empty user part
// appended to give the old chat API something to send.
func TestBuildContents_TrailingAssistantTurn(t *testing.T) {
	contents := buildContents([]llm.Message{
		{Role: "user", Content: "first"},
		{Role: "assistant", Content: "response"},
	})

	if len(contents) != 2 {
		t.Fatalf("Expected 2 contents, got %d — a synthetic part was appended", len(contents))
	}
	if contents[1].Role != genai.RoleModel {
		t.Errorf("last role = %q, want %q", contents[1].Role, genai.RoleModel)
	}
	if contents[1].Parts[0].Text != "response" {
		t.Errorf("last part = %q, want %q", contents[1].Parts[0].Text, "response")
	}
}

// TestBuildContents_ToolResultWrapsNonJSON: a tool that returns plain text is
// wrapped rather than dropped, because FunctionResponse.Response is a JSON
// object and the raw string is not one.
func TestBuildContents_ToolResultWrapsNonJSON(t *testing.T) {
	contents := buildContents([]llm.Message{
		{Role: "user", ToolResultID: "cmd", ToolName: "cmd", Content: "plain text result"},
	})

	if len(contents) != 1 {
		t.Fatalf("Expected 1 content, got %d", len(contents))
	}
	fr := contents[0].Parts[0].FunctionResponse
	if fr == nil {
		t.Fatal("tool result did not render as a functionResponse part")
	}
	if fr.Response["result"] != "plain text result" {
		t.Errorf("Response = %v, want the text under a \"result\" key", fr.Response)
	}
}

// Gemini reports cached input but no cache writes: the read is present (zero
// included) and the write is absent, never a defaulted zero.
func TestConvertResponse_CacheCounts(t *testing.T) {
	os.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	defer os.Unsetenv("GEMINI_API_KEY")

	client, _ := NewClient(context.Background(), "")
	defer client.Close()

	for _, cached := range []int32{0, 640} {
		resp := &genai.GenerateContentResponse{
			UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
				PromptTokenCount:        1000,
				CandidatesTokenCount:    5,
				TotalTokenCount:         1005,
				CachedContentTokenCount: cached,
			},
		}
		result := client.convertResponse(resp)
		if result.Usage.CacheReadTokens == nil || *result.Usage.CacheReadTokens != int(cached) {
			t.Errorf("cached=%d: CacheReadTokens = %v, want %d", cached, result.Usage.CacheReadTokens, cached)
		}
		if result.Usage.CacheWriteTokens != nil {
			t.Errorf("cached=%d: CacheWriteTokens = %d, want nil (Gemini reports no cache writes)", cached, *result.Usage.CacheWriteTokens)
		}
	}
}

// The stated model is the response's own modelVersion, verbatim, and never the
// model the client was configured to ask for: a provider can serve a request
// for one id from another, and a value that repeated the request would hide it
// (D-0173). A response naming no version yields "", not the configured id.
func TestConvertResponse_StatedModel(t *testing.T) {
	os.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	defer os.Unsetenv("GEMINI_API_KEY")

	client, _ := NewClient(context.Background(), "gemini-2.5-flash")
	defer client.Close()

	stated := client.convertResponse(&genai.GenerateContentResponse{ModelVersion: "some-other-model-001"})
	if stated.StatedModel != "some-other-model-001" {
		t.Errorf("StatedModel = %q, want the response's modelVersion %q", stated.StatedModel, "some-other-model-001")
	}

	unstated := client.convertResponse(&genai.GenerateContentResponse{})
	if unstated.StatedModel != "" {
		t.Errorf("StatedModel = %q, want empty for a response naming no model version", unstated.StatedModel)
	}
}

// usageClient is a Client whose convertResponse can be called without a
// request: the usage mapping reads nothing from the genai client.
func usageClient(t *testing.T) *Client {
	t.Helper()
	t.Setenv("GEMINI_API_KEY", "test-gemini-api-key-1234567890")
	client, err := NewClient(context.Background(), "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	t.Cleanup(func() { client.Close() })
	return client
}

// Gemini reports thinking apart from the answer and bills both at the output
// price. Output is their sum, and the thinking count is the "of which" figure
// inside it. Tool-use prompt tokens are input, beside the prompt count.
func TestConvertResponse_ThinkingCountedInOutput(t *testing.T) {
	client := usageClient(t)

	result := client.convertResponse(&genai.GenerateContentResponse{
		UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
			PromptTokenCount:        1000,
			ToolUsePromptTokenCount: 40,
			CandidatesTokenCount:    50,
			ThoughtsTokenCount:      700,
			TotalTokenCount:         1790,
		},
	})

	u := result.Usage
	if u.InputTokens != 1040 {
		t.Errorf("InputTokens = %d, want 1040 (prompt 1000 + tool-use prompt 40)", u.InputTokens)
	}
	if u.OutputTokens != 750 {
		t.Errorf("OutputTokens = %d, want 750 (candidates 50 + thoughts 700)", u.OutputTokens)
	}
	if u.ThinkingTokens == nil || *u.ThinkingTokens != 700 {
		t.Errorf("ThinkingTokens = %v, want 700", u.ThinkingTokens)
	}
	if got := u.Total(); got != 1790 {
		t.Errorf("Total() = %d, want 1790 (input plus output)", got)
	}
	if stated, disagrees := u.ProviderTotalDisagreement(); disagrees || stated != 1790 {
		t.Errorf("ProviderTotalDisagreement() = (%d, %v), want (1790, false)", stated, disagrees)
	}
}

// A response with no thoughts count is a model that did not think: a reported
// zero, on the convention the cache-read count uses. A response with no usage
// metadata at all carries no thinking count, and the count is nil.
func TestConvertResponse_ThinkingAbsent(t *testing.T) {
	client := usageClient(t)

	noThoughts := client.convertResponse(&genai.GenerateContentResponse{
		UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
			PromptTokenCount:     10,
			CandidatesTokenCount: 5,
			TotalTokenCount:      15,
		},
	}).Usage
	if noThoughts.OutputTokens != 5 {
		t.Errorf("OutputTokens = %d, want 5", noThoughts.OutputTokens)
	}
	if noThoughts.ThinkingTokens == nil || *noThoughts.ThinkingTokens != 0 {
		t.Errorf("ThinkingTokens = %v, want a reported 0", noThoughts.ThinkingTokens)
	}

	noUsage := client.convertResponse(&genai.GenerateContentResponse{}).Usage
	if noUsage.ThinkingTokens != nil {
		t.Errorf("ThinkingTokens = %d, want nil when the response carries no usage", *noUsage.ThinkingTokens)
	}
	if noUsage.ProviderTotalTokens != nil {
		t.Errorf("ProviderTotalTokens = %d, want nil when the response carries no usage", *noUsage.ProviderTotalTokens)
	}
}

// convertedAdapter answers every Chat with one converted Gemini response, so a
// test can put the adapter's usage mapping behind the instrumentation that
// logs a disagreeing provider total.
type convertedAdapter struct{ resp *llm.ChatResponse }

func (a convertedAdapter) Chat(context.Context, llm.ChatRequest) (*llm.ChatResponse, error) {
	return a.resp, nil
}

// When the provider's stated total disagrees with input plus output, input
// plus output wins: the stated total moves no count Joe meters from. The
// disagreement is logged, with the gap, and not absorbed.
func TestConvertResponse_ProviderTotalDisagreement_LoggedNotAbsorbed(t *testing.T) {
	client := usageClient(t)

	// 1000 + 50 + 700 = 1750 counted; the provider states 1800.
	result := client.convertResponse(&genai.GenerateContentResponse{
		Candidates: []*genai.Candidate{{Content: &genai.Content{Parts: []*genai.Part{{Text: "ok"}}, Role: genai.RoleModel}}},
		UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
			PromptTokenCount:     1000,
			CandidatesTokenCount: 50,
			ThoughtsTokenCount:   700,
			TotalTokenCount:      1800,
		},
	})

	u := result.Usage
	if u.InputTokens != 1000 || u.OutputTokens != 750 {
		t.Errorf("input/output = %d/%d, want 1000/750: the stated total must move neither", u.InputTokens, u.OutputTokens)
	}
	if got := u.Total(); got != 1750 {
		t.Errorf("Total() = %d, want 1750 (input plus output wins over the stated 1800)", got)
	}
	if stated, disagrees := u.ProviderTotalDisagreement(); !disagrees || stated != 1800 {
		t.Errorf("ProviderTotalDisagreement() = (%d, %v), want (1800, true)", stated, disagrees)
	}

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	instrumented := llm.NewInstrumentedAdapter(convertedAdapter{resp: result}, logger, "gemini", "test-model")
	resp, err := instrumented.Chat(context.Background(), llm.ChatRequest{})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if got := resp.Usage.Total(); got != 1750 {
		t.Errorf("Total() behind the instrumentation = %d, want 1750", got)
	}
	out := logs.String()
	for _, want := range []string{"llm_provider_total_disagreement", "provider_total_tokens=1800", "joe_total_tokens=1750", "uncounted_tokens=50"} {
		if !strings.Contains(out, want) {
			t.Errorf("log does not carry %q: %s", want, out)
		}
	}
	if stats := instrumented.GetStats(); stats.TotalTokens != 1750 {
		t.Errorf("instrumented total = %d, want 1750", stats.TotalTokens)
	}
}

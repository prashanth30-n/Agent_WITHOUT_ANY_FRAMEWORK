package gemini

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"agent-harness/internal/agent"
)

func TestGenerateMapsHarnessMessagesAndTools(t *testing.T) {
	requests := make(chan generateContentRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("request method = %q, want POST", r.Method)
		}
		if r.URL.Path != "/v1beta/models/test-model:generateContent" {
			t.Errorf("request path = %q, want Gemini generateContent path", r.URL.Path)
		}
		if got := r.Header.Get("x-goog-api-key"); got != "test-key" {
			t.Errorf("API key header = %q, want test-key", got)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q, want application/json", got)
		}
		var request generateContentRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		} else {
			requests <- request
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"candidates":[{"content":{"parts":[{"text":"Looking it up."},{"functionCall":{"id":"gemini-call-1","name":"lookup","args":{"query":"weather"}},"thoughtSignature":"sig-from-gemini"}]}}]}`)
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(Config{
		APIKey:  "test-key",
		Model:   "test-model",
		BaseURL: server.URL + "/v1beta",
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := client.Generate(context.Background(), []agent.Message{
		{Role: agent.RoleUser, Content: "Find the weather."},
		{
			Role:    agent.RoleAssistant,
			Content: "I will look that up.",
			ToolCalls: []agent.ToolCall{{
				ID:               "call-1",
				Name:             "lookup",
				Arguments:        json.RawMessage(`{"query":"weather"}`),
				ProviderMetadata: json.RawMessage(`{"thoughtSignature":"sig-to-gemini"}`),
			}},
		},
		{
			Role:       agent.RoleTool,
			Content:    `{"temperature":20}`,
			ToolCallID: "call-1",
			ToolName:   "lookup",
		},
	}, []agent.ToolDefinition{{
		Name:        "lookup",
		Description: "Looks up weather.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}}}`),
	}})
	if err != nil {
		t.Fatal(err)
	}

	request := <-requests
	if len(request.Contents) != 3 {
		t.Fatalf("request contents = %d, want 3", len(request.Contents))
	}
	if request.Contents[0].Role != "user" || request.Contents[0].Parts[0].Text != "Find the weather." {
		t.Fatalf("unexpected user content: %#v", request.Contents[0])
	}
	assistant := request.Contents[1]
	if assistant.Role != "model" ||
		assistant.Parts[0].Text != "I will look that up." ||
		assistant.Parts[1].FunctionCall == nil ||
		assistant.Parts[1].FunctionCall.Name != "lookup" ||
		assistant.Parts[1].FunctionCall.ID != "call-1" ||
		assistant.Parts[1].ThoughtSignature != "sig-to-gemini" {
		t.Fatalf("unexpected assistant content: %#v", assistant)
	}
	toolResult := request.Contents[2]
	if toolResult.Role != "user" ||
		toolResult.Parts[0].FunctionResponse == nil ||
		toolResult.Parts[0].FunctionResponse.Name != "lookup" ||
		toolResult.Parts[0].FunctionResponse.ID != "call-1" {
		t.Fatalf("unexpected tool result content: %#v", toolResult)
	}
	var response map[string]json.RawMessage
	if err := json.Unmarshal(toolResult.Parts[0].FunctionResponse.Response, &response); err != nil {
		t.Fatalf("decode function response: %v", err)
	}
	if string(response["temperature"]) != "20" {
		t.Fatalf("function response = %s, want tool output JSON", toolResult.Parts[0].FunctionResponse.Response)
	}
	if len(request.Tools) != 1 || len(request.Tools[0].FunctionDeclarations) != 1 {
		t.Fatalf("request tool declarations = %#v, want one declaration", request.Tools)
	}

	if got.Text != "Looking it up." {
		t.Fatalf("response text = %q, want %q", got.Text, "Looking it up.")
	}
	if len(got.ToolCalls) != 1 ||
		got.ToolCalls[0].ID != "gemini-call-1" ||
		got.ToolCalls[0].Name != "lookup" ||
		string(got.ToolCalls[0].Arguments) != `{"query":"weather"}` {
		t.Fatalf("response tool calls = %#v, want lookup call", got.ToolCalls)
	}
	var metadata struct {
		ThoughtSignature string `json:"thoughtSignature"`
	}
	if err := json.Unmarshal(got.ToolCalls[0].ProviderMetadata, &metadata); err != nil {
		t.Fatalf("decode tool-call provider metadata: %v", err)
	}
	if metadata.ThoughtSignature != "sig-from-gemini" {
		t.Fatalf("tool-call thought signature = %q, want signature from Gemini", metadata.ThoughtSignature)
	}
}

func TestFunctionDeclarationUsesGeminiDescriptionKey(t *testing.T) {
	encoded, err := json.Marshal(functionDeclaration{
		Name:        "lookup",
		Description: "Looks up weather.",
		Parameters:  json.RawMessage(`{"type":"object"}`),
	})
	if err != nil {
		t.Fatal(err)
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["description"]; !ok {
		t.Fatalf("function declaration JSON = %s, want lowercase description key", encoded)
	}
	if _, ok := fields["Description"]; ok {
		t.Fatalf("function declaration JSON = %s, want no uppercase Description key", encoded)
	}
}

func TestGenerateReturnsProviderStatusError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = fmt.Fprint(w, `{"error":{"message":"rate limit exceeded"}}`)
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(Config{
		APIKey:  "test-key",
		Model:   "test-model",
		BaseURL: server.URL,
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = client.Generate(
		context.Background(),
		[]agent.Message{{Role: agent.RoleUser, Content: "hello"}},
		nil,
	)
	if err == nil || !strings.Contains(err.Error(), "HTTP 429") ||
		!strings.Contains(err.Error(), "rate limit exceeded") {
		t.Fatalf("Generate() error = %v, want HTTP 429 with provider message", err)
	}
}

func TestGeneratePropagatesContextCancellation(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(func() {
		close(release)
		server.Close()
	})

	client, err := NewClient(Config{
		APIKey:  "test-key",
		Model:   "test-model",
		BaseURL: server.URL,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	result := make(chan error, 1)
	go func() {
		_, err := client.Generate(
			ctx,
			[]agent.Message{{Role: agent.RoleUser, Content: "hello"}},
			nil,
		)
		result <- err
	}()

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("server did not receive request")
	}

	cancel()

	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Generate() error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Generate() did not return after cancellation")
	}
}

func TestNewClientRejectsMissingConfiguration(t *testing.T) {
	tests := []struct {
		name   string
		config Config
	}{
		{name: "missing API key", config: Config{Model: "test-model"}},
		{name: "missing model", config: Config{APIKey: "test-key"}},
		{
			name:   "invalid base URL",
			config: Config{APIKey: "test-key", Model: "test-model", BaseURL: "file:///tmp"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := NewClient(test.config); err == nil {
				t.Fatal("NewClient() succeeded, want configuration error")
			}
		})
	}
}

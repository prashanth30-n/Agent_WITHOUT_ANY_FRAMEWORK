package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

type scriptedModel struct {
	responses []ModelResponse
	requests  [][]Message
}

func (m *scriptedModel) Generate(
	_ context.Context,
	messages []Message,
	_ []ToolDefinition,
) (ModelResponse, error) {
	m.requests = append(m.requests, append([]Message(nil), messages...))
	if len(m.responses) == 0 {
		return ModelResponse{}, errors.New("no scripted response")
	}

	response := m.responses[0]
	m.responses = m.responses[1:]
	return response, nil
}

func TestRunReturnsFinalModelResponse(t *testing.T) {
	model := &scriptedModel{
		responses: []ModelResponse{{Text: "hello"}},
	}
	agent, err := New(model, NewRegistry(), Config{
		MaxToolRounds: 2,
		MaxToolCalls:  4,
		ToolTimeout:   time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := agent.Run(context.Background(), "say hello")
	if err != nil {
		t.Fatal(err)
	}
	if got != "hello" {
		t.Fatalf("Run() = %q, want %q", got, "hello")
	}
}

func TestRunExecutesToolAndSendsResultBackToModel(t *testing.T) {
	var logOutput bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logOutput, nil)))
	t.Cleanup(func() {
		slog.SetDefault(previousLogger)
	})

	model := &scriptedModel{
		responses: []ModelResponse{
			{
				ToolCalls: []ToolCall{{
					ID:        "call-1",
					Name:      "echo",
					Arguments: json.RawMessage(`{"text":"hello"}`),
					ProviderMetadata: json.RawMessage(
						`{"signature":"opaque"}`,
					),
				}},
			},
			{Text: "The tool returned hello."},
		},
	}

	registry := NewRegistry()
	err := registry.Register(
		ToolDefinition{
			Name:        "echo",
			Description: "Returns the supplied text.",
			Parameters: json.RawMessage(
				`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`,
			),
		},
		func(_ context.Context, arguments json.RawMessage) (string, error) {
			var input struct {
				Text string `json:"text"`
			}
			if err := json.Unmarshal(arguments, &input); err != nil {
				return "", fmt.Errorf("%w: %v", ErrInvalidToolInputs, err)
			}
			if input.Text == "" {
				return "", ErrInvalidToolInputs
			}
			return input.Text, nil
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	agent, err := New(model, registry, Config{
		MaxToolRounds: 2,
		MaxToolCalls:  4,
		ToolTimeout:   time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := agent.Run(context.Background(), "echo hello")
	if err != nil {
		t.Fatal(err)
	}
	if got != "The tool returned hello." {
		t.Fatalf("Run() = %q, want final response", got)
	}
	logs := logOutput.String()
	if !strings.Contains(logs, "tool=echo") || !strings.Contains(logs, "tool_call_id=call-1") {
		t.Fatalf("tool execution log = %q, want tool name and call ID", logs)
	}
	if strings.Contains(logs, `"text":"hello"`) {
		t.Fatalf("tool execution log contains arguments: %q", logs)
	}
	if len(model.requests) != 2 {
		t.Fatalf("model calls = %d, want 2", len(model.requests))
	}

	secondRequest := model.requests[1]
	if len(secondRequest) != 3 {
		t.Fatalf("messages in follow-up = %d, want 3", len(secondRequest))
	}
	if got := string(secondRequest[1].ToolCalls[0].ProviderMetadata); got != `{"signature":"opaque"}` {
		t.Fatalf("tool-call provider metadata = %q, want opaque signature metadata", got)
	}
	toolResult := secondRequest[2]
	if toolResult.Role != RoleTool ||
		toolResult.ToolCallID != "call-1" ||
		toolResult.Content != "hello" {
		t.Fatalf("unexpected tool result message: %#v", toolResult)
	}
}

func TestRunReturnsUnknownToolErrorToModel(t *testing.T) {
	model := &scriptedModel{
		responses: []ModelResponse{
			{
				ToolCalls: []ToolCall{{
					ID:        "call-1",
					Name:      "missing",
					Arguments: json.RawMessage(`{}`),
				}},
			},
			{Text: "I could not use that tool."},
		},
	}
	agent, err := New(model, NewRegistry(), Config{
		MaxToolRounds: 2,
		MaxToolCalls:  4,
		ToolTimeout:   time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = agent.Run(context.Background(), "use missing tool")
	if err != nil {
		t.Fatal(err)
	}
	if len(model.requests) != 2 ||
		!strings.Contains(model.requests[1][2].Content, "unknown_tool") {
		t.Fatal("model did not receive an unknown-tool result")
	}
}

func TestRunStopsBeforeExceedingToolCallLimit(t *testing.T) {
	model := &scriptedModel{
		responses: []ModelResponse{{
			ToolCalls: []ToolCall{
				{ID: "call-1", Name: "echo", Arguments: json.RawMessage(`{"text":"one"}`)},
				{ID: "call-2", Name: "echo", Arguments: json.RawMessage(`{"text":"two"}`)},
			},
		}},
	}

	executions := 0
	registry := NewRegistry()
	err := registry.Register(
		ToolDefinition{
			Name:        "echo",
			Description: "Returns the supplied text.",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
		func(context.Context, json.RawMessage) (string, error) {
			executions++
			return "ok", nil
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	agent, err := New(model, registry, Config{
		MaxToolRounds: 2,
		MaxToolCalls:  1,
		ToolTimeout:   time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = agent.Run(context.Background(), "call tools")
	if !errors.Is(err, ErrMaxToolCalls) {
		t.Fatalf("Run() error = %v, want %v", err, ErrMaxToolCalls)
	}
	if executions != 0 {
		t.Fatalf("tool executions = %d, want 0", executions)
	}
}

func TestRunRecoversFromToolTimeout(t *testing.T) {
	model := &scriptedModel{
		responses: []ModelResponse{{
			ToolCalls: []ToolCall{
				{
					ID:        "call-timeout",
					Name:      "slow_tool",
					Arguments: json.RawMessage(`{}`),
				},
			}},
			{
				Text: "Recovered after timeout",
			},
		},
	}
	registry := NewRegistry()
	err := registry.Register(
		ToolDefinition{
			Name:        "slow_tool",
			Description: "simulates a tool timeout",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
		func(ctx context.Context, _ json.RawMessage) (string, error) {
			select {
			case <-ctx.Done():
				return "", ctx.Err()

			case <-time.After(100 * time.Millisecond):
				return "finished before tool deadline", nil
			}

		},
	)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := New(model, registry, Config{
		MaxToolRounds: 2,
		MaxToolCalls:  4,
		ToolTimeout:   10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := agent.Run(context.Background(), "use slow_tool")
	if err != nil {
		t.Fatal(err)
	}
	if got != "Recovered after timeout" {
		t.Fatalf("Run()=%q,want final response", got)
	}
	if len(model.requests) != 2 {
		t.Fatalf("model calls=%d want 2", len(model.requests))
	}
	secondRequest := model.requests[1]
	if len(secondRequest) != 3 {
		t.Fatalf("messages in follow-up= %d,want 3", len(secondRequest))
	}
	toolResult := secondRequest[2]
	if toolResult.Role != RoleTool || toolResult.ToolCallID != "call-timeout" {
		t.Fatalf("unexpected timeout result message: %#v", toolResult)
	}
	if toolResult.Content != `{"error":"tool_timeout"}` {
		t.Fatalf("timeout result=%q,want sanitised error", toolResult.Content)
	}
}

func TestNewRejectsNonPositiveToolTimeout(t *testing.T) {
	for _, timeout := range []time.Duration{0, -time.Second} {
		t.Run(timeout.String(), func(t *testing.T) {
			_, err := New(&scriptedModel{}, NewRegistry(), Config{
				MaxToolRounds: 1,
				MaxToolCalls:  1,
				ToolTimeout:   timeout,
			})
			if err == nil {
				t.Fatalf("New() with ToolTimeout %s succeeded,want error", timeout)
			}
		})
	}
}

func TestRunStopsWhenParentIsCanceledDuringTool(t *testing.T) {
	ctx, cancelParent := context.WithCancel(context.Background())
	defer cancelParent()
	model := &scriptedModel{
		responses: []ModelResponse{
			{
				ToolCalls: []ToolCall{{
					ID:        "call-cancel",
					Name:      "cancel_parent",
					Arguments: json.RawMessage(`{}`),
				}},
			},
			{Text: "must not be returned"}}}

	registry := NewRegistry()
	err := registry.Register(
		ToolDefinition{
			Name:        "cancel_parent",
			Description: "cancels the agent context and returns success",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
		func(context.Context, json.RawMessage) (string, error) {
			cancelParent()
			return "ignored cancelation", nil
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := New(model, registry, Config{
		MaxToolRounds: 2,
		MaxToolCalls:  2,
		ToolTimeout:   time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = agent.Run(ctx, "run the tool")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error=%v,want %v", err, context.Canceled)
	}
	if len(model.requests) != 1 {
		t.Fatalf("model calls=%d,want 1 after parent cancellation", len(model.requests))
	}
}

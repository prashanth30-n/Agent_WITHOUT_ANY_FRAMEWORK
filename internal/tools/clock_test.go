package tools

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"agent-harness/internal/agent"
)

type clockTestModel struct {
	calls      int
	toolResult string
}

func (m *clockTestModel) Generate(
	_ context.Context,
	messages []agent.Message,
	_ []agent.ToolDefinition,
) (agent.ModelResponse, error) {
	if m.calls == 0 {
		m.calls++
		return agent.ModelResponse{
			ToolCalls: []agent.ToolCall{{
				ID:        "clock-call",
				Name:      "current_time",
				Arguments: json.RawMessage(`{}`),
			}},
		}, nil
	}

	m.calls++
	m.toolResult = messages[len(messages)-1].Content
	return agent.ModelResponse{Text: "received"}, nil
}

func TestRegisterClockReturnsUTC(t *testing.T) {
	registry := agent.NewRegistry()
	if err := RegisterClock(registry); err != nil {
		t.Fatal(err)
	}

	model := &clockTestModel{}
	assistant, err := agent.New(model, registry, agent.Config{
		MaxToolRounds: 1,
		MaxToolCalls:  1,
		ToolTimeout:   time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := assistant.Run(context.Background(), "What time is it?")
	if err != nil {
		t.Fatal(err)
	}
	if got != "received" {
		t.Fatalf("Run() = %q, want %q", got, "received")
	}
	if model.calls != 2 {
		t.Fatalf("model calls = %d, want 2", model.calls)
	}

	parsed, err := time.Parse(time.RFC3339, model.toolResult)
	if err != nil {
		t.Fatalf("tool result %q is not RFC3339: %v", model.toolResult, err)
	}
	_, offset := parsed.Zone()
	if offset != 0 {
		t.Fatalf("tool result UTC offset = %d, want 0", offset)
	}
}

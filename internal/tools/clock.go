package tools

import (
	"agent-harness/internal/agent"
	"context"
	"encoding/json"
	"fmt"
	"time"
)

func RegisterClock(registry *agent.Registry) error {
	return registry.Register(
		agent.ToolDefinition{
			Name:        "current_time",
			Description: "returns the current time in UTC using RFC3339 format",
			Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
		},
		func(ctx context.Context, arguments json.RawMessage) (string, error) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			var inputs map[string]json.RawMessage
			if err := json.Unmarshal(arguments, &inputs); err != nil {
				return "", fmt.Errorf("%w: %v", agent.ErrInvalidToolInputs, err)
			}
			if len(inputs) != 0 {
				return "", agent.ErrInvalidToolInputs
			}
			return time.Now().UTC().Format(time.RFC3339), nil
		},
	)
}

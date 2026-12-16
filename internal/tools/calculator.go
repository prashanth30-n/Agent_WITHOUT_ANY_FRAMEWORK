package tools

import (
	"agent-harness/internal/agent"
	"context"
	"encoding/json"
	"fmt"
	"math"

	"strconv"
)

type calculatorInput struct {
	Operation string   `json:"operation"`
	A         *float64 `json:"a"`
	B         *float64 `json:"b"`
}

func RegisterCalculator(registry *agent.Registry) error {
	return registry.Register(
		agent.ToolDefinition{
			Name:        "calculator",
			Description: "Performs addition, subtraction, multiplication, or division on two numbers.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"operation":{"type":"string","enum":["add","subtract","multiply","divide"]},"a":{"type":"number"},"b":{"type":"number"}},"required":["operation","a","b"]}`),
		},
		func(ctx context.Context, arguments json.RawMessage) (string, error) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(arguments, &fields); err != nil || fields == nil {
				return "", fmt.Errorf("%w: arguments must be JSON object", agent.ErrInvalidToolInputs)
			}
			for name := range fields {
				switch name {
				case "operation", "a", "b":
				default:
					return "", agent.ErrInvalidToolInputs
				}
			}
			var input calculatorInput
			if err := json.Unmarshal(arguments, &input); err != nil {
				return "", fmt.Errorf("%w: %v", agent.ErrInvalidToolInputs, err)
			}
			if input.A == nil || input.B == nil {
				return "", agent.ErrInvalidToolInputs
			}
			var result float64
			switch input.Operation {
			case "add":
				result = *input.A + *input.B
			case "subtract":
				result = *input.A - *input.B
			case "multiply":
				result = *input.A * *input.B
			case "divide":
				if *input.B == 0 {
					return "", fmt.Errorf("%w: division by zero", agent.ErrInvalidToolInputs)
				}
				result = *input.A / *input.B
			default:
				return "", agent.ErrInvalidToolInputs
			}
			if math.IsInf(result, 0) || math.IsNaN(result) {
				return "", fmt.Errorf("%w: result is not finite", agent.ErrInvalidToolInputs)
			}
			return strconv.FormatFloat(result, 'g', -1, 64), nil
		},
	)
}

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"
)

var (
	ErrEmptyPrompt       = errors.New("prompt must not be empty")
	ErrEmptyModelReply   = errors.New("model returned neither text nor tool calls")
	ErrMaxToolRounds     = errors.New("maximum tool rounds exceeded")
	ErrMaxToolCalls      = errors.New("maximum tool calls exceeded")
	ErrUnknownTool       = errors.New("tool is not registered")
	ErrInvalidToolCall   = errors.New("invalid tool call")
	ErrInvalidToolInputs = errors.New("invalid tool arguments")
)

type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

type Message struct {
	Role       Role
	Content    string
	ToolCallID string
	ToolName   string
	ToolCalls  []ToolCall
}

type ToolCall struct {
	ID        string
	Name      string
	Arguments json.RawMessage
	// ProviderMetadata carries opaque adapter state needed to replay this call.
	ProviderMetadata json.RawMessage
}

type ToolDefinition struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

type ModelResponse struct {
	Text      string
	ToolCalls []ToolCall
}

type Model interface {
	Generate(context.Context, []Message, []ToolDefinition) (ModelResponse, error)
}

type ToolHandler func(context.Context, json.RawMessage) (string, error)

type registeredTool struct {
	definition ToolDefinition
	handler    ToolHandler
}
type Registry struct {
	tools map[string]registeredTool
}

func NewRegistry() *Registry {
	return &Registry{tools: make(map[string]registeredTool)}
}

func (r *Registry) Register(definition ToolDefinition, handler ToolHandler) error {
	if r == nil {
		return errors.New("tool registry must not be nil")
	}
	if strings.TrimSpace(definition.Name) == "" {
		return errors.New("tool name must not be empty")
	}
	if strings.TrimSpace(definition.Description) == "" {
		return fmt.Errorf("tool %q description must not be empty", definition.Name)
	}
	if handler == nil {
		return fmt.Errorf("tool %q handler must not be nil", definition.Name)
	}
	if !json.Valid(definition.Parameters) {
		return fmt.Errorf("tool %q parameters must be valid JSON", definition.Name)
	}

	var parameters map[string]json.RawMessage
	if err := json.Unmarshal(definition.Parameters, &parameters); err != nil || parameters == nil {
		return fmt.Errorf("tool %q parameters must be a JSON object", definition.Name)
	}
	if r.tools == nil {
		r.tools = make(map[string]registeredTool)
	}
	if _, exists := r.tools[definition.Name]; exists {
		return fmt.Errorf("tool %q is already registered", definition.Name)
	}

	r.tools[definition.Name] = registeredTool{
		definition: definition,
		handler:    handler,
	}
	return nil
}

func (r *Registry) Definitions() []ToolDefinition {
	definitions := make([]ToolDefinition, 0, len(r.tools))
	for _, tool := range r.tools {
		definitions = append(definitions, tool.definition)
	}
	sort.Slice(definitions, func(i, j int) bool {
		return definitions[i].Name < definitions[j].Name
	})
	return definitions
}

func (r *Registry) execute(ctx context.Context, call ToolCall) (string, error) {
	if strings.TrimSpace(call.Name) == "" {
		return "", ErrInvalidToolCall
	}
	tool, exists := r.tools[call.Name]
	if !exists {
		return "", ErrUnknownTool
	}
	if len(call.Arguments) == 0 || !json.Valid(call.Arguments) {
		return "", ErrInvalidToolInputs
	}

	var arguments map[string]json.RawMessage
	if err := json.Unmarshal(call.Arguments, &arguments); err != nil || arguments == nil {
		return "", ErrInvalidToolInputs
	}
	return tool.handler(ctx, call.Arguments)
}

type Config struct {
	MaxToolRounds int
	MaxToolCalls  int
	ToolTimeout   time.Duration
}

type Agent struct {
	model    Model
	registry *Registry
	config   Config
}

func New(model Model, registry *Registry, config Config) (*Agent, error) {
	if model == nil {
		return nil, errors.New("model must not be nil")
	}
	if registry == nil {
		return nil, errors.New("tool registry must not be nil")
	}
	if config.MaxToolRounds < 1 {
		return nil, errors.New("maximum tool rounds must be at least one")
	}
	if config.MaxToolCalls < 1 {
		return nil, errors.New("maximum tool calls must be at least one")
	}
	if config.ToolTimeout <= 0 {
		return nil, errors.New("tool timeout must be greater than zero")
	}

	return &Agent{
		model:    model,
		registry: registry,
		config:   config,
	}, nil
}

func (a *Agent) Run(ctx context.Context, prompt string) (string, error) {
	if ctx == nil {
		return "", errors.New("context must not be nil")
	}
	if strings.TrimSpace(prompt) == "" {
		return "", ErrEmptyPrompt
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	messages := []Message{{Role: RoleUser, Content: prompt}}
	toolCalls := 0
	//the main agentic loop
	for round := 0; ; round++ {
		response, err := a.model.Generate(ctx, messages, a.registry.Definitions())
		if err != nil {
			return "", fmt.Errorf("requesting model response: %w", err)
		}
		if len(response.ToolCalls) == 0 {
			if strings.TrimSpace(response.Text) == "" {
				return "", ErrEmptyModelReply
			}
			return response.Text, nil
		}
		if round >= a.config.MaxToolRounds {
			return "", ErrMaxToolRounds
		}
		if toolCalls+len(response.ToolCalls) > a.config.MaxToolCalls {
			return "", ErrMaxToolCalls
		}

		messages = append(messages, Message{
			Role:      RoleAssistant,
			Content:   response.Text,
			ToolCalls: response.ToolCalls,
		})

		for _, call := range response.ToolCalls {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			toolCtx, cancel := context.WithTimeout(ctx, a.config.ToolTimeout)
			result, err := a.registry.execute(toolCtx, call)
			cancel()
			if ctxErr := ctx.Err(); ctxErr != nil {
				return "", ctxErr
			}
			if err == nil {
				slog.Info("agent tool executed", "tool", call.Name, "tool_call_id", call.ID)
			}
			if err != nil {
				switch {
				case errors.Is(err, ErrUnknownTool):
					result = `{"error":"unknown_tool"}`
				case errors.Is(err, ErrInvalidToolCall), errors.Is(err, ErrInvalidToolInputs):
					result = `{"error":"invalid_tool_arguments"}`
				case errors.Is(err, context.DeadlineExceeded):
					result = `{"error":"tool_timeout"}`
				default:
					return "", fmt.Errorf("executing tool %q: %w", call.Name, err)
				}
			}

			messages = append(messages, Message{
				Role:       RoleTool,
				Content:    result,
				ToolCallID: call.ID,
				ToolName:   call.Name, //roletool when sending the request to the model whereas role assistant when the model asks harness for the tool calls
			})
			toolCalls++
		}
	}
}

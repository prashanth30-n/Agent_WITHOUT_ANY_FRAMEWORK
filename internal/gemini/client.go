package gemini

import (
	"agent-harness/internal/agent"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultBaseURL      = "https://generativelanguage.googleapis.com/v1beta"
	defaultHTTPTimeout  = 2 * time.Minute
	maxResponseBytes    = 1 << 20
	maxGenerateAttempts = 3
	retryBaseDelay      = 100 * time.Millisecond
	maxGenerateDuration = 3 * time.Minute
)

type Config struct {
	APIKey     string
	Model      string
	BaseURL    string
	HTTPClient *http.Client
}
type Client struct {
	apiKey     string
	model      string       //the model like gemini 3.5
	baseURL    string       // for prod and local it is different for testing we use a local test server
	httpClient *http.Client //client to make requests to the gemini servers
}

func NewClient(config Config) (*Client, error) {
	apiKey := strings.TrimSpace(config.APIKey)
	if apiKey == "" {
		return nil, errors.New("Gemini API key must not be empty")
	}
	model := strings.TrimSpace(config.Model)
	if model == "" {
		return nil, errors.New("Gemini model must not be empty")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(config.BaseURL), "/")
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	parsedURL, err := url.ParseRequestURI(baseURL)
	if err != nil || (parsedURL.Scheme != "https" && parsedURL.Scheme != "http" || parsedURL.Host == "" || parsedURL.RawQuery != "" || parsedURL.Fragment != "") {
		return nil, errors.New("Gemini base url must be an absolute HTTP(s) URL without a query or fragment")
	}
	httpClient := config.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{
			Timeout: defaultHTTPTimeout,
		}
	}
	return &Client{
		apiKey:     apiKey,
		model:      model,
		baseURL:    baseURL,
		httpClient: httpClient,
	}, nil

}

func (c *Client) Generate(ctx context.Context, messages []agent.Message, tools []agent.ToolDefinition) (agent.ModelResponse, error) {
	if ctx == nil {
		return agent.ModelResponse{}, errors.New("context must not be nil")
	}
	ctx, cancel := context.WithTimeout(ctx, maxGenerateDuration)
	defer cancel()
	requestBody, err := buildRequest(messages, tools)
	if err != nil {
		return agent.ModelResponse{}, err
	}
	body, err := json.Marshal(requestBody)
	if err != nil {
		return agent.ModelResponse{}, fmt.Errorf("encoding Gemini request: %w", err)
	}
	endpoint := c.baseURL + "/models/" + url.PathEscape(c.model) + ":generateContent"

	var response *http.Response
	for attempt := 1; attempt <= maxGenerateAttempts; attempt++ {
		request, err := http.NewRequestWithContext(
			ctx,
			http.MethodPost,
			endpoint,
			bytes.NewReader(body),
		)
		if err != nil {
			return agent.ModelResponse{}, fmt.Errorf("creating gemini request: %w", err)
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("x-goog-api-key", c.apiKey)
		response, err = c.httpClient.Do(request)
		if err != nil {
			return agent.ModelResponse{}, fmt.Errorf("sending gemini request: %w", err)
		}
		if response.StatusCode != http.StatusServiceUnavailable || attempt == maxGenerateAttempts {
			break
		}
		_ = response.Body.Close()
		delay := retryDelay(response.Header.Get("Retry-After"), attempt)
		if err := waitForRetry(ctx, delay); err != nil {
			return agent.ModelResponse{}, fmt.Errorf("waiting to retry Gemini request: %w", err)
		}
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return agent.ModelResponse{}, fmt.Errorf("reading gemini response %w", err)
	}
	if len(responseBody) > maxResponseBytes {
		return agent.ModelResponse{}, fmt.Errorf("Gemini response exceeds %d bytes", maxResponseBytes)
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return agent.ModelResponse{}, fmt.Errorf("Gemini API Returned HTTP %d: %s", response.StatusCode, strings.TrimSpace(string(responseBody)))
	}
	var decoded generateContentResponse
	if err := json.Unmarshal(responseBody, &decoded); err != nil {
		return agent.ModelResponse{}, fmt.Errorf("decoding Gemini response: %w", err)
	}
	if len(decoded.Candidates) == 0 {
		return agent.ModelResponse{}, errors.New("Gemini response contains no candidates")
	}
	result := agent.ModelResponse{}
	for _, responsePart := range decoded.Candidates[0].Content.Parts {
		result.Text += responsePart.Text
		if responsePart.FunctionCall == nil {
			continue
		}

		arguments := responsePart.FunctionCall.Args
		if len(arguments) == 0 {
			arguments = json.RawMessage(`{}`)
		}
		if !json.Valid(arguments) {
			return agent.ModelResponse{}, fmt.Errorf("Gemini returned invalid arguments for function %q", responsePart.FunctionCall.Name)
		}
		var providerMetadata json.RawMessage
		if responsePart.ThoughtSignature != "" {
			metadata, err := json.Marshal(map[string]string{
				"thoughtSignature": responsePart.ThoughtSignature,
			})
			if err != nil {
				return agent.ModelResponse{}, fmt.Errorf("encoding Gemini thought signature: %w", err)
			}
			providerMetadata = metadata
		}
		result.ToolCalls = append(result.ToolCalls, agent.ToolCall{
			ID:               responsePart.FunctionCall.ID,
			Name:             responsePart.FunctionCall.Name,
			Arguments:        arguments,
			ProviderMetadata: providerMetadata,
		})
	}
	return result, nil

}
func waitForRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
func retryDelay(retryAfter string, attempt int) time.Duration {
	if seconds, err := strconv.ParseInt(strings.TrimSpace(retryAfter), 10, 64); err == nil && seconds >= 0 {
		maxSeconds := int64(maxGenerateDuration / time.Second)
		if seconds > maxSeconds {
			return maxGenerateDuration
		}
		return time.Duration(seconds) * time.Second
	}

	if retryAt, err := http.ParseTime(retryAfter); err == nil {
		delay := time.Until(retryAt)
		if delay < 0 {
			return 0
		}
		if delay > maxGenerateDuration {
			return maxGenerateDuration
		}
		return delay
	}

	return retryBaseDelay * time.Duration(1<<(attempt-1))
}

func buildRequest(messages []agent.Message, tools []agent.ToolDefinition) (generateContentRequest, error) {
	request := generateContentRequest{
		Contents: make([]content, 0, len(messages)),
	}
	for _, message := range messages {
		item := content{}
		switch message.Role {
		//this can be understood through refering the gemini api rest reference doc this is how it expects the request to be
		case agent.RoleUser:
			item.Role = "user"
		case agent.RoleAssistant:
			item.Role = "model"
		case agent.RoleTool:
			item.Role = "user"
		default:
			return generateContentRequest{}, fmt.Errorf("unsupported message role %q", message.Role)

		}
		if message.Content != "" && message.Role != agent.RoleTool {
			item.Parts = append(item.Parts, part{Text: message.Content})
		}
		for _, call := range message.ToolCalls {
			arguments := call.Arguments
			if len(arguments) == 0 {
				arguments = json.RawMessage(`{}`)
			}
			if !json.Valid(arguments) {
				return generateContentRequest{}, fmt.Errorf("tool call %q has invalid JSON arguments", call.Name)
			}
			var metadata struct {
				ThoughtSignature string `json:"thoughtSignature"`
			}
			if len(call.ProviderMetadata) > 0 {
				if err := json.Unmarshal(call.ProviderMetadata, &metadata); err != nil {
					return generateContentRequest{}, fmt.Errorf(
						"tool call %q has invalid provider metadata: %w",
						call.Name,
						err,
					)
				}
			}
			item.Parts = append(item.Parts, part{
				ThoughtSignature: metadata.ThoughtSignature,
				FunctionCall: &functionCall{
					ID:   call.ID,
					Name: call.Name,
					Args: arguments,
					//id is optional in function call
				},
			})
		}
		if message.Role == agent.RoleTool {
			if strings.TrimSpace(message.ToolName) == "" {
				return generateContentRequest{}, errors.New("tool result must include a tool name")
			}
			item.Parts = append(item.Parts, part{
				FunctionResponse: &functionResponse{
					ID:       message.ToolCallID,
					Name:     message.ToolName,
					Response: toolOutput(message.Content),
				},
			})
		}
		request.Contents = append(request.Contents, item)
	}
	if len(tools) > 0 {
		declarations := make([]functionDeclaration, 0, len(tools))
		for _, tool := range tools {
			declarations = append(declarations, functionDeclaration{
				Name:        tool.Name,
				Description: tool.Description,
				Parameters:  tool.Parameters,
			})
		}
		request.Tools = []toolDeclaration{{FunctionDeclarations: declarations}}
	}
	return request, nil
}

func toolOutput(output string) json.RawMessage {
	var object map[string]json.RawMessage
	if json.Unmarshal([]byte(output), &object) == nil && object != nil {
		return json.RawMessage(output)
	}
	encoded, _ := json.Marshal(map[string]string{"output": output})
	return encoded
}

//the below struct are generated from refering the gemini api doc and example of responses are mentioned in the references.txt file

type generateContentRequest struct {
	Contents []content         `json:"contents"`
	Tools    []toolDeclaration `json:"tools,omitempty"`
}

type content struct {
	Role  string `json:"role,omitempty"`
	Parts []part `json:"parts"`
}
type part struct {
	Text             string            `json:"text,omitempty"`
	FunctionCall     *functionCall     `json:"functionCall,omitempty"`
	FunctionResponse *functionResponse `json:"functionResponse,omitempty"`
	ThoughtSignature string            `json:"thoughtSignature,omitempty"`
}

type functionCall struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
	//id is optional
	ID string `json:"id,omitempty"`
}
type functionResponse struct {
	Name     string          `json:"name"`
	Response json.RawMessage `json:"response"`
	ID       string          `json:"id,omitempty"`
}

type toolDeclaration struct {
	FunctionDeclarations []functionDeclaration `json:"functionDeclarations"`
}

type functionDeclaration struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type generateContentResponse struct {
	Candidates []candidate `json:"candidates"`
}

type candidate struct {
	Content content `json:"content"`
}

# Go Agent Harness

A small Go application that connects a Gemini model to a bounded agent loop and
a set of locally registered tools. It is built to make the main agent workflow
visible: the model requests a tool, the harness validates and runs it, and the
tool result is sent back to the model.

## Agent loop

![Agent loop diagram](<Screenshot 2026-12-16 225925.png>)

## Features

- `POST /chat` accepts a prompt and returns the model's response.
- `GET /health` reports whether the HTTP server is responding.
- Gemini REST adapter translates between the harness's Go types and Gemini's
  `generateContent` request and response format.
- Bounded agent loop limits tool rounds and total tool calls.
- Tool registry exposes only tools registered by the application.
- Built-in `current_time` tool returns the current UTC time in RFC3339 format.
- Built-in `calculator` tool supports add, subtract, multiply, and divide.
- Tool inputs are checked by the harness; invalid inputs and division by zero
  are rejected.
- Gemini function-call metadata, including `thoughtSignature`, is preserved
  across tool turns.
- Gemini HTTP 503 responses are retried up to three total attempts. The client
  honors a valid `Retry-After` header, otherwise uses short exponential
  backoff. The overall `Generate` call is capped at three minutes, subject to
  any earlier caller deadline.
- Response bodies from Gemini are limited to 1 MiB.


## Request flow

1. The HTTP handler validates the incoming prompt.
2. The agent starts a conversation with the user prompt and sends the available
   tool definitions to Gemini.
3. If Gemini returns tool calls, the agent dispatches them through the
   registered tool registry.
4. Tool results are added to the conversation and sent back to Gemini.
5. The agent returns the final text response to the HTTP handler.

The loop is bounded by the configuration in `cmd/server/main.go`. Each tool
execution also receives a timeout and the request context.

## Project layout

| Path | Purpose |
| --- | --- |
| `cmd/server/` | Application entry point: loads configuration, constructs the model client and agent, registers tools, and starts the HTTP server. |
| `internal/agent/` | Model-independent agent loop, conversation types, tool definitions and registry, execution limits, and tool error handling. |
| `internal/gemini/` | Gemini REST client, request/response mapping, function-call metadata preservation, response limits, and retry/deadline policy. |
| `internal/httpapi/` | Echo HTTP handler for `/chat`, including request validation, context propagation, and HTTP error mapping. |
| `internal/tools/` | Local tool implementations, currently the clock and calculator. |
| `.github/skills/` | Workspace-specific Copilot learning skill files; not required to run the application. |
| `go.mod`, `go.sum` | Go version and dependency definitions. |
| `.gitignore` | Ignores local environment files and common Go/editor/OS artifacts. |
| `notes.txt` | Personal learning notes; not used by the application. |

## Requirements

- Go 1.25 or newer.
- A Gemini API key and a model ID available to that key.

## Configuration and running

Create a `.env` file in the repository root for local development:

```dotenv
GEMINI_API_KEY=your_api_key
GEMINI_MODEL=your_supported_model_id
```

Do not commit `.env` or share its contents. The application loads it at startup
when present. Environment variables already set by the process take
precedence.

From the repository root:

```sh
go test ./...
go vet ./...
go run ./cmd/server
```

The server listens on port `8080`.

## API examples

Health check:

```sh
curl.exe -i http://localhost:8080/health
```

Chat request from Windows Command Prompt:

```cmd
curl.exe -i -X POST http://localhost:8080/chat -H "Content-Type: application/json" -d "{\"prompt\":\"Use the calculator tool to multiply 19 by 23. Reply with only the result.\"}"
```

A successful request returns HTTP 200 with a JSON body such as:

```json
{"response":"437"}
```

The model decides whether to call a tool. To verify that a tool ran, check the
server log for the successful tool execution entry; the model's response by
itself is not proof of tool execution. Requests to `/chat` call Gemini and may
use API quota.

## Current behavior and limitations

- Each `/chat` request starts a new agent run; conversation history is not
  persisted across separate HTTP requests.
- The server currently has no authentication, API rate limiting, or
  conversation storage.
- The server uses basic logging and does not yet include metrics, tracing, or
  graceful shutdown handling.
- Tools run inside the application process. Do not register tools that perform
  untrusted or destructive actions without appropriate authorization and
  isolation.

## Possible next additions

 
1. Add request-size, prompt-size, output-token, and conversation-context
   limits.
2. Add authentication, rate limiting, and concurrency controls for `/chat`.
3. Add persistent conversation IDs and isolated conversation storage.
4. Add evaluations for tool selection, tool-result handling, and response
   quality.
5. Add structured error types, metrics, tracing, and graceful server shutdown.
6. Implement an MCP server/client integration so the agent can discover and
   invoke external tools.


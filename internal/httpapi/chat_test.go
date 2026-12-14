package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
)

type fakeChatRunner struct {
	calls  int
	err    error
	prompt string
}

func (f *fakeChatRunner) Run(_ context.Context, prompt string) (string, error) {
	f.calls++
	f.prompt = prompt
	return "answer", f.err
}

func TestChatHandlerRejectBlankPrompt(t *testing.T) {
	runner := &fakeChatRunner{}
	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(`{"prompt":" "}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	recorder := httptest.NewRecorder()
	c := e.NewContext(req, recorder)
	if err := NewChatHandler(runner).Handle(c); err != nil {
		t.Fatal(err)
	}
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status= %d ,want %d", recorder.Code, http.StatusBadRequest)
	}
	if runner.calls != 0 {
		t.Fatalf("runner calls =%d,want 0,", runner.calls)
	}
}

func TestChatHandlerMapsDeadlineToGatewayTimeout(t *testing.T) {
	runner := &fakeChatRunner{
		err: context.DeadlineExceeded,
	}
	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(`{"prompt":"hello"}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	recorder := httptest.NewRecorder()
	c := e.NewContext(req, recorder)
	if err := NewChatHandler(runner).Handle(c); err != nil {
		t.Fatal(err)
	}
	if recorder.Code != http.StatusGatewayTimeout {
		t.Fatalf("status = %d,want %d", recorder.Code, http.StatusGatewayTimeout)
	}
	if runner.calls != 1 {
		t.Fatalf("runner calls =%d,want 1", runner.calls)
	}
}

func TestChatHandlerHideUpstreamError(t *testing.T) {
	runner := &fakeChatRunner{
		err: errors.New("upstream quota detail"),
	}
	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(`{"prompt":"hello"}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	recorder := httptest.NewRecorder()
	c := e.NewContext(req, recorder)
	if err := NewChatHandler(runner).Handle(c); err != nil {
		t.Fatal(err)
	}
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status =%d,want %d", recorder.Code, http.StatusServiceUnavailable)
	}
	if strings.Contains(recorder.Body.String(), "upstream quota detail") {
		t.Fatalf("response leaked upstream error: %s", recorder.Body.String())
	}
	if runner.calls != 1 {
		t.Fatalf("runner calls =%d, want ", runner.calls)
	}

}

func TestChatHandlerReturnsRunnerAnswer(t *testing.T) {
	runner := &fakeChatRunner{}
	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(`{"prompt":"hello"}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	recorder := httptest.NewRecorder()
	c := e.NewContext(req, recorder)
	if err := NewChatHandler(runner).Handle(c); err != nil {
		t.Fatal(err)
	}
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d ", recorder.Code, http.StatusOK)
	}
	var body struct {
		Response string `json:"response"`
	}
	if err := json.NewDecoder(recorder.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.Response != "answer" {
		t.Fatalf("response = %q want %q", body.Response, "answer")
	}
	if runner.calls != 1 || runner.prompt != "hello" {
		t.Fatalf("runner calls = %d, prompt = %q; want 1 call with hello", runner.calls, runner.prompt)
	}

}

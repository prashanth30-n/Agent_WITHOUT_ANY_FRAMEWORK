package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
)

type chatRequest struct {
	Prompt string `json:"prompt"`
}

type ChatRunner interface {
	Run(context.Context, string) (string, error)
}

type ChatHandler struct {
	runner ChatRunner
}

func NewChatHandler(runner ChatRunner) *ChatHandler {
	return &ChatHandler{
		runner: runner,
	}
}

func (h *ChatHandler) Handle(c echo.Context) error {
	var req chatRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{
			"error": "invalid request body",
		})
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{
			"error": "prompt is required",
		})
	}
	answer, err := h.runner.Run(c.Request().Context(), req.Prompt)
	if err != nil {
		if errors.Is(err, context.Canceled) && c.Request().Context().Err() != nil {
			return nil
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return c.JSON(http.StatusGatewayTimeout, map[string]string{
				"error": "agent request timed out",
			})
		}
		c.Logger().Errorf("agent run failed: %v", err)
		return c.JSON(http.StatusServiceUnavailable, map[string]string{
			"error": "agent temporarily unavailable",
		})
	}
	return c.JSON(http.StatusOK, map[string]string{
		"response": answer,
	})
}

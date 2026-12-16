package main

import (
	"agent-harness/internal/agent"
	"agent-harness/internal/gemini"
	"agent-harness/internal/httpapi"
	"agent-harness/internal/tools"
	"errors"
	"github.com/joho/godotenv"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/labstack/echo/v4"
)

func main() {
	e := echo.New()
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Fatalf("loading .env: %v", err)
	}
	modelClient, err := gemini.NewClient(gemini.Config{
		APIKey: os.Getenv("GEMINI_API_KEY"),
		Model:  os.Getenv("GEMINI_MODEL"),
	})
	if err != nil {
		e.Logger.Fatal(err) //fail fast if there are no api keys then there is no poin calling the gemini server
	}
	registry := agent.NewRegistry()
	if err := tools.RegisterClock(registry); err != nil {
		e.Logger.Fatal(err)
	}
	if err:=tools.RegisterCalculator(registry); err!=nil{
		e.Logger.Fatal(err)
	}
	assistant, err := agent.New(modelClient, registry, agent.Config{
		MaxToolRounds: 4,
		MaxToolCalls:  8,
		ToolTimeout:   10 * time.Second,
	})
	if err != nil {
		e.Logger.Fatal(err)
	}
	chatHandler := httpapi.NewChatHandler(assistant)
	e.POST("/chat", chatHandler.Handle)

	e.GET("/health", func(c echo.Context) error {
		return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
	})
	e.Logger.Fatal(e.Start(":8080"))
}

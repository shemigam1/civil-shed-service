package main

import (
	"net/http"

	"github.com/shemigami/civil-shed-service/internal/httpx"
	"github.com/shemigami/civil-shed-service/internal/version"
)

type statusResponse struct {
	Status   string `json:"status"`
	Version  string `json:"version"`
	Database string `json:"database"`
}

// status is the health check for the hosting platform: 200 when the database
// answers, 503 when it doesn't (the process keeps running either way).
func (app *application) status(w http.ResponseWriter, r *http.Request) error {
	resp := statusResponse{Status: "ok", Version: version.Get(), Database: "ok"}
	code := http.StatusOK

	if err := app.db.Healthy(r.Context()); err != nil {
		httpx.Logger(r.Context()).Warn("health check: database unreachable", "error", err)
		resp.Status, resp.Database = "degraded", "unreachable"
		code = http.StatusServiceUnavailable
	}

	return httpx.JSON(w, code, resp)
}

package web

import (
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/ratt3n/Outis-Agent/src/control"
	"github.com/ratt3n/Outis-Agent/src/domain"
	"github.com/ratt3n/Outis-Agent/src/settings"
)

//go:embed static/index.html
var staticFiles embed.FS

type Server struct {
	controller    *control.Controller
	modelSettings settings.Store
}

func NewServer(controller *control.Controller, stores ...settings.Store) *Server {
	var modelSettings settings.Store
	if len(stores) > 0 {
		modelSettings = stores[0]
	}
	return &Server{controller: controller, modelSettings: modelSettings}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleHealth)
	mux.HandleFunc("/api/settings", s.handleSettings)
	mux.HandleFunc("/api/runs", s.handleRuns)
	mux.HandleFunc("/api/runs/", s.handleRun)
	mux.HandleFunc("/", s.handleIndex)
	return mux
}

type updateSettingsRequest struct {
	APIKey    string `json:"api_key"`
	BaseURL   string `json:"base_url"`
	ModelName string `json:"model"`
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	if s == nil || s.modelSettings == nil {
		writeError(w, http.StatusServiceUnavailable, "model settings are not configured")
		return
	}
	switch r.Method {
	case http.MethodGet:
		public, err := s.modelSettings.Public()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "read model settings failed")
			return
		}
		writeJSON(w, http.StatusOK, public)
	case http.MethodPut:
		var input updateSettingsRequest
		if err := readJSON(r, &input); err != nil {
			writeError(w, http.StatusBadRequest, "invalid model settings request")
			return
		}
		if err := s.modelSettings.Update(settings.Update{
			APIKey:    input.APIKey,
			BaseURL:   input.BaseURL,
			ModelName: input.ModelName,
		}); err != nil {
			writeError(w, http.StatusBadRequest, "save model settings failed")
			return
		}
		public, err := s.modelSettings.Public()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "read model settings failed")
			return
		}
		writeJSON(w, http.StatusOK, public)
	default:
		methodNotAllowed(w)
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type createRunRequest struct {
	TargetHost string          `json:"target_host"`
	Identity   domain.Identity `json:"identity"`
}

func (s *Server) handleRuns(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var input createRunRequest
	if err := readJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid run request")
		return
	}
	run, err := s.controller.CreateRun(input.TargetHost, input.Identity)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, run)
}

func (s *Server) handleRun(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/runs/"), "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		writeError(w, http.StatusNotFound, "run not found")
		return
	}
	runID := parts[0]
	if len(parts) == 1 {
		if r.Method != http.MethodGet {
			methodNotAllowed(w)
			return
		}
		run, err := s.controller.GetRun(runID)
		if err != nil {
			writeError(w, http.StatusNotFound, "run not found")
			return
		}
		writeJSON(w, http.StatusOK, run)
		return
	}
	if len(parts) != 2 {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	switch parts[1] {
	case "events":
		if r.Method != http.MethodGet {
			methodNotAllowed(w)
			return
		}
		s.handleEvents(w, r, runID)
	case "start":
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		s.handleStart(w, r, runID)
	case "auth":
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		s.handleAuth(w, r, runID)
	case "input":
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		s.handleInput(w, r, runID)
	case "stop":
		if r.Method != http.MethodPost {
			methodNotAllowed(w)
			return
		}
		if err := s.controller.Stop(runID); err != nil {
			writeError(w, http.StatusNotFound, "run not found")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "stopped"})
	default:
		writeError(w, http.StatusNotFound, "endpoint not found")
	}
}

type startRequest struct {
	Input string `json:"input"`
}

func (s *Server) handleStart(w http.ResponseWriter, r *http.Request, runID string) {
	var input startRequest
	if err := readJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid start request")
		return
	}
	if err := s.controller.Start(runID, input.Input); err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		writeError(w, status, err.Error())
		return
	}
	run, err := s.controller.GetRun(runID)
	if err != nil {
		writeError(w, http.StatusNotFound, "run not found")
		return
	}
	writeJSON(w, http.StatusAccepted, run)
}

func (s *Server) handleAuth(w http.ResponseWriter, r *http.Request, runID string) {
	var input control.AuthInput
	if err := readJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid auth request")
		return
	}
	if err := s.controller.SubmitAuth(runID, input); err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		writeError(w, status, err.Error())
		return
	}
	run, err := s.controller.GetRun(runID)
	if err != nil {
		writeError(w, http.StatusNotFound, "run not found")
		return
	}
	writeJSON(w, http.StatusAccepted, run)
}

type inputRequest struct {
	Input string `json:"input"`
}

func (s *Server) handleInput(w http.ResponseWriter, r *http.Request, runID string) {
	var input inputRequest
	if err := readJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid input request")
		return
	}
	if err := s.controller.SubmitUserInput(runID, input.Input); err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		writeError(w, status, err.Error())
		return
	}
	run, err := s.controller.GetRun(runID)
	if err != nil {
		writeError(w, http.StatusNotFound, "run not found")
		return
	}
	writeJSON(w, http.StatusAccepted, run)
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request, runID string) {
	channel, cancel, err := s.controller.Subscribe(runID)
	if err != nil {
		writeError(w, http.StatusNotFound, "run not found")
		return
	}
	defer cancel()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming is not supported")
		return
	}
	lastID := parseLastEventID(r)
	seen := make(map[uint64]struct{})
	for _, event := range s.controller.Events(runID) {
		if event.Sequence <= lastID {
			continue
		}
		if err := writeSSE(w, flusher, event); err != nil {
			return
		}
		seen[event.Sequence] = struct{}{}
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case event, ok := <-channel:
			if !ok {
				return
			}
			if _, alreadySent := seen[event.Sequence]; alreadySent || event.Sequence <= lastID {
				continue
			}
			if err := writeSSE(w, flusher, event); err != nil {
				return
			}
			seen[event.Sequence] = struct{}{}
		}
	}
}

func writeSSE(w http.ResponseWriter, flusher http.Flusher, event domain.Event) error {
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", event.Sequence, event.Kind, data)
	flusher.Flush()
	return nil
}

func parseLastEventID(r *http.Request) uint64 {
	value := strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	if value == "" {
		value = strings.TrimSpace(r.URL.Query().Get("last_event_id"))
	}
	parsed, _ := strconv.ParseUint(value, 10, 64)
	return parsed
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || r.URL.Path != "/" {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	data, err := staticFiles.ReadFile("static/index.html")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "static page unavailable")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(data)
}

func readJSON(r *http.Request, target any) error {
	defer r.Body.Close()
	decoder := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func methodNotAllowed(w http.ResponseWriter) {
	writeError(w, http.StatusMethodNotAllowed, "method not allowed")
}

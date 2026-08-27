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

// NewServer 创建 Web 路由；模型设置存储可选，缺失时只禁用设置接口而不影响健康检查。
func NewServer(controller *control.Controller, stores ...settings.Store) *Server {
	var modelSettings settings.Store
	if len(stores) > 0 {
		modelSettings = stores[0]
	}
	return &Server{controller: controller, modelSettings: modelSettings}
}

// Handler 返回包含健康检查、设置、Run 控制、SSE 事件和静态页面的本地 HTTP 处理器。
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

// handleSettings 读取或更新模型配置；响应只返回 API key 是否配置及其来源，不返回原文。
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

// handleHealth 提供无副作用的本地存活检查，并限制为 GET 请求。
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

// handleRuns 创建一个精确目标和隔离身份的 Run，并返回控制面生成的关联 ID。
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

// handleRun 分发指定 Run 的查询、启动、认证恢复、用户输入、事件订阅和停止操作。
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

// handleStart 校验初始任务并异步启动 Run，立即返回当前生命周期状态。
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

// handleAuth 接收密码、原始 Cookie 或手动登录决定，并把输入交给控制面按需持久化和恢复。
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

// handleInput 提交非认证中断所需的有限文本，避免 UI 直接触碰 Agent 内部状态。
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

// handleEvents 先重放历史事件再订阅实时事件，并通过 Last-Event-ID 支持断线续传。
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

// writeSSE 将单个已脱敏事件编码为 SSE 帧并立即刷新，供本地 UI 实时展示。
func writeSSE(w http.ResponseWriter, flusher http.Flusher, event domain.Event) error {
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", event.Sequence, event.Kind, data)
	flusher.Flush()
	return nil
}

// parseLastEventID 从请求头或查询参数读取断线续传序列号，非法值按零处理。
func parseLastEventID(r *http.Request) uint64 {
	value := strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	if value == "" {
		value = strings.TrimSpace(r.URL.Query().Get("last_event_id"))
	}
	parsed, _ := strconv.ParseUint(value, 10, 64)
	return parsed
}

// handleIndex 返回嵌入的本地 UI，其他路径交由 API 路由或 404 处理。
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

// readJSON 限制请求体大小并拒绝未知字段，避免控制面接受未审计的输入结构。
func readJSON(r *http.Request, target any) error {
	defer r.Body.Close()
	decoder := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	return nil
}

// writeJSON 统一写入 JSON 响应头和状态码，调用方无需重复处理编码错误。
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// writeError 以稳定 JSON 形状返回 HTTP 错误，消息应已在控制面完成脱敏。
func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

// methodNotAllowed 返回统一的 405 响应，避免各路由自行拼接错误格式。
func methodNotAllowed(w http.ResponseWriter) {
	writeError(w, http.StatusMethodNotAllowed, "method not allowed")
}

package control

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ratt3n/Outis-Agent/src/credentials"
	"github.com/ratt3n/Outis-Agent/src/domain"
	"github.com/ratt3n/Outis-Agent/src/report"
	"github.com/ratt3n/Outis-Agent/src/runtime"
)

type Engine interface {
	Start(context.Context, domain.Run, string, string) (runtime.Stream, error)
	Resume(context.Context, domain.Run, string, string, any) (runtime.Stream, error)
}

// EventSecretSource 仅向控制面提供运行时秘密以便在事件、错误和报告对用户可见前完成脱敏。
type EventSecretSource interface {
	EventSecrets() []string
}

type EngineFactory interface {
	New(context.Context, domain.Run) (Engine, error)
}

type EngineFactoryFunc func(context.Context, domain.Run) (Engine, error)

// New 调用函数形式的引擎工厂，便于在控制面测试中注入可控实现。
func (f EngineFactoryFunc) New(ctx context.Context, run domain.Run) (Engine, error) {
	return f(ctx, run)
}

type Config struct {
	EventStore      *domain.MemoryEventStore
	CredentialStore credentials.Store
	EngineFactory   EngineFactory
	ReportDir       string
}

type Controller struct {
	mu             sync.Mutex
	runs           map[string]*runState
	events         *domain.MemoryEventStore
	credentials    credentials.Store
	factory        EngineFactory
	reportDir      string
	subscribers    map[string]map[uint64]chan domain.Event
	nextSubscriber uint64
}

type runState struct {
	run         domain.Run
	engine      Engine
	secrets     []string
	cancel      context.CancelFunc
	interruptID string
}

// New 创建 Run 控制面并初始化事件订阅和凭据边界；实际引擎按 Run 延迟创建。
func New(cfg Config) (*Controller, error) {
	events := cfg.EventStore
	if events == nil {
		events = domain.NewMemoryEventStore()
	}
	return &Controller{
		runs:        make(map[string]*runState),
		events:      events,
		credentials: cfg.CredentialStore,
		factory:     cfg.EngineFactory,
		reportDir:   strings.TrimSpace(cfg.ReportDir),
		subscribers: make(map[string]map[uint64]chan domain.Event),
	}, nil
}

// CreateRun 校验精确目标和身份，预加载最近凭据引用并记录 Run 创建事件。
func (c *Controller) CreateRun(targetHost string, identity domain.Identity) (domain.Run, error) {
	if c == nil {
		return domain.Run{}, fmt.Errorf("controller is nil")
	}
	scope, err := domain.NewScope(targetHost)
	if err != nil {
		return domain.Run{}, err
	}
	if !identity.Valid() {
		return domain.Run{}, fmt.Errorf("invalid identity %q", identity)
	}
	now := time.Now().UTC()
	run := domain.Run{
		ID:        newRunID(),
		Scope:     scope,
		Identity:  identity,
		State:     domain.RunCreated,
		CreatedAt: now,
		UpdatedAt: now,
		Turn: domain.Turn{
			ID:        newTurnID(),
			State:     domain.TurnIdle,
			UpdatedAt: now,
		},
	}
	if latest, ok := c.credentials.(credentials.LatestStore); ok {
		ref, found, err := latest.Latest(identity)
		if err != nil {
			return domain.Run{}, fmt.Errorf("load latest credential: %w", err)
		}
		if found {
			run.CredentialRef = string(ref)
		}
	}
	var engine Engine
	var secrets []string
	if c.factory != nil {
		engine, err = c.factory.New(context.Background(), run)
		if err != nil {
			return domain.Run{}, fmt.Errorf("create run engine: %w", err)
		}
		if source, ok := engine.(EventSecretSource); ok {
			secrets = append([]string(nil), source.EventSecrets()...)
		}
	}
	if err := run.Validate(); err != nil {
		return domain.Run{}, err
	}
	c.mu.Lock()
	c.runs[run.ID] = &runState{run: run, engine: engine, secrets: secrets}
	c.mu.Unlock()
	if err := c.record(domain.Event{
		RunID:    run.ID,
		TurnID:   run.Turn.ID,
		Identity: run.Identity,
		Kind:     domain.EventRunCreated,
		Message:  "run created",
		Data: map[string]any{
			"target_host": run.Scope.TargetHost,
			"identity":    run.Identity,
		},
	}); err != nil {
		return domain.Run{}, err
	}
	return cloneRun(run), nil
}

// GetRun 返回指定 Run 的副本，避免调用方在控制面锁外修改生命周期状态。
func (c *Controller) GetRun(runID string) (domain.Run, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	state, ok := c.runs[runID]
	if !ok {
		return domain.Run{}, fmt.Errorf("run %q not found", runID)
	}
	return cloneRun(state.run), nil
}

// Events 返回指定 Run 的事件快照，用于报告生成和 SSE 初始重放。
func (c *Controller) Events(runID string) []domain.Event {
	if c == nil || c.events == nil {
		return nil
	}
	return c.events.EventsForRun(runID)
}

// EventSink 返回工具共用的控制面事件出口，使工具事件经过同一脱敏和 SSE 广播路径。
func (c *Controller) EventSink() domain.EventSink {
	if c == nil {
		return nil
	}
	return controllerEventSink{controller: c}
}

type controllerEventSink struct {
	controller *Controller
}

// Append 将工具事件交给控制器统一脱敏、存储并广播给订阅者。
func (s controllerEventSink) Append(event domain.Event) (domain.Event, error) {
	if s.controller == nil {
		return domain.Event{}, fmt.Errorf("controller event sink is not configured")
	}
	return s.controller.recordEvent(event)
}

// Subscribe 注册有界事件通道并返回取消函数；取消函数可重复调用且负责关闭通道。
func (c *Controller) Subscribe(runID string) (<-chan domain.Event, func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.runs[runID]; !ok {
		return nil, nil, fmt.Errorf("run %q not found", runID)
	}
	c.nextSubscriber++
	id := c.nextSubscriber
	channel := make(chan domain.Event, 64)
	if c.subscribers[runID] == nil {
		c.subscribers[runID] = make(map[uint64]chan domain.Event)
	}
	c.subscribers[runID][id] = channel
	cancel := func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if subscribers := c.subscribers[runID]; subscribers != nil {
			if existing, ok := subscribers[id]; ok {
				delete(subscribers, id)
				close(existing)
			}
		}
	}
	return channel, cancel, nil
}

// Start 将新建 Run 切到 active/running，并在后台消费 Agent 流直至完成或中断。
func (c *Controller) Start(runID, input string) error {
	input = strings.TrimSpace(input)
	if input == "" {
		return fmt.Errorf("input is required")
	}
	c.mu.Lock()
	state, ok := c.runs[runID]
	if !ok {
		c.mu.Unlock()
		return fmt.Errorf("run %q not found", runID)
	}
	if state.run.State != domain.RunCreated {
		c.mu.Unlock()
		return fmt.Errorf("run %q is already %s", runID, state.run.State)
	}
	if state.engine == nil {
		c.mu.Unlock()
		return fmt.Errorf("run engine is not configured")
	}
	if err := domain.TransitionRun(state.run.State, domain.RunActive); err != nil {
		c.mu.Unlock()
		return err
	}
	if err := domain.TransitionTurn(state.run.Turn.State, domain.TurnRunning); err != nil {
		c.mu.Unlock()
		return err
	}
	now := time.Now().UTC()
	state.run.State = domain.RunActive
	state.run.Turn.State = domain.TurnRunning
	state.run.Turn.StartedAt = now
	state.run.UpdatedAt = now
	ctx, cancel := context.WithCancel(context.Background())
	state.cancel = cancel
	run := cloneRun(state.run)
	engine := state.engine
	c.mu.Unlock()

	if err := c.recordState(run); err != nil {
		cancel()
		return err
	}
	userMessage := input
	if len(userMessage) > 8192 {
		userMessage = userMessage[:8192] + "...[truncated]"
	}
	if err := c.record(domain.Event{
		RunID:    run.ID,
		TurnID:   run.Turn.ID,
		Identity: run.Identity,
		Kind:     domain.EventMessage,
		Message:  userMessage,
		Data:     map[string]any{"role": "user", "content": userMessage},
	}); err != nil {
		cancel()
		return err
	}
	stream, err := engine.Start(ctx, run, run.ID, input)
	if err != nil {
		err = c.redactError(runID, err)
		c.fail(runID, err)
		return err
	}
	go c.drain(runID, stream, cancel)
	return nil
}

type AuthInput struct {
	Username     string `json:"username"`
	Password     string `json:"password"`
	CookieHeader string `json:"cookie_header"`
	ManualLogin  bool   `json:"manual_login"`
}

// SubmitAuth 接收用户选择的密码、原始 Cookie 或手动登录结果，按需持久化秘密后恢复认证中断。
func (c *Controller) SubmitAuth(runID string, input AuthInput) error {
	if strings.TrimSpace(input.Username) == "" && strings.TrimSpace(input.Password) == "" && strings.TrimSpace(input.CookieHeader) == "" && !input.ManualLogin {
		return fmt.Errorf("provide username/password, cookie_header, or manual_login")
	}
	c.mu.Lock()
	state, ok := c.runs[runID]
	if !ok {
		c.mu.Unlock()
		return fmt.Errorf("run %q not found", runID)
	}
	if state.run.Turn.State != domain.TurnWaitingAuth && state.run.Turn.State != domain.TurnWaitingUser {
		c.mu.Unlock()
		return fmt.Errorf("run %q is not waiting for authentication", runID)
	}
	engine := state.engine
	run := cloneRun(state.run)
	interruptID := state.interruptID
	c.mu.Unlock()

	var ref credentials.CredentialRef
	if input.Username != "" || input.Password != "" || input.CookieHeader != "" {
		if c.credentials == nil {
			return fmt.Errorf("credential store is not configured")
		}
		var err error
		ref, err = c.credentials.Save(run.Identity, credentials.Credential{
			Username:     input.Username,
			Password:     input.Password,
			CookieHeader: input.CookieHeader,
		})
		if err != nil {
			return fmt.Errorf("save credential: %w", err)
		}
	}

	c.mu.Lock()
	state, ok = c.runs[runID]
	if !ok {
		c.mu.Unlock()
		return fmt.Errorf("run %q not found", runID)
	}
	if state.run.Turn.State != domain.TurnWaitingAuth && state.run.Turn.State != domain.TurnWaitingUser {
		c.mu.Unlock()
		return fmt.Errorf("run %q is no longer waiting for authentication", runID)
	}
	if ref != "" {
		state.run.CredentialRef = string(ref)
	}
	if err := domain.TransitionTurn(state.run.Turn.State, domain.TurnRunning); err != nil {
		c.mu.Unlock()
		return err
	}
	now := time.Now().UTC()
	state.run.Turn.State = domain.TurnRunning
	state.run.Turn.UpdatedAt = now
	state.run.UpdatedAt = now
	run = cloneRun(state.run)
	c.mu.Unlock()

	method := "manual_login"
	if ref != "" {
		method = "stored_credential"
	}
	if err := c.record(domain.Event{
		RunID:    run.ID,
		TurnID:   run.Turn.ID,
		Identity: run.Identity,
		Kind:     domain.EventAuthSaved,
		Message:  "authentication input accepted",
		Data:     map[string]any{"method": method},
	}); err != nil {
		return err
	}
	if err := c.record(domain.Event{
		RunID:    run.ID,
		TurnID:   run.Turn.ID,
		Identity: run.Identity,
		Kind:     domain.EventTurnState,
		Message:  string(domain.TurnRunning),
		Data:     map[string]any{"state": domain.TurnRunning},
	}); err != nil {
		return err
	}
	if engine == nil {
		return fmt.Errorf("run engine is not configured")
	}
	data := domain.AuthResume{
		ManualLogin:   input.ManualLogin,
		CredentialRef: string(ref),
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.mu.Lock()
	if state, ok := c.runs[runID]; ok {
		state.cancel = cancel
	}
	c.mu.Unlock()
	stream, err := engine.Resume(ctx, run, run.ID, interruptID, data)
	if err != nil {
		cancel()
		err = c.redactError(runID, err)
		c.fail(runID, err)
		return err
	}
	go c.drain(runID, stream, cancel)
	return nil
}

// SubmitUserInput 恢复非认证 StatefulInterrupt，并限制写入事件和 Agent 的文本长度。
func (c *Controller) SubmitUserInput(runID, input string) error {
	input = strings.TrimSpace(input)
	if input == "" {
		return fmt.Errorf("input is required")
	}
	c.mu.Lock()
	state, ok := c.runs[runID]
	if !ok {
		c.mu.Unlock()
		return fmt.Errorf("run %q not found", runID)
	}
	if state.run.Turn.State != domain.TurnWaitingUser {
		c.mu.Unlock()
		return fmt.Errorf("run %q is not waiting for user input", runID)
	}
	if state.engine == nil {
		c.mu.Unlock()
		return fmt.Errorf("run engine is not configured")
	}
	if err := domain.TransitionTurn(state.run.Turn.State, domain.TurnRunning); err != nil {
		c.mu.Unlock()
		return err
	}
	now := time.Now().UTC()
	state.run.Turn.State = domain.TurnRunning
	state.run.Turn.UpdatedAt = now
	state.run.UpdatedAt = now
	run := cloneRun(state.run)
	engine := state.engine
	interruptID := state.interruptID
	c.mu.Unlock()

	if err := c.recordState(run); err != nil {
		return err
	}
	if len(input) > 8192 {
		input = input[:8192] + "...[truncated]"
	}
	if err := c.record(domain.Event{
		RunID:    run.ID,
		TurnID:   run.Turn.ID,
		Identity: run.Identity,
		Kind:     domain.EventMessage,
		Message:  input,
		Data:     map[string]any{"role": "user", "content": input},
	}); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.mu.Lock()
	if state, ok := c.runs[runID]; ok {
		state.cancel = cancel
	}
	c.mu.Unlock()
	stream, err := engine.Resume(ctx, run, run.ID, interruptID, input)
	if err != nil {
		cancel()
		err = c.redactError(runID, err)
		c.fail(runID, err)
		return err
	}
	go c.drain(runID, stream, cancel)
	return nil
}

// Stop 取消尚未终止的 Run 并记录 canceled 状态；已终止 Run 可安全重复停止。
func (c *Controller) Stop(runID string) error {
	c.mu.Lock()
	state, ok := c.runs[runID]
	if !ok {
		c.mu.Unlock()
		return fmt.Errorf("run %q not found", runID)
	}
	if state.run.State == domain.RunCompleted || state.run.State == domain.RunFailed || state.run.State == domain.RunCanceled {
		c.mu.Unlock()
		return nil
	}
	if state.run.State == domain.RunCreated {
		state.run.State = domain.RunCanceled
		state.run.Turn.State = domain.TurnCanceled
	} else {
		if err := domain.TransitionRun(state.run.State, domain.RunCanceled); err != nil {
			c.mu.Unlock()
			return err
		}
		state.run.State = domain.RunCanceled
		state.run.Turn.State = domain.TurnCanceled
	}
	state.run.UpdatedAt = time.Now().UTC()
	if state.cancel != nil {
		state.cancel()
	}
	run := cloneRun(state.run)
	c.mu.Unlock()
	return c.recordState(run)
}

// RecordCandidate 保存候选结果并发出事件；状态必须属于最简候选契约。
func (c *Controller) RecordCandidate(runID string, candidate domain.CandidateResult) error {
	if !candidate.Status.Valid() {
		return fmt.Errorf("invalid candidate status %q", candidate.Status)
	}
	c.mu.Lock()
	state, ok := c.runs[runID]
	if !ok {
		c.mu.Unlock()
		return fmt.Errorf("run %q not found", runID)
	}
	candidate.UpdatedAt = time.Now().UTC()
	state.run.Candidate = candidate
	state.run.UpdatedAt = candidate.UpdatedAt
	run := cloneRun(state.run)
	c.mu.Unlock()
	return c.record(domain.Event{
		RunID:    run.ID,
		TurnID:   run.Turn.ID,
		Identity: run.Identity,
		Kind:     domain.EventCandidate,
		Message:  string(candidate.Status),
		Data:     map[string]any{"candidate": candidate},
	})
}

// drain 消费一个 Agent 流，把消息和中断转换为控制面状态；流结束即生成候选和报告。
func (c *Controller) drain(runID string, stream runtime.Stream, cancel context.CancelFunc) {
	if cancel != nil {
		defer cancel()
	}
	if stream == nil {
		c.fail(runID, fmt.Errorf("run engine returned a nil stream"))
		return
	}
	for {
		event, ok := stream.Next()
		if !ok {
			c.complete(runID)
			return
		}
		if event.Err != nil {
			c.fail(runID, event.Err)
			return
		}
		if event.Content != "" {
			c.recordAgentMessage(runID, event)
		}
		if event.Interrupted {
			c.waitForInput(runID, event)
			return
		}
	}
}

// recordAgentMessage 截断并记录 Agent 输出，工具名保留用于实时日志而不写入秘密。
func (c *Controller) recordAgentMessage(runID string, event runtime.Event) {
	run, err := c.GetRun(runID)
	if err != nil {
		return
	}
	content := event.Content
	if len(content) > 8192 {
		content = content[:8192] + "...[truncated]"
	}
	data := map[string]any{"role": event.Role, "content": content}
	if event.ToolName != "" {
		data["tool_name"] = event.ToolName
	}
	_ = c.record(domain.Event{
		RunID:    run.ID,
		TurnID:   run.Turn.ID,
		Identity: run.Identity,
		Kind:     domain.EventMessage,
		Message:  content,
		Data:     data,
	})
}

// waitForInput 将 Agent 中断映射为 waiting_auth 或 waiting_user，并保存恢复所需中断 ID。
func (c *Controller) waitForInput(runID string, event runtime.Event) {
	c.mu.Lock()
	state, ok := c.runs[runID]
	if !ok || state.run.State != domain.RunActive {
		c.mu.Unlock()
		return
	}
	if event.Auth != nil {
		_ = domain.TransitionTurn(state.run.Turn.State, domain.TurnWaitingAuth)
		state.run.Turn.State = domain.TurnWaitingAuth
	} else {
		_ = domain.TransitionTurn(state.run.Turn.State, domain.TurnWaitingUser)
		state.run.Turn.State = domain.TurnWaitingUser
	}
	state.interruptID = event.InterruptID
	state.run.Turn.UpdatedAt = time.Now().UTC()
	state.run.UpdatedAt = state.run.Turn.UpdatedAt
	run := cloneRun(state.run)
	c.mu.Unlock()
	_ = c.recordState(run)
	if event.Auth != nil {
		_ = c.record(domain.Event{
			RunID:    run.ID,
			TurnID:   run.Turn.ID,
			Identity: run.Identity,
			Kind:     domain.EventAuth,
			Message:  event.Auth.Message,
			Data:     map[string]any{"request": event.Auth},
		})
	}
}

// complete 将活动 Run 标记为完成，补齐最小观察结果并写出 JSON/Markdown 报告。
func (c *Controller) complete(runID string) {
	c.mu.Lock()
	state, ok := c.runs[runID]
	if !ok || state.run.State != domain.RunActive {
		c.mu.Unlock()
		return
	}
	_ = domain.TransitionRun(state.run.State, domain.RunCompleted)
	state.run.State = domain.RunCompleted
	if state.run.Turn.State == domain.TurnRunning {
		state.run.Turn.State = domain.TurnCompleted
	}
	if !state.run.Candidate.Status.Valid() {
		state.run.Candidate = domain.CandidateResult{
			Status:    domain.CandidateObserved,
			Summary:   "The agent completed the run; review the recorded observations.",
			UpdatedAt: time.Now().UTC(),
		}
	}
	state.run.UpdatedAt = time.Now().UTC()
	run := cloneRun(state.run)
	c.mu.Unlock()
	_ = c.recordState(run)
	if run.Candidate.Status == domain.CandidateObserved {
		_ = c.record(domain.Event{
			RunID:    run.ID,
			TurnID:   run.Turn.ID,
			Identity: run.Identity,
			Kind:     domain.EventCandidate,
			Message:  run.Candidate.Summary,
			Data:     map[string]any{"candidate": run.Candidate},
		})
	}
	if err := c.writeReports(run); err != nil {
		_ = c.record(domain.Event{
			RunID:    run.ID,
			TurnID:   run.Turn.ID,
			Identity: run.Identity,
			Kind:     domain.EventError,
			Message:  err.Error(),
		})
	}
}

// writeReports 按 Run ID 写出两种最简报告，并发布报告路径事件供 UI 展示。
func (c *Controller) writeReports(run domain.Run) error {
	if c.reportDir == "" {
		return nil
	}
	document := report.NewDocument(run, c.Events(run.ID))
	jsonPath := filepath.Join(c.reportDir, run.ID+".json")
	if err := report.WriteJSON(jsonPath, document); err != nil {
		return err
	}
	markdownPath := filepath.Join(c.reportDir, run.ID+".md")
	if err := report.WriteMarkdown(markdownPath, document); err != nil {
		return err
	}
	return c.record(domain.Event{
		RunID:    run.ID,
		TurnID:   run.Turn.ID,
		Identity: run.Identity,
		Kind:     domain.EventReport,
		Message:  "minimal reports written",
		Data: map[string]any{
			"json_path":     jsonPath,
			"markdown_path": markdownPath,
		},
	})
}

// fail 将非终态 Run 标记为失败并记录脱敏后的错误；已取消或完成的 Run 不会被覆盖。
func (c *Controller) fail(runID string, cause error) {
	c.mu.Lock()
	state, ok := c.runs[runID]
	if !ok || state.run.State == domain.RunCanceled || state.run.State == domain.RunCompleted {
		c.mu.Unlock()
		return
	}
	if state.run.State == domain.RunCreated {
		state.run.State = domain.RunFailed
	} else {
		_ = domain.TransitionRun(state.run.State, domain.RunFailed)
		state.run.State = domain.RunFailed
	}
	state.run.Turn.State = domain.TurnFailed
	state.run.UpdatedAt = time.Now().UTC()
	run := cloneRun(state.run)
	c.mu.Unlock()
	_ = c.recordState(run)
	_ = c.record(domain.Event{RunID: run.ID, TurnID: run.Turn.ID, Identity: run.Identity, Kind: domain.EventError, Message: cause.Error()})
}

// recordState 连续记录 Run 和 Turn 状态，保持 UI 能按事件顺序重建生命周期。
func (c *Controller) recordState(run domain.Run) error {
	if err := c.record(domain.Event{
		RunID:    run.ID,
		TurnID:   run.Turn.ID,
		Identity: run.Identity,
		Kind:     domain.EventRunState,
		Message:  string(run.State),
		Data:     map[string]any{"run_state": run.State, "turn_state": run.Turn.State},
	}); err != nil {
		return err
	}
	return c.record(domain.Event{
		RunID:    run.ID,
		TurnID:   run.Turn.ID,
		Identity: run.Identity,
		Kind:     domain.EventTurnState,
		Message:  string(run.Turn.State),
		Data:     map[string]any{"state": run.Turn.State},
	})
}

// record 记录一个事件并忽略调用方对存储返回副本的需求。
func (c *Controller) record(event domain.Event) error {
	_, err := c.recordEvent(event)
	return err
}

// recordEvent 在存储前执行秘密脱敏，再把事件广播给当前 Run 的订阅者。
func (c *Controller) recordEvent(event domain.Event) (domain.Event, error) {
	event = c.redactEvent(event)
	stored, err := c.events.Append(event)
	if err != nil {
		return domain.Event{}, err
	}
	c.mu.Lock()
	for _, subscriber := range c.subscribers[event.RunID] {
		select {
		case subscriber <- stored:
		default:
		}
	}
	c.mu.Unlock()
	return stored, nil
}

// redactEvent 根据 Run 身份解析凭据并脱敏消息、数据及运行时登记的秘密。
func (c *Controller) redactEvent(event domain.Event) domain.Event {
	if c == nil || event.RunID == "" {
		return event
	}
	c.mu.Lock()
	state, ok := c.runs[event.RunID]
	var identity domain.Identity
	var ref credentials.CredentialRef
	var secrets []string
	if ok {
		identity = state.run.Identity
		ref = credentials.CredentialRef(state.run.CredentialRef)
		secrets = append([]string(nil), state.secrets...)
	}
	c.mu.Unlock()
	if !ok {
		return event
	}
	var credential credentials.Credential
	if c.credentials != nil && ref != "" {
		resolved, err := c.credentials.Resolve(identity, ref)
		if err == nil {
			credential = resolved
		}
	}
	event.Message = credentials.RedactText(event.Message, credential)
	event.Message = credentials.RedactSecrets(event.Message, secrets...)
	event.Data = redactEventData(event.Data, credential, secrets...)
	return event
}

// redactEventData 递归复制并脱敏事件数据映射，不修改工具持有的原始对象。
func redactEventData(data map[string]any, credential credentials.Credential, secrets ...string) map[string]any {
	if data == nil {
		return nil
	}
	redacted := make(map[string]any, len(data))
	for key, value := range data {
		redacted[key] = redactEventValue(value, credential, secrets...)
	}
	return redacted
}

// redactEventValue 处理字符串、对象和数组等常见事件值，其他类型保持原样。
func redactEventValue(value any, credential credentials.Credential, secrets ...string) any {
	switch typed := value.(type) {
	case string:
		return credentials.RedactSecrets(credentials.RedactText(typed, credential), secrets...)
	case map[string]any:
		return redactEventData(typed, credential, secrets...)
	case []any:
		copyValues := make([]any, len(typed))
		for i, item := range typed {
			copyValues[i] = redactEventValue(item, credential, secrets...)
		}
		return copyValues
	case []string:
		copyValues := make([]string, len(typed))
		for i, item := range typed {
			copyValues[i] = credentials.RedactSecrets(credentials.RedactText(item, credential), secrets...)
		}
		return copyValues
	default:
		return value
	}
}

// redactError 将引擎错误经过同一事件脱敏逻辑，防止密码或 API key 出现在 HTTP 错误中。
func (c *Controller) redactError(runID string, cause error) error {
	if cause == nil {
		return nil
	}
	message := c.redactEvent(domain.Event{RunID: runID, Message: cause.Error()}).Message
	if message == cause.Error() {
		return cause
	}
	return fmt.Errorf("%s", message)
}

// cloneRun 复制候选结果切片，供锁外读取和事件写入而不共享可变数组。
func cloneRun(run domain.Run) domain.Run {
	run.Candidate.EvidenceIDs = append([]string(nil), run.Candidate.EvidenceIDs...)
	run.Candidate.Observation = append([]string(nil), run.Candidate.Observation...)
	return run
}

// newRunID 生成随机 Run ID；系统随机源失败时退化为纳秒时间戳以保持可运行性。
func newRunID() string {
	var bytes [10]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return fmt.Sprintf("run-%d", time.Now().UnixNano())
	}
	return "run-" + hex.EncodeToString(bytes[:])
}

// newTurnID 生成随机 Turn ID；仅作为控制面关联键，不承载凭据或目标信息。
func newTurnID() string {
	var bytes [8]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return fmt.Sprintf("turn-%d", time.Now().UnixNano())
	}
	return "turn-" + hex.EncodeToString(bytes[:])
}

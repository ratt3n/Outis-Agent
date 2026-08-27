package app

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/eino-ext/adk/backend/local"
	einoopenai "github.com/cloudwego/eino-ext/components/model/openai"
	"github.com/cloudwego/eino/adk/filesystem"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/ratt3n/Outis-Agent/src/control"
	"github.com/ratt3n/Outis-Agent/src/credentials"
	"github.com/ratt3n/Outis-Agent/src/domain"
	"github.com/ratt3n/Outis-Agent/src/runtime"
	"github.com/ratt3n/Outis-Agent/src/settings"
	srctools "github.com/ratt3n/Outis-Agent/src/tools"
	"github.com/ratt3n/Outis-Agent/src/web"
)

type ModelConfig struct {
	APIKey          string
	APIKeyEnv       string
	BaseURL         string
	ModelName       string
	ReasoningEffort string
}

type Config struct {
	Credentials     credentials.Store
	EventStore      *domain.MemoryEventStore
	ChatModel       model.ChatModel
	Model           ModelConfig
	ModelSettings   settings.Store
	MaxIterations   int
	Instruction     string
	ReportDir       string
	Backend         filesystem.Backend
	StreamingShell  filesystem.StreamingShell
	BrowserSessions map[domain.Identity]srctools.BrowserSession
	MCP             []srctools.MCPConfig
	HTTPClient      *http.Client
}

type App struct {
	Controller *control.Controller
	Server     *web.Server
	EventStore *domain.MemoryEventStore
}

// New 组装凭据、事件、模型、工具和 Web 控制面；外部依赖在这里注入以便测试和替换实现。
func New(ctx context.Context, cfg Config) (*App, error) {
	if cfg.Credentials == nil {
		return nil, fmt.Errorf("credential store is required")
	}
	if cfg.MaxIterations < 0 {
		return nil, fmt.Errorf("max iterations must not be negative")
	}
	eventStore := cfg.EventStore
	if eventStore == nil {
		eventStore = domain.NewMemoryEventStore()
	}
	backend := cfg.Backend
	shell := cfg.StreamingShell
	if backend == nil || shell == nil {
		localBackend, err := local.NewBackend(ctx, &local.Config{})
		if err != nil {
			return nil, fmt.Errorf("create local shell backend: %w", err)
		}
		if backend == nil {
			backend = localBackend
		}
		if shell == nil {
			shell = localBackend
		}
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}
	providers := []srctools.Provider{srctools.NewHTTPProvider(httpClient)}
	if cfg.BrowserSessions != nil {
		providers = append(providers, srctools.NewBrowserProvider(cfg.BrowserSessions))
	}
	for _, mcpConfig := range cfg.MCP {
		provider, err := srctools.NewConfiguredMCPProvider(mcpConfig)
		if err != nil {
			return nil, fmt.Errorf("configure MCP provider: %w", err)
		}
		providers = append(providers, provider)
	}
	registry := srctools.NewRegistry(providers...)
	cfg.EventStore = eventStore
	builder := &runtimeBuilder{cfg: cfg, registry: registry, backend: backend, shell: shell}
	controller, err := control.New(control.Config{
		EventStore:      eventStore,
		CredentialStore: cfg.Credentials,
		ReportDir:       cfg.ReportDir,
		EngineFactory: control.EngineFactoryFunc(func(_ context.Context, run domain.Run) (control.Engine, error) {
			return builder.newLazyEngine()
		}),
	})
	if err != nil {
		return nil, err
	}
	builder.eventSink = controller.EventSink()
	builder.controller = controller
	return &App{Controller: controller, Server: web.NewServer(controller, cfg.ModelSettings), EventStore: eventStore}, nil
}

type runtimeBuilder struct {
	mu         sync.Mutex
	cfg        Config
	registry   *srctools.Registry
	backend    filesystem.Backend
	shell      filesystem.StreamingShell
	eventSink  domain.EventSink
	controller *control.Controller
}

// build 为 Run 构造一次 DeepAgent 运行时，并使用静态凭据引用来源。
func (b *runtimeBuilder) build(ctx context.Context, run domain.Run) (*runtime.Runtime, error) {
	return b.buildWithCredentialSource(ctx, run, nil)
}

// buildWithCredentialSource 在认证恢复场景传入动态凭据引用，避免重建工具时复制秘密。
func (b *runtimeBuilder) buildWithCredentialSource(ctx context.Context, run domain.Run, source func() credentials.CredentialRef) (*runtime.Runtime, error) {
	modelConfig, err := b.modelConfig()
	if err != nil {
		return nil, err
	}
	return b.buildWithModelConfig(ctx, run, source, modelConfig)
}

// buildWithModelConfig 使用已冻结的模型设置和当前 Run 工具构造运行时，保证一轮执行配置一致。
func (b *runtimeBuilder) buildWithModelConfig(ctx context.Context, run domain.Run, source func() credentials.CredentialRef, modelConfig ModelConfig) (*runtime.Runtime, error) {
	chatModel := b.cfg.ChatModel
	if chatModel == nil {
		var err error
		chatModel, err = NewChatModel(ctx, modelConfig)
		if err != nil {
			return nil, err
		}
	}
	toolValues, err := b.toolsWithCredentialSource(ctx, run, source)
	if err != nil {
		return nil, fmt.Errorf("build run tools: %w", err)
	}
	return runtime.New(ctx, runtime.Config{
		ChatModel:      chatModel,
		Tools:          toolValues,
		Instruction:    b.cfg.Instruction,
		MaxIterations:  b.cfg.MaxIterations,
		Backend:        b.backend,
		StreamingShell: b.shell,
	})
}

// modelConfig 读取 Web 设置快照并覆盖启动默认值；每次建引擎时只读取一次。
func (b *runtimeBuilder) modelConfig() (ModelConfig, error) {
	if b == nil {
		return ModelConfig{}, fmt.Errorf("runtime builder is nil")
	}
	config := b.cfg.Model
	if b.cfg.ModelSettings == nil {
		return config, nil
	}
	snapshot, err := b.cfg.ModelSettings.Snapshot()
	if err != nil {
		return ModelConfig{}, fmt.Errorf("load model settings: %w", err)
	}
	if strings.TrimSpace(snapshot.APIKey) != "" {
		config.APIKey = snapshot.APIKey
	}
	if strings.TrimSpace(snapshot.BaseURL) != "" {
		config.BaseURL = snapshot.BaseURL
	}
	if strings.TrimSpace(snapshot.ModelName) != "" {
		config.ModelName = snapshot.ModelName
	}
	return config, nil
}

// newLazyEngine 创建延迟初始化的引擎，使创建 Run 时不必立即连接模型或外部 MCP。
func (b *runtimeBuilder) newLazyEngine() (*lazyEngine, error) {
	modelConfig, err := b.modelConfig()
	if err != nil {
		return nil, err
	}
	return &lazyEngine{builder: b, modelConfig: modelConfig, modelConfigReady: true}, nil
}

// tools 加载当前 Run 的工具集合，供兼容调用方使用固定凭据引用。
func (b *runtimeBuilder) tools(ctx context.Context, run domain.Run) ([]tool.BaseTool, error) {
	return b.toolsWithCredentialSource(ctx, run, nil)
}

// toolsWithCredentialSource 汇总工具 provider，并把 Run 的精确范围、身份和事件出口传入各工具。
func (b *runtimeBuilder) toolsWithCredentialSource(ctx context.Context, run domain.Run, source func() credentials.CredentialRef) ([]tool.BaseTool, error) {
	if b == nil || b.registry == nil {
		return nil, fmt.Errorf("tool registry is not configured")
	}
	eventSink := b.eventSink
	if eventSink == nil {
		eventSink = b.cfg.EventStore
	}
	toolValues, err := b.registry.Tools(ctx, srctools.RunContext{
		RunID:               run.ID,
		Identity:            run.Identity,
		Scope:               run.Scope,
		Credentials:         b.cfg.Credentials,
		CredentialRef:       credentials.CredentialRef(run.CredentialRef),
		CredentialRefSource: source,
		Events:              eventSink,
	})
	if err != nil {
		return nil, err
	}
	return toolValues, nil
}

type lazyEngine struct {
	mu               sync.Mutex
	credentialMu     sync.RWMutex
	credentialRef    credentials.CredentialRef
	builder          *runtimeBuilder
	modelConfig      ModelConfig
	modelConfigReady bool
	runtime          *runtime.Runtime
}

// updateCredentialRef 仅更新不透明凭据引用，供暂停恢复后的工具读取最新凭据。
func (e *lazyEngine) updateCredentialRef(run domain.Run) {
	e.credentialMu.Lock()
	e.credentialRef = credentials.CredentialRef(run.CredentialRef)
	e.credentialMu.Unlock()
}

// currentCredentialRef 返回当前引用快照，不暴露凭据内容并避免长时间持有读锁。
func (e *lazyEngine) currentCredentialRef() credentials.CredentialRef {
	e.credentialMu.RLock()
	defer e.credentialMu.RUnlock()
	return e.credentialRef
}

// EventSecrets 返回需要从事件和错误中脱敏的模型 API key；从不返回用户认证秘密。
func (e *lazyEngine) EventSecrets() []string {
	if e == nil || strings.TrimSpace(e.modelConfig.APIKey) == "" {
		return nil
	}
	return []string{e.modelConfig.APIKey}
}

// ensure 惰性构造并缓存 Run 引擎；互斥锁保证并发 Start/Resume 不会重复连接工具。
func (e *lazyEngine) ensure(ctx context.Context, run domain.Run) (*runtime.Runtime, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.runtime != nil {
		return e.runtime, nil
	}
	modelConfig := e.modelConfig
	if !e.modelConfigReady {
		var err error
		modelConfig, err = e.builder.modelConfig()
		if err != nil {
			return nil, err
		}
	}
	built, err := e.builder.buildWithModelConfig(ctx, run, e.currentCredentialRef, modelConfig)
	if err != nil {
		return nil, err
	}
	e.runtime = built
	return built, nil
}

// Start 更新凭据引用后启动新 Turn，底层运行时按 checkpointID 产生可流式事件。
func (e *lazyEngine) Start(ctx context.Context, run domain.Run, checkpointID, input string) (runtime.Stream, error) {
	e.updateCredentialRef(run)
	engine, err := e.ensure(ctx, run)
	if err != nil {
		return nil, err
	}
	return engine.Start(ctx, checkpointID, input)
}

// Resume 在同一引擎和 checkpoint 上恢复中断；data 只能是控制面结构化响应或不透明引用。
func (e *lazyEngine) Resume(ctx context.Context, run domain.Run, checkpointID, interruptID string, data any) (runtime.Stream, error) {
	e.updateCredentialRef(run)
	engine, err := e.ensure(ctx, run)
	if err != nil {
		return nil, err
	}
	return engine.Resume(ctx, checkpointID, interruptID, data)
}

// NewChatModel 根据配置创建 OpenAI-compatible 模型客户端，并在缺省时从环境变量读取 API key。
func NewChatModel(ctx context.Context, cfg ModelConfig) (model.ChatModel, error) {
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		envName := strings.TrimSpace(cfg.APIKeyEnv)
		if envName == "" {
			envName = "OPENAI_API_KEY"
		}
		apiKey = strings.TrimSpace(os.Getenv(envName))
		if apiKey == "" {
			return nil, fmt.Errorf("environment variable %s is not set", envName)
		}
	}
	baseURL := strings.TrimSpace(cfg.BaseURL)
	if baseURL == "" {
		baseURL = "https://openrouter.ai/api/v1"
	}
	modelName := strings.TrimSpace(cfg.ModelName)
	if modelName == "" {
		modelName = "openai/gpt-4o-mini"
	}
	modelConfig := &einoopenai.ChatModelConfig{APIKey: apiKey, BaseURL: baseURL, Model: modelName}
	if effort := strings.TrimSpace(cfg.ReasoningEffort); effort != "" {
		modelConfig.ReasoningEffort = einoopenai.ReasoningEffortLevel(strings.ToLower(effort))
	}
	chatModel, err := einoopenai.NewChatModel(ctx, modelConfig)
	if err != nil {
		return nil, fmt.Errorf("create chat model: %w", err)
	}
	return chatModel, nil
}

package app

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strconv"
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
	Temperature     string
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

func (b *runtimeBuilder) build(ctx context.Context, run domain.Run) (*runtime.Runtime, error) {
	return b.buildWithCredentialSource(ctx, run, nil)
}

func (b *runtimeBuilder) buildWithCredentialSource(ctx context.Context, run domain.Run, source func() credentials.CredentialRef) (*runtime.Runtime, error) {
	modelConfig, err := b.modelConfig()
	if err != nil {
		return nil, err
	}
	return b.buildWithModelConfig(ctx, run, source, modelConfig)
}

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

func (b *runtimeBuilder) newLazyEngine() (*lazyEngine, error) {
	modelConfig, err := b.modelConfig()
	if err != nil {
		return nil, err
	}
	return &lazyEngine{builder: b, modelConfig: modelConfig, modelConfigReady: true}, nil
}

func (b *runtimeBuilder) tools(ctx context.Context, run domain.Run) ([]tool.BaseTool, error) {
	return b.toolsWithCredentialSource(ctx, run, nil)
}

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

func (e *lazyEngine) updateCredentialRef(run domain.Run) {
	e.credentialMu.Lock()
	e.credentialRef = credentials.CredentialRef(run.CredentialRef)
	e.credentialMu.Unlock()
}

func (e *lazyEngine) currentCredentialRef() credentials.CredentialRef {
	e.credentialMu.RLock()
	defer e.credentialMu.RUnlock()
	return e.credentialRef
}

func (e *lazyEngine) EventSecrets() []string {
	if e == nil || strings.TrimSpace(e.modelConfig.APIKey) == "" {
		return nil
	}
	return []string{e.modelConfig.APIKey}
}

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

func (e *lazyEngine) Start(ctx context.Context, run domain.Run, checkpointID, input string) (runtime.Stream, error) {
	e.updateCredentialRef(run)
	engine, err := e.ensure(ctx, run)
	if err != nil {
		return nil, err
	}
	return engine.Start(ctx, checkpointID, input)
}

func (e *lazyEngine) Resume(ctx context.Context, run domain.Run, checkpointID, interruptID string, data any) (runtime.Stream, error) {
	e.updateCredentialRef(run)
	engine, err := e.ensure(ctx, run)
	if err != nil {
		return nil, err
	}
	return engine.Resume(ctx, checkpointID, interruptID, data)
}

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
	if rawTemperature := strings.TrimSpace(cfg.Temperature); rawTemperature != "" {
		value, err := strconv.ParseFloat(rawTemperature, 32)
		if err != nil || value < 0 || value > 2 {
			return nil, fmt.Errorf("temperature must be between 0 and 2")
		}
		temperature := float32(value)
		modelConfig.Temperature = &temperature
	}
	chatModel, err := einoopenai.NewChatModel(ctx, modelConfig)
	if err != nil {
		return nil, fmt.Errorf("create chat model: %w", err)
	}
	return chatModel, nil
}

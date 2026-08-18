package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"

	einomcp "github.com/cloudwego/eino-ext/components/tool/mcp"
	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"github.com/ratt3n/Outis-Agent/src/domain"
)

// MCPProvider exposes an already-started MCP client through Eino's tool
// interface. Starting and initializing a client belongs to the application
// wiring layer; the agent only receives the selected tools.
type MCPProvider struct {
	mu             sync.Mutex
	client         client.MCPClient
	clientIdentity domain.Identity
	clients        map[domain.Identity]client.MCPClient
	factory        func(context.Context) (client.MCPClient, error)
	allowlist      []string
}

func NewMCPProvider(mcpClient client.MCPClient, allowlist []string) *MCPProvider {
	return &MCPProvider{
		client:    mcpClient,
		clients:   make(map[domain.Identity]client.MCPClient),
		allowlist: append([]string(nil), allowlist...),
	}
}

type MCPConfig struct {
	SSEURL        string
	HTTPURL       string
	StdioCommand  string
	StdioArgs     []string
	StdioEnv      []string
	Headers       map[string]string
	Allowlist     []string
	ClientName    string
	ClientVersion string
}

// NewConfiguredMCPProvider creates a lazy SSE, streamable HTTP, or stdio MCP connection. The
// server is started only when a Run first builds its tools, so the local UI can
// start even while an optional external service is offline.
func NewConfiguredMCPProvider(config MCPConfig) (*MCPProvider, error) {
	config.SSEURL = strings.TrimSpace(config.SSEURL)
	config.HTTPURL = strings.TrimSpace(config.HTTPURL)
	config.StdioCommand = strings.TrimSpace(config.StdioCommand)
	transportCount := 0
	for _, configured := range []string{config.SSEURL, config.HTTPURL, config.StdioCommand} {
		if configured != "" {
			transportCount++
		}
	}
	if transportCount != 1 {
		return nil, fmt.Errorf("configure exactly one of SSEURL, HTTPURL, or StdioCommand")
	}
	if len(config.Allowlist) == 0 {
		return nil, fmt.Errorf("MCP tool allowlist is required")
	}
	if config.ClientName == "" {
		config.ClientName = "authorized-src-agent"
	}
	if config.ClientVersion == "" {
		config.ClientVersion = "0.1"
	}
	return &MCPProvider{
		clients: make(map[domain.Identity]client.MCPClient),
		factory: func(ctx context.Context) (client.MCPClient, error) {
			var mcpClient *client.Client
			var err error
			if config.SSEURL != "" {
				mcpClient, err = client.NewSSEMCPClient(config.SSEURL, client.WithHeaders(config.Headers))
				if err != nil {
					return nil, err
				}
				if err := mcpClient.Start(ctx); err != nil {
					return nil, fmt.Errorf("start MCP SSE client: %w", err)
				}
			} else if config.HTTPURL != "" {
				mcpClient, err = client.NewStreamableHttpClient(config.HTTPURL, transport.WithHTTPHeaders(config.Headers))
				if err != nil {
					return nil, err
				}
				if err := mcpClient.Start(ctx); err != nil {
					return nil, fmt.Errorf("start MCP HTTP client: %w", err)
				}
			} else {
				mcpClient, err = client.NewStdioMCPClient(config.StdioCommand, config.StdioEnv, config.StdioArgs...)
				if err != nil {
					return nil, fmt.Errorf("start MCP stdio client: %w", err)
				}
			}
			request := mcp.InitializeRequest{}
			request.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
			request.Params.ClientInfo = mcp.Implementation{Name: config.ClientName, Version: config.ClientVersion}
			if _, err := mcpClient.Initialize(ctx, request); err != nil {
				_ = mcpClient.Close()
				return nil, fmt.Errorf("initialize MCP client: %w", err)
			}
			return mcpClient, nil
		},
		allowlist: append([]string(nil), config.Allowlist...),
	}, nil
}

func (p *MCPProvider) Tools(ctx context.Context, run RunContext) ([]tool.BaseTool, error) {
	if p == nil {
		return nil, fmt.Errorf("MCP provider is not configured")
	}
	if err := run.validate(); err != nil {
		return nil, err
	}
	mcpClient, err := p.ensureClient(ctx, run.Identity)
	if err != nil {
		return nil, err
	}
	result, err := einomcp.GetTools(ctx, &einomcp.Config{
		Cli:          mcpClient,
		ToolNameList: append([]string(nil), p.allowlist...),
		ToolCallResultHandler: func(_ context.Context, name string, result *mcp.CallToolResult) (*mcp.CallToolResult, error) {
			if run.Events != nil {
				if _, appendErr := run.Events.Append(domain.Event{
					RunID:    run.RunID,
					Identity: run.Identity,
					Kind:     domain.EventToolResult,
					Message:  name,
					Data: map[string]any{
						"tool_name":     name,
						"is_error":      result != nil && result.IsError,
						"content_items": contentCount(result),
					},
				}); appendErr != nil {
					return nil, appendErr
				}
			}
			return result, nil
		},
		Meta: &mcp.Meta{AdditionalFields: map[string]any{
			"run_id":      run.RunID,
			"identity":    string(run.Identity),
			"target_host": run.Scope.TargetHost,
		}},
	})
	if err != nil {
		return nil, fmt.Errorf("load MCP tools: %w", err)
	}
	scoped := make([]tool.BaseTool, 0, len(result))
	for _, candidate := range result {
		invokable, ok := candidate.(tool.InvokableTool)
		if !ok {
			return nil, fmt.Errorf("MCP tool %q is not invokable", toolName(candidate))
		}
		scoped = append(scoped, &scopedInvokableTool{inner: invokable, scope: run.Scope})
	}
	return scoped, nil
}

type scopedInvokableTool struct {
	inner tool.InvokableTool
	scope domain.Scope
}

func (t *scopedInvokableTool) Info(ctx context.Context) (*schema.ToolInfo, error) {
	return t.inner.Info(ctx)
}

func (t *scopedInvokableTool) InvokableRun(ctx context.Context, argumentsInJSON string, opts ...tool.Option) (string, error) {
	if err := validateMCPArguments(t.scope, argumentsInJSON); err != nil {
		return "", err
	}
	return t.inner.InvokableRun(ctx, argumentsInJSON, opts...)
}

func validateMCPArguments(scope domain.Scope, raw string) error {
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return fmt.Errorf("parse tool arguments: %w", err)
	}
	if err := validateMCPArgumentValue(scope, value); err != nil {
		return fmt.Errorf("MCP tool argument is outside exact target host: %w", err)
	}
	return nil
}

func validateMCPArgumentValue(scope domain.Scope, value any) error {
	switch typed := value.(type) {
	case map[string]any:
		for _, nested := range typed {
			if err := validateMCPArgumentValue(scope, nested); err != nil {
				return err
			}
		}
	case []any:
		for _, nested := range typed {
			if err := validateMCPArgumentValue(scope, nested); err != nil {
				return err
			}
		}
	case string:
		candidate := strings.TrimSpace(typed)
		parsed, err := url.Parse(candidate)
		if err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Hostname() != "" {
			return scope.AllowsURL(candidate)
		}
	}
	return nil
}

func toolName(candidate tool.BaseTool) string {
	if candidate == nil {
		return "<nil>"
	}
	info, err := candidate.Info(context.Background())
	if err != nil || info == nil {
		return "<unknown>"
	}
	return info.Name
}

func contentCount(result *mcp.CallToolResult) int {
	if result == nil {
		return 0
	}
	return len(result.Content)
}

func (p *MCPProvider) ensureClient(ctx context.Context, identity domain.Identity) (client.MCPClient, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.client != nil {
		if p.clientIdentity != "" && p.clientIdentity != identity {
			return nil, fmt.Errorf("injected MCP client cannot be reused across identities; configure a client factory")
		}
		p.clientIdentity = identity
		return p.client, nil
	}
	if p.clients == nil {
		p.clients = make(map[domain.Identity]client.MCPClient)
	}
	if existing, ok := p.clients[identity]; ok {
		return existing, nil
	}
	if p.factory == nil {
		return nil, fmt.Errorf("MCP provider is not configured")
	}
	mcpClient, err := p.factory(ctx)
	if err != nil {
		return nil, fmt.Errorf("connect MCP service: %w", err)
	}
	p.clients[identity] = mcpClient
	return mcpClient, nil
}

func (p *MCPProvider) Close() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if closer, ok := p.client.(interface{ Close() error }); ok {
		if err := closer.Close(); err != nil {
			return err
		}
	}
	for identity, mcpClient := range p.clients {
		if closer, ok := mcpClient.(interface{ Close() error }); ok {
			if err := closer.Close(); err != nil {
				return fmt.Errorf("close MCP client for %s: %w", identity, err)
			}
		}
	}
	return nil
}
